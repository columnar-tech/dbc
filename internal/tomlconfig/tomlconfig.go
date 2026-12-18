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
	"regexp"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// Unmarshal decodes data into v like toml.Unmarshal, except that a key for
// which v has no field is an error. The error names every such key, with its
// line and column, but never shows a value or a line of the file: the
// configuration can hold credentials, which go-toml's own description of the
// error would print.
func Unmarshal(data []byte, v any) error {
	err := toml.NewDecoder(bytes.NewReader(data)).DisallowUnknownFields().Decode(v)
	if strictErr, ok := errors.AsType[*toml.StrictMissingError](err); ok {
		return unknownKeysError(strictErr)
	}
	return err
}

func unknownKeysError(strictErr *toml.StrictMissingError) error {
	keys := make([]string, 0, len(strictErr.Errors))
	for _, e := range strictErr.Errors {
		row, column := e.Position()
		keys = append(keys, fmt.Sprintf("%s (line %d, column %d)", Key(e.Key()...), row, column))
	}
	noun, pronoun := "key", "it"
	if len(keys) > 1 {
		noun, pronoun = "keys", "them"
	}
	// Not wrapped: the go-toml error can print the lines of the file.
	return fmt.Errorf("unknown %s %s; check the spelling, or a newer version of dbc may be required to support %s",
		noun, strings.Join(keys, ", "), pronoun)
}

// bareKey matches a key that TOML allows without quotes.
var bareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// Key returns the dotted path of a key for an error message. A part that
// would need quotes in TOML is not shown, since such a key could be any
// text that was pasted into the file, such as a URL with credentials.
func Key(parts ...string) string {
	shown := make([]string, len(parts))
	for i, part := range parts {
		if bareKey.MatchString(part) {
			shown[i] = part
		} else {
			shown[i] = "<quoted key>"
		}
	}
	return strings.Join(shown, ".")
}
