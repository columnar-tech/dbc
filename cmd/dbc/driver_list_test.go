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
	"bytes"
	"cmp"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/Masterminds/semver/v3"
	"github.com/ProtonMail/gopenpgp/v3/crypto"
	"github.com/columnar-tech/dbc"
	"github.com/pelletier/go-toml/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupTestIndexRegistry(t *testing.T) string {
	t.Helper()
	installRegistryTestSetup(t)

	index, err := os.ReadFile(filepath.Join("testdata", "test_index.yaml"))
	require.NoError(t, err)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/index.yaml") {
			w.Header().Set("Content-Type", "application/yaml")
			w.Write(index)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestUnmarshalDriverList(t *testing.T) {
	registryURL := setupTestIndexRegistry(t)
	registryHeader := "exclude_builtin_registries = true\n\n[[registries]]\nurl = '" + registryURL + "'\n\n"

	tests := []struct {
		name     string
		contents string
		expected []dbc.PkgInfo
		err      error
	}{
		{"basic", "[drivers]\ntest-driver-2 = {version = '2.0.0'}", []dbc.PkgInfo{
			{Driver: dbc.Driver{Path: "test-driver-2"}, Version: semver.MustParse("2.0.0")},
		}, nil},
		{"less", "[drivers]\ntest-driver-2 = {version = '<=2.0.0'}", []dbc.PkgInfo{
			{Driver: dbc.Driver{Path: "test-driver-2"}, Version: semver.MustParse("2.0.0")},
		}, nil},
		{"greater", "[drivers]\ntest-driver-2 = {version = '>=2.0.0, <=2.1.0'}", []dbc.PkgInfo{
			{Driver: dbc.Driver{Path: "test-driver-2"}, Version: semver.MustParse("2.1.0")},
		}, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpdir := t.TempDir()
			driverListPath := filepath.Join(tmpdir, "dbc.toml")
			require.NoError(t, os.WriteFile(driverListPath, []byte(registryHeader+tt.contents), 0644))

			pkgs, err := GetDriverList(driverListPath)
			if tt.err != nil {
				require.Error(t, err)
				assert.ErrorContains(t, err, tt.err.Error())
				return
			}

			require.NoError(t, err)
			assert.Len(t, pkgs, len(tt.expected))

			slices.SortFunc(pkgs, func(a, b dbc.PkgInfo) int {
				return cmp.Compare(a.Driver.Path, b.Driver.Path)
			})
			slices.SortFunc(tt.expected, func(a, b dbc.PkgInfo) int {
				return cmp.Compare(a.Driver.Path, b.Driver.Path)
			})

			for i, pkg := range pkgs {
				assert.Equal(t, tt.expected[i].Driver.Path, pkg.Driver.Path)
				assert.Truef(t, tt.expected[i].Version.Equal(pkg.Version), "expected %s to equal %s", tt.expected[i].Version, pkg.Version)
			}
		})
	}
}

// A driver list rejects every key that it does not have, before a command
// could drop the key by writing the list back. The error gives the line and
// column of each key, but never its name, the names of the tables that hold
// it or a value. An HTTP source rejects a key of another source type, again
// without showing it.
func TestDecodeDriverListRejectsUnknownKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dbc.toml")
	decode := func(contents string) error {
		_, err := decodeDriverList(strings.NewReader(contents), path)
		return err
	}

	for name, contents := range map[string]string{
		"v0.3.1": "[drivers.a]\nversion = '>=1.0.0'\nprerelease = 'allow'\n[drivers.b]\n",
		"every key": "exclude_builtin_registries = true\nplatforms = ['linux_amd64']\n" +
			"[[registries]]\nurl = 'https://r.test'\nname = 'r'\nsigning_key = false\n" +
			"[drivers.a]\nversion = '>=1.0.0'\nsource = { type = 'registry', name = 'r' }\n",
	} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, decode(contents))
		})
	}

	const secret = "s3cret"
	const httpSource = "[drivers.a]\nversion = '=1.0.0'\n[drivers.a.source]\ntype = 'http'\nurl = 'https://h.test/{version}/a_{os}_{arch}.tar.gz'\n"
	for name, tc := range map[string]struct {
		contents, want string
		hidden         []string
	}{
		"top level":           {"exclude_builtin_registry = true\n[drivers.a]\n", "unknown key at line 1, column 1;", []string{"exclude_builtin_registry"}},
		"table":               {"[tool.other]\ntoken = '" + secret + "'\n[drivers.a]\n", "unknown key at line 1, column 2;", []string{"tool", "other"}},
		"driver":              {"[drivers.secretDriver42]\nversions = '=1.0.0'\n", "unknown key at line 2, column 1;", []string{"secretDriver42", "versions"}},
		"registry source":     {"[[registries]]\nurl = 'https://r.test'\nname = 'r'\n[drivers.a]\nsource = { type = 'registry', registry = 'r' }\n", "unknown key at line 5, column 31;", []string{"registry ="}},
		"registry":            {"[[registries]]\nurl = 'https://r.test'\nsigning_keey = false\n[drivers.a]\n", "unknown key at line 3, column 1;", []string{"signing_keey"}},
		"signing key":         {"[signing_keys.k]\ntype = 'openpgp'\npublic_key_path = '" + secret + "'\n[drivers.a]\n", "unknown key at line 3, column 1;", []string{"public_key_path"}},
		"bare token-like key": {"secretToken123 = 1\n[drivers.a]\n", "unknown key at line 1, column 1;", []string{"secretToken123"}},
		"quoted key":          {"'https://u:" + secret + "@r.test' = 1\n[drivers.a]\n", "unknown key at line 1, column 1;", []string{"r.test"}},
		"every key at once": {"exclude_builtin_registry = true\n[drivers.a]\nversions = '1'\n",
			"unknown keys at line 1, column 1; line 3, column 1; check the spelling, or a newer version of dbc may be required to support them", nil},
		"HTTP source unknown key": {httpSource + "'https://u:" + secret + "@x.test' = 1\n", "unknown key at line 6, column 1;", []string{"x.test"}},
		"HTTP source registry key": {httpSource + "name = 'r'\n",
			"driver a: an HTTP source has a key that it does not support; this version of dbc supports type, url, checksum_url, signing_key", []string{"name ="}},
	} {
		t.Run(name, func(t *testing.T) {
			err := decode(tc.contents)
			require.ErrorContains(t, err, tc.want)
			assert.ErrorContains(t, err, path)
			_, msg, found := strings.Cut(err.Error(), ".toml: ")
			require.True(t, found, err.Error())
			for _, hidden := range append([]string{secret}, tc.hidden...) {
				assert.NotContains(t, msg, hidden)
			}
		})
	}
}

// Every way of reading a driver list names its file once in an error, for
// each kind of error that decoding it can report.
func TestDriverListErrorsNameTheFileOnce(t *testing.T) {
	for name, contents := range map[string]string{
		"TOML syntax":      "[drivers\n",
		"unknown key":      "[drivers.a]\nversions = '1'\n",
		"HTTP source":      "[drivers.a]\nversion = '>=1.0.0'\nsource = { type = 'http', url = 'https://h.test/a.tar.gz' }\n",
		"registry setting": "[[registries]]\nurl = ''\n[drivers.a]\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "dbc.toml")
			require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
			once := func(t *testing.T, err error) {
				t.Helper()
				require.Error(t, err)
				assert.Equal(t, 1, strings.Count(err.Error(), "dbc.toml"), err.Error())
			}

			_, err := decodeDriverList(strings.NewReader(contents), path)
			once(t, err)
			_, err = openAndDecodeDriverList(path)
			once(t, err)
			_, err = GetDriverList(path)
			once(t, err)
			t.Chdir(dir)
			_, err = readDriverListFromCWD()
			once(t, err)
		})
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestMarshalDriverManifestList(t *testing.T) {
	data, err := toml.Marshal(DriversList{
		Drivers: map[string]driverSpec{
			"flightsql": {Version: must(semver.NewConstraint(">=1.6.0"))},
		},
	})
	require.NoError(t, err)

	assert.Equal(t, `# dbc driver list
[drivers]
[drivers.flightsql]
version = '>=1.6.0'
`, string(data))
}

func TestMarshalDriverListEmptyTableSection(t *testing.T) {
	// Regression test for go-toml v2.2 → v2.4 upgrade: v2.4 drops the
	// blank line after an empty table section, which changes dbc.toml output.
	//
	// Runs
	// $ dbc init
	// $ dbc add test-driver-1 "test-driver-2>=1.0.0"
	//
	// and asserts on the TOML output
	dir := t.TempDir()
	tomlPath := filepath.Join(dir, "dbc.toml")

	{
		m := InitCmd{Path: tomlPath}.GetModel()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		var out bytes.Buffer
		p := tea.NewProgram(m, tea.WithInput(nil), tea.WithOutput(&out), tea.WithContext(ctx))
		_, err := p.Run()
		require.NoError(t, err)
	}

	{
		m := AddCmd{Path: tomlPath, Driver: []string{"test-driver-1"}}.GetModelCustom(testBaseModel())
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		var out bytes.Buffer
		p := tea.NewProgram(m, tea.WithInput(nil), tea.WithOutput(&out), tea.WithContext(ctx))
		_, err := p.Run()
		require.NoError(t, err)
	}

	{
		m := AddCmd{Path: tomlPath, Driver: []string{"test-driver-2>=1.0.0"}}.GetModelCustom(testBaseModel())
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		var out bytes.Buffer
		p := tea.NewProgram(m, tea.WithInput(nil), tea.WithOutput(&out), tea.WithContext(ctx))
		_, err := p.Run()
		require.NoError(t, err)
	}

	data, err := os.ReadFile(tomlPath)
	require.NoError(t, err)
	assert.Equal(t, `# dbc driver list
[drivers]
[drivers.test-driver-1]
[drivers.test-driver-2]
version = '>=1.0.0'
`, string(data))
}

func TestRegistriesChanged(t *testing.T) {
	t.Run("signing policies", func(t *testing.T) {
		keyA, keyB := armoredTestKey(t, "a"), armoredTestKey(t, "b")
		def := func(armored string) dbc.SigningKeyDefinition {
			return dbc.SigningKeyDefinition{Type: dbc.SigningKeyTypeOpenPGP, PublicKey: &armored}
		}
		list := func(signingKey any, keys map[string]dbc.SigningKeyDefinition) DriversList {
			return DriversList{
				Registries:  []dbc.RegistryEntry{{URL: "https://r.example.com", SigningKey: signingKey}},
				SigningKeys: keys,
			}
		}
		withA := list("k", map[string]dbc.SigningKeyDefinition{"k": def(keyA)})

		columnar, err := os.ReadFile("../../columnar.pubkey")
		require.NoError(t, err)
		assert.False(t, registriesChanged(list(nil, nil), list("columnar", nil)))
		assert.False(t, registriesChanged(list("columnar", nil),
			list("copy", map[string]dbc.SigningKeyDefinition{"copy": def(string(columnar))})))

		assert.False(t, registriesChanged(withA, list("k", map[string]dbc.SigningKeyDefinition{"k": def(keyA)})))
		assert.False(t, registriesChanged(withA, list("renamed", map[string]dbc.SigningKeyDefinition{"renamed": def(keyA)})),
			"renaming a definition keeps the key")
		assert.False(t, registriesChanged(withA, list("k", map[string]dbc.SigningKeyDefinition{"k": def(keyA), "unused": def(keyB)})),
			"a definition that no registry names does not change the resolution")
		assert.True(t, registriesChanged(withA, list("k", map[string]dbc.SigningKeyDefinition{"k": def(keyB)})),
			"replacing the key of a definition changes the resolution")
		assert.True(t, registriesChanged(withA, list(nil, nil)), "the Columnar key instead of a custom key")
		assert.True(t, registriesChanged(withA, list(false, nil)), "unsigned instead of a custom key")
		assert.True(t, registriesChanged(list(nil, nil), list(false, nil)), "unsigned instead of the Columnar key")
		assert.True(t, registriesChanged(withA, list("missing", nil)), "an invalid config is treated as changed")
	})

	t.Run("identical lists compare equal", func(t *testing.T) {
		a := DriversList{Registries: []dbc.RegistryEntry{{URL: "https://a.example.com"}}}
		b := DriversList{Registries: []dbc.RegistryEntry{{URL: "https://a.example.com"}}}
		assert.False(t, registriesChanged(a, b))
	})

	t.Run("different URL compares unequal", func(t *testing.T) {
		a := DriversList{Registries: []dbc.RegistryEntry{{URL: "https://a.example.com"}}}
		b := DriversList{Registries: []dbc.RegistryEntry{{URL: "https://b.example.com"}}}
		assert.True(t, registriesChanged(a, b))
	})

	t.Run("name-only changes are ignored (display-only field)", func(t *testing.T) {
		a := DriversList{Registries: []dbc.RegistryEntry{{URL: "https://a.example.com", Name: "prod"}}}
		b := DriversList{Registries: []dbc.RegistryEntry{{URL: "https://a.example.com", Name: "production"}}}
		assert.False(t, registriesChanged(a, b),
			"renaming a registry must not trigger a false-positive config-drift abort")
	})

	t.Run("trailing slash normalization", func(t *testing.T) {
		a := DriversList{Registries: []dbc.RegistryEntry{{URL: "https://a.example.com/"}}}
		b := DriversList{Registries: []dbc.RegistryEntry{{URL: "https://a.example.com"}}}
		assert.False(t, registriesChanged(a, b))
	})

	t.Run("case-insensitive host", func(t *testing.T) {
		a := DriversList{Registries: []dbc.RegistryEntry{{URL: "https://A.Example.COM"}}}
		b := DriversList{Registries: []dbc.RegistryEntry{{URL: "https://a.example.com"}}}
		assert.False(t, registriesChanged(a, b))
	})

	t.Run("fragment-only changes are ignored (not sent on HTTP requests)", func(t *testing.T) {
		a := DriversList{Registries: []dbc.RegistryEntry{{URL: "https://r.example.com/#a"}}}
		b := DriversList{Registries: []dbc.RegistryEntry{{URL: "https://r.example.com/#b"}}}
		assert.False(t, registriesChanged(a, b),
			"fragments don't affect registry fetches; fragment-only edits must not abort dbc add")
	})

	t.Run("query string changes ARE significant", func(t *testing.T) {
		a := DriversList{Registries: []dbc.RegistryEntry{{URL: "https://r.example.com/?tenant=a"}}}
		b := DriversList{Registries: []dbc.RegistryEntry{{URL: "https://r.example.com/?tenant=b"}}}
		assert.True(t, registriesChanged(a, b),
			"tenant-selector query changes change the effective endpoint and must not be normalized away")
	})

	t.Run("userinfo changes ARE significant", func(t *testing.T) {
		a := DriversList{Registries: []dbc.RegistryEntry{{URL: "https://u1:p@r.example.com"}}}
		b := DriversList{Registries: []dbc.RegistryEntry{{URL: "https://u2:p@r.example.com"}}}
		assert.True(t, registriesChanged(a, b),
			"userinfo changes change the authenticated identity and must not be normalized away")
	})

	t.Run("path segment changes ARE significant", func(t *testing.T) {
		a := DriversList{Registries: []dbc.RegistryEntry{{URL: "https://r.example.com/a"}}}
		b := DriversList{Registries: []dbc.RegistryEntry{{URL: "https://r.example.com/b"}}}
		assert.True(t, registriesChanged(a, b))
	})

	t.Run("exclude_builtin_registries differences compare unequal", func(t *testing.T) {
		a := DriversList{ExcludeBuiltinRegistries: new(true), Registries: []dbc.RegistryEntry{{URL: "https://r.example.com"}}}
		b := DriversList{ExcludeBuiltinRegistries: new(false), Registries: []dbc.RegistryEntry{{URL: "https://r.example.com"}}}
		assert.True(t, registriesChanged(a, b),
			"exclude_builtin_registries=true drops the built-in registries; the merged sets differ")
	})

	t.Run("project exclude_builtin_registries flip is a no-op when the global config excludes them", func(t *testing.T) {
		saved := globalRegistryConfig
		t.Cleanup(func() { globalRegistryConfig = saved })
		globalRegistryConfig = &dbc.GlobalConfig{ExcludeBuiltinRegistries: true}

		a := DriversList{ExcludeBuiltinRegistries: new(true), Registries: []dbc.RegistryEntry{{URL: "https://r.example.com"}}}
		b := DriversList{ExcludeBuiltinRegistries: new(false), Registries: []dbc.RegistryEntry{{URL: "https://r.example.com"}}}
		assert.False(t, registriesChanged(a, b),
			"the global exclusion already removes the built-in registries, so the merged sets are equal")
	})

	t.Run("exact duplicate entries collapse (mergeRegistries dedupes)", func(t *testing.T) {
		// Adding a duplicate registry entry is a no-op because
		// mergeRegistries dedupes. The effective resolution is unchanged.
		a := DriversList{Registries: []dbc.RegistryEntry{{URL: "https://r.example.com"}}}
		b := DriversList{Registries: []dbc.RegistryEntry{
			{URL: "https://r.example.com"},
			{URL: "https://r.example.com"},
		}}
		assert.False(t, registriesChanged(a, b),
			"adding an exact duplicate registry entry doesn't change the merged set")
	})

	t.Run("name-only duplicate rename is a no-op", func(t *testing.T) {
		// Same URLs, different names — merge uses first-wins for Name,
		// and registriesChanged compares only URLs, so this is equal.
		a := DriversList{Registries: []dbc.RegistryEntry{
			{URL: "https://r.example.com", Name: "a"},
			{URL: "https://r.example.com", Name: "b"},
		}}
		b := DriversList{Registries: []dbc.RegistryEntry{
			{URL: "https://r.example.com", Name: "c"},
		}}
		assert.False(t, registriesChanged(a, b))
	})
}

func TestDriversListRegistries(t *testing.T) {
	t.Run("existing dbc.toml without registries still decodes (backward compat)", func(t *testing.T) {
		content := "[drivers]\n[drivers.clickhouse]\nversion = '>=1.0.0'"
		var list DriversList
		require.NoError(t, toml.Unmarshal([]byte(content), &list))
		assert.Len(t, list.Drivers, 1)
		assert.Empty(t, list.Registries)
		assert.Nil(t, list.ExcludeBuiltinRegistries)
	})

	t.Run("dbc.toml with drivers AND registries decodes both", func(t *testing.T) {
		content := "[drivers]\n[drivers.snowflake]\nversion = '>=1.0.0'\n\n[[registries]]\nurl = \"https://custom.example.com\"\nname = \"Custom\""
		var list DriversList
		require.NoError(t, toml.Unmarshal([]byte(content), &list))
		assert.Len(t, list.Drivers, 1)
		require.Len(t, list.Registries, 1)
		assert.Equal(t, "https://custom.example.com", list.Registries[0].URL)
		assert.Equal(t, "Custom", list.Registries[0].Name)
	})

	t.Run("exclude_builtin_registries = false is kept as an explicit false", func(t *testing.T) {
		content := "exclude_builtin_registries = false\n[drivers]"
		var list DriversList
		require.NoError(t, toml.Unmarshal([]byte(content), &list))
		assert.Equal(t, new(false), list.ExcludeBuiltinRegistries, "an explicit false is kept")
	})

	t.Run("exclude_builtin_registries = true parses as true", func(t *testing.T) {
		content := "exclude_builtin_registries = true\n[[registries]]\nurl = \"https://a.example.com\"\n[drivers]"
		var list DriversList
		require.NoError(t, toml.Unmarshal([]byte(content), &list))
		assert.Equal(t, new(true), list.ExcludeBuiltinRegistries)
	})
}

func armoredTestKey(t *testing.T, name string) string {
	t.Helper()
	key, err := crypto.PGP().KeyGeneration().AddUserId(name, name+"@example.invalid").New().GenerateKey()
	require.NoError(t, err)
	pub, err := key.ToPublic()
	require.NoError(t, err)
	armored, err := pub.Armor()
	require.NoError(t, err)
	return armored
}
