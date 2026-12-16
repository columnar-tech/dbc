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
	"fmt"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/config"
	"github.com/columnar-tech/dbc/internal/jsonschema"
)

type InfoCmd struct {
	Driver string `arg:"positional,required" help:"Driver to get info about"`
	Json   bool   `help:"Print output as JSON instead of plaintext"`
}

func (c InfoCmd) GetModelCustom(baseModel baseModel) tea.Model {
	return infoModel{
		baseModel:  baseModel,
		jsonOutput: c.Json,
		driver:     c.Driver,
	}
}

func (c InfoCmd) GetModel() tea.Model {
	return c.GetModelCustom(defaultBaseModel())
}

type infoModel struct {
	baseModel

	driver     string
	jsonOutput bool
	info       driverInfo
}

// driverInfo is what dbc info shows: the version that dbc install would
// select for this platform, from the registry it would use.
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
		index, err := m.getDriverRegistry()
		if err != nil {
			return fmt.Errorf("error getting driver list: %w", redactRegistryError(err, m.getRegistries))
		}
		// The same request as dbc install with only a driver name: a stable
		// version for this platform, with the same signer rules.
		selected, err := dbc.SelectRegistry(&dbc.SigningOperation{}, index,
			registryRequest(m.driver, nil, false, []string{config.PlatformTuple()}))
		if err != nil {
			return selectionFailure(err, selected, index, m.driver, m.getRegistries)
		}
		// As dbc install does, check the package for this platform before
		// showing anything: invalid metadata is an error, not a version to
		// show. It needs no download.
		if _, err := selected.Package(config.PlatformTuple()); err != nil {
			return redactRegistryError(err, m.getRegistries)
		}
		if warning := registryWarning(selected, m.getRegistries); warning != "" {
			fmt.Fprintln(os.Stderr, warning)
		}
		notices := selectedNotices(m.driver, selected, m.getRegistries)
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

// selectedVersion returns the version record of the selection, which has
// exactly one.
func (i driverInfo) selectedVersion() dbc.VersionInfo {
	return i.selected.Driver().AllVersions()[0]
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
		Registry:    info.registrySource(),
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
