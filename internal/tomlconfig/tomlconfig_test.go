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

package tomlconfig

import (
	"errors"
	"testing"

	"github.com/pelletier/go-toml/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type config struct {
	Name  string `toml:"name"`
	Items []struct {
		URL string `toml:"url"`
	} `toml:"items"`
	Any any `toml:"any"`
}

func TestUnmarshal(t *testing.T) {
	var c config
	require.NoError(t, Unmarshal([]byte("name = 'a'\n[[items]]\nurl = 'u'\n[any]\nwhatever = 1\n"), &c))
	assert.Equal(t, "a", c.Name)
	require.Len(t, c.Items, 1)
	assert.Equal(t, "u", c.Items[0].URL)

	// Other errors are go-toml's.
	err := Unmarshal([]byte("name = 1\n"), &c)
	var decodeErr *toml.DecodeError
	assert.ErrorAs(t, err, &decodeErr)

	// Neither the keys, bare or quoted, nor the tables that hold them, nor
	// any value is shown.
	err = Unmarshal([]byte("secretToken123 = 'https://u:s3cret@x.test'\n[[items]]\nurl = 'u'\n'https://u:s3cret@x.test' = 1\n[secretTable456]\nx = 1\n"), &c)
	require.EqualError(t, err, "unknown keys at line 1, column 1, line 4, column 1 and line 5, column 2; "+
		"check the spelling, or a newer version of dbc may be required to support them")
	for _, leak := range []string{"secretToken123", "s3cret", "secretTable456", "items"} {
		assert.NotContains(t, err.Error(), leak)
	}
	_, isStrict := errors.AsType[*toml.StrictMissingError](err)
	assert.False(t, isStrict, "the go-toml error, which can print the file, is not kept")

	err = Unmarshal([]byte("name = 'a'\ntitle = 'b'\n"), &c)
	require.EqualError(t, err, "unknown key at line 2, column 1; check the spelling, or a newer version of dbc may be required to support it")
}
