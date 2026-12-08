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
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/config"
	"github.com/stretchr/testify/assert"
)

// installedRequest returns the installation request that the receipt of an
// installed driver records.
func (suite *SubcommandTestSuite) installedRequest(name string) config.InstalledInstallationRequest {
	installed, err := config.ReadInstallationRequest(context.Background(), config.Get()[suite.configLevel], name)
	suite.Require().NoError(err)
	return installed
}

func (suite *SubcommandTestSuite) columnarSigner() *config.InstallationSigner {
	key, err := dbc.ColumnarSigningKey()
	suite.Require().NoError(err)
	return &config.InstallationSigner{Type: config.InstallationSignerOpenPGP, Fingerprint: key.Fingerprint()}
}

func (suite *SubcommandTestSuite) TestInstallRecordsRegistryRequest() {
	suite.runCmd(InstallCmd{Driver: "test-driver-1 >=1.0.0, <2 ", Level: suite.configLevel, Pre: true}.GetModelCustom(testBaseModel()))

	installed := suite.installedRequest("test-driver-1")
	suite.Equal(config.InstallationRequestRecorded, installed.Status)
	suite.True(installed.SignatureVerified)
	suite.Equal(&config.InstallationRequest{
		ManagedBy:         config.ManagedByInstall,
		Source:            &config.InstallationSource{Type: config.InstallationSourceRegistry, URL: "https://registry.columnar.tech"},
		VersionConstraint: ">=1.0.0, <2",
		AllowPrerelease:   true,
		Signer:            suite.columnarSigner(),
	}, installed.Request)
}

// TestInstallSkippingTheCheckRecordsTheExpectedSigner pins that a skipped
// signature check still records the signer the registry's configuration
// expects, so a later update verifies against it.
func (suite *SubcommandTestSuite) TestInstallSkippingTheCheckRecordsTheExpectedSigner() {
	suite.runCmd(InstallCmd{Driver: "test-driver-1", Level: suite.configLevel, SkipPackageSignatureCheck: true}.GetModelCustom(testBaseModel()))

	installed := suite.installedRequest("test-driver-1")
	suite.Equal(config.InstallationRequestRecorded, installed.Status)
	suite.False(installed.SignatureVerified)
	suite.Equal(suite.columnarSigner(), installed.Request.Signer)
	suite.Empty(installed.Request.VersionConstraint)
	suite.False(installed.Request.AllowPrerelease)
}

func (suite *SubcommandTestSuite) TestInstallRecordsLocalArchiveRequest() {
	local := func(signer *config.InstallationSigner) *config.InstallationRequest {
		return &config.InstallationRequest{
			ManagedBy: config.ManagedByInstall,
			Source:    &config.InstallationSource{Type: config.InstallationSourceLocal},
			Signer:    signer,
		}
	}
	signed := filepath.Join("testdata", "test-driver-1.tar.gz")
	suite.runCmd(InstallCmd{Driver: signed, Level: suite.configLevel}.GetModelCustom(testBaseModel()))
	suite.Equal(local(suite.columnarSigner()), suite.installedRequest("test-driver-1").Request)

	unsigned := filepath.Join("testdata", "test-driver-no-sig.tar.gz")
	suite.runCmd(InstallCmd{Driver: unsigned, Level: suite.configLevel, NoSigningKey: true}.GetModelCustom(testBaseModel()))
	suite.Equal(local(&config.InstallationSigner{Type: config.InstallationSignerNone}), suite.installedRequest("test-driver-no-sig").Request)

	suite.runCmd(InstallCmd{Driver: signed, Level: suite.configLevel, SkipPackageSignatureCheck: true}.GetModelCustom(testBaseModel()))
	suite.Equal(local(nil), suite.installedRequest("test-driver-1").Request, "a skipped check records no signer")
}

func (suite *SubcommandTestSuite) TestSyncRecordsSyncManagement() {
	listPath := filepath.Join(suite.tempdir, "dbc.toml")
	suite.Require().NoError(os.WriteFile(listPath, []byte("[drivers]\n[drivers.test-driver-1]\n"), 0o644))
	suite.runCmd(SyncCmd{Path: listPath, Level: suite.configLevel}.GetModelCustom(testBaseModel()))

	installed := suite.installedRequest("test-driver-1")
	suite.Equal(config.InstallationRequestRecorded, installed.Status)
	suite.Equal(&config.InstallationRequest{ManagedBy: config.ManagedBySync}, installed.Request)

	// An install of the same version takes the driver over from sync.
	suite.runCmd(InstallCmd{Driver: "test-driver-1", Level: suite.configLevel}.GetModelCustom(testBaseModel()))
	suite.Equal(config.ManagedByInstall, suite.installedRequest("test-driver-1").Request.ManagedBy)
}

// TestInstallSameVersionWithAnotherRequest pins that an install of the
// installed version keeps the driver only when it asks for the same thing,
// and otherwise installs it again to record the new request.
func (suite *SubcommandTestSuite) TestInstallSameVersionWithAnotherRequest() {
	downloads := 0
	base := testBaseModel()
	base.downloadPkg = func(pkg dbc.PkgInfo) (*os.File, error) {
		downloads++
		return downloadTestPkg(pkg)
	}
	install := func(driver string) string {
		return suite.runCmd(InstallCmd{Driver: driver, Level: suite.configLevel}.GetModelCustom(base))
	}

	install("test-driver-1>=1.0.0,<1.1.0")
	suite.Equal(1, downloads)
	suite.Contains(install("test-driver-1 >= 1.0.0, < 1.1.0"), "already installed", "spacing in the constraint does not count")
	suite.Equal(1, downloads)

	suite.NotContains(install("test-driver-1=1.0.0"), "already installed")
	suite.Equal(2, downloads)
	suite.Equal("=1.0.0", suite.installedRequest("test-driver-1").Request.VersionConstraint)
}

func TestKeepsInstalledDriver(t *testing.T) {
	version := semver.MustParse("1.0.0")
	request := &config.InstallationRequest{ManagedBy: config.ManagedByInstall, Source: &config.InstallationSource{Type: config.InstallationSourceLocal}}
	recorded := config.InstalledInstallationRequest{Status: config.InstallationRequestRecorded, Version: version, Request: request, SignatureVerified: true}

	assert.True(t, keepsInstalledDriver(recorded, version, request, true))
	assert.True(t, keepsInstalledDriver(config.InstalledInstallationRequest{Status: config.InstallationRequestNoRegistration}, version, request, true))
	assert.True(t, keepsInstalledDriver(config.InstalledInstallationRequest{Status: config.InstallationRequestNotOwned}, version, request, true))

	for name, installed := range map[string]config.InstalledInstallationRequest{
		"unusable receipt": {Status: config.InstallationRequestUnusableReceipt},
		"no request":       {Status: config.InstallationRequestMissing, Version: version},
		"invalid request":  {Status: config.InstallationRequestInvalid, Version: version},
		"undetermined":     {},
		"other build":      {Status: config.InstallationRequestRecorded, Version: semver.MustParse("1.0.0+other"), Request: request, SignatureVerified: true},
		"unverified":       {Status: config.InstallationRequestRecorded, Version: version, Request: request},
		"other request": {Status: config.InstallationRequestRecorded, Version: version, SignatureVerified: true,
			Request: &config.InstallationRequest{ManagedBy: config.ManagedBySync}},
	} {
		assert.False(t, keepsInstalledDriver(installed, version, request, true), name)
	}
	assert.True(t, keepsInstalledDriver(config.InstalledInstallationRequest{Status: config.InstallationRequestRecorded, Version: version, Request: request}, version, request, false),
		"an install that does not verify keeps an unverified driver")
	assert.False(t, keepsInstalledDriver(recorded, version, nil, true), "an install without a request replaces the driver")
}
