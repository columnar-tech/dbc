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

	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/internal/resolution"
)

// lockDriverNames is parsed as a single argument per flag occurrence. A
// plain slice would let the argument parser accept an occurrence with no name.
type lockDriverNames []string

func (names *lockDriverNames) UnmarshalText(text []byte) error {
	name := string(text)
	if err := validateLockDriverName(name); err != nil {
		return err
	}
	*names = append(*names, name)
	return nil
}

func validateLockDriverName(name string) error {
	if name == "" || strings.ContainsAny(name, " \t\r\n~^<>=!") {
		return fmt.Errorf("expected a driver name without a version constraint, got %q", name)
	}
	return nil
}

type lockUpdate struct {
	all          bool
	drivers      lockDriverNames
	allowSigners lockDriverNames
}

func (u lockUpdate) validate(list DriversList) error {
	if u.all && len(u.drivers) > 0 {
		return fmt.Errorf("--upgrade and --upgrade-driver cannot be used together")
	}
	for _, name := range u.drivers {
		if err := validateLockDriverName(name); err != nil {
			return fmt.Errorf("--upgrade-driver: %w", err)
		}
		if _, ok := list.Drivers[name]; !ok {
			return fmt.Errorf("--upgrade-driver: driver %q is not in the driver list", name)
		}
	}
	for _, name := range u.allowSigners {
		if err := validateLockDriverName(name); err != nil {
			return fmt.Errorf("--allow-signer-change: %w", err)
		}
	}
	return nil
}

func (u lockUpdate) upgrades(name string) bool {
	return u.all || slices.Contains(u.drivers, name)
}

func (u lockUpdate) checkApprovals(planned []plannedDriver) error {
	var unused []string
	for _, name := range u.allowSigners {
		if !slices.ContainsFunc(planned, func(pd plannedDriver) bool {
			return pd.Name == name && pd.signerChange != nil
		}) {
			unused = append(unused, name)
		}
	}
	if len(unused) == 0 {
		return nil
	}
	slices.Sort(unused)
	return fmt.Errorf("unused --allow-signer-change for %s; approval requires a driver in the list and the version 2 lock file whose signer changes on this run; the lock file was not changed",
		strings.Join(slices.Compact(unused), ", "))
}

// signerMismatchError describes a proposed change to a locked signer's
// identity. Unsigned sources have distinct identities even with type "none".
type signerMismatchError struct {
	name            string
	old, candidate  lockedDriver
	replay          bool
	needsUpgrade    bool
	includeUpgrade  bool
	requireExplicit bool
}

func (e *signerMismatchError) problem() string {
	var problem string
	switch {
	case e.replay:
		problem = fmt.Sprintf("the lock file pins %s, but the configuration of its source selects %s", e.old.Signer, e.candidate.Signer)
	case e.old.Signer == e.candidate.Signer:
		problem = fmt.Sprintf("the lock file has it from the unsigned %s, but it would now come from the unsigned %s, which is another signer", e.old.Source, e.candidate.Source)
	default:
		problem = fmt.Sprintf("the lock file pins %s, but its packages would now be verified with %s", e.old.Signer, e.candidate.Signer)
	}
	return fmt.Sprintf("driver %s: %s; source %s -> %s; signer type %s -> %s",
		e.name, problem, sourceIdentity(e.old.Source), sourceIdentity(e.candidate.Source), e.old.Signer.Type, e.candidate.Signer.Type)
}

func (e *signerMismatchError) Error() string {
	cmd := signerChangeCommand(e.name, e.includeUpgrade || (e.needsUpgrade && !e.requireExplicit))
	hint := "if the change is intended, run "
	if e.requireExplicit {
		hint = "to accept the change, declare the destination registry as the driver's source, then run "
	}
	return e.problem() + "; the lock file was not changed; " + hint + "`" + cmd + "`"
}

// signerChangeCommand returns the dbc lock command that approves a signer
// change of driver name, also upgrading it when upgrade is set.
func signerChangeCommand(name string, upgrade bool) string {
	cmd := "dbc lock"
	quoted := quoteLockDriverName(name)
	if upgrade {
		cmd += " --upgrade-driver " + quoted
	}
	return cmd + " --allow-signer-change " + quoted
}

// withSignerChangeAdvice explains a driver that could not be resolved again
// within its recorded signer, and how to approve another signer. Registries
// with other signers were not searched. Other errors are returned as they are.
func withSignerChangeAdvice(err error, name string, within recordedSigner, upgrade bool) error {
	advice := "if the driver now comes from another signer, run `" + signerChangeCommand(name, upgrade) + "`"
	if within.signer.Type == lockSignerNone {
		// Moving to another unsigned registry needs it declared as the source.
		advice = "if the driver now comes from another registry, set the driver's source to that registry and run `" +
			signerChangeCommand(name, false) + "`"
	}
	if _, ok := errors.AsType[*noSignerRegistryError](err); ok {
		return fmt.Errorf("driver %s: %w; the lock file was not changed; %s", name, err, advice)
	}
	if errors.Is(err, dbc.ErrPackageMiss) {
		return fmt.Errorf("%w\nonly the registries with the signer of the lock file (%s) were searched; %s", err, within, advice)
	}
	return err
}

func quoteLockDriverName(name string) string {
	// Keep ordinary driver names readable and quote shell metacharacters.
	if strings.ContainsFunc(name, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_.-", r))
	}) {
		name = "'" + strings.ReplaceAll(name, "'", `'\''`) + "'"
	}
	return name
}

func (e *signerMismatchError) accepted() string {
	msg := fmt.Sprintf("driver %s: accepted signer change from %s (%s) to %s (%s)",
		e.name, sourceIdentity(e.old.Source), signerIdentity(e.old.Signer), sourceIdentity(e.candidate.Source), signerIdentity(e.candidate.Signer))
	if e.old.Signer.Type == lockSignerOpenPGP && e.candidate.Signer.Type == lockSignerNone {
		msg += "; future installations will not verify the driver library signature"
	}
	return msg
}

func signerIdentity(s lockedSigner) string {
	if s.Type == lockSignerOpenPGP {
		return s.Type + " " + s.Fingerprint
	}
	return s.Type
}

func sourceIdentity(s lockedSource) string {
	if s.Type == lockSourceHTTP {
		return "HTTP template " + s.TemplateSHA256
	}
	return s.String()
}

// acceptSignerChange handles only continuity with the previous lock. The
// candidate has already been selected under the configured source policies.
func (p *syncPlanner) acceptSignerChange(pd *plannedDriver, old lockedDriver, explicitSource, needsUpgrade bool) error {
	if old.Signer == pd.Entry.Signer && (old.Signer.Type != lockSignerNone || old.Source.sameSource(pd.Entry.Source)) {
		return nil
	}
	change := &signerMismatchError{name: pd.Name, old: old, candidate: pd.Entry,
		needsUpgrade:    needsUpgrade,
		includeUpgrade:  p.signerHintIncludesUpgrade,
		requireExplicit: old.Signer.Type == lockSignerNone && pd.Entry.Signer.Type == lockSignerNone && !explicitSource}
	if change.requireExplicit || !slices.Contains(p.update.allowSigners, pd.Name) {
		return change
	}
	pd.signerChange = change
	pd.lockNotices = append(pd.lockNotices, change.accepted())
	return nil
}

// artifactPins are eligible for reuse only for the same version and source.
// The location is compared as recorded, before applying registry URL rewrites.
type artifactPins struct {
	name      string
	artifacts []lockedArtifact
}

func pinsFor(old *lockedDriver, source lockedSource, version string) artifactPins {
	if old == nil || old.Version != version || !old.Source.sameSource(source) {
		return artifactPins{}
	}
	return artifactPins{name: old.Name, artifacts: old.Artifacts}
}

func (pins artifactPins) reuse(a *lockedArtifact) error {
	for _, old := range pins.artifacts {
		if resolution.CanonicalTarget(old.Target) != resolution.CanonicalTarget(a.Target) || old.Location != a.Location {
			continue
		}
		if a.Hash != "" && a.Hash != old.Hash {
			return fmt.Errorf("driver %s: the published archive hash for %s at %s differs from the lock file (locked %s, published %s); the lock file was not changed. "+
				"If the publisher confirms the change, see 'Accepting a corrected archive' at https://docs.columnar.tech/dbc/guides/driver_list/",
				pins.name, a.Target.PlatformTuple(), a.Location.Value, old.Hash, a.Hash)
		}
		a.Hash, a.Size = old.Hash, old.Size
		break
	}
	return nil
}

func (pd *plannedDriver) noteUpgrade(old lockedDriver) {
	now := pd.Entry
	if pd.signerChange == nil && !old.Source.sameSource(now.Source) {
		pd.lockNotices = append(pd.lockNotices, fmt.Sprintf("driver %s: source changed from %s to %s",
			pd.Name, sourceIdentity(old.Source), sourceIdentity(now.Source)))
	}
	if old.Version != now.Version {
		pd.lockNotices = append(pd.lockNotices, fmt.Sprintf("driver %s: version changed from %s to %s", pd.Name, old.Version, now.Version))
	}
	if old.Version == now.Version && old.Source.sameSource(now.Source) {
		for _, a := range now.Artifacts {
			for _, before := range old.Artifacts {
				if resolution.CanonicalTarget(before.Target) == resolution.CanonicalTarget(a.Target) && before.Location != a.Location {
					pd.lockNotices = append(pd.lockNotices, fmt.Sprintf("driver %s: archive location for %s changed from %s to %s",
						pd.Name, a.Target.PlatformTuple(), lockedLocation(old.Source, before), lockedLocation(now.Source, a)))
				}
			}
		}
	}
}
