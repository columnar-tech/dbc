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

// Build writes a package archive, replacing an existing one of the same name
// once the structure and MANIFEST of the new one passed the checks that dbc
// install makes. It does not verify signatures. The archive depends on nothing
// but the options, the contents of the input files and the library's file
// name, so the same dbc binary builds the same bytes again.
//
// The archive and its checksum file are saved one after the other. If saving
// the checksum file fails, the new archive is already in place. Builds of the
// same package must not run at the same time.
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

	libraryName := filepath.Base(opts.LibraryPath)
	var signatureName string
	if opts.SignaturePath != "" {
		signatureName = libraryName + ".sig"
	}
	var inputs []input
	defer func() {
		for _, in := range inputs {
			in.file.Close()
		}
	}()
	open := func(kind, path string) (input, error) {
		in, err := openInput(kind, path)
		if err == nil {
			inputs = append(inputs, in)
		}
		return in, err
	}

	library, err := open("driver library", opts.LibraryPath)
	if err != nil {
		return Result{}, err
	}
	files := []member{library.member(libraryName)}
	for _, f := range []struct{ name, kind, path string }{
		{signatureName, "signature file", opts.SignaturePath},
		{"LICENSE", "license file", opts.LicensePath},
		{"NOTICE", "notice file", opts.NoticePath},
	} {
		if f.path == "" {
			continue
		}
		in, err := open(f.kind, f.path)
		if err != nil {
			return Result{}, err
		}
		files = append(files, in.member(f.name))
	}

	var template []byte
	if opts.ManifestTemplatePath != "" {
		in, err := open("manifest template", opts.ManifestTemplatePath)
		if err != nil {
			return Result{}, err
		}
		if template, err = io.ReadAll(in.file); err != nil {
			return Result{}, fmt.Errorf("could not read the manifest template: %w", err)
		}
	}
	manifest, err := buildManifest(template, manifestValues{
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
	}, files...)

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
	for _, output := range []string{result.ArchivePath, result.ChecksumPath} {
		if err := checkOutput(output, inputs); err != nil {
			return Result{}, err
		}
	}
	info, err := writePackage(archivePath, opts.Checksum, members, func(m config.Manifest) error {
		// The values that dbc install reads must be the ones reported here.
		if !resolution.SameVersion(m.Version, version) || m.Files.Driver != libraryName || m.Files.Signature != signatureName {
			return errors.New("its MANIFEST does not have the values that dbc filled in")
		}
		return nil
	})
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

// member is a file of the archive.
type member struct {
	name    string
	size    int64
	content io.Reader
}

// input is an open input file.
type input struct {
	kind string
	path string
	file *os.File
	info fs.FileInfo
}

func (in input) member(name string) member {
	return member{name: name, size: in.info.Size(), content: in.file}
}

// openInput opens an input file. An empty file is always a mistake.
func openInput(kind, path string) (input, error) {
	// Check before opening, which can block for a named pipe.
	info, err := os.Stat(path)
	if err != nil {
		return input{}, fmt.Errorf("could not open the %s: %w", kind, err)
	}
	if !info.Mode().IsRegular() {
		return input{}, fmt.Errorf("the %s %s is not a regular file", kind, path)
	}
	f, err := os.Open(path)
	if err != nil {
		return input{}, fmt.Errorf("could not open the %s: %w", kind, err)
	}
	// The path may name another file by now, so describe the open one.
	info, err = f.Stat()
	switch {
	case err != nil:
		err = fmt.Errorf("could not inspect the %s: %w", kind, err)
	case !info.Mode().IsRegular():
		err = fmt.Errorf("the %s %s is not a regular file", kind, path)
	case info.Size() == 0:
		err = fmt.Errorf("the %s %s is empty", kind, path)
	}
	if err != nil {
		f.Close()
		return input{}, err
	}
	return input{kind: kind, path: path, file: f, info: info}, nil
}

// checkOutput returns an error if output is a directory, or if writing to it
// would replace an input file. output is empty when it is not written.
func checkOutput(output string, inputs []input) error {
	if output == "" {
		return nil
	}
	// Lstat, because a symbolic link to a directory is itself replaced.
	if info, err := os.Lstat(output); err == nil && info.IsDir() {
		return fmt.Errorf("could not write %s: it is a directory", output)
	}
	info, err := os.Stat(output)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("could not check for an existing file: %w", err)
	}
	for _, in := range inputs {
		if os.SameFile(info, in.info) {
			return fmt.Errorf("the %s %s would be replaced by the output file %s", in.kind, in.path, output)
		}
	}
	return nil
}

// writePackage writes the archive, and its checksum file if requested. Both
// are finished in a temporary directory next to their destination first, so
// existing files are only touched once there is a package to replace them.
// check is given the MANIFEST as dbc install reads it.
func writePackage(archivePath string, checksum bool, members []member, check func(config.Manifest) error) (_ config.PackageArchiveInfo, err error) {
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
	tempArchive := filepath.Join(tempDir, name)
	defer func() {
		// Remove only what was created here, and nothing recursively:
		// replacePair may leave a file of the user in the directory.
		os.Remove(tempArchive)
		os.Remove(checksumPath(tempArchive))
		if removeErr := os.Remove(tempDir); removeErr != nil && err == nil {
			err = fmt.Errorf("saved the package, but could not remove the temporary directory: %w", removeErr)
		}
	}()

	info, err := writeArchive(tempArchive, members, check)
	if err != nil {
		return none, err
	}
	if !checksum {
		if err := os.Rename(tempArchive, archivePath); err != nil {
			return none, fmt.Errorf("could not save the package: %w", err)
		}
		return info, nil
	}
	// The format of GNU sha256sum, so files of several archives can be
	// concatenated.
	line := info.ArchiveSHA256 + "  " + name + "\n"
	if err := os.WriteFile(checksumPath(tempArchive), []byte(line), 0o666); err != nil {
		return none, fmt.Errorf("could not write the checksum file: %w", err)
	}
	if err := replacePair(tempArchive, archivePath, filepath.Join(tempDir, "previous.sha256")); err != nil {
		return none, err
	}
	return info, nil
}

// replacePair moves an archive and its checksum file from tempArchive to
// archivePath. It first moves an existing checksum file to previous, so that
// the archive is not left with the checksum of another one, and tries to move
// it back if the archive cannot be replaced.
func replacePair(tempArchive, archivePath, previous string) error {
	err := os.Rename(checksumPath(archivePath), previous)
	hasPrevious := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("could not replace the checksum file: %w", err)
	}
	if err := os.Rename(tempArchive, archivePath); err != nil {
		err = fmt.Errorf("could not save the package: %w", err)
		if hasPrevious {
			if restoreErr := os.Rename(previous, checksumPath(archivePath)); restoreErr != nil {
				err = errors.Join(err, fmt.Errorf("could not restore the checksum file, which is now %s: %w", previous, restoreErr))
			}
		}
		return err
	}
	if err := os.Rename(checksumPath(tempArchive), checksumPath(archivePath)); err != nil {
		err = fmt.Errorf("saved the package, but could not save its checksum file: %w", err)
		if hasPrevious {
			err = errors.Join(err, os.Remove(previous))
		}
		return err
	}
	if hasPrevious {
		if err := os.Remove(previous); err != nil {
			return fmt.Errorf("saved the package, but could not remove the old checksum file: %w", err)
		}
	}
	return nil
}

// writeArchive writes the archive to path and checks its structure and
// MANIFEST as dbc install does.
func writeArchive(path string, members []member, check func(config.Manifest) error) (config.PackageArchiveInfo, error) {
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
	if err == nil {
		err = check(info.Manifest)
	}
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
