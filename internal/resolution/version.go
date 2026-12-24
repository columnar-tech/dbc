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

package resolution

import (
	"errors"
	"strings"

	"github.com/Masterminds/semver/v3"
)

// ParseRegistryConstraint parses a version constraint for registry resolution.
func ParseRegistryConstraint(value string) (*semver.Constraints, error) {
	if strings.Contains(value, "+") {
		return nil, errors.New("version constraints cannot contain build metadata (for example, use =1.0.0 instead of =1.0.0+build)")
	}
	return semver.NewConstraint(value)
}

// ErrPrereleaseFiltered marks a miss that allowing prereleases would resolve.
var ErrPrereleaseFiltered = errors.New("prerelease versions filtered out")

// ErrExactVersionMissing marks a miss where no record had the exact version.
var ErrExactVersionMissing = errors.New("exact version is missing")

// ErrRequiredTargets marks a miss where no eligible record covers the targets.
var ErrRequiredTargets = errors.New("no version covers the required targets")

// ErrYankedFiltered marks a miss where every otherwise eligible record is
// yanked.
var ErrYankedFiltered = errors.New("every matching version is yanked")

// ExplicitVersion reports whether a version constraint names one complete
// version: a single term with "=" or no operator and all of major, minor and
// patch, such as "=1.2.3", "1.2.3" or "v1.2.3-rc.1". Such a request may select
// a yanked version. Ranges, wildcards, partial versions and combinations, even
// ones that allow only one version, do not count.
func ExplicitVersion(constraint string) bool {
	term := strings.TrimSpace(constraint)
	if strings.ContainsAny(term, ",|") {
		return false
	}
	term = strings.TrimSpace(strings.TrimPrefix(term, "="))
	if term == "" || strings.ContainsAny(term, " \t") {
		return false
	}
	term = strings.TrimPrefix(strings.TrimPrefix(term, "v"), "V")
	_, err := semver.StrictNewVersion(term)
	return err == nil
}

// VersionEligible reports whether v may be selected without a pin. A
// constraint alone decides, including whether a prerelease is allowed;
// without one, a prerelease needs allowPrerelease.
func VersionEligible(v *semver.Version, constraint *semver.Constraints, allowPrerelease bool) bool {
	if constraint != nil {
		return constraint.Check(v)
	}
	return allowPrerelease || v.Prerelease() == ""
}

// SameVersion compares the full normalized versions, including build metadata.
func SameVersion(a, b *semver.Version) bool {
	return a != nil && b != nil && a.String() == b.String()
}
