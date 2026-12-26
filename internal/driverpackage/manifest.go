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
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// manifestValues are the MANIFEST values that do not come from the template.
type manifestValues struct {
	id         string
	version    string
	entrypoint string
	library    string
	signature  string
}

// table lists the keys of a MANIFEST table that dbc or the ADBC driver
// manifest define, with the tables among them.
type table map[string]table

var manifestKeys = table{
	"manifest_version": nil,
	"name":             nil,
	"description":      nil,
	"publisher":        nil,
	"license":          nil,
	"version":          nil,
	"source":           nil,
	"ADBC": {
		"version":  nil,
		"features": {"supported": nil, "unsupported": nil},
	},
	"Driver":      {"entrypoint": nil, "shared": nil},
	"Files":       {"driver": nil, "signature": nil},
	"PostInstall": {"messages": nil},
}

// buildManifest completes the template at path, or an empty one if path is
// empty, into a MANIFEST. It works on the decoded TOML rather than on
// config.Manifest so that it keeps keys that dbc does not know.
func buildManifest(path string, v manifestValues) ([]byte, error) {
	manifest := map[string]any{}
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("could not read the manifest template: %w", err)
		}
		if err := toml.Unmarshal(data, &manifest); err != nil {
			return nil, fmt.Errorf("could not parse the manifest template %s: %w", path, err)
		}
	}
	if err := completeManifest(manifest, v); err != nil {
		return nil, fmt.Errorf("manifest template %s: %w", path, err)
	}
	data, err := toml.Marshal(manifest)
	if err != nil {
		return nil, fmt.Errorf("could not encode the MANIFEST: %w", err)
	}
	return data, nil
}

func completeManifest(manifest map[string]any, v manifestValues) error {
	if err := checkSpelling(manifest, manifestKeys, ""); err != nil {
		return err
	}
	if version, ok := manifest["manifest_version"]; ok && version != int64(1) {
		return errors.New("manifest_version must be 1")
	}
	if _, ok := manifest["Files"]; ok {
		return errors.New("Files must not be set; dbc fills it in")
	}

	if name, ok := manifest["name"]; !ok {
		manifest["name"] = v.id
	} else if s, ok := name.(string); !ok || s == "" {
		return errors.New("name must be a string that is not empty")
	}
	manifest["version"] = v.version

	driver, ok := manifest["Driver"].(map[string]any)
	if !ok {
		if _, exists := manifest["Driver"]; exists {
			return errors.New("Driver must be a table")
		}
		driver = map[string]any{}
	}
	if _, ok := driver["shared"]; ok {
		return errors.New("Driver.shared must not be set; dbc fills it in when it installs the driver")
	}
	if v.entrypoint != "" {
		driver["entrypoint"] = v.entrypoint
		manifest["Driver"] = driver
	} else if entrypoint, ok := driver["entrypoint"]; ok {
		if s, ok := entrypoint.(string); !ok || s == "" {
			return errors.New("Driver.entrypoint must be a string that is not empty")
		}
	}

	files := map[string]any{"driver": v.library}
	if v.signature != "" {
		files["signature"] = v.signature
	}
	manifest["Files"] = files
	return nil
}

// checkSpelling rejects a known key in another case. TOML keys are case
// sensitive, but dbc reads such a key as the known one, so it could stand in
// for a value that dbc fills in.
func checkSpelling(values map[string]any, known table, prefix string) error {
	for key, value := range values {
		for want, nested := range known {
			if !strings.EqualFold(key, want) {
				continue
			}
			if key != want {
				return fmt.Errorf("unknown key %s%s; did you mean %s%s?", prefix, key, prefix, want)
			}
			if values, ok := value.(map[string]any); ok {
				if err := checkSpelling(values, nested, prefix+want+"."); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
