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
	"fmt"
	"strings"
	"text/tabwriter"

	tea "charm.land/bubbletea/v2"
	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/internal/jsonschema"
)

type SigningKeyCmd struct {
	List *SigningKeyListCmd `arg:"subcommand" help:"List the signing keys that can be referred to by name"`
}

type SigningKeyListCmd struct {
	Json      bool `arg:"--json" help:"Print output as JSON instead of plaintext"`
	NoProject bool `arg:"--no-project" help:"Skip dbc.toml and list the keys accepted by dbc install --signing-key"`
}

func (SigningKeyListCmd) Description() string {
	return "List the signing keys defined by the dbc.toml in the current directory, the user config and dbc, including keys that no registry uses.\n" +
		"A registry or source can use a key defined in the same file or a built-in key. Use --no-project to list only user and built-in keys."
}

func (c SigningKeyListCmd) GetModel() tea.Model {
	return signingKeyListModel{baseModel: defaultBaseModel(), jsonOutput: c.Json, noProject: c.NoProject}
}

type signingKeyListMsg []jsonschema.SigningKeyListEntry

type signingKeyListModel struct {
	baseModel

	jsonOutput bool
	// noProject leaves out a dbc.toml in the current directory, so the list
	// is the keys that dbc install --signing-key accepts.
	noProject bool
	keys      []jsonschema.SigningKeyListEntry
}

func (m signingKeyListModel) Init() tea.Cmd {
	return func() tea.Msg {
		// DBC_BASE_URL replaces only the registries, so it doesn't change
		// which keys are defined.
		if startupRegistryConfigErr != nil {
			return startupRegistryConfigErr
		}
		var project *dbc.ProjectConfig
		if !m.noProject {
			list, err := readDriverListFromCWD()
			if err != nil {
				return err
			}
			if list != nil {
				if list.Network != nil {
					return dbc.ErrProjectNetwork
				}
				project = list.projectConfig()
			}
		}
		keys, err := dbc.ConfiguredSigningKeys(globalRegistryConfig, project)
		if err != nil {
			return err
		}
		return signingKeyListMsg(signingKeyListEntries(keys))
	}
}

// signingKeyListEntries describes keys in their order, loading each key to
// show its fingerprint.
func signingKeyListEntries(keys []dbc.ConfiguredSigningKey) []jsonschema.SigningKeyListEntry {
	var op dbc.SigningOperation
	entries := make([]jsonschema.SigningKeyListEntry, 0, len(keys))
	for _, k := range keys {
		entry := jsonschema.SigningKeyListEntry{Name: k.Name, Type: dbc.SigningKeyTypeOpenPGP, Origin: string(k.Origin)}
		if key, err := op.ResolveKey(k.Policy); err != nil {
			entry.Error = signingKeyUnavailable(err)
		} else {
			entry.Fingerprint = key.Fingerprint()
		}
		entries = append(entries, entry)
	}
	return entries
}

func (m signingKeyListModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case signingKeyListMsg:
		m.keys = []jsonschema.SigningKeyListEntry(msg)
		return m, tea.Quit
	default:
		bm, cmd := m.baseModel.Update(msg)
		m.baseModel = bm.(baseModel)
		return m, cmd
	}
}

func (m signingKeyListModel) View() tea.View { return tea.NewView("") }

func (m signingKeyListModel) IsJSONMode() bool { return m.jsonOutput }

func (m signingKeyListModel) FinalOutput() string {
	if m.status != 0 {
		if m.jsonOutput {
			return marshalEnvelope("error", jsonschema.ErrorResponse{
				Code:    "signing_key_list_failed",
				Message: m.err.Error(),
			})
		}
		return ""
	}
	if m.jsonOutput {
		return marshalEnvelope("signing_key.list.results", jsonschema.SigningKeyListResponse{SigningKeys: m.keys})
	}
	return signingKeyListTable(m.keys)
}

func signingKeyListTable(keys []jsonschema.SigningKeyListEntry) string {
	var out strings.Builder
	w := tabwriter.NewWriter(&out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tTYPE\tORIGIN\tFINGERPRINT\tSTATUS")
	for _, k := range keys {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", tableCell(k.Name), k.Type, k.Origin, tableCell(k.Fingerprint), signingKeyStatus(k.Error))
	}
	w.Flush()
	return strings.TrimRight(out.String(), "\n")
}
