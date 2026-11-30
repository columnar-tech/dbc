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
	"maps"
	"slices"
	"strings"

	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/internal/resolution"
)

// lockMismatches returns every way in which a version 2 lock file does not
// match the driver list, one message per difference, ordered by driver name.
// It reads nothing but the two files: no registry configuration and no
// index. An empty result means that dbc lock would keep every entry as it
// is. The error is about invalid input, such as invalid platforms in the
// driver list; lock must be valid, as readLockFile returns it.
func lockMismatches(list DriversList, lock lockFileV2) ([]string, error) {
	declared, err := list.targetPlatforms()
	if err != nil {
		return nil, err
	}
	var mismatches []string
	if !sameTargets(declared, lock.Platforms) {
		mismatches = append(mismatches, platformsMismatch(declared, lock.Platforms))
	}

	locked := make(map[string]lockedDriver, len(lock.Drivers))
	for _, d := range lock.Drivers {
		locked[d.Name] = d
	}
	names := slices.Collect(maps.Keys(list.Drivers))
	for name := range locked {
		if _, ok := list.Drivers[name]; !ok {
			names = append(names, name)
		}
	}
	slices.Sort(names)

	for _, name := range names {
		spec, listed := list.Drivers[name]
		d, isLocked := locked[name]
		switch {
		case !isLocked:
			mismatches = append(mismatches, fmt.Sprintf("driver %s is in the driver list but not in the lock file", name))
			continue
		case !listed:
			mismatches = append(mismatches, fmt.Sprintf("driver %s is in the lock file but not in the driver list", name))
			continue
		}
		spec = spec.withPrerelease()
		if spec.isHTTP() || d.Source.Type == lockSourceHTTP {
			mismatches = append(mismatches, httpMismatches(name, spec, d, list.Registries)...)
			continue
		}
		if spec.Source != nil {
			// Unlike validateDriverSources, an invalid source is one more
			// difference to report, not the end of the check.
			target, err := spec.Source.target(list.Registries)
			switch {
			case err != nil:
				mismatches = append(mismatches, fmt.Sprintf("driver %s: %v", name, err))
			case target.identity != d.Source.URL:
				mismatches = append(mismatches, fmt.Sprintf("driver %s: the driver list takes it from %s, but the lock file has it from %s",
					name, target.identity, d.Source.URL))
			}
		}
		v, err := semver.NewVersion(d.Version)
		if err != nil {
			return nil, fmt.Errorf("driver %s: invalid locked version: %w", name, err)
		}
		if !lockSatisfies(spec, v) {
			mismatches = append(mismatches, versionMismatch(name, spec, v))
		}
	}
	return mismatches, nil
}

// httpMismatches returns the differences between the driver list and the
// lock entry d of a driver that either of them takes from an HTTP source:
// the source and its url template, and the exact version.
func httpMismatches(name string, spec driverSpec, d lockedDriver, entries []dbc.RegistryEntry) []string {
	if !spec.isHTTP() {
		if spec.Source == nil {
			return []string{fmt.Sprintf("driver %s: the lock file has it from an HTTP source, which the driver list no longer declares; "+
				"restore the HTTP source, or set the driver's source to a registry and run `dbc lock`", name)}
		}
		target, err := spec.Source.target(entries)
		if err != nil {
			return []string{fmt.Sprintf("driver %s: %v", name, err)}
		}
		return []string{fmt.Sprintf("driver %s: the driver list takes it from %s, but the lock file has it from an HTTP source", name, target.identity)}
	}
	src, err := spec.Source.http()
	if err != nil {
		return []string{fmt.Sprintf("driver %s: %v", name, err)}
	}
	var mismatches []string
	switch {
	case d.Source.Type != lockSourceHTTP:
		mismatches = append(mismatches, fmt.Sprintf("driver %s: the driver list takes it from an HTTP source, but the lock file has it from %s", name, d.Source))
	case !src.lockedSource().sameSource(d.Source):
		mismatches = append(mismatches, fmt.Sprintf("driver %s: the url of its HTTP source differs from the one it was locked with", name))
	}
	if spec.exact != nil && spec.exact.String() != d.Version {
		mismatches = append(mismatches, fmt.Sprintf("driver %s: version %s in the lock file is not %s", name, d.Version, spec.exact))
	}
	return mismatches
}

// sameTargets reports whether two sets of canonical targets are equal. A
// lock file need not list its platforms in order.
func sameTargets(a, b []resolution.Target) bool {
	if len(a) != len(b) {
		return false
	}
	a, b = slices.Clone(a), slices.Clone(b)
	sortTargets(a)
	sortTargets(b)
	return slices.Equal(a, b)
}

func platformsMismatch(declared, locked []resolution.Target) string {
	describe := func(targets []resolution.Target) string {
		if len(targets) == 0 {
			return "no platforms"
		}
		targets = slices.Clone(targets)
		sortTargets(targets)
		return "platforms " + platformList(targets)
	}
	return fmt.Sprintf("the driver list declares %s, but the lock file was created for %s", describe(declared), describe(locked))
}

func versionMismatch(name string, spec driverSpec, v *semver.Version) string {
	if spec.Version != nil {
		return fmt.Sprintf("driver %s: version %s in the lock file does not satisfy %s", name, v, spec.Version)
	}
	return fmt.Sprintf("driver %s: version %s in the lock file is a pre-release, which the driver list does not allow", name, v)
}

// lockedSyncError reports why dbc sync --locked cannot install from a lock
// file. Mismatches between the lock file and the driver list are fixed by
// dbc lock; trust problems, such as a key that the lock file pins but the
// configuration does not trust, by checking that configuration first.
type lockedSyncError struct {
	mismatches []string
	trust      []string
	// signerChanged is set when a trust problem is a signer that the
	// configuration selects instead of the pinned one. How to accept such a
	// change is told once, after all problems.
	signerChanged bool
}

func (e *lockedSyncError) Error() string {
	var b strings.Builder
	if len(e.mismatches) > 0 {
		b.WriteString("the lock file does not match the driver list, so dbc sync --locked cannot install from it:\n")
		writeItems(&b, e.mismatches)
		b.WriteString("run `dbc lock` to update the lock file, or `dbc sync` without --locked")
	}
	if len(e.trust) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("the configuration does not accept the lock file:\n")
		writeItems(&b, e.trust)
		b.WriteString("check the registries and signing keys in the configuration; updating the lock file would change what it pins")
		if e.signerChanged {
			b.WriteString("\n" + signerChangeHint)
		}
	}
	return b.String()
}

// addTrust records the trust problem err. A signer mismatch is listed
// without how to accept it, which the error tells once.
func (e *lockedSyncError) addTrust(err error) {
	if mismatch, ok := errors.AsType[*signerMismatchError](err); ok {
		e.trust = append(e.trust, mismatch.problem())
		e.signerChanged = true
		return
	}
	e.trust = append(e.trust, err.Error())
}

func writeItems(b *strings.Builder, items []string) {
	for _, item := range items {
		fmt.Fprintf(b, "  - %s\n", item)
	}
}

// errLockedNoLockFile is returned by dbc sync --locked without a lock file.
var errLockedNoLockFile = errors.New("dbc sync --locked needs a lock file; run `dbc lock` to create it")

// planLocked plans every driver of the driver list from its lock entry, for
// dbc sync --locked. It never fetches an index and never changes an entry.
// Every problem that lockMismatches and checkLockedReplay find is reported
// at once, and nothing is planned unless there is none.
func planLocked(p *syncPlanner, list DriversList, lock lockFileV2) ([]plannedDriver, error) {
	mismatches, err := lockMismatches(list, lock)
	if err != nil {
		return nil, err
	}
	planned, problems, err := p.checkLockedReplay(list, lock)
	if err != nil {
		return nil, err
	}
	problems.mismatches = append(mismatches, problems.mismatches...)
	if len(problems.mismatches) > 0 || len(problems.trust) > 0 {
		return nil, &problems
	}
	return planned, nil
}

// checkLockedReplay replays the lock entry of every driver of the driver
// list, with replayLock or checkLockedHTTP, and collects all of their
// problems, instead of stopping at the first one or completing an entry as
// the normal plan does: the platform must be declared and every entry must
// have an artifact for it, and the signer that its source selects. It
// returns the planned drivers only when it found no problem. Entries of
// drivers that the driver list does not have, and changes of the source,
// are left to lockMismatches.
//
// lock must be valid, as readLockFile returns it; an invalid locked version
// is an error, not a problem.
func (p *syncPlanner) checkLockedReplay(list DriversList, lock lockFileV2) ([]plannedDriver, lockedSyncError, error) {
	var problems lockedSyncError
	platforms, err := list.targetPlatforms()
	if err != nil {
		return nil, problems, err
	}
	p.platforms = platforms
	// An undeclared platform is one problem of the project; no driver is
	// reported for lacking an artifact for it.
	hostDeclared := platforms == nil || p.hostDeclared()
	if !hostDeclared {
		problems.mismatches = append(problems.mismatches, undeclaredHostError(p.target, platforms).Error())
	}

	var planned []plannedDriver
	drivers := slices.Clone(lock.Drivers)
	slices.SortFunc(drivers, func(a, b lockedDriver) int { return strings.Compare(a.Name, b.Name) })
	for _, d := range drivers {
		spec, ok := list.Drivers[d.Name]
		if !ok {
			continue
		}
		v, err := semver.NewVersion(d.Version)
		if err != nil {
			return nil, problems, fmt.Errorf("driver %s: invalid locked version: %w", d.Name, err)
		}
		if spec.isHTTP() || d.Source.Type == lockSourceHTTP {
			if pd, ok := p.checkLockedHTTP(spec, d, v, hostDeclared, &problems); ok {
				planned = append(planned, pd)
			}
			continue
		}
		r, err := p.replayLock(d.Name, d, v)
		if err != nil {
			return nil, problems, err
		}
		if r.trustErr != nil {
			problems.addTrust(r.trustErr)
		}
		switch {
		case !hostDeclared:
		case r.host == nil:
			problems.mismatches = append(problems.mismatches, fmt.Sprintf("driver %s %s has no artifact for this platform (%s) in the lock file",
				d.Name, d.Version, p.target))
		case r.artifactErr != nil:
			problems.mismatches = append(problems.mismatches, r.artifactErr.Error())
		default:
			planned = append(planned, r.planned())
		}
	}
	if len(problems.mismatches) > 0 || len(problems.trust) > 0 {
		return nil, problems, nil
	}
	return planned, problems, nil
}

// checkLockedHTTP replays the lock entry d of version v of a driver that
// the driver list or the lock file takes from an HTTP source, recording its
// problems, and reports whether it can be installed as planned. Like
// planHTTP, it checks the targets, the signer that the source selects and
// the recorded URLs, but it never fetches a checksum file or adds an
// artifact. The signer is checked even when the url template changed; a
// different source type, url template or version is left to
// httpMismatches. The registries are never consulted.
func (p *syncPlanner) checkLockedHTTP(spec driverSpec, d lockedDriver, v *semver.Version, hostDeclared bool, problems *lockedSyncError) (plannedDriver, bool) {
	if !spec.isHTTP() || d.Source.Type != lockSourceHTTP {
		return plannedDriver{}, false
	}
	src, err := spec.Source.http()
	if err != nil {
		return plannedDriver{}, false
	}
	sameSource := src.lockedSource().sameSource(d.Source)
	ok := sameSource
	var signer packageSigner
	if policy, err := src.policy(p.projectSigningPolicy); err != nil {
		problems.addTrust(fmt.Errorf("driver %s: %w", d.Name, err))
		ok = false
	} else if signer, err = p.trustedSigner(d.Name, d.Signer, policy); err != nil {
		problems.addTrust(err)
		ok = false
	}
	// The recorded URLs are only checked against the same template, but
	// also when the signer is not accepted.
	if !sameSource {
		return plannedDriver{}, false
	}
	// An unsupported target of the driver list is reported once, not again
	// for the artifact that the lock file records for it.
	if _, err := p.httpTargets(); err != nil {
		problems.mismatches = append(problems.mismatches, fmt.Sprintf("driver %s: %v", d.Name, err))
		return plannedDriver{}, false
	}
	if err := checkHTTPArtifacts(d.Name, src, d, v); err != nil {
		problems.mismatches = append(problems.mismatches, err.Error())
		return plannedDriver{}, false
	}
	if !hostDeclared {
		return plannedDriver{}, false
	}
	host, err := resolution.TargetFromPlatformTuple(p.target)
	if err != nil {
		problems.mismatches = append(problems.mismatches, err.Error())
		return plannedDriver{}, false
	}
	i := slices.IndexFunc(d.Artifacts, func(a lockedArtifact) bool { return a.Target == host })
	if i < 0 {
		problems.mismatches = append(problems.mismatches, fmt.Sprintf("driver %s %s has no artifact for this platform (%s) in the lock file",
			d.Name, d.Version, p.target))
		return plannedDriver{}, false
	}
	if !ok {
		return plannedDriver{}, false
	}
	pd := plannedDriver{Name: d.Name, Entry: d, Signer: signer, http: &httpPlan{},
		Package: dbc.PkgInfo{Driver: dbc.Driver{Title: d.Name, Path: d.Name}, Version: v}}
	if err := p.setHostArtifact(&pd, d.Artifacts[i]); err != nil {
		problems.mismatches = append(problems.mismatches, err.Error())
		return plannedDriver{}, false
	}
	return pd, true
}
