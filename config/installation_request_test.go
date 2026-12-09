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

package config

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Masterminds/semver/v3"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testSignerFingerprint     = "0123456789abcdef0123456789abcdef01234567"
	testRegistryArchiveDigest = "0000000000000000000000000000000000000000000000000000000000000000"
)

func testRegistryRequest() InstallationRequest {
	return InstallationRequest{
		ManagedBy:         ManagedByInstall,
		Source:            &InstallationSource{Type: InstallationSourceRegistry, URL: "https://drivers.example.com/adbc"},
		VersionConstraint: ">=1.0.0, <2.0.0",
		Signer:            &InstallationSigner{Type: InstallationSignerOpenPGP, Fingerprint: testSignerFingerprint},
	}
}

func TestInstallationRequestValidate(t *testing.T) {
	valid := map[string]InstallationRequest{
		"registry":             testRegistryRequest(),
		"registry minimal":     {ManagedBy: ManagedByInstall, Source: &InstallationSource{Type: InstallationSourceRegistry, URL: "http://localhost:8080"}},
		"registry prerelease":  {ManagedBy: ManagedByInstall, Source: &InstallationSource{Type: InstallationSourceRegistry, URL: "https://example.com", URLHadUserinfoOrQuery: true}, AllowPrerelease: true, Signer: &InstallationSigner{Type: InstallationSignerNone}},
		"http":                 {ManagedBy: ManagedByInstall, Source: &InstallationSource{Type: InstallationSourceHTTP}, Signer: &InstallationSigner{Type: InstallationSignerOpenPGP, Fingerprint: strings.Repeat("a", 64)}},
		"local without signer": {ManagedBy: ManagedByInstall, Source: &InstallationSource{Type: InstallationSourceLocal}},
		"sync":                 {ManagedBy: ManagedBySync},
	}
	for name, request := range valid {
		t.Run(name, func(t *testing.T) {
			assert.NoError(t, request.validate())
		})
	}

	invalid := map[string]func(*InstallationRequest){
		"unknown manager":         func(r *InstallationRequest) { r.ManagedBy = "upgrade" },
		"no manager":              func(r *InstallationRequest) { r.ManagedBy = "" },
		"no source":               func(r *InstallationRequest) { r.Source = nil },
		"unknown source":          func(r *InstallationRequest) { r.Source.Type = "git" },
		"no registry URL":         func(r *InstallationRequest) { r.Source.URL = "" },
		"registry URL with query": func(r *InstallationRequest) { r.Source.URL = "https://drivers.example.com/adbc?token=secret" },
		"registry URL with user":  func(r *InstallationRequest) { r.Source.URL = "https://user:secret@drivers.example.com/adbc" },
		"registry URL slash":      func(r *InstallationRequest) { r.Source.URL = "https://drivers.example.com/adbc/" },
		"registry URL upper case": func(r *InstallationRequest) { r.Source.URL = "https://Drivers.example.com/adbc" },
		"registry URL fragment":   func(r *InstallationRequest) { r.Source.URL = "https://drivers.example.com/adbc#x" },
		"registry URL scheme":     func(r *InstallationRequest) { r.Source.URL = "ftp://drivers.example.com/adbc" },
		"constraint with space":   func(r *InstallationRequest) { r.VersionConstraint = " >=1" },
		"constraint invalid":      func(r *InstallationRequest) { r.VersionConstraint = ">=banana" },
		"constraint with build":   func(r *InstallationRequest) { r.VersionConstraint = "=1.0.0+build" },
		"http with URL":           func(r *InstallationRequest) { r.Source.Type = InstallationSourceHTTP; r.VersionConstraint = "" },
		"local with constraint":   func(r *InstallationRequest) { r.Source = &InstallationSource{Type: InstallationSourceLocal} },
		"local with prerelease": func(r *InstallationRequest) {
			r.Source = &InstallationSource{Type: InstallationSourceLocal}
			r.VersionConstraint = ""
			r.AllowPrerelease = true
		},
		"http with redacted flag": func(r *InstallationRequest) {
			r.Source = &InstallationSource{Type: InstallationSourceHTTP, URLHadUserinfoOrQuery: true}
			r.VersionConstraint = ""
		},
		"unknown signer":            func(r *InstallationRequest) { r.Signer.Type = "sigstore" },
		"openpgp no fingerprint":    func(r *InstallationRequest) { r.Signer.Fingerprint = "" },
		"openpgp upper case":        func(r *InstallationRequest) { r.Signer.Fingerprint = strings.ToUpper(testSignerFingerprint) },
		"openpgp short":             func(r *InstallationRequest) { r.Signer.Fingerprint = "0123" },
		"unsigned with fingerprint": func(r *InstallationRequest) { r.Signer.Type = InstallationSignerNone },
		"sync with source":          func(r *InstallationRequest) { r.ManagedBy = ManagedBySync },
		"sync with signer": func(r *InstallationRequest) {
			*r = InstallationRequest{ManagedBy: ManagedBySync, Signer: &InstallationSigner{Type: InstallationSignerNone}}
		},
		"sync with prerelease": func(r *InstallationRequest) {
			*r = InstallationRequest{ManagedBy: ManagedBySync, AllowPrerelease: true}
		},
	}
	for name, mutate := range invalid {
		t.Run(name, func(t *testing.T) {
			request := testRegistryRequest()
			mutate(&request)
			err := request.validate()
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "secret", "errors must not include URLs")
		})
	}
}

func TestNewRegistryInstallationSource(t *testing.T) {
	for _, tc := range []struct {
		url      string
		identity string
		hadExtra bool
	}{
		{"https://drivers.example.com/adbc/", "https://drivers.example.com/adbc", false},
		{"HTTPS://Drivers.Example.com:443/a%7Eb", "https://drivers.example.com/a~b", false},
		{"https://user:secret@drivers.example.com/adbc", "https://drivers.example.com/adbc", true},
		{"https://drivers.example.com/adbc?token=secret", "https://drivers.example.com/adbc", true},
		{"https://drivers.example.com/adbc?", "https://drivers.example.com/adbc", true},
		{"https://drivers.example.com/adbc#fragment", "https://drivers.example.com/adbc", false},
	} {
		t.Run(tc.url, func(t *testing.T) {
			u, err := url.Parse(tc.url)
			require.NoError(t, err)
			source, err := NewRegistryInstallationSource(u)
			require.NoError(t, err)
			assert.Equal(t, &InstallationSource{Type: InstallationSourceRegistry, URL: tc.identity, URLHadUserinfoOrQuery: tc.hadExtra}, source)
			request := InstallationRequest{ManagedBy: ManagedByInstall, Source: source}
			assert.NoError(t, request.validate())
		})
	}
	_, err := NewRegistryInstallationSource(nil)
	assert.Error(t, err)
}

func TestInstallationRequestEncoding(t *testing.T) {
	raw, err := encodeInstallationRequest(testRegistryRequest())
	require.NoError(t, err)
	assert.JSONEq(t, `{"managed_by":"install","source":{"type":"registry","url":"https://drivers.example.com/adbc"},"version_constraint":">=1.0.0, <2.0.0","signer":{"type":"openpgp","fingerprint":"`+testSignerFingerprint+`"}}`, string(raw))
	decoded, err := decodeInstallationRequest(raw)
	require.NoError(t, err)
	assert.Equal(t, testRegistryRequest(), decoded)

	_, err = encodeInstallationRequest(InstallationRequest{ManagedBy: ManagedByInstall})
	assert.Error(t, err)

	// The encoding/json spelling is not required: order, spacing and
	// zero values that it leaves out do not matter.
	for name, raw := range map[string]string{
		"other key order": `{"source":{"type":"local"},"managed_by":"install"}`,
		"whitespace":      ` { "managed_by" : "sync" } `,
		"explicit false":  `{"managed_by":"sync","allow_prerelease":false}`,
		"explicit empty":  `{"managed_by":"sync","version_constraint":""}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := decodeInstallationRequest(rawInstallationRequest(raw))
			assert.NoError(t, err)
		})
	}

	for name, raw := range map[string]string{
		"null":            `null`,
		"null source":     `{"managed_by":"install","source":null}`,
		"null signer":     `{"managed_by":"sync","signer":null}`,
		"null nested":     `{"managed_by":"install","source":{"type":"local","url":null}}`,
		"repeated key":    `{"managed_by":"sync","managed_by":"sync"}`,
		"repeated nested": `{"managed_by":"install","source":{"type":"http","type":"local"}}`,
		"other case":      `{"MANAGED_BY":"sync"}`,
		"repeated case":   `{"managed_by":"sync","Managed_By":"sync"}`,
		"folded key":      `{"managed_by":"install","source":{"type":"local"},"ſource":{"type":"http"}}`,
		"escaped folded":  `{"managed_by":"install","source":{"type":"local"},"\u017fource":{"type":"http"}}`,
		"folded nested":   `{"managed_by":"install","source":{"type":"http","url_had_uſerinfo_or_query":true}}`,
		"empty key":       `{"managed_by":"sync","":1}`,
		"unknown field":   `{"managed_by":"sync","pinned":true}`,
		"unknown nested":  `{"managed_by":"install","source":{"type":"local","path":"/tmp/a.tar.gz"}}`,
		"wrong type":      `{"managed_by":1}`,
		"invalid":         `{"managed_by":"install"}`,
		"trailing":        `{"managed_by":"sync"}{}`,
		"array":           `[]`,
		"string":          `"sync"`,
		"truncated":       `{"managed_by":"sync"`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := decodeInstallationRequest(rawInstallationRequest(raw))
			assert.Error(t, err)
		})
	}
}

func TestSameInstallationRequest(t *testing.T) {
	base := testRegistryRequest()
	same := testRegistryRequest()
	same.VersionConstraint = ">=1.0.0,<2.0.0"
	assert.True(t, base.Equal(same), "spacing in a constraint does not count")

	for name, mutate := range map[string]func(*InstallationRequest){
		"manager":    func(r *InstallationRequest) { r.ManagedBy = ManagedBySync },
		"source URL": func(r *InstallationRequest) { r.Source.URL = "https://other.example.com" },
		"source had": func(r *InstallationRequest) { r.Source.URLHadUserinfoOrQuery = true },
		"no source":  func(r *InstallationRequest) { r.Source = nil },
		"constraint": func(r *InstallationRequest) { r.VersionConstraint = ">=1.0.0" },
		"no constr":  func(r *InstallationRequest) { r.VersionConstraint = "" },
		"prerelease": func(r *InstallationRequest) { r.AllowPrerelease = true },
		"signer":     func(r *InstallationRequest) { r.Signer.Fingerprint = strings.Repeat("b", 40) },
		"unsigned":   func(r *InstallationRequest) { r.Signer = &InstallationSigner{Type: InstallationSignerNone} },
		"no signer":  func(r *InstallationRequest) { r.Signer = nil },
	} {
		t.Run(name, func(t *testing.T) {
			other := testRegistryRequest()
			mutate(&other)
			assert.False(t, base.Equal(other))
			assert.False(t, other.Equal(base))
		})
	}
}

// currentReceiptPath returns the install receipt of the generation that the
// registration of driver points to.
func currentReceiptPath(t *testing.T, cfg Config) string {
	t.Helper()
	registered, err := GetDriver(cfg, "driver")
	require.NoError(t, err)
	return filepath.Join(filepath.Dir(registered.Driver.Shared.Get(PlatformTuple())), packageInstallReceiptFilename)
}

// rewriteReceiptRequest replaces the request of the current receipt with
// raw, or removes it when raw is empty.
func rewriteReceiptRequest(t *testing.T, cfg Config, raw string) {
	t.Helper()
	path := currentReceiptPath(t, cfg)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &fields))
	if raw == "" {
		delete(fields, "installation_request")
	} else {
		fields["installation_request"] = json.RawMessage(raw)
	}
	data, err = json.Marshal(fields)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o600))
}

func readTestInstallationRequest(t *testing.T, cfg Config) InstalledInstallationRequest {
	t.Helper()
	result, err := ReadInstallationRequest(context.Background(), cfg, "driver")
	require.NoError(t, err)
	return result
}

func TestReadInstallationRequestRecorded(t *testing.T) {
	requireReuseSupported(t)
	cfg := Config{Level: ConfigEnv, Location: t.TempDir()}
	request := testRegistryRequest()
	installReusePackage(t, cfg, InstallPackageOptions{InstallationRequest: &request})

	result := readTestInstallationRequest(t, cfg)
	assert.Equal(t, InstallationRequestRecorded, result.Status)
	assert.Equal(t, "driver", result.RuntimeID)
	assert.Equal(t, "1.0.0", result.Version.String())
	assert.False(t, result.SignatureVerified)
	assert.Equal(t, &request, result.Request)
	assert.NoError(t, result.Err)

	data, err := os.ReadFile(currentReceiptPath(t, cfg))
	require.NoError(t, err)
	assert.Contains(t, string(data), `"installation_request":{"managed_by":"install",`)
}

func TestReadInstallationRequestMissing(t *testing.T) {
	requireReuseSupported(t)
	cfg := Config{Level: ConfigEnv, Location: t.TempDir()}
	installReusePackage(t, cfg, InstallPackageOptions{})

	data, err := os.ReadFile(currentReceiptPath(t, cfg))
	require.NoError(t, err)
	assert.NotContains(t, string(data), "installation_request")
	result := readTestInstallationRequest(t, cfg)
	assert.Equal(t, InstallationRequestMissing, result.Status)
	assert.Equal(t, "1.0.0", result.Version.String())
	assert.Nil(t, result.Request)
}

func TestReadInstallationRequestInvalidKeepsOwnership(t *testing.T) {
	requireReuseSupported(t)
	cfg := Config{Level: ConfigEnv, Location: t.TempDir()}
	digest := installReusePackage(t, cfg, InstallPackageOptions{})
	rewriteReceiptRequest(t, cfg, `{"managed_by":"install","source":{"type":"registry","url":"https://user:secret@example.com"}}`)

	result := readTestInstallationRequest(t, cfg)
	assert.Equal(t, InstallationRequestInvalid, result.Status)
	require.Error(t, result.Err)
	assert.NotContains(t, result.Err.Error(), "secret")
	assert.Equal(t, "1.0.0", result.Version.String())

	// The ownership evidence still holds, so the package stays reusable.
	_, ok, err := CheckInstalledPackage(context.Background(), cfg, "driver", reuseExpectation(digest))
	require.NoError(t, err)
	assert.True(t, ok)
}

func TestReadInstallationRequestUnusableReceipt(t *testing.T) {
	requireReuseSupported(t)
	cfg := Config{Level: ConfigEnv, Location: t.TempDir()}
	installReusePackage(t, cfg, InstallPackageOptions{})
	require.NoError(t, os.Remove(currentReceiptPath(t, cfg)))

	result := readTestInstallationRequest(t, cfg)
	assert.Equal(t, InstallationRequestUnusableReceipt, result.Status)
	assert.Error(t, result.Err)
	assert.Nil(t, result.Version)
}

// A receipt whose driver_version differs from the registration's, even
// only in build metadata, is unusable: callers would plan from its version.
func TestReadInstallationRequestReceiptVersionMismatch(t *testing.T) {
	requireReuseSupported(t)
	for _, version := range []string{"9.9.9", "1.0.0+other"} {
		t.Run(version, func(t *testing.T) {
			cfg := Config{Level: ConfigEnv, Location: t.TempDir()}
			request := testRegistryRequest()
			digest := installReusePackage(t, cfg, InstallPackageOptions{InstallationRequest: &request})
			require.Equal(t, InstallationRequestRecorded, readTestInstallationRequest(t, cfg).Status)

			path := currentReceiptPath(t, cfg)
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			var fields map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(data, &fields))
			fields["driver_version"] = json.RawMessage(strconv.Quote(version))
			data, err = json.Marshal(fields)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(path, data, 0o600))

			result := readTestInstallationRequest(t, cfg)
			assert.Equal(t, InstallationRequestUnusableReceipt, result.Status)
			assert.Nil(t, result.Version)
			assert.Nil(t, result.Request)
			assertNotReusable(t, cfg, reuseExpectation(digest))
		})
	}
}

func TestReadInstallationRequestUnownedAndMissingDrivers(t *testing.T) {
	requireReuseSupported(t)
	t.Run("no location", func(t *testing.T) {
		cfg := Config{Level: ConfigEnv, Location: filepath.Join(t.TempDir(), "missing")}
		assert.Equal(t, InstallationRequestNoRegistration, readTestInstallationRequest(t, cfg).Status)
		assert.NoDirExists(t, cfg.Location, "reading must not create the location")
	})
	t.Run("empty location", func(t *testing.T) {
		// An empty location is not the current directory.
		dir := t.TempDir()
		t.Chdir(dir)
		for name, data := range map[string]string{
			"dbc":    "name = 'Test Driver'\nversion = '1.0.0'\nsource = 'dbc'\n\n[Driver]\nshared = 'driver.so'\n",
			"broken": "not toml",
		} {
			require.NoError(t, os.WriteFile(filepath.Join(dir, "driver.toml"), []byte(data), 0o600), name)
			cfg := Config{Level: ConfigEnv}
			assert.Equal(t, InstallationRequestNoRegistration, readTestInstallationRequest(t, cfg).Status, name)
		}
	})
	t.Run("not installed", func(t *testing.T) {
		cfg := Config{Level: ConfigEnv, Location: t.TempDir()}
		installReusePackage(t, cfg, InstallPackageOptions{})
		result, err := ReadInstallationRequest(context.Background(), cfg, "other")
		require.NoError(t, err)
		assert.Equal(t, InstallationRequestNoRegistration, result.Status)
	})
	t.Run("external", func(t *testing.T) {
		cfg := Config{Level: ConfigEnv, Location: t.TempDir()}
		info := DriverInfo{ID: "driver", Name: "Test Driver", Version: semver.MustParse("1.0.0"), Source: "external"}
		info.Driver.Entrypoint = "AdbcDriverInit"
		info.Driver.Shared.Set(PlatformTuple(), filepath.Join(cfg.Location, "driver", "driver.so"))
		require.NoError(t, CreateManifest(cfg, info))
		assert.Equal(t, InstallationRequestNotOwned, readTestInstallationRequest(t, cfg).Status)
	})
}

func TestReadInstallationRequestInvalidInput(t *testing.T) {
	cfg := Config{Level: ConfigEnv, Location: t.TempDir()}
	//nolint:staticcheck // A nil context is the input under test.
	_, err := ReadInstallationRequest(nil, cfg, "driver")
	assert.Error(t, err)
	_, err = ReadInstallationRequest(context.Background(), cfg, "../driver")
	assert.Error(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = ReadInstallationRequest(ctx, cfg, "driver")
	assert.ErrorIs(t, err, context.Canceled)
}

func TestInstallPackageRejectsInvalidRequest(t *testing.T) {
	cfg := Config{Level: ConfigEnv, Location: t.TempDir()}
	archive := testPackageArchive(t, "new")
	request := InstallationRequest{ManagedBy: ManagedByInstall}
	_, err := InstallPackage(context.Background(), cfg, "driver", archive, InstallPackageOptions{InstallationRequest: &request})
	require.ErrorContains(t, err, "invalid installation request")
	assertArchiveClosed(t, archive)
	entries, err := os.ReadDir(cfg.Location)
	require.NoError(t, err)
	assert.Empty(t, entries, "nothing is created for an invalid request")
}

func TestCheckInstalledPackageComparesRequest(t *testing.T) {
	requireReuseSupported(t)
	cfg := Config{Level: ConfigEnv, Location: t.TempDir()}
	request := testRegistryRequest()
	digest := installReusePackage(t, cfg, InstallPackageOptions{InstallationRequest: &request})

	expect := reuseExpectation(digest)
	same := testRegistryRequest()
	same.VersionConstraint = ">=1.0.0,<2.0.0"
	expect.Request = &same
	_, ok, err := CheckInstalledPackage(context.Background(), cfg, "driver", expect)
	require.NoError(t, err)
	assert.True(t, ok)

	other := testRegistryRequest()
	other.AllowPrerelease = true
	expect.Request = &other
	assertNotReusable(t, cfg, expect)

	// Without a request in the receipt, a requested one never matches, and
	// without an expected request any receipt does.
	rewriteReceiptRequest(t, cfg, "")
	expect.Request = &same
	assertNotReusable(t, cfg, expect)
	expect.Request = nil
	_, ok, err = CheckInstalledPackage(context.Background(), cfg, "driver", expect)
	require.NoError(t, err)
	assert.True(t, ok)
}

func TestCheckInstalledRequest(t *testing.T) {
	requireReuseSupported(t)
	cfg := Config{Level: ConfigEnv, Location: t.TempDir()}
	request := testRegistryRequest()
	digest := installReusePackage(t, cfg, InstallPackageOptions{InstallationRequest: &request})
	registered, err := GetDriver(cfg, "driver")
	require.NoError(t, err)

	expect := InstalledPackageExpectation{Version: semver.MustParse("1.0.0"), Request: &request}
	installed, ok, err := CheckInstalledRequest(context.Background(), cfg, "driver", expect)
	require.NoError(t, err)
	require.True(t, ok, "the archive hash is optional")
	assertSameResolvedRegistration(t, registered, installed.Info)
	library, err := os.Open(registered.Driver.Shared.Get(PlatformTuple()))
	require.NoError(t, err)
	assert.Equal(t, fileSHA256(t, library), installed.LibrarySHA256)
	require.NoError(t, library.Close())

	expect.ArchiveSHA256 = digest
	_, ok, err = CheckInstalledRequest(context.Background(), cfg, "driver", expect)
	require.NoError(t, err)
	assert.True(t, ok)
	expect.ArchiveSHA256 = testRegistryArchiveDigest
	_, ok, err = CheckInstalledRequest(context.Background(), cfg, "driver", expect)
	require.NoError(t, err)
	assert.False(t, ok, "a published hash must match")

	expect.ArchiveSHA256 = ""
	expect.SignatureVerifier = func(string, Manifest) error { return nil }
	_, ok, err = CheckInstalledRequest(context.Background(), cfg, "driver", expect)
	require.NoError(t, err)
	assert.False(t, ok, "a package installed unverified does not satisfy a verifying install")

	expect.SignatureVerifier = nil
	require.NoError(t, os.Remove(registered.Driver.Shared.Get(PlatformTuple())))
	_, ok, err = CheckInstalledRequest(context.Background(), cfg, "driver", expect)
	require.NoError(t, err)
	assert.False(t, ok, "a missing library does not match")

	_, _, err = CheckInstalledRequest(context.Background(), cfg, "driver", InstalledPackageExpectation{Version: semver.MustParse("1.0.0")})
	assert.ErrorContains(t, err, "request")
	_, _, err = CheckInstalledRequest(context.Background(), cfg, "driver", InstalledPackageExpectation{Version: semver.MustParse("1.0.0"), Request: &request, ArchiveSHA256: "abc"})
	assert.Error(t, err)
}

func TestReadInstallationRequestRegistrationErrors(t *testing.T) {
	requireReuseSupported(t)
	for _, tc := range []struct {
		name     string
		manifest string
	}{
		{"invalid TOML", "not toml ["},
		{"missing required field", "version = '1.0.0'"},
		{"invalid field type", "name = 42"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{Level: ConfigEnv, Location: t.TempDir()}
			require.NoError(t, os.WriteFile(filepath.Join(cfg.Location, "driver.toml"), []byte(tc.manifest), 0o644))
			_, err := ReadInstallationRequest(t.Context(), cfg, "driver")
			assert.ErrorIs(t, err, ErrInvalidRegistration)
		})
	}
	t.Run("unsupported manifest version", func(t *testing.T) {
		cfg := Config{Level: ConfigEnv, Location: t.TempDir()}
		// A future schema can also change the type of a known field.
		manifest := []byte("manifest_version = 999\nname = 42")
		require.NoError(t, os.WriteFile(filepath.Join(cfg.Location, "driver.toml"), manifest, 0o644))
		_, err := ReadInstallationRequest(t.Context(), cfg, "driver")
		assert.ErrorContains(t, err, "manifest version 999 is unsupported")
		assert.NotErrorIs(t, err, ErrInvalidRegistration)
	})
	t.Run("registration that is not a regular file", func(t *testing.T) {
		cfg := Config{Level: ConfigEnv, Location: t.TempDir()}
		require.NoError(t, os.Mkdir(filepath.Join(cfg.Location, "driver.toml"), 0o755))
		assert.Equal(t, InstallationRequestNotOwned, readTestInstallationRequest(t, cfg).Status)
	})
}

// TestCheckInstalledRequestWithRedactedRegistryURL pins that a request whose
// registry URL had a query, which the request leaves out, matches only when
// the archive hash shows the package is the same.
func TestCheckInstalledRequestWithRedactedRegistryURL(t *testing.T) {
	requireReuseSupported(t)
	cfg := Config{Level: ConfigEnv, Location: t.TempDir()}
	u, err := url.Parse("https://drivers.example.com/adbc?tenant=a")
	require.NoError(t, err)
	source, err := NewRegistryInstallationSource(u)
	require.NoError(t, err)
	request := InstallationRequest{ManagedBy: ManagedByInstall, Source: source, Signer: &InstallationSigner{Type: InstallationSignerNone}}
	digest := installReusePackage(t, cfg, InstallPackageOptions{InstallationRequest: &request})

	// The request of an install from tenant=b is equal to the recorded one.
	other, err := url.Parse("https://drivers.example.com/adbc?tenant=b")
	require.NoError(t, err)
	otherSource, err := NewRegistryInstallationSource(other)
	require.NoError(t, err)
	otherRequest := InstallationRequest{ManagedBy: ManagedByInstall, Source: otherSource, Signer: &InstallationSigner{Type: InstallationSignerNone}}
	require.True(t, otherRequest.Equal(request))

	expect := InstalledPackageExpectation{Version: semver.MustParse("1.0.0"), Request: &otherRequest}
	_, ok, err := CheckInstalledRequest(context.Background(), cfg, "driver", expect)
	require.NoError(t, err)
	assert.False(t, ok, "without an archive hash, tenant=a and tenant=b cannot be told apart")

	expect.ArchiveSHA256 = digest
	_, ok, err = CheckInstalledRequest(context.Background(), cfg, "driver", expect)
	require.NoError(t, err)
	assert.True(t, ok)
}
