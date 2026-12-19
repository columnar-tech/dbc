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
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/internal/jsonschema"
	"github.com/pelletier/go-toml/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	firstRegistryURL  = "https://first.example.com"
	secondRegistryURL = "https://second.example.com"
)

// twoRegistries serves the test index from two registries. The first, which
// has priority, has only version 1.0.0 of test-driver-1; the second has all
// versions. merged counts fetches of the merged index, and fetched those of
// each registry on its own, by URL.
type twoRegistries struct {
	first, second dbc.Registry
	merged        int
	fetched       map[string]int
	failSecond    bool
}

func newTwoRegistries() *twoRegistries {
	return &twoRegistries{
		first:  dbc.Registry{BaseURL: must(url.Parse(firstRegistryURL))},
		second: dbc.Registry{BaseURL: must(url.Parse(secondRegistryURL))},
	}
}

func (r *twoRegistries) index(reg *dbc.Registry, onlyFirstVersion bool) ([]dbc.Driver, error) {
	drivers, err := getTestDriverRegistry()
	if err != nil {
		return nil, err
	}
	for i := range drivers {
		drivers[i].Registry = reg
		if onlyFirstVersion && drivers[i].Path == "test-driver-1" {
			drivers[i].PkgInfo = drivers[i].PkgInfo[:1]
		}
	}
	return drivers, nil
}

func (r *twoRegistries) base() baseModel {
	return baseModel{
		downloadPkg: downloadTestPkg,
		getDriverRegistry: testIndexFetcher(func() ([]dbc.Driver, error) {
			r.merged++
			first, err := r.index(&r.first, true)
			if err != nil {
				return nil, err
			}
			second, err := r.index(&r.second, false)
			if err != nil {
				return nil, err
			}
			return append(first, second...), nil
		}),
		getRegistries: func() ([]dbc.Registry, error) { return []dbc.Registry{r.first, r.second}, nil },
		getRegistryIndex: testSingleIndexFetcher(func(reg dbc.Registry) ([]dbc.Driver, error) {
			if r.fetched == nil {
				r.fetched = map[string]int{}
			}
			r.fetched[reg.BaseURL.String()]++
			switch reg.BaseURL.String() {
			case firstRegistryURL:
				return r.index(&r.first, true)
			case secondRegistryURL:
				if r.failSecond {
					return nil, errors.New("second registry is down")
				}
				return r.index(&r.second, false)
			}
			return nil, errors.New("unexpected registry " + reg.BaseURL.String())
		}),
	}
}

func (suite *SubcommandTestSuite) writeList(content string) string {
	p := filepath.Join(suite.tempdir, "dbc.toml")
	suite.Require().NoError(os.WriteFile(p, []byte(content), 0o644))
	return p
}

const secondByName = "[[registries]]\nurl = '" + secondRegistryURL + "'\nname = 'second'\n\n"

func (suite *SubcommandTestSuite) TestSyncResolvesFromTheSourceRegistryOnly() {
	for name, source := range map[string]string{
		"name": "{ type = 'registry', name = 'second' }",
		"url":  "{ type = 'registry', url = '" + secondRegistryURL + "/' }",
	} {
		suite.Run(name, func() {
			regs := newTwoRegistries()
			listPath := suite.writeList(secondByName + "[drivers]\n[drivers.test-driver-1]\nsource = " + source + "\n")
			suite.runCmd(SyncCmd{Path: listPath, Level: suite.configLevel, Json: true}.GetModelCustom(regs.base()))

			// Without a source the first registry would win with 1.0.0.
			suite.driverIsInstalledWithVersion("test-driver-1", "1.1.0", true)
			lock := suite.readV2Lock()
			suite.Require().Len(lock.Drivers, 1)
			suite.Equal(secondRegistryURL, lock.Drivers[0].Source.URL)
			suite.Zero(regs.fetched[firstRegistryURL], "a driver with a source must not search other registries")
			suite.Require().NoError(os.Remove(suite.lockPath()))
		})
	}
}

func (suite *SubcommandTestSuite) TestSyncSourceDoesNotFallBack() {
	regs := newTwoRegistries()
	listPath := suite.writeList("[drivers]\n[drivers.test-driver-1]\nversion = '>=1.1'\nsource = { type = 'registry', url = '" + firstRegistryURL + "' }\n")
	out := suite.runCmdErr(SyncCmd{Path: listPath, Level: suite.configLevel}.GetModelCustom(regs.base()))
	suite.Contains(out, "registry "+firstRegistryURL)
	suite.NoFileExists(suite.lockPath())

	listPath = suite.writeList("[drivers]\n[drivers.test-driver-3]\nsource = { type = 'registry', url = '" + firstRegistryURL + "' }\n")
	out = suite.runCmdErr(SyncCmd{Path: listPath, Level: suite.configLevel}.GetModelCustom(regs.base()))
	suite.Contains(out, "driver test-driver-3 is not in registry "+firstRegistryURL)
}

func (suite *SubcommandTestSuite) TestSyncSourceIndexFailureIsAnError() {
	regs := newTwoRegistries()
	regs.failSecond = true
	listPath := suite.writeList("[drivers]\n[drivers.test-driver-1]\nsource = { type = 'registry', url = '" + secondRegistryURL + "' }\n")
	out := suite.runCmdErr(SyncCmd{Path: listPath, Level: suite.configLevel}.GetModelCustom(regs.base()))
	suite.Contains(out, "could not fetch the index of registry "+secondRegistryURL)
	suite.Contains(out, "second registry is down")
	suite.Zero(regs.fetched[firstRegistryURL])
}

func (suite *SubcommandTestSuite) TestSyncStopsWhenTheSourceNoLongerMatchesTheLock() {
	regs := newTwoRegistries()
	listPath := suite.writeList(secondByName + "[drivers]\n[drivers.test-driver-1]\nsource = { type = 'registry', name = 'second' }\n")
	suite.runCmd(LockCmd{Path: listPath}.GetModelCustom(regs.base()))
	suite.Equal(secondRegistryURL, suite.readV2Lock().Drivers[0].Source.URL)

	// The same registry by URL instead of by name reuses the lock.
	suite.writeList(secondByName + "[drivers]\n[drivers.test-driver-1]\nsource = { type = 'registry', url = '" + secondRegistryURL + "' }\n")
	suite.runCmd(SyncCmd{Path: listPath, Level: suite.configLevel, Json: true}.GetModelCustom(regs.base()))
	suite.driverIsInstalledWithVersion("test-driver-1", "1.1.0", true)

	// Another registry needs dbc lock.
	suite.writeList(secondByName + "[drivers]\n[drivers.test-driver-1]\nsource = { type = 'registry', url = '" + firstRegistryURL + "' }\n")
	out := suite.runCmdErr(SyncCmd{Path: listPath, Level: suite.configLevel}.GetModelCustom(regs.base()))
	suite.Contains(out, "run `dbc lock`")
	suite.Equal(secondRegistryURL, suite.readV2Lock().Drivers[0].Source.URL)

	suite.runCmd(LockCmd{Path: listPath}.GetModelCustom(regs.base()))
	lock := suite.readV2Lock()
	suite.Equal(firstRegistryURL, lock.Drivers[0].Source.URL)
	suite.Equal("1.0.0", lock.Drivers[0].Version)

	// Without a source the lock entry is replayed from where it was locked.
	suite.writeList("[drivers]\n[drivers.test-driver-1]\n")
	suite.runCmd(SyncCmd{Path: listPath, Level: suite.configLevel, Json: true}.GetModelCustom(regs.base()))
	suite.Equal(firstRegistryURL, suite.readV2Lock().Drivers[0].Source.URL)
}

func (suite *SubcommandTestSuite) TestSyncRejectsInvalidSources() {
	query := "https://second.example.com?tenant=a"
	for name, tc := range map[string]struct{ list, want string }{
		"name and url":  {secondByName + "[drivers.test-driver-1]\nsource = { type = 'registry', name = 'second', url = '" + secondRegistryURL + "' }\n", "either name or url, not both"},
		"neither":       {"[drivers.test-driver-1]\nsource = { type = 'registry' }\n", "must have name or url"},
		"unknown type":  {"[drivers.test-driver-1]\nsource = { type = 'packslip', url = 'https://x.example.com' }\n", `source type "packslip" is not supported by this version of dbc, which supports type = "registry" and type = "http"; a newer version of dbc may be required`},
		"no type":       {"[drivers.test-driver-1]\nsource = { url = '" + secondRegistryURL + "' }\n", `source type is required`},
		"unknown name":  {"[drivers.test-driver-1]\nsource = { type = 'registry', name = 'second' }\n", `registry "second", which [[registries]] in the same file does not declare`},
		"empty name":    {secondByName + "[drivers.test-driver-1]\nsource = { type = 'registry', name = '' }\n", `registry "", which`},
		"query in url":  {"[drivers.test-driver-1]\nsource = { type = 'registry', url = '" + query + "' }\n", "must not contain user information, a query or a fragment"},
		"user in url":   {"[drivers.test-driver-1]\nsource = { type = 'registry', url = 'https://u:p@second.example.com' }\n", "must not contain user information"},
		"fragment":      {"[drivers.test-driver-1]\nsource = { type = 'registry', url = 'https://second.example.com#' }\n", "a fragment"},
		"signing key":   {"[drivers.test-driver-1]\nsource = { type = 'registry', url = '" + secondRegistryURL + "', signing_key = false }\n", "signing_key is not supported by a registry source"},
		"checksum url":  {"[drivers.test-driver-1]\nsource = { type = 'registry', url = '" + secondRegistryURL + "', checksum_url = '' }\n", "checksum_url is only supported by an HTTP source"},
		"not a url":     {"[drivers.test-driver-1]\nsource = { type = 'registry', url = 'second' }\n", "absolute http or https URL"},
		"not in config": {"[drivers.test-driver-1]\nsource = { type = 'registry', url = 'https://third.example.com' }\n", "registry https://third.example.com (https://third.example.com) is not among the configured registries"},
	} {
		suite.Run(name, func() {
			listPath := suite.writeList(tc.list)
			out := suite.runCmdErr(SyncCmd{Path: listPath, Level: suite.configLevel}.GetModelCustom(newTwoRegistries().base()))
			suite.Contains(out, tc.want)
			suite.NotContains(out, "u:p@")
			suite.NoFileExists(suite.lockPath())
		})
	}
}

func (suite *SubcommandTestSuite) TestSyncRejectsAnAmbiguousSource() {
	regs := newTwoRegistries()
	base := regs.base()
	tenantA := dbc.Registry{BaseURL: must(url.Parse(secondRegistryURL + "?tenant=a"))}
	tenantB := dbc.Registry{BaseURL: must(url.Parse(secondRegistryURL + "?tenant=b"))}
	base.getRegistries = func() ([]dbc.Registry, error) { return []dbc.Registry{tenantA, tenantB}, nil }
	listPath := suite.writeList("[[registries]]\nurl = '" + secondRegistryURL + "?tenant=a'\nname = 'a'\n" +
		"[[registries]]\nurl = '" + secondRegistryURL + "?tenant=b'\nname = 'b'\n\n" +
		"[drivers.test-driver-1]\nsource = { type = 'registry', name = 'a' }\n")
	out := suite.runCmdErr(SyncCmd{Path: listPath, Level: suite.configLevel}.GetModelCustom(base))
	suite.Contains(out, "matches 2 configured registries")
	suite.NotContains(out, "tenant=")
}

func (suite *SubcommandTestSuite) TestAddRecordsAndKeepsTheSource() {
	regs := newTwoRegistries()
	listPath := suite.writeList(secondByName + "[drivers]\n")

	suite.runCmd(AddCmd{Path: listPath, Driver: []string{"test-driver-1"}, Registry: "second"}.GetModelCustom(regs.base()))
	data, err := os.ReadFile(listPath)
	suite.Require().NoError(err)
	suite.Contains(string(data), "[drivers.test-driver-1]\nsource = {type = 'registry', name = 'second'}\n")
	suite.Zero(regs.fetched[firstRegistryURL])

	// A version constraint that only the second registry satisfies shows
	// that the kept source is also used to resolve.
	suite.runCmd(AddCmd{Path: listPath, Driver: []string{"test-driver-1>=1.1"}}.GetModelCustom(regs.base()))
	data, err = os.ReadFile(listPath)
	suite.Require().NoError(err)
	suite.Contains(string(data), "source = {type = 'registry', name = 'second'}")
	suite.Contains(string(data), "version = '>=1.1'")

	suite.runCmd(AddCmd{Path: listPath, Driver: []string{"test-driver-1"}, Registry: firstRegistryURL}.GetModelCustom(regs.base()))
	data, err = os.ReadFile(listPath)
	suite.Require().NoError(err)
	suite.Contains(string(data), "source = {type = 'registry', url = '"+firstRegistryURL+"'}")

	// Adding another driver and removing one keep the source.
	suite.runCmd(AddCmd{Path: listPath, Driver: []string{"test-driver-2"}}.GetModelCustom(regs.base()))
	suite.runCmd(RemoveCmd{Path: listPath, Driver: "test-driver-2"}.GetModel())
	data, err = os.ReadFile(listPath)
	suite.Require().NoError(err)
	suite.Contains(string(data), "source = {type = 'registry', url = '"+firstRegistryURL+"'}")

	var list DriversList
	suite.Require().NoError(decodeTOMLFile(listPath, &list))
	suite.Require().NoError(validateDriverSources(list))
}

func (suite *SubcommandTestSuite) TestAddSourceErrors() {
	regs := newTwoRegistries()
	listPath := suite.writeList(secondByName + "[drivers]\n")
	out := suite.runCmdErr(AddCmd{Path: listPath, Driver: []string{"test-driver-1"}, Registry: "nope"}.GetModelCustom(regs.base()))
	suite.Contains(out, `--registry: source refers to registry "nope"`)

	out = suite.runCmdErr(AddCmd{Path: listPath, Driver: []string{"test-driver-1>=1.1"}, Registry: firstRegistryURL}.GetModelCustom(regs.base()))
	suite.Contains(out, "registry "+firstRegistryURL)
	data, err := os.ReadFile(listPath)
	suite.Require().NoError(err)
	suite.NotContains(string(data), "test-driver-1")
}

func (suite *SubcommandTestSuite) TestInstallFromARegistry() {
	regs := newTwoRegistries()
	saved := globalRegistryConfig
	suite.T().Cleanup(func() { globalRegistryConfig = saved })
	globalRegistryConfig = &dbc.GlobalConfig{Registries: []dbc.RegistryEntry{{URL: secondRegistryURL, Name: "second"}}}

	for _, registry := range []string{"second", secondRegistryURL} {
		suite.runCmd(InstallCmd{Driver: "test-driver-1", Level: suite.configLevel, Registry: registry}.GetModelCustom(regs.base()))
		suite.driverIsInstalledWithVersion("test-driver-1", "1.1.0", true)
		suite.runCmd(UninstallCmd{Driver: "test-driver-1", Level: suite.configLevel}.GetModel())
	}
	suite.Zero(regs.merged)

	out := suite.runCmdErr(InstallCmd{Driver: "test-driver-1>=1.1", Level: suite.configLevel, Registry: firstRegistryURL}.GetModelCustom(regs.base()))
	suite.Contains(out, "test-driver-1")
	suite.driverIsNotInstalled("test-driver-1")

	out = suite.runCmdErr(InstallCmd{Driver: "test-driver-3", Level: suite.configLevel, Registry: firstRegistryURL}.GetModelCustom(regs.base()))
	suite.Contains(out, "driver `test-driver-3` is not in registry "+firstRegistryURL)

	out = suite.runCmdErr(InstallCmd{Driver: "test-driver-1", Level: suite.configLevel, Registry: "first"}.GetModelCustom(regs.base()))
	suite.Contains(out, "a name refers to the user config")

	regs.failSecond = true
	out = suite.runCmdErr(InstallCmd{Driver: "test-driver-1", Level: suite.configLevel, Registry: "second"}.GetModelCustom(regs.base()))
	suite.Contains(out, "second registry is down")

	out = suite.runCmdErr(InstallCmd{Driver: "driver.tar.gz", Level: suite.configLevel, Registry: "second"}.GetModelCustom(regs.base()))
	suite.Contains(out, "--registry cannot be used to install a local archive")
}

func TestDriverSourceTOMLRoundTrip(t *testing.T) {
	name, u := "acme", "https://acme.example.com"
	for _, src := range []*driverSource{
		{Type: sourceTypeRegistry, Name: &name},
		{Type: sourceTypeRegistry, URL: &u},
	} {
		list := DriversList{Drivers: map[string]driverSpec{"x": {Source: src}}}
		p := filepath.Join(t.TempDir(), "dbc.toml")
		require.NoError(t, writeTOMLFile(p, list))
		var got DriversList
		require.NoError(t, decodeTOMLFile(p, &got))
		assert.True(t, src.equal(got.Drivers["x"].Source))
	}
}

func TestSameSourceTarget(t *testing.T) {
	name := "acme"
	src := driverSource{Type: sourceTypeRegistry, Name: &name}
	before := []dbc.RegistryEntry{{URL: "https://acme.example.com", Name: "acme"}}
	assert.True(t, sameSourceTarget(src, before, slices.Clone(before)))
	assert.False(t, sameSourceTarget(src, before, []dbc.RegistryEntry{{URL: "https://other.example.com", Name: "acme"}}))
	assert.False(t, sameSourceTarget(src, before, []dbc.RegistryEntry{{URL: "https://acme.example.com?tenant=b", Name: "acme"}}))
	assert.False(t, sameSourceTarget(src, before, nil))
}

func writeTOMLFile(p string, v any) error {
	f, err := os.Create(p)
	if err != nil {
		return err
	}
	defer f.Close()
	return toml.NewEncoder(f).Encode(v)
}

func decodeTOMLFile(p string, v any) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	return toml.NewDecoder(f).Decode(v)
}

// TestGetDriverListHonorsTheSource serves the same driver from two
// registries in different versions and selects the second by name.
func TestGetDriverListHonorsTheSource(t *testing.T) {
	index := func(versions ...string) string {
		s := "drivers:\n  - name: X\n    path: x\n    pkginfo:\n"
		for _, v := range versions {
			s += "      - version: v" + v + "\n        packages:\n"
			for _, p := range []string{"linux_amd64", "linux_arm64", "macos_amd64", "macos_arm64", "windows_amd64", "windows_arm64"} {
				s += "          - platform: " + p + "\n            url: x/" + v + "/x.tar.gz\n"
			}
		}
		return s
	}
	serve := func(body string, hits *int) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/index.yaml" {
				http.NotFound(w, r)
				return
			}
			*hits++
			w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	t.Setenv("DBC_BASE_URL", "")
	saved := globalRegistryConfig
	t.Cleanup(func() { globalRegistryConfig = saved })
	globalRegistryConfig = nil

	var hitsFirst, hitsSecond int
	first := serve(index("1.0.0"), &hitsFirst)
	second := serve(index("1.0.0", "2.0.0"), &hitsSecond)
	p := filepath.Join(t.TempDir(), "dbc.toml")
	require.NoError(t, os.WriteFile(p, []byte("exclude_builtin_registries = true\n\n"+
		"[[registries]]\nurl = '"+first.URL+"'\n[[registries]]\nurl = '"+second.URL+"'\nname = 'second'\n\n"+
		"[drivers.x]\nsource = { type = 'registry', name = 'second' }\n"), 0o644))

	pkgs, err := GetDriverList(p)
	require.NoError(t, err)
	require.Len(t, pkgs, 1)
	assert.Equal(t, "2.0.0", pkgs[0].Version.String())
	assert.Zero(t, hitsFirst, "only the source registry is fetched")
	assert.Equal(t, 1, hitsSecond)
}

func (suite *SubcommandTestSuite) TestAddDetectsAConcurrentChangeOfTheSourceRegistry() {
	regs := newTwoRegistries()
	both := func(firstName, secondName string) string {
		return "[[registries]]\nurl = '" + firstRegistryURL + "'\nname = '" + firstName + "'\n" +
			"[[registries]]\nurl = '" + secondRegistryURL + "'\nname = '" + secondName + "'\n\n[drivers]\n"
	}
	listPath := suite.writeList(both("first", "second"))
	base := regs.base()
	fetch := base.getRegistryIndex
	base.getRegistryIndex = testSingleIndexFetcher(func(reg dbc.Registry) ([]dbc.Driver, error) {
		// Another process swaps the names meanwhile; the registry URLs and
		// their order stay the same.
		suite.writeList(both("second", "first"))
		return registryDrivers(fetch(reg))
	})
	out := suite.runCmdErr(AddCmd{Path: listPath, Driver: []string{"test-driver-1"}, Registry: "second"}.GetModelCustom(base))
	suite.Contains(out, "the registry that driver test-driver-1 is taken from changed")
	data, err := os.ReadFile(listPath)
	suite.Require().NoError(err)
	suite.NotContains(string(data), "test-driver-1")
}

// TestInstallFromARegistryReplacesTheSameVersion pins that --registry
// installs the selected registry's package even when the same version is
// installed already, since the installed driver does not record its registry.
func (suite *SubcommandTestSuite) TestInstallFromARegistryReplacesTheSameVersion() {
	regs := newTwoRegistries()
	var downloads []string
	base := regs.base()
	base.downloadPkg = func(pkg dbc.PkgInfo) (*os.File, error) {
		downloads = append(downloads, pkg.Driver.Registry.BaseURL.String())
		return downloadTestPkg(pkg)
	}

	suite.runCmd(InstallCmd{Driver: "test-driver-1=1.0.0", Level: suite.configLevel, Registry: firstRegistryURL}.GetModelCustom(base))
	suite.runCmd(InstallCmd{Driver: "test-driver-1=1.0.0", Level: suite.configLevel, Registry: secondRegistryURL}.GetModelCustom(base))
	suite.Equal([]string{firstRegistryURL, secondRegistryURL}, downloads)
	suite.driverIsInstalledWithVersion("test-driver-1", "1.0.0", true)

	// Without --registry, the first registry is selected. The installed
	// package came from the second, so it is installed again to record
	// where it comes from; after that it is kept.
	suite.runCmd(InstallCmd{Driver: "test-driver-1=1.0.0", Level: suite.configLevel}.GetModelCustom(base))
	suite.Equal([]string{firstRegistryURL, secondRegistryURL, firstRegistryURL}, downloads)
	suite.Contains(suite.runCmd(InstallCmd{Driver: "test-driver-1=1.0.0", Level: suite.configLevel}.GetModelCustom(base)), "already installed")
	suite.Len(downloads, 3)
}

// TestIsSelectionError covers the hint for an error that only an explicit
// registry avoids. signer_conflict_test.go tests these errors end to end.
func TestIsSelectionError(t *testing.T) {
	conflict := &dbc.SignerConflictError{Name: "x"}
	assert.True(t, isSelectionError(fmt.Errorf("wrapped: %w", conflict)))
	assert.True(t, isSelectionError(fmt.Errorf("wrapped: %w", dbc.ErrIncompleteIndex)))
	assert.False(t, isSelectionError(dbc.ErrPackageMiss))
	assert.False(t, isSelectionError(errors.New("driver `x` not found")))
}

// TestNormalizeRegistryURL pins what dbc add's check for a concurrent change
// of a registry treats as the same URL.
func TestNormalizeRegistryURL(t *testing.T) {
	assert.Equal(t, normalizeRegistryURL("https://r.example.com/m"), normalizeRegistryURL("HTTPS://R.example.com:443/m/#frag"))
	assert.Equal(t, normalizeRegistryURL("https://r.example.com/m"), normalizeRegistryURL("https://r.example.com/%6d"))
	assert.Equal(t, normalizeRegistryURL("https://r.example.com/a%3Ab"), normalizeRegistryURL("https://r.example.com/a%3ab"))
	// A reserved character keeps its spelling.
	assert.NotEqual(t, normalizeRegistryURL("https://r.example.com/a%3Ab"), normalizeRegistryURL("https://r.example.com/a:b"))
	for _, other := range []string{"https://r.example.com:8443/m", "https://r.example.com/m?tenant=a", "https://u@r.example.com/m", "http://r.example.com/m"} {
		assert.NotEqual(t, normalizeRegistryURL("https://r.example.com/m"), normalizeRegistryURL(other), other)
	}
}

// dbc info takes --registry as dbc install does, and shows the version that
// registry gives.
func (suite *SubcommandTestSuite) TestInfoFromARegistry() {
	regs := newTwoRegistries()
	saved := globalRegistryConfig
	suite.T().Cleanup(func() { globalRegistryConfig = saved })
	globalRegistryConfig = &dbc.GlobalConfig{Registries: []dbc.RegistryEntry{{URL: secondRegistryURL, Name: "second"}}}

	for _, registry := range []string{"second", secondRegistryURL} {
		out := suite.runCmd(InfoCmd{Driver: "test-driver-1", Json: true, Registry: registry}.GetModelCustom(regs.base()))
		info := payloadOf[jsonschema.DriverInfo](suite, out, "driver.info")
		suite.Equal("1.1.0", info.Version)
		suite.Equal(secondRegistryURL, info.RegistryURL)
	}
	out := suite.runCmd(InfoCmd{Driver: "test-driver-1", Json: true, Registry: firstRegistryURL}.GetModelCustom(regs.base()))
	suite.Equal(firstRegistryURL, payloadOf[jsonschema.DriverInfo](suite, out, "driver.info").RegistryURL)
	suite.Zero(regs.merged)

	out = suite.runCmdErr(InfoCmd{Driver: "test-driver-3", Registry: firstRegistryURL}.GetModelCustom(regs.base()))
	suite.Contains(out, "driver `test-driver-3` is not in registry "+firstRegistryURL)

	out = suite.runCmdErr(InfoCmd{Driver: "test-driver-1", Registry: "first"}.GetModelCustom(regs.base()))
	suite.Contains(out, "a name refers to the user config")

	regs.failSecond = true
	out = suite.runCmdErr(InfoCmd{Driver: "test-driver-1", Registry: "second"}.GetModelCustom(regs.base()))
	suite.Contains(out, "second registry is down")
}

// These tests cover a driver that the built-in private registry publishes
// first and the built-in public registry publishes later under the same
// name (https://github.com/columnar-tech/dbc/issues/455).

// publicListing is how the public registry of laterPublicBase lists
// test-driver-1.
type publicListing int

const (
	notPublished publicListing = iota
	publishedSameVersion
	publishedNewerVersion
	// movedToPublic lists version 1.0.0, which the private registry no
	// longer lists. Its package archive stays where it was.
	movedToPublic
)

// laterPublicBase serves the registries of r like the built-in registries:
// first is the public registry, which has priority, and second is the
// private one. Both use the default signing policy, the Columnar key. The
// private registry lists version 1.0.0 of test-driver-1, unless it moved,
// and the public registry lists it as public says.
func (r *twoRegistries) laterPublicBase(public publicListing) baseModel {
	index := func(reg *dbc.Registry) ([]dbc.Driver, error) {
		drivers, err := r.index(reg, reg == &r.second || public != publishedNewerVersion)
		listed := public != movedToPublic
		if reg == &r.first {
			listed = public != notPublished
		}
		if err != nil || listed {
			return drivers, err
		}
		return slices.DeleteFunc(drivers, func(d dbc.Driver) bool { return d.Path == "test-driver-1" }), nil
	}
	base := r.base()
	base.getDriverRegistry = testIndexFetcher(func() ([]dbc.Driver, error) {
		first, err := index(&r.first)
		if err != nil {
			return nil, err
		}
		second, err := index(&r.second)
		return append(first, second...), err
	})
	base.getRegistryIndex = testSingleIndexFetcher(func(reg dbc.Registry) ([]dbc.Driver, error) {
		if reg.BaseURL.String() == firstRegistryURL {
			return index(&r.first)
		}
		return index(&r.second)
	})
	return base
}

// newLaterPublicRegistries returns the registries for laterPublicBase. The
// second is named "private", as the index of the built-in private registry
// names it, so that dbc search tags its drivers [private].
func newLaterPublicRegistries() *twoRegistries {
	r := newTwoRegistries()
	r.second.Name = "private"
	return r
}

// searchOutputRows returns the lines of the search output that list driver, with
// runs of spaces collapsed.
func searchOutputRows(out, driver string) []string {
	var rows []string
	for line := range strings.SplitSeq(out, "\n") {
		if strings.HasPrefix(line, driver+" ") {
			rows = append(rows, strings.Join(strings.Fields(line), " "))
		}
	}
	return rows
}

// installedFrom returns the registry that the receipt of an installed
// driver records.
func (suite *SubcommandTestSuite) installedFrom(driver string) string {
	source := suite.installedRequest(driver).Request.Source
	suite.Require().NotNil(source)
	return source.URL
}

// When the public registry publishes a newer version, upgrade and install
// move to it, whether or not the driver was installed from the private
// registry.
func (suite *SubcommandTestSuite) TestDriverLaterPublishedPubliclyWithANewerVersion() {
	const driver = "test-driver-1"
	public, private := firstRegistryURL, secondRegistryURL
	r := newLaterPublicRegistries()
	t0, t1 := r.laterPublicBase(notPublished), r.laterPublicBase(publishedNewerVersion)
	search := func(base baseModel) []string {
		return searchOutputRows(suite.runCmd(SearchCmd{}.GetModelCustom(base)), driver)
	}
	installed := " [installed: " + suite.configLevel.String() + "=>1.0.0]"

	suite.Equal([]string{driver + " [private] Test Driver 1"}, search(t0))
	suite.runCmd(InstallCmd{Driver: driver, Level: suite.configLevel}.GetModelCustom(t0))
	suite.driverIsInstalledWithVersion(driver, "1.0.0", true)
	suite.Equal(private, suite.installedFrom(driver))

	// Search lists the driver once per registry, the public one without a
	// label. Both rows show the installation, although it came from the
	// private registry: installations are matched by name only.
	suite.Equal([]string{
		driver + " Test Driver 1" + installed,
		driver + " [private] Test Driver 1" + installed,
	}, search(t1))

	upgrade := readUpgradeResponse(suite.T(), suite.runCmd(UpgradeCmd{
		Drivers: []string{driver}, Level: suite.configLevel, DryRun: true, Json: true,
	}.GetModelCustom(t1)))
	suite.Require().Len(upgrade.Drivers, 1)
	suite.Equal("newer_version", upgrade.Drivers[0].Reason)
	suite.Equal("1.1.0", upgrade.Drivers[0].CandidateVersion)
	suite.Equal(public, upgrade.Drivers[0].Source)

	out := suite.runCmd(InstallCmd{Driver: driver, Level: suite.configLevel}.GetModelCustom(t1))
	suite.Contains(out, "Replaced active driver: test-driver-1 (version: 1.0.0)")
	suite.driverIsInstalledWithVersion(driver, "1.1.0", true)
	suite.Equal(public, suite.installedFrom(driver))

	// t1 without an installation.
	suite.runCmd(UninstallCmd{Driver: driver, Level: suite.configLevel}.GetModel())
	suite.runCmd(InstallCmd{Driver: driver, Level: suite.configLevel}.GetModelCustom(t1))
	suite.driverIsInstalledWithVersion(driver, "1.1.0", true)
	suite.Equal(public, suite.installedFrom(driver))
}

// When the public registry publishes the installed version, upgrade has
// nothing to do, but install takes that version again from the public
// registry, which has priority.
func (suite *SubcommandTestSuite) TestDriverLaterPublishedPubliclyWithTheSameVersion() {
	const driver = "test-driver-1"
	public, private := firstRegistryURL, secondRegistryURL
	r := newLaterPublicRegistries()
	t0, t1 := r.laterPublicBase(notPublished), r.laterPublicBase(publishedSameVersion)

	suite.runCmd(InstallCmd{Driver: driver, Level: suite.configLevel}.GetModelCustom(t0))
	suite.driverIsInstalledWithVersion(driver, "1.0.0", true)
	suite.Equal(private, suite.installedFrom(driver))

	upgrade := readUpgradeResponse(suite.T(), suite.runCmd(UpgradeCmd{
		Drivers: []string{driver}, Level: suite.configLevel, DryRun: true, Json: true,
	}.GetModelCustom(t1)))
	suite.Require().Len(upgrade.Drivers, 1)
	suite.Equal("same_version", upgrade.Drivers[0].Reason)
	suite.Equal(public, upgrade.Drivers[0].Source)

	out := suite.runCmd(InstallCmd{Driver: driver, Level: suite.configLevel}.GetModelCustom(t1))
	suite.Contains(out, "Replaced active driver: test-driver-1 (version: 1.0.0)")
	suite.driverIsInstalledWithVersion(driver, "1.0.0", true)
	suite.Equal(public, suite.installedFrom(driver))
	suite.Contains(suite.runCmd(InstallCmd{Driver: driver, Level: suite.configLevel}.GetModelCustom(t1)), "already installed")

	// t1 without an installation.
	suite.runCmd(UninstallCmd{Driver: driver, Level: suite.configLevel}.GetModel())
	suite.runCmd(InstallCmd{Driver: driver, Level: suite.configLevel}.GetModelCustom(t1))
	suite.driverIsInstalledWithVersion(driver, "1.0.0", true)
	suite.Equal(public, suite.installedFrom(driver))
}

// A lock file taken before the public registry published the driver keeps
// it on the private registry. Only a new lock moves it to the public
// registry, since registry priority breaks the tie between equal versions.
func (suite *SubcommandTestSuite) TestLockedDriverLaterPublishedPublicly() {
	const driver = "test-driver-1"
	public, private := firstRegistryURL, secondRegistryURL
	r := newLaterPublicRegistries()
	t0, t1 := r.laterPublicBase(notPublished), r.laterPublicBase(publishedSameVersion)
	listPath := suite.writeList("[drivers]\n[drivers." + driver + "]\n")

	suite.runCmd(SyncCmd{Path: listPath, Level: suite.configLevel}.GetModelCustom(t0))
	suite.driverIsInstalledWithVersion(driver, "1.0.0", true)
	suite.Equal(private, suite.lockedDriverEntry(driver).Source.URL)

	out := suite.runCmd(SyncCmd{Path: listPath, Level: suite.configLevel, Json: true}.GetModelCustom(t1))
	suite.Contains(out, `"installed":[],"skipped":[{"name":"test-driver-1","version":"1.0.0"}]`)

	suite.runCmd(LockCmd{Path: listPath}.GetModelCustom(t1))
	suite.Equal(private, suite.lockedDriverEntry(driver).Source.URL, "locking again keeps the locked source")

	suite.Require().NoError(os.Remove(suite.lockPath()))
	suite.runCmd(LockCmd{Path: listPath}.GetModelCustom(t1))
	entry := suite.lockedDriverEntry(driver)
	suite.Equal(public, entry.Source.URL, "a new lock takes the registry with priority")
	suite.Equal("1.0.0", entry.Version)
}

// When the driver moves from the private registry to the public one, a
// driver installed from the private registry keeps working and can be
// removed, and install takes the driver from the public registry.
func (suite *SubcommandTestSuite) TestDriverMovedFromPrivateToPublic() {
	const driver = "test-driver-1"
	public, private := firstRegistryURL, secondRegistryURL
	r := newLaterPublicRegistries()
	t0, t1 := r.laterPublicBase(notPublished), r.laterPublicBase(movedToPublic)

	suite.runCmd(InstallCmd{Driver: driver, Level: suite.configLevel}.GetModelCustom(t0))
	suite.Equal(private, suite.installedFrom(driver))

	suite.Equal([]string{driver + " Test Driver 1 [installed: " + suite.configLevel.String() + "=>1.0.0]"},
		searchOutputRows(suite.runCmd(SearchCmd{}.GetModelCustom(t1)), driver))

	upgrade := readUpgradeResponse(suite.T(), suite.runCmd(UpgradeCmd{
		Drivers: []string{driver}, Level: suite.configLevel, DryRun: true, Json: true,
	}.GetModelCustom(t1)))
	suite.Require().Len(upgrade.Drivers, 1)
	suite.Equal("same_version", upgrade.Drivers[0].Reason)
	suite.Equal(public, upgrade.Drivers[0].Source)

	// Uninstalling does not need the registry the driver came from.
	suite.runCmd(UninstallCmd{Driver: driver, Level: suite.configLevel}.GetModel())
	suite.driverIsNotInstalled(driver)

	// Installed from the private registry, install takes the driver again
	// from the public one.
	suite.runCmd(InstallCmd{Driver: driver, Level: suite.configLevel}.GetModelCustom(t0))
	out := suite.runCmd(InstallCmd{Driver: driver, Level: suite.configLevel}.GetModelCustom(t1))
	suite.Contains(out, "Replaced active driver: test-driver-1 (version: 1.0.0)")
	suite.driverIsInstalledWithVersion(driver, "1.0.0", true)
	suite.Equal(public, suite.installedFrom(driver))

	// t1 without an installation.
	suite.runCmd(UninstallCmd{Driver: driver, Level: suite.configLevel}.GetModel())
	suite.runCmd(InstallCmd{Driver: driver, Level: suite.configLevel}.GetModelCustom(t1))
	suite.driverIsInstalledWithVersion(driver, "1.0.0", true)
	suite.Equal(public, suite.installedFrom(driver))
}

// A lock file taken before the driver moved from the private registry to
// the public one keeps pointing at the private registry: sync installs the
// private package archive, and locking again keeps the entry. Only lock
// --upgrade moves it to the public registry.
func (suite *SubcommandTestSuite) TestLockedDriverMovedFromPrivateToPublic() {
	const driver = "test-driver-1"
	public, private := firstRegistryURL, secondRegistryURL
	r := newLaterPublicRegistries()
	t0, t1 := r.laterPublicBase(notPublished), r.laterPublicBase(movedToPublic)
	listPath := suite.writeList("[drivers]\n[drivers." + driver + "]\n")

	suite.runCmd(SyncCmd{Path: listPath, Level: suite.configLevel}.GetModelCustom(t0))
	suite.Equal(private, suite.lockedDriverEntry(driver).Source.URL)

	out := suite.runCmd(SyncCmd{Path: listPath, Level: suite.configLevel, Json: true}.GetModelCustom(t1))
	suite.Contains(out, `"installed":[],"skipped":[{"name":"test-driver-1","version":"1.0.0"}]`)

	// Where the driver is not installed, sync installs it from the archive
	// that the lock entry names.
	suite.runCmd(UninstallCmd{Driver: driver, Level: suite.configLevel}.GetModel())
	out = suite.runCmd(SyncCmd{Path: listPath, Level: suite.configLevel, Json: true}.GetModelCustom(t1))
	suite.Contains(out, `"installed":[{"name":"test-driver-1","version":"1.0.0"`)
	suite.driverIsInstalledWithVersion(driver, "1.0.0", true)

	suite.runCmd(LockCmd{Path: listPath}.GetModelCustom(t1))
	suite.Equal(private, suite.lockedDriverEntry(driver).Source.URL, "locking again keeps the locked source")

	stderr := captureStderr(suite, func() {
		suite.runCmd(LockCmd{Path: listPath, Upgrade: true}.GetModelCustom(t1))
	})
	suite.Contains(stderr, "driver test-driver-1: source changed from registry "+private+" to registry "+public)
	suite.Equal(public, suite.lockedDriverEntry(driver).Source.URL)
}
