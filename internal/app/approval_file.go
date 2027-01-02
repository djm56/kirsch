package app

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/patch"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/tool"
)

// This file is the App's side of the approval policy file (m8-d3, design
// sections 8.2 and 8.4). internal/policy decides from a parsed file; everything
// that reads the workspace, the lock, the agent profile or the config is here.
// The file answers only in a headless run, and only inside askApproval's
// headless branch: the TUI path never reaches this code.

// ErrApprovalFileSet is returned by SetApprovalFile when a file is already set.
var ErrApprovalFileSet = errors.New("an approval file is already set")

// ErrApprovalFileStrictAgent is wrapped by the error SetApprovalFile returns
// while an agent profile with a stricter preset (careful, read-only) is in use:
// such a profile asks for every approval, and a file must not turn that into
// approving anything.
var ErrApprovalFileStrictAgent = errors.New("an approval file cannot be used with an agent that asks for every approval")

// The caps on what the App hands the file decider for a patch. The decider
// loops over every file and every spelling of it, and describePatch resolves each
// path on disk and may read a file to count its lines, so the work is bounded
// here: a patch past either cap is denied, never checked in part (review 5-s2,
// S1 of the step A reviews). The path bound is the longest path the operating
// system accepts (PATH_MAX is 4096 on Linux, 1024 on macOS).
const (
	filePatchMaxFiles     = 256
	filePatchMaxPathBytes = 4096
)

// SetApprovalFile gives the App the approval policy file that answers every
// approval request of this headless run. It is called by the driver right after
// SetHeadless and before AcquireLock and the first Submit, so no request can
// arrive before it. The file is kept as parsed and never read again.
//
// It returns ErrNotHeadless on an App that SetHeadless has not connected, so the
// TUI path can never hold a file; ErrApprovalFileSet when a file is already set;
// and an error wrapping ErrApprovalFileStrictAgent while an agent profile with a
// stricter preset is in use. A nil file is an error. A refused call changes
// nothing, and the App goes on denying every request, as a run with no file does.
//
// With a file set, every refused approval counts (RefusedApprovals), and the
// App answers each request itself (fileAnswer).
func (a *App) SetApprovalFile(f *policy.File) error {
	if f == nil {
		return errors.New("app: SetApprovalFile needs a file, got nil")
	}
	if a.hfe == nil {
		return ErrNotHeadless
	}
	if p, ok := a.activeProfile(); ok && strictPolicy(&p) {
		return fmt.Errorf("app: SetApprovalFile: agent %s: %w", p.Name, ErrApprovalFileStrictAgent)
	}
	if !a.approvalFile.CompareAndSwap(nil, f) {
		return ErrApprovalFileSet
	}
	return nil
}

// RefusedApproval implements the counting side of tool.Approver.Refused: a tool
// refused something by policy before it asked for an approval (a command a deny
// entry matches, a working folder or a patch path the workspace refuses). With an
// approval file set the refusal is counted, so the run ends with exit 4 as for a
// denial; without one it does nothing, and a run keeps m8-d2's behaviour exactly.
// A shadow run counts every refusal, with a file or without one (m8-d4, U2): its
// refusing tools (every command, git_diff, any other tool) report here, and a
// harness that reads exit 0 must be able to believe nothing was refused. When the
// headless frontend can report it (a Refused(source, reason) method; the driver's
// observer has one) it is told, for a progress line. It never blocks and writes no
// event, because there is no request ID to attach one to.
func (a *App) RefusedApproval(kind, reason string) {
	if a.approvalFile.Load() == nil && !a.shadow.on.Load() {
		return
	}
	a.refusedApprovals.Add(1)
	if r, ok := a.hfe.(interface{ Refused(source, reason string) }); ok {
		r.Refused("policy", kind+": "+reason)
	}
}

// RefusedApprovals is the number of refusals RefusedApproval counted. It is zero
// without an approval file, except in a shadow run, which counts without one. The
// driver adds it to the run's denials.
func (a *App) RefusedApprovals() int {
	return int(a.refusedApprovals.Load())
}

// fileDenyEntries returns the deny entries the file decider adds before its own:
// the config's, global and project, trusted or not, followed by the deny entries
// session_start hooks returned (App.hookDeny), so a command a hook refuses is
// refused by the file's matcher too, whatever the file allows. It is the one place
// the decider's FileEnv.ExtraDeny comes from.
//
// hookDeny is read under polMu.RLock, as addHookDeny writes it under polMu.Lock,
// and copied: the decider keeps the slice for the length of one decision, and a
// later addHookDeny must not change it under the decider. The result is a fresh
// slice every call, so the caller may keep it.
func (a *App) fileDenyEntries() []policy.DenyEntry {
	cfg := a.cfg.Policy.DenyEntries()
	a.polMu.RLock()
	defer a.polMu.RUnlock()
	out := make([]policy.DenyEntry, 0, len(cfg)+len(a.hookDeny))
	out = append(out, cfg...)
	return append(out, a.hookDeny...)
}

// fileDeny is a denial by the approval file with reason.
func fileDeny(reason string) event.ApprovalDecision {
	return event.ApprovalDecision{Verdict: event.ApprovalDeny, Source: event.ApprovalSourcePolicyFile, Reason: reason}
}

// fileAnswer computes the approval file's answer to one request, in one place, so
// that every request gets exactly one. askApproval calls it from its headless
// branch only; the TUI path never does.
//
// With no file set it returns the zero ApprovalDecision, a denial with no source,
// and the frontend writes its own default (source "decider"). With a file set it
// always returns an answer, a request of a kind the file does not answer
// included, with the source "policy-file". It decides on the typed operation, not
// on the kind string (kindString says why). A command goes to the file's command
// rules, a patch to its patch rules, a commit to its commit rule (fileCommit);
// every other operation, the repeated-call request among them, is denied. In
// order:
//
//  1. an operation other than a command, a patch or a commit is denied;
//  2. the file approves nothing while this Kirsch does not hold the workspace
//     lock (lockForcesAsk), while a stricter agent profile is in use, and when
//     the turn or the App is done, checked first and again after the decision,
//     since the decision reads the disk;
//  3. the decision itself (fileCommand, filePatch, fileCommit).
//
// It never returns ApprovalSession, and a panic anywhere is a denial: it runs on
// a tool goroutine, which must not crash the run.
func (a *App) fileAnswer(ctx context.Context, ap *approval) (ans event.ApprovalDecision) {
	file := a.approvalFile.Load()
	if file == nil {
		return event.ApprovalDecision{}
	}
	defer func() {
		if recover() != nil {
			ans = fileDeny("not approved by the approval file: the decision failed")
		}
	}()
	switch ap.operation {
	case policy.OperationCommand, policy.OperationPatch, policy.OperationCommit:
	default:
		what := "an unknown kind of request"
		if ap.loop {
			what = "repeated call"
		}
		return fileDeny("not answered by the approval file: " + what)
	}
	if why := a.fileHolds(ctx); why != "" {
		return fileDeny("not approved by the approval file: " + why)
	}
	var out policy.FileAnswer
	switch ap.operation {
	case policy.OperationCommand:
		out = a.fileDecider(file).Command(ap.cwd, ap.argv)
	case policy.OperationCommit:
		out = a.fileCommit(file, ap.commit)
	default:
		out = a.filePatch(file, ap.changes)
	}
	// The decision read the disk. A lock that was lost, a profile that changed or
	// a turn that was cancelled while it ran is seen here.
	if why := a.fileHolds(ctx); why != "" {
		return fileDeny("not approved by the approval file: " + why)
	}
	if !out.Allow {
		return fileDeny(out.Reason)
	}
	return event.ApprovalDecision{Verdict: event.ApprovalOnce, Source: event.ApprovalSourcePolicyFile, Reason: out.Reason}
}

// fileHolds says why the file approves nothing right now, or "" when nothing
// holds it back: this Kirsch does not hold the workspace lock (the reason is
// lockForcesAsk's: another Kirsch is running, the lock is unavailable, or
// AcquireLock has not run), a stricter agent profile is in use, or the turn's
// context or the App's root context is done.
func (a *App) fileHolds(ctx context.Context) string {
	if reason, forced := a.lockForcesAsk(); forced {
		return reason
	}
	if p, ok := a.activeProfile(); ok && strictPolicy(&p) {
		return fmt.Sprintf("agent %s asks for every approval", p.Name)
	}
	if ctx.Err() != nil || (a.rootCtx != nil && a.rootCtx.Err() != nil) {
		return "the turn was cancelled"
	}
	return ""
}

// fileDecider builds the file's decider over this App's live environment. It is
// built per request, so it always reads the current config and the live
// workspace; the cost is small (one policy and the file's globs). The inputs are
// the ones the design names (section 8.2): the workspace's path check for words
// an allow wildcard covers, the workspace root as given and canonical (an
// absolute word is placed under one byte for byte, or denied), the resolver
// fileSpellings, the config's deny entries (fileDenyEntries) and the config's
// patch ask paths. The config's allow entries, patch level, auto paths and size
// cap are not passed: the file replaces them.
func (a *App) fileDecider(file *policy.File) *policy.FileDecider {
	env := policy.FileEnv{
		PathCheck: workspacePathCheck(a.ws),
		ExtraDeny: a.fileDenyEntries(),
		AskPaths:  a.cfg.Policy.PatchAskPaths,
		Spellings: a.fileSpellings,
	}
	if a.ws != nil {
		env.Roots = []string{a.ws.Root, a.ws.CanonicalRoot}
	}
	return file.Decider(env)
}

// filePatch decides one patch from its parsed changes: it is bounded, described
// as describePatch describes every patch (each path resolved through the
// workspace, aliases and mode changes collected, changed lines counted) and
// checked for two changes that share a file by the filesystem's own answer, as
// decidePatch does; the file's patch rules then decide. A patch past
// filePatchMaxFiles files or filePatchMaxPathBytes bytes of path is denied before
// any disk is read. A path that cannot be resolved, a file that cannot be
// counted and two changes to one file are denials, not questions.
func (a *App) filePatch(file *policy.File, changes []patch.FileChange) policy.FileAnswer {
	if len(changes) > filePatchMaxFiles {
		return policy.FileAnswer{Reason: fmt.Sprintf("denied by the approval file: the patch touches more than %d files, which the approval file does not read", filePatchMaxFiles)}
	}
	for _, c := range changes {
		if len(c.Path) > filePatchMaxPathBytes || len(c.OldPath) > filePatchMaxPathBytes {
			return policy.FileAnswer{Reason: fmt.Sprintf("denied by the approval file: a path of the patch is longer than %d bytes, which the approval file does not read", filePatchMaxPathBytes)}
		}
	}
	if a.describePatchHook != nil {
		a.describePatchHook()
	}
	desc, resolved, ok := a.describePatch(changes)
	if !ok {
		return policy.FileAnswer{Reason: "not approved by the approval file: the patch cannot be described (a path cannot be resolved, or a file cannot be counted)"}
	}
	if err := patch.CheckDistinctPaths(resolved); err != nil {
		return policy.FileAnswer{Reason: "not approved by the approval file: two changes of the patch name the same file"}
	}
	return a.fileDecider(file).Patch(desc)
}

// fileCommit decides one commit request (design m8-d9, 5.3). It reads the run's
// worktree record (WorktreeInfo) and tells the decider that this is a Kirsch worktree
// only when all of these hold: a worktree was set, this run created it
// (info.Created, which a reused worktree and one the user made by hand do not
// have), the commit's branch is the record's branch, and the branch starts
// "kirsch/". Anything else, the main checkout and a branch the user made
// included, is false, whatever the branch is called. The files are the commit's
// own paths, bounded as a patch's are: a commit past filePatchMaxFiles files or a
// path past filePatchMaxPathBytes is denied before the decider reads any of it. A
// request with no commit payload is denied.
func (a *App) fileCommit(file *policy.File, c *tool.CommitProposal) policy.FileAnswer {
	if c == nil {
		return policy.FileAnswer{Reason: "not approved by the approval file: the commit request carries no commit"}
	}
	if len(c.Files) > filePatchMaxFiles {
		return policy.FileAnswer{Reason: fmt.Sprintf("denied by the approval file: the commit holds more than %d files, which the approval file does not read", filePatchMaxFiles)}
	}
	files := make([]string, 0, len(c.Files))
	for _, f := range c.Files {
		if len(f.Path) > filePatchMaxPathBytes {
			return policy.FileAnswer{Reason: fmt.Sprintf("denied by the approval file: a path of the commit is longer than %d bytes, which the approval file does not read", filePatchMaxPathBytes)}
		}
		files = append(files, f.Path)
	}
	info, ok := a.WorktreeInfo()
	kirschWorktree := ok && info.Created && info.Branch == c.Branch && strings.HasPrefix(c.Branch, "kirsch/")
	return a.fileDecider(file).Commit(files, c.Branch, kirschWorktree)
}

// fileSpellings is the FileEnv.Spellings of the file decider, over
// Workspace.Resolve (symlinks followed component by component, the denylist and
// containment checked at every hop, the same call patchPathSpellings makes). It
// returns the workspace-relative, slash-separated spellings of one relative word
// as a program run in cwd would reach it: the word read from the root and, when
// cwd is not the root, the word joined to cwd, each resolved.
//
// It keeps the guarantees the decider relies on (the FileEnv.Spellings docblock):
//
//   - ok is false for every error. Resolve returns none for a path that merely
//     does not exist (it appends the missing tail), so every error it does return
//     is one that is not a plain "does not exist": a link cycle, a read error, a
//     path the denylist or containment refuses, an empty word.
//   - ok is false for a word whose resolution leaves the workspace by any
//     spelling. Resolve refuses a link to a folder outside, and a link whose
//     target climbs above the root, whether or not the target exists, because it
//     checks containment at every hop. For a link whose target is absolute,
//     resolveWithin restarts the walk at "/" and applies that same check to each
//     component, so the answer depends on how deep the canonical root is. With a
//     root two or more levels deep (/home/me/ws) the first component is a folder
//     above the root and is refused, so `inabs -> <canonical root>/sub` is
//     refused, as is every other absolute target. With a one-component root
//     (/workspace) the first component is the root itself and passes, so the same
//     link resolves to `sub`. Either way `in -> sub` is the way to write a link
//     that stays inside. That is a property of the walk and not a rule written
//     for absolute targets, so TestFileSpellingsGuarantees pins the `inabs` row
//     for both root depths: a Resolve that changed this would fail it first. A
//     link that stays inside by a relative target (`up -> .`) resolves to ".".
//     Resolve never answers by file identity, so a word that reaches the
//     workspace by an outside spelling is refused, never approved.
//   - every spelling is relative to the root and slash-separated: a result that
//     is absolute, or that is ".." or starts "../" after the relative walk from the
//     canonical root, is ok false.
//
// An absolute word or an absolute cwd is refused outright: the decider never
// passes one (it places an absolute part itself), and nothing this function
// returns may approve one. A nil workspace passes nothing.
func (a *App) fileSpellings(cwd, word string) ([]string, bool) {
	if a.ws == nil || word == "" || filepath.IsAbs(word) || filepath.IsAbs(cwd) {
		return nil, false
	}
	tries := []string{word}
	if cwd != "" && cwd != "." {
		tries = append(tries, path.Join(filepath.ToSlash(cwd), filepath.ToSlash(word)))
	}
	rels := make([]string, 0, len(tries))
	for _, try := range tries {
		abs, err := a.ws.Resolve(filepath.FromSlash(try))
		if err != nil {
			return nil, false
		}
		inside, err := filepath.Rel(a.ws.CanonicalRoot, abs)
		if err != nil {
			return nil, false
		}
		rel := filepath.ToSlash(inside)
		// Defence in depth: this cannot be reached while Resolve keeps its
		// containment rule, since a path it returns lies under the canonical root
		// and so gives a Rel that never leads out. It stays so that a Resolve that
		// ever returned such a path fails closed here, not open in the decider,
		// which relies on every spelling being relative and inside.
		if rel == ".." || strings.HasPrefix(rel, "../") || path.IsAbs(rel) {
			return nil, false
		}
		rels = append(rels, rel)
	}
	return rels, true
}
