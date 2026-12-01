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
