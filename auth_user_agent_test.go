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
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sync"
	"testing"

	"github.com/columnar-tech/dbc/auth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testUA = "dbc-test/1.0"

// newRefreshServer serves /login as an API-key exchange that issues the token
// "fresh" and answers every other path with 401 unless that token is sent. It
// records the User-Agent of each request by path.
func newRefreshServer(t *testing.T) (*httptest.Server, func() map[string]string) {
	t.Helper()
	var mu sync.Mutex
	got := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got[r.URL.Path] = r.Header.Get("User-Agent")
		mu.Unlock()
		if r.URL.Path == "/login" {
			_, _ = w.Write([]byte(`{"access_token": "fresh"}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer fresh" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(srv.Close)
	return srv, func() map[string]string {
		mu.Lock()
		defer mu.Unlock()
		return got
	}
}

func staleCred(t *testing.T, srv *httptest.Server) auth.Credential {
	t.Helper()
	base, err := url.Parse(srv.URL)
	require.NoError(t, err)
	login, err := base.Parse("/login")
	require.NoError(t, err)
	return auth.Credential{
		Type:        auth.TypeApiKey,
		ApiKey:      "key",
		Token:       "stale",
		AuthURI:     auth.Uri(*login),
		RegistryURL: auth.Uri(*base),
	}
}

func useTempCredStore(t *testing.T) {
	t.Helper()
	restore := auth.SetCredPathForTesting(filepath.Join(t.TempDir(), "credentials.toml"))
	auth.ResetCredentialsForTesting()
	t.Cleanup(func() {
		restore()
		auth.ResetCredentialsForTesting()
	})
}

// TestMakeRequestTokenRefreshSendsUserAgent verifies that the token refresh a
// Client makes after a 401 goes through the Client's HTTP client, so it sends
// the Client's User-Agent rather than Go's default.
func TestMakeRequestTokenRefreshSendsUserAgent(t *testing.T) {
	useTempCredStore(t)
	srv, got := newRefreshServer(t)
	cred := staleCred(t, srv)

	c, err := NewClient(WithUserAgent(testUA), WithBaseURL(srv.URL), WithCredential(&cred))
	require.NoError(t, err)

	rsp, err := c.makeRequest(t.Context(), srv.URL+"/index.yaml")
	require.NoError(t, err)
	rsp.Body.Close()
	assert.Equal(t, http.StatusOK, rsp.StatusCode)

	assert.Equal(t, map[string]string{"/index.yaml": testUA, "/login": testUA}, got())
}

// TestMakereqTokenRefreshSendsUserAgent verifies the same for the legacy
// package-level request path, which uses DefaultClient.
func TestMakereqTokenRefreshSendsUserAgent(t *testing.T) {
	useTempCredStore(t)
	srv, got := newRefreshServer(t)
	require.NoError(t, auth.AddCredential(staleCred(t, srv), true))

	origClient := DefaultClient
	DefaultClient = &http.Client{
		Transport:     &uaRoundTripper{RoundTripper: http.DefaultTransport, userAgent: testUA},
		CheckRedirect: checkRedirect,
	}
	t.Cleanup(func() { DefaultClient = origClient })

	rsp, err := makereq(srv.URL + "/index.yaml")
	require.NoError(t, err)
	rsp.Body.Close()
	assert.Equal(t, http.StatusOK, rsp.StatusCode)

	assert.Equal(t, map[string]string{"/index.yaml": testUA, "/login": testUA}, got())
}
