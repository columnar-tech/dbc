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
	"regexp"
	"slices"
	"strings"

	"github.com/columnar-tech/dbc/config"
	"github.com/columnar-tech/dbc/internal/jsonschema"
)

// searchedDrivers returns the drivers that each output of dbc search lists,
// in order: text, JSON and verbose JSON.
func (suite *SubcommandTestSuite) searchedDrivers(cmd SearchCmd, base baseModel) (text, basic, verbose []string) {
	out := suite.runCmd(cmd.GetModelCustom(base))
	for _, path := range []string{"test-driver-1", "test-driver-2", "test-driver-only-pre", "test-driver-manifest-only", "test-driver-no-sig", "test-driver-invalid-manifest", "test-driver-docs-url"} {
		if regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(path) + `\s`).MatchString(out) {
			text = append(text, path)
		}
	}

	cmd.Json = true
	payload := func(out string) json.RawMessage {
		var env jsonschema.Envelope
		suite.Require().NoError(json.Unmarshal([]byte(out), &env), out)
		var res jsonschema.SearchResponse
		suite.Require().NoError(json.Unmarshal(env.Payload, &res))
		suite.Equal("[", string(res.Drivers[:1]), "drivers is a list, also when it is empty")
		return res.Drivers
	}
	var rows []jsonschema.SearchDriverBasic
	suite.Require().NoError(json.Unmarshal(payload(suite.runCmd(cmd.GetModelCustom(base))), &rows))
	for _, row := range rows {
		basic = append(basic, row.Driver)
	}
	cmd.Verbose = true
	var verboseRows []jsonschema.SearchDriverVerbose
	suite.Require().NoError(json.Unmarshal(payload(suite.runCmd(cmd.GetModelCustom(base))), &verboseRows))
	for _, row := range verboseRows {
		verbose = append(verbose, row.Driver)
	}
	slices.Sort(text)
	slices.Sort(basic)
	slices.Sort(verbose)
	return text, basic, verbose
}

// Every output of dbc search lists the same drivers.
func (suite *SubcommandTestSuite) TestSearchOutputsListTheSameDrivers() {
	check := func(name string, cmd SearchCmd, want ...string) {
		suite.Run(name, func() {
			text, basic, verbose := suite.searchedDrivers(cmd, testBaseModel())
			slices.Sort(want)
			suite.Equal(want, text, "text")
			suite.Equal(want, basic, "JSON")
			suite.Equal(want, verbose, "verbose JSON")
		})
	}
	only := regexp.MustCompile("only-pre")
	check("pre-releases hidden", SearchCmd{Pattern: only})
	check("pre-releases included", SearchCmd{Pattern: only, Pre: true}, "test-driver-only-pre")
	check("no match", SearchCmd{Pattern: regexp.MustCompile("no-such-driver")})

	suite.runCmd(InstallCmd{Driver: "test-driver-only-pre", Level: config.ConfigEnv, Pre: true}.GetModelCustom(testBaseModel()))
	check("installed pre-release", SearchCmd{Pattern: only}, "test-driver-only-pre")
	check("installed pre-release with --pre", SearchCmd{Pattern: only, Pre: true}, "test-driver-only-pre")
}

// A deprecated driver or a yanked version is marked, and neither adds nor
// removes a row.
func (suite *SubcommandTestSuite) TestSearchMarksRegistryStatus() {
	pattern := regexp.MustCompile("test-driver-[12]$")
	plain := testBaseModel()
	base := fetchedBaseModel(statusTestDrivers(hostileDeprecation, "1.0.0"))

	wantText, wantBasic, wantVerbose := suite.searchedDrivers(SearchCmd{Pattern: pattern}, plain)
	text, basic, verbose := suite.searchedDrivers(SearchCmd{Pattern: pattern}, base)
	suite.Equal(wantText, text)
	suite.Equal(wantBasic, basic)
	suite.Equal(wantVerbose, verbose)

	out := suite.runCmd(SearchCmd{Pattern: pattern}.GetModelCustom(base))
	line, _, _ := strings.Cut(out[strings.Index(out, "test-driver-1"):], "\n")
	suite.Contains(line, "[deprecated]")
	suite.NotContains(out[strings.Index(out, "test-driver-2"):], "[deprecated]")

	out = suite.runCmd(SearchCmd{Pattern: pattern, Verbose: true}.GetModelCustom(base))
	suite.Contains(out, "Deprecated: Use test-driver-2. [31m See https://example.com/moved")
	suite.Contains(out, "1.0.0 (yanked)")
	suite.NotContains(out, "\x1b[31m")
	suite.NotContains(out, "1.1.0 (yanked)")

	out = suite.runCmd(SearchCmd{Pattern: pattern, Json: true}.GetModelCustom(base))
	rows := payloadOf[struct {
		Drivers []jsonschema.SearchDriverBasic `json:"drivers"`
	}](suite, out, "search.results").Drivers
	suite.Require().Len(rows, 2)
	suite.True(rows[0].Deprecated)
	suite.False(rows[1].Deprecated)

	out = suite.runCmd(SearchCmd{Pattern: pattern, Json: true, Verbose: true}.GetModelCustom(base))
	verboseRows := payloadOf[struct {
		Drivers []jsonschema.SearchDriverVerbose `json:"drivers"`
	}](suite, out, "search.results").Drivers
	suite.Require().Len(verboseRows, 2)
	suite.Equal("Use test-driver-2. [31m See https://example.com/moved", verboseRows[0].DeprecationMessage)
	suite.Equal([]string{"1.0.0"}, verboseRows[0].YankedVersions)
	suite.Contains(verboseRows[0].AvailableVersions, "1.0.0", "a yanked version is still listed")
	suite.Empty(verboseRows[1].YankedVersions)
}
