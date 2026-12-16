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
	"strings"

	"github.com/columnar-tech/dbc"
	"github.com/go-faster/yaml"
)

// yankedTestDrivers reads the test index with the given versions of
// test-driver-1 yanked.
func yankedTestDrivers(versions ...string) func() ([]dbc.Driver, error) {
	return func() ([]dbc.Driver, error) {
		data, err := os.ReadFile("testdata/test_index.yaml")
		if err != nil {
			return nil, err
		}
		// test-driver-1 is the first driver, so the first record of each
		// version belongs to it.
		index := string(data)
		for _, version := range versions {
			line := "      - version: v" + version + "\n"
			index = strings.Replace(index, line, line+"        yanked: true\n        yank_reason: Broken.\n", 1)
		}
		var decoded struct {
			Drivers []dbc.Driver `yaml:"drivers"`
		}
		if err := yaml.Unmarshal([]byte(index), &decoded); err != nil {
			return nil, err
		}
		for i := range decoded.Drivers {
			decoded.Drivers[i].Registry = &testRegistry
		}
		return decoded.Drivers, nil
	}
}

func (suite *SubcommandTestSuite) TestInstallSkipsYankedVersion() {
	base := fetchedBaseModel(yankedTestDrivers("1.1.0"))
	out := suite.runCmd(InstallCmd{Driver: "test-driver-1", Level: suite.configLevel}.GetModelCustom(base))
	suite.Contains(out, "Installed test-driver-1 1.0.0")
	suite.driverIsInstalledWithVersion("test-driver-1", "1.0.0", true)
}

func (suite *SubcommandTestSuite) TestInstallExactYankedVersion() {
	base := fetchedBaseModel(yankedTestDrivers("1.1.0"))
	out := suite.runCmd(InstallCmd{Driver: "test-driver-1=1.1.0", Level: suite.configLevel}.GetModelCustom(base))
	suite.Contains(out, "Installed test-driver-1 1.1.0")
	suite.driverIsInstalledWithVersion("test-driver-1", "1.1.0", true)
}

func (suite *SubcommandTestSuite) TestInstallEveryVersionYanked() {
	base := fetchedBaseModel(yankedTestDrivers("1.0.0", "1.1.0"))
	out := suite.runCmdErr(InstallCmd{Driver: "test-driver-1", Level: suite.configLevel}.GetModelCustom(base))
	suite.Contains(out, "every version of driver test-driver-1 that matches the request is yanked")
	suite.Contains(out, "test-driver-1=1.1.0")
	suite.driverIsNotInstalled("test-driver-1")
}
