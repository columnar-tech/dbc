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

package config

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/columnar-tech/dbc/internal/hostpath"
	"github.com/pelletier/go-toml/v2"
)

func fileRegistrationNamespaceIdentity(path string, windows bool) string {
	if windows {
		path = strings.ToLower(path)
	}
	return "file:" + path
}

func fileRegistrationNamespaceLockSpec(location string) (identity, lockDirectory, registrationLocation string, err error) {
	if location == "" {
		return "", "", "", errors.New("registration namespace location is empty")
	}
	absolute, err := hostpath.Abs(location)
	if err != nil {
		return "", "", "", fmt.Errorf("resolve registration namespace location: %w", err)
	}
	resolved, err := hostpath.EvalSymlinks(hostpath.Clean(absolute))
	if err != nil {
		return "", "", "", fmt.Errorf("resolve registration namespace symlinks: %w", err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", "", "", fmt.Errorf("inspect registration namespace: %w", err)
	}
	if !info.IsDir() {
		return "", "", "", fmt.Errorf("registration namespace %s is not a directory", resolved)
	}
	resolved = hostpath.Clean(resolved)
	return fileRegistrationNamespaceIdentity(resolved, hostpath.IsWindows()), resolved, resolved, nil
}

func registrationNamespaceLockFilename(identity string) string {
	if strings.HasPrefix(identity, "registry-") {
		key := sha256.Sum256([]byte(identity))
		return ".dbc.namespace." + hex.EncodeToString(key[:]) + ".lock"
	}
	return ".dbc.namespace.lock"
}

// acquireRegistrationNamespaceLock is always called after the driver lock.
// The lock directory and identity are platform-specific because Windows
// registry scopes share registrations independently of package payload roots.
func acquireRegistrationNamespaceLock(ctx context.Context, cfg Config, location string, timeout time.Duration) (*driverInstallLock, string, error) {
	lockPath, registrationLocation, err := registrationNamespaceLockPath(cfg, location)
	if err != nil {
		return nil, "", err
	}
	lock, err := acquireDriverInstallLock(ctx, lockPath, timeout)
	if err != nil {
		return nil, "", fmt.Errorf("acquire registration namespace lock: %w", err)
	}
	return lock, registrationLocation, nil
}

// registrationNamespaceLockPath resolves the namespace without opening a
// writable lock file, so read-only reuse can observe the same registration.
func registrationNamespaceLockPath(cfg Config, location string) (lockPath, registrationLocation string, err error) {
	identity, lockDirectory, registrationLocation, err := registrationNamespaceLockSpec(cfg, location)
	if err != nil {
		return "", "", err
	}
	canonicalDirectory, err := hostpath.Abs(lockDirectory)
	if err != nil {
		return "", "", fmt.Errorf("resolve registration namespace lock directory: %w", err)
	}
	canonicalDirectory = hostpath.Clean(canonicalDirectory)
	if identity == "" {
		return "", "", errors.New("registration namespace identity is empty")
	}
	// The root-local fixed name lets the filesystem resolve case and Unicode
	// aliases according to its own identity rules.
	return hostpath.Join(canonicalDirectory, registrationNamespaceLockFilename(identity)), registrationLocation, nil
}

// collectFileRegistrationSharedMaps returns complete=false if any registration
// cannot be read with confidence. Callers must skip package cleanup in that
// case while continuing the requested registration mutation.
func collectFileRegistrationSharedMaps(location, excludedID string) ([]driverMap, bool, error) {
	return collectFileRegistrationSharedMapsExcluding(location, "", excludedID)
}

func collectFileRegistrationSharedMapsExcluding(location, excludedRoot, excludedID string) ([]driverMap, bool, error) {
	entries, err := readDirectoryEntries(location)
	if errors.Is(err, os.ErrNotExist) {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read registration namespace %s: %w", location, err)
	}
	var shared []driverMap
	for _, entry := range entries {
		name := entry.Name()
		extension := filepath.Ext(name)
		if !strings.EqualFold(extension, ".toml") {
			continue
		}
		id := strings.TrimSuffix(name, extension)
		if sameRuntimeID(id, excludedID) && (excludedRoot == "" || sameResolvedFilesystemPath(location, excludedRoot)) {
			continue
		}
		path := hostpath.Join(location, name)
		manifest, err := readRegistrationManifest(path, id)
		if err != nil {
			return nil, false, err
		}
		resolvedShared, err := sharedPathsFromRegistrationRoot(location, manifest.Driver.Shared)
		if err != nil {
			return nil, false, fmt.Errorf("resolve shared paths in registration %s: %w", path, err)
		}
		shared = append(shared, resolvedShared)
	}
	return shared, true, nil
}

func collectRegistrationSharedMaps(cfg Config, registrationLocation, excludedID string) ([]driverMap, bool, error) {
	return collectRegistrationSharedMapsExcluding(cfg, registrationLocation, "", excludedID)
}

func collectRegistrationSharedMapsExcluding(cfg Config, registrationLocation, excludedRoot, excludedID string) ([]driverMap, bool, error) {
	if cfg.Level != ConfigEnv {
		return collectScopedRegistrationSharedMaps(cfg, registrationLocation, excludedID)
	}

	// ConfigEnv can select a registration from any configured root. Scan them
	// read-only without secondary locks; a missing root is empty and any other
	// incomplete scan makes the reference set uncertain. This is not a consistent
	// snapshot, so a concurrent reference in a secondary root can race cleanup.
	roots := configuredRegistrationRoots(cfg.Location, registrationLocation)
	var shared []driverMap
	for _, root := range roots {
		info, err := os.Stat(root)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, false, fmt.Errorf("inspect registration root %s: %w", root, err)
		}
		if !info.IsDir() {
			return nil, false, fmt.Errorf("inspect registration root %s: not a directory", root)
		}
		maps, certain, err := collectFileRegistrationSharedMapsExcluding(root, excludedRoot, excludedID)
		if err != nil || !certain {
			return nil, false, err
		}
		shared = append(shared, maps...)
	}
	return shared, true, nil
}

func configuredRegistrationRoots(configured, registrationLocation string) []string {
	var roots []string
	seen := make(map[string]struct{})
	for _, candidate := range append(splitConfigList(configured), registrationLocation) {
		if candidate == "" {
			continue
		}
		canonical, err := hostpath.Abs(hostpath.Clean(candidate))
		if err != nil {
			canonical = hostpath.Clean(candidate)
		}
		if resolved, err := hostpath.EvalSymlinks(canonical); err == nil {
			canonical = hostpath.Clean(resolved)
		}
		if hostpath.IsWindows() {
			canonical = strings.ToLower(canonical)
		}
		if _, ok := seen[canonical]; ok {
			continue
		}
		seen[canonical] = struct{}{}
		roots = append(roots, candidate)
	}
	return roots
}

func sharedPathsFromRegistrationRoot(root string, shared driverMap) (driverMap, error) {
	resolved := driverMap{defaultPath: shared.defaultPath}
	if resolved.defaultPath != "" {
		path, err := resolveRegistrationSharedPath(root, resolved.defaultPath)
		if err != nil {
			return driverMap{}, err
		}
		resolved.defaultPath = path
	}
	if len(shared.platformMap) > 0 {
		resolved.platformMap = make(map[string]string, len(shared.platformMap))
		for platform, sharedPath := range shared.platformMap {
			path, err := resolveRegistrationSharedPath(root, sharedPath)
			if err != nil {
				return driverMap{}, err
			}
			resolved.platformMap[platform] = path
		}
	}
	return resolved, nil
}

func resolveRegistrationSharedPath(root, sharedPath string) (string, error) {
	if sharedPath == "" {
		return "", nil
	}
	if hasParentTraversal(sharedPath) {
		return "", errors.New("shared path contains parent traversal")
	}
	if !hostpath.IsAbs(sharedPath) {
		sharedPath = hostpath.Join(root, sharedPath)
	}
	resolved, err := hostpath.Abs(hostpath.Clean(sharedPath))
	if err != nil {
		return "", err
	}
	return resolved, nil
}

// readRegistrationManifest reads a regular manifest file and verifies that it
// is the file that was inspected and that its ID matches id.
// errRegistrationNotRegularFile marks a registration path that exists but is
// not a regular file, such as the symlink dbc creates in the parent directory
// of an install location for older driver managers. dbc never owns one.
var errRegistrationNotRegularFile = errors.New("registration is not a regular file")

func readRegistrationManifest(path, id string) (Manifest, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		if err == nil {
			err = errRegistrationNotRegularFile
		}
		return Manifest{}, fmt.Errorf("inspect registration %s: %w", path, err)
	}
	file, err := os.Open(path)
	if err != nil {
		return Manifest{}, fmt.Errorf("open registration %s: %w", path, err)
	}
	openedInfo, statErr := file.Stat()
	if statErr != nil || !openedInfo.Mode().IsRegular() || !os.SameFile(info, openedInfo) {
		closeErr := file.Close()
		if statErr == nil {
			statErr = errors.New("registration changed while being read")
		}
		return Manifest{}, errors.Join(fmt.Errorf("verify registration %s: %w", path, statErr), closeErr)
	}
	data, readErr := io.ReadAll(file)
	if err := errors.Join(readErr, file.Close()); err != nil {
		return Manifest{}, fmt.Errorf("read registration %s: %w", path, err)
	}

	manifest, err := decodeManifest(bytes.NewReader(data), id, true)
	if err != nil {
		// A newer manifest can fail decoding into the current schema before
		// decodeManifest reaches its version check.
		var header struct {
			ManifestVersion int64 `toml:"manifest_version"`
		}
		if toml.Unmarshal(data, &header) == nil && header.ManifestVersion > currentManifestVersion {
			return Manifest{}, fmt.Errorf("decode registration %s: manifest version %d is unsupported, only %d and lower are supported by this version of dbc",
				path, header.ManifestVersion, currentManifestVersion)
		}
		return Manifest{}, fmt.Errorf("decode registration %s: %w: %w", path, ErrInvalidRegistration, err)
	}
	if manifest.ID != id {
		return Manifest{}, fmt.Errorf("decode registration %s: %w: registration identity does not match its filename", path, ErrInvalidRegistration)
	}
	return manifest, nil
}

func readFileRuntimeRegistration(location, runtimeID string) (DriverInfo, bool) {
	info, found, err := lookupFileRuntimeRegistration(location, runtimeID)
	return info, found && err == nil
}

// lookupFileRuntimeRegistration reads the registration of runtimeID in
// location. found is false, without an error, only when it does not exist,
// as with an empty location, which must not stand for the current
// directory.
func lookupFileRuntimeRegistration(location, runtimeID string) (info DriverInfo, found bool, err error) {
	if err := validatePackageFilename(runtimeID); err != nil {
		return DriverInfo{}, false, fmt.Errorf("invalid runtime ID: %w", err)
	}
	if location == "" {
		return DriverInfo{}, false, nil
	}
	manifest, err := readRegistrationManifest(hostpath.Join(location, runtimeID+".toml"), runtimeID)
	if errors.Is(err, fs.ErrNotExist) {
		return DriverInfo{}, false, nil
	}
	if err != nil {
		return DriverInfo{}, false, err
	}
	manifest.FilePath = location
	return manifest.DriverInfo, true, nil
}

// PrimaryRegistrationIDs lists the registration names at cfg's primary
// target without decoding their contents. Broken registrations are included
// so callers can report why they cannot use them.
func PrimaryRegistrationIDs(cfg Config) ([]string, error) {
	return primaryRegistrationIDs(cfg)
}

func fileRegistrationIDs(location string) ([]string, error) {
	if location == "" {
		return nil, nil
	}
	entries, err := readDirectoryEntries(location)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list registrations: %w", err)
	}
	var ids []string
	for _, entry := range entries {
		if id, ok := strings.CutSuffix(entry.Name(), ".toml"); ok && !entry.IsDir() {
			ids = append(ids, id)
		}
	}
	return ids, nil
}
