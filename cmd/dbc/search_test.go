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
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/config"
	"github.com/columnar-tech/dbc/internal/jsonschema"
)

func (suite *SubcommandTestSuite) TestSearchCmd() {
	m := SearchCmd{}.GetModelCustom(
		testBaseModel())
	suite.validateOutput("\r ",
		"test-driver-1                This is a test driver                                                                             \n"+
			"test-driver-2                This is another test driver                                                                       \n"+
			"test-driver-manifest-only    This is manifest-only driver                                                                      \n"+
			"test-driver-no-sig           Driver manifest missing Files.signature entry                                                     \n"+
			"test-driver-invalid-manifest This is test driver with an invalid manifest. See https://github.com/columnar-tech/dbc/issues/37. \n"+
			"test-driver-docs-url         This is manifest-only with its docs_url key set                                                   ", suite.runCmd(m))
}

func (suite *SubcommandTestSuite) TestSearchCmdWithInstalled() {
	m := InstallCmd{Driver: "test-driver-1", Level: config.ConfigEnv}.
		GetModelCustom(testBaseModel())
	suite.runCmd(m)

	m = SearchCmd{}.GetModelCustom(
		testBaseModel())
	suite.validateOutput("\r ",
		"test-driver-1                This is a test driver                                                                              [installed: env=>1.1.0]\n"+
			"test-driver-2                This is another test driver                                                                                               \n"+
			"test-driver-manifest-only    This is manifest-only driver                                                                                              \n"+
			"test-driver-no-sig           Driver manifest missing Files.signature entry                                                                             \n"+
			"test-driver-invalid-manifest This is test driver with an invalid manifest. See https://github.com/columnar-tech/dbc/issues/37.                         \n"+
			"test-driver-docs-url         This is manifest-only with its docs_url key set                                                                           ", suite.runCmd(m))
}

func (suite *SubcommandTestSuite) TestSearchCmdVerbose() {
	m := SearchCmd{Verbose: true}.GetModelCustom(
		testBaseModel())
	suite.validateOutput("\r ", "• test-driver-1\n   Title: Test Driver 1\n   "+
		"Description: This is a test driver\n   License: MIT\n   "+
		"Available Versions:\n    ├── 1.0.0\n    ╰── 1.1.0\n"+
		"• test-driver-2\n   Title: Test Driver 2\n   "+
		"Description: This is another test driver\n   License: Apache-2.0\n   "+
		"Available Versions:\n    ├── 2.0.0\n    ╰── 2.1.0\n"+
		"• test-driver-manifest-only\n   Title: Test Driver Manifest Only\n   "+
		"Description: This is manifest-only driver\n   License: Apache-2.0\n   "+
		"Available Versions:\n    ╰── 1.0.0\n"+
		"• test-driver-no-sig\n   Title: Test Driver No Signature\n   "+
		"Description: Driver manifest missing Files.signature entry\n   License: Apache-2.0\n   "+
		"Available Versions:\n    ╰── 1.1.0\n"+
		"• test-driver-invalid-manifest\n   Title: Test Driver Invalid Manifest\n   "+
		"Description: This is test driver with an invalid manifest. See https://github.com/columnar-tech/dbc/issues/37.\n   License: Apache-2.0\n   "+
		"Available Versions:\n    ╰── 1.0.0\n"+
		"• test-driver-docs-url\n   Title: Test Driver With Docs URL Set\n   "+
		"Description: This is manifest-only with its docs_url key set\n   License: Apache-2.0\n   "+
		"Available Versions:\n    ╰── 1.0.0", suite.runCmd(m))
}

func (suite *SubcommandTestSuite) TestSearchCmdVerboseWithInstalled() {
	m := InstallCmd{Driver: "test-driver-1", Level: config.ConfigEnv}.
		GetModelCustom(testBaseModel())
	suite.runCmd(m)

	m = SearchCmd{Verbose: true}.GetModelCustom(
		testBaseModel())
	suite.validateOutput("\r ", "• test-driver-1\n   Title: Test Driver 1\n   "+
		"Description: This is a test driver\n   License: MIT\n   "+
		"Installed Versions:\n    ╰── 1.1.0\n        ╰── env => "+filepath.Join(suite.tempdir)+
		"\n   Available Versions:\n    ├── 1.0.0\n    ╰── 1.1.0\n"+
		"• test-driver-2\n   Title: Test Driver 2\n   "+
		"Description: This is another test driver\n   License: Apache-2.0\n   "+
		"Available Versions:\n    ├── 2.0.0\n    ╰── 2.1.0\n"+
		"• test-driver-manifest-only\n"+
		"   Title: Test Driver Manifest Only\n"+
		"   Description: This is manifest-only driver\n"+
		"   License: Apache-2.0\n"+
		"   Available Versions:\n"+
		"    ╰── 1.0.0\n"+
		"• test-driver-no-sig\n"+
		"   Title: Test Driver No Signature\n"+
		"   Description: Driver manifest missing Files.signature entry\n"+
		"   License: Apache-2.0\n"+
		"   Available Versions:\n"+
		"    ╰── 1.1.0\n"+
		"• test-driver-invalid-manifest\n"+
		"   Title: Test Driver Invalid Manifest\n"+
		"   Description: This is test driver with an invalid manifest. See https://github.com/columnar-tech/dbc/issues/37.\n"+
		"   License: Apache-2.0\n"+
		"   Available Versions:\n"+
		"    ╰── 1.0.0\n"+
		"• test-driver-docs-url\n"+
		"   Title: Test Driver With Docs URL Set\n"+
		"   Description: This is manifest-only with its docs_url key set\n"+
		"   License: Apache-2.0\n"+
		"   Available Versions:\n"+
		"    ╰── 1.0.0", suite.runCmd(m))
}

func (suite *SubcommandTestSuite) TestSearchCmdWithMissingVersionInManifest() {
	// Install a driver
	m := InstallCmd{Driver: "test-driver-1", Level: config.ConfigEnv}.
		GetModelCustom(testBaseModel())
	suite.runCmd(m)

	// Corrupt the manifest by removing the version key
	manifestPath := filepath.Join(suite.tempdir, "test-driver-1.toml")
	manifestData, err := os.ReadFile(manifestPath)
	suite.Require().NoError(err, "should be able to read manifest file")

	// Remove the version line from the manifest
	lines := []string{}
	for line := range strings.SplitSeq(string(manifestData), "\n") {
		if !strings.HasPrefix(line, "version =") {
			lines = append(lines, line)
		}
	}
	corruptedManifest := strings.Join(lines, "\n")

	err = os.WriteFile(manifestPath, []byte(corruptedManifest), 0644)
	suite.Require().NoError(err, "should be able to write corrupted manifest")

	suite.Require().NotPanics(func() {
		m = SearchCmd{}.GetModelCustom(
			testBaseModel())
		suite.runCmd(m)
	}, "Search should not panic when manifest is missing version key")
}

func (suite *SubcommandTestSuite) TestSearchCmdWithPre() {
	m := SearchCmd{Pre: true}.GetModelCustom(
		testBaseModel())
	suite.validateOutput("\r ",
		"test-driver-1                This is a test driver                                                                             \n"+
			"test-driver-2                This is another test driver                                                                       \n"+
			"test-driver-only-pre         This driver only has prerelease versions                                                          \n"+
			"test-driver-manifest-only    This is manifest-only driver                                                                      \n"+
			"test-driver-no-sig           Driver manifest missing Files.signature entry                                                     \n"+
			"test-driver-invalid-manifest This is test driver with an invalid manifest. See https://github.com/columnar-tech/dbc/issues/37. \n"+
			"test-driver-docs-url         This is manifest-only with its docs_url key set                                                   ", suite.runCmd(m))
}

func (suite *SubcommandTestSuite) TestSearchCmdVerboseWithPre() {
	m := SearchCmd{Verbose: true, Pre: true}.GetModelCustom(
		testBaseModel())
	suite.validateOutput("\r ", "• test-driver-1\n   Title: Test Driver 1\n   "+
		"Description: This is a test driver\n   License: MIT\n   "+
		"Available Versions:\n    ├── 1.0.0\n    ╰── 1.1.0\n"+
		"• test-driver-2\n   Title: Test Driver 2\n   "+
		"Description: This is another test driver\n   License: Apache-2.0\n   "+
		"Available Versions:\n    ├── 2.0.0\n    ├── 2.1.0-beta.1\n    ╰── 2.1.0\n"+
		"• test-driver-only-pre\n   Title: Test Driver Only Prerelease\n   "+
		"Description: This driver only has prerelease versions\n   License: MIT\n   "+
		"Available Versions:\n    ╰── 0.9.0-alpha.1\n"+
		"• test-driver-manifest-only\n   Title: Test Driver Manifest Only\n   "+
		"Description: This is manifest-only driver\n   License: Apache-2.0\n   "+
		"Available Versions:\n    ╰── 1.0.0\n"+
		"• test-driver-no-sig\n   Title: Test Driver No Signature\n   "+
		"Description: Driver manifest missing Files.signature entry\n   License: Apache-2.0\n   "+
		"Available Versions:\n    ╰── 1.1.0\n"+
		"• test-driver-invalid-manifest\n   Title: Test Driver Invalid Manifest\n   "+
		"Description: This is test driver with an invalid manifest. See https://github.com/columnar-tech/dbc/issues/37.\n   License: Apache-2.0\n   "+
		"Available Versions:\n    ╰── 1.0.0\n"+
		"• test-driver-docs-url\n   Title: Test Driver With Docs URL Set\n   "+
		"Description: This is manifest-only with its docs_url key set\n   License: Apache-2.0\n   "+
		"Available Versions:\n    ╰── 1.0.0", suite.runCmd(m))
}

func (suite *SubcommandTestSuite) TestSearchCmdWithInstalledPre() {
	m := InstallCmd{Driver: "test-driver-only-pre", Level: config.ConfigEnv, Pre: true}.
		GetModelCustom(testBaseModel())
	suite.runCmd(m)

	m = SearchCmd{}.GetModelCustom(
		testBaseModel())
	suite.validateOutput("\r ",
		"test-driver-1                This is a test driver                                                                                                             \n"+
			"test-driver-2                This is another test driver                                                                                                       \n"+
			"test-driver-only-pre         This driver only has prerelease versions                                                           [installed: env=>0.9.0-alpha.1]\n"+
			"test-driver-manifest-only    This is manifest-only driver                                                                                                      \n"+
			"test-driver-no-sig           Driver manifest missing Files.signature entry                                                                                     \n"+
			"test-driver-invalid-manifest This is test driver with an invalid manifest. See https://github.com/columnar-tech/dbc/issues/37.                                 \n"+
			"test-driver-docs-url         This is manifest-only with its docs_url key set                                                                                   ", suite.runCmd(m))
}

func (suite *SubcommandTestSuite) TestSearchCmdVerboseWithInstalledPre() {
	searchModel := SearchCmd{Verbose: true}.GetModelCustom(
		testBaseModel())
	before := suite.runCmd(searchModel)
	suite.NotContains(before, "test-driver-only-pre")

	m := InstallCmd{Driver: "test-driver-only-pre", Level: config.ConfigEnv, Pre: true}.
		GetModelCustom(testBaseModel())
	suite.runCmd(m)

	searchModel = SearchCmd{Verbose: true}.GetModelCustom(
		testBaseModel())
	after := suite.runCmd(searchModel)

	suite.Contains(after, "test-driver-only-pre")
	suite.Contains(after, "Test Driver Only Prerelease")
	suite.Contains(after, "Installed Versions:")
	suite.Contains(after, "0.9.0-alpha.1")
	suite.Contains(after, "test-driver-1")
	suite.Contains(after, "test-driver-2")
}

func (suite *SubcommandTestSuite) TestSearchCmdNonVerboseWithInstalledPre() {
	searchModel := SearchCmd{}.GetModelCustom(
		testBaseModel())
	before := suite.runCmd(searchModel)
	suite.NotContains(before, "test-driver-only-pre")

	m := InstallCmd{Driver: "test-driver-only-pre", Level: config.ConfigEnv, Pre: true}.
		GetModelCustom(testBaseModel())
	suite.runCmd(m)

	searchModel = SearchCmd{}.GetModelCustom(
		testBaseModel())
	after := suite.runCmd(searchModel)

	suite.Contains(after, "test-driver-only-pre")
	suite.Contains(after, "[installed: env=>0.9.0-alpha.1]")
	suite.Contains(after, "test-driver-1")
	suite.Contains(after, "test-driver-2")
}

func (suite *SubcommandTestSuite) TestSearchCmdWithInstalledPreJSON() {
	searchModel := SearchCmd{Json: true}.GetModelCustom(
		testBaseModel())
	before := suite.runCmd(searchModel)
	suite.NotContains(before, `"test-driver-only-pre"`)

	m := InstallCmd{Driver: "test-driver-only-pre", Level: config.ConfigEnv, Pre: true}.
		GetModelCustom(testBaseModel())
	suite.runCmd(m)

	searchModel = SearchCmd{Json: true}.GetModelCustom(
		testBaseModel())
	after := suite.runCmd(searchModel)

	suite.Contains(after, `"test-driver-only-pre"`)
	suite.Contains(after, `"installed"`)
	suite.Contains(after, `0.9.0-alpha.1`)
	suite.Contains(after, `"test-driver-1"`)
	suite.Contains(after, `"test-driver-2"`)
}

func (suite *SubcommandTestSuite) TestSearchCmdPartialRegistryFailure() {
	// Test that search command handles partial registry failure gracefully
	// (one registry succeeds, another fails - returns both drivers and error)
	partialFailingRegistry := func() ([]dbc.Driver, error) {
		// Get drivers from the test registry (simulating one successful registry)
		drivers, _ := getTestDriverRegistry()
		// But also return an error (simulating another registry that failed)
		return drivers, fmt.Errorf("registry https://backup-registry.example.com: failed to fetch driver registry: connection timeout")
	}

	// The search should succeed and display a warning about the failed registry
	m := SearchCmd{}.GetModelCustom(
		baseModel{getDriverRegistry: testIndexFetcher(partialFailingRegistry), downloadPkg: downloadTestPkg})
	out := suite.runCmd(m)

	// Should show warning about registry failure
	suite.Contains(out, "Warning:")
	suite.Contains(out, "Some driver registries were unavailable")
	suite.Contains(out, "failed to fetch driver registry")
	suite.Contains(out, "connection timeout")

	// Should still display drivers from the successful registry
	suite.Contains(out, "test-driver-1")
	suite.Contains(out, "test-driver-2")
}

func (suite *SubcommandTestSuite) TestSearchCmdCompleteRegistryFailure() {
	// Test that search command handles complete registry failure (no drivers returned)
	completeFailingRegistry := func() ([]dbc.Driver, error) {
		return nil, fmt.Errorf("registry https://main-registry.example.com: DNS resolution failed")
	}

	m := SearchCmd{}.GetModelCustom(
		baseModel{getDriverRegistry: testIndexFetcher(completeFailingRegistry), downloadPkg: downloadTestPkg})
	out := suite.runCmdErr(m)

	// Should show the error
	suite.Contains(out, "DNS resolution failed")
	// Should NOT show the warning when no drivers are available
	suite.NotContains(out, "Warning:")
	suite.NotContains(out, "Some driver registries were unavailable")
}

func (suite *SubcommandTestSuite) TestSearchCmdPartialRegistryFailureJSON() {
	// Test that JSON search output includes warning about partial registry failure
	partialFailingRegistry := func() ([]dbc.Driver, error) {
		drivers, _ := getTestDriverRegistry()
		return drivers, fmt.Errorf("registry https://backup-registry.example.com: connection timeout")
	}

	m := SearchCmd{Json: true}.GetModelCustom(
		baseModel{getDriverRegistry: testIndexFetcher(partialFailingRegistry), downloadPkg: downloadTestPkg})
	out := suite.runCmd(m)

	// JSON output should include the warning field
	suite.Contains(out, `"warning"`)
	suite.Contains(out, "connection timeout")
	// Should still have drivers
	suite.Contains(out, `"drivers"`)
	suite.Contains(out, "test-driver-1")
}

func (suite *SubcommandTestSuite) TestSearchCmdRegistryTagAlignment() {
	privateRegistry := &dbc.Registry{
		Name:    "private",
		BaseURL: must(url.Parse("https://test-private-registry.example.com")),
	}

	registryWithTags := func() ([]dbc.Driver, error) {
		drivers, err := getTestDriverRegistry()
		if err != nil {
			return nil, err
		}
		for i := range drivers {
			if drivers[i].Path == "test-driver-1" || drivers[i].Path == "test-driver-2" {
				drivers[i].Registry = privateRegistry
			}
		}
		return drivers, nil
	}

	m := SearchCmd{}.GetModelCustom(
		baseModel{getDriverRegistry: testIndexFetcher(registryWithTags), downloadPkg: downloadTestPkg})
	out := suite.runCmd(m)

	suite.Contains(out, "[private]")

	lines := strings.Split(out, "\n")
	var privateColumns []int
	for _, line := range lines {
		idx := strings.Index(line, "[private]")
		if idx >= 0 {
			privateColumns = append(privateColumns, idx)
		}
	}
	suite.Require().Len(privateColumns, 2, "expected exactly 2 [private] tags")
	suite.Equal(privateColumns[0], privateColumns[1], "[private] tags should be at the same column")
}

func (suite *SubcommandTestSuite) TestSearchCmdRegistryNameTruncation() {
	longNameRegistry := &dbc.Registry{
		Name:    "my-very-long-registry-name",
		BaseURL: must(url.Parse("https://test-private-registry.example.com")),
	}

	registryWithLongName := func() ([]dbc.Driver, error) {
		drivers, err := getTestDriverRegistry()
		if err != nil {
			return nil, err
		}
		for i := range drivers {
			if drivers[i].Path == "test-driver-1" {
				drivers[i].Registry = longNameRegistry
			}
		}
		return drivers, nil
	}

	m := SearchCmd{}.GetModelCustom(
		baseModel{getDriverRegistry: testIndexFetcher(registryWithLongName), downloadPkg: downloadTestPkg})
	out := suite.runCmd(m)

	suite.Contains(out, "[my-very...]")
	suite.NotContains(out, "[my-very-long-registry-name]")
}

func (suite *SubcommandTestSuite) TestSearch_JSON() {
	m := SearchCmd{Json: true}.GetModelCustom(
		baseModel{getDriverRegistry: testIndexFetcher(getTestDriverRegistry), downloadPkg: downloadTestPkg})
	out := suite.runCmd(m)

	var env jsonschema.Envelope
	suite.Require().NoError(json.Unmarshal([]byte(out), &env), "output must be valid JSON: %s", out)
	suite.Equal(1, env.SchemaVersion)
	suite.Equal("search.results", env.Kind)

	var result struct {
		Drivers []jsonschema.SearchDriverBasic `json:"drivers"`
		Warning string                         `json:"warning,omitempty"`
	}
	suite.Require().NoError(json.Unmarshal(env.Payload, &result))
	suite.NotEmpty(result.Drivers)
	suite.Equal("test-driver-1", result.Drivers[0].Driver)
}

func (suite *SubcommandTestSuite) TestSearch_JSON_Verbose() {
	m := SearchCmd{Json: true, Verbose: true}.GetModelCustom(
		baseModel{getDriverRegistry: testIndexFetcher(getTestDriverRegistry), downloadPkg: downloadTestPkg})
	out := suite.runCmd(m)

	var env jsonschema.Envelope
	suite.Require().NoError(json.Unmarshal([]byte(out), &env), "output must be valid JSON: %s", out)
	suite.Equal(1, env.SchemaVersion)
	suite.Equal("search.results", env.Kind)

	var result struct {
		Drivers []jsonschema.SearchDriverVerbose `json:"drivers"`
		Warning string                           `json:"warning,omitempty"`
	}
	suite.Require().NoError(json.Unmarshal(env.Payload, &result))
	suite.NotEmpty(result.Drivers)
	suite.Equal("test-driver-1", result.Drivers[0].Driver)
	suite.NotEmpty(result.Drivers[0].License)
}

func (suite *SubcommandTestSuite) TestSearch_JSON_CompleteRegistryFailure() {
	completeFailingRegistry := func() ([]dbc.Driver, error) {
		return nil, fmt.Errorf("registry unreachable")
	}
	m := SearchCmd{Json: true}.GetModelCustom(
		baseModel{getDriverRegistry: testIndexFetcher(completeFailingRegistry), downloadPkg: downloadTestPkg})
	out := suite.runCmdErr(m)
	suite.assertJSONErrorEnvelope(out, "search_failed")
}

func (suite *SubcommandTestSuite) TestSearchNoDriversEmptyRegistry() {
	emptyRegistry := func() ([]dbc.Driver, error) { return nil, nil }
	m := SearchCmd{}.GetModelCustom(
		baseModel{getDriverRegistry: testIndexFetcher(emptyRegistry), downloadPkg: downloadTestPkg})
	out := suite.runCmd(m)
	suite.Equal("No drivers found.", out)
}

func (suite *SubcommandTestSuite) TestSearchNoDriversPatternNotFound() {
	m := SearchCmd{Pattern: regexp.MustCompile("no-such-driver")}.GetModelCustom(testBaseModel())
	out := suite.runCmd(m)
	suite.Equal("No drivers matched your pattern `no-such-driver`.", out)
}

func (suite *SubcommandTestSuite) TestSearchOnlyPreReleaseDriversFound() {
	m := SearchCmd{Pattern: regexp.MustCompile("only-pre")}.GetModelCustom(testBaseModel())
	out := suite.runCmd(m)
	suite.Equal("Only one or more pre-release drivers matched your pattern `only-pre`. To include them, use: dbc search --pre only-pre", out)
}

func (suite *SubcommandTestSuite) TestSearchOnlyPreReleaseDriversFoundNoPattern() {
	onlyPre := func() ([]dbc.Driver, error) {
		drivers, err := getTestDriverRegistry()
		if err != nil {
			return nil, err
		}
		return slices.DeleteFunc(drivers, func(d dbc.Driver) bool { return d.Path != "test-driver-only-pre" }), nil
	}
	m := SearchCmd{}.GetModelCustom(baseModel{getDriverRegistry: onlyPre, downloadPkg: downloadTestPkg})
	out := suite.runCmd(m)
	suite.Equal("Only pre-release drivers were found. To include them, use: dbc search --pre", out)
}
