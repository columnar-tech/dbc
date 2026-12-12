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
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/config"
	"github.com/columnar-tech/dbc/internal/jsonschema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const upgradeTestDriver = "test-driver-1"

func upgradeTestRequest(t *testing.T) config.InstallationRequest {
	t.Helper()
	source, err := config.NewRegistryInstallationSource(testRegistry.BaseURL)
	require.NoError(t, err)
	key, err := dbc.ColumnarSigningKey()
	require.NoError(t, err)
	return config.InstallationRequest{
		ManagedBy: config.ManagedByInstall, Source: source, VersionConstraint: ">=1, <2",
		Signer: &config.InstallationSigner{Type: config.InstallationSignerOpenPGP, Fingerprint: key.Fingerprint()},
	}
}

func seedUpgrade(t *testing.T, cfg config.Config, name string, request *config.InstallationRequest) {
	t.Helper()
	archive, err := openTestdataCopy("test-driver-1.tar.gz")
	require.NoError(t, err)
	defer downloadedArchive(archive).release()
	_, err = config.InstallPackage(t.Context(), cfg, name, archive, config.InstallPackageOptions{InstallationRequest: request})
	require.NoError(t, err)
}

func readUpgradeResponse(t *testing.T, output string) jsonschema.UpgradeResponse {
	t.Helper()
	var envelope jsonschema.Envelope
	require.NoError(t, json.Unmarshal([]byte(output), &envelope))
	assert.Equal(t, jsonschema.SchemaVersion, envelope.SchemaVersion)
	require.Equal(t, "upgrade.response", envelope.Kind)
	var response jsonschema.UpgradeResponse
	require.NoError(t, json.Unmarshal(envelope.Payload, &response))
	return response
}

func upgradeIndex(registry dbc.Registry, versions ...string) ([]dbc.Driver, error) {
	var b strings.Builder
	fmt.Fprint(&b, "drivers:\n  - path: test-driver-1\n    pkginfo:\n")
	for _, version := range versions {
		fmt.Fprintf(&b, "      - version: v%s\n        packages:\n          - platform: %s\n            url: driver-%s.tar.gz\n", version, config.PlatformTuple(), version)
	}
	drivers, err := decodeTestIndex(b.String())
	for i := range drivers {
		drivers[i].Registry = &registry
	}
	return drivers, err
}

func TestUpgradeCommandArguments(t *testing.T) {
	started := runStartup("", []string{"upgrade", "--level", "user", "--dry-run", "--json", "a", "b"})
	require.Equal(t, startupModel, started.kind, "%v", started.parseErr)
	require.NotNil(t, started.args.Upgrade)
	assert.Equal(t, config.ConfigUser, started.args.Upgrade.Level)
	assert.Equal(t, []string{"a", "b"}, started.args.Upgrade.Drivers)
	assert.True(t, started.args.Upgrade.DryRun)
	assert.True(t, started.args.Upgrade.Json)
	for _, argv := range [][]string{{"upgrade"}, {"upgrade", "--all", "a"}, {"upgrade", "--json", "a"}} {
		started := runStartup("", argv)
		require.Equal(t, startupModel, started.kind)
		require.Error(t, started.model.(upgradeModel).run(t.Context()).(error))
	}
}

func (suite *SubcommandTestSuite) TestUpgradeDryRunAndApply() {
	t := suite.T()
	cfg := getConfig(suite.configLevel)
	request := upgradeTestRequest(t)
	request.AllowPrerelease = true
	seedUpgrade(t, cfg, upgradeTestDriver, &request)

	downloads := 0
	base := testBaseModel()
	base.getRegistryIndex = testSingleIndexFetcher(func(r dbc.Registry) ([]dbc.Driver, error) {
		return upgradeIndex(r, "1.0.0", "1.1.0", "2.0.0")
	})
	base.downloadPkg = func(pkg dbc.PkgInfo) (*os.File, error) {
		downloads++
		return downloadTestPkg(pkg)
	}
	lockfile := filepath.Join(suite.tempdir, "dbc.lock")
	const lockContents = "project lock stays as written"
	require.NoError(t, os.WriteFile(lockfile, []byte(lockContents), 0o600))

	preview := UpgradeCmd{Drivers: []string{upgradeTestDriver}, Level: suite.configLevel, DryRun: true, Json: true}
	dry := readUpgradeResponse(t, suite.runCmd(preview.GetModelCustom(base)))
	require.Len(t, dry.Drivers, 1)
	assert.Equal(t, jsonschema.UpgradeRow{
		Driver: upgradeTestDriver, CurrentVersion: "1.0.0", CandidateVersion: "1.1.0",
		Source: testRegistry.BaseURL.String(), Status: upgradePlanned, Reason: "newer_version",
	}, dry.Drivers[0])
	assert.True(t, dry.DryRun)
	assert.Zero(t, downloads)

	applied := preview
	applied.DryRun, applied.Yes = false, true
	result := readUpgradeResponse(t, suite.runCmd(applied.GetModelCustom(base)))
	require.Len(t, result.Drivers, 1)
	assert.Equal(t, &jsonschema.UpgradeResult{Status: "updated"}, result.Drivers[0].Result)
	assert.Equal(t, 1, downloads)
	installed := suite.installedRequest(upgradeTestDriver)
	assert.Equal(t, "1.1.0", installed.Version.String())
	assert.Equal(t, &request, installed.Request)
	assert.True(t, installed.SignatureVerified)
	lock, err := os.ReadFile(lockfile)
	require.NoError(t, err)
	assert.Equal(t, lockContents, string(lock))
}

func (suite *SubcommandTestSuite) TestUpgradeReportsGenerationConflict() {
	t := suite.T()
	cfg := getConfig(suite.configLevel)
	request := upgradeTestRequest(t)
	seedUpgrade(t, cfg, upgradeTestDriver, &request)
	base := testBaseModel()
	attempts := 0
	var concurrentLibrary string
	base.downloadPkg = func(pkg dbc.PkgInfo) (*os.File, error) {
		attempts++
		seedUpgrade(t, cfg, upgradeTestDriver, &request)
		di, err := config.GetDriver(cfg, upgradeTestDriver)
		require.NoError(t, err)
		concurrentLibrary = di.Driver.Shared.Get(config.PlatformTuple())
		return downloadTestPkg(pkg)
	}
	out := suite.runCmdErr(UpgradeCmd{Drivers: []string{upgradeTestDriver}, Level: suite.configLevel, Yes: true, Json: true}.GetModelCustom(base))
	rows := readUpgradeResponse(t, out).Drivers
	require.Len(t, rows, 1)
	require.NotNil(t, rows[0].Result)
	assert.Equal(t, "failed", rows[0].Result.Status)
	assert.Equal(t, "generation_changed", rows[0].Result.Reason)
	assert.Equal(t, 1, attempts)
	installed := suite.getInstalledDriver(upgradeTestDriver)
	assert.Equal(t, "1.0.0", installed.Version.String())
	assert.Equal(t, concurrentLibrary, installed.Driver.Shared.Get(config.PlatformTuple()))
}

func TestUpgradeSelectionScope(t *testing.T) {
	otherKey := testSigningKey(t, "other")
	other := dbc.Registry{BaseURL: must(url.Parse("https://other.example")), Signing: dbc.SignWith(otherKey)}
	alternate := dbc.Registry{BaseURL: must(url.Parse("https://alternate.example"))}
	for _, tc := range []struct {
		name, reason, candidate string
		registries              []dbc.Registry
		unsigned                bool
		failedIndex             bool
	}{
		{name: "signed group", reason: "newer_version", candidate: "1.9.0", registries: []dbc.Registry{testRegistry, other, alternate}},
		{name: "same signer index failure", reason: "newer_version", candidate: "1.1.0", failedIndex: true, registries: []dbc.Registry{testRegistry, alternate}},
		{name: "higher priority index failure", reason: "newer_version", candidate: "1.1.0", failedIndex: true, registries: []dbc.Registry{alternate, testRegistry}},
		{name: "unsigned origin only", reason: "newer_version", candidate: "1.1.0", unsigned: true, registries: []dbc.Registry{
			{BaseURL: testRegistry.BaseURL, Signing: dbc.Unsigned()}, {BaseURL: alternate.BaseURL, Signing: dbc.Unsigned()},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Config{Level: config.ConfigEnv, Location: t.TempDir()}
			request := upgradeTestRequest(t)
			if tc.unsigned {
				request.Signer = &config.InstallationSigner{Type: config.InstallationSignerNone}
			}
			seedUpgrade(t, cfg, upgradeTestDriver, &request)
			fetches := map[string]int{}
			base := testBaseModel()
			base.getRegistries = func() ([]dbc.Registry, error) { return tc.registries, nil }
			base.getRegistryIndex = testSingleIndexFetcher(func(r dbc.Registry) ([]dbc.Driver, error) {
				fetches[r.BaseURL.Host]++
				switch r.BaseURL.Host {
				case alternate.BaseURL.Host:
					if tc.failedIndex {
						return nil, &dbc.RegistryIndexError{Registry: &r, Err: errors.New("index offline")}
					}
					return upgradeIndex(r, "1.9.0")
				case other.BaseURL.Host:
					return upgradeIndex(r, "9.0.0")
				default:
					return upgradeIndex(r, "1.1.0")
				}
			})
			p := newUpgradePlanner(base)
			for range 2 {
				row := p.plan(t.Context(), cfg, upgradeTestDriver, true).row
				assert.Equal(t, tc.reason, row.Reason)
				assert.Equal(t, tc.candidate, row.CandidateVersion)
				if tc.failedIndex {
					require.NotNil(t, row.Warning)
					assert.Equal(t, "partial_index", row.Warning.Code)
				} else {
					assert.Nil(t, row.Warning)
				}
			}
			assert.Equal(t, 1, fetches[testRegistry.BaseURL.Host])
			assert.Zero(t, fetches[other.BaseURL.Host])
			if tc.unsigned {
				assert.Zero(t, fetches[alternate.BaseURL.Host])
			} else {
				assert.Equal(t, 1, fetches[alternate.BaseURL.Host])
			}
		})
	}
}

func TestUpgradeSkipAndBlockedResults(t *testing.T) {
	for _, tc := range []struct {
		reason, candidate string
		prepare           func(*config.InstallationRequest)
		withoutRequest    bool
		wantBlocked       bool
	}{
		{reason: "same_version", candidate: "1.0.0+other"},
		{reason: "current_newer", candidate: "0.9.0", prepare: func(r *config.InstallationRequest) { r.VersionConstraint = "" }},
		{reason: "no_candidate", candidate: "9.0.0"},
		{reason: "sync_managed", prepare: func(r *config.InstallationRequest) { *r = config.InstallationRequest{ManagedBy: config.ManagedBySync} }},
		{reason: "archive_source", prepare: func(r *config.InstallationRequest) {
			*r = config.InstallationRequest{ManagedBy: config.ManagedByInstall, Source: &config.InstallationSource{Type: config.InstallationSourceHTTP}}
		}},
		{reason: "request_missing", withoutRequest: true},
		{reason: "signer_missing", prepare: func(r *config.InstallationRequest) { r.Signer = nil }},
		{reason: "unsigned_credentials", prepare: func(r *config.InstallationRequest) {
			r.Source.URLHadUserinfoOrQuery = true
			r.Signer = &config.InstallationSigner{Type: config.InstallationSignerNone}
		}},
		{reason: "signer_unavailable", wantBlocked: true, prepare: func(r *config.InstallationRequest) {
			r.Signer.Fingerprint = strings.Repeat("a", len(r.Signer.Fingerprint))
		}},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			cfg := config.Config{Level: config.ConfigEnv, Location: t.TempDir()}
			r := upgradeTestRequest(t)
			if tc.prepare != nil {
				tc.prepare(&r)
			}
			var request *config.InstallationRequest
			if !tc.withoutRequest {
				request = &r
			}
			seedUpgrade(t, cfg, upgradeTestDriver, request)
			base := testBaseModel()
			base.getRegistryIndex = testSingleIndexFetcher(func(reg dbc.Registry) ([]dbc.Driver, error) {
				require.NotEmpty(t, tc.candidate, "unexpected index fetch")
				return upgradeIndex(reg, tc.candidate)
			})
			m := upgradeModel{baseModel: base, cfg: cfg, command: UpgradeCmd{All: true, DryRun: true}}
			all := m.run(t.Context()).(upgradeFinished)
			require.Len(t, all.response.Drivers, 1)
			assert.Equal(t, tc.reason, all.response.Drivers[0].Reason)
			if tc.wantBlocked {
				assert.Equal(t, upgradeBlocked, all.response.Drivers[0].Status)
				assert.Equal(t, 1, all.status)
			} else {
				assert.Equal(t, upgradeSkipped, all.response.Drivers[0].Status)
				assert.Zero(t, all.status)
			}
			// A named driver that cannot be upgraded fails the command,
			// unless it already has the newest version the plan selects.
			m.command.All, m.command.Drivers = false, []string{upgradeTestDriver}
			named := m.run(t.Context()).(upgradeFinished).status
			if tc.reason == "same_version" || tc.reason == "current_newer" {
				assert.Zero(t, named)
			} else {
				assert.Equal(t, 1, named)
			}
		})
	}
}

func TestUpgradeDryRunInspectsBrokenAndLegacyRegistrationsWithoutWrites(t *testing.T) {
	cfg := config.Config{Level: config.ConfigEnv, Location: t.TempDir()}
	legacy := filepath.Join(cfg.Location, "old")
	require.NoError(t, os.Mkdir(legacy, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(legacy, "driver.so"), []byte("driver"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(cfg.Location, "legacy.toml"), []byte(
		"name = 'Legacy'\nversion = '1.0.0'\nsource = 'dbc'\n[Driver]\nshared = 'old/driver.so'\n"), 0o600))
	broken := filepath.Join(cfg.Location, "broken.toml")
	require.NoError(t, os.WriteFile(broken, []byte("bad ["), 0o600))

	m := upgradeModel{baseModel: testBaseModel(), cfg: cfg, command: UpgradeCmd{All: true, DryRun: true}}
	finished := m.run(t.Context()).(upgradeFinished)
	require.Len(t, finished.response.Drivers, 2)
	assert.Equal(t, "registration_error", finished.response.Drivers[0].Reason)
	assert.Equal(t, "no_candidate", finished.response.Drivers[1].Reason)
	require.NotNil(t, finished.response.Drivers[1].Warning)
	assert.Equal(t, "legacy_installation", finished.response.Drivers[1].Warning.Code)
	assert.Equal(t, 1, finished.status)
	entries, err := os.ReadDir(cfg.Location)
	require.NoError(t, err)
	require.Len(t, entries, 3, "preview must leave lock files and staging directories absent")
}

func TestUpgradeConfirmation(t *testing.T) {
	cfg := config.Config{Level: config.ConfigEnv, Location: t.TempDir()}
	r := upgradeTestRequest(t)
	seedUpgrade(t, cfg, upgradeTestDriver, &r)
	base := testBaseModel()
	base.downloadPkg = func(pkg dbc.PkgInfo) (*os.File, error) {
		t.Fatal("a declined plan must not download an archive")
		return nil, nil
	}
	var output bytes.Buffer
	m := upgradeModel{
		baseModel: base, cfg: cfg, command: UpgradeCmd{Drivers: []string{upgradeTestDriver}},
		terminal: true, input: strings.NewReader("\n"), planOutput: &output,
	}
	finished := m.run(t.Context()).(upgradeFinished)
	assert.True(t, finished.response.Cancelled)
	assert.Equal(t, 1, finished.status, "declining leaves the driver out of date")
	plan := output.String()
	assert.Contains(t, plan, "newer_version")
	assert.Contains(t, plan, "Apply these upgrades? [y/N]")

	// The notice goes to stderr, also with quiet, so that it follows the
	// question and explains the exit status.
	declined := m
	declined.response, declined.planShown, declined.status = finished.response, finished.planShown, finished.status
	assert.Equal(t, "Upgrade cancelled.", declined.ExitWarning())
	assert.NotContains(t, declined.FinalOutput(), "cancelled")
	declined.quiet = true
	assert.Equal(t, "Upgrade cancelled.", declined.ExitWarning())

	// No answer at all declines as well.
	m.input = strings.NewReader("")
	finished = m.run(t.Context()).(upgradeFinished)
	assert.True(t, finished.response.Cancelled)
	assert.Equal(t, 1, finished.status)
	m.terminal = false
	assert.ErrorContains(t, m.run(t.Context()).(error), "--yes is required")

	// With --json the plan and the question still reach a terminal, which
	// getModel points at stderr; JSON alone does not need --yes.
	output.Reset()
	m.terminal, m.input, m.command.Json = true, strings.NewReader("n\n"), true
	finished = m.run(t.Context()).(upgradeFinished)
	assert.True(t, finished.response.Cancelled)
	assert.Equal(t, 1, finished.status)
	assert.Contains(t, output.String(), "Apply these upgrades? [y/N]")
	declined = m
	declined.response, declined.planShown, declined.status = finished.response, finished.planShown, finished.status
	assert.Empty(t, declined.ExitWarning(), "the JSON envelope carries cancelled")
	assert.True(t, readUpgradeResponse(t, declined.FinalOutput()).Cancelled)
	m.terminal = false
	assert.ErrorContains(t, m.run(t.Context()).(error), "--yes is required")
}

func TestUpgradeBlocksConflictingCertificates(t *testing.T) {
	cfg := config.Config{Level: config.ConfigEnv, Location: t.TempDir()}
	first, second := recertifiedKeys(t)
	regs := []dbc.Registry{
		{BaseURL: testRegistry.BaseURL, Signing: dbc.SignWith(first)},
		{BaseURL: must(url.Parse("https://other.example")), Signing: dbc.SignWith(second)},
	}
	r := upgradeTestRequest(t)
	r.Signer.Fingerprint = first.Fingerprint()
	seedUpgrade(t, cfg, upgradeTestDriver, &r)
	base := testBaseModel()
	base.getRegistries = func() ([]dbc.Registry, error) { return regs, nil }
	base.getRegistryIndex = testSingleIndexFetcher(func(r dbc.Registry) ([]dbc.Driver, error) {
		return upgradeIndex(r, "1.1.0")
	})
	item := newUpgradePlanner(base).plan(t.Context(), cfg, upgradeTestDriver, true)
	assert.Equal(t, upgradeBlocked, item.row.Status)
	assert.Equal(t, "signer_conflict", item.row.Reason)
	fetch := base.getRegistryIndex
	base.getRegistryIndex = func(r dbc.Registry) (dbc.Index, error) {
		if r.BaseURL == regs[1].BaseURL {
			return nil, &dbc.RegistryIndexError{Registry: &r, Err: errors.New("index offline")}
		}
		return fetch(r)
	}
	item = newUpgradePlanner(base).plan(t.Context(), cfg, upgradeTestDriver, true)
	assert.Equal(t, upgradeBlocked, item.row.Status)
	assert.Equal(t, "index_unavailable", item.row.Reason)
	assert.Contains(t, item.row.Message, "Could not confirm signer consistency")
	assert.Nil(t, item.row.Warning)

}

func TestUpgradeAllRunsActionableRowsAlongsidePlanFailures(t *testing.T) {
	cfg := config.Config{Level: config.ConfigEnv, Location: t.TempDir()}
	r := upgradeTestRequest(t)
	seedUpgrade(t, cfg, upgradeTestDriver, &r)
	seedUpgrade(t, cfg, "unusable", &r)
	registered, err := config.GetDriver(cfg, "unusable")
	require.NoError(t, err)
	receipt := filepath.Join(filepath.Dir(registered.Driver.Shared.Get(config.PlatformTuple())), "dbc-install-receipt.json")
	require.NoError(t, os.WriteFile(receipt, []byte("broken"), 0o600))
	seedUpgrade(t, cfg, "sync-managed", &config.InstallationRequest{ManagedBy: config.ManagedBySync})

	m := upgradeModel{baseModel: testBaseModel(), cfg: cfg, command: UpgradeCmd{All: true, Yes: true}}
	finished := m.run(t.Context()).(upgradeFinished)
	assert.Equal(t, 1, finished.status)
	require.Len(t, finished.response.Drivers, 3)
	assert.Equal(t, "sync_managed", finished.response.Drivers[0].Reason)
	require.NotNil(t, finished.response.Drivers[1].Result)
	assert.Equal(t, "updated", finished.response.Drivers[1].Result.Status)
	assert.Equal(t, "unusable_receipt", finished.response.Drivers[2].Reason)
	assert.Equal(t, upgradeBlocked, finished.response.Drivers[2].Status)
}

func (suite *SubcommandTestSuite) TestUpgradeBaseURLOverride() {
	t := suite.T()
	t.Setenv("DBC_BASE_URL", "https://override.example")
	resetClientState()
	defer resetClientState()
	r := upgradeTestRequest(t)
	cfg := getConfig(suite.configLevel)
	seedUpgrade(t, cfg, upgradeTestDriver, &r)
	base := testBaseModel()
	base.getRegistries = configuredRegistries
	base.getRegistryIndex = testSingleIndexFetcher(func(r dbc.Registry) ([]dbc.Driver, error) {
		assert.Equal(t, "https://override.example", r.BaseURL.String())
		return upgradeIndex(r, "1.1.0")
	})
	var response jsonschema.UpgradeResponse
	stderr := captureStderr(suite, func() {
		c := UpgradeCmd{Drivers: []string{upgradeTestDriver}, Level: suite.configLevel, DryRun: true, Json: true}
		response = readUpgradeResponse(t, suite.runCmd(c.GetModelCustom(base)))
	})
	require.Len(t, response.Drivers, 1)
	assert.Equal(t, "https://override.example", response.Drivers[0].Source)
	assert.Equal(t, 1, strings.Count(stderr, "DBC_BASE_URL is deprecated"))
}

func TestUpgradePartialIndexPreservesBlockedOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name, reason, message string
		versions              []string
		allFailed, unknown    bool
	}{
		{name: "no candidate", reason: "index_unavailable", versions: []string{"9.0.0"}},
		{name: "same version", reason: "index_unavailable", versions: []string{"1.0.0"}},
		{name: "older version", reason: "index_unavailable", versions: []string{"0.9.0"}},
		{name: "all failed", reason: "index_unavailable", allFailed: true},
		{name: "unknown failure source", reason: "index_unavailable", versions: []string{"1.1.0"}, unknown: true,
			message: "Could not confirm signer consistency"},
		{name: "invalid candidate", reason: "invalid_candidate", versions: []string{"1.1.0", "1.1.0"},
			message: "more than one record"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Config{Level: config.ConfigEnv, Location: t.TempDir()}
			r := upgradeTestRequest(t)
			r.VersionConstraint = "<2"
			seedUpgrade(t, cfg, upgradeTestDriver, &r)
			m := upgradeModel{cfg: cfg, command: UpgradeCmd{All: true, Yes: true}}
			alternate := dbc.Registry{BaseURL: must(url.Parse("https://alternate.example"))}
			m.getRegistries = func() ([]dbc.Registry, error) { return []dbc.Registry{testRegistry, alternate}, nil }
			m.getRegistryIndex = testSingleIndexFetcher(func(r dbc.Registry) ([]dbc.Driver, error) {
				if tc.allFailed || r.BaseURL == alternate.BaseURL {
					err := errors.New("index offline")
					if tc.unknown {
						return nil, err
					}
					return nil, &dbc.RegistryIndexError{Registry: &r, Err: err}
				}
				return upgradeIndex(r, tc.versions...)
			})
			m.downloadPkg = func(dbc.PkgInfo) (*os.File, error) {
				t.Fatal("an undetermined row must not download an archive")
				return nil, nil
			}
			finished := m.run(t.Context()).(upgradeFinished)
			require.Len(t, finished.response.Drivers, 1)
			row := finished.response.Drivers[0]
			assert.Equal(t, 1, finished.status)
			assert.Equal(t, upgradeBlocked, row.Status)
			assert.Equal(t, tc.reason, row.Reason)
			assert.Contains(t, row.Message, tc.message)
			assert.Nil(t, row.Warning)
			assert.Nil(t, row.Result)
		})
	}
}

func TestUpgradePartialIndexWarningSurvivesDryRunAndApply(t *testing.T) {
	cfg := config.Config{Level: config.ConfigEnv, Location: t.TempDir()}
	r := upgradeTestRequest(t)
	seedUpgrade(t, cfg, upgradeTestDriver, &r)
	seedUpgrade(t, cfg, "missing-candidate", &r)
	base := testBaseModel()
	alternate := dbc.Registry{BaseURL: must(url.Parse("https://alternate.example?token=SECRET_TOKEN"))}
	base.getRegistries = func() ([]dbc.Registry, error) { return []dbc.Registry{alternate, testRegistry}, nil }
	base.getRegistryIndex = testSingleIndexFetcher(func(r dbc.Registry) ([]dbc.Driver, error) {
		if r.BaseURL == alternate.BaseURL {
			return nil, &dbc.RegistryIndexError{Registry: &r, Err: fmt.Errorf("index offline: %s echoed SECRET_TOKEN", r.BaseURL)}
		}
		return upgradeIndex(r, "1.1.0")
	})
	downloads := 0
	base.downloadPkg = func(p dbc.PkgInfo) (*os.File, error) {
		downloads++
		return downloadTestPkg(p)
	}
	m := upgradeModel{baseModel: base, cfg: cfg, command: UpgradeCmd{All: true, DryRun: true, Json: true}}
	dry := m.run(t.Context()).(upgradeFinished)
	require.Len(t, dry.response.Drivers, 2)
	assert.Equal(t, 1, dry.status)
	assert.Equal(t, "index_unavailable", dry.response.Drivers[0].Reason)
	assert.Zero(t, downloads)
	m.response = dry.response
	out := m.FinalOutput()
	assert.NotContains(t, out, "SECRET_TOKEN")
	row := readUpgradeResponse(t, out).Drivers[1]
	require.NotNil(t, row.Warning)
	assert.Equal(t, "partial_index", row.Warning.Code)
	assert.Contains(t, row.Warning.Message, "index offline")
	assert.Nil(t, row.Result)

	var plan bytes.Buffer
	m.command = UpgradeCmd{All: true, Yes: true}
	m.planOutput = &plan
	mixed := m.run(t.Context()).(upgradeFinished)
	assert.Equal(t, 1, mixed.status, "the undetermined row still fails the command")
	require.NotNil(t, mixed.response.Drivers[1].Result)
	assert.Equal(t, "updated", mixed.response.Drivers[1].Result.Status)
	assert.Contains(t, plan.String(), row.Warning.Code+": "+row.Warning.Message)
	assert.NotContains(t, plan.String(), "SECRET_TOKEN")
	assert.Equal(t, 1, downloads)

	m.command = UpgradeCmd{Drivers: []string{upgradeTestDriver}, Yes: true, Json: true}
	seedUpgrade(t, cfg, upgradeTestDriver, &r)
	applied := m.run(t.Context()).(upgradeFinished)
	assert.Zero(t, applied.status, "a successful update with a warning is successful")
	require.NotNil(t, applied.response.Drivers[0].Result)
	assert.Equal(t, "updated", applied.response.Drivers[0].Result.Status)
	assert.Equal(t, row.Warning, applied.response.Drivers[0].Warning)
}

func (suite *SubcommandTestSuite) TestUpgradeQuietOutput() {
	for _, tc := range []struct {
		name                    string
		ordinary, blocked, fail bool
		namedSkip, json, shown  bool
		loud, completeIndex     bool
		status                  int
		stdout, stderr          string
	}{
		{name: "ordinary skip", ordinary: true},
		{name: "successful update", completeIndex: true},
		{name: "undetermined", blocked: true, status: 1, stderr: "undetermined: test-driver-1 (index_unavailable):"},
		{name: "failed update", fail: true, status: 1, stderr: "Failed to update test-driver-1 (download_failed): archive offline"},
		{name: "named skip", namedSkip: true, status: 1, stderr: "skipped: missing (not_installed):"},
		{name: "warning without a plan", stderr: "warning: test-driver-1 (partial_index):"},
		{name: "warning already shown", shown: true, stderr: "warning partial_index:"},
		{name: "json contains diagnostics", json: true, fail: true, status: 1, stdout: "upgrade.response"},
		{name: "normal output", loud: true, fail: true, status: 1, stdout: "Failed to update test-driver-1 (download_failed): archive offline"},
	} {
		suite.Run(tc.name, func() {
			t := suite.T()
			cfg := config.Config{Level: config.ConfigEnv, Location: t.TempDir()}
			c := UpgradeCmd{All: true, Yes: true, Json: tc.json}
			r := upgradeTestRequest(t)
			if tc.ordinary {
				r = config.InstallationRequest{ManagedBy: config.ManagedBySync}
			}
			if tc.namedSkip {
				c.All, c.Drivers = false, []string{"missing"}
			} else {
				seedUpgrade(t, cfg, upgradeTestDriver, &r)
			}

			alternate := dbc.Registry{BaseURL: must(url.Parse("https://alternate.example"))}
			base := testBaseModel()
			base.getRegistries = func() ([]dbc.Registry, error) {
				if tc.completeIndex {
					return []dbc.Registry{testRegistry}, nil
				}
				return []dbc.Registry{testRegistry, alternate}, nil
			}
			base.getRegistryIndex = testSingleIndexFetcher(func(r dbc.Registry) ([]dbc.Driver, error) {
				if tc.blocked || r.BaseURL == alternate.BaseURL {
					return nil, &dbc.RegistryIndexError{Registry: &r, Err: errors.New("index offline")}
				}
				return upgradeIndex(r, "1.1.0")
			})
			if tc.fail {
				base.downloadPkg = func(dbc.PkgInfo) (*os.File, error) { return nil, errors.New("archive offline") }
			}

			m := c.getModel(!tc.loud).(upgradeModel)
			m.baseModel, m.cfg, m.planOutput = base, cfg, nil
			var stdout bytes.Buffer
			stderr := captureStderr(suite, func() {
				if tc.shown {
					m.planOutput = os.Stderr
				}
				program := tea.NewProgram(m, tea.WithoutRenderer(), tea.WithInput(nil), tea.WithOutput(&stdout), tea.WithContext(t.Context()))
				model, err := program.Run()
				require.NoError(t, err)
				result := model.(upgradeModel)
				printExitWarning(result)
				assert.Equal(t, tc.status, result.Status())
				if !m.quiet || result.IsJSONMode() {
					fmt.Fprintln(&stdout, result.FinalOutput())
				}
			})

			if tc.stdout == "" {
				assert.Empty(t, stdout.String())
			} else {
				assert.Contains(t, stdout.String(), tc.stdout)
			}
			if tc.stderr == "" {
				assert.Empty(t, stderr)
			} else {
				assert.Contains(t, stderr, tc.stderr)
			}
			if tc.shown {
				assert.Equal(t, 1, strings.Count(stderr, "partial_index"))
			}
			if tc.json {
				row := readUpgradeResponse(t, stdout.String()).Drivers[0]
				require.NotNil(t, row.Warning)
				assert.Equal(t, "partial_index", row.Warning.Code)
				require.NotNil(t, row.Result)
				assert.Equal(t, "download_failed", row.Result.Reason)
			}
			if tc.loud {
				assert.Equal(t, 1, strings.Count(stdout.String(), "archive offline"))
				assert.Equal(t, 1, strings.Count(stdout.String(), "partial_index"))
			}
		})
	}
}

func seedLegacyUpgrade(t *testing.T, cfg config.Config) (registration, library string) {
	t.Helper()
	dir := filepath.Join(cfg.Location, "legacy")
	require.NoError(t, os.Mkdir(dir, 0o755))
	library = filepath.Join(dir, "driver.so")
	require.NoError(t, os.WriteFile(library, []byte("legacy library"), 0o600))
	registration = filepath.Join(cfg.Location, upgradeTestDriver+".toml")
	require.NoError(t, os.WriteFile(registration, []byte(
		"name = 'Legacy'\nversion = '1.0.0'\nsource = 'dbc'\n[Driver]\nshared = 'legacy/driver.so'\n"), 0o600))
	return registration, library
}

func legacyUpgradeBase(versions ...string) baseModel {
	base := testBaseModel()
	base.getBuiltinRegistries = base.getRegistries
	base.getRegistryIndex = testSingleIndexFetcher(func(registry dbc.Registry) ([]dbc.Driver, error) {
		return upgradeIndex(registry, versions...)
	})
	return base
}

func TestUpgradeMigratesLegacyInstallation(t *testing.T) {
	cfg := config.Config{Level: config.ConfigEnv, Location: t.TempDir()}
	_, library := seedLegacyUpgrade(t, cfg)
	stage := filepath.Join(cfg.Location, ".dbc-package-stage-leftover")
	require.NoError(t, os.Mkdir(stage, 0o755))
	base := legacyUpgradeBase("1.0.0", "1.1.0", "2.0.0-beta.1")
	m := upgradeModel{baseModel: base, cfg: cfg, command: UpgradeCmd{All: true, Yes: true, Json: true}}
	finished := m.run(t.Context()).(upgradeFinished)
	require.Zero(t, finished.status)
	m.response = finished.response
	response := readUpgradeResponse(t, m.FinalOutput())
	require.Len(t, response.Drivers, 1)
	row := response.Drivers[0]
	require.NotNil(t, row.Warning)
	assert.Equal(t, "legacy_installation", row.Warning.Code)
	assert.Equal(t, "1.1.0", row.CandidateVersion)
	require.NotNil(t, row.Result)
	assert.Equal(t, "updated", row.Result.Status)
	assert.NoFileExists(t, library)
	assert.DirExists(t, stage)

	installed, err := config.ReadInstallationRequest(t.Context(), cfg, upgradeTestDriver)
	require.NoError(t, err)
	require.Equal(t, config.InstallationRequestRecorded, installed.Status)
	assert.True(t, installed.SignatureVerified)
	want := upgradeTestRequest(t)
	want.VersionConstraint = ""
	assert.Equal(t, &want, installed.Request)
}

func TestUpgradeLegacySkip(t *testing.T) {
	for _, sameVersion := range []bool{true, false} {
		name := "user registry only"
		if sameVersion {
			name = "same version"
		}
		t.Run(name, func(t *testing.T) {
			cfg := config.Config{Level: config.ConfigEnv, Location: t.TempDir()}
			_, library := seedLegacyUpgrade(t, cfg)
			base := legacyUpgradeBase("1.0.0")
			reason := "same_version"
			if !sameVersion {
				reason = "no_candidate"
				base.getBuiltinRegistries = nil
				base.getRegistryIndex = func(dbc.Registry) (dbc.Index, error) {
					t.Fatal("a user registry must not be fetched for legacy upgrades")
					return nil, nil
				}
			}
			base.downloadPkg = func(dbc.PkgInfo) (*os.File, error) {
				t.Fatal("a skipped upgrade must not download an archive")
				return nil, nil
			}
			m := upgradeModel{baseModel: base, cfg: cfg, command: UpgradeCmd{All: true, Yes: true}}
			finished := m.run(t.Context()).(upgradeFinished)
			require.Zero(t, finished.status)
			require.Len(t, finished.response.Drivers, 1)
			row := finished.response.Drivers[0]
			assert.Equal(t, upgradeSkipped, row.Status)
			assert.Equal(t, reason, row.Reason)
			if sameVersion {
				assert.Contains(t, row.Message, "dbc install --registry "+testRegistry.BaseURL.String()+" "+upgradeTestDriver)
			}
			assert.FileExists(t, library)
		})
	}
}

func TestUpgradeLegacySameVersionInstallLevel(t *testing.T) {
	cfg := config.Config{Level: config.ConfigEnv, Location: t.TempDir()}
	seedLegacyUpgrade(t, cfg)
	installed, err := config.PreviewInstallationRequest(t.Context(), cfg, upgradeTestDriver)
	require.NoError(t, err)
	require.ErrorIs(t, installed.Err, config.ErrLegacyInstallation)

	for _, tc := range []struct {
		level config.ConfigLevel
		flags string
	}{
		{config.ConfigSystem, " --level system"},
		{config.ConfigUser, " --level user"},
		{config.ConfigEnv, ""},
	} {
		t.Run(tc.level.String(), func(t *testing.T) {
			item := upgradeItem{row: jsonschema.UpgradeRow{Driver: upgradeTestDriver}}
			row := newUpgradePlanner(legacyUpgradeBase("1.0.0")).planLegacy(item, installed, tc.level, true).row
			require.Equal(t, "same_version", row.Reason)
			assert.Equal(t, "The selected version is already installed. To record an installation request, run "+
				"dbc install"+tc.flags+" --registry "+testRegistry.BaseURL.String()+" "+upgradeTestDriver, row.Message)
		})
	}
}

type upgradeConfirmationReader func([]byte) (int, error)

func (f upgradeConfirmationReader) Read(p []byte) (int, error) { return f(p) }

func TestUpgradeRejectsChangedLegacyInstallation(t *testing.T) {
	for _, change := range []string{"receipt appears", "registration disappears", "library replaced"} {
		t.Run(change, func(t *testing.T) {
			cfg := config.Config{Level: config.ConfigEnv, Location: t.TempDir()}
			registration, library := seedLegacyUpgrade(t, cfg)
			var output bytes.Buffer
			m := upgradeModel{
				baseModel: legacyUpgradeBase("1.1.0"), cfg: cfg, command: UpgradeCmd{All: true},
				terminal: true, planOutput: &output,
			}
			m.input = upgradeConfirmationReader(func(p []byte) (int, error) {
				switch change {
				case "receipt appears":
					require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(library), "dbc-install-receipt.json"), []byte("{}"), 0o600))
				case "registration disappears":
					require.NoError(t, os.Remove(registration))
				case "library replaced":
					require.NoError(t, os.Rename(library, library+".previous"))
					require.NoError(t, os.WriteFile(library, []byte("legacy library"), 0o600))
				}
				return copy(p, "y\n"), nil
			})

			finished := m.run(t.Context()).(upgradeFinished)
			require.Equal(t, 1, finished.status)
			assert.Contains(t, output.String(), legacyUpgradeWarning)
			require.Len(t, finished.response.Drivers, 1)
			result := finished.response.Drivers[0].Result
			require.NotNil(t, result)
			assert.Equal(t, "generation_changed", result.Reason)
			assert.FileExists(t, library)
			if change == "registration disappears" {
				assert.NoFileExists(t, registration)
			}
			entries, err := os.ReadDir(cfg.Location)
			require.NoError(t, err)
			for _, entry := range entries {
				assert.False(t, strings.HasPrefix(entry.Name(), ".dbc-package-"), entry.Name())
			}
		})
	}
}

func TestUpgradeDoesNotMigrateBrokenCurrentReceipt(t *testing.T) {
	for _, removeReceipt := range []bool{false, true} {
		cfg := config.Config{Level: config.ConfigEnv, Location: t.TempDir()}
		seedUpgrade(t, cfg, upgradeTestDriver, nil)
		driver, err := config.GetDriver(cfg, upgradeTestDriver)
		require.NoError(t, err)
		receipt := filepath.Join(filepath.Dir(driver.Driver.Shared.Get(config.PlatformTuple())), "dbc-install-receipt.json")
		if removeReceipt {
			require.NoError(t, os.Remove(receipt))
		} else {
			require.NoError(t, os.WriteFile(receipt, []byte("{"), 0o600))
		}
		base := legacyUpgradeBase("1.1.0")
		base.getBuiltinRegistries = func() ([]dbc.Registry, error) {
			t.Fatal("a broken current generation must not enter legacy planning")
			return nil, nil
		}
		m := upgradeModel{baseModel: base, cfg: cfg, command: UpgradeCmd{All: true, DryRun: true}}
		finished := m.run(t.Context()).(upgradeFinished)
		require.Equal(t, 1, finished.status)
		require.Len(t, finished.response.Drivers, 1)
		assert.Equal(t, "unusable_receipt", finished.response.Drivers[0].Reason)
	}
}

func TestUpgradeLegacyPrivateIndexUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version string
		status  string
		reason  string
	}{
		{name: "newer candidate", version: "1.1.0", status: upgradePlanned, reason: "newer_version"},
		{name: "same version", version: "1.0.0", status: upgradeBlocked, reason: "index_unavailable"},
		{name: "no candidate", status: upgradeBlocked, reason: "index_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Config{Level: config.ConfigEnv, Location: t.TempDir()}
			seedLegacyUpgrade(t, cfg)
			private := dbc.Registry{BaseURL: must(url.Parse("https://private.example"))}
			base := legacyUpgradeBase()
			base.getBuiltinRegistries = func() ([]dbc.Registry, error) { return []dbc.Registry{testRegistry, private}, nil }
			base.getRegistryIndex = testSingleIndexFetcher(func(r dbc.Registry) ([]dbc.Driver, error) {
				if r.BaseURL == private.BaseURL {
					return nil, &dbc.RegistryIndexError{Registry: &r, Err: errors.New("private index offline")}
				}
				if tc.version == "" {
					return nil, nil
				}
				return upgradeIndex(r, tc.version)
			})
			row := newUpgradePlanner(base).plan(t.Context(), cfg, upgradeTestDriver, true).row
			assert.Equal(t, tc.status, row.Status)
			assert.Equal(t, tc.reason, row.Reason)
			require.NotNil(t, row.Warning)
			assert.Contains(t, row.Warning.Message, legacyUpgradeWarning)
			if tc.status == upgradePlanned {
				assert.Equal(t, "partial_index", row.Warning.Code)
				assert.Contains(t, row.Warning.Message, legacyUpgradeWarning+" Selected from")
			}
		})
	}
}

func TestUpgradeLegacyAmbiguousTransaction(t *testing.T) {
	cfg := config.Config{Level: config.ConfigEnv, Location: t.TempDir()}
	seedLegacyUpgrade(t, cfg)
	generation := filepath.Join(cfg.Location, fmt.Sprintf(".dbc-package-g-%d-%s-leftover", len(upgradeTestDriver), upgradeTestDriver))
	require.NoError(t, os.Mkdir(generation, 0o755))
	base := legacyUpgradeBase("1.1.0")
	item := newUpgradePlanner(base).plan(t.Context(), cfg, upgradeTestDriver, true)
	assert.Equal(t, upgradeBlocked, item.row.Status)
	assert.Equal(t, "unusable_receipt", item.row.Reason)
	assert.Contains(t, item.row.Message, fmt.Sprintf("package transaction evidence at %q", generation))
}
