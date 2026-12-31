//go:build unix

package main

// Tests 33 to 36 of the m8-d10 design (section 7, "Command line"): the
// `kirsch session list` and `kirsch session export --md` commands, driven
// through sessionCommand, the function main calls.
//
// The file is built for unix only: the export's liveness gate refuses on a
// platform with no lock probe (lockprobe_other.go returns LockUnknown, design
// 1.5), so a successful export, which most rows compare against, exists only
// where the probe does.
//
// Every test builds its own data root and workspace in temp folders and points
// HOME, XDG_CONFIG_HOME and XDG_STATE_HOME at temp folders (isolatedEnv). No
// test prints an environment value; the only values set are paths the test made.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/workspace"
)

// sessionFix is one test's data root and workspace.
type sessionFix struct {
	// cfgHome is XDG_CONFIG_HOME; home is HOME.
	cfgHome, home string
	// root is the data root the global config's storage_dir names.
	root string
	// wsGiven is the workspace folder as the test names it on --workspace;
	// canonical is the same folder with symlinks resolved, the key of its session
	// folder (they differ on macOS, where /var is a link to /private/var).
	wsGiven, canonical string
}

// newSessionFix isolates the environment, writes a global config whose
// storage_dir puts the data root in a temp folder, and makes a workspace folder.
func newSessionFix(t *testing.T) *sessionFix {
	t.Helper()
	fx := &sessionFix{cfgHome: isolatedEnv(t), home: os.Getenv("HOME")}
	fx.root = filepath.Join(t.TempDir(), "state")
	writeUserConfig(t, fx.cfgHome, "[session]\nstorage_dir = "+strconv.Quote(filepath.Join(fx.root, "sessions"))+"\n")
	fx.wsGiven = t.TempDir()
	canonical, err := filepath.EvalSymlinks(fx.wsGiven)
	if err != nil {
		t.Fatal(err)
	}
	fx.canonical = canonical
	return fx
}

// sessionTestID returns a session id whose ULID part is n in 26 digits. All of
// them share the prefix "20261231T101500-".
func sessionTestID(n int) string {
	return fmt.Sprintf("20261231T101500-%026d", n)
}

// exportLog builds a session log from one JSON object per line, each given
// "v":1.
func exportLog(t *testing.T, objs ...map[string]any) string {
	t.Helper()
	var b strings.Builder
	for _, o := range objs {
		o["v"] = 1
		line, err := json.Marshal(o)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	return b.String()
}

// minimalSession is a one-turn log with prompt as its first user message.
func minimalSession(t *testing.T, prompt string) string {
	t.Helper()
	return exportLog(t,
		map[string]any{"type": "turn.started", "turn": 1},
		map[string]any{"type": "user.message", "content": prompt},
		map[string]any{"type": "assistant.message", "content": "Hello."},
		map[string]any{"type": "turn.completed", "status": "success"},
	)
}

// writeSessionIn writes body as session id in the session folder of key under
// root, and sets its modification time age before now.
func writeSessionIn(t *testing.T, root, key, id, body string, age time.Duration) string {
	t.Helper()
	path := session.SessionPath(root, key, id)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-age)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
	return path
}

// write writes a session of fx's workspace, quiet for ten minutes unless age
// says otherwise.
func (fx *sessionFix) write(t *testing.T, id, body string, age time.Duration) string {
	t.Helper()
	return writeSessionIn(t, fx.root, fx.canonical, id, body, age)
}

// quiet is an age well past the export's 2-minute quiet period.
const quiet = 10 * time.Minute

// runSessionCmd runs sessionCommand with args and returns stdout, stderr and the
// exit status.
func runSessionCmd(args ...string) (string, string, int) {
	var stdout, stderr bytes.Buffer
	code := sessionCommand(args, &stdout, &stderr)
	return stdout.String(), stderr.String(), code
}

// exportArgs is "export --md --workspace <ws>" followed by extra.
func (fx *sessionFix) exportArgs(extra ...string) []string {
	return append([]string{"export", "--md", "--workspace", fx.wsGiven}, extra...)
}

// livePassed is the Summary line of an export whose liveness gate ran and passed
// (design 1.5); a nil LiveCheck writes "Liveness check: not run" instead.
const livePassed = "Liveness check: the workspace lock was free and the file had not changed for 2 minutes; this does not show that the session ended"

// TestSessionExportCommand is test 33. The global config's storage_dir puts the
// data root in a temp folder, and the session is found there, as the App finds
// it (design 1.1). The workspace's project config file names another storage_dir
// holding a decoy session, and then a line that does not parse: config.Load
// fails on that file whenever it is read, so the list and export rows, which
// need exit 0 and an empty stderr, show that the command reads no project file
// (review 4d W2). A parse error is used because it does not depend on which keys
// the project merge applies; the project merge ignores session.storage_dir in
// any case, so the decoy alone could not show this. list and export write to
// stdout only. The document names the version buildVersion returns, says the
// liveness gate ran and passed (the CLI passes a LiveCheck: review 4b S3), hides
// both forms of the workspace root (the CLI passes Root and CanonicalRoot), and
// prices a call through the model catalog the CLI loads. Controls: the project
// file does fail config.Load when it is read; without the global storage_dir the
// same list does not show the session and the export does not find it; and a
// catalog that does not load gives the catalog reason, not a price.
func TestSessionExportCommand(t *testing.T) {
	fx := newSessionFix(t)

	// The project's storage_dir points at a second root with a decoy session; the
	// last line of the file does not parse, so reading the file is an error.
	decoyRoot := filepath.Join(t.TempDir(), "decoy")
	projectCfg := config.ProjectPath(fx.wsGiven)
	if err := os.MkdirAll(filepath.Dir(projectCfg), 0o755); err != nil {
		t.Fatal(err)
	}
	projectBody := "[session]\nstorage_dir = " + strconv.Quote(filepath.Join(decoyRoot, "sessions")) + "\nthis line is not toml [\n"
	if err := os.WriteFile(projectCfg, []byte(projectBody), 0o600); err != nil {
		t.Fatal(err)
	}
	decoyID := sessionTestID(9)
	writeSessionIn(t, decoyRoot, fx.canonical, decoyID, minimalSession(t, "decoy"), quiet)

	// A priced model in the user's catalog: 2 USD per million input tokens.
	modelsPath := filepath.Join(fx.cfgHome, "kirsch", "models.toml")
	if err := os.WriteFile(modelsPath, []byte(`[[model]]
id = "kirsch-test-priced"
context_window = 1000
max_output = 100
pricing = "per_token"
input_per_mtok = 2.0
output_per_mtok = 4.0
cache_read_per_mtok = 1.0
cache_write_per_mtok = 1.0
`), 0o600); err != nil {
		t.Fatal(err)
	}

	id := sessionTestID(1)
	prompt := "Read " + fx.wsGiven + "/a.go and " + fx.canonical + "/b.go."
	fx.write(t, id, exportLog(t,
		map[string]any{"type": "model_changed", "endpoint": "main", "model": "kirsch-test-priced"},
		map[string]any{"type": "turn.started", "turn": 1},
		map[string]any{"type": "user.message", "content": prompt},
		map[string]any{"type": "usage", "input_tokens": 1000000, "output_tokens": 0, "cache_read": 0, "cache_write": 0},
		map[string]any{"type": "assistant.message", "content": "Done."},
		map[string]any{"type": "turn.completed", "status": "success"},
	), quiet)

	t.Run("list", func(t *testing.T) {
		stdout, stderr, code := runSessionCmd("list", "--workspace", fx.wsGiven)
		if code != 0 || stderr != "" {
			t.Fatalf("list: exit %d, stderr %q", code, stderr)
		}
		if !strings.Contains(stdout, id) {
			t.Errorf("list does not show the session of the global data root:\n%s", stdout)
		}
		if strings.Contains(stdout, decoyID) {
			t.Errorf("list shows the decoy of the project's storage_dir:\n%s", stdout)
		}
		if !strings.Contains(stdout, "A listed session may still be open; export checks that.\n") {
			t.Errorf("list lacks its closing line:\n%s", stdout)
		}
	})

	t.Run("export", func(t *testing.T) {
		stdout, stderr, code := runSessionCmd(fx.exportArgs(id)...)
		if code != 0 || stderr != "" {
			t.Fatalf("export: exit %d, stderr %q", code, stderr)
		}
		for _, want := range []string{
			"# Kirsch session export\n",
			"- Session: `" + id + "`\n",
			"- Exported by: `kirsch " + buildVersion() + "`\n",
			"- " + livePassed + "\n",
			"<workspace>/a.go and <workspace>/b.go.",
			"- Total: $2.0000, an estimate at today's catalog rates\n",
		} {
			if !strings.Contains(stdout, want) {
				t.Errorf("document lacks %q:\n%s", want, stdout)
			}
		}
		if strings.Contains(stdout, "Liveness check: not run") {
			t.Error("the document says the liveness check did not run: the CLI passed no LiveCheck")
		}
		for _, p := range []string{fx.wsGiven, fx.canonical} {
			if strings.Contains(stdout, p) {
				t.Errorf("the document shows the workspace path %q", p)
			}
		}
	})

	t.Run("decoy is not reachable", func(t *testing.T) {
		_, stderr, code := runSessionCmd(fx.exportArgs(decoyID)...)
		if code != 1 || !strings.Contains(stderr, "no session matches") {
			t.Errorf("export of the decoy: exit %d, stderr %q; want no such session", code, stderr)
		}
	})

	t.Run("control: the project file fails when it is read", func(t *testing.T) {
		_, _, err := config.Load(config.Options{ProjectPath: projectCfg})
		if err == nil || !strings.Contains(err.Error(), "parse ") {
			t.Fatalf("config.Load of the project file: err %v; want a parse error, or the list and export rows prove nothing", err)
		}
	})

	t.Run("control: without the global storage_dir the session is not found", func(t *testing.T) {
		globalBody := "[session]\nstorage_dir = " + strconv.Quote(filepath.Join(fx.root, "sessions")) + "\n"
		writeUserConfig(t, fx.cfgHome, "# no storage_dir\n")
		defer writeUserConfig(t, fx.cfgHome, globalBody)
		stdout, stderr, code := runSessionCmd("list", "--workspace", fx.wsGiven)
		if code != 0 || stderr != "" {
			t.Fatalf("list: exit %d, stderr %q", code, stderr)
		}
		if strings.Contains(stdout, id) {
			t.Errorf("list shows the session without the global storage_dir, so finding it above proves nothing:\n%s", stdout)
		}
		_, stderr, code = runSessionCmd(fx.exportArgs(id)...)
		if code != 1 || !strings.Contains(stderr, "no session matches") {
			t.Errorf("export without the global storage_dir: exit %d, stderr %q; want no such session", code, stderr)
		}
	})

	t.Run("control: a catalog that does not load", func(t *testing.T) {
		if err := os.WriteFile(modelsPath, []byte("this is not toml ["), 0o600); err != nil {
			t.Fatal(err)
		}
		stdout, stderr, code := runSessionCmd(fx.exportArgs(id)...)
		if code != 0 || stderr != "" {
			t.Fatalf("export: exit %d, stderr %q", code, stderr)
		}
		if !strings.Contains(stdout, "- Cost: not computed (the model catalog did not load)\n") {
			t.Errorf("document lacks the catalog reason:\n%s", stdout)
		}
	})
}

// TestSessionCommandErrors is test 34: each usage error, each refusal the
// command can reach from outside the library, and each --out refusal exits 1
// with "kirsch: ..." on stderr and nothing on stdout, and no stderr line names
// the data root or the workspace (review 4b-p S-e, design Q21). The lock rows
// pin that the probe is the exported workspace's own lock (review 4b S2): a lock
// held on that workspace refuses every one of its sessions, while a lock held on
// another workspace of the same data root does not. -h writes the help to stdout
// and exits 0. The --out rows check that nothing is written or changed, that a
// successful --out file is 0600 and holds exactly what stdout would, and that a
// failing write removes the partial file. Control: the success cases.
//
// Two gate refusals are not reachable from the command line, because they need
// a seam inside the read: a file that changes during the read, and a lock taken
// during it. Test 13 in internal/session covers both.
func TestSessionCommandErrors(t *testing.T) {
	fx := newSessionFix(t)
	id1, id2 := sessionTestID(1), sessionTestID(2)
	fx.write(t, id1, minimalSession(t, "first"), quiet)
	fx.write(t, id2, minimalSession(t, "second"), quiet)

	// expectRefused runs args and checks the common shape of a refusal.
	expectRefused := func(t *testing.T, want string, args ...string) string {
		t.Helper()
		stdout, stderr, code := runSessionCmd(args...)
		if code != 1 {
			t.Errorf("exit %d, want 1", code)
		}
		if stdout != "" {
			t.Errorf("stdout = %q, want empty", stdout)
		}
		if !strings.Contains(stderr, "kirsch: ") || !strings.Contains(stderr, want) {
			t.Errorf("stderr = %q, want kirsch: ... %q", stderr, want)
		}
		for _, p := range []string{fx.root, fx.wsGiven, fx.canonical, fx.home} {
			if strings.Contains(stderr, p) {
				t.Errorf("stderr names the local path %q: %q", p, stderr)
			}
		}
		return stderr
	}

	usage := []struct {
		name string
		args []string
		want string
	}{
		{"no --md", []string{"export", "--workspace", fx.wsGiven, id1}, "choose an output format: --md"},
		{"export --json", []string{"export", "--json", "--workspace", fx.wsGiven, id1}, "flag provided but not defined: -json"},
		{"unknown subcommand", []string{"frobnicate"}, `unknown session command "frobnicate"`},
		{"session alone", nil, "name a session command"},
		{"no id", fx.exportArgs(), "name a session to export; kirsch session list shows the ids"},
		{"bad flag", []string{"list", "--bogus"}, "flag provided but not defined: -bogus"},
		{"two ids", fx.exportArgs(id1, id2), "give one session id, after the flags"},
		{"flag after the id", fx.exportArgs(id1, "--no-output"), "give one session id, after the flags"},
		{"list with an argument", []string{"list", "--workspace", fx.wsGiven, id1}, "kirsch session list takes no arguments"},
		{"missing session", fx.exportArgs("20991231T000000"), `no session matches "20991231T000000"`},
		{"too short", fx.exportArgs("2026123"), "too short"},
		{"ambiguous prefix", fx.exportArgs("20261231T1015"), "matches 2 sessions: " + id2 + ", " + id1},
		{"--out -", fx.exportArgs("--out", "-", id1), "write to standard output by leaving --out out"},
		{"--out empty", fx.exportArgs("--out=", id1), "--out needs a file name"},
	}
	for _, c := range usage {
		t.Run(c.name, func(t *testing.T) {
			expectRefused(t, c.want, c.args...)
		})
	}

	t.Run("help", func(t *testing.T) {
		for _, args := range [][]string{{"-h"}, {"--help"}, {"list", "-h"}, {"export", "--help"}} {
			stdout, stderr, code := runSessionCmd(args...)
			if code != 0 || stderr != "" || stdout != sessionUsageText {
				t.Errorf("%q: exit %d, stderr %q, stdout %q; want the help on stdout and exit 0", args, code, stderr, stdout)
			}
		}
	})

	t.Run("refused state", func(t *testing.T) {
		id := sessionTestID(3)
		body := minimalSession(t, "x") + "{not json\n" + minimalSession(t, "y")
		fx.write(t, id, body, quiet)
		defer removeSession(t, fx, id)
		expectRefused(t, "line 5 is not valid JSON and the log continues after it", fx.exportArgs(id)...)
	})

	t.Run("recent write", func(t *testing.T) {
		id := sessionTestID(4)
		fx.write(t, id, minimalSession(t, "x"), 0)
		defer removeSession(t, fx, id)
		expectRefused(t, "session "+id+" was written to less than 2 minutes ago; it may still be open", fx.exportArgs(id)...)
	})

	t.Run("lock held on this workspace", func(t *testing.T) {
		lock, err := session.Acquire(fx.root, fx.canonical)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{id1, id2} {
			expectRefused(t, session.ErrExportLockHeld.Error(), fx.exportArgs(id)...)
		}
		if err := lock.Release(); err != nil {
			t.Fatal(err)
		}
		// Control: once the lock is released the same export succeeds.
		if _, stderr, code := runSessionCmd(fx.exportArgs(id1)...); code != 0 {
			t.Errorf("control: export after release: exit %d, stderr %q", code, stderr)
		}
	})

	t.Run("control: a lock held on another workspace", func(t *testing.T) {
		other, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		lock, err := session.Acquire(fx.root, other)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = lock.Release() }()
		if state, err := session.ProbeLock(fx.root, other); err != nil || state != session.LockHeld {
			t.Fatalf("control: the other workspace's lock reads %v, %v; want held", state, err)
		}
		if _, stderr, code := runSessionCmd(fx.exportArgs(id1)...); code != 0 {
			t.Errorf("a lock on another workspace refused the export: exit %d, stderr %q", code, stderr)
		}
	})

	t.Run("lock unreadable", func(t *testing.T) {
		skipIfRoot(t)
		lockPath := filepath.Join(session.SessionDir(fx.root, fx.canonical), ".lock")
		if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(lockPath, 0o000); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Remove(lockPath) }()
		stderr := expectRefused(t, "cannot tell whether a Kirsch is running in this workspace", fx.exportArgs(id1)...)
		if !strings.Contains(stderr, "<session folder>/.lock") {
			t.Errorf("stderr = %q, want the lock named as <session folder>/.lock", stderr)
		}
	})

	t.Run("session file unreadable", func(t *testing.T) {
		skipIfRoot(t)
		id := sessionTestID(5)
		path := fx.write(t, id, minimalSession(t, "x"), quiet)
		if err := os.Chmod(path, 0o000); err != nil {
			t.Fatal(err)
		}
		defer removeSession(t, fx, id)
		stderr := expectRefused(t, "permission denied", fx.exportArgs(id)...)
		if !strings.Contains(stderr, "<session folder>/"+id+".jsonl") {
			t.Errorf("stderr = %q, want the file named as <session folder>/<id>.jsonl", stderr)
		}
	})

	// The --out rows.
	outDir := t.TempDir()
	plain, stderr, code := runSessionCmd(fx.exportArgs(id1)...)
	if code != 0 || plain == "" {
		t.Fatalf("control: plain export: exit %d, stderr %q", code, stderr)
	}

	t.Run("--out existing file", func(t *testing.T) {
		name := filepath.Join(outDir, "existing.md")
		if err := os.WriteFile(name, []byte("keep me"), 0o600); err != nil {
			t.Fatal(err)
		}
		expectRefused(t, "existing.md already exists; nothing was written", fx.exportArgs("--out", name, id1)...)
		if got, _ := os.ReadFile(name); string(got) != "keep me" {
			t.Errorf("the existing file now holds %q", got)
		}
	})

	t.Run("--out symlink at the name", func(t *testing.T) {
		name := filepath.Join(outDir, "link.md")
		target := filepath.Join(outDir, "target.md")
		if err := os.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
		expectRefused(t, "link.md already exists; nothing was written", fx.exportArgs("--out", name, id1)...)
		if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the link's target was created (err %v)", err)
		}
		if fi, err := os.Lstat(name); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Errorf("the link was replaced (err %v)", err)
		}
	})

	t.Run("--out missing parent", func(t *testing.T) {
		name := filepath.Join(outDir, "nope", "out.md")
		expectRefused(t, "out.md: its folder does not exist; nothing was written", fx.exportArgs("--out", name, id1)...)
		if _, err := os.Stat(filepath.Dir(name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the parent folder was created (err %v)", err)
		}
	})

	t.Run("--out success", func(t *testing.T) {
		name := filepath.Join(outDir, "new.md")
		stdout, stderr, code := runSessionCmd(fx.exportArgs("--out", name, id1)...)
		if code != 0 || stdout != "" || stderr != "" {
			t.Fatalf("exit %d, stdout %q, stderr %q; want 0 and both empty", code, stdout, stderr)
		}
		fi, err := os.Lstat(name)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode() != 0o600 {
			t.Errorf("mode = %v, want -rw-------", fi.Mode())
		}
		if got, _ := os.ReadFile(name); string(got) != plain {
			t.Errorf("the file's bytes differ from stdout's (%d bytes, want %d)", len(got), len(plain))
		}
	})

	t.Run("--out failing write removes the partial file", func(t *testing.T) {
		name := filepath.Join(outDir, "partial.md")
		saved := writeSessionOutData
		defer func() { writeSessionOutData = saved }()
		var sawPartial bool
		writeSessionOutData = func(f *os.File, data []byte) error {
			if _, err := f.Write(data[:len(data)/2]); err != nil {
				return err
			}
			fi, err := os.Stat(name)
			sawPartial = err == nil && fi.Size() == int64(len(data)/2)
			return errors.New("disk full (test)")
		}
		expectRefused(t, "disk full (test); the partial file was removed", fx.exportArgs("--out", name, id1)...)
		if !sawPartial {
			t.Error("control: the partial file was not on disk during the write, so its removal proves nothing")
		}
		if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the partial file is still there (err %v)", err)
		}
	})
}

// removeSession deletes a session a row added, so later rows see two sessions.
func removeSession(t *testing.T, fx *sessionFix, id string) {
	t.Helper()
	if err := os.Remove(session.SessionPath(fx.root, fx.canonical, id)); err != nil {
		t.Fatal(err)
	}
}

// skipIfRoot skips a test that relies on a file mode the superuser ignores.
func skipIfRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("running as root: file modes do not refuse an open")
	}
}

// TestSessionPathHider pins the rule of pathHider: a known path is replaced
// only where it stands whole, the longest first, and the root of the filesystem
// is never a path to hide. The start is judged on the original text, so an
// occurrence directly after another is a tail and is left alone; the end is a
// separator, a delimiter, sentence punctuation, or a space not followed by a
// word that continues the path (review 4d W1). Controls: a path that is only
// the start of a longer name, or the tail of a longer path, is left alone; and
// the paths in real library errors (os.Open, workspace.Detect) are still hidden,
// one of them a path with a space in it.
func TestSessionPathHider(t *testing.T) {
	var h pathHider
	h.add("/home/al", "~")
	h.add("/home/al/.local/share/kirsch", "<data root>")
	h.add("/home/al/.local/share/kirsch/sessions/abc", "<session folder>")
	h.add("/", "<never>")
	h.add("", "<never>")
	cases := []struct{ in, want string }{
		// Hidden where it stands whole.
		{"open /home/al/.local/share/kirsch/sessions/abc/x.jsonl: denied", "open <session folder>/x.jsonl: denied"},
		{"open /home/al/.local/share/kirsch/sessions/abd/.lock: denied", "open <data root>/sessions/abd/.lock: denied"},
		{"read /home/al/notes", "read ~/notes"},
		{"/home/al", "~"},
		{`"/home/al/x"`, `"~/x"`},
		{"'/home/al'", "'~'"},
		{"(/home/al)", "(~)"},
		{"/home/al:3:1: bad", "~:3:1: bad"},
		{"--workspace /home/al/x is not a directory", "--workspace ~/x is not a directory"},
		{"/home/al does not exist", "~ does not exist"},
		{"/home/al /home/al", "~ ~"},
		{"/home/al  copy/x", "~  copy/x"},
		{"/home/al\tx", "~\tx"},
		{"held by /home/al, pid 3", "held by ~, pid 3"},
		{"not found: /home/al.", "not found: ~."},
		// Flaw (a): an occurrence directly after another is the tail of a
		// longer path.
		{"/x/home/al/home/al", "/x/home/al/home/al"},
		{"/home/al/home/al", "~/home/al"},
		{"/home/al/.local/share/kirsch/sessions/abc/home/al", "<session folder>/home/al"},
		// Flaw (b): a byte that can continue a name does not end the path.
		{"/home/al copy/x.md", "/home/al copy/x.md"},
		{"/home/al+x", "/home/al+x"},
		{"/home/al@x", "/home/al@x"},
		{"/home/al~", "/home/al~"},
		{"/home/al,x", "/home/al,x"},
		{"/home/al(1)/x", "/home/al(1)/x"},
		{"/home/al.bak/x", "/home/al.bak/x"},
		// The one ambiguous form: a name ending in a space and a word with no
		// separator reads as the path followed by text, and hides more.
		{"/home/al copy", "~ copy"},
		// Controls: the start of a longer name, the tail of a longer path, and a
		// path that was never registered.
		{"/home/alice/x", "/home/alice/x"},
		{"/mnt/home/al/x", "/mnt/home/al/x"},
		{"/usr/bin/go", "/usr/bin/go"},
	}
	for _, c := range cases {
		if got := h.apply(c.in); got != c.want {
			t.Errorf("apply(%q) = %q, want %q", c.in, got, c.want)
		}
	}

	t.Run("control: library errors are still hidden", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "my folder")
		var lh pathHider
		lh.add(dir, "<dir>")
		missing := filepath.Join(dir, "missing")
		_, openErr := os.Open(missing)
		_, detectErr := workspace.Detect(missing)
		// The messages hold the temp folder's path, so a failure names only which
		// error failed.
		for k, err := range []error{openErr, detectErr} {
			if err == nil {
				t.Fatalf("error %d: the missing path opened", k)
			}
			got := lh.apply(err.Error())
			if strings.Contains(got, dir) || !strings.Contains(got, "<dir>/missing") {
				t.Errorf("error %d (0 os.Open, 1 workspace.Detect): the folder is not shown as <dir> everywhere", k)
			}
		}
	})
}

// TestSessionNoTerminalLogic is test 35: the output is the same byte for byte
// whether stdout is a file, a pipe or a bytes.Buffer, and holds no escape byte;
// and no source file of the export or the command tests for a terminal.
// Control: the scan finds each banned form in a string that holds it.
func TestSessionNoTerminalLogic(t *testing.T) {
	fx := newSessionFix(t)
	id := sessionTestID(1)
	fx.write(t, id, minimalSession(t, "Say hello."), quiet)

	for _, args := range [][]string{fx.exportArgs(id), {"list", "--workspace", fx.wsGiven}} {
		var viaBuffer bytes.Buffer
		var stderr bytes.Buffer
		if code := sessionCommand(args, &viaBuffer, &stderr); code != 0 {
			t.Fatalf("%q to a buffer: exit %d, stderr %q", args, code, stderr.String())
		}

		file, err := os.Create(filepath.Join(t.TempDir(), "out"))
		if err != nil {
			t.Fatal(err)
		}
		if code := sessionCommand(args, file, &stderr); code != 0 {
			t.Fatalf("%q to a file: exit %d, stderr %q", args, code, stderr.String())
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
		viaFile, err := os.ReadFile(file.Name())
		if err != nil {
			t.Fatal(err)
		}

		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		read := make(chan []byte, 1)
		go func() {
			b, _ := io.ReadAll(r)
			read <- b
		}()
		code := sessionCommand(args, w, &stderr)
		_ = w.Close()
		viaPipe := <-read
		_ = r.Close()
		if code != 0 {
			t.Fatalf("%q to a pipe: exit %d, stderr %q", args, code, stderr.String())
		}

		if viaBuffer.Len() == 0 {
			t.Fatalf("%q wrote nothing", args)
		}
		if string(viaFile) != viaBuffer.String() || string(viaPipe) != viaBuffer.String() {
			t.Errorf("%q: the output differs between a buffer, a file and a pipe", args)
		}
		if bytes.IndexByte(viaBuffer.Bytes(), 0x1b) >= 0 {
			t.Errorf("%q: the output holds an escape byte", args)
		}
	}

	t.Run("source scan", func(t *testing.T) {
		files, err := filepath.Glob(filepath.Join("..", "..", "internal", "session", "export*.go"))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, filepath.Join("..", "..", "internal", "session", "list.go"), "session.go")
		scanned := map[string]bool{}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			scanned[filepath.Base(f)] = true
			if hits := terminalTests(string(src)); len(hits) > 0 {
				t.Errorf("%s tests for a terminal: %q", f, hits)
			}
		}
		for _, want := range []string{"export.go", "export_render.go", "export_text.go", "list.go", "session.go"} {
			if !scanned[want] {
				t.Errorf("control: %s was not scanned", want)
			}
		}
	})

	t.Run("control: the scan finds each form", func(t *testing.T) {
		for _, src := range []string{
			"if fi.Mode()&os.ModeCharDevice != 0 {",
			"if isatty.IsTerminal(fd) {",
			"if term.IsATTY() {",
			`t := os.Getenv("TERM")`,
		} {
			if len(terminalTests(src)) == 0 {
				t.Errorf("the scan does not find a terminal test in %q", src)
			}
		}
		if hits := terminalTests("fmt.Println(\"terminal\")"); len(hits) != 0 {
			t.Errorf("the scan finds %q in a harmless line", hits)
		}
	})
}

// terminalTests returns the terminal tests src holds: a character-device mode
// check, any spelling of isatty, or a read of TERM.
func terminalTests(src string) []string {
	var hits []string
	if strings.Contains(src, "ModeCharDevice") {
		hits = append(hits, "ModeCharDevice")
	}
	if strings.Contains(strings.ToLower(src), "isatty") {
		hits = append(hits, "isatty")
	}
	if strings.Contains(src, `Getenv("TERM")`) {
		hits = append(hits, `Getenv("TERM")`)
	}
	return hits
}

// TestSessionWiring is test 36: main dispatches "session" to sessionCommand,
// and nothing else in main.go calls it; usageText names the commands; and run,
// which session never reaches, calls it an unknown command. The syntax tree is
// read, as TestRunWiresStartThroughSharedFunctions reads it, because running
// main would exit the test binary. Control: the same reading of a main that does
// not call sessionCommand says so.
func TestSessionWiring(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	callers, hasLit := sessionDispatch(t, string(src))
	if !hasLit {
		t.Error(`main does not compare an argument with "session"`)
	}
	if len(callers) != 1 || callers[0] != "main" {
		t.Errorf("sessionCommand is called from %q, want from main only", callers)
	}

	t.Run("control", func(t *testing.T) {
		callers, hasLit := sessionDispatch(t, "package main\n\nfunc main() { run(nil) }\n")
		if hasLit || len(callers) != 0 {
			t.Errorf("a main without the dispatch reads as %q, %v", callers, hasLit)
		}
	})

	for _, want := range []string{
		"  kirsch session list [--workspace <path>] [--all]\n",
		"  kirsch session export --md [--workspace <path>] [--out <file>] [--no-output] <id>\n",
		"  session   list this workspace's sessions, or export one as Markdown",
	} {
		if !strings.Contains(usageText, want) {
			t.Errorf("usageText lacks %q", want)
		}
	}

	for _, args := range [][]string{{"session"}, {"session", "list"}} {
		var stdout, stderr bytes.Buffer
		err := run(args, &stdout, &stderr)
		if err == nil || err.Error() != `unknown command "session"` {
			t.Errorf("run(%q) = %v, want unknown command", args, err)
		}
	}
}

// sessionDispatch parses src and returns the functions that call
// sessionCommand, and whether func main holds the string literal "session".
func sessionDispatch(t *testing.T, src string) (callers []string, mainHasLit bool) {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, decl := range file.Decls {
		fd, ok := decl.(*ast.FuncDecl)
		if !ok || fd.Body == nil {
			continue
		}
		calls := false
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr:
				if id, ok := n.Fun.(*ast.Ident); ok && id.Name == "sessionCommand" {
					calls = true
				}
			case *ast.BasicLit:
				if fd.Name.Name == "main" && n.Kind == token.STRING && n.Value == `"session"` {
					mainHasLit = true
				}
			}
			return true
		})
		if calls {
			callers = append(callers, fd.Name.Name)
		}
	}
	return callers, mainHasLit
}
