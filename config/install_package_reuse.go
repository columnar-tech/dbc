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
	"slices"
	"syscall"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc/internal/fslock"
	"github.com/columnar-tech/dbc/internal/hostpath"
)

// InstalledPackageExpectation describes the package a caller wants to reuse.
type InstalledPackageExpectation struct {
	// Version is the driver version the registration must have. Required.
	Version *semver.Version
	// ArchiveSHA256 is the lowercase hex SHA-256 (64 characters) of the archive
	// the package must have been installed from. Required by
	// CheckInstalledPackage; optional for CheckInstalledRequest.
	ArchiveSHA256 string
	// SignatureVerifier, when set, re-verifies the installed library and
	// signature before reuse using private copies from the verified generation.
	// Normally the driver lock is held; a read-only fallback instead rechecks
	// the observed installation after verification. It must not mutate drivers.
	SignatureVerifier PackageVerifier
	// LibrarySHA256, when set, is the lowercase hex SHA-256 the installed
	// driver library must have (for example a v1 lockfile checksum).
	LibrarySHA256 string
	// Request, when set, is the installation request the install receipt
	// must record, compared with InstallationRequest.Equal.
	Request *InstallationRequest
}

// CheckInstalledPackage reports whether runtimeID's current registration at
// cfg's level is a dbc-owned package generation that matches expect: the
// registration, its install receipt, the installed library bytes and the
// recorded archive digest must all agree. Any mismatch, missing, corrupt or
// legacy state yields (DriverInfo{}, false, nil) so the caller can reinstall.
// Errors are returned only for invalid input, context cancellation and lock
// failures. The check never modifies installation state and looks only at
// cfg's primary location. A signature verifier may cause a private temporary
// directory to be created for its path-based callback. On platforms without
// pinned directory handles it always reports false.
// If a lock file cannot be opened for writing due to permissions or a read-only
// filesystem, it checks an optimistic read-only snapshot instead. This is not
// exclusion against a concurrent writer; observed changes prevent reuse.
func CheckInstalledPackage(ctx context.Context, cfg Config, runtimeID string, expect InstalledPackageExpectation) (info DriverInfo, ok bool, err error) {
	if ctx == nil {
		return DriverInfo{}, false, errors.New("check context is nil")
	}
	if err := validatePackageFilename(runtimeID); err != nil {
		return DriverInfo{}, false, fmt.Errorf("invalid runtime ID: %w", err)
	}
	if expect.Version == nil {
		return DriverInfo{}, false, errors.New("expected package version is nil")
	}
	if !validArchiveSHA256(expect.ArchiveSHA256) {
		return DriverInfo{}, false, fmt.Errorf("invalid expected archive SHA-256 %q: want 64 lowercase hex characters", expect.ArchiveSHA256)
	}
	if expect.LibrarySHA256 != "" && !validArchiveSHA256(expect.LibrarySHA256) {
		return DriverInfo{}, false, fmt.Errorf("invalid expected library SHA-256 %q: want 64 lowercase hex characters", expect.LibrarySHA256)
	}
	if err := ctx.Err(); err != nil {
		return DriverInfo{}, false, err
	}
	installed, ok, err := checkInstalledPackage(ctx, cfg, runtimeID, expect)
	return installed.Info, ok, err
}

// InstalledPackage is an installed package that a check matched.
type InstalledPackage struct {
	// Info is its primary registration.
	Info DriverInfo
	// LibrarySHA256 is the lowercase hex SHA-256 of its driver library,
	// which the check confirmed.
	LibrarySHA256 string
}

// CheckInstalledRequest is CheckInstalledPackage for an install that would
// replace a driver with the package of expect.Version: it reports whether
// the current generation already is that package, installed with an equal
// expect.Request. expect.Request is required. expect.ArchiveSHA256 is
// optional, since a registry may publish no archive hash; without it, the
// version, the integrity of the installed library and, when
// expect.SignatureVerifier is set, a new verification of its signature
// decide, and the check cannot tell whether the package was installed from
// the same archive bytes. A request for a registry whose URL had user
// information or a query then never matches, since the request does not
// tell which endpoint that URL selected.
func CheckInstalledRequest(ctx context.Context, cfg Config, runtimeID string, expect InstalledPackageExpectation) (installed InstalledPackage, ok bool, err error) {
	if ctx == nil {
		return InstalledPackage{}, false, errors.New("check context is nil")
	}
	if err := validatePackageFilename(runtimeID); err != nil {
		return InstalledPackage{}, false, fmt.Errorf("invalid runtime ID: %w", err)
	}
	if expect.Version == nil {
		return InstalledPackage{}, false, errors.New("expected package version is nil")
	}
	if expect.Request == nil {
		return InstalledPackage{}, false, errors.New("expected installation request is nil")
	}
	if expect.ArchiveSHA256 != "" && !validArchiveSHA256(expect.ArchiveSHA256) {
		return InstalledPackage{}, false, fmt.Errorf("invalid expected archive SHA-256 %q: want 64 lowercase hex characters", expect.ArchiveSHA256)
	}
	if expect.LibrarySHA256 != "" && !validArchiveSHA256(expect.LibrarySHA256) {
		return InstalledPackage{}, false, fmt.Errorf("invalid expected library SHA-256 %q: want 64 lowercase hex characters", expect.LibrarySHA256)
	}
	if err := ctx.Err(); err != nil {
		return InstalledPackage{}, false, err
	}
	return checkInstalledPackage(ctx, cfg, runtimeID, expect)
}

// checkInstalledPackage applies the reuse conditions to validated input.
func checkInstalledPackage(ctx context.Context, cfg Config, runtimeID string, expect InstalledPackageExpectation) (installed InstalledPackage, matched bool, err error) {
	if !supportsPinnedCleanup() {
		return InstalledPackage{}, false, nil
	}

	locks, found, err := lockInstalledPackage(ctx, cfg, runtimeID, installedPackageLockMode{allowOptimistic: true, inaccessibleAsMissing: true})
	if err != nil || !found {
		return InstalledPackage{}, false, err
	}
	defer func() { err = errors.Join(err, locks.release()) }()
	location, registrationLocation, optimistic := locks.location, locks.registrationLocation, locks.optimistic

	registered, ok := readPrimaryRuntimeRegistration(cfg, registrationLocation, runtimeID)
	var librarySHA256 string
	if ok {
		librarySHA256, ok = installedPackageMatches(cfg, location, registrationLocation, runtimeID, registered, expect, optimistic)
	}
	if !ok {
		if err := ctx.Err(); err != nil {
			return InstalledPackage{}, false, err
		}
		return InstalledPackage{}, false, nil
	}
	if err := ctx.Err(); err != nil {
		return InstalledPackage{}, false, err
	}
	return InstalledPackage{Info: registered, LibrarySHA256: librarySHA256}, true, nil
}

// installedPackageLocks holds the driver and registration namespace locks of
// an installed package that is only read.
type installedPackageLocks struct {
	location             string
	registrationLocation string
	// optimistic is set when a lock could not be opened for writing and the
	// mode permitted reading without it.
	optimistic bool
	releases   []func() error
}

func (l *installedPackageLocks) release() error {
	var err error
	for _, release := range slices.Backward(l.releases) {
		err = errors.Join(err, release())
	}
	l.releases = nil
	return err
}

// installedPackageLockMode says how lockInstalledPackage handles what it
// cannot access.
type installedPackageLockMode struct {
	// allowOptimistic skips a lock that cannot be opened for writing due to
	// permissions or a read-only filesystem; the result is then optimistic.
	allowOptimistic bool
	// inaccessibleAsMissing treats a location that cannot be inspected like
	// one that does not exist instead of returning the error.
	inaccessibleAsMissing bool
}

// lockInstalledPackage takes the driver lock of runtimeID and the
// registration namespace lock of cfg's primary location without creating
// either location; found is false when one does not exist. The caller
// releases the locks when found.
func lockInstalledPackage(ctx context.Context, cfg Config, runtimeID string, mode installedPackageLockMode) (locks installedPackageLocks, found bool, err error) {
	location := cfg.PrimaryLocation()
	if location == "" {
		return installedPackageLocks{}, false, nil
	}
	location, err = hostpath.Abs(location)
	if err != nil {
		return installedPackageLocks{}, false, fmt.Errorf("resolve config location: %w", err)
	}
	location = hostpath.Clean(location)
	lockLocation, err := packageInstallLockLocation(cfg, location)
	if err != nil {
		return installedPackageLocks{}, false, fmt.Errorf("resolve driver install lock location: %w", err)
	}
	// Nothing can be installed if the locations do not exist; do not create
	// them just to take locks.
	for _, path := range []string{location, lockLocation} {
		if _, statErr := os.Stat(path); statErr != nil {
			if mode.inaccessibleAsMissing || errors.Is(statErr, fs.ErrNotExist) {
				return installedPackageLocks{}, false, nil
			}
			return installedPackageLocks{}, false, fmt.Errorf("inspect install location: %w", statErr)
		}
	}

	locks.location = location
	defer func() {
		if err != nil {
			err = errors.Join(err, locks.release())
		}
	}()
	lock, err := acquireDriverInstallLockWith(ctx, lockLocation, runtimeID, 10*time.Second)
	if err != nil {
		if !mode.allowOptimistic || !readOnlyLockOpenError(err) {
			return locks, false, fmt.Errorf("acquire driver install lock: %w", err)
		}
		locks.optimistic = true
	} else {
		locks.releases = append(locks.releases, lock.release)
	}
	namespacePath, registrationLocation, err := registrationNamespaceLockPath(cfg, lockLocation)
	if err != nil {
		return locks, false, err
	}
	locks.registrationLocation = registrationLocation
	if !locks.optimistic {
		namespaceLock, lockErr := acquireDriverInstallLock(ctx, namespacePath, 10*time.Second)
		if lockErr != nil {
			if !mode.allowOptimistic || !readOnlyLockOpenError(lockErr) {
				return locks, false, fmt.Errorf("acquire registration namespace lock: %w", lockErr)
			}
			locks.optimistic = true
		} else {
			locks.releases = append(locks.releases, namespaceLock.release)
		}
	}
	if err := ctx.Err(); err != nil {
		return locks, false, err
	}
	return locks, true, nil
}

// Only failure to open a writable lock permits optimistic reuse. Contention,
// cancellation, and lock-path validation failures retain their normal errors.
func readOnlyLockOpenError(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, fslock.ErrLockContended) {
		return false
	}
	var pathErr *os.PathError
	return errors.As(err, &pathErr) && pathErr.Op == "open" &&
		(errors.Is(pathErr, fs.ErrPermission) || errors.Is(pathErr, syscall.EROFS))
}

// installedPackageMatches applies the strict reuse conditions to a
// registration read under the driver and namespace locks.
func installedPackageMatches(cfg Config, root, registrationLocation, runtimeID string, registered DriverInfo, expect InstalledPackageExpectation, optimistic bool) (librarySHA256 string, ok bool) {
	if !sameRuntimeID(registered.ID, runtimeID) || registered.Source != "dbc" || !sameVersion(registered.Version, expect.Version) {
		return "", false
	}
	current, err := openCurrentPackageGeneration(cfg, root, runtimeID, registered)
	if err != nil {
		return "", false
	}
	defer current.close()
	rootHandle, generationRoot, generation, receipt := current.root, current.generationRoot, current.name, current.receipt
	if expect.Request != nil {
		recorded, err := current.request()
		if err != nil || recorded == nil || !recorded.Equal(*expect.Request) {
			return "", false
		}
		// A request does not keep the user information or query of a
		// registry URL, which can select another endpoint, so equal requests
		// may name different registries. Only the archive hash then shows
		// that the package is the same.
		if expect.ArchiveSHA256 == "" && recorded.Source != nil && recorded.Source.URLHadUserinfoOrQuery {
			return "", false
		}
	}
	// An empty expectation is allowed only through CheckInstalledRequest.
	if expect.ArchiveSHA256 != "" && receipt.ArchiveSHA256 != expect.ArchiveSHA256 {
		return "", false
	}
	if expect.SignatureVerifier != nil && !receipt.SignatureVerified {
		return "", false
	}
	if expect.LibrarySHA256 != "" && receipt.OwnedLibrarySHA256 != expect.LibrarySHA256 {
		return "", false
	}
	// The integrity check tolerates a removed library for cleanup; reuse needs
	// the registered library to be present.
	if _, err := generationRoot.Lstat(receipt.OwnedLibraryFilename); err != nil {
		return "", false
	}
	if verifyPackageOwnedLibraryIntegrityAtRoot(generationRoot, receipt, nil) != nil {
		return "", false
	}
	if expect.SignatureVerifier != nil {
		if receipt.SignatureFilename == "" || validatePackageFilename(receipt.SignatureFilename) != nil || receipt.SignatureFilename == receipt.OwnedLibraryFilename {
			return "", false
		}
		if !verifyInstalledPackageSignature(generationRoot, receipt, registered, expect.SignatureVerifier, optimistic) {
			return "", false
		}
	}
	if optimistic {
		// The handles pin the observed directories, not the runtime paths. A
		// writer may have replaced the registration or unlinked the generation
		// while the private signature copy was being checked.
		openedRoot, rootErr := rootHandle.Stat(".")
		currentRoot, currentRootErr := os.Stat(root)
		openedGeneration, generationErr := generationRoot.Stat(".")
		currentGeneration, currentGenerationErr := rootHandle.Lstat(generation)
		if rootErr != nil || currentRootErr != nil || !os.SameFile(openedRoot, currentRoot) ||
			generationErr != nil || currentGenerationErr != nil || !currentGeneration.IsDir() ||
			!os.SameFile(openedGeneration, currentGeneration) {
			return "", false
		}
		currentReceipt, ok := readPackageInstallReceiptAtRoot(generationRoot, generation)
		if !ok || currentReceipt != receipt {
			return "", false
		}
		library, ok := openVerifiedGenerationFile(generationRoot, receipt.OwnedLibraryFilename)
		if !ok {
			return "", false
		}
		digest, hashErr := hashSHA256(library)
		closeErr := library.Close()
		if hashErr != nil || closeErr != nil || hex.EncodeToString(digest) != receipt.OwnedLibrarySHA256 {
			return "", false
		}
		currentRegistration, ok := readPrimaryRuntimeRegistration(cfg, registrationLocation, runtimeID)
		if !ok || !sameDriverRegistration(registered, currentRegistration) ||
			!receiptMatchesRegistration(cfg, root, hostpath.Join(root, generation), receipt, currentRegistration) {
			return "", false
		}
	}
	return receipt.OwnedLibrarySHA256, true
}

// currentPackageGeneration is the dbc-owned generation that a primary
// registration points to, with the receipt read through its pinned handle.
type currentPackageGeneration struct {
	root           *os.Root
	generationRoot *os.Root
	name           string
	receipt        packageInstallReceipt
	receiptDigest  [sha256.Size]byte
}

func (g *currentPackageGeneration) close() {
	_ = g.generationRoot.Close()
	_ = g.root.Close()
}

// request returns the installation request of the receipt, nil when it has
// none, or why it cannot be interpreted.
func (g *currentPackageGeneration) request() (*InstallationRequest, error) {
	if g.receipt.InstallationRequest == "" {
		return nil, nil
	}
	request, err := decodeInstallationRequest(g.receipt.InstallationRequest)
	if err != nil {
		return nil, err
	}
	return &request, nil
}

// openCurrentPackageGeneration opens the generation under root that
// registered, the primary registration of runtimeID, points to, and checks
// that its receipt is for this runtime ID, platform and registration scope
// and matches the registration. The error says why it is not such a
// generation. Callers hold the driver and namespace locks or recheck what
// they observed.
func openCurrentPackageGeneration(cfg Config, root, runtimeID string, registered DriverInfo) (*currentPackageGeneration, error) {
	scope, err := packageRegistrationScopeForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("resolve package registration scope: %w", err)
	}
	shared := registered.Driver.Shared.Get(PlatformTuple())
	if shared == "" || hasParentTraversal(shared) {
		return nil, errors.New("the registration has no usable library path for this platform")
	}
	// The generation is the directory holding the registered library. It must
	// be a direct child of the root; receiptMatchesRegistration below confirms
	// that the registered path really is that generation's owned library.
	generation := hostpath.Base(hostpath.Dir(resolvePackagePath(root, shared)))
	rootHandle, err := os.OpenRoot(root)
	if err != nil {
		return nil, fmt.Errorf("open install location: %w", err)
	}
	generationRoot, ok := openVerifiedGeneration(rootHandle, generation, root, packageCleanupOperations{})
	if !ok {
		_ = rootHandle.Close()
		return nil, errors.New("the registered library is not in a package generation of the install location")
	}
	current := &currentPackageGeneration{root: rootHandle, generationRoot: generationRoot, name: generation}
	receipt, receiptData, ok := readPackageInstallReceiptWithBytes(generationRoot, generation)
	if !ok {
		current.close()
		return nil, errors.New("the package generation has no valid install receipt")
	}
	if !sameRuntimeID(receipt.RuntimeID, runtimeID) || receipt.Platform != PlatformTuple() || receipt.RegistrationScope != scope {
		current.close()
		return nil, errors.New("the install receipt is for another driver, platform or registration scope")
	}
	if !receiptMatchesRegistration(cfg, root, hostpath.Join(root, generation), receipt, registered) {
		current.close()
		return nil, errors.New("the install receipt does not match the registration")
	}
	// The receipt's version is what callers read, so it must be the
	// registered one, build metadata included.
	if registered.Version == nil || receipt.DriverVersion != registered.Version.String() {
		current.close()
		return nil, errors.New("the install receipt is for another version than the registration")
	}
	current.receipt = receipt
	current.receiptDigest = sha256.Sum256(receiptData)
	return current, nil
}

// verifyInstalledPackageSignature copies files opened relative to the pinned
// generation into a private directory before calling the path-based verifier.
// In optimistic mode the original signature is checked again after the callback
// and the caller rechecks the library and its registration. Otherwise the
// driver and namespace locks are held.
func verifyInstalledPackageSignature(generation *os.Root, receipt packageInstallReceipt, registered DriverInfo, verifier PackageVerifier, optimistic bool) bool {
	tempDir, err := os.MkdirTemp("", "dbc-package-verify-")
	if err != nil {
		return false
	}
	defer os.RemoveAll(tempDir)
	files := []string{receipt.OwnedLibraryFilename, receipt.SignatureFilename}
	var signatureDigest []byte
	for index, name := range files {
		digest, ok := copyVerifiedGenerationFile(generation, name, hostpath.Join(tempDir, name))
		if !ok {
			return false
		}
		if index == 0 && hex.EncodeToString(digest) != receipt.OwnedLibrarySHA256 {
			return false
		}
		if index == 1 {
			signatureDigest = digest
		}
	}
	manifest := Manifest{DriverInfo: registered}
	manifest.Files.Driver = receipt.OwnedLibraryFilename
	manifest.Files.Signature = receipt.SignatureFilename
	manifest.Driver.Shared = driverMap{}
	manifest.Driver.Shared.Set(PlatformTuple(), hostpath.Join(tempDir, receipt.OwnedLibraryFilename))
	manifest.FilePath = hostpath.Join(tempDir, receipt.OwnedLibraryFilename)
	if verifier(tempDir, manifest) != nil {
		return false
	}
	if optimistic {
		f, ok := openVerifiedGenerationFile(generation, receipt.SignatureFilename)
		if !ok {
			return false
		}
		digest, hashErr := hashSHA256(f)
		closeErr := f.Close()
		if hashErr != nil || closeErr != nil || !bytes.Equal(digest, signatureDigest) {
			return false
		}
	}
	return true
}

func copyVerifiedGenerationFile(generation *os.Root, name, destination string) ([]byte, bool) {
	source, ok := openVerifiedGenerationFile(generation, name)
	if !ok {
		return nil, false
	}
	target, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		_ = source.Close()
		return nil, false
	}
	hash := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(target, hash), source)
	closeTargetErr := target.Close()
	closeSourceErr := source.Close()
	if copyErr != nil || closeTargetErr != nil || closeSourceErr != nil {
		return nil, false
	}
	return hash.Sum(nil), true
}

func openVerifiedGenerationFile(generation *os.Root, name string) (*os.File, bool) {
	info, err := generation.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	source, err := generation.Open(name)
	if err != nil {
		return nil, false
	}
	openedInfo, statErr := source.Stat()
	if statErr != nil || !openedInfo.Mode().IsRegular() || !os.SameFile(info, openedInfo) {
		_ = source.Close()
		return nil, false
	}
	return source, true
}
