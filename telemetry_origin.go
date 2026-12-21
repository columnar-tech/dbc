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
	"strings"

	"github.com/columnar-tech/dbc/auth"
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

// withoutForeignReferer returns a shallow copy of hc for a request for u that
// carries telemetry IDs. Its redirect policy is hc's own, or net/http's
// default limit of 10 redirects when hc has none; after that policy accepts a
// redirect, the Referer header is removed when the redirect leaves the origin
// of u, because net/http fills it in with the previous URL, query included.
// Errors of hc's policy, such as http.ErrUseLastResponse, are returned as
// they are.
func withoutForeignReferer(hc *http.Client, u *url.URL) *http.Client {
	origin := originOf(u)
	next := hc.CheckRedirect
	scoped := *hc
	scoped.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if next == nil {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
		} else if err := next(req, via); err != nil {
			return err
		}
		if originOf(req.URL) != origin {
			req.Header.Del("Referer")
		}
		return nil
	}
	return &scoped
}
