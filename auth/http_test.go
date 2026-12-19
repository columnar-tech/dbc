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

package auth

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type uaTransport struct{ ua string }

func (u uaTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("User-Agent", u.ua)
	return http.DefaultTransport.RoundTrip(req)
}

// TestContextWithHTTPClientCarriesToEveryRequest verifies that each request the
// package makes — API-key exchange, OpenID discovery, OAuth token refresh and
// license fetch — goes through the client set with ContextWithHTTPClient.
func TestContextWithHTTPClientCarriesToEveryRequest(t *testing.T) {
	var mu sync.Mutex
	got := map[string]string{}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got[r.URL.Path] = r.Header.Get("User-Agent")
		mu.Unlock()
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			w.Write([]byte(`{"token_endpoint": "` + srv.URL + `/token"}`))
		case "/login", "/token":
			w.Write([]byte(`{"access_token": "tok"}`))
		case "/license":
			w.Write([]byte("license"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	origLicenseURI := licenseURI
	t.Cleanup(func() { licenseURI = origLicenseURI })
	licenseURI = srv.URL + "/license"
	withTempCredPath(t)

	const ua = "dbc-test/1.0"
	ctx := ContextWithHTTPClient(t.Context(), &http.Client{Transport: uaTransport{ua}})

	base, err := url.Parse(srv.URL)
	require.NoError(t, err)
	login, err := base.Parse("/login")
	require.NoError(t, err)

	apiKey := &Credential{Type: TypeApiKey, AuthURI: Uri(*login), ApiKey: "key"}
	require.NoError(t, apiKey.Refresh(ctx))

	oauth := &Credential{Type: TypeToken, AuthURI: Uri(*base), ClientID: "c", RefreshToken: "r"}
	require.NoError(t, oauth.Refresh(ctx))

	require.NoError(t, FetchColumnarLicense(ctx, apiKey))

	assert.Equal(t, map[string]string{
		"/login":                            ua,
		"/.well-known/openid-configuration": ua,
		"/token":                            ua,
		"/license":                          ua,
	}, got)
}

func TestHTTPClientDefaultsToDefaultClient(t *testing.T) {
	assert.Same(t, http.DefaultClient, httpClient(t.Context()))
	assert.Same(t, http.DefaultClient, httpClient(ContextWithHTTPClient(t.Context(), nil)))

	// Replacing http.DefaultClient after init, as the wasm build does, is
	// honored.
	orig := http.DefaultClient
	t.Cleanup(func() { http.DefaultClient = orig })
	replacement := &http.Client{}
	http.DefaultClient = replacement
	assert.Same(t, replacement, httpClient(t.Context()))
}
