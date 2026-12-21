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

# Installing Drivers

Once you've [installed dbc](../getting_started/installation.md), the first thing you'll probably want to do is install a [driver](../concepts/driver.md).
But before you can install a driver, you need to know what drivers are available and how to refer to them.

## Finding a Driver

To find out what [drivers](../concepts/driver.md) are available, use [`dbc search`](../reference/cli.md#search). For more details, see the [Finding Drivers](./finding_drivers.md) guide:

<!-- dbc-output: search -->
```console
$ dbc search
athena               An ADBC driver for Amazon Athena
bigquery             An ADBC driver for Google BigQuery developed by the ADBC Driver Foundry
chdb                 An embedded ADBC driver powered by ClickHouse
clickhouse           An ADBC driver for ClickHouse developed by ClickHouse, Inc.
databricks           An ADBC Driver for Databricks developed by the ADBC Driver Foundry
datafusion           An ADBC driver for Apache DataFusion developed by the ADBC Driver Foundry
duckdb               An ADBC driver for DuckDB developed by the DuckDB Foundation
exasol               An ADBC driver for Exasol developed by Exasol Labs
firebolt             An ADBC driver for Firebolt
flightsql            An ADBC driver for Apache Arrow Flight SQL developed under the Apache Software Foundation
kinetica             An ADBC driver for Kinetica developed by Kinetica DB, Inc.
mariadb              An ADBC Driver for MariaDB developed by the ADBC Driver Foundry
mssql                An ADBC driver for Microsoft SQL Server developed by Columnar
mysql                An ADBC Driver for MySQL developed by the ADBC Driver Foundry
oracle               An ADBC driver for Oracle Database developed by the ADBC Driver Foundry
postgresql           An ADBC driver for PostgreSQL developed under the Apache Software Foundation
quack                An ADBC driver for remote DuckDB via Quack
quixote              An ADBC driver for Quixote developed by Kenn Software, Inc.
redshift             An ADBC driver for Amazon Redshift developed by Columnar
snowflake            An ADBC driver for Snowflake developed under the Apache Software Foundation
spark                An ADBC driver for Apache Spark developed by the ADBC Driver Foundry
sqlite               An ADBC driver for SQLite developed under the Apache Software Foundation
trino                An ADBC Driver for Trino developed by the ADBC Driver Foundry
oracle     [private] An ADBC driver for Oracle Database developed by Columnar
teradata   [private] An ADBC driver for Teradata developed by Columnar
```
<!-- /dbc-output -->

The short names in lowercase on the left of the output are the names you need to pass to [`dbc install`](../reference/cli.md#install). These drivers are available from the public ADBC [driver registry](../concepts/driver_registry.md).

!!! note

    The drivers listed above with the `[private]` label require a license to use. See [Private Drivers](./private_drivers.md) to learn how to use these drivers.

## Installing a Driver

To install a specific driver, such as `mysql`, run:

```console
$ dbc install mysql
[✓] searching
[✓] downloading
[✓] installing
[✓] verifying signature

Installed mysql 0.1.0 to /Users/user/Library/Application Support/ADBC/Drivers
```

Local package archives must include a driver payload named by `Files.driver`.

To confirm the driver is installed, run [`dbc list`](../reference/cli.md#list):

```console
$ dbc list
DRIVER  VERSION  LEVEL  LOCATION

mysql   0.1.0    user   /Users/user/Library/Application Support/ADBC/Drivers
```

## Version Constraints

By default, dbc installs the latest version of the package you specify.
To install a specific version, you can pass a version constraint with the name:

```console
$ dbc install "mysql=0.1.0"
```

The syntax for specifying a version may be familiar to you if you've used other package managers.

If the registry has [yanked](../reference/registry_index.md#yanked) a version, for example because it is broken, dbc skips it unless you name the complete version, as in `mysql=0.1.0`, and warns when it installs it.

!!! note
    dbc uses the [github.com/Masterminds/semver/v3](https://pkg.go.dev/github.com/Masterminds/semver/v3#section-readme) package whose README has a good overview of the syntax it allows. In short, you can use `=`, `!=`, `>`, `<`, `>=`, `<=`, `~`, `^`, ranges like `1.2 - 1.4.5`, and wildcards (`x`, `X`, or `*`).

## Pre-release Versions

{{ since_version('v0.2.0') }}

### Allowing Pre-release Versions

By default, dbc acts as if pre-release versions don't exist when searching for and installing drivers. Pre-release versions follow semantic versioning conventions and include version identifiers like `1.0.0-alpha.1`, `2.0.0-beta.3`, or `1.5.0-rc.1`.

To allow dbc to install a pre-release version when it's the newest version available, use the `--pre` flag:

```console
$ dbc install --pre mysql
```

This will allow dbc to consider pre-release versions when selecting the latest version to install.

!!! note
    The `--pre` flag allows dbc to install a pre-release version when you didn't ask for it explicitly. Without `--pre`, your version constraint must contain a pre-release suffix (like `-beta.1`) for dbc to consider pre-release versions.

### Installing Specific Pre-release Versions

You can install a specific pre-release version without using the `--pre` flag if your version constraint unambiguously references a pre-release by including a pre-release suffix:

```console
$ dbc install "mysql=1.0.0-beta.1"
$ dbc install "mysql>=1.0.0-beta.1"
```

However, if your version constraint is ambiguous and only a pre-release version satisfies it, dbc will fail rather than install the pre-release. For example, if a driver has versions `0.1.0` and `0.1.1-beta.1`:

```console
$ dbc install "mysql>0.1.0"
# This will FAIL, not install 0.1.1-beta.1
```

To install `0.1.1-beta.1` in this case, you must either:

- Use `--pre`: `dbc install --pre "mysql>0.1.0"`
- Reference the pre-release explicitly: `dbc install "mysql>=0.1.1-beta.1"`

## Updating a Driver

{{ since_version('v0.4.0') }}

Use [`dbc upgrade`](../reference/cli.md#upgrade) to update a driver within the version constraint it was installed with, or `dbc upgrade --all` to check every driver at the configuration level. Add `--dry-run` to preview the plan.

For example, if `dbc install "mysql<1"` installed 0.1.0, `dbc upgrade mysql` selects 0.2.0 but not 1.0.0.

Drivers installed by dbc v0.3.1 and earlier, including those installed by `dbc sync`, have no recorded version constraint or source. `dbc upgrade` warns about this and upgrades them from the enabled built-in registries, verified with the Columnar signing key. Without a version constraint, the first `dbc upgrade --all` can move these drivers to a new major version, so run `dbc upgrade --all --dry-run` first to review the plan. This does not change project lock files. From then on, they are upgraded like drivers installed by `dbc install`, with no version constraint and stable releases only. If the selected version is already installed, run the `dbc install` command that `dbc upgrade` suggests. It records an installation request for the driver, so `dbc upgrade` no longer warns about it. To use another registry, run `dbc install --registry`.

Running `dbc install mysql` again also updates the driver. It records the command's version constraint, so here the `<1` constraint is removed.

If the selected version is already installed, dbc keeps it when it can reuse the installed package and `--registry` is not given. dbc installs it again to record the request if the version constraint, `--pre`, registry or signing key differs, or to verify its signature if it was installed without verification.

dbc also installs it again when the installed driver has no request recorded by `dbc install`, such as one installed by `dbc sync` or by dbc 0.3.1 and earlier. A malformed registration at the install location is replaced, even if the same version is registered later in `ADBC_DRIVER_PATH`.

!!! note

    dbc prepares and validates the new package before replacing the driver registration. It then makes a conservative attempt to clean up the previous owned payload.

## Installing System Wide

By default, dbc installs drivers to the standard user-level ADBC driver path suitable for your system:

- macOS: `~/Library/Application Support/ADBC/Drivers`
- Linux: `~/.config/adbc/drivers`
- Windows: `%LOCAL_APPDATA%\ADBC\Drivers`

Numerous dbc subcommands, including `install`, accept an optional `--level` flag which can used to install drivers system-wide. Note that we run this command with `sudo` because otherwise the directory may not be writable:

```console
$ sudo dbc install --level system mysql
[✓] searching
[✓] downloading
[✓] installing
[✓] verifying signature

Installed mysql 0.1.0 to /Library/Application Support/ADBC/Drivers
```

Where this installs depends on your operating system:

- macOS: `/Library/Application Support/ADBC/Drivers`
- Linux: `/etc/adbc/drivers`
- Windows: `C:\Program Files\ADBC\Drivers`

!!! note

    See [Manifest Location and Discovery](https://arrow.apache.org/adbc/current/format/driver_manifests.html#manifest-location-and-discovery) for complete documentation of where the [ADBC driver managers](../concepts/driver_manager.md) will search for [drivers](../concepts/driver.md). dbc has the same behavior.


!!! note

    Also see the [Config Level](../reference/config_level.md) reference for more detail on this behavior.

## `ADBC_DRIVER_PATH`

For complete control over where dbc installs drivers, set the `ADBC_DRIVER_PATH` environment variable to a path (or list of paths) where you want to install drivers.
For example:

```console
$ mkdir "$HOME/drivers"
$ export ADBC_DRIVER_PATH="$HOME/drivers"
$ dbc install mysql

[✓] searching
[✓] downloading
[✓] installing
[✓] verifying signature

Installed mysql 0.1.0 to /home/user/drivers

$ ls "$ADBC_DRIVER_PATH"
mysql.toml
```

dbc stores the package payload in a hidden `.dbc-package-g-*` subdirectory of the same directory. dbc may also leave small hidden lock files (such as `.dbc.*` or `.<driver>.dbc`) there; they are safe to leave in place.

!!! note

    If you set `$ADBC_DRIVER_PATH` environment variable with dbc, you will also need to re-use the same shell or set it in your ADBC driver manager code explicitly. For example:

    ```python
    import os
    from pathlib import Path

    from adbc_driver_manager import dbapi

    os.environ["ADBC_DRIVER_PATH"] = str(Path.home() / "drivers")

    with dbapi.connect(driver="mysql") as con:
      pass
    ```

## Python Support

By default, dbc automatically detects whether you've activated a Python [virtual environment](https://docs.python.org/3/tutorial/venv.html) and will install (and uninstall) drivers from the virtual environment rather than the user or system-level paths.

```console
~/tmp/my-adbc-project
$ python3 -m venv .venv

~/tmp/my-adbc-project
$ source .venv/bin/activate.fish

~/tmp/my-adbc-project
.venv $ dbc install mysql
[✓] searching
[✓] downloading
[✓] installing
[✓] verifying signature

Installed mysql 0.1.0 to /Users/user/tmp/my-adbc-project/.venv/etc/adbc/drivers
```

!!! note

    [`ADBC_DRIVER_PATH`](#adbc_driver_path) takes precedence over a virtual environment. dbc (and [ADBC driver managers](../concepts/driver_manager.md)) use the following precedence hierarchy: `ADBC_DRIVER_PATH` before virtual environments before Conda environments.

## Conda Support

By default, dbc automatically detects whether you've activated a [Conda environment](https://docs.conda.io/projects/conda/en/latest/user-guide/concepts/environments.html) and will install (and uninstall) drivers from the Conda environment rather than the user or system-level paths.

```console
$ conda create -n my-adbc-project
$ conda activate my-adbc-project
my-adbc-project $ dbc install mysql
[✓] searching
[✓] downloading
[✓] installing
[✓] verifying signature

Installed mysql 0.1.0 to /opt/homebrew/Caskroom/miniforge/base/envs/my-adbc-project/etc/adbc/drivers
```

!!! note

    [`ADBC_DRIVER_PATH`](#adbc_driver_path) and/or an activated Python virtual environment will take precedence over a Conda environment. dbc (and [ADBC driver managers](../concepts/driver_manager.md)) use the following precedence hierarchy: `ADBC_DRIVER_PATH` before virtual environments before Conda environments.

## Archive Verification

{{ since_version('v0.4.0') }}

When the registry publishes a SHA-256 hash for a package, dbc checks the downloaded archive against it before installing anything. If the hash does not match, the installation is aborted and any existing installation of the driver is left in place. The `--skip-package-signature-check` flag skips only signature verification; it does not skip this archive hash check. Packages from registries that don't publish a hash are not checked this way.

dbc rejects package archive downloads larger than 512 MiB, whether they come from a registry or an HTTP source.

## From Local Archive

dbc can install drivers from local archives as an alternative for users who can't or don't want to install from a [Driver Registry](../concepts/driver_registry.md). This is meant for advanced use cases and requires understanding the [ADBC Driver Manifests](https://arrow.apache.org/adbc/current/format/driver_manifests.html) spec and loading process.

To install from a local archive, pass the path to a local archive instead of a name and set the `--no-verify` flag to skip signature verification:

```console
$ dbc install --no-verify some_driver.tar.gz
Installing from local package: some_driver.tar.gz

[✓] installing
[-] verifying signature

Installed some_driver 1.0.0 to /Users/user/Library/Application Support/ADBC/Drivers
```

!!! note "Driver name"

    Make note of the name "some_driver" printed above as this will be the name to use when loading the driver with a [Driver Manager](../concepts/driver_manager.md). i.e., `dbapi.connect(driver="some_driver")`. In v0.4.0, some local archives get a different name than in v0.3.1.

??? info "Archive naming rules in v0.4.0"

    Local archives follow the [archive URL naming rules](#from-url). After `_<platform>_`, they also accept a version that is not SemVer, such as `latest`, if it contains neither `_` nor `-`. If no rule matches, the name is the file name without its extension.

    v0.3.1 took the part before `_<platform>_` with one exact spelling of the platform, so some names change:

    | Archive | Host | v0.3.1 name | v0.4.0 name |
    | --- | --- | --- | --- |
    | `some_driver_linux_amd64-1.0.0.tar.gz` | `linux_amd64` | `some_driver_linux_amd64-1.0.0` | `some_driver` |
    | `some_driver_darwin_aarch64_v1.0.0.tar.gz` | `macos_arm64` | `some_driver_darwin_aarch64_v1.0.0` | `some_driver` |
    | `some_driver_linux_amd64_dev-build.tar.gz` | `linux_amd64` | `some_driver` | `some_driver_linux_amd64_dev-build` |
    | `some_driver_linux_amd64_custom_build.tar.gz` | `linux_amd64` | `some_driver` | `some_driver_linux_amd64_custom_build` |

In v0.4.0, `--no-verify` becomes a deprecated alias for `--skip-package-signature-check` and prints a warning.

{{ since_version('v0.4.0') }}

dbc verifies the package signature with the built-in Columnar key by default (`--signing-key columnar`). To use another key, define it under [`[signing_keys]`](../concepts/driver_registry.md#signing-keys) in your user config and pass its name with `--signing-key`:

```console
$ dbc install --signing-key acme some_driver.tar.gz
```

`--signing-key` and `--no-signing-key` also work with [archive URLs](#from-url).

??? info "Unsigned archives and skipped verification"

    Use `--no-signing-key` to declare an archive unsigned, like `signing_key = false` in a registry. Use `--skip-package-signature-check` to skip signature verification for one install, including registry installs.

    For local and URL archives, both flags skip signature verification, and dbc does not record the driver as verified. Only `--no-signing-key` records that the archive is expected to be unsigned.

## From URL

{{ since_version('v0.4.0') }}

Pass an HTTP(S) URL to a driver archive for your platform. dbc verifies the package signature with the built-in Columnar key by default.

```console
$ dbc install https://example.com/releases/some_driver_linux_amd64_v1.0.0.tar.gz
Installing from URL: https://example.com/releases/some_driver_linux_amd64_v1.0.0.tar.gz

[✓] downloading
[✓] installing
[✓] verifying signature

Installed some_driver 1.0.0 to /home/user/.config/adbc/drivers
```

The file name must have the form `<driver>_<platform>_<version>.tar.gz` or, as registries name archives, `<driver>_<platform>-<version>.tar.gz` (or `.tgz`). `<platform>` is your host platform, such as `linux_amd64`; equivalent spellings such as `darwin_aarch64` for `macos_arm64` also work. The file name's `<version>` is a SemVer version with an optional leading `v` and optional build metadata (for example, `1.0.0+build.1` or `1.0.0%2Bbuild.1` in the URL). dbc uses `<driver>` as the driver name and reads the version from the archive's manifest. The URL cannot contain credentials, a query, or a fragment. dbc downloads without registry credentials and warns for plain HTTP. `--registry` and `--pre` apply only to registry installs.

## GitHub Actions

To use dbc with [GitHub Actions](https://docs.github.com/en/actions), we recommend the official [`columnar-tech/setup-dbc`](https://github.com/columnar-tech/setup-dbc) action. See the [Continuous Integration](./continuous_integration.md) guide for more detail and examples.

## Uninstalling Drivers

You can uninstall a driver with the `dbc uninstall` subcommand.

```console
$ dbc uninstall mysql

Driver `mysql` uninstalled successfully!
```

Similar to the install command, `dbc uninstall` takes a `--level` argument.
If, for example, you installed a driver with `--level system`, you would want also pass that argument to `dbc uninstall`:

```console
$ sudo dbc install --level system mysql
$ sudo dbc uninstall --level system mysql
```

Since it's possible to install the same driver to multiple locations, dbc will only uninstall the first driver it finds.
dbc will search in the following order:

1. Environment
    1. `ADBC_DRIVER_PATH`
    2. `VIRTUAL_ENV`
    3. `CONDA_PREFIX`
2. User
3. System

Uninstall removes an owned driver payload when safe cleanup is available, while external registrations are removed without deleting their libraries; package files may remain on platforms such as WebAssembly. Metadata from legacy installs may remain after the driver library is removed.

In Go programs, `config.UninstallDriverShared` was removed in v0.4; use `config.UninstallDriver` or `Client.Uninstall` instead.
