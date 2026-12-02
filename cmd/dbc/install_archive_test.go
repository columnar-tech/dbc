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
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/config"
	"github.com/columnar-tech/dbc/internal/jsonschema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

// archiveFileServer serves testdata archives under any directory, by their
// file name, and counts the requests.
func archiveFileServer(suite *SubcommandTestSuite) (*httptest.Server, *atomic.Int32) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		name := path.Base(r.URL.Path)
		// <testdata archive>_<platform>_v1.0.0.tar.gz serves <testdata archive>.tar.gz.
		name, _, _ = strings.Cut(name, "_"+config.PlatformTuple()+"_")
		data, err := os.ReadFile(filepath.Join("testdata", name+".tar.gz"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	suite.T().Cleanup(srv.Close)
	return srv, &requests
}

func (suite *SubcommandTestSuite) TestInstallArchiveURL() {
	srv, _ := archiveFileServer(suite)
	tmp := suite.T().TempDir()
	for _, v := range []string{"TMPDIR", "TMP", "TEMP"} {
		suite.T().Setenv(v, tmp)
	}
	base := testBaseModel()
	base.downloadHTTP = downloadHTTPPkg
	// The file name says 9.9.9, but the version comes from the manifest.
	u := srv.URL + "/releases/test-driver-1_" + config.PlatformTuple() + "_v9.9.9.tar.gz"

	out := suite.runCmd(InstallCmd{Driver: u, Level: suite.configLevel, JsonStreamProgress: true}.GetModelCustom(base))

	var events []string
	var status jsonschema.InstallStatus
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		var env jsonschema.Envelope
		suite.Require().NoError(json.Unmarshal([]byte(line), &env), "stdout holds only JSON: %s", line)
		switch env.Kind {
		case "install.progress":
			var e jsonschema.InstallProgressEvent
			suite.Require().NoError(json.Unmarshal(env.Payload, &e))
			suite.Equal("test-driver-1", e.Driver, "progress names the driver ID, not the URL")
			events = append(events, e.Event)
		case "install.status":
			suite.Require().NoError(json.Unmarshal(env.Payload, &status))
		}
	}
	suite.Equal("installed", status.Status)
	suite.Equal("test-driver-1", status.Driver, "the ID comes from the file name")
	suite.Equal("1.0.0", status.Version, "the version comes from the manifest")
	suite.Require().NotNil(status.SignatureVerified)
	suite.True(*status.SignatureVerified, "the Columnar key verifies the package by default")
	suite.Equal([]string{"download.start", "download.complete", "extract.start"}, events[:3])
	suite.driverIsInstalled("test-driver-1", true)

	entries, err := os.ReadDir(tmp)
	suite.Require().NoError(err)
	suite.Empty(entries, "the download directory is removed")
}

func (suite *SubcommandTestSuite) TestInstallArchiveURLRejectsRegistryOptions() {
	srv, requests := archiveFileServer(suite)
	base := testBaseModel()
	base.downloadHTTP = downloadHTTPPkg
	u := srv.URL + "/test-driver-1_" + config.PlatformTuple() + "_v1.0.0.tar.gz"

	out := suite.runCmdErr(InstallCmd{Driver: u, Level: suite.configLevel, Registry: "private"}.GetModelCustom(base))
	suite.Contains(out, "--registry cannot be used to install an archive from a URL")
	out = suite.runCmdErr(InstallCmd{Driver: u, Level: suite.configLevel, Pre: true}.GetModelCustom(base))
	suite.Contains(out, "--pre cannot be used to install an archive from a URL")
	suite.Zero(requests.Load(), "nothing is downloaded")
	suite.driverIsNotInstalled("test-driver-1")
}

func (suite *SubcommandTestSuite) TestInstallArchiveURLRejectsBadURL() {
	base := testBaseModel()
	base.downloadHTTP = func(context.Context, dbc.PkgInfo) (*os.File, error) {
		suite.Fail("nothing is downloaded")
		return nil, errors.New("unexpected download")
	}
	out := suite.runCmdErr(InstallCmd{Driver: "https://user:secret@example.com/d_" + config.PlatformTuple() + "_v1.tar.gz", Level: suite.configLevel}.GetModelCustom(base))
	suite.Contains(out, "must not contain user information")
	suite.NotContains(out, "secret", "errors never show the argument")
	out = suite.runCmdErr(InstallCmd{Driver: "https://example.com/CON_" + config.PlatformTuple() + "_v1.tar.gz", Level: suite.configLevel}.GetModelCustom(base))
	suite.Contains(out, "invalid driver ID")
}

func TestParseArchiveURL(t *testing.T) {
	tuple := config.PlatformTuple()
	file := "mysql_" + tuple + "_v1.0.0.tar.gz"
	for _, tc := range []struct {
		name, arg string
		id, shown string
		err       string
	}{
		{name: "https", arg: "https://example.com/r/" + file, id: "mysql", shown: "https://example.com/r/" + file},
		{name: "http", arg: "http://example.com/" + file, id: "mysql", shown: "http://example.com/" + file},
		{name: "uppercase_scheme", arg: "HTTPS://example.com/" + file, id: "mysql", shown: "https://example.com/" + file},
		{name: "tgz", arg: "https://example.com/mysql_" + tuple + "_v1.0.0.tgz", id: "mysql"},
		{name: "escaped_name", arg: "https://example.com/my%2Dsql_" + tuple + "_v1.tar.gz", id: "my-sql"},
		{name: "other_scheme", arg: "ftp://example.com/" + file, err: `unsupported URL scheme "ftp"`},
		{name: "file_scheme", arg: "file:///tmp/" + file, err: `unsupported URL scheme "file"`},
		{name: "no_host", arg: "https:///" + file, err: "with a host"},
		{name: "userinfo", arg: "https://u:p@example.com/" + file, err: "user information"},
		{name: "query", arg: "https://example.com/" + file + "?x=1", err: "query"},
		{name: "empty_query", arg: "https://example.com/" + file + "?", err: "query"},
		{name: "fragment", arg: "https://example.com/" + file + "#x", err: "fragment"},
		{name: "empty_fragment", arg: "https://example.com/" + file + "#", err: "fragment"},
		{name: "not_archive", arg: "https://example.com/mysql.zip", err: "must end in a .tar.gz or .tgz file name"},
		{name: "directory", arg: "https://example.com/" + file + "/", err: "must end in a file name"},
		{name: "encoded_slash", arg: "https://example.com/a%2F" + file, err: "must end in a file name"},
		{name: "encoded_backslash", arg: "https://example.com/a%5C" + file, err: "must end in a file name"},
		{name: "control", arg: "https://example.com/a%0A" + file, err: "must end in a file name"},
		{name: "port_only", arg: "https://:443/" + file, err: "with a host"},
		{name: "reserved_id", arg: "https://example.com/CON_" + tuple + "_v1.tar.gz", err: "invalid driver ID"},
		{name: "trailing_dot_id", arg: "https://example.com/driver._" + tuple + "_v1.tar.gz", err: "invalid driver ID"},
		{name: "no_platform", arg: "https://example.com/mysql.tar.gz", err: "cannot tell the driver name"},
		{name: "other_platform", arg: "https://example.com/mysql_plan9_mips_v1.tar.gz", err: "cannot tell the driver name"},
		{name: "empty_id", arg: "https://example.com/_" + tuple + "_v1.tar.gz", err: "cannot tell the driver name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := parseArchiveURL(tc.arg)
			if tc.err != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.err)
				assert.NotContains(t, err.Error(), "example.com", "errors never quote the argument")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.id, a.id)
			if tc.shown != "" {
				assert.Equal(t, tc.shown, a.String())
			}
		})
	}
}

func TestLooksLikeURL(t *testing.T) {
	assert.True(t, looksLikeURL("https://example.com/a.tar.gz"))
	assert.True(t, looksLikeURL("ftp://example.com/a.tar.gz"))
	assert.False(t, looksLikeURL(`C:\drivers\a.tar.gz`))
	assert.False(t, looksLikeURL(`\\server\share\a.tar.gz`))
	assert.False(t, looksLikeURL("./a.tar.gz"))
	assert.False(t, looksLikeURL("mysql>=1"))
	assert.False(t, looksLikeURL("./cache/build://driver.tar.gz"), "a scheme must come first")
	assert.False(t, looksLikeURL("C://drivers/a.tar.gz"), "a one-letter scheme is a drive")
}

func (suite *SubcommandTestSuite) TestInstallArchiveURLWarnsAboutPlainHTTP() {
	file := "/d_" + config.PlatformTuple() + "_v1.tar.gz"
	stderr := captureStderr(suite, func() {
		InstallCmd{Driver: "http://example.com" + file}.GetModel()
	})
	suite.Equal("warning: http://example.com"+file+" uses plain HTTP, which does not encrypt the download; prefer an https URL\n", stderr)
	for _, cmd := range []InstallCmd{
		{Driver: "https://example.com" + file},
		// Nothing is downloaded when an option is not allowed.
		{Driver: "http://example.com" + file, Pre: true},
	} {
		stderr = captureStderr(suite, func() { cmd.GetModel() })
		suite.Empty(stderr)
	}
}

// TestInstallPreambleNotInJSON checks that nothing precedes the JSON output.
func TestInstallPreambleNotInJSON(t *testing.T) {
	for _, driver := range []string{"drv.tar.gz", "https://example.com/d_" + config.PlatformTuple() + "_v1.tar.gz"} {
		m := InstallCmd{Driver: driver}.GetModelCustom(testBaseModel()).(progressiveInstallModel)
		assert.NotEmpty(t, m.Preamble())
		m = InstallCmd{Driver: driver, Json: true}.GetModelCustom(testBaseModel()).(progressiveInstallModel)
		assert.Empty(t, m.Preamble())
		m = InstallCmd{Driver: driver, JsonStreamProgress: true}.GetModelCustom(testBaseModel()).(progressiveInstallModel)
		assert.Empty(t, m.Preamble())
	}
}
