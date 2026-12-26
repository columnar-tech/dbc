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

<!--

Notes on how this document is structured:

- mkdocs doesn't let you omit some headers from the ToC so we use inline HTML
  instead
- mkdocs supports definition lists but not with links

-->

# CLI Reference

## dbc

<h3>Usage</h3>

```console
$ dbc [OPTIONS] <COMMAND>
```

<h2>Commands</h2>

<dl class="cli-overview">
<dt><a href="#search">dbc search</a></dt><dd><p>Search for a driver to install</p></dd>
<dt><a href="#install">dbc install</a></dt><dd><p>Install a driver</p></dd>
<dt><a href="#upgrade">dbc upgrade</a></dt><dd><p>Upgrade installed drivers</p></dd>
<dt><a href="#uninstall">dbc uninstall</a></dt><dd><p>Uninstall a driver</p></dd>
<dt><a href="#list">dbc list</a></dt><dd><p>List installed drivers</p></dd>
<dt><a href="#info">dbc info</a></dt><dd><p>Get information about a driver</p></dd>
<dt><a href="#docs">dbc docs</a></dt><dd><p>Open driver documentation in a web browser</p></dd>
<dt><a href="#init">dbc init</a></dt><dd><p>Create a <a href="../../concepts/driver_list/">driver list</a> file</p></dd>
<dt><a href="#add">dbc add</a></dt><dd><p>Add a driver to the <a href="../../concepts/driver_list/">driver list</a></p></dd>
<dt><a href="#remove">dbc remove</a></dt><dd><p>Remove a driver from the <a href="../../concepts/driver_list/">driver list</a></p></dd>
<dt><a href="#sync">dbc sync</a></dt><dd><p>Install the drivers from the <a href="../../concepts/driver_list/">driver list</a></p></dd>
<dt><a href="#lock">dbc lock</a></dt><dd><p>Create or update the lock file from the <a href="../../concepts/driver_list/">driver list</a> without installing drivers</p></dd>
<dt><a href="#package">dbc package</a></dt><dd><p>Build driver packages</p></dd>
<dt><a href="#registry">dbc registry</a></dt><dd><p>Show the configured driver registries</p></dd>
<dt><a href="#signing-key">dbc signing-key</a></dt><dd><p>Show the configured signing keys</p></dd>
<dt><a href="#auth">dbc auth</a></dt><dd><p>Manage driver registry credentials</p></dd>
</dl>

## search

Search for a driver to install.

<h3>Usage</h3>

```console
$ dbc search [PATTERN]
```

<h3>Arguments</h3>

`PATTERN`

:   Optional. A pattern to restrict the list of drivers returned by. Driver names are matched by wildcard so substrings may be used.

dbc lists each registry's entry for a driver separately. Text, `--json` and `--json --verbose` list the same drivers. A [deprecated](registry_index.md#deprecated) driver is marked, and `--verbose` marks [yanked](registry_index.md#yanked) versions; neither hides a driver.

<h3>Options</h3>

`--json` {{ since_version('v0.2.0') }}

:   Print output as JSON instead of plaintext

`--pre` {{ since_version('v0.2.0') }}

:   Include pre-release drivers and versions (hidden by default unless already installed)

`--verbose`, `-v`

:   Enable verbose output

`--quiet`, `-q` {{ since_version('v0.2.0') }}

:   Suppress all output

## install

Install a driver.

To install multiple versions of the same driver on the same system, it's recommend to use `ADBC_DRIVER_PATH`. See [Config Level](config_level.md).

<h3>Usage</h3>

```console
$ dbc install [OPTIONS] <DRIVER>
```

<h3>Arguments</h3>

`DRIVER`

:   Name of the driver to install. This can be a plain driver name like `bigquery`, a driver name with a version constraint like `bigquery=1.0.0` or `bigquery>=1,<2`, or a path to a local driver archive. Starting in v0.4.0, it can also be an HTTP(S) URL to a driver archive.

    For the full version-constraint syntax and more examples, see [Installing Drivers: Version Constraints](../guides/installing.md#version-constraints). For local archives, see [Installing Drivers: From Local Archive](../guides/installing.md#from-local-archive), and for URLs, [Installing Drivers: From URL](../guides/installing.md#from-url).

<h3>Options</h3>

`--json` {{ since_version('v0.2.0') }}

:   Print output as JSON instead of plaintext

`--level LEVEL`, `-l LEVEL`

:   The configuration level to install the driver to (`user`, or `system`). See [Config Level](config_level.md).

`--skip-package-signature-check` {{ since_version('v0.4.0') }}

:   Skip package signature verification for this run. dbc still checks the archive against any hash published by the registry. The deprecated alias `--no-verify` still works.

`--signing-key NAME` {{ since_version('v0.4.0') }}

:   Verify a local or URL archive with `NAME` from the user config's `[signing_keys]` or use `columnar` for the built-in key. Run [`dbc signing-key list --no-project`](#signing-key) to see these keys.

`--no-signing-key` {{ since_version('v0.4.0') }}

:   Treat a local or URL archive as unsigned. Only one of `--signing-key`, `--no-signing-key`, and `--skip-package-signature-check` can be active.

`--pre` {{ since_version('v0.2.0') }}

:   Allow implicit installation of pre-release versions

`--registry NAME|URL` {{ since_version('v0.4.0') }}

:   Install the driver only from this registry: the `name` of a `[[registries]]` entry in the user `config.toml`, or the URL of a configured registry. dbc does not fall back to another registry, and installs the package again even when the same version is already installed. Run [`dbc registry list --no-project`](#registry) to see these registries. See [Configuring registries](../concepts/driver_registry.md#configuring-registries).

`--quiet`, `-q` {{ since_version('v0.2.0') }}

:   Suppress all output

## upgrade

{{ since_version('v0.4.0') }}

Upgrade drivers installed by `dbc install`, within the version constraint and `--pre` setting they were installed with. Signed drivers can be upgraded from any configured registry with the same signer, unsigned drivers only from their original registry. Drivers installed from an archive are skipped, and so are drivers managed by `dbc sync` (run [`dbc sync --upgrade`](#sync) in the project for those). For drivers installed by dbc v0.3.1 and earlier, see [Updating a Driver](../guides/installing.md#updating-a-driver).

The exit status is 1 if a driver cannot be checked or fails to upgrade, if the plan is declined, or if a driver named on the command line is skipped for a reason other than being up to date. With `--all`, skipped drivers do not change the exit status. Planned upgrades are applied even if other drivers could not be checked or upgraded.

<h3>Usage</h3>

```console
$ dbc upgrade [OPTIONS] <DRIVER>...
$ dbc upgrade [OPTIONS] --all
```

<h3>Arguments</h3>

`DRIVER`

:   Name of an installed driver to upgrade. Give one or more names, or use `--all`.

<h3>Options</h3>

`--all`

:   Consider every driver at the configuration level.

`--level LEVEL`, `-l LEVEL`

:   The configuration level of the drivers to upgrade (`user`, or `system`). See [Config Level](config_level.md).

`--yes`, `-y`

:   Apply the plan without asking for confirmation. If stdin or stderr is not a terminal, this is required unless `--dry-run` is given.

`--dry-run`

:   Show the plan without downloading or installing driver packages.

`--json`

:   Print the plan and results as JSON to stdout. When confirmation is needed, the plan and prompt are printed to stderr. If you decline, the JSON output includes `"cancelled": true`.

`--quiet`, `-q`

:   Suppress the plan and results. Warnings, errors and `--json` output are still printed, and so are the plan and prompt when confirmation is needed.

## uninstall

Uninstall a driver.

<h3>Usage</h3>

```console
$ dbc uninstall [OPTIONS] <DRIVER>
```

<h3>Arguments</h3>

`DRIVER`

:   Name of the driver to uninstall.

<h3>Options</h3>

`--json` {{ since_version('v0.2.0') }}

:   Print output as JSON instead of plaintext

`--level LEVEL`, `-l LEVEL`

:   The configuration level to uninstall the driver from (`user`, or `system`). See [Config Level](config_level.md).

`--quiet`, `-q` {{ since_version('v0.2.0') }}

:   Suppress all output

## list

{{ since_version('v0.3.0') }}

List installed drivers across every [configuration level](config_level.md) (system, user, and from environment variables). Use `--level` to restrict the output to drivers installed at a single level.

<h3>Usage</h3>

```console
$ dbc list [OPTIONS]
```

<h3>Options</h3>

`--json`

:   Print output as JSON instead of plaintext

`--level LEVEL`, `-l LEVEL`

:   Only list drivers installed at the given configuration level (`user`, or `system`). See [Config Level](config_level.md).

`--quiet`, `-q`

:   Suppress all output

## init

Create a [driver list](../concepts/driver_list.md) file.

<h3>Usage</h3>

```console
$ dbc init [PATH]
```

<h3>Arguments</h3>

`PATH`

:   Optional. A path to create a [driver list](../concepts/driver_list.md) under. Defaults to the current working directory.

<h3>Options</h3>

`--quiet`, `-q` {{ since_version('v0.2.0') }}

:   Suppress all output

## add

Add one or more drivers to the current [driver list](../concepts/driver_list.md).

<h3>Usage</h3>

```console
$ dbc add <DRIVER>
```

<h3>Arguments</h3>

`DRIVER`

:   Name of one or more drivers to add. Can be a short driver name or a driver name with version requirement. Examples: `bigquery`, `bigquery=1.0.0`, `bigquery>1`.

<h3>Options</h3>

`--path FILE`, `-p FILE`

:   Driver list to add to [default: ./dbc.toml]

`--pre` {{ since_version('v0.2.0') }}

:   Allow pre-release versions implicitly

`--registry NAME|URL` {{ since_version('v0.4.0') }}

:   Take the drivers only from this registry and record it as their [`source`](driver_list.md#source): the `name` of a `[[registries]]` entry in the driver list, or the URL of a configured registry. Run [`dbc registry list`](#registry) in the project's directory to see them. Without it, a driver that is already in the list keeps its source.

`--quiet`, `-q` {{ since_version('v0.2.0') }}

:   Suppress all output

## remove

Remove a driver from the current [driver list](../concepts/driver_list.md).

<h3>Usage</h3>

```console
$ dbc remove <DRIVER>
```

<h3>Arguments</h3>

`DRIVER`

:   Name of the driver to remove.

<h3>Options</h3>

`--path FILE`, `-p FILE`

:   Driver list to remove from [default: ./dbc.toml]

`--quiet`, `-q` {{ since_version('v0.2.0') }}

:   Suppress all output

## sync

Install drivers from a [driver list](../concepts/driver_list.md).
Also creates a `dbc.lock` file next to the [driver list](../concepts/driver_list.md).
By default, if `dbc.lock` exists, the versions, sources and archive hashes recorded in it are used as long as they still satisfy the driver list. See [Lockfile](../guides/driver_list.md#lockfile).
Drivers are installed to the same location as [install](#install), replacing any other installed version of the same driver. See [Lockfile](../guides/driver_list.md#lockfile) for how to isolate drivers per project.

<h3>Usage</h3>

```console
$ dbc sync
dbc sync --file dbc.toml
```

<h3>Options</h3>

`--path FILE`, `-p FILE`

:   Path to a [driver list](../concepts/driver_list.md) file to sync. Defaults to `dbc.toml` in the current working directory.

`--level LEVEL`, `-l LEVEL`

:   The configuration level to install drivers to (`user`, or `system`). See [Config Level](config_level.md).

`--skip-package-signature-check` {{ since_version('v0.4.0') }}

:   Skip package signature verification for this run. Archive hash and locked signer checks still apply. The deprecated alias `--no-verify` still works.

`--locked` {{ since_version('v0.4.0') }}

:   Install from the lockfile without updating it or fetching a registry index or checksum file. Fails before downloading any driver if the lockfile is missing or version 1, the current platform is excluded by the driver list, or a driver has no recorded artifact for the current platform. The lockfile must match the driver list's drivers and platforms, and each locked entry must satisfy the list's version constraint, pre-release setting, and any explicit source. A driver with an HTTP source must keep the same URL template and exact version, including build metadata. Run [`dbc lock`](#lock) to create or update the lockfile.

    With `--json`, a failed lockfile check has one of these error codes:

    - `lock_validation_failed`: the lockfile does not match the driver list, or the configuration does not accept it. The error lists these problems in `mismatches` and `trust`. Both lists are always present, and their entries are display text.
    - `sync_failed`: the lockfile is missing, malformed, or not version 2.

    Other failures keep their usual codes.

`--upgrade` {{ since_version('v0.4.0') }}

:   Resolve every driver again within the driver list's version constraints, prerelease policy, platforms, and sources, and the signers recorded in the lock file. Save the lockfile before installing the drivers. Cannot be combined with `--locked` or `--upgrade-driver`.

`--upgrade-driver NAME` {{ since_version('v0.4.0') }}

:   Resolve the named driver again without preferring its locked version. Repeat for multiple drivers. The other drivers follow the usual sync rules. Cannot be combined with `--locked` or `--upgrade`. To approve a signer change, follow the [`dbc lock`](#lock) command shown in the error.

`--quiet`, `-q` {{ since_version('v0.2.0') }}

:   Suppress all output

## lock

{{ since_version('v0.4.0') }}

Create or update `dbc.lock` next to the [driver list](../concepts/driver_list.md) without installing drivers or changing their configuration.

- **Without `platforms`**, version selection ignores the current platform. If the selected version has a build for the current platform, its artifact is required. Otherwise, `dbc lock` can create an entry using published hashes or reusable pins for other platforms and fails if none can be recorded. [`dbc sync`](#sync) fails on a platform without a build for the selected version and keeps the selected version and registry.
- **With [`platforms`](driver_list.md#platforms)**, version selection requires a build for every listed platform, regardless of the current platform. Every listed artifact is required, and all of them come from the same source and version.

For a new required artifact, `dbc lock` records the published hash when available. Otherwise, it computes the hash from the downloaded archive, without extracting it, and removes the download. This pins the archive's bytes: [`dbc sync`](#sync) checks the archive during extraction and verifies the driver library's signature with the pinned key when signature verification is enabled. A malformed archive or one with an invalid signature can therefore be locked and fail to install. `dbc lock` never verifies signatures. A change to the pinned signer requires approval before any archives are downloaded.

Existing entries are reused where they still satisfy the driver list. When the [platform list](driver_list.md#platforms) changes, dbc keeps existing archives when it can complete the entry from the locked version and registry. When upgrading a v1 lockfile, `dbc lock` downloads the current platform's archive to check any library checksum that still applies, even if an archive hash is published. It extracts that archive with the same safety checks as installation. The upgrade fails if that checksum cannot be checked.

`dbc lock` writes the lockfile only after all drivers succeed. See [Lockfile](../guides/driver_list.md#lockfile).

<h3>Usage</h3>

```console
$ dbc lock [OPTIONS]
```

<h3>Options</h3>

`--path FILE`, `-p FILE`

:   Path to a [driver list](../concepts/driver_list.md) file to lock. Defaults to `dbc.toml` in the current working directory.

`--upgrade` {{ since_version('v0.4.0') }}

:   Resolve every driver again within the driver list's version constraints, prerelease policy, platforms, and sources, and the signers recorded in the lock file. Cannot be combined with `--upgrade-driver`.

`--upgrade-driver NAME` {{ since_version('v0.4.0') }}

:   Resolve the named driver again without preferring its locked version. Repeat for multiple drivers. Other entries follow the usual lock rules. Both upgrade options reuse the recorded hash and size for the same version, source, target, and archive location. A conflicting published hash stops the update.

`--allow-signer-change NAME` {{ since_version('v0.4.0') }}

:   Accept a new signer for the named driver during this lock update. Without a declared source, every registry is searched for it rather than only those with its locked signer. Repeat for multiple drivers. If the driver would normally reuse its lock entry, also pass `--upgrade-driver NAME`. The command fails if any approval is unused. Moving between unsigned sources requires an explicit destination source. Accepting a change to an unsigned source disables library signature verification for that driver.

`--json`

:   Print output as JSON instead of plaintext. On success, a single `lock.status` object lists the path of the lock file and the name and version of each locked driver.

`--quiet`, `-q`

:   Suppress all output

## info

Get information about a driver. Shows the version that [`dbc install`](#install) with the same arguments would install on this platform, the registry it comes from and the platforms that version is published for. When `dbc install` could not choose a version, for example because the newest version is ambiguous or a registry's index is missing, `dbc info` reports the same error. When the versions that match have no build for this platform, the error lists the platforms they are published for.

<h3>Usage</h3>

```console
$ dbc info <DRIVER>
```

<h3>Arguments</h3>

`DRIVER`

:   Name of the driver to get information for. Like for [`dbc install`](#install), it can include a version constraint, for example `dbc info "mysql=0.1.0"`. A constraint that names the complete version shows that version even when it is yanked, with a warning.

<h3>Options</h3>

`--json` {{ since_version('v0.2.0') }}

:   Print output as JSON instead of plaintext. Since v0.4.0, its `version` is the version described above, not the newest one, and `packages` is an empty list rather than `null` when there are none.

`--pre` {{ since_version('v0.4.0') }}

:   Allow pre-release versions, as `dbc install --pre` does

`--registry NAME|URL` {{ since_version('v0.4.0') }}

:   Take the driver only from this registry, as `dbc install --registry` does: the `name` of a `[[registries]]` entry in the user `config.toml`, or the URL of a configured registry.

`--quiet`, `-q` {{ since_version('v0.2.0') }}

:   Suppress all output

## docs

{{ since_version('v0.2.0') }}

Open driver documentation in a web browser. If no driver is specified, opens the general dbc documentation. If a driver name is provided, opens the documentation for that specific driver.

<h3>Usage</h3>

```console
$ dbc docs
$ dbc docs <DRIVER>
```

<h3>Arguments</h3>

`DRIVER`

:   Optional. Name of the driver to open documentation for. If omitted, opens the general dbc documentation page.

<h3>Options</h3>

`--no-open`

:   Print the documentation URL instead of opening it in a browser

`--quiet`, `-q` {{ since_version('v0.2.0') }}

:   Suppress all output

## package

{{ since_version('v0.4.0') }}

<h3>Usage</h3>

```console
$ dbc package build [OPTIONS] --id <ID> --driver-version <VERSION> <LIBRARY>
```

<h3>Subcommands</h3>

### build

Build a driver package from a compiled shared library. Install it with `dbc install` from a file or URL, or use it with an [HTTP source](driver_list.md#http-source). See [Distributing Drivers](../guides/distributing_drivers.md) for a complete example.

```console
$ dbc package build --id example --driver-version 1.2.0 --platform linux_amd64 ./libadbc_driver_example.so
Built example_linux_amd64_v1.2.0.tar.gz
```

dbc overwrites an existing package of the same name. With the same inputs and options, the same dbc binary produces a byte-for-byte identical package.

dbc does not load the library or check that it matches the platform or exports the entrypoint.

<h3>Arguments</h3>

`LIBRARY`

:   Path to the shared library. The package keeps its file name.

<h3>Options</h3>

`--id ID`

:   Required. The driver ID to use at installation. Start with an ASCII letter or digit. The rest can also include `.`, `_` and `-`. The ID cannot end in a dot or use a reserved Windows device name.

`--driver-version VERSION`

:   Required. A full semantic version, such as `1.2.0` or `v1.2.0`.

`--platform PLATFORM`

:   The library's target platform. Defaults to the platform running dbc. You can build for any of `linux_amd64`, `linux_arm64`, `macos_amd64`, `macos_arm64`, `windows_amd64` and `windows_arm64`.

`--manifest-template FILE`

:   A TOML template for the package's `MANIFEST`.

    ```toml
    name = "ADBC Driver for Example"
    description = "An ADBC driver for Example"
    publisher = "Example Project"
    license = "Apache-2.0"

    [ADBC]
    version = "1.1.0"

    [Driver]
    entrypoint = "AdbcDriverExampleInit"
    ```

    All keys are optional. `name` defaults to the driver ID. dbc replaces the top-level `version` with `--driver-version` without the leading `v`. It leaves `ADBC.version` unchanged.

    Omit `[Files]` and `Driver.shared`. dbc sets them at build time and install time, respectively. If present, `manifest_version` must be `1`. Use the exact spelling and case of known keys. dbc keeps extra fields but drops comments.

`--entrypoint SYMBOL`

:   The driver's init function. Overrides `Driver.entrypoint` in the template. If neither is set, dbc omits the entrypoint.

`--license-file FILE`, `--notice-file FILE`

:   Include these files as `LICENSE` and `NOTICE`.

`--signature-file FILE`

:   Include a detached OpenPGP signature of the library as `<library>.sig`. dbc does not verify it during the build. For unsigned packages, use `dbc install --no-signing-key` or set `signing_key = false` in the HTTP source.

`--output-dir DIR`, `-o DIR`

:   Write the package to this directory. dbc creates it if needed. Defaults to the current directory.

`--checksum`

:   Write the package's SHA-256 hash to `<package>.sha256` in GNU `sha256sum` format. An HTTP source can use this file as its `checksum_url`.

    If the file already exists, the build fails without `--checksum` because the old hash may be stale. Use `--checksum` to replace it or remove the file before building.

`--json`

:   Print the result as JSON.

`--quiet`, `-q`

:   Suppress normal output. Errors and JSON output are still printed.

## registry

{{ since_version('v0.4.0') }}

<h3>Usage</h3>

```console
$ dbc registry list
```

<h3>Subcommands</h3>

### list

List the driver registries that `dbc search`, `dbc info` and `dbc docs` resolve drivers from, in the order they are resolved. By default, dbc reads `dbc.toml` in the current directory. When `DBC_BASE_URL` is set, `dbc.toml` is skipped and only the registry that `DBC_BASE_URL` names is listed. No registry is contacted. See [Configuring registries](../concepts/driver_registry.md#configuring-registries).

Each registry shows its `name` if the configuration gives one, its URL without user information, query or fragment, where it is configured (`project`, `user`, `built-in`, or `environment` for `DBC_BASE_URL`), and its signing key with the fingerprint of the key's primary key. Registries that differ only in user information or query parameters appear with the same URL. If both are in use, `--registry` cannot select either one, even by name. Keep only one configured.

`STATUS` is `ok` when the key was loaded and `-` for an unsigned registry. If a key cannot be loaded, the row shows `unavailable` and a brief reason, such as `key file not found`. With `--json`, the reason appears in `error.message`. The command still succeeds. Invalid configuration fails the command.

<h3>Options</h3>

`--json`

:   Print output as JSON instead of plaintext

`--no-project`

:   Skip `dbc.toml` and list the registries used by `dbc install`. This works even if `dbc.toml` is invalid.

`--quiet`, `-q`

:   Suppress the table. Warnings, errors and `--json` output are still printed.

## signing-key

{{ since_version('v0.4.0') }}

<h3>Usage</h3>

```console
$ dbc signing-key list
```

<h3>Subcommands</h3>

### list

List the signing keys defined in the `dbc.toml` of the current directory, then those of the user config, then dbc's built-in keys, by name within each, including keys that no registry uses. The same name in the project and the user config is listed once for each. A registry or source can name a key of its own file or a built-in key, and `dbc install --signing-key` accepts the user config's keys and the built-in keys. See [Signing keys](../concepts/driver_registry.md#signing-keys).

`DBC_BASE_URL` and `exclude_builtin_registries` replace or remove registries, not keys, so they don't change the list.

Each key shows its type, where it is defined (`project`, `user` or `built-in`), and the fingerprint of its primary key. `STATUS` is `ok` when the key was loaded. If a key cannot be loaded, the row shows `unavailable` and a brief reason, such as `key file not found`. With `--json`, the reason appears in `error.message`. The command still succeeds. Invalid configuration fails the command.

<h3>Options</h3>

`--json`

:   Print output as JSON instead of plaintext

`--no-project`

:   Skip `dbc.toml` and list the keys accepted by `dbc install --signing-key`. This works even if `dbc.toml` is invalid.

`--quiet`, `-q`

:   Suppress the table. Warnings, errors and `--json` output are still printed.

## auth

{{ since_version('v0.2.0') }}

<h3>Usage</h3>

```console
$ dbc auth login
$ dbc auth logout
$ dbc auth license install # New in v0.3.0
```

<h3>Subcommands</h3>

### login

<h3>Arguments</h3>

`REGISTRYURL`

:   Optional. URL of the driver registry to authenticate with. Defaults to [https://dbc-cdn-private.columnar.tech/](https://dbc-cdn-private.columnar.tech/).

<h3>Options</h3>

`--clientid CLIENTID`

:   OAuth Client ID (can also be set via `DBC_OAUTH_CLIENT_ID`)

`--api-key API-KEY`

:   Authenticate using an API key instead of OAuth (use '-' to read from stdin)

### logout

<h3>Arguments</h3>

`REGISTRYURL`

:   Optional. URL of the driver registry to log out from. Defaults to [https://dbc-cdn-private.columnar.tech/](https://dbc-cdn-private.columnar.tech/).

<h3>Options</h3>

`--purge`

:   Remove all local auth credentials for dbc

    !!! warning

        ADBC drivers that require a license (i.e., private drivers) will stop working after you run this command. You can re-download your license with `dbc auth login`. See [Downloading Your License](../guides/private_drivers.md#downloading-your-license).

### license

<h3>Subcommands</h3>

#### install

{{ since_version('v0.3.0') }}

Install a license file to the dbc credentials directory.

<h3>Arguments</h3>

`LICENSEPATH`

:   Path to the license file to install.

<h3>Options</h3>

`--force`

:   Overwrite an existing license and skip the filename check.
