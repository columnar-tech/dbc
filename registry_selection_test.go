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
	"github.com/columnar-tech/dbc/internal/resolution"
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

	sameRegistry := driver(first, "1.0.0+b")
	selected, err = SelectRegistry(op, registryindex.New([]Driver{a, sameRegistry, b}, 2, nil), exact)
	require.NoError(t, err)
	assert.Equal(t, first.BaseURL, selected.Driver().Registry.BaseURL)

	_, err = SelectRegistry(op, registryindex.New([]Driver{a, sameRegistry, b}, 2, nil), req)
	require.ErrorContains(t, err, "same SemVer precedence")
	assert.NotErrorIs(t, err, ErrPackageMiss)

	_, err = SelectRegistry(op, registryindex.New([]Driver{a, sameRegistry, sameRegistry, b}, 2, nil), exact)
	require.ErrorContains(t, err, "more than one record for version 1.0.0+b")
	assert.NotErrorIs(t, err, ErrPackageMiss)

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

func TestSelectRegistryChecksOnlyWinningAmbiguity(t *testing.T) {
	user := &Registry{BaseURL: mustParseURL("https://user.test")}
	public := &Registry{BaseURL: mustParseURL("https://public.test")}
	record := func(registry *Registry, version, platform string) Driver {
		return Driver{Path: "foo", Registry: registry, PkgInfo: []pkginfo{{
			Version: semver.MustParse(version), Packages: []pkgEntry{{PlatformTuple: platform}},
		}}}
	}
	linux := "linux_amd64"
	mac := "macos_arm64"
	older := record(user, "2.0.0", linux)
	a := record(user, "3.0.0+a", linux)
	b := record(user, "3.0.0+b", linux)
	noHostA := record(user, "3.0.0+a", mac)
	noHostB := record(user, "3.0.0+b", mac)
	publicB := record(public, "3.0.0+b", linux)
	publicC := record(public, "3.0.0+c", linux)
	for _, tc := range []struct {
		name                         string
		drivers                      []Driver
		constraint, want, diagnostic string
	}{
		{"losing registry", []Driver{a, publicB, publicC}, "", "3.0.0+a", ""},
		{"winning registry", []Driver{publicB, publicC, a}, "", "", "public.test lists versions 3.0.0+b and 3.0.0+c"},
		{"outside constraint", []Driver{a, b, older}, "<3", "2.0.0", ""},
		{"missing target", []Driver{noHostA, noHostB, older}, "", "2.0.0", ""},
		{"one eligible variant", []Driver{a, noHostB, older}, "", "3.0.0+a", ""},
		{"duplicate full version", []Driver{a, noHostA, older}, "", "", "more than one record for version 3.0.0+a"},
		{"later higher version", []Driver{a, b, record(user, "4.0.0", linux)}, "", "4.0.0", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selected, err := SelectRegistry(&SigningOperation{}, registryindex.New(tc.drivers, 1, nil),
				Request{Name: "foo", Targets: []string{linux}, Constraint: tc.constraint})
			if tc.diagnostic != "" {
				require.ErrorContains(t, err, tc.diagnostic)
				assert.NotErrorIs(t, err, ErrPackageMiss)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, selected.Version().String())
		})
	}
}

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

// Registries with the same signer can publish the same version with
// different yank states. Each record keeps its own state. A new resolution
// skips the yanked record, so the other registry wins whatever the order. An
// exact version keeps registry order as the tie-breaker.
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
		name       string
		drivers    []Driver
		constraint string
		winner     Driver
	}{
		{"yanked registry first", []Driver{yanked, kept}, "", kept},
		{"kept registry first", []Driver{kept, yanked}, "", kept},
		{"exact, yanked registry first", []Driver{yanked, kept}, "=1.0.0", yanked},
		{"exact, kept registry first", []Driver{kept, yanked}, "=1.0.0", kept},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selected, err := SelectRegistry(&SigningOperation{}, registryindex.New(tc.drivers, 2, nil),
				Request{Name: "foo", Constraint: tc.constraint, Targets: []string{"linux_amd64"}})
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

func yankRecord(version string, yanked bool, platforms ...string) pkginfo {
	if len(platforms) == 0 {
		platforms = []string{"linux_amd64"}
	}
	record := pkginfo{Version: semver.MustParse(version), Yanked: yanked}
	for _, platform := range platforms {
		record.Packages = append(record.Packages, pkgEntry{PlatformTuple: platform})
	}
	return record
}

func yankIndex(registry *Registry, records ...pkginfo) Index {
	return registryindex.New([]Driver{{Path: "foo", Registry: registry, PkgInfo: records}}, 1, nil)
}

func TestSelectRegistrySkipsYankedVersions(t *testing.T) {
	registry := &Registry{BaseURL: mustParseURL("https://registry.test")}
	index := yankIndex(registry,
		yankRecord("1.0.0", false), yankRecord("1.1.0", false), yankRecord("2.0.0", true), yankRecord("2.1.0-rc.1", true))
	for _, tc := range []struct {
		name       string
		req        Request
		want       string
		wantYanked bool
	}{
		{"latest", Request{}, "1.1.0", false},
		{"range", Request{Constraint: ">=1.0.0"}, "1.1.0", false},
		{"caret", Request{Constraint: "^2"}, "", false},
		{"partial version", Request{Constraint: "=2.0"}, "", false},
		{"wildcard", Request{Constraint: "2.0.x"}, "", false},
		{"range of one version", Request{Constraint: ">=2.0.0, <=2.0.0"}, "", false},
		{"either version", Request{Constraint: "=2.0.0 || =1.0.0"}, "1.0.0", false},
		{"with prereleases", Request{AllowPrerelease: true}, "1.1.0", false},
		{"exact with operator", Request{Constraint: "=2.0.0"}, "2.0.0", true},
		{"exact without operator", Request{Constraint: "2.0.0"}, "2.0.0", true},
		{"exact with v", Request{Constraint: "v2.0.0"}, "2.0.0", true},
		{"exact prerelease", Request{Constraint: "=2.1.0-rc.1"}, "2.1.0-rc.1", true},
		{"exact version field", Request{Exact: semver.MustParse("2.0.0")}, "2.0.0", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := tc.req
			req.Name, req.Targets = "foo", []string{"linux_amd64"}
			selected, err := SelectRegistry(&SigningOperation{}, index, req)
			if tc.want == "" {
				require.ErrorIs(t, err, ErrPackageMiss)
				assert.ErrorIs(t, err, resolution.ErrYankedFiltered)
				assert.True(t, selected.Found(), "a yanked version is not a missing driver")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, selected.Version().String())
			pkg, err := selected.Package("linux_amd64")
			require.NoError(t, err)
			assert.Equal(t, tc.wantYanked, pkg.Yanked)
			assert.Equal(t, []string{"1.0.0", "1.1.0", "2.0.0", "2.1.0-rc.1"}, selected.Versions(),
				"the listed versions still include yanked ones")
		})
	}
}

func TestSelectRegistryReportsYankedVersions(t *testing.T) {
	registry := &Registry{BaseURL: mustParseURL("https://registry.test")}
	req := Request{Name: "foo", Targets: []string{"linux_amd64"}}

	t.Run("every version yanked", func(t *testing.T) {
		selected, err := SelectRegistry(&SigningOperation{}, yankIndex(registry, yankRecord("1.0.0", true), yankRecord("2.0.0", true)), req)
		require.ErrorIs(t, err, resolution.ErrYankedFiltered)
		assert.NotErrorIs(t, err, resolution.ErrRequiredTargets)
		assert.NotErrorIs(t, err, resolution.ErrPrereleaseFiltered)
		assert.EqualError(t, err, "every version of driver foo that matches the request is yanked; the newest is 2.0.0")
		require.NotNil(t, selected.NewestYanked())
		assert.Equal(t, "2.0.0", selected.NewestYanked().String())
	})

	t.Run("not yanked version without the target build", func(t *testing.T) {
		// The real cause is the missing build, not the yank.
		selected, err := SelectRegistry(&SigningOperation{}, yankIndex(registry, yankRecord("1.0.0", false, "macos_arm64"), yankRecord("2.0.0", true)), req)
		require.ErrorIs(t, err, resolution.ErrRequiredTargets)
		assert.NotErrorIs(t, err, resolution.ErrYankedFiltered)
		assert.Nil(t, selected.NewestYanked())
	})

	t.Run("a prerelease remains", func(t *testing.T) {
		_, err := SelectRegistry(&SigningOperation{}, yankIndex(registry, yankRecord("1.0.0", true), yankRecord("2.0.0-rc.1", false)), req)
		require.ErrorIs(t, err, resolution.ErrYankedFiltered)
		assert.ErrorIs(t, err, resolution.ErrPrereleaseFiltered)
	})

	t.Run("only a yanked prerelease", func(t *testing.T) {
		_, err := SelectRegistry(&SigningOperation{}, yankIndex(registry, yankRecord("1.0.0", true), yankRecord("2.0.0-rc.1", true)), req)
		require.ErrorIs(t, err, resolution.ErrYankedFiltered)
		assert.NotErrorIs(t, err, resolution.ErrPrereleaseFiltered, "--pre would not help")
	})

	t.Run("yanked build for another platform", func(t *testing.T) {
		selected, err := SelectRegistry(&SigningOperation{}, yankIndex(registry, yankRecord("1.0.0", true, "macos_arm64")), req)
		require.ErrorIs(t, err, resolution.ErrRequiredTargets)
		assert.NotErrorIs(t, err, resolution.ErrYankedFiltered)
		assert.Nil(t, selected.NewestYanked())
	})
}

// A yank must not hide a conflict that selection reports without it.
func TestSelectRegistryYankKeepsConflicts(t *testing.T) {
	t.Run("signer conflict", func(t *testing.T) {
		a := &Registry{BaseURL: mustParseURL("https://a.test")}
		b := &Registry{BaseURL: mustParseURL("https://b.test"), Signing: Unsigned()}
		index := registryindex.New([]Driver{
			{Path: "foo", Registry: a, PkgInfo: []pkginfo{yankRecord("1.0.0", true)}},
			{Path: "foo", Registry: b, PkgInfo: []pkginfo{yankRecord("1.0.0", false)}},
		}, 2, nil)
		for _, constraint := range []string{"", ">=1", "=1.0.0"} {
			_, err := SelectRegistry(&SigningOperation{}, index, Request{Name: "foo", Constraint: constraint, Targets: []string{"linux_amd64"}})
			var conflict *SignerConflictError
			assert.ErrorAs(t, err, &conflict, "constraint %q", constraint)
		}
	})

	t.Run("duplicate version", func(t *testing.T) {
		// The record without a yank has no build for the target, so only the
		// duplicate check notices the other record.
		registry := &Registry{BaseURL: mustParseURL("https://registry.test")}
		index := yankIndex(registry, yankRecord("1.0.0", false), yankRecord("2.0.0", true), yankRecord("2.0.0", false, "macos_arm64"))
		_, err := SelectRegistry(&SigningOperation{}, index, Request{Name: "foo", Targets: []string{"linux_amd64"}})
		assert.ErrorContains(t, err, "more than one record for version 2.0.0")
	})
}

// The yank filter checks only the version that would win without yanks, as
// selection checks only the winner: a duplicate of an older yanked version
// does not stop the newest one, with or without the yank.
func TestSelectRegistryYankChecksOnlyTheUnyankedWinner(t *testing.T) {
	registry := &Registry{BaseURL: mustParseURL("https://registry.test")}
	other := &Registry{BaseURL: mustParseURL("https://other.test")}
	req := Request{Name: "foo", Targets: []string{"linux_amd64"}}
	for _, yanked := range []bool{true, false} {
		index := yankIndex(registry, yankRecord("1.5.0", yanked), yankRecord("1.5.0", false, "macos_arm64"), yankRecord("2.0.0", false))
		selected, err := SelectRegistry(&SigningOperation{}, index, req)
		require.NoError(t, err, "yanked %v", yanked)
		assert.Equal(t, "2.0.0", selected.Version().String())
	}

	twoRegistries := func(first, second Driver) Index {
		return registryindex.New([]Driver{first, second}, 2, nil)
	}
	duplicated := Driver{Path: "foo", Registry: registry, PkgInfo: []pkginfo{yankRecord("2.0.0", true), yankRecord("2.0.0", true, "macos_arm64")}}
	kept := Driver{Path: "foo", Registry: other, PkgInfo: []pkginfo{yankRecord("2.0.0", false)}}
	t.Run("registry order breaks the tie", func(t *testing.T) {
		// Without yanks, the first registry's duplicate wins and fails.
		_, err := SelectRegistry(&SigningOperation{}, twoRegistries(duplicated, kept), req)
		assert.ErrorContains(t, err, "more than one record for version 2.0.0")
		// The other registry wins the tie, so the duplicate is never checked.
		selected, err := SelectRegistry(&SigningOperation{}, twoRegistries(kept, duplicated), req)
		require.NoError(t, err)
		assert.Equal(t, other, selected.driver.Registry)
	})

	t.Run("build metadata", func(t *testing.T) {
		// Records of the same precedence are ambiguous whichever is yanked
		// and in either order.
		a, b := yankRecord("1.5.0+a", true), yankRecord("1.5.0+b", false)
		for _, records := range [][]pkginfo{{a, b}, {b, a}} {
			_, err := SelectRegistry(&SigningOperation{}, yankIndex(registry, records...), req)
			assert.ErrorContains(t, err, "with the same SemVer precedence")
		}
	})

	t.Run("every version yanked", func(t *testing.T) {
		_, err := SelectRegistry(&SigningOperation{}, yankIndex(registry, yankRecord("1.0.0", true), yankRecord("1.0.0", true, "macos_arm64")), req)
		assert.ErrorContains(t, err, "more than one record for version 1.0.0")
	})
}

func TestSelectRegistryNewestYankedKeepsBuildMetadata(t *testing.T) {
	// NewestYanked names the record as the index lists it. A request for the
	// same version without the build metadata, which constraints do not
	// accept, still selects it.
	registry := &Registry{BaseURL: mustParseURL("https://registry.test")}
	selected, err := SelectRegistry(&SigningOperation{}, yankIndex(registry, yankRecord("2.0.0+build.1", true)),
		Request{Name: "foo", Targets: []string{"linux_amd64"}})
	require.ErrorIs(t, err, resolution.ErrYankedFiltered)
	require.NotNil(t, selected.NewestYanked())
	assert.Equal(t, "2.0.0+build.1", selected.NewestYanked().String())

	selected, err = SelectRegistry(&SigningOperation{}, yankIndex(registry, yankRecord("2.0.0+build.1", true)),
		Request{Name: "foo", Constraint: "=2.0.0", Targets: []string{"linux_amd64"}})
	require.NoError(t, err, "the request without build metadata selects the yanked version")
	assert.Equal(t, "2.0.0+build.1", selected.Version().String())
}
