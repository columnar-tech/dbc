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
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc/internal/registryindex"
	"github.com/columnar-tech/dbc/internal/resolution"
)

// Index is a snapshot of the ordered registry entries and any partial fetch
// failures. Obtain it from [Client.FetchIndex] or [Client.FetchRegistryIndex].
// External tests can use [NewClient] with [WithRegistries] and [WithHTTPClient],
// backed by an httptest server or a stub HTTP transport.
type Index = *registryindex.Snapshot[Driver]

// Request describes a registry selection. A nil Targets slice accepts any
// target. A non-nil slice requires all of its targets in the same build record.
type Request struct {
	Name            string
	Constraint      string
	Exact           *semver.Version
	AllowPrerelease bool
	Targets         []string
}

// Selection holds a single winning registry version and the available
// versions discovered in the same trust boundary.
type Selection struct {
	driver   Driver
	record   pkginfo
	found    bool
	versions []string
	warning  string
	yanked   *semver.Version
}

// Driver returns the winning driver with only the chosen version record, or
// a zero Driver when there was no winner.
func (s Selection) Driver() Driver {
	if s.record.Version == nil {
		return Driver{}
	}
	driver := s.driver
	record := s.record
	record.Version = new(*record.Version)
	record.Packages = slices.Clone(record.Packages)
	driver.PkgInfo = []pkginfo{record}
	driver.URLs = slices.Clone(driver.URLs)
	if driver.Registry != nil {
		registry := copyRegistryMetadata(driver.Registry)
		driver.Registry = &registry
	}
	return driver
}

func copyRegistryMetadata(registry *Registry) Registry {
	copy := *registry
	copy.Drivers = nil
	if copy.BaseURL != nil {
		copy.BaseURL = new(*copy.BaseURL)
	}
	return copy
}

// copyIndexFailures keeps the failed registries' signing policies private to
// the snapshot even when a caller inspects or modifies a returned error.
func copyIndexFailures(err error) error {
	switch e := err.(type) {
	case *RegistryIndexError:
		copy := *e
		if e.Registry != nil {
			registry := copyRegistryMetadata(e.Registry)
			copy.Registry = &registry
		}
		return &copy
	case interface{ Unwrap() []error }:
		causes := e.Unwrap()
		copies := make([]error, len(causes))
		for i, cause := range causes {
			copies[i] = copyIndexFailures(cause)
		}
		return errors.Join(copies...)
	default:
		return err
	}
}

// Version returns the selected version, or nil when there was no winner.
func (s Selection) Version() *semver.Version {
	if s.record.Version == nil {
		return nil
	}
	return new(*s.record.Version)
}

// VersionInfo returns the selected version record, with its packages and
// yank status, or a zero VersionInfo when there was no winner. The result
// shares no memory with the selection.
func (s Selection) VersionInfo() VersionInfo {
	if s.record.Version == nil {
		return VersionInfo{}
	}
	return s.Driver().PkgInfo[0].versionInfo()
}

// Package resolves the selected record's package for the requested platform.
// Invalid artifact metadata is terminal and never changes the selection.
func (s Selection) Package(platform string) (PkgInfo, error) {
	if s.record.Version == nil {
		return PkgInfo{}, errors.New("no registry version was selected")
	}
	target, err := resolution.TargetFromPlatformTuple(platform)
	if err != nil {
		return PkgInfo{}, err
	}
	driver := s.Driver()
	pkg, err := driver.packageForVersion(driver.PkgInfo[0], target, platform)
	if err != nil {
		return PkgInfo{}, err
	}
	if (pkg.Path.Scheme != "http" && pkg.Path.Scheme != "https") || pkg.Path.Hostname() == "" || pkg.Path.Opaque != "" {
		return PkgInfo{}, fmt.Errorf("invalid package URL for driver %s version %s: an absolute HTTP or HTTPS URL is required", driver.Path, pkg.Version)
	}
	return pkg, nil
}

// Found reports whether a reachable index listed the driver.
func (s Selection) Found() bool { return s.found }

// Versions returns the full version strings for the requested targets,
// including prereleases. It describes index availability, before validating
// artifact metadata or downloading packages. It is also available on a miss.
func (s Selection) Versions() []string { return slices.Clone(s.versions) }

// NewestYanked returns, after a miss because every matching version is
// yanked, the newest of those versions. A request for that complete version
// can select it. It is nil otherwise.
func (s Selection) NewestYanked() *semver.Version {
	if s.yanked == nil {
		return nil
	}
	return new(*s.yanked)
}

// Warning describes same-signer registries skipped because their indexes
// could not be fetched. It is also available on a miss.
func (s Selection) Warning() string { return s.warning }

// SelectRegistry checks signer consistency, then selects the highest eligible
// version, using registry order to break ties. It returns ErrPackageMiss if
// no eligible version exists. Exact matches the full version string and
// permits prereleases. Constraint and Exact are mutually exclusive.
//
// Yanked versions are not eligible unless Exact is set or Constraint names
// one complete version, such as "=1.2.3" or "1.2.3". The signer check covers
// every registry that publishes the driver, including those whose versions
// are all yanked. When every version that would otherwise be eligible is
// yanked, the ErrPackageMiss error says so and NewestYanked names the newest
// of them.
func SelectRegistry(op *SigningOperation, index Index, req Request) (Selection, error) {
	if index == nil || op == nil || req.Name == "" {
		return Selection{}, errors.New("registry selection requires an index, a signing operation, and a driver name")
	}
	var constraint *semver.Constraints
	if req.Constraint != "" {
		if req.Exact != nil {
			return Selection{}, errors.New("an exact version and a version constraint cannot both be specified")
		}
		var err error
		constraint, err = resolution.ParseRegistryConstraint(req.Constraint)
		if err != nil {
			return Selection{}, fmt.Errorf("invalid version constraint: %w", err)
		}
		constraint.IncludePrerelease = req.AllowPrerelease
	}
	if req.Targets != nil && len(req.Targets) == 0 {
		return Selection{}, errors.New("the required targets must not be empty")
	}
	var targets []resolution.Target
	for _, tuple := range req.Targets {
		target, err := resolution.TargetFromPlatformTuple(tuple)
		if err != nil {
			return Selection{}, err
		}
		targets = append(targets, target)
	}

	drivers := registryindex.Entries(index)
	failures := copyIndexFailures(registryindex.Failures(index))
	if err := checkRegistrySigners(drivers, failures, req.Name, op.signerIdentity); err != nil {
		if conflict, ok := errors.AsType[*SignerConflictError](err); ok {
			for i, registry := range conflict.Registries {
				if registry != nil {
					copy := copyRegistryMetadata(registry)
					conflict.Registries[i] = &copy
				}
			}
		}
		return Selection{}, err
	}
	records, found, err := registryVersions(drivers, req.Name)
	if err != nil {
		return Selection{}, err
	}
	out := Selection{found: found}
	if failures != nil {
		out.warning = "selected from the registry indexes that could be fetched:\n" + failures.Error()
	}
	var withPrerelease *semver.Constraints
	if constraint != nil && !req.AllowPrerelease {
		allow := *constraint
		allow.IncludePrerelease = true
		withPrerelease = &allow
	}
	// A yanked record stays out of new resolutions unless the request names
	// its complete version. Signers were checked above, before this filter,
	// so a yank cannot hide a signer conflict.
	allowYanked := req.Exact != nil || resolution.ExplicitVersion(req.Constraint)
	versions := map[string]*semver.Version{}
	var versionMatched, targetMatched, prereleaseFiltered, yankFiltered bool
	for i := range records {
		candidate := &records[i]
		record := candidate.record
		version := record.Version
		versionString := version.String()
		hasTargets := true
		for _, target := range targets {
			if !record.hasBuildFor(target) {
				hasTargets = false
				break
			}
		}
		if hasTargets {
			versions[versionString] = version
			targetMatched = true
		}

		eligible := resolution.VersionEligible(version, constraint, req.AllowPrerelease)
		if req.Exact != nil {
			eligible = resolution.SameVersion(version, req.Exact)
		} else if hasTargets && version.Prerelease() != "" && !eligible && !req.AllowPrerelease && (allowYanked || !record.Yanked) {
			prereleaseFiltered = prereleaseFiltered || resolution.VersionEligible(version, withPrerelease, true)
		}
		if hasTargets && eligible && record.Yanked && !allowYanked {
			candidate.yanked = true
			yankFiltered = true
			continue
		}
		versionMatched = versionMatched || eligible
		candidate.eligible = hasTargets && eligible
		if candidate.eligible && (out.record.Version == nil || version.Compare(out.record.Version) > 0) {
			out.driver, out.record = candidate.driver, record
		}
	}
	out.versions = make([]string, 0, len(versions))
	for version := range versions {
		out.versions = append(out.versions, version)
	}
	slices.SortFunc(out.versions, func(a, b string) int {
		if order := versions[a].Compare(versions[b]); order != 0 {
			return order
		}
		return strings.Compare(a, b)
	})
	if yankFiltered {
		if err := checkYankedAmbiguity(records); err != nil {
			return Selection{}, err
		}
	}
	if err := checkVersionAmbiguity(records, out, req.Exact); err != nil {
		return Selection{}, err
	}
	if out.record.Version != nil {
		return out, nil
	}

	var miss registryMiss
	switch {
	case yankFiltered && !versionMatched:
		// A version that is not yanked but lacks a build for the targets is
		// reported as a missing build below instead.
		out.yanked = newestYanked(records)
		miss.error = fmt.Errorf("every version of driver %s that matches the request is yanked; the newest is %s",
			req.Name, out.yanked)
		miss.reasons = []error{resolution.ErrYankedFiltered}
	case !found:
		if req.Exact != nil {
			miss.reasons = []error{resolution.ErrExactVersionMissing}
		}
		miss.error = fmt.Errorf("driver `%s` not found in driver registry index; try: `dbc search` to list available drivers", req.Name)
	case req.Exact != nil && !versionMatched:
		miss.error = fmt.Errorf("version %s not found for driver %s", req.Exact, req.Name)
		miss.reasons = []error{resolution.ErrExactVersionMissing}
	case len(records) == 0:
		miss.error = fmt.Errorf("driver `%s` not found", req.Name)
		if req.Constraint != "" {
			miss.error = fmt.Errorf("no package info available for driver %s", req.Name)
		}
	case versionMatched || !targetMatched && req.Constraint == "" && len(targets) != 0:
		if len(req.Targets) == 1 {
			miss.error = fmt.Errorf("no package found for platform '%s'", req.Targets[0])
		} else {
			miss.error = fmt.Errorf("no eligible version of driver %s has builds for all required platforms (%s)", req.Name, strings.Join(req.Targets, ", "))
		}
		miss.reasons = []error{resolution.ErrRequiredTargets}
	case req.Constraint != "":
		miss.error = fmt.Errorf("no package found for driver %s that satisfies constraints %s", req.Name, req.Constraint)
	default:
		miss.error = fmt.Errorf("driver `%s` not found", req.Name)
	}
	if prereleaseFiltered {
		miss.error = fmt.Errorf("%s (but %s)", miss.error, resolution.ErrPrereleaseFiltered)
		miss.reasons = append(miss.reasons, resolution.ErrPrereleaseFiltered)
	}
	return out, miss
}

// newestYanked returns the highest yanked version that the request would
// otherwise have selected.
func newestYanked(records []registryVersion) *semver.Version {
	var newest *semver.Version
	for _, candidate := range records {
		if candidate.yanked && (newest == nil || candidate.record.Version.GreaterThan(newest)) {
			newest = candidate.record.Version
		}
	}
	return newest
}

type registryMiss struct {
	error
	reasons []error
}

func (e registryMiss) Is(target error) bool {
	return target == ErrPackageMiss || slices.Contains(e.reasons, target)
}

type registryVersion struct {
	driver   Driver
	record   pkginfo
	eligible bool
	// yanked marks a record that would be eligible if it were not yanked.
	yanked bool
}

// registryVersions validates the entire driver's version metadata before
// filtering. Its order is the configured registry order.
func registryVersions(drivers []Driver, name string) ([]registryVersion, bool, error) {
	var records []registryVersion
	found := false
	for _, driver := range drivers {
		if driver.Path != name {
			continue
		}
		found = true
		if err := driver.validatePackageVersions(); err != nil {
			return nil, found, err
		}
		for _, record := range driver.PkgInfo {
			records = append(records, registryVersion{driver: driver, record: record})
		}
	}
	return records, found, nil
}

// checkVersionAmbiguity inspects the winning registry only. On an exact miss,
// duplicate records for the pin must still be distinguished from missing builds.
//
// Registries are compared by pointer: fetchIndexes gives each configured
// registry its own *Registry and every driver of that index shares it. A URL
// is not a key, because the same URL may be configured twice with different
// policies.
func checkVersionAmbiguity(records []registryVersion, winner Selection, exact *semver.Version) error {
	if winner.record.Version == nil {
		if exact == nil {
			return nil
		}
		seen := make(map[*Registry]bool)
		for _, candidate := range records {
			if resolution.SameVersion(candidate.record.Version, exact) {
				if seen[candidate.driver.Registry] {
					return duplicateVersionError(candidate.driver, exact)
				}
				seen[candidate.driver.Registry] = true
			}
		}
		return nil
	}

	version := winner.record.Version
	var exactSeen bool
	var other *semver.Version
	for _, candidate := range records {
		if candidate.driver.Registry != winner.driver.Registry {
			continue
		}
		v := candidate.record.Version
		if resolution.SameVersion(v, version) {
			if exactSeen {
				return duplicateVersionError(winner.driver, version)
			}
			exactSeen = true
		} else if exact == nil && candidate.eligible && v.Compare(version) == 0 {
			other = v
		}
	}
	if other != nil {
		return fmt.Errorf("driver %s in registry %s lists versions %s and %s with the same SemVer precedence",
			winner.driver.Path, registryLabel(winner.driver.Registry), version, other)
	}
	return nil
}

// checkYankedAmbiguity keeps the yank filter from hiding an ambiguity that
// selection would report if no record were yanked. It selects the winner as
// SelectRegistry does, but with the yanked records that would otherwise be
// eligible, and checks that winner as checkVersionAmbiguity checks the real
// one. Records that would not have won are not checked, as without yanks.
func checkYankedAmbiguity(records []registryVersion) error {
	unyanked := make([]registryVersion, len(records))
	var winner Selection
	for i, candidate := range records {
		candidate.eligible = candidate.eligible || candidate.yanked
		unyanked[i] = candidate
		if candidate.eligible && (winner.record.Version == nil || candidate.record.Version.Compare(winner.record.Version) > 0) {
			winner.driver, winner.record = candidate.driver, candidate.record
		}
	}
	return checkVersionAmbiguity(unyanked, winner, nil)
}

func duplicateVersionError(driver Driver, version *semver.Version) error {
	return fmt.Errorf("driver %s in registry %s lists more than one record for version %s, so the version is ambiguous",
		driver.Path, registryLabel(driver.Registry), version)
}
