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

	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/config"
)

// installationSigner returns the receipt spelling of s.
func installationSigner(s packageSigner) *config.InstallationSigner {
	if s.unsigned {
		return &config.InstallationSigner{Type: config.InstallationSignerNone}
	}
	if s.key == nil {
		return nil
	}
	return &config.InstallationSigner{Type: config.InstallationSignerOpenPGP, Fingerprint: s.key.Fingerprint()}
}

// registryInstallationRequest returns the request that dbc install records
// for a driver selected from registry, or nil when the registry is not
// known. When the signature check is skipped, the expected signer is still
// resolved from the configuration, and left out if that fails.
func (m progressiveInstallModel) registryInstallationRequest(registry *dbc.Registry) *config.InstallationRequest {
	if registry == nil {
		return nil
	}
	source, err := config.NewRegistryInstallationSource(registry.BaseURL)
	if err != nil {
		return nil
	}
	signer := m.signer
	if m.check.kind == checkSkipped {
		if signer, err = registrySigner(m.signing, registry); err != nil {
			signer = packageSigner{}
		}
	}
	return &config.InstallationRequest{
		ManagedBy:         config.ManagedByInstall,
		Source:            source,
		VersionConstraint: m.versionConstraint,
		AllowPrerelease:   m.Pre,
		Signer:            installationSigner(signer),
	}
}

// directInstallationRequest returns the request that dbc install records for
// an archive file or URL: its source type and, unless the signature check is
// skipped, the signer it was checked against.
func (m progressiveInstallModel) directInstallationRequest() *config.InstallationRequest {
	request := &config.InstallationRequest{ManagedBy: config.ManagedByInstall}
	switch m.input.source {
	case sourceURL:
		request.Source = &config.InstallationSource{Type: config.InstallationSourceHTTP}
	case sourceLocal:
		request.Source = &config.InstallationSource{Type: config.InstallationSourceLocal}
	default:
		return nil
	}
	if m.check.kind != checkSkipped {
		request.Signer = installationSigner(m.signer)
	}
	return request
}

// sameVersionDecision is whether dbc install leaves a driver that has the
// selected version in place.
type sameVersionDecision struct {
	keep bool
	// installed is the driver that is kept, as read by the decision.
	installed config.DriverInfo
	// librarySHA256, when set, is the digest of its library that the check
	// confirmed.
	librarySHA256 string
}

// decideSameVersion decides, for a driver found with the version of pkg,
// whether to leave it in place. A driver that dbc did not install at the
// install level, such as one in another directory of ADBC_DRIVER_PATH or
// one registered by hand, is left in place, as dbc always did, if it still
// has that version. A driver that dbc installed there is kept only if its
// current generation is pkg, installed with an equal request, as
// config.CheckInstalledRequest checks with verifier. A mismatch, a malformed
// primary registration, or an unsupported platform allows a new install at
// the primary location. Other registration and lock errors are returned.
func decideSameVersion(ctx context.Context, cfg config.Config, driver string, pkg dbc.PkgInfo, request *config.InstallationRequest, verifier config.PackageVerifier) (sameVersionDecision, error) {
	installed, err := config.ReadInstallationRequest(ctx, cfg, driver)
	if errors.Is(err, config.ErrInstallationRequestUnsupported) || errors.Is(err, config.ErrInvalidRegistration) {
		if err := ctx.Err(); err != nil {
			return sameVersionDecision{}, err
		}
		return sameVersionDecision{}, nil
	}
	if err != nil {
		return sameVersionDecision{}, err
	}
	switch installed.Status {
	case config.InstallationRequestNoRegistration, config.InstallationRequestNotOwned:
		// The driver found by name may have changed since; keep only the
		// one found now.
		found, err := config.GetDriver(cfg, driver)
		if err != nil || found.Version == nil || pkg.Version == nil || found.Version.String() != pkg.Version.String() {
			return sameVersionDecision{}, nil
		}
		return sameVersionDecision{keep: true, installed: found}, nil
	}
	if request == nil {
		return sameVersionDecision{}, nil
	}
	pkgInstalled, ok, err := config.CheckInstalledRequest(ctx, cfg, driver, config.InstalledPackageExpectation{
		Version:           pkg.Version,
		ArchiveSHA256:     pkg.ArchiveSHA256,
		SignatureVerifier: verifier,
		Request:           request,
	})
	if err != nil || !ok {
		return sameVersionDecision{}, err
	}
	return sameVersionDecision{keep: true, installed: pkgInstalled.Info, librarySHA256: pkgInstalled.LibrarySHA256}, nil
}
