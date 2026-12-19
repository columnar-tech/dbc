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
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc/auth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testDriverAt returns a driver of the registry at base with one version,
// whose linux_amd64 package has the given index URL ("" for none, so the
// URL is derived from the driver path).
func testDriverAt(t *testing.T, base, pkgURL string) Driver {
	t.Helper()
	u, err := url.Parse(base)
	require.NoError(t, err)
	return Driver{
		Title:    "Test Driver",
		Path:     "d",
		Registry: &Registry{BaseURL: u},
		PkgInfo: []pkginfo{{
			Version:  semver.MustParse("1.0.0"),
			Packages: []pkgEntry{{PlatformTuple: "linux_amd64", URL: pkgURL}},
		}},
	}
}

func testPackageAt(t *testing.T, base, pkgURL string) PkgInfo {
	t.Helper()
	pkg, err := testDriverAt(t, base, pkgURL).GetPackage(semver.MustParse("1.0.0"), "linux_amd64", false)
	require.NoError(t, err)
	return pkg
}

// A registry base URL with an empty path, like the default
// https://dbc-cdn.columnar.tech, must still give package URLs a rooted path:
// URL.JoinPath on an empty path returns one without a leading slash.
func TestPackageURLPathIsRooted(t *testing.T) {
	for _, tc := range []struct{ base, pkgURL, wantPath, wantURL string }{
		{"https://dbc-cdn.columnar.tech", "", "/d/1.0.0/d_linux_amd64-1.0.0.tar.gz", "https://dbc-cdn.columnar.tech/d/1.0.0/d_linux_amd64-1.0.0.tar.gz"},
		{"https://dbc-cdn.columnar.tech", "d/1.0.0/pkg.tar.gz", "/d/1.0.0/pkg.tar.gz", "https://dbc-cdn.columnar.tech/d/1.0.0/pkg.tar.gz"},
		{"https://dbc-cdn.columnar.tech/", "d/1.0.0/pkg.tar.gz", "/d/1.0.0/pkg.tar.gz", "https://dbc-cdn.columnar.tech/d/1.0.0/pkg.tar.gz"},
		{"https://r.example.com/sub?t=1", "", "/sub/d/1.0.0/d_linux_amd64-1.0.0.tar.gz", "https://r.example.com/sub/d/1.0.0/d_linux_amd64-1.0.0.tar.gz?t=1"},
		{"https://r.example.com", "https://cdn.example.com/x.tar.gz", "/x.tar.gz", "https://cdn.example.com/x.tar.gz"},
	} {
		t.Run(tc.base+" "+tc.pkgURL, func(t *testing.T) {
			d := testDriverAt(t, tc.base, tc.pkgURL)
			before := *d.Registry.BaseURL
			pkg, err := d.GetPackage(semver.MustParse("1.0.0"), "linux_amd64", false)
			require.NoError(t, err)
			assert.Equal(t, tc.wantPath, pkg.Path.EscapedPath())
			assert.Equal(t, tc.wantURL, pkg.Path.String())
			assert.Equal(t, before, *d.Registry.BaseURL, "the registry URL is not changed")
		})
	}
}

// Every error that names a package URL from a registry with an empty base
// path separates the host from the path.
func TestPackageURLErrorsFromEmptyBasePath(t *testing.T) {
	const file = "/d/1.0.0/d_linux_amd64-1.0.0.tar.gz"
	noCreds := WithCredentialResolver(func(*url.URL) (*auth.Credential, error) { return nil, nil })
	serve := func(t *testing.T, status int) *httptest.Server {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	hostOf := func(srv *httptest.Server) string { return strings.TrimPrefix(srv.URL, "http://") }

	t.Run("Download status", func(t *testing.T) {
		srv := serve(t, http.StatusNotFound)
		c, err := NewClient(WithBaseURL(srv.URL), noCreds)
		require.NoError(t, err)
		_, err = c.Download(t.Context(), testPackageAt(t, srv.URL, ""))
		assert.EqualError(t, err, "failed to download "+hostOf(srv)+file+": 404 Not Found")
	})

	t.Run("Download unauthorized", func(t *testing.T) {
		srv := serve(t, http.StatusUnauthorized)
		c, err := NewClient(WithBaseURL(srv.URL), noCreds)
		require.NoError(t, err)
		_, err = c.Download(t.Context(), testPackageAt(t, srv.URL, ""))
		where := hostOf(srv) + file
		assert.EqualError(t, err, "failed to download "+where+": "+where+": "+ErrUnauthorized.Error())
	})

	t.Run("legacy DownloadPackage unauthorized", func(t *testing.T) {
		srv := serve(t, http.StatusUnauthorized)
		// TestMain points DefaultClient at a fixed test server.
		origClient := DefaultClient
		DefaultClient = &http.Client{}
		t.Cleanup(func() { DefaultClient = origClient })
		_, err := testPackageAt(t, srv.URL, "").DownloadPackage(nil)
		require.ErrorIs(t, err, ErrUnauthorized)
		assert.Contains(t, err.Error(), hostOf(srv)+file+": "+ErrUnauthorized.Error())
	})

	t.Run("OpenAnonymous status", func(t *testing.T) {
		srv := serve(t, http.StatusNotFound)
		c, err := NewClient()
		require.NoError(t, err)
		_, _, err = c.OpenAnonymous(t.Context(), testPackageAt(t, srv.URL, "").Path)
		require.Error(t, err)
		assert.Contains(t, err.Error(), hostOf(srv)+file+": 404 Not Found")
	})

	notFoundMirror := func(t *testing.T) *mirrorFixture {
		t.Helper()
		return newMirrorFixture(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		})
	}

	t.Run("OpenAnonymous through a URL replacement", func(t *testing.T) {
		f := notFoundMirror(t)
		c, err := NewClient(WithURLReplacements(f.rules()))
		require.NoError(t, err)
		_, _, err = c.OpenAnonymous(t.Context(), testPackageAt(t, f.upstream.URL, "").Path)
		// The request goes to the mirror, but the error names the requested
		// URL.
		assert.Zero(t, f.upstreamHits.Load())
		require.Len(t, f.mirrorReqs, 1)
		assert.Equal(t, "/prefix"+file, f.mirrorReqs[0].URL.Path)
		assert.EqualError(t, err, "request to "+hostOf(f.upstream)+file+": 404 Not Found")
	})

	t.Run("Download through a URL replacement", func(t *testing.T) {
		f := notFoundMirror(t)
		c, err := NewClient(WithBaseURL(f.upstream.URL), WithURLReplacements(f.rules()), noCreds)
		require.NoError(t, err)
		_, err = c.Download(t.Context(), testPackageAt(t, f.upstream.URL, ""))
		// anonymousGet names the mirror URL that it requested.
		assert.Zero(t, f.upstreamHits.Load())
		require.Len(t, f.mirrorReqs, 1)
		assert.EqualError(t, err, "failed to download "+hostOf(f.upstream)+file+
			": request to "+hostOf(f.mirror)+"/prefix"+file+" (URL replacement): 404 Not Found")
	})
}

// A package from a registry with an empty base path is fetched from the
// mirror that replaces the registry, not from the registry itself.
func TestPackageFromEmptyBasePathUsesURLReplacement(t *testing.T) {
	f := newMirrorFixture(t, nil)
	c, err := NewClient(WithURLReplacements(f.rules()))
	require.NoError(t, err)
	body, _, err := c.OpenAnonymous(context.Background(), testPackageAt(t, f.upstream.URL, "").Path)
	require.NoError(t, err)
	body.Close()
	assert.Zero(t, f.upstreamHits.Load())
	require.Len(t, f.mirrorReqs, 1)
	assert.Equal(t, "/prefix/d/1.0.0/d_linux_amd64-1.0.0.tar.gz", f.mirrorReqs[0].URL.Path)

	// The legacy download routes through the default replacements too.
	t.Cleanup(func() { _ = SetDefaultURLReplacements(nil) })
	require.NoError(t, SetDefaultURLReplacements(f.rules()))
	origClient := DefaultClient
	DefaultClient = &http.Client{CheckRedirect: checkRedirect}
	t.Cleanup(func() { DefaultClient = origClient })
	file, err := testPackageAt(t, f.upstream.URL, "").DownloadPackage(nil)
	require.NoError(t, err)
	file.Close()
	t.Cleanup(func() { os.RemoveAll(filepath.Dir(file.Name())) })
	assert.Zero(t, f.upstreamHits.Load())
	assert.Len(t, f.mirrorReqs, 2)
}
