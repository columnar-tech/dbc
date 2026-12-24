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
	"slices"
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

// searchRow is a driver entry that dbc search lists, with its status.
type searchRow struct {
	driver           dbc.Driver
	installed        []string
	installedVerbose map[string][]string
	// registryName is the name of the entry's registry as dbc shows it, or
	// empty.
	registryName string
	// versions are the versions for this platform that are listed: without
	// pre-releases unless they are allowed.
	versions []string
	// yanked are the versions of versions that the registry has yanked.
	yanked []string
	// deprecation is the registry's message, as dbc shows it, when the
	// driver is deprecated.
	deprecation string
}

// searchRows selects the entries that every output of dbc search lists, in
// the same way: an entry that has only pre-releases is listed with --pre or
// when the driver is installed. A deprecated driver or a yanked version
// neither adds nor removes an entry.
func searchRows(drivers []dbc.Driver, allowPre bool, configured func() ([]dbc.Registry, error)) []searchRow {
	current := config.Get()
	platform := config.PlatformTuple()
	rows := []searchRow{}
	for _, driver := range drivers {
		installed, installedVerbose := getInstalled(driver, current)
		if len(installed) == 0 && !allowPre && !driver.HasNonPrerelease() {
			continue
		}
		row := searchRow{driver: driver, installed: installed, installedVerbose: installedVerbose}
		if driver.Registry != nil {
			// The name can come from the registry's index.
			row.registryName = registryText(driver.Registry.Name, configured)
		}
		yanked := map[string]bool{}
		for _, v := range driver.AllVersions() {
			if v.Yanked {
				yanked[v.Version.String()] = true
			}
		}
		for _, v := range driver.Versions(platform) {
			if v.Prerelease() != "" && !allowPre {
				continue
			}
			row.versions = append(row.versions, v.String())
			if yanked[v.String()] {
				row.yanked = append(row.yanked, v.String())
			}
		}
		if driver.Deprecated {
			row.deprecation = registryText(driver.DeprecationMessage, configured)
		}
		rows = append(rows, row)
	}
	return rows
}

func viewDrivers(rows []searchRow, verbose bool) string {
	if len(rows) == 0 {
		return ""
	}

	installedStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	deprecatedStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("214"))

	hasRegistryTags := false
	for _, row := range rows {
		if row.registryName != "" {
			hasRegistryTags = true
			break
		}
	}

	l := list.New()
	t := table.New().Border(lipgloss.HiddenBorder()).
		BorderTop(false).BorderBottom(false).BorderLeft(false).BorderRight(false)
	for _, row := range rows {
		driver := row.driver
		var suffix string
		if row.driver.Deprecated {
			suffix = deprecatedStyle.Render(" [deprecated]")
		}
		if len(row.installed) > 0 {
			suffix += installedStyle.Render(" [installed: " + strings.Join(row.installed, ", ") + "]")
		}

		var regTag string
		if row.registryName != "" {
			name := row.registryName
			if runes := []rune(name); len(runes) > 10 {
				name = string(runes[:7]) + "..."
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
		if len(row.installedVerbose) > 0 {
			vtree := tree.Root(bold.Render("Installed Versions:")).
				Enumerator(tree.RoundedEnumerator)
			for k, v := range row.installedVerbose {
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
		for _, v := range row.versions {
			if slices.Contains(row.yanked, v) {
				v += deprecatedStyle.Render(" (yanked)")
			}
			versionTree.Child(v)
		}

		nameLabel := nameStyle.Render(driver.Path)
		if regTag != "" {
			nameLabel += " " + regTag
		}
		items := []any{bold.Render("Title: ") + descStyle.Render(driver.Title), bold.Render("Description: ") + descStyle.Render(driver.Desc),
			bold.Render("License: ") + driver.License}
		if driver.Deprecated {
			message := row.deprecation
			if message == "" {
				message = "yes"
			}
			items = append(items, bold.Render("Deprecated: ")+deprecatedStyle.Render(message))
		}
		items = append(items, installedVersionTree, versionTree)
		l.Item(nameLabel).Item(list.New(items...).Enumerator(emptyEnumerator))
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

// viewDriversJSON lists rows as dbc search --json does. drivers is what the
// rows were selected from, so that the warning about registries that failed
// appears whenever some registry listed a matching driver.
func viewDriversJSON(rows []searchRow, drivers []dbc.Driver, verbose bool, registryErrors error) string {
	var warning string
	if registryErrors != nil && len(drivers) > 0 {
		warning = registryErrors.Error()
	}

	var payload any
	if !verbose {
		driverList := []jsonschema.SearchDriverBasic{}
		for _, row := range rows {
			driverList = append(driverList, jsonschema.SearchDriverBasic{
				Driver:      row.driver.Path,
				Title:       row.driver.Title,
				Description: row.driver.Desc,
				Installed:   row.installed,
				Registry:    row.registryName,
				Deprecated:  row.driver.Deprecated,
			})
		}
		payload = struct {
			Drivers []jsonschema.SearchDriverBasic `json:"drivers"`
			Warning string                         `json:"warning,omitempty"`
		}{driverList, warning}
	} else {
		driverList := []jsonschema.SearchDriverVerbose{}
		for _, row := range rows {
			driverList = append(driverList, jsonschema.SearchDriverVerbose{
				Driver:             row.driver.Path,
				Title:              row.driver.Title,
				Description:        row.driver.Desc,
				License:            row.driver.License,
				Registry:           row.registryName,
				Deprecated:         row.driver.Deprecated,
				DeprecationMessage: row.deprecation,
				InstalledVersions:  row.installedVerbose,
				AvailableVersions:  row.versions,
				YankedVersions:     row.yanked,
			})
		}
		payload = struct {
			Drivers []jsonschema.SearchDriverVerbose `json:"drivers"`
			Warning string                           `json:"warning,omitempty"`
		}{driverList, warning}
	}

	payloadBytes, err := json.Marshal(payload)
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
	rows := searchRows(m.finalDrivers, m.pre, m.getRegistries)
	if m.outputJson {
		output = viewDriversJSON(rows, m.finalDrivers, m.verbose, m.registryErrors)
	} else {
		output = viewDrivers(rows, m.verbose)
		if output == "" {
			switch {
			case !m.pre && len(m.finalDrivers) > 0:
				// Some matched drivers exist but all are pre-release and --pre wasn't passed.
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
