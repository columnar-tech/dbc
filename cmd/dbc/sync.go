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

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/config"
	"github.com/columnar-tech/dbc/internal/fslock"
	"github.com/columnar-tech/dbc/internal/jsonschema"
	"github.com/columnar-tech/dbc/internal/registryurl"
	"github.com/columnar-tech/dbc/internal/resolution"
)

type SyncCmd struct {
	Path               string             `arg:"-p" placeholder:"FILE" default:"./dbc.toml" help:"Driver list to sync from"`
	Level              config.ConfigLevel `arg:"-l" help:"Config level to install to (user, system)"`
	Locked             bool               `arg:"--locked" help:"Install exactly what the lock file records, without updating it; fail if it does not match the driver list"`
	Upgrade            bool               `arg:"--upgrade" help:"Resolve all drivers without preferring their locked versions"`
	UpgradeDriver      lockDriverNames    `arg:"--upgrade-driver" placeholder:"NAME" help:"Resolve this driver without preferring its locked version (repeatable)"`
	Json               bool               `arg:"--json" help:"Print output as JSON instead of plaintext"`
	JsonStreamProgress bool               `arg:"--json-stream-progress" help:"Stream progress events as JSON lines (implies --json)"`

	SkipPackageSignatureCheck bool `arg:"--skip-package-signature-check" help:"Skip package signature verification. Archive hash and locked signer checks still apply"`
	// NoVerify is the deprecated former name of --skip-package-signature-check.
	NoVerify bool `arg:"--no-verify,hidden"`
}

func (c SyncCmd) newModel(base baseModel) syncModel {
	ctx, cancel := context.WithCancel(context.Background())
	projectLock := &syncProjectLock{}
	// Cancellation requests release, but an active worker owns the lock until
	// it has finished all writes and cleanup. This also covers idle handoffs.
	context.AfterFunc(ctx, projectLock.release)
	return syncModel{
		baseModel:          base,
		Path:               c.Path,
		cfg:                getConfig(c.Level),
		skipSignature:      c.SkipPackageSignatureCheck || c.NoVerify,
		Locked:             c.Locked,
		update:             lockUpdate{all: c.Upgrade, drivers: c.UpgradeDriver},
		jsonOutput:         c.Json || c.JsonStreamProgress,
		jsonStreamProgress: c.JsonStreamProgress,
		ctx:                ctx,
		cancel:             cancel,
		projectLock:        projectLock,
		lockWrite:          &lockWriteState{},
		installPackage:     config.InstallPackage,
	}
}

func (c SyncCmd) GetModelCustom(baseModel baseModel) tea.Model {
	return c.newModel(baseModel)
}

func (c SyncCmd) GetModel() tea.Model {
	warnNoVerifyDeprecated(os.Stderr, c.NoVerify)
	return c.newModel(defaultBaseModel())
}

func (syncModel) NeedsRenderer() {}

func (s syncModel) IsJSONMode() bool { return s.jsonOutput }

func (s syncModel) WithJSONWriter(w io.Writer) tea.Model {
	s.jsonOut = w
	return s
}

func (s syncModel) emitJSON(kind string, payload any) {
	out := s.jsonOut
	if out == nil {
		out = os.Stdout
	}
	fmt.Fprintln(out, marshalEnvelope(kind, payload))
}

func (s syncModel) FinalOutput() string {
	if s.status != 0 {
		return s.jsonErrorOutput // empty string for non-JSON errors
	}
	if !s.jsonOutput {
		return ""
	}
	installed := s.newlyInstalled
	if installed == nil {
		installed = []jsonschema.SyncedDriver{}
	}
	skipped := s.skippedDrivers
	if skipped == nil {
		skipped = []jsonschema.SyncedDriver{}
	}
	return marshalEnvelope("sync.status", jsonschema.SyncStatus{
		Installed: installed,
		Skipped:   skipped,
		Errors:    []jsonschema.SyncError{},
	})
}

type syncModel struct {
	baseModel

	// path to driver list
	Path          string
	skipSignature bool
	// Locked installs from the lock file without fetching an index or
	// writing the lock file; see driverListResolution.locked.
	Locked bool
	cfg    config.Config
	update lockUpdate

	jsonOutput         bool
	jsonStreamProgress bool

	// the drivers to install or skip, in installation order
	installItems []syncItem
	// the index of the next driver to install in installItems
	index int

	spinner       spinner.Model
	progress      progress.Model
	width, height int

	done bool
	// installFailed is set when an install worker reports an error.
	installFailed bool

	// ctx is canceled when the user quits. Workers retain their temporary files
	// and the project lock until they return; cancellation does not interrupt
	// a blocking call or release a lock while that call may still write.
	ctx            context.Context
	cancel         context.CancelFunc
	projectLock    *syncProjectLock
	lockWrite      *lockWriteState
	installPackage func(context.Context, config.Config, string, *os.File, config.InstallPackageOptions) (config.Manifest, error)

	// jsonErrorOutput is the JSON error envelope to emit via FinalOutput
	jsonErrorOutput string

	// skippedDrivers tracks already-installed drivers for JSON output
	skippedDrivers []jsonschema.SyncedDriver
	// newlyInstalled tracks freshly installed drivers for JSON output
	newlyInstalled []jsonschema.SyncedDriver

	jsonOut io.Writer
}

// syncProjectLock is shared by model copies and workers. A release request
// prevents new work, but defers unlocking until every active worker returns.
type syncProjectLock struct {
	mu      sync.Mutex
	lock    *fslock.Lock
	closed  bool
	workers int
}

func (p *syncProjectLock) begin() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	p.workers++
	return true
}

func (p *syncProjectLock) end() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.workers--
	p.releaseIfIdle()
}

func (p *syncProjectLock) hold(lock fslock.Lock) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		_ = lock.Release()
		return false
	}
	p.lock = &lock
	return true
}

func (p *syncProjectLock) release() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	p.releaseIfIdle()
}

// releaseIfIdle is called with mu held. In particular, cancellation cannot
// release the lock while an uninterruptible install is still publishing.
func (p *syncProjectLock) releaseIfIdle() {
	if p.closed && p.workers == 0 && p.lock != nil {
		_ = p.lock.Release()
		p.lock = nil
	}
}

// lockWriteState records whether sync saved the lock file. It is shared by
// model copies and the preparing worker. After finish, the lock file is no
// longer written, so the answer of finish is final even if the program stopped
// while the worker was still preparing.
type lockWriteState struct {
	mu       sync.Mutex
	finished bool
	written  bool
}

// write runs fn unless finish was called. A nil state only runs fn.
func (l *lockWriteState) write(fn func() error) error {
	if l == nil {
		return fn()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.finished {
		return context.Canceled
	}
	if err := fn(); err != nil {
		return err
	}
	l.written = true
	return nil
}

// finish stops further writes, waits for one in progress and reports whether
// the lock file was written.
func (l *lockWriteState) finish() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.finished = true
	return l.written
}

// ExitWarning tells the user when the lock file is ahead of the installed
// drivers because sync saved it but did not finish installing.
//
// Call it only after the program has stopped: it waits for a lock file write
// in progress and then blocks any later write: if sync then tries to save the
// lock file, the write fails with context.Canceled.
func (s syncModel) ExitWarning() string {
	if s.lockWrite == nil || !s.lockWrite.finish() || s.done {
		return ""
	}
	if s.installFailed {
		return "warning: the lock file has been saved, but installation did not complete. Fix the error and rerun dbc sync."
	}
	return "warning: the lock file has been saved, but installation may be incomplete. Rerun dbc sync to finish."
}

func (s syncModel) Init() tea.Cmd {
	return func() tea.Msg {
		items, warnings, err := s.prepareWithWarnings()
		return syncPreparedMsg{items: items, warnings: warnings, err: err}
	}
}

type syncInstallFailedMsg struct{ err error }

type syncPreparedMsg struct {
	items    []syncItem
	warnings []string
	err      error
}

func loadDriverList(path string) (DriversList, error) {
	list, err := openAndDecodeDriverList(path)
	if err != nil {
		return DriversList{}, err
	}
	if len(list.Drivers) == 0 {
		return DriversList{}, fmt.Errorf("no drivers found in driver list `%s`", path)
	}
	return list, nil
}

// syncItem is a driver of the driver list that is ready to be installed or
// that is already installed as locked.
type syncItem struct {
	Name    string
	Package dbc.PkgInfo
	// LibrarySHA256 is the library digest a v1 lock file requires, or empty.
	LibrarySHA256 string
	// Installed is set when the driver is already installed as locked.
	Installed *config.DriverInfo
	// File is the downloaded archive; nil for installed drivers.
	File *os.File
	// Signer is the key the lock pins for the driver; the package signature is
	// verified with it.
	Signer packageSigner
	// Notices are the registry's notices about a driver resolved anew.
	Notices []jsonschema.Notice
}

// libraryChecksumError reports an archive whose driver library differs from
// the checksum recorded by a v1 lock file.
type libraryChecksumError struct {
	Driver, Expected, Actual string
}

func (e *libraryChecksumError) Error() string {
	return fmt.Sprintf("checksum mismatch for driver %s: the lock file records %s but the package contains %s",
		e.Driver, e.Expected, e.Actual)
}

// archiveSizeMismatchError reports an archive whose bytes do not match the
// optional size recorded in the lockfile.
type archiveSizeMismatchError struct {
	Driver           string
	Expected, Actual int64
}

func (e *archiveSizeMismatchError) Error() string {
	return fmt.Sprintf("driver %s: archive size mismatch: expected %d bytes, got %d", e.Driver, e.Expected, e.Actual)
}

// jsonErrorCode returns the error code of a JSON error envelope: checksum_failed
// when an archive does not match the hash, size or library checksum pinned for
// it, and fallback otherwise.
func jsonErrorCode(err error, fallback string) string {
	var archiveErr *config.ArchiveHashMismatchError
	var libraryErr *libraryChecksumError
	var sizeErr *archiveSizeMismatchError
	if errors.As(err, &archiveErr) || errors.As(err, &libraryErr) || errors.As(err, &sizeErr) {
		return "checksum_failed"
	}
	return fallback
}

// syncErrorPayload returns the payload of the JSON error envelope of dbc
// sync for err, whose text must already be redacted. A failed check of dbc
// sync --locked also lists its problems, each redacted on its own, since err
// unwraps to the unredacted check.
func syncErrorPayload(err error) any {
	if lockedErr, ok := errors.AsType[*lockedSyncError](err); ok {
		return jsonschema.LockValidationErrorResponse{
			ErrorResponse: jsonschema.ErrorResponse{Code: "lock_validation_failed", Message: err.Error()},
			Mismatches:    redactItems(lockedErr.mismatches),
			Trust:         redactItems(lockedErr.trust),
		}
	}
	return jsonschema.ErrorResponse{Code: jsonErrorCode(err, "sync_failed"), Message: err.Error()}
}

// redactItems returns a redacted copy of items, empty rather than nil.
func redactItems(items []string) []string {
	redacted := make([]string, 0, len(items))
	for _, item := range items {
		redacted = append(redacted, registryurl.Redact(item, nil))
	}
	return redacted
}

// removeDownload closes a downloaded archive and removes its private directory.
func removeDownload(f *os.File) {
	if f == nil {
		return
	}
	_ = f.Close()
	_ = os.RemoveAll(filepath.Dir(f.Name()))
}

// prepare plans every driver, downloads and verifies what is not installed
// yet and writes the lock file, all while holding the project lock and before
// anything is installed. The model retains the project lock until sync exits.
// Downloads are removed again when preparation fails.
func (s syncModel) prepare() ([]syncItem, error) {
	items, _, err := s.prepareWithWarnings()
	return items, err
}

func (s syncModel) prepareWithWarnings() (items []syncItem, warnings []string, err error) {
	return driverListResolution{
		path:                      s.Path,
		ctx:                       s.ctx,
		projectLock:               s.projectLock,
		lockWrite:                 s.lockWrite,
		base:                      s.baseModel,
		locked:                    s.Locked,
		update:                    s.update,
		signerHintIncludesUpgrade: true,
	}.resolve(s.fetch)
}

// driverListPaths returns the absolute driver list path and the path of its
// lock file for a user-supplied driver list path or directory.
func driverListPaths(path string) (listPath, lockPath string, err error) {
	listPath, err = filepath.Abs(path)
	if err != nil {
		return "", "", err
	}
	if filepath.Ext(listPath) == "" {
		listPath = filepath.Join(listPath, "dbc.toml")
	}
	lockPath = strings.TrimSuffix(listPath, filepath.Ext(listPath)) + ".lock"
	return listPath, lockPath, nil
}

// driverListResolution resolves a driver list into its lock file. dbc sync and
// dbc lock share it and differ only in the per-driver step they pass to resolve.
type driverListResolution struct {
	// path is the driver list path or directory as given by the user.
	path string
	ctx  context.Context
	// projectLock holds the project lock for the lifetime of the command.
	projectLock *syncProjectLock
	// lockWrite, if set, guards writing the lock file and records that it was
	// written.
	lockWrite *lockWriteState
	// base provides the registry and download functions.
	base baseModel
	// allowSourceChange resolves drivers whose source changed again instead
	// of failing; see syncPlanner.allowSourceChange.
	allowSourceChange bool
	// hostOptional plans drivers whose locked version has no build for this
	// platform; see syncPlanner.hostOptional.
	hostOptional bool
	update       lockUpdate
	// locked plans every driver from its lock entry and never writes the
	// lock file or fetches an index. The lock file must exist and match the
	// driver list; otherwise resolve fails before fetch runs. dbc sync
	// --locked sets it.
	locked bool
	// Sync directs users to a lock command that explicitly re-resolves the driver.
	signerHintIncludesUpgrade bool
}

// resolve plans every driver, runs fetch for each planned driver and writes
// the lock file once all of them succeeded, all while holding the project lock.
// fetch may record a measured archive digest in the planned lock entry. The
// items returned by fetch are released with removeDownload when resolving
// fails. On success the project lock stays held; callers release it.
func (r driverListResolution) resolve(fetch func(*plannedDriver) (syncItem, error)) (items []syncItem, warnings []string, err error) {
	// Preserve URL stripping for every diagnostic, including failures before
	// the project lock is acquired. Secret values are handled at source boundaries.
	defer func() { err = redactURLSecrets(err, nil) }()
	if r.locked && (r.update.all || len(r.update.drivers) != 0) {
		return nil, nil, errors.New("--locked cannot be used with --upgrade or --upgrade-driver")
	}
	if !r.projectLock.begin() {
		return nil, warnings, context.Canceled
	}
	defer r.projectLock.end()
	listPath, lockPath, err := driverListPaths(r.path)
	if err != nil {
		return nil, warnings, err
	}

	lock, err := acquireLock(filepath.Join(filepath.Dir(listPath), ".dbc.project.lock"), 10*time.Second)
	if err != nil {
		return nil, warnings, err
	}
	if !r.projectLock.hold(lock) {
		return nil, warnings, context.Canceled
	}
	defer func() {
		if err != nil {
			r.projectLock.release()
			for _, item := range items {
				removeDownload(item.File)
			}
			items = nil
		}
	}()

	list, err := loadDriverList(listPath)
	if err != nil {
		return nil, warnings, err
	}
	// lockMismatches reports invalid sources together with the other
	// differences, so --locked does not stop at the first one.
	if !r.locked {
		if err := validateDriverSources(list); err != nil {
			return nil, warnings, err
		}
	}
	existing, err := readLockFile(lockPath)
	switch {
	case r.locked && errors.Is(err, fs.ErrNotExist):
		return nil, warnings, errLockedNoLockFile
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return nil, warnings, err
	case r.locked && existing.Version != lockFileVersionV2:
		return nil, warnings, fmt.Errorf("dbc sync --locked needs a version %d lock file, but %s is version %d; run `dbc lock` to update it",
			lockFileVersionV2, lockPath, existing.Version)
	}
	if err := applyProjectRegistries(list); err != nil {
		var urls []*url.URL
		for _, entry := range list.Registries {
			if u, parseErr := url.Parse(entry.URL); parseErr == nil {
				urls = append(urls, u)
			}
		}
		return nil, warnings, redactRegistryError(err, r.base.getRegistries, urls...)
	}

	planner := syncPlanner{
		target:                    config.PlatformTuple(),
		registries:                r.base.getRegistries,
		registryIndex:             r.base.getRegistryIndex,
		noRegistries:              errNoRegistries,
		allowSourceChange:         r.allowSourceChange,
		hostOptional:              r.hostOptional,
		update:                    r.update,
		signerHintIncludesUpgrade: r.signerHintIncludesUpgrade,

		projectSigningPolicy: r.base.projectSigningPolicy,
	}
	if len(list.SigningKeys) == 0 {
		// A key name is looked up in this driver list and among built-in
		// keys only, never in a client built for another list.
		planner.projectSigningPolicy = nil
	}
	var planned []plannedDriver
	if r.locked {
		planned, err = planLocked(&planner, list, existing.V2)
	} else {
		planned, warnings, err = planner.plan(list, existing)
	}
	if warning := projectRegistryWarning(list); warning != "" {
		warnings = append([]string{warning}, warnings...)
	}
	if err != nil {
		return nil, warnings, err
	}
	if err := r.ctx.Err(); err != nil {
		return nil, warnings, err
	}
	// Only now that every driver is planned, with its source, signer and
	// recorded URLs checked, is anything of an HTTP source fetched.
	warnings = append(warnings, plaintextWarnings(planned)...)
	if err := fetchHTTPChecksums(r.ctx, r.base, planned); err != nil {
		return nil, warnings, err
	}

	entries := make([]lockedDriver, 0, len(planned))
	for i := range planned {
		if err := r.ctx.Err(); err != nil {
			return items, warnings, err
		}
		item, err := fetch(&planned[i])
		if err != nil {
			return items, warnings, err
		}
		items = append(items, item)
		entries = append(entries, planned[i].Entry)
	}
	if err := r.ctx.Err(); err != nil {
		return items, warnings, err
	}
	if r.locked {
		return items, warnings, nil
	}
	if err := r.lockWrite.write(func() error {
		return writeLockFileV2(lockPath, lockFileV2{Version: lockFileVersionV2, Platforms: planner.platforms, Drivers: entries})
	}); err != nil {
		return items, warnings, err
	}
	for _, pd := range planned {
		warnings = append(warnings, pd.lockNotices...)
	}
	return items, warnings, nil
}

// fetch reuses the installed package of a planned driver when it matches the
// lock, and otherwise downloads and verifies the archive. A digest measured
// for an unpublished hash is recorded in the planned lock entry.
func (s syncModel) fetch(pd *plannedDriver) (syncItem, error) {
	item := syncItem{Name: pd.Name, LibrarySHA256: pd.LibrarySHA256, Signer: pd.Signer, Notices: pd.notices}
	if err := measureDeclared(s.ctx, s.baseModel, pd); err != nil {
		return item, err
	}
	target, err := resolution.TargetFromPlatformTuple(pd.Package.PlatformTuple)
	if err != nil {
		return item, err
	}
	// Matching archive digests identify the same archive bytes; size is checked
	// only when a download is needed.
	if want := pd.Package.ArchiveSHA256; want != "" {
		// A failed check only means the package is installed again.
		verify := signatureVerifier(pd.Signer, s.skipSignature)
		info, ok, err := config.CheckInstalledPackage(s.ctx, s.cfg, pd.Name, config.InstalledPackageExpectation{
			Version:           pd.Package.Version,
			ArchiveSHA256:     want,
			LibrarySHA256:     pd.LibrarySHA256,
			SignatureVerifier: verify,
		})
		if err != nil {
			return item, fmt.Errorf("failed to check installed driver %s: %w", pd.Name, err)
		}
		if ok {
			item.Package, item.Installed = pd.Package, &info
			return item, nil
		}
	}

	// The signature is verified when the package is installed.
	f, err := downloadArchive(s.ctx, s.baseModel, pd, target)
	if err != nil {
		return item, err
	}
	item.Package, item.File = pd.Package, f
	return item, nil
}

// downloadArchive downloads the archive of a planned driver and checks it with
// checkDownloadedArchive. The download is removed when a check fails.
func downloadArchive(ctx context.Context, base baseModel, pd *plannedDriver, target resolution.Target) (*os.File, error) {
	download := base.downloadPkg
	if pd.http != nil {
		download = func(pkg dbc.PkgInfo) (*os.File, error) { return base.downloadHTTP(ctx, pkg) }
	}
	f, err := download(pd.Package)
	if err != nil && pd.http != nil {
		return nil, fmt.Errorf("failed to download driver %s %s for %s from its HTTP source: %w", pd.Name, pd.Package.Version, target.PlatformTuple(), err)
	}
	if err != nil {
		// PkgInfo.DownloadPackage already says that the download failed.
		return nil, redactRegistryError(err, base.getRegistries, pd.Package.Path)
	}
	if err := checkDownloadedArchive(f, pd, target); err != nil {
		removeDownload(f)
		return nil, err
	}
	return f, nil
}

// measureDeclared downloads the archives of declared platforms other than the
// current one whose hash the registry does not publish, records their hash in
// the lock entry and removes them again. Like the other measured archives,
// they are neither extracted nor verified: that is left to the installation
// on their platform.
func measureDeclared(ctx context.Context, base baseModel, pd *plannedDriver) error {
	for _, pkg := range pd.Unmeasured {
		if err := ctx.Err(); err != nil {
			return err
		}
		target, err := resolution.TargetFromPlatformTuple(pkg.PlatformTuple)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(pd.Entry.Artifacts, func(a lockedArtifact) bool { return a.Target == target })
		if i < 0 {
			return fmt.Errorf("driver %s: no lock artifact for %s", pd.Name, pkg.PlatformTuple)
		}
		// The library proof only applies to the current target.
		other := plannedDriver{Name: pd.Name, Package: pkg, ArchiveSize: pd.Entry.Artifacts[i].Size, Signer: pd.Signer, http: pd.http}
		f, err := downloadArchive(ctx, base, &other, target)
		if err != nil {
			return err
		}
		removeDownload(f)
		pd.Entry.Artifacts[i].Hash = lockHashPrefix + other.Package.ArchiveSHA256
		if pd.http != nil {
			pd.Entry.Artifacts[i].Size = other.ArchiveSize
		}
	}
	pd.Unmeasured = nil
	return nil
}

// warnNoVerifyDeprecated warns when the deprecated --no-verify was given.
func warnNoVerifyDeprecated(w io.Writer, given bool) {
	if given {
		fmt.Fprintln(w, "warning: --no-verify is deprecated; use --skip-package-signature-check instead")
	}
}

// signatureVerifier returns the verifier of the package signature with the
// signer's key, or nil when skip is set or the registry is declared
// unsigned. Its failures are marked with signatureVerificationError.
func signatureVerifier(signer packageSigner, skip bool) config.PackageVerifier {
	if skip || signer.unsigned {
		return nil
	}
	key := signer.key
	return func(stagingDir string, manifest config.Manifest) error {
		if key == nil {
			return &signatureVerificationError{err: errors.New("no signing key is available to verify the package")}
		}
		// VerifyPackage checks the driver library's signature with the pinned key.
		if err := key.VerifyPackage(stagingDir, manifest); err != nil {
			return &signatureVerificationError{err: err}
		}
		return nil
	}
}

// checkDownloadedArchive checks a downloaded archive against the plan: the
// locked size, the archive hash and the v1 library proof. When the registry
// published no hash, the measured digest is recorded in the planned package
// and lock entry. It leaves f positioned at its start and does not close it.
func checkDownloadedArchive(f *os.File, pd *plannedDriver, target resolution.Target) error {
	if pd.ArchiveSize != nil {
		info, err := f.Stat()
		if err != nil {
			return fmt.Errorf("failed to stat downloaded driver %s: %w", pd.Name, err)
		}
		if info.Size() != *pd.ArchiveSize {
			return &archiveSizeMismatchError{Driver: pd.Name, Expected: *pd.ArchiveSize, Actual: info.Size()}
		}
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("failed to seek downloaded driver archive: %w", err)
	}
	digest, library, err := archiveDigests(f, pd.LibrarySHA256 != "")
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		return fmt.Errorf("failed to inspect downloaded driver %s: %w", pd.Name, err)
	}
	switch want := pd.Package.ArchiveSHA256; {
	case want == "":
		pd.Package.ArchiveSHA256 = digest
		// The archive of an HTTP source has no published size either, so
		// the measured one is recorded with its hash.
		var size *int64
		if pd.http != nil {
			info, err := f.Stat()
			if err != nil {
				return fmt.Errorf("failed to stat downloaded driver %s: %w", pd.Name, err)
			}
			size = new(info.Size())
			pd.ArchiveSize = size
		}
		for i := range pd.Entry.Artifacts {
			if a := &pd.Entry.Artifacts[i]; a.Target == target {
				a.Hash = lockHashPrefix + digest
				if size != nil {
					a.Size = size
				}
			}
		}
	case want != digest:
		return fmt.Errorf("driver %s: %w", pd.Name, &config.ArchiveHashMismatchError{Expected: want, Actual: digest})
	}
	if pd.LibrarySHA256 != "" && pd.LibrarySHA256 != library {
		return &libraryChecksumError{Driver: pd.Name, Expected: pd.LibrarySHA256, Actual: library}
	}
	return nil
}

// signatureVerificationError marks a failed package signature check, so that
// an install reports it as a failure to verify the signature rather than to
// install the driver package.
type signatureVerificationError struct{ err error }

func (e *signatureVerificationError) Error() string { return e.err.Error() }
func (e *signatureVerificationError) Unwrap() error { return e.err }

// archiveDigests returns the SHA-256 of the archive and, when withLibrary is
// set, of the driver library inside it. The archive is extracted with the
// install-time safety checks only for the library digest.
func archiveDigests(f *os.File, withLibrary bool) (archive, library string, err error) {
	if withLibrary {
		info, err := config.InspectPackageArchive(f)
		return info.ArchiveSHA256, info.LibrarySHA256, err
	}
	archive, err = checksum(f.Name())
	return archive, "", err
}

type installedDrvMsg struct {
	info        config.DriverInfo
	notices     []jsonschema.Notice
	postInstall []string
	// signatureVerified is whether the package signature was verified.
	signatureVerified bool
}

type alreadyInstalledDrvMsg struct {
	info    config.DriverInfo
	notices []jsonschema.Notice
}

func (s syncModel) installDriver(cfg config.Config, item syncItem) tea.Cmd {
	return func() tea.Msg {
		if !s.projectLock.begin() {
			removeDownload(item.File)
			return nil
		}
		if item.Installed != nil {
			defer s.projectLock.end()
			return alreadyInstalledDrvMsg{info: *item.Installed, notices: item.Notices}
		}

		program := prog
		// avoid deadlock by doing this in a goroutine rather than during processing the tea.Msg
		go func() {
			defer s.projectLock.end()
			options := config.InstallPackageOptions{
				ExpectedArchiveSHA256: item.Package.ArchiveSHA256,
				ExpectedVersion:       item.Package.Version,
				// The project's lock file keeps the source and signer.
				InstallationRequest: &config.InstallationRequest{ManagedBy: config.ManagedBySync},
			}
			if item.LibrarySHA256 != "" {
				options.Verifier = func(stagingDir string, manifest config.Manifest) error {
					actual, err := checksum(filepath.Join(stagingDir, manifest.Files.Driver))
					if err != nil {
						return err
					}
					if actual != item.LibrarySHA256 {
						return &libraryChecksumError{Driver: item.Name, Expected: item.LibrarySHA256, Actual: actual}
					}
					return nil
				}
			}
			options.SignatureVerifier = signatureVerifier(item.Signer, s.skipSignature)
			signatureVerified := options.SignatureVerifier != nil
			manifest, err := s.installPackage(s.ctx, cfg, item.Name, item.File, options)
			// Remove the archive before reporting: the program may exit as soon
			// as the last result arrives.
			removeDownload(item.File)
			if s.ctx.Err() != nil {
				s.projectLock.release()
				return
			}
			if err != nil {
				s.projectLock.release()
				if sigErr := (*signatureVerificationError)(nil); errors.As(err, &sigErr) {
					err = fmt.Errorf("failed to verify signature: %w", err)
				} else {
					err = fmt.Errorf("failed to install driver package: %w", err)
				}
				program.Send(syncInstallFailedMsg{err: err})
				return
			}

			program.Send(installedDrvMsg{
				info:              manifest.DriverInfo,
				notices:           item.Notices,
				postInstall:       manifest.PostInstall.Messages,
				signatureVerified: signatureVerified,
			})
		}()
		return nil
	}
}

// removeDownloads removes the archives of the drivers after the current one.
// The current driver's archive belongs to its install worker, which removes it
// when it stops.
func (s syncModel) removeDownloads() {
	for _, item := range s.installItems[min(s.index+1, len(s.installItems)):] {
		removeDownload(item.File)
	}
}

func (s syncModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case syncPreparedMsg:
		var next tea.Msg = msg.items
		if msg.err != nil {
			next = msg.err
		}
		model, cmd := s.Update(next)
		// Write warnings to stderr as dbc lock does: tea.Println prints
		// nothing without a renderer, as with --quiet or without a terminal.
		for _, warning := range msg.warnings {
			fmt.Fprintln(os.Stderr, warning)
		}
		return model, cmd
	case tea.WindowSizeMsg:
		s.width, s.height = msg.Width, msg.Height
	case spinner.TickMsg:
		var cmd tea.Cmd
		s.spinner, cmd = s.spinner.Update(msg)
		return s, cmd
	case progress.FrameMsg:
		var cmd tea.Cmd
		s.progress, cmd = s.progress.Update(msg)
		return s, cmd
	case tea.KeyPressMsg:
		// Quit at once and tell the worker to stop. Only archives that no
		// install worker can be using are removed here. Cleanup by the worker
		// is best effort: if the process exits while a download is still
		// blocked, its temporary directory is left behind.
		if isQuitKey(msg) {
			s.cancel()
			s.removeDownloads()
		}
	case []syncItem:
		s.spinner = spinner.New()
		s.progress = progress.New(
			progress.WithDefaultBlend(),
			progress.WithWidth(40),
			progress.WithoutPercentage(),
		)
		s.installItems = msg

		if s.jsonStreamProgress {
			for _, item := range msg {
				s.emitJSON("sync.progress", jsonschema.SyncProgressEvent{
					Phase:  "resolving",
					Driver: item.Name,
				})
			}
		}

		return s, tea.Batch(s.installDriver(s.cfg, s.installItems[s.index]), s.spinner.Tick)
	case alreadyInstalledDrvMsg:
		s.skippedDrivers = append(s.skippedDrivers, jsonschema.SyncedDriver{
			Name:    msg.info.ID,
			Version: msg.info.Version.String(),
			Notices: msg.notices,
		})

		if s.jsonStreamProgress {
			s.emitJSON("sync.progress", jsonschema.SyncProgressEvent{
				Phase:   "skipped",
				Driver:  msg.info.ID,
				Version: msg.info.Version.String(),
			})
		}

		if s.index >= len(s.installItems)-1 {
			s.projectLock.release()
			s.done = true
			if s.jsonOutput {
				return s, tea.Quit
			}
			return s, tea.Sequence(
				tea.Printf("%s %s-%s already installed", checkMark, msg.info.ID, msg.info.Version),
				tea.Quit)
		}

		s.index++
		progressCmd := s.progress.SetPercent(float64(s.index) / float64(len(s.installItems)))
		if s.jsonOutput {
			return s, tea.Batch(
				progressCmd,
				s.installDriver(s.cfg, s.installItems[s.index]),
			)
		}
		return s, tea.Batch(
			progressCmd,
			tea.Printf("%s %s-%s already installed", checkMark, msg.info.ID, msg.info.Version),
			s.installDriver(s.cfg, s.installItems[s.index]),
		)
	case installedDrvMsg:
		s.newlyInstalled = append(s.newlyInstalled, jsonschema.SyncedDriver{
			Name:              msg.info.ID,
			Version:           msg.info.Version.String(),
			SignatureVerified: &msg.signatureVerified,
			Notices:           msg.notices,
		})

		if s.jsonStreamProgress {
			s.emitJSON("sync.progress", jsonschema.SyncProgressEvent{
				Phase:   "installed",
				Driver:  msg.info.ID,
				Version: msg.info.Version.String(),
			})
		}

		var printCmd tea.Cmd
		if !s.jsonOutput {
			if msg.signatureVerified {
				printCmd = tea.Printf("%s %s-%s", checkMark, msg.info.ID, msg.info.Version)
			} else {
				printCmd = tea.Printf("%s %s-%s (signature not verified)", checkMark, msg.info.ID, msg.info.Version)
			}

			if len(msg.postInstall) > 0 {
				for _, m := range msg.postInstall {
					printCmd = tea.Sequence(
						printCmd,
						tea.Printf("%s   post-install: %s", checkMark, m),
					)
				}
			}
		}

		if s.index >= len(s.installItems)-1 {
			s.projectLock.release()
			s.done = true
			if s.jsonOutput {
				return s, tea.Quit
			}
			return s, tea.Sequence(printCmd, tea.Quit)
		}

		s.index++
		progressCmd := s.progress.SetPercent(float64(s.index) / float64(len(s.installItems)))
		if s.jsonOutput {
			return s, tea.Batch(
				progressCmd,
				s.installDriver(s.cfg, s.installItems[s.index]),
			)
		}
		return s, tea.Batch(
			progressCmd,
			printCmd,
			s.installDriver(s.cfg, s.installItems[s.index]),
		)
	case syncInstallFailedMsg:
		s.installFailed = true
		return s.Update(msg.err)
	case error:
		msg = redactURLSecrets(msg, nil)
		s.projectLock.release()
		s.removeDownloads()
		s.status = 1
		s.err = msg
		if s.jsonOutput {
			s.jsonErrorOutput = marshalEnvelope("error", syncErrorPayload(msg))
			return s, tea.Quit
		}
	}

	bm, cmd := s.baseModel.Update(msg)
	s.baseModel = bm.(baseModel)

	return s, cmd
}

func (s syncModel) View() tea.View {
	if s.status != 0 {
		return tea.NewView("")
	}

	n := len(s.installItems)
	if n == 0 {
		return tea.NewView("Determining drivers to install...")
	}
	w := lipgloss.Width(fmt.Sprintf("%d", n))

	if s.done {
		return tea.NewView("Done!\n")
	}

	driverCount := fmt.Sprintf(" %*d/%*d", w, s.index, w, n)

	spin := s.spinner.View() + " "
	prog := s.progress.View()
	cellsAvail := max(0, s.width-lipgloss.Width(spin+prog+driverCount))

	driverName := s.installItems[s.index].Name
	info := lipgloss.NewStyle().MaxWidth(cellsAvail).Render("Installing " + driverName)

	cellsRemaining := max(0, s.width-lipgloss.Width(spin+info+prog+driverCount))
	gap := strings.Repeat(" ", max(0, cellsRemaining))

	return tea.NewView(spin + info + gap + prog + driverCount)
}
