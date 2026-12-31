package tool

// Tests for the m8-d9 commit tool (design note section 8, tests 1 to 13, 15 to 17,
// 21, 23 to 26 and the tool half of 22; the security and observation tests are in
// git_commit_tool_safety_test.go). Every repository is a temp folder under an
// isolated git environment (newRepo), patches go through the real ApplyPatch with a
// TouchSet as the app wires it, and no test prints the process environment: the
// variables they set are fixed literals and failure messages name variables.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/workspace"
)

// ── helpers ─────────────────────────────────────────────────────────────────

// gitOut runs git in dir under the test's isolated environment and returns its
// standard output and the error, with the error text carrying git's standard error.
func gitOut(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...) // #nosec G204 -- literal binary, test arguments
	cmd.Env = gitEnv()
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			err = fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exit.Stderr)))
		}
	}
	return string(out), err
}

// gitRead runs git in dir and returns its standard output, failing the test on error.
func gitRead(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitOut(t, dir, args...)
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return out
}

// commitBody returns the message of the commit at rev as git recorded it: the text
// after the first blank line of the raw object.
func commitBody(t *testing.T, root, rev string) string {
	t.Helper()
	_, body, _ := strings.Cut(gitRead(t, root, "cat-file", "commit", rev), "\n\n")
	return body
}

// commitFiles returns the files of the commit at rev as "S path" strings, in git's
// order, read with -z so any name is exact.
func commitFiles(t *testing.T, root, rev string) []string {
	t.Helper()
	out := gitRead(t, root, "diff-tree", "--no-commit-id", "--name-status", "-r", "-z", "--no-renames", rev)
	if out == "" {
		return nil
	}
	tokens := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	var files []string
	for i := 0; i+1 < len(tokens); i += 2 {
		files = append(files, tokens[i]+" "+tokens[i+1])
	}
	return files
}

// copyRepo copies the folder tree at src (the work tree and its .git) into a new temp
// folder and returns it, so a control can run a plain git command on a copy of the
// state the tool saw.
func copyRepo(t *testing.T, src string) string {
	t.Helper()
	dst := t.TempDir()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(target, info.Mode().Perm())
		case info.Mode()&os.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		default:
			data, err := os.ReadFile(p) // #nosec G304 -- walking a test's own temp folder
			if err != nil {
				return err
			}
			return os.WriteFile(target, data, info.Mode().Perm()) // #nosec G306 -- a copy of a test file
		}
	})
	if err != nil {
		t.Fatalf("copy the repository: %v", err)
	}
	return dst
}

// Diffs the tests apply through ApplyPatch. Every file holds one line.
func diffModify(p, oldLine, newLine string) string {
	return fmt.Sprintf("--- a/%s\n+++ b/%s\n@@ -1 +1 @@\n-%s\n+%s\n", p, p, oldLine, newLine)
}

func diffCreate(p, line string) string {
	return fmt.Sprintf("diff --git a/%s b/%s\nnew file mode 100644\n--- /dev/null\n+++ b/%s\n@@ -0,0 +1 @@\n+%s\n", p, p, p, line)
}

func diffDelete(p, line string) string {
	return fmt.Sprintf("diff --git a/%s b/%s\ndeleted file mode 100644\n--- a/%s\n+++ /dev/null\n@@ -1 +0,0 @@\n-%s\n", p, p, p, line)
}

func diffRenamePure(from, to string) string {
	return fmt.Sprintf("diff --git a/%s b/%s\nsimilarity index 100%%\nrename from %s\nrename to %s\n", from, to, from, to)
}

// commitApprover is the fake approver of a commit: it records every request and
// answers a scripted decision, after running during (a stand-in for the user doing
// something while the card is open).
type commitApprover struct {
	mu       sync.Mutex
	reqs     []ApprovalRequest
	decision policy.Decision
	during   func()
}

// Request implements Approver.
func (a *commitApprover) Request(_ context.Context, req ApprovalRequest) policy.Decision {
	a.mu.Lock()
	a.reqs = append(a.reqs, req)
	during, decision := a.during, a.decision
	a.mu.Unlock()
	if during != nil {
		during()
	}
	return decision
}

// Resolve implements Approver.
func (*commitApprover) Resolve(int64, policy.Decision) {}

// Refused implements Approver.
func (*commitApprover) Refused(string, string) {}

// count is the number of requests made.
func (a *commitApprover) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.reqs)
}

// cfx is a commit fixture: a repository, one TouchSet with a recording seam shared by
// an ApplyPatch and a GitCommit, and a fake approver for the commit.
type cfx struct {
	t       *testing.T
	root    string
	ws      *workspace.Workspace
	set     *TouchSet
	log     *callLog
	seam    *commitSeam
	ap      *commitApprover
	tl      *GitCommit
	patcher *ApplyPatch
	ident   func() (string, string, bool)
}

// defaultIdent is the identity the fixtures commit under.
func defaultIdent() (string, string, bool) { return "sess-1", "ep/model-x", true }

// wantTrailers is the two lines Kirsch appends under defaultIdent.
const wantTrailers = "Kirsch-Session: sess-1\nKirsch-Model: ep/model-x\n"

// newCfx makes a fixture on a fresh repository (newRepo: one commit holding a.txt).
func newCfx(t *testing.T) *cfx {
	t.Helper()
	root, ws := newRepo(t)
	return newCfxOn(t, root, ws)
}

// newCfxOn makes a fixture on an existing repository.
func newCfxOn(t *testing.T, root string, ws *workspace.Workspace) *cfx {
	t.Helper()
	log := &callLog{}
	seam := log.seam()
	set := newTouchSetForTest(seam)
	ap := &commitApprover{decision: policy.DecisionAllow}
	fx := &cfx{t: t, root: root, ws: ws, set: set, log: log, seam: seam, ap: ap, ident: defaultIdent}
	fx.tl = &GitCommit{WS: ws, Approver: ap, Set: set, Identity: func() (string, string, bool) { return fx.ident() }}
	fx.patcher = &ApplyPatch{WS: ws, Approver: allowApprover{}, Touches: set}
	return fx
}

// apply applies diff through ApplyPatch (so the set records it) and fails the test if
// the patch did not apply.
func (fx *cfx) apply(diff string) {
	fx.t.Helper()
	if res := invoke(context.Background(), fx.patcher, diff); !res.OK {
		fx.t.Fatalf("patch did not apply: %+v", res)
	}
}

// record writes content to each path as a patch would and records it in the set:
// Begin before the write, Applied after it. It is for names a diff cannot carry.
func (fx *cfx) record(content string, paths ...string) {
	fx.t.Helper()
	ctx := context.Background()
	pending := fx.set.Begin(ctx, fx.ws, modifies(paths...))
	for _, p := range paths {
		writeRel(fx.t, fx.root, p, content)
	}
	pending.Applied(ctx)
}

// commit invokes git_commit with message.
func (fx *cfx) commit(message string) Result {
	fx.t.Helper()
	return fx.commitCtx(context.Background(), message)
}

// commitCtx invokes git_commit under ctx.
func (fx *cfx) commitCtx(ctx context.Context, message string) Result {
	fx.t.Helper()
	raw, err := json.Marshal(commitInput{Message: message})
	if err != nil {
		fx.t.Fatal(err)
	}
	return fx.tl.Invoke(ctx, raw)
}

// mustCommit invokes git_commit and fails the test unless it succeeded.
func (fx *cfx) mustCommit(message string) Result {
	fx.t.Helper()
	res := fx.commit(message)
	if !res.OK {
		fx.t.Fatalf("git_commit failed: %+v", res.Error)
	}
	return res
}

// head is the full id HEAD names.
func (fx *cfx) head() string {
	fx.t.Helper()
	return strings.TrimSpace(gitRead(fx.t, fx.root, "rev-parse", "HEAD"))
}

// branch is the short name of the current branch.
func (fx *cfx) branch() string {
	fx.t.Helper()
	return strings.TrimSpace(gitRead(fx.t, fx.root, "symbolic-ref", "--short", "HEAD"))
}

// state is what a refusal must leave alone: HEAD and the bytes of the index.
type state struct {
	head  string
	index []byte
}

// snap reads the state.
func (fx *cfx) snap() state {
	fx.t.Helper()
	idx, err := os.ReadFile(filepath.Join(fx.root, ".git", "index")) // #nosec G304 -- a test repository
	if err != nil {
		fx.t.Fatal(err)
	}
	// An unborn HEAD has no id: the head is then empty, which is still comparable.
	head, _ := gitOut(fx.t, fx.root, "rev-parse", "--verify", "--quiet", "HEAD")
	return state{head: strings.TrimSpace(head), index: idx}
}

// assertUnchanged fails when HEAD or the index bytes differ from s, or an index lock
// was left behind.
func (fx *cfx) assertUnchanged(s state) {
	fx.t.Helper()
	now := fx.snap()
	if now.head != s.head {
		fx.t.Errorf("HEAD moved from %s to %s", shortOID(s.head), shortOID(now.head))
	}
	if string(now.index) != string(s.index) {
		fx.t.Errorf("the index bytes changed")
	}
	if exists(filepath.Join(fx.root, ".git", "index.lock")) {
		fx.t.Errorf(".git/index.lock was left behind")
	}
}

// wantRefusal fails unless res is a tool_input_invalid refusal that says nothing was
// committed and whose message holds substr.
func (fx *cfx) wantRefusal(res Result, substr string) {
	fx.t.Helper()
	if res.OK || res.Error == nil || res.Error.Kind != KindToolInputInvalid {
		fx.t.Fatalf("result = %+v (error %+v), want a tool_input_invalid refusal", res, res.Error)
	}
	msg := res.Error.Message
	if !strings.HasPrefix(msg, "git_commit: ") || !strings.HasSuffix(msg, "; nothing was committed") {
		fx.t.Errorf("refusal %q is not worded as git_commit: <reason>; nothing was committed", msg)
	}
	if !strings.Contains(msg, substr) {
		fx.t.Errorf("refusal %q does not hold %q", msg, substr)
	}
}

// request returns the one request the approver saw, failing the test otherwise.
func (fx *cfx) request() ApprovalRequest {
	fx.t.Helper()
	if n := fx.ap.count(); n != 1 {
		fx.t.Fatalf("the approver was asked %d times, want once", n)
	}
	return fx.ap.reqs[0]
}

// leftOf returns the reason path is left out in req, or "" when it is not.
func leftOf(req ApprovalRequest, path string) string {
	for _, l := range req.Commit.LeftOut {
		if l.Path == path {
			return l.Reason
		}
	}
	return ""
}

// filesOf returns the offered files of req as "S path".
func filesOf(req ApprovalRequest) []string {
	var out []string
	for _, f := range req.Commit.Files {
		out = append(out, f.Status+" "+f.Path)
	}
	return out
}

// describeCall words a recorded call for a failure message from its argument list and
// its context error only. It never reads Env, which is the whole process environment
// minus the GIT_ variables: a message must not put any variable in a log.
func describeCall(c *commitCall) string {
	if c == nil {
		return "no such call"
	}
	return fmt.Sprintf("a call with args %q and context error %v", c.Args, c.CtxErr)
}

// ── tests ───────────────────────────────────────────────────────────────────

// TestCommitCallFormatNeverShowsEnv (review 5a-3, C2): a commitCall holds the whole
// environment its git child gets, so formatting one with any verb, by value, by pointer,
// in a slice or in a struct field, must not print it. The value in Env is a fixed marker
// this test makes up; the test never reads the process environment. Control: the
// marker is in Env, and the argument list is shown, so the check could fail.
func TestCommitCallFormatNeverShowsEnv(t *testing.T) {
	const marker = "ENV-MARKER-zq7-fixed-by-the-test"
	call := commitCall{
		Dir:    "/work",
		Args:   []string{"status", "--short"},
		Env:    []string{"KIRSCH_TEST_ONLY=" + marker},
		CtxErr: context.Canceled,
	}
	if !slices.Contains(call.Env, "KIRSCH_TEST_ONLY="+marker) {
		t.Fatal("control: the marker is not in Env")
	}
	holder := struct{ Call commitCall }{call}
	for name, got := range map[string]string{
		"%v":        fmt.Sprintf("%v", call),
		"%+v":       fmt.Sprintf("%+v", call),
		"%#v":       fmt.Sprintf("%#v", call),
		"pointer":   fmt.Sprintf("%+v", &call),
		"slice":     fmt.Sprintf("%+v", []commitCall{call}),
		"pointers":  fmt.Sprintf("%+v", []*commitCall{&call}),
		"in struct": fmt.Sprintf("%+v", holder),
	} {
		if strings.Contains(got, marker) {
			t.Errorf("formatting with %s printed an Env value", name)
		}
		if !strings.Contains(got, "status") {
			t.Errorf("formatting with %s does not show the arguments", name)
		}
	}

	// A callLog holds commitCalls too (review 5a-3f, W-B): by pointer, by value in a
	// struct that is itself formatted by pointer (a callLog holds a mutex, so it is never
	// formatted as a bare value), and a pointer held by a struct. The holders name the
	// log in an exported field: fmt calls no method below an unexported one, a limit of
	// fmt that no String can lift. Control: the log holds the call, and its arguments are
	// shown.
	var log callLog
	log.seam().record(call)
	if got := log.all(); len(got) != 1 || !slices.Contains(got[0].Env, "KIRSCH_TEST_ONLY="+marker) {
		t.Fatal("control: the call is not in the log with the marker in its Env")
	}
	byValue := struct{ Log callLog }{}
	byValue.Log.seam().record(call)
	byPointer := struct{ Log *callLog }{&log}
	for name, got := range map[string]string{
		"callLog %v":          fmt.Sprintf("%v", &log),
		"callLog %+v":         fmt.Sprintf("%+v", &log),
		"callLog %#v":         fmt.Sprintf("%#v", &log),
		"callLog Sprint":      fmt.Sprint(&log),
		"holder of a value":   fmt.Sprintf("%+v", &byValue),
		"holder of a pointer": fmt.Sprintf("%+v", byPointer),
	} {
		if strings.Contains(got, marker) {
			t.Errorf("formatting a %s printed an Env value", name)
		}
		if !strings.Contains(got, "status") {
			t.Errorf("formatting a %s does not show the arguments", name)
		}
	}
}

// TestGitCommitTwoPatches (design test 1): two patches, one modifying a.txt and one
// adding b.txt, recorded through ApplyPatch, then one git_commit. The log ends with
// exactly the two trailers, both files are clean afterwards, the result lists the
// files, and the CommitOutcome holds the id. Control: the same call with Identity
// not ok is refused and HEAD does not move.
func TestGitCommitTwoPatches(t *testing.T) {
	fx := newCfx(t)
	fx.apply(diffModify("a.txt", "one", "two"))
	fx.apply(diffCreate("b.txt", "bee"))
	before := fx.snap()

	fx.ident = func() (string, string, bool) { return "", "", false }
	fx.wantRefusal(fx.commit("add b"), "the session or the model is not known")
	fx.assertUnchanged(before)
	if fx.ap.count() != 0 {
		t.Errorf("the approver was asked although the identity was refused")
	}
	fx.ident = defaultIdent

	var outcome CommitOutcome
	raw, _ := json.Marshal(commitInput{Message: "add b and edit a"})
	res := fx.tl.Invoke(WithCommitOutcome(context.Background(), &outcome), raw)
	if !res.OK {
		t.Fatalf("result = %+v", res.Error)
	}
	log := strings.TrimRight(gitRead(t, fx.root, "log", "-1", "--format=%B"), "\n") + "\n"
	if !strings.HasSuffix(log, "\n\n"+wantTrailers) {
		t.Errorf("the log message does not end with exactly the two trailers: %q", log)
	}
	if got := gitRead(t, fx.root, "status", "--porcelain"); got != "" {
		t.Errorf("status after the commit = %q, want clean", got)
	}
	head := fx.head()
	for _, want := range []string{
		"committed " + head[:12] + " on " + fx.branch() + ": add b and edit a\n",
		"files (2):\n  M a.txt\n  A b.txt\n",
		"not pushed: git_commit never pushes\n",
	} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("result content lacks %q:\n%s", want, res.Content)
		}
	}
	if res.DisplaySummary != "committed "+head[:12]+" · 2 files" {
		t.Errorf("summary = %q", res.DisplaySummary)
	}
	if outcome.ID != head || outcome.Subject != "add b and edit a" || !slices.Equal(outcome.Files, []string{"a.txt", "b.txt"}) {
		t.Errorf("outcome = %+v, want the id, subject and files of the commit", outcome)
	}
}

// TestGitCommitNoStrayStaged (design test 2): other.txt is staged by the user and
// loose.txt is modified and unstaged, and neither is in the set. After the commit of
// a.txt the index still holds other.txt alone, the commit lists a.txt alone, and
// loose.txt is still modified. Control: a plain `git commit -m x` in a copy of the
// same repository does commit other.txt, so the stray file would have been taken.
func TestGitCommitNoStrayStaged(t *testing.T) {
	root, ws := newRepo(t)
	writeRel(t, root, "other.txt", "base\n")
	writeRel(t, root, "loose.txt", "base\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "more files")
	fx := newCfxOn(t, root, ws)
	fx.apply(diffModify("a.txt", "one", "two"))
	writeRel(t, root, "other.txt", "staged by the user\n")
	gitIn(t, root, "add", "other.txt")
	writeRel(t, root, "loose.txt", "edited, not staged\n")

	control := copyRepo(t, root)
	gitIn(t, control, "commit", "-q", "-m", "x")
	if got := commitFiles(t, control, "HEAD"); !slices.Contains(got, "M other.txt") {
		t.Fatalf("control: a plain git commit holds %v, want it to take the staged other.txt", got)
	}

	fx.mustCommit("only a")
	if got := commitFiles(t, root, "HEAD"); !slices.Equal(got, []string{"M a.txt"}) {
		t.Errorf("the commit holds %v, want a.txt alone", got)
	}
	if got := strings.TrimSpace(gitRead(t, root, "diff", "--cached", "--name-only")); got != "other.txt" {
		t.Errorf("the index holds %q after the commit, want other.txt alone", got)
	}
	if got := strings.TrimSpace(gitRead(t, root, "status", "--porcelain", "--", "loose.txt")); got != "M loose.txt" {
		t.Errorf("loose.txt status = %q, want it still modified and unstaged", got)
	}
}

// TestGitCommitOutsideChanges (design test 3): files the user also changed. Each
// kind is left out with its reason and the rest commits. (a) a.txt was modified
// before the first patch (and patched twice: the second patch does not make Before
// clean); (b) b.txt was edited after its patch; (d) d.txt was edited between two
// patches, and stays left out after the user restores it; (e) e.txt was rewritten
// after its patch, as a patch_applied hook would; (g) g.txt could not be asked about
// before its patch (the status call fails). Controls: c.txt (patched, untouched), f.txt
// (two patches, no edit between) and d2.txt ((d) with the edit removed) commit, with
// both patches' content.
func TestGitCommitOutsideChanges(t *testing.T) {
	root, ws := newRepo(t)
	for _, n := range []string{"b", "c", "d", "d2", "e", "f", "g"} {
		writeRel(t, root, n+".txt", "x\n")
	}
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "files")
	fx := newCfxOn(t, root, ws)

	breakStatus := false
	fx.seam.argv = func(sub string, args []string) []string {
		if breakStatus && sub == "status" {
			return append(commitFlags(), "status", "--no-such-option-for-test")
		}
		return args
	}

	writeRel(t, root, "a.txt", "user\n") // (a) before the first patch
	fx.apply(diffModify("a.txt", "user", "p1"))
	fx.apply(diffModify("a.txt", "p1", "p2"))

	fx.apply(diffModify("b.txt", "x", "y")) // (b)
	writeRel(t, root, "b.txt", "user edit\n")

	fx.apply(diffModify("c.txt", "x", "y")) // (c) control

	fx.apply(diffModify("d.txt", "x", "y1")) // (d)
	writeRel(t, root, "d.txt", "user\n")
	fx.apply(diffModify("d.txt", "user", "y2"))
	writeRel(t, root, "d.txt", "y2\n") // the user "reverts" their edit

	fx.apply(diffModify("d2.txt", "x", "y1")) // (d) control: no edit between
	fx.apply(diffModify("d2.txt", "y1", "y2"))

	fx.apply(diffModify("e.txt", "x", "y")) // (e)
	writeRel(t, root, "e.txt", "rewritten by a hook\n")

	fx.apply(diffModify("f.txt", "x", "y1")) // (f) control
	fx.apply(diffModify("f.txt", "y1", "y2"))

	breakStatus = true // (g) Before unknown
	fx.apply(diffModify("g.txt", "x", "y"))
	breakStatus = false

	fx.mustCommit("the safe ones")
	req := fx.request()
	if got, want := filesOf(req), []string{"M c.txt", "M d2.txt", "M f.txt"}; !slices.Equal(got, want) {
		t.Errorf("offered files = %v, want %v", got, want)
	}
	wantLeft := map[string]string{
		"a.txt": leftDirtyBefore,
		"b.txt": leftChangedAfter,
		"d.txt": leftBetweenPatches,
		"e.txt": leftChangedAfter,
		"g.txt": leftUnknownBefore,
	}
	for p, reason := range wantLeft {
		if got := leftOf(req, p); got != reason {
			t.Errorf("%s left out as %q, want %q", p, got, reason)
		}
	}
	if len(req.Commit.LeftOut) != len(wantLeft) {
		t.Errorf("%d files left out, want %d", len(req.Commit.LeftOut), len(wantLeft))
	}
	if got := commitFiles(t, root, "HEAD"); !slices.Equal(got, []string{"M c.txt", "M d2.txt", "M f.txt"}) {
		t.Errorf("the commit holds %v", got)
	}
	if got := gitRead(t, root, "show", "HEAD:f.txt"); got != "y2\n" {
		t.Errorf("f.txt in the commit = %q, want both patches' content", got)
	}
	// The user's own edits are untouched on disk and still uncommitted.
	for p, want := range map[string]string{"a.txt": "p2\n", "b.txt": "user edit\n", "e.txt": "rewritten by a hook\n"} {
		if got, _ := os.ReadFile(filepath.Join(root, p)); string(got) != want {
			t.Errorf("%s = %q, want %q (left alone)", p, got, want)
		}
	}
	if got := gitRead(t, root, "status", "--porcelain", "--", "a.txt", "b.txt", "d.txt", "e.txt", "g.txt"); strings.Count(got, "\n") != 5 {
		t.Errorf("status of the left-out files = %q, want all five still modified", got)
	}
}

// TestGitCommitRename (design test 4): a tracked old.go renamed to new.go by one
// patch is two entries; the commit, read with --no-renames, holds D old.go and A
// new.go and the tree is clean. Control: a patch that creates only an untracked
// new.go leaves the tracked old.go alone.
func TestGitCommitRename(t *testing.T) {
	root, ws := newRepo(t)
	writeRel(t, root, "old.go", "package x\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "old")
	fx := newCfxOn(t, root, ws)
	fx.apply(diffRenamePure("old.go", "new.go"))
	fx.mustCommit("rename")
	if got := commitFiles(t, root, "HEAD"); !slices.Equal(got, []string{"A new.go", "D old.go"}) {
		t.Errorf("the commit holds %v, want A new.go and D old.go", got)
	}
	if got := gitRead(t, root, "status", "--porcelain"); got != "" {
		t.Errorf("status = %q, want a clean tree", got)
	}

	root2, ws2 := newRepo(t)
	writeRel(t, root2, "old.go", "package x\n")
	gitIn(t, root2, "add", "-A")
	gitIn(t, root2, "commit", "-q", "-m", "old")
	fx2 := newCfxOn(t, root2, ws2)
	fx2.apply(diffCreate("new.go", "package y"))
	fx2.mustCommit("add new")
	if got := commitFiles(t, root2, "HEAD"); !slices.Equal(got, []string{"A new.go"}) {
		t.Errorf("control: the commit holds %v, want A new.go alone", got)
	}
	if !exists(filepath.Join(root2, "old.go")) {
		t.Errorf("control: old.go is gone")
	}
}

// TestGitCommitNewFilesAndIndexLock (design test 5): an untracked file and a deleted
// tracked file. With .git/index.lock in place the add itself fails before any change:
// the result is a failure, the index bytes and HEAD are unchanged, the new file is not
// in the index, and the set still offers both. Control: with the lock gone the same
// set commits both.
func TestGitCommitNewFilesAndIndexLock(t *testing.T) {
	fx := newCfx(t)
	fx.apply(diffCreate("new.txt", "new"))
	fx.apply(diffDelete("a.txt", "one"))
	before := fx.snap()

	lock := filepath.Join(fx.root, ".git", "index.lock")
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	res := fx.commit("both")
	if res.OK || res.Error == nil || res.Error.Kind != KindInternal || !strings.Contains(res.Error.Message, "git commit failed") {
		t.Fatalf("result = %+v, want an internal_error failure of git commit", res)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	fx.assertUnchanged(before)
	if got := gitRead(t, fx.root, "ls-files", "--", "new.txt"); got != "" {
		t.Errorf("new.txt is in the index after the failed add: %q", got)
	}
	if !hasEntry(fx.set, "new.txt") || !hasEntry(fx.set, "a.txt") {
		t.Errorf("the set lost an entry after a failed commit")
	}

	fx.mustCommit("both")
	if got := commitFiles(t, fx.root, "HEAD"); !slices.Equal(got, []string{"D a.txt", "A new.txt"}) {
		t.Errorf("control: the commit holds %v, want D a.txt and A new.txt", got)
	}
}

// TestGitCommitOddPaths (design test 6): names that read like options, globs, magic
// pathspecs, a space and a newline are each committed by exact name. Bystander
// files a.go and a.txt hold uncommitted changes and are not in the set, so a glob
// (`*.go`, `[abc].txt`) would take them if a pathspec were read as a pattern; they
// are still modified and not in the commit. Control: with --literal-pathspecs taken
// out of the commit call through the argv seam, a bystander is committed.
func TestGitCommitOddPaths(t *testing.T) {
	odd := []string{"-n", "--amend", "-m x", "a b.txt", "*.go", "[abc].txt", ":(top)x", ":!x", "nl\nname"}
	setup := func(t *testing.T) *cfx {
		root, ws := newRepo(t)
		writeRel(t, root, "a.go", "package a\n")
		gitIn(t, root, "add", "-A")
		gitIn(t, root, "commit", "-q", "-m", "a.go")
		fx := newCfxOn(t, root, ws)
		writeRel(t, root, "a.go", "package a // bystander\n")
		writeRel(t, root, "a.txt", "bystander\n")
		return fx
	}

	t.Run("each name is one literal", func(t *testing.T) {
		fx := setup(t)
		fx.record("odd\n", odd...)
		fx.mustCommit("odd names")
		var want []string
		for _, n := range odd {
			want = append(want, "A "+n)
		}
		slices.Sort(want)
		got := commitFiles(t, fx.root, "HEAD")
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("the commit holds %q, want %q", got, want)
		}
		if got := gitRead(t, fx.root, "status", "--porcelain"); got != " M a.go\n M a.txt\n" {
			t.Errorf("status after = %q, want only the two bystanders modified", got)
		}
	})

	// The control arms on a magic pathspec, not a glob: on git 2.48 a glob that also
	// names a real file by its literal name committed only that file, so a glob does not
	// show the flag matters. A file named ":(top)a.txt" read as magic is a.txt, the
	// tracked and modified bystander.
	t.Run("control: without literal pathspecs a bystander is taken", func(t *testing.T) {
		fx := setup(t)
		fx.record("odd\n", ":(top)a.txt")
		fx.seam.argv = func(sub string, args []string) []string {
			if sub == "commit" {
				return slices.DeleteFunc(args, func(a string) bool { return a == "--literal-pathspecs" })
			}
			return args
		}
		fx.commit("odd names") // the post-check refuses it; what matters is what git committed
		got := commitFiles(t, fx.root, "HEAD")
		if !slices.Contains(got, "M a.txt") {
			t.Errorf("control: the commit holds %v, want the bystander a.txt taken by the magic pathspec", got)
		}
	})

	t.Run("a name that is not UTF-8", func(t *testing.T) {
		fx := setup(t)
		name := "bad\xff.txt"
		if err := os.WriteFile(filepath.Join(fx.root, name), []byte("x\n"), 0o600); err != nil {
			skipTest(t, "this file system refuses a name that is not UTF-8: %v", err)
		}
		if err := os.Remove(filepath.Join(fx.root, name)); err != nil {
			t.Fatal(err)
		}
		fx.record("x\n", name)
		fx.mustCommit("bytes")
		if got := commitFiles(t, fx.root, "HEAD"); !slices.Equal(got, []string{"A " + name}) {
			t.Errorf("the commit holds %q, want the name by exact bytes", got)
		}
	})
}

// TestGitCommitRefusals (design test 7): each state that must refuse before any card
// leaves HEAD and the index bytes as they were, writes no index lock and never asks the
// approver. Control: a clean repository with a touched file commits.
func TestGitCommitRefusals(t *testing.T) {
	cases := []struct {
		name, want string
		setup      func(t *testing.T, fx *cfx)
	}{
		{"not a repository", "this workspace is not a git repository", func(t *testing.T, fx *cfx) {
			fx.tl.WS = newTestWorkspace(t)
		}},
		{"below the top level", "below the top level", func(t *testing.T, fx *cfx) {
			sub := filepath.Join(fx.root, "sub")
			if err := os.MkdirAll(sub, 0o755); err != nil {
				t.Fatal(err)
			}
			ws, err := workspace.Detect(sub)
			if err != nil {
				t.Fatal(err)
			}
			fx.tl.WS = ws
		}},
		{"detached HEAD", "HEAD is detached", func(t *testing.T, fx *cfx) {
			gitIn(t, fx.root, "checkout", "-q", "--detach")
		}},
		{"unborn HEAD", "has no commits yet", func(t *testing.T, fx *cfx) {
			gitIn(t, fx.root, "checkout", "-q", "--orphan", "fresh")
		}},
		{"merge in progress", "is in progress (MERGE_HEAD exists)", func(t *testing.T, fx *cfx) {
			writeRel(t, fx.root, ".git/MERGE_HEAD", fx.head()+"\n")
		}},
		{"cherry-pick in progress", "CHERRY_PICK_HEAD exists", func(t *testing.T, fx *cfx) {
			writeRel(t, fx.root, ".git/CHERRY_PICK_HEAD", fx.head()+"\n")
		}},
		{"rebase in progress", "rebase-merge exists", func(t *testing.T, fx *cfx) {
			if err := os.MkdirAll(filepath.Join(fx.root, ".git", "rebase-merge"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{"no identity", "git has no user.name and user.email", func(t *testing.T, fx *cfx) {
			gitIn(t, fx.root, "config", "--unset", "user.name")
			gitIn(t, fx.root, "config", "--unset", "user.email")
			gitIn(t, fx.root, "config", "user.useConfigOnly", "true")
		}},
		{"signing configured", "commit signing is configured", func(t *testing.T, fx *cfx) {
			gitIn(t, fx.root, "config", "commit.gpgsign", "true")
		}},
		{"nothing eligible", "every touched file is left out: a.txt (" + leftNoChange + ")", func(t *testing.T, fx *cfx) {
			gitIn(t, fx.root, "commit", "-q", "-a", "-m", "by hand")
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fx := newCfx(t)
			fx.apply(diffModify("a.txt", "one", "two"))
			c.setup(t, fx)
			before := fx.snap()
			fx.wantRefusal(fx.commit("m"), c.want)
			fx.assertUnchanged(before)
			if n := fx.ap.count(); n != 0 {
				t.Errorf("the approver was asked %d times for a refused call", n)
			}
		})
	}

	t.Run("an empty set", func(t *testing.T) {
		fx := newCfx(t)
		before := fx.snap()
		fx.wantRefusal(fx.commit("m"), "no files have been changed by approved patches in this session")
		fx.assertUnchanged(before)
	})

	t.Run("more than 200 files", func(t *testing.T) {
		fx := newCfx(t)
		// Begin refuses nothing but reads at most 200 paths at a time, so the files come in
		// batches of 67 to be clean in the set.
		for b := 0; b < 3; b++ {
			var names []string
			for i := 0; i < 67; i++ {
				names = append(names, fmt.Sprintf("bulk/f%03d.txt", b*67+i))
			}
			fx.record("x\n", names...)
		}
		before := fx.snap()
		fx.wantRefusal(fx.commit("m"), "201 files is more than the 200")
		fx.assertUnchanged(before)
	})

	t.Run("control: a clean repository commits", func(t *testing.T) {
		fx := newCfx(t)
		fx.apply(diffModify("a.txt", "one", "two"))
		fx.mustCommit("m")
	})
}

// addSubmodule makes a one-file repository, adds it as the submodule sub of root and
// commits that. The submodule is cloned from a local path, which git refuses unless the
// file protocol is allowed for that one call.
func addSubmodule(t *testing.T, root string) {
	t.Helper()
	src := t.TempDir()
	gitIn(t, src, "init", "-q")
	gitIn(t, src, "config", "user.name", "Test User")
	gitIn(t, src, "config", "user.email", "test@example.invalid")
	gitIn(t, src, "config", "commit.gpgsign", "false")
	writeRel(t, src, "f.txt", "sub\n")
	gitIn(t, src, "add", "-A")
	gitIn(t, src, "commit", "-q", "-m", "sub init")
	gitIn(t, root, "-c", "protocol.file.allow=always", "submodule", "add", "-q", src, "sub")
	gitIn(t, root, "commit", "-q", "-m", "add the submodule")
}

// TestGitCommitSubmodule (design test 7, the submodule rows): a path below a gitlink
// is not asked about by Begin (it is unknown), so it is left out, and the rest of the
// set commits; with only submodule paths the call is refused. No status call is made
// for the submodule path and every status call carries --ignore-submodules=all.
// Control: the top-level path commits.
func TestGitCommitSubmodule(t *testing.T) {
	fx := newCfx(t)
	addSubmodule(t, fx.root)
	fx.record("changed\n", "sub/f.txt")
	fx.apply(diffModify("a.txt", "one", "two"))
	fx.mustCommit("top level only")
	req := fx.request()
	if got := leftOf(req, "sub/f.txt"); got != leftUnknownBefore {
		t.Errorf("sub/f.txt left out as %q, want %q", got, leftUnknownBefore)
	}
	if got := commitFiles(t, fx.root, "HEAD"); !slices.Equal(got, []string{"M a.txt"}) {
		t.Errorf("the commit holds %v, want a.txt alone", got)
	}
	for _, c := range fx.log.all() {
		if subOf(c.Args) != "status" {
			continue
		}
		if !has(c.Args, "--ignore-submodules=all") {
			t.Errorf("a status call lacks --ignore-submodules=all")
		}
		if slices.Contains(c.Args, "sub/f.txt") {
			t.Errorf("a status call was made for the path inside the submodule")
		}
	}

	only := newCfx(t)
	addSubmodule(t, only.root)
	only.record("changed\n", "sub/f.txt")
	before := only.snap()
	only.wantRefusal(only.commit("m"), "every touched file is left out: sub/f.txt")
	only.assertUnchanged(before)
}

// TestGitCommitGitlinkPath (review 5a-2 S2, design 2.4 step 3 and 3.3 layer 3): the
// gitlink is the path itself, or an ancestor of it. (i) A path that is already a
// gitlink in the index when Begin runs is unknown with no status call for it, while a
// plain path in the same Begin gets one. (ii) A path that becomes a gitlink after it
// was recorded is left out of the offer as `is a submodule`, and one below a gitlink
// that appeared later as `inside a submodule`; the rest commits. Control: the plain
// path commits.
func TestGitCommitGitlinkPath(t *testing.T) {
	t.Run("a path that is a gitlink when Begin runs", func(t *testing.T) {
		fx := newCfx(t)
		oid := fx.head()
		gitIn(t, fx.root, "update-index", "--add", "--cacheinfo", "160000,"+oid+",gl")
		fx.record("x\n", "gl", "top.txt")
		if got := entryOf(t, fx.set, "gl").Before; got != baseUnknown {
			t.Errorf("Before of the gitlink path = %v, want unknown", got)
		}
		if got := entryOf(t, fx.set, "top.txt").Before; got != baseClean {
			t.Errorf("control: Before of top.txt = %v, want clean", got)
		}
		statuses := 0
		for _, c := range fx.log.all() {
			if subOf(c.Args) == "status" {
				statuses++
				if slices.Contains(c.Args, "gl") {
					t.Errorf("a status call was made for the gitlink path")
				}
			}
		}
		if statuses != 1 {
			t.Errorf("%d status calls, want 1 (for top.txt only)", statuses)
		}
	})

	t.Run("a path that becomes a gitlink, or sits below one, after it was recorded", func(t *testing.T) {
		fx := newCfx(t)
		fx.record("x\n", "s", "d/x.txt")
		fx.apply(diffModify("a.txt", "one", "two"))
		oid := fx.head()
		gitIn(t, fx.root, "update-index", "--add", "--cacheinfo", "160000,"+oid+",s")
		gitIn(t, fx.root, "update-index", "--add", "--cacheinfo", "160000,"+oid+",d")
		fx.mustCommit("m")
		req := fx.request()
		if got := leftOf(req, "s"); got != leftIsSubmodule {
			t.Errorf("s left out as %q, want %q", got, leftIsSubmodule)
		}
		if got := leftOf(req, "d/x.txt"); got != leftInSubmodule {
			t.Errorf("d/x.txt left out as %q, want %q", got, leftInSubmodule)
		}
		if got := filesOf(req); !slices.Equal(got, []string{"M a.txt"}) {
			t.Errorf("offered files = %v, want a.txt alone", got)
		}
	})
}

// TestGitCommitMessageRules (design test 9): the refusals and normalisations of
// design 4, with the exact expected text; every accepted message is then committed
// through the tool and the object git recorded holds, after its first blank line,
// exactly the normalised text plus the trailers (the equality the post-check relies
// on). A message that starts with -, --amend or # is committed verbatim. Control: a
// plain two-line message passes. A blank first line is not reachable after
// normalisation (leading blank lines are removed), so a whitespace-only message is the
// refusal that covers it.
func TestGitCommitMessageRules(t *testing.T) {
	longBody := "s\n\n" + strings.Repeat("y", 4100)
	lines101 := "s\n" + strings.Repeat("l\n", 100)
	refusals := []struct{ name, msg, want string }{
		{"control byte", "a\x01b", "control, format or line-separator character (U+0001)"},
		{"NUL", "a\x00b", "NUL"},
		{"bidi override", "a\u202eb", "(U+202E)"},
		{"line separator", "a\u2028b", "(U+2028)"},
		{"paragraph separator", "a\u2029b", "(U+2029)"},
		{"lone CR", "a\rb", "carriage return"},
		{"invalid UTF-8", "a\xffb", "UTF-8"},
		{"empty", "", "the message is empty"},
		{"whitespace only", " \n\t\n  ", "the message is empty"},
		{"subject of 101 runes", strings.Repeat("é", 101), "101 characters; at most 100"},
		{"body of 4097 bytes", longBody, "bytes; at most 4096"},
		{"101 lines", lines101, "101 lines; at most 100"},
		{"kirsch-session lower case", "s\n\nkirsch-session: x", "kirsch-session:"},
		{"Kirsch-Model", "s\nKirsch-Model: x", "kirsch-model:"},
		{"indented trailer", "s\n  KIRSCH-SESSION: x", "kirsch-session:"},
	}
	for _, c := range refusals {
		t.Run("refuses "+c.name, func(t *testing.T) {
			_, err := normaliseCommitMessage(c.msg)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("normaliseCommitMessage error = %v, want one holding %q", err, c.want)
			}
		})
	}

	accepted := []struct{ name, in, want string }{
		{"plain", "subject\n\nbody", "subject\n\nbody\n"},
		{"CRLF", "a\r\nb\r\n", "a\nb\n"},
		{"trailing spaces and tabs", "a  \nb\t\n", "a\nb\n"},
		{"leading and trailing blanks", "\n\n\nsubject\n\n\n", "subject\n"},
		{"a run of blank lines", "s\n\n\n\nbody\n", "s\n\nbody\n"},
		{"three blanks inside the body", "s\n\nb\n\n\n\nc", "s\n\nb\n\nc\n"},
		{"starts with a dash", "- fix the thing", "- fix the thing\n"},
		{"starts with --amend", "--amend", "--amend\n"},
		{"starts with a hash", "# heading\n\n# body", "# heading\n\n# body\n"},
		{"subject of exactly 100 runes", strings.Repeat("é", 100), strings.Repeat("é", 100) + "\n"},
		{"exactly 100 lines", "s\n" + strings.Repeat("l\n", 99), "s\n" + strings.Repeat("l\n", 99)},
	}
	fx := newCfx(t)
	cur := "one"
	for _, c := range accepted {
		t.Run("accepts "+c.name, func(t *testing.T) {
			got, err := normaliseCommitMessage(c.in)
			if err != nil || got != c.want {
				t.Fatalf("normaliseCommitMessage = %q, %v, want %q", got, err, c.want)
			}
			next := cur + "x"
			fx.t = t
			fx.apply(diffModify("a.txt", cur, next))
			cur = next
			fx.mustCommit(c.in)
			if body := commitBody(t, fx.root, "HEAD"); body != c.want+"\n"+wantTrailers {
				t.Errorf("git recorded %q, want the normalised text and the trailers %q", body, c.want+"\n"+wantTrailers)
			}
		})
	}

	t.Run("a refused message reaches the model as tool_input_invalid", func(t *testing.T) {
		fx := newCfx(t)
		fx.apply(diffModify("a.txt", "one", "two"))
		before := fx.snap()
		fx.wantRefusal(fx.commit("s\n\nKirsch-Model: forged"), "kirsch-model:")
		fx.assertUnchanged(before)
	})
}

// TestGitCommitTrailers (design test 10): the two trailers are the exact two lines in
// their own final paragraph, which `git interpret-trailers --parse` reads back; a model
// string holding a space, a newline or an escape is cleaned to "_"; a message that
// ends in a Co-authored-by line keeps it in the body while ours is the parsed trailer
// block; a session id outside [A-Za-z0-9_-]{1,64} is refused. Control: the object
// git recorded equals the message the approver was shown.
func TestGitCommitTrailers(t *testing.T) {
	fx := newCfx(t)
	fx.apply(diffModify("a.txt", "one", "two"))
	fx.ident = func() (string, string, bool) { return "sess-1", "end point\nx\x1b[31m/model", true }
	fx.mustCommit("subject\n\nbody\n\nCo-authored-by: A <a@example.invalid>")
	body := commitBody(t, fx.root, "HEAD")
	wantModel := "end_point_x__31m/model"
	want := "subject\n\nbody\n\nCo-authored-by: A <a@example.invalid>\n\nKirsch-Session: sess-1\nKirsch-Model: " + wantModel + "\n"
	if body != want {
		t.Errorf("recorded message = %q, want %q", body, want)
	}
	if got := fx.request().Commit.Message; got != body {
		t.Errorf("the approver was shown %q, git recorded %q", got, body)
	}
	msgFile := filepath.Join(t.TempDir(), "msg")
	if err := os.WriteFile(msgFile, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	parsed := gitRead(t, fx.root, "interpret-trailers", "--parse", msgFile)
	if parsed != "Kirsch-Session: sess-1\nKirsch-Model: "+wantModel+"\n" {
		t.Errorf("interpret-trailers --parse = %q, want only Kirsch's two lines", parsed)
	}

	for _, id := range []string{"has space", "semi;colon", strings.Repeat("a", 65), "new\nline"} {
		fx.apply(diffModify("a.txt", "two", "three"))
		fx.ident = func() (string, string, bool) { return id, "ep/m", true }
		before := fx.snap()
		fx.wantRefusal(fx.commit("m"), "the session id is not in the form Kirsch writes in a trailer")
		fx.assertUnchanged(before)
		gitIn(t, fx.root, "checkout", "-q", "--", "a.txt") // back to "two" for the next loop
	}
}

// TestGitCommitApprovalDenied (design test 11): the approver says no, says cancelled
// (the context is cancelled and the answer is a deny) and says "ask the user" (a
// decision that is not a plain allow) and says "session" (a grant, which a commit never
// has). Each is policy_denied with `commit rejected`;
// HEAD, the index bytes and the work tree are unchanged and no intent-to-add entry
// remains for the new file. Only DecisionAllow commits. Control: allow commits.
func TestGitCommitApprovalDenied(t *testing.T) {
	for _, c := range []struct {
		name     string
		decision policy.Decision
		cancel   bool
	}{
		{"deny", policy.DecisionDeny, false},
		{"cancelled during approval", policy.DecisionDeny, true},
		{"ask user is not an allow", policy.DecisionAskUser, false},
		// A commit is never granted for a session, so a session verdict reaching the tool
		// would mean something upstream broke that rule: it is refused, not committed.
		{"a session grant is not an allow", policy.DecisionSession, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			fx := newCfx(t)
			fx.apply(diffModify("a.txt", "one", "two"))
			fx.apply(diffCreate("new.txt", "new"))
			before := fx.snap()
			content, _ := os.ReadFile(filepath.Join(fx.root, "a.txt"))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			fx.ap.decision = c.decision
			if c.cancel {
				fx.ap.during = cancel
			}
			res := fx.commitCtx(ctx, "m")
			if res.OK || res.Error == nil || res.Error.Kind != KindPolicyDenied || res.Error.Message != "commit rejected" {
				t.Fatalf("result = %+v, want policy_denied `commit rejected`", res)
			}
			fx.assertUnchanged(before)
			if got, _ := os.ReadFile(filepath.Join(fx.root, "a.txt")); string(got) != string(content) {
				t.Errorf("a.txt changed")
			}
			if got := gitRead(t, fx.root, "ls-files", "--", "new.txt"); got != "" {
				t.Errorf("an intent-to-add entry remains: %q", got)
			}
		})
	}

	fx := newCfx(t)
	fx.apply(diffModify("a.txt", "one", "two"))
	fx.mustCommit("m")
}

// TestGitCommitStateChangesDuringApproval (design test 12): something changes while
// the card is open, and the second look refuses with `<what changed> while the
// approval was open` and no commit: a set file edited; HEAD moved by a plain commit;
// a set file staged and then edited again (staged and unstaged differ, so the offer
// differs); a merge started; a hook command, a filter and an include added; the branch
// switched to another one at the same commit (git switch, git checkout -b), where
// neither branch may have moved. (The note's "stages another file" cannot refuse: an
// unrelated staged file is not part of the offer, and the commit leaves it staged; it
// is the control.) The branch can also change after the second look, which only the
// post-check sees: before the commit (it lands on the new branch) or after it (it
// landed on the approved one), to a branch at the old head, at another commit, at the
// new commit, or to a detached HEAD. The result then says what HEAD names and that the
// call cannot confirm where its commit landed; it never says HEAD did not move, the set
// keeps its entry, and the test checks the approved branch's tip. Controls: no change
// commits; staging an unrelated file commits; a branch made but not switched to
// commits, on the approved branch, in both the second-look and the post-check forms.
func TestGitCommitStateChangesDuringApproval(t *testing.T) {
	cases := []struct {
		name, want string
		during     func(t *testing.T, fx *cfx)
	}{
		{"a set file is edited", "the file list changed (a.txt) while the approval was open", func(t *testing.T, fx *cfx) {
			writeRel(t, fx.root, "a.txt", "edited by the user\n")
		}},
		{"HEAD moves", "HEAD moved while the approval was open", func(t *testing.T, fx *cfx) {
			gitIn(t, fx.root, "commit", "-q", "--allow-empty", "-m", "someone else")
		}},
		{"a set file is staged and edited again", "the file list changed (a.txt) while the approval was open", func(t *testing.T, fx *cfx) {
			gitIn(t, fx.root, "add", "a.txt")
			writeRel(t, fx.root, "a.txt", "edited again\n")
		}},
		{"a merge starts", "is in progress (MERGE_HEAD exists) while the approval was open", func(t *testing.T, fx *cfx) {
			writeRel(t, fx.root, ".git/MERGE_HEAD", fx.head()+"\n")
		}},
		{"a hook command is added", "hook.x.command while the approval was open", func(t *testing.T, fx *cfx) {
			gitIn(t, fx.root, "config", "hook.x.command", "true")
		}},
		{"a clean filter is added", "filter.x.clean while the approval was open", func(t *testing.T, fx *cfx) {
			gitIn(t, fx.root, "config", "filter.x.clean", "cat")
		}},
		{"an include is added", "include.path while the approval was open", func(t *testing.T, fx *cfx) {
			gitIn(t, fx.root, "config", "include.path", "/nonexistent/included")
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fx := newCfx(t)
			fx.apply(diffModify("a.txt", "one", "two"))
			before := fx.head()
			fx.ap.during = func() { c.during(t, fx) }
			res := fx.commit("m")
			fx.wantRefusal(res, c.want)
			if fx.ap.count() != 1 {
				t.Errorf("the approver was asked %d times, want once", fx.ap.count())
			}
			if body := commitBody(t, fx.root, "HEAD"); strings.Contains(body, "Kirsch-Session") {
				t.Errorf("a commit with the trailers exists: the tool committed")
			}
			if fx.head() != before && c.name != "HEAD moves" {
				t.Errorf("HEAD moved")
			}
		})
	}

	t.Run("control: nothing changes", func(t *testing.T) {
		fx := newCfx(t)
		fx.apply(diffModify("a.txt", "one", "two"))
		fx.mustCommit("m")
	})

	t.Run("control: an unrelated file is staged", func(t *testing.T) {
		fx := newCfx(t)
		fx.apply(diffModify("a.txt", "one", "two"))
		fx.ap.during = func() {
			writeRel(t, fx.root, "other.txt", "staged meanwhile\n")
			gitIn(t, fx.root, "add", "other.txt")
		}
		fx.mustCommit("m")
		if got := commitFiles(t, fx.root, "HEAD"); !slices.Equal(got, []string{"M a.txt"}) {
			t.Errorf("the commit holds %v, want a.txt alone", got)
		}
		if got := strings.TrimSpace(gitRead(t, fx.root, "diff", "--cached", "--name-only")); got != "other.txt" {
			t.Errorf("the index holds %q, want other.txt still staged", got)
		}
	})

	// The branch is part of what the card showed (review 5a-3, C1). Each case leaves HEAD
	// at the same commit, so only the branch comparison can refuse it. Both branches and
	// the index must be as the switch left them.
	tip := func(t *testing.T, fx *cfx, branch string) string {
		t.Helper()
		return strings.TrimSpace(gitRead(t, fx.root, "rev-parse", "refs/heads/"+branch))
	}
	branchCases := []struct {
		name, target string
		switchTo     func(t *testing.T, fx *cfx)
	}{
		{"git switch to another branch at the same commit", "other", func(t *testing.T, fx *cfx) {
			gitIn(t, fx.root, "branch", "other")
			gitIn(t, fx.root, "switch", "-q", "other")
		}},
		{"git checkout -b a new branch", "newer", func(t *testing.T, fx *cfx) {
			gitIn(t, fx.root, "checkout", "-q", "-b", "newer")
		}},
	}
	for _, c := range branchCases {
		t.Run("the branch changes: "+c.name, func(t *testing.T) {
			fx := newCfx(t)
			fx.apply(diffModify("a.txt", "one", "two"))
			approved := fx.branch()
			var s state
			fx.ap.during = func() {
				c.switchTo(t, fx)
				s = fx.snap()
			}
			res := fx.commit("m")
			fx.wantRefusal(res, "the branch changed from "+approved+" to "+c.target+" while the approval was open")
			if fx.ap.count() != 1 {
				t.Errorf("the approver was asked %d times, want once", fx.ap.count())
			}
			fx.assertUnchanged(s)
			base := fx.head()
			if got := tip(t, fx, approved); got != base {
				t.Errorf("the approved branch moved to %s", shortOID(got))
			}
			if got := tip(t, fx, c.target); got != base {
				t.Errorf("the branch the user switched to moved to %s", shortOID(got))
			}
			if !hasEntry(fx.set, "a.txt") {
				t.Errorf("the set dropped a.txt although nothing was committed")
			}
		})
	}

	t.Run("control: a branch is made but not switched to", func(t *testing.T) {
		fx := newCfx(t)
		fx.apply(diffModify("a.txt", "one", "two"))
		approved := fx.branch()
		fx.ap.during = func() { gitIn(t, fx.root, "branch", "other") }
		fx.mustCommit("m")
		if got := fx.branch(); got != approved {
			t.Errorf("HEAD names %s, want %s", got, approved)
		}
		if got, want := tip(t, fx, approved), fx.head(); got != want {
			t.Errorf("the approved branch is at %s, want the new commit %s", shortOID(got), shortOID(want))
		}
		if got := tip(t, fx, "other"); got == fx.head() {
			t.Errorf("the other branch moved to the new commit")
		}
	})

	// The post-check reads the branch again, first: a switch after the second look is
	// something only it can see. The call cannot tell where its commit landed once HEAD
	// names another branch, so the result says only what was read, never that HEAD did not
	// move or that the commit is not this call's, and the set keeps its entry (review
	// 5a-3f, W-A). Each case says where the commit really is, and the test checks that
	// too: the approved branch must not have moved in a case that switched before the
	// commit, and must hold the commit in the cases that switched after it.
	lateCases := []struct {
		name string
		// stepName is the seam step the switch runs at: before-commit means the commit
		// lands on the new branch, after-commit means it landed on the approved one.
		stepName string
		// want is the part of the message after "git commit ran, but "; target is the
		// short name of the branch HEAD ends on ("" when detached).
		want, target string
		switchTo     func(t *testing.T, fx *cfx, head0 string)
		// onApproved is whether the commit is on the approved branch afterwards.
		onApproved bool
		// newFile makes the patch create b.txt instead of modifying a.txt. Only a new file
		// has an intent-to-add entry, so only then does the tool's rollback run a reset
		// after the commit (review 5a-3p, W2).
		newFile bool
		// entryGone is whether the index must no longer list the new file afterwards.
		entryGone bool
	}{
		{
			"before the commit, to a new branch at the same commit", "before-commit", "HEAD now names late and not the approved branch ", "late",
			func(t *testing.T, fx *cfx, head0 string) { gitIn(t, fx.root, "switch", "-q", "-c", "late") }, false, false, false,
		},
		{
			"after the commit, to a branch at the old head (case 1)", "after-commit", "HEAD now names old and not the approved branch ", "old",
			func(t *testing.T, fx *cfx, head0 string) {
				gitIn(t, fx.root, "branch", "old", head0)
				gitIn(t, fx.root, "switch", "-q", "old")
			}, true, false, false,
		},
		{
			"after the commit, to a branch at another commit (case 2)", "after-commit", "HEAD now names elsewhere and not the approved branch ", "elsewhere",
			func(t *testing.T, fx *cfx, head0 string) {
				gitIn(t, fx.root, "branch", "elsewhere", head0)
				gitIn(t, fx.root, "switch", "-q", "elsewhere")
				gitIn(t, fx.root, "commit", "-q", "--allow-empty", "-m", "elsewhere")
			}, true, false, false,
		},
		{
			"after the commit, to a new branch at the new commit (case 3)", "after-commit", "HEAD now names late and not the approved branch ", "late",
			func(t *testing.T, fx *cfx, head0 string) { gitIn(t, fx.root, "switch", "-q", "-c", "late") }, true, false, false,
		},
		{
			"after the commit, to a detached HEAD", "after-commit", "HEAD is now detached and not the approved branch ", "",
			func(t *testing.T, fx *cfx, head0 string) { gitIn(t, fx.root, "switch", "-q", "--detach") }, true, false, false,
		},
		// A new file carries an intent-to-add entry, so the rollback after the branch
		// change really runs `git reset -q -- b.txt` (review 5a-3p, W2).
		{
			"a new file, before the commit, to a new branch at the same commit", "before-commit", "HEAD now names late and not the approved branch ", "late",
			func(t *testing.T, fx *cfx, head0 string) { gitIn(t, fx.root, "switch", "-q", "-c", "late") }, false, true, false,
		},
		{
			"a new file, after the commit, to a branch at the old head (git switch)", "after-commit", "HEAD now names old and not the approved branch ", "old",
			func(t *testing.T, fx *cfx, head0 string) {
				gitIn(t, fx.root, "branch", "old", head0)
				gitIn(t, fx.root, "switch", "-q", "old")
			}, true, true, false,
		},
		{
			// Only the ref changes: the index still lists b.txt as committed, while the new
			// HEAD (the old head) has no such file, so the rollback reset is the one call that
			// changes the index here.
			"a new file, after the commit, the ref alone to a branch without it", "after-commit", "HEAD now names old and not the approved branch ", "old",
			func(t *testing.T, fx *cfx, head0 string) {
				gitIn(t, fx.root, "branch", "old", head0)
				gitIn(t, fx.root, "symbolic-ref", "HEAD", "refs/heads/old")
			}, true, true, true,
		},
	}
	for _, c := range lateCases {
		t.Run("the branch changes late: "+c.name, func(t *testing.T) {
			fx := newCfx(t)
			file := "a.txt"
			if c.newFile {
				file = "b.txt"
				fx.apply(diffCreate(file, "bee"))
			} else {
				fx.apply(diffModify(file, "one", "two"))
			}
			approved := fx.branch()
			head0 := fx.head()
			fx.seam.step = func(name string) error {
				if name == c.stepName {
					c.switchTo(t, fx, head0)
				}
				return nil
			}
			res := fx.commit("m")
			if res.OK || res.Error == nil || res.Error.Kind != KindInternal ||
				!strings.Contains(res.Error.Message, "git commit ran, but "+c.want+approved+",") {
				t.Fatalf("result = %+v, want an internal_error that says HEAD names %q and not %s", res.Error, c.target, approved)
			}
			for _, bad := range []string{"did not move", "is not the commit this call made", "no longer names"} {
				if strings.Contains(res.Error.Message, bad) {
					t.Errorf("the message says %q, which the call cannot know: %q", bad, res.Error.Message)
				}
			}
			if !hasEntry(fx.set, file) {
				t.Errorf("the set dropped %s although the call cannot say where the commit is", file)
			}
			// Where the commit really is: on the approved branch when the switch came after
			// it, and nowhere on it when the switch came before.
			tipOf := strings.TrimSpace(gitRead(t, fx.root, "rev-parse", "refs/heads/"+approved))
			if c.onApproved {
				if tipOf == head0 || strings.TrimSpace(gitRead(t, fx.root, "rev-parse", tipOf+"~1")) != head0 {
					t.Errorf("the approved branch is at %s, want the commit made on head0", shortOID(tipOf))
				}
				if body := commitBody(t, fx.root, "refs/heads/"+approved); !strings.Contains(body, "Kirsch-Session") {
					t.Errorf("the approved branch's commit is not the one the tool made")
				}
			} else if tipOf != head0 {
				t.Errorf("the approved branch moved to %s although the switch came before the commit", shortOID(tipOf))
			}
			if c.target != "" {
				if got := fx.branch(); got != c.target {
					t.Errorf("HEAD names %s, want %s", got, c.target)
				}
			}
			// The tool wrote nothing after the commit but the rollback of the intent-to-add
			// entries it made: the post-check's reads, and for a new file exactly one
			// `reset -q -- <the new file>` (a modified file has no such entry, so none).
			calls := fx.log.all()
			last := -1
			for i, call := range calls {
				if subOf(call.Args) == "commit" {
					last = i
				}
			}
			if last < 0 {
				t.Fatal("no commit call was recorded")
			}
			resets := 0
			for _, call := range calls[last+1:] {
				switch sub := subOf(call.Args); sub {
				case "rev-parse", "symbolic-ref":
				case "reset":
					resets++
					if !has(call.Args, "-q") || !has(call.Args, "--") || !has(call.Args, file) {
						t.Errorf("the rollback reset is %s, want reset -q -- %s", describeCall(&call), file)
					}
				default:
					t.Errorf("a %s call followed the commit", sub)
				}
			}
			wantResets := 0
			if c.newFile {
				wantResets = 1
			}
			if resets != wantResets {
				t.Errorf("%d reset calls followed the commit, want %d", resets, wantResets)
			}
			// After a switch of the ref alone the index still lists the new file as committed
			// while the new HEAD has none, so the rollback reset is what removes its entry.
			if c.entryGone {
				if got := gitRead(t, fx.root, "ls-files", "--", file); got != "" {
					t.Errorf("the index still lists %s after the rollback: %q", file, got)
				}
			}
		})
	}

	// When git itself failed and the branch changed too, the result keeps git's own error
	// (it may show that nothing was committed) and a cancelled turn still reads as a
	// cancel, and neither says that a commit landed (review 5a-3p, W1). The commit is made
	// to fail through the argv seam, and the branch is switched before it.
	failCommit := func(sub string, args []string) []string {
		if sub == "commit" {
			return append(commitFlags(), "commit", "--no-such-option-for-test")
		}
		return args
	}
	t.Run("git failed and the branch changed: git's error is in the message", func(t *testing.T) {
		fx := newCfx(t)
		fx.apply(diffCreate("b.txt", "bee"))
		approved, head0 := fx.branch(), fx.head()
		fx.seam.argv = failCommit
		fx.seam.step = func(name string) error {
			if name == "before-commit" {
				gitIn(t, fx.root, "switch", "-q", "-c", "late")
			}
			return nil
		}
		res := fx.commit("m")
		if res.OK || res.Error == nil || res.Error.Kind != KindInternal {
			t.Fatalf("result = %+v, want an internal_error", res.Error)
		}
		msg := res.Error.Message
		for _, want := range []string{
			"git commit failed (", "no-such-option-for-test",
			"HEAD now names late and not the approved branch " + approved + "; if it made a commit, this tool cannot confirm where it landed",
		} {
			if !strings.Contains(msg, want) {
				t.Errorf("the message %q does not hold %q", msg, want)
			}
		}
		if strings.Contains(msg, "git commit ran, but") {
			t.Errorf("the message says git commit ran, but git failed: %q", msg)
		}
		if got := strings.TrimSpace(gitRead(t, fx.root, "rev-parse", "refs/heads/"+approved)); got != head0 || fx.head() != head0 {
			t.Errorf("a branch moved although git failed")
		}
		if !hasEntry(fx.set, "b.txt") {
			t.Errorf("the set dropped b.txt although nothing was committed")
		}
		if got := gitRead(t, fx.root, "ls-files", "--", "b.txt"); got != "" {
			t.Errorf("the intent-to-add entry is still in the index: %q", got)
		}
	})

	t.Run("a cancelled turn and a branch change read as a cancel", func(t *testing.T) {
		fx := newCfx(t)
		fx.apply(diffCreate("b.txt", "bee"))
		approved, head0 := fx.branch(), fx.head()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		fx.seam.argv = failCommit
		fx.seam.step = func(name string) error {
			if name == "before-commit" {
				gitIn(t, fx.root, "switch", "-q", "-c", "late")
				cancel()
			}
			return nil
		}
		res := fx.commitCtx(ctx, "m")
		if res.OK || res.Error == nil || res.Error.Kind != KindCancelled {
			t.Fatalf("result = %+v, want cancelled", res.Error)
		}
		want := "cancelled during git commit, and HEAD now names late and not the approved branch " + approved + ", so this tool cannot say whether a commit was made or where"
		if !strings.Contains(res.Error.Message, want) {
			t.Errorf("the message %q does not hold %q", res.Error.Message, want)
		}
		if got := strings.TrimSpace(gitRead(t, fx.root, "rev-parse", "refs/heads/"+approved)); got != head0 {
			t.Errorf("the approved branch moved")
		}
		if !hasEntry(fx.set, "b.txt") {
			t.Errorf("the set dropped b.txt although nothing was committed")
		}
		reset := (*commitCall)(nil)
		for _, c := range fx.log.all() {
			if subOf(c.Args) == "reset" {
				c := c
				reset = &c
			}
		}
		if reset == nil || reset.CtxErr != nil {
			t.Errorf("the rollback reset = %s, want one that ran although the turn's context is done", describeCall(reset))
		}
	})

	t.Run("control: git failed and the branch did not change", func(t *testing.T) {
		fx := newCfx(t)
		fx.apply(diffCreate("b.txt", "bee"))
		fx.seam.argv = failCommit
		res := fx.commit("m")
		if res.OK || res.Error == nil || res.Error.Kind != KindInternal ||
			!strings.Contains(res.Error.Message, "git commit failed:") || strings.Contains(res.Error.Message, "HEAD now names") {
			t.Fatalf("result = %+v, want git's own failure with no word about the branch", res.Error)
		}
	})

	t.Run("control: the branch is not switched after the commit", func(t *testing.T) {
		fx := newCfx(t)
		fx.apply(diffModify("a.txt", "one", "two"))
		approved := fx.branch()
		head0 := fx.head()
		fx.seam.step = func(name string) error {
			if name == "after-commit" {
				gitIn(t, fx.root, "branch", "old", head0) // made, not switched to
			}
			return nil
		}
		fx.mustCommit("m")
		if got := fx.branch(); got != approved {
			t.Errorf("HEAD names %s, want %s", got, approved)
		}
		if hasEntry(fx.set, "a.txt") {
			t.Errorf("the set kept a.txt after a commit that was made")
		}
	})
}

// TestBranchNames (review 5a-3f, S-4): two refs are worded as their short names, and as
// the full refs when the short names are equal, so a message never says a name changed
// to itself. Control: different short names stay short.
func TestBranchNames(t *testing.T) {
	for _, c := range []struct{ a, b, wantA, wantB string }{
		{"refs/heads/main", "refs/heads/other", "main", "other"},
		{"main", "refs/heads/main", "main", "refs/heads/main"},
		{"refs/heads/main", "refs/heads/main", "refs/heads/main", "refs/heads/main"},
		{"refs/heads/main", "refs/remotes/main", "main", "refs/remotes/main"},
		{"refs/heads/main", "", "main", ""},
	} {
		if gotA, gotB := branchNames(c.a, c.b); gotA != c.wantA || gotB != c.wantB {
			t.Errorf("branchNames(%q, %q) = %q, %q; want %q, %q", c.a, c.b, gotA, gotB, c.wantA, c.wantB)
		}
	}
}

// TestGitCommitApprovalRequest (design test 13): the request carries OperationCommit,
// the exact final message with trailers, the branch, the files with statuses, the left-out
// files with reasons and the two fixed note lines; one request per call; and the message
// git records is byte-equal to the one in the request.
func TestGitCommitApprovalRequest(t *testing.T) {
	root, ws := newRepo(t)
	writeRel(t, root, "c.txt", "x\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "c")
	fx := newCfxOn(t, root, ws)
	writeRel(t, root, "c.txt", "user\n") // dirty before the patch
	fx.apply(diffModify("c.txt", "user", "patched"))
	fx.apply(diffModify("a.txt", "one", "two"))
	fx.apply(diffCreate("b.txt", "bee"))
	fx.mustCommit("subject\n\nbody")

	req := fx.request()
	if req.Operation != policy.OperationCommit || req.Commit == nil {
		t.Fatalf("request = operation %v, commit %v", req.Operation, req.Commit)
	}
	if req.Description != "commit 2 files to "+fx.branch() {
		t.Errorf("description = %q", req.Description)
	}
	if want := "subject\n\nbody\n\n" + wantTrailers; req.Commit.Message != want {
		t.Errorf("message = %q, want %q", req.Commit.Message, want)
	}
	if req.Commit.Branch != fx.branch() {
		t.Errorf("branch = %q, want %q", req.Commit.Branch, fx.branch())
	}
	if want := []CommitFile{{"a.txt", "M"}, {"b.txt", "A"}}; !slices.Equal(req.Commit.Files, want) {
		t.Errorf("files = %v, want %v", req.Commit.Files, want)
	}
	if want := []CommitLeftOut{{"c.txt", leftDirtyBefore}}; !slices.Equal(req.Commit.LeftOut, want) {
		t.Errorf("left out = %v, want %v", req.Commit.LeftOut, want)
	}
	if want := []string{"git hooks: not run", "signing: not configured"}; !slices.Equal(req.Commit.Notes, want) {
		t.Errorf("notes = %v, want %v", req.Commit.Notes, want)
	}
	if body := commitBody(t, root, "HEAD"); body != req.Commit.Message {
		t.Errorf("git recorded %q, the request showed %q", body, req.Commit.Message)
	}
}

// TestGitCommitApprovalDescriptionSingular (m8-d9 review 5b S4): a request for one
// file reads "commit 1 file to <branch>", not "1 files". The plural row is
// TestGitCommitApprovalRequest's.
func TestGitCommitApprovalDescriptionSingular(t *testing.T) {
	root, ws := newRepo(t)
	fx := newCfxOn(t, root, ws)
	fx.apply(diffModify("a.txt", "one", "two"))
	fx.mustCommit("subject")
	if got, want := fx.request().Description, "commit 1 file to "+fx.branch(); got != want {
		t.Errorf("description = %q, want %q", got, want)
	}
}

// TestGitCommitPostCheck (design test 15): the commit counts as made only when it has
// exactly one parent, head0, the approved message and the approved file list.
// (a) a seam makes the commit hold an extra file: internal_error with the short hash and
// the difference, no git write after the commit, and the set keeps its entries; (b) the
// user's own commit of the same file lands first, so HEAD is a commit on head0 with a
// message that is not the approved one: not treated as made, set kept; (c) two commits by
// another process land first, so HEAD's parent is not head0: not treated as made.
// Control: the normal case succeeds and the set drops the files.
func TestGitCommitPostCheck(t *testing.T) {
	t.Run("an extra file in the commit", func(t *testing.T) {
		fx := newCfx(t)
		writeRel(t, fx.root, "extra.txt", "x\n")
		gitIn(t, fx.root, "add", "-A")
		gitIn(t, fx.root, "commit", "-q", "-m", "extra")
		writeRel(t, fx.root, "extra.txt", "user edit\n")
		fx.apply(diffModify("a.txt", "one", "two"))
		fx.seam.argv = func(sub string, args []string) []string {
			if sub == "commit" {
				return append(args, "extra.txt")
			}
			return args
		}
		res := fx.commit("m")
		head := fx.head()
		if res.OK || res.Error == nil || res.Error.Kind != KindInternal ||
			!strings.Contains(res.Error.Message, "a commit "+head[:12]+" exists on HEAD") ||
			!strings.Contains(res.Error.Message, "unapproved file extra.txt is in it") {
			t.Fatalf("result = %+v, want an internal_error naming the short hash and the extra file", res.Error)
		}
		if !hasEntry(fx.set, "a.txt") {
			t.Errorf("the set dropped a.txt although the commit was not the approved one")
		}
		subs := fx.log.subs()
		for i := len(subs) - 1; i >= 0 && subs[i] != "commit"; i-- {
			if subs[i] != "rev-parse" && subs[i] != "symbolic-ref" && subs[i] != "cat-file" && subs[i] != "diff-tree" {
				t.Errorf("a %s call followed the commit: the tool made a further write", subs[i])
			}
		}
	})

	t.Run("a commit of the user lands first", func(t *testing.T) {
		fx := newCfx(t)
		fx.apply(diffModify("a.txt", "one", "two"))
		head0 := fx.head()
		fx.seam.step = func(name string) error {
			if name == "before-commit" {
				gitIn(t, fx.root, "commit", "-q", "-m", "user", "--", "a.txt")
			}
			return nil
		}
		res := fx.commit("m")
		if res.OK || res.Error == nil || res.Error.Kind != KindInternal ||
			!strings.Contains(res.Error.Message, "is not the commit this call made") ||
			!strings.Contains(res.Error.Message, "its message differs from the approved one") {
			t.Fatalf("result = %+v, want an internal_error saying the commit is not the one made", res.Error)
		}
		if got := strings.TrimSpace(gitRead(t, fx.root, "rev-parse", "HEAD~1")); got != head0 {
			t.Errorf("HEAD~1 is not head0: the user's commit is not what the test arranged")
		}
		if !hasEntry(fx.set, "a.txt") {
			t.Errorf("the set dropped a.txt")
		}
	})

	t.Run("two commits of another process land first", func(t *testing.T) {
		fx := newCfx(t)
		fx.apply(diffModify("a.txt", "one", "two"))
		fx.seam.step = func(name string) error {
			if name == "before-commit" {
				gitIn(t, fx.root, "commit", "-q", "-m", "u1", "--", "a.txt")
				gitIn(t, fx.root, "commit", "-q", "--allow-empty", "-m", "u2")
			}
			return nil
		}
		res := fx.commit("m")
		if res.OK || res.Error == nil || res.Error.Kind != KindInternal ||
			!strings.Contains(res.Error.Message, "is not directly on the commit HEAD was at when the card was shown") {
			t.Fatalf("result = %+v, want a parent difference", res.Error)
		}
		if !hasEntry(fx.set, "a.txt") {
			t.Errorf("the set dropped a.txt")
		}
	})

	t.Run("control: the normal case", func(t *testing.T) {
		fx := newCfx(t)
		fx.apply(diffModify("a.txt", "one", "two"))
		fx.mustCommit("m")
		if hasEntry(fx.set, "a.txt") {
			t.Errorf("the set kept a.txt after a commit that was made")
		}
	})
}

// TestGitCommitCancelledAfterCommit (design test 16): a cancel that lands after git
// committed leaves a commit that is the approved one, so the result is success and the
// set drops the files; the post-check read of HEAD ran on a context the cancel did not
// stop (the record seam sees it run with the turn's context done). Control: a cancel
// at before-commit makes no commit, the result is cancelled, the set is intact and the
// rollback `reset` of the intent-to-add entry runs although the turn's context is done.
func TestGitCommitCancelledAfterCommit(t *testing.T) {
	t.Run("cancel after the commit", func(t *testing.T) {
		fx := newCfx(t)
		fx.apply(diffModify("a.txt", "one", "two"))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		fx.seam.step = func(name string) error {
			if name == "after-commit" {
				cancel()
			}
			return nil
		}
		raw, _ := json.Marshal(commitInput{Message: "m"})
		res := fx.tl.Invoke(ctx, raw)
		if !res.OK {
			t.Fatalf("result = %+v, want success: the commit was made", res.Error)
		}
		if ctx.Err() == nil {
			t.Fatal("the turn's context was not cancelled")
		}
		if hasEntry(fx.set, "a.txt") {
			t.Errorf("the set kept a.txt after a commit that was made")
		}
		var post *commitCall
		calls := fx.log.all()
		for i := len(calls) - 1; i >= 0; i-- {
			if subOf(calls[i].Args) == "rev-parse" && has(calls[i].Args, "HEAD") && !has(calls[i].Args, "--verify") {
				post = &calls[i]
				break
			}
		}
		if post == nil || post.CtxErr != nil {
			t.Errorf("the post-check read of HEAD = %s, want one that ran with a live context", describeCall(post))
		}
		if got := commitFiles(t, fx.root, "HEAD"); !slices.Equal(got, []string{"M a.txt"}) {
			t.Errorf("the commit holds %v", got)
		}
	})

	t.Run("control: cancel before the commit", func(t *testing.T) {
		fx := newCfx(t)
		fx.apply(diffCreate("b.txt", "bee"))
		before := fx.snap()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		fx.seam.step = func(name string) error {
			if name == "before-commit" {
				cancel()
			}
			return nil
		}
		raw, _ := json.Marshal(commitInput{Message: "m"})
		res := fx.tl.Invoke(ctx, raw)
		if res.OK || res.Error == nil || res.Error.Kind != KindCancelled {
			t.Fatalf("result = %+v, want cancelled", res)
		}
		// The rollback rewrites the index, so its stat data may differ: compare what it
		// lists, not its bytes.
		if got := fx.head(); got != before.head {
			t.Errorf("HEAD moved")
		}
		if got := gitRead(t, fx.root, "ls-files", "--stage"); strings.Contains(got, "b.txt") {
			t.Errorf("the index lists b.txt after the cancelled call")
		}
		if !hasEntry(fx.set, "b.txt") {
			t.Errorf("the set lost b.txt")
		}
		var reset *commitCall
		for _, c := range fx.log.all() {
			if subOf(c.Args) == "reset" {
				c := c
				reset = &c
			}
		}
		if reset == nil || reset.CtxErr != nil {
			t.Errorf("the rollback reset = %s, want one that ran although the turn's context is done", describeCall(reset))
		}
		if got := gitRead(t, fx.root, "ls-files", "--", "b.txt"); got != "" {
			t.Errorf("the intent-to-add entry is still in the index: %q", got)
		}
	})
}

// TestGitCommitIsNotRepeatable (design test 17): a second call right after a success
// has nothing to commit; after a new patch it is offered again; no argument of any
// call is --amend.
func TestGitCommitIsNotRepeatable(t *testing.T) {
	fx := newCfx(t)
	fx.apply(diffModify("a.txt", "one", "two"))
	fx.mustCommit("first")
	head := fx.head()
	fx.wantRefusal(fx.commit("again"), "no files have been changed by approved patches in this session")
	if fx.head() != head {
		t.Errorf("a repeated call moved HEAD")
	}
	fx.apply(diffModify("a.txt", "two", "three"))
	fx.mustCommit("second")
	if fx.head() == head {
		t.Errorf("the second commit did not land")
	}
	for _, c := range fx.log.all() {
		if has(c.Args, "--amend") {
			t.Errorf("a call carried --amend")
		}
	}
}

// TestGitCommitRollback (design test 21): with a new untracked file, a failure after
// the intent-to-add (the before-commit step fails) leaves the index as it was (the entry
// is gone), HEAD unmoved and the file still offered. Then the argv seam makes the
// rollback `reset` fail: the result is internal_error naming the path and the exact
// `git reset -q --` command, the set keeps the path, and the next call leaves it out as
// `already has an intent-to-add entry`. Controls: with the rollback taken out through the
// argv seam the entry remains in the index (the test could fail). A failed add is rolled
// back too: one the output seam makes fail after git wrote the entry, with and without a
// cancel of the turn, leaves no entry; one that wrote nothing resets harmlessly.
func TestGitCommitRollback(t *testing.T) {
	stage := func(t *testing.T, fx *cfx) string {
		return gitRead(t, fx.root, "ls-files", "--stage")
	}

	t.Run("a failure after the add is rolled back", func(t *testing.T) {
		fx := newCfx(t)
		fx.apply(diffCreate("b.txt", "bee"))
		beforeStage, head := stage(t, fx), fx.head()
		fail := true
		fx.seam.step = func(name string) error {
			if name == "before-commit" && fail {
				return fmt.Errorf("step failed on purpose")
			}
			return nil
		}
		res := fx.commit("m")
		if res.OK || res.Error == nil || res.Error.Kind != KindInternal {
			t.Fatalf("result = %+v, want an internal_error", res)
		}
		if got := stage(t, fx); got != beforeStage {
			t.Errorf("the index listing changed:\n%s\nwas\n%s", got, beforeStage)
		}
		if fx.head() != head {
			t.Errorf("HEAD moved")
		}
		fail = false
		fx.mustCommit("m") // the set still offers the file
		if got := commitFiles(t, fx.root, "HEAD"); !slices.Equal(got, []string{"A b.txt"}) {
			t.Errorf("the retry committed %v", got)
		}
	})

	t.Run("a rollback that fails is reported", func(t *testing.T) {
		fx := newCfx(t)
		fx.apply(diffCreate("b.txt", "bee"))
		fx.seam.step = func(name string) error {
			if name == "before-commit" {
				return fmt.Errorf("step failed on purpose")
			}
			return nil
		}
		fx.seam.argv = func(sub string, args []string) []string {
			if sub == "reset" {
				return append(commitFlags(), "reset", "--no-such-option-for-test")
			}
			return args
		}
		res := fx.commit("m")
		if res.OK || res.Error == nil || res.Error.Kind != KindInternal ||
			!strings.Contains(res.Error.Message, "still carry an intent-to-add entry") ||
			!strings.Contains(res.Error.Message, "git reset -q -- 'b.txt'") {
			t.Fatalf("result = %+v, want the paths and the command that clears them", res.Error)
		}
		if !hasEntry(fx.set, "b.txt") {
			t.Errorf("the set dropped b.txt")
		}
		fx.seam.step, fx.seam.argv = nil, nil
		fx.wantRefusal(fx.commit("m"), "b.txt ("+leftIntentToAdd+")")
	})

	t.Run("control: with the rollback taken out the entry remains", func(t *testing.T) {
		fx := newCfx(t)
		fx.apply(diffCreate("b.txt", "bee"))
		fx.seam.step = func(name string) error {
			if name == "before-commit" {
				return fmt.Errorf("step failed on purpose")
			}
			return nil
		}
		fx.seam.argv = func(sub string, args []string) []string {
			if sub == "reset" {
				return append(commitFlags(), "status", "--short") // a harmless call instead
			}
			return args
		}
		fx.commit("m")
		if got := gitRead(t, fx.root, "ls-files", "--", "b.txt"); got != "b.txt\n" {
			t.Errorf("control: the entry is not in the index (%q), so the rollback test could not fail", got)
		}
	})

	// A failed add is rolled back too (review 5a-3, W1): git may have written entries
	// before the failure. The output seam stands for it: it rewrites the add's output to
	// one over the cap after git ran, so the tool sees a failure while the index holds
	// the entry; the cancel variant also cancels the turn's context from there.
	hugeAddOutput := func(sub, out string) string {
		if sub == "add" {
			return strings.Repeat("x", commitOutCap+1)
		}
		return out
	}
	resetRan := func(fx *cfx) *commitCall {
		var reset *commitCall
		for _, c := range fx.log.all() {
			if subOf(c.Args) == "reset" {
				c := c
				reset = &c
			}
		}
		return reset
	}

	t.Run("an add that failed after git wrote the entry is rolled back", func(t *testing.T) {
		fx := newCfx(t)
		fx.apply(diffCreate("b.txt", "bee"))
		head := fx.head()
		fx.seam.output = hugeAddOutput
		res := fx.commit("m")
		if res.OK || res.Error == nil || res.Error.Kind != KindInternal {
			t.Fatalf("result = %+v, want an internal_error", res)
		}
		if resetRan(fx) == nil {
			t.Errorf("no reset ran after the failed add")
		}
		if got := gitRead(t, fx.root, "ls-files", "--", "b.txt"); got != "" {
			t.Errorf("the intent-to-add entry is still in the index: %q", got)
		}
		if fx.head() != head {
			t.Errorf("HEAD moved")
		}
		if !hasEntry(fx.set, "b.txt") {
			t.Errorf("the set lost b.txt")
		}
	})

	t.Run("an add cancelled after git wrote the entry is rolled back", func(t *testing.T) {
		fx := newCfx(t)
		fx.apply(diffCreate("b.txt", "bee"))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		fx.seam.output = func(sub, out string) string {
			if sub == "add" {
				cancel()
			}
			return hugeAddOutput(sub, out)
		}
		res := fx.commitCtx(ctx, "m")
		if res.OK || res.Error == nil || res.Error.Kind != KindCancelled {
			t.Fatalf("result = %+v, want cancelled", res)
		}
		reset := resetRan(fx)
		if reset == nil || reset.CtxErr != nil {
			t.Errorf("the rollback reset = %s, want one that ran although the turn's context is done", describeCall(reset))
		}
		if got := gitRead(t, fx.root, "ls-files", "--", "b.txt"); got != "" {
			t.Errorf("the intent-to-add entry is still in the index: %q", got)
		}
	})

	t.Run("control: with the rollback taken out the entry of a failed add remains", func(t *testing.T) {
		fx := newCfx(t)
		fx.apply(diffCreate("b.txt", "bee"))
		fx.seam.output = hugeAddOutput
		fx.seam.argv = func(sub string, args []string) []string {
			if sub == "reset" {
				return append(commitFlags(), "status", "--short") // a harmless call instead
			}
			return args
		}
		fx.commit("m")
		if got := gitRead(t, fx.root, "ls-files", "--", "b.txt"); got != "b.txt\n" {
			t.Errorf("control: the entry is not in the index (%q), so the add rollback test could not fail", got)
		}
	})

	t.Run("a failure of the add that changed nothing rolls back harmlessly", func(t *testing.T) {
		fx := newCfx(t)
		fx.apply(diffCreate("b.txt", "bee"))
		beforeStage, head := stage(t, fx), fx.head()
		fx.seam.argv = func(sub string, args []string) []string {
			if sub == "add" {
				return append(commitFlags(), "add", "--no-such-option-for-test")
			}
			return args
		}
		res := fx.commit("m")
		if res.OK || res.Error == nil || res.Error.Kind != KindInternal {
			t.Fatalf("result = %+v", res)
		}
		if resetRan(fx) == nil {
			t.Errorf("no reset ran after the failed add")
		}
		if strings.Contains(res.Error.Message, "still carry an intent-to-add entry") {
			t.Errorf("the rollback of an add that wrote nothing failed")
		}
		// The reset may rewrite the index file, so compare what it lists, not its bytes.
		if got := stage(t, fx); got != beforeStage || fx.head() != head {
			t.Errorf("the index listing or HEAD changed")
		}
	})
}

// TestGitCommitConfigRefusals (design test 22, the tool half): each configuration that
// could run code or sign refuses before any card, with HEAD and the index bytes
// unchanged, no index lock, no marker written and the approver never asked. The keys
// m8-d5's checkFilters refuses are among them. The .gitattributes case: a tracked
// attribute assigning a configured filter makes the tool refuse and a patch's Begin
// makes no status call, so the marker is never written. Controls: (i) a plain `git
// status` with the filter configured does write the marker; (ii) an attribute naming an
// unconfigured filter commits; (iii) filter.x.required alone, hook.x.enabled alone and
// commit.gpgsign=false or unset commit.
func TestGitCommitConfigRefusals(t *testing.T) {
	rows := []struct{ key, value, want string }{
		{"hook.x.command", "", "hook.x.command"},
		{"filter.x.clean", "", "filter.x.clean"},
		{"filter.x.process", "", "filter.x.process"},
		{"filter.x.smudge", "", "filter.x.smudge"},
		{"include.path", "/nonexistent/included", "include.path"},
		{"includeIf.gitdir:/x/.path", "/nonexistent/included", "includeif.gitdir:/x/.path"},
		{"extensions.partialclone", "origin", "extensions.partialclone"},
		{"remote.origin.promisor", "true", "remote.origin.promisor"},
		{"filter.lfs.smudge", "", "filter.lfs.smudge"},
		{"filter.lfs.process", "", "filter.lfs.process"},
		{"commit.gpgsign", "true", "commit signing is configured"},
		{"commit.gpgsign", "maybe", "commit signing is configured"},
	}
	for _, r := range rows {
		t.Run("refuses "+r.key+"="+r.value, func(t *testing.T) {
			fx := newCfx(t)
			fx.apply(diffModify("a.txt", "one", "two"))
			script, marker := markerScript(t, "cat")
			value := r.value
			if value == "" {
				value = script
			}
			gitIn(t, fx.root, "config", r.key, value)
			before := fx.snap()
			fx.wantRefusal(fx.commit("m"), r.want)
			fx.assertUnchanged(before)
			if fx.ap.count() != 0 {
				t.Errorf("the approver was asked for a refused call")
			}
			if exists(marker) {
				t.Errorf("a marker was written: code ran")
			}
		})
	}

	t.Run("a config read that fails refuses", func(t *testing.T) {
		fx := newCfx(t)
		fx.apply(diffModify("a.txt", "one", "two"))
		fx.seam.argv = func(sub string, args []string) []string {
			if sub == "config" {
				return append(commitFlags(), "config", "--no-such-option-for-test")
			}
			return args
		}
		before := fx.snap()
		fx.wantRefusal(fx.commit("m"), "could not read the git configuration")
		fx.assertUnchanged(before)
	})

	t.Run("a .gitattributes filter", func(t *testing.T) {
		root, ws := newRepo(t)
		script, marker := markerScript(t, "cat")
		// The attribute is committed before the filter is configured, so no git call of
		// the setup runs it and the index still holds a.txt with its old stat data.
		writeRel(t, root, ".gitattributes", "*.txt filter=x\n")
		gitIn(t, root, "add", ".gitattributes")
		gitIn(t, root, "commit", "-q", "-m", "attributes")
		armFilter(t, root, script)
		gitIn(t, root, "status", "--porcelain") // control (i)
		if !ranAndReset(t, marker) {
			t.Fatalf("control (i): a plain git status did not run the clean filter, so it is not armed")
		}
		fx := newCfxOn(t, root, ws)
		fx.apply(diffModify("a.txt", "one", "two")) // Begin with the filter configured
		if got := entryOf(t, fx.set, "a.txt").Before; got != baseUnknown {
			t.Errorf("Before = %v, want unknown: Begin must not ask git with a filter configured", got)
		}
		for _, s := range fx.log.subs() {
			if s == "status" {
				t.Errorf("Begin made a status call with a filter configured")
			}
		}
		before := fx.snap()
		fx.wantRefusal(fx.commit("m"), "filter.x.clean")
		fx.assertUnchanged(before)
		if exists(marker) {
			t.Errorf("the tool ran the filter: the marker exists")
		}
	})

	t.Run("control (ii): an attribute naming an unconfigured filter commits", func(t *testing.T) {
		fx := newCfx(t)
		writeRel(t, fx.root, ".gitattributes", "*.txt filter=y\n")
		gitIn(t, fx.root, "add", ".gitattributes")
		gitIn(t, fx.root, "commit", "-q", "-m", "attributes")
		fx.apply(diffModify("a.txt", "one", "two"))
		fx.mustCommit("m")
	})

	for _, c := range []struct{ name, key, value string }{
		{"filter.x.required alone", "filter.x.required", "true"},
		{"hook.x.enabled alone", "hook.x.enabled", "false"},
		{"commit.gpgsign=false", "commit.gpgsign", "false"},
		{"commit.gpgsign unset", "", ""},
	} {
		t.Run("control (iii): "+c.name, func(t *testing.T) {
			fx := newCfx(t)
			fx.apply(diffModify("a.txt", "one", "two"))
			if c.key == "" {
				gitIn(t, fx.root, "config", "--unset", "commit.gpgsign")
			} else {
				gitIn(t, fx.root, "config", c.key, c.value)
			}
			fx.mustCommit("m")
		})
	}

	t.Run("a submodule's own filter never runs", func(t *testing.T) {
		fx := newCfx(t)
		addSubmodule(t, fx.root)
		script, marker := markerScript(t, "cat")
		subDir := filepath.Join(fx.root, "sub")
		gitIn(t, subDir, "config", "filter.x.clean", script)
		writeRel(t, fx.root, "sub/.gitattributes", "*.txt filter=x\n")
		fx.record("changed\n", "sub/f.txt")
		before := fx.snap()
		fx.wantRefusal(fx.commit("m"), "every touched file is left out: sub/f.txt")
		fx.assertUnchanged(before)
		if exists(marker) {
			t.Errorf("the submodule's filter ran: the marker exists")
		}
		for _, c := range fx.log.all() {
			if subOf(c.Args) == "status" && !has(c.Args, "--ignore-submodules=all") {
				t.Errorf("a status call lacks --ignore-submodules=all")
			}
		}
	})
}

// TestGitCommitIgnoredFile (design test 23): .gitignore holds *.log; a patch creates
// x.log and ok.txt. ok.txt commits; x.log is not committed and the result says `no
// change to commit (unchanged or ignored)`; HEAD's tree does not hold it. Control:
// without the ignore rule x.log commits.
func TestGitCommitIgnoredFile(t *testing.T) {
	fx := newCfx(t)
	writeRel(t, fx.root, ".gitignore", "*.log\n")
	gitIn(t, fx.root, "add", ".gitignore")
	gitIn(t, fx.root, "commit", "-q", "-m", "ignore")
	fx.apply(diffCreate("x.log", "log"))
	fx.apply(diffCreate("ok.txt", "ok"))
	res := fx.mustCommit("m")
	if got := commitFiles(t, fx.root, "HEAD"); !slices.Equal(got, []string{"A ok.txt"}) {
		t.Errorf("the commit holds %v, want ok.txt alone", got)
	}
	if want := "  x.log: " + leftNoChange + "\n"; !strings.Contains(res.Content, want) {
		t.Errorf("result lacks %q:\n%s", want, res.Content)
	}
	if got := gitRead(t, fx.root, "ls-tree", "-r", "--name-only", "HEAD"); strings.Contains(got, "x.log") {
		t.Errorf("x.log is in HEAD's tree")
	}

	control := newCfx(t)
	control.apply(diffCreate("x.log", "log"))
	control.mustCommit("m")
	if got := commitFiles(t, control.root, "HEAD"); !slices.Equal(got, []string{"A x.log"}) {
		t.Errorf("control: the commit holds %v, want x.log", got)
	}
}

// caseInsensitive reports whether the file system of dir treats names that differ only
// in case as one file.
func caseInsensitive(t *testing.T, dir string) bool {
	t.Helper()
	writeRel(t, dir, "CaseProbe.tmp", "x")
	_, err := os.Lstat(filepath.Join(dir, "caseprobe.tmp"))
	if rmErr := os.Remove(filepath.Join(dir, "CaseProbe.tmp")); rmErr != nil {
		t.Fatal(rmErr)
	}
	return err == nil
}

// TestGitCommitNameCollisions (design test 24): two set entries whose names share a
// pathkey.Key are both left out and the rest commits; on a case-insensitive disk a
// patch to A.go where git tracks a.go is left out (as `git lists it as a.go`, or as
// "no change" where git prints nothing for A.go, as git 2.48.0 does) and a.go is
// not swapped in. The two
// disk-specific halves skip on the other kind of disk (and fail under
// KIRSCH_TEST_NO_SKIP=1). Controls: an ordinary rename of old.md to new.md commits, and
// a patch to a.go where git tracks a.go commits.
func TestGitCommitNameCollisions(t *testing.T) {
	t.Run("two files that differ only in case", func(t *testing.T) {
		fx := newCfx(t)
		if caseInsensitive(t, fx.root) {
			skipTest(t, "this disk is case-insensitive, so A.go and a.go cannot both exist")
		}
		fx.record("x\n", "A.go", "a.go", "ok.txt")
		fx.mustCommit("m")
		req := fx.request()
		for _, p := range []string{"A.go", "a.go"} {
			if got := leftOf(req, p); !strings.HasPrefix(got, "shares a name with ") {
				t.Errorf("%s left out as %q, want a name collision", p, got)
			}
		}
		if got := commitFiles(t, fx.root, "HEAD"); !slices.Equal(got, []string{"A ok.txt"}) {
			t.Errorf("the commit holds %v, want ok.txt alone", got)
		}
	})

	t.Run("a case-only rename on a case-insensitive disk", func(t *testing.T) {
		fx := newCfx(t)
		if !caseInsensitive(t, fx.root) {
			skipTest(t, "this disk is case-sensitive")
		}
		writeRel(t, fx.root, "Readme.md", "x\n")
		gitIn(t, fx.root, "add", "-A")
		gitIn(t, fx.root, "commit", "-q", "-m", "readme")
		// The content differs from what git holds, so the file is a change and not clean.
		fx.record("y\n", "Readme.md", "README.md")
		fx.record("x\n", "ok.txt")
		fx.mustCommit("m")
		req := fx.request()
		for _, p := range []string{"Readme.md", "README.md"} {
			if got := leftOf(req, p); !strings.HasPrefix(got, "shares a name with ") {
				t.Errorf("%s left out as %q, want a name collision", p, got)
			}
		}
	})

	t.Run("a patch to A.go where git tracks a.go on a case-insensitive disk", func(t *testing.T) {
		fx := newCfx(t)
		if !caseInsensitive(t, fx.root) {
			skipTest(t, "this disk is case-sensitive")
		}
		writeRel(t, fx.root, "a.go", "x\n")
		gitIn(t, fx.root, "add", "-A")
		gitIn(t, fx.root, "commit", "-q", "-m", "a.go")
		fx.record("y\n", "A.go")
		fx.record("y\n", "ok.txt")
		fx.mustCommit("m")
		// Observed on macOS with git 2.48.0: `git status -- A.go` (literal pathspecs) prints
		// nothing for the tracked a.go, so the reason is "no change to commit" and the
		// `git lists it as a.go` wording of design 3.3 is not reached here. Both leave the
		// path out; the property under test is that a.go is never swapped in for A.go.
		got := leftOf(fx.request(), "A.go")
		if got != "git lists it as a.go" && got != leftNoChange {
			t.Errorf("A.go left out as %q, want `git lists it as a.go` or %q", got, leftNoChange)
		}
		t.Logf("observed: A.go is left out as %q", got)
		if files := commitFiles(t, fx.root, "HEAD"); !slices.Equal(files, []string{"A ok.txt"}) {
			t.Errorf("the commit holds %v, want ok.txt alone (a.go not swapped in)", files)
		}
		if st := gitRead(t, fx.root, "status", "--porcelain"); st != " M a.go\n" {
			t.Errorf("status after = %q, want a.go still modified", st)
		}
	})

	t.Run("control: an ordinary rename commits", func(t *testing.T) {
		root, ws := newRepo(t)
		writeRel(t, root, "old.md", "x\n")
		gitIn(t, root, "add", "-A")
		gitIn(t, root, "commit", "-q", "-m", "old")
		fx := newCfxOn(t, root, ws)
		fx.apply(diffRenamePure("old.md", "new.md"))
		fx.mustCommit("m")
		if got := commitFiles(t, root, "HEAD"); !slices.Equal(got, []string{"A new.md", "D old.md"}) {
			t.Errorf("the commit holds %v", got)
		}
	})

	t.Run("control: a patch to a.go where git tracks a.go commits", func(t *testing.T) {
		root, ws := newRepo(t)
		writeRel(t, root, "a.go", "x\n")
		gitIn(t, root, "add", "-A")
		gitIn(t, root, "commit", "-q", "-m", "a.go")
		fx := newCfxOn(t, root, ws)
		fx.apply(diffModify("a.go", "x", "y"))
		fx.mustCommit("m")
	})
}

// TestGitCommitSymlinkedParent (design test 25): real/ is a folder and link a symbolic
// link to it. link/x.go is recorded while link is still a folder (Begin would not ask
// git about a path beyond a link) and the link is made afterwards, so the path is left
// out `under a symbolic link` and the call does not fail, while real/y.go commits; a
// leaf that is itself a symbolic link is left out through its unknown fingerprint.
// Control: with only real/y.go the commit is the same, and a plain `git status --
// link/x.go` is observed: older gits fail with "beyond a symbolic link"; git 2.48.0
// succeeds and prints nothing. The control fails only if git names link/x.go as a file.
func TestGitCommitSymlinkedParent(t *testing.T) {
	fx := newCfx(t)
	fx.record("x\n", "link/x.go", "real/y.go")
	// real/x.go holds what link/x.go held, so the fingerprint through the link still
	// matches and the symbolic link is the only reason left.
	writeRel(t, fx.root, "real/x.go", "x\n")
	if err := os.RemoveAll(filepath.Join(fx.root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real", filepath.Join(fx.root, "link")); err != nil {
		skipTest(t, "symbolic links cannot be made here: %v", err)
	}
	// The leaf is made between Begin and Applied, as a patch's write would, so Begin
	// finds the path absent (clean) and its fingerprint afterwards is unknown.
	pending := fx.set.Begin(context.Background(), fx.ws, modifies("leaf.go"))
	if err := os.Symlink("real/y.go", filepath.Join(fx.root, "leaf.go")); err != nil {
		t.Fatal(err)
	}
	pending.Applied(context.Background())

	fx.mustCommit("m")
	req := fx.request()
	if got := leftOf(req, "link/x.go"); got != leftUnderLink {
		t.Errorf("link/x.go left out as %q, want %q", got, leftUnderLink)
	}
	if got := leftOf(req, "leaf.go"); got != leftNotFingerprinted {
		t.Errorf("leaf.go left out as %q, want %q", got, leftNotFingerprinted)
	}
	if got := commitFiles(t, fx.root, "HEAD"); !slices.Equal(got, []string{"A real/y.go"}) {
		t.Errorf("the commit holds %v, want real/y.go alone", got)
	}

	// Control: observe what this git does for a path beyond a link. Older gits fail with
	// "beyond a symbolic link"; git 2.48.0 did not fail (recorded for design note 4a-3d),
	// so the control accepts either behaviour but never a git that names the path as a
	// file it would commit, which is the case the pre-filter exists to keep out.
	out, err := gitOut(t, fx.root, "status", "--porcelain", "--", "link/x.go")
	switch {
	case err != nil:
		if !strings.Contains(err.Error(), "beyond a symbolic link") {
			t.Errorf("control: git status failed with %v, want the beyond-a-symbolic-link fatal", err)
		}
		t.Logf("observed: git status for link/x.go fails (beyond a symbolic link)")
	default:
		if strings.Contains(out, "link/x.go") {
			t.Errorf("control: git status names link/x.go as a file (%q), so the pre-filter would be needed to keep it out", out)
		}
		t.Logf("observed: git status for link/x.go succeeds and prints %q", out)
	}

	only := newCfx(t)
	only.record("x\n", "real/y.go")
	only.mustCommit("m")
	if got := commitFiles(t, only.root, "HEAD"); !slices.Equal(got, []string{"A real/y.go"}) {
		t.Errorf("control: the commit holds %v", got)
	}
}

// TestGitCommitStatusTable (design test 26): one row for each status the table of
// design 3.3 leaves out and the ones it takes. Real states: an intent-to-add entry made by
// the user before the patch (Before dirty) and after it (an ` A` entry at commit time);
// a staged `A ` of a patched file with an unchanged work tree, which commits. The
// two-column and unexpected entries (`MM`, `AD`, a path with two entries, `!!`) cannot
// be reached with a matching fingerprint, since the work tree would differ from the
// patch's content, so the output seam stands in for git's text for them. Control: a plain
// modified file commits in the same call.
func TestGitCommitStatusTable(t *testing.T) {
	root, ws := newRepo(t)
	for _, n := range []string{"mm", "ad", "dual", "bang"} {
		writeRel(t, root, n+".txt", "x\n")
	}
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "files")
	fx := newCfxOn(t, root, ws)

	writeRel(t, root, "n1.txt", "pre\n") // intent-to-add before the patch
	gitIn(t, root, "add", "-N", "n1.txt")
	fx.apply(diffModify("n1.txt", "pre", "patched"))
	fx.apply(diffCreate("n2.txt", "new")) // intent-to-add after it
	gitIn(t, root, "add", "-N", "n2.txt")
	fx.apply(diffCreate("staged.txt", "s")) // staged, work tree unchanged
	gitIn(t, root, "add", "staged.txt")
	fx.apply(diffModify("a.txt", "one", "two")) // control
	for _, n := range []string{"mm", "ad", "dual", "bang"} {
		fx.apply(diffModify(n+".txt", "x", "y"))
	}

	inject := map[string]string{"mm.txt": "MM", "ad.txt": "AD", "bang.txt": "!!"}
	fx.seam.output = func(sub, out string) string {
		if sub != "status" {
			return out
		}
		var recs []string
		for _, rec := range strings.Split(out, "\x00") {
			if rec == "" {
				continue
			}
			if xy, ok := inject[rec[3:]]; ok {
				rec = xy + rec[2:]
			}
			recs = append(recs, rec)
			if rec[3:] == "dual.txt" {
				recs = append(recs, "?? dual.txt") // a second entry for the same path
			}
		}
		return strings.Join(recs, "\x00") + "\x00"
	}
	fx.mustCommit("m")
	req := fx.request()
	if got, want := filesOf(req), []string{"M a.txt", "A staged.txt"}; !slices.Equal(got, want) {
		t.Errorf("offered files = %v, want %v", got, want)
	}
	want := map[string]string{
		"n1.txt":   leftDirtyBefore,
		"n2.txt":   leftIntentToAdd,
		"mm.txt":   leftStagedDiffers,
		"ad.txt":   leftStagedDiffers,
		"dual.txt": leftManyEntries,
		"bang.txt": "unexpected status !!",
	}
	for p, reason := range want {
		if got := leftOf(req, p); got != reason {
			t.Errorf("%s left out as %q, want %q", p, got, reason)
		}
	}
	if got := commitFiles(t, root, "HEAD"); !slices.Equal(got, []string{"M a.txt", "A staged.txt"}) {
		t.Errorf("the commit holds %v", got)
	}
}

// statusRecords rewrites the NUL-separated records of a `status -z` output with f, which
// may return "" to drop one, and returns the text with the final NUL git prints.
func statusRecords(out string, f func(rec string) []string) string {
	var recs []string
	for _, rec := range strings.Split(out, "\x00") {
		if rec != "" {
			recs = append(recs, f(rec)...)
		}
	}
	return strings.Join(recs, "\x00") + "\x00"
}

// TestGitCommitOfferEdges (review 5a-3, W3): the refusals and left-out reasons of the
// offer that no other test reaches. Real git cannot be brought to print these for a file
// whose fingerprint still matches, so the output seam stands in for git's text. Each
// case patches a.txt (modified) and b.txt (new), so the control, the same call with no
// rewrite, commits both, and a case that leaves a.txt out still has b.txt to commit.
// (a) git lists a path under another spelling: the path is left out as `git lists it as
// <spelling>`; (b) an entry for a path that is not in the set: a folder or a nested
// repository, refused; (c) an unmerged entry, refused, for each of the five forms;
// (d) a malformed status line, refused, in both of its shapes; (e) a status or an
// ls-files output over the cap, refused with the listing named. Every refusal comes
// before the card and leaves HEAD and the index as they were.
func TestGitCommitOfferEdges(t *testing.T) {
	setup := func(t *testing.T, rewrite func(sub, out string) string) *cfx {
		fx := newCfx(t)
		fx.apply(diffModify("a.txt", "one", "two"))
		fx.apply(diffCreate("b.txt", "bee"))
		fx.seam.output = rewrite
		return fx
	}
	statusOnly := func(f func(string) string) func(sub, out string) string {
		return func(sub, out string) string {
			if sub != "status" {
				return out
			}
			return f(out)
		}
	}
	refused := func(t *testing.T, rewrite func(sub, out string) string, want string) {
		t.Helper()
		fx := setup(t, rewrite)
		before := fx.snap()
		fx.wantRefusal(fx.commit("m"), want)
		fx.assertUnchanged(before)
		if fx.ap.count() != 0 {
			t.Errorf("the approver was asked for a refused call")
		}
	}

	t.Run("control: no rewrite commits both files", func(t *testing.T) {
		fx := setup(t, nil)
		fx.mustCommit("m")
		if got := commitFiles(t, fx.root, "HEAD"); !slices.Equal(got, []string{"M a.txt", "A b.txt"}) {
			t.Errorf("the commit holds %v", got)
		}
	})

	t.Run("git lists a path under another spelling", func(t *testing.T) {
		fx := setup(t, statusOnly(func(out string) string {
			return statusRecords(out, func(rec string) []string {
				if rec[3:] == "a.txt" {
					rec = rec[:3] + "A.TXT"
				}
				return []string{rec}
			})
		}))
		fx.mustCommit("m")
		req := fx.request()
		if got := leftOf(req, "a.txt"); got != "git lists it as A.TXT" {
			t.Errorf("a.txt left out as %q, want %q", got, "git lists it as A.TXT")
		}
		if got := filesOf(req); !slices.Equal(got, []string{"A b.txt"}) {
			t.Errorf("offered files = %v, want b.txt alone", got)
		}
		if got := commitFiles(t, fx.root, "HEAD"); !slices.Equal(got, []string{"A b.txt"}) {
			t.Errorf("the commit holds %v, want b.txt alone", got)
		}
	})

	t.Run("an entry for a folder or a nested repository", func(t *testing.T) {
		refused(t, statusOnly(func(out string) string { return out + "?? nested/\x00" }),
			"nested/ is now a folder or a nested repository")
	})

	for _, xy := range []string{"UU", "AA", "DD", "DU", "UD"} {
		t.Run("an unmerged entry "+xy, func(t *testing.T) {
			refused(t, statusOnly(func(out string) string {
				return statusRecords(out, func(rec string) []string {
					if rec[3:] == "a.txt" {
						rec = xy + rec[2:]
					}
					return []string{rec}
				})
			}), "a.txt has an unmerged entry")
		})
	}

	t.Run("a status line that is too short", func(t *testing.T) {
		refused(t, statusOnly(func(out string) string { return out + "x\x00" }),
			"git printed a status line this tool cannot read")
	})
	t.Run("a status line with the columns and no name", func(t *testing.T) {
		refused(t, statusOnly(func(out string) string { return out + "MM \x00" }),
			"git printed a status line this tool cannot read")
	})
	t.Run("a status line without the space after the two columns", func(t *testing.T) {
		refused(t, statusOnly(func(out string) string { return out + "MMx a.txt\x00" }),
			"git printed a status line this tool cannot read")
	})

	t.Run("a status output over the cap", func(t *testing.T) {
		refused(t, statusOnly(func(string) string { return strings.Repeat("x", commitOutCap+1) }),
			"the status listing is too large to read safely")
	})
	t.Run("an ls-files output over the cap", func(t *testing.T) {
		refused(t, func(sub, out string) string {
			if sub == "ls-files" {
				return strings.Repeat("x", commitOutCap+1)
			}
			return out
		}, "the index listing is too large to read safely")
	})
}
