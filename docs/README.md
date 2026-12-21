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

# dbc docs

dbc uses [Zensical](https://zensical.org/) for docs.
Building the docs requires a [Pixi](https://pixi.sh/) installation.

## Building

To build the site with the same checks as CI, run

```sh
pixi run docs-build --strict
```

The built docs website will be in `./site` and you can preview it by running this (or something similar):

```sh
python -m http.server -d site
```

## Developing

To preview changes with live reload, run

```sh
pixi run docs-serve
```
