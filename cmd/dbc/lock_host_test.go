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
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/config"
	"github.com/columnar-tech/dbc/internal/jsonschema"
	"github.com/columnar-tech/dbc/internal/registryindex"
	"github.com/columnar-tech/dbc/internal/resolution"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// hostlessPlanFixture is a plan fixture for a host whose platform no version
// in planIndexYAML has a build for, unless a test changes the target.
func hostlessPlanFixture(t *testing.T, target string, hostOptional bool) *planFixture {
	f := newPlanFixture(t)
	f.planner.target = target
	f.planner.hostOptional = hostOptional
	return f
}

// TestPlanLocksVersionWithoutHostBuild pins that dbc lock keeps the version
// it selects without regard to platforms when the host has no build for it,
// and records only the targets with a published hash.
func TestPlanLocksVersionWithoutHostBuild(t *testing.T) {
	f := hostlessPlanFixture(t, "macos_amd64", true)
	planned, warnings, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), parsedLockFile{})
	require.NoError(t, err)
	require.Len(t, planned, 1)
	assert.Equal(t, []string{"warning: driver alpha 1.1.0 has no build for this platform (macos_amd64); dbc sync will fail here"}, warnings)

	pd := planned[0]
	assert.False(t, pd.hasHostPackage())
	assert.Equal(t, "1.1.0", pd.Package.Version.String(), "no older version with a host build is chosen")
	assert.Equal(t, "1.1.0", pd.Entry.Version)
	// windows_amd64 publishes no hash and is not downloaded, so it is left out.
	assert.Equal(t, map[resolution.Target]string{
		testSyncTarget(t, "linux_amd64"): lockHashPrefix + planHashC,
		testSyncTarget(t, "macos_arm64"): lockHashPrefix + planHashD,
	}, artifactTargets(pd.Entry))

	// The macos_arm64 package supplies the host build for darwin_arm64.
	f = hostlessPlanFixture(t, "darwin_arm64", true)
	planned, warnings, err = f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), parsedLockFile{})
	require.NoError(t, err)
	require.Len(t, planned, 1)
	assert.True(t, planned[0].hasHostPackage())
	assert.Equal(t, "macos_arm64", planned[0].Package.PlatformTuple)
	assert.Contains(t, artifactTargets(planned[0].Entry), testSyncTarget(t, "macos_arm64"))
	assert.Empty(t, warnings)

	// An alias without a published hash is planned as the host build to measure.
	f = hostlessPlanFixture(t, "windows_x86_64", true)
	planned, warnings, err = f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), parsedLockFile{})
	require.NoError(t, err)
	require.Len(t, planned, 1)
	require.True(t, planned[0].hasHostPackage())
	assert.Equal(t, "windows_amd64", planned[0].Package.PlatformTuple)
	assert.Empty(t, planned[0].Package.ArchiveSHA256)
	assert.Contains(t, artifactTargets(planned[0].Entry), testSyncTarget(t, "windows_amd64"))
	assert.Empty(t, warnings)

	// With a constraint, the newest matching version is kept as well.
	f = hostlessPlanFixture(t, "windows_amd64", true)
	planned, _, err = f.planner.plan(listOf(map[string]driverSpec{"alpha": {Version: constraint(t, "<1.1.0")}}), parsedLockFile{})
	require.NoError(t, err)
	assert.Equal(t, "1.0.0", planned[0].Entry.Version)
	assert.Len(t, planned[0].Entry.Artifacts, 2)
}

// TestPlanKeepsYankStatusWithoutHostBuild pins that a package planned
// without the host build still carries the yank status that the index gives
// the selected version.
func TestPlanKeepsYankStatusWithoutHostBuild(t *testing.T) {
	f := hostlessPlanFixture(t, "macos_amd64", true)
	f.useIndex(func() (dbc.Index, error) {
		index, err := f.defaultIndex()
		if err != nil {
			return nil, err
		}
		drivers := registryindex.Entries(index)
		for i := range drivers {
			if drivers[i].Path != "alpha" {
				continue
			}
			for j := range drivers[i].PkgInfo {
				if drivers[i].PkgInfo[j].Version.String() == "1.1.0" {
					drivers[i].PkgInfo[j].Yanked, drivers[i].PkgInfo[j].YankReason = true, "Broken."
				}
			}
		}
		return registryindex.New(drivers, 1, nil), nil
	})
	planned, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {Version: constraint(t, "=1.1.0")}}), parsedLockFile{})
	require.NoError(t, err)
	require.Len(t, planned, 1)
	assert.False(t, planned[0].hasHostPackage())
	assert.True(t, planned[0].Package.Yanked)
	assert.Equal(t, "Broken.", planned[0].Package.YankReason)
}

// TestPlanWithoutHostBuildNeedsAPublishedHash pins that no archive of another
// target is downloaded: without any published hash, the driver cannot be
// locked on this host.
func TestPlanWithoutHostBuildNeedsAPublishedHash(t *testing.T) {
	f := hostlessPlanFixture(t, "macos_amd64", true)
	_, _, err := f.planner.plan(listOf(map[string]driverSpec{"beta": {}}), parsedLockFile{})
	require.ErrorContains(t, err, "version 1.0.0 has no build for macos_amd64")
	assert.ErrorContains(t, err, "publishes no archive hash for any other platform")
}

// TestPlanSyncFailsWithoutHostBuild pins that dbc sync resolves the same
// version as dbc lock and fails, instead of choosing an older version or
// another registry.
func TestPlanSyncFailsWithoutHostBuild(t *testing.T) {
	f := hostlessPlanFixture(t, "macos_amd64", false)
	_, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), parsedLockFile{})
	require.ErrorContains(t, err, "no package found for platform 'macos_amd64'")
}

// TestPlanHostBuildProblemsAreNotAMissingBuild pins that only a listed
// version without a host package is locked without one: a host package with
// invalid metadata is still an error.
func TestPlanHostBuildProblemsAreNotAMissingBuild(t *testing.T) {
	f := hostlessPlanFixture(t, planTarget, true)
	_, _, err := f.planner.plan(listOf(map[string]driverSpec{"bad-current": {}}), parsedLockFile{})
	require.ErrorContains(t, err, "invalid archive hash")
}

// TestPlanV1ProofNeedsHostBuild pins that a v1 checksum recorded for this
// platform, which only the host archive can prove, stops the upgrade when the
// version has no host build.
func TestPlanV1ProofNeedsHostBuild(t *testing.T) {
	f := hostlessPlanFixture(t, "macos_amd64", true)
	lock := v1Lock(lockInfo{Name: "alpha", Version: semver.MustParse("1.1.0"), Platform: "macos_amd64", Checksum: strings.Repeat("f", 64)})
	_, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), lock)
	require.ErrorContains(t, err, "records a driver library checksum for macos_amd64")
}

// TestPlanV1ProofWithAliasHostBuild checks that the alias supplies the
// host archive needed to verify the v1 checksum.
func TestPlanV1ProofWithAliasHostBuild(t *testing.T) {
	f := hostlessPlanFixture(t, "darwin_arm64", true)
	checksum := strings.Repeat("f", 64)
	lock := v1Lock(lockInfo{Name: "alpha", Version: semver.MustParse("1.1.0"), Platform: "darwin_arm64", Checksum: checksum})
	planned, warnings, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), lock)
	require.NoError(t, err)
	require.Len(t, planned, 1)
	require.True(t, planned[0].hasHostPackage())
	assert.Equal(t, "macos_arm64", planned[0].Package.PlatformTuple)
	assert.Equal(t, checksum, planned[0].LibrarySHA256)
	assert.Empty(t, warnings)
}

func TestPlanV1ProofMatchesCanonicalHostTarget(t *testing.T) {
	for _, tc := range []struct {
		name           string
		recorded       string
		host           string
		indexPlatform  string
		retainChecksum bool
	}{
		{"macOS alias", "darwin_arm64", "macos_arm64", "macos_arm64", true},
		{"Linux default libc", "linux_amd64", "linux_amd64_gnu", "linux_amd64", true},
		{"architecture alias", "linux_x86_64", "linux_amd64", "linux_amd64", true},
		{"different libc", "linux_amd64_musl", "linux_amd64", "linux_amd64", false},
		{"different variant", "linux_amd64_v3", "linux_amd64", "linux_amd64", false},
		{"missing platform", "", "linux_amd64", "linux_amd64", false},
		{"invalid platform", "linux__amd64", "linux_amd64", "linux_amd64", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := hostlessPlanFixture(t, tc.host, true)
			checksum := strings.Repeat("f", 64)
			lock := v1Lock(lockInfo{Name: "alpha", Version: semver.MustParse("1.1.0"), Platform: tc.recorded, Checksum: checksum})
			planned, warnings, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), lock)
			require.NoError(t, err)
			require.Len(t, planned, 1)
			require.True(t, planned[0].hasHostPackage())
			assert.Equal(t, tc.indexPlatform, planned[0].Package.PlatformTuple)
			if tc.retainChecksum {
				assert.Equal(t, checksum, planned[0].LibrarySHA256)
				assert.Empty(t, warnings)
				return
			}
			assert.Empty(t, planned[0].LibrarySHA256)
			recorded := tc.recorded
			if recorded == "" {
				recorded = "unknown"
			}
			assert.Equal(t, []string{fmt.Sprintf(
				"warning: ignoring the checksum in the lock file for driver alpha (recorded platform: %s): it was not recorded for this platform (%s)",
				recorded, tc.host)}, warnings)
		})
	}
}

func TestPlanCompletesV2LockWithAliasHostBuild(t *testing.T) {
	entry := lockedAlpha("1.1.0", pathArtifact(t, "linux_amd64", "alpha/1.1.0/alpha-linux.tar.gz", planHashC))
	f := hostlessPlanFixture(t, "darwin_arm64", true)
	planned, warnings, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), v2Lock(entry))
	require.NoError(t, err)
	require.Len(t, planned, 1)
	require.True(t, planned[0].hasHostPackage())
	assert.Equal(t, "macos_arm64", planned[0].Package.PlatformTuple)
	assert.Equal(t, lockHashPrefix+planHashD, artifactTargets(planned[0].Entry)[testSyncTarget(t, "macos_arm64")])
	assert.Empty(t, warnings)
}

// TestPlanKeepsLockEntryWithoutHostBuild pins that dbc lock keeps a lock entry
// that has no artifact for this host when the locked version has no build
// for it, while dbc sync cannot complete it.
func TestPlanKeepsLockEntryWithoutHostBuild(t *testing.T) {
	entry := lockedAlpha("1.0.0", pathArtifact(t, "linux_amd64", "alpha/1.0.0/alpha-linux.tar.gz", planHashA))
	f := hostlessPlanFixture(t, "windows_amd64", true)
	planned, warnings, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), v2Lock(entry))
	require.NoError(t, err)
	require.Len(t, planned, 1)
	assert.Equal(t, []string{"warning: driver alpha 1.0.0 has no build for this platform (windows_amd64); dbc sync will fail here"}, warnings)
	assert.False(t, planned[0].hasHostPackage())
	assert.Equal(t, entry, planned[0].Entry)
	assert.Len(t, f.boundIndexed, 1, "the locked registry is asked whether a host build exists")

	f = hostlessPlanFixture(t, "windows_amd64", false)
	_, _, err = f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), v2Lock(entry))
	require.ErrorContains(t, err, "could not complete the lock entry of driver alpha")
}

// hostlessBase serves test-driver-1 1.0.0 with a build only for otherTarget,
// so the host of the test has none.
func hostlessBase(hash string) baseModel {
	base := testBaseModel()
	index := func() ([]dbc.Driver, error) {
		return decodeTestIndex(fmt.Sprintf(`drivers:
  - name: Test Driver 1
    path: test-driver-1
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: %s
            url: test-driver-1/1.0.0/test-driver-1-other.tar.gz
            hash: sha256:%s
`, otherTarget, hash))
	}
	base = useDrivers(base, index)
	base.getRegistryIndex = testSingleIndexFetcher(func(dbc.Registry) ([]dbc.Driver, error) { return index() })
	return base
}

func (suite *SubcommandTestSuite) TestLockWithoutHostBuild() {
	listPath := suite.writeDriverList("test-driver-1")
	var counters syncCounters
	out := suite.runCmd(LockCmd{Path: listPath}.GetModelCustom(counters.counted(hostlessBase(strings.Repeat("a", 64)))))
	suite.Contains(out, "test-driver-1-1.0.0")
	suite.Zero(counters.downloads, "no archive of another platform is downloaded")
	d := suite.lockedDriverEntry("test-driver-1")
	suite.Equal(map[resolution.Target]string{
		testSyncTarget(suite.T(), otherTarget): lockHashPrefix + strings.Repeat("a", 64),
	}, artifactTargets(d))

	// dbc sync resolves the same version from the lock and fails to install it.
	before := suite.readLockBytes()
	out = suite.runCmdErr(SyncCmd{Path: listPath}.GetModelCustom(hostlessBase(strings.Repeat("a", 64))))
	suite.Contains(out, "test-driver-1")
	suite.Contains(out, config.PlatformTuple())
	suite.Equal(before, suite.readLockBytes())
	suite.driverIsNotInstalled("test-driver-1")
}

func (suite *SubcommandTestSuite) TestLockWithoutHostBuildJSON() {
	listPath := suite.writeDriverList("test-driver-1")
	out := suite.runCmd(LockCmd{Path: listPath, Json: true}.GetModelCustom(hostlessBase(strings.Repeat("a", 64))))
	var envelope struct {
		Payload jsonschema.LockStatus `json:"payload"`
	}
	suite.Require().NoError(json.Unmarshal([]byte(out), &envelope))
	suite.Equal([]jsonschema.LockedDriver{{Name: "test-driver-1", Version: "1.0.0"}}, envelope.Payload.Drivers)
}

// TestAddWithoutHostBuild pins that dbc add, like dbc lock, does not need a
// build of the selected version for this platform.
func (suite *SubcommandTestSuite) TestAddWithoutHostBuild() {
	listPath := suite.writeDriverList()
	suite.runCmd(AddCmd{Path: listPath, Driver: []string{"test-driver-1"}}.GetModelCustom(hostlessBase(strings.Repeat("a", 64))))
	data, err := os.ReadFile(listPath)
	suite.Require().NoError(err)
	suite.Contains(string(data), "[drivers.test-driver-1]")
}
