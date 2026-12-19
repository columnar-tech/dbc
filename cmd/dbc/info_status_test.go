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
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/config"
	"github.com/columnar-tech/dbc/internal/jsonschema"
)

// errorLine is the error of a failed command's output, without the line
// breaks and padding of the terminal.
func errorLine(out string) string {
	_, msg, _ := strings.Cut(out, "Error: ")
	return strings.Join(strings.Fields(msg), " ")
}

// testRegistryDrivers decodes index as the index of the test registry.
func testRegistryDrivers(index string) func() ([]dbc.Driver, error) {
	return func() ([]dbc.Driver, error) {
		drivers, err := decodeTestIndex(index)
		for i := range drivers {
			drivers[i].Registry = &testRegistry
		}
		return drivers, err
	}
}

// dbc info shows what dbc install would install, not the newest record.
func (suite *SubcommandTestSuite) TestInfoShowsTheSelectedVersion() {
	base := fetchedBaseModel(yankedTestDrivers("1.1.0"))
	out := suite.runCmd(InfoCmd{Driver: "test-driver-1"}.GetModelCustom(base))
	suite.Contains(out, "Version: 1.0.0\n")

	out = suite.runCmd(InfoCmd{Driver: "test-driver-1", Json: true}.GetModelCustom(base))
	info := payloadOf[jsonschema.DriverInfo](suite, out, "driver.info")
	suite.Equal("1.0.0", info.Version)
	suite.Equal("https://registry.columnar.tech", info.RegistryURL)
	suite.Empty(info.Notices)

	// The packages are those of the selected version.
	base = fetchedBaseModel(testRegistryDrivers(fmt.Sprintf(`drivers:
  - path: test-driver-1
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: %s
            url: a.tar.gz
          - platform: %s
            url: b.tar.gz
      - version: v1.1.0
        packages:
          - platform: %s
            url: c.tar.gz
      - version: v2.0.0-beta.1
        packages:
          - platform: %s
            url: d.tar.gz
`, config.PlatformTuple(), otherTarget, otherTarget, config.PlatformTuple())))
	out = suite.runCmd(InfoCmd{Driver: "test-driver-1", Json: true}.GetModelCustom(base))
	info = payloadOf[jsonschema.DriverInfo](suite, out, "driver.info")
	suite.Equal("1.0.0", info.Version)
	suite.Equal([]string{config.PlatformTuple(), otherTarget}, info.Packages)
}

func (suite *SubcommandTestSuite) TestInfoReportsDeprecation() {
	base := fetchedBaseModel(statusTestDrivers(hostileDeprecation))
	var out string
	stderr := captureStderr(suite, func() {
		out = suite.runCmd(InfoCmd{Driver: "test-driver-1", Json: true}.GetModelCustom(base))
	})
	info := payloadOf[jsonschema.DriverInfo](suite, out, "driver.info")
	suite.Equal([]jsonschema.Notice{{Code: noticeDriverDeprecated, Message: wantDeprecation,
		RegistryMessage: strings.TrimPrefix(wantDeprecation, "driver test-driver-1 is deprecated in registry https://registry.columnar.tech: ")}}, info.Notices)
	suite.Contains(stderr, "warning: driver test-driver-1 is deprecated")
	suite.NotContains(stderr, "\x1b")
}

// dbc info fails where dbc install fails to select a version, with the same
// error and hints, except that a missing build for this platform names the
// platforms that the matching versions are published for.
func (suite *SubcommandTestSuite) TestInfoFailsAsInstall() {
	host := config.PlatformTuple()
	for name, tc := range map[string]struct {
		index string
		// hint ends both errors, and infoHint ends only the dbc info error.
		hint, infoHint string
		// retry is the dbc info that the hint suggests, which succeeds.
		retry *InfoCmd
	}{
		"two records of the newest version": {index: fmt.Sprintf(`drivers:
  - path: test-driver-1
    pkginfo:
      - version: v1.2.3+a
        packages:
          - platform: %[1]s
            url: a.tar.gz
      - version: v1.2.3+b
        packages:
          - platform: %[1]s
            url: b.tar.gz
`, host)},
		"no build for this platform": {index: fmt.Sprintf(`drivers:
  - path: test-driver-1
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: %[1]s
            url: a.tar.gz
      - version: v0.9.0
        packages:
          - platform: %[2]s
            url: a.tar.gz
`, otherTarget, "plan9_arm64"), infoHint: "; matching versions of driver test-driver-1 are published for " + strings.Join(slices.Sorted(slices.Values([]string{otherTarget, "plan9_arm64"})), ", ")},
		"every version yanked": {index: fmt.Sprintf(`drivers:
  - path: test-driver-1
    pkginfo:
      - version: v1.0.0
        yanked: true
        packages:
          - platform: %s
            url: a.tar.gz
`, host),
			hint:  "; to use it anyway, request it exactly: 'test-driver-1=1.0.0'",
			retry: &InfoCmd{Driver: "test-driver-1=1.0.0"}},
		"package URL that is not HTTP": {index: fmt.Sprintf(`drivers:
  - path: test-driver-1
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: %s
            url: ftp://files.test/a.tar.gz
`, host)},
		"malformed hash": {index: fmt.Sprintf(`drivers:
  - path: test-driver-1
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: %s
            url: a.tar.gz
            hash: sha256:zz
`, host)},
		"only pre-releases": {index: fmt.Sprintf(`drivers:
  - path: test-driver-1
    pkginfo:
      - version: v1.0.0-beta.1
        packages:
          - platform: %s
            url: a.tar.gz
`, host),
			hint:  "; use --pre to allow pre-release versions",
			retry: &InfoCmd{Driver: "test-driver-1", Pre: true}},
	} {
		suite.Run(name, func() {
			base := fetchedBaseModel(testRegistryDrivers(tc.index))
			info := errorLine(suite.runCmdErr(InfoCmd{Driver: "test-driver-1"}.GetModelCustom(base)))
			install := errorLine(suite.runCmdErr(InstallCmd{Driver: "test-driver-1", Level: suite.configLevel}.GetModelCustom(base)))
			suite.NotEmpty(info)
			suite.Require().True(strings.HasSuffix(install, tc.hint), install)
			suite.Equal(install+tc.infoHint, info)
			if tc.retry != nil {
				suite.runCmd(tc.retry.GetModelCustom(base))
			}
		})
	}
}

// A version constraint and --pre select as they do for dbc install, and an
// exact request for a yanked version shows it with a warning.
func (suite *SubcommandTestSuite) TestInfoTakesInstallArguments() {
	base := fetchedBaseModel(testRegistryDrivers(fmt.Sprintf(`drivers:
  - path: test-driver-1
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: %[1]s
            url: a.tar.gz
      - version: v1.1.0
        yanked: true
        yank_reason: Broken.
        packages:
          - platform: %[1]s
            url: b.tar.gz
      - version: v2.0.0-beta.1
        packages:
          - platform: %[1]s
            url: c.tar.gz
`, config.PlatformTuple())))
	for _, tc := range []struct {
		cmd     InfoCmd
		version string
	}{
		{InfoCmd{Driver: "test-driver-1"}, "1.0.0"},
		{InfoCmd{Driver: "test-driver-1<1.1"}, "1.0.0"},
		{InfoCmd{Driver: "test-driver-1", Pre: true}, "2.0.0-beta.1"},
		{InfoCmd{Driver: "test-driver-1=1.1.0"}, "1.1.0"},
	} {
		tc.cmd.Json = true
		var out string
		stderr := captureStderr(suite, func() {
			out = suite.runCmd(tc.cmd.GetModelCustom(base))
		})
		info := payloadOf[jsonschema.DriverInfo](suite, out, "driver.info")
		suite.Equal(tc.version, info.Version, "%+v", tc.cmd)
		suite.Equal("test-driver-1", info.Driver)
		if tc.version == "1.1.0" {
			suite.Require().Len(info.Notices, 1)
			suite.Equal(noticeVersionYanked, info.Notices[0].Code)
			suite.Equal("Broken.", info.Notices[0].RegistryMessage)
			suite.Contains(stderr, "warning: version 1.1.0 of driver test-driver-1 is yanked")
		} else {
			suite.Empty(info.Notices)
		}
	}
}

// Invalid package metadata stops dbc info before it reports the registry's
// notices, as it stops dbc install.
func (suite *SubcommandTestSuite) TestInfoChecksThePackageFirst() {
	base := fetchedBaseModel(testRegistryDrivers(fmt.Sprintf(`drivers:
  - path: test-driver-1
    deprecated: true
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: %s
            url: ftp://files.test/a.tar.gz
`, config.PlatformTuple())))
	var out string
	stderr := captureStderr(suite, func() {
		out = suite.runCmdErr(InfoCmd{Driver: "test-driver-1"}.GetModelCustom(base))
	})
	suite.Contains(out, "invalid package URL")
	suite.NotContains(stderr, "deprecated")
}

// A registry's name can come from its index, so dbc info and dbc search show
// it as they show the index's other text.
func (suite *SubcommandTestSuite) TestRegistryNameIsCleaned() {
	named := testRegistry
	named.Name = "évil\x1b[31m\nname https://user:secret@x.test/"
	base := fetchedBaseModel(func() ([]dbc.Driver, error) {
		drivers, err := getTestDriverRegistry()
		for i := range drivers {
			drivers[i].Registry = &named
		}
		return drivers, err
	})
	const label = "évil [31m name https://x.test/"

	info := suite.runCmd(InfoCmd{Driver: "test-driver-1"}.GetModelCustom(base))
	suite.Contains(info, "Registry: "+label+" (https://registry.columnar.tech)\n")

	pattern := regexp.MustCompile("test-driver-1$")
	text := suite.runCmd(SearchCmd{Pattern: pattern}.GetModelCustom(base))
	verbose := suite.runCmd(SearchCmd{Pattern: pattern, Verbose: true}.GetModelCustom(base))
	for _, out := range []string{text, verbose} {
		suite.Contains(out, "[évil [3...]", "the tag is shortened by characters")
	}
	basic := suite.runCmd(SearchCmd{Pattern: pattern, Json: true}.GetModelCustom(base))
	verboseJSON := suite.runCmd(SearchCmd{Pattern: pattern, Json: true, Verbose: true}.GetModelCustom(base))
	for _, out := range []string{basic, verboseJSON} {
		suite.Contains(out, `"registry":"`+label+`"`)
	}
	for _, out := range []string{info, text, verbose, basic, verboseJSON} {
		suite.NotContains(out, "secret")
		suite.NotContains(out, "\x1b[31m")
		suite.NotContains(out, `\u001b`)
	}
}

// The platforms named for a missing build are those of the versions that
// the request can select, so a yanked version counts only when named.
func (suite *SubcommandTestSuite) TestInfoNamesPlatformsOfMatchingVersions() {
	base := fetchedBaseModel(testRegistryDrivers(fmt.Sprintf(`drivers:
  - path: test-driver-1
    pkginfo:
      - version: v2.0.0-beta.1
        packages:
          - platform: %[1]s
            url: a.tar.gz
      - version: v1.0.0
        packages:
          - platform: %[2]s
            url: a.tar.gz
      - version: v0.9.0
        packages:
          - platform: %[3]s
            url: a.tar.gz
      - version: v0.8.0
        yanked: true
        packages:
          - platform: %[4]s
            url: a.tar.gz
`, "plan9_386", otherTarget, "plan9_arm64", "plan9_amd64")))
	for driver, want := range map[string]string{
		"test-driver-1":       strings.Join(slices.Sorted(slices.Values([]string{otherTarget, "plan9_arm64"})), ", "),
		"test-driver-1>=1":    otherTarget,
		"test-driver-1=0.8.0": "plan9_amd64",
	} {
		err := errorLine(suite.runCmdErr(InfoCmd{Driver: driver}.GetModelCustom(base)))
		suite.True(strings.HasSuffix(err, "; matching versions of driver test-driver-1 are published for "+want), err)
	}
}
