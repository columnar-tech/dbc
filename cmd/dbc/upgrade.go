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
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"text/tabwriter"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/columnar-tech/dbc/config"
	"github.com/columnar-tech/dbc/internal/jsonschema"
	"github.com/mattn/go-isatty"
)

type UpgradeCmd struct {
	Drivers []string           `arg:"positional" placeholder:"DRIVER" help:"Drivers to upgrade"`
	All     bool               `arg:"--all" help:"Consider all drivers at the install level"`
	Level   config.ConfigLevel `arg:"-l" help:"Config level to upgrade (user, system)"`
	Yes     bool               `arg:"-y,--yes" help:"Apply the plan without confirmation"`
	DryRun  bool               `arg:"--dry-run" help:"Show the plan without downloading or installing packages"`
	Json    bool               `arg:"--json" help:"Print the plan and results as JSON"`
}

func (c UpgradeCmd) GetModel() tea.Model {
	return c.getModel(false)
}

func (c UpgradeCmd) getModel(quiet bool) tea.Model {
	m := c.GetModelCustom(defaultBaseModel()).(upgradeModel)
	m.quiet = quiet
	switch {
	case c.Json || quiet || !isatty.IsTerminal(os.Stdout.Fd()):
		// stdout is for JSON, quiet or redirected: ask on stderr, where
		// the user who answers can read the plan.
		if m.terminal && !c.Yes {
			m.planOutput = os.Stderr
		}
	default:
		m.planOutput = os.Stdout
	}
	return m
}

func (c UpgradeCmd) GetModelCustom(base baseModel) tea.Model {
	return upgradeModel{
		baseModel: base,
		command:   c,
		cfg:       getConfig(c.Level),
		// The plan and the question go to stderr when stdout is not for
		// people, so stdin and stderr decide whether anyone can answer.
		terminal: isatty.IsTerminal(os.Stdin.Fd()) && isatty.IsTerminal(os.Stderr.Fd()),
		input:    os.Stdin,
	}
}

type upgradeModel struct {
	baseModel
	command    UpgradeCmd
	quiet      bool
	cfg        config.Config
	terminal   bool
	input      io.Reader
	planOutput io.Writer
	response   jsonschema.UpgradeResponse
	planShown  bool
}

type upgradeFinished struct {
	response  jsonschema.UpgradeResponse
	planShown bool
	status    int
}

func (m upgradeModel) IsJSONMode() bool { return m.command.Json }

func (m upgradeModel) Init() tea.Cmd {
	return func() tea.Msg { return m.run(context.Background()) }
}

func (m upgradeModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case upgradeFinished:
		m.response, m.planShown, m.status = msg.response, msg.planShown, msg.status
		return m, tea.Quit
	case error:
		m.err, m.status = msg, 1
		return m, tea.Quit
	default:
		return m, nil
	}
}

func (m upgradeModel) run(ctx context.Context) tea.Msg {
	c := m.command
	if c.All == (len(c.Drivers) > 0) {
		return errors.New("specify driver names or --all")
	}
	if !c.DryRun && !c.Yes && !m.terminal {
		return errors.New("--yes is required without a terminal to confirm the plan")
	}
	if m.cfg.Level == config.ConfigUnknown {
		return errors.New("could not locate the install configuration")
	}
	names := c.Drivers
	if c.All {
		var err error
		names, err = config.PrimaryRegistrationIDs(m.cfg)
		if err != nil {
			return err
		}
		slices.Sort(names)
	}

	p := newUpgradePlanner(m.baseModel)
	finished := upgradeFinished{response: jsonschema.UpgradeResponse{
		Level: m.cfg.Level.String(), DryRun: c.DryRun, Drivers: make([]jsonschema.UpgradeRow, 0, len(names)),
	}}
	seen := make(map[string]bool, len(names))
	hasUpdates := false
	items := make([]upgradeItem, 0, len(names))
	for _, name := range names {
		id := name
		if runtime.GOOS == "windows" {
			id = strings.ToLower(id)
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		item := p.plan(ctx, m.cfg, name, c.DryRun)
		items = append(items, item)
		finished.response.Drivers = append(finished.response.Drivers, item.row)
		switch {
		case item.row.Status == upgradePlanned:
			hasUpdates = true
		case m.planRowFailed(item.row):
			finished.status = 1
		}
	}
	if !hasUpdates || c.DryRun {
		return finished
	}
	if m.planOutput != nil {
		if _, err := io.WriteString(m.planOutput, upgradePlanTable(finished.response)); err != nil {
			return fmt.Errorf("display upgrade plan: %w", err)
		}
		finished.planShown = true
	}
	if !c.Yes {
		if _, err := fmt.Fprint(m.planOutput, "Apply these upgrades? [y/N] "); err != nil {
			return fmt.Errorf("display upgrade confirmation: %w", err)
		}
		answer, err := bufio.NewReader(m.input).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("read upgrade confirmation: %w", err)
		}
		switch strings.ToLower(strings.TrimSpace(answer)) {
		case "y", "yes":
		default:
			// Declining leaves the drivers out of date, so the run fails
			// like apt, dnf and Homebrew's ask mode do.
			finished.response.Cancelled = true
			finished.status = 1
			return finished
		}
	}

	for i, item := range items {
		if item.row.Status != upgradePlanned {
			continue
		}
		result := p.apply(ctx, m.cfg, m.baseModel, item)
		finished.response.Drivers[i].Result = &result
		if result.Status == "failed" {
			finished.status = 1
		}
	}
	return finished
}

func (m upgradeModel) FinalOutput() string {
	if m.command.Json {
		kind := "upgrade.response"
		var payload any = m.response
		if m.err != nil {
			kind = "error"
			payload = jsonschema.ErrorResponse{Code: "upgrade_error", Message: redactURLSecrets(m.err, nil).Error()}
		}
		return marshalEnvelope(kind, payload)
	}
	if m.err != nil {
		return ""
	}

	var out strings.Builder
	if !m.planShown {
		out.WriteString(upgradePlanTable(m.response))
	}
	for _, row := range m.response.Drivers {
		if row.Result == nil {
			continue
		}
		if row.Result.Status == "updated" {
			fmt.Fprintf(&out, "Updated %s to %s\n", tableCell(row.Driver), tableCell(row.CandidateVersion))
		} else {
			out.WriteString(upgradeFailure(row))
		}
	}
	return strings.TrimRight(out.String(), "\n")
}

// ExitWarning reports a declined plan, also with quiet, and preserves row
// diagnostics when quiet suppresses the plan and results. JSON already carries
// both in the response envelope.
func (m upgradeModel) ExitWarning() string {
	if m.command.Json {
		return ""
	}

	var out strings.Builder
	if m.quiet {
		for _, row := range m.response.Drivers {
			if !m.planShown && row.Warning != nil {
				fmt.Fprintf(&out, "warning: %s (%s): %s\n", tableCell(row.Driver), row.Warning.Code, tableCell(row.Warning.Message))
			}
			if !m.planShown {
				for _, line := range noticeWarnings(row.Notices) {
					out.WriteString(line + "\n")
				}
			}
			if m.planRowFailed(row) {
				fmt.Fprintf(&out, "%s: %s (%s): %s\n", row.Status, tableCell(row.Driver), row.Reason, tableCell(row.Message))
			}
			if row.Result != nil && row.Result.Status == "failed" {
				out.WriteString(upgradeFailure(row))
			}
		}
	}
	if m.response.Cancelled {
		out.WriteString("Upgrade cancelled.\n")
	}
	return strings.TrimRight(out.String(), "\n")
}

func (m upgradeModel) planRowFailed(row jsonschema.UpgradeRow) bool {
	return row.Status == upgradeBlocked ||
		(row.Status == upgradeSkipped && !m.command.All && !upToDate(row))
}

func upgradeFailure(row jsonschema.UpgradeRow) string {
	return fmt.Sprintf("Failed to update %s (%s): %s\n", tableCell(row.Driver), row.Result.Reason, tableCell(row.Result.Message))
}

func upgradePlanTable(response jsonschema.UpgradeResponse) string {
	if len(response.Drivers) == 0 {
		return fmt.Sprintf("No drivers registered at the %s level.\n", response.Level)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "Upgrade plan (%s level)\n", response.Level)
	w := tabwriter.NewWriter(&out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "DRIVER	CURRENT	CANDIDATE	SOURCE	STATUS	REASON")
	for _, row := range response.Drivers {
		reason := row.Reason
		if row.Message != "" {
			reason += ": " + row.Message
		}
		if row.Warning != nil {
			reason += " (warning " + row.Warning.Code + ": " + row.Warning.Message + ")"
		}
		fmt.Fprintf(w, "%s	%s	%s	%s	%s	%s\n", tableCell(row.Driver), tableCell(row.CurrentVersion),
			tableCell(row.CandidateVersion), tableCell(row.Source), row.Status, tableCell(reason))
	}
	w.Flush()
	// Registry notices can be long, so they follow the table.
	for _, row := range response.Drivers {
		for _, line := range noticeWarnings(row.Notices) {
			out.WriteString(line + "\n")
		}
	}
	return out.String()
}

// tableCell returns value for a cell of a plain-text table or message: "-"
// when it's empty, and with control characters, such as a tab or a line
// break that would break the layout, replaced by spaces.
func tableCell(value string) string {
	if value == "" {
		return "-"
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, value)
}

// upToDate reports whether row skips a driver that already has the newest
// version the plan could select. A driver named on the command line is then
// fine as it is, so it does not fail the command.
func upToDate(row jsonschema.UpgradeRow) bool {
	return row.Status == upgradeSkipped && (row.Reason == "same_version" || row.Reason == "current_newer")
}
