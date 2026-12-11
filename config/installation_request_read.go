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
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc/internal/hostpath"
)

// InstallationRequestStatus says what ReadInstallationRequest found for a
// driver. The zero value means nothing was determined.
type InstallationRequestStatus int

const (
	// InstallationRequestNoRegistration: the driver has no primary
	// registration at the level.
	InstallationRequestNoRegistration InstallationRequestStatus = iota + 1
	// InstallationRequestNotOwned: the primary registration is not a
	// package that dbc installed.
	InstallationRequestNotOwned
	// InstallationRequestUnusableReceipt: the primary registration says dbc
	// installed it, but no current install receipt confirms that, for
	// example because the receipt is corrupt, belongs to another
	// generation, or the driver was installed by a dbc version without
	// install receipts.
	InstallationRequestUnusableReceipt
	// InstallationRequestMissing: the current install receipt records no
	// request.
	InstallationRequestMissing
	// InstallationRequestInvalid: the current install receipt records a
	// request that dbc cannot interpret.
	InstallationRequestInvalid
	// InstallationRequestRecorded: the current install receipt records a
	// valid request.
	InstallationRequestRecorded
)

// InstalledGeneration is an opaque snapshot of a primary registration and
// its receipt-backed package generation or verified legacy layout. Pass a
// snapshot obtained from ReadInstallationRequest to
// InstallPackageOptions.ExpectedGeneration for the same driver and target.
type InstalledGeneration struct {
	registration  DriverInfo
	directory     os.FileInfo
	receiptDigest [sha256.Size]byte
	legacy        *legacyInstallSnapshot
}

// ErrInstalledGenerationChanged indicates that InstallPackage could not
// confirm the expected registration, generation and receipt before replacing
// them. The candidate generation has not been published.
var ErrInstalledGenerationChanged = errors.New("the installed package generation changed")

// InstalledInstallationRequest is the installation request of an installed
// driver and the receipt it was read from.
type InstalledInstallationRequest struct {
	Status InstallationRequestStatus
	// RuntimeID is the runtime ID as the receipt spells it, and Version the
	// installed driver version. Both are set from InstallationRequestMissing
	// on and for legacy packages with a known version.
	RuntimeID string
	Version   *semver.Version
	// SignatureVerified is whether the signature of the installed package
	// was verified when it was installed. It says nothing about whether it
	// would verify now.
	SignatureVerified bool
	// Request is set for InstallationRequestRecorded.
	Request *InstallationRequest
	// Generation is set by ReadInstallationRequest from
	// InstallationRequestMissing on and for verified legacy packages, but
	// not by PreviewInstallationRequest.
	// It identifies the generation and receipt read under the installation
	// locks, even when the receipt's request is missing or invalid.
	Generation *InstalledGeneration
	// Err says why, for InstallationRequestUnusableReceipt and
	// InstallationRequestInvalid.
	Err error
}

// ErrInstallationRequestUnsupported is returned by ReadInstallationRequest on
// platforms where install receipts cannot be read safely.
var ErrInstallationRequestUnsupported = errors.New("reading installation requests is not supported on this platform")

// ErrInvalidRegistration marks a registration whose contents are malformed.
// It does not mark I/O failures or unsupported manifest versions.
var ErrInvalidRegistration = errors.New("invalid registration")

// ErrLegacyInstallation marks a receiptless package in the legacy layout.
// ReadInstallationRequest reports it as the reason for an unusable receipt.
var ErrLegacyInstallation = errors.New("installed in the legacy layout without a receipt")

// ReadInstallationRequest reads the installation request of runtimeID from
// the install receipt of its primary registration at cfg's level. It also
// identifies verified legacy installations without receipts. It takes the
// driver and registration namespace
// locks. It returns errors for invalid input, cancellation, and failures to
// lock or inspect the installation. A malformed primary registration returns
// an error matching ErrInvalidRegistration. Receipt and request problems are
// reported in the status. It never modifies installation state.
func ReadInstallationRequest(ctx context.Context, cfg Config, runtimeID string) (InstalledInstallationRequest, error) {
	return readInstallationRequest(ctx, cfg, runtimeID, false)
}

// PreviewInstallationRequest reads the primary installation without opening
// or creating lock files. The result may race with installation changes and
// does not carry a Generation snapshot for replacement.
func PreviewInstallationRequest(ctx context.Context, cfg Config, runtimeID string) (InstalledInstallationRequest, error) {
	return readInstallationRequest(ctx, cfg, runtimeID, true)
}

func readInstallationRequest(ctx context.Context, cfg Config, runtimeID string, preview bool) (result InstalledInstallationRequest, err error) {
	if ctx == nil {
		return InstalledInstallationRequest{}, errors.New("read context is nil")
	}
	if err := validatePackageFilename(runtimeID); err != nil {
		return InstalledInstallationRequest{}, fmt.Errorf("invalid runtime ID: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return InstalledInstallationRequest{}, err
	}
	if !supportsPinnedCleanup() {
		return InstalledInstallationRequest{}, ErrInstallationRequestUnsupported
	}
	if preview {
		location := cfg.PrimaryLocation()
		if location == "" {
			return classifyRegistrationWithoutPackage(cfg, location, runtimeID, errors.New("the install location does not exist"))
		}
		location, err := hostpath.Abs(location)
		if err != nil {
			return InstalledInstallationRequest{}, fmt.Errorf("resolve install location: %w", err)
		}
		return inspectInstallationRequest(ctx, cfg, runtimeID, location, location, true)
	}
	locks, found, err := lockInstalledPackage(ctx, cfg, runtimeID, installedPackageLockMode{})
	if err != nil {
		return InstalledInstallationRequest{}, err
	}
	if !found {
		// Without an install location there is no package of dbc, but a
		// registration kept elsewhere, such as in the Windows registry,
		// can still exist.
		return classifyRegistrationWithoutPackage(cfg, cfg.PrimaryLocation(), runtimeID, errors.New("the install location does not exist"))
	}
	defer func() {
		if releaseErr := locks.release(); releaseErr != nil {
			result, err = InstalledInstallationRequest{}, releaseErr
		}
	}()

	return inspectInstallationRequest(ctx, cfg, runtimeID, locks.location, locks.registrationLocation, false)
}

func inspectInstallationRequest(ctx context.Context, cfg Config, runtimeID, location, registrationLocation string, preview bool) (InstalledInstallationRequest, error) {
	registered, found, err := lookupPrimaryRuntimeRegistration(cfg, registrationLocation, runtimeID)
	if status, ok, err := registrationStatus(registered, found, err, runtimeID); ok || err != nil {
		return InstalledInstallationRequest{Status: status}, err
	}
	current, err := openCurrentPackageGeneration(cfg, location, runtimeID, registered)
	if err != nil {
		result := InstalledInstallationRequest{Status: InstallationRequestUnusableReceipt, Err: err}
		legacy, legacyErr := inspectLegacyInstallation(cfg, location, registered, "")
		switch {
		case legacyErr == nil:
			result.Err = ErrLegacyInstallation
			result.RuntimeID = registered.ID
			if registered.Version != nil {
				version := *registered.Version
				result.Version = &version
			}
			if !preview {
				result.Generation = &InstalledGeneration{registration: registered, legacy: &legacy}
			}
		case !errors.Is(legacyErr, errNotLegacyPackage):
			result.Err = errors.Join(err, legacyErr)
		}
		return result, ctx.Err()
	}
	defer current.close()
	// The receipt validated its driver version.
	version, err := semver.NewVersion(current.receipt.DriverVersion)
	if err != nil {
		return InstalledInstallationRequest{Status: InstallationRequestUnusableReceipt, Err: err}, nil
	}
	result := InstalledInstallationRequest{
		Status:            InstallationRequestMissing,
		RuntimeID:         current.receipt.RuntimeID,
		Version:           version,
		SignatureVerified: current.receipt.SignatureVerified,
	}
	if !preview {
		result.Generation, err = current.snapshot(registered)
		if err != nil {
			return InstalledInstallationRequest{Status: InstallationRequestUnusableReceipt, Err: err}, nil
		}
	}
	request, err := current.request()
	switch {
	case err != nil:
		result.Status, result.Err = InstallationRequestInvalid, err
	case request != nil:
		result.Status, result.Request = InstallationRequestRecorded, request
	}
	if err := ctx.Err(); err != nil {
		return InstalledInstallationRequest{}, err
	}
	return result, nil
}

// registrationStatus returns the status for a registration that is missing
// or not dbc's, false for one that says dbc installed it, and an error when
// the registration could not be read.
func registrationStatus(registered DriverInfo, found bool, err error, runtimeID string) (InstallationRequestStatus, bool, error) {
	switch {
	case errors.Is(err, errRegistrationNotRegularFile):
		return InstallationRequestNotOwned, true, nil
	case err != nil:
		return 0, false, fmt.Errorf("read the registration of %s: %w", runtimeID, err)
	case !found:
		return InstallationRequestNoRegistration, true, nil
	case !sameRuntimeID(registered.ID, runtimeID) || registered.Source != "dbc":
		return InstallationRequestNotOwned, true, nil
	}
	return 0, false, nil
}

// classifyRegistrationWithoutPackage reads the registration of runtimeID
// when no package of dbc can be at location; a registration that says dbc
// installed it has an unusable receipt for reason.
func classifyRegistrationWithoutPackage(cfg Config, location, runtimeID string, reason error) (InstalledInstallationRequest, error) {
	registered, found, err := lookupPrimaryRuntimeRegistration(cfg, location, runtimeID)
	if status, ok, err := registrationStatus(registered, found, err, runtimeID); ok || err != nil {
		return InstalledInstallationRequest{Status: status}, err
	}
	return InstalledInstallationRequest{Status: InstallationRequestUnusableReceipt, Err: reason}, nil
}

func (g *currentPackageGeneration) snapshot(registered DriverInfo) (*InstalledGeneration, error) {
	directory, err := g.generationRoot.Stat(".")
	if err != nil {
		return nil, fmt.Errorf("inspect package generation: %w", err)
	}
	return &InstalledGeneration{
		registration:  registered,
		directory:     directory,
		receiptDigest: g.receiptDigest,
	}, nil
}

// checkExpectedGeneration is called under both installation locks.
func checkExpectedGeneration(cfg Config, location, registrationLocation, runtimeID, stageDir string, expected *InstalledGeneration) error {
	if (expected.directory == nil && expected.legacy == nil) || !supportsPinnedCleanup() {
		return ErrInstalledGenerationChanged
	}
	registered, found, err := lookupPrimaryRuntimeRegistration(cfg, registrationLocation, runtimeID)
	if err != nil {
		return fmt.Errorf("%w: read primary registration: %w", ErrInstalledGenerationChanged, err)
	}
	if !found || !sameDriverRegistration(registered, expected.registration) {
		return ErrInstalledGenerationChanged
	}
	if expected.legacy != nil {
		current, err := inspectLegacyInstallation(cfg, location, registered, hostpath.Base(stageDir))
		if err != nil {
			return fmt.Errorf("%w: %w", ErrInstalledGenerationChanged, err)
		}
		if !expected.legacy.matches(current) {
			return ErrInstalledGenerationChanged
		}
		return nil
	}
	current, err := openCurrentPackageGeneration(cfg, location, runtimeID, registered)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInstalledGenerationChanged, err)
	}
	defer current.close()
	directory, err := current.generationRoot.Stat(".")
	if err != nil {
		return fmt.Errorf("%w: inspect package generation: %w", ErrInstalledGenerationChanged, err)
	}
	if current.receiptDigest != expected.receiptDigest || !os.SameFile(directory, expected.directory) {
		return ErrInstalledGenerationChanged
	}
	return nil
}

type legacyInstallSnapshot struct {
	location  string
	level     ConfigLevel
	directory os.FileInfo
	library   os.FileInfo
}

func (expected legacyInstallSnapshot) matches(current legacyInstallSnapshot) bool {
	return expected.level == current.level && sameResolvedFilesystemPath(expected.location, current.location) &&
		os.SameFile(expected.directory, current.directory) && os.SameFile(expected.library, current.library) &&
		expected.library.Size() == current.library.Size() && expected.library.ModTime().Equal(current.library.ModTime())
}

func inspectLegacyInstallation(cfg Config, location string, registered DriverInfo, ownStage string) (legacyInstallSnapshot, error) {
	parent, err := os.OpenRoot(location)
	if err != nil {
		return legacyInstallSnapshot{}, fmt.Errorf("open legacy install root: %w", err)
	}
	defer parent.Close()
	legacy, err := inspectLegacyPackage(parent, location, registered, packageCleanupOperations{})
	if err != nil {
		return legacyInstallSnapshot{}, err
	}
	defer legacy.directory.Close()

	entries, err := readRootDirectoryEntries(parent)
	if err != nil {
		return legacyInstallSnapshot{}, fmt.Errorf("check legacy installation for transaction evidence: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == ownStage || !strings.HasPrefix(strings.ToLower(name), ".dbc-package-") {
			continue
		}
		id, valid := parsePackageGenerationName(name)
		if !valid || sameRuntimeID(id, registered.ID) {
			return legacyInstallSnapshot{}, fmt.Errorf(
				"cannot confirm legacy installation with package transaction evidence at %q. "+
					"Wait for any dbc operation modifying installations in this location to finish, then retry. "+
					"If the problem persists, reinstall the driver explicitly from its intended registry at the same install level",
				hostpath.Join(location, name))
		}
	}
	directory, err := legacy.directory.Stat(".")
	if err != nil {
		return legacyInstallSnapshot{}, fmt.Errorf("inspect legacy directory identity: %w", err)
	}
	return legacyInstallSnapshot{location: location, level: cfg.Level, directory: directory, library: legacy.libraryInfo}, nil
}
