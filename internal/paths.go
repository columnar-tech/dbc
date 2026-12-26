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

package internal

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Directory for dbc config, uuid/machine-ids but only for credentials on macOS.
// See GetCredentialPath for credentials behavior.
func GetUserConfigPath() (string, error) {
	userdir, err := UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("failed to get user config directory %v", err)
	}

	finalDir := filepath.Join(userdir, userDirName(), "dbc")

	return finalDir, nil
}

// userDirName is the vendor directory under a user base directory.
// Capitalize Columnar on Windows and macOS for consistent style.
func userDirName() string {
	if platform := storageHostOS(); platform == "windows" || platform == "darwin" {
		return "Columnar"
	}
	return "columnar"
}

// Directory for dbc credentials. This dir is distinct from GetUserConfigPath
// except for on macOS where it's the same
func GetCredentialPath() (string, error) {
	dir, err := userDir("XDG_DATA_HOME", ".local", "share")
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "credentials", "credentials.toml"), nil
}

// GetUserStatePath returns dbc's directory for what it remembers on this
// machine and cannot regenerate. It only resolves the path and does not create
// it.
func GetUserStatePath() (string, error) {
	return userDir("XDG_STATE_HOME", ".local", "state")
}

// userDir returns dbc's directory below the base directory that the XDG
// variable names. Without the variable, the base is unixDefault in the home
// directory, or the platform's own on Windows and macOS.
func userDir(variable string, unixDefault ...string) (string, error) {
	dir := os.Getenv(variable)
	if dir == "" {
		switch storageHostOS() {
		case "windows":
			dir = os.Getenv("LocalAppData")
			if dir == "" {
				return "", errors.New("%LocalAppData% is not set")
			}
		case "darwin":
			// On macOS, use the same base directory structure as the config
			return GetUserConfigPath()
		default: // unix
			home, err := os.UserHomeDir()
			if err != nil {
				return "", fmt.Errorf("failed to get user home directory: %w", err)
			}
			dir = filepath.Join(append([]string{home}, unixDefault...)...)
		}
	} else if !isAbsPath(dir) {
		return "", fmt.Errorf("path in $%s is relative", variable)
	}

	return filepath.Join(dir, "dbc"), nil
}
