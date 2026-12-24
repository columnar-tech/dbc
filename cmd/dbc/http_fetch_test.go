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

package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/internal/download"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDownloadHTTPPkgLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/short/9.tar.gz" {
			// Declares more than the limit but sends less, so only a check
			// of the declared length reports the archive as too large.
			w.Header().Set("Content-Length", "9")
			_, _ = io.WriteString(w, strings.Repeat("x", 8))
			return
		}
		if r.URL.Path == "/truncated.tar.gz" {
			// Declares more than it sends, within the limit.
			w.Header().Set("Content-Length", "5")
			_, _ = io.WriteString(w, "x")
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

	for _, tc := range []struct {
		name, path string
		tooBig     bool
		// err is the error of a download that fails for another reason.
		err string
	}{
		{name: "at_limit", path: "/8.tar.gz"},
		{name: "at_limit_chunked", path: "/chunked/8.tar.gz"},
		{name: "declared_over_limit", path: "/9.tar.gz", tooBig: true},
		{name: "declared_over_limit_before_reading", path: "/short/9.tar.gz", tooBig: true},
		{name: "chunked_over_limit", path: "/chunked/9.tar.gz", tooBig: true},
		{name: "truncated", path: "/truncated.tar.gz", err: "failed to save package archive: unexpected EOF"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			for _, v := range []string{"TMPDIR", "TMP", "TEMP"} {
				t.Setenv(v, tmp)
			}
			u, err := url.Parse(srv.URL + tc.path)
			require.NoError(t, err)
			f, err := downloadHTTPPkgLimited(context.Background(), dbc.PkgInfo{Driver: dbc.Driver{Title: "drv"}, Path: u}, 8)
			if tc.tooBig {
				require.ErrorIs(t, err, download.ErrArchiveTooLarge)
				assert.EqualError(t, err, "package archive exceeds the download limit of 8 bytes", "the caller names the driver")
				assert.Nil(t, f)
				entries, err := os.ReadDir(tmp)
				require.NoError(t, err)
				assert.Empty(t, entries, "a failed download leaves no temporary files")
				return
			}
			if tc.err != "" {
				assert.EqualError(t, err, tc.err)
				assert.Nil(t, f)
				entries, err := os.ReadDir(tmp)
				require.NoError(t, err)
				assert.Empty(t, entries, "a failed download leaves no temporary files")
				return
			}
			require.NoError(t, err)
			defer f.Close()
			data, err := io.ReadAll(f)
			require.NoError(t, err)
			assert.Equal(t, strings.Repeat("x", 8), string(data), "the file is rewound")
		})
	}

	t.Run("temp_dir", func(t *testing.T) {
		// A regular file as the temporary directory.
		notDir := filepath.Join(t.TempDir(), "file")
		require.NoError(t, os.WriteFile(notDir, nil, 0o600))
		for _, v := range []string{"TMPDIR", "TMP", "TEMP"} {
			t.Setenv(v, notDir)
		}
		u, err := url.Parse(srv.URL + "/8.tar.gz")
		require.NoError(t, err)
		f, err := downloadHTTPPkgLimited(context.Background(), dbc.PkgInfo{Driver: dbc.Driver{Title: "drv"}, Path: u}, 8)
		require.Error(t, err)
		assert.Nil(t, f)
		assert.True(t, strings.HasPrefix(err.Error(), "failed to create temp dir: "), err.Error())
	})
}
