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
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/internal/fslock"
	"github.com/columnar-tech/dbc/internal/registryindex"
	"github.com/columnar-tech/dbc/internal/resolution"
)

// elevationHint names the privilege-escalation mechanism for the host platform.
func elevationHint() string {
	if runtime.GOOS == "windows" {
		return "re-running from an Administrator terminal"
	}
	return "re-running with sudo"
}

func acquireLock(lockPath string, timeout time.Duration) (fslock.Lock, error) {
	lock, err := fslock.Acquire(lockPath, timeout)
	if err == nil {
		return lock, nil
	}
	if errors.Is(err, fslock.ErrLockContended) {
		return fslock.Lock{}, fmt.Errorf("another dbc operation is in progress: %w", err)
	}
	if errors.Is(err, os.ErrPermission) {
		return fslock.Lock{}, fmt.Errorf(
			"cannot write to %s: permission denied.\nThis command requires elevated privileges; try %s.",
			filepath.Dir(lockPath), elevationHint())
	}
	return fslock.Lock{}, fmt.Errorf("could not acquire lock in %s: %w", filepath.Dir(lockPath), err)
}

func wrapWithRegistryContext(err, registryErr error) error {
	if registryErr != nil {
		return fmt.Errorf("%w\n\nNote: Some driver registries were unavailable:\n%s", err, registryErr.Error())
	}
	return err
}

// registryDrivers is used by listing commands, which can show entries even
// when some registries fail, and by exact lock replay of a bound registry.
func registryDrivers(index dbc.Index, err error) ([]dbc.Driver, error) {
	if err != nil {
		return nil, err
	}
	return registryindex.Entries(index), registryindex.Failures(index)
}

func registryRequest(name string, constraint *semver.Constraints, prerelease bool, targets []string) dbc.Request {
	req := dbc.Request{Name: name, AllowPrerelease: prerelease, Targets: targets}
	if constraint != nil {
		req.Constraint = constraint.String()
		req.AllowPrerelease = constraint.IncludePrerelease
	}
	return req
}

func projectSelectionError(req dbc.Request, err error) error {
	if errors.Is(err, resolution.ErrRequiredTargets) {
		return fmt.Errorf("no version of driver %s that the driver list allows has a build for every platform in platforms (%s): %w",
			req.Name, strings.Join(req.Targets, ", "), err)
	}
	return err
}

// projectYankHint adds to err how to use a yanked version through the
// driver list.
func projectYankHint(err error, selected dbc.Selection, name string) error {
	return withYankHint(err, selected, func(version string) string {
		return fmt.Sprintf("to use it anyway, set version = \"=%s\" for driver %s in the driver list", version, name)
	})
}

// withYankHint adds to err, a miss of dbc.SelectRegistry because every
// matching version is yanked, how to request the newest of them anyway, as
// hint words it for that version.
func withYankHint(err error, selected dbc.Selection, hint func(version string) string) error {
	yanked := selected.NewestYanked()
	if yanked == nil || !errors.Is(err, resolution.ErrYankedFiltered) {
		return err
	}
	// A version constraint does not accept build metadata.
	if bare, metadataErr := yanked.SetMetadata(""); metadataErr == nil {
		yanked = &bare
	}
	return fmt.Errorf("%w; %s", err, hint(yanked.String()))
}

// selectionHints words, for one command, how to retry a selection that
// failed: with pre-releases, or with the newest yanked version.
type selectionHints struct {
	pre  string
	yank func(version string) string
}

func installHints(name string) selectionHints {
	return selectionHints{
		pre: "try: dbc install --pre " + shellQuote(name),
		yank: func(version string) string {
			return "to install it anyway, try: dbc install " + shellQuote(name+"="+version)
		},
	}
}

// selectionFailure describes the error err of dbc.SelectRegistry for driver
// name, as dbc install and dbc info report it, where index is what selected
// came from and hints says how to retry with the command.
func selectionFailure(err error, selected dbc.Selection, index dbc.Index, name string, configured func() ([]dbc.Registry, error), hints selectionHints) error {
	switch {
	case isSelectionError(err):
		return fmt.Errorf("%w\n%s", redactRegistryError(err, configured), registryHint)
	case errors.Is(err, dbc.ErrPackageMiss) && !selected.Found():
		return wrapWithRegistryContext(fmt.Errorf("could not find driver: %w", err), redactRegistryError(registryindex.Failures(index), configured))
	case errors.Is(err, resolution.ErrPrereleaseFiltered):
		return fmt.Errorf("%w; %s", err, hints.pre)
	}
	return withYankHint(redactRegistryError(err, configured), selected, hints.yank)
}

func registryWarning(selected dbc.Selection, configured func() ([]dbc.Registry, error)) string {
	if warning := selected.Warning(); warning != "" {
		return "warning: " + redactRegistryError(errors.New(warning), configured).Error()
	}
	return ""
}

func defaultBaseModel() baseModel {
	return baseModel{
		getDriverRegistry:    getDriverRegistry,
		downloadPkg:          downloadPkg,
		getRegistries:        listRegistries,
		getBuiltinRegistries: configuredBuiltinRegistries,
		getRegistryIndex:     getSingleRegistryIndex,

		downloadHTTP:         downloadHTTPPkg,
		fetchHTTP:            fetchHTTPFile,
		projectSigningPolicy: projectSigningPolicy,
	}
}

func openAndDecodeDriverList(path string) (DriversList, error) {
	p, err := driverListPath(path)
	if err != nil {
		return DriversList{}, err
	}

	f, err := os.Open(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return DriversList{}, fmt.Errorf("error opening driver list: %s doesn't exist\nDid you run `dbc init`?", path)
		}
		return DriversList{}, fmt.Errorf("error opening driver list at %s: %w", path, err)
	}
	defer f.Close()

	return decodeDriverList(f, p)
}

func isShellSafe(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch {
		case 'a' <= r && r <= 'z', 'A' <= r && r <= 'Z', '0' <= r && r <= '9':
		case r == '_', r == '.', r == '-':
		default:
			return false
		}
	}
	return true
}

func shellQuote(s string) string {
	if isShellSafe(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
