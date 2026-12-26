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
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/config"
	"github.com/columnar-tech/dbc/internal/registryurl"
	"github.com/columnar-tech/dbc/internal/resolution"
	"github.com/columnar-tech/dbc/internal/tomlconfig"
	"github.com/pelletier/go-toml/v2"
)

type DriversList struct {
	Registries []dbc.RegistryEntry `toml:"registries,omitempty"`
	// ExcludeBuiltinRegistries removes dbc's built-in registries. It is
	// combined with the global config's setting with a logical OR, so false
	// cannot bring back built-in registries that the global config excludes.
	// It is a pointer only to tell an explicit false, which is kept when the
	// file is written back and warned about, from an omitted key.
	ExcludeBuiltinRegistries *bool `toml:"exclude_builtin_registries,omitempty"`
	// SigningKeys are the keys that Registries can name in signing_key.
	SigningKeys map[string]dbc.SigningKeyDefinition `toml:"signing_keys,omitempty"`
	// Platforms are the platform tuples that drivers are resolved for: the
	// version of a driver must have a build for each of them, and the lock
	// file records each of them. nil resolves drivers without regard to
	// platforms; an empty list is an error.
	Platforms []string              `toml:"platforms,omitempty"`
	Drivers   map[string]driverSpec `toml:"drivers" comment:"dbc driver list"`
	// Network is decoded only to reject it: network settings are read from
	// the user config, never from a project's dbc.toml.
	Network map[string]any `toml:"network,omitempty"`

	// path is the absolute path of the file the list was decoded from. A
	// relative public_key_file is resolved against its directory.
	path string
}

// decodeDriverList decodes a driver list read from the file at path and
// checks its registry configuration, so that a command never works with,
// or writes back, registries or signing keys that are invalid. A key that
// dbc does not know is an error, so that a command does not drop it when it
// writes the list back. Every error names path once, so callers do not add
// it again.
func decodeDriverList(r io.Reader, path string) (DriversList, error) {
	list, err := decodeDriverListAt(r, path)
	if err != nil {
		return DriversList{}, fmt.Errorf("%s: %w", path, err)
	}
	return list, nil
}

func decodeDriverListAt(r io.Reader, path string) (DriversList, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return DriversList{}, err
	}
	var list DriversList
	if err := tomlconfig.Unmarshal(data, &list); err != nil {
		return DriversList{}, err
	}
	if err := decodeHTTPSources(data, &list); err != nil {
		return DriversList{}, err
	}
	list.path = path
	if abs, err := filepath.Abs(path); err == nil {
		list.path = abs
	}
	if project := list.projectConfig(); project != nil {
		if err := project.Validate(); err != nil {
			return DriversList{}, err
		}
	}
	return list, nil
}

// projectConfig returns the registry configuration of the list, or nil when
// it declares none, so that the global config and the defaults apply as is.
func (l DriversList) projectConfig() *dbc.ProjectConfig {
	if len(l.Registries) == 0 && !l.excludeBuiltin() && len(l.SigningKeys) == 0 {
		return nil
	}
	return &dbc.ProjectConfig{
		Registries:               l.Registries,
		ExcludeBuiltinRegistries: l.excludeBuiltin(),
		SigningKeys:              l.SigningKeys,
		Path:                     l.path,
	}
}

// registriesChanged reports whether two DriversList values would produce
// a different EFFECTIVE registry resolution when combined with the
// current process-wide globalRegistryConfig and built-in defaults. This
// is what the client actually uses to resolve drivers, so changes that
// the merge would collapse (e.g. flipping exclude_builtin_registries when
// the global config already excludes the built-in registries, or removing
// an exact duplicate entry) are correctly NOT treated as drift.
//
// Implemented by running both lists through the same newDBCClient merge
// path and comparing the resulting normalized URLs and the signing policy
// of each registry. Display-only fields like RegistryEntry.Name and signing
// key definitions that no registry names are ignored.
func registriesChanged(a, b DriversList) bool {
	regsA, errA := effectiveRegistries(a)
	regsB, errB := effectiveRegistries(b)
	// If either side fails to produce a merged set (e.g. invalid config),
	// treat as changed so the command aborts rather than writing against
	// a config we can't analyze.
	if errA != nil || errB != nil {
		return true
	}
	if len(regsA) != len(regsB) {
		return true
	}
	for i := range regsA {
		if regsA[i].url != regsB[i].url || !regsA[i].signing.Equal(regsB[i].signing) {
			return true
		}
	}
	return false
}

type effectiveRegistry struct {
	url     string
	signing dbc.SigningPolicy
}

// effectiveRegistries returns the registries, with normalized URLs, that the
// client would use after merging the given DriversList with the current
// global config and built-in defaults. It builds a throwaway client via
// newDBCClient so merge semantics stay in sync with what NewClient actually
// uses.
func effectiveRegistries(list DriversList) ([]effectiveRegistry, error) {
	c, err := newDBCClient(list.projectConfig())
	if err != nil {
		return nil, err
	}
	regs := c.Registries()
	out := make([]effectiveRegistry, len(regs))
	for i, r := range regs {
		out[i].signing = r.Signing
		if r.BaseURL != nil {
			out[i].url = normalizeRegistryURL(r.BaseURL.String())
		}
	}
	return out, nil
}

// normalizeRegistryURL returns a canonical form of a registry URL for
// equality comparisons. Only truly no-op differences are collapsed (see
// registryurl.Endpoint):
//
//   - scheme and host are lowercased (case-insensitive per RFC 3986), and
//     the default port of the scheme is dropped
//   - escapes in the path are spelled as RFC 3986 normalizes them
//   - a trailing slash on the path is stripped
//   - fragments are dropped (not sent on HTTP requests)
//
// Query, userinfo, and path segments are preserved because they can
// change the effective registry endpoint (tenant selector in query,
// credential-bearing userinfo, path-addressed registry mount points).
// A concurrent edit that flips any of those MUST still trigger the
// config-drift abort in dbc add.
func normalizeRegistryURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return registryurl.Endpoint(u).String()
}

// applyProjectRegistries rebuilds the process-wide dbc client with the
// registry overrides declared in the project's dbc.toml, so subsequent calls
// through getDriverRegistry see the merged registry list. No-op when neither
// registries nor exclude_builtin_registries are set.
func applyProjectRegistries(list DriversList) error {
	if list.Network != nil {
		return dbc.ErrProjectNetwork
	}
	project := list.projectConfig()
	if project == nil {
		return nil
	}
	b, err := buildDBCClient(project)
	if err != nil {
		return fmt.Errorf("error configuring project registries: %w", err)
	}
	setDBCClient(b)
	return nil
}

// applyProjectRegistriesFromCWD loads the registry overrides from a dbc.toml in
// the current working directory (if present) and applies them to the
// process-wide client, so read-only discovery commands (search, info, docs)
// resolve drivers against the same registry set that `dbc add`/`dbc sync` use
// in the same project. This keeps behavior consistent between project-level and
// global config: a project that adds registries or sets exclude_builtin_registries
// affects what those commands can see, not just add/sync.
//
// A missing dbc.toml is not an error — these commands must still work outside a
// project, falling back to the global + built-in default registries. A dbc.toml
// that exists but can't be decoded is a hard error (with its path) so the user
// isn't silently shown the wrong registry set. Unlike add/sync, this read is
// not taken under the project lock: these commands never mutate dbc.toml, so a
// best-effort snapshot is acceptable.
//
// DBC_BASE_URL overrides all registry configuration, so when it's set this is a
// no-op that never touches dbc.toml.
func applyProjectRegistriesFromCWD() error {
	if os.Getenv("DBC_BASE_URL") != "" {
		return nil
	}

	list, err := readDriverListFromCWD()
	if err != nil || list == nil {
		return err
	}
	if err := applyProjectRegistries(*list); err != nil {
		return err
	}
	if warning := projectRegistryWarning(*list); warning != "" {
		fmt.Fprintln(os.Stderr, warning)
	}
	return nil
}

// readDriverListFromCWD reads and validates the dbc.toml in the current
// working directory without taking the project lock. It returns nil when
// there is none.
func readDriverListFromCWD() (*DriversList, error) {
	p, err := driverListPath("./dbc.toml")
	if err != nil {
		return nil, err
	}

	f, err := os.Open(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("error opening driver list at %s: %w", p, err)
	}
	defer f.Close()

	list, err := decodeDriverList(f, p)
	if err != nil {
		return nil, fmt.Errorf("error decoding driver list: %w", err)
	}
	return &list, nil
}

// excludeBuiltin reports whether the driver list excludes the built-in
// registries.
func (list DriversList) excludeBuiltin() bool {
	return list.ExcludeBuiltinRegistries != nil && *list.ExcludeBuiltinRegistries
}

// projectRegistryWarning returns a warning when the driver list sets
// exclude_builtin_registries = false but the user config excludes the
// built-in registries, so the project's setting has no effect; otherwise "".
func projectRegistryWarning(list DriversList) string {
	if list.ExcludeBuiltinRegistries == nil || *list.ExcludeBuiltinRegistries {
		return ""
	}
	if os.Getenv("DBC_BASE_URL") != "" || globalRegistryConfig == nil || !globalRegistryConfig.ExcludeBuiltinRegistries {
		return ""
	}
	return "warning: exclude_builtin_registries = false in dbc.toml has no effect because the user config sets exclude_builtin_registries = true"
}

type driverSpec struct {
	Prerelease string              `toml:"prerelease,omitempty"`
	Version    *semver.Constraints `toml:"version"`
	// Source, when set, is the only registry the driver is resolved from,
	// or an HTTP source.
	Source *driverSource `toml:"source,inline,omitempty"`

	// exact is the version that the version requirement of a driver with an
	// HTTP source pins, read from the file as written; see exactHTTPVersion.
	exact *semver.Version
}

// isHTTP reports whether the driver has an HTTP source.
func (spec driverSpec) isHTTP() bool { return spec.Source != nil && spec.Source.Type == sourceTypeHTTP }

// decodeHTTPSources reads, from the same bytes as list, what the typed
// decoding of a driver with an HTTP source loses or ignores: the version
// requirement as written, which must pin one exact version, and the keys of
// the source, which must all be known. Registry constraints are validated
// separately so HTTP exact versions can retain build metadata.
func decodeHTTPSources(data []byte, list *DriversList) error {
	var raw struct {
		Drivers map[string]struct {
			Version    any            `toml:"version"`
			Prerelease any            `toml:"prerelease"`
			Source     map[string]any `toml:"source"`
		} `toml:"drivers"`
	}
	if err := toml.Unmarshal(data, &raw); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(list.Drivers)) {
		spec := list.Drivers[name]
		d := raw.Drivers[name]
		if !spec.isHTTP() {
			if value, ok := d.Version.(string); ok {
				constraint, err := resolution.ParseRegistryConstraint(value)
				if err != nil {
					return fmt.Errorf("driver %s: invalid version constraint: %w", name, err)
				}
				spec.Version = constraint
				list.Drivers[name] = spec
			}
			continue
		}
		for _, key := range slices.Sorted(maps.Keys(d.Source)) {
			if !slices.Contains(httpSourceKeys, key) {
				// Strict decoding has already rejected unknown keys, so only a
				// key of another source type gets here. dbc defines it, so it
				// can be shown, unlike an unknown key.
				return fmt.Errorf("driver %s: an HTTP source cannot set %s, only %s",
					name, key, strings.Join(httpSourceKeys, ", "))
			}
		}
		if d.Prerelease != nil {
			return fmt.Errorf("driver %s: a driver with an HTTP source has an exact version, so prerelease does not apply", name)
		}
		v, err := exactHTTPVersion(d.Version)
		if err != nil {
			return fmt.Errorf("driver %s: %w", name, err)
		}
		spec.exact = v
		list.Drivers[name] = spec
	}
	return nil
}

func (spec driverSpec) withPrerelease() driverSpec {
	if spec.Version != nil && spec.Prerelease == "allow" {
		constraint := *spec.Version
		constraint.IncludePrerelease = true
		spec.Version = &constraint
	}
	return spec
}

func GetDriverList(fname string) ([]dbc.PkgInfo, error) {
	f, err := os.Open(fname)
	if err != nil {
		return nil, fmt.Errorf("error opening driver list %s: %w", fname, err)
	}
	defer f.Close()
	m, err := decodeDriverList(f, fname)
	if err != nil {
		return nil, fmt.Errorf("error decoding driver list: %w", err)
	}

	if m.Network != nil {
		return nil, fmt.Errorf("error decoding driver list %s: %w", fname, dbc.ErrProjectNetwork)
	}

	// Build a per-call client scoped to this list's registry overrides so
	// repeated calls in the same process don't leak configuration from one
	// dbc.toml to another. Unlike add/sync (which own the process for one
	// command), GetDriverList is a library helper that may be called
	// multiple times.
	client, err := newDBCClient(m.projectConfig())
	if err != nil {
		return nil, fmt.Errorf("error configuring project registries: %w", err)
	}
	if err := validateDriverSources(m); err != nil {
		return nil, fmt.Errorf("error in driver list %s: %w", fname, err)
	}
	for _, name := range slices.Sorted(maps.Keys(m.Drivers)) {
		if m.Drivers[name].isHTTP() {
			return nil, fmt.Errorf("error in driver list %s: driver %s has an HTTP source, which GetDriverList does not support; use dbc lock and dbc sync", fname, name)
		}
	}

	configured := func() ([]dbc.Registry, error) { return client.Registries(), nil }
	ctx := context.Background()
	planner := syncPlanner{
		registries: configured,
		registryIndex: func(reg dbc.Registry) (dbc.Index, error) {
			return client.FetchRegistryIndex(ctx, reg.BaseURL)
		},
	}
	var signing dbc.SigningOperation
	var pkgs []dbc.PkgInfo
	var warning string
	platform := config.PlatformTuple()
	for _, name := range slices.Sorted(maps.Keys(m.Drivers)) {
		spec := m.Drivers[name].withPrerelease()
		var index dbc.Index
		if spec.Source == nil {
			index, err = planner.loadIndex()
		} else {
			target, targetErr := spec.Source.target(m.Registries)
			if targetErr != nil {
				return nil, fmt.Errorf("driver %s: %w", name, targetErr)
			}
			index, err = planner.sourceIndex(name, target)
		}
		if err != nil {
			return nil, err
		}
		selected, err := dbc.SelectRegistry(&signing, index, registryRequest(name, spec.Version, spec.Prerelease == "allow", []string{platform}))
		if isSelectionError(err) {
			return nil, fmt.Errorf("%w\n%s", redactRegistryError(err, configured), sourceHint)
		}
		if errors.Is(err, dbc.ErrPackageMiss) && !selected.Found() && spec.Source != nil {
			return nil, fmt.Errorf("driver `%s` not found in %s", name, spec.Source)
		}
		if err == nil {
			var pkg dbc.PkgInfo
			pkg, err = selected.Package(platform)
			if err == nil {
				pkgs = append(pkgs, pkg)
				if notice := registryWarning(selected, configured); notice != "" {
					warning = notice
				}
			}
		}
		if err != nil {
			err = projectYankHint(err, selected, name)
			return nil, fmt.Errorf("error finding version for driver %s: %w", name, redactRegistryError(err, configured))
		}
	}
	if warning != "" {
		fmt.Fprintln(os.Stderr, warning)
	}

	return pkgs, nil
}
