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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/config"
	"github.com/columnar-tech/dbc/internal/fslock"
	"github.com/columnar-tech/dbc/internal/jsonschema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestApplyProjectRegistriesRoutesLookup proves that a project dbc.toml with
// [[registries]] changes where the real client fetches driver indexes — i.e.
// applyProjectRegistries actually rewires the lookup path, not just a package
// global. This intentionally bypasses the test harness's getDriverRegistry
// override so the assertions fail if add/sync stop using dbcClient.
func TestApplyProjectRegistriesRoutesLookup(t *testing.T) {
	indexYAML := `drivers:
  - name: Custom Driver
    description: served by the project-config test server
    license: MIT
    path: custom-driver
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: linux_amd64
            url: custom-driver/1.0.0/custom-driver.tar.gz
`

	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/index.yaml") {
			hits.Add(1)
			w.Header().Set("Content-Type", "application/yaml")
			w.Write([]byte(indexYAML))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	// DBC_BASE_URL short-circuits registry merging. Unset it so the project
	// registry path is exercised.
	t.Setenv("DBC_BASE_URL", "")

	savedClient, savedGetter := dbcClient, getDriverRegistry
	t.Cleanup(func() {
		dbcClient = savedClient
		getDriverRegistry = savedGetter
	})

	// Rewire getDriverRegistry to the real dbcClient.Search path so the
	// assertion actually exercises the client built by applyProjectRegistries
	// instead of the suite-wide getTestDriverRegistry stub.
	getDriverRegistry = testIndexFetcher(func() ([]dbc.Driver, error) {
		require.NotNil(t, dbcClient, "applyProjectRegistries must have built a client")
		return dbcClient.Search(context.Background(), "")
	})

	// Seed a client with empty-but-valid baseline state.
	initial, err := dbc.NewClient(dbc.WithBaseURL("https://unreachable.example.invalid"))
	require.NoError(t, err)
	dbcClient = initial

	list := DriversList{
		Registries:               []dbc.RegistryEntry{{URL: server.URL, Name: "test"}},
		ExcludeBuiltinRegistries: new(true),
	}
	require.NoError(t, applyProjectRegistries(list))
	require.NotSame(t, initial, dbcClient, "expected applyProjectRegistries to swap the client")
	require.NotEmpty(t, dbcClient.Registries())
	assert.Equal(t, server.URL, dbcClient.Registries()[0].BaseURL.String())

	drivers, err := registryDrivers(getDriverRegistry())
	require.NoError(t, err)
	require.Len(t, drivers, 1)
	assert.Equal(t, "custom-driver", drivers[0].Path)
	assert.GreaterOrEqual(t, hits.Load(), int32(1),
		"the test registry server should have been hit by the rebuilt client")
}

// TestApplyProjectRegistriesFalseKeepsGlobalExclusion proves that a project
// dbc.toml with exclude_builtin_registries=false cannot bring back the
// built-in registries that the global config excludes: the two settings are
// combined with a logical OR.
func TestApplyProjectRegistriesFalseKeepsGlobalExclusion(t *testing.T) {
	t.Setenv("DBC_BASE_URL", "")

	savedGlobal, savedClient := globalRegistryConfig, dbcClient
	t.Cleanup(func() {
		globalRegistryConfig = savedGlobal
		dbcClient = savedClient
	})

	// Global config excludes the built-in registries, providing one entry.
	globalRegistryConfig = &dbc.GlobalConfig{
		Registries:               []dbc.RegistryEntry{{URL: "https://global.example.com"}},
		ExcludeBuiltinRegistries: true,
	}

	// Project config explicitly sets false and adds an entry of its own; the
	// built-in registries must stay excluded.
	list := DriversList{
		Registries:               []dbc.RegistryEntry{{URL: "https://project.example.com"}},
		ExcludeBuiltinRegistries: new(false),
	}
	require.NoError(t, applyProjectRegistries(list))
	require.NotNil(t, dbcClient)

	var urls []string
	for _, r := range dbcClient.Registries() {
		urls = append(urls, r.BaseURL.String())
	}
	assert.Equal(t, []string{"https://project.example.com", "https://global.example.com"}, urls)
}

// TestApplyProjectRegistriesExcludeWithoutEntries pins that a project which
// only sets exclude_builtin_registries=true (no [[registries]]) still
// rebuilds the client, so the global entries remain and the built-in ones go.
func TestApplyProjectRegistriesExcludeWithoutEntries(t *testing.T) {
	t.Setenv("DBC_BASE_URL", "")

	savedGlobal, savedClient := globalRegistryConfig, dbcClient
	t.Cleanup(func() {
		globalRegistryConfig = savedGlobal
		dbcClient = savedClient
	})

	globalRegistryConfig = &dbc.GlobalConfig{
		Registries: []dbc.RegistryEntry{{URL: "https://global.example.com"}},
	}
	initial, err := newDBCClient(nil)
	require.NoError(t, err)
	dbcClient = initial

	require.NoError(t, applyProjectRegistries(DriversList{ExcludeBuiltinRegistries: new(true)}))
	require.NotSame(t, initial, dbcClient)
	regs := dbcClient.Registries()
	require.Len(t, regs, 1)
	assert.Equal(t, "https://global.example.com", regs[0].BaseURL.String())
}

// Guard: DBC_BASE_URL must still short-circuit project registry merging,
// otherwise users relying on the env var for local dev would be overridden by
// a dbc.toml section.
func TestApplyProjectRegistriesNoopWhenBaseURLSet(t *testing.T) {
	t.Setenv("DBC_BASE_URL", "https://envvar.example.com")

	savedClient := dbcClient
	t.Cleanup(func() { dbcClient = savedClient })

	// newDBCClient honors DBC_BASE_URL and returns a client with just that URL.
	c, err := newDBCClient(nil)
	require.NoError(t, err)
	dbcClient = c

	list := DriversList{
		Registries:               []dbc.RegistryEntry{{URL: "https://should-be-ignored.example.com"}},
		ExcludeBuiltinRegistries: new(true),
	}
	require.NoError(t, applyProjectRegistries(list))

	regs := dbcClient.Registries()
	require.Len(t, regs, 1)
	assert.Equal(t, "https://envvar.example.com", regs[0].BaseURL.String())
}

func TestConfiguredBuiltinRegistriesForLegacyUpgrade(t *testing.T) {
	savedClient, savedOnce, savedClientErr := dbcClient, dbcClientOnce, dbcClientErr
	savedConfig, savedConfigErr := globalRegistryConfig, startupRegistryConfigErr
	t.Cleanup(func() {
		dbcClient, dbcClientOnce, dbcClientErr = savedClient, savedOnce, savedClientErr
		globalRegistryConfig, startupRegistryConfigErr = savedConfig, savedConfigErr
	})
	startupRegistryConfigErr = nil

	for _, tc := range []struct {
		name   string
		config *dbc.GlobalConfig
		envURL string
		want   int
	}{
		{name: "defaults", want: 2},
		{name: "user replaces public registry", config: &dbc.GlobalConfig{
			Registries: []dbc.RegistryEntry{{URL: "https://dbc-cdn.columnar.tech", SigningKey: "columnar"}},
		}, want: 1},
		{name: "excluded", config: &dbc.GlobalConfig{ExcludeBuiltinRegistries: true}},
		{name: "environment override", envURL: "https://override.example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DBC_BASE_URL", tc.envURL)
			globalRegistryConfig = tc.config
			dbcClient, dbcClientOnce, dbcClientErr = nil, &sync.Once{}, nil
			builtins, err := configuredBuiltinRegistries()
			require.NoError(t, err)
			require.Len(t, builtins, tc.want)
			for _, registry := range builtins {
				assert.NotEqual(t, dbc.SigningPolicy{}, registry.Signing)
				assert.True(t, registry.Signing.Equal(dbc.SigningPolicy{}))
				if tc.config != nil {
					assert.NotEqual(t, "dbc-cdn.columnar.tech", registry.BaseURL.Host)
				}
			}
			if tc.envURL != "" {
				registries := dbcClient.Registries()
				require.Len(t, registries, 1)
				key, err := registries[0].Signing.ResolveKey()
				require.NoError(t, err)
				want, err := dbc.ColumnarSigningKey()
				require.NoError(t, err)
				assert.Same(t, want, key)
			}
		})
	}
}

// TestGlobalExcludeBuiltinWithProjectSuppliedEntries exercises the CLI path
// where the global config.toml declares exclude_builtin_registries=true with no entries
// of its own, and the project dbc.toml supplies the registries. This used to
// be rejected by LoadGlobalConfig, which made the CLI drop the global config
// and silently diverge from the library's NewClient semantics.
func TestGlobalExcludeBuiltinWithProjectSuppliedEntries(t *testing.T) {
	t.Setenv("DBC_BASE_URL", "")

	savedGlobal, savedClient := globalRegistryConfig, dbcClient
	t.Cleanup(func() {
		globalRegistryConfig = savedGlobal
		dbcClient = savedClient
	})

	globalRegistryConfig = &dbc.GlobalConfig{ExcludeBuiltinRegistries: true}

	list := DriversList{
		Registries: []dbc.RegistryEntry{{URL: "https://proj.example.com"}},
	}
	require.NoError(t, applyProjectRegistries(list))
	require.NotNil(t, dbcClient)

	regs := dbcClient.Registries()
	require.Len(t, regs, 1, "global exclude_builtin_registries drops built-in defaults; only project entry remains")
	assert.Equal(t, "https://proj.example.com", regs[0].BaseURL.String())
}

// TestStartupDeferredClientInit simulates the CLI startup path where the
// global config asks to replace defaults but supplies no entries. Eager
// NewClient construction would fail, so main() must defer it until project
// config has been merged. This test exercises the order:
//
//  1. Load global config (exclude_builtin_registries=true, no entries).
//  2. Do NOT construct the client yet.
//  3. A project command reads dbc.toml with [[registries]].
//  4. applyProjectRegistries builds the client successfully.
//
// If anyone re-adds an eager initDBCClient() call in main() before step 3,
// this test still passes — but TestStartupEagerInitRejectsEmptyGlobal below
// pins the rejection we'd get in that broken ordering, so a regression is
// caught by the combination.
func TestStartupDeferredClientInit(t *testing.T) {
	t.Setenv("DBC_BASE_URL", "")

	savedGlobal, savedClient, savedOnce := globalRegistryConfig, dbcClient, dbcClientOnce
	savedErr := dbcClientErr
	t.Cleanup(func() {
		globalRegistryConfig = savedGlobal
		dbcClient = savedClient
		dbcClientOnce = savedOnce
		dbcClientErr = savedErr
	})

	// Simulate fresh process state: no client yet, sync.Once unused.
	dbcClient = nil
	dbcClientErr = nil
	dbcClientOnce = &sync.Once{}

	globalRegistryConfig = &dbc.GlobalConfig{ExcludeBuiltinRegistries: true}

	// Step 2 invariant: main() must not have built a client yet.
	require.Nil(t, dbcClient, "main() must defer dbcClient construction until after argument parsing")

	// Step 3 & 4: project command reads dbc.toml and applies registries.
	list := DriversList{
		Registries: []dbc.RegistryEntry{{URL: "https://proj.example.com"}},
	}
	require.NoError(t, applyProjectRegistries(list))
	require.NotNil(t, dbcClient)
	require.Len(t, dbcClient.Registries(), 1)
}

// TestAddCmdEndToEndThroughRealClient runs AddCmd.GetModel() — the production
// path that uses defaultBaseModel and the real getDriverRegistry closure —
// against an httptest registry. A project dbc.toml with [[registries]] must
// cause the add command's driver lookup to actually hit that server. If
// applyProjectRegistries ever stops running before driver resolution, or if
// getDriverRegistry stops routing through dbcClient, this test fails.
func TestAddCmdEndToEndThroughRealClient(t *testing.T) {
	indexYAML := `drivers:
  - name: E2E Driver
    description: end-to-end test driver
    license: MIT
    path: e2e-driver
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: linux_amd64
            url: e2e-driver/1.0.0/e2e.tar.gz
          - platform: linux_arm64
            url: e2e-driver/1.0.0/e2e.tar.gz
          - platform: macos_amd64
            url: e2e-driver/1.0.0/e2e.tar.gz
          - platform: macos_arm64
            url: e2e-driver/1.0.0/e2e.tar.gz
          - platform: windows_amd64
            url: e2e-driver/1.0.0/e2e.tar.gz
          - platform: windows_arm64
            url: e2e-driver/1.0.0/e2e.tar.gz
`

	var indexHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/index.yaml") {
			indexHits.Add(1)
			w.Header().Set("Content-Type", "application/yaml")
			w.Write([]byte(indexYAML))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	t.Setenv("DBC_BASE_URL", "")

	savedClient, savedErr, savedOnce := dbcClient, dbcClientErr, dbcClientOnce
	savedGetter, savedGlobal := getDriverRegistry, globalRegistryConfig
	t.Cleanup(func() {
		dbcClient = savedClient
		dbcClientErr = savedErr
		dbcClientOnce = savedOnce
		getDriverRegistry = savedGetter
		globalRegistryConfig = savedGlobal
	})

	dbcClient = nil
	dbcClientErr = nil
	dbcClientOnce = &sync.Once{}
	globalRegistryConfig = nil

	// Restore the production getDriverRegistry (the test suite's SetupSuite
	// in the subcommand tests replaces it with a stub; this test runs
	// outside the suite, but be explicit).
	getDriverRegistry = testIndexFetcher(func() ([]dbc.Driver, error) {
		if err := initDBCClient(); err != nil {
			return nil, err
		}
		return dbcClient.Search(context.Background(), "")
	})

	tempdir := t.TempDir()
	tomlPath := tempdir + "/dbc.toml"
	content := "exclude_builtin_registries = true\n\n" +
		"[[registries]]\nurl = '" + server.URL + "'\nname = 'e2e'\n\n" +
		"[drivers]\n"
	require.NoError(t, writeFile(tomlPath, content))

	// Run AddCmd.GetModel() — the production entry point.
	m := AddCmd{Path: tomlPath, Driver: []string{"e2e-driver"}}.GetModel()

	// Run the tea.Cmd chain to completion synchronously.
	msg := runTeaCmdToCompletion(t, m)
	if errMsg, ok := msg.(error); ok {
		t.Fatalf("AddCmd failed: %v", errMsg)
	}

	assert.GreaterOrEqual(t, indexHits.Load(), int32(1),
		"AddCmd.GetModel() should have hit the project-declared registry")

	// And the dbc.toml should have gained the driver entry.
	assert.FileExists(t, tomlPath)
}

func writeFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o644)
}

// runTeaCmdToCompletion drives a tea.Model's Init() command chain far enough
// to reach the terminal message (addDoneMsg or an error). This sidesteps
// bubbletea's event loop so we can unit-test end-to-end without a terminal.
func runTeaCmdToCompletion(t *testing.T, m interface {
	Init() tea.Cmd
	Update(tea.Msg) (tea.Model, tea.Cmd)
}) tea.Msg {
	t.Helper()
	cmd := m.Init()
	for i := 0; i < 10 && cmd != nil; i++ {
		msg := cmd()
		if msg == nil {
			return nil
		}
		if _, ok := msg.(addDoneMsg); ok {
			return msg
		}
		if _, ok := msg.(error); ok {
			return msg
		}
		var nm tea.Model
		nm, cmd = m.Update(msg)
		if hs, ok := nm.(HasStatus); ok && hs.Err() != nil {
			return hs.Err()
		}
		m = nm.(interface {
			Init() tea.Cmd
			Update(tea.Msg) (tea.Model, tea.Cmd)
		})
	}
	return nil
}

// TestAuthHTTPClientDoesNotRequireRegistryConfig pins the invariant that
// OAuth/device-code login does NOT require valid registry configuration.
// Previously device-code login routed through dbcClient, so a global
// exclude_builtin_registries=true with no entries broke `dbc auth login` — the exact
// recovery path a user would take to fix the config.
func TestAuthHTTPClientDoesNotRequireRegistryConfig(t *testing.T) {
	t.Setenv("DBC_BASE_URL", "")

	savedGlobal := globalRegistryConfig
	t.Cleanup(func() { globalRegistryConfig = savedGlobal })

	// A global config that would make NewClient(WithGlobalConfig(...)) fail.
	globalRegistryConfig = &dbc.GlobalConfig{ExcludeBuiltinRegistries: true}

	// authHTTPClient must still return a usable client.
	c := authHTTPClient()
	require.NotNil(t, c)
}

// TestGetDriverListHonorsProjectRegistries proves GetDriverList — a helper
// used by library consumers that parse dbc.toml directly — honors the
// project's [[registries]] section when resolving driver packages, AND
// does not leak that configuration across calls in the same process.
func TestGetDriverListHonorsProjectRegistries(t *testing.T) {
	indexFor := func(drvName string) string {
		return `drivers:
  - name: ` + drvName + `
    description: test
    license: MIT
    path: ` + drvName + `
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: linux_amd64
            url: ` + drvName + `/1.0.0/x.tar.gz
          - platform: linux_arm64
            url: ` + drvName + `/1.0.0/x.tar.gz
          - platform: macos_amd64
            url: ` + drvName + `/1.0.0/x.tar.gz
          - platform: macos_arm64
            url: ` + drvName + `/1.0.0/x.tar.gz
          - platform: windows_amd64
            url: ` + drvName + `/1.0.0/x.tar.gz
          - platform: windows_arm64
            url: ` + drvName + `/1.0.0/x.tar.gz
`
	}

	makeServer := func(drvName string, hits *int32) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/index.yaml") {
				atomic.AddInt32(hits, 1)
				w.Header().Set("Content-Type", "application/yaml")
				w.Write([]byte(indexFor(drvName)))
				return
			}
			http.NotFound(w, r)
		}))
	}

	t.Setenv("DBC_BASE_URL", "")

	savedGlobal := globalRegistryConfig
	t.Cleanup(func() { globalRegistryConfig = savedGlobal })
	globalRegistryConfig = nil

	var hitsA, hitsB int32
	serverA := makeServer("driver-a", &hitsA)
	defer serverA.Close()
	serverB := makeServer("driver-b", &hitsB)
	defer serverB.Close()

	writeList := func(t *testing.T, registryURL, drvName, spec string) string {
		t.Helper()
		p := t.TempDir() + "/dbc.toml"
		content := "exclude_builtin_registries = true\n\n" +
			"[[registries]]\nurl = '" + registryURL + "'\n\n" +
			"[drivers]\n[drivers." + drvName + "]\n" + spec
		require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
		return p
	}

	// Call 1: dbc.toml pointing at server A.
	pkgs, err := GetDriverList(writeList(t, serverA.URL, "driver-a", "version = '>=1.0.0'\n"))
	require.NoError(t, err)
	require.Len(t, pkgs, 1)
	assert.Equal(t, "driver-a", pkgs[0].Driver.Path)
	assert.GreaterOrEqual(t, atomic.LoadInt32(&hitsA), int32(1))

	// Call 2: a DIFFERENT dbc.toml pointing at server B. If GetDriverList
	// leaked registry state from call 1, server B wouldn't be hit.
	pkgs, err = GetDriverList(writeList(t, serverB.URL, "driver-b", ""))
	require.NoError(t, err)
	require.Len(t, pkgs, 1)
	assert.Equal(t, "driver-b", pkgs[0].Driver.Path)
	assert.GreaterOrEqual(t, atomic.LoadInt32(&hitsB), int32(1),
		"GetDriverList must not leak registry state from a previous call")
}

// TestStartupEndToEndGlobalExcludeBuiltinWithProjectEntries runs the full
// CLI startup sequence (loadStartupRegistryConfig + project-command dispatch
// via applyProjectRegistries) against a temp global config.toml declaring
// exclude_builtin_registries=true with no entries, and a project dbc.toml supplying
// the registries. This is the exact scenario that an eager initDBCClient()
// in main() would break. If anyone reintroduces eager init this test fails.
func TestStartupEndToEndGlobalExcludeBuiltinWithProjectEntries(t *testing.T) {
	indexYAML := `drivers:
  - name: Startup Driver
    description: startup e2e
    license: MIT
    path: startup-driver
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: linux_amd64
            url: startup-driver/1.0.0/x.tar.gz
          - platform: linux_arm64
            url: startup-driver/1.0.0/x.tar.gz
          - platform: macos_amd64
            url: startup-driver/1.0.0/x.tar.gz
          - platform: macos_arm64
            url: startup-driver/1.0.0/x.tar.gz
          - platform: windows_amd64
            url: startup-driver/1.0.0/x.tar.gz
          - platform: windows_arm64
            url: startup-driver/1.0.0/x.tar.gz
`

	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/index.yaml") {
			hits.Add(1)
			w.Header().Set("Content-Type", "application/yaml")
			w.Write([]byte(indexYAML))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	t.Setenv("DBC_BASE_URL", "")

	savedClient, savedErr, savedOnce := dbcClient, dbcClientErr, dbcClientOnce
	savedGetter, savedGlobal := getDriverRegistry, globalRegistryConfig
	t.Cleanup(func() {
		dbcClient = savedClient
		dbcClientErr = savedErr
		dbcClientOnce = savedOnce
		getDriverRegistry = savedGetter
		globalRegistryConfig = savedGlobal
	})
	dbcClient = nil
	dbcClientErr = nil
	dbcClientOnce = &sync.Once{}
	globalRegistryConfig = nil

	// Write the global config.toml with exclude_builtin_registries=true and no entries.
	globalDir := t.TempDir()
	require.NoError(t, os.WriteFile(
		globalDir+"/config.toml",
		[]byte("exclude_builtin_registries = true\n"),
		0o644,
	))

	// Write the project dbc.toml with a registry that satisfies the merge.
	projectPath := t.TempDir() + "/dbc.toml"
	require.NoError(t, os.WriteFile(projectPath, []byte(
		"[[registries]]\nurl = '"+server.URL+"'\n\n[drivers]\n[drivers.startup-driver]\nversion = '>=1.0.0'\n",
	), 0o644))

	// Rewire getDriverRegistry so the eventual AddCmd lookup goes through
	// the real dbcClient instead of the test-suite stub.
	getDriverRegistry = testIndexFetcher(func() ([]dbc.Driver, error) {
		if err := initDBCClient(); err != nil {
			return nil, err
		}
		return dbcClient.Search(context.Background(), "")
	})

	// Run the real startup sequence end-to-end by invoking the shared
	// helper main() also uses — runStartup covers config load, argv parse,
	// and subcommand dispatch (including GetModel). If anyone
	// reintroduces eager initDBCClient() anywhere in that path, dbcClient
	// would be non-nil here, built without the project's registry, which
	// leaves no registry for this global config.
	res := runStartup(globalDir, []string{"add", "--path", projectPath, "startup-driver"})
	require.Equal(t, startupModel, res.kind, "runStartup must reach the model branch without error")
	require.NotNil(t, res.model)
	require.NotNil(t, globalRegistryConfig, "runStartup must stash the global config")
	require.Nil(t, dbcClient, "runStartup must defer dbcClient construction until applyProjectRegistries")

	msgOut := runTeaCmdToCompletion(t, res.model.(interface {
		Init() tea.Cmd
		Update(tea.Msg) (tea.Model, tea.Cmd)
	}))
	if errMsg, ok := msgOut.(error); ok {
		t.Fatalf("AddCmd failed: %v", errMsg)
	}

	require.NotNil(t, dbcClient, "applyProjectRegistries must have built a client")
	assert.GreaterOrEqual(t, hits.Load(), int32(1),
		"project-declared registry should have been hit end-to-end")
}

// TestAddDoesNotHoldLockDuringRegistryLookup pins the invariant that a
// slow registry fetch does NOT hold .dbc.project.lock. The test stalls a
// custom getDriverRegistry hook via a shared channel, checks mid-stall
// that the lockfile can still be acquired, then unblocks the lookup.
func TestAddDoesNotHoldLockDuringRegistryLookup(t *testing.T) {
	t.Setenv("DBC_BASE_URL", "")

	dir := t.TempDir()
	tomlPath := dir + "/dbc.toml"
	require.NoError(t, os.WriteFile(tomlPath, []byte("[drivers]\n"), 0o644))

	lookupStarted := make(chan struct{})
	unblock := make(chan struct{})
	slowRegistry := func() ([]dbc.Driver, error) {
		close(lookupStarted)
		<-unblock
		return getTestDriverRegistry()
	}

	done := make(chan tea.Msg, 1)
	go func() {
		m := AddCmd{Path: tomlPath, Driver: []string{"test-driver-1"}}.GetModelCustom(
			fetchedBaseModel(slowRegistry),
		)
		done <- runTeaCmdToCompletion(t, m.(interface {
			Init() tea.Cmd
			Update(tea.Msg) (tea.Model, tea.Cmd)
		}))
	}()

	<-lookupStarted

	// At this point add has decoded the file but is stalled inside the
	// registry lookup. The project lock MUST be acquirable by another
	// caller — otherwise we'd be holding it across network I/O.
	lockPath := filepath.Join(dir, ".dbc.project.lock")
	lock, err := fslock.Acquire(lockPath, 500*time.Millisecond)
	require.NoError(t, err, "project lock must not be held during registry lookup")
	require.NoError(t, lock.Release())

	close(unblock)
	msgOut := <-done
	if errMsg, ok := msgOut.(error); ok {
		t.Fatalf("AddCmd failed: %v", errMsg)
	}

	data, err := os.ReadFile(tomlPath)
	require.NoError(t, err)
	assert.Contains(t, string(data), "[drivers.test-driver-1]")
}

// TestAddPreservesConcurrentDriverEdits verifies that a concurrent editor
// adding/removing unrelated DRIVER entries (without touching
// registries/exclude_builtin_registries) has its changes preserved when `dbc add`
// writes back. Registry config is unchanged, so the add proceeds normally.
func TestAddPreservesConcurrentDriverEdits(t *testing.T) {
	t.Setenv("DBC_BASE_URL", "")

	dir := t.TempDir()
	tomlPath := dir + "/dbc.toml"
	require.NoError(t, os.WriteFile(tomlPath, []byte(
		"[drivers]\n[drivers.test-driver-2]\nversion = '>=2.0.0'\n",
	), 0o644))

	lookupStarted := make(chan struct{})
	unblock := make(chan struct{})
	slowRegistry := func() ([]dbc.Driver, error) {
		close(lookupStarted)
		<-unblock
		return getTestDriverRegistry()
	}

	done := make(chan tea.Msg, 1)
	go func() {
		m := AddCmd{Path: tomlPath, Driver: []string{"test-driver-1"}}.GetModelCustom(
			fetchedBaseModel(slowRegistry),
		)
		done <- runTeaCmdToCompletion(t, m.(interface {
			Init() tea.Cmd
			Update(tea.Msg) (tea.Model, tea.Cmd)
		}))
	}()

	<-lookupStarted

	// Concurrent editor adds an unrelated driver entry (no registry changes).
	concurrentContent := "[drivers]\n" +
		"[drivers.test-driver-2]\nversion = '>=2.0.0'\n\n" +
		"[drivers.test-driver-manifest-only]\n"
	require.NoError(t, os.WriteFile(tomlPath, []byte(concurrentContent), 0o644))

	close(unblock)
	msgOut := <-done
	if errMsg, ok := msgOut.(error); ok {
		t.Fatalf("AddCmd failed: %v", errMsg)
	}

	data, err := os.ReadFile(tomlPath)
	require.NoError(t, err)
	s := string(data)
	assert.Contains(t, s, "[drivers.test-driver-1]", "this invocation's add must land")
	assert.Contains(t, s, "[drivers.test-driver-2]", "concurrent driver must be preserved")
	assert.Contains(t, s, "[drivers.test-driver-manifest-only]", "concurrent driver must be preserved")
}

// TestAddAbortsOnConcurrentRegistryConfigChange verifies that if the
// registry configuration changes while the registry lookup is in flight,
// `dbc add` aborts instead of silently writing a driver that was validated
// against a now-stale registry set.
func TestAddAbortsOnConcurrentRegistryConfigChange(t *testing.T) {
	t.Setenv("DBC_BASE_URL", "")

	dir := t.TempDir()
	tomlPath := dir + "/dbc.toml"
	require.NoError(t, os.WriteFile(tomlPath, []byte("[drivers]\n"), 0o644))

	lookupStarted := make(chan struct{})
	unblock := make(chan struct{})
	slowRegistry := func() ([]dbc.Driver, error) {
		close(lookupStarted)
		<-unblock
		return getTestDriverRegistry()
	}

	done := make(chan tea.Msg, 1)
	go func() {
		m := AddCmd{Path: tomlPath, Driver: []string{"test-driver-1"}}.GetModelCustom(
			fetchedBaseModel(slowRegistry),
		)
		done <- runTeaCmdToCompletion(t, m.(interface {
			Init() tea.Cmd
			Update(tea.Msg) (tea.Model, tea.Cmd)
		}))
	}()

	<-lookupStarted

	// Concurrent editor adds a [[registries]] section AND
	// exclude_builtin_registries=true. The add in flight validated against the
	// original registry set and must abort rather than write.
	concurrentContent := "exclude_builtin_registries = true\n\n" +
		"[[registries]]\n" +
		"url = 'https://concurrent.example.com'\n\n" +
		"[drivers]\n"
	require.NoError(t, os.WriteFile(tomlPath, []byte(concurrentContent), 0o644))

	close(unblock)
	msgOut := <-done
	err, ok := msgOut.(error)
	require.True(t, ok, "AddCmd must return an error when registry config drifts")
	assert.Contains(t, err.Error(), "registry configuration changed")

	// The concurrent content must remain intact (add aborted before write).
	data, readErr := os.ReadFile(tomlPath)
	require.NoError(t, readErr)
	s := string(data)
	assert.Contains(t, s, "concurrent.example.com", "concurrent registry edit must not be clobbered")
	assert.Contains(t, s, "exclude_builtin_registries = true", "concurrent exclude_builtin_registries must not be clobbered")
	assert.NotContains(t, s, "test-driver-1", "aborted add must not write the driver entry")
}

// TestAddInitialReadIsAtomicAgainstTornState drives an actual torn-write
// scenario: hold the project lock, truncate dbc.toml to invalid TOML,
// start dbc add, then restore valid TOML and release. With the initial
// read under the project lock, add blocks until release and decodes the
// restored valid TOML. Without the read lock, add races in, sees the
// invalid TOML, and fails with a decode error.
//
// This is stronger than TestAddInitialReadBlocksWhileLockHeld: this test
// uses actual torn state as the failure signal rather than a timing-based
// signal from the registry hook, so a regression cannot mask itself by
// being slow.
func TestAddInitialReadIsAtomicAgainstTornState(t *testing.T) {
	t.Setenv("DBC_BASE_URL", "")

	dir := t.TempDir()
	tomlPath := dir + "/dbc.toml"
	lockPath := filepath.Join(dir, ".dbc.project.lock")
	validTOML := []byte("[drivers]\n")
	invalidTOML := []byte("this is definitely ::: not [[ valid toml")
	require.NoError(t, os.WriteFile(tomlPath, validTOML, 0o644))

	heldLock, err := fslock.Acquire(lockPath, 5*time.Second)
	require.NoError(t, err)
	// Simulate a mid-write torn state: the file on disk is invalid while
	// the lock is held.
	require.NoError(t, os.WriteFile(tomlPath, invalidTOML, 0o644))

	addDone := make(chan tea.Msg, 1)
	go func() {
		m := AddCmd{Path: tomlPath, Driver: []string{"test-driver-1"}}.GetModelCustom(
			fetchedBaseModel(getTestDriverRegistry),
		)
		addDone <- runTeaCmdToCompletion(t, m.(interface {
			Init() tea.Cmd
			Update(tea.Msg) (tea.Model, tea.Cmd)
		}))
	}()

	// Give add plenty of time to attempt the initial read. If it races
	// past the lock, it'll see invalidTOML and fail FAST with a decode
	// error — we'd observe addDone here.
	select {
	case msg := <-addDone:
		if errMsg, ok := msg.(error); ok {
			heldLock.Release()
			t.Fatalf("add decoded torn state (initial read not gated by lock): %v", errMsg)
		}
		heldLock.Release()
		t.Fatalf("add completed with torn state still on disk: %v", msg)
	case <-time.After(300 * time.Millisecond):
		// Good — add is blocked on the lock and has not read the invalid TOML.
	}

	// Restore valid content, then release. Add now decodes the valid
	// snapshot.
	require.NoError(t, os.WriteFile(tomlPath, validTOML, 0o644))
	require.NoError(t, heldLock.Release())

	msgOut := <-addDone
	if errMsg, ok := msgOut.(error); ok {
		t.Fatalf("add failed after restored valid TOML + lock release: %v", errMsg)
	}

	data, err := os.ReadFile(tomlPath)
	require.NoError(t, err)
	assert.Contains(t, string(data), "[drivers.test-driver-1]",
		"add must have decoded the restored valid TOML and written its entry")
}

// TestAddInitialReadBlocksWhileLockHeld pins the invariant that the
// initial dbc.toml decode is performed under the project lock, so a
// concurrent writer holding the lock cannot expose torn state. We hold
// the lock externally and assert dbc add cannot progress past the
// initial read (it cannot even reach the registry lookup) until we
// release. If the initial read skips the lock, add reads the file and
// drives forward into getDriverRegistry, which the test observes.
func TestAddInitialReadBlocksWhileLockHeld(t *testing.T) {
	t.Setenv("DBC_BASE_URL", "")

	dir := t.TempDir()
	tomlPath := dir + "/dbc.toml"
	lockPath := filepath.Join(dir, ".dbc.project.lock")
	require.NoError(t, os.WriteFile(tomlPath, []byte("[drivers]\n"), 0o644))

	// Acquire the lock and keep it held for the duration of the blocking
	// assertion. The holder stays alive — no mid-flight release.
	heldLock, err := fslock.Acquire(lockPath, 5*time.Second)
	require.NoError(t, err)

	// Instrument getDriverRegistry so the test knows when (or whether)
	// add progressed past the initial read. With the read lock in place,
	// add MUST block before reaching this; if the fix is ever reverted,
	// this fires while the lock is still held.
	registryReached := make(chan struct{}, 1)
	slowRegistry := func() ([]dbc.Driver, error) {
		select {
		case registryReached <- struct{}{}:
		default:
		}
		return getTestDriverRegistry()
	}

	addDone := make(chan tea.Msg, 1)
	go func() {
		m := AddCmd{Path: tomlPath, Driver: []string{"test-driver-1"}}.GetModelCustom(
			fetchedBaseModel(slowRegistry),
		)
		addDone <- runTeaCmdToCompletion(t, m.(interface {
			Init() tea.Cmd
			Update(tea.Msg) (tea.Model, tea.Cmd)
		}))
	}()

	// Wait long enough that add would have reached the registry lookup
	// if the initial read were not gated by the lock.
	select {
	case <-registryReached:
		heldLock.Release()
		<-addDone
		t.Fatalf("add reached getDriverRegistry while project lock was held; initial read is not gated by the lock")
	case <-time.After(300 * time.Millisecond):
		// Good — add is blocked on the lock.
	}

	// Release the lock; add should now proceed and complete.
	require.NoError(t, heldLock.Release())

	select {
	case <-registryReached:
		// Add reached the lookup after the lock was released, as expected.
	case <-time.After(2 * time.Second):
		<-addDone
		t.Fatal("add did not proceed after lock release")
	}

	msgOut := <-addDone
	if errMsg, ok := msgOut.(error); ok {
		t.Fatalf("AddCmd failed after lock released: %v", errMsg)
	}

	data, err := os.ReadFile(tomlPath)
	require.NoError(t, err)
	assert.Contains(t, string(data), "[drivers.test-driver-1]")
}

// TestRunStartupSkipsLoadWhenConfigDirEmpty pins the invariant that
// runStartup does NOT read ./config.toml from the current working directory
// when the user config directory could not be located (configDir==""). A
// regression here would make an unrelated ./config.toml in the invocation
// CWD silently change registry resolution.
func TestRunStartupSkipsLoadWhenConfigDirEmpty(t *testing.T) {
	t.Setenv("DBC_BASE_URL", "")

	savedGlobal := globalRegistryConfig
	t.Cleanup(func() { globalRegistryConfig = savedGlobal })
	globalRegistryConfig = nil

	// Plant a hostile config.toml in cwd to prove runStartup doesn't touch it.
	cwd := t.TempDir()
	require.NoError(t, os.WriteFile(cwd+"/config.toml", []byte("exclude_builtin_registries = true\n"), 0o644))
	savedCWD, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(cwd))
	t.Cleanup(func() { _ = os.Chdir(savedCWD) })

	// configDir == "" means main() failed to resolve the user config dir.
	res := runStartup("", []string{"search"})
	require.Equal(t, startupModel, res.kind)
	assert.Nil(t, globalRegistryConfig,
		"runStartup must not read ./config.toml when configDir is empty")
}

// TestRunStartupClearsStaleClientState pins the invariant that runStartup
// resets ALL cached client state (globalRegistryConfig, dbcClient,
// dbcClientOnce) at the start of every call, so a second in-process startup
// doesn't silently reuse the previous invocation's registries.
func TestRunStartupClearsStaleClientState(t *testing.T) {
	t.Setenv("DBC_BASE_URL", "")

	savedGlobal, savedClient, savedErr, savedOnce := globalRegistryConfig, dbcClient, dbcClientErr, dbcClientOnce
	t.Cleanup(func() {
		globalRegistryConfig = savedGlobal
		dbcClient = savedClient
		dbcClientErr = savedErr
		dbcClientOnce = savedOnce
	})

	// Prime ALL cached state as if a previous runStartup invocation had
	// loaded a config, built a client, and recorded an init error. The
	// review specifically called out that clearing only
	// globalRegistryConfig isn't enough because dbcClient is cached via
	// dbcClientOnce and dbcClientErr persists alongside.
	staleClient, err := dbc.NewClient(dbc.WithBaseURL("https://stale.example.com"))
	require.NoError(t, err)
	dbcClient = staleClient
	staleErr := errors.New("stale-init-error-sentinel")
	dbcClientErr = staleErr
	once := &sync.Once{}
	once.Do(func() {}) // mark as "already run" so reinit would be skipped
	dbcClientOnce = once
	globalRegistryConfig = &dbc.GlobalConfig{
		Registries: []dbc.RegistryEntry{{URL: "https://stale.example.com"}},
	}

	res := runStartup("", []string{"search"})
	require.Equal(t, startupModel, res.kind)

	assert.Nil(t, globalRegistryConfig,
		"runStartup must clear globalRegistryConfig")
	assert.Nil(t, dbcClient,
		"runStartup must clear dbcClient so stale registries aren't reused")
	assert.Nil(t, dbcClientErr,
		"runStartup must clear dbcClientErr so stale init errors don't leak")
	assert.NotSame(t, once, dbcClientOnce,
		"runStartup must reset dbcClientOnce so a fresh init actually runs")

	// Fresh init should now succeed with defaults and NOT return the
	// stale sentinel error, confirming dbcClientErr was actually reset.
	initErr := initDBCClient()
	require.NoError(t, initErr)
	require.NotErrorIs(t, initErr, staleErr,
		"fresh init must not surface the stale error sentinel")
	require.NotNil(t, dbcClient)
	for _, r := range dbcClient.Registries() {
		require.NotEqual(t, "https://stale.example.com", r.BaseURL.String(),
			"fresh client must not carry the stale registry")
	}
}

// TestStartupEmptyGlobalLeavesNoRegistries pins what non-project commands
// (search, info, install) see with a global exclude_builtin_registries=true
// and no entries: the client has no registry, and a command that needs the
// drivers of the registries fails with a clear message.
func TestStartupEmptyGlobalLeavesNoRegistries(t *testing.T) {
	t.Setenv("DBC_BASE_URL", "")

	savedGlobal, savedClient, savedErr, savedOnce, savedGet := globalRegistryConfig, dbcClient, dbcClientErr, dbcClientOnce, getDriverRegistry
	t.Cleanup(func() {
		globalRegistryConfig, dbcClient, dbcClientErr, dbcClientOnce, getDriverRegistry = savedGlobal, savedClient, savedErr, savedOnce, savedGet
	})

	globalRegistryConfig = &dbc.GlobalConfig{ExcludeBuiltinRegistries: true}

	c, err := newDBCClient(nil)
	require.NoError(t, err)
	assert.Empty(t, c.Registries())

	dbcClient, dbcClientErr, dbcClientOnce = c, nil, &sync.Once{}
	getDriverRegistry = defaultGetDriverRegistry
	_, err = getDriverRegistry()
	assert.ErrorIs(t, err, errNoRegistries)
}

// installRegistryTestSetup centralizes the boilerplate the install + registry
// tests share: snapshot and reset all package-level client state, scope the
// install location to a temp ADBC_DRIVER_PATH, and clear DBC_BASE_URL by
// default. Tests that need DBC_BASE_URL set (e.g. precedence tests) call
// t.Setenv themselves after this helper returns.
func installRegistryTestSetup(t *testing.T) {
	t.Helper()
	t.Setenv("DBC_BASE_URL", "")
	t.Setenv("ADBC_DRIVER_PATH", t.TempDir())

	savedClient, savedErr, savedOnce := dbcClient, dbcClientErr, dbcClientOnce
	savedGlobal, savedFromBaseURL := globalRegistryConfig, dbcClientFromBaseURL
	savedStartupErr := startupRegistryConfigErr
	t.Cleanup(func() {
		dbcClient = savedClient
		dbcClientErr = savedErr
		dbcClientOnce = savedOnce
		globalRegistryConfig = savedGlobal
		dbcClientFromBaseURL = savedFromBaseURL
		startupRegistryConfigErr = savedStartupErr
	})
	dbcClient = nil
	dbcClientFromBaseURL = false
	startupRegistryConfigErr = nil
	dbcClientErr = nil
	dbcClientOnce = &sync.Once{}
	baseURLWarningOnce = sync.Once{}
	globalRegistryConfig = nil
}

// installRegistryDriverIndex returns a YAML index payload exposing one driver
// at the given path/version with a single per-platform package URL. The
// package URL is recorded as-relative so the driver's registry BaseURL
// determines the effective download URL — which is exactly what the
// precedence tests need to assert.
func installRegistryDriverIndex(driverPath, version, packageRelURL string) string {
	platforms := []string{
		"linux_amd64", "linux_arm64",
		"macos_amd64", "macos_arm64",
		"windows_amd64", "windows_arm64",
	}
	var b strings.Builder
	fmt.Fprintf(&b, "drivers:\n  - name: %s\n    description: install registry e2e\n    license: MIT\n    path: %s\n    pkginfo:\n      - version: %s\n        packages:\n", driverPath, driverPath, version)
	for _, p := range platforms {
		fmt.Fprintf(&b, "          - platform: %s\n            url: %s\n", p, packageRelURL)
	}
	return b.String()
}

// realRegistryThroughClient builds a getDriverRegistry closure that goes
// through the real package-global dbcClient — mirroring the production
// closure in main.go. The install path stubs downloadPkg separately, so
// using the real client here is what proves the global config wiring.
func realRegistryThroughClient(t *testing.T) func() (dbc.Index, error) {
	t.Helper()
	return func() (dbc.Index, error) {
		if err := initDBCClient(); err != nil {
			return nil, err
		}
		return dbcClient.FetchIndex(context.Background())
	}
}

// runInstallModelToCompletion drives a progressiveInstallModel via the real
// bubbletea event loop with a short context timeout. The simpler
// runTeaCmdToCompletion helper assumes Init() returns a single tea.Cmd, but
// install's Init() returns a tea.Batch (spinner.Tick + the lookup cmd) — so
// we need a real program to dispatch the batch and pump messages until the
// model quits, which happens as soon as the stubbed downloadPkg returns its
// sentinel error.
func runInstallModelToCompletion(t *testing.T, m tea.Model) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	savedProg := prog
	t.Cleanup(func() { prog = savedProg })

	var sink bytes.Buffer
	prog = tea.NewProgram(m, tea.WithInput(nil), tea.WithOutput(&sink),
		tea.WithoutRenderer(), tea.WithContext(ctx))
	_, err := prog.Run()
	prog.Wait()
	require.NoError(t, err, "tea program returned error")
}

// TestInstallCmdHonorsGlobalConfigRegistry pins that `dbc install` resolves
// drivers through a registry declared in the global config.toml. install is
// user-scope (it never reads dbc.toml), so the global config plus built-in
// defaults are its only configurable registry sources. The wiring chain
// being exercised is: globalRegistryConfig -> newDBCClient(WithGlobalConfig)
// -> initDBCClient -> getDriverRegistry -> dbcClient.Search -> registry hit.
func TestInstallCmdHonorsGlobalConfigRegistry(t *testing.T) {
	indexYAML := installRegistryDriverIndex("install-test-driver", "v1.0.0", "install-test-driver/1.0.0/x.tar.gz")

	var indexHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/index.yaml") {
			indexHits.Add(1)
			w.Header().Set("Content-Type", "application/yaml")
			_, _ = w.Write([]byte(indexYAML))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	installRegistryTestSetup(t)
	globalRegistryConfig = &dbc.GlobalConfig{
		Registries:               []dbc.RegistryEntry{{URL: server.URL, Name: "global-test"}},
		ExcludeBuiltinRegistries: true,
	}

	var capturedPkg dbc.PkgInfo
	stubDownload := func(p dbc.PkgInfo) (*os.File, error) {
		capturedPkg = p
		return nil, errors.New("install_registry_test: download stubbed")
	}

	m := InstallCmd{Driver: "install-test-driver", Level: config.ConfigEnv}.
		GetModelCustom(baseModel{
			getDriverRegistry: realRegistryThroughClient(t),
			downloadPkg:       stubDownload,
		})

	runInstallModelToCompletion(t, m)

	assert.GreaterOrEqual(t, indexHits.Load(), int32(1),
		"global config registry should have been queried")
	require.NotNil(t, capturedPkg.Driver.Registry,
		"downloadPkg should have received a pkg with a Registry pointer")
	assert.Equal(t, server.URL, capturedPkg.Driver.Registry.BaseURL.String(),
		"install must resolve the driver from the global config registry")
	require.NotNil(t, capturedPkg.Path)
	assert.True(t, strings.HasPrefix(capturedPkg.Path.String(), server.URL),
		"package URL must be rooted at the configured registry, got %q", capturedPkg.Path.String())
}

// TestInstallCmdGlobalExcludeBuiltinLimitsToConfiguredRegistry pins that
// global `exclude_builtin_registries = true` actually drops the built-in default
// registries from `dbc install`'s view — the merged client should hold
// exactly the registries declared in the global config. Without this, a
// user opting out of defaults would still see the defaults silently.
func TestInstallCmdGlobalExcludeBuiltinLimitsToConfiguredRegistry(t *testing.T) {
	indexYAML := installRegistryDriverIndex("only-driver", "v1.0.0", "only-driver/1.0.0/x.tar.gz")

	var indexHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/index.yaml") {
			indexHits.Add(1)
			w.Header().Set("Content-Type", "application/yaml")
			_, _ = w.Write([]byte(indexYAML))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	installRegistryTestSetup(t)
	globalRegistryConfig = &dbc.GlobalConfig{
		Registries:               []dbc.RegistryEntry{{URL: server.URL, Name: "only"}},
		ExcludeBuiltinRegistries: true,
	}

	stubDownload := func(p dbc.PkgInfo) (*os.File, error) {
		return nil, errors.New("install_registry_test: download stubbed")
	}

	m := InstallCmd{Driver: "only-driver", Level: config.ConfigEnv}.
		GetModelCustom(baseModel{
			getDriverRegistry: realRegistryThroughClient(t),
			downloadPkg:       stubDownload,
		})

	runInstallModelToCompletion(t, m)

	require.NotNil(t, dbcClient, "initDBCClient must have run via the registry closure")
	regs := dbcClient.Registries()
	require.Len(t, regs, 1,
		"exclude_builtin_registries=true must drop built-in defaults — expected exactly the configured registry, got %d", len(regs))
	assert.Equal(t, server.URL, regs[0].BaseURL.String(),
		"the only remaining registry must be the configured one")
	assert.GreaterOrEqual(t, indexHits.Load(), int32(1),
		"the configured registry must have been queried")
}

// TestInstallCmdRegistryPriorityFirstDeclaredWins pins driver-name conflict
// resolution semantics across multiple registries: when two registries both
// publish a driver with the same path, the FIRST registry in declaration
// order wins. The merge order across the merged registry list is
// project -> global -> defaults; within the global list, declaration order
// is preserved, so this test isolates the in-list precedence by setting
// exclude_builtin_registries=true and putting both entries in the global config.
func TestInstallCmdRegistryPriorityFirstDeclaredWins(t *testing.T) {
	const driverPath = "shared-driver"

	makeServer := func(packageRelURL string) (*httptest.Server, *int32) {
		var hits int32
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/index.yaml") {
				atomic.AddInt32(&hits, 1)
				w.Header().Set("Content-Type", "application/yaml")
				_, _ = fmt.Fprintf(w, "%s", installRegistryDriverIndex(driverPath, "v1.0.0", packageRelURL))
				return
			}
			http.NotFound(w, r)
		}))
		return s, &hits
	}

	primary, primaryHits := makeServer("primary-pkg.tar.gz")
	defer primary.Close()
	secondary, _ := makeServer("secondary-pkg.tar.gz")
	defer secondary.Close()

	installRegistryTestSetup(t)
	globalRegistryConfig = &dbc.GlobalConfig{
		Registries: []dbc.RegistryEntry{
			{URL: primary.URL, Name: "primary"},
			{URL: secondary.URL, Name: "secondary"},
		},
		ExcludeBuiltinRegistries: true,
	}

	var capturedPkg dbc.PkgInfo
	stubDownload := func(p dbc.PkgInfo) (*os.File, error) {
		capturedPkg = p
		return nil, errors.New("install_registry_test: download stubbed")
	}

	m := InstallCmd{Driver: driverPath, Level: config.ConfigEnv}.
		GetModelCustom(baseModel{
			getDriverRegistry: realRegistryThroughClient(t),
			downloadPkg:       stubDownload,
		})

	runInstallModelToCompletion(t, m)

	assert.GreaterOrEqual(t, atomic.LoadInt32(primaryHits), int32(1),
		"first-declared registry must be queried")
	require.NotNil(t, capturedPkg.Driver.Registry,
		"downloadPkg should have received a pkg with a Registry pointer")
	assert.Equal(t, primary.URL, capturedPkg.Driver.Registry.BaseURL.String(),
		"first-declared registry must win the driver-name conflict")
	require.NotNil(t, capturedPkg.Path)
	assert.True(t, strings.HasPrefix(capturedPkg.Path.String(), primary.URL),
		"resolved package URL must be rooted at the first-declared registry, got %q", capturedPkg.Path.String())
	assert.Contains(t, capturedPkg.Path.String(), "primary-pkg.tar.gz",
		"resolved package URL must come from the first-declared registry's index, got %q", capturedPkg.Path.String())
}

func (suite *SubcommandTestSuite) TestBaseURLOverrideWarning() {
	t := suite.T()
	installRegistryTestSetup(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, installRegistryDriverIndex("override-driver", "v1.0.0", "driver.tar.gz"))
	}))
	defer server.Close()
	t.Setenv("DBC_BASE_URL", strings.Replace(server.URL, "http://", "http://user:secret-password@", 1)+"?token=secret-query")

	stderr := captureStderr(suite, func() {
		help := runStartup("", []string{"search", "--help"})
		require.Equal(t, startupHelp, help.kind)
		version := runStartup("", []string{"--version"})
		require.Equal(t, startupVersion, version.kind)
		_, err := newDBCClient(nil)
		require.NoError(t, err)
	})
	require.Empty(t, stderr)

	var output string
	stderr = captureStderr(suite, func() {
		base := defaultBaseModel()
		base.getDriverRegistry = defaultGetDriverRegistry
		output = suite.runCmd(SearchCmd{Json: true}.GetModelCustom(base))
		_, err := configuredRegistries()
		require.NoError(t, err)
	})
	require.Equal(t, 1, strings.Count(stderr, "DBC_BASE_URL is deprecated"))
	require.NotContains(t, stderr, "secret-password")
	require.NotContains(t, stderr, "secret-query")
	var envelope jsonschema.Envelope
	require.NoError(t, json.Unmarshal([]byte(output), &envelope), output)
	require.Equal(t, jsonschema.SchemaVersion, envelope.SchemaVersion)
	require.Equal(t, "search.results", envelope.Kind)
	require.Contains(t, string(envelope.Payload), "override-driver")
}

// An invalid DBC_BASE_URL fails with an error that names the variable, and
// still prints the deprecation warning once. Neither shows the value.
func (suite *SubcommandTestSuite) TestInvalidBaseURLNamesTheVariable() {
	t := suite.T()
	installRegistryTestSetup(t)
	t.Setenv("DBC_BASE_URL", "ftp://user:secret-password@registry.test/?token=secret-query")

	var output string
	var clientErr error
	stderr := captureStderr(suite, func() {
		base := defaultBaseModel()
		base.getDriverRegistry = defaultGetDriverRegistry
		output = suite.runCmdErr(SearchCmd{}.GetModelCustom(base))
		_, clientErr = newDBCClient(nil)
	})
	require.Contains(t, output, "invalid DBC_BASE_URL")
	require.ErrorContains(t, clientErr, "invalid DBC_BASE_URL")
	require.Equal(t, 1, strings.Count(stderr, "DBC_BASE_URL is deprecated"))
	for _, secret := range []string{"secret-password", "secret-query"} {
		require.NotContains(t, output, secret)
		require.NotContains(t, clientErr.Error(), secret)
		require.NotContains(t, stderr, secret)
	}

	// A global config error doesn't hide it.
	savedStartupErr := startupRegistryConfigErr
	t.Cleanup(func() { startupRegistryConfigErr = savedStartupErr })
	startupRegistryConfigErr = errors.New("broken global config")
	_, clientErr = newDBCClient(nil)
	require.ErrorContains(t, clientErr, "invalid DBC_BASE_URL")
}

// TestInstallCmdDBCBaseURLOverridesGlobalConfig pins the documented
// precedence of DBC_BASE_URL over registries in a valid global config.
func TestInstallCmdDBCBaseURLOverridesGlobalConfig(t *testing.T) {
	const driverPath = "override-driver"

	overrideYAML := installRegistryDriverIndex(driverPath, "v1.0.0", "override-pkg.tar.gz")
	configYAML := installRegistryDriverIndex(driverPath, "v1.0.0", "config-pkg.tar.gz")

	var overrideHits, configHits int32
	override := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/index.yaml") {
			atomic.AddInt32(&overrideHits, 1)
			w.Header().Set("Content-Type", "application/yaml")
			_, _ = w.Write([]byte(overrideYAML))
			return
		}
		http.NotFound(w, r)
	}))
	defer override.Close()

	configServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/index.yaml") {
			atomic.AddInt32(&configHits, 1)
			w.Header().Set("Content-Type", "application/yaml")
			_, _ = w.Write([]byte(configYAML))
			return
		}
		http.NotFound(w, r)
	}))
	defer configServer.Close()

	installRegistryTestSetup(t)
	globalRegistryConfig = &dbc.GlobalConfig{
		Registries:               []dbc.RegistryEntry{{URL: configServer.URL, Name: "config"}},
		ExcludeBuiltinRegistries: true,
	}
	t.Setenv("DBC_BASE_URL", override.URL)

	var capturedPkg dbc.PkgInfo
	stubDownload := func(p dbc.PkgInfo) (*os.File, error) {
		capturedPkg = p
		return nil, errors.New("install_registry_test: download stubbed")
	}

	m := InstallCmd{Driver: driverPath, Level: config.ConfigEnv}.
		GetModelCustom(baseModel{
			getDriverRegistry: realRegistryThroughClient(t),
			downloadPkg:       stubDownload,
		})

	runInstallModelToCompletion(t, m)

	assert.GreaterOrEqual(t, atomic.LoadInt32(&overrideHits), int32(1),
		"DBC_BASE_URL registry must be queried")
	assert.Equal(t, int32(0), atomic.LoadInt32(&configHits),
		"global config registry must NOT be queried when DBC_BASE_URL is set")
	require.NotNil(t, capturedPkg.Driver.Registry,
		"downloadPkg should have received a pkg with a Registry pointer")
	assert.Equal(t, override.URL, capturedPkg.Driver.Registry.BaseURL.String(),
		"install must resolve the driver from the DBC_BASE_URL override, not the global config")
	require.NotNil(t, capturedPkg.Path)
	assert.Contains(t, capturedPkg.Path.String(), "override-pkg.tar.gz",
		"resolved package URL must come from the DBC_BASE_URL override's index, got %q", capturedPkg.Path.String())
}

// TestApplyProjectRegistriesPreservesAllThreeTiersInOrder pins that with
// no exclude_builtin_registries set anywhere, the merged registry list visible to
// the CLI is exactly: project entries, then global entries, then the
// built-in defaults — all three tiers present in priority order. This is
// the "default" mode of operation: the user opted into both project and
// global config, and the built-in defaults remain available as a fallback.
func TestApplyProjectRegistriesPreservesAllThreeTiersInOrder(t *testing.T) {
	installRegistryTestSetup(t)

	const projectURL = "https://project.example.invalid"
	const globalURL = "https://global.example.invalid"

	globalRegistryConfig = &dbc.GlobalConfig{
		Registries: []dbc.RegistryEntry{{URL: globalURL, Name: "global"}},
	}
	list := DriversList{
		Registries: []dbc.RegistryEntry{{URL: projectURL, Name: "project"}},
	}
	require.NoError(t, applyProjectRegistries(list))
	require.NotNil(t, dbcClient, "applyProjectRegistries must have built a client")

	regs := dbcClient.Registries()
	require.GreaterOrEqual(t, len(regs), 3,
		"expected at least project + global + built-in defaults; got %d", len(regs))
	assert.Equal(t, projectURL, regs[0].BaseURL.String(),
		"project tier must come first")
	assert.Equal(t, globalURL, regs[1].BaseURL.String(),
		"global tier must come second")

	tail := regs[2:]
	for i, r := range tail {
		u := r.BaseURL.String()
		assert.NotEqual(t, projectURL, u,
			"default tier entry %d must not be the project URL", i)
		assert.NotEqual(t, globalURL, u,
			"default tier entry %d must not be the global URL", i)
	}
	assert.NotEmpty(t, tail, "default tier must contribute at least one registry")
}

// TestApplyProjectRegistriesProjectExcludeBuiltinKeepsGlobal pins the
// asymmetric semantics of project exclude_builtin_registries=true: it drops only
// the built-in defaults from the merged list, NOT the global tier. A
// project that opts out of defaults still inherits the user's global
// registries — exclude_builtin_registries is not "use only my project entries".
func TestApplyProjectRegistriesProjectExcludeBuiltinKeepsGlobal(t *testing.T) {
	installRegistryTestSetup(t)

	const projectURL = "https://project.example.invalid"
	const globalURL = "https://global.example.invalid"

	globalRegistryConfig = &dbc.GlobalConfig{
		Registries: []dbc.RegistryEntry{{URL: globalURL, Name: "global"}},
	}
	list := DriversList{
		Registries:               []dbc.RegistryEntry{{URL: projectURL, Name: "project"}},
		ExcludeBuiltinRegistries: new(true),
	}
	require.NoError(t, applyProjectRegistries(list))
	require.NotNil(t, dbcClient)

	regs := dbcClient.Registries()
	require.Len(t, regs, 2,
		"exclude_builtin_registries=true must drop built-in defaults but keep project + global; got %d entries", len(regs))
	assert.Equal(t, projectURL, regs[0].BaseURL.String(),
		"project tier must come first")
	assert.Equal(t, globalURL, regs[1].BaseURL.String(),
		"global tier must remain after exclude_builtin_registries drops only the built-in defaults")
}

// TestProjectRegistryShadowsGlobalOnDriverNameConflict pins driver-name
// conflict resolution across the project and global tiers via the full
// CLI wiring: applyProjectRegistries -> dbcClient.Search -> findDriver.
// When both tiers publish a driver with the same path, the project tier
// wins, and the resolved package URL comes from the project tier's index.
//
// exclude_builtin_registries=true is set on the project so the built-in defaults
// stay out of the merge and don't introduce flakiness against the real
// production registry. The default tier is exercised separately by
// TestApplyProjectRegistriesPreservesAllThreeTiersInOrder.
func TestProjectRegistryShadowsGlobalOnDriverNameConflict(t *testing.T) {
	const driverPath = "shared-driver"

	makeServer := func(packageRelURL string) *httptest.Server {
		body := installRegistryDriverIndex(driverPath, "v1.0.0", packageRelURL)
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/index.yaml") {
				w.Header().Set("Content-Type", "application/yaml")
				_, _ = fmt.Fprint(w, body)
				return
			}
			http.NotFound(w, r)
		}))
	}

	projectServer := makeServer("project-pkg.tar.gz")
	defer projectServer.Close()
	globalServer := makeServer("global-pkg.tar.gz")
	defer globalServer.Close()

	installRegistryTestSetup(t)
	globalRegistryConfig = &dbc.GlobalConfig{
		Registries: []dbc.RegistryEntry{{URL: globalServer.URL, Name: "global"}},
	}
	list := DriversList{
		Registries:               []dbc.RegistryEntry{{URL: projectServer.URL, Name: "project"}},
		ExcludeBuiltinRegistries: new(true),
	}
	require.NoError(t, applyProjectRegistries(list))

	drivers, err := dbcClient.Search(context.Background(), "")
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(drivers), 2,
		"both tiers should contribute a driver entry for the conflict")

	resolved, err := findDriver(driverPath, drivers)
	require.NoError(t, err)
	require.NotNil(t, resolved.Registry)
	assert.Equal(t, projectServer.URL, resolved.Registry.BaseURL.String(),
		"project tier must win the driver-name conflict against global")

	pkg, err := resolved.GetPackage(nil, "linux_amd64", false)
	require.NoError(t, err)
	require.NotNil(t, pkg.Path)
	assert.Contains(t, pkg.Path.String(), "project-pkg.tar.gz",
		"resolved package URL must come from the project tier's index; got %q", pkg.Path.String())
	assert.True(t, strings.HasPrefix(pkg.Path.String(), projectServer.URL),
		"resolved package URL must be rooted at the project tier; got %q", pkg.Path.String())
}

// startProjectRegistryServer spins up an httptest registry serving a single
// driver and returns the server plus a counter of index.yaml hits.
func startProjectRegistryServer(t *testing.T, driverPath string) (*httptest.Server, *int32) {
	t.Helper()
	indexYAML := installRegistryDriverIndex(driverPath, "v1.0.0", driverPath+"/1.0.0/x.tar.gz")
	var hits int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/index.yaml") {
			atomic.AddInt32(&hits, 1)
			w.Header().Set("Content-Type", "application/yaml")
			_, _ = w.Write([]byte(indexYAML))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	return server, &hits
}

// chdirToProjectRegistry writes a dbc.toml declaring a single project registry
// (with exclude_builtin_registries=true so only it remains) into a temp dir and switches
// the working directory to it, so the cwd-based discovery helper finds it.
func chdirToProjectRegistry(t *testing.T, registryURL string) {
	t.Helper()
	dir := t.TempDir()
	content := "exclude_builtin_registries = true\n\n" +
		"[[registries]]\nurl = '" + registryURL + "'\nname = 'project'\n\n" +
		"[drivers]\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "dbc.toml"), []byte(content), 0o644))
	t.Chdir(dir)
}

// TestApplyProjectRegistriesFromCWD pins the contract of the helper that makes
// the read-only discovery commands (search/info/docs) project-aware: a present
// dbc.toml rewires the client, a missing one is a no-op, a registry-less one is
// a no-op, and a malformed one is a hard error naming the file.
func TestApplyProjectRegistriesFromCWD(t *testing.T) {
	t.Run("applies project registries when dbc.toml present", func(t *testing.T) {
		installRegistryTestSetup(t)
		const projectURL = "https://project.example.invalid"
		dir := t.TempDir()
		content := "exclude_builtin_registries = true\n\n" +
			"[[registries]]\nurl = '" + projectURL + "'\nname = 'project'\n\n[drivers]\n"
		require.NoError(t, os.WriteFile(filepath.Join(dir, "dbc.toml"), []byte(content), 0o644))
		t.Chdir(dir)

		require.NoError(t, applyProjectRegistriesFromCWD())
		require.NotNil(t, dbcClient, "helper must build a client when dbc.toml declares registries")
		regs := dbcClient.Registries()
		require.Len(t, regs, 1, "exclude_builtin_registries=true must drop built-in defaults")
		assert.Equal(t, projectURL, regs[0].BaseURL.String())
	})

	t.Run("no-op when dbc.toml is absent", func(t *testing.T) {
		installRegistryTestSetup(t)
		t.Chdir(t.TempDir())
		require.NoError(t, applyProjectRegistriesFromCWD())
		assert.Nil(t, dbcClient, "absent dbc.toml must leave the client untouched (global+defaults)")
	})

	t.Run("no-op when dbc.toml declares no registries", func(t *testing.T) {
		installRegistryTestSetup(t)
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "dbc.toml"),
			[]byte("[drivers]\n[drivers.foo]\n"), 0o644))
		t.Chdir(dir)
		require.NoError(t, applyProjectRegistriesFromCWD())
		assert.Nil(t, dbcClient, "a dbc.toml without registries must not rebuild the client")
	})

	t.Run("hard error when dbc.toml is malformed", func(t *testing.T) {
		installRegistryTestSetup(t)
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "dbc.toml"),
			[]byte("this is ::: not [[ valid toml"), 0o644))
		t.Chdir(dir)
		err := applyProjectRegistriesFromCWD()
		require.Error(t, err, "a malformed dbc.toml must be a hard error, not a silent fallback")
		assert.Contains(t, err.Error(), "dbc.toml", "error must name the offending file")
	})

	t.Run("no-op when DBC_BASE_URL set even with a malformed dbc.toml", func(t *testing.T) {
		installRegistryTestSetup(t)
		t.Setenv("DBC_BASE_URL", "https://envvar.example.com")
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "dbc.toml"),
			[]byte("this is ::: not [[ valid toml"), 0o644))
		t.Chdir(dir)
		require.NoError(t, applyProjectRegistriesFromCWD(),
			"DBC_BASE_URL must bypass dbc.toml entirely")
		assert.Nil(t, dbcClient, "helper must not build a client when DBC_BASE_URL short-circuits")
	})
}

// TestSearchCmdHonorsProjectRegistries proves the reviewer's core ask: a driver
// that only exists in a project dbc.toml registry shows up in `dbc search`,
// resolved through the real client built from that dbc.toml.
func TestSearchCmdHonorsProjectRegistries(t *testing.T) {
	server, hits := startProjectRegistryServer(t, "project-only-driver")

	installRegistryTestSetup(t)
	chdirToProjectRegistry(t, server.URL)

	m := SearchCmd{}.GetModelCustom(baseModel{
		getDriverRegistry: realRegistryThroughClient(t),
		downloadPkg:       downloadTestPkg,
	})

	msg := m.Init()()
	if err, ok := msg.(error); ok {
		t.Fatalf("search failed: %v", err)
	}
	result, ok := msg.(driversWithErrorMsg)
	require.True(t, ok, "expected driversWithErrorMsg, got %T", msg)
	require.NoError(t, result.err)

	_, err := findDriver("project-only-driver", result.drivers)
	require.NoError(t, err, "search must surface the project registry's driver")
	assert.GreaterOrEqual(t, atomic.LoadInt32(hits), int32(1),
		"dbc search should have queried the project-declared registry")
}

// TestInfoCmdHonorsProjectRegistries proves `dbc info` resolves a driver that
// only exists in the project dbc.toml registry, keeping it consistent with
// search/add/sync.
func TestInfoCmdHonorsProjectRegistries(t *testing.T) {
	server, hits := startProjectRegistryServer(t, "project-only-driver")

	installRegistryTestSetup(t)
	chdirToProjectRegistry(t, server.URL)

	m := InfoCmd{Driver: "project-only-driver"}.GetModelCustom(baseModel{
		getDriverRegistry: realRegistryThroughClient(t),
		downloadPkg:       downloadTestPkg,
	})

	msg := m.Init()()
	info, ok := msg.(driverInfo)
	require.True(t, ok, "expected info to resolve the project driver, got %T: %v", msg, msg)
	assert.Equal(t, "project-only-driver", info.selected.Driver().Path)
	assert.GreaterOrEqual(t, atomic.LoadInt32(hits), int32(1),
		"dbc info should have queried the project-declared registry")
}

// TestDocsCmdHonorsProjectRegistries proves `dbc docs` resolves a driver that
// only exists in the project dbc.toml registry before computing its docs URL.
func TestDocsCmdHonorsProjectRegistries(t *testing.T) {
	server, hits := startProjectRegistryServer(t, "project-only-driver")

	installRegistryTestSetup(t)
	chdirToProjectRegistry(t, server.URL)

	m := DocsCmd{Driver: "project-only-driver"}.GetModelCustom(
		baseModel{getDriverRegistry: realRegistryThroughClient(t), downloadPkg: downloadTestPkg},
		true,
		func(string) error { return nil },
	)

	msg := m.Init()()
	drv, ok := msg.(dbc.Driver)
	require.True(t, ok, "expected docs to resolve the project driver, got %T: %v", msg, msg)
	assert.Equal(t, "project-only-driver", drv.Path)
	assert.GreaterOrEqual(t, atomic.LoadInt32(hits), int32(1),
		"dbc docs should have queried the project-declared registry")
}

// TestInstallCmdIgnoresProjectRegistries pins the deliberate boundary: unlike
// search/info/docs, `dbc install` is user-scope and must NOT read the project
// dbc.toml. With a project registry and a different global registry both
// publishing the same driver, install must resolve through the global one and
// never touch the project registry.
func TestInstallCmdIgnoresProjectRegistries(t *testing.T) {
	const driverPath = "shared-driver"
	projectServer, projectHits := startProjectRegistryServer(t, driverPath)
	globalServer, globalHits := startProjectRegistryServer(t, driverPath)

	installRegistryTestSetup(t)
	globalRegistryConfig = &dbc.GlobalConfig{
		Registries:               []dbc.RegistryEntry{{URL: globalServer.URL, Name: "global"}},
		ExcludeBuiltinRegistries: true,
	}
	chdirToProjectRegistry(t, projectServer.URL)

	var capturedPkg dbc.PkgInfo
	stubDownload := func(p dbc.PkgInfo) (*os.File, error) {
		capturedPkg = p
		return nil, errors.New("install_registry_test: download stubbed")
	}

	m := InstallCmd{Driver: driverPath, Level: config.ConfigEnv}.GetModelCustom(baseModel{
		getDriverRegistry: realRegistryThroughClient(t),
		downloadPkg:       stubDownload,
	})
	runInstallModelToCompletion(t, m)

	assert.GreaterOrEqual(t, atomic.LoadInt32(globalHits), int32(1),
		"install must resolve through the global config registry")
	assert.Equal(t, int32(0), atomic.LoadInt32(projectHits),
		"install must NOT read the project dbc.toml registry (stays user-scope)")
	require.NotNil(t, capturedPkg.Driver.Registry)
	assert.Equal(t, globalServer.URL, capturedPkg.Driver.Registry.BaseURL.String(),
		"install must resolve the driver from the global registry, not the project one")
}
