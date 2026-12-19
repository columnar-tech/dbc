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
	"strings"
	"sync"

	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/config"
	"github.com/columnar-tech/dbc/internal/jsonschema"
	"github.com/columnar-tech/dbc/internal/registryindex"
	"github.com/columnar-tech/dbc/internal/registryurl"
	"github.com/columnar-tech/dbc/internal/resolution"
)

const (
	upgradePlanned = "update"
	upgradeSkipped = "skipped"
	upgradeBlocked = "undetermined"
)

type upgradeItem struct {
	row         jsonschema.UpgradeRow
	packageInfo dbc.PkgInfo
	request     config.InstallationRequest
	generation  *config.InstalledGeneration
	signer      packageSigner
}

func (item upgradeItem) withStatus(status, reason, message string) upgradeItem {
	item.row.Status, item.row.Reason, item.row.Message = status, reason, message
	return item
}

type upgradePlanner struct {
	registries func() ([]dbc.Registry, error)
	builtins   func() ([]dbc.Registry, error)
	indexes    registryIndexes
	signing    dbc.SigningOperation
}

func newUpgradePlanner(base baseModel) *upgradePlanner {
	if base.getBuiltinRegistries == nil {
		base.getBuiltinRegistries = func() ([]dbc.Registry, error) { return nil, nil }
	}
	return &upgradePlanner{
		registries: sync.OnceValues(base.getRegistries),
		builtins:   sync.OnceValues(base.getBuiltinRegistries),
		indexes:    registryIndexes{fetch: base.getRegistryIndex},
	}
}

func (p *upgradePlanner) plan(ctx context.Context, cfg config.Config, name string, preview bool) upgradeItem {
	item := upgradeItem{row: jsonschema.UpgradeRow{Driver: name}}
	read := config.ReadInstallationRequest
	if preview {
		read = config.PreviewInstallationRequest
	}
	installed, err := read(ctx, cfg, name)
	if err != nil {
		return item.withStatus(upgradeBlocked, "registration_error", redactURLSecrets(err, nil).Error())
	}
	if installed.Version != nil {
		item.row.CurrentVersion = installed.Version.String()
		item.row.Driver = installed.RuntimeID
	}

	switch installed.Status {
	case config.InstallationRequestNoRegistration:
		return item.withStatus(upgradeSkipped, "not_installed", "No registration at this install target")
	case config.InstallationRequestNotOwned:
		return item.withStatus(upgradeSkipped, "not_managed", "The registration is outside dbc's management")
	case config.InstallationRequestUnusableReceipt:
		if errors.Is(installed.Err, config.ErrLegacyInstallation) {
			return p.planLegacy(item, installed, cfg.Level, preview)
		}
		return item.withStatus(upgradeBlocked, "unusable_receipt", installed.Err.Error())
	case config.InstallationRequestMissing:
		return item.withStatus(upgradeSkipped, "request_missing", "No installation request is recorded")
	case config.InstallationRequestInvalid:
		return item.withStatus(upgradeBlocked, "invalid_request", "The recorded installation request is invalid")
	case config.InstallationRequestRecorded:
		// The recorded request determines eligibility and the resolution policy.
	default:
		return item.withStatus(upgradeBlocked, "registration_error", "Could not determine the installed package")
	}

	request := *installed.Request
	switch {
	case request.ManagedBy == config.ManagedBySync:
		return item.withStatus(upgradeSkipped, "sync_managed", "Managed by dbc sync")
	case request.Source.Type != config.InstallationSourceRegistry:
		return item.withStatus(upgradeSkipped, "archive_source", "Installed directly from an archive")
	case request.Signer == nil:
		return item.withStatus(upgradeSkipped, "signer_missing", "No expected signer is recorded")
	case request.Signer.Type == config.InstallationSignerNone && request.Source.URLHadUserinfoOrQuery:
		return item.withStatus(upgradeSkipped, "unsigned_credentials", "Reinstall explicitly to select an unsigned registry that uses credentials or a query")
	}

	item.request = request
	item.generation = installed.Generation
	item.row.Source = request.Source.URL
	return p.resolve(item, installed)
}

const legacyUpgradeWarning = "The original installation source and version constraint are unknown. This may include drivers installed by older versions of dbc sync."

func (p *upgradePlanner) planLegacy(item upgradeItem, installed config.InstalledInstallationRequest, level config.ConfigLevel, preview bool) upgradeItem {
	item.row.Warning = &jsonschema.UpgradeWarning{Code: "legacy_installation", Message: legacyUpgradeWarning}
	if installed.Version == nil {
		return item.withStatus(upgradeBlocked, "legacy_version_unknown", "The legacy registration has no installed version")
	}
	if !preview && installed.Generation == nil {
		return item.withStatus(upgradeBlocked, "generation_missing", "Could not capture the legacy installation")
	}
	registries, err := p.builtins()
	if err != nil {
		return item.withStatus(upgradeBlocked, "registry_configuration", redactRegistryError(err, p.registries).Error())
	}
	if len(registries) == 0 {
		return item.withStatus(upgradeSkipped, "no_candidate", "No built-in registry is enabled for legacy upgrades")
	}
	key, err := dbc.ColumnarSigningKey()
	if err != nil {
		return item.withStatus(upgradeBlocked, "signer_unavailable", redactURLSecrets(err, nil).Error())
	}
	item.generation = installed.Generation
	item.request = config.InstallationRequest{
		ManagedBy: config.ManagedByInstall,
		Signer:    &config.InstallationSigner{Type: config.InstallationSignerOpenPGP, Fingerprint: key.Fingerprint()},
	}
	item = p.selectCandidate(item, installed, registries, recordedSigner{signer: lockedSigner{
		Type: lockSignerOpenPGP, Fingerprint: key.Fingerprint(),
	}}, true)
	if item.row.Reason == "same_version" {
		command := "dbc install"
		if level == config.ConfigUser || level == config.ConfigSystem {
			command += " --level " + level.String()
		}
		command += " --registry " + item.row.Source + " " + legacyInstallArgument(item.row.Driver)
		item.row.Message += ". To record an installation request, run " + command
	}
	return item
}

func (p *upgradePlanner) resolve(item upgradeItem, installed config.InstalledInstallationRequest) upgradeItem {
	registries, err := p.registries()
	if err != nil {
		return item.withStatus(upgradeBlocked, "registry_configuration", redactRegistryError(err, p.registries).Error())
	}
	want := recordedSigner{
		signer:   lockedSigner{Type: string(item.request.Signer.Type), Fingerprint: item.request.Signer.Fingerprint},
		identity: item.request.Source.URL,
	}
	scoped, err := recordedSignerRegistries(&p.signing, registries, want)
	if err != nil {
		// The shared helper describes a lock entry. Here the policy comes
		// from the install receipt.
		if _, missing := errors.AsType[*noSignerRegistryError](err); missing {
			return item.withStatus(upgradeBlocked, "signer_unavailable", "No configured registry matches the recorded signer")
		}
		return item.withStatus(upgradeBlocked, "signer_unavailable", redactRegistryError(err, p.registries).Error())
	}
	if item.request.Signer.Type == config.InstallationSignerNone {
		if len(scoped) != 1 {
			return item.withStatus(upgradeBlocked, "signer_conflict", "The recorded unsigned registry matches multiple configured registries")
		}
		u := scoped[0].BaseURL
		if registryurl.HasUserinfoOrQuery(u) {
			return item.withStatus(upgradeSkipped, "unsigned_credentials", "Reinstall explicitly to select an unsigned registry that uses credentials or a query")
		}
	}
	item = p.selectCandidate(item, installed, scoped, want, false)
	return p.withInstalledNotices(item, installed, scoped)
}

// withInstalledNotices adds a notice when the installed version is yanked in
// the registry it was installed from, as the already fetched indexes show it:
// only an entry of the recorded registry, with the same path and the complete
// installed version, counts. The candidate's own notices cover a candidate
// that is the installed version from the same registry; the same version
// from another registry with the same signer can have another yank status.
// The plan does not change: dbc upgrade never moves to an older version.
// The registry is the one that installed.Request records, since a planned
// update replaces the request's source with the candidate's registry.
func (p *upgradePlanner) withInstalledNotices(item upgradeItem, installed config.InstalledInstallationRequest, scoped []dbc.Registry) upgradeItem {
	if installed.Version == nil || installed.Request == nil {
		return item
	}
	origin := installed.Request.Source.URL
	if item.row.CandidateVersion == installed.Version.String() && item.row.Source == origin {
		return item
	}
	index, err := p.indexes.merged(scoped)
	if err != nil {
		// selectCandidate has already reported this failure for the item.
		return item
	}
	for _, drv := range registryindex.Entries(index) {
		if drv.Path != item.row.Driver || drv.Registry == nil {
			continue
		}
		source, err := config.NewRegistryInstallationSource(drv.Registry.BaseURL)
		if err != nil || source.URL != origin {
			continue
		}
		for _, v := range drv.AllVersions() {
			if !v.Yanked || !resolution.SameVersion(v.Version, installed.Version) {
				continue
			}
			message := fmt.Sprintf("installed version %s of driver %s is yanked in %s", installed.Version, item.row.Driver, noticeRegistry(drv.Registry, p.registries))
			item.row.Notices = append(item.row.Notices, registryNotice(noticeInstalledVersionYanked, message, v.YankReason, p.registries))
			return item
		}
	}
	return item
}

func (p *upgradePlanner) selectCandidate(item upgradeItem, installed config.InstalledInstallationRequest, scoped []dbc.Registry, want recordedSigner, legacy bool) upgradeItem {
	index, err := p.indexes.merged(scoped)
	if err != nil {
		return item.withStatus(upgradeBlocked, "index_unavailable", redactRegistryError(err, p.registries).Error())
	}
	platform := config.PlatformTuple()
	selected, err := dbc.SelectRegistry(&p.signing, index, dbc.Request{
		Name: item.row.Driver, Constraint: item.request.VersionConstraint,
		AllowPrerelease: item.request.AllowPrerelease, Targets: []string{platform},
	})
	if _, conflict := errors.AsType[*dbc.SignerConflictError](err); conflict {
		return item.withStatus(upgradeBlocked, "signer_conflict", redactRegistryError(err, p.registries).Error())
	}
	if errors.Is(err, dbc.ErrIncompleteIndex) {
		return item.withStatus(upgradeBlocked, "index_unavailable",
			"Could not confirm signer consistency: "+redactRegistryError(err, p.registries).Error())
	}
	failures := registryindex.Failures(index)
	if errors.Is(err, dbc.ErrPackageMiss) {
		if failures != nil {
			return item.withStatus(upgradeBlocked, "index_unavailable", redactRegistryError(failures, p.registries).Error())
		}
		return item.withStatus(upgradeSkipped, "no_candidate", redactRegistryError(err, p.registries).Error())
	}
	if err != nil {
		return item.withStatus(upgradeBlocked, "invalid_candidate", redactRegistryError(err, p.registries).Error())
	}

	version := selected.Version()
	item.row.CandidateVersion = version.String()
	item.row.Notices = selectedNotices(item.row.Driver, selected, p.registries)
	registry := selected.Driver().Registry
	if registry == nil {
		return item.withStatus(upgradeBlocked, "invalid_candidate", "The candidate does not identify its registry")
	}
	source, err := config.NewRegistryInstallationSource(registry.BaseURL)
	if err != nil {
		return item.withStatus(upgradeBlocked, "invalid_candidate", "The candidate's registry URL is invalid")
	}
	item.row.Source = source.URL
	if legacy && !registry.Signing.Equal(dbc.SigningPolicy{}) {
		return item.withStatus(upgradeBlocked, "signer_conflict", "The candidate does not use the Columnar signing key")
	}
	order := version.Compare(installed.Version)
	if order <= 0 && failures != nil {
		// A missing index may contain a newer eligible release.
		return item.withStatus(upgradeBlocked, "index_unavailable", redactRegistryError(failures, p.registries).Error())
	}
	switch order {
	case 0:
		return item.withStatus(upgradeSkipped, "same_version", "The selected version is already installed")
	case -1:
		return item.withStatus(upgradeSkipped, "current_newer", "The installed version is newer")
	}
	pkg, err := selected.Package(platform)
	if err != nil {
		return item.withStatus(upgradeBlocked, "invalid_candidate", redactRegistryError(err, p.registries).Error())
	}
	signer, err := registrySigner(&p.signing, registry)
	if err != nil {
		return item.withStatus(upgradeBlocked, "signer_unavailable", redactRegistryError(err, p.registries).Error())
	}
	if signer.locked() != want.signer || (signer.unsigned && (source.URL != want.identity || source.URLHadUserinfoOrQuery)) {
		return item.withStatus(upgradeBlocked, "signer_conflict", "The candidate does not match the recorded signing policy")
	}
	item.packageInfo = pkg
	item.request.Source = source
	item.signer = signer
	if failures != nil {
		message := "Selected from the registry indexes that could be fetched: " + redactRegistryError(failures, p.registries).Error()
		if legacy {
			message = legacyUpgradeWarning + " " + message
		}
		item.row.Warning = &jsonschema.UpgradeWarning{Code: "partial_index", Message: message}
	}
	return item.withStatus(upgradePlanned, "newer_version", "")
}

func legacyInstallArgument(name string) string {
	optionLike := strings.HasPrefix(name, "-")
	if strings.ContainsAny(name, " \t'$&();!#*?[]{}<>|`~") {
		name = "'" + strings.ReplaceAll(name, "'", "'\"'\"'") + "'"
	}
	if optionLike {
		return "-- " + name
	}
	return name
}

func (p *upgradePlanner) apply(ctx context.Context, cfg config.Config, base baseModel, item upgradeItem) jsonschema.UpgradeResult {
	pkg := item.packageInfo
	if item.generation == nil {
		return jsonschema.UpgradeResult{Status: "failed", Reason: "generation_missing", Message: "The plan has no recorded install generation"}
	}
	file, err := base.downloadPkg(pkg)
	if err != nil {
		return jsonschema.UpgradeResult{Status: "failed", Reason: "download_failed", Message: redactRegistryError(err, p.registries, pkg.Path).Error()}
	}
	archive := downloadedArchive(file)
	defer archive.release()
	_, err = config.InstallPackage(ctx, cfg, item.row.Driver, archive.file, config.InstallPackageOptions{
		ExpectedVersion: pkg.Version, ExpectedArchiveSHA256: pkg.ArchiveSHA256,
		SignatureVerifier:   signatureVerifier(item.signer, false),
		InstallationRequest: &item.request, ExpectedGeneration: item.generation,
	})
	switch {
	case errors.Is(err, config.ErrInstalledGenerationChanged):
		return jsonschema.UpgradeResult{Status: "failed", Reason: "generation_changed", Message: redactURLSecrets(err, nil).Error()}
	case err != nil:
		return jsonschema.UpgradeResult{Status: "failed", Reason: "install_failed", Message: redactURLSecrets(err, nil).Error()}
	default:
		return jsonschema.UpgradeResult{Status: "updated"}
	}
}
