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

# Distributing Drivers

{{ since_version('v0.4.0') }}

To distribute a [driver](../concepts/driver.md) without a [registry](../concepts/driver_registry.md), publish a package for each platform and share the URLs. Use a public HTTPS location such as GitHub Releases. dbc sends no credentials when it downloads packages or checksums from these URLs.

## Building Packages

Compile the shared library for each target platform. You can run [`dbc package build`](../reference/cli.md#build) for all targets on one machine. dbc does not check that the library matches the target.

```console
$ dbc package build --id example --driver-version 1.2.0 --platform linux_amd64 --checksum --output-dir dist ./libadbc_driver_example.so
Built dist/example_linux_amd64_v1.2.0.tar.gz
Wrote dist/example_linux_amd64_v1.2.0.tar.gz.sha256
$ dbc package build --id example --driver-version 1.2.0 --platform macos_arm64 --checksum --output-dir dist ./libadbc_driver_example.dylib
Built dist/example_macos_arm64_v1.2.0.tar.gz
Wrote dist/example_macos_arm64_v1.2.0.tar.gz.sha256
```

Use `--manifest-template` to add metadata such as a description, publisher or license to the package's `MANIFEST`.

Pin the dbc version in CI. With the same inputs and options, the same dbc binary produces identical packages. Other versions may compress them differently.

Publish the archives with their `.sha256` files, or combine the checksums for one release in a clean `dist` directory and publish `SHA256SUMS` alongside the archives.

```console
$ cat dist/*.sha256 > dist/SHA256SUMS
```

## Publishing with GitHub Actions

Push a tag such as `v1.2.0` to build and publish three unsigned packages and one `SHA256SUMS` file. Replace the build step with your own commands. Adjust the library paths and the path to `LICENSE` to match your project.

{% raw %}
```yaml
name: Release
on:
  push:
    tags: ["v*"]

permissions:
  contents: read

jobs:
  package:
    runs-on: ${{ matrix.os }}
    strategy:
      matrix:
        include:
          - os: ubuntu-latest
            platform: linux_amd64
            library: libadbc_driver_example.so
          - os: macos-latest
            platform: macos_arm64
            library: libadbc_driver_example.dylib
          - os: windows-latest
            platform: windows_amd64
            library: adbc_driver_example.dll
    steps:
      - uses: actions/checkout@v7

      - name: Build the driver
        run: make # Writes the library to build/

      - uses: columnar-tech/setup-dbc@v1
        with:
          version: v0.4.0
          skip-drivers: 'true'

      - name: Build the package
        shell: bash
        run: >
          dbc package build
          --id example
          --driver-version "$GITHUB_REF_NAME"
          --platform ${{ matrix.platform }}
          --license-file LICENSE
          --checksum
          --output-dir dist
          build/${{ matrix.library }}

      - uses: actions/upload-artifact@v7
        with:
          name: package-${{ matrix.platform }}
          path: dist/
          if-no-files-found: error

  release:
    needs: package
    runs-on: ubuntu-latest
    permissions:
      contents: write
    steps:
      - uses: actions/download-artifact@v8
        with:
          path: dist
          pattern: package-*
          merge-multiple: true

      - name: Create the release
        working-directory: dist
        env:
          GH_TOKEN: ${{ github.token }}
          GH_REPO: ${{ github.repository }}
        run: |
          cat *.sha256 > SHA256SUMS
          gh release create "$GITHUB_REF_NAME" --verify-tag --generate-notes *.tar.gz SHA256SUMS
```
{% endraw %}

## Installing the Driver

dbc verifies signatures with the built-in Columnar key by default. For an unsigned package, use `--no-signing-key` when [installing from a URL](./installing.md#from-url).

```console
$ dbc install --no-signing-key https://github.com/example/driver/releases/download/v1.2.0/example_linux_amd64_v1.2.0.tar.gz
```

For a project, set `signing_key = false` in the [HTTP source](../reference/driver_list.md#http-source) in `dbc.toml`. List only platforms you publish packages for. HTTP sources do not support musl or architecture variants.

```toml
platforms = ["linux_amd64", "macos_arm64", "windows_amd64"]

[drivers.example]
version = "1.2.0"

[drivers.example.source]
type = "http"
url = "https://github.com/example/driver/releases/download/v{version}/example_{os}_{arch}_v{version}.tar.gz"
checksum_url = "https://github.com/example/driver/releases/download/v{version}/SHA256SUMS"
signing_key = false
```

`{version}` has no leading `v`, so use `v{version}` in both the tag and the file name. For separate checksum files, set `checksum_url` to the archive URL template with `.sha256` appended.

With `checksum_url`, `dbc lock` can record hashes for all listed platforms without downloading the archives. Run [`dbc sync --locked`](../reference/cli.md#sync) to install the driver for the current platform.

## Signing Packages

A checksum detects changes to an archive but does not prove who published it. To let users verify your library, sign it with an OpenPGP key before packaging it. The signature covers only the library. It does not cover the `MANIFEST` or other files.

```console
$ gpg --detach-sign libadbc_driver_example.so
$ dbc package build --id example --driver-version 1.2.0 --platform linux_amd64 --signature-file libadbc_driver_example.so.sig --checksum --output-dir dist ./libadbc_driver_example.so
```

dbc includes the signature without verifying it. Sign each platform's library and regenerate any combined `SHA256SUMS` before publishing.

Share your public key through a trusted channel. For a project, save it as `keys/example.asc` relative to `dbc.toml`. Add this table to `dbc.toml`.

```toml
[signing_keys.example]
type = "openpgp"
public_key_file = "keys/example.asc"
```

In the existing `[drivers.example.source]` table, replace `signing_key = false` with `signing_key = "example"`.

For `dbc install`, define the key in your [user config](../concepts/driver_registry.md#signing-keys) and pass `--signing-key example`.
