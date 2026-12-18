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
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/config"
	"github.com/columnar-tech/dbc/internal/jsonschema"
	"github.com/columnar-tech/dbc/internal/registryindex"
	"github.com/columnar-tech/dbc/internal/resolution"
)

type InfoCmd struct {
	Driver   string `arg:"positional,required" help:"Driver to get info about, optionally with a version constraint as for dbc install (for example: mysql, mysql=0.1.0, mysql>=1,<2)"`
	Json     bool   `help:"Print output as JSON instead of plaintext"`
	Pre      bool   `arg:"--pre" help:"Allow pre-release versions, as dbc install --pre does"`
	Registry string `arg:"--registry" placeholder:"NAME|URL" help:"Take the driver only from this registry, as dbc install --registry does: the name of a [[registries]] entry in the user config, or the URL of a configured registry"`
}

func (InfoCmd) Description() string {
	return "Show information about a driver.\n\n" +
		"It shows the version and registry that `dbc install` with the same arguments would select for this platform, " +
		"and that version's packages. It fails where that `dbc install` would fail to select a version."
}

func (c InfoCmd) GetModelCustom(baseModel baseModel) tea.Model {
	return infoModel{
		baseModel:      baseModel,
		jsonOutput:     c.Json,
		driver:         c.Driver,
		pre:            c.Pre,
		registrySource: registrySourceFlag(c.Registry),
	}
}

func (c InfoCmd) GetModel() tea.Model {
	return c.GetModelCustom(defaultBaseModel())
}

type infoModel struct {
	baseModel

	driver     string
	jsonOutput bool
	pre        bool
	// registrySource, when set, is the only registry the driver is taken
	// from, as for dbc install --registry.
	registrySource *driverSource
	info           driverInfo
}

// driverInfo is what dbc info shows: the version that dbc install with the
// same arguments would select for this platform, from the registry it would
// use.
type driverInfo struct {
	selected dbc.Selection
	// registry names the registry of the selection for display, or is
	// empty when the selection does not identify it.
	registry string
	notices  []jsonschema.Notice
}

func (m infoModel) Init() tea.Cmd {
	return func() tea.Msg {
		if err := applyProjectRegistriesFromCWD(); err != nil {
			return err
		}
		name, vers, err := parseDriverConstraint(m.driver)
		if err != nil {
			return err
		}
		if vers != nil {
			vers.IncludePrerelease = m.pre
		}
		var index dbc.Index
		if m.registrySource != nil {
			index, err = m.registrySourceIndex(m.registrySource)
			if err != nil {
				return err
			}
		} else if index, err = m.getDriverRegistry(); err != nil {
			return fmt.Errorf("error getting driver list: %w", redactRegistryError(err, m.getRegistries))
		}
		// The same request as dbc install with the same arguments, for this
		// platform and with the same signer rules.
		platform := config.PlatformTuple()
		selected, err := dbc.SelectRegistry(&dbc.SigningOperation{}, index,
			registryRequest(name, vers, m.pre, []string{platform}))
		if err != nil {
			if !isSelectionError(err) && errors.Is(err, dbc.ErrPackageMiss) && !selected.Found() && m.registrySource != nil {
				return fmt.Errorf("could not find driver: driver `%s` is not in %s", name, m.registrySource)
			}
			err = selectionFailure(err, selected, index, name, m.getRegistries)
			if errors.Is(err, resolution.ErrRequiredTargets) {
				err = withPublishedPlatforms(err, index, name, vers, m.pre)
			}
			// The hints can name the registry, so redact again.
			return redactRegistryError(err, m.getRegistries)
		}
		// As dbc install does, check the package for this platform before
		// showing anything: invalid metadata is an error, not a version to
		// show. It needs no download.
		if _, err := selected.Package(platform); err != nil {
			return redactRegistryError(err, m.getRegistries)
		}
		if warning := registryWarning(selected, m.getRegistries); warning != "" {
			fmt.Fprintln(os.Stderr, warning)
		}
		notices := selectedNotices(name, selected, m.getRegistries)
		for _, warning := range noticeWarnings(notices) {
			fmt.Fprintln(os.Stderr, warning)
		}
		info := driverInfo{selected: selected, notices: notices}
		if r := selected.Driver().Registry; r != nil && r.BaseURL != nil {
			info.registry = registryLabel(r, m.getRegistries)
		}
		return info
	}
}

// withPublishedPlatforms adds to err, a selection without a build for this
// platform, the platforms that the index publishes driver name for, in the
// versions that the request can select by version: those that constraint
// accepts, or without one, those that are not pre-releases unless pre is
// set. As in a selection, yanked versions count only when constraint names a
// complete version.
//
// It reads every entry of index with that path, not only the registry that
// the selection would use. Without --registry, the list can therefore name a
// platform that only another registry publishes, for example one that ranks
// lower or has another signer. Repeating the selection's choice of registry
// here would duplicate it, and the list only helps explain the error.
func withPublishedPlatforms(err error, index dbc.Index, name string, constraint *semver.Constraints, pre bool) error {
	allowYanked := constraint != nil && resolution.ExplicitVersion(constraint.String())
	var platforms []string
	for _, drv := range registryindex.Entries(index) {
		if drv.Path != name {
			continue
		}
		for _, v := range drv.AllVersions() {
			if !resolution.VersionEligible(v.Version, constraint, pre) || (v.Yanked && !allowYanked) {
				continue
			}
			for _, pkg := range v.Packages {
				if !slices.Contains(platforms, pkg.Platform) {
					platforms = append(platforms, pkg.Platform)
				}
			}
		}
	}
	if len(platforms) == 0 {
		return err
	}
	slices.Sort(platforms)
	return fmt.Errorf("%w; matching versions of driver %s are published for %s", err, name, strings.Join(platforms, ", "))
}

// selectedVersion returns the version record of the selection.
func (i driverInfo) selectedVersion() dbc.VersionInfo {
	return i.selected.VersionInfo()
}

// registrySource is the identity of the registry of the selection, as dbc
// records the source of an installation.
func (i driverInfo) registrySource() string {
	r := i.selected.Driver().Registry
	if r == nil || r.BaseURL == nil {
		return ""
	}
	source, err := config.NewRegistryInstallationSource(r.BaseURL)
	if err != nil {
		return ""
	}
	return source.URL
}

func formatDriverInfo(info driverInfo) string {
	drv, version := info.selected.Driver(), info.selectedVersion()
	var b strings.Builder

	b.WriteString(bold.Render("Driver: ") + nameStyle.Render(drv.Path) + "\n")
	b.WriteString(bold.Render("Version: ") + version.Version.String() + "\n")
	if info.registry != "" {
		b.WriteString(bold.Render("Registry: ") + info.registry + "\n")
	}
	b.WriteString(bold.Render("Title: ") + drv.Title + "\n")
	b.WriteString(bold.Render("License: ") + drv.License + "\n")
	b.WriteString(bold.Render("Description: ") + drv.Desc + "\n")
	if drv.DocsURL != "" {
		b.WriteString(bold.Render("Documentation: ") + lipgloss.NewStyle().Hyperlink(drv.DocsURL).Render(drv.DocsURL) + "\n")
	}
	b.WriteString(bold.Render("Available Packages:") + "\n")
	for _, pkg := range version.Packages {
		b.WriteString("   - " + descStyle.Render(pkg.Platform) + "\n")
	}

	return strings.TrimSuffix(b.String(), "\n")
}

func driverInfoJSON(info driverInfo) string {
	drv, version := info.selected.Driver(), info.selectedVersion()
	driverInfo := jsonschema.DriverInfo{
		Driver:      drv.Path,
		Version:     version.Version.String(),
		RegistryURL: info.registrySource(),
		Title:       drv.Title,
		License:     drv.License,
		Description: drv.Desc,
		DocsURL:     drv.DocsURL,
		Packages:    []string{},
		Notices:     info.notices,
	}
	for _, pkg := range version.Packages {
		driverInfo.Packages = append(driverInfo.Packages, pkg.Platform)
	}

	payloadBytes, err := json.Marshal(driverInfo)
	if err != nil {
		return err.Error()
	}
	env := jsonschema.Envelope{
		SchemaVersion: jsonschema.SchemaVersion,
		Kind:          "driver.info",
		Payload:       json.RawMessage(payloadBytes),
	}
	jsonOutput, err := json.Marshal(env)
	if err != nil {
		return err.Error()
	}
	return string(jsonOutput)
}

func (m infoModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case driverInfo:
		m.info = msg
		return m, tea.Quit
	case error:
		m.status = 1
		m.err = msg
		return m, tea.Quit
	default:
		bm, cmd := m.baseModel.Update(msg)
		m.baseModel = bm.(baseModel)
		return m, cmd
	}
}

func (m infoModel) IsJSONMode() bool { return m.jsonOutput }

func (m infoModel) FinalOutput() string {
	if m.status != 0 {
		if m.jsonOutput {
			return marshalEnvelope("error", jsonschema.ErrorResponse{
				Code:    "info_failed",
				Message: m.err.Error(),
			})
		}
		return ""
	}
	if m.jsonOutput {
		return driverInfoJSON(m.info)
	}
	return formatDriverInfo(m.info)
}

func (m infoModel) View() tea.View {
	return tea.NewView("")
}
