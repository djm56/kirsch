package app

// The checkpoint engine and the undo core (m8-d6, design note 2 to 6, 8, 9).
//
// Just before apply_patch commits, Begin saves the state of every file the patch
// will touch and writes a "before" event. After the commit, Applied writes the
// state the patch left. UndoPlan and Undo read those events back and put the old
// files back, but only when every touched file still holds what the patch left.
//
// Git, when the workspace is a git tree, is used to find the old content as
// blobs: `git stash create` is run against a private copy of the index in a
// private folder, so it never locks or writes the user's .git/index. Every git
// call of this file gets the same flags (gitArgs); `stash create` alone adds
// core.splitIndex=false.
//
// Git writes Kirsch does not cause and cannot fully prevent: `stash create`
// runs the user's own clean filters while it hashes the working tree (git-lfs
// writes under .git/lfs, and a filter may do anything its configuration lets
// it), and reading a split index's shared-index file may refresh its modification
// time. Hooks in the repository's hooks folder are not run, because
// core.hooksPath points at the null device. Hooks defined in config
// (hook.<name>.command, which git's current manual describes) are not covered by
// that setting. The one event `stash create` can fire is post-index-change, when
// it writes the private index, so that call also gets
// -c hook.post-index-change.enabled=false, which git's current manual says
// switches off all hooks for that event, configured ones and the traditional
// one alike. The installed git of the build (2.48) has no hook.* variables: there
// the key is ignored, which was observed, and there are no config hooks to
// switch off. The git version that introduced the key was not determined. What
// stays outside the switch is a config hook of an event Kirsch does not know
// `stash create` can fire, and a git newer than the one the manual was read
// against that fires another event: hook.<event>.enabled covers only a named
// event. Those are listed here with the clean filters as writes and runs Kirsch
// cannot fully rule out.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/djm56/kirsch/internal/patch"
	"github.com/djm56/kirsch/internal/pathkey"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/tool"
	"github.com/djm56/kirsch/internal/tui"
	"github.com/djm56/kirsch/internal/workspace"
)

const (
	// maxIndexCopyBytes is the largest index file Begin copies. A bigger one
	// skips git capture for the patch, so the 20 second budget is not spent on
	// the copy.
	maxIndexCopyBytes int64 = 64 << 20
	// checkpointGitTimeout is the one total budget for all of one Begin's git
	// calls. The deadline is set when the first call starts.
	checkpointGitTimeout = 20 * time.Second
	// checkpointSealTimeout bounds Applied and Failed, which run on a context
	// that outlives the turn.
	checkpointSealTimeout = 30 * time.Second
	// undoTimeout bounds the git calls and file reads of UndoPlan and Undo.
	undoTimeout = 2 * time.Minute
	// maxGitNoteRunes caps the git message kept for a refusal text.
	maxGitNoteRunes = 200
	// maxNamedPaths is how many paths a refusal names before "and N more".
	maxNamedPaths = 3
	// undoBackupPattern and undoTempPattern name the files an undo makes beside
	// its targets: the file a swap replaced, and the staged new content.
	undoBackupPattern = ".kirsch-undo-bak-*"
	undoTempPattern   = ".kirsch-undo-*"
)

// ErrHeadlessUndo is the reason UndoPlan and Undo refuse on a headless App. The
// JSON frontend reads nothing and a headless run has no slash commands, so this
// is belt and braces.
var ErrHeadlessUndo = errors.New("undo is not available in a headless run")

// errGitTimedOut marks a git call that hit the total budget of one Begin.
var errGitTimedOut = errors.New("git capture timed out")

// gitRunnerFunc runs git for the checkpointer. Production uses tool.RunGitWith
// (through defaultGitRunner); a test replaces it to watch, delay or fail a call.
type gitRunnerFunc func(ctx context.Context, dir string, opts tool.GitOptions, args ...string) (string, error)

// defaultGitRunner is the runner of a checkpointer whose gitRunner seam is nil,
// which is every checkpointer in production. The package's tests replace it in
// TestMain with a runner that refuses any directory outside a temporary folder, so
// that no test that takes a real checkpoint can run git in a real checkout.
var defaultGitRunner gitRunnerFunc = tool.RunGitWith

// UndoPlanInfo is what UndoPlan reports: the checkpoint that /undo would undo
// and the files it would restore, or the reason it will not.
type UndoPlanInfo struct {
	// Seq is the checkpoint's number; zero when Refusal is set.
	Seq int
	// Session identifies the session the plan was made for (its id). A caller
	// passes it back to Undo, which refuses when the live session is another one:
	// a /new or a resume between the plan and the confirm could otherwise put a
	// different session's checkpoint of the same number under the user's `y`.
	Session string
	// Files are the workspace-relative paths the undo would change, in the
	// checkpoint's order. They are file names from the session file: a caller
	// shows them only through tui.SanitizeSingleLine.
	Files []string
	// Refusal is the full text of why there is nothing to undo or the undo is
	// refused. Empty when Seq and Files are set.
	Refusal string
}

// UndoOutcome is what Undo reports.
type UndoOutcome struct {
	// Restored is how many files were put back (a file removed counts).
	Restored int
	// Files are the paths restored, as UndoPlan listed them.
	Files []string
	// Refusal is the full text of why nothing was restored, or of a restore that
	// failed part way. Empty on success.
	Refusal string
	// Note is extra text for a restore that succeeded, such as that the undo could
	// not be recorded.
	Note string
}

// checkpointer implements tool.Checkpointer for one App. One checkpoint is open
// at a time: Begin takes slot and Applied or Failed gives it back, and Undo takes
// it too, so a patch is never checkpointed or sealed while an undo checks and
// writes (design note 2.7).
type checkpointer struct {
	app *App
	// slot is a one-slot channel, not a mutex, so Begin can wait for it and for
	// ctx.Done together.
	slot chan struct{}
	// notify tells the user something outside the tool result, which a cancelled
	// turn drops. It is App.SendNotice in production.
	notify func(string)

	// Test seams. Production leaves them zero.
	gitRunner  gitRunnerFunc
	gitTimeout time.Duration // zero means checkpointGitTimeout
	waitDelay  time.Duration // zero means tool.DefaultGitWaitDelay
	// swapHook, when set, is called before each step of an undo's swap (rollback
	// false) and of its rollback (rollback true). An error stands for that step
	// failing.
	swapHook func(step int, rollback bool) error

	mu sync.Mutex
	// seqs holds the highest checkpoint number taken, by session file path, loaded
	// from the file the first time and then kept, so a resumed session numbers on
	// from where it ended.
	seqs map[string]int
	// gitOff holds the session files whose git capture a timeout switched off for
	// the rest of the session.
	gitOff map[string]bool
}

// newCheckpointer returns the checkpointer of a. It is called once, by New.
func newCheckpointer(a *App) *checkpointer {
	return &checkpointer{
		app:    a,
		slot:   make(chan struct{}, 1),
		notify: a.SendNotice,
		seqs:   make(map[string]int),
		gitOff: make(map[string]bool),
	}
}

// sessionRef is the open session file a checkpoint belongs to.
type sessionRef struct {
	store *session.Store
	path  string
	id    string // the session id, which names the file
}

// checkpointSession returns the store and file path of the current session. It
// never creates a session: ok is false when none is open.
func (a *App) checkpointSession() (ref sessionRef, ok bool) {
	a.storeMu.Lock()
	defer a.storeMu.Unlock()
	if a.store == nil || a.layout == nil || a.currentSessionID == "" {
		return sessionRef{}, false
	}
	return sessionRef{
		store: a.store,
		path:  session.SessionPath(a.layout.Root, a.layout.Workspace, a.currentSessionID),
		id:    a.currentSessionID,
	}, true
}

// root is the directory every git call runs in: the workspace root, so that a
// workspace that is a subdirectory of a repository works and a relative path
// means the same to git as to Kirsch.
func (c *checkpointer) root() string {
	if c.app.ws.CanonicalRoot != "" {
		return c.app.ws.CanonicalRoot
	}
	return c.app.ws.Root
}

// gitArgs returns the arguments of a git call: the flags every call here gets,
// then rest.
//
//   - --no-optional-locks: kept as belt and braces; nothing relies on it.
//   - core.fsmonitor=false: no file system monitor is started or asked.
//   - core.hooksPath at the null device: no hook of the hooks folder is found, in
//     the parent git or in a child that inherits -c through GIT_CONFIG_PARAMETERS.
//     Hooks defined in config are not covered by it (see the file comment);
//     the `stash create` call adds a per-event switch for them.
//   - commit.gpgsign=false: nothing is signed.
//   - user.name and user.email: git versions that find no identity exit 128 in
//     `stash create`; a recent git may not need them, and they cost nothing.
//
// Only `stash create` adds core.splitIndex=false (at its call site), so that the
// private index is written as one file and no shared-index file is written or
// expired, and hook.post-index-change.enabled=false.
func gitArgs(rest ...string) []string {
	args := []string{
		"--no-optional-locks",
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=" + os.DevNull,
		"-c", "commit.gpgsign=false",
		"-c", "user.name=Kirsch",
		"-c", "user.email=kirsch@localhost",
	}
	return append(args, rest...)
}

// git runs one git call through the seam or defaultGitRunner (tool.RunGitWith
// outside tests). args are the full arguments after `git -C <root>` (use gitArgs).
func (c *checkpointer) git(ctx context.Context, opts tool.GitOptions, args ...string) (string, error) {
	opts.WaitDelay = c.waitDelay
	run := c.gitRunner
	if run == nil {
		run = defaultGitRunner
	}
	return run(ctx, c.root(), opts, args...)
}

// gitBudget is the one total time allowance of all of a Begin's git calls. The
// deadline is set when the first call starts and every later call gets what is
// left of it.
type gitBudget struct {
	total    time.Duration
	deadline time.Time
}

// next returns the context of the next git call: base with the budget's
// deadline. It returns errGitTimedOut when the budget is already spent.
func (b *gitBudget) next(base context.Context) (context.Context, context.CancelFunc, error) {
	if b.deadline.IsZero() {
		b.deadline = time.Now().Add(b.total)
	}
	if !time.Now().Before(b.deadline) {
		return nil, nil, errGitTimedOut
	}
	ctx, cancel := context.WithDeadline(base, b.deadline)
	return ctx, cancel, nil
}

// gitCapture is what Begin learned from git: the commit (or none), why there is
// none, and what is needed to go on asking within the same budget.
type gitCapture struct {
	// ctx is the turn's context without its cancel: Esc never signals git.
	ctx context.Context
	bud *gitBudget
	// commit and base are set when git gave a commit.
	commit, base string
	// note says why git was not used, and is "" when it was or was not tried
	// (a workspace that is not a git tree).
	note string
}

// run runs one git call inside the budget. A call that runs out the budget
// returns an error wrapping errGitTimedOut.
func (g *gitCapture) run(c *checkpointer, opts tool.GitOptions, rest ...string) (string, error) {
	ctx, cancel, err := g.bud.next(g.ctx)
	if err != nil {
		return "", err
	}
	defer cancel()
	out, err := c.git(ctx, opts, gitArgs(rest...)...)
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return out, fmt.Errorf("%w: %w", errGitTimedOut, err)
	}
	return out, err
}

// Begin implements tool.Checkpointer (design note 2.1 to 2.7).
//
// It takes the checkpointer's slot, saves the state of every touched file, and
// writes and flushes the "before" event, all before it returns. The slot stays
// held until Applied or Failed on the returned checkpoint. On an error it
// returns the slot and removes every folder and copy it made.
//
// ctx is the turn's context. Begin never lets it signal git: the git calls run
// on its non-cancelling copy inside one 20 second budget, and Begin notices a
// done ctx between stages, so the worst case after Esc is about 25 seconds.
func (c *checkpointer) Begin(ctx context.Context, changes []patch.FileChange) (tool.PatchCheckpoint, error) {
	select {
	case c.slot <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	held := true
	defer func() {
		if held {
			<-c.slot
		}
	}()

	ws := c.app.ws
	if ws == nil {
		return nil, errors.New("there is no workspace")
	}
	sess, ok := c.app.checkpointSession()
	if !ok {
		return nil, errors.New("no session file is open, so there is nowhere to save it")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// A leftover private folder of an earlier Begin blocks nothing, since each
	// Begin makes its own; the sweep only tidies. It is best effort.
	_ = session.SweepCheckpointTmp(sess.path)

	files, err := touchedSet(ws, changes)
	if err != nil {
		return nil, err
	}
	seq, err := c.nextSeq(sess)
	if err != nil {
		return nil, err
	}
	if err := measureCheckpoint(seq, files); err != nil {
		return nil, err
	}

	// Everything from here that can fail after a copy was written removes the
	// copies of this seq.
	copied := false
	defer func() {
		if held && copied {
			_ = session.RemoveCheckpointCopies(sess.path, seq)
		}
	}()

	gc := c.captureCommit(ctx, sess.path, ws)
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if err := statTouched(files); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	blobs := map[string]string{}
	if gc.commit != "" {
		var blobErr error
		blobs, blobErr = c.gitBlobs(gc, files)
		if blobErr != nil {
			blobs = map[string]string{}
			gc.commit, gc.base = "", ""
			gc.note = c.noteFor(sess.path, blobErr)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}

	// Decide each existing file's source; the rest of the work is the copies.
	var toCopy []*touchedFile
	for _, f := range files {
		if !f.exists {
			continue
		}
		if blob, ok := blobs[f.rel]; ok {
			f.src, f.blob = session.CheckpointSrcGit, blob
			continue
		}
		f.src = session.CheckpointSrcCopy
		toCopy = append(toCopy, f)
	}
	if err := checkCopyLimits(sess.path, toCopy, gc.note); err != nil {
		return nil, err
	}

	dir := session.CheckpointDir(sess.path, seq)
	var copiedBytes int64
	for _, f := range files {
		if f.src != session.CheckpointSrcCopy {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		copied = true
		sum, n, err := saveCopy(dir, f, session.MaxCheckpointFileBytes, session.MaxCheckpointCopyBytes-copiedBytes, gc.note)
		if err != nil {
			return nil, err
		}
		f.sha, copiedBytes = sum, copiedBytes+n
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	before := make([]session.CheckpointFile, len(files))
	for i, f := range files {
		before[i] = session.CheckpointFile{Path: f.rel, Pre: f.preState()}
	}
	// The seq is spent from here whatever the write returns: a failed flush can
	// leave the line on disk, and a second "before" with the same seq would make
	// every later LoadCheckpoints of the session fail.
	c.spendSeq(sess.path, seq)
	if err := sess.store.RecordCheckpointBefore(seq, gc.commit, gc.base, before); err != nil {
		return nil, err
	}

	held = false // the slot now belongs to the checkpoint
	pc := &patchCheckpoint{c: c, sess: sess, seq: seq, commit: gc.commit, files: files}
	return pc, nil
}

// touchedFile is one path of a patch with what Begin learned about it. rel is
// the workspace-relative slash form that goes in the events.
type touchedFile struct {
	// idx is the file's 0-based position in the checkpoint's list, which names
	// its copy in the copy store.
	idx      int
	rel, abs string
	exists   bool
	info     os.FileInfo
	// src, blob and sha say where the old content is found: src is
	// session.CheckpointSrcGit with blob, or session.CheckpointSrcCopy with sha.
	src, blob, sha string
}

// preState is the file's "before" state for the event.
func (f *touchedFile) preState() *session.FileState {
	if !f.exists {
		return &session.FileState{Exists: false}
	}
	st := &session.FileState{Exists: true, Mode: modeString(f.info.Mode()), Src: f.src}
	if f.src == session.CheckpointSrcGit {
		st.Blob = f.blob
	} else {
		st.SHA256 = f.sha
	}
	return st
}

// modeString is a file's permission bits as the four-digit octal the events use.
// The setuid, setgid and sticky bits are not recorded (design note U13).
func modeString(m fs.FileMode) string {
	return fmt.Sprintf("%04o", m.Perm())
}

// touchedSet lists the files of a patch (design note 2.2): for each change its
// Path, then its OldPath when set, with duplicates dropped, each as a
// workspace-relative slash path inside the workspace. More than
// session.MaxCheckpointFiles is an error.
func touchedSet(ws *workspace.Workspace, changes []patch.FileChange) ([]*touchedFile, error) {
	var out []*touchedFile
	seen := make(map[string]bool)
	add := func(abs string) error {
		if abs == "" || seen[abs] {
			return nil
		}
		seen[abs] = true
		rel := ws.Rel(abs)
		if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(rel) {
			return fmt.Errorf("%s is outside the workspace", tui.SanitizeSingleLine(abs))
		}
		out = append(out, &touchedFile{idx: len(out), rel: rel, abs: abs})
		return nil
	}
	for _, ch := range changes {
		if err := add(ch.Path); err != nil {
			return nil, err
		}
		if err := add(ch.OldPath); err != nil {
			return nil, err
		}
	}
	if len(out) > session.MaxCheckpointFiles {
		return nil, fmt.Errorf("the patch touches %d files and a checkpoint holds at most %d", len(out), session.MaxCheckpointFiles)
	}
	return out, nil
}

// measureCheckpoint checks that both events of this checkpoint fit the line cap
// before anything is copied. Neither line is known yet (blobs, digests and the
// commit come later), so each is measured at its worst case with
// session.CheckpointLineBytes: every file existing, mode 0777, a 64-digit hash
// and, for the "before" line, a 64-digit commit and the longer base. A real line
// is never longer, so an event cannot fail the cap after this passes.
func measureCheckpoint(seq int, files []*touchedFile) error {
	worstBefore := make([]session.CheckpointFile, len(files))
	worstApplied := make([]session.CheckpointFile, len(files))
	sum := strings.Repeat("f", 64)
	for i, f := range files {
		worstBefore[i] = session.CheckpointFile{Path: f.rel, Pre: &session.FileState{Exists: true, Mode: "0777", Src: session.CheckpointSrcCopy, SHA256: sum}}
		worstApplied[i] = session.CheckpointFile{Path: f.rel, Post: &session.FileState{Exists: true, Mode: "0777", SHA256: sum}}
	}
	commit := strings.Repeat("a", 64)
	n, err := session.CheckpointLineBytes(session.CheckpointPhaseBefore, seq, commit, session.CheckpointBaseStash, worstBefore)
	if err != nil {
		return err
	}
	if n > session.MaxCheckpointEventBytes {
		return fmt.Errorf("the paths of this patch are too long for one checkpoint record (%d bytes at worst, the limit is %d)", n, session.MaxCheckpointEventBytes)
	}
	n, err = session.CheckpointLineBytes(session.CheckpointPhaseApplied, seq, "", "", worstApplied)
	if err != nil {
		return err
	}
	if n > session.MaxCheckpointEventBytes {
		return fmt.Errorf("the paths of this patch are too long for one checkpoint record (%d bytes at worst after it is applied, the limit is %d)", n, session.MaxCheckpointEventBytes)
	}
	return nil
}

// statTouched Lstats every touched path. A missing path is recorded as such;
// anything that is not a regular file is an error (design note 2.3). Lstat never
// opens the path, so a pipe is not opened.
func statTouched(files []*touchedFile) error {
	for _, f := range files {
		info, err := os.Lstat(f.abs)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			f.exists = false
		case err != nil:
			return fmt.Errorf("cannot checkpoint %s: %w", tui.SanitizeSingleLine(f.rel), err)
		case !info.Mode().IsRegular():
			return fmt.Errorf("cannot checkpoint %s: it is not a regular file", tui.SanitizeSingleLine(f.rel))
		default:
			f.exists, f.info = true, info
		}
	}
	return nil
}

// nextSeq returns the number of the next checkpoint of the session: the highest
// in the file plus one, loaded once and then kept.
func (c *checkpointer) nextSeq(sess sessionRef) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n, ok := c.seqs[sess.path]; ok {
		return n + 1, nil
	}
	if err := sess.store.Flush(); err != nil {
		return 0, fmt.Errorf("the session file could not be flushed: %w", err)
	}
	cps, err := session.LoadCheckpoints(sess.path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, fmt.Errorf("the checkpoint records in the session file are inconsistent, so apply_patch is off for this session, resumed or not; start a new session with /new to go on: %w", err)
	}
	highest := 0
	for _, cp := range cps {
		highest = max(highest, cp.Seq)
	}
	c.seqs[sess.path] = highest
	return highest + 1, nil
}

// spendSeq records that checkpoint seq of the session was written or tried.
func (c *checkpointer) spendSeq(sessionPath string, seq int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seqs[sessionPath] = max(c.seqs[sessionPath], seq)
}

// isGitOff reports whether a timeout switched git capture off for the session.
func (c *checkpointer) isGitOff(sessionPath string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gitOff[sessionPath]
}

// switchGitOff stops git capture for the rest of the session: a huge repository
// then costs one wait, not one per patch.
func (c *checkpointer) switchGitOff(sessionPath string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gitOff[sessionPath] = true
}

// noteFor turns a git error into the short reason kept for a limit refusal, and
// switches git off for the session when it was a timeout.
func (c *checkpointer) noteFor(sessionPath string, err error) string {
	if errors.Is(err, errGitTimedOut) {
		c.switchGitOff(sessionPath)
		return "git capture timed out"
	}
	return "git capture failed: " + shortText(err.Error())
}

// shortText is the first line of s, cut to maxGitNoteRunes, with control
// characters replaced, for a message that reaches the screen.
func shortText(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	r := []rune(tui.SanitizeSingleLine(line))
	if len(r) > maxGitNoteRunes {
		r = append(r[:maxGitNoteRunes], '…')
	}
	return string(r)
}

// captureCommit takes the git commit that holds the working tree (design note
// 2.4), or finds out why it cannot. It never fails the patch: any problem leaves
// commit empty with a note, and every existing file is then copied. The budget
// and context it returns serve the later blob lookups too.
func (c *checkpointer) captureCommit(ctx context.Context, sessionPath string, ws *workspace.Workspace) *gitCapture {
	gc := &gitCapture{
		ctx: context.WithoutCancel(ctx),
		bud: &gitBudget{total: checkpointGitTimeout},
	}
	if c.gitTimeout > 0 {
		gc.bud.total = c.gitTimeout
	}
	if !ws.IsGit {
		return gc
	}
	if c.isGitOff(sessionPath) {
		gc.note = "git capture is off for this session after an earlier timeout"
		return gc
	}
	commit, base, err := c.stashCommit(gc, sessionPath)
	if err != nil {
		gc.note = c.noteFor(sessionPath, err)
		return gc
	}
	gc.commit, gc.base = commit, base
	return gc
}

// stashCommit runs `git stash create` against a private copy of the index and
// returns the commit and its base ("stash", or "head" for a clean tree).
//
// The user's index is only read: it is copied into a folder of this Begin's own
// under the session's checkpoint folder, and every lock, temporary file and stat
// refresh git makes lands in that folder, which is removed whole before this
// returns. A git killed in the middle leaves at most loose objects in .git/objects
// and a folder the next Begin may sweep.
func (c *checkpointer) stashCommit(gc *gitCapture, sessionPath string) (commit, base string, err error) {
	index, err := c.indexPath(gc)
	if err != nil {
		return "", "", err
	}
	info, err := os.Stat(index)
	if err != nil {
		return "", "", fmt.Errorf("the index file cannot be read: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", "", errors.New("the index file is not a regular file")
	}
	if info.Size() > maxIndexCopyBytes {
		return "", "", fmt.Errorf("the index file is over %d MiB", maxIndexCopyBytes>>20)
	}

	tmp, err := session.NewCheckpointTmpDir(sessionPath)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	private := filepath.Join(tmp, "index")
	if err := copyIndex(index, private); err != nil {
		return "", "", err
	}
	if err := gc.ctx.Err(); err != nil {
		return "", "", err
	}

	// post-index-change is the only hook event this call can fire (it writes the
	// private index). A git without hook.* variables ignores the switch.
	out, err := gc.run(c, tool.GitOptions{IndexFile: private},
		"-c", "core.splitIndex=false", "-c", "hook.post-index-change.enabled=false", "stash", "create")
	if err != nil {
		return "", "", err
	}
	if id := strings.TrimSpace(out); id != "" {
		if !isObjectID(id) {
			return "", "", errors.New("git printed something that is not an object id")
		}
		return id, session.CheckpointBaseStash, nil
	}

	// Empty output and exit 0: no tracked file differs from HEAD. The commit is
	// HEAD.
	out, err = gc.run(c, tool.GitOptions{}, "rev-parse", "--verify", "--quiet", "HEAD")
	if err != nil {
		return "", "", err
	}
	id := strings.TrimSpace(out)
	if !isObjectID(id) {
		return "", "", errors.New("git gave no HEAD commit")
	}
	return id, session.CheckpointBaseHead, nil
}

// indexPath asks git where the index file is (design note 2.4). The first form,
// --path-format=absolute, needs git 2.31; on an older git the unknown option may
// be printed back as an output line, so the answer is taken only when it is one
// line naming an absolute path. Otherwise `--git-path index` is asked alone and
// a relative answer is joined with the working directory of the call, which is
// what git made it relative to.
func (c *checkpointer) indexPath(gc *gitCapture) (string, error) {
	out, err := gc.run(c, tool.GitOptions{}, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err == nil {
		if p, ok := singleLine(out); ok && filepath.IsAbs(p) {
			return filepath.Clean(p), nil
		}
	} else if errors.Is(err, errGitTimedOut) {
		return "", err
	}

	out, err = gc.run(c, tool.GitOptions{}, "rev-parse", "--git-path", "index")
	if err != nil {
		return "", err
	}
	p, ok := singleLine(out)
	if !ok {
		return "", errors.New("git did not say where the index file is")
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(c.root(), p)
	}
	if !filepath.IsAbs(p) {
		return "", errors.New("git did not name an absolute index path")
	}
	return filepath.Clean(p), nil
}

// singleLine returns the one non-empty line of out, and false when out holds
// none or more than one.
func singleLine(out string) (string, bool) {
	lines := strings.Split(strings.TrimRight(out, "\r\n"), "\n")
	if len(lines) != 1 || strings.TrimSpace(lines[0]) == "" {
		return "", false
	}
	return strings.TrimRight(lines[0], "\r"), true
}

// copyIndex copies the index file src to dst (mode 0600, O_EXCL). It stops at
// maxIndexCopyBytes, so an index that grew since the size check is not copied
// whole.
func copyIndex(src, dst string) error {
	in, err := os.Open(src) // #nosec G304 -- src is the path git named for its own index
	if err != nil {
		return fmt.Errorf("the index file cannot be read: %w", err)
	}
	// Read-only: a close error loses nothing.
	defer func() { _ = in.Close() }()
	// #nosec G304 -- dst is in this Begin's own private folder
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("the private index cannot be created: %w", err)
	}
	n, err := io.Copy(out, io.LimitReader(in, maxIndexCopyBytes+1))
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("the index file cannot be copied: %w", err)
	}
	if n > maxIndexCopyBytes {
		return fmt.Errorf("the index file is over %d MiB", maxIndexCopyBytes>>20)
	}
	return nil
}

// isObjectID reports whether s is a git object id: 40 or 64 lowercase hex
// digits. The ids are checked before any use, so one can never start with "-".
func isObjectID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// gitBlobs finds, for each existing touched file, the blob git holds for it in
// the commit, but only when that blob is byte-for-byte the file on disk (design
// note 2.4). `hash-object --no-filters` gives the id of the raw bytes without
// writing anything, so a clean filter or an end-of-line conversion makes the ids
// differ and the file is copied instead: a restore can never write back a
// filtered version. The result maps the workspace-relative path to the blob id.
func (c *checkpointer) gitBlobs(gc *gitCapture, files []*touchedFile) (map[string]string, error) {
	var rels []string
	for _, f := range files {
		if f.exists {
			rels = append(rels, f.rel)
		}
	}
	blobs := make(map[string]string)
	if len(rels) == 0 {
		return blobs, nil
	}

	args := append([]string{"--literal-pathspecs", "ls-tree", "-z", gc.commit, "--"}, rels...)
	out, err := gc.run(c, tool.GitOptions{}, args...)
	if err != nil {
		return nil, err
	}
	inTree := make(map[string]string)
	for _, entry := range strings.Split(out, "\x00") {
		meta, p, ok := strings.Cut(entry, "\t")
		if !ok {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) != 3 || fields[1] != "blob" || (fields[0] != "100644" && fields[0] != "100755") || !isObjectID(fields[2]) {
			continue
		}
		inTree[p] = fields[2]
	}

	var hashed []string
	for _, rel := range rels {
		if _, ok := inTree[rel]; ok {
			hashed = append(hashed, rel)
		}
	}
	if len(hashed) == 0 {
		return blobs, nil
	}
	out, err = gc.run(c, tool.GitOptions{}, append([]string{"hash-object", "--no-filters", "--"}, hashed...)...)
	if err != nil {
		return nil, err
	}
	ids := strings.Fields(out)
	if len(ids) != len(hashed) {
		return nil, errors.New("git hashed a different number of files than asked")
	}
	for i, rel := range hashed {
		if ids[i] == inTree[rel] {
			blobs[rel] = ids[i]
		}
	}
	return blobs, nil
}

// checkCopyLimits refuses a patch whose copies would pass a limit of design note
// 2.6, before any copy is written. The file sizes come from Lstat; saveCopy
// enforces the same limits again while it streams, in case a file grows. When git
// capture was not used the refusal names why, so a git problem is never shown as
// only a size problem.
func checkCopyLimits(sessionPath string, toCopy []*touchedFile, gitNote string) error {
	var total int64
	for _, f := range toCopy {
		size := f.info.Size()
		if size > session.MaxCheckpointFileBytes {
			return withGitNote(fmt.Errorf("%s is %s, over the %s a checkpoint can copy of one file",
				tui.SanitizeSingleLine(f.rel), formatMiB(size), formatMiB(session.MaxCheckpointFileBytes)), gitNote)
		}
		total += size
	}
	if total > session.MaxCheckpointCopyBytes {
		return withGitNote(fmt.Errorf("the files this patch changes come to %s, over the %s a checkpoint can copy for one patch",
			formatMiB(total), formatMiB(session.MaxCheckpointCopyBytes)), gitNote)
	}
	if total == 0 {
		return nil
	}
	have, err := session.CheckpointCopyBytes(sessionPath)
	if err != nil {
		return fmt.Errorf("the saved copies of this session could not be measured: %w", err)
	}
	if have+total > session.MaxSessionCopyBytes {
		return withGitNote(fmt.Errorf("this session's saved copies are over %s; start a new session with /new to continue",
			formatMiB(session.MaxSessionCopyBytes)), gitNote)
	}
	return nil
}

// withGitNote adds the reason git capture was not used to a limit refusal.
func withGitNote(err error, note string) error {
	if note == "" {
		return err
	}
	return fmt.Errorf("%w; git capture was not used (%s)", err, note)
}

// formatMiB writes a byte count in MiB for a refusal text.
func formatMiB(n int64) string {
	if n >= 1<<20 && n%(1<<20) == 0 {
		return fmt.Sprintf("%d MiB", n>>20)
	}
	return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
}

// saveCopy streams f into the copy folder dir while hashing it, and returns the
// digest and byte count. fileLimit and patchLeft are the per-file limit and what
// is left of the per-patch limit; the lower one applies. The file is opened
// without blocking and checked to be the regular file Lstat saw, so a pipe is
// never read and a file swapped in since is refused.
func saveCopy(dir string, f *touchedFile, fileLimit, patchLeft int64, gitNote string) (string, int64, error) {
	file, err := os.OpenFile(f.abs, os.O_RDONLY|syscall.O_NONBLOCK, 0) // #nosec G304 -- abs is a Workspace.Resolve path
	if err != nil {
		return "", 0, fmt.Errorf("cannot read %s to save it: %w", tui.SanitizeSingleLine(f.rel), err)
	}
	defer func() { _ = file.Close() }() // read-only: a close error loses nothing
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(f.info, info) {
		return "", 0, fmt.Errorf("%s changed while its checkpoint was being saved", tui.SanitizeSingleLine(f.rel))
	}
	limit := min(fileLimit, patchLeft)
	sum, n, err := session.SaveCheckpointCopy(dir, f.idx, file, limit)
	if errors.Is(err, session.ErrCheckpointCopyTooLarge) {
		return "", 0, withGitNote(fmt.Errorf("%s grew while its checkpoint was being saved and is over the limit for saved copies",
			tui.SanitizeSingleLine(f.rel)), gitNote)
	}
	if err != nil {
		return "", 0, err
	}
	return sum, n, nil
}

// patchCheckpoint is an open checkpoint: Begin has written its "before" event
// and the patch is about to be, or has been, committed. It holds the
// checkpointer's slot until Applied or Failed.
type patchCheckpoint struct {
	c      *checkpointer
	sess   sessionRef
	seq    int
	commit string
	files  []*touchedFile

	released sync.Once
}

// release gives the checkpointer's slot back, once.
func (p *patchCheckpoint) release() {
	p.released.Do(func() { <-p.c.slot })
}

// sealCtx is the context of Applied and Failed: not cancelled with the turn,
// because a turn can be cancelled while Commit runs and the checkpoint must
// still be sealed or abandoned, and bounded.
func sealCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), checkpointSealTimeout)
}

// Applied implements tool.PatchCheckpoint. It reads each touched path again,
// writes the "applied" event and releases the slot. When the state cannot be
// read or the write fails it returns the note for the tool result and tells the
// user too, since a cancelled turn drops the result; the checkpoint then stays
// unsealed and /undo refuses it.
func (p *patchCheckpoint) Applied(ctx context.Context) string {
	defer p.release()
	ctx, cancel := sealCtx(ctx)
	defer cancel()

	post, err := postStates(ctx, p.files)
	if err == nil {
		err = p.sess.store.RecordCheckpointApplied(p.seq, post)
	}
	if err == nil {
		return ""
	}
	p.c.notify(fmt.Sprintf("patch applied, but checkpoint %d was not recorded: %s; /undo cannot restore this patch", p.seq, shortText(err.Error())))
	return fmt.Sprintf(" (checkpoint not recorded: %s; /undo cannot restore this patch)", shortText(err.Error()))
}

// postStates reads the state each touched path holds now: whether it exists, its
// mode and the SHA-256 of its content. Anything that is not a regular file or a
// missing path is an error.
func postStates(ctx context.Context, files []*touchedFile) ([]session.CheckpointFile, error) {
	out := make([]session.CheckpointFile, len(files))
	for i, f := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		info, err := os.Lstat(f.abs)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			out[i] = session.CheckpointFile{Path: f.rel, Post: &session.FileState{Exists: false}}
			continue
		case err != nil:
			return nil, fmt.Errorf("cannot read %s: %w", tui.SanitizeSingleLine(f.rel), err)
		case !info.Mode().IsRegular():
			return nil, fmt.Errorf("%s is not a regular file after the patch", tui.SanitizeSingleLine(f.rel))
		}
		sum, err := hashRegular(ctx, f.abs, info)
		if err != nil {
			return nil, fmt.Errorf("cannot read %s: %w", tui.SanitizeSingleLine(f.rel), err)
		}
		out[i] = session.CheckpointFile{Path: f.rel, Post: &session.FileState{Exists: true, Mode: modeString(info.Mode()), SHA256: sum}}
	}
	return out, nil
}

// ctxReader fails reads once ctx is done, so a long hash can be stopped.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

// Read implements io.Reader.
func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// hashRegular returns the SHA-256 of the file at abs. It opens without blocking
// and checks the opened file is the regular file info described, so a pipe or a
// file swapped in since the Lstat is refused.
func hashRegular(ctx context.Context, abs string, info os.FileInfo) (string, error) {
	f, err := os.OpenFile(abs, os.O_RDONLY|syscall.O_NONBLOCK, 0) // #nosec G304 -- abs is a Workspace.Resolve path
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }() // read-only: a close error loses nothing
	opened, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !opened.Mode().IsRegular() || (info != nil && !os.SameFile(info, opened)) {
		return "", errors.New("not the regular file that was checked")
	}
	h := sha256.New()
	if _, err := io.Copy(h, ctxReader{ctx: ctx, r: f}); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Failed implements tool.PatchCheckpoint. After a clean rollback (any
// patch.ApplyError except partial_rollback: the tree is as it was) it removes the
// checkpoint's copies; the "before" event stays and /undo treats it as
// abandoned. Otherwise the tree may be half changed: the copies stay, and the
// returned note, also sent to the user, names where the saved state is.
func (p *patchCheckpoint) Failed(ctx context.Context, cause error) string {
	defer p.release()
	var ae *patch.ApplyError
	if errors.As(cause, &ae) && ae.Kind != "partial_rollback" {
		_ = session.RemoveCheckpointCopies(p.sess.path, p.seq)
		return ""
	}

	where := filepath.Base(strings.TrimSuffix(p.sess.path, ".jsonl")) + ".checkpoints/" + fmt.Sprint(p.seq)
	gitPart := ""
	if p.commit != "" {
		gitPart = " (git: " + p.commit + ")"
	}
	text := fmt.Sprintf("the state before the patch is saved as checkpoint %d%s; copies are in %s beside the session file", p.seq, gitPart, where)
	p.c.notify("the patch may have left the files half changed: " + text)
	return " (" + text + ")"
}

// ── /undo ──────────────────────────────────────────────────────────────────

// undoPrologue makes the checks every undo starts with (design note 4.1, check 1
// of section 5): not headless, no other session operation or turn or compaction,
// this Kirsch holds the workspace lock, no tool-side hook is running, and no patch
// is mid-apply. On success it
// holds opMu and the checkpointer's slot and returns release; on a refusal it
// holds neither and returns the refusal text.
func (a *App) undoPrologue() (release func(), refusal string) {
	if a.headless.Load() {
		return nil, undoRefusal(ErrHeadlessUndo.Error())
	}
	if !a.opMu.TryLock() {
		return nil, undoRefusal("a turn or another operation is running")
	}
	a.mu.Lock()
	busy := a.turnsLive > 0 || a.compacting
	a.mu.Unlock()
	if busy {
		a.opMu.Unlock()
		return nil, undoRefusal("a turn or another operation is running")
	}
	if _, forced := a.lockForcesAsk(); forced {
		a.opMu.Unlock()
		if a.concurrentInstance {
			return nil, undoRefusal("another Kirsch is running in this workspace")
		}
		return nil, undoRefusal("this Kirsch does not hold the workspace lock")
	}
	// The slot check comes first, so a patch that is mid-apply gets the accurate
	// "a patch is being applied" even when a hook is configured for it.
	select {
	case a.checkpoints.slot <- struct{}{}:
	default:
		a.opMu.Unlock()
		return nil, undoRefusal("a patch is being applied")
	}
	// A tool-side hook of a patch (patch_applied) runs in the workspace root after
	// the checkpoint is sealed and the slot freed, on a goroutine a cancelled turn
	// does not stop. Restoring beside it could let the hook write the patched
	// content back over the restore, with the undo reported as done. So the undo
	// is refused until the hook ends (an orchestrator decision under the
	// restrictive-choice rule: refuse, do not wait). The check is under opMu, and a
	// turn starts only under opMu, so no new tool call can register while the undo
	// runs; Undo comes through here again, so a hook that began between UndoPlan
	// and the confirmed Undo is caught too. The text covers every case the check
	// refuses: a hook that is running, and a registered call whose configured event
	// has not fired yet (a patch waiting at an approval card, a command in its
	// group-kill grace), where no hook is running yet.
	if a.toolHooksPending() {
		<-a.checkpoints.slot
		a.opMu.Unlock()
		return nil, undoRefusal("a tool call or its hook is still running")
	}
	return func() {
		<-a.checkpoints.slot
		a.opMu.Unlock()
	}, ""
}

// undoRefusal is the text of a refused undo. Every refusal says nothing changed.
func undoRefusal(reason string) string {
	return "cannot undo: " + reason + ". Nothing was changed."
}

// UndoPlan reports what /undo would restore, or why it will not. It is read-only:
// it takes the same locks as Undo for the length of its read and writes nothing.
func (a *App) UndoPlan() UndoPlanInfo {
	release, refusal := a.undoPrologue()
	if refusal != "" {
		return UndoPlanInfo{Refusal: refusal}
	}
	defer release()

	ctx, cancel := context.WithTimeout(a.rootCtx, undoTimeout)
	defer cancel()
	plan, refusal := a.checkpoints.buildUndoPlan(ctx)
	if refusal != "" {
		return UndoPlanInfo{Refusal: refusal}
	}
	return UndoPlanInfo{Seq: plan.cp.Seq, Session: plan.sess.id, Files: plan.paths()}
}

// Undo restores the files of checkpoint seq of the session named session (the
// Session of the UndoPlanInfo the user confirmed), which must still be the one
// /undo would pick. It refuses, writing nothing, when the live session is not
// that one: a checkpoint number alone does not say which session it is from. It
// builds the plan again from scratch and never trusts an earlier UndoPlan: every
// check of design note section 5 runs again. After a restore that returned no
// Refusal it makes the verify nudge forget the patch and tells the commit set to
// Forget the undone paths, so git_commit does not offer them; a refused or
// part-failed undo leaves the set as it was. It holds opMu and the
// checkpointer's slot from the plan through the "undo" event, so no patch can be
// checkpointed or sealed in between, and a session change (which holds opMu too)
// cannot happen under it.
func (a *App) Undo(seq int, session string) UndoOutcome {
	release, refusal := a.undoPrologue()
	if refusal != "" {
		return UndoOutcome{Refusal: refusal}
	}
	defer release()

	// Mark the restore as running for UndoRunning and Close. The deferred end runs
	// before release, while opMu and the slot are still held. An undo that finds
	// the app already exiting is refused here, before it has read or written any
	// file.
	end, ok := a.beginUndo()
	if !ok {
		return UndoOutcome{Refusal: undoRefusal("Kirsch is exiting")}
	}
	defer end()

	// A session that is not open has the empty id, and an empty session argument
	// does not match an open one, so the caller must always pass what UndoPlan gave.
	if live, _ := a.checkpointSession(); live.id != session {
		return UndoOutcome{Refusal: undoRefusal("the session changed since the list was shown; run /undo again")}
	}

	ctx, cancel := context.WithTimeout(a.rootCtx, undoTimeout)
	defer cancel()
	c := a.checkpoints
	plan, refusal := c.buildUndoPlan(ctx)
	if refusal != "" {
		return UndoOutcome{Refusal: refusal}
	}
	if plan.cp.Seq != seq {
		return UndoOutcome{Refusal: undoRefusal("the last patch changed since the list was shown; run /undo again")}
	}
	out := c.restorePlan(ctx, plan)
	// A restore that succeeded leaves no patch pending for the verify nudge. An
	// outcome with a Refusal is not a success, whether it refused before touching a
	// file or failed part way (m8-d8 section 1.6), so the state stays as it was.
	if out.Refusal == "" {
		a.verify.Reset()
		// The undone files are no longer what the patches wrote, so git_commit must not
		// offer them (m8-d9 section 2.5). A refused or part-failed undo keeps them: the
		// commit-time fingerprint then leaves out any file that changed.
		if a.touches != nil {
			a.touches.Forget(plan.paths())
		}
	}
	return out
}

// beginUndo marks a restore as running and returns the function that ends the
// mark. The caller holds opMu, so there is at most one at a time. It returns
// ok = false, marking nothing, once sealUndo has run: the app is exiting and the
// quit has already decided whether a restore is running, so a restore that has
// not begun must not begin. The check and the mark are one step under undoMu,
// which is what orders a late Undo against Close's wait.
func (a *App) beginUndo() (end func(), ok bool) {
	a.undoMu.Lock()
	defer a.undoMu.Unlock()
	if a.undoClosing {
		return nil, false
	}
	done := make(chan struct{})
	a.undoDone = done
	return func() {
		a.undoMu.Lock()
		a.undoDone = nil
		a.undoMu.Unlock()
		close(done)
	}, true
}

// sealUndo makes every restore that has not yet begun (beginUndo) refuse, for
// the rest of the run, and is safe to call twice. A restore that has begun is not
// touched: UndoRunning and waitUndo still see it. BeginEnd calls it, so after the
// exit tail's BeginEnd, UndoRunning is final; waitUndo calls it too, for an exit
// that did not go through BeginEnd (a headless run).
func (a *App) sealUndo() {
	a.undoMu.Lock()
	a.undoClosing = true
	a.undoMu.Unlock()
}

// UndoRunning reports whether an /undo restore is in progress. The exit tail
// reads it, after BeginEnd, to say why a quit is waiting (the restore is let
// finish, up to undoTimeout, and is not cancelled by Close). After BeginEnd no
// restore can begin, so a false answer is final.
func (a *App) UndoRunning() bool {
	a.undoMu.Lock()
	defer a.undoMu.Unlock()
	return a.undoDone != nil
}

// waitUndo blocks until a restore in progress has ended, at most undoTimeout plus
// closeGrace (the restore's own context ends at undoTimeout). It returns at once
// when none is running. Close calls it before cancelling the root context. It
// seals the undo state in the same step as it reads the restore, so an Undo that
// has not reached beginUndo by then is refused and a restore can never start
// after the root context is cancelled.
func (a *App) waitUndo() {
	a.undoMu.Lock()
	a.undoClosing = true
	done := a.undoDone
	a.undoMu.Unlock()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(undoTimeout + closeGrace):
	}
}

// undoItem is one file of an undo plan.
type undoItem struct {
	idx      int // position in the checkpoint's list, which names the copy
	rel, abs string
	pre      *session.FileState
	post     *session.FileState
	action   undoAction
}

// undoAction is what an undo does to one file (design note 4.3).
type undoAction int

const (
	actionNone     undoAction = iota // missing before and after: nothing
	actionRestore                    // exists before and after: put the old content back
	actionRecreate                   // exists before, missing now: write it again
	actionDelete                     // missing before, exists now: remove it
)

// undoPlan is a checked undo: the sealed checkpoint and the files to change.
type undoPlan struct {
	cp      session.Checkpoint
	sess    sessionRef
	copyDir string
	items   []*undoItem
}

// paths lists the plan's files for the user, in the checkpoint's order.
func (p *undoPlan) paths() []string {
	out := make([]string, 0, len(p.items))
	for _, it := range p.items {
		if it.action != actionNone {
			out = append(out, it.rel)
		}
	}
	return out
}

// buildUndoPlan finds the checkpoint to undo and runs every check of design note
// section 5 on it. It returns a refusal text when there is nothing to undo or a
// check fails. The caller holds the slot, so no checkpoint changes under it.
func (c *checkpointer) buildUndoPlan(ctx context.Context) (*undoPlan, string) {
	sess, ok := c.app.checkpointSession()
	if !ok {
		return nil, "nothing to undo: no patch has been applied in this session"
	}
	if err := sess.store.Flush(); err != nil {
		return nil, undoRefusal("the session file could not be flushed: " + shortText(err.Error()))
	}
	cps, err := session.LoadCheckpoints(sess.path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, undoRefusal("the checkpoint records in the session file are inconsistent")
	}

	// The target is the highest checkpoint that is sealed and not undone (4.2).
	var target *session.Checkpoint
	anySealed := false
	for i := len(cps) - 1; i >= 0 && target == nil; i-- {
		cp := cps[i]
		switch {
		case cp.Sealed && cp.Undone:
			anySealed = true
		case cp.Sealed:
			anySealed = true
			target = &cps[i]
		default:
			// Unsealed: abandoned (the patch failed cleanly or never reached
			// Commit), or its result is unknown.
			same, why := c.unsealedMatchesPre(ctx, cp)
			if !same {
				if why != "" {
					return nil, undoRefusal(why)
				}
				return nil, undoRefusal("the last patch has no completion record, so Kirsch cannot tell what it left")
			}
		}
	}
	if target == nil {
		if anySealed {
			return nil, "nothing to undo: every patch of this session has been undone"
		}
		return nil, "nothing to undo: no patch has been applied in this session"
	}

	plan := &undoPlan{cp: *target, sess: sess, copyDir: session.CheckpointDir(sess.path, target.Seq)}
	if refusal := c.checkPlan(ctx, plan); refusal != "" {
		return nil, refusal
	}
	return plan, ""
}

// resolveRel runs a path from the session file through Workspace.Resolve again,
// whatever the file says, and returns the absolute path only when it comes out as
// the same workspace-relative path (check 4).
func (c *checkpointer) resolveRel(rel string) (string, bool) {
	ws := c.app.ws
	abs, err := ws.Resolve(filepath.FromSlash(rel))
	if err != nil || ws.Rel(abs) != rel {
		return "", false
	}
	return abs, true
}

// unsealedMatchesPre reports whether every file of an unsealed checkpoint still
// equals its "before" state, which makes the checkpoint abandoned. The
// comparison is by recorded digest: SHA-256 for a copied file, and
// `git hash-object --no-filters` against the blob id for a git file, so a copy
// that a clean failure already removed does not matter. When the comparison
// cannot be made (a path no longer resolves, git cannot be run) it returns false
// with the reason.
func (c *checkpointer) unsealedMatchesPre(ctx context.Context, cp session.Checkpoint) (bool, string) {
	var gitRels, gitBlobs []string
	for _, f := range cp.Files {
		abs, ok := c.resolveRel(f.Path)
		if !ok {
			return false, tui.SanitizeSingleLine(f.Path) + " no longer resolves to the same place inside the workspace"
		}
		info, err := os.Lstat(abs)
		pre := f.Pre
		if !pre.Exists {
			if err == nil || !errors.Is(err, fs.ErrNotExist) {
				return false, ""
			}
			continue
		}
		if err != nil || !info.Mode().IsRegular() || modeString(info.Mode()) != pre.Mode {
			return false, ""
		}
		if pre.Src == session.CheckpointSrcGit {
			gitRels, gitBlobs = append(gitRels, f.Path), append(gitBlobs, pre.Blob)
			continue
		}
		sum, err := hashRegular(ctx, abs, info)
		if err != nil || sum != pre.SHA256 {
			return false, ""
		}
	}
	if len(gitRels) == 0 {
		return true, ""
	}
	out, err := c.git(ctx, tool.GitOptions{}, gitArgs(append([]string{"hash-object", "--no-filters", "--"}, gitRels...)...)...)
	if err != nil {
		return false, "git is not available to compare the files of the last patch"
	}
	ids := strings.Fields(out)
	if len(ids) != len(gitBlobs) {
		return false, "git is not available to compare the files of the last patch"
	}
	for i := range ids {
		if ids[i] != gitBlobs[i] {
			return false, ""
		}
	}
	return true, ""
}

// checkPlan runs checks 4 to 10 of design note section 5 on a sealed checkpoint
// and fills plan.items. It returns a refusal text, or "".
func (c *checkpointer) checkPlan(ctx context.Context, plan *undoPlan) string {
	// Check 4: every path resolves again to itself.
	for i, f := range plan.cp.Files {
		abs, ok := c.resolveRel(f.Path)
		if !ok {
			return undoRefusal(tui.SanitizeSingleLine(f.Path) + " no longer resolves to the same place inside the workspace")
		}
		it := &undoItem{idx: i, rel: f.Path, abs: abs, pre: f.Pre, post: f.Post}
		switch {
		case f.Pre.Exists && f.Post.Exists:
			it.action = actionRestore
		case f.Pre.Exists:
			it.action = actionRecreate
		case f.Post.Exists:
			it.action = actionDelete
		}
		plan.items = append(plan.items, it)
	}

	// Checks 5 to 7: existence, mode and content equal what the patch left.
	var changed []string
	for _, it := range plan.items {
		if !matchesPost(ctx, it) {
			changed = append(changed, tui.SanitizeSingleLine(it.rel))
		}
	}
	if len(changed) > 0 {
		return undoRefusal(namedPaths(changed) + " changed after the patch; /undo restores only a result that is unchanged since the patch")
	}

	// Check 8: the folder of a file to write must still be a real folder.
	for _, it := range plan.items {
		if it.action != actionRestore && it.action != actionRecreate {
			continue
		}
		info, err := os.Lstat(filepath.Dir(it.abs))
		if err != nil || !info.IsDir() {
			return undoRefusal("the folder of " + tui.SanitizeSingleLine(it.rel) + " is gone")
		}
	}

	// Check 9: every source can be read.
	if refusal := c.checkSources(ctx, plan); refusal != "" {
		return refusal
	}

	// Check 10: two entries that are one file (a case-only rename) are refused.
	for i, a := range plan.items {
		for _, b := range plan.items[i+1:] {
			if pathkey.Key(a.rel) == pathkey.Key(b.rel) || sameFile(a.abs, b.abs) {
				return undoRefusal("the last patch renamed a file only by case, which /undo does not handle")
			}
		}
	}
	return ""
}

// sameFile reports whether two paths that both exist are one file.
func sameFile(a, b string) bool {
	ia, err := os.Lstat(a)
	if err != nil {
		return false
	}
	ib, err := os.Lstat(b)
	if err != nil {
		return false
	}
	return os.SameFile(ia, ib)
}

// namedPaths writes up to maxNamedPaths paths and then "and N more".
func namedPaths(paths []string) string {
	if len(paths) <= maxNamedPaths {
		return strings.Join(paths, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(paths[:maxNamedPaths], ", "), len(paths)-maxNamedPaths)
}

// matchesPost reports whether the file of it is exactly what the patch left:
// existence, regular file, permission bits and SHA-256. Modification time is
// never read, so a touch is not a change.
func matchesPost(ctx context.Context, it *undoItem) bool {
	info, err := os.Lstat(it.abs)
	if !it.post.Exists {
		return errors.Is(err, fs.ErrNotExist)
	}
	if err != nil || !info.Mode().IsRegular() || modeString(info.Mode()) != it.post.Mode {
		return false
	}
	sum, err := hashRegular(ctx, it.abs, info)
	return err == nil && sum == it.post.SHA256
}

// checkSources is check 9: a git blob is still in the object database, and a
// copy is a regular file whose SHA-256 is the event's. A file whose old content
// is not needed (action delete or none) has no source to check.
func (c *checkpointer) checkSources(ctx context.Context, plan *undoPlan) string {
	for _, it := range plan.items {
		if it.action != actionRestore && it.action != actionRecreate {
			continue
		}
		name := tui.SanitizeSingleLine(it.rel)
		if it.pre.Src == session.CheckpointSrcGit {
			if !isObjectID(it.pre.Blob) {
				return undoRefusal("the checkpoint records in the session file are inconsistent")
			}
			_, err := c.git(ctx, tool.GitOptions{}, gitArgs("cat-file", "-e", it.pre.Blob)...)
			if err == nil {
				continue
			}
			var exit interface{ ExitCode() int }
			if errors.As(err, &exit) && exit.ExitCode() == 1 {
				return undoRefusal("git no longer holds the earlier version of " + name + "; nothing was changed")
			}
			return undoRefusal("git no longer holds the earlier version of " + name + " (git is not available); nothing was changed")
		}
		if !copyMatches(ctx, plan.copyDir, it) {
			return undoRefusal("the saved copy of " + name + " is missing or damaged; nothing was changed")
		}
	}
	return ""
}

// copyMatches reports whether the saved copy of it opens as a regular file and
// hashes to the event's digest.
func copyMatches(ctx context.Context, dir string, it *undoItem) bool {
	f, err := session.OpenCheckpointCopy(dir, it.idx)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }() // read-only: a close error loses nothing
	h := sha256.New()
	if _, err := io.Copy(h, ctxReader{ctx: ctx, r: f}); err != nil {
		return false
	}
	return hex.EncodeToString(h.Sum(nil)) == it.pre.SHA256
}

// swapOp is one step of the swap of an undo.
type swapOp struct {
	it *undoItem
	// tmp is the staged new content (restore, recreate).
	tmp string
	// backup is the file the step replaced or removed, once it has.
	backup string
	// created is true once a recreate has made its file.
	created bool
}

// errChangedDuringUndo marks a file that changed between the plan's check and
// the swap.
type errChangedDuringUndo struct{ rel string }

// Error implements error.
func (e errChangedDuringUndo) Error() string {
	return tui.SanitizeSingleLine(e.rel) + " changed while it was being restored"
}

// restorePlan restores the files of a checked plan (design note 4.4): stage every
// new content in a temp file, swap them in, verify each file that was replaced
// against the state the patch left, and roll back everything on a failure. On
// success it records the undo and removes the checkpoint's copies. The caller
// holds the slot through the return.
func (c *checkpointer) restorePlan(ctx context.Context, plan *undoPlan) UndoOutcome {
	var tmps []string
	removeTmps := func() {
		for _, t := range tmps {
			_ = os.Remove(t)
		}
	}

	// Stage. A failure here has changed nothing.
	ops := make([]*swapOp, 0, len(plan.items))
	for _, it := range plan.items {
		if it.action != actionRestore && it.action != actionRecreate {
			continue
		}
		tmp, err := c.stage(ctx, plan, it)
		if tmp != "" {
			tmps = append(tmps, tmp)
		}
		if err != nil {
			removeTmps()
			return UndoOutcome{Refusal: undoRefusal(shortText(err.Error()))}
		}
		ops = append(ops, &swapOp{it: it, tmp: tmp})
	}
	for _, it := range plan.items {
		if it.action == actionDelete {
			ops = append(ops, &swapOp{it: it})
		}
	}

	// Swap, with every replaced file checked against what the patch left.
	var done []*swapOp
	for k, op := range ops {
		err := c.hook(k, false)
		var broken []string
		if err == nil {
			broken, err = swap(op)
		}
		if err == nil {
			done = append(done, op)
			continue
		}
		// Roll back the steps already made, newest first.
		for i := len(done) - 1; i >= 0; i-- {
			if herr := c.hook(i, true); herr != nil {
				broken = append(broken, done[i].it.rel)
				continue
			}
			broken = append(broken, rollback(done[i])...)
		}
		removeTmps()
		if len(broken) == 0 {
			return UndoOutcome{Refusal: undoRefusal(shortText(err.Error()) + "; every file is as it was")}
		}
		_ = plan.sess.store.RecordUndo(plan.cp.Seq, false)
		for i := range broken {
			broken[i] = tui.SanitizeSingleLine(broken[i])
		}
		return UndoOutcome{Refusal: "undo failed part way; these files may be inconsistent: " + strings.Join(broken, ", ")}
	}

	// Success: drop the backups, record the undo, drop the copies.
	for _, op := range done {
		if op.backup != "" {
			_ = os.Remove(op.backup)
		}
	}
	removeTmps()
	out := UndoOutcome{Restored: len(done), Files: plan.paths()}
	if err := plan.sess.store.RecordUndo(plan.cp.Seq, true); err != nil {
		out.Note = fmt.Sprintf("restored %d files, but the undo could not be recorded: %s", len(done), shortText(err.Error()))
		return out
	}
	_ = session.RemoveCheckpointCopies(plan.sess.path, plan.cp.Seq)
	// The footer re-reads the branch and dirty flag, with git calls that cannot
	// write the index: an undo causes no write to the user's index (note 4.4).
	if c.app.ws.IsGit {
		c.app.ws.RefreshMetaReadOnly()
	}
	return out
}

// hook runs the test seam for one swap or rollback step.
func (c *checkpointer) hook(step int, rollback bool) error {
	if c.swapHook == nil {
		return nil
	}
	return c.swapHook(step, rollback)
}

// stage writes the old content of it into a new temp file beside the target and
// returns its name (also on an error after the file was made, so the caller can
// remove it). A git source is streamed from `git cat-file blob`; a copy is
// streamed from the copy store while it is hashed again and compared with the
// event's digest. The temp file gets the old mode and is fsynced.
func (c *checkpointer) stage(ctx context.Context, plan *undoPlan, it *undoItem) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(it.abs), undoTempPattern)
	if err != nil {
		return "", fmt.Errorf("cannot stage %s: %w", tui.SanitizeSingleLine(it.rel), err)
	}
	name := f.Name()
	fail := func(err error) (string, error) {
		_ = f.Close()
		return name, fmt.Errorf("cannot stage %s: %w", tui.SanitizeSingleLine(it.rel), err)
	}

	if it.pre.Src == session.CheckpointSrcGit {
		if !isObjectID(it.pre.Blob) {
			return fail(errors.New("the blob id is not valid"))
		}
		if _, err := c.git(ctx, tool.GitOptions{Stdout: f}, gitArgs("cat-file", "blob", it.pre.Blob)...); err != nil {
			return fail(err)
		}
	} else {
		src, err := session.OpenCheckpointCopy(plan.copyDir, it.idx)
		if err != nil {
			return fail(err)
		}
		h := sha256.New()
		_, err = io.Copy(io.MultiWriter(f, h), ctxReader{ctx: ctx, r: src})
		_ = src.Close() // read-only: a close error loses nothing
		if err != nil {
			return fail(err)
		}
		if hex.EncodeToString(h.Sum(nil)) != it.pre.SHA256 {
			return fail(errors.New("the saved copy is damaged"))
		}
	}

	mode, err := parseMode(it.pre.Mode)
	if err != nil {
		return fail(err)
	}
	if err := f.Chmod(mode); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		return name, fmt.Errorf("cannot stage %s: %w", tui.SanitizeSingleLine(it.rel), err)
	}
	return name, nil
}

// parseMode reads the four-digit octal permission string of an event.
func parseMode(s string) (fs.FileMode, error) {
	var m uint32
	if _, err := fmt.Sscanf(s, "%o", &m); err != nil || m > 0o777 {
		return 0, fmt.Errorf("mode %q is not valid", s)
	}
	return fs.FileMode(m), nil
}

// reserveName returns a name unused in dir that matches pattern, by making and
// removing a file of that name. The caller renames onto it at once.
func reserveName(dir, pattern string) (string, error) {
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	name := f.Name()
	_ = f.Close() // the file is empty and is removed next
	if err := os.Remove(name); err != nil {
		return "", err
	}
	return name, nil
}

// swap makes one step of the swap. It returns the files left inconsistent when it
// fails and could not put its own step back, and the error that stopped it. A
// step that fails has put back what it moved; a step that succeeded has not.
func swap(op *swapOp) (broken []string, err error) {
	it := op.it
	switch it.action {
	case actionRecreate:
		// A hard link makes the path only if nothing is there, so a file that
		// appeared since the check is never overwritten. Where the file system has
		// no hard links, an existence check and a rename stand in.
		linkErr := os.Link(op.tmp, it.abs)
		switch {
		case linkErr == nil:
			_ = os.Remove(op.tmp)
		case errors.Is(linkErr, fs.ErrExist):
			return nil, errChangedDuringUndo{rel: it.rel}
		default:
			if _, statErr := os.Lstat(it.abs); statErr == nil {
				return nil, errChangedDuringUndo{rel: it.rel}
			}
			if err := os.Rename(op.tmp, it.abs); err != nil {
				return nil, fmt.Errorf("cannot recreate %s: %w", tui.SanitizeSingleLine(it.rel), err)
			}
		}
		op.created = true
		return nil, nil

	case actionRestore, actionDelete:
		backup, err := reserveName(filepath.Dir(it.abs), undoBackupPattern)
		if err != nil {
			return nil, fmt.Errorf("cannot back up %s: %w", tui.SanitizeSingleLine(it.rel), err)
		}
		if err := os.Rename(it.abs, backup); err != nil {
			return nil, fmt.Errorf("cannot back up %s: %w", tui.SanitizeSingleLine(it.rel), err)
		}
		// The backup is the exact file the swap replaced. A mismatch with what the
		// patch left means it changed between the check and now.
		info, statErr := os.Lstat(backup)
		var sum string
		if statErr == nil {
			sum, statErr = hashRegular(context.Background(), backup, info)
		}
		if statErr != nil || sum != it.post.SHA256 {
			if err := os.Rename(backup, it.abs); err != nil {
				return []string{it.rel}, errChangedDuringUndo{rel: it.rel}
			}
			return nil, errChangedDuringUndo{rel: it.rel}
		}
		op.backup = backup
		if it.action == actionRestore {
			if err := os.Rename(op.tmp, it.abs); err != nil {
				if rerr := os.Rename(backup, it.abs); rerr != nil {
					return []string{it.rel}, fmt.Errorf("cannot restore %s: %w", tui.SanitizeSingleLine(it.rel), err)
				}
				op.backup = ""
				return nil, fmt.Errorf("cannot restore %s: %w", tui.SanitizeSingleLine(it.rel), err)
			}
		}
		return nil, nil

	case actionNone:
		// Nothing to do: the file is missing before and after.
		return nil, nil
	}
	return nil, nil
}

// rollback puts back the step op made and returns its path if it could not.
func rollback(op *swapOp) []string {
	it := op.it
	switch it.action {
	case actionRecreate:
		if op.created {
			if err := os.Remove(it.abs); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return []string{it.rel}
			}
		}
	case actionRestore, actionDelete:
		if op.backup != "" {
			if err := os.Rename(op.backup, it.abs); err != nil {
				return []string{it.rel}
			}
		}
	case actionNone:
		// Nothing was done, so nothing is put back.
	}
	return nil
}
