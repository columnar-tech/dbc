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
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/columnar-tech/dbc/internal/download"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// archiveServer serves /<n>.tar.gz as n bytes, with a Content-Length unless
// the path starts with /chunked/.
func archiveServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/short/9.tar.gz" {
			// Declares more than the limit but sends less, so only a check
			// of the declared length reports the archive as too large.
			w.Header().Set("Content-Length", "9")
			_, _ = io.WriteString(w, strings.Repeat("x", 8))
			return
		}
		p, chunked := strings.CutPrefix(r.URL.Path, "/chunked")
		n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(p, "/"), ".tar.gz"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if chunked {
			// Flushing before the body sends it without a Content-Length.
			w.(http.Flusher).Flush()
		} else {
			w.Header().Set("Content-Length", strconv.Itoa(n))
		}
		_, _ = io.WriteString(w, strings.Repeat("x", n))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// privateTempDir points the temporary directory at an empty directory, so a
// test can see what a download leaves behind.
func privateTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, v := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(v, dir)
	}
	return dir
}

func TestDownloadPackageLimit(t *testing.T) {
	srv := archiveServer(t)
	// TestMain points DefaultClient at a fake transport; reach the server.
	origClient := DefaultClient
	DefaultClient = &http.Client{}
	t.Cleanup(func() { DefaultClient = origClient })
	client, err := NewClient()
	require.NoError(t, err)

	type downloadFunc func(PkgInfo, int64) (*os.File, error)
	downloads := map[string]struct {
		get downloadFunc
		// tooBig is the error text; Client.Install adds the driver name.
		tooBig string
	}{
		"PkgInfo.DownloadPackage": {
			get: func(p PkgInfo, limit int64) (*os.File, error) {
				return p.downloadPackage(nil, limit)
			},
			tooBig: "failed to download driver: package archive exceeds the download limit of 8 bytes",
		},
		"Client.downloadPackage": {
			get: func(p PkgInfo, limit int64) (*os.File, error) {
				return client.downloadPackage(context.Background(), p, limit)
			},
			tooBig: "package archive exceeds the download limit of 8 bytes",
		},
	}
	for name, dl := range downloads {
		t.Run(name, func(t *testing.T) {
			for _, tc := range []struct {
				name, path string
				tooBig     bool
			}{
				{name: "at_limit", path: "/8.tar.gz"},
				{name: "at_limit_chunked", path: "/chunked/8.tar.gz"},
				{name: "declared_over_limit", path: "/9.tar.gz", tooBig: true},
				{name: "declared_over_limit_before_reading", path: "/short/9.tar.gz", tooBig: true},
				{name: "chunked_over_limit", path: "/chunked/9.tar.gz", tooBig: true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					tmp := privateTempDir(t)
					u, err := url.Parse(srv.URL + tc.path)
					require.NoError(t, err)
					f, err := dl.get(PkgInfo{Driver: Driver{Title: "drv"}, Path: u}, 8)
					if tc.tooBig {
						require.ErrorIs(t, err, download.ErrArchiveTooLarge)
						assert.EqualError(t, err, dl.tooBig)
						assert.Nil(t, f)
						entries, err := os.ReadDir(tmp)
						require.NoError(t, err)
						assert.Empty(t, entries, "a failed download leaves no temporary files")
						return
					}
					require.NoError(t, err)
					defer os.RemoveAll(tmp)
					defer f.Close()
					_, err = f.Seek(0, io.SeekStart)
					require.NoError(t, err)
					data, err := io.ReadAll(f)
					require.NoError(t, err)
					assert.Equal(t, strings.Repeat("x", 8), string(data))
				})
			}
		})
	}
}
