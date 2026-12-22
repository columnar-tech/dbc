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

package dbc_test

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
	"sync/atomic"
	"testing"

	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/auth"
	"github.com/columnar-tech/dbc/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestClientForServer(t *testing.T, serverURL string) *dbc.Client {
	t.Helper()
	c, err := dbc.NewClient(
		dbc.WithHTTPClient(&http.Client{}),
		dbc.WithBaseURL(serverURL),
	)
	require.NoError(t, err)
	return c
}

// newBuiltinRegistryTestClient returns a client for registryURL, a URL of a
// built-in registry, whose requests srv answers.
func newBuiltinRegistryTestClient(t *testing.T, registryURL string, srv *httptest.Server) *dbc.Client {
	t.Helper()
	c, err := dbc.NewClient(
		dbc.WithHTTPClient(&http.Client{Transport: dbc.RouteHosts(t, map[string]*httptest.Server{dbc.TestPublicRegistry: srv})}),
		dbc.WithBaseURL(registryURL),
		dbc.WithCredentialResolver(func(*url.URL) (*auth.Credential, error) { return nil, nil }),
	)
	require.NoError(t, err)
	return c
}

func newInstallTestServer(t *testing.T) *httptest.Server {
	t.Helper()

	indexData, err := os.ReadFile(filepath.Join("cmd", "dbc", "testdata", "test_index.yaml"))
	require.NoError(t, err)

	tarballData, err := os.ReadFile(filepath.Join("cmd", "dbc", "testdata", "test-driver-1.tar.gz"))
	require.NoError(t, err)
	tarball11Data, err := os.ReadFile(filepath.Join("cmd", "dbc", "testdata", "test-driver-1.1.tar.gz"))
	require.NoError(t, err)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/index.yaml":
			w.Header().Set("Content-Type", "application/yaml")
			w.Write(indexData)
		case strings.HasSuffix(r.URL.Path, ".tar.gz"):
			tarballData := tarballData
			if strings.Contains(r.URL.Path, "/1.1.0/") {
				// Serve an archive that declares the version the index lists.
				tarballData = tarball11Data
			}
			w.Header().Set("Content-Type", "application/gzip")
			w.Header().Set("Content-Length", fmt.Sprint(len(tarballData)))
			w.Write(tarballData)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestClientSearch(t *testing.T) {
	srv := newInstallTestServer(t)
	c, err := dbc.NewClient(
		dbc.WithHTTPClient(&http.Client{}),
		dbc.WithBaseURL(srv.URL),
	)
	require.NoError(t, err)

	t.Run("empty pattern returns all drivers", func(t *testing.T) {
		drivers, err := c.Search(t.Context(), "")
		require.NoError(t, err)
		assert.NotEmpty(t, drivers)

		var paths []string
		for _, d := range drivers {
			paths = append(paths, d.Path)
		}
		assert.Contains(t, paths, "test-driver-1")
		assert.Contains(t, paths, "test-driver-2")
	})

	t.Run("pattern matches by path", func(t *testing.T) {
		drivers, err := c.Search(t.Context(), "test-driver-1")
		require.NoError(t, err)
		require.NotEmpty(t, drivers)

		var paths []string
		for _, d := range drivers {
			paths = append(paths, d.Path)
		}
		assert.Contains(t, paths, "test-driver-1")
		assert.NotContains(t, paths, "test-driver-2")
	})

	t.Run("nonexistent pattern returns empty list", func(t *testing.T) {
		drivers, err := c.Search(t.Context(), "nonexistent-driver-xyz")
		require.NoError(t, err)
		assert.Empty(t, drivers)
	})
}

func TestClientInstall(t *testing.T) {
	srv := newInstallTestServer(t)
	c := newTestClientForServer(t, srv.URL)

	tmpDir := t.TempDir()
	cfg := config.Config{
		Level:    config.ConfigEnv,
		Location: tmpDir,
	}

	t.Run("installs driver successfully", func(t *testing.T) {
		manifest, err := c.Install(t.Context(), cfg, "test-driver-1")
		require.NoError(t, err)
		require.NotNil(t, manifest)
		assert.Equal(t, "test-driver-1", manifest.ID)
		assert.NotNil(t, manifest.Version)
	})

	t.Run("records the installation request", func(t *testing.T) {
		installed, err := config.ReadInstallationRequest(t.Context(), cfg, "test-driver-1")
		if errors.Is(err, config.ErrInstallationRequestUnsupported) {
			t.Skip(err)
		}
		require.NoError(t, err)
		key, err := dbc.ColumnarSigningKey()
		require.NoError(t, err)
		source, err := url.Parse(srv.URL)
		require.NoError(t, err)
		wantSource, err := config.NewRegistryInstallationSource(source)
		require.NoError(t, err)
		assert.Equal(t, config.InstallationRequestRecorded, installed.Status)
		assert.True(t, installed.SignatureVerified)
		assert.Equal(t, &config.InstallationRequest{
			ManagedBy: config.ManagedByInstall,
			Source:    wantSource,
			Signer:    &config.InstallationSigner{Type: config.InstallationSignerOpenPGP, Fingerprint: key.Fingerprint()},
		}, installed.Request)
	})

	t.Run("returns error for nonexistent driver", func(t *testing.T) {
		_, err := c.Install(t.Context(), cfg, "nonexistent-driver")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "nonexistent-driver")
	})
}

func TestClientInstallVerifiesSignature(t *testing.T) {
	// The fixture is test-driver-1.tar.gz with one byte of the library
	// flipped, so its bundled signature no longer matches.
	tampered, err := os.ReadFile(filepath.Join("cmd", "dbc", "testdata", "test-driver-tampered.tar.gz"))
	require.NoError(t, err)
	index := fmt.Sprintf(`drivers:
  - name: Tampered Driver
    description: Library modified after signing
    license: MIT
    path: test-driver-tampered
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: %s
            url: test-driver-tampered/1.0.0/tampered.tar.gz
`, config.PlatformTuple())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/index.yaml":
			w.Write([]byte(index))
		case strings.HasSuffix(r.URL.Path, ".tar.gz"):
			w.Write(tampered)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	c := newTestClientForServer(t, srv.URL)

	t.Run("rejects the driver and registers nothing", func(t *testing.T) {
		cfg := config.Config{Level: config.ConfigEnv, Location: t.TempDir()}
		_, err := c.Install(t.Context(), cfg, "test-driver-tampered")
		require.ErrorContains(t, err, "signature verification failed")
		_, err = config.GetDriver(cfg, "test-driver-tampered")
		assert.Error(t, err)
		assert.NoFileExists(t, filepath.Join(cfg.Location, "test-driver-tampered.toml"))
	})

	t.Run("SkipPackageSignatureCheck installs it anyway", func(t *testing.T) {
		cfg := config.Config{Level: config.ConfigEnv, Location: t.TempDir()}
		m, err := c.Install(t.Context(), cfg, "test-driver-tampered", dbc.SkipPackageSignatureCheck())
		require.NoError(t, err)
		assert.FileExists(t, m.Driver.Shared.Get(config.PlatformTuple()))
	})
}

// A failed reinstall must not damage an existing, valid install of the same
// driver.
func TestClientInstallFailedVerificationKeepsExistingInstall(t *testing.T) {
	testdata := filepath.Join("cmd", "dbc", "testdata")
	valid, err := os.ReadFile(filepath.Join(testdata, "test-driver-1.tar.gz"))
	require.NoError(t, err)
	tampered, err := os.ReadFile(filepath.Join(testdata, "test-driver-tampered.tar.gz"))
	require.NoError(t, err)
	index := fmt.Sprintf(`drivers:
  - name: Test Driver 1
    description: Test driver
    license: MIT
    path: test-driver-1
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: %s
            url: test-driver-1/1.0.0/test-driver-1.tar.gz
`, config.PlatformTuple())
	var serveTampered atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/index.yaml":
			w.Write([]byte(index))
		case strings.HasSuffix(r.URL.Path, ".tar.gz") && serveTampered.Load():
			w.Write(tampered)
		case strings.HasSuffix(r.URL.Path, ".tar.gz"):
			w.Write(valid)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	c := newTestClientForServer(t, srv.URL)
	cfg := config.Config{Level: config.ConfigEnv, Location: t.TempDir()}

	m, err := c.Install(t.Context(), cfg, "test-driver-1")
	require.NoError(t, err)
	driverPath := m.Driver.Shared.Get(config.PlatformTuple())
	good, err := os.ReadFile(driverPath)
	require.NoError(t, err)

	serveTampered.Store(true)
	_, err = c.Install(t.Context(), cfg, "test-driver-1")
	require.ErrorContains(t, err, "signature verification failed")

	di, err := config.GetDriver(cfg, "test-driver-1")
	require.NoError(t, err)
	assert.Equal(t, driverPath, di.Driver.Shared.Get(config.PlatformTuple()), "the registration must still point at the existing driver")
	after, err := os.ReadFile(driverPath)
	require.NoError(t, err, "the existing driver must survive a failed reinstall")
	assert.Equal(t, good, after, "the existing driver must not be overwritten")
}

func TestClientUninstall(t *testing.T) {
	srv := newInstallTestServer(t)
	c := newTestClientForServer(t, srv.URL)

	t.Run("uninstalls a previously installed driver", func(t *testing.T) {
		tmpDir := t.TempDir()
		cfg := config.Config{
			Level:    config.ConfigEnv,
			Location: tmpDir,
		}

		_, err := c.Install(t.Context(), cfg, "test-driver-1")
		require.NoError(t, err)

		manifestPath := filepath.Join(tmpDir, "test-driver-1.toml")
		_, err = os.Stat(manifestPath)
		require.NoError(t, err, "manifest TOML should exist after install")

		err = c.Uninstall(cfg, "test-driver-1")
		require.NoError(t, err)

		_, err = os.Stat(manifestPath)
		assert.True(t, os.IsNotExist(err), "manifest TOML should be removed after uninstall")
	})

	t.Run("returns error for driver not installed", func(t *testing.T) {
		tmpDir := t.TempDir()
		cfg := config.Config{
			Level:    config.ConfigEnv,
			Location: tmpDir,
		}
		err := c.Uninstall(cfg, "not-installed-driver")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "not-installed-driver")
	})

	t.Run("removes external registration and preserves shared library", func(t *testing.T) {
		tmpDir := t.TempDir()
		cfg := config.Config{Level: config.ConfigEnv, Location: tmpDir}
		shared := filepath.Join(tmpDir, "managed-elsewhere", "driver.so")
		require.NoError(t, os.MkdirAll(filepath.Dir(shared), 0o700))
		require.NoError(t, os.WriteFile(shared, []byte("external library"), 0o600))
		info := config.DriverInfo{
			ID: "external-driver", FilePath: tmpDir, Name: "External Driver",
			Version: semver.MustParse("1.0.0"), Source: "external",
		}
		info.Driver.Shared.Set(config.PlatformTuple(), shared)
		require.NoError(t, config.CreateManifest(cfg, info))

		require.NoError(t, c.Uninstall(cfg, info.ID))
		assert.NoFileExists(t, filepath.Join(tmpDir, "external-driver.toml"))
		data, err := os.ReadFile(shared)
		require.NoError(t, err)
		assert.Equal(t, "external library", string(data))
	})
}

func TestClientDownload(t *testing.T) {
	srv := newInstallTestServer(t)
	c := newTestClientForServer(t, srv.URL)

	t.Run("successful download returns readable body", func(t *testing.T) {
		pkgURL, err := url.Parse(srv.URL + "/test-driver-1.tar.gz")
		require.NoError(t, err)

		pkg := dbc.PkgInfo{
			Driver: dbc.Driver{Title: "test-driver-1"},
			Path:   pkgURL,
		}
		body, err := c.Download(t.Context(), pkg)
		require.NoError(t, err)
		defer body.Close()

		data, err := io.ReadAll(body)
		require.NoError(t, err)
		assert.NotEmpty(t, data, "download body should not be empty")
	})

	t.Run("nil path returns error", func(t *testing.T) {
		pkg := dbc.PkgInfo{
			Driver: dbc.Driver{Title: "nil-path-driver"},
		}
		_, err := c.Download(t.Context(), pkg)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no url set")
		assert.Contains(t, err.Error(), "nil-path-driver")
	})

	t.Run("non-200 status returns error without body", func(t *testing.T) {
		errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, "package not found in storage backend")
		}))
		t.Cleanup(errSrv.Close)

		errClient := newTestClientForServer(t, errSrv.URL)
		pkgURL, err := url.Parse(errSrv.URL + "/some-driver.tar.gz")
		require.NoError(t, err)

		pkg := dbc.PkgInfo{
			Driver: dbc.Driver{Title: "error-driver"},
			Path:   pkgURL,
		}
		_, err = errClient.Download(t.Context(), pkg)
		require.Error(t, err)
		assert.Equal(t, "failed to download "+pkgURL.Host+"/some-driver.tar.gz: 500 Internal Server Error", err.Error())
	})
}

// TestClientDownloadErrorsHideURLSecrets checks that Download names the
// package URL without its query, reports a status by its code and standard
// text only, so that nothing the server sends (reason phrase or body) shows,
// and removes the secrets of the package and registry URLs and the mid and
// uid from the cause of a failed request. Short query values of a redirect
// target, as in a presigned URL, must not hide the error. Each case uses a
// new client, whose mid and uid are set only by its first request.
func TestClientDownloadErrorsHideURLSecrets(t *testing.T) {
	var query atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("uid") {
			query.Store(r.URL.Query())
		}
		switch r.URL.Path {
		case "/r/reset.tar.gz", "/s3/reset.tar.gz":
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
				conn.Close()
			}
		case "/r/reason.tar.gz":
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
				fmt.Fprint(conn, "HTTP/1.1 500 token REGSECRETTOKEN\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
				conn.Close()
			}
		case "/r/redirect.tar.gz":
			http.Redirect(w, r, "/r/broken.tar.gz?sig=REDIRECTSECRET", http.StatusFound)
		case "/r/loop.tar.gz":
			// A relative Location that repeats the query, IDs included.
			// The error at the redirect limit quotes it as it is.
			http.Redirect(w, r, "/r/loop.tar.gz?"+r.URL.RawQuery, http.StatusFound)
		case "/r/presigned.tar.gz":
			// A presigned CDN URL whose short values also show in the
			// error page.
			http.Redirect(w, r, "/s3/gh.tar.gz?X-Amz-Expires=300&X-Amz-Signature=REDIRECTSECRET&X-Amz-SignedHeaders=host", http.StatusFound)
		case "/r/presigned-reset.tar.gz":
			http.Redirect(w, r, "/s3/reset.tar.gz?X-Amz-Expires=300&X-Amz-Signature=REDIRECTSECRET", http.StatusFound)
		case "/s3/gh.tar.gz":
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, "<RequestId>3007ABC</RequestId><HostId>host-xyz</HostId>")
		case "/r/long.tar.gz":
			// A secret that crosses the first KiB of the body.
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, strings.Repeat("x", 1018)+" REGSECRETTOKEN")
		case "/r/unknown.tar.gz":
			w.WriteHeader(599)
			fmt.Fprint(w, "token REGSECRETTOKEN")
		default:
			// A server that echoes the request in its error page.
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprintf(w, "failed: %s token REGSECRETTOKEN", r.URL.String())
		}
	}))
	t.Cleanup(srv.Close)
	// The built-in registry URL makes the requests carry the mid and uid.
	registry, err := url.Parse(dbc.TestPublicRegistry + "/r?token=REGSECRETTOKEN")
	require.NoError(t, err)

	// Only a failed request has a cause after the location; a status shows
	// as its code and standard text alone.
	for _, tc := range []struct{ name, file, cause string }{
		{"request", "reset.tar.gz", "EOF"},
		{"request after redirect", "presigned-reset.tar.gz", "/s3/reset.tar.gz\": EOF"},
		{"request in a redirect loop", "loop.tar.gz", "stopped after 10 redirects"},
		{"status", "broken.tar.gz", "500 Internal Server Error"},
		{"reason", "reason.tar.gz", "500 Internal Server Error"},
		{"redirect", "redirect.tar.gz", "500 Internal Server Error"},
		{"presigned redirect", "presigned.tar.gz", "503 Service Unavailable"},
		{"long body", "long.tar.gz", "500 Internal Server Error"},
		{"unknown status", "unknown.tar.gz", "599"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query.Store(url.Values{})
			c := newBuiltinRegistryTestClient(t, registry.String(), srv)
			pkg := dbc.PkgInfo{
				Driver: dbc.Driver{Title: "foo", Registry: &dbc.Registry{BaseURL: registry}},
				Path:   registry.JoinPath(tc.file),
			}
			_, err := c.Download(t.Context(), pkg)
			require.Error(t, err)
			msg := err.Error()
			prefix := "failed to download " + registry.Host + "/r/" + tc.file + ": "
			if strings.HasPrefix(tc.name, "request") {
				assert.True(t, strings.HasPrefix(msg, prefix), msg)
				assert.True(t, strings.HasSuffix(msg, tc.cause), msg)
				var urlErr *url.Error
				assert.ErrorAs(t, err, &urlErr)
			} else {
				assert.Equal(t, prefix+tc.cause, msg)
			}
			q := query.Load().(url.Values)
			require.NotEmpty(t, q.Get("uid"))
			for _, secret := range []string{"REGSECRETTOKEN", "REDIRECTSECRET", "REGSE", q.Get("mid"), q.Get("uid")} {
				if secret != "" { // mid is empty without a machine ID
					assert.NotContains(t, msg, secret)
				}
			}
		})
	}
}

// TestClientInstallDownloadErrorsSayOnce checks that Install says once that
// the download of the archive failed, with the cause after it.
func TestClientInstallDownloadErrorsSayOnce(t *testing.T) {
	indexData, err := os.ReadFile(filepath.Join("cmd", "dbc", "testdata", "test_index.yaml"))
	require.NoError(t, err)

	for _, tc := range []struct {
		name    string
		archive http.HandlerFunc
		cause   string
	}{
		{"request", func(w http.ResponseWriter, r *http.Request) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
		}, "EOF"},
		{"status", http.NotFound, ".tar.gz: 404 Not Found"},
		{"copy", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "100")
			_, _ = w.Write([]byte("x"))
		}, "failed to copy package archive: unexpected EOF"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/index.yaml" {
					w.Write(indexData)
					return
				}
				tc.archive(w, r)
			}))
			t.Cleanup(srv.Close)
			c := newTestClientForServer(t, srv.URL)

			_, err := c.Install(t.Context(), config.Config{Level: config.ConfigEnv, Location: t.TempDir()}, "test-driver-1")
			require.Error(t, err)
			msg := err.Error()
			assert.True(t, strings.HasPrefix(msg, "failed to download driver test-driver-1: "), msg)
			assert.Equal(t, 1, strings.Count(msg, "failed to download"), msg)
			assert.Contains(t, msg, tc.cause)
		})
	}
}

// A registry URL with and without a trailing slash installs the same way and
// names the archive the same way when its download fails.
func TestClientInstallRegistryURLTrailingSlash(t *testing.T) {
	indexData, err := os.ReadFile(filepath.Join("cmd", "dbc", "testdata", "test_index.yaml"))
	require.NoError(t, err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/index.yaml" {
			w.Write(indexData)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "http://")

	msgs := map[string]string{}
	for _, base := range []string{srv.URL, srv.URL + "/"} {
		c := newTestClientForServer(t, base)
		_, err := c.Install(t.Context(), config.Config{Level: config.ConfigEnv, Location: t.TempDir()}, "test-driver-1")
		require.Error(t, err, base)
		msgs[base] = err.Error()
		assert.Contains(t, err.Error(), " "+host+"/test-driver-1/1.1.0/", base)
		assert.Contains(t, err.Error(), ".tar.gz: 404 Not Found", base)
	}
	assert.Equal(t, msgs[srv.URL+"/"], msgs[srv.URL])
}

// A failed archive request shows neither the registry token, which the
// package URL inherits from the registry URL, nor the mid and uid that the
// request adds. The cause is still there for errors.As.
func TestClientInstallArchiveRequestErrorHidesURLSecrets(t *testing.T) {
	indexData, err := os.ReadFile(filepath.Join("cmd", "dbc", "testdata", "test_index.yaml"))
	require.NoError(t, err)
	var archiveQuery atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/index.yaml") {
			w.Write(indexData)
			return
		}
		archiveQuery.Store(r.URL.Query())
		if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
			conn.Close()
		}
	}))
	t.Cleanup(srv.Close)
	// The built-in registry URL makes the requests carry the mid and uid.
	c := newBuiltinRegistryTestClient(t, dbc.TestPublicRegistry+"/r?token=REGSECRETTOKEN", srv)

	_, err = c.Install(t.Context(), config.Config{Level: config.ConfigEnv, Location: t.TempDir()}, "test-driver-1")
	require.Error(t, err)
	query, ok := archiveQuery.Load().(url.Values)
	require.True(t, ok, "the archive was not requested")
	require.Equal(t, "REGSECRETTOKEN", query.Get("token"))
	require.NotEmpty(t, query.Get("uid"))
	for _, secret := range []string{"REGSECRETTOKEN", query.Get("mid"), query.Get("uid")} {
		if secret != "" { // mid is empty without a machine ID
			assert.NotContains(t, err.Error(), secret)
		}
	}
	assert.Contains(t, err.Error(), strings.TrimPrefix(dbc.TestPublicRegistry, "https://")+"/r/")
	var urlErr *url.Error
	assert.ErrorAs(t, err, &urlErr)
}
