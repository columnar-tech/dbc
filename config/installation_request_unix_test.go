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

package config

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadInstallationRequestInaccessibleLocation(t *testing.T) {
	requireReuseSupported(t)
	if os.Geteuid() == 0 {
		t.Skip("root can inspect directories without search permission")
	}
	parent := filepath.Join(t.TempDir(), "closed")
	cfg := Config{Level: ConfigEnv, Location: filepath.Join(parent, "drivers")}
	require.NoError(t, os.MkdirAll(cfg.Location, 0o755))
	require.NoError(t, os.Chmod(parent, 0))
	t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })

	_, err := ReadInstallationRequest(context.Background(), cfg, "driver")
	assert.ErrorIs(t, err, os.ErrPermission)

	// Reuse treats it as nothing to reuse, as before.
	_, ok, err := CheckInstalledPackage(context.Background(), cfg, "driver", reuseExpectation(testRegistryArchiveDigest))
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestReadInstallationRequestInaccessibleRegistration(t *testing.T) {
	requireReuseSupported(t)
	if os.Geteuid() == 0 {
		t.Skip("root can read files without read permission")
	}
	cfg := Config{Level: ConfigEnv, Location: t.TempDir()}
	path := filepath.Join(cfg.Location, "driver.toml")
	require.NoError(t, os.WriteFile(path, []byte("not toml ["), 0o000))

	_, err := ReadInstallationRequest(t.Context(), cfg, "driver")
	assert.ErrorIs(t, err, os.ErrPermission)
	assert.NotErrorIs(t, err, ErrInvalidRegistration)
}
