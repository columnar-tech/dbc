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
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/internal/resolution"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLockUpdateFlags(t *testing.T) {
	var args cmds
	parser, err := newParser(&args)
	require.NoError(t, err)
	require.NoError(t, parser.Parse([]string{"lock", "--upgrade-driver", "alpha", "--upgrade-driver=beta",
		"--allow-signer-change", "alpha", "--allow-signer-change=beta"}))
	assert.Equal(t, lockDriverNames{"alpha", "beta"}, args.Lock.UpgradeDriver)
	assert.Equal(t, lockDriverNames{"alpha", "beta"}, args.Lock.AllowSignerChange)

	for _, argv := range [][]string{
		{"lock", "--upgrade-driver"},
		{"lock", "--upgrade-driver", "alpha=1.2.0"},
		{"lock", "--allow-signer-change", "--upgrade"},
		{"lock", "--allow-signer-change"},
		{"lock", "--allow-signer-change", "alpha", "--allow-signer-change"},
		{"sync", "--allow-signer-change", "alpha"},
	} {
		var args cmds
		parser, err := newParser(&args)
		require.NoError(t, err)
		assert.Error(t, parser.Parse(argv), argv)
	}

	list := listOf(map[string]driverSpec{"alpha": {}})
	assert.ErrorContains(t, (lockUpdate{all: true, drivers: lockDriverNames{"alpha"}}).validate(list), "cannot be used together")
	assert.ErrorContains(t, (lockUpdate{drivers: lockDriverNames{"missing"}}).validate(list), "is not in the driver list")
}

func TestPlanLockUpgradesSelectedDrivers(t *testing.T) {
	alpha := lockedAlpha("1.0.0", pathArtifact(t, planTarget, "alpha/1.0.0/alpha-linux.tar.gz", planHashA))
	beta := lockedNamed("beta", "0.9.0", pathArtifact(t, planTarget, "beta/0.9.0/beta-linux.tar.gz", planHashB))
	for _, tc := range []struct {
		name        string
		update      lockUpdate
		alpha, beta string
		pre         bool
	}{
		{"selected", lockUpdate{drivers: lockDriverNames{"alpha"}}, "1.1.0", "0.9.0", false},
		{"all", lockUpdate{all: true}, "1.1.0", "1.0.0", false},
		{"allow prerelease", lockUpdate{all: true}, "2.0.0-beta.1", "1.0.0", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPlanFixture(t)
			f.planner.update = tc.update
			list := listOf(map[string]driverSpec{"alpha": {Version: constraint(t, "<2.1")}, "beta": {}})
			if tc.pre {
				list.Drivers["alpha"] = driverSpec{Version: constraint(t, "<2.1"), Prerelease: "allow"}
			}
			planned, _, err := f.planner.plan(list, v2Lock(alpha, beta))
			require.NoError(t, err)
			require.Len(t, planned, 2)
			assert.Equal(t, tc.alpha, planned[0].Entry.Version)
			assert.Equal(t, tc.beta, planned[1].Entry.Version)
			// Only the registry with the locked signer is searched, once
			// for every driver resolved again.
			assert.False(t, f.planner.indexLoaded)
			assert.Equal(t, []*url.URL{planRegistryURL}, f.boundIndexed)
			if !tc.update.all {
				assert.Equal(t, beta, planned[1].Entry)
			}
		})
	}

	t.Run("respects version and platform constraints", func(t *testing.T) {
		f := newPlanFixture(t)
		f.planner.update.all = true
		list := listWithPlatforms([]string{planTarget, "macos_arm64"}, map[string]driverSpec{
			"alpha": {Version: constraint(t, "<1.1")},
		})
		planned, _, err := f.planner.plan(list, v2Lock(alpha))
		require.NoError(t, err)
		assert.Equal(t, "1.0.0", planned[0].Entry.Version)
		assert.Len(t, planned[0].Entry.Artifacts, 2)
	})

	t.Run("v1 skips version preference and keeps only an applicable proof", func(t *testing.T) {
		v1 := v1Lock(lockInfo{Name: "alpha", Version: semver.MustParse("1.0.0"), Platform: planTarget, Checksum: planHashA})
		for _, match := range []bool{false, true} {
			f := newPlanFixture(t)
			f.planner.update.all = true
			spec := driverSpec{}
			if match {
				spec.Version = constraint(t, "=1.0.0")
			}
			planned, warnings, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": spec}), v1)
			require.NoError(t, err)
			if match {
				assert.Equal(t, planHashA, planned[0].LibrarySHA256)
				assert.Empty(t, warnings)
			} else {
				assert.Equal(t, "1.1.0", planned[0].Entry.Version)
				assert.Empty(t, planned[0].LibrarySHA256)
				require.Len(t, warnings, 1)
				assert.Contains(t, warnings[0], "ignoring the checksum")
			}
		}
	})
}

func TestPlanLockUpgradeReusesArtifactPins(t *testing.T) {
	size := int64(42)
	host := pathArtifact(t, planTarget, "alpha/1.0.0/alpha-linux.tar.gz", planHashA)
	host.Size = &size
	other := pathArtifact(t, "macos_arm64", "alpha/1.0.0/alpha-macos.tar.gz", planHashB)
	other.Size = &size
	entry := lockedAlpha("1.0.0", host, other)
	for _, tc := range []struct {
		name      string
		hostHash  string
		otherHash string
		wantError string
		declared  bool
	}{
		{"hashes omitted", "", "", "", false},
		{"declared hashes omitted", "", "", "", true},
		{"conflicting host hash", planHashC, "", planTarget, false},
		{"conflicting optional hash", "", planHashC, "macos_arm64", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPlanFixture(t)
			f.planner.update.all = true
			f.useIndex(updateTestIndex(f.registries[0], fmt.Sprintf(`drivers:
  - path: alpha
    pkginfo:
      - version: 1.0.0
        packages:
          - platform: linux_x86_64
            url: alpha/1.0.0/alpha-linux.tar.gz
%s          - platform: macos_arm64
            url: alpha/1.0.0/alpha-macos.tar.gz
%s`, optionalTestHash(tc.hostHash), optionalTestHash(tc.otherHash))))
			specs := map[string]driverSpec{"alpha": {}}
			list := listOf(specs)
			if tc.declared {
				list = listWithPlatforms([]string{planTarget, "macos_arm64"}, specs)
			}
			planned, _, err := f.planner.plan(list, v2Lock(entry))
			if tc.wantError != "" {
				require.ErrorContains(t, err, "published archive hash")
				assert.ErrorContains(t, err, "If the publisher confirms the change, see 'Accepting a corrected archive' at https://docs.columnar.tech/dbc/guides/driver_list/")
				assert.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)
			require.Len(t, planned, 1)
			assert.ElementsMatch(t, entry.Artifacts, planned[0].Entry.Artifacts)
			assert.Equal(t, planHashA, planned[0].Package.ArchiveSHA256)
			assert.Equal(t, &size, planned[0].ArchiveSize)
			assert.Empty(t, planned[0].Unmeasured)
		})
	}
}

func optionalTestHash(hash string) string {
	if hash == "" {
		return ""
	}
	return "            hash: sha256:" + hash + "\n"
}

func TestPlanLockUpgradeRetainsUnreplacedArtifacts(t *testing.T) {
	host := pathArtifact(t, planTarget, "alpha-linux.tar.gz", planHashA)
	other := pathArtifact(t, "macos_arm64", "alpha-macos.tar.gz", planHashB)
	other.Size = new(int64(42))
	for _, tc := range []struct {
		name     string
		packages string
		declared bool
	}{
		{name: "target missing"},
		{name: "target ambiguous", packages: `          - platform: macos_arm64
            url: alpha-macos.tar.gz
          - platform: darwin_aarch64
            url: other-macos.tar.gz
`},
		{name: "invalid published hash", packages: `          - platform: macos_arm64
            url: alpha-macos.tar.gz
            hash: sha256:invalid
`},
		{name: "target removed from declared platforms", declared: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPlanFixture(t)
			f.planner.update.all = true
			f.useIndex(updateTestIndex(f.registries[0], `drivers:
  - path: alpha
    pkginfo:
      - version: 1.0.0
        packages:
          - platform: linux_amd64
            url: alpha-linux.tar.gz
`+optionalTestHash(planHashA)+tc.packages))
			old := v2Lock(lockedAlpha("1.0.0", host, other))
			specs := map[string]driverSpec{"alpha": {}}
			list := listOf(specs)
			if tc.declared {
				old.V2.Platforms = []resolution.Target{host.Target, other.Target}
				list = listWithPlatforms([]string{planTarget}, specs)
			}
			planned, warnings, err := f.planner.plan(list, old)
			require.NoError(t, err)
			require.Len(t, planned, 1)
			assert.Empty(t, warnings)
			assert.ElementsMatch(t, []lockedArtifact{host, other}, planned[0].Entry.Artifacts)
			assert.Empty(t, planned[0].Unmeasured)
			result := v2Lock(planned[0].Entry).V2
			result.Platforms = f.planner.platforms
			if tc.declared {
				assert.Equal(t, []resolution.Target{host.Target}, result.Platforms)
			}
			require.NoError(t, result.validate())
		})
	}
}

func TestPlanLockUpgradeRetainsPinsAtSharedLocation(t *testing.T) {
	for _, tc := range []struct {
		name string
		hash string
	}{
		{"same hash", planHashA},
		{"different hash", planHashB},
		{"hash pending measurement", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPlanFixture(t)
			f.planner.update.all = true
			f.useIndex(updateTestIndex(f.registries[0], `drivers:
  - path: alpha
    pkginfo:
      - version: 1.0.0
        packages:
          - platform: linux_amd64
            url: shared.tar.gz
`+optionalTestHash(tc.hash)))
			old := pathArtifact(t, "macos_arm64", "shared.tar.gz", planHashA)
			old.Location = resolution.ArtifactLocation{Kind: resolution.ArtifactLocationURL, Value: planRegistryURL.String() + "/shared.tar.gz"}
			lock := v2Lock(lockedAlpha("1.0.0", old))
			planned, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), lock)
			if tc.hash == planHashB {
				require.ErrorContains(t, err, "cannot retain the locked artifact for macos_arm64")
				assert.ErrorContains(t, err, "the selected artifact for linux_amd64 has a different hash")
				return
			}
			require.NoError(t, err)
			require.Len(t, planned, 1)
			assert.Contains(t, planned[0].Entry.Artifacts, old)
			if tc.hash == "" {
				// The final lock validation rejects a conflicting measured hash.
				planned[0].Entry.Artifacts[0].Hash = lockHashPrefix + planHashB
				require.ErrorContains(t, v2Lock(planned[0].Entry).V2.validate(), "appears with different hashes")
				planned[0].Entry.Artifacts[0].Hash = lockHashPrefix + planHashA
			}
			require.NoError(t, v2Lock(planned[0].Entry).V2.validate())
		})
	}
}

func updateTestIndex(registry dbc.Registry, data string) func() (dbc.Index, error) {
	return testIndexFetcher(func() ([]dbc.Driver, error) {
		drivers, err := decodeTestIndex(data)
		return bindTestDrivers(drivers, registry), err
	})
}

func TestPlanLockUpgradeChangesVersionOrSourceWithoutReusingPins(t *testing.T) {
	for _, tc := range []struct {
		name, oldRegistry, version, oldLocation, notice string
	}{
		{"old registry removed", "https://old.example.com", "1.0.0+a", "alpha.tar.gz", "source changed from registry https://old.example.com"},
		{"same precedence", planRegistryURL.String(), "1.0.0+b", "alpha.tar.gz", "version changed from 1.0.0+a to 1.0.0+b"},
		{"location changed", planRegistryURL.String(), "1.0.0+a", "old.tar.gz", "archive location for linux_amd64 changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPlanFixture(t)
			f.planner.update.drivers = lockDriverNames{"alpha"}
			f.useIndex(updateTestIndex(f.registries[0], fmt.Sprintf(`drivers:
  - path: alpha
    pkginfo:
      - version: %s
        packages:
          - platform: linux_amd64
            url: alpha.tar.gz
            hash: sha256:%s
`, tc.version, planHashB)))
			other := pathArtifact(t, "macos_arm64", "alpha-macos.tar.gz", planHashC)
			old := lockedAlpha("1.0.0+a", pathArtifact(t, planTarget, tc.oldLocation, planHashA), other)
			old.Source.URL = tc.oldRegistry
			planned, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), v2Lock(old))
			require.NoError(t, err)
			assert.Equal(t, planRegistryURL.String(), planned[0].Entry.Source.URL)
			assert.Equal(t, tc.version, planned[0].Entry.Version)
			assert.Equal(t, planHashB, planned[0].Package.ArchiveSHA256)
			if old.Version == tc.version && old.Source.URL == planRegistryURL.String() {
				assert.Contains(t, planned[0].Entry.Artifacts, other)
			} else {
				assert.Len(t, planned[0].Entry.Artifacts, 1)
			}
			// The registry with the locked signer is searched, also when
			// the locked registry is no longer configured.
			assert.False(t, f.planner.indexLoaded)
			assert.Equal(t, []*url.URL{planRegistryURL}, f.boundIndexed)
			assert.Contains(t, strings.Join(planned[0].lockNotices, "\n"), tc.notice)
		})
	}
}

func TestPlanLockUpgradeRejectsImplicitUnsignedMigration(t *testing.T) {
	f := newPlanFixture(t)
	f.registries[0].Signing = dbc.Unsigned()
	f.planner.update = lockUpdate{drivers: lockDriverNames{"alpha"}, allowSigners: lockDriverNames{"alpha"}}
	old := lockedAlpha("1.0.0", pathArtifact(t, planTarget, "alpha.tar.gz", planHashA))
	old.Signer = lockedSigner{Type: lockSignerNone}
	old.Source.URL = "https://old.example.com"
	_, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), v2Lock(old))
	require.ErrorContains(t, err, "declare the destination registry")
	assert.ErrorContains(t, err, old.Source.URL)
	assert.ErrorContains(t, err, planRegistryURL.String())
	assert.ErrorContains(t, err, "signer type none -> none")
}

func (suite *SubcommandTestSuite) TestLockUpgradeReplaysWithoutAnIndex() {
	const driver = "test-driver-1"
	listPath := suite.writeDriverList(driver)
	beforeList, err := os.ReadFile(listPath)
	suite.Require().NoError(err)
	hash := testArchiveSHA256(suite, "test-driver-1.tar.gz")
	suite.runCmd(LockCmd{Path: listPath}.GetModelCustom(hashedBaseModel(hash)))
	old := suite.readV2Lock()
	old.Drivers[0].Source.URL = "https://retired.example.com"
	suite.Require().NoError(writeLockFileV2(suite.lockPath(), old))
	suite.runCmd(LockCmd{Path: listPath, UpgradeDriver: lockDriverNames{driver}}.GetModelCustom(testBaseModel()))
	suite.assertLockedArchive(driver, "1.1.0", "test-driver-1.1.tar.gz")
	lock := suite.readLockBytes()

	var counters syncCounters
	base := counters.counted(unreachableRegistries(testBaseModel()))
	suite.runCmd(SyncCmd{Path: listPath, Level: suite.configLevel, Locked: true}.GetModelCustom(base))
	suite.Zero(counters.index + counters.boundIndex)
	suite.Equal(lock, suite.readLockBytes())
	suite.driverIsInstalledWithVersion(driver, "1.1.0", true)
	afterList, err := os.ReadFile(listPath)
	suite.Require().NoError(err)
	suite.Equal(beforeList, afterList)
}

func (suite *SubcommandTestSuite) TestLockUpgradeRejectsChangedPublishedHash() {
	const driver = "test-driver-1"
	listPath := suite.writeDriverList(driver)
	hash := testArchiveSHA256(suite, "test-driver-1.tar.gz")
	suite.runCmd(LockCmd{Path: listPath}.GetModelCustom(hashedBaseModel(hash)))
	before := suite.readLockBytes()

	var counters syncCounters
	cmd := LockCmd{Path: listPath, Upgrade: true}
	err := suite.runCmdErr(cmd.GetModelCustom(counters.counted(hashedBaseModel(planHashA))))
	suite.Contains(err, "published archive hash")
	suite.Contains(err, hash)
	suite.Contains(err, planHashA)
	suite.Contains(err, "the lock file was not changed")
	suite.Equal(before, suite.readLockBytes())
	suite.Zero(counters.downloads)
}

func (suite *SubcommandTestSuite) TestLockUpgradeApprovalIsPerDriver() {
	const alpha, beta = "test-driver-1", "test-driver-no-sig"
	listPath := suite.writeDriverList(alpha, beta)
	suite.runCmd(LockCmd{Path: listPath}.GetModelCustom(testBaseModel()))
	suite.pinOtherSigner(alpha)
	before := suite.pinOtherSigner(beta)

	var counters syncCounters
	up := LockCmd{Path: listPath, Upgrade: true, AllowSignerChange: lockDriverNames{alpha}}
	stderr := captureStderr(suite, func() {
		err := suite.runCmdErr(up.GetModelCustom(counters.counted(testBaseModel())))
		suite.Contains(err, "dbc lock --upgrade-driver "+beta+" --allow-signer-change "+beta)
		suite.Contains(err, otherFingerprint)
	})
	suite.NotContains(stderr, "accepted signer change")
	suite.Zero(counters.downloads)
	suite.Equal(before, suite.readLockBytes())

	up.AllowSignerChange = append(up.AllowSignerChange, beta)
	stderr = captureStderr(suite, func() {
		suite.runCmd(up.GetModelCustom(testBaseModel()))
	})
	for _, driver := range []string{alpha, beta} {
		suite.Contains(stderr, "driver "+driver+": accepted signer change")
		suite.Equal(testSigner, suite.lockedDriverEntry(driver).Signer)
	}
	suite.Contains(stderr, "openpgp "+otherFingerprint)
	suite.Contains(stderr, "openpgp "+testSigner.Fingerprint)
}

func (suite *SubcommandTestSuite) TestLockRejectsUnusedSignerApprovals() {
	const alpha, beta = "test-driver-1", "test-driver-2"
	listPath := suite.writeDriverList(alpha)
	suite.runCmd(LockCmd{Path: listPath}.GetModelCustom(testBaseModel()))
	before := suite.readLockBytes()
	suite.writeDriverList(alpha, beta)
	for _, driver := range []lockDriverNames{nil, {alpha}} {
		var counters syncCounters
		cmd := LockCmd{Path: listPath, UpgradeDriver: driver, AllowSignerChange: lockDriverNames{"absent", alpha, beta}}
		err := suite.runCmdErr(cmd.GetModelCustom(counters.counted(testBaseModel())))
		suite.Contains(err, "unused --allow-signer-change for absent, "+alpha+", "+beta)
		suite.Zero(counters.downloads)
		suite.Equal(before, suite.readLockBytes())
	}
}

func (suite *SubcommandTestSuite) TestLockUpgradeHTTPReusesChecksumWhenChangingSigner() {
	suite.skipUnlessLinuxAMD64()
	const driver = "httpdrv"
	f := newHTTPFiles(suite.T())
	f.files["/checksum"] = []byte(planHashA + "\n")
	checksum := "checksum_url = '" + f.URL + "/checksum'\n"

	listPath := suite.httpList(f, "", checksum+"signing_key = false\n")
	suite.runCmd(LockCmd{Path: listPath}.GetModelCustom(httpBase()))
	before := suite.readLockBytes()
	old := suite.lockedDriverEntry(driver)
	suite.Equal(1, f.total())

	key := generateHTTPTestKey(suite.T(), "new")
	armored, err := key.GetArmoredPublicKey()
	suite.Require().NoError(err)
	keys := "[signing_keys.new]\ntype = 'openpgp'\npublic_key = '''\n" + armored + "\n'''\n\n"
	suite.httpList(f, keys, checksum+"signing_key = 'new'\n")

	cmd := LockCmd{Path: listPath, AllowSignerChange: lockDriverNames{driver}}
	out := suite.runCmdErr(cmd.GetModelCustom(httpBase()))
	suite.Contains(out, "dbc lock --upgrade-driver httpdrv --allow-signer-change httpdrv")
	suite.Contains(out, "HTTP template "+old.Source.TemplateSHA256)
	suite.Contains(out, key.GetFingerprint())
	suite.Equal(before, suite.readLockBytes())
	suite.Equal(1, f.total())

	cmd.UpgradeDriver = lockDriverNames{driver}
	stderr := captureStderr(suite, func() {
		suite.runCmd(cmd.GetModelCustom(httpBase()))
	})
	suite.Contains(stderr, "accepted signer change")
	suite.Contains(stderr, "openpgp "+key.GetFingerprint())
	suite.Equal(old.Artifacts, suite.lockedDriverEntry(driver).Artifacts)
	suite.Equal(1, f.total())

	suite.httpList(f, "", checksum+"signing_key = false\n")
	stderr = captureStderr(suite, func() {
		suite.runCmd(cmd.GetModelCustom(httpBase()))
	})
	suite.Contains(stderr, "future installations will not verify the driver library signature")
	suite.Equal(old.Signer, suite.lockedDriverEntry(driver).Signer)
	suite.Equal(old.Artifacts, suite.lockedDriverEntry(driver).Artifacts)
	suite.Equal(1, f.total(), "the locked checksum is never fetched again")
}

// Both errors about another signing key must say what to check before the
// command that approves it, since the lock file may come from a newer dbc. The
// advice about keys must stay out of the errors about unsigned sources.
func TestSignerChangeAdviceChecksBeforeApproval(t *testing.T) {
	const (
		version  = "first check your version of dbc (another version may have a different built-in key)"
		confirm  = "confirm the new key with the publisher"
		unsigned = "first check that its source is meant to be unsigned"
	)
	old := lockedSigner{Type: lockSignerOpenPGP, Fingerprint: otherFingerprint}
	none := lockedSigner{Type: lockSignerNone}
	source := lockedSource{Type: lockSourceRegistry, URL: planRegistryURL.String()}

	for _, tc := range []struct {
		name      string
		old       lockedSigner
		now       *lockedSigner
		want, not []string
	}{
		{"another key", old, &testSigner, []string{version, confirm}, []string{unsigned}},
		{"registry no longer configured", old, nil, []string{version, confirm}, []string{unsigned}},
		{"signed to unsigned", old, &none, []string{unsigned}, []string{version, confirm}},
		{"unsigned to signed", none, &testSigner, nil, []string{version, confirm, unsigned}},
		{"unsigned to unsigned", none, &none, nil, []string{version, confirm, unsigned}},
	} {
		check := func(t *testing.T, err error, configured string) {
			t.Helper()
			before, _, ok := strings.Cut(err.Error(), "run `dbc lock ")
			require.True(t, ok, err.Error())
			for _, s := range tc.want {
				assert.Contains(t, before, s)
			}
			if slices.Contains(tc.want, version) {
				assert.Contains(t, before, configured)
			}
			for _, s := range tc.not {
				assert.NotContains(t, err.Error(), s)
			}
		}
		t.Run(tc.name+"/resolving again", func(t *testing.T) {
			within := recordedSigner{signer: tc.old, identity: source.URL}
			check(t, withSignerChangeAdvice(&noSignerRegistryError{want: within, now: tc.now}, "alpha", within, true),
				"the configured registries and their signing keys")
		})
		if tc.now == nil {
			continue
		}
		for _, replay := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/replay=%t", tc.name, replay), func(t *testing.T) {
				check(t, &signerMismatchError{name: "alpha", replay: replay,
					old:       lockedDriver{Signer: tc.old, Source: source},
					candidate: lockedDriver{Signer: *tc.now, Source: source},
				}, "the signing key that its source is configured with")
			})
		}
	}
}

// A pin that the configuration does not select stops lock and sync before
// they fetch, install or write anything, whether the configured key is the
// built-in one or a registry's own.
func (suite *SubcommandTestSuite) TestSignerMismatchChangesNothing() {
	const driver = "test-driver-1"
	for name, policy := range map[string]dbc.SigningPolicy{
		"built-in key":       {},
		"registry's own key": dbc.SignWith(testSigningKey(suite.T(), "acme")),
	} {
		suite.Run(name, func() {
			if err := os.Remove(suite.lockPath()); !errors.Is(err, os.ErrNotExist) {
				suite.Require().NoError(err)
			}
			regs := newTwoRegistries()
			regs.second.Signing = policy
			path := suite.writeList("[drivers." + driver + "]\nversion = '=1.0.0'\n" +
				"source = { type = 'registry', url = '" + secondRegistryURL + "' }\n")
			suite.runCmd(LockCmd{Path: path}.GetModelCustom(regs.base()))
			before := suite.pinOtherSigner(driver)

			for cmd, model := range map[string]func(baseModel) tea.Model{
				"lock": func(b baseModel) tea.Model { return LockCmd{Path: path}.GetModelCustom(b) },
				"sync": func(b baseModel) tea.Model { return SyncCmd{Path: path, Level: suite.configLevel}.GetModelCustom(b) },
				"sync --locked": func(b baseModel) tea.Model {
					return SyncCmd{Path: path, Level: suite.configLevel, Locked: true}.GetModelCustom(b)
				},
			} {
				var counters syncCounters
				out := suite.runCmdErr(model(counters.counted(regs.base())))
				suite.Contains(out, "pins the signing key "+otherFingerprint, cmd)
				suite.Contains(out, "first check your version of dbc", cmd)
				suite.Zero(counters.index+counters.boundIndex+counters.downloads, cmd)
				suite.Equal(before, suite.readLockBytes(), cmd)
				suite.driverIsNotInstalled(driver)
			}
		})
	}
}
