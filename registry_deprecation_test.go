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

	"github.com/columnar-tech/dbc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// deprecationTestIndex also carries fields that no dbc version defines, at
// every level, to keep readers ignoring fields added by future versions.
const deprecationTestIndex = `name: test
future_index_field: ignored
drivers:
  - name: Old
    description: deprecated with a message
    license: MIT
    path: old
    deprecated: true
    deprecation_message: Use the new driver instead.
    future_driver_field: {nested: [1, 2]}
    pkginfo:
      - version: v1.0.0
        future_version_field: ignored
        packages:
          - platform: linux_amd64
            url: old/v1.0.0/a.tar.gz
            future_package_field: ignored
  - name: Bare
    description: deprecated without a message
    license: MIT
    path: bare
    deprecated: true
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: linux_amd64
            url: bare/v1.0.0/a.tar.gz
  - name: Current
    description: no deprecation fields
    license: MIT
    path: current
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: linux_amd64
            url: current/v1.0.0/a.tar.gz
  - name: Explicit
    description: explicitly not deprecated, with a stale message
    license: MIT
    path: explicit
    deprecated: false
    deprecation_message: No longer deprecated.
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: linux_amd64
            url: explicit/v1.0.0/a.tar.gz
`

func TestClientSearchReadsDeprecation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/index.yaml" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(deprecationTestIndex))
	}))
	t.Cleanup(srv.Close)

	drivers, err := newTestClientForServer(t, srv.URL).Search(t.Context(), "")
	require.NoError(t, err)

	type state struct {
		deprecated bool
		message    string
		versions   int
	}
	got := map[string]state{}
	for _, d := range drivers {
		got[d.Path] = state{d.Deprecated, d.DeprecationMessage, len(d.AllVersions())}
	}
	assert.Equal(t, map[string]state{
		"old":      {true, "Use the new driver instead.", 1},
		"bare":     {true, "", 1},
		"current":  {false, "", 1},
		"explicit": {false, "No longer deprecated.", 1},
	}, got)

	for _, d := range drivers {
		if d.Path != "old" {
			continue
		}
		pkg, err := d.GetPackage(nil, "linux_amd64", false)
		require.NoError(t, err)
		assert.True(t, pkg.Driver.Deprecated, "the package keeps its driver entry's state")
		assert.Equal(t, "Use the new driver instead.", pkg.Driver.DeprecationMessage)
	}
}

func TestClientSearchRejectsMistypedDeprecation(t *testing.T) {
	// Like any other field of a known type, a value of the wrong type fails
	// the whole index. Readers without the field ignore it instead.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`drivers:
  - name: Old
    path: old
    deprecated: [yes]
`))
	}))
	t.Cleanup(srv.Close)

	_, err := newTestClientForServer(t, srv.URL).Search(t.Context(), "")
	var indexErr *dbc.RegistryIndexError
	require.ErrorAs(t, err, &indexErr)
	assert.ErrorContains(t, err, "failed to parse driver registry index")
}
