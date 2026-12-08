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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"

	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc/internal/registryurl"
	"github.com/columnar-tech/dbc/internal/resolution"
)

// InstallationManager names the command that manages an installed driver.
type InstallationManager string

const (
	// ManagedByInstall marks a driver installed with dbc install or the
	// install API.
	ManagedByInstall InstallationManager = "install"
	// ManagedBySync marks a driver installed by dbc sync from a project's
	// lock file, which keeps its source and signer.
	ManagedBySync InstallationManager = "sync"
)

// InstallationSourceType is the kind of input a driver was installed from.
type InstallationSourceType string

const (
	// InstallationSourceRegistry is a driver selected from a registry index.
	InstallationSourceRegistry InstallationSourceType = "registry"
	// InstallationSourceHTTP is an archive downloaded from an HTTP(S) URL.
	InstallationSourceHTTP InstallationSourceType = "http"
	// InstallationSourceLocal is an archive read from a local file.
	InstallationSourceLocal InstallationSourceType = "local"
)

// InstallationSignerType is how packages of an installed driver are expected
// to be signed.
type InstallationSignerType string

const (
	// InstallationSignerOpenPGP expects signatures by an OpenPGP key.
	InstallationSignerOpenPGP InstallationSignerType = "openpgp"
	// InstallationSignerNone expects no signature: the source was declared
	// unsigned.
	InstallationSignerNone InstallationSignerType = "none"
)

// InstallationRequest records how a driver was asked to be installed, so
// that a later update can select a package under the same conditions. It is
// separate from the ownership and integrity evidence of the install receipt:
// it states what should be kept, not what was verified.
//
// A request never holds credentials, the URL of a package or archive, a
// local path, the name of a signing key, or a one-time decision to skip
// signature verification.
type InstallationRequest struct {
	// ManagedBy names the command that manages the driver. A driver managed
	// by sync has no other fields: its project's lock file has them.
	ManagedBy InstallationManager `json:"managed_by"`
	// Source is where the driver was installed from. Required for a driver
	// managed by install.
	Source *InstallationSource `json:"source,omitempty"`
	// VersionConstraint is the version constraint given for a driver from a
	// registry, trimmed of surrounding space, or empty for none.
	VersionConstraint string `json:"version_constraint,omitempty"`
	// AllowPrerelease is whether the selection of a driver from a registry
	// allowed prerelease versions without a constraint asking for one.
	AllowPrerelease bool `json:"allow_prerelease,omitempty"`
	// Signer is the signer later packages of the driver must have. It is nil
	// when the expected signer is not known, for example when signature
	// verification was skipped and no key could be resolved.
	Signer *InstallationSigner `json:"signer,omitempty"`
}

// InstallationSource is where a driver was installed from.
type InstallationSource struct {
	Type InstallationSourceType `json:"type"`
	// URL is the identity of the registry the driver was selected from: its
	// base URL without user information, query, fragment or trailing slash,
	// as configured rather than after URL replacements. Only for a registry.
	URL string `json:"url,omitempty"`
	// URLHadUserinfoOrQuery is whether the configured base URL of the
	// registry had user information or a query, which URL leaves out. Only
	// for a registry.
	URLHadUserinfoOrQuery bool `json:"url_had_userinfo_or_query,omitempty"`
}

// InstallationSigner is the signer packages of a driver are expected to have.
type InstallationSigner struct {
	Type InstallationSignerType `json:"type"`
	// Fingerprint is the lowercase hex fingerprint of the primary key of an
	// OpenPGP signer, as recorded for a lock file signer.
	Fingerprint string `json:"fingerprint,omitempty"`
}

// NewRegistryInstallationSource returns the source of a driver selected from
// the registry with base URL baseURL.
func NewRegistryInstallationSource(baseURL *url.URL) (*InstallationSource, error) {
	identity, err := registryurl.Identity(baseURL)
	if err != nil {
		return nil, err
	}
	return &InstallationSource{
		Type:                  InstallationSourceRegistry,
		URL:                   identity,
		URLHadUserinfoOrQuery: registryurl.HasUserinfoOrQuery(baseURL),
	}, nil
}

var installationSignerFingerprintRE = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// validate reports why r is not a request an install receipt can record.
// Errors never include a URL, which a hand-edited receipt or a caller may
// have given with credentials.
func (r InstallationRequest) validate() error {
	switch r.ManagedBy {
	case ManagedBySync:
		if r.Source != nil || r.VersionConstraint != "" || r.AllowPrerelease || r.Signer != nil {
			return errors.New("a request managed by sync has no source, version constraint, prerelease choice or signer")
		}
		return nil
	case ManagedByInstall:
	default:
		return fmt.Errorf("unknown manager %q", r.ManagedBy)
	}
	if r.Source == nil {
		return errors.New("a request managed by install needs a source")
	}
	switch r.Source.Type {
	case InstallationSourceRegistry:
		if err := validateInstallationRegistryURL(r.Source.URL); err != nil {
			return err
		}
		if r.VersionConstraint != "" {
			if strings.TrimSpace(r.VersionConstraint) != r.VersionConstraint {
				return errors.New("the version constraint has surrounding space")
			}
			if _, err := resolution.ParseRegistryConstraint(r.VersionConstraint); err != nil {
				return fmt.Errorf("invalid version constraint: %w", err)
			}
		}
	case InstallationSourceHTTP, InstallationSourceLocal:
		if r.Source.URL != "" || r.Source.URLHadUserinfoOrQuery {
			return fmt.Errorf("a %s source has no registry URL", r.Source.Type)
		}
		if r.VersionConstraint != "" || r.AllowPrerelease {
			return fmt.Errorf("a %s source has no version constraint or prerelease choice", r.Source.Type)
		}
	default:
		return fmt.Errorf("unknown source type %q", r.Source.Type)
	}
	if r.Signer != nil {
		switch r.Signer.Type {
		case InstallationSignerOpenPGP:
			if !installationSignerFingerprintRE.MatchString(r.Signer.Fingerprint) {
				return errors.New("an OpenPGP signer needs a fingerprint of 40 or 64 lowercase hex characters")
			}
		case InstallationSignerNone:
			if r.Signer.Fingerprint != "" {
				return errors.New("an unsigned signer has no fingerprint")
			}
		default:
			return fmt.Errorf("unknown signer type %q", r.Signer.Type)
		}
	}
	return nil
}

func validateInstallationRegistryURL(s string) error {
	if s == "" {
		return errors.New("a registry source needs a URL")
	}
	u, err := url.Parse(s)
	if err != nil {
		return errors.New("the registry URL does not parse")
	}
	identity, err := registryurl.Identity(u)
	if err != nil {
		return err
	}
	if identity != s || registryurl.HasUserinfoOrQuery(u) || u.Fragment != "" {
		return errors.New("the registry URL is not in its canonical form")
	}
	return nil
}

// Equal reports whether r and other ask for the same thing. Version
// constraints compare in their parsed form, so spacing differences do not
// count.
func (r InstallationRequest) Equal(other InstallationRequest) bool {
	return sameInstallationRequest(r, other)
}

func sameInstallationRequest(a, b InstallationRequest) bool {
	if a.ManagedBy != b.ManagedBy || a.AllowPrerelease != b.AllowPrerelease ||
		(a.Source == nil) != (b.Source == nil) || (a.Signer == nil) != (b.Signer == nil) {
		return false
	}
	if a.Source != nil && *a.Source != *b.Source {
		return false
	}
	if a.Signer != nil && *a.Signer != *b.Signer {
		return false
	}
	return sameVersionConstraint(a.VersionConstraint, b.VersionConstraint)
}

func sameVersionConstraint(a, b string) bool {
	if a == b {
		return true
	}
	if a == "" || b == "" {
		return false
	}
	ca, errA := resolution.ParseRegistryConstraint(a)
	cb, errB := resolution.ParseRegistryConstraint(b)
	return errA == nil && errB == nil && ca.String() == cb.String()
}

// encodeInstallationRequest validates r and returns its receipt encoding.
func encodeInstallationRequest(r InstallationRequest) (rawInstallationRequest, error) {
	if err := r.validate(); err != nil {
		return "", fmt.Errorf("invalid installation request: %w", err)
	}
	data, err := json.Marshal(r)
	if err != nil {
		return "", fmt.Errorf("encode installation request: %w", err)
	}
	return rawInstallationRequest(data), nil
}

// decodeInstallationRequest parses the request of a receipt. dbc writes it
// with encoding/json, so anything else, such as an explicit null, an unknown
// field, a value that encoding/json leaves out, or another spelling of the
// same value, is invalid.
func decodeInstallationRequest(raw rawInstallationRequest) (InstallationRequest, error) {
	var r InstallationRequest
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&r); err != nil {
		return InstallationRequest{}, fmt.Errorf("decode installation request: %w", err)
	}
	if decoder.Decode(new(any)) != io.EOF {
		return InstallationRequest{}, errors.New("decode installation request: trailing data")
	}
	if err := r.validate(); err != nil {
		return InstallationRequest{}, fmt.Errorf("invalid installation request: %w", err)
	}
	canonical, err := json.Marshal(r)
	if err != nil || !bytes.Equal(canonical, []byte(raw)) {
		return InstallationRequest{}, errors.New("installation request is not in the form dbc writes")
	}
	return r, nil
}

// rawInstallationRequest is the encoded request of a receipt. It is kept as
// raw JSON, so that a request dbc cannot interpret leaves the ownership
// evidence of the receipt readable, and as a string, so that receipts stay
// comparable with ==.
type rawInstallationRequest string

func (r rawInstallationRequest) MarshalJSON() ([]byte, error) {
	return []byte(r), nil
}

func (r *rawInstallationRequest) UnmarshalJSON(data []byte) error {
	*r = rawInstallationRequest(data)
	return nil
}

// InstallationRequestStatus says what ReadInstallationRequest found for a
// driver. The zero value means nothing was determined.
type InstallationRequestStatus int

const (
	// InstallationRequestNoRegistration: the driver has no primary
	// registration at the level, or it cannot be read.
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

// ReadInstallationRequest reads the installation request of runtimeID from
// the install receipt of the generation that its primary registration at
// cfg's level points to. It takes the driver and registration namespace
// locks, and returns an error when it cannot or cannot inspect the install
// location, as well as for invalid input and cancellation; what it finds about the driver is in the status. It
// never modifies installation state.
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
		return InstalledInstallationRequest{Status: InstallationRequestNoRegistration}, nil
	}
	defer func() {
		if releaseErr := locks.release(); releaseErr != nil {
			result, err = InstalledInstallationRequest{}, releaseErr
		}
	}()

	registered, ok := readPrimaryRuntimeRegistration(cfg, locks.registrationLocation, runtimeID)
	if !ok {
		return InstalledInstallationRequest{Status: InstallationRequestNoRegistration}, nil
	}
	if !sameRuntimeID(registered.ID, runtimeID) || registered.Source != "dbc" {
		return InstalledInstallationRequest{Status: InstallationRequestNotOwned}, nil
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
