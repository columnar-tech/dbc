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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/config"
	"github.com/columnar-tech/dbc/internal/hostpath"
	"github.com/columnar-tech/dbc/internal/jsonschema"
	"github.com/columnar-tech/dbc/internal/registryindex"
	"github.com/columnar-tech/dbc/internal/resolution"
)

func manifestToPackageInfo(m config.Manifest) dbc.PkgInfo {
	return dbc.PkgInfo{
		Driver: dbc.Driver{
			Title:   m.Name,
			Path:    m.ID,
			License: m.License,
		},
		Version: m.Version,
	}
}

func parseDriverConstraint(driver string) (string, *semver.Constraints, error) {
	driver = strings.TrimSpace(driver)
	splitIdx := strings.IndexAny(driver, " ~^<>=!")
	if splitIdx == -1 {
		return driver, nil, nil
	}

	driverName := driver[:splitIdx]
	constraints, err := resolution.ParseRegistryConstraint(strings.TrimSpace(driver[splitIdx:]))
	if err != nil {
		return "", nil, fmt.Errorf("invalid version constraint: %w", err)
	}

	return driverName, constraints, nil
}

type InstallCmd struct {
	// URI    url.URL `arg:"-u" placeholder:"URL" help:"Base URL for fetching drivers"`
	Driver             string             `arg:"positional,required" help:"Driver to install, optionally with a version constraint (for example: mysql, mysql=0.1.0, mysql>=1,<2), or a local path or HTTP(S) URL to a driver archive"`
	Level              config.ConfigLevel `arg:"-l" help:"Config level to install to (user, system)"`
	Json               bool               `arg:"--json" help:"Print output as JSON instead of plaintext"`
	JsonStreamProgress bool               `arg:"--json-stream-progress" help:"Stream progress events as JSON lines (implies --json)"`
	Pre                bool               `arg:"--pre" help:"Allow implicit installation of pre-release versions"`
	InsecureNoChecksum bool               `arg:"--insecure-no-checksum" help:"Skip sha256 checksum recording (not recommended)"`
	Registry           string             `arg:"--registry" placeholder:"NAME|URL" help:"Install the driver only from this registry: the name of a [[registries]] entry in the user config, or the URL of a configured registry. Run dbc registry list --no-project to see them"`

	SkipPackageSignatureCheck bool `arg:"--skip-package-signature-check" help:"Skip package signature verification. The archive hash is still checked when the registry publishes one"`
	// NoVerify is the deprecated former name of --skip-package-signature-check.
	NoVerify     bool           `arg:"--no-verify,hidden"`
	SigningKey   signingKeyFlag `arg:"--signing-key" placeholder:"NAME" help:"Verify a local or URL archive with a built-in signing key or one from the user config. Run dbc signing-key list --no-project to see them"`
	NoSigningKey bool           `arg:"--no-signing-key" help:"Treat a local or URL archive as unsigned"`
}

func (InstallCmd) Description() string {
	return "Install a driver.\n\n" +
		"`DRIVER` may include a version constraint, for example `dbc install mysql`, `dbc install \"mysql=0.1.0\"`, or `dbc install \"mysql>=1,<2\"`.\n" +
		"See https://docs.columnar.tech/dbc/guides/installing/#version-constraints for more on version constraint syntax."
}

func (c InstallCmd) GetModelCustom(baseModel baseModel) tea.Model {
	s := spinner.New()
	s.Spinner = spinner.MiniDot
	driver := c.Driver
	// The input and the signature check are chosen once, here. Init stops
	// at inputErr before anything is fetched.
	input, inputErr := classifyInstallInput(c)
	var check signatureCheck
	if inputErr == nil {
		check, inputErr = selectSignatureCheck(c.SigningKey, c.NoSigningKey, c.SkipPackageSignatureCheck || c.NoVerify, input)
	}
	if inputErr != nil {
		input = installInput{}
	} else if input.direct() {
		driver = input.id
	}
	return progressiveInstallModel{
		Driver:             driver,
		input:              input,
		inputErr:           inputErr,
		check:              check,
		jsonOutput:         c.Json || c.JsonStreamProgress,
		jsonStreamProgress: c.JsonStreamProgress,
		Pre:                c.Pre,
		registrySource:     registrySourceFlag(c.Registry),
		insecureNoChecksum: c.InsecureNoChecksum,
		signing:            &dbc.SigningOperation{},
		spinner:            s,
		cfg:                getConfig(c.Level),
		baseModel:          baseModel,
		p: NewFileProgress(
			progress.WithDefaultBlend(),
			progress.WithWidth(20),
			progress.WithoutPercentage(),
		),
	}
}

func (c InstallCmd) GetModel() tea.Model {
	warnNoVerifyDeprecated(os.Stderr, c.NoVerify)
	m := c.GetModelCustom(defaultBaseModel())
	if a := m.(progressiveInstallModel).input.url; a != nil && a.url.Scheme == "http" {
		fmt.Fprintf(os.Stderr, "warning: %s uses plain HTTP, which does not encrypt the download; prefer an https URL\n", a)
	}
	return m
}

type packageInstallResultMsg struct {
	Manifest config.Manifest
	// SignatureVerified is whether the package signature was verified.
	SignatureVerified bool
}

type installVerificationStartedMsg struct{}

type localInstallMsg struct{}

// archiveURLDownloadMsg starts the download of an archive from its URL.
type archiveURLDownloadMsg struct{}

// fetchedArchive is a package archive ready to install. release, when not
// nil, removes what fetching the archive left behind, such as the private
// temporary directory of a download; it never touches a local archive.
type fetchedArchive struct {
	file    *os.File
	release func()
}

// downloadedArchive owns f, a download in its own temporary directory, so
// that installing it also removes that directory.
func downloadedArchive(f *os.File) fetchedArchive {
	return fetchedArchive{file: f, release: func() { _ = os.RemoveAll(filepath.Dir(f.Name())) }}
}

// alreadyInstalledChecksumMsg carries the checksum computed for an already-installed driver.
type alreadyInstalledChecksumMsg string

type installState int

const (
	stSearching installState = iota
	stDownloading
	stInstalling
	stVerifying
	stDone
)

func (s installState) String() string {
	switch s {
	case stSearching:
		return "searching"
	case stDownloading:
		return "downloading"
	case stVerifying:
		return "verifying signature"
	case stInstalling:
		return "installing"
	default:
		return "done"
	}
}

func (progressiveInstallModel) NeedsRenderer() {}

func (m progressiveInstallModel) IsJSONMode() bool { return m.jsonOutput }

func (m progressiveInstallModel) WithJSONWriter(w io.Writer) tea.Model {
	m.jsonOut = w
	return m
}

func (m progressiveInstallModel) emitJSON(kind string, payload any) {
	out := m.jsonOut
	if out == nil {
		out = os.Stdout
	}
	fmt.Fprintln(out, marshalEnvelope(kind, payload))
}

func (m progressiveInstallModel) addEvent(event string, extra ...func(*jsonschema.InstallProgressEvent)) progressiveInstallModel {
	if !m.jsonStreamProgress {
		return m
	}
	evt := jsonschema.InstallProgressEvent{
		Event:  event,
		Driver: m.Driver,
	}
	for _, fn := range extra {
		fn(&evt)
	}
	m.emitJSON("install.progress", evt)
	return m
}

type progressiveInstallModel struct {
	baseModel

	Driver             string
	VersionInput       *semver.Version
	jsonOutput         bool
	jsonStreamProgress bool
	Pre                bool
	cfg                config.Config
	// registrySource, when set, is the only registry the driver is
	// installed from.
	registrySource *driverSource

	insecureNoChecksum  bool
	installedDriverInfo config.DriverInfo

	DriverPackage      dbc.PkgInfo
	conflictingInfo    config.DriverInfo
	postInstallMessage string

	state   installState
	spinner spinner.Model
	p       FileProgressModel

	width, height int
	// input is what the DRIVER argument names, and inputErr why the
	// arguments are not valid ones.
	input    installInput
	inputErr error
	// check is how the package signature is checked.
	check signatureCheck

	alreadyInstalledChecksum string
	jsonOut                  io.Writer
	jsonErrorOutput          string // JSON error envelope to emit via FinalOutput
	verificationStarted      bool
	verifyStagedPackage      config.PackageVerifier
	// signing keeps the keys of this install, so that the signer check of
	// the resolution and the verification use the same certificate. It is
	// a pointer since the model is copied.
	signing *dbc.SigningOperation
	// signer is the key that check resolves to before the package is
	// fetched.
	signer packageSigner
	// signatureVerified is whether the installed package's signature was
	// verified.
	signatureVerified bool
	// versionConstraint is the version constraint of the DRIVER argument,
	// trimmed, or empty for none.
	versionConstraint string
	// request is what the install receipt records for later updates.
	request *config.InstallationRequest
	// alreadyInstalled is set when the selected package is not installed
	// again since the installed driver already is that package.
	alreadyInstalled bool
	// notices are the registry's notices about the selected driver.
	notices []jsonschema.Notice
}

// sameVersionDecisionMsg carries whether to leave a driver with the
// selected version in place.
type sameVersionDecisionMsg sameVersionDecision

func (m progressiveInstallModel) Init() tea.Cmd {
	if m.inputErr != nil {
		return errCmd("%s", m.inputErr)
	}
	switch m.input.source {
	case sourceURL:
		return tea.Batch(m.spinner.Tick, func() tea.Msg { return archiveURLDownloadMsg{} })
	case sourceLocal:
		return tea.Batch(m.spinner.Tick, func() tea.Msg { return localInstallMsg{} })
	}

	return tea.Batch(m.spinner.Tick, func() tea.Msg {
		installDir := "."
		if root := m.cfg.PrimaryLocation(); root != "" {
			installDir = root
		}
		lockDir := installDir
		for {
			if _, err := os.Stat(lockDir); err == nil {
				break
			}
			parent := filepath.Dir(lockDir)
			if parent == lockDir {
				lockDir = os.TempDir()
				break
			}
			lockDir = parent
		}
		lockPath := filepath.Join(lockDir, ".dbc.install.lock")
		lock, err := acquireLock(lockPath, 10*time.Second)
		if err != nil {
			return err
		}
		defer lock.Release()

		if m.registrySource != nil {
			drivers, err := m.registrySourceIndex()
			if err != nil {
				return err
			}
			return drivers
		}

		index, err := m.getDriverRegistry()
		if err != nil {
			return fmt.Errorf("could not find driver: %w", redactRegistryError(err, m.getRegistries))
		}
		return index
	})
}

// registrySourceIndex fetches the index of the registry that --registry
// selects. A name refers to the user config, since dbc install does not
// read a driver list. Any failure is an error; no other registry is used.
func (m progressiveInstallModel) registrySourceIndex() (dbc.Index, error) {
	var entries []dbc.RegistryEntry
	if globalRegistryConfig != nil {
		entries = globalRegistryConfig.Registries
	}
	target, err := m.registrySource.target(entries)
	if err != nil {
		if m.registrySource.Name != nil {
			return nil, fmt.Errorf("--registry: %w; a name refers to the user config", err)
		}
		return nil, fmt.Errorf("--registry: %w", err)
	}
	registries, err := m.getRegistries()
	if err != nil {
		return nil, err
	}
	reg, err := target.bind(registries)
	if err != nil {
		return nil, fmt.Errorf("--registry: %w", err)
	}
	drivers, err := m.getRegistryIndex(reg)
	if err != nil {
		return nil, fmt.Errorf("could not fetch the index of registry %s: %w", target.identity, redactRegistryError(err, m.getRegistries, reg.BaseURL))
	}
	return drivers, nil
}

func (m progressiveInstallModel) Preamble() string {
	// Anything printed before a JSON document would break it, and an
	// invalid argument installs nothing.
	if m.jsonOutput || m.inputErr != nil {
		return ""
	}
	switch m.input.source {
	case sourceURL:
		return "Installing from URL: " + m.input.url.String() + "\n\n"
	case sourceLocal:
		return "Installing from local package: " + m.input.localPath + "\n\n"
	}
	return ""
}

func (m progressiveInstallModel) hasConflict() bool {
	return m.conflictingInfo.ID != "" && m.conflictingInfo.Version != nil
}

// sameVersionFound reports whether the driver found by name has the selected
// version. Versions compare as the install checks them: a "v" prefix is
// ignored, but build metadata must match, unlike semver's Equal.
func (m progressiveInstallModel) sameVersionFound() bool {
	// The same version from the registry that --registry selects may be a
	// different package; install it again.
	if m.registrySource != nil {
		return false
	}
	return m.conflictingInfo.ID != "" && m.conflictingInfo.Version != nil &&
		m.DriverPackage.Version != nil &&
		m.conflictingInfo.Version.String() == m.DriverPackage.Version.String()
}

func (m progressiveInstallModel) FinalOutput() string {
	if m.status != 0 {
		return m.jsonErrorOutput // empty string for non-JSON errors; structured envelope for JSON mode
	}
	if m.alreadyInstalled {
		if m.jsonOutput {
			payload := jsonschema.InstallStatus{
				Status:   "already installed",
				Driver:   m.conflictingInfo.ID,
				Version:  m.conflictingInfo.Version.String(),
				Location: m.cfg.PrimaryLocation(),
				Notices:  m.notices,
			}
			if m.alreadyInstalledChecksum != "" {
				payload.Checksum = m.alreadyInstalledChecksum
			}
			payloadBytes, err := json.Marshal(payload)
			if err != nil {
				return fmt.Sprintf(`{"schema_version":1,"kind":"error","payload":{"code":"marshal_error","message":"%s"}}`, err.Error())
			}
			env := jsonschema.Envelope{
				SchemaVersion: jsonschema.SchemaVersion,
				Kind:          "install.status",
				Payload:       json.RawMessage(payloadBytes),
			}
			jsonOutput, err := json.Marshal(env)
			if err != nil {
				return fmt.Sprintf(`{"schema_version":1,"kind":"error","payload":{"code":"marshal_error","message":"%s"}}`, err.Error())
			}
			return string(jsonOutput)
		}
		return fmt.Sprintf("\nDriver %s %s already installed at %s",
			m.conflictingInfo.ID, m.conflictingInfo.Version, m.cfg.PrimaryLocation())
	}

	var b strings.Builder
	if m.state == stDone {
		installStatus := jsonschema.InstallStatus{
			Status:            "installed",
			Driver:            m.Driver,
			Version:           m.DriverPackage.Version.String(),
			Location:          m.cfg.PrimaryLocation(),
			SignatureVerified: &m.signatureVerified,
			Notices:           m.notices,
		}
		if m.hasConflict() {
			installStatus.Conflict = fmt.Sprintf("%s (version: %s)", m.conflictingInfo.ID, m.conflictingInfo.Version)
		}

		if m.postInstallMessage != "" {
			installStatus.Message = m.postInstallMessage
		}

		if !m.insecureNoChecksum && m.installedDriverInfo.Driver.Shared.Get(config.PlatformTuple()) != "" {
			driverPath := m.installedDriverInfo.Driver.Shared.Get(config.PlatformTuple())
			chksum, err := checksum(driverPath)
			if err != nil && m.jsonOutput {
				return marshalEnvelope("error", jsonschema.ErrorResponse{
					Code:    "checksum_failed",
					Message: err.Error(),
				})
			}
			if err == nil {
				installStatus.Checksum = chksum
			}
		}

		if m.jsonOutput {
			if installStatus.Checksum != "" {
				m.addEvent("verify.checksum.ok", func(e *jsonschema.InstallProgressEvent) {
					e.Checksum = installStatus.Checksum
				})
			}
			if m.jsonStreamProgress {
				m.emitJSON("install.progress", jsonschema.InstallProgressEvent{
					Event:  "install.complete",
					Driver: m.Driver,
				})
			}
			return marshalEnvelope("install.status", installStatus)
		}

		if installStatus.Conflict != "" {
			label := "Shadowed active driver"
			if conflictIsInInstallRoot(m.conflictingInfo, m.cfg.PrimaryLocation(), m.cfg.Level) {
				label = "Replaced active driver"
			}
			fmt.Fprintf(&b, "\n%s: %s", label, installStatus.Conflict)
		}

		fmt.Fprintf(&b, "\nInstalled %s %s to %s",
			installStatus.Driver, installStatus.Version, installStatus.Location)

		if installStatus.Message != "" {
			b.WriteString("\n\n" + postMsgStyle.Render(installStatus.Message))
		}
	}
	return b.String()
}

// TODO: The install-root path identity check below duplicates logic in config;
// consider reusing it from, or moving it to, the config package.
func conflictIsInInstallRoot(conflict config.DriverInfo, installRoot string, level config.ConfigLevel) bool {
	if conflict.FilePath == "" || installRoot == "" {
		return false
	}

	// Registry registrations identify their hive rather than a filesystem root.
	// They are replaced when this install targets the same registry level.
	switch strings.ToUpper(conflict.FilePath) {
	case `HKCU\SOFTWARE\ADBC\DRIVERS`:
		return level == config.ConfigUser
	case `HKLM\SOFTWARE\ADBC\DRIVERS`:
		return level == config.ConfigSystem
	}

	return sameInstallRoot(conflict.FilePath, installRoot)
}

func sameInstallRoot(a, b string) bool {
	if aInfo, err := os.Stat(a); err == nil {
		if bInfo, err := os.Stat(b); err == nil && os.SameFile(aInfo, bInfo) {
			return true
		}
	}
	canonicalize := func(path string) string {
		absolute, err := hostpath.Abs(path)
		if err != nil {
			absolute = hostpath.Clean(path)
		}
		if resolved, err := hostpath.EvalSymlinks(absolute); err == nil {
			absolute = resolved
		}
		return hostpath.Clean(absolute)
	}

	return hostpath.Equal(canonicalize(a), canonicalize(b))
}

func (m progressiveInstallModel) searchForDriver(index dbc.Index) (tea.Model, tea.Cmd) {
	driverName, vers, err := parseDriverConstraint(m.Driver)
	if err != nil {
		return m, errCmd("%w", err)
	}

	if vers != nil {
		vers.IncludePrerelease = m.Pre
		// parseDriverConstraint splits the trimmed argument after the name.
		m.versionConstraint = strings.TrimSpace(strings.TrimSpace(m.Driver)[len(driverName):])
	}
	m.Driver = driverName
	if m.signing == nil {
		m.signing = &dbc.SigningOperation{}
	}
	signing := m.signing
	return m, func() tea.Msg {
		platform := config.PlatformTuple()
		selected, err := dbc.SelectRegistry(signing, index, registryRequest(driverName, vers, m.Pre, []string{platform}))
		if err != nil {
			if isSelectionError(err) {
				return fmt.Errorf("%w\n%s", redactRegistryError(err, m.getRegistries), registryHint)
			}
			if errors.Is(err, dbc.ErrPackageMiss) && !selected.Found() && m.registrySource != nil {
				return fmt.Errorf("could not find driver: driver `%s` is not in %s", driverName, m.registrySource)
			}
			if errors.Is(err, dbc.ErrPackageMiss) && !selected.Found() {
				return wrapWithRegistryContext(fmt.Errorf("could not find driver: %w", err), redactRegistryError(registryindex.Failures(index), m.getRegistries))
			}
			if vers == nil && errors.Is(err, resolution.ErrPrereleaseFiltered) {
				for _, cfg := range config.Get() {
					if di, ok := cfg.Drivers[driverName]; ok && di.Version != nil && di.Version.Prerelease() != "" {
						return fmt.Errorf("driver `%s` is already installed (version %s); only pre-release versions are available for this driver; to update, use: dbc install --pre %s", driverName, di.Version, driverName)
					}
				}
			}
			if errors.Is(err, resolution.ErrPrereleaseFiltered) {
				return fmt.Errorf("%w; try: dbc install --pre %s", err, driverName)
			}
			return withYankHint(redactRegistryError(err, m.getRegistries), selected, func(version string) string {
				return "to install it anyway, try: dbc install " + shellQuote(driverName+"="+version)
			})
		}
		pkg, err := selected.Package(platform)
		if err != nil {
			return redactRegistryError(err, m.getRegistries)
		}
		if warning := registryWarning(selected, m.getRegistries); warning != "" {
			fmt.Fprintln(os.Stderr, warning)
		}
		return pkg
	}
}

// skipsVerification reports whether the package signature is not checked:
// with --skip-package-signature-check, --no-signing-key for an archive file
// or URL, or for a registry declared unsigned. It matches the nil verifier
// of signatureVerifier.
func (m progressiveInstallModel) skipsVerification() bool {
	return m.check.kind == checkSkipped || m.signer.unsigned
}

// registrySigner returns how a package from registry is verified, as its
// configuration says, with the keys of signing; a driver without a registry
// uses the Columnar key.
func registrySigner(signing *dbc.SigningOperation, registry *dbc.Registry) (packageSigner, error) {
	var policy dbc.SigningPolicy
	if registry != nil {
		policy = registry.Signing
	}
	return policySigner(signing, policy)
}

// policySigner returns how a package under policy is verified, with the keys
// of signing, or of a new operation when signing is nil. Only an Unsigned
// policy resolves to no key.
func policySigner(signing *dbc.SigningOperation, policy dbc.SigningPolicy) (packageSigner, error) {
	if signing == nil {
		signing = &dbc.SigningOperation{}
	}
	key, err := signing.ResolveKey(policy)
	if err != nil {
		return packageSigner{}, err
	}
	return packageSigner{key: key, unsigned: key == nil}, nil
}

// finishAlreadyInstalled ends an install that leaves the driver that
// decision kept in place; the output describes that driver.
func (m progressiveInstallModel) finishAlreadyInstalled(decision sameVersionDecision) (tea.Model, tea.Cmd) {
	m.state = stDone
	m.alreadyInstalled = true
	m.conflictingInfo = decision.installed
	if decision.librarySHA256 != "" {
		if m.jsonOutput && !m.insecureNoChecksum {
			m.alreadyInstalledChecksum = decision.librarySHA256
		}
		return m, tea.Quit
	}
	if m.jsonOutput && !m.insecureNoChecksum && m.conflictingInfo.Driver.Shared.Get(config.PlatformTuple()) != "" {
		driverPath := m.conflictingInfo.Driver.Shared.Get(config.PlatformTuple())
		return m, func() tea.Msg {
			chksum, err := checksum(driverPath)
			if err != nil {
				return fmt.Errorf("checksum_failed: %w", err)
			}
			return alreadyInstalledChecksumMsg(chksum)
		}
	}
	return m, tea.Quit
}

func (m progressiveInstallModel) startDownloading() (tea.Model, tea.Cmd) {
	m.state = stDownloading
	if m.check.kind == checkWithRegistryKey {
		// A key that cannot be loaded fails before the package is fetched,
		// and never falls back to another key or to no verification.
		signer, err := registrySigner(m.signing, m.DriverPackage.Driver.Registry)
		if err != nil {
			return m, func() tea.Msg {
				return fmt.Errorf("driver %s: could not load the signing key of its registry: %w", m.Driver, err)
			}
		}
		m.signer = signer
	}
	m.request = m.registryInstallationRequest(m.DriverPackage.Driver.Registry)

	if m.sameVersionFound() {
		cfg, driver, pkg, request, verifier := m.cfg, m.Driver, m.DriverPackage, m.request, m.packageVerifier()
		return m, func() tea.Msg {
			decision, err := decideSameVersion(context.Background(), cfg, driver, pkg, request, verifier)
			if err != nil {
				return fmt.Errorf("could not check the installed driver %s: %w", driver, err)
			}
			return sameVersionDecisionMsg(decision)
		}
	}
	return m.download()
}

// download fetches the selected package.
func (m progressiveInstallModel) download() (tea.Model, tea.Cmd) {
	m = m.addEvent("download.start")
	return m, func() tea.Msg {
		output, err := m.downloadPkg(m.DriverPackage)
		if err != nil {
			return redactRegistryError(err, m.getRegistries, m.DriverPackage.Path)
		}
		return downloadedArchive(output)
	}
}

// packageVerifier returns how this install verifies the package signature,
// or nil when it does not. As in sync, a signer without a key fails the
// verification rather than falling back to another key or to none.
func (m progressiveInstallModel) packageVerifier() config.PackageVerifier {
	verifier := signatureVerifier(m.signer, m.check.kind == checkSkipped)
	if verifier != nil && m.verifyStagedPackage != nil {
		verifier = m.verifyStagedPackage
	}
	return verifier
}

// resolveDirectSigner resolves the key that checks an archive file or URL,
// before anything is fetched. A named key is looked up in the user config
// or among built-in keys, and its key file is read now.
func (m progressiveInstallModel) resolveDirectSigner() (progressiveInstallModel, error) {
	switch m.check.kind {
	case checkUnsigned:
		m.signer = packageSigner{unsigned: true}
	case checkWithDirectKey:
		var policy dbc.SigningPolicy
		name := m.check.keyName
		if name != "" {
			var err error
			policy, err = globalRegistryConfig.SigningPolicy(name)
			if err != nil {
				return m, fmt.Errorf("--signing-key: %w", errors.Join(err, startupRegistryConfigErr))
			}
		}
		signer, err := policySigner(m.signing, policy)
		if err != nil {
			if name != "" {
				return m, fmt.Errorf("--signing-key: could not load signing key %q: %w", name, err)
			}
			return m, err
		}
		m.signer = signer
	}
	m.request = m.directInstallationRequest()
	return m, nil
}

// downloadArchiveURL downloads the archive of the input URL without registry
// credentials, within the download size limit.
func (m progressiveInstallModel) downloadArchiveURL() tea.Msg {
	f, err := m.downloadHTTP(context.Background(), dbc.PkgInfo{
		Driver: dbc.Driver{Title: m.Driver, Path: m.Driver},
		Path:   m.input.url.url,
	})
	if err != nil {
		return fmt.Errorf("failed to download driver %s from its URL: %w", m.Driver, err)
	}
	return downloadedArchive(f)
}

func (m progressiveInstallModel) startInstalling(archive fetchedArchive) (tea.Model, tea.Cmd) {
	m.state = stInstalling

	program := prog
	verifier := m.packageVerifier()
	return m, func() tea.Msg {
		// InstallPackage closes the file on every return; the directory
		// that holds a download goes afterwards.
		if archive.release != nil {
			defer archive.release()
		}
		options := config.InstallPackageOptions{
			// Local archives have no registry-published hash to compare to.
			ExpectedArchiveSHA256: m.DriverPackage.ArchiveSHA256,
			// Local archives have no selected version either, so this is nil.
			ExpectedVersion: m.DriverPackage.Version,
			Verifier: func(stagingDir string, stagedManifest config.Manifest) error {
				if program != nil {
					program.Send(installVerificationStartedMsg{})
				}
				if stagedManifest.Files.Driver == "" {
					return fmt.Errorf("package manifest does not specify Files.driver")
				}
				return nil
			},
		}
		options.SignatureVerifier = verifier
		options.InstallationRequest = m.request
		manifest, err := config.InstallPackage(context.Background(), m.cfg, m.Driver, archive.file, options)
		if err != nil {
			return err
		}
		return packageInstallResultMsg{Manifest: manifest, SignatureVerified: verifier != nil}
	}
}

func (m progressiveInstallModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case alreadyInstalledChecksumMsg:
		m.alreadyInstalledChecksum = string(msg)
		return m, tea.Quit
	case sameVersionDecisionMsg:
		if msg.keep {
			return m.finishAlreadyInstalled(sameVersionDecision(msg))
		}
		return m.download()
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd
	case progressMsg:
		if m.jsonOutput {
			m = m.addEvent("download.progress", func(e *jsonschema.InstallProgressEvent) {
				e.Bytes = msg.written
				e.Total = msg.total
			})
		}
		progressCmd := m.p.SetPercent(msg.written, msg.total)
		return m, progressCmd
	case progress.FrameMsg:
		var cmd tea.Cmd
		m.p, cmd = m.p.Update(msg)
		return m, cmd
	case dbc.Index:
		return m.searchForDriver(msg)
	case archiveURLDownloadMsg:
		m, err := m.resolveDirectSigner()
		if err != nil {
			return m, func() tea.Msg { return err }
		}
		m.state = stDownloading
		m = m.addEvent("download.start")
		return m, m.downloadArchiveURL
	case localInstallMsg:
		m, err := m.resolveDirectSigner()
		if err != nil {
			return m, func() tea.Msg { return err }
		}
		return m, func() tea.Msg {
			localDrv, err := os.Open(m.input.localPath)
			if err != nil {
				return err
			}
			// A local archive is the user's file: nothing to release.
			return fetchedArchive{file: localDrv}
		}
	case dbc.PkgInfo:
		m.DriverPackage = msg
		m.notices = packageNotices(m.Driver, msg, m.getRegistries)
		for _, line := range noticeWarnings(m.notices) {
			fmt.Fprintln(os.Stderr, line)
		}
		di, err := config.GetDriver(m.cfg, m.Driver)
		if err == nil {
			m.conflictingInfo = di
		}

		return m.startDownloading()
	case fetchedArchive:
		m = m.addEvent("download.complete")
		m = m.addEvent("extract.start")
		return m.startInstalling(msg)
	case installVerificationStartedMsg:
		if m.state >= stDone || m.status != 0 || m.verificationStarted {
			return m, nil
		}
		m.verificationStarted = true
		m = m.addEvent("extract.complete")
		if !m.skipsVerification() {
			m = m.addEvent("verify.start")
			m.state = stVerifying
		}
		return m, nil
	case packageInstallResultMsg:
		if m.DriverPackage.Version == nil {
			m.DriverPackage = manifestToPackageInfo(msg.Manifest)
		}
		m.postInstallMessage = strings.Join(msg.Manifest.PostInstall.Messages, "\n")
		m.installedDriverInfo = msg.Manifest.DriverInfo
		m.signatureVerified = msg.SignatureVerified
		if msg.SignatureVerified {
			m = m.addEvent("verify.complete")
		}
		m = m.addEvent("manifest.create")
		m.state = stDone
		return m, tea.Quit
	case error:
		m.status = 1
		m.err = msg
		if m.jsonOutput {
			m.jsonErrorOutput = marshalEnvelope("error", jsonschema.ErrorResponse{
				Code:    "install_failed",
				Message: msg.Error(),
			})
			return m, tea.Quit
		}
	}

	base, cmd := m.baseModel.Update(msg)
	m.baseModel = base.(baseModel)
	return m, cmd
}

func checkbox(label string, checked bool) string {
	if checked {
		return fmt.Sprintf("[%s] %s", checkMark, label)
	}
	return fmt.Sprintf("[ ] %s", label)
}

var postMsgStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))

func (m progressiveInstallModel) View() tea.View {
	if m.status != 0 || m.jsonOutput {
		return tea.NewView("")
	}

	if m.alreadyInstalled {
		return tea.NewView("")
	}

	var b strings.Builder
	for s := range stDone {
		if m.input.direct() && s == stSearching {
			continue
		}
		if m.input.source == sourceLocal && s == stDownloading {
			continue
		}

		if s == m.state {
			fmt.Fprintf(&b, "[%s] %s...", m.spinner.View(), s.String())
			// An archive URL is downloaded without progress reports.
			if s == stDownloading && m.input.source != sourceURL {
				b.WriteString(" " + m.p.View())
			}
		} else {
			if s == stVerifying && s < m.state && m.skipsVerification() {
				fmt.Fprintf(&b, "[%s] %s", skipMark, s.String())
			} else {
				b.WriteString(checkbox(s.String(), s < m.state))
			}
		}
		b.WriteByte('\n')
	}

	return tea.NewView(b.String())
}
