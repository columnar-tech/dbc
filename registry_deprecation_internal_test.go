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

package dbc

import (
	"testing"

	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc/internal/registryindex"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Deprecation belongs to one registry's entry. It must not reach entries with
// the same path elsewhere, nor change which registry or version wins.
func TestSelectRegistryKeepsDeprecationPerEntry(t *testing.T) {
	private := &Registry{BaseURL: mustParseURL("https://private.test")}
	public := &Registry{BaseURL: mustParseURL("https://public.test")}
	entry := func(registry *Registry, version string, deprecated bool, message string) Driver {
		return Driver{
			Path: "foo", Registry: registry,
			Deprecated: deprecated, DeprecationMessage: message,
			PkgInfo: []pkginfo{{
				Version:  semver.MustParse(version),
				Packages: []pkgEntry{{PlatformTuple: "linux_amd64"}},
			}},
		}
	}
	for _, tc := range []struct {
		name           string
		drivers        []Driver
		wantVersion    string
		wantDeprecated bool
		wantMessage    string
	}{
		{
			"deprecated registry loses",
			[]Driver{entry(private, "1.0.0", true, "Moved."), entry(public, "2.0.0", false, "")},
			"2.0.0", false, "",
		},
		{
			"deprecated registry wins",
			[]Driver{entry(private, "3.0.0", true, "Moved."), entry(public, "2.0.0", false, "")},
			"3.0.0", true, "Moved.",
		},
		{
			// dbc does not merge entries that repeat a path in one index:
			// the state comes from the entry of the selected version.
			"repeated path in one index",
			[]Driver{entry(public, "1.0.0", true, "Moved."), entry(public, "2.0.0", false, "")},
			"2.0.0", false, "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selected, err := SelectRegistry(&SigningOperation{}, registryindex.New(tc.drivers, 2, nil),
				Request{Name: "foo", Targets: []string{"linux_amd64"}})
			require.NoError(t, err)
			assert.Equal(t, tc.wantVersion, selected.Version().String())

			driver := selected.Driver()
			assert.Equal(t, tc.wantDeprecated, driver.Deprecated)
			assert.Equal(t, tc.wantMessage, driver.DeprecationMessage)

			pkg, err := selected.Package("linux_amd64")
			require.NoError(t, err)
			assert.Equal(t, tc.wantDeprecated, pkg.Driver.Deprecated)
			assert.Equal(t, tc.wantMessage, pkg.Driver.DeprecationMessage)
		})
	}
}
