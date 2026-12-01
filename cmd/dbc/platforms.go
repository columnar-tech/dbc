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
	"slices"
	"strings"

	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/internal/resolution"
)

// targetPlatforms returns the canonical targets of the platforms that the
// driver list declares, sorted, or nil when it declares none.
func (l DriversList) targetPlatforms() ([]resolution.Target, error) {
	if l.Platforms == nil {
		return nil, nil
	}
	if len(l.Platforms) == 0 {
		return nil, errors.New("platforms must not be empty; remove it to resolve drivers without regard to platforms")
	}
	targets := make([]resolution.Target, 0, len(l.Platforms))
	for _, tuple := range l.Platforms {
		t, err := resolution.TargetFromPlatformTuple(tuple)
		if err != nil {
			return nil, fmt.Errorf("platforms: %w", err)
		}
		if slices.Contains(targets, t) {
			return nil, fmt.Errorf("platforms: %q is listed more than once", tuple)
		}
		targets = append(targets, t)
	}
	sortTargets(targets)
	return targets, nil
}

// sortTargets sorts targets in the order the lock file writes them.
func sortTargets(targets []resolution.Target) {
	slices.SortFunc(targets, compareTargets)
}

func compareTargets(x, y resolution.Target) int {
	return strings.Compare(x.OS+"\x00"+x.Arch+"\x00"+x.LibC+"\x00"+x.Variant, y.OS+"\x00"+y.Arch+"\x00"+y.LibC+"\x00"+y.Variant)
}

// platformList names targets for messages, in their tuple spelling.
func platformList(targets []resolution.Target) string {
	names := make([]string, len(targets))
	for i, t := range targets {
		names[i] = targetTuple(t)
	}
	return strings.Join(names, ", ")
}

func targetTuple(t resolution.Target) string {
	return t.PlatformTuple()
}

// platformPackages returns the packages of exactly version v (build metadata
// included) whose platform tuple denotes target t.
func platformPackages(d dbc.Driver, v *semver.Version, t resolution.Target) []dbc.PackageInfo {
	var out []dbc.PackageInfo
	for _, info := range d.AllVersions() {
		if !resolution.SameVersion(info.Version, v) {
			continue
		}
		for _, pkg := range info.Packages {
			if t.MatchesPlatformTuple(pkg.Platform) {
				out = append(out, pkg)
			}
		}
	}
	return out
}

// platformPackage returns the one package of version v for target t. A
// missing package and several packages for the same target (aliases or
// duplicates) are errors.
func platformPackage(d dbc.Driver, v *semver.Version, t resolution.Target) (dbc.PackageInfo, error) {
	switch pkgs := platformPackages(d, v, t); len(pkgs) {
	case 0:
		return dbc.PackageInfo{}, fmt.Errorf("version %s of driver %s has no build for %s", v, d.Path, targetTuple(t))
	case 1:
		return pkgs[0], nil
	default:
		return dbc.PackageInfo{}, fmt.Errorf("version %s of driver %s lists more than one package for %s, so its build for that platform is ambiguous", v, d.Path, targetTuple(t))
	}
}

// uncoveredPlatforms returns the targets that version v has no build for.
func uncoveredPlatforms(d dbc.Driver, v *semver.Version, targets []resolution.Target) []resolution.Target {
	var out []resolution.Target
	for _, t := range targets {
		if len(platformPackages(d, v, t)) == 0 {
			out = append(out, t)
		}
	}
	return out
}

func targetTuples(targets []resolution.Target) []string {
	if targets == nil {
		return nil
	}
	tuples := make([]string, len(targets))
	for i, target := range targets {
		tuples[i] = targetTuple(target)
	}
	return tuples
}

// declaredArtifacts keeps existing artifacts for the locked source and
// version, fills missing declared targets, and adds recordable artifacts
// with published or pinned hashes. It returns new non-host packages without hashes
// for measureDeclared to verify and hash.
func (p *syncPlanner) declaredArtifacts(drv dbc.Driver, current dbc.PkgInfo, existing []lockedArtifact, pins artifactPins) (artifacts []lockedArtifact, unmeasured []dbc.PkgInfo, err error) {
	host, err := resolution.TargetFromPlatformTuple(p.target)
	if err != nil {
		return nil, nil, err
	}
	artifacts = slices.Clone(existing)
	for _, t := range p.platforms {
		if slices.ContainsFunc(existing, func(a lockedArtifact) bool { return a.Target == t }) {
			continue
		}
		entry, err := platformPackage(drv, current.Version, t)
		if err != nil {
			return nil, nil, err
		}
		// The same check for every target, the current one included.
		if unrecordableRelativePackageURL(entry.URL) {
			return nil, nil, fmt.Errorf("the package for %s has an unrecordable relative URL", targetTuple(t))
		}
		isHost := current.Path != nil && t == host
		pkg := current
		if !isHost {
			pkg, err = drv.GetPackage(current.Version, entry.Platform, true)
			if err != nil {
				return nil, nil, err
			}
		}
		art, err := newLockedArtifact(drv.Registry.BaseURL, pkg.Path, pkg.PlatformTuple, publishedHash(pkg))
		if err != nil {
			return nil, nil, err
		}
		if err := pins.reuse(&art); err != nil {
			return nil, nil, err
		}
		if !isHost && art.Hash == "" {
			unmeasured = append(unmeasured, pkg)
		}
		artifacts = append(artifacts, art)
	}
	additional, err := additionalRegistryArtifacts(drv, current.Version, artifacts, pins)
	if err != nil {
		return nil, nil, err
	}
	return append(artifacts, additional...), unmeasured, nil
}
