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
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/config"
	"github.com/columnar-tech/dbc/internal/jsonschema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A recorded lock entry is installed as it is: dbc does not fetch an index
// to learn that its version was yanked since.
func (suite *SubcommandTestSuite) TestSyncReplaysYankedLockEntry() {
	listPath := suite.writeDriverList("test-driver-1")
	suite.runCmd(LockCmd{Path: listPath}.GetModelCustom(testBaseModel()))
	suite.Equal("1.1.0", suite.lockedDriverEntry("test-driver-1").Version)
	before := suite.readLockBytes()

	var counters syncCounters
	base := counters.counted(fetchedBaseModel(yankedTestDrivers("1.1.0")))
	var out string
	stderr := captureStderr(suite, func() {
		out = suite.runCmd(SyncCmd{Path: listPath, Level: suite.configLevel, Json: true}.GetModelCustom(base))
	})
	status := payloadOf[jsonschema.SyncStatus](suite, out, "sync.status")
	suite.Require().Len(status.Installed, 1)
	suite.Equal("1.1.0", status.Installed[0].Version)
	suite.Empty(status.Installed[0].Notices)
	suite.NotContains(stderr, "yanked")
	suite.Zero(counters.index)
	suite.Zero(counters.boundIndex)
	suite.Equal(before, suite.readLockBytes())
}

// Resolving again, unlike replaying, skips the yanked version.
func (suite *SubcommandTestSuite) TestLockUpgradeSkipsYankedVersion() {
	listPath := suite.writeDriverList("test-driver-1")
	suite.runCmd(LockCmd{Path: listPath}.GetModelCustom(testBaseModel()))
	suite.runCmd(LockCmd{Path: listPath, Upgrade: true}.GetModelCustom(fetchedBaseModel(yankedTestDrivers("1.1.0"))))
	suite.Equal("1.0.0", suite.lockedDriverEntry("test-driver-1").Version)
}

// An exact version in the driver list is still an exact request when dbc
// lock --upgrade resolves the driver again.
func (suite *SubcommandTestSuite) TestLockUpgradeKeepsExactYankedVersion() {
	listPath := filepath.Join(suite.tempdir, "dbc.toml")
	suite.Require().NoError(os.WriteFile(listPath, []byte("[drivers]\n[drivers.test-driver-1]\nversion = '=1.1.0'\n"), 0o644))
	base := fetchedBaseModel(yankedTestDrivers("1.1.0"))
	suite.runCmd(LockCmd{Path: listPath}.GetModelCustom(testBaseModel()))
	out := suite.runCmd(LockCmd{Path: listPath, Upgrade: true, Json: true}.GetModelCustom(base))
	lock := payloadOf[jsonschema.LockStatus](suite, out, "lock.status")
	suite.Require().Len(lock.Drivers, 1)
	suite.Equal("1.1.0", lock.Drivers[0].Version)
	suite.Require().Len(lock.Drivers[0].Notices, 1)
	suite.Equal(noticeVersionYanked, lock.Drivers[0].Notices[0].Code)
}

// A v1 lock pins a version, which dbc keeps even when it is yanked.
func (suite *SubcommandTestSuite) TestLockKeepsYankedV1Pin() {
	listPath := suite.writeDriverList("test-driver-1")
	suite.writeV1Lock("1.0.0", config.PlatformTuple(), suite.libraryChecksum("test-driver-1.tar.gz"))
	out := suite.runCmd(LockCmd{Path: listPath, Json: true}.GetModelCustom(fetchedBaseModel(yankedTestDrivers("1.0.0"))))
	lock := payloadOf[jsonschema.LockStatus](suite, out, "lock.status")
	suite.Require().Len(lock.Drivers, 1)
	suite.Equal("1.0.0", lock.Drivers[0].Version)
	suite.Require().Len(lock.Drivers[0].Notices, 1)
	suite.Equal(noticeVersionYanked, lock.Drivers[0].Notices[0].Code)
}

// Adding a platform to a lock entry keeps its version, and the index that dbc
// reads for the new archive tells that the version is yanked.
func (suite *SubcommandTestSuite) TestLockCompletionKeepsYankedVersion() {
	listPath := filepath.Join(suite.tempdir, "dbc.toml")
	writeList := func(platforms string) {
		suite.Require().NoError(os.WriteFile(listPath, []byte("platforms = ["+platforms+"]\n\n[drivers]\n[drivers.test-driver-1]\n"), 0o644))
	}
	index := func(yanked bool) baseModel {
		return useDrivers(testBaseModel(), func() ([]dbc.Driver, error) {
			return decodeTestIndex(fmt.Sprintf(`drivers:
  - path: test-driver-1
    pkginfo:
      - version: v1.0.0
        yanked: %t
        packages:
          - platform: %s
            url: test-driver-1/1.0.0/test-driver-1.tar.gz
          - platform: %s
            url: test-driver-1/1.0.0/test-driver-1-other.tar.gz
`, yanked, config.PlatformTuple(), otherTarget))
		})
	}
	writeList(fmt.Sprintf("'%s'", otherTarget))
	suite.runCmd(LockCmd{Path: listPath}.GetModelCustom(index(false)))
	suite.Require().Len(suite.lockedDriverEntry("test-driver-1").Artifacts, 1)

	writeList(fmt.Sprintf("'%s', '%s'", otherTarget, config.PlatformTuple()))
	out := suite.runCmd(LockCmd{Path: listPath, Json: true}.GetModelCustom(index(true)))
	lock := payloadOf[jsonschema.LockStatus](suite, out, "lock.status")
	suite.Require().Len(lock.Drivers, 1)
	suite.Equal("1.0.0", lock.Drivers[0].Version)
	suite.Equal([]jsonschema.Notice{{
		Code:    noticeVersionYanked,
		Message: "version 1.0.0 of driver test-driver-1 is yanked in registry https://registry.columnar.tech",
	}}, lock.Drivers[0].Notices)
	suite.Len(suite.lockedDriverEntry("test-driver-1").Artifacts, 2)
}

func (suite *SubcommandTestSuite) TestUpgradeReportsYankedInstalledVersion() {
	t := suite.T()
	cfg := getConfig(suite.configLevel)
	request := upgradeTestRequest(t)
	seedUpgrade(t, cfg, upgradeTestDriver, &request)
	installedNotice := jsonschema.Notice{Code: noticeInstalledVersionYanked,
		Message:         "installed version 1.0.0 of driver test-driver-1 is yanked in registry https://registry.columnar.tech: Broken.",
		RegistryMessage: "Broken."}
	// The other registry has the same signer and lists the same version.
	other := dbc.Registry{BaseURL: must(url.Parse("https://other.example"))}

	for _, tc := range []struct {
		name       string
		registries []dbc.Registry
		index      func(dbc.Registry) ([]dbc.Driver, error)
		candidate  string
		reason     string
		// source is the registry of the candidate, when it matters.
		source string
		want   []jsonschema.Notice
	}{
		{
			name:       "newer candidate",
			registries: []dbc.Registry{testRegistry},
			index: func(r dbc.Registry) ([]dbc.Driver, error) {
				return yankedUpgradeIndex(r, map[string]bool{"1.0.0": true, "1.1.0": false})
			},
			candidate: "1.1.0", reason: "newer_version", want: []jsonschema.Notice{installedNotice},
		},
		{
			name:       "no candidate",
			registries: []dbc.Registry{testRegistry},
			index: func(r dbc.Registry) ([]dbc.Driver, error) {
				return yankedUpgradeIndex(r, map[string]bool{"1.0.0": true})
			},
			reason: "no_candidate", want: []jsonschema.Notice{installedNotice},
		},
		{
			name:       "same version from another registry",
			registries: []dbc.Registry{testRegistry, other},
			index: func(r dbc.Registry) ([]dbc.Driver, error) {
				return yankedUpgradeIndex(r, map[string]bool{"1.0.0": r.BaseURL.String() == testRegistry.BaseURL.String()})
			},
			candidate: "1.0.0", reason: "same_version", want: []jsonschema.Notice{installedNotice},
		},
		{
			// The update comes from the other registry, which has not
			// yanked 1.0.0; the registry it was installed from has.
			name:       "update from another registry, yanked where installed",
			registries: []dbc.Registry{testRegistry, other},
			index: func(r dbc.Registry) ([]dbc.Driver, error) {
				if r.BaseURL.String() == testRegistry.BaseURL.String() {
					return yankedUpgradeIndex(r, map[string]bool{"1.0.0": true})
				}
				return yankedUpgradeIndex(r, map[string]bool{"1.0.0": false, "1.1.0": false})
			},
			candidate: "1.1.0", reason: "newer_version", source: "https://other.example", want: []jsonschema.Notice{installedNotice},
		},
		{
			// Only the registry of the update has yanked 1.0.0, so nothing
			// is said about the installed version.
			name:       "update from another registry, yanked there only",
			registries: []dbc.Registry{testRegistry, other},
			index: func(r dbc.Registry) ([]dbc.Driver, error) {
				if r.BaseURL.String() == testRegistry.BaseURL.String() {
					return yankedUpgradeIndex(r, map[string]bool{"1.0.0": false})
				}
				return yankedUpgradeIndex(r, map[string]bool{"1.0.0": true, "1.1.0": false})
			},
			candidate: "1.1.0", reason: "newer_version", source: "https://other.example",
		},
		{
			name:       "not yanked in the installed registry",
			registries: []dbc.Registry{testRegistry, other},
			index: func(r dbc.Registry) ([]dbc.Driver, error) {
				return yankedUpgradeIndex(r, map[string]bool{"1.0.0": r.BaseURL.String() != testRegistry.BaseURL.String(), "1.1.0": false})
			},
			candidate: "1.1.0", reason: "newer_version",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := testBaseModel()
			base.getRegistries = func() ([]dbc.Registry, error) { return tc.registries, nil }
			base.getRegistryIndex = testSingleIndexFetcher(tc.index)
			// With --all, a driver without a candidate does not fail the run.
			preview := UpgradeCmd{All: true, Level: suite.configLevel, DryRun: true, Json: true}
			dry := readUpgradeResponse(t, suite.runCmd(preview.GetModelCustom(base)))
			require.Len(t, dry.Drivers, 1)
			row := dry.Drivers[0]
			assert.Equal(t, tc.reason, row.Reason)
			assert.Equal(t, tc.candidate, row.CandidateVersion)
			assert.Equal(t, tc.want, row.Notices)
			if tc.source != "" {
				assert.Equal(t, tc.source, row.Source)
			}
		})
	}
}

// yankedUpgradeIndex is upgradeIndex with the yank status of each version.
func yankedUpgradeIndex(registry dbc.Registry, versions map[string]bool) ([]dbc.Driver, error) {
	b := []byte("drivers:\n  - path: test-driver-1\n    pkginfo:\n")
	for _, v := range slices.Sorted(maps.Keys(versions)) {
		b = fmt.Appendf(b, "      - version: v%s\n        yanked: %t\n        yank_reason: Broken.\n        packages:\n          - platform: %s\n            url: driver-%s.tar.gz\n",
			v, versions[v], config.PlatformTuple(), v)
	}
	drivers, err := decodeTestIndex(string(b))
	for i := range drivers {
		drivers[i].Registry = &registry
	}
	return drivers, err
}
