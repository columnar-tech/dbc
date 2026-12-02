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
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/columnar-tech/dbc/config"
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
// the part before "_<host platform>_", as in mysql_linux_amd64_v1.0.0.tar.gz.
// ok is false when the name does not contain the host platform; the ID is
// then the whole name without its archive suffix.
func archiveDriverID(name string) (id string, ok bool) {
	base := strings.TrimSuffix(strings.TrimSuffix(name, ".tar.gz"), ".tgz")
	before, _, found := strings.Cut(base, "_"+config.PlatformTuple()+"_")
	if !found {
		return base, false
	}
	return before, true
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
	id, ok := archiveDriverID(name)
	if !ok || id == "" {
		return archiveURL{}, fmt.Errorf("cannot tell the driver name from the archive URL: its file name must contain _%s_ after the driver name, as in <driver>_%s_<version>.tar.gz",
			config.PlatformTuple(), config.PlatformTuple())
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
