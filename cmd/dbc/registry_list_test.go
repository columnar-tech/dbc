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
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/auth"
	"github.com/columnar-tech/dbc/internal/jsonschema"
	"github.com/columnar-tech/dbc/internal/signingkey"
	"github.com/stretchr/testify/assert"
)

// columnarFingerprint is the fingerprint of the built-in Columnar key.
func (suite *SubcommandTestSuite) columnarFingerprint() string {
	key, err := dbc.ColumnarSigningKey()
	suite.Require().NoError(err)
	return key.Fingerprint()
}

// registryListJSON runs `dbc registry list --json` in dir and returns its
// registries.
func (suite *SubcommandTestSuite) registryListJSON(dir string) []jsonschema.RegistryListEntry {
	return suite.registryListJSONWith(dir, RegistryListCmd{})
}

// registryListJSONWith runs cmd with --json in dir and returns its
// registries.
func (suite *SubcommandTestSuite) registryListJSONWith(dir string, cmd RegistryListCmd) []jsonschema.RegistryListEntry {
	suite.T().Chdir(dir)
	cmd.Json = true
	out := suite.runCmd(cmd.GetModel())
	var env jsonschema.Envelope
	suite.Require().NoError(json.Unmarshal([]byte(out), &env), out)
	suite.Require().Equal("registry.list.results", env.Kind, out)
	var resp jsonschema.RegistryListResponse
	suite.Require().NoError(json.Unmarshal(env.Payload, &resp))
	suite.Require().NotNil(resp.Registries, "the array is always present")
	return resp.Registries
}

func (suite *SubcommandTestSuite) TestRegistryListShowsRegistriesInResolutionOrder() {
	t := suite.T()
	installRegistryTestSetup(t)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
	}))
	defer server.Close()

	armored := armoredTestKey(t, "acme")
	acme, err := dbc.NewOpenPGPSigningKey([]byte(armored))
	suite.Require().NoError(err)
	suite.Require().Empty(loadStartupRegistryConfig(writeUserConfig(t, fmt.Sprintf(`
[[registries]]
url = "https://user:s3cret@user.test/r?token=s3cret"
name = "acme"
signing_key = "acme"

[[registries]]
url = "https://shared.test?"
signing_key = false

[[registries]]
url = "https://columnar.test"
name = "shadowed"
signing_key = "columnar"

[signing_keys.acme]
type = "openpgp"
public_key = '''
%s'''
`, armored))))

	dir := t.TempDir()
	suite.Require().NoError(os.WriteFile(filepath.Join(dir, "dbc.toml"), []byte(fmt.Sprintf(`
[[registries]]
url = %q
name = "local"
signing_key = "missing-file"

[[registries]]
url = "https://shared.test"
signing_key = false

[[registries]]
url = "https://columnar.test"
signing_key = "columnar"

[signing_keys.missing-file]
type = "openpgp"
public_key_file = "keys/missing.asc"

[drivers]
`, server.URL)), 0o644))

	columnar := suite.columnarFingerprint()
	unavailable := &jsonschema.ErrorResponse{Code: "signing_key_unavailable", Message: "key file not found"}
	suite.Equal([]jsonschema.RegistryListEntry{
		{Name: "local", URL: server.URL, Origin: "project", Signer: jsonschema.Signer{Type: "openpgp", SigningKey: "missing-file"}, Error: unavailable},
		{URL: "https://shared.test", Origin: "project", Signer: jsonschema.Signer{Type: "none"}},
		// The project's declaration of a registry the user config also
		// declares wins, so its name isn't shown.
		{URL: "https://columnar.test", Origin: "project", Signer: jsonschema.Signer{Type: "openpgp", SigningKey: "columnar", Fingerprint: columnar}},
		{Name: "acme", URL: "https://user.test/r", Origin: "user", Signer: jsonschema.Signer{Type: "openpgp", SigningKey: "acme", Fingerprint: acme.Fingerprint()}},
		// A trailing "?" makes another registry: it's shown the same, but
		// the rows aren't merged.
		{URL: "https://shared.test", Origin: "user", Signer: jsonschema.Signer{Type: "none"}},
		{URL: "https://dbc-cdn.columnar.tech", Origin: "built-in", Signer: jsonschema.Signer{Type: "openpgp", SigningKey: "columnar", Fingerprint: columnar}},
		{URL: "https://" + auth.DefaultOauthURI(), Origin: "built-in", Signer: jsonschema.Signer{Type: "openpgp", SigningKey: "columnar", Fingerprint: columnar}},
	}, suite.registryListJSON(dir))

	out := suite.runCmd(RegistryListCmd{}.GetModel())
	suite.NotContains(out, "s3cret")
	lines := strings.Split(out, "\n")
	suite.Require().Len(lines, 8)
	suite.Equal([]string{"NAME", "URL", "ORIGIN", "SIGNER", "FINGERPRINT", "STATUS"}, strings.Fields(lines[0]))
	suite.Equal([]string{"local", server.URL, "project", "openpgp", "(missing-file)", "-", "unavailable", "(key", "file", "not", "found)"}, strings.Fields(lines[1]))
	suite.Equal([]string{"-", "https://shared.test", "project", "unsigned", "-", "-"}, strings.Fields(lines[2]))
	suite.Equal([]string{"acme", "https://user.test/r", "user", "openpgp", "(acme)", acme.Fingerprint(), "ok"}, strings.Fields(lines[4]))

	suite.Zero(requests.Load(), "listing fetches no index")
}

func (suite *SubcommandTestSuite) TestRegistryListEmpty() {
	t := suite.T()
	installRegistryTestSetup(t)
	suite.Require().Empty(loadStartupRegistryConfig(writeUserConfig(t, "exclude_builtin_registries = true\n")))

	suite.Empty(suite.registryListJSON(t.TempDir()))
	var out string
	stderr := captureStderr(suite, func() {
		out = suite.runCmd(RegistryListCmd{}.GetModel())
	})
	suite.Empty(out)
	suite.Contains(stderr, "No driver registries are configured.")
}

// DBC_BASE_URL replaces every registry, so dbc.toml isn't read, even when
// it's broken, and the one registry is labeled by where it came from.
func (suite *SubcommandTestSuite) TestRegistryListWithBaseURL() {
	t := suite.T()
	installRegistryTestSetup(t)
	t.Setenv("DBC_BASE_URL", "https://user:s3cret@env.test/r?token=s3cret")
	dir := t.TempDir()
	suite.Require().NoError(os.WriteFile(filepath.Join(dir, "dbc.toml"), []byte("[[registries"), 0o644))

	var entries []jsonschema.RegistryListEntry
	stderr := captureStderr(suite, func() {
		entries = suite.registryListJSON(dir)
	})
	suite.Equal([]jsonschema.RegistryListEntry{{
		URL:    "https://env.test/r",
		Origin: "environment",
		Signer: jsonschema.Signer{Type: "openpgp", SigningKey: "columnar", Fingerprint: suite.columnarFingerprint()},
	}}, entries)
	suite.Equal(1, strings.Count(stderr, "DBC_BASE_URL is deprecated"))
	suite.NotContains(stderr, "s3cret")
}

// A client built for another purpose, such as checking a dbc.toml, doesn't
// change how the process-wide client's registries are labeled.
func (suite *SubcommandTestSuite) TestRegistryListOriginFollowsProcessClient() {
	t := suite.T()
	installRegistryTestSetup(t)
	suite.Require().NoError(initDBCClient())
	suite.False(dbcClientFromBaseURL)

	t.Setenv("DBC_BASE_URL", "https://env.test")
	_, err := newDBCClient(nil)
	suite.Require().NoError(err)
	suite.False(dbcClientFromBaseURL)
	suite.Equal(dbc.RegistryOriginBuiltin, dbcClient.ConfiguredRegistries()[0].Origin)
}

func (suite *SubcommandTestSuite) TestRegistryListFailsOnBrokenProject() {
	t := suite.T()
	installRegistryTestSetup(t)
	dir := t.TempDir()
	suite.Require().NoError(os.WriteFile(filepath.Join(dir, "dbc.toml"),
		[]byte("[[registries]]\nurl = \"https://user:s3cret@bad host/\"\n"), 0o644))
	t.Chdir(dir)

	out := suite.runCmdErr(RegistryListCmd{Json: true}.GetModel())
	var env jsonschema.Envelope
	suite.Require().NoError(json.Unmarshal([]byte(out), &env), out)
	suite.Equal("error", env.Kind)
	var resp jsonschema.ErrorResponse
	suite.Require().NoError(json.Unmarshal(env.Payload, &resp))
	suite.Equal("registry_list_failed", resp.Code)
	suite.Contains(resp.Message, "malformed URL")
	suite.NotContains(out, "s3cret")
}

func (suite *SubcommandTestSuite) TestRegistryCommandParsing() {
	t := suite.T()
	installRegistryTestSetup(t)
	suite.Equal(startupHelpOnlyCmd, runStartup("", []string{"registry"}).kind)
	res := runStartup("", []string{"registry", "list", "--json"})
	suite.Require().Equal(startupModel, res.kind)
	suite.True(res.model.(registryListModel).jsonOutput)
	suite.False(res.model.(registryListModel).noProject)

	res = runStartup("", []string{"registry", "list", "--no-project"})
	suite.Require().Equal(startupModel, res.kind)
	suite.True(res.model.(registryListModel).noProject)
}

// --no-project lists what dbc install uses: the user config's and the
// built-in registries, without reading dbc.toml, even a broken one.
func (suite *SubcommandTestSuite) TestRegistryListNoProject() {
	t := suite.T()
	installRegistryTestSetup(t)
	suite.Require().Empty(loadStartupRegistryConfig(writeUserConfig(t, `
exclude_builtin_registries = true

[[registries]]
url = "https://user.test"
name = "acme"
signing_key = false
`)))
	user := []jsonschema.RegistryListEntry{{Name: "acme", URL: "https://user.test", Origin: "user", Signer: jsonschema.Signer{Type: "none"}}}

	dir := t.TempDir()
	suite.Require().NoError(os.WriteFile(filepath.Join(dir, "dbc.toml"),
		[]byte("[[registries]]\nurl = \"https://user.test\"\nsigning_key = false\n"), 0o644))
	suite.Equal(user, suite.registryListJSONWith(dir, RegistryListCmd{NoProject: true}))

	suite.Require().NoError(os.WriteFile(filepath.Join(dir, "dbc.toml"), []byte("[[registries"), 0o644))
	suite.Equal(user, suite.registryListJSONWith(dir, RegistryListCmd{NoProject: true}))
}

// An unavailable key is shown with a short reason, in the table and in
// --json, that never repeats the key file's path.
func (suite *SubcommandTestSuite) TestRegistryListShowsWhyAKeyIsUnavailable() {
	t := suite.T()
	installRegistryTestSetup(t)
	registry := func(name string) string {
		return fmt.Sprintf("[[registries]]\nurl = \"https://%s.test\"\nsigning_key = %q\n", name, name)
	}
	key := func(name, file string) string {
		return fmt.Sprintf("[signing_keys.%s]\ntype = \"openpgp\"\npublic_key_file = %q\n", name, file)
	}
	conf := "exclude_builtin_registries = true\n" +
		registry("missing") + registry("invalid") + registry("directory") +
		key("missing", "s3cret/missing.asc") + key("invalid", "s3cret-invalid.asc") + key("directory", "s3cret-dir")
	want := []string{"key file not found", "not a valid public key", "could not be loaded"}
	// Permissions don't stop root, and Windows doesn't use the mode bits.
	locked := runtime.GOOS != "windows" && os.Geteuid() != 0
	if locked {
		conf += registry("locked") + key("locked", "s3cret-locked.asc")
		want = append(want, "key file not readable: permission denied")
	}
	configDir := writeUserConfig(t, conf)
	suite.Require().NoError(os.WriteFile(filepath.Join(configDir, "s3cret-invalid.asc"), []byte("not a key"), 0o600))
	suite.Require().NoError(os.Mkdir(filepath.Join(configDir, "s3cret-dir"), 0o700))
	if locked {
		suite.Require().NoError(os.WriteFile(filepath.Join(configDir, "s3cret-locked.asc"), []byte("x"), 0o000))
	}
	suite.Require().Empty(loadStartupRegistryConfig(configDir))

	dir := t.TempDir()
	entries := suite.registryListJSON(dir)
	suite.Require().Len(entries, len(want))
	for i, e := range entries {
		suite.Require().NotNil(e.Error, e.URL)
		suite.Equal(jsonschema.ErrorResponse{Code: "signing_key_unavailable", Message: want[i]}, *e.Error, e.URL)
		suite.Empty(e.Signer.Fingerprint, e.URL)
	}

	out := suite.runCmd(RegistryListCmd{}.GetModel())
	suite.NotContains(out, "s3cret")
	lines := strings.Split(out, "\n")
	suite.Require().Len(lines, len(want)+1)
	for i, reason := range want {
		suite.True(strings.HasSuffix(lines[i+1], "unavailable ("+reason+")"), lines[i+1])
	}
}

func TestSigningKeyUnavailable(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
		want string
	}{
		{"missing", fmt.Errorf("public_key_file x: %w", &fs.PathError{Op: "open", Path: "x", Err: fs.ErrNotExist}), "key file not found"},
		{"permission", fmt.Errorf("public_key_file x: %w", &fs.PathError{Op: "open", Path: "x", Err: fs.ErrPermission}), "key file not readable: permission denied"},
		{"invalid", fmt.Errorf("public_key_file x: %w", &signingkey.InvalidKeyError{Err: errors.New("bad")}), "not a valid public key"},
		{"other", errors.New("public_key_file x: not a regular file"), "could not be loaded"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := signingKeyUnavailable(tt.err)
			assert.Equal(t, jsonschema.ErrorResponse{Code: "signing_key_unavailable", Message: tt.want}, *got)
			assert.Equal(t, "unavailable ("+tt.want+")", signingKeyStatus(got))
		})
	}
	assert.Equal(t, "ok", signingKeyStatus(nil))
}
