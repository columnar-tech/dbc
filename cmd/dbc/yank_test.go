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
	"testing"

	"github.com/columnar-tech/dbc"
	"github.com/go-faster/yaml"
	"github.com/stretchr/testify/assert"
)

// yankedTestDrivers reads the test index with the given versions of
// test-driver-1 yanked. It changes the decoded records, so it depends neither
// on the line endings of the file nor on the order of its entries. A driver
// or version that the index does not have is a broken test, so it panics
// when the fixture is made.
func yankedTestDrivers(versions ...string) func() ([]dbc.Driver, error) {
	fetch := func() ([]dbc.Driver, error) {
		drivers, err := getTestDriverRegistry()
		if err != nil {
			return nil, err
		}
		drv, err := testIndexDriver(drivers, "test-driver-1")
		if err != nil {
			return nil, err
		}
		for _, version := range versions {
			if err := yankTestVersion(drv, version); err != nil {
				return nil, err
			}
		}
		return drivers, nil
	}
	if _, err := fetch(); err != nil {
		panic(err)
	}
	return fetch
}

// statusTestDrivers reads the test index with test-driver-1 deprecated in it
// when deprecation is not empty, using it as the message unless it is "-",
// and with the given versions of test-driver-1 yanked.
func statusTestDrivers(deprecation string, yanked ...string) func() ([]dbc.Driver, error) {
	return func() ([]dbc.Driver, error) {
		data, err := os.ReadFile("testdata/test_index.yaml")
		if err != nil {
			return nil, err
		}
		// test-driver-1 is the first driver, so the first record of each
		// version belongs to it.
		index := string(data)
		for _, version := range yanked {
			line := "      - version: v" + version + "\n"
			index = strings.Replace(index, line, line+"        yanked: true\n        yank_reason: Broken.\n", 1)
		}
		if deprecation != "" {
			line := "    path: test-driver-1\n"
			fields := "    deprecated: true\n"
			if deprecation != "-" {
				quoted, err := json.Marshal(deprecation)
				if err != nil {
					return nil, err
				}
				fields += "    deprecation_message: " + string(quoted) + "\n"
			}
			index = strings.Replace(index, line, line+fields, 1)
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

// testIndexDriver returns the only entry of drivers with path.
func testIndexDriver(drivers []dbc.Driver, path string) (*dbc.Driver, error) {
	var found *dbc.Driver
	for i := range drivers {
		if drivers[i].Path != path {
			continue
		}
		if found != nil {
			return nil, fmt.Errorf("the test index lists driver %s more than once", path)
		}
		found = &drivers[i]
	}
	if found == nil {
		return nil, fmt.Errorf("the test index has no driver %s", path)
	}
	return found, nil
}

// yankTestVersion marks every record of version in drv as yanked.
func yankTestVersion(drv *dbc.Driver, version string) error {
	found := false
	for i := range drv.PkgInfo {
		if v := drv.PkgInfo[i].Version; v != nil && v.String() == version {
			drv.PkgInfo[i].Yanked, drv.PkgInfo[i].YankReason = true, "Broken."
			found = true
		}
	}
	if !found {
		return fmt.Errorf("driver %s in the test index has no version %s", drv.Path, version)
	}
	return nil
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
	suite.Contains(out, "every version of driver test-driver-1 that matches the request is yanked; the newest is 1.1.0")
	suite.Contains(out, "to install it anyway, try: dbc install 'test-driver-1=1.1.0'")
	suite.driverIsNotInstalled("test-driver-1")
}

// Each command words how to request the yanked version in its own terms.
func (suite *SubcommandTestSuite) TestProjectEveryVersionYanked() {
	base := fetchedBaseModel(yankedTestDrivers("1.0.0", "1.1.0"))
	listPath := filepath.Join(suite.tempdir, "dbc.toml")

	suite.Require().NoError(os.WriteFile(listPath, []byte("[drivers]\n"), 0o644))
	out := suite.runCmdErr(AddCmd{Path: listPath, Driver: []string{"test-driver-1"}}.GetModelCustom(base))
	suite.Contains(out, "the newest is 1.1.0; to add it anyway, try: dbc add 'test-driver-1=1.1.0'")
	suite.NotContains(out, "driver list")

	suite.Require().NoError(os.WriteFile(listPath, []byte("[drivers]\n[drivers.test-driver-1]\n"), 0o644))
	out = suite.runCmdErr(LockCmd{Path: listPath}.GetModelCustom(base))
	suite.Contains(out, `the newest is 1.1.0; to use it anyway, set version = "=1.1.0" for driver test-driver-1 in the driver list`)
	suite.NoFileExists(filepath.Join(suite.tempdir, "dbc.lock"))
}

// The fixture fails instead of leaving the index unchanged.
func TestYankedTestDriversRequiresItsTargets(t *testing.T) {
	assert.PanicsWithError(t, "driver test-driver-1 in the test index has no version 9.9.9", func() {
		yankedTestDrivers("9.9.9")
	})
	drivers, err := yankedTestDrivers("1.1.0")()
	assert.NoError(t, err)
	drv, err := testIndexDriver(drivers, "test-driver-1")
	assert.NoError(t, err)
	for _, v := range drv.AllVersions() {
		assert.Equal(t, v.Version.String() == "1.1.0", v.Yanked, v.Version.String())
	}
	_, err = testIndexDriver(drivers, "no-such-driver")
	assert.EqualError(t, err, "the test index has no driver no-such-driver")
}
