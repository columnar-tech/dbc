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

// Package jsonschema defines the versioned JSON output schema for the dbc CLI.
// It is the single source of truth for every --json payload emitted by the CLI
// and consumed by the Rust GUI. Field names MUST NOT be renamed without updating
// both consumers.
package jsonschema

import "encoding/json"

// SchemaVersion is the current JSON schema version. Increment when making
// backward-incompatible changes to any payload type.
const SchemaVersion = 1

// Envelope is the top-level wrapper for every structured JSON response emitted
// by the CLI. The payload field contains a type-specific JSON object identified
// by the kind field.
type Envelope struct {
	// SchemaVersion identifies the schema revision for forward-compatibility checks.
	SchemaVersion int `json:"schema_version"`
	// Kind names the payload type (e.g. "install.status", "search.response").
	Kind string `json:"kind"`
	// Payload is the raw JSON-encoded type-specific data.
	Payload json.RawMessage `json:"payload"`
}

// -----------------------------------------------------------------------------
// Install
// -----------------------------------------------------------------------------

// InstallStatus is the final JSON payload emitted after a driver installation
// attempt. It corresponds to the inline struct in cmd/dbc/install.go.
type InstallStatus struct {
	// Status is the outcome: "installed", "already installed", or "error".
	Status string `json:"status"`
	// Driver is the driver identifier (e.g. "snowflake").
	Driver string `json:"driver"`
	// Version is the installed driver version string.
	Version string `json:"version"`
	// Location is the filesystem path where the driver was installed.
	Location string `json:"location"`
	// Message is an optional post-install notice provided by the driver manifest.
	Message string `json:"message,omitempty"`
	// Conflict describes any pre-existing driver that was replaced, if applicable.
	Conflict string `json:"conflict,omitempty"`
	// Checksum is the hex-encoded checksum of the installed artifact (added for T7).
	Checksum string `json:"checksum,omitempty"`
	// SignatureVerified reports whether dbc verified the driver library's
	// signature: false when signature verification was skipped or the source
	// was configured as unsigned. It is omitted when nothing was installed.
	SignatureVerified *bool `json:"signature_verified,omitempty"`
	// Notices are the registry's notices about the selected driver, such as
	// a deprecation or a yank.
	Notices []Notice `json:"notices,omitempty"`
}

// Notice is a registry's notice about the driver or version that dbc chose,
// such as a deprecation or a yank. It does not change the outcome.
type Notice struct {
	// Code identifies the notice: "driver_deprecated" or "version_yanked".
	Code string `json:"code"`
	// Message is a human-readable description, including the registry's
	// message or reason when it gives one.
	Message string `json:"message"`
	// RegistryMessage is the registry's own message or reason alone, as it
	// appears in Message: one line, without credentials or control
	// characters, of bounded length. It is omitted when the registry gives
	// none.
	RegistryMessage string `json:"registry_message,omitempty"`
}

// InstallProgressEvent is a single line in the NDJSON progress stream emitted
// during a driver installation. Clients should consume a stream of these events
// until install.complete is received.
type InstallProgressEvent struct {
	// Event identifies the progress step. Valid values:
	// "download.start", "download.progress", "download.complete",
	// "extract.start", "extract.complete",
	// "verify.start", "verify.complete", "verify.checksum.ok", "verify.checksum.mismatch",
	// "manifest.create", "install.complete". verify.start is emitted when the
	// package signature is about to be checked, and verify.complete when the
	// check succeeded; neither is emitted when the signature is not checked.
	Event string `json:"event"`
	// Driver is the driver identifier being installed.
	Driver string `json:"driver"`
	// Bytes is the number of bytes transferred so far (download events only).
	Bytes int64 `json:"bytes,omitempty"`
	// Total is the expected total byte count (download events only).
	Total int64 `json:"total,omitempty"`
	// Checksum is the computed or expected checksum value (verify events only).
	Checksum string `json:"checksum,omitempty"`
}

// -----------------------------------------------------------------------------
// Package
// -----------------------------------------------------------------------------

// PackageBuildStatus is the JSON payload emitted after dbc package build wrote
// a driver package.
type PackageBuildStatus struct {
	// Status is the outcome: "built".
	Status string `json:"status"`
	// Driver is the driver ID.
	Driver string `json:"driver"`
	// Version is the driver version, without a leading v.
	Version string `json:"version"`
	// Platform is the platform tuple that the package is for.
	Platform string `json:"platform"`
	// ArchivePath is the absolute path of the package archive.
	ArchivePath string `json:"archive_path"`
	// ArchiveSHA256 is the hex-encoded SHA-256 hash of the package archive.
	ArchiveSHA256 string `json:"archive_sha256"`
	// LibrarySHA256 is the hex-encoded SHA-256 hash of the driver library.
	LibrarySHA256 string `json:"library_sha256"`
	// ChecksumPath is the absolute path of the checksum file, if requested.
	ChecksumPath string `json:"checksum_path,omitempty"`
	// SignatureFile is the name of the signature in the archive, if one was
	// included. dbc did not verify it.
	SignatureFile string `json:"signature_file,omitempty"`
}

// -----------------------------------------------------------------------------
// Uninstall
// -----------------------------------------------------------------------------

// UninstallStatus is the JSON payload emitted after a driver uninstallation.
// It corresponds to the inline format in cmd/dbc/uninstall.go.
type UninstallStatus struct {
	// Status is the outcome: "success" or "error".
	Status string `json:"status"`
	// Driver is the driver identifier that was uninstalled.
	Driver string `json:"driver"`
}

// -----------------------------------------------------------------------------
// Search
// -----------------------------------------------------------------------------

// SearchDriverBasic is a single driver entry in a non-verbose search response.
// It corresponds to the basic output struct in cmd/dbc/search.go.
type SearchDriverBasic struct {
	// Driver is the driver identifier path.
	Driver string `json:"driver"`
	// Title is the human-readable display name of the driver.
	Title string `json:"title"`
	// Description is a human-readable summary of the driver.
	Description string `json:"description"`
	// Installed lists the installed versions of this driver, if any.
	Installed []string `json:"installed,omitempty"`
	// Registry is the source registry name, if not the default.
	Registry string `json:"registry,omitempty"`
	// Deprecated is whether the registry marks the driver as deprecated.
	Deprecated bool `json:"deprecated,omitempty"`
}

// SearchDriverVerbose is a single driver entry in a verbose search response.
// It corresponds to the verbose output struct in cmd/dbc/search.go.
type SearchDriverVerbose struct {
	// Driver is the driver identifier path.
	Driver string `json:"driver"`
	// Title is the human-readable display name of the driver.
	Title string `json:"title"`
	// Description is a human-readable summary of the driver.
	Description string `json:"description"`
	// License is the SPDX license identifier for the driver.
	License string `json:"license"`
	// Registry is the source registry name, if not the default.
	Registry string `json:"registry,omitempty"`
	// InstalledVersions maps platform tuple to a list of installed versions.
	InstalledVersions map[string][]string `json:"installed_versions,omitempty"`
	// Deprecated is whether the registry marks the driver as deprecated.
	Deprecated bool `json:"deprecated,omitempty"`
	// DeprecationMessage is the registry's message about the deprecation,
	// if it gives one.
	DeprecationMessage string `json:"deprecation_message,omitempty"`
	// AvailableVersions lists all versions available for the current platform.
	AvailableVersions []string `json:"available_versions,omitempty"`
	// YankedVersions lists the versions of AvailableVersions that the
	// registry has yanked. dbc installs them only when a request names the
	// complete version.
	YankedVersions []string `json:"yanked_versions,omitempty"`
}

// SearchResponse is the top-level JSON payload for the search command. The
// drivers field is raw JSON to accommodate both SearchDriverBasic and
// SearchDriverVerbose slices without a common interface.
type SearchResponse struct {
	// Drivers is the raw JSON array of driver entries (basic or verbose).
	Drivers json.RawMessage `json:"drivers"`
	// Warning is an optional message when some registries were unavailable.
	Warning string `json:"warning,omitempty"`
}

// -----------------------------------------------------------------------------
// Info
// -----------------------------------------------------------------------------

// DriverInfo is the JSON payload for the info command.
// It corresponds to the inline struct in cmd/dbc/info.go.
type DriverInfo struct {
	// Driver is the driver identifier path.
	Driver string `json:"driver"`
	// Version is the version that dbc install with the same arguments would
	// select for this platform. With no constraint, it is the newest stable
	// one that is not yanked.
	Version string `json:"version"`
	// RegistryURL is the base URL of the registry that version comes from,
	// without credentials or query.
	RegistryURL string `json:"registry_url,omitempty"`
	// Title is the human-readable display name of the driver.
	Title string `json:"title"`
	// License is the SPDX license identifier.
	License string `json:"license"`
	// Description is a detailed description of the driver.
	Description string `json:"description"`
	// DocsURL is the URL of the driver's documentation, or empty if none.
	DocsURL string `json:"docs_url"`
	// Packages lists the platform tuples that Version is published for. It is
	// an empty list, never null, when there are none.
	Packages []string `json:"packages"`
	// Notices reports registry status of the driver or Version, such as a
	// deprecation.
	Notices []Notice `json:"notices,omitempty"`
}

// -----------------------------------------------------------------------------
// List (installed drivers)
// -----------------------------------------------------------------------------

// ListDriverEntry is a single installed driver entry in a list response.
type ListDriverEntry struct {
	// Driver is the driver identifier path.
	Driver string `json:"driver"`
	// Name is the human-readable driver name from its manifest.
	Name string `json:"name"`
	// Version is the installed driver version string.
	Version string `json:"version"`
	// Level is the config level where the driver is installed: "system", "user", or "env".
	Level string `json:"level"`
	// Location is the filesystem path containing the driver's manifest.
	Location string `json:"location"`
}

// ListResponse is the top-level JSON payload for the list command.
type ListResponse struct {
	// Drivers is the list of installed drivers across all inspected config levels.
	Drivers []ListDriverEntry `json:"drivers"`
}

// -----------------------------------------------------------------------------
// Registry list
// -----------------------------------------------------------------------------

// RegistryListResponse is the JSON payload of `dbc registry list`.
type RegistryListResponse struct {
	// Registries are the registries drivers are resolved from, in the order
	// of their resolution. It is empty when every registry is excluded.
	Registries []RegistryListEntry `json:"registries"`
}

// RegistryListEntry is one registry of a registry list.
type RegistryListEntry struct {
	// Name is the name the configuration gives the registry, if any.
	Name string `json:"name,omitempty"`
	// URL is the configured base URL of the registry, without user
	// information, query or fragment.
	URL string `json:"url"`
	// Origin is where the registry is configured: "project", "user",
	// "built-in", or "environment" (DBC_BASE_URL).
	Origin string `json:"origin"`
	// Signer is how packages from the registry are verified.
	Signer Signer `json:"signer"`
	// Error is set when the registry's signing key could not be loaded. Its
	// code is "signing_key_unavailable" and its message a short reason that
	// never names the key file.
	Error *ErrorResponse `json:"error,omitempty"`
}

// Signer describes how packages from a source are verified.
type Signer struct {
	// Type is "openpgp" for packages signed with an OpenPGP key, or "none"
	// for a source declared unsigned.
	Type string `json:"type"`
	// SigningKey is the name of the signing key definition, if any.
	SigningKey string `json:"signing_key,omitempty"`
	// Fingerprint is the fingerprint of the key's primary key, in lower-case
	// hex, when the key could be loaded.
	Fingerprint string `json:"fingerprint,omitempty"`
}

// -----------------------------------------------------------------------------
// Signing key list
// -----------------------------------------------------------------------------

// SigningKeyListResponse is the JSON payload of `dbc signing-key list`.
type SigningKeyListResponse struct {
	// SigningKeys are the signing key definitions: the project's, the
	// user's, then the built-in ones, each by name.
	SigningKeys []SigningKeyListEntry `json:"signing_keys"`
}

// SigningKeyListEntry is one signing key definition of a signing key list.
type SigningKeyListEntry struct {
	// Name is the name of the definition.
	Name string `json:"name"`
	// Type is the key type; "openpgp" is the only one.
	Type string `json:"type"`
	// Origin is where the key is defined: "project", "user", or "built-in".
	Origin string `json:"origin"`
	// Fingerprint is the fingerprint of the key's primary key, in lower-case
	// hex, when the key could be loaded.
	Fingerprint string `json:"fingerprint,omitempty"`
	// Error is set when the key could not be loaded, as for
	// RegistryListEntry.
	Error *ErrorResponse `json:"error,omitempty"`
}

// -----------------------------------------------------------------------------
// Init / Add / Remove (driver list management)
// -----------------------------------------------------------------------------

// InitResponse is the JSON payload emitted when a driver list file is initialised.
type InitResponse struct {
	// DriverListPath is the filesystem path of the created or existing driver list.
	DriverListPath string `json:"driver_list_path"`
	// Created is true when the file was newly created, false if it already existed.
	Created bool `json:"created"`
}

// AddResponseDriver carries the driver entry that was appended to the driver list.
type AddResponseDriver struct {
	// Name is the driver identifier.
	Name string `json:"name"`
	// VersionConstraint is the optional semver constraint that was recorded.
	VersionConstraint string `json:"version_constraint,omitempty"`
	// Notices are the registry's notices about the version that the
	// constraint currently selects, such as a deprecation or a yank.
	Notices []Notice `json:"notices,omitempty"`
}

// AddResponse is the JSON payload emitted after adding drivers to a driver list.
type AddResponse struct {
	// DriverListPath is the filesystem path of the driver list that was modified.
	DriverListPath string `json:"driver_list_path"`
	// Drivers lists every driver entry that was added or updated.
	Drivers []AddResponseDriver `json:"drivers"`
}

// RemoveResponseDriver carries the driver entry that was removed from the list.
type RemoveResponseDriver struct {
	// Name is the driver identifier.
	Name string `json:"name"`
}

// RemoveResponse is the JSON payload emitted after removing a driver from a list.
type RemoveResponse struct {
	// DriverListPath is the filesystem path of the driver list that was modified.
	DriverListPath string `json:"driver_list_path"`
	// Driver is the entry that was removed.
	Driver RemoveResponseDriver `json:"driver"`
}

// -----------------------------------------------------------------------------
// Sync
// -----------------------------------------------------------------------------

// SyncProgressEvent is a single NDJSON line in the sync progress stream.
type SyncProgressEvent struct {
	// Phase is the current sync step: "resolving", "downloading", "verifying", or "installed".
	Phase string `json:"phase"`
	// Driver is the driver identifier being synced.
	Driver string `json:"driver"`
	// Bytes is the number of bytes transferred so far (downloading phase only).
	Bytes int64 `json:"bytes,omitempty"`
	// Total is the expected total byte count (downloading phase only).
	Total int64 `json:"total,omitempty"`
	// Version is the resolved version string (available after resolving phase).
	Version string `json:"version,omitempty"`
}

// SyncedDriver records a driver that was successfully installed or skipped during sync.
type SyncedDriver struct {
	// Name is the driver identifier.
	Name string `json:"name"`
	// Version is the version that was installed or already present.
	Version string `json:"version"`
	// SignatureVerified reports, for a newly installed driver, whether dbc
	// verified the driver library's signature: false when signature
	// verification was skipped or the source was configured as unsigned. It
	// is omitted for a skipped driver.
	SignatureVerified *bool `json:"signature_verified,omitempty"`
	// Notices are the registry's notices about a driver resolved anew, such
	// as a deprecation or a yank. A replayed lock entry has none.
	Notices []Notice `json:"notices,omitempty"`
}

// SyncError records a driver that failed to install during sync.
type SyncError struct {
	// Name is the driver identifier.
	Name string `json:"name"`
	// Error is a human-readable description of the failure.
	Error string `json:"error"`
}

// SyncStatus is the final JSON payload emitted after a sync operation completes.
type SyncStatus struct {
	// Installed lists drivers that were newly installed.
	Installed []SyncedDriver `json:"installed"`
	// Skipped lists drivers that were already present and required no action.
	Skipped []SyncedDriver `json:"skipped"`
	// Errors lists drivers that failed to install.
	Errors []SyncError `json:"errors"`
}

// -----------------------------------------------------------------------------
// Lock
// -----------------------------------------------------------------------------

// LockedDriver records a driver pinned in the lock file by the lock command.
type LockedDriver struct {
	// Name is the driver identifier.
	Name string `json:"name"`
	// Version is the version recorded in the lock file.
	Version string `json:"version"`
	// Notices are the registry's notices about a driver resolved anew, such
	// as a deprecation or a yank. A replayed lock entry has none.
	Notices []Notice `json:"notices,omitempty"`
}

// LockStatus is the final JSON payload emitted after the lock command wrote the
// lock file (kind "lock.status").
type LockStatus struct {
	// LockFilePath is the filesystem path of the lock file that was written.
	LockFilePath string `json:"lock_file_path"`
	// Drivers lists every driver pinned in the lock file, sorted by name.
	Drivers []LockedDriver `json:"drivers"`
}

// -----------------------------------------------------------------------------
// Auth
// -----------------------------------------------------------------------------

// AuthDeviceCodeEvent is the JSON payload emitted during OAuth device-code flow.
// The CLI emits this once so the user can open a browser to complete auth.
type AuthDeviceCodeEvent struct {
	// VerificationURI is the URL the user should visit to authorise the device.
	VerificationURI string `json:"verification_uri"`
	// VerificationURIComplete is the URL with the user code pre-filled.
	VerificationURIComplete string `json:"verification_uri_complete"`
	// UserCode is the short code the user must enter at the verification URI.
	UserCode string `json:"user_code"`
	// ExpiresIn is the number of seconds until the code expires.
	ExpiresIn int `json:"expires_in"`
	// Interval is the minimum polling interval in seconds.
	Interval int `json:"interval"`
}

// AuthLoginResponse is the JSON payload emitted after an auth login attempt.
type AuthLoginResponse struct {
	// Status is the outcome: "success" or "failed".
	Status string `json:"status"`
	// Registry is the registry URL that was authenticated against.
	Registry string `json:"registry"`
	// Message is an optional detail string (e.g. failure reason).
	Message string `json:"message,omitempty"`
}

// AuthLogoutResponse is the JSON payload emitted after an auth logout.
type AuthLogoutResponse struct {
	// Status is the outcome: "success" or "error".
	Status string `json:"status"`
	// Registry is the registry URL from which credentials were removed.
	Registry string `json:"registry"`
}

// AuthLicenseInstallResponse is the JSON payload emitted after installing a license file.
type AuthLicenseInstallResponse struct {
	// Status is the outcome: "success" or "error".
	Status string `json:"status"`
	// LicensePath is the filesystem path where the license was written.
	LicensePath string `json:"license_path"`
}

// AuthRegistryStatus describes the authentication state for a single registry.
type AuthRegistryStatus struct {
	// URL is the registry URL.
	URL string `json:"url"`
	// Authenticated indicates whether valid credentials exist for this registry.
	Authenticated bool `json:"authenticated"`
	// AuthType is the credential type in use: "oauth" or "api_key". Empty when not authenticated.
	AuthType string `json:"auth_type,omitempty"`
	// LicenseValid indicates whether a valid Columnar license is present.
	LicenseValid bool `json:"license_valid"`
}

// AuthStatus is the JSON payload for the auth status command. It summarises
// the authentication state across all known registries.
type AuthStatus struct {
	// Registries lists the status for each known registry.
	Registries []AuthRegistryStatus `json:"registries"`
}

// -----------------------------------------------------------------------------
// Upgrade
// -----------------------------------------------------------------------------

// UpgradeResponse is the plan and any execution results for dbc upgrade.
type UpgradeResponse struct {
	Level     string       `json:"level"`
	DryRun    bool         `json:"dry_run"`
	Cancelled bool         `json:"cancelled,omitempty"`
	Drivers   []UpgradeRow `json:"drivers"`
}

// UpgradeRow carries one driver's plan and, if attempted, execution result.
type UpgradeRow struct {
	Driver           string          `json:"driver"`
	CurrentVersion   string          `json:"current_version,omitempty"`
	CandidateVersion string          `json:"candidate_version,omitempty"`
	Source           string          `json:"source,omitempty"`
	Status           string          `json:"status"`
	Reason           string          `json:"reason"`
	Message          string          `json:"message,omitempty"`
	Warning          *UpgradeWarning `json:"warning,omitempty"`
	// Notices are the registry's notices about the candidate, such as a
	// deprecation or a yank. They do not change the plan.
	Notices []Notice       `json:"notices,omitempty"`
	Result  *UpgradeResult `json:"result,omitempty"`
}

// UpgradeWarning describes a limitation of an actionable plan row.
type UpgradeWarning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// UpgradeResult reports the outcome of one planned replacement.
type UpgradeResult struct {
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// -----------------------------------------------------------------------------
// Error
// -----------------------------------------------------------------------------

// ErrorResponse is the JSON payload emitted when a command fails with an error.
// It is used in place of all other payloads when Kind == "error".
type ErrorResponse struct {
	// Code is a machine-readable error identifier (e.g. "not_found", "permission_denied").
	Code string `json:"code"`
	// Message is a human-readable error description.
	Message string `json:"message"`
	// OwnerPID is the PID of the process holding a lock, when applicable.
	OwnerPID int `json:"owner_pid,omitempty"`
}

// LockValidationErrorResponse is the error payload of dbc sync --locked when
// the lock file does not match the driver list or the configuration does not
// accept it. Its code is "lock_validation_failed". Both lists are always
// present, empty when there is no problem of that kind, and their entries are
// display text, not a stable format.
type LockValidationErrorResponse struct {
	ErrorResponse
	// Mismatches lists the differences between the lock file and the driver
	// list, which dbc lock would resolve.
	Mismatches []string `json:"mismatches"`
	// Trust lists what the configuration does not accept in the lock file,
	// such as a signer that it no longer trusts. An entry is the full error
	// text for one driver and can run to several sentences, including how to
	// fix it.
	Trust []string `json:"trust"`
}
