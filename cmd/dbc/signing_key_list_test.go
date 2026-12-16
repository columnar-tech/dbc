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
	"strings"

	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/internal/jsonschema"
)

// signingKeyListJSON runs `dbc signing-key list --json` in dir and returns
// its keys.
func (suite *SubcommandTestSuite) signingKeyListJSON(dir string) []jsonschema.SigningKeyListEntry {
	return suite.signingKeyListJSONWith(dir, SigningKeyListCmd{})
}

// signingKeyListJSONWith runs cmd with --json in dir and returns its keys.
func (suite *SubcommandTestSuite) signingKeyListJSONWith(dir string, cmd SigningKeyListCmd) []jsonschema.SigningKeyListEntry {
	suite.T().Chdir(dir)
	cmd.Json = true
	out := suite.runCmd(cmd.GetModel())
	var env jsonschema.Envelope
	suite.Require().NoError(json.Unmarshal([]byte(out), &env), out)
	suite.Require().Equal("signing_key.list.results", env.Kind, out)
	var resp jsonschema.SigningKeyListResponse
	suite.Require().NoError(json.Unmarshal(env.Payload, &resp))
	return resp.SigningKeys
}

func (suite *SubcommandTestSuite) fingerprintOf(armored string) string {
	key, err := dbc.NewOpenPGPSigningKey([]byte(armored))
	suite.Require().NoError(err)
	return key.Fingerprint()
}

// Every definition is listed, including unused ones and the same name in
// two files, whatever registries are in use.
func (suite *SubcommandTestSuite) TestSigningKeyListShowsEveryDefinition() {
	t := suite.T()
	installRegistryTestSetup(t)
	// Neither replacing the registries nor excluding the built-in ones
	// changes which keys are defined.
	t.Setenv("DBC_BASE_URL", "not a URL")
	userKey, projectKey := armoredTestKey(t, "user"), armoredTestKey(t, "project")
	suite.Require().Empty(loadStartupRegistryConfig(writeUserConfig(t, fmt.Sprintf(`
exclude_builtin_registries = true

[signing_keys.acme]
type = "openpgp"
public_key = '''
%s'''
`, userKey))))

	dir := t.TempDir()
	suite.Require().NoError(os.WriteFile(filepath.Join(dir, "dbc.toml"), []byte(fmt.Sprintf(`
[signing_keys.acme]
type = "openpgp"
public_key = '''
%s'''

[signing_keys.from-file]
type = "openpgp"
public_key_file = "keys/missing.asc"

[drivers]
`, projectKey)), 0o644))

	var keys []jsonschema.SigningKeyListEntry
	stderr := captureStderr(suite, func() {
		keys = suite.signingKeyListJSON(dir)
	})
	suite.Empty(stderr, "DBC_BASE_URL is neither checked nor warned about")
	suite.Equal([]jsonschema.SigningKeyListEntry{
		{Name: "acme", Type: "openpgp", Origin: "project", Fingerprint: suite.fingerprintOf(projectKey)},
		{Name: "from-file", Type: "openpgp", Origin: "project", Error: &jsonschema.ErrorResponse{Code: "signing_key_unavailable", Message: "key file not found"}},
		{Name: "acme", Type: "openpgp", Origin: "user", Fingerprint: suite.fingerprintOf(userKey)},
		{Name: "columnar", Type: "openpgp", Origin: "built-in", Fingerprint: suite.columnarFingerprint()},
	}, keys)

	out := suite.runCmd(SigningKeyListCmd{}.GetModel())
	lines := strings.Split(out, "\n")
	suite.Require().Len(lines, 5)
	suite.Equal([]string{"NAME", "TYPE", "ORIGIN", "FINGERPRINT", "STATUS"}, strings.Fields(lines[0]))
	suite.Equal([]string{"from-file", "openpgp", "project", "-", "unavailable", "(key", "file", "not", "found)"}, strings.Fields(lines[2]))
	suite.Equal([]string{"columnar", "openpgp", "built-in", suite.columnarFingerprint(), "ok"}, strings.Fields(lines[4]))
}

func (suite *SubcommandTestSuite) TestSigningKeyListOutsideAProject() {
	t := suite.T()
	installRegistryTestSetup(t)
	suite.Equal([]jsonschema.SigningKeyListEntry{
		{Name: "columnar", Type: "openpgp", Origin: "built-in", Fingerprint: suite.columnarFingerprint()},
	}, suite.signingKeyListJSON(t.TempDir()))
}

func (suite *SubcommandTestSuite) TestSigningKeyListFailsOnInvalidConfig() {
	t := suite.T()
	installRegistryTestSetup(t)

	run := func(dir string) jsonschema.ErrorResponse {
		t.Chdir(dir)
		out := suite.runCmdErr(SigningKeyListCmd{Json: true}.GetModel())
		var env jsonschema.Envelope
		suite.Require().NoError(json.Unmarshal([]byte(out), &env), out)
		suite.Require().Equal("error", env.Kind)
		var resp jsonschema.ErrorResponse
		suite.Require().NoError(json.Unmarshal(env.Payload, &resp))
		suite.Equal("signing_key_list_failed", resp.Code)
		return resp
	}

	dir := t.TempDir()
	suite.Require().NoError(os.WriteFile(filepath.Join(dir, "dbc.toml"),
		[]byte("[signing_keys.columnar]\ntype = \"openpgp\"\npublic_key = \"x\"\n"), 0o644))
	suite.Contains(run(dir).Message, "reserved for a built-in signing key")

	suite.Require().NoError(os.WriteFile(filepath.Join(dir, "dbc.toml"), []byte("[[network.url_replacements]]\nprefix = \"https://a.test\"\nreplacement = \"https://b.test\"\n"), 0o644))
	suite.Contains(run(dir).Message, "network settings are only read from the user config")

	msg := loadStartupRegistryConfig(writeUserConfig(t, "[signing_keys.bad]\ntype = \"minisign\"\npublic_key = \"x\"\n"))
	suite.Require().NotEmpty(msg)
	suite.Contains(run(t.TempDir()).Message, "unsupported type")
}

func (suite *SubcommandTestSuite) TestSigningKeyCommandParsing() {
	t := suite.T()
	installRegistryTestSetup(t)
	suite.Equal(startupHelpOnlyCmd, runStartup("", []string{"signing-key"}).kind)
	res := runStartup("", []string{"signing-key", "list", "--json"})
	suite.Require().Equal(startupModel, res.kind)
	suite.True(res.model.(signingKeyListModel).jsonOutput)
	suite.False(res.model.(signingKeyListModel).noProject)

	res = runStartup("", []string{"signing-key", "list", "--no-project"})
	suite.Require().Equal(startupModel, res.kind)
	suite.True(res.model.(signingKeyListModel).noProject)
}

// --no-project lists the keys that dbc install --signing-key accepts: the
// user config's and the built-in ones, without reading dbc.toml, even an
// invalid one.
func (suite *SubcommandTestSuite) TestSigningKeyListNoProject() {
	t := suite.T()
	installRegistryTestSetup(t)
	userKey, projectKey := armoredTestKey(t, "user"), armoredTestKey(t, "project")
	suite.Require().Empty(loadStartupRegistryConfig(writeUserConfig(t, fmt.Sprintf(`
[signing_keys.acme]
type = "openpgp"
public_key = '''
%s'''
`, userKey))))
	want := []jsonschema.SigningKeyListEntry{
		{Name: "acme", Type: "openpgp", Origin: "user", Fingerprint: suite.fingerprintOf(userKey)},
		{Name: "columnar", Type: "openpgp", Origin: "built-in", Fingerprint: suite.columnarFingerprint()},
	}

	dir := t.TempDir()
	suite.Require().NoError(os.WriteFile(filepath.Join(dir, "dbc.toml"), []byte(fmt.Sprintf(`
[signing_keys.project-only]
type = "openpgp"
public_key = '''
%s'''
`, projectKey)), 0o644))
	suite.Equal(want, suite.signingKeyListJSONWith(dir, SigningKeyListCmd{NoProject: true}))

	for _, broken := range []string{
		"[signing_keys",
		"[signing_keys.columnar]\ntype = \"openpgp\"\npublic_key = \"x\"\n",
		"[[network.url_replacements]]\nprefix = \"https://a.test\"\nreplacement = \"https://b.test\"\n",
	} {
		suite.Require().NoError(os.WriteFile(filepath.Join(dir, "dbc.toml"), []byte(broken), 0o644))
		suite.Equal(want, suite.signingKeyListJSONWith(dir, SigningKeyListCmd{NoProject: true}), broken)
	}
}
