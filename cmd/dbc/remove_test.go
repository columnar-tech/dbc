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
	"os"
	"path/filepath"

	"github.com/columnar-tech/dbc/internal/jsonschema"
)

func (suite *SubcommandTestSuite) TestRemoveOutput() {
	m := InitCmd{Path: filepath.Join(suite.tempdir, "dbc.toml")}.GetModel()
	suite.runCmd(m)

	// Add a driver first
	m = AddCmd{
		Path:   filepath.Join(suite.tempdir, "dbc.toml"),
		Driver: []string{"test-driver-1"},
	}.GetModelCustom(
		testBaseModel())
	suite.runCmd(m)

	// Remove the driver and verify output
	m = RemoveCmd{
		Path:   filepath.Join(suite.tempdir, "dbc.toml"),
		Driver: "test-driver-1",
	}.GetModelCustom(
		testBaseModel())

	out := suite.runCmd(m)
	suite.Contains(out, "removed 'test-driver-1' from driver list")
}

func (suite *SubcommandTestSuite) TestRemoveNonexistentDriverError() {
	m := InitCmd{Path: filepath.Join(suite.tempdir, "dbc.toml")}.GetModel()
	suite.runCmd(m)

	// Add a driver first so the list isn't empty
	m = AddCmd{
		Path:   filepath.Join(suite.tempdir, "dbc.toml"),
		Driver: []string{"test-driver-1"},
	}.GetModelCustom(
		testBaseModel())
	suite.runCmd(m)

	// Try to remove a driver that doesn't exist
	m = RemoveCmd{
		Path:   filepath.Join(suite.tempdir, "dbc.toml"),
		Driver: "nonexistent-driver",
	}.GetModelCustom(
		testBaseModel())

	out := suite.runCmdErr(m)
	suite.Contains(out, "driver 'nonexistent-driver' not found")
}

func (suite *SubcommandTestSuite) TestRemoveFromNonexistentFile() {
	// Try to remove from a file that doesn't exist
	m := RemoveCmd{
		Path:   filepath.Join(suite.tempdir, "nonexistent-dbc.toml"),
		Driver: "test-driver-1",
	}.GetModelCustom(
		testBaseModel())

	out := suite.runCmdErr(m)
	suite.Contains(out, "doesn't exist")
	suite.Contains(out, "Did you run `dbc init`?")
}

func (suite *SubcommandTestSuite) TestRemove_JSON() {
	m := InitCmd{Path: filepath.Join(suite.tempdir, "dbc.toml")}.GetModel()
	suite.runCmd(m)

	m = AddCmd{
		Path:   filepath.Join(suite.tempdir, "dbc.toml"),
		Driver: []string{"test-driver-1"},
	}.GetModelCustom(
		fetchedBaseModel(getTestDriverRegistry))
	suite.runCmd(m)

	m = RemoveCmd{
		Path:   filepath.Join(suite.tempdir, "dbc.toml"),
		Driver: "test-driver-1",
		Json:   true,
	}.GetModelCustom(
		fetchedBaseModel(getTestDriverRegistry))

	out := suite.runCmd(m)

	var env jsonschema.Envelope
	suite.Require().NoError(json.Unmarshal([]byte(out), &env), "output must be valid JSON: %s", out)
	suite.Equal(1, env.SchemaVersion)
	suite.Equal("remove.response", env.Kind)

	var resp jsonschema.RemoveResponse
	suite.Require().NoError(json.Unmarshal(env.Payload, &resp))
	suite.Equal("test-driver-1", resp.Driver.Name)
	suite.NotEmpty(resp.DriverListPath)
}

func (suite *SubcommandTestSuite) TestRemove_JSON_DriverNotFound() {
	m := InitCmd{Path: filepath.Join(suite.tempdir, "dbc.toml")}.GetModel()
	suite.runCmd(m)

	// Add a driver so the list isn't empty, then try to remove a nonexistent one.
	m = AddCmd{
		Path:   filepath.Join(suite.tempdir, "dbc.toml"),
		Driver: []string{"test-driver-1"},
	}.GetModelCustom(fetchedBaseModel(getTestDriverRegistry))
	suite.runCmd(m)

	m = RemoveCmd{
		Path:   filepath.Join(suite.tempdir, "dbc.toml"),
		Driver: "nonexistent-driver",
		Json:   true,
	}.GetModelCustom(fetchedBaseModel(getTestDriverRegistry))
	out := suite.runCmdErr(m)
	suite.assertJSONErrorEnvelope(out, "remove_failed")
}

// dbc remove writes dbc.toml back, so it checks the registry configuration
// first instead of rewriting a file with an invalid signing key setting.
func (suite *SubcommandTestSuite) TestRemoveRejectsInvalidSigningKey() {
	path := filepath.Join(suite.tempdir, "dbc.toml")
	content := "[[registries]]\nurl = 'https://acme.example.com'\nsigning_key = 'missing'\n\n[drivers.test-driver-1]\n"
	suite.Require().NoError(os.WriteFile(path, []byte(content), 0o600))

	m := RemoveCmd{Path: path, Driver: "test-driver-1"}.GetModelCustom(testBaseModel())
	out := suite.runCmdErr(m)
	suite.Contains(out, "invalid registries[0].signing_key: not defined")

	data, err := os.ReadFile(path)
	suite.Require().NoError(err)
	suite.Equal(content, string(data))
}

// dbc add and dbc remove reject a driver list with a key that they do not
// know, instead of dropping the key when they write the list back.
func (suite *SubcommandTestSuite) TestAddAndRemoveRejectUnknownKeys() {
	path := filepath.Join(suite.tempdir, "dbc.toml")
	content := "[tool.other]\nsetting = 1\n\n[drivers.test-driver-1]\nversions = '=1.0.0'\n"
	suite.Require().NoError(os.WriteFile(path, []byte(content), 0o600))

	out := suite.runCmdErr(RemoveCmd{Path: path, Driver: "test-driver-1"}.GetModelCustom(testBaseModel()))
	suite.Contains(out, "unknown keys tool.other (line 1, column 2), drivers.test-driver-1.versions (line 5, column 1)")
	out = suite.runCmdErr(AddCmd{Path: path, Driver: []string{"test-driver-2"}}.GetModelCustom(testBaseModel()))
	suite.Contains(out, "unknown keys tool.other (line 1, column 2), drivers.test-driver-1.versions (line 5, column 1)")

	data, err := os.ReadFile(path)
	suite.Require().NoError(err)
	suite.Equal(content, string(data))
}

// The signing key settings survive dbc remove writing dbc.toml back.
func (suite *SubcommandTestSuite) TestRemoveKeepsSigningKeys() {
	path := filepath.Join(suite.tempdir, "dbc.toml")
	armored := armoredTestKey(suite.T(), "acme")
	content := "[signing_keys.acme]\ntype = 'openpgp'\npublic_key = '''\n" + armored + "'''\n\n" +
		"[[registries]]\nurl = 'https://acme.example.com'\nsigning_key = 'acme'\n\n" +
		"[[registries]]\nurl = 'https://unsigned.example.com'\nsigning_key = false\n\n" +
		"[drivers.test-driver-1]\n[drivers.test-driver-2]\n"
	suite.Require().NoError(os.WriteFile(path, []byte(content), 0o600))

	m := RemoveCmd{Path: path, Driver: "test-driver-1"}.GetModelCustom(testBaseModel())
	suite.runCmd(m)

	list, err := openAndDecodeDriverList(path)
	suite.Require().NoError(err)
	suite.Equal("acme", list.Registries[0].SigningKey)
	suite.Equal(false, list.Registries[1].SigningKey)
	suite.Require().Contains(list.SigningKeys, "acme")
	suite.Equal(armored, *list.SigningKeys["acme"].PublicKey)
	suite.NotContains(list.Drivers, "test-driver-1")

	// The inline key is written back as a multi-line string, not as one line
	// of escaped newlines.
	written, err := os.ReadFile(path)
	suite.Require().NoError(err)
	suite.Contains(string(written), "public_key = \"\"\"\n-----BEGIN PGP PUBLIC KEY BLOCK-----\n\n")
	suite.NotContains(string(written), `\n`)
}
