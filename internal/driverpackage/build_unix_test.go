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

//go:build unix

package driverpackage

import (
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Opening a named pipe without a writer would block.
func TestBuildRejectsNamedPipe(t *testing.T) {
	opts := testOptions(t)
	opts.LibraryPath = filepath.Join(t.TempDir(), "pipe")
	require.NoError(t, syscall.Mkfifo(opts.LibraryPath, 0o600))
	_, err := Build(opts)
	assert.ErrorContains(t, err, "is not a regular file")
}
