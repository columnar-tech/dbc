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
	"strings"
	"unicode"

	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/internal/jsonschema"
	"github.com/columnar-tech/dbc/internal/registryurl"
	"github.com/columnar-tech/dbc/internal/resolution"
)

const (
	noticeDriverDeprecated = "driver_deprecated"
	noticeVersionYanked    = "version_yanked"
	// noticeInstalledVersionYanked is about the version that dbc upgrade
	// finds installed, not the one it would install.
	noticeInstalledVersionYanked = "installed_version_yanked"

	// maxRegistryTextRunes limits a message that a registry index provides.
	maxRegistryTextRunes = 500
)

// selectionNotices describes the registry status of a driver chosen from a
// registry index: whether its entry is deprecated and whether the selected
// version is yanked. Only the selected entry and version count, never other
// entries with the same path. The index provides the messages, so they are
// cleaned and stripped of credentials.
func selectionNotices(name string, drv dbc.Driver, version string, yanked bool, yankReason string, configured func() ([]dbc.Registry, error)) []jsonschema.Notice {
	var notices []jsonschema.Notice
	registry := noticeRegistry(drv.Registry, configured)
	if drv.Deprecated {
		message := fmt.Sprintf("driver %s is deprecated in %s", name, registry)
		notices = append(notices, registryNotice(noticeDriverDeprecated, message, drv.DeprecationMessage, configured))
	}
	if yanked {
		message := fmt.Sprintf("version %s of driver %s is yanked in %s", version, name, registry)
		notices = append(notices, registryNotice(noticeVersionYanked, message, yankReason, configured))
	}
	return notices
}

// registryNotice is a notice with dbc's message and the text that the
// registry index gives, as registryText cleans it: appended to the message
// and on its own.
func registryNotice(code, message, text string, configured func() ([]dbc.Registry, error)) jsonschema.Notice {
	return jsonschema.Notice{
		Code:            code,
		Message:         withRegistryText(message, text, configured),
		RegistryMessage: registryText(text, configured),
	}
}

// withRegistryText appends text from a registry index to message, as
// registryText shows it.
func withRegistryText(message, text string, configured func() ([]dbc.Registry, error)) string {
	if text = registryText(text, configured); text == "" {
		return message
	}
	return message + ": " + text
}

// lockedVersionNotices is selectionNotices for version v of drv, a driver
// entry read from an index to complete a lock entry: the lock keeps v. It
// takes the first record of v: both callers get drv from
// findLockedVersionDriver, which has already rejected a version that the
// registry lists more than once, whatever the yank status of the records.
func lockedVersionNotices(name string, drv dbc.Driver, v *semver.Version, configured func() ([]dbc.Registry, error)) []jsonschema.Notice {
	var yanked bool
	var reason string
	for _, record := range drv.AllVersions() {
		if resolution.SameVersion(record.Version, v) {
			yanked, reason = record.Yanked, record.YankReason
			break
		}
	}
	return selectionNotices(name, drv, v.String(), yanked, reason, configured)
}

// packageNotices is selectionNotices for a package resolved from an index.
func packageNotices(name string, pkg dbc.PkgInfo, configured func() ([]dbc.Registry, error)) []jsonschema.Notice {
	version := ""
	if pkg.Version != nil {
		version = pkg.Version.String()
	}
	return selectionNotices(name, pkg.Driver, version, pkg.Yanked, pkg.YankReason, configured)
}

// noticeRegistry names registry r in a notice, as registryLabel does.
func noticeRegistry(r *dbc.Registry, configured func() ([]dbc.Registry, error)) string {
	if r == nil || r.BaseURL == nil {
		return "its registry"
	}
	return "registry " + registryLabel(r, configured)
}

// registryLabel names registry r, which has a base URL, for display: by its
// name, if it has one, and its URL without credentials. The name can come
// from the registry's index, so it is shown as the index's other text is; a
// name with nothing left to show is left out.
func registryLabel(r *dbc.Registry, configured func() ([]dbc.Registry, error)) string {
	location := registryurl.ForMessage(r.BaseURL)
	if name := registryText(r.Name, configured); name != "" {
		return fmt.Sprintf("%s (%s)", name, location)
	}
	return location
}

// registryText is text from a registry index as dbc shows it: without
// credentials, as one line without control characters, of bounded length.
// Credentials are removed first, from the text as the index gives it: cleaning
// could change a credential so that it no longer matches, and truncating
// could cut a URL so that its credentials are no longer recognized.
func registryText(text string, configured func() ([]dbc.Registry, error)) string {
	if text == "" {
		return ""
	}
	return cleanRegistryText(redactRegistryError(errors.New(text), configured).Error())
}

// cleanRegistryText reduces text to one line without control or format
// characters, of at most maxRegistryTextRunes runes and an ellipsis. It does
// not remove credentials.
func cleanRegistryText(text string) string {
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, text)
	text = strings.Join(strings.Fields(text), " ")
	if runes := []rune(text); len(runes) > maxRegistryTextRunes {
		text = string(runes[:maxRegistryTextRunes]) + "…"
	}
	return text
}

// noticeWarnings renders notices as lines for standard error.
func noticeWarnings(notices []jsonschema.Notice) []string {
	lines := make([]string, 0, len(notices))
	for _, n := range notices {
		lines = append(lines, "warning: "+n.Message)
	}
	return lines
}

// selectedNotices is selectionNotices for the winner of a registry selection.
func selectedNotices(name string, selected dbc.Selection, configured func() ([]dbc.Registry, error)) []jsonschema.Notice {
	v := selected.VersionInfo()
	if v.Version == nil {
		return nil
	}
	return selectionNotices(name, selected.Driver(), v.Version.String(), v.Yanked, v.YankReason, configured)
}
