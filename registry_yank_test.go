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

package dbc_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const yankTestIndex = `drivers:
  - name: Foo
    description: versions with every yank state
    license: MIT
    path: foo
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: linux_amd64
            url: foo/1.0.0/a.tar.gz
      - version: v1.1.0
        yanked: true
        packages:
          - platform: linux_amd64
            url: foo/1.1.0/a.tar.gz
      - version: v1.2.0
        yanked: false
        yank_reason: Restored.
        packages:
          - platform: linux_amd64
            url: foo/1.2.0/a.tar.gz
      - version: v2.0.0
        yanked: true
        yank_reason: Crashes on startup.
        packages:
          - platform: linux_amd64
            url: foo/2.0.0/a.tar.gz
`

func yankTestDriver(t *testing.T) dbc.Driver {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/index.yaml" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(yankTestIndex))
	}))
	t.Cleanup(srv.Close)

	drivers, err := newTestClientForServer(t, srv.URL).Search(t.Context(), "")
	require.NoError(t, err)
	require.Len(t, drivers, 1)
	return drivers[0]
}

type yankState struct {
	yanked bool
	reason string
}

var wantYankStates = map[string]yankState{
	"1.0.0": {false, ""},
	"1.1.0": {true, ""},
	"1.2.0": {false, "Restored."},
	"2.0.0": {true, "Crashes on startup."},
}

func TestRegistryVersionYankStatus(t *testing.T) {
	driver := yankTestDriver(t)

	t.Run("AllVersions", func(t *testing.T) {
		got := map[string]yankState{}
		for _, v := range driver.AllVersions() {
			got[v.Version.String()] = yankState{v.Yanked, v.YankReason}
		}
		assert.Equal(t, wantYankStates, got)
	})

	t.Run("MaxVersion", func(t *testing.T) {
		v, ok := driver.MaxVersion()
		require.True(t, ok)
		assert.Equal(t, "2.0.0", v.Version.String())
		assert.Equal(t, yankState{true, "Crashes on startup."}, yankState{v.Yanked, v.YankReason})
		assert.Len(t, v.Packages, 1)
	})

	t.Run("GetPackage", func(t *testing.T) {
		for version, want := range wantYankStates {
			pkg, err := driver.GetPackage(semver.MustParse(version), "linux_amd64", false)
			require.NoError(t, err)
			assert.Equal(t, want, yankState{pkg.Yanked, pkg.YankReason}, version)
		}
	})

	// GetPackage with no version does not apply any yank policy.
	t.Run("GetPackage without a version", func(t *testing.T) {
		pkg, err := driver.GetPackage(nil, "linux_amd64", false)
		require.NoError(t, err)
		assert.Equal(t, "2.0.0", pkg.Version.String())
		assert.True(t, pkg.Yanked)
	})
}

func TestSelectRegistryKeepsYankStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(yankTestIndex))
	}))
	t.Cleanup(srv.Close)
	c := newTestClientForServer(t, srv.URL)
	index, err := c.FetchIndex(t.Context())
	require.NoError(t, err)

	// An exact version selects a record whatever its yank status.
	for version, want := range wantYankStates {
		t.Run(version, func(t *testing.T) {
			selected, err := dbc.SelectRegistry(&dbc.SigningOperation{}, index,
				dbc.Request{Name: "foo", Constraint: "=" + version, Targets: []string{"linux_amd64"}})
			require.NoError(t, err)
			require.Equal(t, version, selected.Version().String())

			info := selected.VersionInfo()
			assert.Equal(t, version, info.Version.String())
			assert.Equal(t, want, yankState{info.Yanked, info.YankReason})

			versions := selected.Driver().AllVersions()
			require.Len(t, versions, 1)
			assert.Equal(t, want, yankState{versions[0].Yanked, versions[0].YankReason})

			pkg, err := selected.Package("linux_amd64")
			require.NoError(t, err)
			assert.Equal(t, want, yankState{pkg.Yanked, pkg.YankReason})
		})
	}
}

func TestRegistryDuplicateVersionWithDifferentYankStatus(t *testing.T) {
	// Records of one version are ambiguous whatever their yank status, so
	// dbc reports the duplicate instead of choosing either state.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`drivers:
  - name: Foo
    path: foo
    pkginfo:
      - version: v1.0.0
        yanked: true
        packages:
          - platform: linux_amd64
      - version: 1.0.0
        packages:
          - platform: linux_amd64
`))
	}))
	t.Cleanup(srv.Close)
	index, err := newTestClientForServer(t, srv.URL).FetchIndex(t.Context())
	require.NoError(t, err)

	_, err = dbc.SelectRegistry(&dbc.SigningOperation{}, index,
		dbc.Request{Name: "foo", Targets: []string{"linux_amd64"}})
	assert.ErrorContains(t, err, "more than one record for version 1.0.0")
}

func TestSelectionVersionInfo(t *testing.T) {
	assert.Equal(t, dbc.VersionInfo{}, dbc.Selection{}.VersionInfo(), "no winner")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(yankTestIndex))
	}))
	t.Cleanup(srv.Close)
	index, err := newTestClientForServer(t, srv.URL).FetchIndex(t.Context())
	require.NoError(t, err)
	selected, err := dbc.SelectRegistry(&dbc.SigningOperation{}, index,
		dbc.Request{Name: "foo", Constraint: "=2.0.0", Targets: []string{"linux_amd64"}})
	require.NoError(t, err)

	info := selected.VersionInfo()
	require.Len(t, info.Packages, 1)
	assert.Equal(t, "linux_amd64", info.Packages[0].Platform)
	// Changing the result does not change the selection.
	info.Packages[0].Platform = "changed"
	*info.Version = *semver.MustParse("9.9.9")
	again := selected.VersionInfo()
	assert.Equal(t, "linux_amd64", again.Packages[0].Platform)
	assert.Equal(t, "2.0.0", again.Version.String())
	assert.Equal(t, "2.0.0", selected.Version().String())
}

func TestClientSearchReadsOnlyCoreBooleanYank(t *testing.T) {
	// yanked is read like deprecated: only a boolean of the YAML 1.2 core
	// schema is recognized, and any other value is read as false, like an
	// omitted one, without making the rest of the index unreadable. The
	// reason is read on its own, as when yanked is omitted.
	values := []struct {
		yanked, reason string
		want           yankState
	}{
		{"true", "Broken.", yankState{true, "Broken."}},
		{"TRUE", "", yankState{true, ""}},
		{"false", "Broken.", yankState{false, "Broken."}},
		{`"true"`, "Broken.", yankState{false, "Broken."}},
		{`"false"`, "", yankState{false, ""}},
		{`""`, "", yankState{false, ""}},
		{"0", "", yankState{false, ""}},
		{"1", "", yankState{false, ""}},
		{"yes", "", yankState{false, ""}},
		{"~", "", yankState{false, ""}},
		{"[true]", "", yankState{false, ""}},
		{"true", "123", yankState{true, "123"}},
		{"true", "false", yankState{true, "false"}},
		{"true", "{a: 1}", yankState{true, ""}},
	}
	index := "drivers:\n  - path: foo\n    pkginfo:\n"
	for i, v := range values {
		index += fmt.Sprintf("      - version: v1.%d.0\n        yanked: %s\n", i, v.yanked)
		if v.reason != "" {
			index += fmt.Sprintf("        yank_reason: %s\n", v.reason)
		}
		index += "        packages:\n          - platform: linux_amd64\n"
	}
	index += "  - path: bar\n    pkginfo:\n      - version: v1.0.0\n        packages:\n          - platform: linux_amd64\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(index))
	}))
	t.Cleanup(srv.Close)

	drivers, err := newTestClientForServer(t, srv.URL).Search(t.Context(), "")
	require.NoError(t, err)
	require.Len(t, drivers, 2)
	got := map[string]yankState{}
	for _, d := range drivers {
		if d.Path != "foo" {
			assert.Len(t, d.AllVersions(), 1)
			continue
		}
		for _, v := range d.AllVersions() {
			got[v.Version.String()] = yankState{v.Yanked, v.YankReason}
		}
	}
	require.Len(t, got, len(values))
	for i, v := range values {
		version := fmt.Sprintf("1.%d.0", i)
		assert.Equal(t, v.want, got[version], "yanked: %s, yank_reason: %s", v.yanked, v.reason)
	}
}

func TestClientSearchReadsMergedYank(t *testing.T) {
	// A value inherited through a YAML merge key is read like any other. A
	// key of the record itself takes precedence, even when its value is not
	// a boolean and so is read as false.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`string: &string
  yanked: "true"
  yank_reason: Broken.
valid: &valid
  yanked: true
  yank_reason: Broken.
drivers:
  - path: foo
    pkginfo:
      - <<: *string
        version: v1.0.0
        packages:
          - platform: linux_amd64
      - <<: *valid
        version: v1.1.0
        packages:
          - platform: linux_amd64
      - <<: *valid
        version: v1.2.0
        yanked: false
        packages:
          - platform: linux_amd64
      - <<: *valid
        version: v1.3.0
        yanked: "true"
        packages:
          - platform: linux_amd64
      - <<: *string
        version: v1.4.0
        yanked: true
        yank_reason: Fixed in v1.5.0.
        packages:
          - platform: linux_amd64
`))
	}))
	t.Cleanup(srv.Close)

	drivers, err := newTestClientForServer(t, srv.URL).Search(t.Context(), "")
	require.NoError(t, err)
	require.Len(t, drivers, 1)
	got := map[string]yankState{}
	for _, v := range drivers[0].AllVersions() {
		got[v.Version.String()] = yankState{v.Yanked, v.YankReason}
	}
	assert.Equal(t, map[string]yankState{
		"1.0.0": {false, "Broken."},
		"1.1.0": {true, "Broken."},
		"1.2.0": {false, "Broken."},
		"1.3.0": {false, "Broken."},
		"1.4.0": {true, "Fixed in v1.5.0."},
	}, got)
}
