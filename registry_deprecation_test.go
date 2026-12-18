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

func TestClientSearchReadsOnlyCoreBooleanDeprecation(t *testing.T) {
	// Only a boolean of the YAML 1.2 core schema is recognized. Any other
	// value is read as false, like an omitted one, and the rest of the index
	// stays readable, since readers that predate the field ignore it. The
	// message is read on its own, as when deprecated is omitted.
	values := []struct {
		path, deprecated, message string
		wantDeprecated            bool
		wantMessage               string
	}{
		{"true", "true", "Moved.", true, "Moved."},
		{"title-true", "True", "", true, ""},
		{"upper-true", "TRUE", "", true, ""},
		{"false", "false", "Moved.", false, "Moved."},
		{"title-false", "False", "", false, ""},
		{"upper-false", "FALSE", "", false, ""},
		{"tagged-true", "!!bool true", "", true, ""},
		{"tagged-quoted-true", `!!bool "true"`, "", true, ""},
		{"alias-true", "*yes", "", true, ""},
		{"quoted-true", `"true"`, "Moved.", false, "Moved."},
		{"single-quoted-true", `'True'`, "", false, ""},
		{"quoted-false", `"false"`, "", false, ""},
		{"string-tagged-true", "!!str true", "", false, ""},
		{"bool-tagged-yes", "!!bool yes", "", false, ""},
		{"bool-tagged-word", "!!bool maybe", "", false, ""},
		{"mixed-case", "tRue", "", false, ""},
		{"yes", "yes", "", false, ""},
		{"on", "on", "", false, ""},
		{"y", "y", "", false, ""},
		{"no", "no", "", false, ""},
		{"one", "1", "", false, ""},
		{"zero", "0", "", false, ""},
		{"empty-string", `""`, "", false, ""},
		{"empty", "", "", false, ""},
		{"tilde", "~", "", false, ""},
		{"list", "[true]", "", false, ""},
		{"mapping", "{a: true}", "", false, ""},
		{"message-number", "true", "123", true, "123"},
		{"message-boolean", "true", "false", true, "false"},
		{"message-list", "true", "[a, b]", true, ""},
		{"message-mapping", "true", "{a: 1}", true, ""},
	}
	index := "anchors: [&yes true]\ndrivers:\n"
	for _, v := range values {
		index += fmt.Sprintf("  - path: %s\n    deprecated: %s\n", v.path, v.deprecated)
		if v.message != "" {
			index += fmt.Sprintf("    deprecation_message: %s\n", v.message)
		}
		index += "    pkginfo:\n      - version: v1.0.0\n        packages:\n          - platform: linux_amd64\n"
	}
	index += "  - path: valid\n    pkginfo:\n      - version: v1.0.0\n        packages:\n          - platform: linux_amd64\n"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(index))
	}))
	t.Cleanup(srv.Close)

	drivers, err := newTestClientForServer(t, srv.URL).Search(t.Context(), "")
	require.NoError(t, err)
	got := map[string]dbc.Driver{}
	for _, d := range drivers {
		got[d.Path] = d
	}
	require.Len(t, got, len(values)+1)
	assert.False(t, got["valid"].Deprecated)
	assert.Len(t, got["valid"].AllVersions(), 1)
	for _, v := range values {
		d := got[v.path]
		assert.Equal(t, v.wantDeprecated, d.Deprecated, v.path)
		assert.Equal(t, v.wantMessage, d.DeprecationMessage, v.path)
		assert.Len(t, d.AllVersions(), 1, v.path)
	}
}

func TestClientSearchRejectsRepeatedDeprecated(t *testing.T) {
	// A repeated key fails decoding like any other, even when one of the
	// values would be ignored.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("drivers:\n  - path: old\n    deprecated: [yes]\n    deprecated: true\n"))
	}))
	t.Cleanup(srv.Close)
	_, err := newTestClientForServer(t, srv.URL).Search(t.Context(), "")
	var indexErr *dbc.RegistryIndexError
	require.ErrorAs(t, err, &indexErr)
}

func TestClientSearchReadsMergedDeprecation(t *testing.T) {
	// A value inherited through a YAML merge key is read like any other. A
	// key of the entry itself takes precedence, even when its value is not a
	// boolean and so is read as false.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`string: &string
  deprecated: "true"
  deprecation_message: Moved.
valid: &valid
  deprecated: true
  deprecation_message: Moved.
drivers:
  - <<: *string
    path: merged-string
  - <<: *valid
    path: merged-valid
  - <<: *valid
    path: overridden
    deprecated: false
  - <<: *valid
    path: overridden-by-string
    deprecated: "true"
  - <<: *string
    path: overriding-string
    deprecated: true
    deprecation_message: Gone.
`))
	}))
	t.Cleanup(srv.Close)

	drivers, err := newTestClientForServer(t, srv.URL).Search(t.Context(), "")
	require.NoError(t, err)
	type state struct {
		deprecated bool
		message    string
	}
	got := map[string]state{}
	for _, d := range drivers {
		got[d.Path] = state{d.Deprecated, d.DeprecationMessage}
	}
	assert.Equal(t, map[string]state{
		"merged-string":        {false, "Moved."},
		"merged-valid":         {true, "Moved."},
		"overridden":           {false, "Moved."},
		"overridden-by-string": {false, "Moved."},
		"overriding-string":    {true, "Gone."},
	}, got)
}
