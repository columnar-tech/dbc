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
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/columnar-tech/dbc/auth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Hosts that tests request through RouteHosts.
const (
	// TestPublicRegistry is the URL of the built-in public registry.
	TestPublicRegistry = "https://dbc-cdn.columnar.tech"
	// TestThirdParty is an HTTPS URL of a host that is not a built-in
	// registry.
	TestThirdParty = "https://third.example"
)

// RouteHosts returns a transport for tests that sends a request for one of
// the hosts of routes, given as URLs such as TestPublicRegistry, to the
// server mapped to it. The request keeps its URL for the client, so a test
// can request the real built-in registry URLs, which decide whether dbc adds
// its telemetry IDs, while a local server answers. A request for any other
// host fails, so nothing reaches the network.
func RouteHosts(t *testing.T, routes map[string]*httptest.Server) http.RoundTripper {
	t.Helper()
	byHost := make(map[string]*url.URL, len(routes))
	for from, srv := range routes {
		u, err := url.Parse(from)
		require.NoError(t, err)
		to, err := url.Parse(srv.URL)
		require.NoError(t, err)
		byHost[u.Host] = to
	}
	return hostRoutes(byHost)
}

type hostRoutes map[string]*url.URL

func (h hostRoutes) RoundTrip(req *http.Request) (*http.Response, error) {
	to, ok := h[req.URL.Host]
	if !ok {
		return nil, fmt.Errorf("test transport: no route for host %s", req.URL.Host)
	}
	out := req.Clone(req.Context())
	out.URL.Scheme = to.Scheme
	out.URL.Host = to.Host
	return http.DefaultTransport.RoundTrip(out)
}

func noCredentials(*url.URL) (*auth.Credential, error) { return nil, nil }

func TestSendsTelemetryIDs(t *testing.T) {
	private := "https://" + auth.DefaultOauthURI()
	for _, tc := range []struct {
		url  string
		want bool
	}{
		{"https://dbc-cdn.columnar.tech/index.yaml", true},
		{"https://dbc-cdn.columnar.tech:443/a.tar.gz?sig=x", true},
		{"HTTPS://DBC-CDN.Columnar.Tech/index.yaml", true},
		{private + "/index.yaml", true},
		{"http://dbc-cdn.columnar.tech/index.yaml", false},
		{"https://dbc-cdn.columnar.tech:8443/index.yaml", false},
		{"https://dbc-cdn.columnar.tech./index.yaml", false},
		{"https://x.dbc-cdn.columnar.tech/index.yaml", false},
		{"https://dbc-cdn.columnar.tech.evil.example/index.yaml", false},
		{"https://columnar.tech/index.yaml", false},
		{"https://third.example/index.yaml", false},
		{"http://127.0.0.1:8080/index.yaml", false},
	} {
		u, err := url.Parse(tc.url)
		require.NoError(t, err)
		assert.Equal(t, tc.want, sendsTelemetryIDs(u), tc.url)
	}

	// Only the private host of the current environment is a built-in one.
	other := "https://dbc-cdn-private-staging.columnar.tech"
	if auth.DefaultOauthURI() != "dbc-cdn-private.columnar.tech" {
		other = "https://dbc-cdn-private.columnar.tech"
	}
	assert.False(t, sendsTelemetryIDs(mustParseURL(other+"/index.yaml")))
}

func TestBuiltinRegistriesShareTelemetryOrigins(t *testing.T) {
	c, err := NewClient()
	require.NoError(t, err)
	require.NotEmpty(t, c.Registries())
	for _, r := range c.Registries() {
		assert.True(t, sendsTelemetryIDs(r.BaseURL.JoinPath("index.yaml")), r.BaseURL.String())
	}
}

// requestLog records the requests that a test server receives.
type requestLog struct {
	mu   sync.Mutex
	reqs []*http.Request
}

func (l *requestLog) server(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	if h == nil {
		h = func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		l.reqs = append(l.reqs, r.Clone(r.Context()))
		l.mu.Unlock()
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (l *requestLog) only(t *testing.T) *http.Request {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	require.Len(t, l.reqs, 1)
	return l.reqs[0]
}

func TestMakeRequestTelemetryIDs(t *testing.T) {
	t.Run("built-in registries receive them", func(t *testing.T) {
		for _, base := range []string{TestPublicRegistry, "https://" + auth.DefaultOauthURI()} {
			var log requestLog
			srv := log.server(t, nil)
			c, err := NewClient(
				WithHTTPClient(&http.Client{Transport: RouteHosts(t, map[string]*httptest.Server{base: srv})}),
				WithBaseURL(base),
				WithCredentialResolver(noCredentials),
			)
			require.NoError(t, err)
			rsp, err := c.makeRequest(t.Context(), base+"/a.tar.gz?token=T")
			require.NoError(t, err)
			rsp.Body.Close()
			q := log.only(t).URL.Query()
			assert.Equal(t, "T", q.Get("token"), base)
			assert.NotEmpty(t, q.Get("uid"), base)
			assert.Contains(t, q, "mid", base)
		}
	})

	t.Run("third parties get the request as given, with credentials", func(t *testing.T) {
		const rawQuery = "b=2&a=1&s=%2Fx+y&mid=own"
		var log requestLog
		srv := log.server(t, nil)
		c, err := NewClient(
			WithHTTPClient(&http.Client{Transport: RouteHosts(t, map[string]*httptest.Server{TestThirdParty: srv})}),
			WithBaseURL(TestThirdParty),
			WithCredentialResolver(credFor(t, srv, nil)),
		)
		require.NoError(t, err)
		rsp, err := c.makeRequest(t.Context(), TestThirdParty+"/index.yaml?"+rawQuery)
		require.NoError(t, err)
		rsp.Body.Close()
		req := log.only(t)
		assert.Equal(t, rawQuery, req.URL.RawQuery)
		assert.Equal(t, "Bearer secret", req.Header.Get("Authorization"))
		assert.Equal(t, "application/yaml", req.Header.Get("Accept"))
	})

	t.Run("plain HTTP registries do not receive them", func(t *testing.T) {
		var log requestLog
		srv := log.server(t, nil)
		c, err := NewClient(WithHTTPClient(&http.Client{}), WithBaseURL(srv.URL), WithCredentialResolver(noCredentials))
		require.NoError(t, err)
		rsp, err := c.makeRequest(t.Context(), srv.URL+"/index.yaml")
		require.NoError(t, err)
		rsp.Body.Close()
		assert.Empty(t, log.only(t).URL.RawQuery)
	})

	t.Run("each request is decided by its own URL", func(t *testing.T) {
		var registryLog, archiveLog requestLog
		registry := registryLog.server(t, nil)
		archive := archiveLog.server(t, nil)
		routes := map[string]*httptest.Server{TestPublicRegistry: registry, TestThirdParty: archive}
		c, err := NewClient(
			WithHTTPClient(&http.Client{Transport: RouteHosts(t, routes)}),
			WithBaseURL(TestPublicRegistry),
			WithCredentialResolver(noCredentials),
		)
		require.NoError(t, err)
		rsp, err := c.makeRequest(t.Context(), TestPublicRegistry+"/index.yaml")
		require.NoError(t, err)
		rsp.Body.Close()
		pkg := PkgInfo{
			Driver: Driver{Title: "foo", Registry: &Registry{BaseURL: mustParseURL(TestPublicRegistry)}},
			Path:   mustParseURL(TestThirdParty + "/a.tar.gz?X-Amz-Signature=S"),
		}
		body, err := c.Download(t.Context(), pkg)
		require.NoError(t, err)
		body.Close()
		assert.NotEmpty(t, registryLog.only(t).URL.Query().Get("uid"))
		assert.Equal(t, "X-Amz-Signature=S", archiveLog.only(t).URL.RawQuery)
	})
}

func TestDownloadPackageTelemetryIDs(t *testing.T) {
	var registryLog, archiveLog requestLog
	registry := registryLog.server(t, nil)
	archive := archiveLog.server(t, nil)
	origClient := DefaultClient
	DefaultClient = &http.Client{Transport: RouteHosts(t, map[string]*httptest.Server{TestPublicRegistry: registry, TestThirdParty: archive})}
	t.Cleanup(func() { DefaultClient = origClient })

	download := func(path string) {
		t.Helper()
		f, err := PkgInfo{
			Driver: Driver{Title: "foo", Registry: &Registry{BaseURL: mustParseURL(TestPublicRegistry)}},
			Path:   mustParseURL(path),
		}.DownloadPackage(nil)
		require.NoError(t, err)
		f.Close()
		os.RemoveAll(filepath.Dir(f.Name()))
	}
	download(TestPublicRegistry + "/a.tar.gz")
	download(TestThirdParty + "/a.tar.gz?b=2&a=1")
	assert.NotEmpty(t, registryLog.only(t).URL.Query().Get("uid"))
	assert.Equal(t, "b=2&a=1", archiveLog.only(t).URL.RawQuery)
}

// A redirect from a built-in registry to another origin must not pass the
// URL with the telemetry IDs on in the Referer header, whatever HTTP client
// the caller gives.
func TestTelemetryIDsStayOutOfForeignReferer(t *testing.T) {
	newServers := func(t *testing.T) (registry *httptest.Server, foreign *requestLog, routes map[string]*httptest.Server) {
		foreign = &requestLog{}
		third := foreign.server(t, nil)
		registry = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/same":
				http.Redirect(w, r, "/echo", http.StatusFound)
			case "/echo":
				io.WriteString(w, r.Referer())
			case "/loop":
				http.Redirect(w, r, "/loop", http.StatusFound)
			default:
				http.Redirect(w, r, TestThirdParty+"/a.tar.gz", http.StatusFound)
			}
		}))
		t.Cleanup(registry.Close)
		return registry, foreign, map[string]*httptest.Server{TestPublicRegistry: registry, TestThirdParty: third}
	}

	var customCalls int
	clients := map[string]func(http.RoundTripper) *http.Client{
		"no redirect policy": func(rt http.RoundTripper) *http.Client { return &http.Client{Transport: rt} },
		"own redirect policy": func(rt http.RoundTripper) *http.Client {
			return &http.Client{Transport: rt, CheckRedirect: func(*http.Request, []*http.Request) error {
				customCalls++
				return nil
			}}
		},
	}
	for name, newHTTPClient := range clients {
		for _, withRules := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s url_replacements=%t", name, withRules), func(t *testing.T) {
				_, foreign, routes := newServers(t)
				opts := []Option{
					WithHTTPClient(newHTTPClient(RouteHosts(t, routes))),
					WithBaseURL(TestPublicRegistry),
					WithCredentialResolver(noCredentials),
				}
				if withRules {
					// A rule that matches nothing here still wraps the
					// client in the replacement redirect guard.
					opts = append(opts, WithURLReplacements([]URLReplacement{{Prefix: "https://unused.example", Replacement: "https://mirror.example"}}))
				}
				c, err := NewClient(opts...)
				require.NoError(t, err)

				customCalls = 0
				rsp, err := c.makeRequest(t.Context(), TestPublicRegistry+"/a.tar.gz")
				require.NoError(t, err)
				rsp.Body.Close()
				assert.Empty(t, foreign.only(t).Referer())
				if name == "own redirect policy" {
					assert.Equal(t, 1, customCalls)
				}

				// Within the origin, the Referer stays.
				rsp, err = c.makeRequest(t.Context(), TestPublicRegistry+"/same")
				require.NoError(t, err)
				assert.Contains(t, readBody(t, rsp), TestPublicRegistry+"/same?")
			})
		}
	}

	t.Run("net/http's limit applies without a policy", func(t *testing.T) {
		_, _, routes := newServers(t)
		c, err := NewClient(
			WithHTTPClient(&http.Client{Transport: RouteHosts(t, routes)}),
			WithBaseURL(TestPublicRegistry),
			WithCredentialResolver(noCredentials),
		)
		require.NoError(t, err)
		_, err = c.makeRequest(t.Context(), TestPublicRegistry+"/loop")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "stopped after 10 redirects")
	})

	t.Run("ErrUseLastResponse reaches net/http", func(t *testing.T) {
		_, foreign, routes := newServers(t)
		c, err := NewClient(
			WithHTTPClient(&http.Client{Transport: RouteHosts(t, routes), CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			}}),
			WithBaseURL(TestPublicRegistry),
			WithCredentialResolver(noCredentials),
		)
		require.NoError(t, err)
		rsp, err := c.makeRequest(t.Context(), TestPublicRegistry+"/a.tar.gz")
		require.NoError(t, err)
		rsp.Body.Close()
		assert.Equal(t, http.StatusFound, rsp.StatusCode)
		assert.Empty(t, foreign.reqs)
	})

	t.Run("own policy errors are returned", func(t *testing.T) {
		_, foreign, routes := newServers(t)
		stop := errors.New("no redirects")
		c, err := NewClient(
			WithHTTPClient(&http.Client{Transport: RouteHosts(t, routes), CheckRedirect: func(*http.Request, []*http.Request) error {
				return stop
			}}),
			WithBaseURL(TestPublicRegistry),
			WithCredentialResolver(noCredentials),
		)
		require.NoError(t, err)
		_, err = c.makeRequest(t.Context(), TestPublicRegistry+"/a.tar.gz")
		require.ErrorIs(t, err, stop)
		assert.Empty(t, foreign.reqs)
	})

	t.Run("legacy DefaultClient", func(t *testing.T) {
		_, foreign, routes := newServers(t)
		origClient := DefaultClient
		DefaultClient = &http.Client{Transport: RouteHosts(t, routes)}
		t.Cleanup(func() { DefaultClient = origClient })
		rsp, err := makereq(TestPublicRegistry + "/a.tar.gz")
		require.NoError(t, err)
		rsp.Body.Close()
		assert.Empty(t, foreign.only(t).Referer())
		assert.False(t, strings.Contains(foreign.only(t).URL.RawQuery, "uid"))
	})
}
