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

// Registries with the same signer can publish the same version with
// different yank states. Each record keeps its own state, and the yank does
// not change which registry wins yet: registry order breaks the tie.
func TestSelectRegistryKeepsYankStatusPerRegistry(t *testing.T) {
	entry := func(url string, yanked bool, reason string) Driver {
		return Driver{
			Path: "foo", Registry: &Registry{BaseURL: mustParseURL(url)},
			PkgInfo: []pkginfo{{
				Version:  semver.MustParse("1.0.0"),
				Packages: []pkgEntry{{PlatformTuple: "linux_amd64"}},
				Yanked:   yanked, YankReason: reason,
			}},
		}
	}
	yanked := entry("https://yanked.test", true, "Broken.")
	kept := entry("https://kept.test", false, "Restored.")
	for _, tc := range []struct {
		name    string
		drivers []Driver
		winner  Driver
	}{
		{"yanked registry first", []Driver{yanked, kept}, yanked},
		{"kept registry first", []Driver{kept, yanked}, kept},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selected, err := SelectRegistry(&SigningOperation{}, registryindex.New(tc.drivers, 2, nil),
				Request{Name: "foo", Targets: []string{"linux_amd64"}})
			require.NoError(t, err)
			want := tc.winner.PkgInfo[0]

			driver := selected.Driver()
			assert.Equal(t, tc.winner.Registry.BaseURL.String(), driver.Registry.BaseURL.String())
			versions := driver.AllVersions()
			require.Len(t, versions, 1)
			assert.Equal(t, want.Yanked, versions[0].Yanked)
			assert.Equal(t, want.YankReason, versions[0].YankReason)

			pkg, err := selected.Package("linux_amd64")
			require.NoError(t, err)
			assert.Equal(t, want.Yanked, pkg.Yanked)
			assert.Equal(t, want.YankReason, pkg.YankReason)
		})
	}
}
