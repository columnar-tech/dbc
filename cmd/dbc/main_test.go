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
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/alexflint/go-arg"
	"github.com/columnar-tech/dbc"
	"github.com/stretchr/testify/require"
)

func renderSubcommandHelp(t *testing.T, argv ...string) string {
	t.Helper()

	var args cmds
	p, err := newParser(&args)
	require.NoError(t, err)

	err = p.Parse(argv)
	require.ErrorIs(t, err, arg.ErrHelp)

	var out bytes.Buffer
	writeHelp(&out, p, true)
	return out.String()
}

// The help does not show the version on a line of its own, which read as
// part of the description, but still offers --version, which prints it.
func TestHelpLeavesOutTheVersionLine(t *testing.T) {
	version := dbc.Version
	dbc.Version = "v9.8.7"
	t.Cleanup(func() { dbc.Version = version })

	check := func(t *testing.T, out string) {
		t.Helper()
		require.Contains(t, out, "Usage: dbc")
		require.NotContains(t, out, "v9.8.7")
		require.Contains(t, out, "--version")
		require.Contains(t, out, "display version and exit")
	}
	for _, argv := range [][]string{
		{"--help"}, {"-h"},
		{"install", "--help"}, {"install", "-h"},
		{"info", "--help"}, {"info", "-h"},
		{"auth", "login", "--help"},
		{"list", "-h"}, {"registry", "list", "-h"}, {"signing-key", "list", "-h"},
		{"package", "build", "-h"},
	} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			out := renderSubcommandHelp(t, argv...)
			check(t, out)
			switch argv[0] {
			case "install", "list", "package", "registry", "signing-key":
				// The usage line, a blank line, the description and another
				// blank line come before the arguments and options.
				command := strings.Join(argv[:len(argv)-1], " ")
				lines := strings.SplitN(out, "\n", 4)
				require.True(t, strings.HasPrefix(lines[0], "Usage: dbc "+command+" "), out)
				require.Empty(t, lines[1], out)
				require.NotEmpty(t, lines[2], out)
				require.False(t, strings.HasPrefix(lines[2], "Usage:"), out)
				require.NotContains(t, out, "\n\n\n")
				require.Equal(t, 1, strings.Count(out, "Usage: "), out)
				if argv[0] == "install" {
					require.Equal(t, "Install a driver.", lines[2])
					require.Contains(t, out, "for more on version constraint syntax.\n\nPositional arguments:\n")
				}
			default:
				// Without a description, the help starts with the usage.
				require.True(t, strings.HasPrefix(out, "Usage: dbc"), out)
			}
		})
	}
	for _, argv := range [][]string{{}, {"auth"}} {
		t.Run("without a subcommand to run: "+strings.Join(argv, " "), func(t *testing.T) {
			var args cmds
			p, err := newParser(&args)
			require.NoError(t, err)
			require.NoError(t, p.Parse(argv))
			var out bytes.Buffer
			writeHelp(&out, p, false)
			check(t, out.String())
			require.True(t, strings.HasPrefix(out.String(), "Usage: dbc"), out.String())
		})
	}

	res := runStartup("", []string{"--version"})
	require.Equal(t, startupVersion, res.kind)
	res = runStartup("", []string{"install", "--version"})
	require.Equal(t, startupVersion, res.kind)
}

func TestFormatErr(t *testing.T) {
	tests := []struct {
		name          string
		err           error
		wantSubstring []string
	}{
		{
			name:          "ErrUnauthorized direct",
			err:           dbc.ErrUnauthorized,
			wantSubstring: []string{dbc.ErrUnauthorized.Error(), "Did you run `dbc auth login`?"},
		},
		{
			name:          "ErrUnauthorized wrapped",
			err:           fmt.Errorf("operation failed: %w", dbc.ErrUnauthorized),
			wantSubstring: []string{dbc.ErrUnauthorized.Error(), "Did you run `dbc auth login`?"},
		},
		{
			name:          "ErrUnauthorizedColumnar direct",
			err:           dbc.ErrUnauthorizedColumnar,
			wantSubstring: []string{dbc.ErrUnauthorizedColumnar.Error(), "active license", "support@columnar.tech"},
		},
		{
			name:          "ErrUnauthorizedColumnar wrapped",
			err:           fmt.Errorf("operation failed: %w", dbc.ErrUnauthorizedColumnar),
			wantSubstring: []string{dbc.ErrUnauthorizedColumnar.Error(), "active license", "support@columnar.tech"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := formatErr(tt.err)
			for _, want := range tt.wantSubstring {
				require.True(t, strings.Contains(got, want),
					"formatErr(%v) = %q, expected to contain %q", tt.err, got, want)
			}
		})
	}
}

func TestFormatErrURLReplacementUnauthorized(t *testing.T) {
	err := fmt.Errorf("failed to fetch drivers: request to mirror.example/index.yaml (URL replacement): 403 Forbidden: %w", dbc.ErrURLReplacementUnauthorized)
	got := formatErr(err)
	require.Contains(t, got, "403 Forbidden")
	require.Contains(t, got, "network.url_replacements")
	require.NotContains(t, got, "dbc auth login")
	require.NotContains(t, got, "license")
}

func TestCmdStatus(t *testing.T) {
	tests := []struct {
		name   string
		cmd    modelCmd
		status int
	}{
		{"install",
			InstallCmd{Driver: "notfound"},
			1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()

			var in bytes.Buffer
			var out bytes.Buffer

			p := tea.NewProgram(tt.cmd.GetModel(), tea.WithInput(&in),
				tea.WithOutput(&out), tea.WithContext(ctx))

			var m tea.Model
			var err error
			done := make(chan struct{})
			go func() {
				m, err = p.Run()
				close(done)
			}()

			<-done

			require.NoError(t, err, out.String())

			if h, ok := m.(HasStatus); ok {
				require.Equal(t, tt.status, h.Status(), "name=%q: cmd=%#v", tt.name, tt.cmd)
			} else {
				t.Fatalf("model doesn't implement HasStatus")
			}
		})
	}
}

func TestInstallHelpMentionsVersionConstraints(t *testing.T) {
	out := renderSubcommandHelp(t, "install", "-h")

	require.Contains(t, out, "Driver to install, optionally with a version constraint")
	require.Contains(t, out, `dbc install "mysql=0.1.0"`)
	require.Contains(t, out, `dbc install "mysql>=1,<2"`)
	require.Contains(t, out, "https://docs.columnar.tech/dbc/guides/installing/#version-constraints")
}

func TestSubcommandSuggestions(t *testing.T) {
	tests := []struct {
		name           string
		invalidCmd     string
		wantSuggestion string
		hasSuggestion  bool
	}{
		{
			name:          "unknown command has no suggestion",
			invalidCmd:    "foobar",
			hasSuggestion: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			suggestion, ok := subcommandSuggestions[tt.invalidCmd]
			require.Equal(t, tt.hasSuggestion, ok, "expected hasSuggestion=%v for command %q", tt.hasSuggestion, tt.invalidCmd)
			if tt.hasSuggestion {
				require.Equal(t, tt.wantSuggestion, suggestion, "wrong suggestion for command %q", tt.invalidCmd)
			}
		})
	}
}

// An error from parsing the arguments ends with exactly one newline, so the
// shell prompt starts on a line of its own.
func TestParseErrorEndsWithANewline(t *testing.T) {
	check := func(t *testing.T, argv []string, wantErr string) {
		t.Helper()
		res := runStartup("", argv)
		require.Equal(t, startupParseError, res.kind)
		require.NotNil(t, res.parser)

		var out bytes.Buffer
		writeParseError(&out, res.parser, res.parseErr.Error(), argv, res.parser.SubcommandNames()...)
		s := out.String()
		require.True(t, strings.HasPrefix(s, "Usage: dbc"), s)
		require.True(t, strings.HasSuffix(s, "\nerror: "+wantErr+"\n"), s)
	}

	check(t, []string{"install"}, "DRIVER is required")
	check(t, []string{"install", "--no-such-option", "foo"}, "unknown argument --no-such-option")
	check(t, []string{"instal", "foo"}, "invalid subcommand: instal")

	t.Run("with a suggestion", func(t *testing.T) {
		subcommandSuggestions["instal"] = "install"
		t.Cleanup(func() { delete(subcommandSuggestions, "instal") })
		check(t, []string{"instal", "foo"}, "invalid subcommand: instal. Did you mean: dbc install?")
	})
}

// With an empty version, go-arg writes no version line and offers no
// --version option, and the help keeps its order.
func TestHelpWithoutAVersion(t *testing.T) {
	version := dbc.Version
	dbc.Version = ""
	t.Cleanup(func() { dbc.Version = version })

	for _, argv := range [][]string{{"--help"}, {"info", "-h"}} {
		out := renderSubcommandHelp(t, argv...)
		require.True(t, strings.HasPrefix(out, "Usage: dbc "), out)
		require.NotContains(t, out, "display version and exit")
	}
	lines := strings.SplitN(renderSubcommandHelp(t, "install", "-h"), "\n", 4)
	require.True(t, strings.HasPrefix(lines[0], "Usage: dbc install "), lines[0])
	require.Empty(t, lines[1])
	require.Equal(t, "Install a driver.", lines[2])

	res := runStartup("", []string{"--version"})
	require.Equal(t, startupParseError, res.kind)
	require.EqualError(t, res.parseErr, "unknown argument --version")
}
