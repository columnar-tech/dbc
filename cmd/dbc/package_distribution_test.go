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
	"os"
	"path/filepath"

	"github.com/ProtonMail/gopenpgp/v3/crypto"
	"github.com/columnar-tech/dbc/config"
)

// publishPackages builds packages of driver example for two platforms, one of
// them the host, and serves them and their checksums below /v<version>/, as a
// GitHub release does. It returns the paths of the archives by platform. The
// library is signed with key unless it is nil.
func (suite *SubcommandTestSuite) publishPackages(f *httpFiles, version string, key *crypto.Key) map[string]string {
	t := suite.T()
	dir := t.TempDir()
	published := map[string]string{}
	var sums []byte
	for _, platform := range []string{config.PlatformTuple(), suite.otherPlatform()} {
		content := "library " + platform
		args := []string{"--driver-version", version, "--platform", platform, "--checksum", "-o", dir}
		if key != nil {
			signer, err := crypto.PGP().Sign().SigningKey(key).Detached().New()
			suite.Require().NoError(err)
			signature, err := signer.Sign([]byte(content), crypto.Bytes)
			suite.Require().NoError(err)
			path := filepath.Join(t.TempDir(), "library.sig")
			suite.Require().NoError(os.WriteFile(path, signature, 0o644))
			args = append(args, "--signature-file", path)
		}
		status := suite.packageBuild(append(args, suite.writeTestLibrary(content))...)
		path := "/v" + version + "/" + filepath.Base(status.ArchivePath)
		archive, err := os.ReadFile(status.ArchivePath)
		suite.Require().NoError(err)
		checksum, err := os.ReadFile(status.ChecksumPath)
		suite.Require().NoError(err)
		f.files[path], f.files[path+".sha256"] = archive, checksum
		sums = append(sums, checksum...)
		published[platform] = path
	}
	f.files["/v"+version+"/SHA256SUMS"] = sums
	return published
}

func (suite *SubcommandTestSuite) otherPlatform() string {
	if config.PlatformTuple() == "windows_arm64" {
		return "linux_amd64"
	}
	return "windows_arm64"
}

// examplePackageList writes a dbc.toml that takes driver example from the
// packages of publishPackages. signingKey is the signing_key line of the source,
// if any.
func (suite *SubcommandTestSuite) examplePackageList(f *httpFiles, version, checksumFile, top, signingKey string) string {
	return suite.writeList("platforms = ['" + config.PlatformTuple() + "', '" + suite.otherPlatform() + "']\n" + top +
		"\n[drivers.example]\nversion = '" + version + "'\n[drivers.example.source]\ntype = 'http'\n" +
		"url = '" + f.URL + "/v{version}/example_{os}_{arch}_v{version}.tar.gz'\n" +
		"checksum_url = '" + f.URL + "/v{version}/" + checksumFile + "'\n" + signingKey)
}

// Packages made by dbc package build can be locked, synced and installed from
// plain files on an HTTP server.
func (suite *SubcommandTestSuite) TestPackageBuildDistribution() {
	const ownChecksum = "example_{os}_{arch}_v{version}.tar.gz.sha256"
	key := generateHTTPTestKey(suite.T(), "acme")
	armored, err := key.GetArmoredPublicKey()
	suite.Require().NoError(err)
	// The user config has the key under another name than the project.
	withUserSigningKeys(suite, map[string]string{"acme-user": armored})
	keys := "[signing_keys.acme]\ntype = 'openpgp'\npublic_key = '''\n" + armored + "\n'''\n"

	for _, tc := range []struct {
		name, version, checksumFile string
		key                         *crypto.Key
	}{
		{"unsigned, one checksum file", "1.2.0", "SHA256SUMS", nil},
		{"unsigned, a checksum file per archive", "1.2.0+build.1", ownChecksum, nil},
		{"signed, one checksum file", "1.2.0+build.1", "SHA256SUMS", key},
		{"signed, a checksum file per archive", "1.2.0", ownChecksum, key},
	} {
		suite.Run(tc.name, func() {
			f := newHTTPFiles(suite.T())
			published := suite.publishPackages(f, tc.version, tc.key)
			host := published[config.PlatformTuple()]
			top, signingKey := "", "signing_key = false\n"
			install := InstallCmd{Driver: f.URL + host, Level: suite.configLevel, NoSigningKey: true}
			signer := lockedSigner{Type: lockSignerNone}
			if tc.key != nil {
				top, signingKey = keys, "signing_key = 'acme'\n"
				install.NoSigningKey, install.SigningKey = false, signingKeyFlag{name: "acme-user", set: true}
				signer = lockedSigner{Type: lockSignerOpenPGP, Fingerprint: tc.key.GetFingerprint()}
			}
			listPath := suite.examplePackageList(f, tc.version, tc.checksumFile, top, signingKey)
			assertInstalled := func() {
				installed := suite.getInstalledDriver("example")
				suite.Require().NotNil(installed.Version)
				suite.Equal(tc.version, installed.Version.String())
				library, err := os.ReadFile(installed.Driver.Shared.Get(config.PlatformTuple()))
				suite.Require().NoError(err)
				suite.Equal("library "+config.PlatformTuple(), string(library))
				suite.Require().NoError(config.UninstallDriver(getConfig(suite.configLevel), installed))
			}

			suite.runCmd(LockCmd{Path: listPath}.GetModelCustom(httpBase()))
			locked := suite.lockedDriverEntry("example")
			suite.Equal(signer, locked.Signer)
			suite.Equal(tc.version, locked.Version)
			suite.Require().Len(locked.Artifacts, len(published))
			for _, a := range locked.Artifacts {
				path := published[a.Target.PlatformTuple()]
				suite.Equal(f.URL+path, a.Location.Value)
				suite.Equal(lockHashPrefix+sha256Hex(f.files[path]), a.Hash)
			}
			if tc.checksumFile == ownChecksum {
				suite.Equal(1, f.count(host+".sha256"))
				suite.Equal(len(published), f.total(), "only the checksum files are read")
			} else {
				suite.Equal(1, f.count("/v"+tc.version+"/SHA256SUMS"))
				suite.Equal(1, f.total(), "only the checksum file is read")
			}

			before := f.total()
			suite.runCmd(SyncCmd{Path: listPath, Level: suite.configLevel, Locked: true}.GetModelCustom(httpBase()))
			suite.Equal(1, f.count(host))
			suite.Equal(before+1, f.total(), "only the host archive is downloaded")
			assertInstalled()

			status := suite.installStatus(install, httpBase())
			suite.Equal("installed", status.Status)
			suite.Equal("example", status.Driver)
			suite.Require().NotNil(status.SignatureVerified)
			suite.Equal(tc.key != nil, *status.SignatureVerified)
			assertInstalled()
			suite.Require().NoError(os.Remove(suite.lockPath()))
		})
	}

	suite.Run("an archive that does not match its checksum is rejected", func() {
		f := newHTTPFiles(suite.T())
		published := suite.publishPackages(f, "1.2.0", nil)
		f.files[published[config.PlatformTuple()]] = f.files[published[suite.otherPlatform()]]
		listPath := suite.examplePackageList(f, "1.2.0", "SHA256SUMS", "", "signing_key = false\n")
		suite.runCmd(LockCmd{Path: listPath}.GetModelCustom(httpBase()))
		out := suite.runCmdErr(SyncCmd{Path: listPath, Level: suite.configLevel, Locked: true}.GetModelCustom(httpBase()))
		suite.Contains(out, "archive SHA-256 mismatch")
		suite.driverIsNotInstalled("example")
		suite.Require().NoError(os.Remove(suite.lockPath()))
	})

	suite.Run("a package signed with another key is rejected", func() {
		f := newHTTPFiles(suite.T())
		suite.publishPackages(f, "1.2.0", generateHTTPTestKey(suite.T(), "other"))
		listPath := suite.examplePackageList(f, "1.2.0", "SHA256SUMS", keys, "signing_key = 'acme'\n")
		suite.runCmd(LockCmd{Path: listPath}.GetModelCustom(httpBase()))
		out := suite.runCmdErr(SyncCmd{Path: listPath, Level: suite.configLevel, Locked: true}.GetModelCustom(httpBase()))
		suite.Contains(out, "signature verification failed")
		suite.driverIsNotInstalled("example")
		suite.Require().NoError(os.Remove(suite.lockPath()))
	})

	// The Columnar key is the default, so a project must say that the
	// packages are unsigned or name their key.
	suite.Run("the default signing key rejects the packages", func() {
		for _, key := range []*crypto.Key{nil, key} {
			f := newHTTPFiles(suite.T())
			host := suite.publishPackages(f, "1.2.0", key)[config.PlatformTuple()]
			out := suite.runCmdErr(InstallCmd{Driver: f.URL + host, Level: suite.configLevel}.GetModelCustom(httpBase()))
			suite.Contains(out, "signature")
			listPath := suite.examplePackageList(f, "1.2.0", "SHA256SUMS", "", "")
			out = suite.runCmdErr(SyncCmd{Path: listPath, Level: suite.configLevel}.GetModelCustom(httpBase()))
			suite.Contains(out, "signature")
			suite.driverIsNotInstalled("example")
			if err := os.Remove(suite.lockPath()); err != nil {
				suite.Require().ErrorIs(err, os.ErrNotExist)
			}
		}
	})
}
