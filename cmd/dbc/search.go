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
	"regexp"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/list"
	"charm.land/lipgloss/v2/table"
	"charm.land/lipgloss/v2/tree"
	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/config"
	"github.com/columnar-tech/dbc/internal/jsonschema"
)

var (
	nameStyle     = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("35"))
	descStyle     = lipgloss.NewStyle().Italic(true)
	bold          = lipgloss.NewStyle().Bold(true)
	registryStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("63"))
)

type SearchCmd struct {
	Verbose bool           `arg:"-v" help:"Enable verbose output"`
	Json    bool           `help:"Print output as JSON instead of plaintext"`
	Pattern *regexp.Regexp `arg:"positional" help:"Pattern to search for"`
	Pre     bool           `arg:"--pre" help:"Include pre-release drivers and versions (hidden by default unless already installed)"`
}

func (s SearchCmd) GetModelCustom(baseModel baseModel) tea.Model {
	return searchModel{
		verbose:    s.Verbose,
		outputJson: s.Json,
		pattern:    s.Pattern,
		pre:        s.Pre,
		baseModel:  baseModel,
	}
}

func (s SearchCmd) GetModel() tea.Model {
	return s.GetModelCustom(defaultBaseModel())
}

type searchModel struct {
	baseModel

	verbose        bool
	outputJson     bool
	pre            bool
	pattern        *regexp.Regexp
	finalDrivers   []dbc.Driver
	registryErrors error // Store registry errors to display as warnings
}

type driversWithErrorMsg struct {
	drivers []dbc.Driver
	err     error
}

func (m searchModel) Init() tea.Cmd {
	return func() tea.Msg {
		if err := applyProjectRegistriesFromCWD(); err != nil {
			return err
		}
		drivers, err := registryDrivers(m.getDriverRegistry())
		// Don't fail completely if we have some drivers - return them with the error
		// This allows graceful degradation when some registries fail
		return driversWithErrorMsg{
			drivers: m.filterDrivers(drivers),
			err:     err,
		}
	}
}

func (m searchModel) filterDrivers(drivers []dbc.Driver) []dbc.Driver {
	if m.pattern == nil {
		return drivers
	}

	var results []dbc.Driver
	for _, d := range drivers {
		if m.pattern.MatchString(d.Path) || m.pattern.MatchString(d.Title) || m.pattern.MatchString(d.Desc) {
			results = append(results, d)
		}
	}
	return results
}

func (m searchModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case driversWithErrorMsg:
		m.finalDrivers = msg.drivers
		m.registryErrors = msg.err
		// If we have no drivers and there's an error, fail the command
		if len(msg.drivers) == 0 && msg.err != nil {
			m.err = msg.err
			m.status = 1
		}
		return m, tea.Sequence(tea.Quit)
	case []dbc.Driver:
		// For backwards compatibility, still handle plain driver list
		m.finalDrivers = msg
		return m, tea.Sequence(tea.Quit)
	default:
		bm, cmd := m.baseModel.Update(msg)
		m.baseModel = bm.(baseModel)

		return m, cmd
	}
}

func (m searchModel) View() tea.View { return tea.NewView("") }

func emptyEnumerator(_ list.Items, _ int) string {
	return ""
}

func viewDrivers(d []dbc.Driver, verbose bool, allowPre bool) string {
	if len(d) == 0 {
		return ""
	}

	current := config.Get()
	installedStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("241"))

	hasRegistryTags := false
	for _, driver := range d {
		if driver.Registry.Name != "" {
			hasRegistryTags = true
			break
		}
	}

	l := list.New()
	t := table.New().Border(lipgloss.HiddenBorder()).
		BorderTop(false).BorderBottom(false).BorderLeft(false).BorderRight(false)
	for _, driver := range d {
		installed, installedVerbose := getInstalled(driver, current)

		var suffix string
		if len(installed) > 0 {
			suffix = installedStyle.Render(" [installed: " + strings.Join(installed, ", ") + "]")
		} else if !allowPre && !driver.HasNonPrerelease() {
			continue
		}

		var regTag string
		if driver.Registry.Name != "" {
			name := driver.Registry.Name
			if len(name) > 10 {
				name = name[:7] + "..."
			}
			regTag = registryStyle.Render("[" + name + "]")
		}

		if !verbose {
			if hasRegistryTags {
				t.Row(nameStyle.Render(driver.Path), regTag,
					descStyle.Render(searchTitle(driver)), suffix)
			} else {
				t.Row(nameStyle.Render(driver.Path),
					descStyle.Render(searchTitle(driver)), suffix)
			}
			continue
		}

		var installedVersionTree any
		if len(installedVerbose) > 0 {
			vtree := tree.Root(bold.Render("Installed Versions:")).
				Enumerator(tree.RoundedEnumerator)
			for k, v := range installedVerbose {
				child := tree.Root(k)
				for _, loc := range v {
					child.Child(loc)
				}
				vtree.Child(child)
			}
			installedVersionTree = vtree
		}

		versionTree := tree.Root(bold.Render("Available Versions:")).
			Enumerator(tree.RoundedEnumerator)
		for _, v := range driver.Versions(config.PlatformTuple()) {
			if v.Prerelease() != "" && !allowPre {
				continue
			}

			versionTree.Child(v)
		}

		nameLabel := nameStyle.Render(driver.Path)
		if regTag != "" {
			nameLabel += " " + regTag
		}
		l.Item(nameLabel).Item(
			list.New(bold.Render("Title: ")+descStyle.Render(driver.Title), bold.Render("Description: ")+descStyle.Render(driver.Desc),
				bold.Render("License: ")+driver.License,
				installedVersionTree,
				versionTree,
			).Enumerator(emptyEnumerator))
	}

	if !verbose {
		return t.String()
	}
	return l.String()
}

// searchTitle is the short name that dbc search lists a driver with: the name
// that its index gives it, or the description for an entry without a name.
func searchTitle(d dbc.Driver) string {
	if d.Title != "" {
		return d.Title
	}
	return d.Desc
}

func viewDriversJSON(d []dbc.Driver, verbose bool, allowPre bool, registryErrors error) string {
	current := config.Get()

	if !verbose {
		var driverList []jsonschema.SearchDriverBasic
		for _, driver := range d {
			installed, _ := getInstalled(driver, current)
			if !allowPre && !driver.HasNonPrerelease() && len(installed) == 0 {
				continue
			}

			driverList = append(driverList, jsonschema.SearchDriverBasic{
				Driver:      driver.Path,
				Title:       driver.Title,
				Description: driver.Desc,
				Installed:   installed,
				Registry:    driver.Registry.Name,
			})
		}

		type basicResult struct {
			Drivers []jsonschema.SearchDriverBasic `json:"drivers"`
			Warning string                         `json:"warning,omitempty"`
		}

		res := basicResult{Drivers: driverList}
		if registryErrors != nil && len(d) > 0 {
			res.Warning = registryErrors.Error()
		}

		payloadBytes, err := json.Marshal(res)
		if err != nil {
			return fmt.Sprintf("error marshaling JSON: %v", err)
		}
		env := jsonschema.Envelope{
			SchemaVersion: jsonschema.SchemaVersion,
			Kind:          "search.results",
			Payload:       json.RawMessage(payloadBytes),
		}
		jsonOutput, err := json.Marshal(env)
		if err != nil {
			return fmt.Sprintf("error marshaling JSON: %v", err)
		}
		return string(jsonOutput)
	}

	var driverList []jsonschema.SearchDriverVerbose
	for _, driver := range d {
		_, installedVerbose := getInstalled(driver, current)

		var availableVersions []string
		for _, v := range driver.Versions(config.PlatformTuple()) {
			if v.Prerelease() != "" && !allowPre {
				continue
			}

			availableVersions = append(availableVersions, v.String())
		}

		driverList = append(driverList, jsonschema.SearchDriverVerbose{
			Driver:            driver.Path,
			Title:             driver.Title,
			Description:       driver.Desc,
			License:           driver.License,
			Registry:          driver.Registry.Name,
			InstalledVersions: installedVerbose,
			AvailableVersions: availableVersions,
		})
	}

	type verboseResult struct {
		Drivers []jsonschema.SearchDriverVerbose `json:"drivers"`
		Warning string                           `json:"warning,omitempty"`
	}

	res := verboseResult{Drivers: driverList}
	if registryErrors != nil && len(d) > 0 {
		res.Warning = registryErrors.Error()
	}

	payloadBytes, err := json.Marshal(res)
	if err != nil {
		return fmt.Sprintf("error marshaling JSON: %v", err)
	}
	env := jsonschema.Envelope{
		SchemaVersion: jsonschema.SchemaVersion,
		Kind:          "search.results",
		Payload:       json.RawMessage(payloadBytes),
	}
	jsonOutput, err := json.Marshal(env)
	if err != nil {
		return fmt.Sprintf("error marshaling JSON: %v", err)
	}
	return string(jsonOutput)
}

func getInstalled(driver dbc.Driver, cfg map[config.ConfigLevel]config.Config) ([]string, map[string][]string) {
	var installed []string
	installedVerbose := make(map[string][]string)

	for k, v := range cfg {
		if drv, ok := v.Drivers[driver.Path]; ok {
			installed = append(installed, fmt.Sprintf("%s=>%s", k, drv.Version))
			existing := installedVerbose[drv.Version.String()]
			installedVerbose[drv.Version.String()] = append(existing, fmt.Sprintf("%s => %s", k, drv.FilePath))
		}
	}
	return installed, installedVerbose
}

func (m searchModel) IsJSONMode() bool { return m.outputJson }

func (m searchModel) FinalOutput() string {
	if m.status != 0 {
		if m.outputJson {
			return marshalEnvelope("error", jsonschema.ErrorResponse{
				Code:    "search_failed",
				Message: m.err.Error(),
			})
		}
		return ""
	}

	var output string

	// Display driver list first
	if m.outputJson {
		output = viewDriversJSON(m.finalDrivers, m.verbose, m.pre, m.registryErrors)
	} else {
		output = viewDrivers(m.finalDrivers, m.verbose, m.pre)
		if output == "" {
			switch {
			case !m.pre && len(m.finalDrivers) > 0:
				// Some matched drivers exist but all are pre-release and --pre wasn't passed.
				// TODO(amoeba): Review this code and comment or refactor
				if m.pattern != nil {
					pattern := m.pattern.String()
					output = fmt.Sprintf("Only pre-release drivers matched your pattern `%s`. To include them, use: dbc search --pre %s", pattern, pattern)
				} else {
					output = "Only pre-release drivers were found. To include them, use: dbc search --pre"
				}
			case m.pattern != nil:
				return "No drivers matched your pattern `" + m.pattern.String() + "`."
			default:
				return "No drivers found."
			}
		}
	}

	// Display warning about registry errors after the driver list (only if we have some drivers to show)
	// If we have no drivers, the error is returned via the error mechanism
	if !m.outputJson && m.registryErrors != nil && len(m.finalDrivers) > 0 {
		warningStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Bold(true)
		output += "\n" + warningStyle.Render("Warning: ") + "Some driver registries were unavailable:\n"
		output += m.registryErrors.Error()
	}

	return output
}
