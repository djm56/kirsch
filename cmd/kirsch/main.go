// Command kirsch is a terminal-native coding agent.
//
// With no subcommand it starts the TUI, which runs model turns against one
// workspace. The model reads through read-only tools, and its patches, commands
// and commits (git_commit) each go through the approval policy. usageText
// lists the subcommands: resume, doctor, models, usage, trust, run (one task
// without the TUI, with its own exit codes, run.go) and session (list a
// workspace's session logs or export one as Markdown, session.go).
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	atotto "github.com/atotto/clipboard"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/app"
	"github.com/djm56/kirsch/internal/clipboard"
	"github.com/djm56/kirsch/internal/command"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/doctor"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tui"
	"github.com/djm56/kirsch/internal/workspace"
)

// devVersion is the value version holds when no release stamp was applied.
// Raise it to the next patch's -dev version after each release tag. The steps
// are in CONTRIBUTING.md, "After a release tag". Until that bump lands, an
// unstamped build still reports the just-released version's -dev (for example
// 0.1.2-dev after v0.1.2 is tagged).
const devVersion = "0.3.1-dev"

// version is overridden at release time via -ldflags, for example
// -X main.version=0.1.0. The injected value is bare: the TUI adds its own "v".
// When it is left at devVersion, resolveVersion may replace it with the module
// version a `go install ...@vX.Y.Z` build records in its build info.
var version = devVersion

// pseudoVersionRe matches the timestamp and commit suffix of a Go
// pseudo-version, in both the "-<ts>-<hash>" and ".<ts>-<hash>" forms.
var pseudoVersionRe = regexp.MustCompile(`[-.]\d{14}-[0-9a-f]{12}`)

// resolveVersion returns the version string kirsch reports. A stamped value
// that differs from devVersion wins unchanged. Otherwise mainVersion, the main
// module version from the build info, is used with one leading "v" removed —
// but only when it is a clean release or pre-release tag. Empty, "(devel)",
// build metadata ("+dirty") and pseudo-versions are rejected, because a plain
// `go build` inside a checkout stamps one of those and must keep reporting the
// dev default.
func resolveVersion(stamped, mainVersion string) string {
	if stamped != devVersion {
		return stamped
	}
	if mainVersion == "" || mainVersion == "(devel)" ||
		strings.Contains(mainVersion, "+") || pseudoVersionRe.MatchString(mainVersion) {
		return stamped
	}
	return strings.TrimPrefix(mainVersion, "v")
}

// buildVersion resolves version against the running binary's build info.
func buildVersion() string {
	mainVersion := ""
	if bi, ok := debug.ReadBuildInfo(); ok {
		mainVersion = bi.Main.Version
	}
	return resolveVersion(version, mainVersion)
}

// errDoctorFailed is returned by run when `kirsch doctor` found a failing
// check. The report on stdout already says what failed, so main exits 1 for it
// without the usual "kirsch: <err>" line.
var errDoctorFailed = errors.New("doctor found a failing check")

// doctorProbes runs the checks `kirsch doctor` reports: doctor.Run, which probes
// git, rg, the repository and the config file, then reports the API key, the
// search_code backend, the model and the project-context file, from the options
// run builds. It is a variable so a test can inject an Outcome in its place.
var doctorProbes = doctor.Run

func main() {
	// `kirsch run` has its own exit codes (run.go), which run's error return
	// cannot carry, so it is dispatched here and never reaches run.
	if len(os.Args) > 1 && os.Args[1] == "run" {
		os.Exit(runCommand(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	// `kirsch session list` and `kirsch session export` have flags of their own
	// after a second word, which run's shared flag set cannot parse, so session
	// is dispatched here too (session.go) and never reaches run.
	if len(os.Args) > 1 && os.Args[1] == "session" {
		os.Exit(sessionCommand(os.Args[2:], os.Stdout, os.Stderr))
	}
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		// A failed doctor check has its report on stdout already, and a signal that
		// ended the exit hooks is the shell's to report by its status: neither gets
		// the "kirsch: <err>" line.
		var se *signalError
		if !errors.Is(err, errDoctorFailed) && !errors.As(err, &se) {
			// The TUI owns the alternate screen until Run returns, so by the time
			// we get here stderr is safe to write to again.
			fmt.Fprintln(os.Stderr, "kirsch:", err)
		}
		os.Exit(exitStatus(err))
	}
}

// signalError is what run returns when a SIGINT, SIGTERM or SIGHUP ended the
// session_end hook run after the program had stopped (D6). The hook's process group
// is dead by the time it is returned. It carries the signal so exitStatus can give
// the shell's 128 plus its number.
type signalError struct {
	sig os.Signal
}

// Error describes the signal. main does not print it: the exit status says it.
func (e *signalError) Error() string { return "interrupted by " + e.sig.String() }

// exitStatus is the process exit status for the error run returned: 0 for nil, 130,
// 143 or 129 for a signalError (SIGINT, SIGTERM, SIGHUP; any other signal reads as
// SIGINT, as `kirsch run` treats it), and 1 for every other error, a failed doctor
// check included. main calls it, so the status is testable without a process.
func exitStatus(err error) int {
	if err == nil {
		return 0
	}
	var se *signalError
	if errors.As(err, &se) {
		return int(signalExitCode(se.sig))
	}
	return 1
}

// usageText is the help text written for -h and --help and after a bad flag.
const usageText = `Usage:
  kirsch [flags]
  kirsch resume [flags]
  kirsch doctor [flags]
  kirsch models [--json]
  kirsch usage
  kirsch trust [--yes]
  kirsch run [flags] "task"
  kirsch session list [--workspace <path>] [--all]
  kirsch session export --md [--workspace <path>] [--out <file>] [--no-output] <id>

Commands:
  run       run one task without the TUI (kirsch run -h lists its flags and exit codes)
  session   list this workspace's sessions, or export one as Markdown (kirsch session -h)
  resume    resume the most recent session for this workspace
  doctor    check the installation and report problems
  models    list the global config's endpoints, their models and roles
  usage     show each endpoint's use over 5 hours, 7 days and the month, and its quota
  trust     trust this project's config, commands and agent profiles (.kirsch)

Flags:
  --workspace <path>  workspace root (defaults to the enclosing Git repository)
  --new               start a fresh session even when a previous session exists
  --debug             write a structured debug log
  --budget-usd <n>    cap this run's session cost in US dollars; 0 means no cap
  --model <name>      use this endpoint (or endpoint/model) as main for this run
  --agent <name>      use this agent profile for this run; "none" means no profile
  --offline           call only endpoints on this machine (loopback); refuse the rest
  --worktree <name>   work in the git worktree .kirsch/worktrees/<name>, made when it does not exist
                      ("auto" makes one with a generated name); with resume, it must exist
                      (kirsch and kirsch resume only)
  --json              print the models list as JSON (kirsch models only)
  --yes               trust without asking (kirsch trust only)
  --version           print the version and exit
  --help, -h          show this help and exit
`

// run parses args and starts the TUI. Output goes to stdout and stderr so the
// tests can capture it. Requests for help or the version, the doctor report, the
// models list and the usage report are answered here, before the workspace is
// detected and the config loaded for a session; doctor does its own detection and
// loading, models and usage load their own config and do no detection, and usage
// is read only (runUsage). --json without models
// returns an error before any of these but help, and so does --yes without
// trust. Help and the version return nil unless the write fails. A doctor
// report with a failing check returns errDoctorFailed; an error from writing
// the report is returned as it is. models returns runModels' error. trust runs
// after the workspace is detected and the config loaded and validated, and
// returns runTrust's error; it starts no session. Once the program has stopped, the
// session_end hooks run (endTUI): run returns the error p.Run gave, as before, or a
// *signalError when a signal ended the hook run (exitStatus turns it into 130, 143
// or 129).
func run(args []string, stdout, stderr io.Writer) error {
	ver := buildVersion()

	// Parse subcommands before flags so that `kirsch resume -workspace ...`
	// and `kirsch --new` are both handled by the same flag set.
	var subcommand string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		switch args[0] {
		case "resume":
			subcommand = "resume"
			args = args[1:]
		case "doctor":
			subcommand = "doctor"
			args = args[1:]
		case "models":
			subcommand = "models"
			args = args[1:]
		case "usage":
			subcommand = "usage"
			args = args[1:]
		case "trust":
			subcommand = "trust"
			args = args[1:]
		default:
			return fmt.Errorf("unknown command %q", args[0])
		}
	}

	fs := flag.NewFlagSet("kirsch", flag.ContinueOnError)
	flagWorkspace := fs.String("workspace", "", "workspace root (defaults to the enclosing Git repository)")
	flagNew := fs.Bool("new", false, "start a fresh session even when a previous session exists")
	flagDebug := fs.Bool("debug", false, "write a structured debug log")
	flagBudget := fs.String("budget-usd", "", "cap this run's session cost in US dollars; 0 means no cap")
	flagModel := fs.String("model", "", "use this endpoint (or endpoint/model) as main for this run")
	flagAgent := fs.String("agent", "", "use this agent profile for this run; \"none\" means no profile")
	flagVersion := fs.Bool("version", false, "print the version and exit")
	flagJSON := fs.Bool("json", false, "print the models list as JSON (kirsch models only)")
	flagYes := fs.Bool("yes", false, "trust without asking (kirsch trust only)")
	flagOffline := fs.Bool("offline", false, "call only endpoints on this machine (loopback); refuse the rest")
	var flagWorktree worktreeFlag
	fs.Var(&flagWorktree, "worktree", "work in .kirsch/worktrees/<name> (kirsch and kirsch resume only)")

	// The flag set writes into buf; where buf goes depends on the outcome below.
	var buf strings.Builder
	fs.SetOutput(&buf)
	fs.Usage = func() { _, _ = io.WriteString(fs.Output(), usageText) }
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			// Help was asked for: usage goes to stdout and the exit is clean.
			_, werr := io.WriteString(stdout, buf.String())
			return werr
		}
		// A bad flag: the flag package's error and usage go to stderr.
		_, _ = io.WriteString(stderr, buf.String())
		return err
	}
	if *flagJSON && subcommand != "models" {
		return errors.New("--json is only valid with `kirsch models`")
	}
	if *flagYes && subcommand != "trust" {
		return errors.New("--yes is only valid with `kirsch trust`")
	}
	if err := checkTUIWorktreeFlag(subcommand, flagWorktree); err != nil {
		return err
	}
	if *flagVersion {
		_, err := fmt.Fprintf(stdout, "kirsch %s\n", ver)
		return err
	}

	// Doctor runs ahead of this function's own workspace detection and config
	// loading, because it does both itself inside doctor.Run and reports a
	// failure of either as a line instead of returning it. The environment reads
	// stay here and go in through doctor.Options. --help and --version, handled
	// above, still win when given with doctor.
	if subcommand == "doctor" {
		home, _ := os.UserHomeDir()
		outcome := doctorProbes(doctor.Options{
			WorkspaceFlag:    *flagWorkspace,
			GlobalConfigPath: config.GlobalPath(os.Getenv("XDG_CONFIG_HOME"), home),
			ModelsPath:       config.ModelsPath(os.Getenv("XDG_CONFIG_HOME"), home),
			HomeDir:          home,
			LookPath:         exec.LookPath,
			Getenv:           os.Getenv,
			Offline:          *flagOffline,

			DataRootInsideWorkspace: dataRootInsideWorkspace,
		})
		if err := doctor.Report(stdout, ver, outcome.Results); err != nil {
			return err
		}
		if doctor.Failed(outcome.Results) {
			return errDoctorFailed
		}
		return nil
	}

	// Models reads the global config and the model catalog and does not call
	// workspace.Detect, so it runs outside a repository. --help and --version,
	// handled above, win when given with models.
	if subcommand == "models" {
		home, _ := os.UserHomeDir()
		return runModels(stdout, stderr, *flagJSON, *flagOffline, os.Getenv("XDG_CONFIG_HOME"), home, os.Getenv)
	}

	// Usage reads the global config, the quota ledger and usage.json, and nothing
	// else: no workspace, no session, no lock, no write. --help and --version,
	// handled above, win when given with usage.
	if subcommand == "usage" {
		home, _ := os.UserHomeDir()
		return runUsage(stdout, os.Getenv("XDG_CONFIG_HOME"), home, time.Now(), time.Local)
	}

	ws, err := workspace.Detect(*flagWorkspace)
	if err != nil {
		return err
	}
	// --worktree (m8-d5, worktree.go): a start makes or reuses the worktree, a resume
	// only reuses it, and the worktree is the root from here on.
	wt, err := startTUIWorktree(ws, flagWorktree, subcommand)
	if err != nil {
		return err
	}
	ws = wt.rootOr(ws)

	// Every environment read happens here, in main, and is passed inward. The
	// config and telemetry packages never consult the environment themselves,
	// which is what keeps their tests hermetic.
	home, _ := os.UserHomeDir()
	cfg, warnings, err := loadStartConfig(ws, home)
	if err != nil {
		return err
	}
	// --offline can only turn offline mode on; [provider] offline = true stays on
	// whatever the flag says (ApplyFlags). It is applied before the App is built,
	// so --model and the agent checks below already see it.
	config.ApplyFlags(&cfg, &config.Config{Provider: config.ProviderConfig{Offline: *flagOffline}})
	// `kirsch trust` needs the workspace and the loaded config, and nothing
	// else: it never starts a session.
	if subcommand == "trust" {
		return runTrust(trustInput, stdout, stderr, cfg, warnings,
			ws.Root, ws.CanonicalRoot, *flagYes)
	}
	// --budget-usd overrides [session] max_cost_usd. It comes after Validate so
	// that an invalid config value is reported, not silently replaced. A flag
	// given with an empty value is set and does not parse, so it is an error.
	budgetSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "budget-usd" {
			budgetSet = true
		}
	})
	if budgetSet {
		if err := config.ApplyBudgetFlag(&cfg, *flagBudget); err != nil {
			return err
		}
	}
	// --model picks the main endpoint for this run and is checked here, after
	// Validate and before anything starts, so a bad value stops the start. It is
	// applied to the App below and never written to the config. A flag given
	// with an empty value is set, so it is an error.
	modelSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "model" {
			modelSet = true
		}
	})
	modelEndpoint := ""
	if modelSet {
		if modelEndpoint, err = config.ResolveModelFlag(cfg, *flagModel); err != nil {
			return err
		}
	}
	// --agent is checked against the loaded profiles by startAgents, below. A
	// flag given with an empty value is set, so it is an error there too.
	agentSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "agent" {
			agentSet = true
		}
	})
	// The model catalog: the embedded table with the user's models.toml laid
	// over it. A file that does not load stops the start, as a bad config.toml
	// does; the error names the file.
	catalog, err := model.Load(config.ModelsPath(os.Getenv("XDG_CONFIG_HOME"), home))
	if err != nil {
		return err
	}

	// Decide how the TUI session will be initialised before the program starts.
	// The initSession callback is invoked inside startupPostAttach so that the
	// app is attached to the program before any recovery notices are sent.
	initSession := chooseSessionInit(subcommand, *flagNew, cfg.Session.AutoResume)

	debug := *flagDebug || os.Getenv("KIRSCH_DEBUG") == "1" || cfg.Telemetry.DebugLog
	log, err := telemetry.New(telemetry.Options{
		Path:    telemetry.DefaultPath(os.Getenv("XDG_STATE_HOME"), home),
		Enabled: debug,
	})
	if err != nil {
		// A debug log that cannot be opened is not worth refusing to run over.
		log = telemetry.Disabled()
	}

	// The project's covered files (config, commands, agent profiles) are read once
	// and apply only when that exact content is trusted; buildApp decides that
	// before it builds the policy, and the project commands and profiles below are
	// loaded from the same read. The notices are shown once the program is
	// attached, below.
	a, project, policyNotices := buildApp(ws, &cfg, warnings, log)
	a.SetCatalog(catalog)
	a.SetGetenv(os.Getenv)
	defer a.Close()
	// The worktree record goes in before the lock and the session start
	// (startupPostAttach).
	if err := wt.attach(a); err != nil {
		return err
	}
	if modelSet {
		// Before tui.New reads ActiveModelInfo, so the status bar starts on it.
		if err := a.SetStartupMainEndpoint(modelEndpoint); err != nil {
			return err
		}
	}

	// Agent profiles load from the built-ins and the global directory, and, when
	// the project set is trusted, from the project profile bytes read for the trust
	// check; --agent, when given, picks one, and an unknown name stops the start
	// here, before the TUI is built. The warnings are shown as notices once the
	// program is attached.
	agentWarnings, err := startAgents(a, ws.Root, os.Getenv("XDG_CONFIG_HOME"), home, agentSet, *flagAgent)
	if err != nil {
		return err
	}
	// Offline mode: refuse to start when a role names a remote endpoint, now that
	// --model and --agent have settled the main endpoint, and before any request.
	if err := a.CheckOffline(); err != nil {
		return err
	}

	// Custom Markdown commands: the global ones load from the global directory at
	// start and again on /reload; the project ones come from the bytes read for the
	// trust check, and only when they are trusted. The same loader is /reload's
	// route, so a reload loads the same project bytes start did and picks up only
	// what changed in the global directory. The enumeration's warnings about
	// skipped project files are shown whatever the trust state, joined with the
	// loaders' under one cap (startupWarnings).
	globalCmds, projectCmds := commandDirs(ws.Root, os.Getenv("XDG_CONFIG_HOME"), home)
	loadCommands := commandLoader(globalCmds, project.commandFiles(projectCmds), hookBuiltins(a)...)
	customCommands, commandWarnings := loadCommands()
	commandWarnings, agentWarnings = startupWarnings(project, commandWarnings, agentWarnings)

	info := a.WorkspaceInfo()
	// ui.paste_warn_kib and ui.preview_lines: global-only, and resolved by
	// buildApp above, so cfg holds the values in force.
	m := tui.New(withUILimits(tui.Options{
		Version: ver,
		Caps:    tui.DetectCaps(os.Stdout),
		Session: tui.SessionInfo{
			Project: info.Project,
			Branch:  info.Branch,
			Dirty:   info.Dirty,
		},
		Status:   a.ActiveModelInfo(),
		Commands: customCommands,
	}, cfg.UI))
	wireCallbacks(&m, a, log)
	m.Reload = reloader(loadCommands, a)

	// Input is normalised on the way in so that terminals which encode Home and
	// End as SS3 — macOS Terminal among them — reach Bubble Tea as the CSI forms
	// its key table actually carries. See tui.NormalizeInput.
	//
	// The option is appended rather than always passed because NormalizeInput
	// returns nil when stdin is not a terminal, and tea.WithInput(nil) disables
	// input outright. Omitting it leaves Bubble Tea to open /dev/tty for itself,
	// which is what keeps a piped or redirected invocation driveable.
	opts := []tea.ProgramOption{tea.WithAltScreen(), tea.WithFilter(quitCaptureFilter(a))}
	if in := tui.NormalizeInput(os.Stdin); in != nil {
		opts = append(opts, tea.WithInput(in))
	}
	p := tea.NewProgram(m, opts...)

	for _, w := range warnings {
		log.Warn("config", "detail", w.String())
	}
	log.Info("starting",
		"version", ver,
		"workspace", ws.Root,
		"git", ws.IsGit,
		"tools", a.Registry().Names())

	// Generate one session ID per invocation for the opencode endpoint and tell
	// the app the version before any turn can start. This must happen after the
	// program is attached so onboarding messages have somewhere to go.
	if err := startupPostAttach(a, p, ver, initSession); err != nil {
		return err
	}
	wt.announce(a)
	announcePolicyNotices(a, log, policyNotices)
	announceCommandWarnings(a, log, commandWarnings)
	announceAgentWarnings(a, log, agentWarnings)

	// The session_start hooks ran in startupPostAttach above, under the same signal
	// wrapper as the exit (startSessionHooks); a `block` failure there returned its
	// error before p.Run (D7), so the program never started.
	finalModel, runErr := p.Run()
	return endTUI(a, finalModel, runErr, stderr, notifyExitSignals)
}

// readOnlyState adapts the app's read-only latch to the getter the TUI reads on
// every render: the hook, event and reason, and whether the latch is set. get is
// App.ReadOnly; it is a parameter so a test can pin that each field reaches the
// place the TUI reads it from, and that a nil latch reads as not set.
func readOnlyState(get func() *app.ReadOnlyInfo) func() (hook, event, reason string, ok bool) {
	return func() (hook, event, reason string, ok bool) {
		info := get()
		if info == nil {
			return "", "", "", false
		}
		return info.Hook, info.Event, info.Reason, true
	}
}

// newSessionMsgs adapts App.TakeNewSessionMessages to the getter the TUI's /new
// command calls right after NewSession returns. The values the host buffers are
// already the TUI's message types (a notice, the context-added card, the read-only
// event, which are aliases of the event types), so this only changes the slice's
// element type. It returns nil, not an empty slice, when there is nothing.
func newSessionMsgs(take func() []any) func() []tea.Msg {
	return func() []tea.Msg {
		got := take()
		if len(got) == 0 {
			return nil
		}
		out := make([]tea.Msg, len(got))
		for i, g := range got {
			out[i] = g
		}
		return out
	}
}

// undoExitNotice is the line a quit prints, in the `kirsch: <line>` style, when an
// /undo restore is still running: the exit waits for it rather than cut it off. It
// states no fixed bound, because the real one is the restore's 2 minutes plus, with
// hooks configured, the session_end step's own bounds. A signal does not end the
// wait for the restore; a Ctrl+C after the first (once the exit tail's signal
// handling is over) kills the process at once, which can leave the undo half done,
// so the line says so.
const undoExitNotice = "finishing an undo before exiting (this can take a few minutes); pressing Ctrl+C again stops at once and may leave the undo half done"

// endApp is the part of *app.App the exit tail calls. It is an interface so a test
// can stand in an App whose EndSession blocks the way a wait for opMu does, or
// waits on a gate; *app.App satisfies it unchanged.
type endApp interface {
	RootContext() context.Context
	BeginWarningCapture()
	CapturedWarnings() []string
	// UndeliveredNewLines are the /new's warning lines from before the capture began and
	// its read-only state (once, whenever it came), which the capture does not hold; read
	// after BeginWarningCapture.
	UndeliveredNewLines() []app.NewLine
	BeginEnd()
	// Refused is the app's refused-session latch, read after BeginEnd, when it can no
	// longer change; EndBlockFailure is the first `block` failure of the session_end
	// EndSession ran. Both are typed pointers: test them for nil before returning
	// either as an error.
	Refused() *app.RefusedError
	EndBlockFailure() *app.EndBlockError
	EndSession(ctx context.Context, reason string) []string
	WaitHookRuns(bound time.Duration) bool
	UndoRunning() bool
}

// exitSignals starts the signal handling of the exit tail. It returns a context,
// derived from parent, that ends when SIGINT, SIGTERM or SIGHUP arrives; which, a
// function that returns the signal that ended it; and stop, which restores the
// default action. It is a parameter of endTUI so a test can end the context without
// sending a signal to the test process.
type exitSignals func(parent context.Context) (ctx context.Context, which func() os.Signal, stop func())

// notifyExitSignals is the exitSignals of a real run: signal.NotifyContext for the
// context (D6) and a second channel for the signal's identity, which NotifyContext
// does not report. Both are registered before it returns, and stop releases both,
// so the default action is back once the exit tail is over. which waits up to a
// second for the signal to reach its channel, then falls back to SIGINT (the
// signal package hands a signal to each registered channel in turn).
func notifyExitSignals(parent context.Context) (context.Context, func() os.Signal, func()) {
	sigs := []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}
	seen := make(chan os.Signal, 1)
	signal.Notify(seen, sigs...)
	ctx, stopCtx := signal.NotifyContext(parent, sigs...)
	which := func() os.Signal {
		select {
		case s := <-seen:
			return s
		case <-time.After(time.Second):
			return os.Interrupt
		}
	}
	return ctx, which, func() {
		stopCtx()
		signal.Stop(seen)
	}
}

// endReason maps how p.Run ended to the session_end reason (D3): tea.ErrInterrupted
// (a SIGINT during the program) is `interrupt`; any other error is `error`; a nil
// error with the model's QuitReason `exit` or `cancel` gives that reason; a nil
// error with none is `signal`, the SIGTERM that Bubble Tea turns into a QuitMsg.
// final is the model p.Run returned; it may be nil or lack QuitReason, which reads
// as no reason. The TUI's `refused` quit reason maps to `error`: no session_end runs
// for a refused session whatever the reason (EndSession reads the latch itself, and
// endTUI does not call it), so the value is only a safe default for a latch that
// is not set.
func endReason(final tea.Model, runErr error) string {
	switch {
	case errors.Is(runErr, tea.ErrInterrupted):
		return app.EndReasonInterrupt
	case runErr != nil:
		return app.EndReasonError
	}
	if q, ok := final.(interface{ QuitReason() string }); ok {
		switch q.QuitReason() {
		case tui.QuitExit:
			return app.EndReasonExit
		case tui.QuitCancel:
			return app.EndReasonCancel
		case tui.QuitRefused:
			return app.EndReasonError
		}
	}
	return app.EndReasonSignal
}

// endTUI is the tail of the TUI run, after p.Run has returned (D3, D6): it maps how
// the program ended to the session_end reason, sets `closing` with BeginEnd on this
// goroutine, runs EndSession under signal handling that lasts for that call only,
// and prints the warning lines the exit capture holds (App.CapturedWarnings), not the
// lines EndSession returns, which it discards. The program has stopped and dropped
// the notices those hooks sent, so this is the one place the user sees them (the
// m85-d4 Done-when: a failure shows one warning line); the headless path does not
// print them, because its frontend already delivered them.
//
// What it returns, in this order of precedence (D7):
//   - the app's *RefusedError when the refused-session latch is set, read after
//     BeginEnd so it is final and not taken from QuitReason; EndSession is then not
//     called (it would fire no session_end for a refused session anyway). Main
//     prints it and exits 1;
//   - a *signalError when a signal ended the hook run, after the hook's process
//     group is dead;
//   - runErr when p.Run failed (the exit status of v0.3.0), after printing the
//     session_end `block` failure, if there was one, as its own line, so neither
//     hides the other;
//   - the session_end `block` failure (App.EndBlockFailure), so the process exits
//     1 with the hook named (H10); the screen has gone by now, so main prints it on
//     stderr;
//   - nil.
//
// A refused /new's own notice lines (tui.Model.RefusedNotices, read from final) are
// printed first, before the capture's lines. When a quit stopped the program before
// it handled a /new's result (tui.Model.NewSessionPending), the warning lines that
// /new produced before the capture began, and the read-only notice, once, when that
// /new entered or carried the state, whether before or after the capture began
// (App.UndeliveredNewLines; the capture keeps notice text only, never the state), are
// printed after those and before the capture's lines. The three lists are disjoint,
// so no line is printed twice on any path, and each is in the order produced; the
// read-only notice sits with the first list even when it came after some of the
// capture's lines.
//
// A hook the quit cut off warns nothing. The lines come from the exit capture
// (App.CapturedWarnings), which started at the quit, so they are printed on the
// signal path too, before the *signalError is returned. The nil test on each typed
// pointer comes first: a nil *RefusedError inside an error would exit 1 for every
// run.
func endTUI(a endApp, final tea.Model, runErr error, stderr io.Writer, sigs exitSignals) error {
	reason := endReason(final, runErr)
	// The capture normally began when the quit message passed the program's filter
	// (quitCaptureFilter); this call covers an end that sent none (p.Run failed) and
	// changes nothing when it had.
	a.BeginWarningCapture()
	a.BeginEnd()
	// An /undo restore is let finish, at most two minutes, both by EndSession (which
	// waits for opMu) and by Close (which waits before it cancels the root context).
	// The TUI's screen is gone by now, so say why nothing moves. BeginEnd has sealed
	// /undo, so no restore can begin after this read: UndoRunning is final, and the
	// notice is printed whenever the exit has a restore to wait for.
	if a.UndoRunning() {
		_, _ = fmt.Fprintf(stderr, "kirsch: %s\n", undoExitNotice)
	}
	// BeginEnd has set closing, so the refused-session latch can no longer change: a
	// read here is final (D3, step 1).
	refused := a.Refused()
	var sig os.Signal
	if refused == nil {
		sig = endOnExit(a, reason, sigs)
	}
	// A refused /new quit the program at once, so the lines it handed over (the old
	// session's session_end warnings, the read-only notice) were written to a
	// transcript nobody saw, and went through notify before the capture began. Print
	// them first, in the order produced; the capture holds only what came later, so no
	// line is printed twice. Only the refusal path sets them (D7, review 5 W-1).
	if r, ok := final.(interface{ RefusedNotices() []string }); ok {
		for _, w := range r.RefusedNotices() {
			_, _ = fmt.Fprintf(stderr, "kirsch: %s\n", w)
		}
	}
	// A quit that landed while /new ran stopped the program before it handled the
	// /new's done message, so the lines /new produced before the capture began went
	// to a hand-over nobody applied (review 5-p W-2). Print them, before the
	// capture's lines, which came later. The model says the message was never
	// handled; when it was, the transcript showed them or RefusedNotices printed
	// them above, and printing here would show a line twice. A warning line produced
	// after the capture began is in the capture only, so none is in both lists. The
	// read-only state is the exception to "later is in the capture": the capture
	// holds notice text, never the state, so UndeliveredNewLines returns it, once,
	// whenever it came (review 7-p W-a).
	if p, ok := final.(interface{ NewSessionPending() bool }); ok && p.NewSessionPending() {
		for _, l := range a.UndeliveredNewLines() {
			if l.ReadOnly != nil {
				// The state the /new entered, worded for after exit (review 7 W-1); the
				// app keeps it once, at the place its first event came.
				_, _ = fmt.Fprintf(stderr, "kirsch: %s\n", tui.ReadOnlyExitNotice(l.ReadOnly.Source, l.ReadOnly.Event, l.ReadOnly.Reason))
				continue
			}
			_, _ = fmt.Fprintf(stderr, "kirsch: %s\n", l.Text)
		}
	}
	// The capture, not EndSession's result, is what is printed, so the lines of hooks
	// that failed on their own are shown whether EndSession returned, was cut short by
	// a signal, or is still blocked. A hook the quit cut off added none.
	for _, w := range a.CapturedWarnings() {
		_, _ = fmt.Fprintf(stderr, "kirsch: %s\n", w)
	}
	if refused != nil {
		return refused
	}
	if sig != nil {
		return &signalError{sig: sig}
	}
	if failure := a.EndBlockFailure(); failure != nil {
		if runErr == nil {
			return failure
		}
		_, _ = fmt.Fprintf(stderr, "kirsch: %s\n", failure)
	}
	return runErr
}

// quitCaptureFilter returns the tea.WithFilter function that starts the exit
// capture (W2). The program's event loop calls the filter for every message as it
// reads it, and stops delivering messages once it has read a QuitMsg or an
// InterruptMsg, so a notice that a tool-side hook sends after that point is dropped.
// The capture is installed here, before the loop returns, rather than after p.Run:
// it closes the gap between the quit and p.Run's return. It returns the message
// unchanged and never blocks beyond the host's short mutex.
//
// What stays open (D7, 2026-12-29): a notice whose notify call began before the
// filter read the quit message, but which the loop never read, was sent before the
// capture existed and is lost. The window is not microseconds. SendNotice goes
// through the App's outbox, a first-in first-out queue with no size limit, so a
// notice queued before the quit behind other items (streaming deltas, tool cards)
// is lost if the quit message reaches the loop first: the window covers the whole
// outbox backlog at the moment of the quit. Two ways would close it, and neither is
// built: a TUI acknowledgement of each notice, or a sweep of the outbox's
// undelivered NoticeMsg items when the capture starts (decision deferred to the
// operator).
func quitCaptureFilter(a interface{ BeginWarningCapture() }) func(tea.Model, tea.Msg) tea.Msg {
	return func(_ tea.Model, msg tea.Msg) tea.Msg {
		switch msg.(type) {
		case tea.QuitMsg, tea.InterruptMsg:
			a.BeginWarningCapture()
		}
		return msg
	}
}

// endOnExit runs EndSession under the exit signal handling and waits for it in a
// select against the same context (D6). On a normal return it hands back no signal
// (EndSession's own warning lines are not used: the exit capture holds them, and
// more). When a signal ends the context first, it does not return at once:
// the context ends the hook's runner too, in no fixed order, so it calls
// WaitHookRuns(HookKillGrace) and returns only when the hook's process group is dead
// and its record queued, or the grace is up. EndSession may still be blocked on
// opMu, which a context cannot cancel; it is left, and Close ends the contexts it
// would run under (D3, step 3). A signal that arrives just as EndSession returns
// still counts: the user asked to stop.
func endOnExit(a endApp, reason string, sigs exitSignals) (sig os.Signal) {
	ctx, which, stop := sigs(a.RootContext())
	defer stop()

	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = a.EndSession(ctx, reason) // the lines are read from the exit capture
	}()
	select {
	case <-done:
		if ctx.Err() == nil {
			return nil
		}
	case <-ctx.Done():
	}
	a.WaitHookRuns(app.HookKillGrace)
	return which()
}

// withUILimits returns o with the fields that come from the [ui] config section
// set: RenderMarkdown, PasteWarnBytes (ui.paste_warn_kib in bytes) and
// PreviewLines. Other fields of o are kept. It is a function of its own so a
// test can check that the two limit keys reach the TUI.
func withUILimits(o tui.Options, ui config.UIConfig) tui.Options {
	o.RenderMarkdown = ui.RenderMarkdown
	o.PasteWarnBytes = ui.PasteWarnKiB << 10
	o.PreviewLines = ui.PreviewLines
	return o
}

// commandDirs returns the global and project custom command directories:
// $XDG_CONFIG_HOME/kirsch/commands or <home>/.config/kirsch/commands, and
// <wsRoot>/.kirsch/commands. The global one is empty when neither the XDG
// directory nor a home is known, which command.Load skips. The environment is
// read by run, not here.
func commandDirs(wsRoot, xdgConfigHome, home string) (global, project string) {
	if g := config.GlobalPath(xdgConfigHome, home); g != "" {
		global = filepath.Join(filepath.Dir(g), "commands")
	}
	return global, filepath.Join(wsRoot, ".kirsch", "commands")
}

// agentDirs returns the global and project agent profile directories:
// $XDG_CONFIG_HOME/kirsch/agents or <home>/.config/kirsch/agents, and
// <wsRoot>/.kirsch/agents. The global one is empty when neither the XDG
// directory nor a home is known, which agent.LoadProfiles skips. It resolves the
// global directory as commandDirs does the commands one. The environment is read
// by run, not here.
func agentDirs(wsRoot, xdgConfigHome, home string) (global, project string) {
	if g := config.GlobalPath(xdgConfigHome, home); g != "" {
		global = filepath.Join(filepath.Dir(g), "agents")
	}
	return global, filepath.Join(wsRoot, ".kirsch", "agents")
}

// startAgents points the App at the agent directories, loads the profiles and,
// when agentSet is true, makes the profile called agentName the one in use
// ("none" means no profile). It returns the loader's warnings, to be shown as
// notices, and an error naming --agent and listing the known names when the name
// is not one of them. run calls it before the TUI is built, so a bad name stops
// the start, and the tests call it directly.
func startAgents(a *app.App, wsRoot, xdgConfigHome, home string, agentSet bool, agentName string) ([]string, error) {
	global, project := agentDirs(wsRoot, xdgConfigHome, home)
	a.SetAgentDirs(global, project)
	warnings := a.LoadProfiles()
	if agentSet {
		if err := a.SetStartupAgent(agentName); err != nil {
			return nil, err
		}
	}
	return warnings, nil
}

// reloader returns the function the TUI runs for /reload: commands' own reload,
// then the agent profiles' (App.LoadProfiles), whose warnings follow the
// commands'. A profile in use that no longer loads is dropped by that call and
// one of those warnings says so.
func reloader(commands func() ([]command.Command, []string), a *app.App) func() ([]command.Command, []string) {
	return func() ([]command.Command, []string) {
		cmds, warnings := commands()
		return cmds, append(warnings, a.LoadProfiles()...)
	}
}

// commandLoader returns a function that runs command.LoadFiles on the global
// directory and the project command files read at start (nil when they are not
// trusted, which loads no project command), with the TUI's built-in names. run
// calls it once at start and gives the same function to the TUI as its Reload
// route. The global directory is read from disk on every call; the project files
// are not: they are the bytes that were trusted.
//
// extraBuiltins are the built-in names beyond tui.SlashCommands that this run
// registers, so a custom file cannot take one: run passes /hooks when a hook is
// configured (hookBuiltins). With none given the names are exactly SlashCommands.
func commandLoader(globalDir string, project *command.DirFiles, extraBuiltins ...string) func() ([]command.Command, []string) {
	builtins := append(append([]string(nil), tui.SlashCommands...), extraBuiltins...)
	return func() ([]command.Command, []string) {
		return command.LoadFiles(globalDir, project, builtins)
	}
}

// hookBuiltins returns the built-in command names a run adds to tui.SlashCommands:
// /hooks when at least one hook is configured, taken or not, and none otherwise, so
// a run with no hook reads as it did before hooks existed (H18). wireCallbacks
// registers /hooks under the same condition.
func hookBuiltins(a *app.App) []string {
	if len(a.HookViews()) == 0 {
		return nil
	}
	return []string{tui.HooksCommand}
}

// announceCommandWarnings writes each custom command load warning to the debug
// log and queues it to the TUI as a transcript notice, in order. The program
// must be attached first, which is why run calls it after startupPostAttach.
func announceCommandWarnings(a *app.App, log *telemetry.Logger, warnings []string) {
	for _, w := range warnings {
		log.Warn("commands", "detail", w)
		a.SendNotice(w)
	}
}

// announceAgentWarnings does for the agent profile load warnings what
// announceCommandWarnings does for the commands': each goes to the debug log and
// is queued to the TUI as a transcript notice, in order, after the program is
// attached.
func announceAgentWarnings(a *app.App, log *telemetry.Logger, warnings []string) {
	for _, w := range warnings {
		log.Warn("agents", "detail", w)
		a.SendNotice(w)
	}
}

// loadStartConfig loads the global and project config for ws, with home as the
// "~" expansion, and validates the result. Warnings are returned as Load gave
// them. run and the start-up tests share it, so both read the config the same way.
func loadStartConfig(ws *workspace.Workspace, home string) (config.Config, []config.Warning, error) {
	cfg, warnings, err := config.Load(config.Options{
		GlobalPath:  config.GlobalPath(os.Getenv("XDG_CONFIG_HOME"), home),
		ProjectPath: config.ProjectPath(ws.Root),
		HomeDir:     home,
	})
	if err != nil {
		return config.Config{}, nil, err
	}
	if err := cfg.Validate(); err != nil {
		return config.Config{}, nil, err
	}
	return cfg, warnings, nil
}

// buildApp decides whether the project's covered files are trusted
// (resolveProject sets cfg.Policy.ProjectAllowTrusted) and only then builds the
// App from cfg, so the policy is made with the trust state already in place. It
// gives the App the trust state for /status and the project agent profiles the
// loader may use. It returns the App, the projectState the commands are loaded
// from, and the notices for announcePolicyNotices: first one for each project
// config that Load ignored whole (warnings, see projectIgnoredNotices), then the
// trust notices, then the limit warnings Load gave (a value out of range or of
// the wrong type, see limitIgnoredNotices), then one for each refused policy.deny
// entry (denyRefusedNotices), one for each project policy.deny dropped whole for
// its type (denyListIgnoredNotices) and one for each project [[hooks]] list refused
// whole (hookListIgnoredNotices), then the warnings of
// cfg.ResolveLimits, which it calls with the trust state before the App copies
// cfg. It also resolves the hook list with cfg.ResolveHooks(st.Trusted), so the App
// runs the global file's hooks, and the project's only when the project is trusted
// (m85-d7). run and the start-up tests share it: the order here is the order of
// a real start.
//
// An adjust function, when one is given, runs on cfg after the limits are
// resolved and before the App copies cfg, so a value it sets is not overwritten
// by ResolveLimits. `kirsch run` passes one for --max-turns; the TUI start passes
// none. It is variadic so the existing calls are unchanged and app.New stays
// called from this one function (TestRunWiresStartThroughSharedFunctions).
func buildApp(ws *workspace.Workspace, cfg *config.Config, warnings []config.Warning, log *telemetry.Logger, adjust ...func(*config.Config)) (*app.App, projectState, []string) {
	st := resolveProject(cfg, ws.Root, ws.CanonicalRoot)
	notices := append(projectIgnoredNotices(warnings), st.Notices...)
	// A limit value Load did not take (out of range, wrong type) is shown as a
	// notice as well as logged (operator decision 2026-12-16, amendment 117).
	notices = append(notices, limitIgnoredNotices(warnings)...)
	// A refused policy.deny entry is dropped and so fails open; it is shown too
	// (operator decision 2026-12-16).
	notices = append(notices, denyRefusedNotices(warnings)...)
	// A project policy.deny of the wrong type is dropped whole, which fails open for
	// every entry in it; it is shown too (operator decision 2026-12-16).
	notices = append(notices, denyListIgnoredNotices(warnings)...)
	// A project [[hooks]] list Load refused whole is dropped, so no hook of it runs
	// and the not-trusted notice does not count it; it is shown too (m85-d1 review 2,
	// W2).
	notices = append(notices, hookListIgnoredNotices(warnings)...)
	// The tunable limits are resolved with the real trust state, before the App
	// copies cfg: a project value that loosens a limit applies only when st.Trusted
	// (Load left cfg with none of them). Their warnings (a value not applied, a pair
	// that broke) follow as transcript notices and go to the debug log with them.
	for _, w := range cfg.ResolveLimits(st.Trusted) {
		notices = append(notices, visible(w.String()))
	}
	// Hooks (amendment 122): the effective list the App runs is cfg.Hooks, which
	// app.New copies. The global file's hooks always run; the project file's run only
	// when st.Trusted, the same check that gates the allow entries: the manifest of
	// the whole covered set (config, commands, agent profiles) must match the trust
	// record, not the config's bytes alone. The hooks were parsed from
	// cfg.ProjectConfigData, the bytes of one covered file. The warning of the
	// untrusted pass is dropped: the not-trusted notice above already names the hook
	// count. The /hooks view reads the result (App.HookViews).
	_ = cfg.ResolveHooks(st.Trusted)
	for _, f := range adjust {
		f(cfg)
	}
	a := app.New(ws, *cfg, log)
	// What /status reports, and where the profile loader gets the project
	// profiles: both from the one Set the trust decision was made on. The commands
	// are loaded from it by run (st.commandFiles).
	a.SetProjectTrust(len(st.Set), st.Trusted)
	_, agentsDir := agentDirs(ws.Root, "", "")
	a.SetProjectAgents(func() app.ProjectAgents { return st.agents(agentsDir) })
	return a, st, notices
}

// chooseSessionInit returns the startup callback that creates or resumes the
// session according to the CLI shape: an explicit `resume` subcommand, an
// explicit `--new` flag, or the configured auto_resume default.
//
// If another instance holds the lock (concurrentInstance is true), resume is
// skipped and a fresh session is started instead.
func chooseSessionInit(subcommand string, newFlag, autoResume bool) func(*app.App) error {
	if subcommand == "resume" {
		return func(a *app.App) error {
			if a.ConcurrentInstance() {
				a.SendNotice("resume skipped — another Kirsch instance is running")
				return a.StartNewSession()
			}
			return a.ResumeLastSession()
		}
	}
	if newFlag {
		return func(a *app.App) error {
			return a.StartNewSession()
		}
	}
	return func(a *app.App) error {
		if !autoResume {
			return a.StartNewSession()
		}
		// Never resume if another instance holds the lock.
		if a.ConcurrentInstance() {
			a.SendNotice("auto-resume skipped — another Kirsch instance is running")
			return a.StartNewSession()
		}
		if err := a.ResumeLastSession(); err != nil {
			if errors.Is(err, session.ErrNoSession) {
				a.SendNotice("no previous session — starting fresh")
			} else {
				a.SendNotice(fmt.Sprintf("session resume failed — starting fresh: %v", err))
			}
			return a.StartNewSession()
		}
		return nil
	}
}

// startupPostAttach runs the sequence that must happen after the TUI program
// is attached: identity, version, lock acquisition, session initialisation, and onboarding.
// It is extracted so that run() and the startup tests share the exact same ordering.
//
// The lock is acquired before session initialization to determine whether this
// instance can resume the previous session (and to disable grants if another
// instance is running).
func startupPostAttach(a *app.App, p *tea.Program, version string, initSession func(*app.App) error) error {
	a.Attach(p)
	a.SetSessionID(newSessionID())
	a.SetVersion(version)
	// Acquire the lock before session initialization so we can skip resume if needed.
	if err := a.AcquireLock(); err != nil {
		return err
	}
	if err := initSession(a); err != nil {
		return err
	}
	// The session_start hooks run after the session is created or resumed and before
	// the system prompt is assembled, so the first prompt read already holds the
	// context they return (D3). A signal during them ends the start.
	if err := startSessionHooks(a, os.Stderr, notifyExitSignals); err != nil {
		return err
	}
	startSessionCheck(a)
	onboardingCheck(a)
	return nil
}

// startApp is the part of *app.App the start-time session_start step calls. It is an
// interface so a test can stand in an App whose session_start run waits on a gate or
// blocks until its context ends; *app.App satisfies it unchanged.
type startApp interface {
	RootContext() context.Context
	HasSessionStartHook() bool
	RunSessionStart(ctx context.Context, status io.Writer) error
	CollectWarnings() func() []string
	WaitHookRuns(bound time.Duration) bool
}

// startSessionHooks runs the session_start hooks of the start (D3, D6). The hooks
// run under signal handling that lasts for the call only: a SIGINT, SIGTERM or
// SIGHUP ends the context, the runner kills the hook's process group, and only
// then does this return a *signalError (exitStatus turns it into 130, 143 or 129),
// so the group is dead before Kirsch exits. status receives each hook's running
// status as a plain line, since the TUI is not drawn yet (D12).
//
// With no session_start hook it does nothing at all and installs no signal
// handler, so a start without hooks reads as it does in v0.3.0. A signal that
// arrives just as the hooks finish still counts: the user asked to stop. A signal
// is told from the root context ending by the root, which is never cancelled at
// start. A hook failure other than a signal is a warning line the host queued, and
// a failed `block` hook is the error RunSessionStart returns, which stops the start
// (D7): `main` prints it and exits 1.
//
// When the call fails with an error, the warning lines the hooks produced while it
// ran are first written to status, one `kirsch: <line>` each, as the exit tail does
// for a refused /new: the program never starts, so the TUI that would have shown
// them never does, and without this only the refusal line would be seen. With the
// error main prints, a refused start and a refused /new then both show the failed
// hook's own warning, then the refusal.
//
// A signal prints no warning lines at all, not even those of a hook that failed on
// its own before the signal arrived: the signal check returns before the lines are
// written, so the exit shows only the signal's status. The user asked to stop, the
// hooks that remain are cut and warn nothing, and a partial list would suggest the
// start had run its hooks to the end. This is the restrictive choice (no output the
// user did not wait for); the lines are collected and dropped, never written.
func startSessionHooks(a startApp, status io.Writer, sigs exitSignals) error {
	if !a.HasSessionStartHook() {
		return nil
	}
	root := a.RootContext()
	ctx, which, stop := sigs(root)
	defer stop()

	collect := a.CollectWarnings()
	err := a.RunSessionStart(ctx, status)
	lines := collect()
	if ctx.Err() != nil && root.Err() == nil {
		// RunSessionStart has returned, so the hook's process group is dead and its
		// record queued; the wait only covers a record still being posted.
		a.WaitHookRuns(app.HookKillGrace)
		return &signalError{sig: which()}
	}
	if err != nil {
		for _, l := range lines {
			_, _ = fmt.Fprintf(status, "kirsch: %s\n", l)
		}
	}
	return err
}

// startSessionCheck is a package-level hook so tests can verify that startup
// assembles the session prompt without needing to run the full TUI.
var startSessionCheck = func(a *app.App) {
	a.StartSession(os.Getenv)
}

// onboardingCheck is a package-level hook so tests can verify that startup
// actually calls CheckOnboarding without needing to run the full TUI.
var onboardingCheck = func(a *app.App) {
	a.CheckOnboarding(os.Getenv)
}

// newSessionID returns a 16-byte hex string suitable for the opencode endpoint.
func newSessionID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// Fall back to a non-cryptographic but still unique identifier. This
		// path is extremely unlikely and is better than failing to start.
		return fmt.Sprintf("%d", os.Getpid())
	}
	return hex.EncodeToString(b)
}

// oscAllowed reports whether an OSC 52 sequence may be written to out: out is a
// character device and TERM is not "dumb". A failed Stat counts as not a
// terminal, so nothing is written on doubt. DetectCaps in internal/tui makes the
// same device test, and treats an empty TERM like "dumb" for colour; for OSC 52
// the rule is TERM "dumb" only (ui-spec §6).
func oscAllowed(out *os.File) bool {
	if os.Getenv("TERM") == "dumb" {
		return false
	}
	fi, err := out.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// wireCallbacks wires the TUI model's callbacks to the app and telemetry logger.
// This function encapsulates the callback assignments that connect the TUI to the app.
// By extracting this, we enable tests to use the same wiring path instead of
// duplicating or hand-writing callbacks.
//
// Deleting the m.ResolveApproval assignment in this function breaks the approval flow
// and causes Request to block indefinitely, making user approvals impossible.
func wireCallbacks(m *tui.Model, a *app.App, log *telemetry.Logger) {
	// Submit hands ordinary composer text to the app, which starts a real
	// model-driven turn. Slash commands never reach this callback.
	m.Submit = func(text string) {
		log.Debug("tui submitted", "text", text)
		a.Submit(text, os.Getenv)
	}
	m.Cancel = func() {
		log.Debug("tui requested cancel")
		a.CancelTurn()
	}
	// CommitSettling lets Esc tell that the cancelled turn will wait for a running
	// git_commit call, so the TUI stays busy and says why (m8-d9, review 5d-f W1).
	m.CommitSettling = a.CommitSettling
	// ResolveApproval wires the TUI's approval resolution to the app's decision channel.
	// Deleting this assignment breaks the approval flow and causes Request to block indefinitely.
	m.ResolveApproval = func(id int64, outcome tui.ApprovalOutcome) {
		log.Debug("tui resolved approval", "id", id, "outcome", outcome)
		appOutcome := tui.ToAppOutcome(outcome)
		// Defensive: ToAppOutcome returns 0..ApprovalOutcomeCancelled by
		// construction; this bound satisfies G115 and fails safe to Cancelled.
		if appOutcome < 0 || appOutcome > int(app.ApprovalOutcomeCancelled) {
			log.Error("invalid approval outcome from TUI", "value", appOutcome)
			appOutcome = int(app.ApprovalOutcomeCancelled)
		}
		a.Resolve(id, app.ApprovalOutcome(appOutcome))
	}
	// GetGrants wires the TUI's grant listing to the app's policy.
	m.GetGrants = func() []string {
		return a.Grants()
	}
	// GetGrantCount wires the TUI's grant count to the app's policy.
	m.GetGrantCount = func() int {
		return len(a.Grants())
	}
	// ClearGrants wires the TUI's grant clearing to the app's policy.
	m.ClearGrants = func() {
		a.ClearGrants()
	}
	// StatusInfo wires the /status command to the app's config/Env summary.
	m.StatusInfo = func() tui.StatusInfoMsg {
		return a.StatusInfo(os.Getenv)
	}
	// ModelChoices wires the /model picker to the endpoints whose key resolves,
	// as App.ModelChoices lists them.
	m.ModelChoices = func() []tui.ModelChoice {
		var out []tui.ModelChoice
		for _, c := range a.ModelChoices() {
			out = append(out, tui.ModelChoice{Endpoint: c.Endpoint, Model: c.Model, Current: c.Current, Discovered: c.Discovered})
		}
		return out
	}
	// DiscoverModels wires the picker's discovered rows to App.DiscoverChoices:
	// GET /v1/models on the endpoints that set discover = true, cached for the
	// run. It blocks for up to 2 s, which is why the TUI calls it from a tea.Cmd.
	m.DiscoverModels = func() tui.ModelDiscovery {
		choices, failures, skips := a.DiscoverChoices()
		var out tui.ModelDiscovery
		for _, c := range choices {
			out.Choices = append(out.Choices, tui.ModelChoice{Endpoint: c.Endpoint, Model: c.Model, Current: c.Current, Discovered: c.Discovered})
		}
		for _, f := range failures {
			out.Failures = append(out.Failures, tui.ModelDiscoveryFailure{Endpoint: f.Endpoint, Reason: f.Reason})
		}
		for _, s := range skips {
			out.Skipped = append(out.Skipped, tui.ModelDiscoverySkip{Endpoint: s.Endpoint, Count: s.Count})
		}
		return out
	}
	// SetMainEndpoint wires the picker's Enter to App.SetMainEndpoint. Its error
	// text is what the TUI shows.
	m.SetMainEndpoint = a.SetMainEndpoint
	// SetMainModel wires Enter on a discovered row to App.SetMainModel.
	m.SetMainModel = a.SetMainModel
	// AgentChoices wires the /agent picker to the profiles App.AgentChoices
	// lists, "none" first. The TUI is given names and strings only.
	m.AgentChoices = func() []tui.AgentChoice {
		var out []tui.AgentChoice
		for _, c := range a.AgentChoices() {
			out = append(out, tui.AgentChoice{Name: c.Name, Source: c.Source, Description: c.Description, Current: c.Current})
		}
		return out
	}
	// SetAgent wires the picker's Enter to App.SetAgent. Its error text is what
	// the TUI shows.
	m.SetAgent = a.SetAgent
	// PatchLevels and SetPatchLevel wire /patches to App.PatchLevelInfo and
	// App.SetPatchLevel. The TUI is given level names and the reason as strings.
	m.PatchLevels = func() tui.PatchLevelsInfo {
		i := a.PatchLevelInfo()
		return tui.PatchLevelsInfo{Session: i.Session, Configured: i.Configured, Effective: i.Effective, Reason: i.Reason}
	}
	m.SetPatchLevel = a.SetPatchLevel
	// Hooks wires /hooks to the configured hooks and the context they supplied. It is
	// set only when a hook is configured, which is what registers the command (H18);
	// the context is the text the model reads, pulled when the view opens, never sent
	// in an event (D12).
	if len(a.HookViews()) > 0 {
		m.Hooks = func() tui.HooksInfo {
			info := tui.HooksInfo{Context: a.HookContextText()}
			for _, v := range a.HookViews() {
				info.Rows = append(info.Rows, tui.HookRow{
					Name: v.Name, Event: v.Event, Source: v.Source, Taken: v.Taken, Reason: v.Reason,
				})
			}
			return info
		}
		// ReadOnlyState wires the read-only status segment and the /hooks line to
		// App.ReadOnly, read on every render (m85-d6, D7): the state, never a message,
		// is what the user sees. App.ReadOnly is a read of an atomic pointer and is
		// nil-safe, so the Update goroutine may call it.
		m.ReadOnlyState = readOnlyState(a.ReadOnly)
		// TakeNewSessionMsgs hands the hook messages a /new produced to the TUI along
		// with NewSessionDoneMsg, so its reset cannot wipe them (D3, H45). Set only
		// when a hook is configured: with none the getter is nil and /new is as it was.
		m.TakeNewSessionMsgs = newSessionMsgs(a.TakeNewSessionMessages)
	}
	// GetDiff wires the /diff command to read the working tree.
	m.GetDiff = func() tui.DiffResult {
		return a.GetDiff()
	}
	// Copy wires /copy to the two clipboard routes. The local tool is the one
	// github.com/atotto/clipboard finds on the host, with clipboard.DefaultTimeout
	// to answer.
	// The OSC 52 route writes to os.Stdout, which is the terminal Bubble Tea
	// draws on, and only when stdout is a character device and TERM is not
	// "dumb", the same device test DetectCaps applies. That write goes around
	// Bubble Tea's renderer, which cannot interleave it with a frame: accepted,
	// because the renderer has no hook for raw terminal output, and the cost is
	// that a frame drawn during a very large write can be garbled until the next
	// redraw (plan amendment 101, known gaps).
	m.Copy = func(text string) clipboard.Result {
		opts := clipboard.Options{
			WriteLocal: atotto.WriteAll,
			Timeout:    clipboard.DefaultTimeout,
		}
		if oscAllowed(os.Stdout) {
			opts.OSC = os.Stdout
		}
		return clipboard.Copy(text, opts)
	}
	// GetTouchedFiles wires the /files command to the app's tracked touched files.
	m.GetTouchedFiles = func() []string {
		return a.GetTouchedFiles()
	}
	// NewSession wires the /new command to create a fresh session.
	m.NewSession = func(getenv func(string) string) error {
		return a.NewSession(getenv)
	}
	// ManualCompact wires the /compact command. The app method blocks until
	// compaction has finished and returns the one real outcome; the TUI runs it
	// in a tea.Cmd and delivers the result to Update unchanged.
	m.ManualCompact = func() tui.ManualCompactMsg {
		return a.ManualCompact(os.Getenv)
	}
	// UndoPlan and Undo wire /undo to App.UndoPlan and App.Undo, mapping the
	// app's UndoPlanInfo and UndoOutcome to the TUI's messages. Both do file and
	// git I/O, so the TUI runs them in a tea.Cmd. Undo carries the session the
	// plan was made for, and the app refuses when the live session is another.
	m.UndoPlan = func() tui.UndoPlanMsg {
		p := a.UndoPlan()
		return tui.UndoPlanMsg{Seq: p.Seq, Session: p.Session, Files: p.Files, Refusal: p.Refusal}
	}
	m.Undo = func(seq int, session string) tui.UndoResultMsg {
		o := a.Undo(seq, session)
		return tui.UndoResultMsg{Restored: o.Restored, Files: o.Files, Refusal: o.Refusal, Note: o.Note}
	}
}
