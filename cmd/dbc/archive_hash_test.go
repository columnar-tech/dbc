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
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/config"
	"github.com/go-faster/yaml"
)

func testArchiveSHA256(suite *SubcommandTestSuite, name string) string {
	data, err := os.ReadFile(filepath.Join("testdata", name))
	suite.Require().NoError(err)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// hashedRegistry returns a registry with test-driver-1 v1.0.0 publishing hash.
func hashedRegistry(hash string) func() ([]dbc.Driver, error) {
	return func() ([]dbc.Driver, error) {
		index := fmt.Sprintf(`drivers:
  - name: Test Driver 1
    description: This is a test driver
    license: MIT
    path: test-driver-1
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: %s
            url: test-driver-1/1.0.0/test-driver-1.tar.gz
            hash: sha256:%s
`, config.PlatformTuple(), hash)
		var decoded struct {
			Drivers []dbc.Driver `yaml:"drivers"`
		}
		if err := yaml.Unmarshal([]byte(index), &decoded); err != nil {
			return nil, err
		}
		for i := range decoded.Drivers {
			decoded.Drivers[i].Registry = &testRegistry
		}
		return decoded.Drivers, nil
	}
}

func hashedBaseModel(hash string) baseModel {
	base := testBaseModel()
	base.getDriverRegistry = testIndexFetcher(hashedRegistry(hash))
	return base
}

func (suite *SubcommandTestSuite) TestInstallRegistryHashMatch() {
	m := InstallCmd{Driver: "test-driver-1", Level: suite.configLevel}.
		GetModelCustom(hashedBaseModel(testArchiveSHA256(suite, "test-driver-1.tar.gz")))
	suite.runCmd(m)
	suite.driverIsInstalled("test-driver-1", true)
}

func (suite *SubcommandTestSuite) TestInstallRegistryHashMismatch() {
	zeros := "0000000000000000000000000000000000000000000000000000000000000000"
	m := InstallCmd{Driver: "test-driver-1", Level: suite.configLevel}.
		GetModelCustom(hashedBaseModel(zeros))
	out := suite.runCmdErr(m)
	suite.Contains(out, "archive SHA-256 mismatch")
	suite.Contains(out, zeros)
	suite.Contains(out, testArchiveSHA256(suite, "test-driver-1.tar.gz"))
	suite.driverIsNotInstalled("test-driver-1")
}

func (suite *SubcommandTestSuite) TestInstallRegistryHashMismatchJSON() {
	m := InstallCmd{Driver: "test-driver-1", Level: suite.configLevel, Json: true}.
		GetModelCustom(hashedBaseModel(testArchiveSHA256(suite, "test-driver-1.1.tar.gz")))
	out := suite.runCmdErr(m)
	suite.Contains(out, "archive SHA-256 mismatch")
	suite.driverIsNotInstalled("test-driver-1")
}

func (suite *SubcommandTestSuite) TestInstallRegistryHashMismatchWithSkipSignatureCheck() {
	m := InstallCmd{Driver: "test-driver-1", Level: suite.configLevel, SkipPackageSignatureCheck: true}.
		GetModelCustom(hashedBaseModel(testArchiveSHA256(suite, "test-driver-1.1.tar.gz")))
	suite.Contains(suite.runCmdErr(m), "archive SHA-256 mismatch")
	suite.driverIsNotInstalled("test-driver-1")
}

// TestInstallSameVersionChecksTheArchiveHash pins that an install of the
// installed version keeps it only when the registry publishes the hash of
// the archive it was installed from, and otherwise tries to install the
// package again, which keeps the installed driver when it fails.
func (suite *SubcommandTestSuite) TestInstallSameVersionChecksTheArchiveHash() {
	hash := testArchiveSHA256(suite, "test-driver-1.tar.gz")
	suite.runCmd(InstallCmd{Driver: "test-driver-1", Level: suite.configLevel}.GetModelCustom(hashedBaseModel(hash)))
	old := suite.getInstalledDriver("test-driver-1")

	downloads := 0
	counted := func(base baseModel) baseModel {
		base.downloadPkg = func(pkg dbc.PkgInfo) (*os.File, error) {
			downloads++
			return downloadTestPkg(pkg)
		}
		return base
	}
	suite.Contains(suite.runCmd(InstallCmd{Driver: "test-driver-1", Level: suite.configLevel}.GetModelCustom(counted(hashedBaseModel(hash)))), "already installed")
	suite.Zero(downloads)

	zeros := "0000000000000000000000000000000000000000000000000000000000000000"
	suite.Contains(suite.runCmdErr(InstallCmd{Driver: "test-driver-1", Level: suite.configLevel}.GetModelCustom(counted(hashedBaseModel(zeros)))), "archive SHA-256 mismatch")
	suite.Equal(1, downloads)

	current := suite.getInstalledDriver("test-driver-1")
	suite.Equal(old.Driver.Shared.Get(config.PlatformTuple()), current.Driver.Shared.Get(config.PlatformTuple()))
}

// TestInstallSameVersionRepairsAMissingLibrary pins that an installed
// driver whose library is gone is installed again.
func (suite *SubcommandTestSuite) TestInstallSameVersionRepairsAMissingLibrary() {
	hash := testArchiveSHA256(suite, "test-driver-1.tar.gz")
	suite.runCmd(InstallCmd{Driver: "test-driver-1", Level: suite.configLevel}.GetModelCustom(hashedBaseModel(hash)))
	suite.Require().NoError(os.Remove(suite.getInstalledDriver("test-driver-1").Driver.Shared.Get(config.PlatformTuple())))

	out := suite.runCmd(InstallCmd{Driver: "test-driver-1", Level: suite.configLevel, Json: true}.GetModelCustom(hashedBaseModel(hash)))
	suite.Contains(out, `"status":"installed"`)
	suite.driverIsInstalled("test-driver-1", true)
}

func (suite *SubcommandTestSuite) TestSyncRegistryHashMismatch() {
	listPath := filepath.Join(suite.tempdir, "dbc.toml")
	suite.Require().NoError(os.WriteFile(listPath, []byte("[drivers]\n[drivers.test-driver-1]\n"), 0o644))

	zeros := "0000000000000000000000000000000000000000000000000000000000000000"
	m := SyncCmd{Path: listPath, Level: suite.configLevel}.GetModelCustom(hashedBaseModel(zeros))
	out := suite.runCmdErr(m)
	suite.Contains(out, "archive SHA-256 mismatch")
	suite.driverIsNotInstalled("test-driver-1")
}

func (suite *SubcommandTestSuite) TestSyncRegistryHashMatch() {
	listPath := filepath.Join(suite.tempdir, "dbc.toml")
	suite.Require().NoError(os.WriteFile(listPath, []byte("[drivers]\n[drivers.test-driver-1]\n"), 0o644))

	m := SyncCmd{Path: listPath, Level: suite.configLevel}.
		GetModelCustom(hashedBaseModel(testArchiveSHA256(suite, "test-driver-1.tar.gz")))
	suite.runCmd(m)
	suite.driverIsInstalled("test-driver-1", true)
}

// receiptEvidence is the part of the persisted install receipt these tests
// check. SignatureVerified is a pointer so a missing field is detectable.
type receiptEvidence struct {
	ArchiveSHA256     string `json:"archive_sha256"`
	SignatureVerified *bool  `json:"signature_verified"`
}

// receiptPath returns the receipt file next to the registered shared library
// of the installed driver.
func (suite *SubcommandTestSuite) receiptPath(driver string) string {
	shared := suite.getInstalledDriver(driver).Driver.Shared.Get(config.PlatformTuple())
	return filepath.Join(filepath.Dir(shared), "dbc-install-receipt.json")
}

func (suite *SubcommandTestSuite) readReceipt(driver string) receiptEvidence {
	data, err := os.ReadFile(suite.receiptPath(driver))
	suite.Require().NoError(err)
	var r receiptEvidence
	suite.Require().NoError(json.Unmarshal(data, &r))
	suite.Require().NotNil(r.SignatureVerified, "receipt must record signature_verified")
	return r
}

func (suite *SubcommandTestSuite) assertReceipt(driver, archive string, verified bool) {
	r := suite.readReceipt(driver)
	suite.Equal(testArchiveSHA256(suite, archive), r.ArchiveSHA256)
	suite.Equal(verified, *r.SignatureVerified)
}

func (suite *SubcommandTestSuite) TestInstallReceiptEvidence() {
	suite.runCmd(InstallCmd{Driver: "test-driver-1", Level: suite.configLevel}.
		GetModelCustom(hashedBaseModel(testArchiveSHA256(suite, "test-driver-1.tar.gz"))))
	suite.assertReceipt("test-driver-1", "test-driver-1.tar.gz", true)
}

func (suite *SubcommandTestSuite) TestInstallSkipSignatureCheckReceiptEvidence() {
	suite.runCmd(InstallCmd{Driver: "test-driver-1", Level: suite.configLevel, SkipPackageSignatureCheck: true}.
		GetModelCustom(hashedBaseModel(testArchiveSHA256(suite, "test-driver-1.tar.gz"))))
	suite.assertReceipt("test-driver-1", "test-driver-1.tar.gz", false)
}

func (suite *SubcommandTestSuite) syncReceiptEvidence(skipSignature, verified bool) {
	listPath := filepath.Join(suite.tempdir, "dbc.toml")
	suite.Require().NoError(os.WriteFile(listPath, []byte("[drivers]\n[drivers.test-driver-1]\n"), 0o644))
	suite.runCmd(SyncCmd{Path: listPath, Level: suite.configLevel, SkipPackageSignatureCheck: skipSignature}.
		GetModelCustom(hashedBaseModel(testArchiveSHA256(suite, "test-driver-1.tar.gz"))))
	suite.assertReceipt("test-driver-1", "test-driver-1.tar.gz", verified)
}

func (suite *SubcommandTestSuite) TestSyncReceiptEvidence() {
	suite.syncReceiptEvidence(false, true)
}

func (suite *SubcommandTestSuite) TestSyncSkipSignatureCheckReceiptEvidence() {
	suite.syncReceiptEvidence(true, false)
}

// upgradeRegistry serves v1.0.0 and v1.1.0 of test-driver-1, each with its
// own published archive hash.
func upgradeRegistry(hash10, hash11 string) func() ([]dbc.Driver, error) {
	return func() ([]dbc.Driver, error) {
		index := fmt.Sprintf(`drivers:
  - name: Test Driver 1
    description: This is a test driver
    license: MIT
    path: test-driver-1
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: %[1]s
            url: test-driver-1/1.0.0/test-driver-1.tar.gz
            hash: sha256:%[2]s
      - version: v1.1.0
        packages:
          - platform: %[1]s
            url: test-driver-1/1.1.0/test-driver-1.1.tar.gz
            hash: sha256:%[3]s
`, config.PlatformTuple(), hash10, hash11)
		var decoded struct {
			Drivers []dbc.Driver `yaml:"drivers"`
		}
		if err := yaml.Unmarshal([]byte(index), &decoded); err != nil {
			return nil, err
		}
		for i := range decoded.Drivers {
			decoded.Drivers[i].Registry = &testRegistry
		}
		return decoded.Drivers, nil
	}
}

// assertFailedUpgradeKeepsInstall installs v1.0.0, then attempts an update to
// v1.1.0 using the given model and expects it to fail without touching the
// existing receipt, registration or library bytes.
func (suite *SubcommandTestSuite) assertFailedUpgradeKeepsInstall(upgrade InstallCmd, base baseModel) string {
	suite.runCmd(InstallCmd{Driver: "test-driver-1=1.0.0", Level: suite.configLevel}.
		GetModelCustom(hashedBaseModel(testArchiveSHA256(suite, "test-driver-1.tar.gz"))))
	suite.driverIsInstalledWithVersion("test-driver-1", "1.0.0", true)

	shared := suite.getInstalledDriver("test-driver-1").Driver.Shared.Get(config.PlatformTuple())
	oldReceipt, err := os.ReadFile(suite.receiptPath("test-driver-1"))
	suite.Require().NoError(err)
	oldLib, err := os.ReadFile(shared)
	suite.Require().NoError(err)

	upgrade.Level = suite.configLevel
	out := suite.runCmdErr(upgrade.GetModelCustom(base))

	suite.driverIsInstalledWithVersion("test-driver-1", "1.0.0", true)
	suite.Equal(shared, suite.getInstalledDriver("test-driver-1").Driver.Shared.Get(config.PlatformTuple()))
	newReceipt, err := os.ReadFile(suite.receiptPath("test-driver-1"))
	suite.Require().NoError(err)
	suite.Equal(oldReceipt, newReceipt)
	newLib, err := os.ReadFile(shared)
	suite.Require().NoError(err)
	suite.Equal(oldLib, newLib)
	return out
}

func (suite *SubcommandTestSuite) TestFailedHashUpgradeKeepsExistingInstall() {
	out := suite.assertFailedUpgradeKeepsInstall(
		InstallCmd{Driver: "test-driver-1=1.1.0"},
		baseModel{
			getDriverRegistry: testIndexFetcher(upgradeRegistry(testArchiveSHA256(suite, "test-driver-1.tar.gz"), strings.Repeat("0", 64))),
			downloadPkg:       downloadTestPkg,
		})
	suite.Contains(out, "archive SHA-256 mismatch")
}

func (suite *SubcommandTestSuite) TestVersionMismatchUpgradeKeepsExistingInstall() {
	// The v1.1.0 entry points to an archive that declares 1.0.0.
	v1 := testArchiveSHA256(suite, "test-driver-1.tar.gz")
	out := suite.assertFailedUpgradeKeepsInstall(
		InstallCmd{Driver: "test-driver-1=1.1.0"},
		baseModel{
			getDriverRegistry: testIndexFetcher(upgradeRegistry(v1, v1)),
			downloadPkg: func(dbc.PkgInfo) (*os.File, error) {
				return openTestdataCopy("test-driver-1.tar.gz")
			},
		})
	suite.Contains(out, "driver test-driver-1: the package declares version 1.0.0, but version 1.1.0 was selected")
}

// archiveWithVersion writes a copy of test-driver-1.tar.gz whose MANIFEST
// declares version instead of 1.0.0. The signature covers only the library,
// so the copy still verifies.
func (suite *SubcommandTestSuite) archiveWithVersion(version string) string {
	src, err := os.Open(filepath.Join("testdata", "test-driver-1.tar.gz"))
	suite.Require().NoError(err)
	defer src.Close()
	gzr, err := gzip.NewReader(src)
	suite.Require().NoError(err)
	tr := tar.NewReader(gzr)

	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		suite.Require().NoError(err)
		data, err := io.ReadAll(tr)
		suite.Require().NoError(err)
		if hdr.Name == "MANIFEST" {
			replaced := bytes.Replace(data, []byte(`version = "1.0.0"`), []byte(fmt.Sprintf("version = %q", version)), 1)
			suite.Require().NotEqual(data, replaced)
			data = replaced
			hdr.Size = int64(len(data))
		}
		suite.Require().NoError(tw.WriteHeader(hdr))
		_, err = tw.Write(data)
		suite.Require().NoError(err)
	}
	suite.Require().NoError(tw.Close())
	suite.Require().NoError(gzw.Close())

	path := filepath.Join(suite.T().TempDir(), "test-driver-1.tar.gz")
	suite.Require().NoError(os.WriteFile(path, buf.Bytes(), 0o644))
	return path
}

// TestInstallReplacesOtherBuildMetadata checks that an installed driver whose
// version differs from the selected one only in build metadata is replaced
// rather than reported as already installed.
func (suite *SubcommandTestSuite) TestInstallReplacesOtherBuildMetadata() {
	install := func(version string) {
		archive := suite.archiveWithVersion(version)
		registry := func() ([]dbc.Driver, error) {
			index := fmt.Sprintf(`drivers:
  - name: Test Driver 1
    description: This is a test driver
    license: MIT
    path: test-driver-1
    pkginfo:
      - version: v%[1]s
        packages:
          - platform: %[2]s
            url: test-driver-1/%[1]s/test-driver-1.tar.gz
`, version, config.PlatformTuple())
			var decoded struct {
				Drivers []dbc.Driver `yaml:"drivers"`
			}
			if err := yaml.Unmarshal([]byte(index), &decoded); err != nil {
				return nil, err
			}
			for i := range decoded.Drivers {
				decoded.Drivers[i].Registry = &testRegistry
			}
			return decoded.Drivers, nil
		}
		suite.runCmd(InstallCmd{Driver: "test-driver-1", Level: suite.configLevel}.GetModelCustom(baseModel{
			getDriverRegistry: testIndexFetcher(registry),
			downloadPkg:       func(dbc.PkgInfo) (*os.File, error) { return os.Open(archive) },
		}))
		suite.driverIsInstalledWithVersion("test-driver-1", version, true)
	}
	install("1.0.0+old")
	install("1.0.0+new")
}

func (suite *SubcommandTestSuite) TestFailedSignatureUpgradeKeepsExistingInstall() {
	tampered := testArchiveSHA256(suite, "test-driver-1.1-tampered.tar.gz")
	out := suite.assertFailedUpgradeKeepsInstall(
		InstallCmd{Driver: "test-driver-1=1.1.0"},
		baseModel{
			getDriverRegistry: testIndexFetcher(upgradeRegistry(testArchiveSHA256(suite, "test-driver-1.tar.gz"), tampered)),
			downloadPkg: func(pkg dbc.PkgInfo) (*os.File, error) {
				if pkg.Version.Minor() == 1 {
					return openTestdataCopy("test-driver-1.1-tampered.tar.gz")
				}
				return downloadTestPkg(pkg)
			},
		})
	suite.Contains(out, "signature verification failed")
	suite.NotContains(out, "archive SHA-256 mismatch")
}
