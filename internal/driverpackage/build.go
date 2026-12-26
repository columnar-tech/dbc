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

// Package driverpackage builds dbc package archives from driver libraries.
package driverpackage

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc/config"
	"github.com/columnar-tech/dbc/internal/resolution"
)

// platforms are the targets that packages can be built for. A tuple that
// merely parses may be a misspelling, and HTTP sources cannot address musl or
// architecture variants, so only these are accepted.
var platforms = []string{
	"linux_amd64", "linux_arm64",
	"macos_amd64", "macos_arm64",
	"windows_amd64", "windows_arm64",
}

// idRE is stricter than config.ValidateDriverID, which existing packages must
// keep passing: it leaves out characters that need escaping in a URL.
var idRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Options describes the package to build. Optional fields are empty when
// they are not given.
type Options struct {
	// ID is the driver ID, which starts the archive's file name.
	ID string
	// Version is the driver version: SemVer with an optional leading v.
	Version string
	// Platform is the platform tuple that the library runs on.
	Platform string
	// LibraryPath is the driver's shared library.
	LibraryPath string
	// ManifestTemplatePath is a TOML file to complete into the MANIFEST.
	ManifestTemplatePath string
	// Entrypoint replaces Driver.entrypoint of the template.
	Entrypoint string
	// LicensePath and NoticePath are packaged as LICENSE and NOTICE.
	LicensePath string
	NoticePath  string
	// SignaturePath is a detached signature of the library. It is packaged
	// as it is, without being verified.
	SignaturePath string
	// OutputDir is the directory to write to. It is created if necessary.
	OutputDir string
	// Checksum also writes a checksum file next to the archive.
	Checksum bool
}

// Result describes a package that was built.
type Result struct {
	// Version is the driver version without a leading v.
	Version string
	// Platform is the canonical platform tuple.
	Platform string
	// ArchivePath and ChecksumPath are in Options.OutputDir. ChecksumPath is
	// empty when no checksum file was requested.
	ArchivePath  string
	ChecksumPath string
	// ArchiveSHA256 and LibrarySHA256 are lowercase hex digests.
	ArchiveSHA256 string
	LibrarySHA256 string
	// SignatureFile is the name of the signature in the archive, or empty.
	SignatureFile string
}

// Build writes a package archive, replacing an existing one of the same name.
// The archive only gets its name after it passed the checks that dbc install
// makes. It depends on nothing but the options, the contents of the input
// files and the library's file name, so the same dbc binary builds the same
// bytes again.
func Build(opts Options) (Result, error) {
	if err := validateID(opts.ID); err != nil {
		return Result{}, err
	}
	version, err := parseVersion(opts.Version)
	if err != nil {
		return Result{}, err
	}
	platform, err := parsePlatform(opts.Platform)
	if err != nil {
		return Result{}, err
	}

	library, librarySize, err := openLibrary(opts.LibraryPath)
	if err != nil {
		return Result{}, err
	}
	defer library.Close()
	libraryName := filepath.Base(opts.LibraryPath)

	var signatureName string
	var attachments []member
	if opts.SignaturePath != "" {
		signatureName = libraryName + ".sig"
		m, err := readMember(signatureName, "signature", opts.SignaturePath)
		if err != nil {
			return Result{}, err
		}
		if m.size == 0 {
			return Result{}, fmt.Errorf("the signature file %s is empty", opts.SignaturePath)
		}
		attachments = append(attachments, m)
	}
	for _, f := range []struct{ name, kind, path string }{
		{"LICENSE", "license", opts.LicensePath},
		{"NOTICE", "notice", opts.NoticePath},
	} {
		if f.path == "" {
			continue
		}
		m, err := readMember(f.name, f.kind, f.path)
		if err != nil {
			return Result{}, err
		}
		attachments = append(attachments, m)
	}

	manifest, err := buildManifest(opts.ManifestTemplatePath, manifestValues{
		id:         opts.ID,
		version:    version.String(),
		entrypoint: opts.Entrypoint,
		library:    libraryName,
		signature:  signatureName,
	})
	if err != nil {
		return Result{}, err
	}
	members := append([]member{
		{name: "MANIFEST", size: int64(len(manifest)), content: bytes.NewReader(manifest)},
		{name: libraryName, size: librarySize, content: library},
	}, attachments...)

	archivePath := filepath.Join(opts.OutputDir, archiveName(opts.ID, platform, version))
	result := Result{
		Version:       version.String(),
		Platform:      platform,
		ArchivePath:   archivePath,
		SignatureFile: signatureName,
	}
	if opts.Checksum {
		result.ChecksumPath = checksumPath(archivePath)
	}
	info, err := writePackage(archivePath, opts.Checksum, members)
	if err != nil {
		return Result{}, err
	}
	result.ArchiveSHA256, result.LibrarySHA256 = info.ArchiveSHA256, info.LibrarySHA256
	return result, nil
}

func validateID(id string) error {
	if err := config.ValidateDriverID(id); err != nil {
		return err
	}
	if !idRE.MatchString(id) {
		return fmt.Errorf("invalid driver ID %q: use ASCII letters, digits, '.', '_' and '-', starting with a letter or digit", id)
	}
	return nil
}

func parseVersion(s string) (*semver.Version, error) {
	v, err := semver.StrictNewVersion(strings.TrimPrefix(s, "v"))
	if err != nil {
		return nil, fmt.Errorf("invalid driver version %q: it must be a full semantic version such as 1.2.0, with an optional leading v", s)
	}
	return v, nil
}

// parsePlatform returns the canonical spelling of a supported platform tuple.
func parsePlatform(tuple string) (string, error) {
	t, err := resolution.TargetFromPlatformTuple(tuple)
	if err != nil || !slices.Contains(platforms, t.PlatformTuple()) {
		return "", fmt.Errorf("cannot build a package for platform %q; the supported platforms are %s", tuple, strings.Join(platforms, ", "))
	}
	return t.PlatformTuple(), nil
}

// archiveName names an archive so that dbc install can tell the driver ID
// from it, and an HTTP source can address it with a url template.
func archiveName(id, platform string, version *semver.Version) string {
	return fmt.Sprintf("%s_%s_v%s.tar.gz", id, platform, version)
}

func checksumPath(archivePath string) string { return archivePath + ".sha256" }

func openLibrary(path string) (*os.File, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, fmt.Errorf("could not open the driver library: %w", err)
	}
	info, err := f.Stat()
	switch {
	case err != nil:
		err = fmt.Errorf("could not inspect the driver library: %w", err)
	case !info.Mode().IsRegular():
		err = fmt.Errorf("the driver library %s is not a regular file", path)
	case info.Size() == 0:
		err = fmt.Errorf("the driver library %s is empty", path)
	}
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, info.Size(), nil
}

// member is a file of the archive.
type member struct {
	name    string
	size    int64
	content io.Reader
}

func readMember(name, kind, path string) (member, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return member{}, fmt.Errorf("could not read the %s file: %w", kind, err)
	}
	return member{name: name, size: int64(len(data)), content: bytes.NewReader(data)}, nil
}

// writePackage writes the archive, and its checksum file if requested. Both
// are finished in a temporary directory next to their destination first, so a
// failure leaves existing files alone.
func writePackage(archivePath string, checksum bool, members []member) (_ config.PackageArchiveInfo, err error) {
	var none config.PackageArchiveInfo
	if !checksum {
		// Replacing only the archive would leave a checksum that does not
		// match it.
		stale := checksumPath(archivePath)
		if _, err := os.Lstat(stale); err == nil {
			return none, fmt.Errorf("%s already exists and would not match the new package; pass --checksum to replace it, or remove it", stale)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return none, fmt.Errorf("could not check for an existing checksum file: %w", err)
		}
	}

	outputDir, name := filepath.Split(archivePath)
	if outputDir == "" {
		outputDir = "."
	}
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return none, fmt.Errorf("could not create the output directory: %w", err)
	}
	tempDir, err := os.MkdirTemp(outputDir, ".dbc-package-build-")
	if err != nil {
		return none, fmt.Errorf("could not create a temporary directory: %w", err)
	}
	defer func() {
		if removeErr := os.RemoveAll(tempDir); removeErr != nil && err == nil {
			err = fmt.Errorf("could not remove the temporary directory: %w", removeErr)
		}
	}()

	tempArchive := filepath.Join(tempDir, name)
	info, err := writeArchive(tempArchive, members)
	if err != nil {
		return none, err
	}
	if checksum {
		// The format of GNU sha256sum, so files of several archives can be
		// concatenated.
		line := info.ArchiveSHA256 + "  " + name + "\n"
		if err := os.WriteFile(checksumPath(tempArchive), []byte(line), 0o666); err != nil {
			return none, fmt.Errorf("could not write the checksum file: %w", err)
		}
		// The archive goes last. If that fails, an older archive no longer
		// matches its checksum and is rejected rather than taken for the new
		// one.
		if err := os.Rename(checksumPath(tempArchive), checksumPath(archivePath)); err != nil {
			return none, fmt.Errorf("could not save the checksum file: %w", err)
		}
	}
	if err := os.Rename(tempArchive, archivePath); err != nil {
		return none, fmt.Errorf("could not save the package: %w", err)
	}
	return info, nil
}

// writeArchive writes the archive to path and checks it as dbc install does.
func writeArchive(path string, members []member) (config.PackageArchiveInfo, error) {
	var none config.PackageArchiveInfo
	f, err := os.Create(path)
	if err != nil {
		return none, fmt.Errorf("could not create the package: %w", err)
	}
	defer f.Close()
	if err := writeMembers(f, members); err != nil {
		return none, fmt.Errorf("could not write the package: %w", err)
	}
	info, err := config.InspectPackageArchive(f)
	if err != nil {
		return none, fmt.Errorf("the package would not be installable: %w", err)
	}
	if err := f.Close(); err != nil {
		return none, fmt.Errorf("could not write the package: %w", err)
	}
	return info, nil
}

// writeMembers writes a gzip-compressed tar archive without anything that
// differs between builds, such as times and owners.
func writeMembers(w io.Writer, members []member) error {
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	for _, m := range members {
		if err := tw.WriteHeader(&tar.Header{
			Typeflag: tar.TypeReg,
			Name:     m.name,
			Size:     m.size,
			Mode:     0o644,
			ModTime:  time.Unix(0, 0),
		}); err != nil {
			return err
		}
		if _, err := io.Copy(tw, m.content); err != nil {
			return fmt.Errorf("%s: %w", m.name, err)
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}
