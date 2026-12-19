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
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/columnar-tech/dbc/internal/registryurl"
	"github.com/columnar-tech/dbc/internal/tomlconfig"
)

// RegistryEntry is a single registry declared in a global config.toml or a
// project's dbc.toml.
type RegistryEntry struct {
	URL  string `toml:"url"`
	Name string `toml:"name,omitempty"`
	// SigningKey selects the key that the registry's driver packages are
	// verified with. When it is omitted (nil), the built-in Columnar key is
	// used. A string names a [signing_keys] definition in the same file or a
	// built-in key. false declares that the
	// registry's packages are not signed. Any other value is an error.
	SigningKey any `toml:"signing_key,omitempty"`
}

// SigningKeyTypeOpenPGP is the only supported SigningKeyDefinition.Type.
const SigningKeyTypeOpenPGP = "openpgp"

type builtInSigningKeyDefinition struct {
	name string
	load func() (*SigningKey, error)
}

var builtInSigningKeys = [...]builtInSigningKeyDefinition{
	{name: "columnar", load: ColumnarSigningKey},
}

var defaultSigningKey = &builtInSigningKeys[0]

func findBuiltInSigningKey(name string) *builtInSigningKeyDefinition {
	for i := range builtInSigningKeys {
		if builtInSigningKeys[i].name == name {
			return &builtInSigningKeys[i]
		}
	}
	return nil
}

func (d *builtInSigningKeyDefinition) policy() (SigningPolicy, error) {
	key, err := d.load()
	if err != nil {
		return SigningPolicy{}, fmt.Errorf("load built-in signing key %q: %w", d.name, err)
	}
	return SigningPolicy{kind: signingWithKey, key: key, name: d.name}, nil
}

// SigningKeyDefinition is a [signing_keys.<name>] table. Exactly one of
// PublicKey (an ASCII-armored OpenPGP public key) and PublicKeyFile (the path
// of a file holding one, armored or binary) must be set. A relative
// PublicKeyFile is resolved against the directory of the file that defines
// it.
type SigningKeyDefinition struct {
	Type          string  `toml:"type"`
	PublicKey     *string `toml:"public_key,multiline,omitempty"`
	PublicKeyFile *string `toml:"public_key_file,omitempty"`
}

// GlobalConfig is the schema of a user's global dbc config.toml.
type GlobalConfig struct {
	Registries []RegistryEntry `toml:"registries"`
	// ExcludeBuiltinRegistries removes dbc's built-in registries from the
	// registry list. Registries declared in [[registries]] are kept.
	ExcludeBuiltinRegistries bool `toml:"exclude_builtin_registries,omitempty"`
	// SigningKeys are the keys that Registries can name in signing_key.
	SigningKeys map[string]SigningKeyDefinition `toml:"signing_keys,omitempty"`
	// Network holds settings that change where requests are sent. They are
	// only read from the user's config, never from a project's dbc.toml.
	Network NetworkConfig `toml:"network,omitempty"`
	// Path is the file the config was read from. LoadGlobalConfig sets it.
	Path string `toml:"-"`
}

// SigningPolicy looks up a named key in the user config or among built-in
// keys, for example for dbc install --signing-key. A nil config looks up
// only built-in keys. Key files are read when the key is resolved.
func (c *GlobalConfig) SigningPolicy(name string) (SigningPolicy, error) {
	if name == "" {
		return SigningPolicy{}, errors.New("signing key name must not be empty")
	}
	var def SigningKeyDefinition
	var ok bool
	if c != nil {
		def, ok = c.SigningKeys[name]
	}
	if !ok {
		if builtIn := findBuiltInSigningKey(name); builtIn != nil {
			return builtIn.policy()
		}
		return SigningPolicy{}, fmt.Errorf("signing key %q is not defined in [signing_keys] of the user config or among built-in keys", name)
	}
	policy, err := signingPolicyFromDefinition(name, def, c.Path, false)
	if err != nil {
		return SigningPolicy{}, fmt.Errorf("signing key %q: %w", name, err)
	}
	return policy, nil
}

// ProjectConfig is the registry configuration of a project's dbc.toml.
type ProjectConfig struct {
	Registries []RegistryEntry
	// ExcludeBuiltinRegistries removes dbc's built-in registries from the
	// registry list. A project cannot bring back built-in registries that the
	// global config excludes.
	ExcludeBuiltinRegistries bool
	// SigningKeys are the keys that Registries can name in signing_key.
	SigningKeys map[string]SigningKeyDefinition
	// Path is the file the config was read from.
	Path string
}

// LoadGlobalConfig reads config.toml from configDir. It returns (nil, nil) if
// the file does not exist; every entry is validated, and a key that dbc does
// not know is an error.
func LoadGlobalConfig(configDir string) (*GlobalConfig, error) {
	configPath := filepath.Join(configDir, "config.toml")
	data, err := os.ReadFile(configPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}

	var cfg GlobalConfig
	if err := tomlconfig.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("invalid %s: %w", configPath, err)
	}
	cfg.Path = absPath(configPath)

	if _, err := parseRegistryConfig(cfg.Registries, cfg.SigningKeys, cfg.Path, false); err != nil {
		return nil, fmt.Errorf("%s: %w", configPath, err)
	}

	if _, err := newURLRouter(cfg.Network.URLReplacements); err != nil {
		return nil, fmt.Errorf("%s: %w", configPath, err)
	}

	return &cfg, nil
}

// ErrProjectNetwork is returned when a project's dbc.toml contains a network
// table. Network settings such as URL replacements are only read from the
// user's config, so a project cannot redirect requests.
var ErrProjectNetwork = errors.New("network settings are only read from the user config, not from dbc.toml; remove the [network] table")

// LoadProjectConfig reads only the registry configuration (registries,
// exclude_builtin_registries and signing_keys) from a project's dbc.toml, leaving
// driver specifications to the caller. Missing files and malformed entries
// are errors. So is a key that dbc does not know, except within drivers and
// platforms, which are not read.
//
// Pass the result to WithProjectConfig.
func LoadProjectConfig(path string) (*ProjectConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to open %s: %w", path, err)
	}

	// The keys at the top level are those of a driver list, which dbc's
	// command line reads; drivers and platforms are only recognized.
	var cfg struct {
		Registries               []RegistryEntry                 `toml:"registries"`
		ExcludeBuiltinRegistries bool                            `toml:"exclude_builtin_registries"`
		SigningKeys              map[string]SigningKeyDefinition `toml:"signing_keys"`
		Platforms                any                             `toml:"platforms"`
		Drivers                  any                             `toml:"drivers"`
		Network                  map[string]any                  `toml:"network"`
	}
	if err := tomlconfig.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("invalid %s: %w", path, err)
	}
	if cfg.Network != nil {
		return nil, fmt.Errorf("%s: %w", path, ErrProjectNetwork)
	}
	project := &ProjectConfig{
		Registries:               cfg.Registries,
		ExcludeBuiltinRegistries: cfg.ExcludeBuiltinRegistries,
		SigningKeys:              cfg.SigningKeys,
		Path:                     absPath(path),
	}
	if _, err := parseRegistryConfig(project.Registries, project.SigningKeys, project.Path, true); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return project, nil
}

// absPath returns path made absolute, so that a relative public_key_file
// keeps its base when the working directory changes. The path is not
// resolved through symbolic links. An empty path, a configuration that does
// not come from a file, stays empty.
func absPath(path string) string {
	if path == "" {
		return ""
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// Validate checks the registry entries and signing key definitions of the
// project on their own, without merging them with other configuration or
// reading key files.
func (c *ProjectConfig) Validate() error {
	_, err := parseRegistryConfig(c.Registries, c.SigningKeys, c.Path, true)
	return err
}

// parseRegistryConfig validates the registry entries and signing key
// definitions of one configuration file, and returns the registries with
// their signing policies. Every definition is checked, including ones that
// no registry names; a signing_key name is looked up only in keys, the
// definitions of the same file. path is the file the configuration was read
// from, or empty when it was built in memory. project is true for a
// project's dbc.toml, whose key files must be inside the project directory.
func parseRegistryConfig(entries []RegistryEntry, keys map[string]SigningKeyDefinition, path string, project bool) ([]Registry, error) {
	policies, err := signingPoliciesFromDefinitions(keys, path, project)
	if err != nil {
		return nil, err
	}
	return registriesFromEntries(entries, policies)
}

// signingPoliciesFromDefinitions checks the [signing_keys] definitions of one
// configuration file and returns their policies by name; path and project
// are as for parseRegistryConfig.
func signingPoliciesFromDefinitions(keys map[string]SigningKeyDefinition, path string, project bool) (map[string]SigningPolicy, error) {
	policies := make(map[string]SigningPolicy, len(keys))
	for _, name := range slices.Sorted(maps.Keys(keys)) {
		policy, err := signingPolicyFromDefinition(name, keys[name], path, project)
		if err != nil {
			return nil, fmt.Errorf("signing key %q: %w", name, err)
		}
		policies[name] = policy
	}
	return policies, nil
}

// registriesFromEntries returns the registries of entries with the signing
// policies that their signing_key selects among policies.
func registriesFromEntries(entries []RegistryEntry, policies map[string]SigningPolicy) ([]Registry, error) {
	registries := make([]Registry, 0, len(entries))
	// A name identifies a registry within its file, so it must not repeat
	// there; the same name in the user config and in a project is allowed.
	names := map[string]int{}
	// Errors name the entry by its index and field, never by a value: a
	// value can be a URL with credentials or a token pasted by mistake.
	for i, e := range entries {
		u, err := parseRegistryEntryURL(e)
		if err != nil {
			return nil, fmt.Errorf("invalid registries[%d].url: %w", i, err)
		}
		if e.Name != "" {
			if first, ok := names[e.Name]; ok {
				return nil, fmt.Errorf("invalid registries[%d].name: duplicates registries[%d].name", i, first)
			}
			names[e.Name] = i
		}
		policy, err := entrySigningPolicy(e.SigningKey, policies)
		if err != nil {
			return nil, fmt.Errorf("invalid registries[%d].signing_key: %w", i, err)
		}
		registries = append(registries, Registry{Name: e.Name, BaseURL: u, Signing: policy})
	}
	return registries, nil
}

// signingPolicyFromDefinition checks one [signing_keys.<name>] definition of
// the configuration file at path and returns the policy that a registry
// naming it gets. An inline public_key is parsed now; a public_key_file is
// only read when a registry needs its key. project is as for
// registriesFromEntries.
func signingPolicyFromDefinition(name string, def SigningKeyDefinition, path string, project bool) (SigningPolicy, error) {
	switch {
	case name == "":
		return SigningPolicy{}, errors.New("name must not be empty")
	case findBuiltInSigningKey(name) != nil:
		return SigningPolicy{}, fmt.Errorf("the name %q is reserved for a built-in signing key", name)
	case def.Type == "":
		return SigningPolicy{}, fmt.Errorf("type is required; the supported type is %q", SigningKeyTypeOpenPGP)
	case def.Type != SigningKeyTypeOpenPGP:
		// The value isn't repeated: it can be anything pasted by mistake.
		return SigningPolicy{}, fmt.Errorf("unsupported type; the supported type is %q", SigningKeyTypeOpenPGP)
	case (def.PublicKey == nil) == (def.PublicKeyFile == nil):
		return SigningPolicy{}, errors.New("exactly one of public_key and public_key_file must be set")
	case def.PublicKey != nil && *def.PublicKey == "":
		return SigningPolicy{}, errors.New("public_key must not be empty")
	case def.PublicKeyFile != nil:
		file, err := newSigningKeyFile(*def.PublicKeyFile, path, project)
		if err != nil {
			return SigningPolicy{}, err
		}
		return SigningPolicy{kind: signingFromFile, file: file, name: name}, nil
	}
	key, err := NewArmoredOpenPGPSigningKey(*def.PublicKey)
	if err != nil {
		return SigningPolicy{}, fmt.Errorf("public_key: %w", err)
	}
	return SigningPolicy{kind: signingWithKey, key: key, name: name}, nil
}

// lookupSigningPolicy searches a file's validated definitions and the built-ins.
func lookupSigningPolicy(name string, policies map[string]SigningPolicy) (SigningPolicy, bool, error) {
	if policy, ok := policies[name]; ok {
		return policy, true, nil
	}
	if def := findBuiltInSigningKey(name); def != nil {
		policy, err := def.policy()
		return policy, true, err
	}
	return SigningPolicy{}, false, nil
}

// entrySigningPolicy returns the policy that a registry entry's signing_key
// selects, looking a name up in the same file or among built-in keys. Its
// errors omit key names. The caller identifies the entry and field.
func entrySigningPolicy(value any, policies map[string]SigningPolicy) (SigningPolicy, error) {
	switch v := value.(type) {
	case nil:
		return SigningPolicy{}, nil
	case bool:
		if v {
			return SigningPolicy{}, errors.New("true is not valid; name a [signing_keys] definition or a built-in key, omit signing_key for the Columnar key, or set it to false for an unsigned registry")
		}
		return Unsigned(), nil
	case string:
		if v == "" {
			return SigningPolicy{}, errors.New("must not be empty")
		}
		policy, ok, err := lookupSigningPolicy(v, policies)
		if !ok {
			return SigningPolicy{}, errors.New("not defined in [signing_keys] of the same file or among built-in keys")
		}
		return policy, err
	default:
		return SigningPolicy{}, fmt.Errorf("must be a [signing_keys] name, a built-in key name, or false, not %T", value)
	}
}

// parseRegistryEntryURL parses the url of a registry entry. Like
// registryurl.Parse and registryurl.CheckPath, its errors never contain the
// URL.
func parseRegistryEntryURL(e RegistryEntry) (*url.URL, error) {
	u, err := registryurl.Parse(e.URL)
	if err != nil {
		return nil, err
	}
	// Another spelling of the path of a registry that the user or dbc
	// trusts must not get past the check of its signing policy.
	if err := registryurl.CheckPath(u); err != nil {
		return nil, err
	}
	return u, nil
}

// registryURLKey returns a canonical form of a registry URL that collapses
// only truly no-op differences (see registryurl.Endpoint): scheme/host
// casing, the default port of the scheme, the spelling of escapes in the
// path, a trailing slash on the path, and fragments. Query, userinfo, and
// path segments are preserved because they change the effective registry
// endpoint (tenant selectors, credential-bearing URLs, path-mounted
// registries) and must be treated as distinct registries.
func registryURLKey(u *url.URL) string {
	return registryurl.Endpoint(u).String()
}

// registryTrustKey returns the identity of a registry URL for the signing
// trust boundary. Like the source identity of a lock file, it leaves out the
// user information, query and fragment, so a registry that differs only in
// them (for example a tenant selected with a query parameter) is the same
// registry here, although it is a separate endpoint for merging. The default
// port of the scheme is also left out.
func registryTrustKey(u *url.URL) string {
	scheme, host := registryurl.Authority(u)
	return scheme + "://" + host + strings.TrimRight(registryurl.EscapedPath(u), "/")
}

// checkProjectRedeclarations rejects a project registry that declares a
// registry from the user's config, or a built-in default registry, with a
// different signing policy. A project's dbc.toml can add registries, but it
// cannot change how a registry that the user or dbc already trusts is
// verified. Registries are compared by registryTrustKey, so a project cannot
// get around this with another query or user information; when several
// trusted registries share the key, the project's declaration must match all
// of them. The defaults are compared unless the user's config excludes them
// (exclude_builtin_registries) or declares the same endpoint itself; a
// project's exclude_builtin_registries does not lift this check. Policies are the same when they verify with the
// same certificate; an inline copy of the Columnar key is the same as the
// built-in key. Policies that read a key file are never the same, because the
// files are not read here; the project's declaration has to be removed
// instead.
func checkProjectRedeclarations(projectRegs []Registry, globalRegs []Registry, globalExcludeBuiltin bool, defaults []Registry) error {
	trusted := slices.Clip(globalRegs)
	if !globalExcludeBuiltin {
		overridden := make(map[string]bool)
		for _, r := range globalRegs {
			if r.BaseURL != nil {
				overridden[registryURLKey(r.BaseURL)] = true
			}
		}
		for _, r := range defaults {
			if r.BaseURL != nil && !overridden[registryURLKey(r.BaseURL)] {
				trusted = append(trusted, r)
			}
		}
	}
	declared := make(map[string][]Registry)
	for _, r := range trusted {
		if r.BaseURL == nil {
			continue
		}
		key := registryTrustKey(r.BaseURL)
		declared[key] = append(declared[key], r)
	}
	for _, p := range projectRegs {
		if p.BaseURL == nil {
			continue
		}
		for _, existing := range declared[registryTrustKey(p.BaseURL)] {
			same, err := p.Signing.sameKeyWithoutFiles(existing.Signing)
			if err != nil {
				return fmt.Errorf("registry %s: %w", registryurl.ForMessage(p.BaseURL), err)
			}
			if same {
				continue
			}
			return fmt.Errorf("registry %s in the project is also declared by the user config or by dbc's defaults, with %s; a project cannot change how that registry is verified (it declares %s), so remove it from the project's registries",
				registryurl.ForMessage(p.BaseURL), existing.Signing, p.Signing)
		}
	}
	return nil
}

// RegistryOrigin identifies where an effective registry was configured.
type RegistryOrigin string

const (
	// RegistryOriginProject identifies a registry from the project's configuration.
	RegistryOriginProject RegistryOrigin = "project"
	// RegistryOriginUser identifies a registry from the user's configuration.
	RegistryOriginUser RegistryOrigin = "user"
	// RegistryOriginBuiltin identifies a registry supplied by dbc.
	RegistryOriginBuiltin RegistryOrigin = "built-in"
	// RegistryOriginExplicit identifies a registry supplied through a client option.
	RegistryOriginExplicit RegistryOrigin = "explicit"
)

// ConfiguredRegistry pairs a registry with the origin of its effective configuration.
type ConfiguredRegistry struct {
	Registry Registry
	Origin   RegistryOrigin
}

// SigningKeyOrigin identifies where a signing key is defined.
type SigningKeyOrigin string

const (
	// SigningKeyOriginProject identifies a key defined in the project's configuration.
	SigningKeyOriginProject SigningKeyOrigin = "project"
	// SigningKeyOriginUser identifies a key defined in the user's configuration.
	SigningKeyOriginUser SigningKeyOrigin = "user"
	// SigningKeyOriginBuiltin identifies a key supplied by dbc.
	SigningKeyOriginBuiltin SigningKeyOrigin = "built-in"
)

// ConfiguredSigningKey is one signing key definition. Name is always the
// policy's KeyName.
type ConfiguredSigningKey struct {
	Name   string
	Origin SigningKeyOrigin
	Policy SigningPolicy
}

// ConfiguredSigningKeys lists the signing key definitions of project, of
// global and of dbc, in that order and by name within each, including keys
// that no registry uses. A name defined in both project and global appears
// once for each. A nil config contributes no keys; the built-in keys are
// always listed, as excluding the built-in registries does not remove them.
// A definition that is invalid, or a built-in key that cannot be parsed, is
// an error. A public_key_file is not read: resolve a key's Policy to read it.
// Each call returns a new slice.
func ConfiguredSigningKeys(global *GlobalConfig, project *ProjectConfig) ([]ConfiguredSigningKey, error) {
	var keys []ConfiguredSigningKey
	add := func(defs map[string]SigningKeyDefinition, path string, isProject bool, origin SigningKeyOrigin) error {
		policies, err := signingPoliciesFromDefinitions(defs, path, isProject)
		if err != nil {
			return err
		}
		for _, name := range slices.Sorted(maps.Keys(policies)) {
			keys = append(keys, ConfiguredSigningKey{Name: policies[name].KeyName(), Origin: origin, Policy: policies[name]})
		}
		return nil
	}
	if project != nil {
		if err := add(project.SigningKeys, project.Path, true, SigningKeyOriginProject); err != nil {
			return nil, fmt.Errorf("%s: %w", project.Path, err)
		}
	}
	if global != nil {
		if err := add(global.SigningKeys, global.Path, false, SigningKeyOriginUser); err != nil {
			return nil, fmt.Errorf("%s: %w", global.Path, err)
		}
	}
	builtins := len(keys)
	for i := range builtInSigningKeys {
		policy, err := builtInSigningKeys[i].policy()
		if err != nil {
			return nil, err
		}
		keys = append(keys, ConfiguredSigningKey{Name: policy.KeyName(), Origin: SigningKeyOriginBuiltin, Policy: policy})
	}
	// builtInSigningKeys keeps the default key first, so the copies are
	// sorted here.
	slices.SortFunc(keys[builtins:], func(a, b ConfiguredSigningKey) int { return strings.Compare(a.Name, b.Name) })
	return keys, nil
}

// mergeRegistries combines project, global, and default registries into a
// deduplicated list in priority order: project first, then global, then
// built-in defaults (unless excludeBuiltin is set). A registry is kept whole,
// with its signing policy, from the first tier that declares its URL.
func mergeRegistries(
	projectRegs []Registry,
	globalRegs []Registry,
	excludeBuiltin bool,
	defaults []Registry,
) []ConfiguredRegistry {
	seen := make(map[string]bool)
	var result []ConfiguredRegistry

	add := func(registries []Registry, origin RegistryOrigin) {
		for _, r := range registries {
			if r.BaseURL == nil {
				continue
			}
			key := registryURLKey(r.BaseURL)
			if seen[key] {
				continue
			}
			seen[key] = true
			result = append(result, ConfiguredRegistry{Registry: r, Origin: origin})
		}
	}

	add(projectRegs, RegistryOriginProject)
	add(globalRegs, RegistryOriginUser)
	if !excludeBuiltin {
		add(defaults, RegistryOriginBuiltin)
	}

	return result
}

// WithGlobalConfig applies the registries declared in a loaded global config
// on top of the client's built-in defaults. Pass nil (or an empty config) to
// leave the default registry set untouched.
//
// WithBaseURL takes precedence over this option — when set, registries from
// the global config are ignored.
func WithGlobalConfig(cfg *GlobalConfig) Option {
	return func(c *clientConfig) {
		c.globalConfig = cfg
	}
}

// WithProjectConfig applies the registry configuration of a project's
// dbc.toml, usually read with LoadProjectConfig, on top of the global and
// default registries. The built-in registries are excluded when its
// ExcludeBuiltinRegistries is true or when the global config excludes them;
// a project cannot bring back built-in registries that the global config
// excludes.
//
// NewClient returns an error if any entry or signing key definition is
// malformed. The merged registry list may be empty (e.g.
// ExcludeBuiltinRegistries=true with no project or global entries), for a
// project that takes its drivers from other sources; Search then returns no
// drivers.
//
// WithBaseURL and WithRegistries take precedence over this option's
// registries — when set, project registries are ignored. Its signing key
// definitions still apply to the project's other sources (see
// Client.ProjectSigningPolicy), so an invalid definition is a NewClient
// error also then.
func WithProjectConfig(cfg *ProjectConfig) Option {
	var cp *ProjectConfig
	if cfg != nil {
		cp = &ProjectConfig{
			Registries:               slices.Clone(cfg.Registries),
			ExcludeBuiltinRegistries: cfg.ExcludeBuiltinRegistries,
			SigningKeys:              maps.Clone(cfg.SigningKeys),
			Path:                     cfg.Path,
		}
	}
	return func(c *clientConfig) {
		c.project = cp
	}
}
