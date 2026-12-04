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
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/internal/jsonschema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSyncUpgradeFlags(t *testing.T) {
	var args cmds
	parser, err := newParser(&args)
	require.NoError(t, err)
	require.NoError(t, parser.Parse([]string{"sync", "--upgrade"}))
	assert.True(t, args.Sync.Upgrade)
	require.NoError(t, parser.Parse([]string{"sync", "--upgrade-driver", "alpha", "--upgrade-driver=beta"}))
	assert.Equal(t, lockDriverNames{"alpha", "beta"}, args.Sync.UpgradeDriver)

	for _, argv := range [][]string{
		{"sync", "--upgrade-driver"},
		{"sync", "--upgrade-driver", "alpha=1.2.0"},
		{"sync", "--upgrade-driver", "alpha", "--upgrade-driver"},
	} {
		var args cmds
		parser, err := newParser(&args)
		require.NoError(t, err)
		assert.Error(t, parser.Parse(argv), argv)
	}
}

func (suite *SubcommandTestSuite) TestSyncUpgradeInstallsSelectedVersion() {
	const driver, other = "test-driver-1", "test-driver-no-sig"
	for _, all := range []bool{false, true} {
		name := "selected"
		if all {
			name = "all"
		}
		suite.Run(name, func() {
			path := suite.writeList("[drivers." + driver + "]\nversion = '=1.0.0'\n[drivers." + other + "]\n")
			cmd := SyncCmd{Path: path, Level: suite.configLevel, SkipPackageSignatureCheck: true}
			base := testBaseModel()
			suite.runCmd(cmd.GetModelCustom(base))
			suite.driverIsInstalledWithVersion(driver, "1.0.0", true)
			oldOther := suite.lockedDriverEntry(other)

			suite.writeDriverList(driver, other)
			list, err := os.ReadFile(path)
			suite.Require().NoError(err)
			cmd.Upgrade = all
			if !all {
				cmd.UpgradeDriver = lockDriverNames{driver}
			}
			cmd.Json = all
			cmd.JsonStreamProgress = !all
			var output string
			stderr := captureStderr(suite, func() {
				output = suite.runCmd(cmd.GetModelCustom(base))
			})
			suite.Contains(stderr, "version changed from 1.0.0 to 1.1.0")
			suite.NotContains(output, "version changed")
			var final jsonschema.Envelope
			events := 0
			for line := range strings.SplitSeq(output, "\n") {
				if strings.TrimSpace(line) == "" {
					continue
				}
				suite.Require().NoError(json.Unmarshal([]byte(line), &final))
				events++
			}
			if all {
				suite.Equal(1, events)
			} else {
				suite.Greater(events, 1)
			}
			suite.Equal("sync.status", final.Kind)
			var status jsonschema.SyncStatus
			suite.Require().NoError(json.Unmarshal(final.Payload, &status))
			suite.Require().NotEmpty(status.Installed)
			suite.Equal(driver, status.Installed[0].Name)
			suite.Equal("1.1.0", status.Installed[0].Version)
			if suite.supportsReuse() {
				suite.Equal([]jsonschema.SyncedDriver{{Name: other, Version: oldOther.Version}}, status.Skipped)
			}
			suite.assertLockedArchive(driver, "1.1.0", "test-driver-1.1.tar.gz")
			suite.driverIsInstalledWithVersion(driver, "1.1.0", true)
			suite.Equal(oldOther, suite.lockedDriverEntry(other))
			after, err := os.ReadFile(path)
			suite.Require().NoError(err)
			suite.Equal(list, after)
		})
	}
}

func (suite *SubcommandTestSuite) TestSyncUpgradeRejectsConflictingOptions() {
	const driver = "test-driver-1"
	path := suite.writeDriverList(driver)
	suite.runCmd(LockCmd{Path: path}.GetModelCustom(testBaseModel()))
	lock := suite.readLockBytes()
	for _, tc := range []struct {
		args SyncCmd
		want string
	}{
		{SyncCmd{Locked: true, Upgrade: true}, "--locked cannot be used with --upgrade or --upgrade-driver"},
		{SyncCmd{Locked: true, UpgradeDriver: lockDriverNames{driver}}, "--locked cannot be used with --upgrade or --upgrade-driver"},
		{SyncCmd{Upgrade: true, UpgradeDriver: lockDriverNames{driver}}, "--upgrade and --upgrade-driver cannot be used together"},
		{SyncCmd{UpgradeDriver: lockDriverNames{"unknown"}}, "driver \"unknown\" is not in the driver list"},
	} {
		cmd := tc.args
		cmd.Path, cmd.Json = path, true
		if cmd.Locked {
			// A missing directory would fail the project lock if consulted.
			cmd.Path = filepath.Join(suite.tempdir, "missing", "dbc.toml")
		}
		var counters syncCounters
		out := suite.runCmdErr(cmd.GetModelCustom(counters.counted(testBaseModel())))
		suite.assertJSONErrorEnvelope(out, "sync_failed", tc.want)
		suite.Zero(counters.index + counters.boundIndex + counters.downloads)
		suite.Equal(lock, suite.readLockBytes())
		suite.driverIsNotInstalled(driver)
	}
}

func (suite *SubcommandTestSuite) TestSyncUpgradeRejectsSignerChangeBeforeDownloading() {
	const driver = "test-driver-1"
	path := suite.writeList("[drivers." + driver + "]\nversion = '=1.0.0'\n")
	suite.runCmd(LockCmd{Path: path}.GetModelCustom(testBaseModel()))
	lock := suite.pinOtherSigner(driver)
	suite.writeList("[drivers." + driver + "]\nversion = '>=1.1.0'\n")

	var counters syncCounters
	cmd := SyncCmd{Path: path, Level: suite.configLevel, SkipPackageSignatureCheck: true, UpgradeDriver: lockDriverNames{driver}, Json: true}
	out := suite.runCmdErr(cmd.GetModelCustom(counters.counted(testBaseModel())))
	suite.assertJSONErrorEnvelope(out, "sync_failed",
		"dbc lock --upgrade-driver "+driver+" --allow-signer-change "+driver,
		"the lock file was not changed", otherFingerprint, testSigner.Fingerprint)
	suite.Equal(lock, suite.readLockBytes())
	suite.Zero(counters.downloads)
	suite.driverIsNotInstalled(driver)
}

const lockWrittenWarning = "warning: the lock file was written, but installation did not complete. Fix the error and rerun dbc sync."

func (suite *SubcommandTestSuite) TestSyncUpgradeInstallFailureKeepsNewLock() {
	const driver = "test-driver-1"
	path := suite.writeList("[drivers." + driver + "]\nversion = '=1.0.0'\n")
	cmd := SyncCmd{Path: path, Level: suite.configLevel}
	base := testBaseModel()
	suite.runCmd(cmd.GetModelCustom(base))

	suite.writeDriverList(driver)
	cmd.Upgrade = true
	base.downloadPkg = func(dbc.PkgInfo) (*os.File, error) {
		return openTestdataCopy("test-driver-no-sig.tar.gz")
	}
	var out string
	stderr := captureStderr(suite, func() { out = suite.runCmdErr(cmd.GetModelCustom(base)) })
	suite.Equal(1, strings.Count(stderr, lockWrittenWarning))
	suite.Contains(out, "failed to verify signature")
	suite.assertLockedArchive(driver, "1.1.0", "test-driver-no-sig.tar.gz")
	suite.driverIsInstalledWithVersion(driver, "1.0.0", true)
}

func (suite *SubcommandTestSuite) TestSyncInstallFailureWarnsOnlyAfterWritingLock() {
	const driver = "test-driver-1"
	path := suite.writeList("[drivers." + driver + "]\nversion = '=1.1.0'\n")
	base := testBaseModel()
	base.downloadPkg = func(dbc.PkgInfo) (*os.File, error) {
		return openTestdataCopy("test-driver-no-sig.tar.gz")
	}
	suite.runCmd(LockCmd{Path: path}.GetModelCustom(base))

	for _, locked := range []bool{false, true} {
		cmd := SyncCmd{Path: path, Level: suite.configLevel, Locked: locked, Json: true}
		var out string
		stderr := captureStderr(suite, func() { out = suite.runCmdErr(cmd.GetModelCustom(base)) })
		if locked {
			suite.NotContains(stderr, lockWrittenWarning)
		} else {
			suite.Equal(1, strings.Count(stderr, lockWrittenWarning))
		}
		var envelope jsonschema.Envelope
		suite.Require().NoError(json.Unmarshal([]byte(out), &envelope))
		suite.Equal("error", envelope.Kind)
		var response jsonschema.ErrorResponse
		suite.Require().NoError(json.Unmarshal(envelope.Payload, &response))
		suite.Equal("sync_failed", response.Code)
		suite.Contains(response.Message, "failed to verify signature")
		suite.NotContains(response.Message, lockWrittenWarning)
	}

	base.downloadPkg = func(dbc.PkgInfo) (*os.File, error) {
		return nil, errors.New("download failed")
	}
	cmd := SyncCmd{Path: path, Level: suite.configLevel}
	stderr := captureStderr(suite, func() {
		out := suite.runCmdErr(cmd.GetModelCustom(base))
		suite.Contains(out, "download failed")
	})
	suite.NotContains(stderr, lockWrittenWarning)
}
