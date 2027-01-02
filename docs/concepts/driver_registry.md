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

# Driver Registry

dbc installs drivers from a "driver registry" which is an internet-accessible index of installable [ADBC driver](./driver.md) packages.

By default, dbc is configured to communicate with two driver registries: the public ADBC driver registry, which is affiliated with the [ADBC Driver Foundry](https://adbc-drivers.org) and hosted by Columnar, and Columnar's private driver registry. Most drivers will be from the public registry but some will be marked with a `[private]` label which means they're from the private registry. See [Private Drivers](../guides/private_drivers.md) for information on how to install and use private drivers.

- Public: [https://dbc-cdn.columnar.tech](https://dbc-cdn.columnar.tech)
- Private: [https://dbc-cdn-private.columnar.tech](https://dbc-cdn-private.columnar.tech)

!!! note

    If you access these registries without dbc, please set a user agent. See [Can I download drivers directly from the driver registries?](../getting_started/faq.md#can-i-download-drivers-directly-from-the-driver-registries).

When you run a command like [`dbc search`](../reference/cli.md#search) or [`dbc install`](../reference/cli.md#install), dbc gets information about the drivers that are available from each configured registry by downloading its `index.yaml` or using a cached copy. See [Registry Index](../reference/registry_index.md) for the format of that file.

## Configuring registries

{{ since_version('v0.4.0') }}

Alongside the built-in registries, you can configure dbc to use additional driver registries at two levels:

- **Global**: a `config.toml` in your user config directory applies to every dbc command.
- **Project**: a `[[registries]]` section in a project's [`dbc.toml`](../reference/driver_list.md#registries) applies to dbc commands run in that project.

The global `config.toml` lives in your user config directory:

- Linux: `~/.config/columnar/dbc/config.toml`
- macOS: `~/Library/Application Support/Columnar/dbc/config.toml`
- Windows: `%AppData%\Columnar\dbc\config.toml`

Both files use the same `[[registries]]` syntax. Each entry requires a `url` (which must be an `http` or `https` URL whose path has no empty, `.` or `..` segments and no escaped `/`) and may include an optional `name`, unique within the file, that is shown as a `[name]` tag in `dbc search` output:

```toml
[[registries]]
url = "https://my-registry.example.com"
name = "my-registry"
```

dbc rejects [unknown keys](../reference/driver_list.md#unknown-keys) in `config.toml` and `dbc.toml` so that a typo such as `exclude_builtin_registry` cannot silently leave the built-in registries enabled.

### Priority and conflicts

dbc uses the registries in this order, highest priority first:

1. Project registries (`dbc.toml`)
2. Global registries (`config.toml`)
3. Built-in registries

A URL that appears more than once is used only once, at its highest-priority position. When registries with the same signing key publish a driver with the same name, dbc selects the highest eligible version across those registries. Registry priority breaks ties between versions of equal SemVer precedence. If registries with different keys publish the same driver name, dbc reports a signer conflict regardless of their versions. Two keys are the same only when their certificates are identical, and every [unsigned](#signing-keys) registry counts as a signer of its own.

To use a particular registry for a driver, set its [`source`](../reference/driver_list.md#source) in `dbc.toml`. Changing registry priority alone does not move a compatible lock entry to another registry.

To choose where a driver comes from, dbc compares every registry that might publish the driver. A registry whose index cannot be fetched or read (for example because access is denied, it is not found, the request times out or the server fails) is skipped when its packages are verified with the same signing key as those of the registries that publish the driver, since it could not change who signs it. Otherwise, [`dbc add`](../reference/cli.md#add), [`dbc install`](../reference/cli.md#install), [`dbc info`](../reference/cli.md#info), [`dbc lock`](../reference/cli.md#lock) and [`dbc sync`](../reference/cli.md#sync) stop with an error that names the registry instead of resolving from the others. For example, while an unsigned registry, or one with a key that the registries publishing the driver do not share, cannot be reached, drivers without a source cannot be resolved anew. This does not apply to a lock entry that still satisfies the driver list, which is used without fetching every index, to a locked driver without a source that is resolved again, which only needs the registries with its locked signer, nor to drivers with a source and `dbc install` or `dbc info` with `--registry`, which only need their registry. [`dbc search`](../reference/cli.md#search) still lists the drivers of the registries it could reach.

To take a driver from one registry only, set its [`source`](../reference/driver_list.md#source) in the driver list, or pass `--registry` to [`dbc add`](../reference/cli.md#add) or [`dbc install`](../reference/cli.md#install). A `name` in `[[registries]]` lets a source refer to the registry; it is also shown as the registry's `[name]` tag in `dbc search` output, taking precedence over the name the registry's index gives itself.

### Excluding the built-in registries

Set `exclude_builtin_registries = true` to remove the built-in registries and use only the registries you configure:

```toml
exclude_builtin_registries = true

[[registries]]
url = "https://my-registry.example.com"
name = "my-registry"
```

- The built-in registries are excluded when either the global `config.toml` or the project's `dbc.toml` sets `exclude_builtin_registries = true`. A project cannot bring them back with `false` once the global config excludes them; commands that read the project's `dbc.toml` then print a warning that its `false` has no effect.
- Only the built-in registries are removed. Global and project `[[registries]]` entries stay, including an entry that names a built-in registry's URL.
- An empty registry list is valid. In a project with no registries, drivers must use [HTTP sources](../reference/driver_list.md#http-source). Commands that need a registry, such as `dbc search`, report an error.

### Which commands use which registries

- Global `config.toml` registries are used by **every** dbc command.
- Project `dbc.toml` registries are used by the commands that manage or discover drivers for the current project — [`dbc add`](../reference/cli.md#add), [`dbc sync`](../reference/cli.md#sync), [`dbc search`](../reference/cli.md#search), [`dbc info`](../reference/cli.md#info), and [`dbc docs`](../reference/cli.md#docs) — which read `dbc.toml` from the current directory.
- [`dbc install`](../reference/cli.md#install) installs into a user- or system-level [config level](../reference/config_level.md) rather than the project, so it uses only the global and built-in registries and does not read a project `dbc.toml`.

To see the registries in use and where each is configured, run [`dbc registry list`](../reference/cli.md#registry) in the project directory. Add `--no-project` to see the ones `dbc install` uses.

The [`DBC_BASE_URL`](../reference/environment_variables.md#dbc_base_url)
override, deprecated in v0.4.0, uses a single registry in place of the
configured and built-in registries.

## Mirrors

{{ since_version('v0.4.0') }}

In a network that can only reach the registries through a mirror (for example a
repository manager such as Artifactory), tell dbc where requests for a registry
should go instead. Add `network.url_replacements` rules to your user
`config.toml`:

```toml
[[network.url_replacements]]
prefix = "https://dbc-cdn.columnar.tech"
replacement = "https://artifactory.example.com/dbc-cdn"
```

The file lives in the `dbc` directory below the `Columnar` (`columnar` on Linux)
folder of your user configuration directory, for example
`~/.config/columnar/dbc/config.toml` on Linux,
`~/Library/Application Support/Columnar/dbc/config.toml` on macOS and
`%AppData%\Columnar\dbc\config.toml` on Windows.

- A request matches a rule when the scheme, host and port are the same as the
  prefix's and the prefix path is a prefix of the request path at a path
  segment boundary. Percent-encoded unreserved ASCII characters (letters,
  digits, `-`, `.`, `_` and `~`) compare as their literal characters. Reserved
  escapes such as `%2F` remain escaped and do not become path separators. The
  matching part is replaced, so
  `https://dbc-cdn.columnar.tech/index.yaml` is requested from
  `https://artifactory.example.com/dbc-cdn/index.yaml`.
- Rules are checked in order and the first match wins. The result is never
  matched against the rules again.
- Both URLs must be absolute `http` or `https` URLs without credentials, query
  or fragment, and an `https` prefix cannot be replaced by an `http` URL. dbc
  refuses registry operations if the user config cannot be read or decoded,
  contains an invalid registry entry, or has an invalid replacement rule.
- The mirror must serve the same bytes as the registry. Requests to a mirror are
  sent without credentials and without the telemetry identifiers dbc adds to
  requests to the built-in registries. Archive hashes and signatures are checked
  exactly as without a mirror, so a mirror cannot change a driver unnoticed
  while signature verification is on or the archive hash is pinned in
  `dbc.lock`.
- dbc does not fall back to the original URL when the mirror fails, and refuses
  any redirect to a URL that a rule replaces, whether it comes from the mirror
  or from a site that no rule replaces. Native Go clients also reject
  HTTPS-to-HTTP redirects for replaced requests. In Wasm, the browser's `fetch`
  follows redirects internally, so dbc cannot apply these redirect checks.
- `dbc.lock` and `dbc.toml` keep the original registry URLs, so a lock file
  created behind a mirror can be shared with people who use the registry
  directly and the other way round.
- Only the user `config.toml` can set this. A `dbc.toml` with a `network` table
  is rejected, so a project cannot redirect your requests.
- Mirrors that require authentication, and registries whose URL has a query
  string, are not supported yet. If the mirror answers 401 or 403, dbc reports
  that the mirror refused access; logging in with `dbc auth login` does not
  help, because no credentials are sent to the mirror.

## Signing keys

{{ since_version('v0.4.0') }}

Unless you pass `--skip-package-signature-check`, dbc checks the signature of
the drivers it installs from a registry (except for registries declared
unsigned, see below).
Drivers from the default registries are signed by Columnar, whose public key is
built into dbc. If you add a registry whose drivers are signed with another
OpenPGP key, name that key with `signing_key`, in your user `config.toml` or in
a project's `dbc.toml`.

The default registries need no configuration. If you declare one of them
anyway, omit `signing_key` or set it to `"columnar"` instead of copying
Columnar's public key: a copy does not change with the key built into dbc, and a
project that declares a default registry with another key is an error.

For a registry whose drivers are signed by someone else, you can write the
signer's public key in the file itself:

```toml
[[registries]]
url = "https://drivers.example.com"
signing_key = "example"

[signing_keys.example]
type = "openpgp"
public_key = '''
-----BEGIN PGP PUBLIC KEY BLOCK-----

(the public key of whoever signs the drivers)
-----END PGP PUBLIC KEY BLOCK-----
'''
```

Or keep the key in its own file, armored or binary. A relative path is relative
to the file that contains it. In a project's `dbc.toml`, the path must be
relative and stay inside the directory of `dbc.toml` (also through symbolic
links); only your user `config.toml` can name a key file elsewhere:

```toml
[[registries]]
url = "https://drivers.example.com"
signing_key = "example"

[signing_keys.example]
type = "openpgp"
public_key_file = "keys/example.asc"
```

- The key must be a single public key. Export only the key you trust, for
  example with `gpg --export --armor <fingerprint> > keys/example.asc`; a
  keyring with several keys is rejected.
- `signing_key` refers to a key defined in the same file or to a built-in key.
  User and project configs cannot reference each other's keys.
  Built-in names are reserved in `[signing_keys]`.
- Omit `signing_key` or set it to `"columnar"` to use the built-in Columnar key.
- `signing_key = false` declares a registry whose drivers are not signed. dbc
  installs them without a signature check, but still checks the archive hash
  that the registry publishes. That hash comes from the same registry, so it
  catches a damaged download but cannot tell who published the driver: use
  this only for a registry you trust as a whole.
- A project's `dbc.toml` cannot change how a registry from your user config or
  a default registry is checked: declaring the same URL with another key, or
  unsigned, is an error, also when the URL only adds a query or user
  information. It can still add registries with their own keys or
  unsigned, so review changes to its registries and signing keys like code.
- In a project, keep the key inline or in a file committed next to `dbc.toml`,
  so that everyone who uses the project has it.

To see the keys defined by the project in the current directory, your user
config and dbc, with the fingerprint of each key's primary key, run
[`dbc signing-key list`](../reference/cli.md#signing-key). Add `--no-project` to see
the ones `dbc install --signing-key` accepts.

`dbc lock` records in `dbc.lock` which key each driver must be signed with, or
that its registry is unsigned. If you later point a registry at a different key
or make it unsigned, `dbc lock` and `dbc sync` fail before downloading any
archives; `--skip-package-signature-check` does not bypass this check. Before
approving the change, see [Changing the signing key](#changing-the-signing-key).
Use `dbc lock --upgrade-driver NAME --allow-signer-change NAME`
for a driver whose lock entry would otherwise be reused. If the driver is
already being resolved again, use `dbc lock --allow-signer-change NAME`. See
[Lockfile](../guides/driver_list.md#lockfile) for details.

Each unsigned registry counts as a signer of its own. To move a locked driver
between unsigned registries, declare the destination as its `source` and
approve the signer change.

`dbc.lock` records the fingerprint of the primary key, so an updated
certificate of the same key, for example with a new subkey or a revocation,
keeps the pin valid; signatures are then verified with the updated
certificate.

### Changing the signing key

If `dbc lock` or `dbc sync` reports another signing key than the one in
`dbc.lock`, find out why before you approve it:

- Check your version of dbc. A `dbc.lock` written by another version may pin a
  built-in key that yours does not have. Approving the change with the older
  version would put the old key back for everyone who shares the file, so
  update dbc instead.
- Check that the registry or HTTP source is configured with the key you expect.
- Confirm the fingerprint of the new key with the publisher, through a channel
  other than the registry.

`dbc lock --upgrade-driver NAME --allow-signer-change NAME` also resolves the
version again. To change only the key, set the driver's `version` in `dbc.toml`
to the locked version, such as `"=1.2.0"`, while you run it. That version must
also be signed with the new key, on every platform you use: `dbc lock` does not
check this.

If you publish drivers and want to change your key, sign new releases with both
keys for a while. The signature file can hold several signatures, and dbc accepts
it if the one by the key it is configured with is valid. Existing locks keep
working while the registry is configured with the old key. Once users configure
the new one, they must approve the change for each locked driver. Do not re-sign
a published archive: its hash would no longer match existing locks.

### What a signing key does not cover

- A key is trusted for every driver its registry serves, not for particular
  driver names. If another registry lists the same driver under a different
  signer, dbc stops instead of choosing one (see
  [Priority and conflicts](#priority-and-conflicts)); use the driver's
  `source` or `--registry` to choose. `dbc.lock` then pins each driver to the
  registry it was resolved from.
- The signature covers only the driver library. The manifest and the other
  files in the archive, which are installed next to the library, are covered
  only by the archive hash. Until `dbc.lock` records that hash, it is the hash
  the registry publishes, or the hash of the archive as downloaded when the
  registry publishes none; neither tells who made the archive.
- The signature does not name the driver or its version, so a registry can
  serve a library signed by its key under another name or version.
- An expired key does not stop anything: a signature dated while the key was
  valid can still verify after the key expires. A revocation takes effect only
  once the certificate in your configuration includes it. If a key leaks,
  update the configured certificate with the revocation, or replace or remove
  the key.

For Go library configuration and explicit registry overrides, see [Go Library](../guides/go_library.md).
