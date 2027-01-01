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
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc/config"
	"github.com/columnar-tech/dbc/internal/resolution"
)

// isArchiveName reports whether name is the file name of a package archive.
func isArchiveName(name string) bool {
	return strings.HasSuffix(name, ".tar.gz") || strings.HasSuffix(name, ".tgz")
}

// looksLikeURL reports whether arg starts with a URL scheme and "://", so it
// names a URL rather than a driver or a local file. A one-letter scheme is a
// Windows drive, as in C://x.tar.gz.
func looksLikeURL(arg string) bool {
	scheme, _, found := strings.Cut(arg, "://")
	if !found || len(scheme) < 2 {
		return false
	}
	for i, r := range scheme {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		case i > 0 && (r >= '0' && r <= '9' || r == '+' || r == '-' || r == '.'):
		default:
			return false
		}
	}
	return true
}

// archiveDriverID returns the driver ID that the archive file name implies:
// the part before "_<platform>_<version>" or, as registries name archives by
// default, "_<platform>-<version>", where the platform denotes the host in any
// spelling and the version is SemVer with an optional leading v. Examples are
// mysql_linux_amd64_v1.0.0.tar.gz and, on an arm64 Mac,
// mysql_darwin_aarch64-1.0.0.tar.gz. For a local archive, lenient also
// accepts any version without a hyphen after the underscore, as dbc 0.3
// did. ok is false when the name has no such platform; the ID is then the
// whole name without its archive suffix.
func archiveDriverID(name string, lenient bool) (id string, ok bool) {
	return archiveDriverIDFor(name, config.PlatformTuple(), lenient)
}

// archiveDriverIDFor is archiveDriverID for the host platform tuple host.
// The version starts after the last underscore or hyphen that leaves a SemVer
// version, so a driver ID and a pre-release may contain hyphens. Before the
// version, the shortest platform that denotes the host is taken, so an ID may
// contain underscores and even a platform. A version that is not SemVer could
// hide a libc or variant, as in mysql_linux_amd64_musl-1.0, so it ends the
// platform only when lenient and without a hyphen.
// localArchiveDriverID names the driver for a local archive file. It uses the
// same rules as archiveDriverID, then trims a trailing _v<semver> suffix when
// the driver ID would contain dots, which driver managers treat as a path.
func localArchiveDriverID(name string) (string, error) {
	id, ok := archiveDriverID(name, true)
	if !ok && strings.Contains(id, ".") {
		if stripped, trimmed := stripTrailingArchiveVersion(id); trimmed {
			id = stripped
		}
	}
	if strings.Contains(id, ".") {
		return "", fmt.Errorf("the local archive: driver name %q contains '.', which driver managers treat as a file path; rename the archive to <driver>_%s_<version>.tar.gz or remove dots from the driver name",
			id, config.PlatformTuple())
	}
	if err := config.ValidateDriverID(id); err != nil {
		return "", fmt.Errorf("the local archive: %w", err)
	}
	return id, nil
}

// stripTrailingArchiveVersion returns the part of s before a final _v<semver>.
func stripTrailingArchiveVersion(s string) (string, bool) {
	end := strings.LastIndex(s, "_")
	if end <= 0 || end >= len(s)-1 {
		return "", false
	}
	if _, err := semver.StrictNewVersion(strings.TrimPrefix(s[end+1:], "v")); err != nil {
		return "", false
	}
	return s[:end], true
}

func archiveDriverIDFor(name, host string, lenient bool) (id string, ok bool) {
	base := strings.TrimSuffix(strings.TrimSuffix(name, ".tar.gz"), ".tgz")
	want, err := resolution.TargetFromPlatformTuple(host)
	if err != nil {
		return base, false
	}
	for end := strings.LastIndexAny(base, "_-"); end >= 0; end = strings.LastIndexAny(base[:end], "_-") {
		if _, err := semver.StrictNewVersion(strings.TrimPrefix(base[end+1:], "v")); err != nil {
			continue
		}
		if id, ok := idBeforePlatform(base[:end], want); ok {
			return id, true
		}
	}
	if end := strings.LastIndex(base, "_"); lenient && end >= 0 && end < len(base)-1 && !strings.Contains(base[end+1:], "-") {
		if id, ok := idBeforePlatform(base[:end], want); ok {
			return id, true
		}
	}
	return base, false
}

// idBeforePlatform returns the part of s before the shortest platform at its
// end that denotes want.
func idBeforePlatform(s string, want resolution.Target) (string, bool) {
	for i := strings.LastIndex(s, "_"); i > 0; i = strings.LastIndex(s[:i], "_") {
		if got, err := resolution.TargetFromPlatformTuple(s[i+1:]); err == nil && got == want {
			return s[:i], true
		}
	}
	return "", false
}

// archiveURL is the URL of a package archive to install directly.
type archiveURL struct {
	url *url.URL
	// id is the driver ID that the archive file name implies.
	id string
}

// String shows the URL without anything that parseArchiveURL rejects, so
// it never shows credentials or a query.
func (a archiveURL) String() string {
	return a.url.Scheme + "://" + a.url.Host + a.url.EscapedPath()
}

// parseArchiveURL checks arg as the http or https URL of a package archive.
// Errors never quote arg, which may hold credentials.
func parseArchiveURL(arg string) (archiveURL, error) {
	u, err := url.Parse(arg)
	if err != nil {
		return archiveURL{}, errors.New("the archive URL is not a valid URL")
	}
	scheme := strings.ToLower(u.Scheme)
	switch {
	case scheme != "http" && scheme != "https":
		return archiveURL{}, fmt.Errorf("unsupported URL scheme %q; an archive URL must use http or https", u.Scheme)
	case u.Hostname() == "" || u.Opaque != "":
		return archiveURL{}, errors.New("the archive URL must be an absolute http or https URL with a host")
	case u.User != nil:
		return archiveURL{}, errors.New("the archive URL must not contain user information")
	case u.RawQuery != "" || u.ForceQuery:
		return archiveURL{}, errors.New("the archive URL must not contain a query")
	case u.Fragment != "" || strings.Contains(arg, "#"):
		return archiveURL{}, errors.New("the archive URL must not contain a fragment")
	}
	u.Scheme = scheme

	escaped := u.EscapedPath()
	name, err := url.PathUnescape(escaped[strings.LastIndex(escaped, "/")+1:])
	if err != nil || !validArchiveFileName(name) {
		return archiveURL{}, errors.New("the archive URL must end in a file name")
	}
	if !isArchiveName(name) {
		return archiveURL{}, errors.New("the archive URL must end in a .tar.gz or .tgz file name")
	}
	id, ok := archiveDriverID(name, false)
	if !ok || id == "" {
		return archiveURL{}, fmt.Errorf("cannot tell the driver name from the archive URL: its file name must have the form <driver>_<platform>_<version>.tar.gz or <driver>_<platform>-<version>.tar.gz, where the platform is this host's, such as %s, and the version is SemVer",
			config.PlatformTuple())
	}
	if err := config.ValidateDriverID(id); err != nil {
		return archiveURL{}, fmt.Errorf("the archive URL: %w", err)
	}
	return archiveURL{url: u, id: id}, nil
}

// validArchiveFileName reports whether name, the last path segment of an
// archive URL after unescaping, is a plain file name.
func validArchiveFileName(name string) bool {
	if name == "" || name == "." || name == ".." || !utf8.ValidString(name) {
		return false
	}
	for _, r := range name {
		if r == '/' || r == '\\' || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// installSource is where dbc install takes a package from.
type installSource int

const (
	// sourceRegistry searches the registries for the driver.
	sourceRegistry installSource = iota
	// sourceLocal installs an archive file.
	sourceLocal
	// sourceURL downloads an archive from an http or https URL.
	sourceURL
)

// installInput is what the DRIVER argument of dbc install names.
type installInput struct {
	source installSource
	// id is the driver ID that an archive's file name implies, for
	// sourceLocal and sourceURL.
	id string
	// localPath is the archive file of sourceLocal.
	localPath string
	// url is the archive URL of sourceURL.
	url *archiveURL
}

// direct reports whether the input is an archive rather than a driver to
// search the registries for.
func (in installInput) direct() bool { return in.source != sourceRegistry }

// classifyInstallInput tells what the DRIVER argument of c names, and checks
// the options that do not apply to it.
func classifyInstallInput(c InstallCmd) (installInput, error) {
	switch {
	case looksLikeURL(c.Driver):
		a, err := parseArchiveURL(c.Driver)
		switch {
		case err != nil:
			return installInput{}, err
		case c.Registry != "":
			return installInput{}, errors.New("--registry cannot be used to install an archive from a URL")
		case c.Pre:
			return installInput{}, errors.New("--pre cannot be used to install an archive from a URL")
		}
		return installInput{source: sourceURL, id: a.id, url: &a}, nil
	case isArchiveName(c.Driver):
		// --pre has always been ignored for a local archive.
		if c.Registry != "" {
			return installInput{}, errors.New("--registry cannot be used to install a local archive")
		}
		// drivername_platform_version.tar.gz names drivername; another
		// name is the ID as it is.
		id, err := localArchiveDriverID(filepath.Base(c.Driver))
		if err != nil {
			return installInput{}, err
		}
		return installInput{source: sourceLocal, id: id, localPath: c.Driver}, nil
	}
	return installInput{source: sourceRegistry}, nil
}

// signingKeyFlag is the value of --signing-key. It records whether the flag
// was given, and whether more than once, which is an error rather than the
// last value winning. Like every option, it has the meaning go-arg gives it:
// an empty --signing-key= takes the next argument as its value.
type signingKeyFlag struct {
	name     string
	set      bool
	repeated bool
}

func (f *signingKeyFlag) UnmarshalText(b []byte) error {
	if f.set {
		f.repeated = true
	}
	f.name, f.set = string(b), true
	return nil
}

// signatureCheckKind is how dbc install checks the package signature.
type signatureCheckKind int

const (
	// checkWithRegistryKey uses the key that the package's registry
	// configures.
	checkWithRegistryKey signatureCheckKind = iota
	// checkWithDirectKey verifies a local or URL archive with a signing key.
	checkWithDirectKey
	// checkUnsigned treats an archive file or URL as unsigned, with
	// --no-signing-key.
	checkUnsigned
	// checkSkipped skips the check, with --skip-package-signature-check.
	checkSkipped
)

// signatureCheck is how dbc install checks the package signature, chosen
// once from the options.
type signatureCheck struct {
	kind signatureCheckKind
	// keyName is the --signing-key value. An empty name selects the default.
	keyName string
}

// selectSignatureCheck chooses how the package of in is checked from the
// options, which go-arg has parsed: --signing-key, --no-signing-key or skip,
// the effective --skip-package-signature-check or --no-verify. At most one
// can be in effect, and the key options apply only to an archive file or URL.
func selectSignatureCheck(key signingKeyFlag, noKey, skip bool, in installInput) (signatureCheck, error) {
	switch {
	case key.repeated:
		return signatureCheck{}, errors.New("--signing-key can be given only once")
	case key.set && key.name == "":
		return signatureCheck{}, errors.New("--signing-key needs the name of a built-in key or of a [signing_keys] definition of the user config")
	case key.set && noKey, (key.set || noKey) && skip:
		return signatureCheck{}, errors.New("only one of --signing-key, --no-signing-key and --skip-package-signature-check can be active")
	case (key.set || noKey) && !in.direct():
		return signatureCheck{}, errors.New("--signing-key and --no-signing-key apply only to an archive file or URL; a registry install uses the registry's signing key")
	case skip:
		return signatureCheck{kind: checkSkipped}, nil
	case !in.direct():
		return signatureCheck{kind: checkWithRegistryKey}, nil
	case noKey:
		return signatureCheck{kind: checkUnsigned}, nil
	}
	return signatureCheck{kind: checkWithDirectKey, keyName: key.name}, nil
}
