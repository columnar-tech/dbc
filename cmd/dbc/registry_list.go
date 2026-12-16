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
	"io/fs"
	"os"
	"strings"
	"text/tabwriter"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/config"
	"github.com/columnar-tech/dbc/internal/jsonschema"
	"github.com/columnar-tech/dbc/internal/registryurl"
	"github.com/columnar-tech/dbc/internal/signingkey"
)

type RegistryCmd struct {
	List *RegistryListCmd `arg:"subcommand" help:"List the driver registries in use"`
}

type RegistryListCmd struct {
	Json      bool `arg:"--json" help:"Print output as JSON instead of plaintext"`
	NoProject bool `arg:"--no-project" help:"Skip dbc.toml and list the registries used by dbc install"`
}

func (RegistryListCmd) Description() string {
	return "List the driver registries that search, info and docs resolve drivers from, in the order they are resolved.\n" +
		"By default, the list includes registries from dbc.toml in the current directory.\n" +
		"When DBC_BASE_URL is set, dbc.toml is skipped and only the registry it names is listed."
}

func (c RegistryListCmd) GetModel() tea.Model {
	return registryListModel{baseModel: defaultBaseModel(), jsonOutput: c.Json, noProject: c.NoProject}
}

// signingKeyUnavailable describes why a signing key could not be loaded, for
// a list of registries or keys. Its message is one of a few short texts, not
// err's message: that can name a key file, and the row already names the key.
func signingKeyUnavailable(err error) *jsonschema.ErrorResponse {
	_, invalid := errors.AsType[*signingkey.InvalidKeyError](err)
	msg := "could not be loaded"
	switch {
	case errors.Is(err, fs.ErrNotExist):
		msg = "key file not found"
	case errors.Is(err, fs.ErrPermission):
		msg = "key file not readable: permission denied"
	case invalid:
		msg = "not a valid public key"
	}
	return &jsonschema.ErrorResponse{Code: "signing_key_unavailable", Message: msg}
}

// signingKeyStatus is the STATUS cell of a row whose signing key was loaded
// unless e says why it was not.
func signingKeyStatus(e *jsonschema.ErrorResponse) string {
	if e == nil {
		return "ok"
	}
	return "unavailable (" + e.Message + ")"
}

type registryListMsg []jsonschema.RegistryListEntry

type registryListModel struct {
	baseModel

	jsonOutput bool
	// noProject leaves out a dbc.toml in the current directory, so the list
	// is the one dbc install uses.
	noProject  bool
	registries []jsonschema.RegistryListEntry
}

func (m registryListModel) Init() tea.Cmd {
	return func() tea.Msg {
		if !m.noProject {
			if err := applyProjectRegistriesFromCWD(); err != nil {
				return err
			}
		}
		if _, err := configuredRegistries(); err != nil {
			return err
		}
		return registryListMsg(registryListEntries(dbcClient.ConfiguredRegistries(), dbcClientFromBaseURL))
	}
}

// registryListEntries describes registries in their order. fromBaseURL says
// that DBC_BASE_URL chose them. Only the signing keys are loaded; no index is
// fetched.
func registryListEntries(registries []dbc.ConfiguredRegistry, fromBaseURL bool) []jsonschema.RegistryListEntry {
	var op dbc.SigningOperation
	entries := make([]jsonschema.RegistryListEntry, 0, len(registries))
	for _, r := range registries {
		origin := string(r.Origin)
		if r.Origin == dbc.RegistryOriginExplicit && fromBaseURL {
			origin = "environment"
		}
		entry := jsonschema.RegistryListEntry{
			Name:   r.Registry.Name,
			URL:    registryurl.ForMessage(r.Registry.BaseURL),
			Origin: origin,
		}
		policy := r.Registry.Signing
		if policy.IsUnsigned() {
			entry.Signer = jsonschema.Signer{Type: string(config.InstallationSignerNone)}
		} else {
			entry.Signer = jsonschema.Signer{Type: dbc.SigningKeyTypeOpenPGP, SigningKey: policy.KeyName()}
			if key, err := op.ResolveKey(policy); err != nil {
				entry.Error = signingKeyUnavailable(err)
			} else {
				entry.Signer.Fingerprint = key.Fingerprint()
			}
		}
		entries = append(entries, entry)
	}
	return entries
}

func (m registryListModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case registryListMsg:
		m.registries = []jsonschema.RegistryListEntry(msg)
		return m, tea.Quit
	default:
		bm, cmd := m.baseModel.Update(msg)
		m.baseModel = bm.(baseModel)
		return m, cmd
	}
}

func (m registryListModel) View() tea.View { return tea.NewView("") }

func (m registryListModel) IsJSONMode() bool { return m.jsonOutput }

func (m registryListModel) FinalOutput() string {
	if m.status != 0 {
		if m.jsonOutput {
			return marshalEnvelope("error", jsonschema.ErrorResponse{
				Code:    "registry_list_failed",
				Message: m.err.Error(),
			})
		}
		return ""
	}
	if m.jsonOutput {
		return marshalEnvelope("registry.list.results", jsonschema.RegistryListResponse{Registries: m.registries})
	}
	return registryListTable(m.registries)
}

func registryListTable(registries []jsonschema.RegistryListEntry) string {
	if len(registries) == 0 {
		lipgloss.Fprintln(os.Stderr, "No driver registries are configured.")
		return ""
	}
	var out strings.Builder
	w := tabwriter.NewWriter(&out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tURL\tORIGIN\tSIGNER\tFINGERPRINT\tSTATUS")
	for _, r := range registries {
		signer, status := "unsigned", "-"
		if r.Signer.Type != string(config.InstallationSignerNone) {
			signer = r.Signer.Type
			if r.Signer.SigningKey != "" {
				signer += " (" + r.Signer.SigningKey + ")"
			}
			status = signingKeyStatus(r.Error)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", tableCell(r.Name), tableCell(r.URL), r.Origin,
			tableCell(signer), tableCell(r.Signer.Fingerprint), status)
	}
	w.Flush()
	return strings.TrimRight(out.String(), "\n")
}
