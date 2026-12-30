package main

// `--worktree <name>` (m8-d5, plan/milestones/m8-d5-worktree-design.md): the part
// both frontends share. `kirsch run` and the TUI each parse the flag, then call
// into this file to refuse a bad use of it, make or reuse the worktree, hand the
// session record to the App and build the start notices. run.go and main.go hold
// only the calls, so the lanes that also edit them merge with small hunks.
//
// The order a frontend follows (design note sections 6 and 7):
//
//  1. workspace.Detect names the main checkout.
//  2. startRunWorktree or startTUIWorktree makes or reuses .kirsch/worktrees/<name>
//     and returns the worktree as a workspace. Everything after this point uses
//     that workspace: config, trust, agents, hooks, tools and the session key.
//  3. attach gives the App its session record, before AcquireLock and before any
//     session starts.
//  4. announce sends the notices once the frontend can show them.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync/atomic"

	"github.com/djm56/kirsch/internal/app"
	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/workspace"
)

// shadowWorktreeRefusal is the text of the refusal of --shadow together with
// --worktree (design note 7.2).
const shadowWorktreeRefusal = "--shadow cannot be combined with --worktree: creating a worktree writes the repository, which a shadow run promises not to do"

// worktreeShortBase is how many hex digits of a commit id the notices show.
const worktreeShortBase = 12

// worktreeFlag is the value of --worktree. Like approveFlag it counts how often
// the flag was given, because the flag package keeps only the last value: a
// repeated --worktree is refused instead of letting the last name win. It always
// takes a value (it is not a boolean flag), which is the only way the flag package
// can tell the name from the task that follows it.
type worktreeFlag struct {
	name  string
	calls int
}

// String implements flag.Value.
func (w *worktreeFlag) String() string {
	if w == nil {
		return ""
	}
	return w.name
}

// Set implements flag.Value. It records the value and counts the call; check
// judges the count and the value after the whole command line is parsed.
func (w *worktreeFlag) Set(v string) error {
	w.name = v
	w.calls++
	return nil
}

// given reports whether --worktree was on the command line.
func (w worktreeFlag) given() bool { return w.calls > 0 }

// check refuses a --worktree given more than once or with an empty value. The
// name's own rules (characters, length, reserved words) are judged later, by
// workspace.ValidateWorktreeName, before any file or git call.
func (w worktreeFlag) check() error {
	switch {
	case w.calls > 1:
		return errors.New("--worktree: given more than once; a run uses one worktree")
	case w.calls == 1 && w.name == "":
		return errors.New("--worktree: needs a name, or auto for a generated one")
	}
	return nil
}

// checkRunWorktreeFlags is what parseRunFlags asks about --worktree: the count and
// value rules of check, and the refusal of --shadow set to true beside it. The
// refusal rests on the shadow flag being true, so --shadow=false --worktree t1 is
// accepted: the operator asked for no shadow run. It runs before anything starts
// and before any worktree is made.
func checkRunWorktreeFlags(w worktreeFlag, shadowOn bool) error {
	if err := w.check(); err != nil {
		return err
	}
	if w.given() && shadowOn {
		return errors.New(shadowWorktreeRefusal)
	}
	return nil
}

// checkTUIWorktreeFlag is what the TUI's run asks about --worktree. subcommand is
// "" for the default command, or the subcommand word. The flag is valid with the
// default command and with resume only; doctor, models, usage and trust refuse it
// (`kirsch trust --workspace <worktree path>` is how a worktree is trusted). With
// resume, auto is refused: a generated name never has a session to resume.
func checkTUIWorktreeFlag(subcommand string, w worktreeFlag) error {
	if !w.given() {
		return nil
	}
	if subcommand != "" && subcommand != "resume" {
		return errors.New("--worktree is only valid with kirsch and kirsch resume")
	}
	if err := w.check(); err != nil {
		return err
	}
	if subcommand == "resume" && w.name == workspace.AutoWorktreeName {
		return errors.New("worktree: --worktree auto makes a new worktree, so it cannot resume one; give the name of an existing worktree")
	}
	return nil
}

// worktreeStart is a worktree a frontend made or reused: the workspace to run in
// and the record the App writes to the session file. A nil *worktreeStart means
// the run has no --worktree; every method is safe on it and does nothing, so the
// frontends call them without a branch.
type worktreeStart struct {
	ws  *workspace.Workspace
	res *workspace.WorktreeResult
	rec session.WorktreeRecord
}

// startWorktree makes or reuses the worktree name of the main checkout main, in
// mode, and returns it. Every refusal is an error that starts "worktree: ", ready
// to follow "kirsch run: " or "kirsch: ". The record handed to the App is checked
// with session.ValidateWorktree here, so a bad one is a refusal of the start and
// not a failed write later.
//
// ctx ends the git calls: the running call gets an interrupt, then a kill after a
// short wait (internal/workspace), and the refusal says what the stop left behind.
// Which frontend ends it, and how, differs (design note section 8):
//
//   - `kirsch run` has its signal handler installed before the start, so a signal
//     aimed at the kirsch process alone (a supervisor, timeout, kill <pid>) would
//     not reach git. It passes a context that the first signal cancels
//     (newStartSignals), and drive still sees that signal afterwards, so the run
//     ends with the signal's own code and status interrupted before any model call.
//   - The TUI has no handler before the start (the exit-tail handler is installed
//     after p.Run), so the signal's default action ends the whole process, git child
//     included when the signal went to the process group. It passes
//     context.Background(); a signal sent to the kirsch pid alone ends kirsch and
//     leaves git to finish its own call or hit its own time limit. A trivial handler
//     is not added here: the TUI's start is interactive, so the operator's Ctrl-C
//     reaches the whole process group.
//
// Every git call also has its own time limit (internal/workspace).
func startWorktree(ctx context.Context, main *workspace.Workspace, name string, mode workspace.WorktreeMode) (*worktreeStart, error) {
	res, err := workspace.OpenWorktree(ctx, main, name, mode)
	if err != nil {
		return nil, fmt.Errorf("worktree: %w", err)
	}
	rec := session.WorktreeRecord{Name: res.Name, Path: res.RelPath, Branch: res.Branch, Base: res.Base, Created: res.Created}
	if err := session.ValidateWorktree(rec); err != nil {
		return nil, fmt.Errorf("worktree: %w", err)
	}
	return &worktreeStart{ws: res.Workspace, res: res, rec: rec}, nil
}

// startTUIWorktree is the TUI's switch. A start (the default command) creates or
// reuses the worktree; resume only reuses (design note 6, U16), so a mistyped name
// makes no branch and no worktree. It returns nil, nil when --worktree is absent.
func startTUIWorktree(main *workspace.Workspace, w worktreeFlag, subcommand string) (*worktreeStart, error) {
	if !w.given() {
		return nil, nil
	}
	mode := workspace.ModeCreateOrReuse
	if subcommand == "resume" {
		mode = workspace.ModeReuseOnly
	}
	// The TUI holds no signal handler at this point; see startWorktree.
	return startWorktree(context.Background(), main, w.name, mode)
}

// startRunWorktree is `kirsch run`'s switch. A run never resumes, so it creates or
// reuses. When --approve is given, the approval file's location is checked against
// the main workspace first (design note 7.1), so the common mistake of a file under
// .kirsch ends the run before a branch and a worktree are made. The check runs
// whether the worktree is new or already there: a file the rule refuses is refused
// in either case, and a window between looking and creating would not be a fact the
// rule could rely on. The full loader still runs afterwards, unchanged. In plain
// mode (no --json) the worktree's absolute path is one extra line on stderr; the
// event stream and the session file never carry it. ctx ends the create (see
// startWorktree). It returns nil, nil when --worktree is absent.
func startRunWorktree(ctx context.Context, f runFlags, main *workspace.Workspace, stderr io.Writer) (*worktreeStart, error) {
	if !f.worktree.given() {
		return nil, nil
	}
	name := f.worktree.name
	if name != workspace.AutoWorktreeName {
		if err := workspace.ValidateWorktreeName(name); err != nil {
			return nil, fmt.Errorf("worktree: %w", err)
		}
	}
	if f.approve.calls > 0 {
		if err := approvalPreCheck(f.approve.path, main); err != nil {
			return nil, fmt.Errorf("approval file: %w", err)
		}
	}
	wt, err := startWorktree(ctx, main, name, workspace.ModeCreateOrReuse)
	if err != nil {
		return nil, err
	}
	if !f.json {
		_, _ = fmt.Fprintf(stderr, "kirsch: worktree %s\n", wt.res.Path)
	}
	return wt, nil
}

// startSignals is the signal handling of the start of `kirsch run` when the run has
// --worktree. The run's signal channel is installed before the start, and nothing
// reads it until drive does, so a signal aimed at the kirsch process alone would not
// reach a git child of the create. startSignals reads the channel from the start on:
// Ctx ends on the first signal (which ends the git call, see startWorktree), and
// every signal is passed on to Out, the channel drive reads, so the run still ends
// with the signal's own code and status interrupted.
type startSignals struct {
	// Ctx ends on the first signal; it is context.Background() when the run has no
	// --worktree.
	Ctx context.Context
	// Out is the channel to give drive: the signals read from the original channel,
	// in order, or that channel itself when the run has no --worktree.
	Out  <-chan os.Signal
	code atomic.Int32
}

// Code returns the exit code of the first signal seen, or 0 when none came. It is
// set before Ctx ends, so it is read safely once a create stopped by Ctx has
// returned.
func (s *startSignals) Code() int {
	return int(s.code.Load())
}

// newStartSignals returns the handling for sigs. With active false (no --worktree)
// it changes nothing: Out is sigs and Ctx never ends. Otherwise it starts a
// goroutine that moves each signal from sigs to Out (dropping one when Out is full,
// as the signal package drops one for a full channel) and ends Ctx on the first.
// stop ends the goroutine; call it when the start is over, with defer. A signal
// that arrives after stop is not read by this goroutine.
func newStartSignals(sigs <-chan os.Signal, active bool) (s *startSignals, stop func()) {
	if !active {
		return &startSignals{Ctx: context.Background(), Out: sigs}, func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	out := make(chan os.Signal, cap(sigs)+1)
	s = &startSignals{Ctx: ctx, Out: out}
	done := make(chan struct{})
	go func() {
		for {
			select {
			case sig := <-sigs:
				s.code.CompareAndSwap(0, signalExitCode(sig))
				cancel()
				select {
				case out <- sig:
				default:
				}
			case <-done:
				return
			}
		}
	}()
	return s, func() {
		close(done)
		cancel()
	}
}

// interruptedStart ends a `kirsch run` whose worktree start was stopped by a signal
// (code, from startSignals): it writes the refusal, which says what the stop left
// behind, and returns the signal's own code, as drive does for a signal later in the
// run. In plain mode the closing status line says interrupted; with --json there is
// no stream yet (no session started), so there is no event to carry the status and
// the exit code is the result.
func interruptedStart(jsonOut bool, err error, code int, stdout, stderr io.Writer) int {
	_, _ = fmt.Fprintln(stderr, "kirsch run:", err)
	if jsonOut {
		return code
	}
	return emitReport(driveResult{Code: code, Status: statusInterrupted}, "", stdout, stderr)
}

// approvalPreCheck runs the approval file's location rule against the main
// workspace, with nothing opened: the path is resolved to its nearest existing
// ancestor, as the full loader does, and checked. It refuses a file inside the main
// checkout and one inside any folder named .kirsch, which are refused whatever
// worktree is made. On a platform that cannot apply every check of the loader it
// refuses first, as the loader does (approveSupported), so such a run ends before a
// branch and a worktree are made. A file that does not exist passes when its
// existing ancestors pass; the full loader refuses it after the create (design note
// 7.1, review 3-f S-4).
func approvalPreCheck(path string, main *workspace.Workspace) error {
	if err := approveSupported(); err != nil {
		return err
	}
	resolved, err := existingAncestor(path)
	if err != nil {
		return fmt.Errorf("cannot be resolved: %w", err)
	}
	return checkApprovalLocation(resolved, main, approveIO{lstat: os.Lstat})
}

// approvalError is the error startRun returns when the full approval loader
// refuses a file. With no worktree it is the loader's reason as before. With one,
// the worktree was made (or found) before the loader ran and stays, so the message
// says so (design note 7.1); Kirsch deletes nothing.
func (s *worktreeStart) approvalError(err error) error {
	if s == nil {
		return fmt.Errorf("approval file: %w", err)
	}
	state := "was created and left in place"
	if !s.res.Created {
		state = "already existed and was left in place"
	}
	return fmt.Errorf("approval file: %w; the worktree %s %s (remove it with git worktree remove)", err, s.res.RelPath, state)
}

// rootOr returns the worktree's workspace, or main when there is no worktree. It
// is the root switch: the caller assigns the result to its workspace variable.
func (s *worktreeStart) rootOr(main *workspace.Workspace) *workspace.Workspace {
	if s == nil {
		return main
	}
	return s.ws
}

// attach gives a the worktree record, so its session file records it and the
// stream's session_started carries it. It must run before AcquireLock and before
// any session starts (App.SetWorktree refuses once a session store is open). It
// does nothing for a nil receiver.
func (s *worktreeStart) attach(a *app.App) error {
	if s == nil {
		return nil
	}
	if err := a.SetWorktree(s.rec); err != nil {
		return fmt.Errorf("worktree: %w", err)
	}
	return nil
}

// notices returns the start notices (design note 8 and 4): one line for a created
// or a reused worktree, and, when a worktree was created from a main checkout with
// uncommitted changes, the sentence that says they are not carried. They carry the
// relative path only; a reused worktree shows its head and a created one its base.
func (s *worktreeStart) notices() []string {
	if s == nil {
		return nil
	}
	base := s.res.Base
	if len(base) > worktreeShortBase {
		base = base[:worktreeShortBase]
	}
	if !s.res.Created {
		return []string{fmt.Sprintf("worktree: reused %s (branch %s, head %s)", s.res.Name, s.res.Branch, base)}
	}
	out := []string{fmt.Sprintf("worktree: created %s (branch %s, base %s)", s.res.Name, s.res.Branch, base)}
	if s.res.MainDirty > 0 {
		out = append(out, fmt.Sprintf("worktree: created from %s; uncommitted changes in the main checkout are not carried", base))
	}
	return out
}

// announce sends the notices to a. Call it once the frontend can show them: from
// Announce in `kirsch run`, after the program attaches in the TUI.
func (s *worktreeStart) announce(a *app.App) {
	for _, n := range s.notices() {
		a.SendNotice(n)
	}
}

// worktreeInfoSource is the part of the App sessionWorktree reads.
type worktreeInfoSource interface {
	WorktreeInfo() (event.WorktreeInfo, bool)
}

// sessionWorktree returns the worktree object for session_started: a pointer to a
// fresh value built on each call, or nil when the run has no worktree, which keeps
// the line byte for byte what it was. The value must not be changed after it is
// sent (the stream may read it from another goroutine).
func sessionWorktree(a worktreeInfoSource) *event.WorktreeInfo {
	info, ok := a.WorktreeInfo()
	if !ok {
		return nil
	}
	return &info
}
