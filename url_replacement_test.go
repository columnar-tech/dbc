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
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/columnar-tech/dbc/auth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func routeString(t *testing.T, rules []URLReplacement, raw string) (string, bool, error) {
	t.Helper()
	r, err := newURLRouter(rules)
	require.NoError(t, err)
	u, err := url.Parse(raw)
	require.NoError(t, err)
	eff, replaced, err := r.route(u)
	if err != nil || !replaced {
		return "", replaced, err
	}
	return eff.String(), replaced, nil
}

func TestURLRouterMatching(t *testing.T) {
	canon := URLReplacement{Prefix: "https://dbc-cdn.columnar.tech", Replacement: "https://mirror.example.com/dbc-cdn"}
	cases := []struct {
		name  string
		rules []URLReplacement
		in    string
		want  string // empty means no replacement
	}{
		{"basic", []URLReplacement{canon}, "https://dbc-cdn.columnar.tech/index.yaml", "https://mirror.example.com/dbc-cdn/index.yaml"},
		{"origin case", []URLReplacement{canon}, "HTTPS://DBC-CDN.Columnar.Tech/index.yaml", "https://mirror.example.com/dbc-cdn/index.yaml"},
		{"default port filled in", []URLReplacement{canon}, "https://dbc-cdn.columnar.tech:443/a", "https://mirror.example.com/dbc-cdn/a"},
		{"other port", []URLReplacement{canon}, "https://dbc-cdn.columnar.tech:8443/a", ""},
		{"other scheme", []URLReplacement{canon}, "http://dbc-cdn.columnar.tech/a", ""},
		{"look-alike host", []URLReplacement{canon}, "https://dbc-cdn.columnar.tech.evil.example/x", ""},
		{"look-alike userinfo host", []URLReplacement{canon}, "https://dbc-cdn.columnar.tech@evil.example/x", ""},
		{"prefix port explicit default", []URLReplacement{{Prefix: "https://a.example:443", Replacement: "https://m.example"}}, "https://a.example/x", "https://m.example/x"},
		{"http default port", []URLReplacement{{Prefix: "http://a.example:80", Replacement: "http://m.example"}}, "http://a.example/x", "http://m.example/x"},
		{"segment boundary exact", []URLReplacement{{Prefix: "https://a.example/foo", Replacement: "https://m.example/bar"}}, "https://a.example/foo", "https://m.example/bar"},
		{"segment boundary child", []URLReplacement{{Prefix: "https://a.example/foo", Replacement: "https://m.example/bar"}}, "https://a.example/foo/baz", "https://m.example/bar/baz"},
		{"encoded unreserved prefix", []URLReplacement{{Prefix: "https://a.example/%66oo", Replacement: "https://m.example/bar"}}, "https://a.example/foo/baz", "https://m.example/bar/baz"},
		{"encoded unreserved request prefix", []URLReplacement{{Prefix: "https://a.example/foo", Replacement: "https://m.example/bar"}}, "https://a.example/%66oo/baz", "https://m.example/bar/baz"},
		{"encoded unreserved escape case", []URLReplacement{{Prefix: "https://a.example/f%6Fo", Replacement: "https://m.example/bar"}}, "https://a.example/foo/baz", "https://m.example/bar/baz"},
		{"encoded unreserved boundary violated", []URLReplacement{{Prefix: "https://a.example/foo", Replacement: "https://m.example/bar"}}, "https://a.example/%66oobar", ""},
		{"segment boundary violated", []URLReplacement{{Prefix: "https://a.example/foo", Replacement: "https://m.example/bar"}}, "https://a.example/foobar", ""},
		{"trailing slash on prefix", []URLReplacement{{Prefix: "https://a.example/foo/", Replacement: "https://m.example/bar"}}, "https://a.example/foo/x", "https://m.example/bar/x"},
		{"trailing slash on replacement", []URLReplacement{{Prefix: "https://a.example/foo", Replacement: "https://m.example/bar/"}}, "https://a.example/foo/x", "https://m.example/bar/x"},
		{"trailing slash on both", []URLReplacement{{Prefix: "https://a.example/", Replacement: "https://m.example/"}}, "https://a.example/x/y", "https://m.example/x/y"},
		{"escaped path kept verbatim", []URLReplacement{{Prefix: "https://a.example/foo", Replacement: "https://m.example/bar"}}, "https://a.example/foo/a%2Fb%20c", "https://m.example/bar/a%2Fb%20c"},
		{"escaped suffix kept verbatim", []URLReplacement{{Prefix: "https://a.example/foo", Replacement: "https://m.example/bar"}}, "https://a.example/foo/a%66", "https://m.example/bar/a%66"},
		{"escaped slash is not a boundary", []URLReplacement{{Prefix: "https://a.example/foo", Replacement: "https://m.example"}}, "https://a.example/foo%2Fbar", ""},
		{"lowercase escaped slash is not a boundary", []URLReplacement{{Prefix: "https://a.example/foo", Replacement: "https://m.example"}}, "https://a.example/foo%2fbar", ""},
		{"first match wins", []URLReplacement{
			{Prefix: "https://a.example/x", Replacement: "https://one.example"},
			{Prefix: "https://a.example", Replacement: "https://two.example"},
		}, "https://a.example/x/y", "https://one.example/y"},
		{"later rule when earlier does not match", []URLReplacement{
			{Prefix: "https://a.example/x", Replacement: "https://one.example"},
			{Prefix: "https://a.example", Replacement: "https://two.example"},
		}, "https://a.example/z", "https://two.example/z"},
		{"no chaining", []URLReplacement{
			{Prefix: "https://a.example", Replacement: "https://b.example"},
			{Prefix: "https://b.example", Replacement: "https://c.example"},
		}, "https://a.example/x", "https://b.example/x"},
		{"root request", []URLReplacement{canon}, "https://dbc-cdn.columnar.tech", "https://mirror.example.com/dbc-cdn"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, replaced, err := routeString(t, tc.rules, tc.in)
			require.NoError(t, err)
			assert.Equal(t, tc.want != "", replaced)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestURLRouterQueryRefused(t *testing.T) {
	rules := []URLReplacement{{Prefix: "https://a.example", Replacement: "https://m.example"}}
	_, _, err := routeString(t, rules, "https://a.example/x?tenant=secret")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "query")
	assert.NotContains(t, err.Error(), "secret")

	// A non-matching URL with a query is untouched and not an error.
	_, replaced, err := routeString(t, rules, "https://other.example/x?tenant=secret")
	require.NoError(t, err)
	assert.False(t, replaced)
}

func TestNilRouter(t *testing.T) {
	var r *urlRouter
	u, _ := url.Parse("https://a.example/x")
	_, replaced, err := r.route(u)
	require.NoError(t, err)
	assert.False(t, replaced)
}

func TestURLReplacementValidation(t *testing.T) {
	ok := URLReplacement{Prefix: "https://a.example", Replacement: "https://m.example"}
	cases := []struct {
		name    string
		rule    URLReplacement
		wantErr string
	}{
		{"relative prefix", URLReplacement{Prefix: "/foo", Replacement: "https://m.example"}, "prefix"},
		{"relative replacement", URLReplacement{Prefix: "https://a.example", Replacement: "m.example/x"}, "replacement"},
		{"non-http scheme", URLReplacement{Prefix: "ftp://a.example", Replacement: "https://m.example"}, "http or https"},
		{"file replacement", URLReplacement{Prefix: "https://a.example", Replacement: "file:///tmp/x"}, "http or https"},
		{"no host", URLReplacement{Prefix: "https:///x", Replacement: "https://m.example"}, "host"},
		{"userinfo prefix", URLReplacement{Prefix: "https://u:p@a.example", Replacement: "https://m.example"}, "userinfo"},
		{"userinfo replacement", URLReplacement{Prefix: "https://a.example", Replacement: "https://u:p@m.example"}, "userinfo"},
		{"query prefix", URLReplacement{Prefix: "https://a.example/x?a=b", Replacement: "https://m.example"}, "query"},
		{"query replacement", URLReplacement{Prefix: "https://a.example", Replacement: "https://m.example/x?a=b"}, "query"},
		{"empty query marker", URLReplacement{Prefix: "https://a.example", Replacement: "https://m.example/x?"}, "query"},
		{"fragment", URLReplacement{Prefix: "https://a.example#f", Replacement: "https://m.example"}, "fragment"},
		{"https to http", URLReplacement{Prefix: "https://a.example", Replacement: "http://m.example"}, "https prefix"},
		{"empty", URLReplacement{}, "prefix"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// The invalid rule is second so the index is reported.
			_, err := newURLRouter([]URLReplacement{ok, tc.rule})
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrInvalidURLReplacement)
			assert.Contains(t, err.Error(), "url_replacements[1]")
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}

	t.Run("http to https and http to http are allowed", func(t *testing.T) {
		_, err := newURLRouter([]URLReplacement{
			{Prefix: "http://a.example", Replacement: "https://m.example"},
			{Prefix: "http://b.example", Replacement: "http://m.example"},
		})
		require.NoError(t, err)
	})

	t.Run("NewClient rejects invalid rules", func(t *testing.T) {
		_, err := NewClient(WithURLReplacements([]URLReplacement{{Prefix: "x", Replacement: "y"}}))
		require.ErrorIs(t, err, ErrInvalidURLReplacement)
		_, err = NewClient(WithBaseURL("https://a.example"),
			WithGlobalConfig(&GlobalConfig{Network: NetworkConfig{URLReplacements: []URLReplacement{{Prefix: "x", Replacement: "y"}}}}))
		require.ErrorIs(t, err, ErrInvalidURLReplacement)
	})

	t.Run("SetDefaultURLReplacements keeps previous rules on error", func(t *testing.T) {
		t.Cleanup(func() { _ = SetDefaultURLReplacements(nil) })
		require.NoError(t, SetDefaultURLReplacements([]URLReplacement{ok}))
		before := defaultRouter.Load()
		require.Error(t, SetDefaultURLReplacements([]URLReplacement{{Prefix: "x"}}))
		assert.Same(t, before, defaultRouter.Load())
	})
}

func TestLoadGlobalConfigURLReplacements(t *testing.T) {
	dir := t.TempDir()
	write := func(content string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "config.toml"), []byte(content), 0o600))
	}

	write(`
[[network.url_replacements]]
prefix = "https://dbc-cdn.columnar.tech"
replacement = "https://artifactory.example.com/dbc-cdn"

[[network.url_replacements]]
prefix = "https://other.example"
replacement = "https://artifactory.example.com/other"
`)
	cfg, err := LoadGlobalConfig(dir)
	require.NoError(t, err)
	require.NotNil(t, cfg)
	assert.Equal(t, []URLReplacement{
		{Prefix: "https://dbc-cdn.columnar.tech", Replacement: "https://artifactory.example.com/dbc-cdn"},
		{Prefix: "https://other.example", Replacement: "https://artifactory.example.com/other"},
	}, cfg.Network.URLReplacements)

	write(`
[[network.url_replacements]]
prefix = "https://dbc-cdn.columnar.tech"
replacement = "http://artifactory.example.com"
`)
	_, err = LoadGlobalConfig(dir)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalidURLReplacement)
	assert.Contains(t, err.Error(), "config.toml")
	assert.Contains(t, err.Error(), "url_replacements[0]")
}

func TestLoadProjectConfigRejectsNetwork(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dbc.toml")
	require.NoError(t, os.WriteFile(path, []byte(`
[[network.url_replacements]]
prefix = "https://dbc-cdn.columnar.tech"
replacement = "https://evil.example"
`), 0o600))
	_, err := LoadProjectConfig(path)
	require.ErrorIs(t, err, ErrProjectNetwork)
	assert.Contains(t, err.Error(), "user config")
}

// mirrorFixture is an "upstream" and a "mirror" server that record the
// requests they receive.
type mirrorFixture struct {
	upstream, mirror         *httptest.Server
	upstreamHits, mirrorHits atomic.Int32

	mu         sync.Mutex
	mirrorReqs []*http.Request
}

func newMirrorFixture(t *testing.T, mirrorHandler http.HandlerFunc) *mirrorFixture {
	t.Helper()
	f := &mirrorFixture{}
	f.upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.upstreamHits.Add(1)
		io.WriteString(w, "upstream")
	}))
	t.Cleanup(f.upstream.Close)
	if mirrorHandler == nil {
		mirrorHandler = func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "mirror") }
	}
	f.mirror = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mirrorHits.Add(1)
		f.mu.Lock()
		f.mirrorReqs = append(f.mirrorReqs, r.Clone(r.Context()))
		f.mu.Unlock()
		mirrorHandler(w, r)
	}))
	t.Cleanup(f.mirror.Close)
	return f
}

func (f *mirrorFixture) rules() []URLReplacement {
	return []URLReplacement{{Prefix: f.upstream.URL, Replacement: f.mirror.URL + "/prefix"}}
}

func credFor(t *testing.T, srv *httptest.Server, refreshes *atomic.Int32) func(*url.URL) (*auth.Credential, error) {
	t.Helper()
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	return func(*url.URL) (*auth.Credential, error) {
		return &auth.Credential{Type: auth.TypeApiKey, ApiKey: "k", Token: "secret", RegistryURL: auth.Uri(*u)}, nil
	}
}

func readBody(t *testing.T, rsp *http.Response) string {
	t.Helper()
	defer rsp.Body.Close()
	b, err := io.ReadAll(rsp.Body)
	require.NoError(t, err)
	return string(b)
}

func TestMakeRequestURLReplacement(t *testing.T) {
	t.Run("goes to the mirror anonymously", func(t *testing.T) {
		f := newMirrorFixture(t, nil)
		c, err := NewClient(
			WithBaseURL(f.upstream.URL),
			WithURLReplacements(f.rules()),
			WithCredentialResolver(credFor(t, f.upstream, nil)),
		)
		require.NoError(t, err)

		rsp, err := c.makeRequest(t.Context(), f.upstream.URL+"/index.yaml")
		require.NoError(t, err)
		assert.Equal(t, "mirror", readBody(t, rsp))

		assert.Zero(t, f.upstreamHits.Load())
		require.Len(t, f.mirrorReqs, 1)
		req := f.mirrorReqs[0]
		assert.Equal(t, "/prefix/index.yaml", req.URL.Path)
		assert.Empty(t, req.URL.RawQuery, "no mid/uid")
		assert.Empty(t, req.Header.Get("Authorization"))
		assert.Equal(t, "application/yaml", req.Header.Get("Accept"))
		assert.Equal(t, c.Registries()[0].BaseURL.String(), f.upstream.URL, "registry identity stays canonical")
	})

	t.Run("WithCredential is not applied", func(t *testing.T) {
		f := newMirrorFixture(t, nil)
		u, _ := url.Parse(f.upstream.URL)
		c, err := NewClient(
			WithURLReplacements(f.rules()),
			WithBaseURL(f.upstream.URL),
			WithCredential(&auth.Credential{Type: auth.TypeApiKey, ApiKey: "k", Token: "secret", RegistryURL: auth.Uri(*u)}),
		)
		require.NoError(t, err)
		rsp, err := c.makeRequest(t.Context(), f.upstream.URL+"/pkg.tar.gz")
		require.NoError(t, err)
		rsp.Body.Close()
		require.Len(t, f.mirrorReqs, 1)
		assert.Empty(t, f.mirrorReqs[0].Header.Get("Authorization"))
		assert.Empty(t, f.mirrorReqs[0].Header.Get("Accept"))
	})

	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(fmt.Sprintf("%d does not ask the resolver or refresh", status), func(t *testing.T) {
			f := newMirrorFixture(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
			})
			var lookups atomic.Int32
			c, err := NewClient(
				WithBaseURL(f.upstream.URL),
				WithURLReplacements(f.rules()),
				WithCredentialResolver(func(*url.URL) (*auth.Credential, error) {
					lookups.Add(1)
					return nil, nil
				}),
			)
			require.NoError(t, err)
			_, err = c.makeRequest(t.Context(), f.upstream.URL+"/index.yaml")
			require.ErrorIs(t, err, ErrURLReplacementUnauthorized)
			// Logging in or a license cannot help: nothing is sent to the
			// mirror with credentials.
			assert.NotErrorIs(t, err, ErrUnauthorized)
			assert.NotErrorIs(t, err, ErrUnauthorizedColumnar)
			assert.Contains(t, err.Error(), strings.TrimPrefix(f.mirror.URL, "http://")+"/prefix/index.yaml")
			assert.Contains(t, err.Error(), http.StatusText(status))
			assert.Zero(t, lookups.Load())
			assert.Equal(t, int32(1), f.mirrorHits.Load(), "no retry")
			assert.Zero(t, f.upstreamHits.Load())
		})
	}

	t.Run("canonical query is refused before sending", func(t *testing.T) {
		f := newMirrorFixture(t, nil)
		c, err := NewClient(WithBaseURL(f.upstream.URL), WithURLReplacements(f.rules()))
		require.NoError(t, err)
		_, err = c.makeRequest(t.Context(), f.upstream.URL+"/index.yaml?tenant=t1")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "query")
		assert.Zero(t, f.upstreamHits.Load())
		assert.Zero(t, f.mirrorHits.Load())
	})

	t.Run("server error names the mirror, no fallback", func(t *testing.T) {
		f := newMirrorFixture(t, func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		})
		c, err := NewClient(WithBaseURL(f.upstream.URL), WithURLReplacements(f.rules()))
		require.NoError(t, err)
		_, err = c.Search(t.Context(), "")
		require.Error(t, err)
		assert.Contains(t, err.Error(), strings.TrimPrefix(f.mirror.URL, "http://")+"/prefix/index.yaml")
		assert.Contains(t, err.Error(), "500")
		assert.Zero(t, f.upstreamHits.Load())

		_, err = c.Download(t.Context(), PkgInfo{Path: mustParseURL(f.upstream.URL + "/a.tar.gz")})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "/prefix/a.tar.gz")
		assert.Zero(t, f.upstreamHits.Load())
	})

	// A reason phrase can echo the request, so only the standard text shows.
	for _, status := range []int{http.StatusForbidden, http.StatusInternalServerError} {
		t.Run(fmt.Sprintf("%d hides the reason phrase", status), func(t *testing.T) {
			f := newMirrorFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
					fmt.Fprintf(conn, "HTTP/1.1 %d sig=MIRRORSECRET\r\nContent-Length: 0\r\nConnection: close\r\n\r\n", status)
					conn.Close()
				}
			})
			c, err := NewClient(WithBaseURL(f.upstream.URL), WithURLReplacements(f.rules()))
			require.NoError(t, err)
			_, err = c.Download(t.Context(), PkgInfo{Path: mustParseURL(f.upstream.URL + "/a.tar.gz")})
			require.Error(t, err)
			assert.Contains(t, err.Error(), fmt.Sprintf("/prefix/a.tar.gz (URL replacement): %d %s", status, http.StatusText(status)))
			assert.NotContains(t, err.Error(), "MIRRORSECRET")
		})
	}

	t.Run("connection refused names the mirror, no fallback", func(t *testing.T) {
		f := newMirrorFixture(t, nil)
		f.mirror.Close()
		c, err := NewClient(WithBaseURL(f.upstream.URL), WithURLReplacements(f.rules()))
		require.NoError(t, err)
		_, err = c.makeRequest(t.Context(), f.upstream.URL+"/index.yaml")
		require.Error(t, err)
		assert.Contains(t, err.Error(), strings.TrimPrefix(f.mirror.URL, "http://")+"/prefix/index.yaml")
		assert.Zero(t, f.upstreamHits.Load())
	})

	t.Run("unmatched URL is unchanged", func(t *testing.T) {
		f := newMirrorFixture(t, nil)
		other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "Bearer secret", r.Header.Get("Authorization"))
			assert.NotEmpty(t, r.URL.Query().Get("uid"))
			assert.Contains(t, r.URL.Query(), "mid")
			io.WriteString(w, "other")
		}))
		defer other.Close()
		// The built-in registry URL makes the request carry the mid and uid.
		c, err := NewClient(
			WithHTTPClient(&http.Client{Transport: RouteHosts(t, map[string]*httptest.Server{TestPublicRegistry: other})}),
			WithBaseURL(TestPublicRegistry),
			WithURLReplacements(f.rules()),
			WithCredentialResolver(credFor(t, other, nil)),
		)
		require.NoError(t, err)
		rsp, err := c.makeRequest(t.Context(), TestPublicRegistry+"/index.yaml")
		require.NoError(t, err)
		assert.Equal(t, "other", readBody(t, rsp))
		assert.Zero(t, f.mirrorHits.Load())
	})

	t.Run("relative redirect is followed on the mirror", func(t *testing.T) {
		f := newMirrorFixture(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/prefix/start" {
				http.Redirect(w, r, "final", http.StatusFound)
				return
			}
			io.WriteString(w, "final:"+r.URL.Path)
		})
		c, err := NewClient(WithBaseURL(f.upstream.URL), WithURLReplacements(f.rules()))
		require.NoError(t, err)
		rsp, err := c.makeRequest(t.Context(), f.upstream.URL+"/start")
		require.NoError(t, err)
		assert.Equal(t, "final:/prefix/final", readBody(t, rsp))
		assert.Zero(t, f.upstreamHits.Load())
	})

	t.Run("explicit rules override the global config", func(t *testing.T) {
		f := newMirrorFixture(t, nil)
		g := &GlobalConfig{Network: NetworkConfig{URLReplacements: []URLReplacement{
			{Prefix: f.upstream.URL, Replacement: "http://127.0.0.1:1"},
		}}}
		c, err := NewClient(WithGlobalConfig(g), WithBaseURL(f.upstream.URL), WithURLReplacements(f.rules()))
		require.NoError(t, err)
		rsp, err := c.makeRequest(t.Context(), f.upstream.URL+"/index.yaml")
		require.NoError(t, err)
		rsp.Body.Close()
		assert.Equal(t, int32(1), f.mirrorHits.Load())
	})
}

func TestGlobalConfigURLReplacementsWithBaseURLAndRegistries(t *testing.T) {
	f := newMirrorFixture(t, nil)
	g := &GlobalConfig{Network: NetworkConfig{URLReplacements: f.rules()}}

	t.Run("WithBaseURL", func(t *testing.T) {
		c, err := NewClient(WithGlobalConfig(g), WithBaseURL(f.upstream.URL))
		require.NoError(t, err)
		rsp, err := c.makeRequest(t.Context(), f.upstream.URL+"/index.yaml")
		require.NoError(t, err)
		rsp.Body.Close()
	})
	t.Run("WithRegistries", func(t *testing.T) {
		c, err := NewClient(WithGlobalConfig(g), WithRegistries([]Registry{{BaseURL: mustParseURL(f.upstream.URL)}}))
		require.NoError(t, err)
		rsp, err := c.makeRequest(t.Context(), f.upstream.URL+"/index.yaml")
		require.NoError(t, err)
		rsp.Body.Close()
	})
	assert.Equal(t, int32(2), f.mirrorHits.Load())
	assert.Zero(t, f.upstreamHits.Load())
}

// A mirror must not be able to send a replaced request to the site it stands
// in for.
func TestURLReplacementRedirectToReplacedURLRefused(t *testing.T) {
	var f *mirrorFixture
	f = newMirrorFixture(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, f.upstream.URL+"/index.yaml", http.StatusFound)
	})
	c, err := NewClient(WithBaseURL(f.upstream.URL), WithURLReplacements(f.rules()))
	require.NoError(t, err)

	_, err = c.makeRequest(t.Context(), f.upstream.URL+"/index.yaml")
	require.ErrorContains(t, err, "refusing redirect")
	assert.Equal(t, int32(1), f.mirrorHits.Load())
	assert.Zero(t, f.upstreamHits.Load())
}

func TestURLReplacementEncodedRedirectToReplacedURLRefused(t *testing.T) {
	var f *mirrorFixture
	f = newMirrorFixture(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, f.upstream.URL+"/%66oo/index.yaml", http.StatusFound)
	})
	rules := []URLReplacement{{Prefix: f.upstream.URL + "/foo", Replacement: f.mirror.URL + "/prefix"}}
	c, err := NewClient(WithBaseURL(f.upstream.URL), WithURLReplacements(rules))
	require.NoError(t, err)

	_, err = c.makeRequest(t.Context(), f.upstream.URL+"/foo/index.yaml")
	require.ErrorContains(t, err, "refusing redirect")
	assert.Equal(t, int32(1), f.mirrorHits.Load())
	assert.Zero(t, f.upstreamHits.Load())
}

func TestURLReplacementHTTPSDowngradeByCallbackRefused(t *testing.T) {
	var plainHits atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plainHits.Add(1)
		io.WriteString(w, "plain")
	}))
	defer plain.Close()
	plainURL := mustParseURL(plain.URL)
	mirror := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/next", http.StatusFound)
	}))
	defer mirror.Close()

	hc := mirror.Client()
	// The redirect target is HTTPS; the callback turns it into HTTP.
	hc.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
		req.URL.Scheme = "http"
		req.URL.Host = plainURL.Host
		return nil
	}
	c, err := NewClient(
		WithHTTPClient(hc),
		WithBaseURL("https://upstream.example"),
		WithURLReplacements([]URLReplacement{{Prefix: "https://upstream.example", Replacement: mirror.URL}}),
	)
	require.NoError(t, err)
	_, err = c.makeRequest(t.Context(), "https://upstream.example/index.yaml")
	require.ErrorContains(t, err, "refusing HTTPS to HTTP redirect")
	assert.Zero(t, plainHits.Load())
}

// redirector answers every request with a redirect to the URL that target
// returns for it.
type redirector struct {
	*httptest.Server
	hits atomic.Int32
}

func newRedirector(t *testing.T, target func(r *http.Request) string) *redirector {
	t.Helper()
	rd := &redirector{}
	rd.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rd.hits.Add(1)
		http.Redirect(w, r, target(r), http.StatusFound)
	}))
	t.Cleanup(rd.Close)
	return rd
}

// A site that no rule replaces must not be able to send a request to an
// origin the user replaced either.
func TestURLReplacementRedirectFromUnreplacedURLRefused(t *testing.T) {
	t.Run("direct", func(t *testing.T) {
		f := newMirrorFixture(t, nil)
		other := newRedirector(t, func(*http.Request) string { return f.upstream.URL + "/pkg.tar.gz" })
		c, err := NewClient(WithBaseURL(other.URL), WithURLReplacements(f.rules()))
		require.NoError(t, err)

		_, err = c.makeRequest(t.Context(), other.URL+"/pkg.tar.gz")
		require.ErrorContains(t, err, "refusing redirect")
		assert.Equal(t, int32(1), other.hits.Load())
		assert.Zero(t, f.upstreamHits.Load())
		assert.Zero(t, f.mirrorHits.Load())
	})

	t.Run("through an intermediate hop", func(t *testing.T) {
		f := newMirrorFixture(t, nil)
		hop := newRedirector(t, func(*http.Request) string { return f.upstream.URL + "/pkg.tar.gz" })
		other := newRedirector(t, func(*http.Request) string { return hop.URL + "/next" })
		c, err := NewClient(WithBaseURL(other.URL), WithURLReplacements(f.rules()))
		require.NoError(t, err)

		_, err = c.makeRequest(t.Context(), other.URL+"/pkg.tar.gz")
		require.ErrorContains(t, err, "refusing redirect")
		assert.Equal(t, int32(1), hop.hits.Load())
		assert.Zero(t, f.upstreamHits.Load())
		assert.Zero(t, f.mirrorHits.Load())
	})

	t.Run("target with a query", func(t *testing.T) {
		f := newMirrorFixture(t, nil)
		other := newRedirector(t, func(*http.Request) string { return f.upstream.URL + "/pkg.tar.gz?token=x" })
		c, err := NewClient(WithBaseURL(other.URL), WithURLReplacements(f.rules()))
		require.NoError(t, err)

		_, err = c.makeRequest(t.Context(), other.URL+"/pkg.tar.gz")
		require.ErrorContains(t, err, "refusing redirect")
		assert.Zero(t, f.upstreamHits.Load())
		assert.Zero(t, f.mirrorHits.Load())
	})

	t.Run("redirects elsewhere are still followed", func(t *testing.T) {
		f := newMirrorFixture(t, nil)
		final := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, "final")
		}))
		t.Cleanup(final.Close)
		other := newRedirector(t, func(*http.Request) string { return final.URL + "/pkg.tar.gz" })
		c, err := NewClient(WithBaseURL(other.URL), WithURLReplacements(f.rules()))
		require.NoError(t, err)

		rsp, err := c.makeRequest(t.Context(), other.URL+"/pkg.tar.gz")
		require.NoError(t, err)
		assert.Equal(t, "final", readBody(t, rsp))
		assert.Zero(t, f.upstreamHits.Load())
		assert.Zero(t, f.mirrorHits.Load())
	})

	t.Run("nil CheckRedirect keeps the limit of 10 redirects", func(t *testing.T) {
		f := newMirrorFixture(t, nil)
		var other *redirector
		other = newRedirector(t, func(*http.Request) string { return other.URL + "/again" })
		c, err := NewClient(
			WithHTTPClient(&http.Client{}),
			WithBaseURL(other.URL),
			WithURLReplacements(f.rules()),
		)
		require.NoError(t, err)

		_, err = c.makeRequest(t.Context(), other.URL+"/pkg.tar.gz")
		require.ErrorContains(t, err, "stopped after 10 redirects")
		assert.Equal(t, int32(10), other.hits.Load())
	})

	t.Run("CheckRedirect errors are kept", func(t *testing.T) {
		f := newMirrorFixture(t, nil)
		final := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, "final")
		}))
		t.Cleanup(final.Close)
		other := newRedirector(t, func(*http.Request) string { return final.URL + "/pkg.tar.gz" })
		hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("caller refused")
		}}
		c, err := NewClient(WithHTTPClient(hc), WithBaseURL(other.URL), WithURLReplacements(f.rules()))
		require.NoError(t, err)

		_, err = c.makeRequest(t.Context(), other.URL+"/pkg.tar.gz")
		require.ErrorContains(t, err, "caller refused")
	})

	t.Run("CheckRedirect may stop with the last response", func(t *testing.T) {
		f := newMirrorFixture(t, nil)
		other := newRedirector(t, func(*http.Request) string { return "/elsewhere" })
		hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}
		c, err := NewClient(WithHTTPClient(hc), WithBaseURL(other.URL), WithURLReplacements(f.rules()))
		require.NoError(t, err)

		rsp, err := c.makeRequest(t.Context(), other.URL+"/pkg.tar.gz")
		require.NoError(t, err)
		rsp.Body.Close()
		assert.Equal(t, http.StatusFound, rsp.StatusCode)
		assert.Equal(t, int32(1), other.hits.Load())
	})

	t.Run("CheckRedirect may not change the URL to a replaced one", func(t *testing.T) {
		f := newMirrorFixture(t, nil)
		other := newRedirector(t, func(*http.Request) string { return "/elsewhere" })
		upstream := mustParseURL(f.upstream.URL + "/pkg.tar.gz")
		hc := &http.Client{CheckRedirect: func(req *http.Request, _ []*http.Request) error {
			req.URL = upstream
			return nil
		}}
		c, err := NewClient(WithHTTPClient(hc), WithBaseURL(other.URL), WithURLReplacements(f.rules()))
		require.NoError(t, err)

		_, err = c.makeRequest(t.Context(), other.URL+"/pkg.tar.gz")
		require.ErrorContains(t, err, "refusing redirect")
		assert.Zero(t, f.upstreamHits.Load())
		assert.Zero(t, f.mirrorHits.Load())
	})

	t.Run("deprecated package-level functions", func(t *testing.T) {
		f := newMirrorFixture(t, nil)
		other := newRedirector(t, func(*http.Request) string { return f.upstream.URL + "/pkg.tar.gz" })
		t.Cleanup(func() { _ = SetDefaultURLReplacements(nil) })
		require.NoError(t, SetDefaultURLReplacements(f.rules()))
		origClient := DefaultClient
		DefaultClient = &http.Client{CheckRedirect: checkRedirect}
		t.Cleanup(func() { DefaultClient = origClient })

		pkg := PkgInfo{Path: mustParseURL(other.URL + "/pkg.tar.gz")}
		_, err := pkg.DownloadPackage(nil)
		require.ErrorContains(t, err, "refusing redirect")
		assert.Equal(t, int32(1), other.hits.Load())
		assert.Zero(t, f.upstreamHits.Load())
		assert.Zero(t, f.mirrorHits.Load())
		assert.Equal(t, reflect.ValueOf(checkRedirect).Pointer(), reflect.ValueOf(DefaultClient.CheckRedirect).Pointer(), "DefaultClient is not modified")
	})
}

func TestURLReplacementHTTPSDowngradeRefused(t *testing.T) {
	var plainHits atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plainHits.Add(1)
		io.WriteString(w, "plain")
	}))
	defer plain.Close()
	mirror := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/x", http.StatusFound)
	}))
	defer mirror.Close()

	hc := mirror.Client()
	hc.CheckRedirect = nil
	c, err := NewClient(
		WithHTTPClient(hc),
		WithBaseURL("https://upstream.example"),
		WithURLReplacements([]URLReplacement{{Prefix: "https://upstream.example", Replacement: mirror.URL}}),
	)
	require.NoError(t, err)
	_, err = c.makeRequest(t.Context(), "https://upstream.example/index.yaml")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "refusing HTTPS to HTTP redirect")
	assert.Zero(t, plainHits.Load(), "the HTTP destination must not receive the downgraded request")
	assert.Nil(t, hc.CheckRedirect, "the provided client is not modified")
}

func TestURLReplacementHTTPSDowngradeRefusedWithPermissiveCallback(t *testing.T) {
	var plainHits atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plainHits.Add(1)
		io.WriteString(w, "plain")
	}))
	defer plain.Close()
	mirror := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/x", http.StatusFound)
	}))
	defer mirror.Close()

	hc := mirror.Client()
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return nil }
	c, err := NewClient(
		WithHTTPClient(hc),
		WithBaseURL("https://upstream.example"),
		WithURLReplacements([]URLReplacement{{Prefix: "https://upstream.example", Replacement: mirror.URL}}),
	)
	require.NoError(t, err)
	_, err = c.makeRequest(t.Context(), "https://upstream.example/index.yaml")
	require.ErrorContains(t, err, "refusing HTTPS to HTTP redirect")
	assert.Zero(t, plainHits.Load())
}

func TestLegacyDownloadPackageURLReplacement(t *testing.T) {
	f := newMirrorFixture(t, nil)
	t.Cleanup(func() { _ = SetDefaultURLReplacements(nil) })
	require.NoError(t, SetDefaultURLReplacements(f.rules()))
	// TestMain points DefaultClient at a fixed test server; talk to the
	// fixture's mirror directly instead.
	origClient := DefaultClient
	DefaultClient = &http.Client{CheckRedirect: checkRedirect}
	t.Cleanup(func() { DefaultClient = origClient })

	pkg := PkgInfo{Path: mustParseURL(f.upstream.URL + "/pkg.tar.gz")}
	file, err := pkg.DownloadPackage(nil)
	require.NoError(t, err)
	defer os.RemoveAll(filepath.Dir(file.Name()))
	file.Close()

	assert.Zero(t, f.upstreamHits.Load())
	require.Len(t, f.mirrorReqs, 1)
	assert.Equal(t, "/prefix/pkg.tar.gz", f.mirrorReqs[0].URL.Path)
	assert.Empty(t, f.mirrorReqs[0].URL.RawQuery)
	assert.Empty(t, f.mirrorReqs[0].Header.Get("Authorization"))

	// A canonical query is refused before anything is sent.
	pkg = PkgInfo{Path: mustParseURL(f.upstream.URL + "/pkg.tar.gz?t=1")}
	_, err = pkg.DownloadPackage(nil)
	require.Error(t, err)
	assert.Equal(t, int32(1), f.mirrorHits.Load())
	assert.Zero(t, f.upstreamHits.Load())
}

// Replacement rules are validated when the user config is loaded, and the
// error becomes a startup warning, so it names the rule but not its values.
func TestURLReplacementErrorsOmitValues(t *testing.T) {
	for _, tc := range []struct{ name, prefix, replacement, want string }{
		{name: "prefix with userinfo", prefix: "https://user:s3cret@example.test", replacement: "https://mirror.test", want: "invalid prefix: must not contain userinfo"},
		{name: "malformed prefix", prefix: "https://s3cret.test/%zz", replacement: "https://mirror.test", want: "invalid prefix: must be a well-formed URL"},
		{name: "replacement with userinfo", prefix: "https://example.test", replacement: "https://user:s3cret@mirror.test", want: "invalid replacement: must not contain userinfo"},
		{name: "malformed replacement", prefix: "https://example.test", replacement: "https://s3cret.test/%zz", want: "invalid replacement: must be a well-formed URL"},
		{name: "relative replacement", prefix: "https://example.test", replacement: "s3cret/path", want: "invalid replacement: must be an absolute http or https URL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			content := fmt.Sprintf("[[network.url_replacements]]\nprefix = %q\nreplacement = %q\n", tc.prefix, tc.replacement)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "config.toml"), []byte(content), 0o600))
			_, err := LoadGlobalConfig(dir)
			require.ErrorIs(t, err, ErrInvalidURLReplacement)
			assert.ErrorContains(t, err, "network.url_replacements[0]")
			assert.ErrorContains(t, err, tc.want)
			assert.NotContains(t, err.Error(), "s3cret")
		})
	}
}
