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
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/columnar-tech/dbc/auth"
	"github.com/columnar-tech/dbc/internal/redirect"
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

// addTelemetryIDs returns u with the mid and uid appended to its query. The
// existing query is kept as it is, without reordering or escaping it again.
func addTelemetryIDs(u *url.URL, mid, uid string) *url.URL {
	withIDs := *u
	if withIDs.RawQuery != "" {
		withIDs.RawQuery += "&"
	}
	withIDs.RawQuery += url.Values{"mid": {mid}, "uid": {uid}}.Encode()
	return &withIDs
}

// registryClient applies the same redirect and telemetry rules to Client
// and legacy requests after URL replacement has been ruled out.
func registryClient(hc *http.Client, router *urlRouter, u *url.URL, mid, uid string) *http.Client {
	// NoDowngrade returns a private copy with a non-nil redirect policy,
	// including the default redirect limit when the caller supplied none.
	client := redirect.NoDowngrade(router.guardRedirects(hc, false))
	next := client.CheckRedirect
	initial := originOf(u)
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		// Snapshot the credentials and origin before the caller's policy
		// can change the destination or earlier requests.
		previous := originOf(via[len(via)-1].URL)
		carried := append(slices.Clone(req.Header.Values("Authorization")), via[0].Header.Values("Authorization")...)
		if err := next(req, via); err != nil {
			// Includes http.ErrUseLastResponse, which must reach net/http
			// unwrapped.
			return err
		}
		// Keep any different credentials supplied for the destination.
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

	if sendsTelemetryIDs(u) {
		transport := client.Transport
		if transport == nil {
			transport = http.DefaultTransport
		}
		client.Transport = &telemetryTransport{next: transport, origin: initial, mid: mid, uid: uid}
	}
	return client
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
