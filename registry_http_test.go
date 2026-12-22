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
	resp, err := http.DefaultTransport.RoundTrip(out)
	if resp != nil {
		resp.Request = req
	}
	return resp, err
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

// redirectFixture is a built-in registry, answered by a local server, that
// redirects to a third-party host, whose requests it records.
type redirectFixture struct {
	third  requestLog
	routes map[string]*httptest.Server
}

func newRedirectFixture(t *testing.T) *redirectFixture {
	t.Helper()
	f := &redirectFixture{}
	third := f.third.server(t, nil)
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/away":
			http.Redirect(w, r, TestThirdParty+"/a.tar.gz", http.StatusFound)
		case "/next":
			http.Redirect(w, r, "/landing", http.StatusFound)
		case "/frag":
			// The redirect keeps the URL of the request, query included.
			w.Header().Set("Location", "#top")
			w.WriteHeader(http.StatusFound)
		case "/insecure":
			http.Redirect(w, r, "http://third.example/a.tar.gz", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		default:
			fmt.Fprintf(w, "%s|%s|%s", r.Referer(), r.URL.RawQuery, r.Header.Get("Authorization"))
		}
	}))
	t.Cleanup(registry.Close)
	f.routes = map[string]*httptest.Server{TestPublicRegistry: registry, TestThirdParty: third}
	return f
}

// client returns a client of the built-in public registry that sends
// "Bearer secret" to it and uses policy as its redirect policy.
func (f *redirectFixture) client(t *testing.T, policy func(*http.Request, []*http.Request) error, rules bool) *Client {
	t.Helper()
	opts := []Option{
		WithHTTPClient(&http.Client{Transport: RouteHosts(t, f.routes), CheckRedirect: policy}),
		WithBaseURL(TestPublicRegistry),
		WithCredentialResolver(credFor(t, f.routes[TestPublicRegistry], nil)),
	}
	if rules {
		// A rule that matches nothing here still adds the replacement
		// redirect guard.
		opts = append(opts, WithURLReplacements([]URLReplacement{{Prefix: "https://unused.example", Replacement: "https://mirror.example"}}))
	}
	c, err := NewClient(opts...)
	require.NoError(t, err)
	return c
}

// assertClean checks that a request reached the third party without the
// telemetry IDs, the Referer and the credential of the registry.
func assertClean(t *testing.T, req *http.Request) {
	t.Helper()
	assert.NotContains(t, req.URL.Query(), "uid")
	assert.NotContains(t, req.URL.Query(), "mid")
	assert.Empty(t, req.Referer())
	assert.NotContains(t, req.Header.Values("Authorization"), "Bearer secret")
}

// moveHost is a redirect policy that sends every redirect to the third party.
func moveHost(req *http.Request, _ []*http.Request) error {
	req.URL.Host = strings.TrimPrefix(TestThirdParty, "https://")
	return nil
}

// A third-party registry gets the same redirect protection even though
// its requests never use the telemetry transport.
func TestThirdPartyRegistryRedirect(t *testing.T) {
	const base = "https://registry.example"
	var source, destination requestLog
	registry := source.server(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/archive", http.StatusFound)
	})
	routes := map[string]*httptest.Server{base: registry, TestThirdParty: destination.server(t, nil)}
	c, err := NewClient(
		WithBaseURL(base),
		WithCredentialResolver(credFor(t, registry, nil)),
		WithHTTPClient(&http.Client{Transport: RouteHosts(t, routes), CheckRedirect: moveHost}),
	)
	require.NoError(t, err)
	rsp, err := c.makeRequest(t.Context(), base+"/start")
	require.NoError(t, err)
	rsp.Body.Close()

	assert.Equal(t, "Bearer secret", source.only(t).Header.Get("Authorization"))
	req := destination.only(t)
	assertClean(t, req)
	assert.Empty(t, req.Header.Values("Authorization"))
}

// TestRegistryRedirects checks what a redirect of a request to a built-in
// registry passes on, whatever HTTP client and redirect policy the caller
// gives.
func TestRegistryRedirects(t *testing.T) {
	policies := map[string]func(*http.Request, []*http.Request) error{
		"no policy":  nil,
		"own policy": func(*http.Request, []*http.Request) error { return nil },
		"default":    checkRedirect,
	}
	for name, policy := range policies {
		for _, rules := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s url_replacements=%t", name, rules), func(t *testing.T) {
				f := newRedirectFixture(t)
				c := f.client(t, policy, rules)

				rsp, err := c.makeRequest(t.Context(), TestPublicRegistry+"/away?token=T")
				require.NoError(t, err)
				rsp.Body.Close()
				assertClean(t, f.third.only(t))

				// Within the origin, the Referer names the request without
				// the IDs, and a redirect carries none.
				rsp, err = c.makeRequest(t.Context(), TestPublicRegistry+"/next?token=T")
				require.NoError(t, err)
				assert.Equal(t, TestPublicRegistry+"/next?token=T||Bearer secret", readBody(t, rsp))
			})
		}
	}

	// A policy can change the host after net/http has decided to copy the
	// headers of the first request, and a Location that is only a fragment
	// keeps the query of the request.
	for _, path := range []string{"/next", "/frag"} {
		t.Run("policy moves the host after "+path, func(t *testing.T) {
			f := newRedirectFixture(t)
			c := f.client(t, moveHost, false)
			rsp, err := c.makeRequest(t.Context(), TestPublicRegistry+path+"?token=T")
			require.NoError(t, err)
			rsp.Body.Close()
			req := f.third.only(t)
			assertClean(t, req)
			assert.Empty(t, req.Header.Values("Authorization"))
		})
	}

	t.Run("policy supplies credentials for the destination", func(t *testing.T) {
		f := newRedirectFixture(t)
		c := f.client(t, func(req *http.Request, via []*http.Request) error {
			require.NoError(t, moveHost(req, via))
			req.Header.Add("Authorization", "Bearer other")
			return nil
		}, false)
		rsp, err := c.makeRequest(t.Context(), TestPublicRegistry+"/next")
		require.NoError(t, err)
		rsp.Body.Close()
		req := f.third.only(t)
		assertClean(t, req)
		assert.Equal(t, []string{"Bearer other"}, req.Header.Values("Authorization"))
	})

	t.Run("HTTPS to HTTP is refused before the policy runs", func(t *testing.T) {
		f := newRedirectFixture(t)
		var calls int
		c := f.client(t, func(*http.Request, []*http.Request) error {
			calls++
			return nil
		}, false)
		_, err := c.makeRequest(t.Context(), TestPublicRegistry+"/insecure")
		require.ErrorContains(t, err, "refusing HTTPS to HTTP redirect")
		assert.Zero(t, calls)
		assert.Empty(t, f.third.reqs)
	})

	t.Run("HTTPS to HTTP is refused after the policy runs", func(t *testing.T) {
		f := newRedirectFixture(t)
		c := f.client(t, func(req *http.Request, _ []*http.Request) error {
			req.URL.Scheme = "http"
			return nil
		}, false)
		_, err := c.makeRequest(t.Context(), TestPublicRegistry+"/next")
		require.ErrorContains(t, err, "refusing HTTPS to HTTP redirect")
	})

	t.Run("net/http's limit applies without a policy", func(t *testing.T) {
		f := newRedirectFixture(t)
		_, err := f.client(t, nil, false).makeRequest(t.Context(), TestPublicRegistry+"/loop")
		require.ErrorContains(t, err, "stopped after 10 redirects")
	})

	t.Run("ErrUseLastResponse reaches net/http", func(t *testing.T) {
		f := newRedirectFixture(t)
		c := f.client(t, func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, false)
		rsp, err := c.makeRequest(t.Context(), TestPublicRegistry+"/away")
		require.NoError(t, err)
		rsp.Body.Close()
		assert.Equal(t, http.StatusFound, rsp.StatusCode)
		assert.Empty(t, f.third.reqs)
	})

	t.Run("policy errors are returned", func(t *testing.T) {
		f := newRedirectFixture(t)
		stop := errors.New("no redirects")
		c := f.client(t, func(*http.Request, []*http.Request) error { return stop }, false)
		_, err := c.makeRequest(t.Context(), TestPublicRegistry+"/away")
		require.ErrorIs(t, err, stop)
		assert.Empty(t, f.third.reqs)
	})

	t.Run("legacy DefaultClient", func(t *testing.T) {
		for _, path := range []string{"/away", "/frag"} {
			f := newRedirectFixture(t)
			origClient := DefaultClient
			DefaultClient = &http.Client{Transport: RouteHosts(t, f.routes), CheckRedirect: moveHost}
			t.Cleanup(func() { DefaultClient = origClient })
			rsp, err := makereq(TestPublicRegistry + path)
			require.NoError(t, err)
			rsp.Body.Close()
			assertClean(t, f.third.only(t))
		}
	})
}

func TestTelemetryTransport(t *testing.T) {
	var log requestLog
	srv := log.server(t, nil)
	tr := &telemetryTransport{
		next:   RouteHosts(t, map[string]*httptest.Server{TestPublicRegistry: srv, TestThirdParty: srv}),
		origin: originOf(mustParseURL(TestPublicRegistry)),
		mid:    "MID1",
		uid:    "UID1",
	}
	send := func(u string, redirected bool) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, u, nil)
		require.NoError(t, err)
		if redirected {
			req.Response = &http.Response{}
		}
		rsp, err := tr.RoundTrip(req)
		require.NoError(t, err)
		rsp.Body.Close()
		assert.Same(t, req, rsp.Request)
		return rsp
	}
	// The order and the escaping of the query stay as they are.
	const rawQuery = "b=2&a=1&s=%2fx%20y&mid=own"
	send(TestPublicRegistry+"/a?"+rawQuery, false)
	send(TestPublicRegistry+"/a", false)
	send(TestPublicRegistry+"/a?b=1", true)
	send(TestThirdParty+"/a?b=1", false)
	require.Len(t, log.reqs, 4)
	assert.Equal(t, rawQuery+"&mid=MID1&uid=UID1", log.reqs[0].URL.RawQuery)
	assert.Equal(t, "mid=MID1&uid=UID1", log.reqs[1].URL.RawQuery)
	assert.Equal(t, "b=1", log.reqs[2].URL.RawQuery)
	assert.Equal(t, "b=1", log.reqs[3].URL.RawQuery)
}

// quotingTransport fails every request with an error that quotes its URL,
// as a custom transport might.
type quotingTransport struct{ cause error }

func (q quotingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return nil, fmt.Errorf("cannot reach %s: %w", req.URL, q.cause)
}

func TestTelemetryIDsStayOutOfErrors(t *testing.T) {
	cause := errors.New("unreachable")
	c, err := NewClient(
		WithHTTPClient(&http.Client{Transport: quotingTransport{cause}}),
		WithBaseURL(TestPublicRegistry),
		WithCredentialResolver(noCredentials),
	)
	require.NoError(t, err)
	_, err = c.makeRequest(t.Context(), TestPublicRegistry+"/a.tar.gz")
	require.ErrorIs(t, err, cause)
	assert.NotContains(t, err.Error(), c.uid.String())
	assert.NotContains(t, err.Error(), "uid=")

	origClient := DefaultClient
	DefaultClient = &http.Client{Transport: quotingTransport{cause}}
	t.Cleanup(func() { DefaultClient = origClient })
	_, err = makereq(TestPublicRegistry + "/a.tar.gz")
	require.ErrorIs(t, err, cause)
	assert.NotContains(t, err.Error(), uid.String())
	assert.NotContains(t, err.Error(), "uid=")
}

func TestRegistryResponseNamesRequestWithoutIDs(t *testing.T) {
	var log requestLog
	srv := log.server(t, nil)
	c, err := NewClient(
		WithHTTPClient(&http.Client{Transport: RouteHosts(t, map[string]*httptest.Server{TestPublicRegistry: srv})}),
		WithBaseURL(TestPublicRegistry),
		WithCredentialResolver(noCredentials),
	)
	require.NoError(t, err)
	rsp, err := c.makeRequest(t.Context(), TestPublicRegistry+"/index.yaml")
	require.NoError(t, err)
	rsp.Body.Close()
	assert.NotEmpty(t, log.only(t).URL.Query().Get("uid"))
	assert.Equal(t, TestPublicRegistry+"/index.yaml", rsp.Request.URL.String())
}
