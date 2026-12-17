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
	"net/url"
	"strings"
	"testing"

	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/internal/jsonschema"
	"github.com/columnar-tech/dbc/internal/registryindex"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The index provides this message: it contains a control sequence, a line
// break and a URL with credentials.
const hostileDeprecation = "Use test-driver-2.\x1b[31m\nSee https://user:secret@example.com/moved?token=t0ken"

const wantDeprecation = "driver test-driver-1 is deprecated in registry https://registry.columnar.tech: Use test-driver-2. [31m See https://example.com/moved"

func TestCleanRegistryText(t *testing.T) {
	assert.Equal(t, "a b c", cleanRegistryText(" a\tb\r\n‮c\x00 "))
	long := cleanRegistryText(strings.Repeat("x", 2*maxRegistryTextRunes))
	assert.Equal(t, maxRegistryTextRunes+1, len([]rune(long)))
	assert.True(t, strings.HasSuffix(long, "…"))
}

func TestSelectionNoticesUseTheSelectedEntry(t *testing.T) {
	// The same path in two registries: only the losing one is deprecated.
	private := &dbc.Registry{Name: "private", BaseURL: must(url.Parse("https://private.test"))}
	public := &dbc.Registry{BaseURL: must(url.Parse("https://public.test"))}
	decode := func(registry *dbc.Registry, deprecated bool, version string) dbc.Driver {
		drivers, err := decodeTestIndex("drivers:\n  - path: foo\n    deprecated: " + map[bool]string{true: "true", false: "false"}[deprecated] +
			"\n    pkginfo:\n      - version: " + version + "\n        packages:\n          - platform: linux_amd64\n")
		require.NoError(t, err)
		drivers[0].Registry = registry
		return drivers[0]
	}
	index := registryindex.New([]dbc.Driver{decode(private, true, "1.0.0"), decode(public, false, "2.0.0")}, 2, nil)
	selected, err := dbc.SelectRegistry(&dbc.SigningOperation{}, index, dbc.Request{Name: "foo", Targets: []string{"linux_amd64"}})
	require.NoError(t, err)
	assert.Empty(t, selectedNotices("foo", selected, nil))

	selected, err = dbc.SelectRegistry(&dbc.SigningOperation{}, index, dbc.Request{Name: "foo", Constraint: "<2", Targets: []string{"linux_amd64"}})
	require.NoError(t, err)
	assert.Equal(t, []jsonschema.Notice{{Code: noticeDriverDeprecated, Message: "driver foo is deprecated in registry private (https://private.test)"}},
		selectedNotices("foo", selected, nil))
}

func payloadOf[T any](suite *SubcommandTestSuite, out, kind string) T {
	var env jsonschema.Envelope
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		suite.Require().NoError(json.Unmarshal([]byte(line), &env), "line must be valid JSON: %s", line)
		if env.Kind == kind {
			break
		}
	}
	suite.Require().Equal(kind, env.Kind, out)
	var payload T
	suite.Require().NoError(json.Unmarshal(env.Payload, &payload))
	return payload
}

func (suite *SubcommandTestSuite) TestInstallReportsRegistryNotices() {
	base := fetchedBaseModel(statusTestDrivers(hostileDeprecation, "1.1.0"))
	var out string
	stderr := captureStderr(suite, func() {
		out = suite.runCmd(InstallCmd{Driver: "test-driver-1=1.1.0", Level: suite.configLevel, Json: true}.GetModelCustom(base))
	})
	status := payloadOf[jsonschema.InstallStatus](suite, out, "install.status")
	suite.Equal([]jsonschema.Notice{
		{Code: noticeDriverDeprecated, Message: wantDeprecation, RegistryMessage: strings.TrimPrefix(wantDeprecation, "driver test-driver-1 is deprecated in registry https://registry.columnar.tech: ")},
		{Code: noticeVersionYanked, Message: "version 1.1.0 of driver test-driver-1 is yanked in registry https://registry.columnar.tech: Broken.", RegistryMessage: "Broken."},
	}, status.Notices)
	suite.Contains(stderr, "warning: "+wantDeprecation+"\n")
	suite.Contains(stderr, "warning: version 1.1.0 of driver test-driver-1 is yanked")
	suite.NotContains(stderr, "secret")
	suite.NotContains(stderr, "t0ken")
	suite.NotContains(stderr, "\x1b")
}

func (suite *SubcommandTestSuite) TestInstallWithoutRegistryNotices() {
	var out string
	stderr := captureStderr(suite, func() {
		out = suite.runCmd(InstallCmd{Driver: "test-driver-1", Level: suite.configLevel, Json: true}.GetModelCustom(testBaseModel()))
	})
	suite.NotContains(out, "notices")
	suite.NotContains(stderr, "warning")
}

func (suite *SubcommandTestSuite) TestAddReportsRegistryNotices() {
	path := suite.writeDriverList()
	base := fetchedBaseModel(statusTestDrivers("-"))
	var out string
	stderr := captureStderr(suite, func() {
		out = suite.runCmd(AddCmd{Path: path, Driver: []string{"test-driver-1", "test-driver-2"}, Json: true}.GetModelCustom(base))
	})
	resp := payloadOf[jsonschema.AddResponse](suite, out, "add.response")
	suite.Require().Len(resp.Drivers, 2)
	want := []jsonschema.Notice{{Code: noticeDriverDeprecated, Message: "driver test-driver-1 is deprecated in registry https://registry.columnar.tech"}}
	suite.Equal(want, resp.Drivers[0].Notices)
	suite.Empty(resp.Drivers[1].Notices)
	suite.Equal("warning: "+want[0].Message+"\n", stderr)
}

func (suite *SubcommandTestSuite) TestSyncAndLockReportNoticesOnlyWhenResolving() {
	listPath := suite.writeDriverList("test-driver-1")
	base := fetchedBaseModel(statusTestDrivers("Moved."))
	want := []jsonschema.Notice{{Code: noticeDriverDeprecated, Message: "driver test-driver-1 is deprecated in registry https://registry.columnar.tech: Moved.", RegistryMessage: "Moved."}}

	var out string
	stderr := captureStderr(suite, func() {
		out = suite.runCmd(LockCmd{Path: listPath, Json: true}.GetModelCustom(base))
	})
	lock := payloadOf[jsonschema.LockStatus](suite, out, "lock.status")
	suite.Require().Len(lock.Drivers, 1)
	suite.Equal(want, lock.Drivers[0].Notices)
	suite.Contains(stderr, "warning: "+want[0].Message)

	// The lock entry is replayed without asking the index about the driver.
	stderr = captureStderr(suite, func() {
		out = suite.runCmd(SyncCmd{Path: listPath, Level: suite.configLevel, Json: true}.GetModelCustom(base))
	})
	status := payloadOf[jsonschema.SyncStatus](suite, out, "sync.status")
	suite.Require().Len(status.Installed, 1)
	suite.Empty(status.Installed[0].Notices)
	suite.NotContains(stderr, "deprecated")

	// Resolving again reports it.
	stderr = captureStderr(suite, func() {
		out = suite.runCmd(LockCmd{Path: listPath, Json: true, Upgrade: true}.GetModelCustom(base))
	})
	lock = payloadOf[jsonschema.LockStatus](suite, out, "lock.status")
	suite.Equal(want, lock.Drivers[0].Notices)
	suite.Contains(stderr, "warning: "+want[0].Message)
}

func (suite *SubcommandTestSuite) TestSyncWithoutLockReportsNotices() {
	listPath := suite.writeDriverList("test-driver-1")
	base := fetchedBaseModel(statusTestDrivers("Moved."))
	out := suite.runCmd(SyncCmd{Path: listPath, Level: suite.configLevel, Json: true}.GetModelCustom(base))
	status := payloadOf[jsonschema.SyncStatus](suite, out, "sync.status")
	suite.Require().Len(status.Installed, 1)
	suite.Equal(noticeDriverDeprecated, status.Installed[0].Notices[0].Code)
}

func (suite *SubcommandTestSuite) TestUpgradeReportsRegistryNotices() {
	t := suite.T()
	cfg := getConfig(suite.configLevel)
	request := upgradeTestRequest(t)
	seedUpgrade(t, cfg, upgradeTestDriver, &request)

	base := testBaseModel()
	base.getRegistryIndex = testSingleIndexFetcher(func(r dbc.Registry) ([]dbc.Driver, error) {
		drivers, err := upgradeIndex(r, "1.0.0", "1.1.0")
		for i := range drivers {
			drivers[i].Deprecated, drivers[i].DeprecationMessage = true, "Moved."
		}
		return drivers, err
	})
	want := "driver test-driver-1 is deprecated in registry https://registry.columnar.tech: Moved."

	preview := UpgradeCmd{Drivers: []string{upgradeTestDriver}, Level: suite.configLevel, DryRun: true, Json: true}
	dry := readUpgradeResponse(t, suite.runCmd(preview.GetModelCustom(base)))
	require.Len(t, dry.Drivers, 1)
	assert.Equal(t, []jsonschema.Notice{{Code: noticeDriverDeprecated, Message: want, RegistryMessage: "Moved."}}, dry.Drivers[0].Notices)

	preview.Json = false
	assert.Contains(t, suite.runCmd(preview.GetModelCustom(base)), "warning: "+want)
}

func TestRegistryNoticeRedactsBeforeCleaning(t *testing.T) {
	t.Run("URL cut by the length limit", func(t *testing.T) {
		// Truncating first would cut the URL before "@", so that it no longer
		// looks like credentials.
		prefix := strings.Repeat("x", maxRegistryTextRunes-20)
		notice := registryNotice(noticeDriverDeprecated, "m", prefix+" https://user:secretpassword@example.com/a?token=tokenvalue", nil)
		got := notice.Message
		assert.Equal(t, "m: "+notice.RegistryMessage, got)
		assert.True(t, strings.HasPrefix(got, "m: "+prefix+" https://example.com"), got)
		for _, secret := range []string{"user", "secret", "token"} {
			assert.NotContains(t, got, secret)
		}
		assert.LessOrEqual(t, len([]rune(strings.TrimPrefix(got, "m: "))), maxRegistryTextRunes+1)
	})

	t.Run("credential with a control character", func(t *testing.T) {
		configured := func() ([]dbc.Registry, error) {
			return []dbc.Registry{{BaseURL: must(url.Parse("https://registry.test/?token=abcdefgh%0Aijklmnop"))}}, nil
		}
		// Cleaning first would turn the line break into a space, so the
		// credential would no longer match.
		notice := registryNotice(noticeDriverDeprecated, "m", "token abcdefgh\nijklmnop leaked", configured)
		got := notice.Message
		assert.Equal(t, "m: "+notice.RegistryMessage, got)
		assert.Equal(t, "m: token REDACTED leaked", got)
	})
}

func (suite *SubcommandTestSuite) TestAddReportsNoticesPerRequest() {
	path := suite.writeDriverList()
	base := fetchedBaseModel(yankedTestDrivers("1.1.0"))
	out := suite.runCmd(AddCmd{Path: path, Driver: []string{"test-driver-1=1.1.0", "test-driver-1=1.0.0"}, Json: true}.GetModelCustom(base))
	resp := payloadOf[jsonschema.AddResponse](suite, out, "add.response")
	suite.Require().Len(resp.Drivers, 2)
	suite.Require().Len(resp.Drivers[0].Notices, 1)
	suite.Equal(noticeVersionYanked, resp.Drivers[0].Notices[0].Code)
	suite.Empty(resp.Drivers[1].Notices)
}

// A driver named twice keeps its notices in each request of the JSON
// output, but warns once on stderr.
func (suite *SubcommandTestSuite) TestAddRepeatedDriverWarnsOnce() {
	base := fetchedBaseModel(statusTestDrivers("Moved."))
	for _, json := range []bool{false, true} {
		path := suite.writeDriverList()
		var out string
		stderr := captureStderr(suite, func() {
			out = suite.runCmd(AddCmd{Path: path, Driver: []string{"test-driver-1", "test-driver-1"}, Json: json}.GetModelCustom(base))
		})
		suite.Equal(1, strings.Count(stderr, "is deprecated"), "json %v: %s", json, stderr)
		if json {
			resp := payloadOf[jsonschema.AddResponse](suite, out, "add.response")
			suite.Require().Len(resp.Drivers, 2)
			suite.Len(resp.Drivers[0].Notices, 1)
			suite.Len(resp.Drivers[1].Notices, 1)
		}
	}
}

// Plain-text dbc sync writes the warnings to stderr once, with a renderer or
// without one, as with --quiet or when stdout is not a terminal.
func (suite *SubcommandTestSuite) syncPlainTextNotices(renderer bool) {
	base := fetchedBaseModel(statusTestDrivers("Moved."))
	listPath := suite.writeDriverList("test-driver-1")
	var out string
	stderr := captureStderr(suite, func() {
		if renderer {
			out = suite.runCmdWithRenderer(SyncCmd{Path: listPath, Level: suite.configLevel}.GetModelCustom(base), 0)
		} else {
			out = suite.runCmd(SyncCmd{Path: listPath, Level: suite.configLevel}.GetModelCustom(base))
		}
	})
	want := "warning: driver test-driver-1 is deprecated in registry https://registry.columnar.tech: Moved.\n"
	suite.Equal(1, strings.Count(stderr, want), "%q", stderr)
	suite.NotContains(out, "deprecated")
}

func (suite *SubcommandTestSuite) TestSyncWithoutRendererReportsNoticesOnStderr() {
	suite.syncPlainTextNotices(false)
}

func (suite *SubcommandTestSuite) TestSyncWithRendererReportsNoticesOnStderr() {
	suite.syncPlainTextNotices(true)
}

// A registry's name can come from its index, so a notice shows it as it
// shows the index's other text.
func TestNoticeRegistryCleansTheName(t *testing.T) {
	configured := func() ([]dbc.Registry, error) {
		return []dbc.Registry{{BaseURL: must(url.Parse("https://registry.test/?token=abcdefgh1234"))}}, nil
	}
	location := must(url.Parse("https://registry.test/?token=abcdefgh1234"))
	for _, tc := range []struct {
		name, want string
	}{
		{"main", "registry main (https://registry.test/)"},
		{"evil\x1b[31m\nname https://user:secret@x.test/?k=abcdefgh1234", "registry evil [31m name https://x.test/ (https://registry.test/)"},
		{"leak abcdefgh1234", "registry leak REDACTED (https://registry.test/)"},
		{strings.Repeat("n", maxRegistryTextRunes+10), "registry " + strings.Repeat("n", maxRegistryTextRunes) + "… (https://registry.test/)"},
		{"\x1b\n​\t", "registry https://registry.test/"},
		{"", "registry https://registry.test/"},
	} {
		got := noticeRegistry(&dbc.Registry{Name: tc.name, BaseURL: location}, configured)
		assert.Equal(t, tc.want, got, "%q", tc.name)
	}
}
