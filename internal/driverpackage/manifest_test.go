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

package driverpackage

import (
	"testing"

	"github.com/pelletier/go-toml/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var testValues = manifestValues{id: "example", version: "1.2.0", library: "lib.so"}

func buildTestManifest(t *testing.T, template string, v manifestValues) (map[string]any, error) {
	t.Helper()
	data, err := buildManifest([]byte(template), v)
	if err != nil {
		return nil, err
	}
	var manifest map[string]any
	require.NoError(t, toml.Unmarshal(data, &manifest))
	return manifest, nil
}

// Every value of the template that dbc does not fill in is kept, whether dbc
// knows its key or not.
func TestManifestKeepsTemplateValues(t *testing.T) {
	const template = `
manifest_version = 1
name = "Example"
description = """
two
lines"""
Unknown = "x"
int = 9007199254740993
float = 1.5
bool = true
offset = 2026-01-02T03:04:05+09:00
local = 2026-01-02T03:04:05
date = 2026-01-02
time = 03:04:05
mixed = [1, "a", { b = [] }]
dotted.key = 1

[ADBC]
version = "1.1.0"
features = { supported = ["a"], unsupported = [] }

[Driver]
entrypoint = "Init"
extra = "kept"

[[things]]
name = "one"
[[things]]
name = "two"
[things.Files]
driver = "not the driver"
`
	var want map[string]any
	require.NoError(t, toml.Unmarshal([]byte(template), &want))
	want["version"] = "1.2.0"
	want["Files"] = map[string]any{"driver": "lib.so"}
	got, err := buildTestManifest(t, template, testValues)
	require.NoError(t, err)
	assert.EqualExportedValues(t, want, got)
}

func TestManifestValuesFromOptions(t *testing.T) {
	v := testValues
	v.entrypoint, v.signature = "FromFlag", "lib.so.sig"
	for name, template := range map[string]string{
		"replaced": "version = \"0.0.1\"\n[Driver]\nentrypoint = \"FromTemplate\"",
		"added":    "",
	} {
		t.Run(name, func(t *testing.T) {
			got, err := buildTestManifest(t, template, v)
			require.NoError(t, err)
			assert.Equal(t, map[string]any{
				"name":    "example",
				"version": "1.2.0",
				"Driver":  map[string]any{"entrypoint": "FromFlag"},
				"Files":   map[string]any{"driver": "lib.so", "signature": "lib.so.sig"},
			}, got)
		})
	}
}

func TestManifestRejectsTemplate(t *testing.T) {
	for template, want := range map[string]string{
		`name = `:                           "could not parse the manifest template",
		`name = ""`:                         "name must be a string that is not empty",
		`name = 1`:                          "name must be a string that is not empty",
		`manifest_version = 2`:              "manifest_version must be 1",
		`manifest_version = "1"`:            "manifest_version must be 1",
		`[Files]`:                           "Files must not be set",
		`Files.driver = "x"`:                "Files must not be set",
		`Files = "x"`:                       "Files must not be set",
		`Driver = "x"`:                      "Driver must be a table",
		`Driver.shared = "/x"`:              "Driver.shared must not be set",
		"[Driver.shared]\nlinux_amd64=\"\"": "Driver.shared must not be set",
		`Driver.entrypoint = ""`:            "Driver.entrypoint must be a string",
		`Driver.entrypoint = 1`:             "Driver.entrypoint must be a string",
		`Version = "9.9.9"`:                 "unknown key \"Version\"; did you mean version?",
		"[files]\ndriver = \"x\"":           "unknown key \"files\"; did you mean Files?",
		"[Driver]\nShared = \"x\"":          "unknown key Driver.\"Shared\"; did you mean Driver.shared?",
		`ADBC.Features.supported = []`:      "unknown key ADBC.\"Features\"; did you mean ADBC.features?",
		// Go's lower case of U+0130 is an ASCII i, and the TOML decoder
		// matches keys by it.
		`"vers\u0130on" = "9.9.9"`:                "did you mean version?",
		"[\"F\\u0130les\"]\ndriver = \"LICENSE\"": "did you mean Files?",
		"[\"Dr\\u0130ver\"]\nshared = \"/x\"":     "did you mean Driver?",
	} {
		t.Run(template, func(t *testing.T) {
			_, err := buildTestManifest(t, template, testValues)
			assert.ErrorContains(t, err, want)
		})
	}
}
