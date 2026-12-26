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
	"slices"

	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/internal/resolution"
)

// lockArtifacts records the current package and any secondary packages that
// can be represented unambiguously in the lock file. Problems in secondary
// packages only omit those packages; failure to record the current package
// prevents the driver from being locked. A current package without Path (see
// plannedDriver.hasHostPackage) is not recorded from the index. At least one
// published or previously pinned artifact is then needed.
func (p *syncPlanner) lockArtifacts(drv dbc.Driver, current dbc.PkgInfo, pins artifactPins) ([]lockedArtifact, error) {
	var artifacts []lockedArtifact
	if current.Path != nil {
		for _, version := range drv.AllVersions() {
			if !resolution.SameVersion(version.Version, current.Version) {
				continue
			}
			if i := slices.IndexFunc(version.Packages, func(pkg dbc.PackageInfo) bool { return pkg.Platform == current.PlatformTuple }); i >= 0 {
				if unrecordableRelativePackageURL(version.Packages[i].URL) {
					return nil, errors.New("current package has an unrecordable relative URL")
				}
				break
			}
		}
		currentArtifact, err := newLockedArtifact(drv.Registry.BaseURL, current.Path, current.PlatformTuple, publishedHash(current))
		if err != nil {
			return nil, err
		}
		if err := pins.reuse(&currentArtifact); err != nil {
			return nil, err
		}
		artifacts = append(artifacts, currentArtifact)
	}
	additional, err := additionalRegistryArtifacts(drv, current.Version, artifacts, pins)
	if err != nil {
		return nil, err
	}
	artifacts = append(artifacts, additional...)
	if len(artifacts) == 0 {
		return nil, fmt.Errorf("version %s has no build for %s, and the registry publishes no archive hash for any other platform, which dbc lock records without downloading the archive; "+
			"run `dbc lock` on a machine of a platform the version supports, or publish archive hashes in the registry", current.Version, p.target)
	}
	return artifacts, nil
}

// additionalRegistryArtifacts returns unambiguous artifacts with known hashes
// for targets that required does not cover. Any previous pin for the same
// version and source is kept unless another artifact replaces its target.
func additionalRegistryArtifacts(drv dbc.Driver, v *semver.Version, required []lockedArtifact, pins artifactPins) ([]lockedArtifact, error) {
	identity, err := canonicalRegistryIdentity(drv.Registry.BaseURL)
	if err != nil {
		return nil, err
	}
	source := lockedSource{Type: lockSourceRegistry, URL: identity}
	requiredTargets := map[resolution.Target]bool{}
	requiredHashes := map[string]string{}
	for _, a := range required {
		requiredTargets[resolution.CanonicalTarget(a.Target)] = true
		requiredHashes[lockedLocation(source, a)] = a.Hash
	}

	// Group raw tuples by target before resolving the unambiguous packages.
	groups := map[resolution.Target][]dbc.PackageInfo{}
	for _, version := range drv.AllVersions() {
		if !resolution.SameVersion(version.Version, v) {
			continue
		}
		for _, pkg := range version.Packages {
			target, err := resolution.TargetFromPlatformTuple(pkg.Platform)
			if err != nil {
				continue
			}
			target = resolution.CanonicalTarget(target)
			if requiredTargets[target] {
				continue
			}
			groups[target] = append(groups[target], pkg)
		}
	}

	type candidate struct {
		artifact lockedArtifact
		location string
	}
	var candidates []candidate
	for _, packages := range groups {
		// Any duplicate raw entry or canonical alias makes the complete target
		// ambiguous, including exact duplicate tuples.
		if len(packages) != 1 || unrecordableRelativePackageURL(packages[0].URL) {
			continue
		}
		pkg, err := drv.GetPackage(v, packages[0].Platform, true)
		if err != nil {
			continue
		}
		artifact, err := newLockedArtifact(drv.Registry.BaseURL, pkg.Path, packages[0].Platform, publishedHash(pkg))
		if err != nil {
			continue
		}
		if err := pins.reuse(&artifact); err != nil {
			return nil, err
		}
		if artifact.Hash == "" {
			continue
		}
		candidates = append(candidates, candidate{artifact: artifact, location: lockedLocation(source, artifact)})
	}

	// The strict lock writer requires one hash per artifact location. A
	// target that aliases the location of a required artifact with another
	// (or a not yet measured) hash is omitted, as are all targets that
	// conflict with one another at a shared location.
	byLocation := make(map[string]map[string]bool)
	for _, c := range candidates {
		if byLocation[c.location] == nil {
			byLocation[c.location] = make(map[string]bool)
		}
		byLocation[c.location][c.artifact.Hash] = true
	}
	var artifacts []lockedArtifact
	for _, c := range candidates {
		if hash, ok := requiredHashes[c.location]; ok && (hash == "" || c.artifact.Hash != hash) {
			continue
		}
		if len(byLocation[c.location]) > 1 {
			continue
		}
		artifacts = append(artifacts, c.artifact)
		requiredTargets[resolution.CanonicalTarget(c.artifact.Target)] = true
	}
	if len(pins.artifacts) == 0 {
		return artifacts, nil
	}

	// An accepted candidate replaces an old pin for its target. A collision
	// with a different target must not silently discard a previously pinned
	// hash. The lock writer also checks locations after measuring any hashes
	// that are still unknown here.
	selected := slices.Concat(required, artifacts)
	for _, old := range pins.artifacts {
		if requiredTargets[resolution.CanonicalTarget(old.Target)] {
			continue
		}
		location := lockedLocation(source, old)
		for _, a := range selected {
			if lockedLocation(source, a) != location {
				continue
			}
			if a.Hash != "" && a.Hash != old.Hash {
				return nil, fmt.Errorf("cannot retain the locked artifact for %s at %s: the selected artifact for %s has a different hash (locked %s, selected %s)",
					old.Target.PlatformTuple(), location, a.Target.PlatformTuple(), old.Hash, a.Hash)
			}
			if a.Size != nil && old.Size != nil && *a.Size != *old.Size {
				return nil, fmt.Errorf("cannot retain the locked artifact for %s at %s: the selected artifact for %s has a different size (locked %d, selected %d)",
					old.Target.PlatformTuple(), location, a.Target.PlatformTuple(), *old.Size, *a.Size)
			}
		}
		artifacts = append(artifacts, old)
	}
	return artifacts, nil
}

// GetPackage joins relative registry URLs as paths. Do not persist a query or
// fragment from raw metadata as an escaped filename instead of a URL suffix.
func unrecordableRelativePackageURL(raw string) bool {
	u, err := url.Parse(raw)
	return err != nil || (!u.IsAbs() && (u.Host != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != ""))
}
