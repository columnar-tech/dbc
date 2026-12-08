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
	"github.com/Masterminds/semver/v3"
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

// keepsInstalledDriver decides, for a driver found with the version that
// dbc install selected, whether to leave it in place. A driver that dbc did
// not install at the install level, such as one in another directory of
// ADBC_DRIVER_PATH or one registered by hand, is left in place, as dbc always
// did. A driver that dbc installed there is kept only if the receipt of its
// current generation records the same version, build metadata included, and
// an equal request, and its signature was verified if this install verifies
// one. Otherwise it is installed again, which records the request of this
// install.
func keepsInstalledDriver(installed config.InstalledInstallationRequest, version *semver.Version, request *config.InstallationRequest, verifies bool) bool {
	switch installed.Status {
	case config.InstallationRequestNoRegistration, config.InstallationRequestNotOwned:
		return true
	case config.InstallationRequestRecorded:
	default:
		return false
	}
	if installed.Request == nil || request == nil {
		return false
	}
	if version == nil || installed.Version == nil || installed.Version.String() != version.String() {
		return false
	}
	if verifies && !installed.SignatureVerified {
		return false
	}
	return installed.Request.Equal(*request)
}
