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
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDownloadPackageErrorsSayOnce checks that every error of
// PkgInfo.DownloadPackage says once, at the start, that the download failed,
// and names the cause after it.
func TestDownloadPackageErrorsSayOnce(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/short.tar.gz":
			// Declares more than it sends.
			w.Header().Set("Content-Length", "100")
			_, _ = io.WriteString(w, "x")
		case "/ok.tar.gz":
			_, _ = io.WriteString(w, "x")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	// TestMain points DefaultClient at a fake transport; reach the servers.
	origClient := DefaultClient
	DefaultClient = &http.Client{}
	t.Cleanup(func() { DefaultClient = origClient })

	pkg := func(t *testing.T, raw string) PkgInfo {
		u, err := url.Parse(raw)
		require.NoError(t, err)
		return PkgInfo{Driver: Driver{Title: "foo"}, Path: u}
	}
	for _, tc := range []struct {
		name  string
		pkg   func(t *testing.T) PkgInfo
		cause string
	}{
		{"no_url", func(t *testing.T) PkgInfo { return PkgInfo{Driver: Driver{Title: "foo"}} }, "no url set"},
		{"request", func(t *testing.T) PkgInfo { return pkg(t, closed.URL+"/a.tar.gz") }, "connect"},
		{"status", func(t *testing.T) PkgInfo { return pkg(t, srv.URL+"/missing.tar.gz?token=secret") }, "/missing.tar.gz: 404 Not Found"},
		{"temp_dir", func(t *testing.T) PkgInfo {
			// A regular file as the temporary directory.
			notDir := filepath.Join(t.TempDir(), "file")
			require.NoError(t, os.WriteFile(notDir, nil, 0o600))
			for _, v := range []string{"TMPDIR", "TMP", "TEMP"} {
				t.Setenv(v, notDir)
			}
			return pkg(t, srv.URL+"/ok.tar.gz")
		}, "failed to create temp dir"},
		{"copy", func(t *testing.T) PkgInfo { return pkg(t, srv.URL+"/short.tar.gz") }, "failed to copy package archive: unexpected EOF"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := tc.pkg(t).DownloadPackage(nil)
			require.Error(t, err)
			assert.Nil(t, f)
			msg := err.Error()
			assert.True(t, strings.HasPrefix(msg, "failed to download driver: "), msg)
			assert.Equal(t, 1, strings.Count(msg, "failed to download"), msg)
			assert.Contains(t, msg, tc.cause)
			assert.NotContains(t, msg, "secret")
		})
	}
}

// TestDownloadPackageRequestErrorHidesURLSecrets checks that a failed request
// shows neither a token of the package or registry URL nor the uid that the
// request adds.
func TestDownloadPackageRequestErrorHidesURLSecrets(t *testing.T) {
	var uidSent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uidSent = r.URL.Query().Get("uid")
		if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
			conn.Close()
		}
	}))
	t.Cleanup(srv.Close)
	origClient := DefaultClient
	DefaultClient = &http.Client{Transport: RouteHosts(t, map[string]*httptest.Server{TestPublicRegistry: srv})}
	t.Cleanup(func() { DefaultClient = origClient })

	// The built-in registry URL makes the request carry the mid and uid.
	registry, err := url.Parse(TestPublicRegistry + "/r?token=REGSECRETTOKEN")
	require.NoError(t, err)
	pkgURL, err := url.Parse(TestPublicRegistry + "/r/a.tar.gz?sig=PKGSECRETSIG")
	require.NoError(t, err)
	_, err = PkgInfo{Driver: Driver{Title: "foo", Registry: &Registry{BaseURL: registry}}, Path: pkgURL}.DownloadPackage(nil)
	require.Error(t, err)
	require.NotEmpty(t, uidSent)
	for _, secret := range []string{"REGSECRETTOKEN", "PKGSECRETSIG", "uid=", uidSent} {
		assert.NotContains(t, err.Error(), secret)
	}
	assert.Contains(t, err.Error(), "/r/a.tar.gz")
	var urlErr *url.Error
	assert.ErrorAs(t, err, &urlErr)
}
