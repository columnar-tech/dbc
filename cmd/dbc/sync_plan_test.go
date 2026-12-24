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
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/internal/registryindex"
	"github.com/columnar-tech/dbc/internal/resolution"
	"github.com/go-faster/yaml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const planTarget = "linux_amd64"

var (
	planHashA = strings.Repeat("a", 64)
	planHashB = strings.Repeat("b", 64)
	planHashC = strings.Repeat("c", 64)
	planHashD = strings.Repeat("d", 64)
	planHashE = strings.Repeat("e", 64)
)

const planIndexYAML = `drivers:
  - name: Alpha
    path: alpha
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: linux_amd64
            url: alpha/1.0.0/alpha-linux.tar.gz
            hash: sha256:` + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" + `
          - platform: macos_arm64
            url: alpha/1.0.0/alpha-macos.tar.gz
            hash: sha256:` + "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" + `
      - version: v1.1.0
        packages:
          - platform: linux_amd64
            url: alpha/1.1.0/alpha-linux.tar.gz
            hash: sha256:` + "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc" + `
          - platform: macos_arm64
            url: alpha/1.1.0/alpha-macos.tar.gz
            hash: sha256:` + "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd" + `
          - platform: windows_amd64
            url: alpha/1.1.0/alpha-windows.tar.gz
      - version: v2.0.0-beta.1
        packages:
          - platform: linux_amd64
            url: alpha/2.0.0-beta.1/alpha-linux.tar.gz
            hash: sha256:` + "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee" + `
  - name: Beta
    path: beta
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: linux_amd64
            url: beta/1.0.0/beta-linux.tar.gz
          - platform: macos_arm64
            url: beta/1.0.0/beta-macos.tar.gz
  - name: Bad
    path: bad
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: linux_amd64
            url: bad/1.0.0/bad-linux.tar.gz
            hash: sha256:` + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" + `
          - platform: macos_arm64
            url: bad/1.0.0/bad-macos.tar.gz
            hash: sha256:nothex
  - name: BadCurrent
    path: bad-current
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: linux_amd64
            url: bad-current/1.0.0/bad-linux.tar.gz
            hash: sha256:nothex
`

var planRegistryURL = must(url.Parse("https://registry.example.com"))

// planFixture records which registry accesses a planner made.
type planFixture struct {
	t          *testing.T
	registries []dbc.Registry
	// boundIndexed lists the registries whose index the planner fetched.
	boundIndexed []*url.URL
	// defaultIndex lists the drivers of the fixture's index, all from the
	// registry with planRegistryURL, for useIndex to modify.
	defaultIndex func() (dbc.Index, error)
	planner      syncPlanner
}

func newPlanFixture(t *testing.T) *planFixture {
	f := &planFixture{t: t, registries: []dbc.Registry{{BaseURL: planRegistryURL}}}
	// Like Client.Search, the drivers point at the configuration of the
	// registry that lists them, including how it is signed.
	decode := func(registry *dbc.Registry) ([]dbc.Driver, error) {
		var decoded struct {
			Drivers []dbc.Driver `yaml:"drivers"`
		}
		if err := yaml.Unmarshal([]byte(planIndexYAML), &decoded); err != nil {
			return nil, err
		}
		for i := range decoded.Drivers {
			decoded.Drivers[i].Registry = registry
		}
		return decoded.Drivers, nil
	}
	configured := func() *dbc.Registry {
		for i := range f.registries {
			if f.registries[i].BaseURL.String() == planRegistryURL.String() {
				r := f.registries[i]
				return &r
			}
		}
		return &dbc.Registry{BaseURL: planRegistryURL}
	}
	f.defaultIndex = testIndexFetcher(func() ([]dbc.Driver, error) { return decode(configured()) })
	f.planner = syncPlanner{
		target:     planTarget,
		registries: func() ([]dbc.Registry, error) { return f.registries, nil },
		// Only the registry with planRegistryURL lists drivers.
		registryIndex: func(r dbc.Registry) (dbc.Index, error) {
			f.boundIndexed = append(f.boundIndexed, r.BaseURL)
			if r.BaseURL.String() != planRegistryURL.String() {
				return registryindex.New[dbc.Driver](nil, 1, nil), nil
			}
			drivers, err := decode(&r)
			if err != nil {
				return nil, err
			}
			return registryindex.New(drivers, 1, nil), nil
		},
	}
	return f
}

// useIndex serves the drivers that fetch lists, as from all registries, as
// the index of the registry that lists each of them.
func (f *planFixture) useIndex(fetch func() (dbc.Index, error)) {
	f.planner.registryIndex = func(r dbc.Registry) (dbc.Index, error) {
		f.boundIndexed = append(f.boundIndexed, r.BaseURL)
		index, err := fetch()
		if err != nil {
			return nil, err
		}
		if err := registryFailure(registryindex.Failures(index), r); err != nil {
			return nil, err
		}
		var drivers []dbc.Driver
		for _, d := range registryindex.Entries(index) {
			if d.Registry != nil && d.Registry.BaseURL.String() == r.BaseURL.String() {
				d.Registry = &r
				drivers = append(drivers, d)
			}
		}
		return registryindex.New(drivers, 1, nil), nil
	}
}

// registryFailure returns the index failure of registry r in err, or nil.
func registryFailure(err error, r dbc.Registry) error {
	if e, ok := err.(*dbc.RegistryIndexError); ok {
		if e.Registry != nil && e.Registry.BaseURL.String() == r.BaseURL.String() {
			return e
		}
		return nil
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, e := range joined.Unwrap() {
			if failure := registryFailure(e, r); failure != nil {
				return failure
			}
		}
	}
	return nil
}

func constraint(t *testing.T, s string) *semver.Constraints {
	c, err := semver.NewConstraint(s)
	require.NoError(t, err)
	return c
}

func lockedAlpha(version string, artifacts ...lockedArtifact) lockedDriver {
	return lockedDriver{
		Name:      "alpha",
		Version:   version,
		Signer:    testSigner,
		Source:    lockedSource{Type: lockSourceRegistry, URL: "https://registry.example.com"},
		Artifacts: artifacts,
	}
}

func testSyncTarget(t *testing.T, tuple string) resolution.Target {
	t.Helper()
	target, err := resolution.TargetFromPlatformTuple(tuple)
	require.NoError(t, err)
	return target
}

func pathArtifact(t *testing.T, tuple, path, hash string) lockedArtifact {
	return lockedArtifact{
		Target:   testSyncTarget(t, tuple),
		Format:   "tar.gz",
		Location: resolution.ArtifactLocation{Kind: resolution.ArtifactLocationRegistryPath, Value: path},
		Hash:     lockHashPrefix + hash,
	}
}

func v2Lock(drivers ...lockedDriver) parsedLockFile {
	return parsedLockFile{Version: lockFileVersionV2, V2: lockFileV2{Version: lockFileVersionV2, Drivers: drivers}}
}

func v1Lock(infos ...lockInfo) parsedLockFile {
	lf := LockFile{Version: lockFileVersion, Drivers: infos, lockinfo: map[string]lockInfo{}}
	for _, info := range infos {
		lf.lockinfo[info.Name] = info
	}
	return parsedLockFile{Version: lockFileVersion, V1: lf}
}

func listOf(drivers map[string]driverSpec) DriversList { return DriversList{Drivers: drivers} }

func artifactTargets(d lockedDriver) map[resolution.Target]string {
	out := map[resolution.Target]string{}
	for _, a := range d.Artifacts {
		out[a.Target] = a.Hash
	}
	return out
}

func TestPlanResolvesAllPublishedTargets(t *testing.T) {
	f := newPlanFixture(t)
	planned, warnings, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), parsedLockFile{})
	require.NoError(t, err)
	assert.Empty(t, warnings)
	require.Len(t, planned, 1)

	pd := planned[0]
	assert.Equal(t, "1.1.0", pd.Entry.Version)
	assert.Equal(t, lockedSource{Type: lockSourceRegistry, URL: "https://registry.example.com"}, pd.Entry.Source)
	// The windows target publishes no hash and is not the current target.
	assert.Equal(t, map[resolution.Target]string{
		testSyncTarget(t, "linux_amd64"): lockHashPrefix + planHashC,
		testSyncTarget(t, "macos_arm64"): lockHashPrefix + planHashD,
	}, artifactTargets(pd.Entry))
	assert.Equal(t, planHashC, pd.Package.ArchiveSHA256)
	assert.Equal(t, "https://registry.example.com/alpha/1.1.0/alpha-linux.tar.gz", pd.Package.Path.String())
	for _, a := range pd.Entry.Artifacts {
		assert.Equal(t, "tar.gz", a.Format)
		assert.Equal(t, resolution.ArtifactLocationRegistryPath, a.Location.Kind)
	}
	assert.True(t, f.planner.indexLoaded)
	require.NoError(t, v2Lock(pd.Entry).V2.validate())
}

func TestPlanRecordsTargetsOfExactVersionOnly(t *testing.T) {
	f := newPlanFixture(t)
	// 1.0.0+b comes first, so a lookup that ignores build metadata finds it.
	index := `drivers:
  - name: Gamma
    path: gamma
    pkginfo:
      - version: v1.0.0+b
        packages:
          - platform: linux_amd64
            url: gamma/b/gamma-linux.tar.gz
            hash: sha256:` + planHashB + `
          - platform: macos_arm64
            url: gamma/b/gamma-macos.tar.gz
            hash: sha256:` + planHashC + `
      - version: v1.0.0+a
        packages:
          - platform: linux_amd64
            url: gamma/a/gamma-linux.tar.gz
            hash: sha256:` + planHashA + `
          - platform: windows_amd64
            url: gamma/a/gamma-windows.tar.gz
            hash: sha256:` + planHashD + `
`
	fetch := func() ([]dbc.Driver, error) {
		var decoded struct {
			Drivers []dbc.Driver `yaml:"drivers"`
		}
		if err := yaml.Unmarshal([]byte(index), &decoded); err != nil {
			return nil, err
		}
		for i := range decoded.Drivers {
			decoded.Drivers[i].Registry = &dbc.Registry{BaseURL: planRegistryURL}
		}
		return decoded.Drivers, nil
	}
	f.useIndex(testIndexFetcher(fetch))
	f.planner.registryIndex = testSingleIndexFetcher(func(dbc.Registry) ([]dbc.Driver, error) { return fetch() })
	list := listOf(map[string]driverSpec{"gamma": {}})

	v1 := v1Lock(lockInfo{Name: "gamma", Version: semver.MustParse("1.0.0+a"), Platform: planTarget, Checksum: planHashE})
	migrated, warnings, err := f.planner.plan(list, v1)
	require.NoError(t, err)
	require.Empty(t, warnings)
	require.Len(t, migrated, 1)
	assert.Equal(t, "1.0.0+a", migrated[0].Entry.Version)
	assert.Equal(t, planHashE, migrated[0].LibrarySHA256)
	// Record both artifacts of +a, and none from the +b variant.
	assert.ElementsMatch(t, []lockedArtifact{
		pathArtifact(t, "linux_amd64", "gamma/a/gamma-linux.tar.gz", planHashA),
		pathArtifact(t, "windows_amd64", "gamma/a/gamma-windows.tar.gz", planHashD),
	}, migrated[0].Entry.Artifacts)

	// Completing a v2 lock stays on the exact recorded version and source.
	entry := lockedAlpha("1.0.0+a")
	entry.Name = "gamma"
	planned, _, err := f.planner.plan(list, v2Lock(entry))
	require.NoError(t, err)
	require.Len(t, planned, 1)
	assert.Equal(t, "1.0.0+a", planned[0].Entry.Version)
	assert.Equal(t, planHashA, planned[0].Package.ArchiveSHA256)
	assert.Equal(t, map[resolution.Target]string{
		testSyncTarget(t, "linux_amd64"): lockHashPrefix + planHashA,
	}, artifactTargets(planned[0].Entry), "the macos artifact of 1.0.0+b is not recorded for 1.0.0+a")

	t.Run("complete changed declared platforms", func(t *testing.T) {
		f := newPlanFixture(t)
		f.planner.registryIndex = testSingleIndexFetcher(func(dbc.Registry) ([]dbc.Driver, error) { return fetch() })
		existing := pathArtifact(t, "linux_arm64", "gamma/recorded.tar.gz", planHashE)
		entry := entry
		entry.Artifacts = []lockedArtifact{existing}
		list := listWithPlatforms([]string{"linux_amd64", "windows_amd64"}, map[string]driverSpec{"gamma": {}})

		planned, warnings, err := f.planner.plan(list, v2Lock(entry))
		require.NoError(t, err)
		require.Empty(t, warnings)
		require.Len(t, planned, 1)
		result := planned[0]
		assert.Equal(t, entry.Source, result.Entry.Source)
		assert.Equal(t, entry.Version, result.Entry.Version)
		assert.Equal(t, "https://registry.example.com/gamma/a/gamma-linux.tar.gz", result.Package.Path.String())
		assert.Equal(t, planHashA, result.Package.ArchiveSHA256)
		assert.ElementsMatch(t, []lockedArtifact{
			existing,
			pathArtifact(t, "linux_amd64", "gamma/a/gamma-linux.tar.gz", planHashA),
			pathArtifact(t, "windows_amd64", "gamma/a/gamma-windows.tar.gz", planHashD),
		}, result.Entry.Artifacts)
		assert.False(t, f.planner.indexLoaded, "only the locked registry is queried")
	})

	f = newPlanFixture(t)
	f.planner.registryIndex = testSingleIndexFetcher(func(dbc.Registry) ([]dbc.Driver, error) {
		drivers, err := fetch()
		if err != nil {
			return nil, err
		}
		// A repeated entry for gamma also repeats the exact locked version.
		return append(drivers, drivers[0]), nil
	})
	_, _, err = f.planner.plan(list, v2Lock(entry))
	require.ErrorContains(t, err, "more than one record for locked version 1.0.0+a")
	assert.NotErrorIs(t, err, dbc.ErrPackageMiss)
}

func TestPlanPartialLockKeepsCurrentTargetWithoutHash(t *testing.T) {
	f := newPlanFixture(t)
	planned, _, err := f.planner.plan(listOf(map[string]driverSpec{"beta": {}}), parsedLockFile{})
	require.NoError(t, err)
	require.Len(t, planned, 1)

	// Only the current target is recorded; its hash is measured later.
	assert.Equal(t, map[resolution.Target]string{testSyncTarget(t, "linux_amd64"): ""}, artifactTargets(planned[0].Entry))
	assert.Empty(t, planned[0].Package.ArchiveSHA256)
}

func TestPlanSkipsMalformedSecondaryHash(t *testing.T) {
	f := newPlanFixture(t)
	planned, _, err := f.planner.plan(listOf(map[string]driverSpec{"bad": {}}), parsedLockFile{})
	require.NoError(t, err)
	require.Len(t, planned, 1)
	assert.Equal(t, map[resolution.Target]string{
		testSyncTarget(t, "linux_amd64"): lockHashPrefix + planHashA,
	}, artifactTargets(planned[0].Entry))
}

func TestPlanRejectsMalformedCurrentHash(t *testing.T) {
	f := newPlanFixture(t)
	_, _, err := f.planner.plan(listOf(map[string]driverSpec{"bad-current": {}}), parsedLockFile{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid archive hash")
}

func TestPlanUnknownDriverReportsRegistryErrors(t *testing.T) {
	f := newPlanFixture(t)
	f.registries = append(f.registries, dbc.Registry{BaseURL: must(url.Parse("https://backup.example.com"))})
	inner := f.defaultIndex
	f.useIndex(testIndexFetcher(func() ([]dbc.Driver, error) {
		drivers, _ := registryDrivers(inner())
		return drivers, &dbc.RegistryIndexError{Registry: &dbc.Registry{BaseURL: must(url.Parse("https://backup.example.com"))}, Err: errors.New("timeout")}
	}))
	_, _, err := f.planner.plan(listOf(map[string]driverSpec{"missing": {}}), parsedLockFile{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "driver `missing` not found")
	assert.Contains(t, err.Error(), "Some driver registries were unavailable")
	assert.Contains(t, err.Error(), "registry https://backup.example.com: timeout")
}

func TestPlanReplaysLockWithoutRegistryIndex(t *testing.T) {
	f := newPlanFixture(t)
	lock := v2Lock(lockedAlpha("1.0.0", pathArtifact(t, "linux_amd64", "alpha/1.0.0/alpha-linux.tar.gz", planHashA)))
	planned, warnings, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), lock)
	require.NoError(t, err)
	assert.Empty(t, warnings)
	require.Len(t, planned, 1)

	pd := planned[0]
	assert.Equal(t, "1.0.0", pd.Package.Version.String(), "the locked version wins over the newer 1.1.0")
	assert.Equal(t, planHashA, pd.Package.ArchiveSHA256)
	assert.Equal(t, "https://registry.example.com/alpha/1.0.0/alpha-linux.tar.gz", pd.Package.Path.String())
	assert.Equal(t, lock.V2.Drivers[0], pd.Entry)
	assert.False(t, f.planner.indexLoaded)
	assert.Empty(t, f.boundIndexed)
}

func TestPlanReplayUsesAbsoluteArtifactURL(t *testing.T) {
	f := newPlanFixture(t)
	abs := "https://mirror.example.net/alpha-linux.tar.gz"
	d := lockedAlpha("1.0.0", lockedArtifact{
		Target:   testSyncTarget(t, planTarget),
		Format:   "tar.gz",
		Location: resolution.ArtifactLocation{Kind: resolution.ArtifactLocationURL, Value: abs},
		Hash:     lockHashPrefix + planHashA,
	})
	planned, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), v2Lock(d))
	require.NoError(t, err)
	assert.Equal(t, abs, planned[0].Package.Path.String())
}

func TestPlanReplayBindsRegistry(t *testing.T) {
	lock := v2Lock(lockedAlpha("1.0.0", pathArtifact(t, "linux_amd64", "alpha/1.0.0/alpha-linux.tar.gz", planHashA)))
	for name, registries := range map[string][]dbc.Registry{
		"none":      {{BaseURL: must(url.Parse("https://other.example.com"))}},
		"ambiguous": {{BaseURL: planRegistryURL}, {BaseURL: must(url.Parse("https://REGISTRY.example.com/"))}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newPlanFixture(t)
			f.registries = registries
			_, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), lock)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "https://registry.example.com")
		})
	}
}

func TestPlanReplayRebindsCredentialsOfConfiguredRegistry(t *testing.T) {
	f := newPlanFixture(t)
	f.registries = []dbc.Registry{{BaseURL: must(url.Parse("https://user:SUPERSECRET@registry.example.com?token=SUPERSECRET"))}}
	lock := v2Lock(lockedAlpha("1.0.0", pathArtifact(t, "linux_amd64", "alpha/1.0.0/alpha-linux.tar.gz", planHashA)))
	planned, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), lock)
	require.NoError(t, err)
	assert.Equal(t, "https://user:SUPERSECRET@registry.example.com/alpha/1.0.0/alpha-linux.tar.gz?token=SUPERSECRET", planned[0].Package.Path.String())
	assert.NotContains(t, planned[0].Entry.Source.URL, "SUPERSECRET")
}

func TestPlanCompletesMissingTarget(t *testing.T) {
	f := newPlanFixture(t)
	existing := pathArtifact(t, "macos_arm64", "alpha/1.0.0/alpha-macos.tar.gz", planHashB)
	lock := v2Lock(lockedAlpha("1.0.0", existing))
	planned, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), lock)
	require.NoError(t, err)
	require.Len(t, planned, 1)

	assert.Equal(t, map[resolution.Target]string{
		testSyncTarget(t, "macos_arm64"): lockHashPrefix + planHashB,
		testSyncTarget(t, "linux_amd64"): lockHashPrefix + planHashA,
	}, artifactTargets(planned[0].Entry))
	assert.Equal(t, existing, planned[0].Entry.Artifacts[0], "existing artifacts stay unchanged")
	assert.Equal(t, planHashA, planned[0].Package.ArchiveSHA256)
	assert.Equal(t, "1.0.0", planned[0].Package.Version.String())
	assert.False(t, f.planner.indexLoaded, "only the bound registry's index is fetched")
	require.Len(t, f.boundIndexed, 1)
	assert.Equal(t, planRegistryURL.String(), f.boundIndexed[0].String())
	assert.Len(t, lock.V2.Drivers[0].Artifacts, 1, "the lock that was read is not modified")
}

func TestPlanCompletionWithoutPublishedHashMeasuresLater(t *testing.T) {
	f := newPlanFixture(t)
	d := lockedAlpha("1.1.0", pathArtifact(t, "macos_arm64", "alpha/1.1.0/alpha-macos.tar.gz", planHashD))
	d.Name = "beta"
	d.Version = "1.0.0"
	d.Artifacts = []lockedArtifact{pathArtifact(t, "macos_arm64", "beta/1.0.0/beta-macos.tar.gz", planHashD)}
	planned, _, err := f.planner.plan(listOf(map[string]driverSpec{"beta": {}}), v2Lock(d))
	require.NoError(t, err)
	assert.Equal(t, "", artifactTargets(planned[0].Entry)[testSyncTarget(t, "linux_amd64")])
	assert.Empty(t, planned[0].Package.ArchiveSHA256)
}

func TestPlanCompletionErrors(t *testing.T) {
	macos := pathArtifact(t, "macos_arm64", "alpha/1.0.0/alpha-macos.tar.gz", planHashB)

	t.Run("registry with query", func(t *testing.T) {
		f := newPlanFixture(t)
		f.registries = []dbc.Registry{{BaseURL: must(url.Parse("https://registry.example.com?tenant=SUPERSECRET"))}}
		_, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), v2Lock(lockedAlpha("1.0.0", macos)))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "lock it again")
		assert.NotContains(t, err.Error(), "SUPERSECRET")
		assert.Empty(t, f.boundIndexed)
	})
	t.Run("version missing from the index", func(t *testing.T) {
		f := newPlanFixture(t)
		_, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), v2Lock(lockedAlpha("0.9.0", macos)))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "0.9.0")
	})
	t.Run("version with other build metadata in the index", func(t *testing.T) {
		f := newPlanFixture(t)
		_, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), v2Lock(lockedAlpha("1.0.0+other", macos)))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "1.0.0+other")
	})
	t.Run("malformed hash of the current target", func(t *testing.T) {
		f := newPlanFixture(t)
		d := lockedAlpha("1.0.0", macos)
		d.Name = "bad-current"
		_, _, err := f.planner.plan(listOf(map[string]driverSpec{"bad-current": {}}), v2Lock(d))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid archive hash")
	})
}

func TestPlanNewEntryNeedsUniqueRegistry(t *testing.T) {
	f := newPlanFixture(t)
	f.registries = []dbc.Registry{
		{BaseURL: planRegistryURL},
		{BaseURL: must(url.Parse("https://user:SUPERSECRET@registry.example.com?tenant=SUPERSECRET"))},
	}
	_, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), parsedLockFile{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ambiguous")
	assert.NotContains(t, err.Error(), "SUPERSECRET")
}

func TestRedactURLSecrets(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"userinfo", `Get http://user:SECRET@host:8080/index.yaml: refused`, `Get http://host:8080/index.yaml: refused`},
		{"encoded userinfo", `registry https://us%40er:p%2Fw%3F@host/base: bad`, `registry https://host/base: bad`},
		{"percent-encoded query", `fetch https://host/a?token=abc%2Fdef&x=y%20z: 500`, `fetch https://host/a: 500`},
		{"multiple query values", `https://host/p?a=1&a=2&b=SECRET#frag failed`, `https://host/p failed`},
		{"query on bare host", `registry http://u:p@host?token=SECRET: x`, `registry http://host: x`},
		{"quoted URL with spaces", `Get "https://u:p@host/p?token=a b c": EOF`, `Get "https://host/p": EOF`},
		{"single quotes", `url 'http://u:p@host/p?t=a b' bad`, `url 'http://host/p' bad`},
		{"parenthesis", `(https://host/p?t=SECRET) closed`, `(https://host/p) closed`},
		{"several URLs", `http://a:b@one/x?k=v and HTTPS://c:d@two/y?k=w`, `http://one/x and HTTPS://two/y`},
		{"single quotes inside the query", `fetch https://host/a?token='SUPERSECRET': failed`, `fetch https://host/a': failed`},
		{"quoted URL with the other quote inside", `Get "https://host/a?token='SUPERSECRET'": dial`, `Get "https://host/a": dial`},
		{"brackets inside the query", `fetch https://host/a?token=(SUPERSECRET)x&y=<z> failed`, `fetch https://host/a failed`},
		{"escaped quotes inside the query", `Get "https://host/a?token=\"SUPERSECRET\"": EOF`, `Get "https://host/a": EOF`},
		{"no URL", `plain error: connection refused`, `plain error: connection refused`},
	}
	base := errors.New("base")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := redactURLSecrets(fmt.Errorf("%s: %w", tt.in, base), nil)
			assert.Equal(t, tt.want+": base", err.Error())
			assert.ErrorIs(t, err, base)
		})
	}
	assert.NoError(t, redactURLSecrets(nil, nil))
}

func TestRedactKnownRegistrySecrets(t *testing.T) {
	base := errors.New("base")
	registries := []dbc.Registry{
		{BaseURL: must(url.Parse("https://us%40er-name:p%2Fw%20SECRETPASS@host/base?token=abc%2FSECRETTOKEN&a=q7&other='SECRETQUOTE'"))},
		{BaseURL: nil},
	}
	secrets := registrySecrets(registries)
	assert.Contains(t, secrets, "q7", "short values are collected too")

	for _, text := range []string{
		"proxy rejected user us@er-name",
		"password p/w SECRETPASS was refused",
		"escaped p%2Fw+SECRETPASS and p%2Fw%20SECRETPASS",
		"token abc/SECRETTOKEN abc%2FSECRETTOKEN",
		"value 'SECRETQUOTE' leaked",
	} {
		err := redactURLSecrets(errors.New(text), secrets)
		assert.NotContains(t, err.Error(), "SECRET", text)
		assert.Contains(t, err.Error(), "REDACTED", text)
	}
	// A short secret cannot be replaced safely in place, so the whole
	// diagnostic is hidden while errors.Is still works.
	short := redactURLSecrets(fmt.Errorf("token q7 rejected: %w", base), secrets)
	assert.NotContains(t, short.Error(), "q7")
	assert.ErrorIs(t, short, base)
	assert.Equal(t, "no secret here", redactURLSecrets(errors.New("no secret here"), secrets).Error())
}

func TestPlanConstraintAndPrerelease(t *testing.T) {
	lock10 := v2Lock(lockedAlpha("1.0.0", pathArtifact(t, "linux_amd64", "alpha/1.0.0/alpha-linux.tar.gz", planHashA)))
	lockBeta := v2Lock(lockedAlpha("2.0.0-beta.1", pathArtifact(t, "linux_amd64", "alpha/2.0.0-beta.1/alpha-linux.tar.gz", planHashE)))

	tests := []struct {
		name        string
		spec        func(*testing.T) driverSpec
		lock        parsedLockFile
		wantVersion string
		wantIndex   int
	}{
		{"locked version satisfies constraint", func(t *testing.T) driverSpec { return driverSpec{Version: constraint(t, "^1.0")} }, lock10, "1.0.0", 0},
		{"constraint no longer satisfied", func(t *testing.T) driverSpec { return driverSpec{Version: constraint(t, ">=1.1")} }, lock10, "1.1.0", 1},
		{"no usable entry resolves the newest", func(t *testing.T) driverSpec { return driverSpec{} }, parsedLockFile{}, "1.1.0", 1},
		{"prerelease allowed picks the prerelease", func(t *testing.T) driverSpec {
			return driverSpec{Version: constraint(t, ">=1.0.0"), Prerelease: "allow"}
		}, parsedLockFile{}, "2.0.0-beta.1", 1},
		{"prerelease not allowed skips it", func(t *testing.T) driverSpec { return driverSpec{Version: constraint(t, ">=1.0.0")} }, parsedLockFile{}, "1.1.0", 1},
		{"locked prerelease stays when allowed", func(t *testing.T) driverSpec {
			return driverSpec{Version: constraint(t, ">=1.0.0"), Prerelease: "allow"}
		}, lockBeta, "2.0.0-beta.1", 0},
		{"locked prerelease dropped when not allowed", func(t *testing.T) driverSpec { return driverSpec{Version: constraint(t, ">=1.0.0")} }, lockBeta, "1.1.0", 1},
		{"locked prerelease without constraint needs allow", func(t *testing.T) driverSpec { return driverSpec{} }, lockBeta, "1.1.0", 1},
		{"locked prerelease without constraint when allowed", func(t *testing.T) driverSpec { return driverSpec{Prerelease: "allow"} }, lockBeta, "2.0.0-beta.1", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newPlanFixture(t)
			planned, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": tt.spec(t)}), tt.lock)
			require.NoError(t, err)
			assert.Equal(t, tt.wantVersion, planned[0].Package.Version.String())
			// A driver resolved again fetches only the registry with its
			// recorded signer; any other the merged index.
			assert.Equal(t, tt.wantIndex, len(f.boundIndexed))
		})
	}
}

func TestPlanV1Lock(t *testing.T) {
	const checksum = "1111111111111111111111111111111111111111111111111111111111111111"
	info := func(version, platform string) parsedLockFile {
		return v1Lock(lockInfo{Name: "alpha", Version: semver.MustParse(version), Platform: platform, Checksum: checksum})
	}
	tests := []struct {
		name        string
		spec        func(*testing.T) driverSpec
		lock        parsedLockFile
		wantVersion string
		wantProof   string
		wantWarning []string
	}{
		{"explicit prerelease keeps pin", func(t *testing.T) driverSpec { return driverSpec{Version: constraint(t, "=2.0.0-beta.1")} }, info("2.0.0-beta.1", planTarget), "2.0.0-beta.1", checksum, nil},
		{"same platform keeps pin and proof", func(*testing.T) driverSpec { return driverSpec{} }, info("1.0.0", planTarget), "1.0.0", checksum, nil},
		{"other platform drops proof", func(*testing.T) driverSpec { return driverSpec{} }, info("1.0.0", "macos_arm64"), "1.0.0", "",
			[]string{"alpha", "macos_arm64", "not recorded for this platform"}},
		{"empty platform drops proof", func(*testing.T) driverSpec { return driverSpec{} }, info("1.0.0", ""), "1.0.0", "",
			[]string{"alpha", "unknown", "not recorded for this platform"}},
		{"dropped pin drops proof", func(t *testing.T) driverSpec { return driverSpec{Version: constraint(t, ">=1.1")} }, info("1.0.0", planTarget), "1.1.0", "",
			[]string{"alpha", planTarget, "no longer satisfies"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newPlanFixture(t)
			planned, warnings, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": tt.spec(t)}), tt.lock)
			require.NoError(t, err)
			require.Len(t, planned, 1)
			assert.Equal(t, tt.wantVersion, planned[0].Package.Version.String())
			assert.Equal(t, tt.wantProof, planned[0].LibrarySHA256)
			assert.True(t, f.planner.indexLoaded, "v1 entries are resolved from the index")
			if tt.wantWarning == nil {
				assert.Empty(t, warnings)
				return
			}
			require.Len(t, warnings, 1)
			for _, want := range tt.wantWarning {
				assert.Contains(t, warnings[0], want)
			}
		})
	}

	t.Run("a pin keeps its build metadata", func(t *testing.T) {
		f := newPlanFixture(t)
		lock := v1Lock(lockInfo{Name: "alpha", Version: semver.MustParse("1.0.0+other")})
		_, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), lock)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "1.0.0+other")
	})
	t.Run("an entry without checksum warns about nothing", func(t *testing.T) {
		f := newPlanFixture(t)
		lock := v1Lock(lockInfo{Name: "alpha", Version: semver.MustParse("1.0.0")})
		planned, warnings, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), lock)
		require.NoError(t, err)
		assert.Empty(t, warnings)
		assert.Empty(t, planned[0].LibrarySHA256)
		assert.Equal(t, "1.0.0", planned[0].Package.Version.String())
	})
}

func TestPlanOrderIsDeterministic(t *testing.T) {
	f := newPlanFixture(t)
	specs := map[string]driverSpec{"beta": {}, "alpha": {}}
	for range 5 {
		planned, _, err := f.planner.plan(listOf(specs), parsedLockFile{})
		require.NoError(t, err)
		require.Len(t, planned, 2)
		assert.Equal(t, "alpha", planned[0].Name)
		assert.Equal(t, "beta", planned[1].Name)
	}
}

func TestPlanLocalErrorsStayReadableWithQueryRegistry(t *testing.T) {
	queryReg := must(url.Parse("https://registry.example.com?v=1"))
	queryPlanFixture := func(t *testing.T) *planFixture {
		f := newPlanFixture(t)
		f.registries = []dbc.Registry{{BaseURL: queryReg}}
		decode := func() ([]dbc.Driver, error) {
			var decoded struct {
				Drivers []dbc.Driver `yaml:"drivers"`
			}
			if err := yaml.Unmarshal([]byte(planIndexYAML), &decoded); err != nil {
				return nil, err
			}
			reg := &dbc.Registry{BaseURL: queryReg}
			for i := range decoded.Drivers {
				decoded.Drivers[i].Registry = reg
			}
			return decoded.Drivers, nil
		}
		f.useIndex(testIndexFetcher(decode))
		return f
	}

	t.Run("missing version constraint", func(t *testing.T) {
		f := queryPlanFixture(t)
		_, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {Version: constraint(t, "=0.9.0")}}), parsedLockFile{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "0.9.0")
		assert.NotContains(t, err.Error(), "details are hidden")
	})
	t.Run("invalid archive hash when resolving", func(t *testing.T) {
		f := queryPlanFixture(t)
		_, _, err := f.planner.plan(listOf(map[string]driverSpec{"bad-current": {}}), parsedLockFile{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid archive hash")
		assert.NotContains(t, err.Error(), "details are hidden")
	})
	t.Run("invalid archive hash when completing lock", func(t *testing.T) {
		// Lock completion needs a registry without a query string; keep a
		// query-bearing registry configured to ensure it does not over-redact.
		extraQuery := must(url.Parse("https://other.example.com?v=1"))
		f := newPlanFixture(t)
		f.registries = []dbc.Registry{{BaseURL: planRegistryURL}, {BaseURL: extraQuery}}
		d := lockedAlpha("1.0.0", pathArtifact(t, "macos_arm64", "alpha/1.0.0/alpha-macos.tar.gz", planHashB))
		d.Name = "bad-current"
		_, _, err := f.planner.plan(listOf(map[string]driverSpec{"bad-current": {}}), v2Lock(d))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid archive hash")
		assert.NotContains(t, err.Error(), "details are hidden")
	})
}

func TestPlanFromLockRedactsRegistryPublishedPackageURL(t *testing.T) {
	const token = "SUPERSECRET"
	regURL := must(url.Parse("https://user:" + token + "@registry.example.com"))
	f := newPlanFixture(t)
	f.registries = []dbc.Registry{{BaseURL: regURL}}
	badIndex := func() ([]dbc.Driver, error) {
		var decoded struct {
			Drivers []dbc.Driver `yaml:"drivers"`
		}
		if err := yaml.Unmarshal([]byte(`drivers:
  - name: Alpha
    path: alpha
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: linux_amd64
            url: http://%31.invalid/SUPERSECRET/archive
`), &decoded); err != nil {
			return nil, err
		}
		for i := range decoded.Drivers {
			decoded.Drivers[i].Registry = &dbc.Registry{BaseURL: regURL}
		}
		return decoded.Drivers, nil
	}
	f.planner.registryIndex = testSingleIndexFetcher(func(r dbc.Registry) ([]dbc.Driver, error) {
		f.boundIndexed = append(f.boundIndexed, r.BaseURL)
		return badIndex()
	})
	macos := pathArtifact(t, "macos_arm64", "alpha/1.0.0/alpha-macos.tar.gz", planHashB)
	_, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), v2Lock(lockedAlpha("1.0.0", macos)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "complete the lock entry")
	assert.Contains(t, err.Error(), "invalid package URL")
	assert.NotContains(t, err.Error(), token)
}

func TestPlanResolveRedactsRegistryPublishedArtifactPath(t *testing.T) {
	const token = "SUPERSECRET"
	regURL := must(url.Parse("https://user:" + token + "@registry.example.com"))
	f := newPlanFixture(t)
	f.registries = []dbc.Registry{{BaseURL: regURL}}
	customYAML := `drivers:
  - name: Leaky
    path: leaky
    pkginfo:
      - version: v1.0.0
        packages:
          - platform: linux_amd64
            url: leaky/` + token + `\bad.tar.gz
            hash: sha256:` + planHashA + `
`
	decode := func() ([]dbc.Driver, error) {
		var decoded struct {
			Drivers []dbc.Driver `yaml:"drivers"`
		}
		if err := yaml.Unmarshal([]byte(customYAML), &decoded); err != nil {
			return nil, err
		}
		for i := range decoded.Drivers {
			decoded.Drivers[i].Registry = &dbc.Registry{BaseURL: regURL}
		}
		return decoded.Drivers, nil
	}
	f.useIndex(testIndexFetcher(decode))
	_, _, err := f.planner.plan(listOf(map[string]driverSpec{"leaky": {}}), parsedLockFile{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot record artifact location")
	assert.NotContains(t, err.Error(), token)
	assert.NotContains(t, err.Error(), "user:")
}

func TestPlanRegistryFetchErrorsStillRedactSecrets(t *testing.T) {
	f := newPlanFixture(t)
	f.registries = []dbc.Registry{{BaseURL: must(url.Parse("https://registry.example.com?token=SUPERSECRET"))}}
	f.useIndex(testIndexFetcher(func() ([]dbc.Driver, error) {
		return nil, errors.New("registry https://registry.example.com?token=SUPERSECRET: connection refused")
	}))
	_, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), parsedLockFile{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "connection refused")
	assert.NotContains(t, err.Error(), "SUPERSECRET")
}

// TestPlanNamesTheDriverThatNeedsARegistry pins that, without any
// registry, the error names the driver that has no source.
func TestPlanNamesTheDriverThatNeedsARegistry(t *testing.T) {
	f := newPlanFixture(t)
	f.useIndex(testIndexFetcher(func() ([]dbc.Driver, error) { return nil, errNoRegistries }))
	_, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), parsedLockFile{})
	require.ErrorIs(t, err, errNoRegistries)
	assert.Contains(t, err.Error(), "driver alpha has no source, so it needs a registry")
}

func TestPlanFailsWhenNoRegistryDelivers(t *testing.T) {
	f := newPlanFixture(t)
	f.useIndex(testIndexFetcher(func() ([]dbc.Driver, error) { return nil, errors.New("connection refused") }))
	_, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), parsedLockFile{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "error getting driver list")
	assert.Contains(t, err.Error(), "connection refused")
}

// TestCheckSourceContinuity pins that the signer, not the type of the source,
// decides whether a locked driver may move to another source: an explicit
// change of source keeps the same key, and every unsigned source is a signer
// of its own.
func TestCheckSourceContinuity(t *testing.T) {
	registry := lockedSource{Type: lockSourceRegistry, URL: "https://registry.example.com"}
	http := lockedSource{Type: lockSourceHTTP, TemplateSHA256: planHashA}
	key := testSigner
	other := lockedSigner{Type: lockSignerOpenPGP, Fingerprint: otherFingerprint}
	none := lockedSigner{Type: lockSignerNone}

	for _, dir := range []struct {
		name     string
		from, to lockedSource
	}{
		{"http to registry", http, registry},
		{"registry to http", registry, http},
	} {
		for _, tc := range []struct {
			name      string
			from, to  lockedSigner
			wantError string
		}{
			{"same key", key, key, ""},
			{"another key", key, other, "would now be verified with the signing key " + otherFingerprint},
			{"signed to unsigned", key, none, "would now be verified with no signing key"},
			{"unsigned to signed", none, key, "the lock file pins no signing key"},
			{"unsigned to unsigned", none, none, "which is another signer"},
		} {
			t.Run(dir.name+"/"+tc.name, func(t *testing.T) {
				old := lockedDriver{Name: "drv", Signer: tc.from, Source: dir.from}
				now := lockedDriver{Name: "drv", Signer: tc.to, Source: dir.to}
				planner := syncPlanner{}
				pd := plannedDriver{Name: "drv", Entry: now}
				err := planner.acceptSignerChange(&pd, old, true, false)
				if tc.wantError == "" {
					assert.NoError(t, err)
					return
				}
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantError)
				assert.Contains(t, err.Error(), "dbc lock --allow-signer-change drv")
				assert.Contains(t, err.Error(), "the lock file was not changed")
			})
		}
	}

	t.Run("the same unsigned source", func(t *testing.T) {
		for _, src := range []lockedSource{registry, http} {
			d := lockedDriver{Name: "drv", Signer: none, Source: src}
			planner := syncPlanner{}
			assert.NoError(t, planner.acceptSignerChange(&plannedDriver{Name: "drv", Entry: d}, d, true, false))
		}
	})
}

func TestPlanRecordsAndPinsTheSigner(t *testing.T) {
	columnar, err := dbc.ColumnarSigningKey()
	require.NoError(t, err)

	t.Run("fresh resolution records the key of the source", func(t *testing.T) {
		f := newPlanFixture(t)
		planned, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), parsedLockFile{})
		require.NoError(t, err)
		assert.Same(t, columnar, planned[0].Signer.key)
		assert.Equal(t, lockedSigner{Type: lockSignerOpenPGP, Fingerprint: columnar.Fingerprint()}, planned[0].Entry.Signer)
	})

	t.Run("v1 lock upgrade records the key of the source", func(t *testing.T) {
		f := newPlanFixture(t)
		lock := v1Lock(lockInfo{Name: "alpha", Version: semver.MustParse("1.0.0"), Platform: "linux_amd64"})
		planned, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), lock)
		require.NoError(t, err)
		assert.Equal(t, columnar.Fingerprint(), planned[0].Entry.Signer.Fingerprint)
	})

	t.Run("replay uses the pinned key", func(t *testing.T) {
		f := newPlanFixture(t)
		lock := v2Lock(lockedAlpha("1.0.0", pathArtifact(t, "linux_amd64", "alpha/1.0.0/alpha-linux.tar.gz", planHashA)))
		planned, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), lock)
		require.NoError(t, err)
		assert.Same(t, columnar, planned[0].Signer.key)
		assert.False(t, f.planner.indexLoaded)
	})

	t.Run("completing a missing target keeps the signer", func(t *testing.T) {
		f := newPlanFixture(t)
		lock := v2Lock(lockedAlpha("1.0.0", pathArtifact(t, "macos_arm64", "alpha/1.0.0/alpha-macos.tar.gz", planHashB)))
		planned, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), lock)
		require.NoError(t, err)
		assert.Equal(t, testSigner, planned[0].Entry.Signer)
		assert.Same(t, columnar, planned[0].Signer.key)
	})

	t.Run("an untrusted pin fails before any registry access", func(t *testing.T) {
		f := newPlanFixture(t)
		d := lockedAlpha("1.0.0", pathArtifact(t, "macos_arm64", "alpha/1.0.0/alpha-macos.tar.gz", planHashB))
		d.Signer.Fingerprint = otherFingerprint
		_, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {}}), v2Lock(d))
		require.Error(t, err)
		assert.Contains(t, err.Error(), otherFingerprint)
		assert.Contains(t, err.Error(), "the configuration of its source selects the signing key "+columnar.Fingerprint())
		assert.Contains(t, err.Error(), "dbc lock --upgrade-driver alpha --allow-signer-change alpha")
		assert.False(t, f.planner.indexLoaded)
		assert.Empty(t, f.boundIndexed)
	})

	t.Run("resolving again may not replace the pin", func(t *testing.T) {
		f := newPlanFixture(t)
		d := lockedAlpha("1.0.0", pathArtifact(t, "linux_amd64", "alpha/1.0.0/alpha-linux.tar.gz", planHashA))
		d.Signer.Fingerprint = otherFingerprint
		spec := driverSpec{Version: constraint(t, ">=1.1")}
		_, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": spec}), v2Lock(d))
		require.Error(t, err)
		// The locked version no longer satisfies the constraint, so the driver
		// is resolved again, but only from registries with the locked key;
		// the only registry now has the Columnar key.
		assert.Contains(t, err.Error(), "no configured registry has the signer of the lock file (openpgp "+otherFingerprint+")")
		assert.Contains(t, err.Error(), "is now configured with openpgp "+columnar.Fingerprint())
		assert.False(t, f.planner.indexLoaded)
		assert.Empty(t, f.boundIndexed)
		assert.NotContains(t, err.Error(), "configuration of its source selects")
		assert.Contains(t, err.Error(), "dbc lock --allow-signer-change alpha")
	})
}

func TestPlanFallbackRegistryReplay(t *testing.T) {
	f := newPlanFixture(t)
	fallbackURL, err := url.Parse("https://fallback.example.com")
	require.NoError(t, err)
	f.registries = append(f.registries, dbc.Registry{BaseURL: fallbackURL})
	fallbackRegistry := f.registries[1]
	originalIndex := f.defaultIndex
	f.useIndex(testIndexFetcher(func() ([]dbc.Driver, error) {
		drivers, err := registryDrivers(originalIndex())
		if err != nil {
			return nil, err
		}
		// pretend there's no versions in the first registry
		first := drivers[0]
		first.PkgInfo = nil
		drivers[0].Registry = &fallbackRegistry
		return []dbc.Driver{first, drivers[0]}, nil
	}))
	list := listOf(map[string]driverSpec{"alpha": {}})
	planned, _, err := f.planner.plan(list, parsedLockFile{})
	require.NoError(t, err)
	require.Len(t, planned, 1)
	// we should have used the fallback registry
	assert.Equal(t, fallbackURL.String(), planned[0].Entry.Source.URL)

	// Each later plan is a new operation, which fetches the indexes again.
	newOperation := func() {
		f.planner.indexLoaded, f.planner.mergedIndex, f.planner.indexErr = false, nil, nil
		f.planner.indexes, f.boundIndexed = nil, nil
	}

	// swap the registry order
	f.registries[0], f.registries[1] = f.registries[1], f.registries[0]

	// we should still use the same registry, without fetching any index
	newOperation()
	replayed, _, err := f.planner.plan(list, v2Lock(planned[0].Entry))
	require.NoError(t, err)
	assert.Equal(t, planned[0].Entry, replayed[0].Entry)
	assert.Empty(t, f.boundIndexed)
	assert.False(t, f.planner.indexLoaded)

	incomplete := planned[0].Entry
	incomplete.Artifacts = nil
	newOperation()
	boundIndex := f.planner.registryIndex
	f.planner.registryIndex = testSingleIndexFetcher(func(registry dbc.Registry) ([]dbc.Driver, error) {
		drivers, err := registryDrivers(boundIndex(registry))
		for i := range drivers {
			drivers[i].Registry = &registry
		}
		return drivers, err
	})
	completed, _, err := f.planner.plan(list, v2Lock(incomplete))
	require.NoError(t, err)
	require.Len(t, completed, 1)
	assert.Equal(t, planned[0].Entry.Version, completed[0].Entry.Version)
	assert.Equal(t, planned[0].Entry.Source, completed[0].Entry.Source)
	require.Len(t, f.boundIndexed, 1)
	assert.Equal(t, fallbackURL.String(), f.boundIndexed[0].String())
	assert.False(t, f.planner.indexLoaded)
}

// signedRegistryFixture is a plan fixture whose one registry has the given
// signing policy.
func signedRegistryFixture(t *testing.T, policy dbc.SigningPolicy) *planFixture {
	f := newPlanFixture(t)
	f.registries = []dbc.Registry{{BaseURL: planRegistryURL, Signing: policy}}
	return f
}

func testSigningKey(t *testing.T, name string) *dbc.SigningKey {
	t.Helper()
	key, err := dbc.NewOpenPGPSigningKey([]byte(armoredTestKey(t, name)))
	require.NoError(t, err)
	return key
}

func TestPlanUsesTheKeyOfTheRegistry(t *testing.T) {
	acme := testSigningKey(t, "acme")
	alpha := listOf(map[string]driverSpec{"alpha": {}})

	t.Run("a custom key is recorded and replayed", func(t *testing.T) {
		f := signedRegistryFixture(t, dbc.SignWith(acme))
		planned, _, err := f.planner.plan(alpha, parsedLockFile{})
		require.NoError(t, err)
		assert.Same(t, acme, planned[0].Signer.key)
		assert.Equal(t, lockedSigner{Type: lockSignerOpenPGP, Fingerprint: acme.Fingerprint()}, planned[0].Entry.Signer)

		replayed, _, err := f.planner.plan(alpha, v2Lock(planned[0].Entry))
		require.NoError(t, err)
		assert.Same(t, acme, replayed[0].Signer.key)
	})

	t.Run("an unsigned registry is recorded as none and not verified", func(t *testing.T) {
		f := signedRegistryFixture(t, dbc.Unsigned())
		planned, _, err := f.planner.plan(alpha, parsedLockFile{})
		require.NoError(t, err)
		assert.True(t, planned[0].Signer.unsigned)
		assert.Equal(t, lockedSigner{Type: lockSignerNone}, planned[0].Entry.Signer)
		assert.Nil(t, signatureVerifier(planned[0].Signer, false))

		replayed, _, err := f.planner.plan(alpha, v2Lock(planned[0].Entry))
		require.NoError(t, err)
		assert.True(t, replayed[0].Signer.unsigned)
	})

	// A lock entry cannot turn verification off or change the key on its
	// own: replaying it needs the configuration to select the same signer.
	for _, tt := range []struct {
		name           string
		locked, config dbc.SigningPolicy
		want           string
	}{
		{"none locked, key configured", dbc.Unsigned(), dbc.SignWith(acme), "pins no signing key (an unsigned source), but the configuration of its source selects the signing key " + acme.Fingerprint()},
		{"key locked, unsigned configured", dbc.SignWith(acme), dbc.Unsigned(), "selects no signing key"},
		{"custom key locked, Columnar configured", dbc.SignWith(acme), dbc.SigningPolicy{}, "pins the signing key " + acme.Fingerprint()},
		{"key locked, other key configured", dbc.SignWith(acme), dbc.SignWith(testSigningKey(t, "other")), "pins the signing key " + acme.Fingerprint()},
	} {
		t.Run(tt.name, func(t *testing.T) {
			planned, _, err := signedRegistryFixture(t, tt.locked).planner.plan(alpha, parsedLockFile{})
			require.NoError(t, err)
			f := signedRegistryFixture(t, tt.config)
			_, _, err = f.planner.plan(alpha, v2Lock(planned[0].Entry))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
			assert.False(t, f.planner.indexLoaded)
			assert.Empty(t, f.boundIndexed)
		})
	}

	t.Run("resolving again may not switch to unsigned", func(t *testing.T) {
		planned, _, err := signedRegistryFixture(t, dbc.SignWith(acme)).planner.plan(alpha, parsedLockFile{})
		require.NoError(t, err)
		d := planned[0].Entry
		// The locked version no longer satisfies the constraint, so the
		// driver is resolved again.
		d.Version = "1.0.0"
		spec := driverSpec{Version: constraint(t, ">=1.1")}
		_, _, err = signedRegistryFixture(t, dbc.Unsigned()).planner.plan(listOf(map[string]driverSpec{"alpha": spec}), v2Lock(d))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "is now configured as unsigned")
	})

	t.Run("a key that cannot be loaded fails before any registry access", func(t *testing.T) {
		dir := t.TempDir()
		listPath := filepath.Join(dir, "dbc.toml")
		require.NoError(t, os.WriteFile(listPath, []byte(
			"[signing_keys.acme]\ntype = 'openpgp'\npublic_key_file = 'missing.asc'\n"+
				"[[registries]]\nurl = '"+planRegistryURL.String()+"'\nsigning_key = 'acme'\n"), 0o600))
		cfg, err := dbc.LoadProjectConfig(listPath)
		require.NoError(t, err)
		project, err := dbc.NewClient(dbc.WithProjectConfig(cfg))
		require.NoError(t, err)
		f := signedRegistryFixture(t, project.Registries()[0].Signing)
		planned, _, err := signedRegistryFixture(t, dbc.SigningPolicy{}).planner.plan(alpha, parsedLockFile{})
		require.NoError(t, err)
		_, _, err = f.planner.plan(alpha, v2Lock(planned[0].Entry))
		require.Error(t, err)
		assert.ErrorIs(t, err, os.ErrNotExist)
		assert.Contains(t, err.Error(), "could not load the signing key")
		assert.False(t, f.planner.indexLoaded)
		assert.Empty(t, f.boundIndexed)

		_, _, err = f.planner.plan(alpha, parsedLockFile{})
		assert.ErrorIs(t, err, os.ErrNotExist)
	})
}

// One plan verifies all drivers of a registry with the same certificate,
// even when the key file changes while the plan runs.
func TestPlanLoadsTheKeyOfARegistryOnce(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "acme.asc")
	require.NoError(t, os.WriteFile(keyPath, []byte(armoredTestKey(t, "first")), 0o600))
	listPath := filepath.Join(dir, "dbc.toml")
	require.NoError(t, os.WriteFile(listPath, []byte(
		"[signing_keys.acme]\ntype = 'openpgp'\npublic_key_file = 'acme.asc'\n"+
			"[[registries]]\nurl = '"+planRegistryURL.String()+"'\nsigning_key = 'acme'\n"), 0o600))
	cfg, err := dbc.LoadProjectConfig(listPath)
	require.NoError(t, err)
	c, err := dbc.NewClient(dbc.WithProjectConfig(cfg))
	require.NoError(t, err)
	f := signedRegistryFixture(t, c.Registries()[0].Signing)
	bound, err := f.planner.bind("alpha", "https://registry.example.com")
	require.NoError(t, err)

	first, err := f.planner.signerFor("alpha", bound.Registry.Signing)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(keyPath, []byte(armoredTestKey(t, "second")), 0o600))
	second, err := f.planner.signerFor("beta", bound.Registry.Signing)
	require.NoError(t, err)
	assert.Same(t, first.key, second.key)
}

// When the first registry has no version of a driver and a later one is
// selected, the key of the selected registry is recorded and pinned. That
// fallback is only allowed between registries with the same certificate.
func TestPlanFallbackRegistryUsesItsKey(t *testing.T) {
	acme := testSigningKey(t, "acme")
	fallbackURL := must(url.Parse("https://fallback.example.com"))
	alpha := listOf(map[string]driverSpec{"alpha": {}})
	fixture := func(t *testing.T, first, fallback dbc.SigningPolicy) *planFixture {
		f := newPlanFixture(t)
		f.registries[0].Signing = first
		f.registries = append(f.registries, dbc.Registry{BaseURL: fallbackURL, Signing: fallback})
		originalIndex := f.defaultIndex
		f.useIndex(testIndexFetcher(func() ([]dbc.Driver, error) {
			drivers, err := registryDrivers(originalIndex())
			if err != nil {
				return nil, err
			}
			first := drivers[0]
			first.PkgInfo = nil
			fallback := f.registries[1]
			drivers[0].Registry = &fallback
			return []dbc.Driver{first, drivers[0]}, nil
		}))
		return f
	}

	f := fixture(t, dbc.SignWith(acme), dbc.SignWith(acme))
	planned, _, err := f.planner.plan(alpha, parsedLockFile{})
	require.NoError(t, err)
	require.Len(t, planned, 1)
	assert.Equal(t, fallbackURL.String(), planned[0].Entry.Source.URL)
	assert.Same(t, acme, planned[0].Signer.key)
	assert.Equal(t, lockedSigner{Type: lockSignerOpenPGP, Fingerprint: acme.Fingerprint()}, planned[0].Entry.Signer)

	// Replay keeps the registry and its key, also when the order changes.
	f.registries[0], f.registries[1] = f.registries[1], f.registries[0]
	replayed, _, err := f.planner.plan(alpha, v2Lock(planned[0].Entry))
	require.NoError(t, err)
	assert.Same(t, acme, replayed[0].Signer.key)

	// With another key on the first registry, the fallback is a conflict.
	f = fixture(t, dbc.SigningPolicy{}, dbc.SignWith(acme))
	_, _, err = f.planner.plan(alpha, parsedLockFile{})
	var conflict *dbc.SignerConflictError
	require.ErrorAs(t, err, &conflict)
	assert.Contains(t, err.Error(), sourceHint)

	// The key of the first registry does not apply to the fallback one.
	f = fixture(t, dbc.SignWith(acme), dbc.SigningPolicy{})
	_, _, err = f.planner.plan(alpha, v2Lock(planned[0].Entry))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "pins the signing key "+acme.Fingerprint())
}

// Every unsigned registry is a signer of its own, so a driver locked from one
// is not resolved again from another, while the same registry, or a registry
// with the same key, keeps working.
func TestPlanKeepsTheUnsignedRegistryOfALockEntry(t *testing.T) {
	otherURL := must(url.Parse("https://other.example.com"))
	acme := testSigningKey(t, "acme")
	upgrade := func(source *driverSource) DriversList {
		return listOf(map[string]driverSpec{"alpha": {Version: constraint(t, ">=1.1.0"), Source: source}})
	}
	// fixture configures the lock's registry and another one with policy,
	// which both list alpha; only the other one does when moved.
	fixture := func(t *testing.T, policy dbc.SigningPolicy, moved bool) *planFixture {
		f := newPlanFixture(t)
		f.registries[0].Signing = policy
		f.registries = append(f.registries, dbc.Registry{BaseURL: otherURL, Signing: policy})
		original := f.defaultIndex
		f.useIndex(testIndexFetcher(func() ([]dbc.Driver, error) {
			drivers, err := registryDrivers(original())
			other := f.registries[1]
			copies := slices.Clone(drivers)
			for i := range copies {
				copies[i].Registry = &other
			}
			if moved {
				return copies, err
			}
			return append(drivers, copies...), err
		}))
		return f
	}
	entry := lockedAlpha("1.0.0", pathArtifact(t, planTarget, "alpha/1.0.0/alpha-linux.tar.gz", planHashA))
	unsignedEntry := entry
	unsignedEntry.Signer = lockedSigner{Type: lockSignerNone}

	// Only another unsigned registry has alpha now. It is not searched, as
	// it is another signer.
	f := fixture(t, dbc.Unsigned(), true)
	_, _, err := f.planner.plan(upgrade(nil), v2Lock(unsignedEntry))
	require.ErrorIs(t, err, dbc.ErrPackageMiss)
	assert.Contains(t, err.Error(), "only the registries with the signer of the lock file (the unsigned registry "+planRegistryURL.String()+") were searched")
	// The constraint already resolves the driver again, so no upgrade option.
	assert.Contains(t, err.Error(), "run `dbc lock --allow-signer-change alpha`; to move it to another unsigned registry, first set the driver's source to that registry")
	assert.Equal(t, []*url.URL{planRegistryURL}, f.boundIndexed)

	// Approving the change searches every registry, but moving between
	// unsigned registries still needs the destination declared.
	f = fixture(t, dbc.Unsigned(), true)
	f.planner.update.allowSigners = lockDriverNames{"alpha"}
	_, _, err = f.planner.plan(upgrade(nil), v2Lock(unsignedEntry))
	require.ErrorContains(t, err, "would now come from the unsigned registry "+otherURL.String())
	assert.Contains(t, err.Error(), "declare the destination registry")

	// Choosing the other registry as the source does not allow it either.
	f = fixture(t, dbc.Unsigned(), false)
	f.planner.allowSourceChange = true
	other := otherURL.String()
	_, _, err = f.planner.plan(upgrade(&driverSource{Type: sourceTypeRegistry, URL: &other}), v2Lock(unsignedEntry))
	require.ErrorContains(t, err, "would now come from the unsigned registry "+other)

	// The same unsigned registry resolves the driver again.
	f = fixture(t, dbc.Unsigned(), false)
	planned, _, err := f.planner.plan(upgrade(nil), v2Lock(unsignedEntry))
	require.NoError(t, err)
	assert.Equal(t, "1.1.0", planned[0].Entry.Version)

	// A registry with the same key is the same signer for the lock file.
	keyed := entry
	keyed.Signer = lockedSigner{Type: lockSignerOpenPGP, Fingerprint: acme.Fingerprint()}
	f = fixture(t, dbc.SignWith(acme), true)
	planned, _, err = f.planner.plan(upgrade(nil), v2Lock(keyed))
	require.NoError(t, err)
	assert.Equal(t, other, planned[0].Entry.Source.URL)
}

func TestPlanMissingV1VersionStopsMigration(t *testing.T) {
	for _, declarePlatforms := range []bool{false, true} {
		t.Run(fmt.Sprintf("declared=%t", declarePlatforms), func(t *testing.T) {
			f := newPlanFixture(t)
			drivers := map[string]driverSpec{"alpha": {}}
			list := listOf(drivers)
			if declarePlatforms {
				list = listWithPlatforms([]string{planTarget}, drivers)
			}
			pin := semver.MustParse("1.0.0+unlisted")
			lock := v1Lock(lockInfo{Name: "alpha", Version: pin, Platform: planTarget, Checksum: planHashE})
			planned, _, err := f.planner.plan(list, lock)
			assert.True(t, f.planner.indexLoaded)
			require.ErrorContains(t, err, "version 1.0.0+unlisted recorded in the version 1 lock file was not found")
			assert.ErrorContains(t, err, "run `dbc lock --upgrade-driver alpha`")
			assert.Empty(t, planned)

			f = newPlanFixture(t)
			f.planner.update.drivers = lockDriverNames{"alpha"}
			planned, warnings, err := f.planner.plan(list, lock)
			require.NoError(t, err)
			require.Len(t, planned, 1)
			assert.Equal(t, "1.1.0", planned[0].Entry.Version)
			assert.Empty(t, planned[0].LibrarySHA256)
			assert.Contains(t, warnings, "warning: driver alpha: version 1.1.0 was selected instead of version 1.0.0+unlisted, ignoring the checksum in the lock file")
		})
	}
}

func TestPlanMissingV1DriverReportsUnavailableRegistry(t *testing.T) {
	f := newPlanFixture(t)
	f.registries = append(f.registries, dbc.Registry{BaseURL: must(url.Parse("https://backup.example.com"))})
	inner := f.defaultIndex
	f.useIndex(testIndexFetcher(func() ([]dbc.Driver, error) {
		drivers, _ := registryDrivers(inner())
		return drivers, &dbc.RegistryIndexError{
			Registry: &dbc.Registry{BaseURL: must(url.Parse("https://backup.example.com"))},
			Err:      errors.New("timeout"),
		}
	}))
	list := listWithPlatforms([]string{planTarget}, map[string]driverSpec{"missing": {}})
	lock := v1Lock(lockInfo{Name: "missing", Version: semver.MustParse("1.0.0")})
	_, _, err := f.planner.plan(list, lock)
	require.ErrorContains(t, err, "version 1.0.0 recorded in the version 1 lock file was not found")
	assert.ErrorContains(t, err, "registry https://backup.example.com: timeout")
	assert.ErrorContains(t, err, "run `dbc lock --upgrade-driver missing`")
}
