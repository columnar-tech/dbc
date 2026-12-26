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
	"path/filepath"
	"slices"
	"testing"

	"github.com/ProtonMail/gopenpgp/v3/crypto"
	"github.com/columnar-tech/dbc/config"
	"github.com/columnar-tech/dbc/internal/driverpackage"
	"github.com/columnar-tech/dbc/internal/jsonschema"
	"github.com/stretchr/testify/require"
)

// parsePackageBuild parses the command line of dbc package build after
// adding the required options. The version is 1.2.0 unless args give one.
func parsePackageBuild(t *testing.T, args ...string) (PackageBuildCmd, error) {
	t.Helper()
	var parsed cmds
	p, err := newParser(&parsed)
	require.NoError(t, err)
	command := []string{"package", "build", "--id", "example"}
	if !slices.Contains(args, "--driver-version") {
		command = append(command, "--driver-version", "1.2.0")
	}
	if err := p.Parse(append(command, args...)); err != nil {
		return PackageBuildCmd{}, err
	}
	return *parsed.Package.Build, nil
}

func (suite *SubcommandTestSuite) packageBuild(args ...string) jsonschema.PackageBuildStatus {
	suite.T().Helper()
	cmd, err := parsePackageBuild(suite.T(), append(args, "--json")...)
	suite.Require().NoError(err)
	out := suite.runCmd(cmd.GetModel())
	var env jsonschema.Envelope
	suite.Require().NoError(json.Unmarshal([]byte(out), &env), out)
	suite.Require().Equal("package.build.status", env.Kind, out)
	var status jsonschema.PackageBuildStatus
	suite.Require().NoError(json.Unmarshal(env.Payload, &status))
	return status
}

func (suite *SubcommandTestSuite) writeTestLibrary(content string) string {
	path := filepath.Join(suite.T().TempDir(), "libadbc_driver_example.so")
	suite.Require().NoError(os.WriteFile(path, []byte(content), 0o644))
	return path
}

func (suite *SubcommandTestSuite) TestPackageBuildAndInstall() {
	suite.T().Chdir(suite.T().TempDir())
	status := suite.packageBuild("--checksum", suite.writeTestLibrary("library"))

	name := "example_" + config.PlatformTuple() + "_v1.2.0.tar.gz"
	suite.Equal("built", status.Status)
	suite.Equal("example", status.Driver)
	suite.Equal("1.2.0", status.Version)
	suite.Equal(config.PlatformTuple(), status.Platform)
	suite.True(filepath.IsAbs(status.ArchivePath), status.ArchivePath)
	suite.FileExists(name)
	suite.Equal(name, filepath.Base(status.ArchivePath))
	suite.Equal(status.ArchivePath+".sha256", status.ChecksumPath)
	suite.Empty(status.SignatureFile)

	suite.runCmd(InstallCmd{Driver: status.ArchivePath, Level: suite.configLevel, NoSigningKey: true}.GetModel())
	installed := config.Get()[suite.configLevel].Drivers["example"]
	suite.Require().NotNil(installed.Version)
	suite.Equal("1.2.0", installed.Version.String())
	library, err := os.ReadFile(installed.Driver.Shared.Get(config.PlatformTuple()))
	suite.Require().NoError(err)
	suite.Equal("library", string(library))
}

func (suite *SubcommandTestSuite) TestPackageBuildWithSignature() {
	t := suite.T()
	installRegistryTestSetup(t)
	t.Chdir(t.TempDir())
	key, err := crypto.PGP().KeyGeneration().AddUserId("acme", "acme@example.invalid").New().GenerateKey()
	suite.Require().NoError(err)
	signer, err := crypto.PGP().Sign().SigningKey(key).Detached().New()
	suite.Require().NoError(err)
	signature, err := signer.Sign([]byte("library"), crypto.Bytes)
	suite.Require().NoError(err)
	sigPath := filepath.Join(t.TempDir(), "library.sig")
	suite.Require().NoError(os.WriteFile(sigPath, signature, 0o644))
	public, err := key.ToPublic()
	suite.Require().NoError(err)
	armored, err := public.Armor()
	suite.Require().NoError(err)
	suite.Require().Empty(loadStartupRegistryConfig(writeUserConfig(t, fmt.Sprintf(`
[signing_keys.acme]
type = "openpgp"
public_key = '''
%s'''

[signing_keys.other]
type = "openpgp"
public_key = '''
%s'''
`, armored, armoredTestKey(t, "other")))))

	install := func(archive, key string) InstallCmd {
		return InstallCmd{Driver: archive, Level: suite.configLevel, SigningKey: signingKeyFlag{name: key, set: true}}
	}
	signed := suite.packageBuild("--signature-file", sigPath, suite.writeTestLibrary("library"))
	suite.Equal("libadbc_driver_example.so.sig", signed.SignatureFile)
	suite.Contains(suite.runCmdErr(install(signed.ArchivePath, "other").GetModel()), "signature verification failed")
	suite.runCmd(install(signed.ArchivePath, "acme").GetModel())

	// dbc package build does not verify the signature; dbc install does.
	mismatched := suite.packageBuild("--signature-file", sigPath, suite.writeTestLibrary("another library"))
	suite.Contains(suite.runCmdErr(install(mismatched.ArchivePath, "acme").GetModel()), "signature verification failed")

	unsigned := suite.packageBuild(suite.writeTestLibrary("library"))
	suite.Contains(suite.runCmdErr(install(unsigned.ArchivePath, "acme").GetModel()), "is missing")
}

func (suite *SubcommandTestSuite) TestPackageBuildOutput() {
	t := suite.T()
	t.Chdir(t.TempDir())
	library := suite.writeTestLibrary("library")
	cmd, err := parsePackageBuild(t, "--platform", "windows_arm64", "-o", "dist", "--checksum", library)
	suite.Require().NoError(err)
	path := filepath.Join("dist", "example_windows_arm64_v1.2.0.tar.gz")
	suite.Equal("Built "+path+"\nWrote "+path+".sha256", suite.runCmd(cmd.GetModel()))

	cmd, err = parsePackageBuild(t, "--platform", "plan9_amd64", library)
	suite.Require().NoError(err)
	suite.Contains(suite.runCmdErr(cmd.GetModel()), `cannot build a package for platform "plan9_amd64"`)
	cmd.Json = true
	var env jsonschema.Envelope
	suite.Require().NoError(json.Unmarshal([]byte(suite.runCmdErr(cmd.GetModel())), &env))
	suite.Equal("error", env.Kind)
	var resp jsonschema.ErrorResponse
	suite.Require().NoError(json.Unmarshal(env.Payload, &resp))
	suite.Equal("package_build_failed", resp.Code)
}

// An unset variable in a CI script must not build, say, an unsigned package.
func TestPackageBuildRejectsEmptyOptions(t *testing.T) {
	for _, flag := range []string{
		"--platform", "--manifest-template", "--entrypoint", "--license-file",
		"--notice-file", "--signature-file", "--output-dir",
	} {
		cmd, err := parsePackageBuild(t, flag, "", "lib.so")
		require.NoError(t, err)
		_, err = cmd.options()
		require.EqualError(t, err, flag+" must not be empty")
	}
}

// dbc install tells the driver ID from the file name, so every ID and version
// that a package can be built with must be recognized in it.
func TestPackageBuildNamesRoundTrip(t *testing.T) {
	library := filepath.Join(t.TempDir(), "lib.so")
	require.NoError(t, os.WriteFile(library, []byte("library"), 0o644))
	dir := t.TempDir()
	for _, id := range []string{"example", "my-driver_2", "x_linux_amd64", "x_linux_amd64_v1.0.0", "a.b-1.0.0", "x_"} {
		for _, version := range []string{"1.2.0", "1.2.0-dev.3.gabc-dirty", "1.2.0-1.2.3", "1.2.0+linux-1.0.0", "1.2.0-rc.1+b-2.0.0", "1.2.0+ci.tgz"} {
			for _, platform := range []string{"linux_amd64", "linux_arm64", "macos_amd64", "macos_arm64", "windows_amd64", "windows_arm64"} {
				res, err := driverpackage.Build(driverpackage.Options{ID: id, Version: version, Platform: platform, LibraryPath: library, OutputDir: dir})
				require.NoError(t, err)
				got, ok := archiveDriverIDFor(filepath.Base(res.ArchivePath), platform, false)
				require.True(t, ok, res.ArchivePath)
				require.Equal(t, id, got, res.ArchivePath)
			}
		}
	}
}
