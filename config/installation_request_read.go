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
	"errors"
	"fmt"

	"github.com/Masterminds/semver/v3"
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

// InstalledInstallationRequest is the installation request of an installed
// driver and the receipt it was read from.
type InstalledInstallationRequest struct {
	Status InstallationRequestStatus
	// RuntimeID is the runtime ID as the receipt spells it, and Version the
	// installed driver version. Both are set from InstallationRequestMissing
	// on.
	RuntimeID string
	Version   *semver.Version
	// SignatureVerified is whether the signature of the installed package
	// was verified when it was installed. It says nothing about whether it
	// would verify now.
	SignatureVerified bool
	// Request is set for InstallationRequestRecorded.
	Request *InstallationRequest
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

// ReadInstallationRequest reads the installation request of runtimeID from
// the install receipt of the generation that its primary registration at
// cfg's level points to. It takes the driver and registration namespace
// locks. It returns errors for invalid input, cancellation, and failures to
// lock or inspect the installation. A malformed primary registration returns
// an error matching ErrInvalidRegistration. Receipt and request problems are
// reported in the status. It never modifies installation state.
func ReadInstallationRequest(ctx context.Context, cfg Config, runtimeID string) (result InstalledInstallationRequest, err error) {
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

	registered, found, err := lookupPrimaryRuntimeRegistration(cfg, locks.registrationLocation, runtimeID)
	if status, ok, err := registrationStatus(registered, found, err, runtimeID); ok || err != nil {
		return InstalledInstallationRequest{Status: status}, err
	}
	current, err := openCurrentPackageGeneration(cfg, locks.location, runtimeID, registered)
	if err != nil {
		return InstalledInstallationRequest{Status: InstallationRequestUnusableReceipt, Err: err}, nil
	}
	defer current.close()
	// The receipt validated its driver version.
	version, err := semver.NewVersion(current.receipt.DriverVersion)
	if err != nil {
		return InstalledInstallationRequest{Status: InstallationRequestUnusableReceipt, Err: err}, nil
	}
	result = InstalledInstallationRequest{
		Status:            InstallationRequestMissing,
		RuntimeID:         current.receipt.RuntimeID,
		Version:           version,
		SignatureVerified: current.receipt.SignatureVerified,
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
