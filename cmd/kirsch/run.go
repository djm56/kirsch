package main

// `kirsch run`: one task, no TUI.
//
//	kirsch run [--json] [--max-turns N] [--budget-usd X] [--agent P] [--model E/M]
//	           [--task-file F] [--workspace W] [--offline] [--approve F] [--shadow]
//	           [--worktree NAME] ["task"]
//
// The task is the one argument, or the contents of --task-file (- is stdin), or,
// with neither, standard input. Exactly one of the three.
//
// Output. With --json, standard output carries only the event stream, one JSON
// object per line (internal/jsonfe). Without it, standard output carries only the
// final report, the text of the last "text" event, followed by a newline, so
// `kirsch run "task" > report.md` holds the report and nothing else; one line per
// notable event (tool started, notice, warning, error, a denied approval) and a
// closing status line go to standard error, each prefixed "kirsch: ". The plain
// form is chosen to be scriptable and is not a stable format; --json is the
// contract. Neither form imports the TUI: the arch test keeps jsonfe clear of it.
//
// Exit codes: 0 done; 1 any other failure (usage, config, session start, a turn
// that failed in a way no other code names, an output stream that failed or lost
// lines); 2 max turns; 3 budget; 4 a request was denied by policy, or a hook with
// on_error = "block" failed and caused the exit (a failed session_start hook, a
// failed session_end hook, or a failed patch_applied or command_finished hook that
// put the run in a read-only state: that run goes on and only its exit code is 4);
// 5 provider; 129, 130 and 143 interrupted by SIGHUP, SIGINT or SIGTERM. Their
// precedence is in run_driver.go (drive) and run_observe.go (exitCodeFor).
//
// Approvals. A run has no person to ask, so every approval request is denied
// unless `--approve <path>` names an approval policy file (run_approve.go, and
// internal/policy for the format): a TOML file that answers the requests it lists.
// Anything it does not answer is denied, and a run in which any approval was
// refused ends with exit 4. Only `run` knows the flag; the TUI never reads a file.
//
// Shadow mode. `--shadow` (m8-d4, plan/milestones/m8-d4-shadow-design.md) makes a
// run propose and not apply: a patch is validated in memory, goes through the same
// approval, and is recorded as a patch_proposed line with its full diff; every
// command is refused, no hook runs, git_diff is refused and the git reads are the
// read-only form. The run changes nothing in the workspace or its repository, and
// it does not start when the data root or the debug log's path lies inside either
// (shadowStartCheck). The report lists the proposals (run_shadow.go). Only `run`
// knows the flag; the TUI never enters shadow mode. Without --approve every patch
// is denied, so none is proposed and the run exits 4.
//
// Worktree. `--worktree <name>` (m8-d5, plan/milestones/m8-d5-worktree-design.md)
// runs the task in the linked git worktree .kirsch/worktrees/<name> of the
// repository, made on branch kirsch/<name> when it does not exist ("auto" makes a
// generated name). The worktree becomes the workspace root, so the config, trust,
// lock and session are the worktree's. Only the logic of the flag is in worktree.go;
// it cannot be combined with --shadow. Every refusal is exit 1.

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/jsonfe"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/workspace"
)

// maxTaskBytes caps the task text, from an argument, a file or stdin. A task
// larger than this is refused instead of truncated.
const maxTaskBytes = 1 << 20

// maxTurnsCeiling is the upper end of the range config gives agent.max_tool_rounds
// (1 to 200), which --max-turns replaces for one run. The app counts tool rounds
// of the one turn a run starts; "turns" is the milestone's word.
const maxTurnsCeiling = 200

// runUsageText is the help text of `kirsch run -h`, written to stdout.
const runUsageText = `Usage:
  kirsch run [flags] "task"
  kirsch run [flags] --task-file <path>     (- reads standard input)
  kirsch run [flags] < task.txt             (no task: read standard input)

Flags (before the task):
  --json              write the event stream to standard output, one JSON object per line
  --max-turns <n>     stop after n tool rounds (1 to 200); replaces agent.max_tool_rounds
  --budget-usd <n>    cap the session cost in US dollars; 0 means no cap
  --agent <name>      use this agent profile; "none" means no profile
  --model <name>      use this endpoint (or endpoint/model) as main
  --task-file <path>  read the task from a file
  --workspace <path>  workspace root (defaults to the enclosing Git repository)
  --offline           call only endpoints on this machine (loopback); refuse the rest
  --approve <path>    approval policy file (TOML) that answers approval requests;
                      once only, outside the workspace and every repository checkout
  --shadow            propose patches and apply none: every command is refused, hooks do not run,
                      and the report lists the proposed patches. Without --approve every patch is
                      denied, so none is proposed and the run exits 4; pass --approve with a
                      file that answers patches.
  --worktree <name>   run in the git worktree .kirsch/worktrees/<name> (branch kirsch/<name>), made
                      when it does not exist; "auto" makes one with a generated name. Not with --shadow.
  -h, --help          show this help and exit

--worktree takes a name, so a one-word task after --worktree is read as the name and creates a branch and a worktree.
Kirsch removes neither; remove them by hand with git worktree remove and git branch -D.

Without --json, standard output is the final report and standard error has progress lines.
Every approval request is denied unless --approve names a policy file that allows it.

Exit codes:
  0    done
  1    any other failure (usage, config, session start, output stream)
  2    max turns reached
  3    budget cap reached
  4    a request was denied by policy, or a hook with on_error = "block" failed and caused
       the exit (a failed session_start hook, a read-only state, a failed session_end hook)
  5    provider error
  129  interrupted by SIGHUP
  130  interrupted by SIGINT
  143  interrupted by SIGTERM
`

// approveFlag is the value of --approve. It counts how often the flag was given,
// because the flag package keeps only the last value: a repeated --approve is
// refused instead of letting one file silently replace another, which is how an
// approval could be widened by an appended flag.
type approveFlag struct {
	path  string
	calls int
}

// String implements flag.Value.
func (a *approveFlag) String() string { return a.path }

// Set implements flag.Value. It records the value and counts the call; parseRunFlags
// judges the count and the value after the whole command line is parsed.
func (a *approveFlag) Set(v string) error {
	a.path = v
	a.calls++
	return nil
}

// shadowFlag is the value of --shadow. Like approveFlag it counts how often the
// flag was given, because the flag package keeps only the last value: a repeated
// --shadow is refused, so the command line cannot say it twice with two meanings
// (--shadow, then --shadow=false). It is a boolean flag, so `--shadow` needs no
// value.
type shadowFlag struct {
	on    bool
	calls int
}

// String implements flag.Value.
func (s *shadowFlag) String() string {
	if s == nil || !s.on {
		return "false"
	}
	return "true"
}

// Set implements flag.Value. It parses the value as a boolean and counts the call;
// parseRunFlags judges the count after the whole command line is parsed.
func (s *shadowFlag) Set(v string) error {
	b, err := strconv.ParseBool(v)
	if err != nil {
		return err
	}
	s.on = b
	s.calls++
	return nil
}

// IsBoolFlag implements the flag package's boolean-flag interface, so `--shadow`
// stands alone.
func (s *shadowFlag) IsBoolFlag() bool { return true }

// runFlags is the parsed command line of `kirsch run`.
type runFlags struct {
	json      bool
	maxTurns  int
	budget    string
	agent     string
	model     string
	taskFile  string
	workspace string
	offline   bool
	// approve is --approve: the path of the approval policy file. approve.calls is
	// 0 when the flag was not given.
	approve approveFlag
	// shadow is --shadow: propose patches and apply none. shadow.on is true only
	// when the flag was given as true.
	shadow shadowFlag
	// worktree is --worktree: the name of the worktree to run in. worktree.calls is
	// 0 when the flag was not given.
	worktree worktreeFlag

	// maxTurnsSet, budgetSet, agentSet and modelSet say the flag was given, so an
	// empty or zero value is an error and not "unset", as in the TUI's flags.
	maxTurnsSet, budgetSet, agentSet, modelSet bool

	// args are the arguments after the flags: the task, when it was not given
	// another way.
	args []string
}

// parseRunFlags parses the arguments after `run`. Help goes to stdout and
// returns done true with a nil error; a bad flag writes the flag package's
// message and usage to stderr and returns the error. A bad --max-turns, and an
// --approve that is empty or given more than once, are refused here, before
// anything starts.
func parseRunFlags(args []string, stdout, stderr io.Writer) (f runFlags, done bool, err error) {
	fs := flag.NewFlagSet("kirsch run", flag.ContinueOnError)
	fs.BoolVar(&f.json, "json", false, "")
	fs.IntVar(&f.maxTurns, "max-turns", 0, "")
	fs.StringVar(&f.budget, "budget-usd", "", "")
	fs.StringVar(&f.agent, "agent", "", "")
	fs.StringVar(&f.model, "model", "", "")
	fs.StringVar(&f.taskFile, "task-file", "", "")
	fs.StringVar(&f.workspace, "workspace", "", "")
	fs.BoolVar(&f.offline, "offline", false, "")
	fs.Var(&f.approve, "approve", "")
	fs.Var(&f.shadow, "shadow", "")
	fs.Var(&f.worktree, "worktree", "")

	var buf strings.Builder
	fs.SetOutput(&buf)
	fs.Usage = func() { _, _ = io.WriteString(fs.Output(), runUsageText) }
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, werr := io.WriteString(stdout, buf.String())
			return f, true, werr
		}
		_, _ = io.WriteString(stderr, buf.String())
		return f, false, err
	}
	fs.Visit(func(fl *flag.Flag) {
		switch fl.Name {
		case "max-turns":
			f.maxTurnsSet = true
		case "budget-usd":
			f.budgetSet = true
		case "agent":
			f.agentSet = true
		case "model":
			f.modelSet = true
		}
	})
	if f.maxTurnsSet && (f.maxTurns < 1 || f.maxTurns > maxTurnsCeiling) {
		return f, false, fmt.Errorf("--max-turns: %d is not between 1 and %d", f.maxTurns, maxTurnsCeiling)
	}
	if f.approve.calls > 1 {
		return f, false, errors.New("--approve: given more than once; a run reads one approval file")
	}
	if f.approve.calls == 1 && f.approve.path == "" {
		return f, false, errors.New("--approve: needs the path of an approval file")
	}
	if f.shadow.calls > 1 {
		return f, false, errors.New("--shadow: given more than once")
	}
	if err := checkRunWorktreeFlags(f.worktree, f.shadow.on); err != nil {
		return f, false, err
	}
	f.args = fs.Args()
	return f, false, nil
}

// readTask returns the task text: the one argument, or --task-file, or standard
// input when neither is given. Giving two of them, more than one argument, an
// empty task, or one over maxTaskBytes is an error. A terminal on standard input
// is an error too, not a wait: `kirsch run` with nothing to read would otherwise
// sit silent.
func readTask(f runFlags, stdin io.Reader) (string, error) {
	if len(f.args) > 1 {
		return "", fmt.Errorf("expected one task argument, got %d (quote the task, and give flags before it)", len(f.args))
	}
	if len(f.args) == 1 && f.taskFile != "" {
		return "", errors.New("give the task as an argument or with --task-file, not both")
	}
	var text string
	switch {
	case len(f.args) == 1:
		text = f.args[0]
		if len(text) > maxTaskBytes {
			return "", fmt.Errorf("the task is over %d bytes", maxTaskBytes)
		}
	case f.taskFile != "" && f.taskFile != "-":
		file, err := os.Open(f.taskFile)
		if err != nil {
			return "", fmt.Errorf("--task-file: %w", err)
		}
		defer func() { _ = file.Close() }() // read only: a close error loses nothing
		b, err := readCapped(file)
		if err != nil {
			return "", fmt.Errorf("--task-file: %w", err)
		}
		text = b
	default:
		if stdinIsTerminal(stdin) {
			return "", errors.New("no task: give one as an argument, with --task-file, or on standard input")
		}
		b, err := readCapped(stdin)
		if err != nil {
			return "", fmt.Errorf("standard input: %w", err)
		}
		text = b
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", errors.New("the task is empty")
	}
	return text, nil
}

// readCapped reads r up to maxTaskBytes and fails when there is more.
func readCapped(r io.Reader) (string, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxTaskBytes+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxTaskBytes {
		return "", fmt.Errorf("the task is over %d bytes", maxTaskBytes)
	}
	return string(b), nil
}

// stdinIsTerminal reports whether r is a character device (a terminal). A failed
// Stat, or a reader that is not a file, counts as not a terminal.
func stdinIsTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// runCommand is `kirsch run`: it parses args (everything after "run"), reads the
// task, starts the session and returns the process exit code. main calls it and
// exits with the result. Usage and configuration errors are written to stderr
// as "kirsch run: <error>" and return 1; help returns 0.
func runCommand(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	f, done, err := parseRunFlags(args, stdout, stderr)
	if err != nil {
		return failRun(stderr, err)
	}
	if done {
		return exitDone
	}
	task, err := readTask(f, stdin)
	if err != nil {
		return failRun(stderr, err)
	}

	// Installed before the start so a signal during it is held, not fatal. Without
	// --worktree drive reads it from the first moment it can act on one; with
	// --worktree startRun reads it first (newStartSignals) to end the create's git
	// call, and forwards it to drive.
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigs)

	return startRun(f, task, sigs, stdout, stderr)
}

// startRun builds the App as `kirsch` does (workspace, config, flags, catalog,
// policy, agent profiles, offline check), connects the JSON frontend and hands
// over to drive. Everything that can fail before the session starts returns 1
// with a "kirsch run: <error>" line, after closing the App if it was built.
func startRun(f runFlags, task string, sigs <-chan os.Signal, stdout, stderr io.Writer) int {
	ver := buildVersion()
	ws, err := workspace.Detect(f.workspace)
	if err != nil {
		return failRun(stderr, err)
	}
	// --worktree: make or reuse the worktree and make it the root from here on
	// (m8-d5, worktree.go). The order is built: the worktree exists before the
	// approval loader below runs, because the loader checks the file's place against
	// the root the run will use.
	// With --worktree the first signal ends the create's git call and still reaches
	// drive (startSignals, worktree.go).
	ss, stopSigs := newStartSignals(sigs, f.worktree.given())
	defer stopSigs()
	sigs = ss.Out
	wt, err := startRunWorktree(ss.Ctx, f, ws, stderr)
	if err != nil {
		if code := ss.Code(); code != 0 {
			return interruptedStart(f.json, err, code, stdout, stderr)
		}
		return failRun(stderr, err)
	}
	ws = wt.rootOr(ws)
	// The approval file is read here, once: after the workspace exists, because the
	// location rule stats the workspace root first and refuses the file when it
	// cannot (the worktree above is made before this point), and before the App is
	// built, so a bad file costs nothing and no model is contacted. startRun is the
	// loader's only caller (TestLoaderHasOneCaller).
	var approval *approvalFile
	if f.approve.calls > 0 {
		if approval, err = loadApprovalFile(f.approve.path, ws); err != nil {
			return failRun(stderr, wt.approvalError(err))
		}
		// The path goes to standard error only; the notice in the event stream
		// carries the digest and never the path.
		_, _ = fmt.Fprintf(stderr, "kirsch: approval file %s\n", approval.Path)
	}
	home, _ := os.UserHomeDir()
	cfg, warnings, err := loadStartConfig(ws, home)
	if err != nil {
		return failRun(stderr, err)
	}
	// A shadow run promises to change nothing in the workspace or its repository, so
	// it first proves that nothing Kirsch itself writes (the data root, the debug
	// log) lies inside either. It runs here because it needs the config and the
	// workspace, and because nothing before it writes: the first writer is
	// telemetry.New, just below (design note section 2.1).
	if f.shadow.on {
		if err := shadowStartCheck(ws, cfg, home); err != nil {
			return failRun(stderr, err)
		}
	}
	// --offline can only turn offline mode on, as in the TUI.
	config.ApplyFlags(&cfg, &config.Config{Provider: config.ProviderConfig{Offline: f.offline}})
	if f.budgetSet {
		if err := config.ApplyBudgetFlag(&cfg, f.budget); err != nil {
			return failRun(stderr, err)
		}
	}
	modelEndpoint := ""
	if f.modelSet {
		if modelEndpoint, err = config.ResolveModelFlag(cfg, f.model); err != nil {
			return failRun(stderr, err)
		}
	}
	catalog, err := model.Load(config.ModelsPath(os.Getenv("XDG_CONFIG_HOME"), home))
	if err != nil {
		return failRun(stderr, err)
	}
	debug := os.Getenv("KIRSCH_DEBUG") == "1" || cfg.Telemetry.DebugLog
	log, err := telemetry.New(telemetry.Options{
		Path:    telemetry.DefaultPath(os.Getenv("XDG_STATE_HOME"), home),
		Enabled: debug,
	})
	if err != nil {
		log = telemetry.Disabled()
	}

	a, _, policyNotices := buildApp(ws, &cfg, warnings, log, runAdjusts(f)...)
	a.SetCatalog(catalog)
	a.SetGetenv(os.Getenv)
	// From here the App is closed by drive on every path, and by failApp before it.
	failApp := func(err error) int {
		a.Close()
		return failRun(stderr, err)
	}
	// The worktree record goes in before the lock and every session start (drive).
	if err := wt.attach(a); err != nil {
		return failApp(err)
	}
	if f.modelSet {
		if err := a.SetStartupMainEndpoint(modelEndpoint); err != nil {
			return failApp(err)
		}
	}
	agentWarnings, err := startAgents(a, ws.Root, os.Getenv("XDG_CONFIG_HOME"), home, f.agentSet, f.agent)
	if err != nil {
		return failApp(err)
	}
	if err := a.CheckOffline(); err != nil {
		return failApp(err)
	}

	// Without --json the stream goes to a sink that keeps the last text line, and
	// progress lines go to stderr. The observer reads the events either way.
	sink := stdout
	var progress io.Writer
	var report *reportSink
	if !f.json {
		report = &reportSink{}
		sink, progress = report, stderr
	}
	fe := jsonfe.New(sink)
	obs := newObserver(fe, cfg.Session.MaxCostUSD, progress)

	info := a.ActiveModelInfo()
	var file *policy.File
	if approval != nil {
		file = approval.File
	}
	res := drive(driveConfig{
		App:          a,
		Obs:          obs,
		Failed:       fe.Failed(),
		Sigs:         sigs,
		Task:         task,
		Getenv:       os.Getenv,
		Version:      ver,
		SessionID:    newSessionID(),
		Endpoint:     info.Endpoint,
		Model:        info.Model,
		CapUSD:       cfg.Session.MaxCostUSD,
		ApprovalFile: file,
		Shadow:       f.shadow.on,
		Announce: func() {
			wt.announce(a)
			if f.shadow.on {
				for _, n := range shadowStartNotices(approval != nil) {
					a.SendNotice(n)
				}
			}
			if approval != nil {
				a.SendNotice(approval.Notice())
			}
			announcePolicyNotices(a, log, policyNotices)
			announceAgentWarnings(a, log, agentWarnings)
		},
		// session_end for the hooks (D13): a no-op with none configured.
		EndSession: headlessEndSession(a),
		Stderr:     stderr,
	})

	if report != nil {
		// In a shadow run the list of proposals follows the model's text. It is built
		// from what the observer saw, after drive has ended. A signal's root-cancel
		// fallback makes the outbox discard queued lines, so the list can hold fewer
		// than the run recorded: the header gives the App's count and says how many
		// are not listed (a.ProposedCount and a.UnconfirmedProposals are atomics and
		// are read after Close too).
		shadowText := ""
		if f.shadow.on {
			shadowText = shadowReport(obs.ShadowFacts(), approval != nil, a.ProposedCount(), a.UnconfirmedProposals())
		}
		return emitReportWith(res, report.Report(), shadowText, stdout, stderr)
	}
	return res.Code
}

// runAdjusts returns the functions buildApp applies to the config after it has
// resolved the limits and the hook list and before app.New copies it.
//
// --max-turns is applied here because resolving the limits would otherwise rebuild
// the value from the config layers.
//
// Layer 2 of the hook stop (design note section 6): no hook runs in a shadow run.
// buildApp rebuilds cfg.Hooks from the config's own layers with ResolveHooks, so the
// list cannot be cleared before it; an adjust function runs after that call and
// before app.New copies the config, the one point where the clear holds. It is
// appended last, so nothing sets the list again. App.SetShadow clears the App's own
// copy as well (layer 1); each is enough alone. It is a function of its own so a
// test can pin what startRun passes without starting a run.
func runAdjusts(f runFlags) []func(*config.Config) {
	var adjust []func(*config.Config)
	if f.maxTurnsSet {
		adjust = append(adjust, func(c *config.Config) { c.Agent.MaxToolRounds = f.maxTurns })
	}
	if f.shadow.on {
		adjust = append(adjust, clearHooks)
	}
	return adjust
}

// clearHooks is the adjust function of a shadow run that empties the hook list
// (layer 2 of design note section 6). It is a named function so a test can run it
// through buildApp.
func clearHooks(c *config.Config) { c.Hooks = nil }

// emitReport is the end of a plain (no --json) run: it writes the final report
// to stdout and the closing status line to stderr, and returns the exit code. An
// interrupted run has no final report, only whatever text had come so far. A
// failed write of the report is an output failure: exit 1, which beats the run's
// own result as drive's precedence does (a signal never reaches here with a
// report, so it keeps its code).
func emitReport(res driveResult, text string, stdout, stderr io.Writer) int {
	return emitReportWith(res, text, "", stdout, stderr)
}

// emitReportWith is emitReport with the shadow run's list of proposals after the
// model's text. The list is written whatever way the run ended, an interrupted run
// included: unlike the model's text it is made of facts already in the session file
// (design note section 8). A failed write of either part is an output failure, as
// for the report text alone, except in an interrupted run: a signal outranks every
// other result (drive's precedence), so the failure is reported on standard error
// and the signal's code is kept.
func emitReportWith(res driveResult, text, shadowText string, stdout, stderr io.Writer) int {
	code, status := res.Code, res.Status
	failed := false
	write := func(s string) {
		if failed || s == "" {
			return
		}
		if !strings.HasSuffix(s, "\n") {
			s += "\n"
		}
		if _, err := io.WriteString(stdout, s); err != nil {
			_, _ = fmt.Fprintf(stderr, "kirsch run: writing the report: %v\n", err)
			if res.Status != statusInterrupted {
				code, status = exitFailure, statusError
			}
			failed = true
		}
	}
	if res.Status != statusInterrupted {
		write(text)
	}
	write(shadowText)
	_, _ = fmt.Fprintf(stderr, "kirsch: %s (exit %d)\n", status, code)
	return code
}

// failRun writes err as "kirsch run: <err>" and returns exit code 1. A failed
// write to stderr is ignored: there is nowhere left to report it.
func failRun(stderr io.Writer, err error) int {
	_, _ = fmt.Fprintln(stderr, "kirsch run:", err)
	return exitFailure
}
