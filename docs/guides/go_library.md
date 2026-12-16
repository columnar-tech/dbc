<!--
Copyright 2026 Columnar Technologies Inc.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
-->

# Go Library

The root Go package, `github.com/columnar-tech/dbc`, provides `dbc.NewClient`
for working with [driver registries](../concepts/driver_registry.md).
Without registry options, it uses the built-in public and private registries.
It does not discover or load global `config.toml` or project `dbc.toml` files
itself. Load those files explicitly when your application needs them.

## Loading registry configuration

Use `dbc.LoadGlobalConfig(configDir)` to read `config.toml` from a directory
your application supplies, then pass the result to `dbc.WithGlobalConfig`.
A missing global file returns `(nil, nil)`; other read errors, invalid TOML,
and malformed registry entries return errors.

Use `dbc.LoadProjectConfig(path)` to read only the `registries`,
`exclude_builtin_registries` and `signing_keys` settings from a project's
`dbc.toml`, without decoding its driver specifications. Pass the returned
`*dbc.ProjectConfig` to `dbc.WithProjectConfig`. A missing explicitly named
project file is an error, as are invalid TOML, malformed registry entries and
invalid signing key settings.

For example, an application that requires an explicitly named project file
can construct its client as follows:

```go
import "github.com/columnar-tech/dbc"

func newConfiguredClient(configDir, projectFile string) (*dbc.Client, error) {
    global, err := dbc.LoadGlobalConfig(configDir)
    if err != nil {
        return nil, err
    }
    project, err := dbc.LoadProjectConfig(projectFile)
    if err != nil {
        return nil, err
    }
    return dbc.NewClient(
        dbc.WithGlobalConfig(global),
        dbc.WithProjectConfig(project),
    )
}
```

When these configuration options apply, registries are merged in priority
order: project entries first, then global entries, then built-in defaults.
Duplicate registry URLs are removed, retaining the highest-priority entry.
`exclude_builtin_registries = true` omits the built-in defaults, not the global
or project entries. The built-in defaults are omitted when either the global
or the project setting is `true`, so a project cannot bring back built-in
registries that the global config excludes.

Both loaders validate registry URLs: each must be nonempty, have a host, and
use `http` or `https`. They also check the signing key settings of the file
(see [Signing keys](#signing-keys)). `dbc.NewClient` also validates entries
supplied directly through `dbc.WithGlobalConfig` and `dbc.WithProjectConfig`
when those options apply. If the merged list is empty, `Client.Search`
returns no drivers and no error.

## URL replacements

`dbc.WithURLReplacements([]dbc.URLReplacement{...})` sends requests for URLs
under a prefix to a mirror instead; see [Mirrors](../concepts/driver_registry.md#mirrors).
`dbc.WithGlobalConfig` applies the `network.url_replacements` rules of the
loaded `config.toml` the same way, and `dbc.LoadGlobalConfig` and `dbc.NewClient`
return an error for invalid rules. Replacements apply with `WithBaseURL` and
`WithRegistries` too. Requests that were replaced are anonymous, and a 401 or
403 from the mirror returns an error wrapping `dbc.ErrURLReplacementUnauthorized`
rather than `dbc.ErrUnauthorized`. The deprecated package-level functions use
`dbc.SetDefaultURLReplacements`.

## Explicit registry overrides

`dbc.WithRegistries([]dbc.Registry{...})` replaces the default and configured
registries regardless of option order. It preserves the supplied order and
duplicates. An explicit empty slice (or `nil`) configures zero registries.

```go
client, err := dbc.NewClient(dbc.WithRegistries([]dbc.Registry{}))
```

`dbc.WithBaseURL` is deprecated in v0.4.0. Use `WithRegistries` instead.
A nonempty base URL replaces the registry list with a single registry and
takes precedence over `WithRegistries` and configured registries. `NewClient`
requires an absolute HTTP or HTTPS URL with a host and returns an error for
invalid input. An empty base URL leaves the list unchanged.

`NewClient` does not validate URLs passed through `WithRegistries`. Supply
valid, non-nil `BaseURL` values.

With an explicit registry list or a nonempty base URL, `NewClient` skips
validation and merging of registry entries from the global and project
configuration. It still validates the `[signing_keys]` definitions passed
through `WithProjectConfig` and returns an error for an invalid definition.
`Client.ProjectSigningPolicy` makes these policies available to other project
sources. To avoid loading configuration files, skip the loader calls.

## Signing keys

Each `dbc.Registry` has a `Signing` policy. The zero value uses Columnar's
built-in key. Registries loaded from configuration files follow their
[`signing_key` setting](../concepts/driver_registry.md#signing-keys).
`Client.Registries` and `Client.ConfiguredRegistries` return registries with
their effective signing policies. To use a different key for an explicit
registry, set `Signing`:

```go
key, err := dbc.NewOpenPGPSigningKey(publicKeyBytes) // one public key, armored or binary
if err != nil {
    return err
}
client, err := dbc.NewClient(dbc.WithRegistries([]dbc.Registry{
    {BaseURL: acmeURL, Signing: dbc.SignWith(key)},
    {BaseURL: unsignedURL, Signing: dbc.Unsigned()},
}))
```

`dbc.ConfiguredSigningKeys(global, project)` lists the `[signing_keys]`
definitions of the loaded configuration files and the built-in keys, including
keys that no registry uses. `SigningPolicy.KeyName` returns the name of the
definition a policy uses, `columnar` for the zero value.

In WASM, set `signingKey` to `{"type":"openpgp","publicKey":"..."}` with an
ASCII-armored key, or to `false` for an unsigned registry. In Rust, use
`SigningKey::OpenPgp` or `SigningKey::Unsigned`.

In C, set `registry.<n>.openpgp_public_key` to the armored key or
`registry.<n>.unsigned` to the string `"true"`. Set at most one per registry.
In all three bindings, omit the signing option to use Columnar's key.

## Differences from language bindings

Filesystem-enabled bindings load the user's global configuration by default,
unlike the root Go client. In the Node binding, use `registryConfig: "none"`
to skip global configuration; an explicitly named `projectFile` is still
loaded. An explicit `registries` list skips both files and takes precedence
over `registryConfig`. Pass one entry to use a single registry or `[]` to
disable all registries. The bindings validate explicit registry URLs before
constructing the client. `registryConfig` and `projectFile` are binding settings.
