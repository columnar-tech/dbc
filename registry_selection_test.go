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
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc/internal/registryindex"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func selectTestPackage(op *SigningOperation, drivers []Driver, failures error, req Request, target string) (PkgInfo, error) {
	selected, err := SelectRegistry(op, registryindex.New(drivers, 1, failures), req)
	if err != nil {
		return PkgInfo{}, err
	}
	return selected.Package(target)
}

func TestSelectRegistryBuildMetadata(t *testing.T) {
	first := &Registry{BaseURL: mustParseURL("https://first.test")}
	second := &Registry{BaseURL: mustParseURL("https://second.test")}
	driver := func(registry *Registry, version string) Driver {
		return Driver{Path: "foo", Registry: registry, PkgInfo: []pkginfo{{
			Version: semver.MustParse(version), Packages: []pkgEntry{{PlatformTuple: "linux_x86_64"}},
		}}}
	}
	a := driver(first, "1.0.0+a")
	b := driver(second, "1.0.0+b")
	req := Request{Name: "foo", Targets: []string{"linux_amd64"}}
	op := &SigningOperation{}
	selected, err := SelectRegistry(op, registryindex.New([]Driver{a, b}, 2, nil), req)
	require.NoError(t, err)
	assert.Equal(t, "1.0.0+a", selected.Version().String())
	assert.Equal(t, []string{"1.0.0+a", "1.0.0+b"}, selected.Versions())

	exact := req
	exact.Exact = semver.MustParse("1.0.0+b")
	selected, err = SelectRegistry(op, registryindex.New([]Driver{a, b}, 2, nil), exact)
	require.NoError(t, err)
	assert.Equal(t, second.BaseURL, selected.Driver().Registry.BaseURL)
	_, err = SelectRegistry(op, registryindex.New([]Driver{a}, 1, nil), exact)
	require.ErrorIs(t, err, ErrPackageMiss)

	duplicate := driver(first, "1.0.0+b")
	for _, extra := range []Driver{duplicate, a} {
		// Both spellings and exact duplicates are invalid, including when
		// they occur in separately listed entries for the same driver.
		_, err := SelectRegistry(op, registryindex.New([]Driver{a, extra, b}, 2, nil), exact)
		require.ErrorContains(t, err, "same SemVer precedence")
		assert.NotErrorIs(t, err, ErrPackageMiss)
	}
	for _, constraint := range []string{"=1.0.0+a", ">=0.5.0 <2.0.0+x", "1.0.0 || ^2.0.0+x"} {
		req.Constraint = constraint
		_, err := SelectRegistry(op, registryindex.New([]Driver{a, b}, 2, nil), req)
		require.ErrorContains(t, err, "build metadata")
	}
}

func TestSelectRegistryMaterializesOnlyTheWinner(t *testing.T) {
	for _, tc := range []struct {
		name, diagnostic string
		packages         []pkgEntry
	}{
		{"hash", "invalid archive hash", []pkgEntry{{PlatformTuple: "linux_amd64", Hash: registryHash{present: true}}}},
		{"URL", "invalid package URL", []pkgEntry{{PlatformTuple: "linux_amd64", URL: "%invalid"}}},
		{"URL scheme", "absolute HTTP or HTTPS URL", []pkgEntry{{PlatformTuple: "linux_amd64", URL: "file:///tmp/archive"}}},
		{"target", "ambiguous", []pkgEntry{{PlatformTuple: "linux_amd64"}, {PlatformTuple: "linux_x86_64"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			good := Driver{Path: "foo", Registry: &Registry{BaseURL: mustParseURL("https://good.test")}, PkgInfo: []pkginfo{{
				Version: semver.MustParse("1.0.0"), Packages: []pkgEntry{{PlatformTuple: "linux_amd64"}},
			}}}
			bad := Driver{Path: "foo", Registry: &Registry{BaseURL: mustParseURL("https://bad.test")}, PkgInfo: []pkginfo{{
				Version: semver.MustParse("2.0.0"), Packages: tc.packages,
			}}}
			index := registryindex.New([]Driver{good, bad}, 2, nil)
			req := Request{Name: "foo", Targets: []string{"linux_amd64"}}
			selected, err := SelectRegistry(&SigningOperation{}, index, req)
			require.NoError(t, err)
			assert.Equal(t, "2.0.0", selected.Version().String())
			_, err = selected.Package("linux_amd64")
			require.ErrorContains(t, err, tc.diagnostic)
			assert.NotErrorIs(t, err, ErrPackageMiss)

			req.Constraint = "<2"
			selected, err = SelectRegistry(&SigningOperation{}, index, req)
			require.NoError(t, err)
			pkg, err := selected.Package("linux_amd64")
			require.NoError(t, err)
			assert.Equal(t, "1.0.0", pkg.Version.String())
		})
	}
}

func TestSelectRegistryRequiresAllTargetsInOneRecord(t *testing.T) {
	first := Driver{Path: "foo", Registry: &Registry{BaseURL: mustParseURL("https://first.test")}, PkgInfo: []pkginfo{
		{Version: semver.MustParse("2.0.0"), Packages: []pkgEntry{{PlatformTuple: "linux_amd64"}}},
		{Version: semver.MustParse("1.0.0"), Packages: []pkgEntry{{PlatformTuple: "linux_amd64"}, {PlatformTuple: "darwin_arm64"}}},
	}}
	second := Driver{Path: "foo", Registry: &Registry{BaseURL: mustParseURL("https://second.test")}, PkgInfo: []pkginfo{
		{Version: semver.MustParse("2.0.0"), Packages: []pkgEntry{{PlatformTuple: "macos_arm64"}}},
	}}
	req := Request{Name: "foo", Targets: []string{"linux_amd64", "macos_arm64"}}
	selected, err := SelectRegistry(&SigningOperation{}, registryindex.New([]Driver{first, second}, 2, nil), req)
	require.NoError(t, err)
	assert.Equal(t, "1.0.0", selected.Version().String())
	assert.Equal(t, []string{"1.0.0"}, selected.Versions())
}

func TestFetchRegistryIndexUsesOnlyTheConfiguredEndpoint(t *testing.T) {
	var requests []string
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.URL.Path)
		mu.Unlock()
		fmt.Fprint(w, "drivers: [{path: foo, pkginfo: [{version: 1.0.0, packages: [{platform: linux_amd64}]}]}]")
	}))
	t.Cleanup(server.Close)
	first, second := mustParseURL(server.URL+"/first"), mustParseURL(server.URL+"/second")
	client, err := NewClient(WithRegistries([]Registry{{BaseURL: first}, {BaseURL: second}}))
	require.NoError(t, err)
	_, err = client.FetchRegistryIndex(t.Context(), mustParseURL(server.URL+"/unconfigured"))
	require.ErrorContains(t, err, "registry is not configured")
	index, err := client.FetchRegistryIndex(t.Context(), second)
	require.NoError(t, err)
	selected, err := SelectRegistry(&SigningOperation{}, index, Request{Name: "foo"})
	require.NoError(t, err)
	assert.Equal(t, second, selected.Driver().Registry.BaseURL)
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"/second/index.yaml"}, requests)
}

func TestFetchRegistryIndexRejectsAmbiguousEndpoint(t *testing.T) {
	requested := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested = true
		fmt.Fprint(w, "drivers: []")
	}))
	t.Cleanup(server.Close)
	endpoint := mustParseURL(server.URL)
	client, err := NewClient(WithRegistries([]Registry{{BaseURL: endpoint}, {BaseURL: endpoint, Signing: Unsigned()}}))
	require.NoError(t, err)
	_, err = client.FetchRegistryIndex(t.Context(), endpoint)
	require.ErrorContains(t, err, "registry is ambiguous: it matches 2 configured registries")
	assert.False(t, requested)
}

func TestSelectRegistryKeepsSigningPoliciesPrivate(t *testing.T) {
	first := &Registry{BaseURL: mustParseURL("https://first.test")}
	second := &Registry{BaseURL: mustParseURL("https://second.test"), Signing: Unsigned()}
	drivers := []Driver{{Path: "foo", Registry: first}, {Path: "foo", Registry: second}}
	req := Request{Name: "foo", Exact: semver.MustParse("1.0.0")}
	op := &SigningOperation{}

	// The signer check runs even though one registry has no eligible version.
	drivers[0].PkgInfo = []pkginfo{{Version: semver.MustParse("1.0.0")}}
	index := registryindex.New(drivers, 2, nil)
	_, err := SelectRegistry(op, index, req)
	var conflict *SignerConflictError
	require.ErrorAs(t, err, &conflict)
	conflict.Registries[1].Signing = SigningPolicy{}
	_, err = SelectRegistry(op, index, req)
	require.ErrorAs(t, err, &conflict)

	index = registryindex.New(drivers[:1], 1, &RegistryIndexError{Registry: second, Err: ErrUnauthorized})
	_, err = SelectRegistry(op, index, req)
	require.ErrorIs(t, err, ErrIncompleteIndex)
	var failure *RegistryIndexError
	require.ErrorAs(t, err, &failure)
	failure.Registry.Signing = SigningPolicy{}
	_, err = SelectRegistry(op, index, req)
	require.ErrorIs(t, err, ErrIncompleteIndex)
}
