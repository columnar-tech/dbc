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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/columnar-tech/dbc/internal/hostpath"

	"github.com/Masterminds/semver/v3"
)

const (
	packageInstallReceiptFilename = "dbc-install-receipt.json"
	packageInstallReceiptVersion  = 1
	registrationFingerprintName   = "sha256"
	registrationFingerprintVer    = 1
	packageInstallReceiptMaxSize  = 16 * 1024
)

type packageRegistrationScope string

const (
	packageRegistrationFile           packageRegistrationScope = "file"
	packageRegistrationRegistryUser   packageRegistrationScope = "registry-user"
	packageRegistrationRegistrySystem packageRegistrationScope = "registry-system"
)

// packageInstallReceipt records local ownership and integrity evidence.
// ArchiveSHA256 is the digest of the archive bytes dbc actually consumed and
// SignatureVerified and SignatureFilename record that the caller-supplied
// signature verifier succeeded before publication and which detached
// signature file it used; config itself does not guarantee the verification
// method, key, source trust, or provenance. Reuse must invoke a verifier again.
// InstallationRequest, when present, is the encoded InstallationRequest the
// installer passed: what a later update should keep, not evidence. It is read
// separately, so a request dbc cannot interpret does not invalidate the
// ownership evidence.
type packageInstallReceipt struct {
	SchemaVersion                int                      `json:"schema_version"`
	RegistrationScope            packageRegistrationScope `json:"registration_scope"`
	RuntimeID                    string                   `json:"runtime_id"`
	DriverVersion                string                   `json:"driver_version"`
	Platform                     string                   `json:"platform"`
	Generation                   string                   `json:"generation"`
	OwnedLibraryFilename         string                   `json:"owned_library_filename"`
	OwnedLibrarySHA256           string                   `json:"owned_library_sha256"`
	ArchiveSHA256                string                   `json:"archive_sha256"`
	SignatureVerified            bool                     `json:"signature_verified"`
	SignatureFilename            string                   `json:"signature_filename,omitempty"`
	RegistrationFingerprintAlgo  string                   `json:"registration_fingerprint_algorithm"`
	RegistrationFingerprintVer   int                      `json:"registration_fingerprint_version"`
	RegistrationFingerprintValue string                   `json:"registration_fingerprint"`
	InstallationRequest          rawInstallationRequest   `json:"installation_request,omitempty"`
}

type registrationFingerprintDTO struct {
	Version    int                         `json:"version"`
	RuntimeID  string                      `json:"runtime_id"`
	Platform   string                      `json:"platform"`
	Source     string                      `json:"source"`
	Name       string                      `json:"name"`
	Publisher  string                      `json:"publisher"`
	License    string                      `json:"license"`
	Entrypoint string                      `json:"entrypoint"`
	DriverVer  string                      `json:"driver_version"`
	ADBCVer    *string                     `json:"adbc_version,omitempty"`
	Features   *registrationFeatureSetsDTO `json:"features,omitempty"`
	Shared     string                      `json:"shared"`
}

type registrationFeatureSetsDTO struct {
	Supported   []string `json:"supported"`
	Unsupported []string `json:"unsupported"`
}

var packagePlatformPattern = regexp.MustCompile(`^[a-z0-9]+_[a-z0-9]+$`)

const packageGenerationNamePrefix = ".dbc-package-g-"

func packageGenerationPrefix(runtimeID string) (string, error) {
	if err := validatePackageFilename(runtimeID); err != nil {
		return "", err
	}
	return packageGenerationNamePrefix + strconv.Itoa(len([]byte(runtimeID))) + "-" + runtimeID + "-", nil
}

func parsePackageGenerationName(name string) (string, bool) {
	if !strings.HasPrefix(name, packageGenerationNamePrefix) {
		return "", false
	}
	rest := strings.TrimPrefix(name, packageGenerationNamePrefix)
	separator := strings.IndexByte(rest, '-')
	if separator <= 0 {
		return "", false
	}
	lengthText := rest[:separator]
	length, err := strconv.Atoi(lengthText)
	if err != nil || length <= 0 || strconv.Itoa(length) != lengthText {
		return "", false
	}
	identityAndSuffix := rest[separator+1:]
	if len(identityAndSuffix) <= length || identityAndSuffix[length] != '-' {
		return "", false
	}
	runtimeID := identityAndSuffix[:length]
	if !utf8.ValidString(runtimeID) || validatePackageFilename(runtimeID) != nil || identityAndSuffix[length+1:] == "" {
		return "", false
	}
	return runtimeID, true
}

func validPackageRegistrationScope(scope packageRegistrationScope) bool {
	switch scope {
	case packageRegistrationFile, packageRegistrationRegistryUser, packageRegistrationRegistrySystem:
		return true
	default:
		return false
	}
}

func makePackageInstallReceipt(cfg Config, stagingDir, generation, runtimeID, platform string, info DriverInfo, ownedLibraryFilename string) (packageInstallReceipt, error) {
	scope, err := packageRegistrationScopeForConfig(cfg)
	if err != nil {
		return packageInstallReceipt{}, fmt.Errorf("resolve package registration scope: %w", err)
	}
	if err := validatePackageFilename(runtimeID); err != nil {
		return packageInstallReceipt{}, fmt.Errorf("invalid runtime ID: %w", err)
	}
	if !packagePlatformPattern.MatchString(platform) {
		return packageInstallReceipt{}, fmt.Errorf("invalid package platform %q", platform)
	}
	if info.Version == nil {
		return packageInstallReceipt{}, errors.New("package has no driver version")
	}
	if info.ID != runtimeID {
		return packageInstallReceipt{}, errors.New("package runtime ID does not match receipt ID")
	}
	if err := validateOwnedPackageFilename(ownedLibraryFilename); err != nil {
		return packageInstallReceipt{}, fmt.Errorf("invalid owned library filename: %w", err)
	}
	file, err := os.Open(hostpath.Join(stagingDir, ownedLibraryFilename))
	if err != nil {
		return packageInstallReceipt{}, fmt.Errorf("open package library for receipt: %w", err)
	}
	digest, copyErr := hashSHA256(file)
	closeErr := file.Close()
	if copyErr != nil {
		return packageInstallReceipt{}, fmt.Errorf("hash package library for receipt: %w", copyErr)
	}
	if closeErr != nil {
		return packageInstallReceipt{}, fmt.Errorf("close package library after hashing: %w", closeErr)
	}
	libraryHash := hex.EncodeToString(digest)
	fingerprint, err := runtimeRegistrationFingerprint(cfg, runtimeID, platform, info, ownedLibraryFilename)
	if err != nil {
		return packageInstallReceipt{}, err
	}
	return packageInstallReceipt{
		SchemaVersion:                packageInstallReceiptVersion,
		RegistrationScope:            scope,
		RuntimeID:                    runtimeID,
		DriverVersion:                info.Version.String(),
		Platform:                     platform,
		Generation:                   generation,
		OwnedLibraryFilename:         ownedLibraryFilename,
		OwnedLibrarySHA256:           libraryHash,
		RegistrationFingerprintAlgo:  registrationFingerprintName,
		RegistrationFingerprintVer:   registrationFingerprintVer,
		RegistrationFingerprintValue: fingerprint,
	}, nil
}

// hashSHA256 returns the SHA-256 digest of everything read from r.
func hashSHA256(r io.Reader) ([]byte, error) {
	hash := sha256.New()
	_, err := io.Copy(hash, r)
	return hash.Sum(nil), err
}

func runtimeRegistrationFingerprint(cfg Config, runtimeID, platform string, info DriverInfo, ownedLibraryFilename string) (string, error) {
	if info.Version == nil {
		return "", errors.New("runtime registration has no driver version")
	}
	if err := validateOwnedPackageFilename(ownedLibraryFilename); err != nil {
		return "", fmt.Errorf("invalid package library identity: %w", err)
	}
	dto := registrationFingerprintDTO{
		Version:    registrationFingerprintVer,
		RuntimeID:  runtimeID,
		Platform:   platform,
		Source:     info.Source,
		Name:       info.Name,
		Publisher:  info.Publisher,
		License:    info.License,
		Entrypoint: info.Driver.Entrypoint,
		DriverVer:  info.Version.String(),
		Shared:     ownedLibraryFilename,
	}
	if registrationFingerprintIncludesADBC(cfg) {
		features := registrationFeatureSetsDTO{
			Supported:   normalizeRegistrationFeatures(info.AdbcInfo.Features.Supported),
			Unsupported: normalizeRegistrationFeatures(info.AdbcInfo.Features.Unsupported),
		}
		dto.Features = &features
		if info.AdbcInfo.Version != nil {
			version := info.AdbcInfo.Version.String()
			dto.ADBCVer = &version
		}
	}
	data, err := json.Marshal(dto)
	if err != nil {
		return "", fmt.Errorf("encode runtime registration fingerprint: %w", err)
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]), nil
}

func normalizeRegistrationFeatures(features []string) []string {
	if len(features) == 0 {
		return []string{}
	}
	unique := make(map[string]struct{}, len(features))
	for _, feature := range features {
		unique[feature] = struct{}{}
	}
	result := make([]string, 0, len(unique))
	for feature := range unique {
		result = append(result, feature)
	}
	sort.Strings(result)
	return result
}

func writePackageInstallReceipt(stagingDir string, receipt packageInstallReceipt) error {
	data, err := json.Marshal(receipt)
	if err != nil {
		return fmt.Errorf("encode package install receipt: %w", err)
	}
	data = append(data, '\n')
	if len(data) > packageInstallReceiptMaxSize {
		return fmt.Errorf("package install receipt exceeds maximum size of %d bytes: got %d", packageInstallReceiptMaxSize, len(data))
	}
	path := hostpath.Join(stagingDir, packageInstallReceiptFilename)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create package install receipt: %w", err)
	}
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil {
		return fmt.Errorf("write package install receipt: %w", writeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close package install receipt: %w", closeErr)
	}
	return nil
}

// readPackageInstallReceiptAtRoot reads ownership evidence relative to an
// already verified generation handle. Cleanup keeps this handle open through
// the subsequent payload deletion so it never reopens a checked pathname.
func readPackageInstallReceiptAtRoot(generationRoot *os.Root, generationName string) (packageInstallReceipt, bool) {
	receipt, _, ok := readPackageInstallReceiptWithBytes(generationRoot, generationName)
	return receipt, ok
}

func readPackageInstallReceiptWithBytes(generationRoot *os.Root, generationName string) (packageInstallReceipt, []byte, bool) {
	var empty packageInstallReceipt
	info, err := generationRoot.Lstat(packageInstallReceiptFilename)
	if err != nil || !info.Mode().IsRegular() {
		return empty, nil, false
	}
	file, err := generationRoot.Open(packageInstallReceiptFilename)
	if err != nil {
		return empty, nil, false
	}
	defer file.Close()
	openedInfo, err := file.Stat()
	if err != nil || !openedInfo.Mode().IsRegular() || !os.SameFile(info, openedInfo) {
		return empty, nil, false
	}
	data, err := io.ReadAll(io.LimitReader(file, packageInstallReceiptMaxSize+1))
	if err != nil || len(data) > packageInstallReceiptMaxSize {
		return empty, nil, false
	}
	var receipt packageInstallReceipt
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&receipt) != nil {
		return empty, nil, false
	}
	if decoder.Decode(new(any)) != io.EOF {
		return empty, nil, false
	}
	if !validPackageInstallReceiptForGeneration(receipt, generationName) {
		return empty, nil, false
	}
	return receipt, data, true
}

func validPackageInstallReceiptForGeneration(receipt packageInstallReceipt, generationName string) bool {
	if receipt.SchemaVersion != packageInstallReceiptVersion || receipt.RegistrationFingerprintAlgo != registrationFingerprintName || receipt.RegistrationFingerprintVer != registrationFingerprintVer {
		return false
	}
	if validatePackageFilename(receipt.RuntimeID) != nil || !packagePlatformPattern.MatchString(receipt.Platform) || !validPackageRegistrationScope(receipt.RegistrationScope) {
		return false
	}
	version, err := semver.NewVersion(receipt.DriverVersion)
	if err != nil || version.String() != receipt.DriverVersion {
		return false
	}
	generationRuntimeID, validGeneration := parsePackageGenerationName(generationName)
	if receipt.Generation != generationName || !validGeneration || !sameRuntimeID(generationRuntimeID, receipt.RuntimeID) {
		return false
	}
	if len(receipt.RegistrationFingerprintValue) != sha256.Size*2 {
		return false
	}
	if _, err := hex.DecodeString(receipt.RegistrationFingerprintValue); err != nil || strings.ToLower(receipt.RegistrationFingerprintValue) != receipt.RegistrationFingerprintValue {
		return false
	}
	if validateOwnedPackageFilename(receipt.OwnedLibraryFilename) != nil || len(receipt.OwnedLibrarySHA256) != sha256.Size*2 {
		return false
	}
	if _, err := hex.DecodeString(receipt.OwnedLibrarySHA256); err != nil || strings.ToLower(receipt.OwnedLibrarySHA256) != receipt.OwnedLibrarySHA256 {
		return false
	}
	if receipt.ArchiveSHA256 != "" && !validArchiveSHA256(receipt.ArchiveSHA256) {
		return false
	}
	return true
}

func validateOwnedPackageFilename(name string) error {
	if err := validatePackageFilename(name); err != nil {
		return err
	}
	if strings.EqualFold(name, packageInstallReceiptFilename) {
		return fmt.Errorf("package library filename %q is reserved", name)
	}
	return nil
}
