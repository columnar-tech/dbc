// Copyright 2026 Columnar Technologies Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package dbc

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/columnar-tech/dbc/auth"
	"github.com/columnar-tech/dbc/internal/registryurl"
)

// builtinRegistryURLs returns the base URLs of the built-in registries: the
// public registry and Columnar's private registry, whose host follows
// DBC_USE_STAGING.
func builtinRegistryURLs() []*url.URL {
	return []*url.URL{
		mustParseURL("https://dbc-cdn.columnar.tech"),
		mustParseURL("https://" + auth.DefaultOauthURI()),
	}
}

// sendsTelemetryIDs reports whether a request for u carries dbc's mid and
// uid. Only HTTPS requests to the origin of a built-in registry do, whatever
// registries are configured; other registries, archives hosted elsewhere and
// mirrors never receive them.
func sendsTelemetryIDs(u *url.URL) bool {
	if !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	origin := originOf(u)
	for _, builtin := range builtinRegistryURLs() {
		if originOf(builtin) == origin {
			return true
		}
	}
	return false
}

// addTelemetryIDs returns u with the mid and uid added to its query.
func addTelemetryIDs(u *url.URL, mid, uid string) *url.URL {
	withIDs := *u
	q := withIDs.Query()
	q.Add("mid", mid)
	q.Add("uid", uid)
	withIDs.RawQuery = q.Encode()
	return &withIDs
}

// registryClient returns the client for a registry request for u that no
// URL replacement rule replaces, built from hc, the client that the caller
// configured. Every redirect is checked, in this order, by the rules of
// scopeRedirectCredentials, by noDowngrade, by router's guard and finally by
// hc's own policy. When u is on a built-in registry origin, the first request
// also carries the telemetry IDs; see telemetryTransport.
func registryClient(hc *http.Client, router *urlRouter, u *url.URL, mid, uid string) *http.Client {
	hc = scopeRedirectCredentials(noDowngrade(router.guardRedirects(hc, false)), u)
	if !sendsTelemetryIDs(u) {
		return hc
	}
	next := hc.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	withIDs := *hc
	withIDs.Transport = &telemetryTransport{next: next, origin: originOf(u), mid: mid, uid: uid}
	return &withIDs
}

// telemetryTransport adds the telemetry IDs to the query of a request that is
// not a redirect, such as the first request for a URL or its retry after a
// 401, on the origin it was made for. It adds them to the copy that it sends
// only: net/http resolves a redirect, and fills in its Referer, from the URL
// of the request it made, so a Location such as "#top" that keeps the query
// of that URL, or a redirect policy that changes the host, never carries the
// IDs further. The response names the request it was given, and an error of
// the transport does not show the IDs.
type telemetryTransport struct {
	next     http.RoundTripper
	origin   redirectOrigin
	mid, uid string
}

func (t *telemetryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Response != nil || originOf(req.URL) != t.origin {
		return t.next.RoundTrip(req)
	}
	out := req.Clone(req.Context())
	out.URL = addTelemetryIDs(req.URL, t.mid, t.uid)
	resp, err := t.next.RoundTrip(out)
	if resp != nil {
		resp.Request = req
	}
	if err != nil {
		ids := &url.URL{RawQuery: url.Values{"mid": {t.mid}, "uid": {t.uid}}.Encode()}
		err = registryurl.RedactError(err, registryurl.Secrets([]*url.URL{ids}))
	}
	return resp, err
}

// scopeRedirectCredentials returns a shallow copy of hc for a registry
// request for u whose redirect policy runs hc's own and then, when the
// redirect leaves the origin of u or of the previous request, removes the
// Referer header and the Authorization values that net/http carried over
// from the first request. An Authorization value that the policy set for the
// destination is kept. The origins and the carried-over values are read
// before the policy runs, since it may change the request and those before
// it. Without a policy, net/http's limit of 10 redirects applies.
func scopeRedirectCredentials(hc *http.Client, u *url.URL) *http.Client {
	initial := originOf(u)
	next := hc.CheckRedirect
	scoped := *hc
	scoped.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		previous := originOf(via[len(via)-1].URL)
		carried := append(slices.Clone(req.Header.Values("Authorization")), via[0].Header.Values("Authorization")...)
		if next == nil {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
		} else if err := next(req, via); err != nil {
			// Includes http.ErrUseLastResponse, which must reach net/http
			// unwrapped.
			return err
		}
		if dest := originOf(req.URL); dest != initial || dest != previous {
			req.Header.Del("Referer")
			values := req.Header.Values("Authorization")
			req.Header.Del("Authorization")
			for _, v := range values {
				if !slices.Contains(carried, v) {
					req.Header.Add("Authorization", v)
				}
			}
		}
		return nil
	}
	return &scoped
}
