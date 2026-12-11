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
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/columnar-tech/dbc/internal/hostpath"
)

// cleanupLegacyPackageRegistration removes only the exact registered library
// from a receipt-less direct child directory. The directory itself is removed
// only when that exact file was its last entry.
func cleanupLegacyPackageRegistration(root string, info DriverInfo, references []string, referencesCertain bool, operations packageCleanupOperations) error {
	if info.Source != "dbc" || root == "" || !referencesCertain || !supportsPinnedCleanup() {
		return nil
	}
	root, err := hostpath.Abs(root)
	if err != nil {
		return nil
	}
	parent, err := os.OpenRoot(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open legacy package root %s: %w", root, err)
	}
	defer parent.Close()
	return cleanupLegacyPackageRegistrationAtRoot(parent, root, info, references, referencesCertain, operations)
}

func cleanupLegacyPackageRegistrationAtRoot(parent *os.Root, root string, info DriverInfo, references []string, referencesCertain bool, operations packageCleanupOperations) error {
	if !referencesCertain {
		return nil
	}
	legacy, err := inspectLegacyPackage(parent, root, info, operations)
	if err != nil {
		return nil
	}
	generation := legacy.directory
	defer generation.Close()
	sharedAbs := legacy.libraryPath
	for _, reference := range references {
		if sameFilesystemPathOrUncertain(sharedAbs, reference) {
			return nil
		}
	}
	sharedName := hostpath.Base(sharedAbs)
	generationPath := hostpath.Dir(sharedAbs)
	generationName := hostpath.Base(generationPath)
	payloadInfo := legacy.libraryInfo
	if operations.beforeRemove != nil {
		if err := operations.beforeRemove(sharedAbs); err != nil {
			return fmt.Errorf("remove legacy package payload %s: %w", sharedAbs, err)
		}
	}
	currentPayload, err := generation.Lstat(sharedName)
	if err != nil || !currentPayload.Mode().IsRegular() || !os.SameFile(payloadInfo, currentPayload) {
		return nil
	}
	if err := generation.Remove(sharedName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove legacy package payload %s: %w", sharedAbs, err)
	}

	remaining, err := readRootDirectoryEntries(generation)
	if err != nil {
		return fmt.Errorf("inspect legacy package directory %s after payload removal: %w", generationPath, err)
	}
	if len(remaining) != 0 {
		return nil
	}
	generationInfo, err := generation.Stat(".")
	if err != nil {
		return fmt.Errorf("inspect legacy package directory %s before removal: %w", generationPath, err)
	}
	if operations.beforeGenerationRemove != nil {
		operations.beforeGenerationRemove(generationPath)
	}
	if err := generation.Close(); err != nil {
		return fmt.Errorf("close legacy package directory %s before removal: %w", generationPath, err)
	}
	currentGeneration, err := parent.Lstat(generationName)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("verify legacy package directory %s before removal: %w", generationPath, err)
	}
	if !currentGeneration.IsDir() || currentGeneration.Mode()&os.ModeSymlink != 0 || !os.SameFile(generationInfo, currentGeneration) {
		return nil
	}
	if err := parent.Remove(generationName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove empty legacy package directory %s: %w", generationPath, err)
	}
	return nil
}

var errNotLegacyPackage = errors.New("the registration does not identify a receiptless legacy package")

type legacyPackage struct {
	directory   *os.Root
	libraryPath string
	libraryInfo os.FileInfo
}

// inspectLegacyPackage opens the directory and inspects the registered library
// without modifying either. The caller owns the returned directory handle.
func inspectLegacyPackage(parent *os.Root, root string, info DriverInfo, operations packageCleanupOperations) (legacyPackage, error) {
	shared := info.Driver.Shared.Get(PlatformTuple())
	if info.Source != "dbc" || validatePackageFilename(info.ID) != nil || shared == "" || hasParentTraversal(shared) {
		return legacyPackage{}, errNotLegacyPackage
	}
	root, err := hostpath.Abs(root)
	if err != nil {
		return legacyPackage{}, fmt.Errorf("resolve legacy package root: %w", err)
	}
	sharedAbs := resolvePackagePath(root, shared)
	dir := hostpath.Dir(sharedAbs)
	name := hostpath.Base(sharedAbs)
	if hasReservedTransactionAncestor(dir) ||
		name == "." || name == ".." || strings.EqualFold(name, packageInstallReceiptFilename) {
		return legacyPackage{}, errNotLegacyPackage
	}
	directChild, certain := sameResolvedFilesystemPathWithCertainty(hostpath.Dir(dir), root)
	switch {
	case !certain:
		return legacyPackage{}, errors.New("cannot verify the parent of the legacy package directory")
	case !directChild:
		return legacyPackage{}, errNotLegacyPackage
	}
	generation, err := inspectGenerationDirectory(parent, hostpath.Base(dir), root, operations)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errUnverifiedGenerationDirectory) {
		return legacyPackage{}, errNotLegacyPackage
	}
	if err != nil {
		return legacyPackage{}, fmt.Errorf("inspect legacy package directory: %w", err)
	}

	library, err := inspectLegacyLibrary(generation, name)
	if err != nil {
		_ = generation.Close()
		return legacyPackage{}, err
	}
	return legacyPackage{directory: generation, libraryPath: sharedAbs, libraryInfo: library}, nil
}

func inspectLegacyLibrary(directory *os.Root, name string) (os.FileInfo, error) {
	_, err := directory.Lstat(packageInstallReceiptFilename)
	switch {
	case err == nil:
		return nil, errNotLegacyPackage
	case !errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("inspect legacy receipt path: %w", err)
	}
	library, err := directory.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, errNotLegacyPackage
	case err != nil:
		return nil, fmt.Errorf("inspect legacy library: %w", err)
	case !library.Mode().IsRegular():
		return nil, errNotLegacyPackage
	}
	return library, nil
}
