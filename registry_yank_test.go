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

	t.Run("yanked versions are still selected", func(t *testing.T) {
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

	for _, tc := range []struct {
		constraint, version string
	}{
		{"", "2.0.0"},
		{"<2", "1.2.0"},
		{"<1.2", "1.1.0"},
	} {
		t.Run(tc.version, func(t *testing.T) {
			selected, err := dbc.SelectRegistry(&dbc.SigningOperation{}, index,
				dbc.Request{Name: "foo", Constraint: tc.constraint, Targets: []string{"linux_amd64"}})
			require.NoError(t, err)
			require.Equal(t, tc.version, selected.Version().String(), "yank status must not change selection yet")
			want := wantYankStates[tc.version]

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
