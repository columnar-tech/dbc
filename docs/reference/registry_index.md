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

# Registry Index Reference

A [driver registry](../concepts/driver_registry.md) publishes the drivers it serves in an `index.yaml` file at its URL. For example, dbc fetches `https://my-registry.example.com/index.yaml` for a registry configured with `url = "https://my-registry.example.com"`. This page describes that file for people who run their own registry.

## Example

```yaml
name: my-registry
drivers:
  - name: Example
    description: An ADBC driver for the Example database
    license: Apache-2.0
    path: example
    docs_url: https://docs.example.com/adbc
    pkginfo:
      - version: v1.1.0
        packages:
          - platform: linux_amd64
            url: example/1.1.0/example_linux_amd64-1.1.0.tar.gz
            hash: sha256:3320bb08fa1654bfbd41a8fde4043785e9859efda3fb0d7bd0469788984a7da2
          - platform: macos_arm64
            url: example/1.1.0/example_macos_arm64-1.1.0.tar.gz
      - version: v1.0.0
        yanked: true
        yank_reason: Fails to connect over TLS. Use v1.1.0 instead.
        packages:
          - platform: linux_amd64
            url: example/1.0.0/example_linux_amd64-1.0.0.tar.gz
          - platform: macos_arm64
            url: example/1.0.0/example_macos_arm64-1.0.0.tar.gz
  - name: Old Example
    description: The previous ADBC driver for the Example database
    license: Apache-2.0
    path: old-example
    deprecated: true
    deprecation_message: Use the example driver instead.
    pkginfo:
      - version: v0.9.0
        packages:
          - platform: linux_amd64
            url: old-example/0.9.0/old-example_linux_amd64-0.9.0.tar.gz
```

dbc ignores fields that it does not know, so a registry can add fields for its own tools, and older versions of dbc can read an index that uses fields added later. A value of the wrong type, such as a list for `version`, can make the whole index unreadable. [`deprecated`](#deprecated), [`deprecation_message`](#deprecation_message), [`yanked`](#yanked), [`yank_reason`](#yank_reason) and [`hash`](#hash) are exceptions, as described in their sections.

dbc does not warn about unrecognized values for `deprecated` or `yanked`, or about misspelled field names such as `yankd`. Before publishing an index, check that field names are spelled correctly and that every `deprecated` and `yanked` value is an unquoted YAML `true` or `false`. You can run these checks in CI.

## Top level

### `name`

Optional. A name for the registry, shown as its `[name]` tag in `dbc search` output. A `name` in the registry's [configuration](../concepts/driver_registry.md#configuring-registries) takes precedence.

### `drivers`

The list of [driver entries](#driver-entries) the registry serves.

## Driver entries

Each entry describes one driver. List each `path` only once in an index. dbc does not merge entries that repeat a path, and each version uses the fields of the entry that lists it.

### `path`

Required. The driver's name in dbc, for example in `dbc install example`. Entries with the same `path` in different registries are the same driver to dbc, which chooses between them as described in [Priority and conflicts](../concepts/driver_registry.md#priority-and-conflicts).

### `name`, `description` and `license`

The driver's title, a one-line description and its license, shown by `dbc search` and `dbc info`.

### `urls`

Reserved. dbc reads this field but does not use it.

### `docs_url`

Optional. The URL of the driver's documentation, opened by `dbc docs`.

### `deprecated`

{{ since_version('v0.4.0') }}

Optional. `true` marks the driver as deprecated in this registry. dbc recognizes only the booleans of the YAML 1.2 core schema: `true`, `True` and `TRUE`, or `false`, `False` and `FALSE`. Any other value is read as `false`, like an omitted one, and the rest of the index stays readable. This includes a quoted string such as `"true"`, a word such as `yes` or `on`, and a number such as `1`.

Deprecation is a notice for users, for example that a driver was renamed or will no longer be published. It does not change which registry or version dbc chooses, and it applies only to this registry's entry. The same `path` in another registry is not deprecated by it.

When `dbc install`, `dbc add`, `dbc upgrade`, `dbc lock`, `dbc sync` or `dbc info` chooses a driver from a deprecated entry, it prints a warning with the message and goes on. `dbc search` marks the entry. With `--json`, the warning is also in the driver's `notices`, where `registry_message` holds the registry's message on its own. A lock entry that is used as it is does not produce the warning, because dbc does not check the index for it. Versions of dbc before v0.4.0 ignore the flag.

The Go API exposes this flag on `Driver.Deprecated`.

### `deprecation_message`

{{ since_version('v0.4.0') }}

Optional. A plain-text message for users of a deprecated driver, such as the driver to use instead. It has no effect unless `deprecated` is `true`, so removing it does not end a deprecation. A number or a boolean is read as written. A list or a mapping is ignored.

### `pkginfo`

The driver's [versions](#versions).

## Versions

### `version`

Required. The [SemVer](https://semver.org) version, with or without a leading `v`. List each version only once per driver. dbc reports an error when it has to choose between records of the same version, such as `v1.0.0` and `1.0.0`, or of versions that differ only in build metadata.

### `packages`

The [platform packages](#platform-packages) of this version, one for each platform.

### `yanked`

{{ since_version('v0.4.0') }}

Optional. Set `yanked` to `true` to discourage new installations of a broken release. The flag applies to every platform package for this version in this registry. dbc reads it like [`deprecated`](#deprecated): only `true`, `True` and `TRUE` mark the version as yanked. Any other value, such as the quoted string `"true"`, is read as `false`, like an omitted one, so dbc can still select the version for an unpinned install. The rest of the index stays readable.

A yank applies only to this registry's record. The same version of the same `path` in another registry has its own status.

dbc skips a yanked version when it chooses a version, for example for `dbc install foo` or `dbc install 'foo>=1.0'`, and takes the newest version that is not yanked instead. A request that names the complete version, such as `dbc install foo=1.1.0` or `version = '=1.1.0'` in `dbc.toml`, can still select it, with a warning that includes `yank_reason`. When every matching version is yanked, dbc reports that instead of installing one. Versions of dbc before v0.4.0 ignore it.

A lock file keeps a yanked version. `dbc sync` installs a package that `dbc.lock` records for the platform without checking the index, so it does not notice a yank made since. When `dbc lock` or `dbc sync` adds a missing platform to an entry, it keeps the version and warns if it is yanked. `dbc lock --upgrade` resolves the driver again and skips the yanked version, unless the driver list names the complete version, such as `version = '=1.1.0'`. `dbc upgrade` never moves to an older version, but warns when the installed version is yanked in the registry it was installed from.

To keep a version from being installed at all, even by an exact request or a lock file, remove it from the index and stop serving its archives instead of yanking it. Lock files that record the version then fail to install it.

The Go API exposes this flag on `VersionInfo.Yanked` and `PkgInfo.Yanked`.

### `yank_reason`

{{ since_version('v0.4.0') }}

Optional. A plain-text reason for users, such as the version to use instead. It has no effect unless `yanked` is `true`. A number or a boolean is read as written. A list or a mapping is ignored.

## Platform packages

### `platform`

Required. The platform the package is built for, such as `linux_amd64` or `macos_arm64`. See [Supported Platforms](./supported_platforms.md).

### `url`

Optional. Where to download the package archive. It is either relative to the registry URL or an absolute `http` or `https` URL. If it is omitted, dbc uses `<path>/<version>/<path>_<platform>-<version>.tar.gz` relative to the registry URL, with the version written without a leading `v`.

### `hash`

Optional. `sha256:` followed by the 64 lowercase hexadecimal digits of the archive's SHA-256 hash. dbc checks the downloaded archive against it. A malformed hash makes only that package unusable, not the whole index.
