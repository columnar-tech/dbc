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

// Package redirect holds the HTTP redirect rules shared by dbc's downloads.
package redirect

import (
	"errors"
	"net/http"
	"strings"
)

// NoDowngrade returns a copy of hc that also refuses HTTPS to HTTP redirects,
// whatever the redirect policy of hc, which may come from an embedder. The
// scheme of the previous request is read before that policy runs, since the
// policy may change the request it is given and the requests before it.
func NoDowngrade(hc *http.Client) *http.Client {
	guarded := *hc
	guarded.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		secure := strings.EqualFold(via[len(via)-1].URL.Scheme, "https")
		downgraded := func() bool { return secure && !strings.EqualFold(req.URL.Scheme, "https") }
		if downgraded() {
			return errors.New("refusing HTTPS to HTTP redirect")
		}
		if hc.CheckRedirect == nil {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			return nil
		}
		if err := hc.CheckRedirect(req, via); err != nil {
			// Includes http.ErrUseLastResponse, which must reach net/http
			// unwrapped.
			return err
		}
		if downgraded() {
			return errors.New("refusing HTTPS to HTTP redirect")
		}
		return nil
	}
	return &guarded
}
