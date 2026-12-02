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

package download

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCopyLimited(t *testing.T) {
	for _, tc := range []struct {
		name    string
		src     string
		written string
		tooBig  bool
	}{
		{name: "under", src: "abc", written: "abc"},
		{name: "exact", src: "abcd", written: "abcd"},
		{name: "one_over", src: "abcde", written: "abcd", tooBig: true},
		{name: "far_over", src: strings.Repeat("x", 100), written: "xxxx", tooBig: true},
		{name: "empty", src: "", written: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dst bytes.Buffer
			// OneByteReader makes the copy take many reads, so the limit is
			// kept across them.
			n, err := CopyLimited(&dst, iotest.OneByteReader(strings.NewReader(tc.src)), 4)
			if tc.tooBig {
				require.ErrorIs(t, err, ErrArchiveTooLarge)
				assert.Contains(t, err.Error(), "4 bytes")
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.written, dst.String(), "never writes past the limit")
			assert.Equal(t, int64(len(tc.written)), n)
		})
	}
}

func TestCopyLimitedKeepsOtherErrors(t *testing.T) {
	boom := errors.New("boom")

	t.Run("read_before_limit", func(t *testing.T) {
		src := io.MultiReader(strings.NewReader("ab"), iotest.ErrReader(boom))
		_, err := CopyLimited(io.Discard, src, 4)
		require.ErrorIs(t, err, boom)
		assert.NotErrorIs(t, err, ErrArchiveTooLarge)
	})

	t.Run("read_at_limit", func(t *testing.T) {
		// The probe for one more byte fails: that is not an oversized
		// archive.
		src := io.MultiReader(strings.NewReader("abcd"), iotest.ErrReader(boom))
		_, err := CopyLimited(io.Discard, src, 4)
		require.ErrorIs(t, err, boom)
		assert.NotErrorIs(t, err, ErrArchiveTooLarge)
	})

	t.Run("write", func(t *testing.T) {
		_, err := CopyLimited(failingWriter{boom}, strings.NewReader("ab"), 4)
		require.ErrorIs(t, err, boom)
		assert.NotErrorIs(t, err, ErrArchiveTooLarge)
	})
}

func TestCheckLength(t *testing.T) {
	assert.NoError(t, CheckLength(-1, 4), "unknown length")
	assert.NoError(t, CheckLength(0, 4))
	assert.NoError(t, CheckLength(4, 4))
	err := CheckLength(5, 4)
	require.ErrorIs(t, err, ErrArchiveTooLarge)
	assert.Equal(t, "package archive exceeds the download limit of 4 bytes", err.Error())
	assert.EqualError(t, CheckLength(MaxArchiveBytes+1, MaxArchiveBytes),
		"package archive exceeds the download limit of 512 MiB")
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }
