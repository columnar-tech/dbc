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
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/alexflint/go-arg"
	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/auth"
	"github.com/columnar-tech/dbc/cmd/dbc/completions"
	"github.com/columnar-tech/dbc/config"
	"github.com/columnar-tech/dbc/internal"
	"github.com/columnar-tech/dbc/internal/registryurl"
	"github.com/mattn/go-isatty"
)

var (
	errStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("1"))
	checkMark = lipgloss.NewStyle().Foreground(lipgloss.Color("42")).SetString("✓")
	skipMark  = lipgloss.NewStyle().Foreground(lipgloss.Color("3")).SetString("-")
)

type modelCmd interface {
	GetModel() tea.Model
}

func errCmd(format string, a ...any) tea.Cmd {
	return func() tea.Msg {
		return fmt.Errorf(format, a...)
	}
}

type HasFinalOutput interface {
	FinalOutput() string
}

// HasPreamble is implemented by models that want to print text to stdout before
// the TUI renderer starts. This is a workaround for a regression in bubbletea
// v2 where tea.Println calls inside a model's Update() destroys scrollback. It
// might be this issue: https://github.com/charmbracelet/bubbletea/issues/1571
// or https://github.com/charmbracelet/bubbletea/issues/1613.
type HasPreamble interface {
	Preamble() string
}

// HasExitWarning is implemented by models that may have to warn about the
// state they leave behind. It is called once after the program stops, also
// when the program was interrupted, and the warning goes to stderr.
type HasExitWarning interface {
	ExitWarning() string
}

func printExitWarning(m tea.Model) {
	if w, ok := m.(HasExitWarning); ok {
		if warning := w.ExitWarning(); warning != "" {
			fmt.Fprintln(os.Stderr, warning)
		}
	}
}

type HasStatus interface {
	Status() int
	Err() error
}

// NeedsRenderer is implemented by models that render a live TUI (spinners,
// progress bars, interactive lists). Models that only use tea.Println /
// tea.Printf and return an empty View do not need the renderer.
type NeedsRenderer interface {
	NeedsRenderer()
}

var (
	userAgentSuffix string

	dbcClient          *dbc.Client
	dbcClientErr       error
	dbcClientOnce      = &sync.Once{}
	baseURLWarningOnce sync.Once
	// dbcClientFromBaseURL is true when DBC_BASE_URL chose the registries
	// of dbcClient. It's recorded with the client rather than read from the
	// environment again, so a list of the registries labels them by the
	// configuration they were actually built from.
	dbcClientFromBaseURL bool

	// globalRegistryConfig is loaded once at startup and reused by every client
	// built in this process, including clients rebuilt after reading a project's
	// dbc.toml registry section.
	globalRegistryConfig *dbc.GlobalConfig

	// startupRegistryConfigErr records a global config load failure. Registry
	// operations return it instead of silently using default registries, which
	// could send requests to an upstream the user meant to avoid.
	startupRegistryConfigErr error
)

func newDefaultClient() (builtClient, error) {
	return buildDBCClient(nil)
}

// authHTTPClient returns an *http.Client suitable for auth flows (device-code
// login, license fetch, etc.) that do not need driver registries resolved.
// It bypasses dbc.NewClient's registry resolution so registry misconfiguration
// — a valid state for a user who is about to run `dbc auth login` to fix it —
// cannot break login. It carries the DBC_USER_AGENT_SUFFIX suffix, if any.
func authHTTPClient() *http.Client {
	opts := []dbc.Option{dbc.WithRegistries(nil)}
	if userAgentSuffix != "" {
		opts = append(opts, dbc.WithUserAgentSuffix(userAgentSuffix))
	}
	c, err := dbc.NewClient(opts...)
	if err != nil {
		// Impossible in practice: WithRegistries skips registry
		// configuration. Fall back to http.DefaultClient so auth still works.
		return http.DefaultClient
	}
	return c.HTTPClient()
}

// setUserAgentSuffix records the DBC_USER_AGENT_SUFFIX value for every client
// the CLI builds. Must run before the program issues requests, as
// dbc.DefaultClient requires.
func setUserAgentSuffix(suffix string) {
	userAgentSuffix = suffix
	if suffix != "" {
		// Package downloads (PkgInfo.DownloadPackage) use the package-level
		// client rather than dbcClient.
		dbc.DefaultClient = authHTTPClient()
	}
}

// newDBCClient builds a client with the given project registry configuration.
// Callers pass nil for process-wide operations (search, info, install);
// project commands (add, sync, remove) pass the one parsed from dbc.toml.
func newDBCClient(project *dbc.ProjectConfig) (*dbc.Client, error) {
	b, err := buildDBCClient(project)
	return b.client, err
}

// builtClient is a client together with whether DBC_BASE_URL chose its
// registries.
type builtClient struct {
	client      *dbc.Client
	fromBaseURL bool
}

// buildDBCClient builds a client as newDBCClient does, and records whether
// DBC_BASE_URL chose its registries.
func buildDBCClient(project *dbc.ProjectConfig) (builtClient, error) {
	// Check DBC_BASE_URL first, so that its error isn't hidden behind a
	// global config error.
	var baseURL *url.URL
	if val := os.Getenv("DBC_BASE_URL"); val != "" {
		u, err := registryurl.Parse(val)
		if err != nil {
			// Warn now because client setup failed. The parse error may
			// expose credentials, so it's left out.
			warnBaseURLOverride()
			return builtClient{}, errors.New("invalid DBC_BASE_URL: expected an absolute HTTP or HTTPS URL with a host")
		}
		baseURL = u
	}
	if startupRegistryConfigErr != nil {
		return builtClient{}, startupRegistryConfigErr
	}
	var opts []dbc.Option
	// The global config also carries the URL replacements, which apply even
	// when DBC_BASE_URL chooses the registry.
	if globalRegistryConfig != nil {
		opts = append(opts, dbc.WithGlobalConfig(globalRegistryConfig))
	}
	// DBC_BASE_URL replaces the registries, including the project's, but
	// the project's signing key definitions still apply to its other
	// sources.
	if project != nil {
		opts = append(opts, dbc.WithProjectConfig(project))
	}
	if baseURL != nil {
		opts = append(opts, dbc.WithRegistries([]dbc.Registry{{BaseURL: baseURL}}))
	}

	if userAgentSuffix != "" {
		opts = append(opts, dbc.WithUserAgentSuffix(userAgentSuffix))
	}

	c, err := dbc.NewClient(opts...)
	if err != nil {
		return builtClient{}, err
	}
	return builtClient{client: c, fromBaseURL: baseURL != nil}, nil
}

// setDBCClient swaps the process-wide client, so subsequent calls through
// getDriverRegistry pick up the new registry list. Project commands call
// this after parsing dbc.toml.
//
// This only swaps dbcClient, not dbcClientErr/dbcClientOnce. That's
// safe because cmd/dbc is a single-command-per-process binary: one user
// invocation is one Go process. resetClientState() at the top of
// runStartup clears ALL cached state at the start of every run, so a
// "stale dbcClientErr after setDBCClient" scenario across runs cannot
// happen. In-process reuse is a test-only concern and is handled there.
func setDBCClient(b builtClient) {
	dbcClient = b.client
	dbcClientFromBaseURL = b.fromBaseURL
}

// resetClientState returns the process-wide client and global config to
// their pre-startup state. Called at the top of runStartup so each
// invocation begins from a clean slate, and so repeated in-process startups
// cannot leak configuration from one call to the next.
func resetClientState() {
	dbcClient = nil
	dbcClientFromBaseURL = false
	dbcClientErr = nil
	dbcClientOnce = &sync.Once{}
	baseURLWarningOnce = sync.Once{}
	globalRegistryConfig = nil
	startupRegistryConfigErr = nil
	_ = dbc.SetDefaultURLReplacements(nil)
}

func initDBCClient() error {
	dbcClientOnce.Do(func() {
		// Re-check dbcClient — a project command may have already built one
		// via applyProjectRegistries before the lazy path was first hit.
		if dbcClient == nil {
			var b builtClient
			b, dbcClientErr = newDefaultClient()
			setDBCClient(b)
		}
	})
	return dbcClientErr
}

// warnBaseURLOverride reports the deprecation when a command uses the registry
// list, or when an invalid value stops the client from being built.
func warnBaseURLOverride() {
	if os.Getenv("DBC_BASE_URL") != "" {
		baseURLWarningOnce.Do(func() {
			fmt.Fprintln(os.Stderr, "warning: DBC_BASE_URL is deprecated. Set [[registries]] and exclude_builtin_registries = true in config.toml, or use network.url_replacements for mirrors.")
		})
	}
}

// use these so we can override them in tests
var (
	getDriverRegistry      = defaultGetDriverRegistry
	listRegistries         = configuredRegistries
	getSingleRegistryIndex = fetchRegistryIndex
)

// defaultGetDriverRegistry searches every registry of the process-wide
// client.
func defaultGetDriverRegistry() (dbc.Index, error) {
	if err := initDBCClient(); err != nil {
		return nil, fmt.Errorf("failed to initialize client: %w", err)
	}
	if len(dbcClient.Registries()) == 0 {
		return nil, errNoRegistries
	}
	warnBaseURLOverride()
	return dbcClient.FetchIndex(context.Background())
}

// errNoRegistries is returned where a command needs the drivers of the
// registries but the configuration excludes every one of them.
var errNoRegistries = errors.New("no driver registries are configured; add a [[registries]] entry, or remove exclude_builtin_registries = true from the configuration that sets it")

// configuredRegistries lists the registries the client resolves drivers from.
func configuredRegistries() ([]dbc.Registry, error) {
	if err := initDBCClient(); err != nil {
		return nil, fmt.Errorf("failed to initialize client: %w", err)
	}
	warnBaseURLOverride()
	return dbcClient.Registries(), nil
}

func configuredBuiltinRegistries() ([]dbc.Registry, error) {
	if _, err := configuredRegistries(); err != nil {
		return nil, err
	}
	var builtins []dbc.Registry
	for _, entry := range dbcClient.ConfiguredRegistries() {
		if entry.Origin == dbc.RegistryOriginBuiltin {
			builtins = append(builtins, entry.Registry)
		}
	}
	return builtins, nil
}

// fetchRegistryIndex fetches the index of one registry of the process-wide
// client only. Unlike a search over all registries, any failure is an error.
// r must be one of the client's registries, as configuredRegistries lists
// them; the client's configuration of it is used, as by a search.
func fetchRegistryIndex(r dbc.Registry) (dbc.Index, error) {
	if err := initDBCClient(); err != nil {
		return nil, fmt.Errorf("failed to initialize client: %w", err)
	}
	return dbcClient.FetchRegistryIndex(context.Background(), r.BaseURL)
}

func findDriver(name string, drivers []dbc.Driver) (dbc.Driver, error) {
	idx := slices.IndexFunc(drivers, func(d dbc.Driver) bool {
		return d.Path == name
	})

	if idx == -1 {
		return dbc.Driver{}, fmt.Errorf("driver `%s` not found in driver registry index; try: `dbc search` to list available drivers", name)
	}
	return drivers[idx], nil
}

type progressMsg struct {
	total   int64
	written int64
}

func downloadPkg(p dbc.PkgInfo) (*os.File, error) {
	// A locked sync can get here without building a registry client.
	if startupRegistryConfigErr != nil {
		// Like the errors of DownloadPackage, say that the download failed.
		return nil, fmt.Errorf("failed to download driver: %w", startupRegistryConfigErr)
	}
	return p.DownloadPackage(func(written, total int64) {
		prog.Send(progressMsg{total: total, written: written})
	})
}

func getConfig(c config.ConfigLevel) config.Config {
	switch c {
	case config.ConfigSystem, config.ConfigUser:
		return config.Get()[c]
	default:
		return config.Default()
	}
}

type baseModel struct {
	getDriverRegistry func() (dbc.Index, error)
	// downloadPkg downloads a registry archive into a temporary directory of
	// its own and returns the file. The caller removes the whole directory.
	downloadPkg func(p dbc.PkgInfo) (*os.File, error)
	// getRegistries lists the configured registries without fetching an index.
	getRegistries        func() ([]dbc.Registry, error)
	getBuiltinRegistries func() ([]dbc.Registry, error)
	// getRegistryIndex fetches the index of a single registry.
	getRegistryIndex func(dbc.Registry) (dbc.Index, error)
	// downloadHTTP downloads an archive without registry credentials into a
	// temporary directory of its own and returns the file. The caller removes
	// the whole directory.
	downloadHTTP func(context.Context, dbc.PkgInfo) (*os.File, error)
	// fetchHTTP reads a small file, such as a checksum file, without registry
	// credentials.
	fetchHTTP func(context.Context, *url.URL) ([]byte, error)
	// projectSigningPolicy looks up a [signing_keys] definition of the
	// project's dbc.toml.
	projectSigningPolicy func(string) (dbc.SigningPolicy, error)

	status int
	err    error
}

func (m baseModel) Init() tea.Cmd       { return nil }
func (m baseModel) View() tea.View      { return tea.NewView("") }
func (m baseModel) Status() int         { return m.status }
func (m baseModel) Err() error          { return m.err }
func (m baseModel) FinalOutput() string { return "" }

// isQuitKey reports whether a key press asks the program to stop.
func isQuitKey(msg tea.KeyPressMsg) bool {
	switch msg.String() {
	case "ctrl+c", "ctrl+d", "esc":
		return true
	}
	return false
}

func (m baseModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		if isQuitKey(msg) {
			return m, tea.Quit
		}
	case error:
		m.status, m.err = 1, msg
		return m, tea.Quit
	}
	return m, nil
}

type cmds struct {
	Search     *SearchCmd       `arg:"subcommand" help:"Search for a driver"`
	Install    *InstallCmd      `arg:"subcommand" help:"Install a driver"`
	Upgrade    *UpgradeCmd      `arg:"subcommand" help:"Upgrade installed drivers"`
	Uninstall  *UninstallCmd    `arg:"subcommand" help:"Uninstall a driver"`
	List       *ListCmd         `arg:"subcommand" help:"List installed drivers"`
	Info       *InfoCmd         `arg:"subcommand" help:"Get information about a driver"`
	Docs       *DocsCmd         `arg:"subcommand" help:"Open driver documentation in a web browser"`
	Init       *InitCmd         `arg:"subcommand" help:"Initialize a new dbc driver list"`
	Add        *AddCmd          `arg:"subcommand" help:"Add a driver to the driver list"`
	Remove     *RemoveCmd       `arg:"subcommand" help:"Remove a driver from the driver list"`
	Sync       *SyncCmd         `arg:"subcommand" help:"Sync installed drivers with drivers in the driver list"`
	Lock       *LockCmd         `arg:"subcommand" help:"Create or update the lock file from the driver list without installing drivers"`
	Package    *PackageCmd      `arg:"subcommand" help:"Build driver packages"`
	Registry   *RegistryCmd     `arg:"subcommand" help:"Show the configured driver registries"`
	SigningKey *SigningKeyCmd   `arg:"subcommand:signing-key" help:"Show the configured signing keys"`
	Auth       *AuthCmd         `arg:"subcommand" help:"Manage driver registry credentials"`
	Completion *completions.Cmd `arg:"subcommand,hidden"`
	Quiet      bool             `arg:"-q,--quiet" help:"Suppress all output"`
}

func (cmds) Version() string {
	return dbc.Version
}

// writeHelp writes the help for the subcommand that p parsed. With
// withDescription set, the description of the subcommand follows the usage
// line, set apart by blank lines. go-arg starts the help with the version on
// a line of its own, which dbc leaves out; --version still prints it.
func writeHelp(w io.Writer, p *arg.Parser, withDescription bool) {
	var help strings.Builder
	p.WriteHelpForSubcommand(&help, p.SubcommandNames()...)
	out := strings.TrimPrefix(help.String(), dbc.Version+"\n")
	if d, ok := p.Subcommand().(arg.Described); ok && withDescription {
		// The usage ends at the first blank line, so this still works if
		// go-arg wraps a long usage line.
		usage, rest, ok := strings.Cut(out, "\n\n")
		out = strings.TrimRight(usage, "\n") + "\n\n" + strings.TrimRight(d.Description(), "\n") + "\n"
		if ok {
			out += "\n" + rest
		}
	}
	fmt.Fprint(w, out)
}

var prog *tea.Program

func formatErr(err error) string {
	switch {
	case errors.Is(err, auth.ErrTrialExpired):
		return errStyle.Render("Could not download license, trial has expired")
	case errors.Is(err, auth.ErrNoTrialLicense):
		return errStyle.Render("Could not download license, trial not started")
	case errors.Is(err, dbc.ErrURLReplacementUnauthorized):
		return errStyle.Render("Error: "+err.Error()) + "\n" +
			msgStyle.Render("The URL replacement target is configured in network.url_replacements of your user config. Check that it allows anonymous access.")
	case errors.Is(err, dbc.ErrUnauthorized):
		return errStyle.Render(err.Error()) + "\n" +
			msgStyle.Render("Did you run `dbc auth login`?")
	case errors.Is(err, dbc.ErrUnauthorizedColumnar):
		return errStyle.Render(err.Error()) + "\n" +
			msgStyle.Render("Installing this driver requires a license. Verify you have an active license at https://console.columnar.tech/licenses and try this command again. Contact support@columnar.tech if you believe this is an error.")
	default:
		return errStyle.Render("Error: " + err.Error())
	}
}

var subcommandSuggestions = map[string]string{}

func failSubcommandAndSuggest(p *arg.Parser, msg string, subcommand ...string) {
	writeParseError(os.Stderr, p, msg, os.Args[1:], subcommand...)
	os.Exit(2)
}

// writeParseError writes the usage and an error from parsing argv to w. The
// error ends with a newline, with or without a suggestion.
func writeParseError(w io.Writer, p *arg.Parser, msg string, argv []string, subcommand ...string) {
	// Extract the invalid command from argv by scanning for the first non-flag
	// arg
	var invalidCmd string
	for _, arg := range argv {
		if !strings.HasPrefix(arg, "-") {
			invalidCmd = arg
			break
		}
	}

	p.WriteUsageForSubcommand(w, subcommand...)
	fmt.Fprintf(w, "error: %s", msg)

	// Optionally add suggestion
	if invalidCmd != "" {
		if suggestion, ok := subcommandSuggestions[invalidCmd]; ok {
			fmt.Fprintf(w, ". Did you mean: dbc %s?", suggestion)
		}
	}
	fmt.Fprintln(w)
}

// loadStartupRegistryConfig reads the user's global config.toml and stashes
// it into globalRegistryConfig. Extracted from main() so tests can exercise
// the same startup path. A load failure is reported as a warning and retained
// so registry operations cannot fall back to the default upstream.
func loadStartupRegistryConfig(configDir string) string {
	cfg, err := dbc.LoadGlobalConfig(configDir)
	if err != nil {
		startupRegistryConfigErr = err
		return fmt.Sprintf("warning: failed to load registry config: %v", err)
	}
	globalRegistryConfig = cfg
	if cfg != nil {
		// Cannot fail: LoadGlobalConfig validated the rules.
		_ = dbc.SetDefaultURLReplacements(cfg.Network.URLReplacements)
	}
	return ""
}

// startupKind names the terminal states of the startup sequence so main()
// can react to each one without duplicating the dispatch logic the test
// exercises.
type startupKind int

const (
	// startupModel means startup resolved to a runnable bubbletea model.
	startupModel startupKind = iota
	// startupHelp means parsing completed but the user asked for help.
	startupHelp
	// startupVersion means the user asked for --version.
	startupVersion
	// startupParseError means argv parsing failed with a non-help error.
	startupParseError
	// startupNoSubcommand means the user provided no subcommand.
	startupNoSubcommand
	// startupHelpOnlyCmd is a subcommand that only prints its help text
	// (AuthCmd, LicenseCmd, bare completions.Cmd).
	startupHelpOnlyCmd
	// startupCompletionShell means the user asked for a completion script.
	startupCompletionShell
	// startupUnknownSubcommand means parsing succeeded but the subcommand
	// type isn't one we know how to dispatch. Indicates a programming error.
	startupUnknownSubcommand
)

// startupResult is the outcome of runStartup.
type startupResult struct {
	kind        startupKind
	parser      *arg.Parser
	args        *cmds
	parseErr    error
	model       tea.Model
	shellScript string
}

// runStartup executes the full startup sequence shared by main() and tests:
//  1. load the global registry config (skipped when configDir is empty —
//     callers use "" to signal that no user config directory could be
//     located, which preserves pre-refactor behavior of leaving default
//     registries untouched instead of reading ./config.toml from cwd),
//  2. parse argv,
//  3. select the subcommand and build its bubbletea model (for model commands).
//
// No dbcClient is constructed along the way — project commands' models
// build it lazily via applyProjectRegistries once they decode dbc.toml.
// Reintroducing an eager initDBCClient() anywhere between steps 1 and 3
// would break the "global exclude_builtin_registries=true + project supplies
// registries" scenario, which is why tests drive this helper end-to-end.
func runStartup(configDir string, argv []string) startupResult {
	// Reset all cached client state at the start of every startup so the
	// same process can run multiple commands without one invocation's
	// configuration leaking into the next (matters for tests and for any
	// embedder that calls runStartup more than once).
	resetClientState()

	if configDir == "" {
		// No user config directory available — leave globalRegistryConfig
		// cleared by resetClientState so this invocation runs with
		// default registries only.
	} else if msg := loadStartupRegistryConfig(configDir); msg != "" {
		fmt.Fprintln(os.Stderr, msg)
	}

	args := &cmds{}
	p, err := newParser(args)
	if err != nil {
		return startupResult{kind: startupParseError, parser: p, args: args, parseErr: err}
	}

	if err := p.Parse(argv); err != nil {
		switch err {
		case arg.ErrHelp:
			return startupResult{kind: startupHelp, parser: p, args: args}
		case arg.ErrVersion:
			return startupResult{kind: startupVersion, parser: p, args: args}
		default:
			return startupResult{kind: startupParseError, parser: p, args: args, parseErr: err}
		}
	}

	if p.Subcommand() == nil {
		return startupResult{kind: startupNoSubcommand, parser: p, args: args}
	}

	switch sub := p.Subcommand().(type) {
	case *AuthCmd, *LicenseCmd, *PackageCmd, *RegistryCmd, *SigningKeyCmd, *completions.Cmd:
		return startupResult{kind: startupHelpOnlyCmd, parser: p, args: args}
	case completions.ShellImpl:
		return startupResult{kind: startupCompletionShell, parser: p, args: args, shellScript: sub.GetScript()}
	case *UpgradeCmd:
		return startupResult{kind: startupModel, parser: p, args: args, model: sub.getModel(args.Quiet)}
	case modelCmd:
		return startupResult{kind: startupModel, parser: p, args: args, model: sub.GetModel()}
	default:
		return startupResult{kind: startupUnknownSubcommand, parser: p, args: args}
	}
}

func main() {
	// Attempt to enable VT processing or disable colors if we can't
	initVTProcessing()

	configDir, cfgErr := internal.GetUserConfigPath()
	if cfgErr != nil {
		fmt.Fprintf(os.Stderr, "warning: failed to locate config directory: %v\n", cfgErr)
	}

	res := runStartup(configDir, os.Args[1:])
	p, args := res.parser, res.args

	switch res.kind {
	case startupParseError:
		if p == nil {
			fmt.Fprintf(os.Stderr, "error creating argument parser: %v\n", res.parseErr)
			os.Exit(1)
		}
		failSubcommandAndSuggest(p, res.parseErr.Error(), p.SubcommandNames()...)
	case startupHelp:
		writeHelp(os.Stdout, p, true)
		os.Exit(0)
	case startupVersion:
		fmt.Println(dbc.Version)
		os.Exit(0)
	case startupNoSubcommand:
		writeHelp(os.Stdout, p, false)
		os.Exit(1)
	case startupHelpOnlyCmd:
		writeHelp(os.Stdout, p, false)
		os.Exit(2)
	case startupCompletionShell:
		fmt.Print(res.shellScript)
		os.Exit(0)
	case startupUnknownSubcommand:
		fmt.Fprintf(os.Stderr, "internal error: unrecognized subcommand %T\n", p.Subcommand())
		os.Exit(1)
	}

	m := res.model

	// f, err := tea.LogToFile("debug.log", "debug")
	// if err != nil {
	// 	fmt.Println("Error creating log file:", err)
	// 	os.Exit(1)
	// }
	// defer f.Close()

	_, needsRenderer := m.(NeedsRenderer)
	if jm, ok := m.(interface{ IsJSONMode() bool }); ok && jm.IsJSONMode() {
		needsRenderer = false
	}

	setUserAgentSuffix(os.Getenv("DBC_USER_AGENT_SUFFIX"))

	// Work around https://github.com/columnar-tech/dbc/issues/351
	usedRenderer := false
	if !isatty.IsTerminal(os.Stdout.Fd()) || !needsRenderer {
		prog = tea.NewProgram(m, tea.WithoutRenderer(), tea.WithInput(nil))
	} else if args.Quiet {
		// Quiet still prints stderr as GNU standard is to suppress "usual" output
		prog = tea.NewProgram(m, tea.WithoutRenderer(), tea.WithInput(nil), tea.WithOutput(os.Stderr))
	} else {
		prog = tea.NewProgram(m)
		usedRenderer = true
	}

	if !args.Quiet {
		if hp, ok := m.(HasPreamble); ok {
			if preamble := hp.Preamble(); preamble != "" {
				lipgloss.Print(preamble)
			}
		}
	}

	var runErr error
	m, runErr = prog.Run()
	printExitWarning(m)
	if runErr != nil {
		fmt.Fprintln(os.Stderr, "Error running program:", runErr)
		os.Exit(1)
	}

	// Work around https://github.com/columnar-tech/dbc/issues/351
	if usedRenderer {
		suppressTerminalProbeResponses()
	}

	inJSONMode := false
	if jm, ok := m.(interface{ IsJSONMode() bool }); ok {
		inJSONMode = jm.IsJSONMode()
	}
	// Always print FinalOutput in JSON mode — machine-readable payloads must
	// not be suppressed by --quiet. For non-JSON mode, respect the quiet flag.
	if !args.Quiet || inJSONMode {
		if fo, ok := m.(HasFinalOutput); ok {
			if output := fo.FinalOutput(); output != "" {
				// Use lipgloss.Println instead of fmt.Println so that
				// ANSI codes are automatically stripped when stdout is
				// not a terminal (e.g. piping to less or grep).
				lipgloss.Println(output)
			}
		}
	}

	if h, ok := m.(HasStatus); ok {
		// Suppress plaintext error formatting when the model already emitted a
		// structured JSON error envelope (JSON mode). Printing formatErr after
		// a JSON envelope would corrupt NDJSON consumers.
		if err := h.Err(); err != nil && !inJSONMode {
			lipgloss.Println(formatErr(err))
		}
		os.Exit(h.Status())
	}
}

func newParser(args *cmds) (*arg.Parser, error) {
	return arg.NewParser(arg.Config{Program: "dbc", EnvPrefix: "DBC_"}, args)
}

// projectSigningPolicy looks up a [signing_keys] definition of the project
// whose registries the process-wide client was built with.
func projectSigningPolicy(name string) (dbc.SigningPolicy, error) {
	client, err := currentClient()
	if err != nil {
		return dbc.SigningPolicy{}, err
	}
	return client.ProjectSigningPolicy(name)
}

// currentClient returns the process-wide client, building the default one
// when there is none yet.
func currentClient() (*dbc.Client, error) {
	if err := initDBCClient(); err != nil {
		return nil, fmt.Errorf("failed to initialize client: %w", err)
	}
	if dbcClient == nil {
		b, err := newDefaultClient()
		if err != nil {
			return nil, fmt.Errorf("failed to initialize client: %w", err)
		}
		setDBCClient(b)
	}
	return dbcClient, nil
}
