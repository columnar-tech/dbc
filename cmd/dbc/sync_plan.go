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
	"net/url"
	"slices"
	"strings"

	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/internal/jsonschema"
	"github.com/columnar-tech/dbc/internal/registryindex"
	"github.com/columnar-tech/dbc/internal/registryurl"
	"github.com/columnar-tech/dbc/internal/resolution"
)

// plannedDriver is the outcome of planning one driver of the driver list.
type plannedDriver struct {
	Name string
	// Entry is the lock entry to write. The artifact of the current target has
	// an empty hash when the registry published none; the hash is then measured
	// from the download.
	Entry lockedDriver
	// Package is the archive of the current target. Its ArchiveSHA256 is empty
	// when the digest is only known after the download. For dbc lock, its Path
	// is nil when the locked version has no build for the current target (see
	// hasHostPackage); only Driver and Version are set then.
	Package dbc.PkgInfo
	// ArchiveSize, when present in a lock entry, is checked against the archive
	// bytes before the lock is saved or any driver is installed.
	ArchiveSize *int64
	// LibrarySHA256 is the installed library digest recorded by a v1 lock file
	// that still applies, or empty.
	LibrarySHA256 string
	// Signer is the key the lock entry pins. Reuse checks, installs and the
	// hash-measuring download of dbc lock all verify with it. It is never nil.
	Signer packageSigner
	// Unmeasured are the packages of declared platforms other than the
	// current one whose hash the registry does not publish. Their archives
	// are downloaded to measure it (see measureDeclared).
	Unmeasured []dbc.PkgInfo
	// http is set for a driver with an HTTP source: its archives are
	// downloaded without registry credentials, and pending lists the
	// artifacts whose hash is not known yet.
	http *httpPlan

	registryNotice string
	// notices are the registry's notices about a driver resolved anew. A
	// lock entry that is replayed has none: the replay does not consult
	// the index for them.
	notices      []jsonschema.Notice
	pinMiss      error
	signerChange *signerMismatchError
	lockNotices  []string
}

// hasHostPackage reports whether the planned driver has an archive for the
// current target. Only a planner with hostOptional plans drivers without one.
func (pd *plannedDriver) hasHostPackage() bool { return pd.Package.Path != nil }

// syncPlanner decides which version, registry and archive digest every driver
// of a driver list needs, replaying a lock file where it still applies.
type syncPlanner struct {
	target string
	// registries lists the configured registries without fetching any index.
	registries func() ([]dbc.Registry, error)
	// registryIndex fetches the index of a single registry. Every index of a
	// plan is fetched with it, at most once per registry (see indexes).
	registryIndex func(dbc.Registry) (dbc.Index, error)
	// noRegistries, when set, is the error for a search of all registries
	// when none is configured; without it the search finds no driver.
	noRegistries error
	// allowSourceChange lets a driver whose source in the driver list
	// selects another registry than its lock entry be resolved again. Only
	// dbc lock sets it; dbc sync stops instead.
	allowSourceChange         bool
	update                    lockUpdate
	signerHintIncludesUpgrade bool
	// projectSigningPolicy looks up a [signing_keys] definition of the
	// project for an HTTP source (see dbc.Client.ProjectSigningPolicy).
	projectSigningPolicy func(string) (dbc.SigningPolicy, error)
	// hostOptional lets a selected version that has no build for the current
	// target be planned without a host package; its lock entry then records
	// only the targets whose archive hash the registry publishes. Only dbc
	// lock sets it, since it installs nothing; dbc sync fails instead.
	hostOptional bool
	// platforms are the canonical targets that the driver list declares, or
	// nil. Set by plan.
	platforms []resolution.Target

	// indexes holds the index of each registry this plan fetched: for the
	// merged index, for a driver source, to complete a lock entry, or for the
	// signer of a driver resolved again. All drivers of a plan therefore see
	// the same index of a registry.
	indexes *registryIndexes

	indexLoaded bool
	mergedIndex dbc.Index
	indexErr    error
	// signing keeps the keys of this plan: the signer checks of resolution,
	// the replay of lock entries and the verification of every package use
	// the same certificate of a registry.
	signing *dbc.SigningOperation
}

// registryIndexes returns the indexes of single registries of this plan.
func (p *syncPlanner) registryIndexes() *registryIndexes {
	if p.indexes == nil {
		p.indexes = &registryIndexes{fetch: p.registryIndex}
	}
	return p.indexes
}

// loadIndex merges the indexes of all configured registries once, retaining
// partial failures.
func (p *syncPlanner) loadIndex() (dbc.Index, error) {
	if !p.indexLoaded {
		p.indexLoaded = true
		p.mergedIndex, p.indexErr = p.mergeAll()
		if p.indexErr != nil {
			p.indexErr = fmt.Errorf("error getting driver list: %w", redactRegistryError(p.indexErr, p.registries))
		}
	}
	return p.mergedIndex, p.indexErr
}

func (p *syncPlanner) mergeAll() (dbc.Index, error) {
	registries, err := p.registries()
	if err != nil {
		return nil, err
	}
	if len(registries) == 0 && p.noRegistries != nil {
		return nil, p.noRegistries
	}
	return p.registryIndexes().merged(registries)
}

// lockSatisfies reports whether a locked version may still be used for spec.
func lockSatisfies(spec driverSpec, v *semver.Version) bool {
	if spec.Version != nil {
		return spec.Version.Check(v)
	}
	return v.Prerelease() == "" || spec.Prerelease == "allow"
}

// plan resolves every driver in name order. The returned warnings describe
// lock file data that was ignored.
func (p *syncPlanner) plan(list DriversList, lock parsedLockFile) ([]plannedDriver, []string, error) {
	if err := p.update.validate(list); err != nil {
		return nil, nil, err
	}
	locked := map[string]lockedDriver{}
	for _, d := range lock.V2.Drivers {
		locked[d.Name] = d
	}
	platforms, err := list.targetPlatforms()
	if err != nil {
		return nil, nil, err
	}
	p.platforms = platforms
	if platforms != nil && !p.hostOptional && !p.hostDeclared() {
		return nil, nil, undeclaredHostError(p.target, platforms)
	}
	// A new or changed declaration resolves every driver again, keeping its
	// locked source and version where they have a build for every declared
	// platform. Without a declaration, lock entries are replayed as before.
	platformsChanged := platforms != nil && !slices.Equal(platforms, lock.V2.Platforms)

	var (
		planned  []plannedDriver
		warnings []string
	)
	for _, name := range slices.Sorted(maps.Keys(list.Drivers)) {
		spec := list.Drivers[name].withPrerelease()
		upgrade := p.update.upgrades(name)
		if spec.isHTTP() {
			var old *lockedDriver
			if d, ok := locked[name]; ok {
				old = &d
			}
			pd, err := p.planHTTP(name, spec, old, upgrade)
			if err != nil {
				return nil, nil, err
			}
			// A v1 library proof still applies to the same version and target.
			if info, ok := lock.V1.lockinfo[name]; ok {
				pinned := info.Version != nil && info.Version.String() == pd.Package.Version.String()
				proof, warning := p.v1Proof(name, info, pinned)
				if warning != "" {
					warnings = append(warnings, warning)
				}
				if proof != "" && !pd.hasHostPackage() {
					return nil, nil, fmt.Errorf("driver %s: the version 1 lock file records a driver library checksum for %s, but this platform is not in platforms of the driver list, so the checksum cannot be checked; "+
						"delete the driver's entry from the lock file to lock it without the check", name, p.target)
				}
				pd.LibrarySHA256 = proof
			}
			if upgrade && old != nil {
				pd.noteUpgrade(*old)
			}
			planned = append(planned, pd)
			continue
		}
		var target *sourceTarget
		if spec.Source != nil {
			t, err := spec.Source.target(list.Registries)
			if err != nil {
				return nil, nil, fmt.Errorf("driver %s: %w", name, err)
			}
			target = &t
		}

		var (
			oldEntry     *lockedDriver
			wouldKeepPin bool
			// replaced is the lock entry that relock could not keep because
			// its version has no build for the uncovered platforms.
			replaced  *lockedDriver
			uncovered []resolution.Target
		)
		if d, ok := locked[name]; ok {
			v, err := semver.NewVersion(d.Version)
			if err != nil {
				return nil, nil, fmt.Errorf("driver %s: invalid locked version: %w", name, err)
			}
			fromHTTP := d.Source.Type == lockSourceHTTP
			sourceChanged := fromHTTP || (target != nil && target.identity != d.Source.URL)
			switch {
			case fromHTTP && target == nil:
				// Only a source that the driver list names replaces the
				// HTTP source; the registries are never searched for it.
				return nil, nil, fmt.Errorf("driver %s: the lock file has it from an HTTP source, which the driver list no longer declares; "+
					"restore the HTTP source, or set the driver's source to a registry and run `dbc lock`", name)
			case sourceChanged && p.allowSourceChange:
			case fromHTTP:
				return nil, nil, fmt.Errorf("driver %s: the driver list takes it from %s, but the lock file has it from an HTTP source; "+
					"run `dbc lock` to resolve it again from %s", name, target.identity, target.identity)
			case sourceChanged:
				return nil, nil, fmt.Errorf("driver %s: the driver list takes it from %s, but the lock file has it from %s; "+
					"run `dbc lock` to resolve it again from %s", name, target.identity, d.Source.URL, target.identity)
			}
			wouldKeepPin = !sourceChanged && lockSatisfies(spec, v)
			if !upgrade && wouldKeepPin {
				var (
					pd   plannedDriver
					kept = true
					err  error
				)
				if platformsChanged {
					pd, uncovered, err = p.relock(name, d, v)
					kept = uncovered == nil
				} else {
					pd, err = p.fromLock(name, d, v)
				}
				if err != nil {
					return nil, nil, err
				}
				if kept {
					planned = append(planned, pd)
					continue
				}
				replaced = &d
			}
			// The driver is resolved again; its signer must not change silently.
			oldEntry = &d
		}

		var pin *semver.Version
		var proof string
		info, hasV1 := lock.V1.lockinfo[name]
		if hasV1 && !upgrade {
			if info.Version != nil && lockSatisfies(spec, info.Version) {
				pin = info.Version
			}
			var warning string
			proof, warning = p.v1Proof(name, info, pin != nil)
			if warning != "" {
				warnings = append(warnings, warning)
			}
		}

		// A driver resolved again stays with its recorded signer, unless the
		// change is approved; a declared source already decides the registry.
		var within *recordedSigner
		if oldEntry != nil && target == nil && !slices.Contains(p.update.allowSigners, name) {
			if s, ok := lockedRecordedSigner(*oldEntry); ok {
				within = &s
			}
		}
		pd, err := p.resolve(name, spec, pin, target, oldEntry, within)
		if err != nil {
			if within != nil {
				err = withSignerChangeAdvice(err, name, *within, upgrade && wouldKeepPin || p.signerHintIncludesUpgrade)
			}
			return nil, nil, err
		}
		if oldEntry != nil {
			if err := p.acceptSignerChange(&pd, *oldEntry, target != nil, upgrade && wouldKeepPin); err != nil {
				return nil, nil, err
			}
			if upgrade {
				pd.noteUpgrade(*oldEntry)
			}
		}
		if hasV1 && upgrade {
			satisfies := info.Version != nil && lockSatisfies(spec, info.Version)
			var warning string
			proof, warning = p.v1Proof(name, info, satisfies)
			if proof != "" && info.Version.String() != pd.Entry.Version {
				warning = fmt.Sprintf("warning: driver %s: version %s was selected instead of version %s, ignoring the checksum in the lock file",
					name, pd.Entry.Version, info.Version)
				proof = ""
			}
			if warning != "" {
				warnings = append(warnings, warning)
			}
		}
		if replaced != nil && (pd.Entry.Version != replaced.Version || pd.Entry.Source.URL != replaced.Source.URL) {
			warnings = append(warnings, fmt.Sprintf("warning: driver %s: version %s from %s in the lock file has no build for %s in platforms, so version %s from %s was selected instead",
				name, replaced.Version, replaced.Source.URL, platformList(uncovered), pd.Entry.Version, pd.Entry.Source.URL))
		}
		if pd.pinMiss != nil {
			// A proof is about the old version.
			warning := fmt.Sprintf("warning: driver %s: version %s in the lock file does not cover all declared platforms, so version %s was selected instead", name, pin, pd.Package.Version)
			if proof != "" {
				warning += ", ignoring the checksum in the lock file"
				proof = ""
			}
			warnings = append(warnings, warning)
		}
		if proof != "" && !pd.hasHostPackage() {
			// The proof can only be checked against the archive of this target.
			reason := fmt.Sprintf("version %s has no build for it", pd.Package.Version)
			if p.platforms != nil && !p.hostDeclared() {
				reason = "this platform is not in platforms of the driver list"
			}
			return nil, nil, fmt.Errorf("driver %s: the version 1 lock file records a driver library checksum for %s, but %s, so the checksum cannot be checked; "+
				"run `dbc lock` on a machine of another platform, or delete the driver's entry from the lock file to lock it without the check", name, p.target, reason)
		}
		pd.LibrarySHA256 = proof
		planned = append(planned, pd)
	}
	if err := p.update.checkApprovals(planned); err != nil {
		return nil, nil, err
	}
	for _, pd := range planned {
		if pd.registryNotice != "" && !slices.Contains(warnings, pd.registryNotice) {
			warnings = append(warnings, pd.registryNotice)
		}
		warnings = append(warnings, noticeWarnings(pd.notices)...)
	}
	switch {
	case !p.hostOptional:
	case p.platforms != nil && !p.hostDeclared():
		// dbc sync refuses an undeclared platform before looking at any
		// lock entry, so one warning covers every driver.
		warnings = append(warnings, fmt.Sprintf("warning: this platform (%s) is not in platforms of the driver list (%s), so dbc sync cannot install its drivers here",
			p.target, platformList(p.platforms)))
	default:
		// Match the canonical host target used in the lock. With the host
		// declared, every entry records it.
		host, err := resolution.TargetFromPlatformTuple(p.target)
		if err != nil {
			return nil, nil, err
		}
		for _, pd := range planned {
			if !slices.ContainsFunc(pd.Entry.Artifacts, func(a lockedArtifact) bool { return a.Target == host }) {
				warnings = append(warnings, fmt.Sprintf("warning: driver %s %s has no build for this platform (%s); dbc sync will fail here",
					pd.Name, pd.Package.Version, p.target))
			}
		}
	}
	return planned, warnings, nil
}

// v1Proof returns the library digest of a v1 lock entry when it still applies
// and otherwise a warning that names why it is dropped.
func (p *syncPlanner) v1Proof(name string, info lockInfo, pinned bool) (proof, warning string) {
	if info.Checksum == "" {
		return "", ""
	}
	host, err := resolution.TargetFromPlatformTuple(p.target)
	var reason string
	switch {
	case !pinned:
		reason = "the locked version no longer satisfies the version constraint"
	case err != nil || !host.MatchesPlatformTuple(info.Platform):
		reason = fmt.Sprintf("it was not recorded for this platform (%s)", p.target)
	default:
		return info.Checksum, ""
	}
	recorded := info.Platform
	if recorded == "" {
		recorded = "unknown"
	}
	return "", fmt.Sprintf("warning: ignoring the checksum in the lock file for driver %s (recorded platform: %s): %s", name, recorded, reason)
}

// lockReplay is what the lock entry of a driver gives to install it on this
// platform as recorded, without any index. Both the normal plan (fromLock,
// relock) and dbc sync --locked (checkLockedReplay) start from it; they
// differ only in what they do with its problems and a missing host artifact.
type lockReplay struct {
	entry  lockedDriver
	bound  boundRegistry
	signer packageSigner
	// host is the artifact of the entry for this platform, or nil.
	host *lockedArtifact
	// pkg is the package of host, or, without host, the driver and version
	// alone. It is only valid when err returns nil.
	pkg dbc.PkgInfo
	// trustErr is why the configuration does not accept the entry: its
	// registry is not configured, or the registry selects another signer
	// than the pinned one. The signer can only be checked once the registry
	// is bound, since its configuration selects the key.
	trustErr error
	// artifactErr is why the location of host cannot be resolved. It needs
	// the registry, so it is only checked once the registry is bound.
	artifactErr error
}

// err returns the first problem of the replay, or nil.
func (r lockReplay) err() error {
	if r.trustErr != nil {
		return r.trustErr
	}
	return r.artifactErr
}

// planned returns the planned driver of a replay without problems.
func (r lockReplay) planned() plannedDriver {
	pd := plannedDriver{Name: r.entry.Name, Entry: r.entry, Signer: r.signer, Package: r.pkg}
	if r.host != nil {
		pd.ArchiveSize = r.host.Size
	}
	return pd
}

// replayLock checks the lock entry d of version v against the configuration
// and finds its artifact for this platform. It fetches nothing: the pinned
// key is checked before any index is fetched, archive is downloaded or lock
// file is written, and never falls back to another key or registry. Each
// check runs whenever what it needs is there, and its problem is recorded in
// the replay; the error is about this platform's target or a failure to
// load the configured registries, which is not about this entry.
func (p *syncPlanner) replayLock(name string, d lockedDriver, v *semver.Version) (lockReplay, error) {
	host, err := resolution.TargetFromPlatformTuple(p.target)
	if err != nil {
		return lockReplay{}, err
	}
	r := lockReplay{entry: d, pkg: dbc.PkgInfo{Driver: dbc.Driver{Title: name, Path: name}, Version: v}}
	if i := slices.IndexFunc(d.Artifacts, func(a lockedArtifact) bool { return a.Target == host }); i >= 0 {
		r.host = &d.Artifacts[i]
	}
	r.bound, r.trustErr = p.bind(name, d.Source.URL)
	// The registries could not be loaded at all: that is not a problem of
	// this entry, and every other entry would report it again.
	if cfgErr, ok := errors.AsType[*registryConfigError](r.trustErr); ok {
		return lockReplay{}, cfgErr
	}
	if r.trustErr != nil {
		return r, nil
	}
	r.signer, r.trustErr = p.trustedSigner(name, d, d.Source, r.bound.Registry.Signing, true)
	if r.host != nil {
		r.pkg, r.artifactErr = p.lockedPackage(name, r.bound, *r.host, v)
	}
	return r, nil
}

// fromLock plans a driver whose locked version is still wanted. Without an
// artifact for this platform, it completes the entry from the index of its
// registry.
func (p *syncPlanner) fromLock(name string, d lockedDriver, v *semver.Version) (plannedDriver, error) {
	r, err := p.replayLock(name, d, v)
	if err != nil {
		return plannedDriver{}, err
	}
	if err := r.err(); err != nil {
		return plannedDriver{}, err
	}
	// The lock has no artifact for this target. A platform that the driver
	// list does not declare is not added: only dbc lock gets here.
	if r.host != nil || (p.platforms != nil && !p.hostDeclared()) {
		return r.planned(), nil
	}
	bound, signer := r.bound, r.signer
	// Add it from the bound registry.
	if bound.HasQuery {
		return plannedDriver{}, queryCompletionError(name, p.target, d.Source.URL)
	}
	drivers, err := registryDrivers(p.registryIndexes().get(bound.Registry))
	if err != nil {
		return plannedDriver{}, fmt.Errorf("could not fetch the index of registry %s to complete the lock entry of driver %s: %w",
			d.Source.URL, name, redactRegistryError(err, p.registries, bound.BaseURL))
	}
	drv, err := findLockedVersionDriver(name, v, drivers)
	if err != nil {
		return plannedDriver{}, err
	}
	if p.hostOptional && hostBuildMissing(drv, v, p.target) {
		// Nothing to add: the entry is kept as it is.
		return r.planned(), nil
	}
	pkg, err := drv.GetPackage(v, p.target, true)
	if err != nil {
		return plannedDriver{}, fmt.Errorf("could not complete the lock entry of driver %s: %w", name, redactPackageSelectError(err, p.registries, bound.BaseURL))
	}
	art, err := newLockedArtifact(bound.BaseURL, pkg.Path, p.target, publishedHash(pkg))
	if err != nil {
		return plannedDriver{}, fmt.Errorf("driver %s: %w", name, redactRegistryError(err, p.registries, bound.BaseURL))
	}
	d.Artifacts = append(slices.Clone(d.Artifacts), art)
	// The index was fetched to complete the entry anyway, so it can tell
	// whether the locked version is yanked. The lock keeps the version.
	return plannedDriver{Name: name, Entry: d, Package: pkg, Signer: signer,
		notices: lockedVersionNotices(name, drv, v, p.registries)}, nil
}

// undeclaredHostError reports that the current platform is not among the
// declared platforms, so dbc sync cannot install the drivers here.
func undeclaredHostError(host string, platforms []resolution.Target) error {
	return fmt.Errorf("this platform (%s) is not in platforms of the driver list (%s), so its drivers cannot be installed here; add it to platforms",
		host, platformList(platforms))
}

// lockedPackage returns the package of the current target that the locked
// artifact a of version v records, bound to its registry.
func (p *syncPlanner) lockedPackage(name string, bound boundRegistry, a lockedArtifact, v *semver.Version) (dbc.PkgInfo, error) {
	u, err := bound.artifactURL(a)
	if err != nil {
		return dbc.PkgInfo{}, fmt.Errorf("driver %s: %w", name, err)
	}
	return dbc.PkgInfo{
		Driver:        dbc.Driver{Title: name, Path: name},
		Version:       v,
		PlatformTuple: p.target,
		Path:          u,
		ArchiveSHA256: strings.TrimPrefix(a.Hash, lockHashPrefix),
	}, nil
}

// relock keeps all recorded artifacts and adds missing declared targets
// from the locked version and registry. It replays complete entries
// without fetching an index. Uncovered targets trigger re-resolution.
// If completion needs an index, a query string or missing driver is an error.
func (p *syncPlanner) relock(name string, d lockedDriver, v *semver.Version) (pd plannedDriver, uncovered []resolution.Target, err error) {
	var missing []resolution.Target
	for _, t := range p.platforms {
		if !slices.ContainsFunc(d.Artifacts, func(a lockedArtifact) bool { return a.Target == t }) {
			missing = append(missing, t)
		}
	}
	if missing == nil {
		pd, err := p.fromLock(name, d, v)
		return pd, nil, err
	}
	// As in fromLock, check the pinned key before any index is fetched. The
	// artifact for this platform is only used once the others are found.
	r, err := p.replayLock(name, d, v)
	if err != nil {
		return plannedDriver{}, nil, err
	}
	if r.trustErr != nil {
		return plannedDriver{}, nil, r.trustErr
	}
	bound, signer := r.bound, r.signer
	if bound.HasQuery {
		return plannedDriver{}, nil, queryCompletionError(name, platformList(missing), d.Source.URL)
	}
	drivers, err := registryDrivers(p.registryIndexes().get(bound.Registry))
	if err != nil {
		return plannedDriver{}, nil, fmt.Errorf("could not fetch the index of registry %s to lock driver %s for the platforms of the driver list: %w",
			d.Source.URL, name, redactRegistryError(err, p.registries, bound.BaseURL))
	}
	drv, err := findLockedVersionDriver(name, v, drivers)
	if err != nil {
		return plannedDriver{}, nil, err
	}
	if uncovered := uncoveredPlatforms(drv, v, missing); uncovered != nil {
		return plannedDriver{}, uncovered, nil
	}

	current := dbc.PkgInfo{Driver: dbc.Driver{Title: name, Path: name}, Version: v}
	var size *int64
	if p.hostDeclared() {
		if r.host != nil {
			if r.artifactErr != nil {
				return plannedDriver{}, nil, r.artifactErr
			}
			current, size = r.pkg, r.host.Size
		} else {
			host, err := resolution.TargetFromPlatformTuple(p.target)
			if err != nil {
				return plannedDriver{}, nil, err
			}
			entry, err := platformPackage(drv, v, host)
			if err != nil {
				return plannedDriver{}, nil, err
			}
			current, err = drv.GetPackage(v, entry.Platform, true)
			if err != nil {
				return plannedDriver{}, nil, fmt.Errorf("driver %s: %w", name, redactRegistryError(err, p.registries, bound.BaseURL))
			}
		}
	}
	artifacts, unmeasured, err := p.declaredArtifacts(drv, current, d.Artifacts, artifactPins{})
	if err != nil {
		return plannedDriver{}, nil, fmt.Errorf("driver %s: %w", name, redactRegistryError(err, p.registries, bound.BaseURL))
	}
	d.Artifacts = artifacts
	return plannedDriver{Name: name, Entry: d, Package: current, ArchiveSize: size, Signer: signer, Unmeasured: unmeasured,
		notices: lockedVersionNotices(name, drv, v, p.registries)}, nil, nil
}

// queryCompletionError reports that a lock entry has no artifact for targets
// and cannot be completed, since its registry URL has a query string.
func queryCompletionError(name, targets, source string) error {
	return fmt.Errorf("the lock file has no artifact of driver %s for %s and its registry %s uses a query string, so it cannot be completed; "+
		"delete the driver's entry from the lock file or change its version constraint to lock it again", name, targets, source)
}

// packageSigner is how the packages of a driver are verified: with key, or
// not at all when the registry is declared unsigned.
type packageSigner struct {
	key      *dbc.SigningKey
	unsigned bool
}

// locked returns the lock file spelling of the signer.
func (s packageSigner) locked() lockedSigner {
	if s.unsigned {
		return lockedSigner{Type: lockSignerNone}
	}
	return lockedSigner{Type: lockSignerOpenPGP, Fingerprint: s.key.Fingerprint()}
}

// signerFor returns how the packages of a driver must be verified under the
// signing policy of its source, as the configuration says: the key it
// names, the Columnar key when it names none, or no key when it is declared
// unsigned. A key that cannot be loaded, such as a missing public_key_file,
// is an error rather than a fallback to another key.
//
// The key of each definition is read once per plan (see signingOperation), so
// that wherever one sync or lock checks a signer or a signature it uses the
// same certificate, even when the key is read from a file that changes
// meanwhile. This does not make dbc lock verify more: it still records a
// published archive hash without downloading the archive.
func (p *syncPlanner) signerFor(name string, policy dbc.SigningPolicy) (packageSigner, error) {
	signer, err := policySigner(p.signingOperation(), policy)
	if err != nil {
		return packageSigner{}, fmt.Errorf("driver %s: could not load the signing key of its source: %w", name, err)
	}
	return signer, nil
}

// signingOperation returns the keys of this plan.
func (p *syncPlanner) signingOperation() *dbc.SigningOperation {
	if p.signing == nil {
		p.signing = &dbc.SigningOperation{}
	}
	return p.signing
}

// trustedSigner returns how the packages of a driver locked with sig must be
// verified. The policy of its bound source decides which key is trusted; the
// lock only says which one was chosen. A pin that the configuration no longer
// selects is an error, also with --skip-package-signature-check, and never
// falls back to another key or registry.
func (p *syncPlanner) trustedSigner(name string, old lockedDriver, source lockedSource, policy dbc.SigningPolicy, needsUpgrade bool) (packageSigner, error) {
	signer, err := p.signerFor(name, policy)
	if err != nil {
		return packageSigner{}, err
	}
	if signer.locked() != old.Signer {
		return packageSigner{}, &signerMismatchError{
			name: name, old: old, candidate: lockedDriver{Source: source, Signer: signer.locked()},
			replay: true, needsUpgrade: needsUpgrade, includeUpgrade: p.signerHintIncludesUpgrade,
		}
	}
	return signer, nil
}

// registryConfigError is a failure to load the configured registries. It
// is not about any lock entry.
type registryConfigError struct{ err error }

func (e *registryConfigError) Error() string { return e.err.Error() }
func (e *registryConfigError) Unwrap() error { return e.err }

// bind finds the one configured registry with the given identity. A failure
// to load the configured registries is a *registryConfigError.
func (p *syncPlanner) bind(name, identity string) (boundRegistry, error) {
	registries, err := p.registries()
	if err != nil {
		return boundRegistry{}, &registryConfigError{redactURLSecrets(err, registrySecrets(registries))}
	}
	bound, err := bindLockedRegistry(identity, registries)
	if err != nil {
		return boundRegistry{}, fmt.Errorf("driver %s: %w", name, err)
	}
	return bound, nil
}

// findLockedVersionDriver checks exact records across all entries of the
// bound registry. Other spellings with the same precedence can still coexist
// when completing a v2 lock. The driver without the exact version is returned
// so the existing missing-build path can handle that case.
func findLockedVersionDriver(name string, version *semver.Version, drivers []dbc.Driver) (dbc.Driver, error) {
	first, err := findDriver(name, drivers)
	if err != nil {
		return dbc.Driver{}, err
	}
	var match dbc.Driver
	for _, driver := range drivers {
		if driver.Path != name {
			continue
		}
		for _, record := range driver.AllVersions() {
			if !resolution.SameVersion(record.Version, version) {
				continue
			}
			if match.Path != "" {
				return dbc.Driver{}, fmt.Errorf("driver %s lists more than one record for locked version %s", name, version)
			}
			match = driver
		}
	}
	if match.Path != "" {
		return match, nil
	}
	return first, nil
}

// hostDeclared reports whether the current target is one of the declared
// platforms.
func (p *syncPlanner) hostDeclared() bool {
	host, err := resolution.TargetFromPlatformTuple(p.target)
	return err == nil && slices.Contains(p.platforms, host)
}

// hostBuildMissing reports whether d lists packages for exactly v, but none
// matching the requested target. This lets dbc lock proceed without a
// host package for a listed version. Missing versions, nil versions, and
// matching entries without packages are left to the package lookup.
func hostBuildMissing(d dbc.Driver, v *semver.Version, platform string) bool {
	target, err := resolution.TargetFromPlatformTuple(platform)
	if err != nil {
		return false
	}
	listed := false
	for _, info := range d.AllVersions() {
		if info.Version == nil {
			return false
		}
		// Match the full version, as GetPackage does. Sync checks the
		// package manifest against the full version recorded in the lock.
		if !resolution.SameVersion(info.Version, v) {
			continue
		}
		if len(info.Packages) == 0 {
			return false
		}
		listed = true
		for _, pkg := range info.Packages {
			if target.MatchesPlatformTuple(pkg.Platform) {
				return false
			}
		}
	}
	return listed
}

// sourceIndex fetches the index of the registry that target selects, once
// per registry. Unlike the merged index, any failure is an error.
func (p *syncPlanner) sourceIndex(name string, target sourceTarget) (dbc.Index, error) {
	registries, err := p.registries()
	if err != nil {
		return nil, redactURLSecrets(err, registrySecrets(registries))
	}
	reg, err := target.bind(registries)
	if err != nil {
		return nil, fmt.Errorf("driver %s: %w", name, err)
	}
	drivers, err := p.registryIndexes().get(reg)
	if err != nil {
		return nil, fmt.Errorf("could not fetch the index of registry %s, which driver %s is taken from: %w",
			target.identity, name, redactRegistryError(err, p.registries, reg.BaseURL))
	}
	return drivers, nil
}

// signerIndex fetches the indexes of the registries with the recorded signer
// of a driver resolved again, leaving out every other registry before any
// index is fetched. Another signer's registry that lists the same driver,
// even with a newer version, or whose index cannot be fetched, therefore
// neither stops the resolution nor is selected. Within the signer,
// dbc.SelectRegistry still checks that the candidates have the same
// certificate and selects as usual.
func (p *syncPlanner) signerIndex(want recordedSigner) (dbc.Index, error) {
	registries, err := p.registries()
	if err != nil {
		return nil, redactURLSecrets(err, registrySecrets(registries))
	}
	if len(registries) == 0 {
		return nil, errNoRegistries
	}
	scoped, err := recordedSignerRegistries(p.signingOperation(), registries, want)
	if err != nil {
		return nil, redactRegistryError(err, p.registries)
	}
	index, err := p.registryIndexes().merged(scoped)
	if err != nil {
		return nil, fmt.Errorf("error getting driver list: %w", redactRegistryError(err, p.registries))
	}
	return index, nil
}

// resolve picks the package for a driver, keeping pin (a version from a v1
// lock file) when it is set. A driver with a source is resolved from that
// registry only; one with a recorded signer (within) from the registries
// with that signer; any other driver from the merged registries.
func (p *syncPlanner) resolve(name string, spec driverSpec, pin *semver.Version, target *sourceTarget, old *lockedDriver, within *recordedSigner) (plannedDriver, error) {
	var (
		index dbc.Index
		err   error
	)
	switch {
	case target != nil:
		index, err = p.sourceIndex(name, *target)
	case within != nil:
		index, err = p.signerIndex(*within)
	default:
		index, err = p.loadIndex()
	}
	if target == nil && errors.Is(err, errNoRegistries) {
		return plannedDriver{}, fmt.Errorf("driver %s has no source, so it needs a registry: %w", name, err)
	}
	if err != nil {
		return plannedDriver{}, err
	}
	req := registryRequest(name, spec.Version, spec.Prerelease == "allow", targetTuples(p.platforms))
	op := p.signingOperation()
	var selected dbc.Selection
	var pinMiss error
	if pin != nil {
		exact := dbc.Request{Name: name, Exact: pin, Targets: req.Targets}
		selected, err = dbc.SelectRegistry(op, index, exact)
		if errors.Is(err, resolution.ErrExactVersionMissing) {
			err = fmt.Errorf("driver %s: version %s recorded in the version 1 lock file was not found in the available registry indexes (%w); "+
				"restore the registry configuration or the original release, or run `dbc lock --upgrade-driver %s` to resolve again", name, pin, err, shellQuote(name))
			return plannedDriver{}, wrapWithRegistryContext(redactRegistryError(err, p.registries),
				redactRegistryError(registryindex.Failures(index), p.registries))
		}
		if p.platforms != nil && errors.Is(err, resolution.ErrRequiredTargets) {
			pinMiss = err
			selected, err = dbc.SelectRegistry(op, index, req)
			if errors.Is(err, dbc.ErrPackageMiss) {
				err = fmt.Errorf("could not keep the locked version (%v); resolving again: %w", pinMiss, err)
			}
		}
	} else {
		selected, err = dbc.SelectRegistry(op, index, req)
	}
	if err != nil {
		err = projectYankHint(projectSelectionError(req, err), selected, name)
		switch {
		case target != nil && errors.Is(err, dbc.ErrPackageMiss) && !selected.Found():
			return plannedDriver{}, fmt.Errorf("driver %s is not in %s (%s), which the driver list takes it from", name, target.source, target.identity)
		case target != nil:
			return plannedDriver{}, fmt.Errorf("driver %s from %s: %w", name, target.source, redactRegistryError(err, p.registries))
		case isSelectionError(err):
			return plannedDriver{}, fmt.Errorf("%w\n%s", redactRegistryError(err, p.registries), sourceHint)
		case !selected.Found():
			return plannedDriver{}, wrapWithRegistryContext(redactRegistryError(err, p.registries), redactRegistryError(registryindex.Failures(index), p.registries))
		}
		return plannedDriver{}, redactRegistryError(err, p.registries)
	}

	drv := selected.Driver()
	var sourceURL *url.URL
	if drv.Registry != nil {
		sourceURL = drv.Registry.BaseURL
	}
	// Without the host package, take the yank status from the selected
	// record, which was read from the index.
	record := selected.VersionInfo()
	pkg := dbc.PkgInfo{Driver: drv, Version: record.Version, Yanked: record.Yanked, YankReason: record.YankReason}
	skipHost := p.platforms != nil && !p.hostDeclared() ||
		p.platforms == nil && p.hostOptional && hostBuildMissing(drv, pkg.Version, p.target)
	if !skipHost {
		pkg, err = selected.Package(p.target)
		if err != nil {
			return plannedDriver{}, redactPackageSelectError(err, p.registries, sourceURL)
		}
	}

	identity, err := canonicalRegistryIdentity(sourceURL)
	if err != nil {
		return plannedDriver{}, fmt.Errorf("driver %s: %w", name, err)
	}
	// The next sync binds the entry by this identity, so it must name exactly
	// one configured registry, whose configuration also selects the key.
	bound, err := p.bind(name, identity)
	if err != nil {
		return plannedDriver{}, err
	}
	// A new resolution has to fetch the index first to learn which
	// registry the driver comes from; a key that cannot be loaded still
	// fails before any archive is downloaded or lock file written.
	signer, err := p.signerFor(name, bound.Registry.Signing)
	if err != nil {
		return plannedDriver{}, fmt.Errorf("driver %s: %w", name, redactRegistryError(err, p.registries, sourceURL))
	}
	source := lockedSource{Type: lockSourceRegistry, URL: identity}
	pins := pinsFor(old, source, pkg.Version.String())
	var (
		artifacts  []lockedArtifact
		unmeasured []dbc.PkgInfo
	)
	if p.platforms != nil {
		artifacts, unmeasured, err = p.declaredArtifacts(drv, pkg, nil, pins)
	} else {
		artifacts, err = p.lockArtifacts(drv, pkg, pins)
	}
	if err != nil {
		return plannedDriver{}, fmt.Errorf("driver %s: %w", name, redactRegistryError(err, p.registries, sourceURL))
	}
	var size *int64
	if pkg.Path != nil {
		host, err := resolution.TargetFromPlatformTuple(pkg.PlatformTuple)
		if err != nil {
			return plannedDriver{}, err
		}
		if i := slices.IndexFunc(artifacts, func(a lockedArtifact) bool { return a.Target == host }); i >= 0 {
			pkg.ArchiveSHA256 = strings.TrimPrefix(artifacts[i].Hash, lockHashPrefix)
			size = artifacts[i].Size
		}
	}
	return plannedDriver{Name: name, Package: pkg, ArchiveSize: size, Signer: signer, Unmeasured: unmeasured,
		registryNotice: registryWarning(selected, p.registries), notices: selectedNotices(name, selected, p.registries),
		pinMiss: pinMiss, Entry: lockedDriver{
			Name:      name,
			Version:   pkg.Version.String(),
			Signer:    signer.locked(),
			Source:    source,
			Artifacts: artifacts,
		}}, nil
}

// publishedHash returns the lock file spelling of the registry's archive hash,
// or empty when none is published.
func publishedHash(pkg dbc.PkgInfo) string {
	if pkg.ArchiveSHA256 == "" {
		return ""
	}
	return lockHashPrefix + pkg.ArchiveSHA256
}

// registrySecrets lists the values in the configured registry URLs that must
// never be shown; see registryurl.Secrets.
func registrySecrets(registries []dbc.Registry) []string {
	urls := make([]*url.URL, 0, len(registries))
	for _, r := range registries {
		urls = append(urls, r.BaseURL)
	}
	return registryurl.Secrets(urls)
}

// redactURLSecrets removes the credentials from the text of err; see
// registryurl.RedactError.
func redactURLSecrets(err error, secrets []string) error {
	return registryurl.RedactError(err, secrets)
}
