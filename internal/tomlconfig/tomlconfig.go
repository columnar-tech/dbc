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

// Package tomlconfig decodes the configuration files that dbc defines, such
// as config.toml and dbc.toml, and rejects the keys that dbc does not know.
package tomlconfig

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// Unmarshal decodes data into v like toml.Unmarshal, except that a key for
// which v has no field is an error. The error gives the line and column of
// every such key, but never its name, the names of the tables that hold it,
// a value or a line of the file: any of them can be text pasted into the
// configuration, such as a URL with credentials, and go-toml's own
// description of the error would print it.
func Unmarshal(data []byte, v any) error {
	err := toml.NewDecoder(bytes.NewReader(data)).DisallowUnknownFields().Decode(v)
	if strictErr, ok := errors.AsType[*toml.StrictMissingError](err); ok {
		return unknownKeysError(strictErr)
	}
	return err
}

func unknownKeysError(strictErr *toml.StrictMissingError) error {
	positions := make([]string, 0, len(strictErr.Errors))
	for _, e := range strictErr.Errors {
		row, column := e.Position()
		positions = append(positions, fmt.Sprintf("line %d, column %d", row, column))
	}
	noun, pronoun := "unknown key", "it"
	if len(positions) > 1 {
		noun, pronoun = "unknown keys", "them"
	}
	// Not wrapped: the go-toml error can print the lines of the file.
	return fmt.Errorf("%s at %s; check the spelling, or a newer version of dbc may be required to support %s",
		noun, joinPositions(positions), pronoun)
}

// joinPositions lists positions as "A", "A and B" or "A, B and C".
func joinPositions(positions []string) string {
	if len(positions) < 2 {
		return strings.Join(positions, "")
	}
	last := len(positions) - 1
	return strings.Join(positions[:last], ", ") + " and " + positions[last]
}
