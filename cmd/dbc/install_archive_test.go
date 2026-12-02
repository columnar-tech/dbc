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

	"github.com/columnar-tech/dbc"
)

// TestInstallRemovesDownloadDirectory checks that a registry install removes
// the temporary directory of its download, whether or not it installs.
func (suite *SubcommandTestSuite) TestInstallRemovesDownloadDirectory() {
	for _, tc := range []struct {
		driver string
		ok     bool
	}{
		{driver: "test-driver-1", ok: true},
		// Without a signature, the Columnar key rejects the package.
		{driver: "test-driver-no-sig", ok: false},
	} {
		suite.Run(tc.driver, func() {
			var dir string
			base := testBaseModel()
			base.downloadPkg = func(pkg dbc.PkgInfo) (*os.File, error) {
				f, err := downloadTestPkg(pkg)
				if err == nil {
					dir = filepath.Dir(f.Name())
				}
				return f, err
			}
			m := InstallCmd{Driver: tc.driver, Level: suite.configLevel}.GetModelCustom(base)
			if tc.ok {
				suite.runCmd(m)
			} else {
				suite.runCmdErr(m)
			}
			suite.Require().NotEmpty(dir, "the package was downloaded")
			suite.NoDirExists(dir)
		})
	}
}

// TestInstallLocalArchiveKeepsOriginal checks that installing a local
// archive, successfully or not, leaves the archive and its directory alone.
func (suite *SubcommandTestSuite) TestInstallLocalArchiveKeepsOriginal() {
	for _, tc := range []struct {
		archive string
		ok      bool
	}{
		{archive: "test-driver-1.tar.gz", ok: true},
		{archive: "test-driver-no-sig.tar.gz", ok: false},
	} {
		suite.Run(tc.archive, func() {
			src, err := openTestdataCopy(tc.archive)
			suite.Require().NoError(err)
			suite.Require().NoError(src.Close())
			dir := filepath.Dir(src.Name())
			suite.T().Cleanup(func() { os.RemoveAll(dir) })
			sibling := filepath.Join(dir, "other-file")
			suite.Require().NoError(os.WriteFile(sibling, []byte("keep"), 0o600))

			m := InstallCmd{Driver: src.Name(), Level: suite.configLevel}.GetModelCustom(testBaseModel())
			if tc.ok {
				suite.runCmd(m)
			} else {
				suite.runCmdErr(m)
			}
			suite.FileExists(src.Name())
			suite.FileExists(sibling)
		})
	}
}
