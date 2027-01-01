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

			m := InstallCmd{Driver: src.Name(), Level: suite.configLevel}.GetModelCustom(directArchiveBaseModel(suite))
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

// directArchiveBaseModel fails the test if installing a URL or local archive
// fetches a registry index or downloads a registry package.
func directArchiveBaseModel(suite *SubcommandTestSuite) baseModel {
	base := testBaseModel()
	base.getDriverRegistry = func() (dbc.Index, error) {
		suite.Fail("a direct archive install fetched the registry indexes")
		return nil, errors.New("unexpected registry index fetch")
	}
	base.getRegistryIndex = func(dbc.Registry) (dbc.Index, error) {
		suite.Fail("a direct archive install fetched a registry index")
		return nil, errors.New("unexpected registry index fetch")
	}
	base.downloadPkg = func(dbc.PkgInfo) (*os.File, error) {
		suite.Fail("a direct archive install downloaded a registry package")
		return nil, errors.New("unexpected registry download")
	}
	return base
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
	base := directArchiveBaseModel(suite)
	base.downloadHTTP = downloadHTTPPkg
	// The file name says 9.9.9, but the version comes from the manifest.
	u := srv.URL + "/releases/test-driver-1_" + config.PlatformTuple() + "_v9.9.9.tar.gz"

	out := suite.runCmd(InstallCmd{Driver: u, Level: suite.configLevel, JsonStreamProgress: true}.GetModelCustom(base))

	var events []string
	var status jsonschema.InstallStatus
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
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
	suite.Require().GreaterOrEqual(len(events), 3, "events: %v", events)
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
	out := suite.runCmdErr(InstallCmd{Driver: "https://user:secret@example.com/d_" + config.PlatformTuple() + "_v1.0.0.tar.gz", Level: suite.configLevel}.GetModelCustom(base))
	suite.Contains(out, "must not contain user information")
	suite.NotContains(out, "secret", "errors never show the argument")
	out = suite.runCmdErr(InstallCmd{Driver: "https://example.com/CON_" + config.PlatformTuple() + "_v1.0.0.tar.gz", Level: suite.configLevel}.GetModelCustom(base))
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
		{name: "escaped_name", arg: "https://example.com/my%2Dsql_" + tuple + "_v1.0.0.tar.gz", id: "my-sql"},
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
		{name: "reserved_id", arg: "https://example.com/CON_" + tuple + "_v1.0.0.tar.gz", err: "invalid driver ID"},
		{name: "trailing_dot_id", arg: "https://example.com/driver._" + tuple + "_v1.0.0.tar.gz", err: "invalid driver ID"},
		{name: "no_platform", arg: "https://example.com/mysql.tar.gz", err: "cannot tell the driver name"},
		{name: "other_platform", arg: "https://example.com/mysql_plan9_mips_v1.0.0.tar.gz", err: "cannot tell the driver name"},
		{name: "empty_id", arg: "https://example.com/_" + tuple + "_v1.0.0.tar.gz", err: "cannot tell the driver name"},
		{name: "alias", arg: "https://example.com/mysql_" + hostTupleAlias(t) + "_v1.0.0.tar.gz", id: "mysql"},
		{name: "registry_name", arg: "https://example.com/mysql/1.0.0/mysql_" + tuple + "-1.0.0.tar.gz", id: "mysql"},
		{name: "build_metadata", arg: "https://example.com/mysql_" + tuple + "-1.0.0+build.1.tar.gz", id: "mysql"},
		{name: "escaped_build_metadata", arg: "https://example.com/mysql_" + tuple + "-1.0.0%2Bbuild.1.tar.gz", id: "mysql"},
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
	file := "/d_" + config.PlatformTuple() + "_v1.0.0.tar.gz"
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
	for _, driver := range []string{"drv.tar.gz", "https://example.com/d_" + config.PlatformTuple() + "_v1.0.0.tar.gz"} {
		m := InstallCmd{Driver: driver}.GetModelCustom(testBaseModel()).(progressiveInstallModel)
		assert.NotEmpty(t, m.Preamble())
		m = InstallCmd{Driver: driver, Json: true}.GetModelCustom(testBaseModel()).(progressiveInstallModel)
		assert.Empty(t, m.Preamble())
		m = InstallCmd{Driver: driver, JsonStreamProgress: true}.GetModelCustom(testBaseModel()).(progressiveInstallModel)
		assert.Empty(t, m.Preamble())
	}
}

// withUserSigningKeys makes the user config define the given armored keys.
func withUserSigningKeys(suite *SubcommandTestSuite, keys map[string]string) {
	saved, savedErr := globalRegistryConfig, startupRegistryConfigErr
	suite.T().Cleanup(func() { globalRegistryConfig, startupRegistryConfigErr = saved, savedErr })
	cfg := &dbc.GlobalConfig{SigningKeys: map[string]dbc.SigningKeyDefinition{}, Path: filepath.Join(suite.T().TempDir(), "config.toml")}
	for name, armored := range keys {
		cfg.SigningKeys[name] = dbc.SigningKeyDefinition{Type: dbc.SigningKeyTypeOpenPGP, PublicKey: &armored}
	}
	globalRegistryConfig, startupRegistryConfigErr = cfg, nil
}

// installStatus runs an install with JSON output and returns its status.
func (suite *SubcommandTestSuite) installStatus(cmd InstallCmd, base baseModel) jsonschema.InstallStatus {
	cmd.Json = true
	out := suite.runCmd(cmd.GetModelCustom(base))
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var env jsonschema.Envelope
	suite.Require().NoError(json.Unmarshal([]byte(lines[len(lines)-1]), &env))
	var status jsonschema.InstallStatus
	suite.Require().NoError(json.Unmarshal(env.Payload, &status))
	return status
}

func (suite *SubcommandTestSuite) TestInstallArchiveWithNamedSigningKey() {
	archive, _, armored := suite.signedArchive()
	_, _, other := suite.signedArchive()
	// "false" is an ordinary key name.
	withUserSigningKeys(suite, map[string]string{"acme": armored, "false": armored, "other": other})

	for _, name := range []string{"acme", "false"} {
		status := suite.installStatus(InstallCmd{Driver: archive, Level: suite.configLevel, SigningKey: signingKeyFlag{name: name, set: true}}, testBaseModel())
		suite.Equal("installed", status.Status, name)
		suite.Require().NotNil(status.SignatureVerified)
		suite.True(*status.SignatureVerified, name)
	}

	out := suite.runCmdErr(InstallCmd{Driver: archive, Level: suite.configLevel, SigningKey: signingKeyFlag{name: "other", set: true}}.GetModelCustom(testBaseModel()))
	suite.Contains(out, "signature verification failed", "another key rejects the package")
	out = suite.runCmdErr(InstallCmd{Driver: archive, Level: suite.configLevel}.GetModelCustom(testBaseModel()))
	suite.Contains(out, "signature verification failed", "the Columnar key is the default")
}

func (suite *SubcommandTestSuite) TestInstallArchiveURLWithNamedSigningKey() {
	archive, _, armored := suite.signedArchive()
	data, err := os.ReadFile(archive)
	suite.Require().NoError(err)
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = w.Write(data)
	}))
	suite.T().Cleanup(srv.Close)
	base := testBaseModel()
	base.downloadHTTP = downloadHTTPPkg
	u := srv.URL + "/acme_" + config.PlatformTuple() + "_v1.1.0.tar.gz"
	withUserSigningKeys(suite, map[string]string{"acme": armored})

	// A key that the user config does not define fails before the download.
	out := suite.runCmdErr(InstallCmd{Driver: u, Level: suite.configLevel, SigningKey: signingKeyFlag{name: "missing", set: true}}.GetModelCustom(base))
	suite.Contains(out, `signing key "missing" is not defined in [signing_keys] of the user config`)
	suite.Zero(requests.Load())

	status := suite.installStatus(InstallCmd{Driver: u, Level: suite.configLevel, SigningKey: signingKeyFlag{name: "acme", set: true}}, base)
	suite.Equal("installed", status.Status)
	suite.Equal("acme", status.Driver)
	suite.True(*status.SignatureVerified)
}

func (suite *SubcommandTestSuite) TestInstallArchiveWithNoSigningKey() {
	archive := filepath.Join("testdata", "test-driver-no-sig.tar.gz")
	status := suite.installStatus(InstallCmd{Driver: archive, Level: suite.configLevel, NoSigningKey: true}, testBaseModel())
	suite.Equal("installed", status.Status)
	suite.Require().NotNil(status.SignatureVerified)
	suite.False(*status.SignatureVerified)
}

func (suite *SubcommandTestSuite) TestInstallSigningFlagsRejectedBeforeFetching() {
	base := testBaseModel()
	base.downloadPkg = func(dbc.PkgInfo) (*os.File, error) {
		suite.Fail("nothing is downloaded")
		return nil, errors.New("unexpected download")
	}
	for _, tc := range []struct {
		cmd InstallCmd
		msg string
	}{
		{InstallCmd{Driver: "test-driver-1", NoSigningKey: true}, "apply only to an archive file or URL"},
		{InstallCmd{Driver: "test-driver-1", SigningKey: signingKeyFlag{name: "acme", set: true}}, "apply only to an archive file or URL"},
		{InstallCmd{Driver: "drv.tar.gz", NoSigningKey: true, SkipPackageSignatureCheck: true}, "only one of"},
		{InstallCmd{Driver: "drv.tar.gz", NoSigningKey: true, NoVerify: true}, "only one of"},
		{InstallCmd{Driver: "drv.tar.gz", NoSigningKey: true, SigningKey: signingKeyFlag{name: "acme", set: true}}, "only one of"},
		{InstallCmd{Driver: "drv.tar.gz", SigningKey: signingKeyFlag{name: "a", set: true, repeated: true}}, "only once"},
		{InstallCmd{Driver: "drv.tar.gz", SigningKey: signingKeyFlag{set: true}}, "needs the name"},
	} {
		tc.cmd.Level = suite.configLevel
		out := suite.runCmdErr(tc.cmd.GetModelCustom(base))
		suite.Contains(out, tc.msg)
	}
}

func TestSigningKeyFlagParsing(t *testing.T) {
	parse := func(argv ...string) *InstallCmd {
		args := &cmds{}
		p, err := newParser(args)
		require.NoError(t, err)
		require.NoError(t, p.Parse(argv))
		return args.Install
	}
	c := parse("install", "--signing-key", "acme", "drv.tar.gz")
	assert.Equal(t, signingKeyFlag{name: "acme", set: true}, c.SigningKey)
	c = parse("install", "--signing-key=false", "drv.tar.gz")
	assert.Equal(t, signingKeyFlag{name: "false", set: true}, c.SigningKey, "false is a key name")
	c = parse("install", "--signing-key", "a", "--signing-key", "b", "drv.tar.gz")
	assert.True(t, c.SigningKey.repeated)
	c = parse("install", "--no-signing-key", "drv.tar.gz")
	assert.True(t, c.NoSigningKey)
	assert.False(t, c.SigningKey.set)
}

func (suite *SubcommandTestSuite) TestInstallArchiveURLUnreadableKeyFileBeforeFetching() {
	srv, requests := archiveFileServer(suite)
	base := testBaseModel()
	base.downloadHTTP = downloadHTTPPkg
	saved, savedErr := globalRegistryConfig, startupRegistryConfigErr
	suite.T().Cleanup(func() { globalRegistryConfig, startupRegistryConfigErr = saved, savedErr })
	missing := "missing.asc"
	globalRegistryConfig = &dbc.GlobalConfig{
		SigningKeys: map[string]dbc.SigningKeyDefinition{"acme": {Type: dbc.SigningKeyTypeOpenPGP, PublicKeyFile: &missing}},
		Path:        filepath.Join(suite.T().TempDir(), "config.toml"),
	}
	startupRegistryConfigErr = nil

	u := srv.URL + "/test-driver-1_" + config.PlatformTuple() + "_v1.0.0.tar.gz"
	out := suite.runCmdErr(InstallCmd{Driver: u, Level: suite.configLevel, SigningKey: signingKeyFlag{name: "acme", set: true}}.GetModelCustom(base))
	suite.Contains(out, `could not load signing key "acme"`)
	suite.Zero(requests.Load())
}

func TestClassifyInstallInput(t *testing.T) {
	file := "https://example.com/d_" + config.PlatformTuple() + "_v1.0.0.tar.gz"
	for _, tc := range []struct {
		cmd    InstallCmd
		source installSource
		err    string
	}{
		{cmd: InstallCmd{Driver: "mysql"}, source: sourceRegistry},
		{cmd: InstallCmd{Driver: "mysql", Registry: "private", Pre: true}, source: sourceRegistry},
		{cmd: InstallCmd{Driver: "drv.tar.gz"}, source: sourceLocal},
		// --pre has always been ignored for a local archive.
		{cmd: InstallCmd{Driver: "drv.tar.gz", Pre: true}, source: sourceLocal},
		{cmd: InstallCmd{Driver: "drv.tar.gz", Registry: "private"}, err: "--registry cannot be used to install a local archive"},
		{cmd: InstallCmd{Driver: file}, source: sourceURL},
		{cmd: InstallCmd{Driver: file, Registry: "private"}, err: "--registry cannot be used to install an archive from a URL"},
		{cmd: InstallCmd{Driver: file, Pre: true}, err: "--pre cannot be used to install an archive from a URL"},
	} {
		in, err := classifyInstallInput(tc.cmd)
		if tc.err != "" {
			assert.ErrorContains(t, err, tc.err, tc.cmd)
			continue
		}
		require.NoError(t, err, tc.cmd)
		assert.Equal(t, tc.source, in.source, tc.cmd)
	}
}

func TestSelectSignatureCheck(t *testing.T) {
	registry := installInput{source: sourceRegistry}
	local := installInput{source: sourceLocal, localPath: "drv.tar.gz"}
	key := signingKeyFlag{name: "acme", set: true}
	for _, tc := range []struct {
		name  string
		key   signingKeyFlag
		noKey bool
		skip  bool
		in    installInput
		want  signatureCheck
		err   string
	}{
		{name: "registry", in: registry, want: signatureCheck{kind: checkWithRegistryKey}},
		{name: "registry_skip", skip: true, in: registry, want: signatureCheck{kind: checkSkipped}},
		{name: "local_default", in: local, want: signatureCheck{kind: checkWithDirectKey}},
		{name: "local_named", key: key, in: local, want: signatureCheck{kind: checkWithDirectKey, keyName: "acme"}},
		{name: "local_unsigned", noKey: true, in: local, want: signatureCheck{kind: checkUnsigned}},
		{name: "local_skip", skip: true, in: local, want: signatureCheck{kind: checkSkipped}},
		{name: "key_and_no_key", key: key, noKey: true, in: local, err: "only one of"},
		{name: "key_and_skip", key: key, skip: true, in: local, err: "only one of"},
		{name: "no_key_and_skip", noKey: true, skip: true, in: local, err: "only one of"},
		{name: "registry_key", key: key, in: registry, err: "apply only to an archive file or URL"},
		{name: "registry_no_key", noKey: true, in: registry, err: "apply only to an archive file or URL"},
		{name: "repeated", key: signingKeyFlag{name: "b", set: true, repeated: true}, in: local, err: "only once"},
		{name: "empty", key: signingKeyFlag{set: true}, in: local, err: "needs the name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := selectSignatureCheck(tc.key, tc.noKey, tc.skip, tc.in)
			if tc.err != "" {
				assert.ErrorContains(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// TestSigningFlagsFollowGoArg records what go-arg makes of the signing
// options, so that a change in go-arg shows up here rather than silently
// changing which key, if any, checks a package.
//
// FIXME: go-arg v1.6.1 cannot tell --flag= from --flag, so an empty
// --no-signing-key= is true and skips signature verification, as
// --skip-package-signature-check= and --no-verify= do, and an empty
// --signing-key= takes the next argument as the key name. These should be
// errors. dbc does not re-parse the command line to reject them; once go-arg
// keeps an explicit empty value (https://github.com/alexflint/go-arg/issues/280),
// change the empty-value cases here and in TestSigningFlagsFromCommandLine to
// expect errors.
func TestSigningFlagsFollowGoArg(t *testing.T) {
	parse := func(argv ...string) *InstallCmd {
		args := &cmds{}
		p, err := newParser(args)
		require.NoError(t, err)
		require.NoError(t, p.Parse(argv))
		return args.Install
	}
	assert.True(t, parse("install", "--no-signing-key=", "drv.tar.gz").NoSigningKey)
	assert.False(t, parse("install", "--no-signing-key=false", "drv.tar.gz").NoSigningKey)
	assert.False(t, parse("install", "--no-signing-key", "--no-signing-key=false", "drv.tar.gz").NoSigningKey, "the last one wins")
	c := parse("install", "--signing-key=", "acme", "drv.tar.gz")
	assert.Equal(t, signingKeyFlag{name: "acme", set: true}, c.SigningKey)
}

// TestSigningFlagsFromCommandLine follows the signing options from the
// command line to the signature check of the model, to show where go-arg's
// meaning of them leads.
//
// FIXME: the empty --no-signing-key= and --signing-key= cases record go-arg
// behavior that should be an error; see TestSigningFlagsFollowGoArg.
func TestSigningFlagsFromCommandLine(t *testing.T) {
	for _, tc := range []struct {
		argv []string
		want signatureCheck
	}{
		{[]string{"install", "--no-signing-key=", "drv.tar.gz"}, signatureCheck{kind: checkUnsigned}},
		{[]string{"install", "--no-signing-key", "--no-signing-key=false", "drv.tar.gz"}, signatureCheck{kind: checkWithDirectKey}},
		{[]string{"install", "--signing-key=", "acme", "drv.tar.gz"}, signatureCheck{kind: checkWithDirectKey, keyName: "acme"}},
	} {
		res := runStartup("", tc.argv)
		require.Equal(t, startupModel, res.kind, tc.argv)
		assert.Equal(t, tc.want, res.model.(progressiveInstallModel).check, tc.argv)
	}
}

func TestResolveDirectSignerWithBuiltInKeyAndInvalidUserConfig(t *testing.T) {
	saved, savedErr := globalRegistryConfig, startupRegistryConfigErr
	t.Cleanup(func() { globalRegistryConfig, startupRegistryConfigErr = saved, savedErr })
	globalRegistryConfig = nil
	startupRegistryConfigErr = errors.New("invalid user config")

	model := progressiveInstallModel{signing: &dbc.SigningOperation{}, input: installInput{source: sourceLocal}}
	model.check = signatureCheck{kind: checkWithDirectKey}
	implicit, err := model.resolveDirectSigner()
	require.NoError(t, err)
	model.check = signatureCheck{kind: checkWithDirectKey, keyName: "columnar"}
	explicit, err := model.resolveDirectSigner()
	require.NoError(t, err)
	assert.Same(t, implicit.signer.key, explicit.signer.key)
	assert.Equal(t, implicit.request, explicit.request)
	model.check.keyName = "custom"
	_, err = model.resolveDirectSigner()
	assert.ErrorIs(t, err, startupRegistryConfigErr)
}

func (suite *SubcommandTestSuite) TestInstallWithoutResolvedKeyFails() {
	// Every check but unsigned and skipped resolves a key before the fetch.
	// Should one not have, the install fails rather than use another key.
	f, err := openTestdataCopy("test-driver-1.tar.gz")
	suite.Require().NoError(err)
	archive := downloadedArchive(f)
	suite.T().Cleanup(archive.release)
	released, ok := false, false
	release := archive.release
	archive.release = func() { released = true; release() }
	m := InstallCmd{Driver: "drv.tar.gz", Level: suite.configLevel}.GetModelCustom(testBaseModel()).(progressiveInstallModel)
	_, cmd := m.startInstalling(archive)
	msg := cmd()
	err, ok = msg.(error)
	suite.Require().True(ok, "got %T", msg)
	suite.ErrorContains(err, "no signing key is available")
	suite.True(released)
	_, err = os.Stat(filepath.Dir(f.Name()))
	suite.True(os.IsNotExist(err), "the download directory is removed")
	suite.driverIsNotInstalled("drv")
}

func (suite *SubcommandTestSuite) TestInstallArchiveURLWithNoSigningKey() {
	srv, _ := archiveFileServer(suite)
	base := testBaseModel()
	base.downloadHTTP = downloadHTTPPkg
	u := srv.URL + "/test-driver-no-sig_" + config.PlatformTuple() + "_v1.0.0.tar.gz"

	out := suite.runCmd(InstallCmd{Driver: u, Level: suite.configLevel, NoSigningKey: true, JsonStreamProgress: true}.GetModelCustom(base))
	var events []string
	var status jsonschema.InstallStatus
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		var env jsonschema.Envelope
		suite.Require().NoError(json.Unmarshal([]byte(line), &env))
		switch env.Kind {
		case "install.progress":
			var e jsonschema.InstallProgressEvent
			suite.Require().NoError(json.Unmarshal(env.Payload, &e))
			events = append(events, e.Event)
		case "install.status":
			suite.Require().NoError(json.Unmarshal(env.Payload, &status))
		}
	}
	suite.Equal("installed", status.Status)
	suite.Require().NotNil(status.SignatureVerified)
	suite.False(*status.SignatureVerified)
	suite.NotContains(events, "verify.start")
	suite.NotContains(events, "verify.complete")
}

// hostTupleAlias spells the host platform tuple differently, as in
// darwin_aarch64 for macos_arm64.
func hostTupleAlias(t testing.TB) string {
	alias := config.PlatformTuple()
	for _, r := range [][2]string{{"macos", "darwin"}, {"amd64", "x86_64"}, {"arm64", "aarch64"}} {
		alias = strings.Replace(alias, r[0], r[1], 1)
	}
	if alias == config.PlatformTuple() {
		t.Skipf("no alias for the host platform %s", alias)
	}
	return alias
}

func TestLocalArchiveDriverID(t *testing.T) {
	for _, tc := range []struct {
		name string
		want string
		err  string
	}{
		{name: "some_driver_unsigned_v1.0.0.tar.gz", want: "some_driver_unsigned"},
		{name: "mysql.tar.gz", want: "mysql"},
		{name: "my.driver.tar.gz", err: "treat as a file path"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := localArchiveDriverID(tc.name)
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestArchiveDriverIDFor(t *testing.T) {
	for _, tc := range []struct {
		host, name, id string
		ok             bool
		// local is the result for a local archive when it differs.
		localID string
	}{
		{"linux_amd64", "mysql_linux_amd64_v1.0.0.tar.gz", "mysql", true, ""},
		{"linux_amd64", "mysql_linux_amd64_v1.0.0.tgz", "mysql", true, ""},
		{"linux_amd64", "my_driver_linux_amd64_v1.0.0.tar.gz", "my_driver", true, ""},
		{"linux_amd64", "my_linux_driver_linux_amd64_v1.0.0.tar.gz", "my_linux_driver", true, ""},
		{"linux_amd64", "x_linux_amd64_linux_amd64_v1.0.0.tar.gz", "x_linux_amd64", true, ""},
		{"linux_amd64", "mysql_linux_x86_64_v1.0.0.tar.gz", "mysql", true, ""},
		{"linux_amd64", "mysql_linux_amd64_gnu_v1.0.0.tar.gz", "mysql", true, ""},
		{"linux_amd64", "mysql_linux_x86_64_gnu_v1.0.0.tar.gz", "mysql", true, ""},
		{"macos_arm64", "mysql_darwin_arm64_v1.0.0.tar.gz", "mysql", true, ""},
		{"macos_arm64", "mysql_darwin_aarch64_v1.0.0.tgz", "mysql", true, ""},
		{"macos_arm64", "mysql_macos_arm64_v1.0.0.tar.gz", "mysql", true, ""},
		{"linux_amd64_musl", "mysql_linux_amd64_musl_v1.0.0.tar.gz", "mysql", true, ""},
		// The registry's default name: a hyphen before the SemVer version.
		{"linux_amd64", "mysql_linux_amd64-1.0.0.tar.gz", "mysql", true, ""},
		{"linux_amd64", "mysql_linux_amd64-v1.0.0.tgz", "mysql", true, ""},
		{"linux_amd64", "my-driver_linux_amd64-v1.0.0-beta.1.tar.gz", "my-driver", true, ""},
		{"linux_amd64", "my-driver_linux_amd64-1.0.0+build-1.tar.gz", "my-driver", true, ""},
		{"linux_amd64", "my_driver_linux_x86_64_gnu-1.0.0.tar.gz", "my_driver", true, ""},
		{"macos_arm64", "mysql_darwin_aarch64-1.0.0.tar.gz", "mysql", true, ""},
		{"linux_amd64", "mysql_linux_amd64-1.0.tar.gz", "mysql_linux_amd64-1.0", false, ""},
		{"linux_amd64", "mysql_linux_amd64-latest.tar.gz", "mysql_linux_amd64-latest", false, ""},
		{"linux_amd64", "mysql_linux_amd64_musl-1.0.0.tar.gz", "mysql_linux_amd64_musl-1.0.0", false, ""},
		{"linux_amd64", "mysql_linux_amd64_musl-1.0.tar.gz", "mysql_linux_amd64_musl-1.0", false, ""},
		{"linux_amd64", "mysql_linux_amd64_avx2-1.0.0.tar.gz", "mysql_linux_amd64_avx2-1.0.0", false, ""},
		{"linux_amd64_musl", "mysql_linux_amd64_musl-1.0.0.tar.gz", "mysql", true, ""},
		// A version that is not SemVer works for a local archive only.
		{"linux_amd64", "mysql_linux_amd64_latest.tar.gz", "mysql_linux_amd64_latest", false, "mysql"},
		{"linux_amd64", "mysql_linux_amd64_v1.0.tar.gz", "mysql_linux_amd64_v1.0", false, "mysql"},
		{"linux_amd64", "_linux_amd64-1.0.0.tar.gz", "_linux_amd64-1.0.0", false, ""},
		// Not the host: a different libc, variant or platform.
		{"linux_amd64", "mysql_linux_amd64_musl_v1.0.0.tar.gz", "mysql_linux_amd64_musl_v1.0.0", false, ""},
		{"linux_amd64_musl", "mysql_linux_amd64_v1.0.0.tar.gz", "mysql_linux_amd64_v1.0.0", false, ""},
		{"linux_amd64", "mysql_linux_amd64_avx2_v1.0.0.tar.gz", "mysql_linux_amd64_avx2_v1.0.0", false, ""},
		{"linux_amd64", "mysql_windows_amd64_v1.0.0.tar.gz", "mysql_windows_amd64_v1.0.0", false, ""},
		// No platform, version or ID.
		{"linux_amd64", "mysql.tar.gz", "mysql", false, ""},
		{"linux_amd64", "mysql_linux_amd64.tar.gz", "mysql_linux_amd64", false, ""},
		{"linux_amd64", "mysql_linux_amd64_.tar.gz", "mysql_linux_amd64_", false, ""},
		{"linux_amd64", "_linux_amd64_v1.0.0.tar.gz", "_linux_amd64_v1.0.0", false, ""},
	} {
		t.Run(tc.host+"/"+tc.name, func(t *testing.T) {
			id, ok := archiveDriverIDFor(tc.name, tc.host, false)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.id, id)
			want := tc.id
			if tc.localID != "" {
				want = tc.localID
			}
			id, _ = archiveDriverIDFor(tc.name, tc.host, true)
			assert.Equal(t, want, id, "local")
		})
	}
}

// TestInstallLocalArchiveJSONUsesDriverID checks that every progress event of
// a local install names the driver ID rather than the file path.
func (suite *SubcommandTestSuite) TestInstallLocalArchiveJSONUsesDriverID() {
	path := filepath.Join("testdata", "test-driver-1.tar.gz")
	out := suite.runCmd(InstallCmd{Driver: path, Level: suite.configLevel, JsonStreamProgress: true}.GetModelCustom(directArchiveBaseModel(suite)))

	var events int
	var status jsonschema.InstallStatus
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		var env jsonschema.Envelope
		suite.Require().NoError(json.Unmarshal([]byte(line), &env), "stdout holds only JSON: %s", line)
		switch env.Kind {
		case "install.progress":
			var e jsonschema.InstallProgressEvent
			suite.Require().NoError(json.Unmarshal(env.Payload, &e))
			suite.Equal("test-driver-1", e.Driver, "event %s", e.Event)
			events++
		case "install.status":
			suite.Require().NoError(json.Unmarshal(env.Payload, &status))
		}
	}
	suite.NotZero(events)
	suite.Equal("test-driver-1", status.Driver)
}

// TestInstallLocalArchiveInvalidIDBeforeOpening checks that a file name that
// gives no valid driver ID fails before the file is opened.
func (suite *SubcommandTestSuite) TestInstallLocalArchiveInvalidIDBeforeOpening() {
	path := filepath.Join(suite.T().TempDir(), "CON.tar.gz")
	out := suite.runCmdErr(InstallCmd{Driver: path, Level: suite.configLevel}.GetModelCustom(directArchiveBaseModel(suite)))
	suite.Contains(out, "invalid driver ID")
	suite.NotContains(out, "no such file")
}
