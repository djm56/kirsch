package app

// Tests for m8-d6 step 3b: the checkpointer behind apply_patch (design note 2, 3,
// 9, 12). Tests that need git are in checkpoint_git_test.go and
// checkpoint_unix_test.go; undo is in undo_test.go.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/patch"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tool"
	"github.com/djm56/kirsch/internal/workspace"
)

// sumOf returns the SHA-256 of s as lowercase hex.
func sumOf(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// fileByPath finds one path in a checkpoint's list.
func fileByPath(t *testing.T, cp session.Checkpoint, path string) session.CheckpointFile {
	t.Helper()
	for _, f := range cp.Files {
		if f.Path == path {
			return f
		}
	}
	t.Fatalf("checkpoint %d lists no %q: %+v", cp.Seq, path, cp.Files)
	return session.CheckpointFile{}
}

// TestApplyPatchIsWiredWithCheckpointer: entry point New. The registry's
// apply_patch tool has the App's checkpointer, so production never applies a
// patch without one.
func TestApplyPatchIsWiredWithCheckpointer(t *testing.T) {
	a := New(&workspace.Workspace{Root: t.TempDir()}, config.Defaults(), telemetry.Disabled())
	t.Cleanup(a.Close)
	got, ok := a.reg.Get("apply_patch")
	if !ok {
		t.Fatal("apply_patch is not registered")
	}
	ap, ok := got.(*tool.ApplyPatch)
	if !ok {
		t.Fatalf("apply_patch is a %T", got)
	}
	if ap.Checkpoints == nil || ap.Checkpoints != tool.Checkpointer(a.checkpoints) || a.checkpoints == nil {
		t.Errorf("apply_patch Checkpoints = %v, want the App's checkpointer", ap.Checkpoints)
	}
	if a.checkpoints.notify == nil {
		t.Error("the checkpointer has no way to notify the user")
	}
}

// TestCheckpointEventOnDiskBeforeCommit: entry point checkpointer.Begin, with the
// real store. When Begin returns, the session file already holds the "before"
// line, with no Flush or Close by the test, and the tree is unchanged.
func TestCheckpointEventOnDiskBeforeCommit(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "one\n"})
	cp, err := e.begin(context.Background(), "a.txt")
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	defer cp.Applied(context.Background())

	raw, err := os.ReadFile(e.sessionPath())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(`"type":"checkpoint"`)) || !bytes.Contains(raw, []byte(`"phase":"before"`)) {
		t.Errorf("the session file holds no before line after Begin:\n%s", raw)
	}
	if got := e.read("a.txt"); got != "one\n" {
		t.Errorf("a.txt = %q after Begin, want it unchanged", got)
	}
}

// TestCheckpointNonGitTreeUsesCopies: entry point apply_patch through the app. In
// a folder that is not a git tree no git call is made; each existing touched file
// is copied into the session folder with mode 0600 in a 0700 folder, the hash in
// the event is the hash of the old content, the copy holds that content, and no
// line of the session file holds any file content.
func TestCheckpointNonGitTreeUsesCopies(t *testing.T) {
	const secret = "SENTINEL-CONTENT-7f3a"
	e := newCPEnv(t, false, map[string]string{"a.txt": secret + "\n", "b.sh": "echo b\n"})
	if err := os.Chmod(e.path("b.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.a.checkpoints.gitRunner = func(context.Context, string, tool.GitOptions, ...string) (string, error) {
		t.Error("git was run in a folder that is not a git tree")
		return "", errors.New("unexpected git call")
	}

	e.mustApply(modifyDiff("a.txt", secret+"\n", "changed\n") + modifyDiff("b.sh", "echo b\n", "echo c\n"))

	cps := e.cps()
	if len(cps) != 1 || !cps[0].Sealed {
		t.Fatalf("checkpoints = %+v, want one sealed", cps)
	}
	cp := cps[0]
	if cp.Commit != "" || cp.Base != "" {
		t.Errorf("commit %q base %q, want none outside git", cp.Commit, cp.Base)
	}
	dir := session.CheckpointDir(e.sessionPath(), cp.Seq)
	for i, tc := range []struct{ path, old, mode string }{
		{"a.txt", secret + "\n", "0644"},
		{"b.sh", "echo b\n", "0755"},
	} {
		f := fileByPath(t, cp, tc.path)
		if f.Pre == nil || !f.Pre.Exists || f.Pre.Src != session.CheckpointSrcCopy || f.Pre.SHA256 != sumOf(tc.old) || f.Pre.Mode != tc.mode {
			t.Errorf("%s pre = %+v, want a copy of %q with mode %s", tc.path, f.Pre, tc.old, tc.mode)
		}
		if got, err := os.ReadFile(filepath.Join(dir, string(rune('0'+i)))); err != nil || string(got) != tc.old {
			t.Errorf("copy %d = %q, %v, want %q", i, got, err, tc.old)
		}
		if runtime.GOOS != "windows" {
			info, err := os.Stat(filepath.Join(dir, string(rune('0'+i))))
			if err != nil || info.Mode().Perm() != 0o600 {
				t.Errorf("copy %d mode %v, %v, want 0600", i, info, err)
			}
		}
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
			t.Errorf("copy folder %v, %v, want 0700", info, err)
		}
	}
	if bytes.Contains(e.sessionBytes(), []byte(secret)) {
		t.Error("file content reached the session file")
	}
}

// TestCheckpointPatchCreatesMovesDeletes: entry point apply_patch through the app,
// in a git tree and in a plain folder. The touched set and the states are right
// for a create, a delete, a rename, a rename over an existing file and a mode
// change.
func TestCheckpointPatchCreatesMovesDeletes(t *testing.T) {
	type state struct {
		pre  bool   // exists before
		post bool   // exists after
		src  string // for a pre that exists
	}
	cases := []struct {
		name string
		diff string
		want map[string]state // by path; the order is checked separately
		list []string
	}{
		{"create", createDiff("new.txt", "n\n"), map[string]state{"new.txt": {false, true, ""}}, []string{"new.txt"}},
		{"delete", deleteDiff("a.txt", "a\n"), map[string]state{"a.txt": {true, false, "x"}}, []string{"a.txt"}},
		{"rename", renameDiff("b.txt", "e.txt"), map[string]state{"e.txt": {false, true, ""}, "b.txt": {true, false, "x"}}, []string{"e.txt", "b.txt"}},
		{"rename over an existing file", renameDiff("c.txt", "d.txt"), map[string]state{"d.txt": {true, true, "x"}, "c.txt": {true, false, "x"}}, []string{"d.txt", "c.txt"}},
		{"mode change", modeDiff("a.txt"), map[string]state{"a.txt": {true, true, "x"}}, []string{"a.txt"}},
	}
	files := map[string]string{"a.txt": "a\n", "b.txt": "b\n", "c.txt": "c\n", "d.txt": "d\n"}
	for _, useGit := range []bool{false, true} {
		kind := map[bool]string{false: "copy", true: "git"}[useGit]
		for _, tc := range cases {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				e := newCPEnv(t, useGit, files)
				e.mustApply(tc.diff)
				cps := e.cps()
				if len(cps) != 1 || !cps[0].Sealed {
					t.Fatalf("checkpoints = %+v, want one sealed", cps)
				}
				var got []string
				for _, f := range cps[0].Files {
					got = append(got, f.Path)
				}
				if strings.Join(got, ",") != strings.Join(tc.list, ",") {
					t.Fatalf("touched set = %v, want %v", got, tc.list)
				}
				wantSrc := session.CheckpointSrcCopy
				if useGit {
					wantSrc = session.CheckpointSrcGit
				}
				for path, want := range tc.want {
					f := fileByPath(t, cps[0], path)
					if f.Pre.Exists != want.pre || f.Post.Exists != want.post {
						t.Errorf("%s: exists before/after = %v/%v, want %v/%v", path, f.Pre.Exists, f.Post.Exists, want.pre, want.post)
					}
					if want.pre && f.Pre.Src != wantSrc {
						t.Errorf("%s: src = %q, want %q", path, f.Pre.Src, wantSrc)
					}
					if want.pre && useGit {
						if out := repoGit(t, e.repo, "cat-file", "blob", f.Pre.Blob); out != files[path] {
							t.Errorf("%s: blob holds %q, want the old content %q", path, out, files[path])
						}
					}
				}
				if tc.name == "mode change" {
					f := fileByPath(t, cps[0], "a.txt")
					if runtime.GOOS != "windows" && (f.Pre.Mode != "0644" || f.Post.Mode != "0755") {
						t.Errorf("mode before/after = %s/%s, want 0644/0755", f.Pre.Mode, f.Post.Mode)
					}
				}
			})
		}
	}
}

// TestCheckpointLimits: entry point checkpointer.Begin. The file count, the
// per-file, per-patch and per-session copy limits, and the event size each refuse
// the patch with the limit named, and leave no copy folder and no private folder.
func TestCheckpointLimits(t *testing.T) {
	const mib = 1 << 20
	bigFile := func(e *cpEnv, name string, size int64) {
		t.Helper()
		f, err := os.Create(e.path(name))
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(size); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
	}
	refused := func(t *testing.T, e *cpEnv, names []string, want string) {
		t.Helper()
		_, err := e.begin(context.Background(), names...)
		if err == nil {
			t.Fatalf("Begin accepted a patch over the limit (want %q)", want)
		}
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
		if got := e.copyFolders(); len(got) != 0 {
			t.Errorf("copy folders %v left after a refusal", got)
		}
		if got := e.tmpFolders(); len(got) != 0 {
			t.Errorf("private folders %v left after a refusal", got)
		}
		// The slot is free again: another Begin does not wait.
		select {
		case e.a.checkpoints.slot <- struct{}{}:
			<-e.a.checkpoints.slot
		default:
			t.Error("the checkpointer's slot is still held after a refusal")
		}
	}

	t.Run("too many files", func(t *testing.T) {
		e := newCPEnv(t, false, nil)
		var names []string
		for i := 0; i <= session.MaxCheckpointFiles; i++ {
			names = append(names, "f"+string(rune('a'+i%26))+strings.Repeat("x", i)+".txt")
		}
		refused(t, e, names, "at most 100")
	})
	t.Run("one file over 8 MiB", func(t *testing.T) {
		e := newCPEnv(t, false, nil)
		bigFile(e, "big.bin", 8*mib+1)
		refused(t, e, []string{"big.bin"}, "over the 8 MiB")
	})
	t.Run("one file of exactly 8 MiB is saved", func(t *testing.T) {
		e := newCPEnv(t, false, nil)
		bigFile(e, "big.bin", 8*mib)
		cp, err := e.begin(context.Background(), "big.bin")
		if err != nil {
			t.Fatalf("Begin refused a file of exactly the limit: %v", err)
		}
		cp.Failed(context.Background(), &patch.ApplyError{Kind: patch.ErrTargetChanged})
	})
	t.Run("patch over 32 MiB", func(t *testing.T) {
		e := newCPEnv(t, false, nil)
		var names []string
		for i := 0; i < 5; i++ {
			name := "p" + string(rune('0'+i)) + ".bin"
			bigFile(e, name, 7*mib)
			names = append(names, name)
		}
		refused(t, e, names, "for one patch")
	})
	t.Run("session over 256 MiB", func(t *testing.T) {
		e := newCPEnv(t, false, map[string]string{"s.txt": "small\n"})
		old := filepath.Join(e.checkpointsRootDir(), "1")
		if err := os.MkdirAll(old, 0o700); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(old, "0"))
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(session.MaxSessionCopyBytes); err != nil {
			t.Skipf("cannot make a sparse file: %v", err)
		}
		_ = f.Close()
		_, err = e.begin(context.Background(), "s.txt")
		if err == nil || !strings.Contains(err.Error(), "start a new session with /new to continue") {
			t.Fatalf("Begin = %v, want the session-total refusal that says how to recover", err)
		}
		if got := e.tmpFolders(); len(got) != 0 {
			t.Errorf("private folders %v left after a refusal", got)
		}
	})
	t.Run("event over 48 KiB", func(t *testing.T) {
		e := newCPEnv(t, false, nil)
		// 100 paths of 450 bytes each, so even the worst-case line is over the cap.
		// None of them exists: the size is measured before anything is read.
		var names []string
		for i := 0; i < session.MaxCheckpointFiles; i++ {
			dir := strings.Repeat("d", 200) + string(rune('a'+i%26)) + strings.Repeat("e", i/26)
			names = append(names, dir+"/"+strings.Repeat("f", 200)+".txt")
		}
		refused(t, e, names, "too long for one checkpoint record")
	})
}

// TestCheckpointAppliedLineNeverExceedsCap: entry points measureCheckpoint and
// Begin. Both events are measured at their worst case before anything is copied,
// so a sealed checkpoint always fits: the worst-case "applied" line is never
// longer than the worst-case "before" line for the same paths, a patch whose
// worst-case line is over the cap is refused by Begin although its real line
// would fit, and one whose worst-case line fits is sealed.
func TestCheckpointAppliedLineNeverExceedsCap(t *testing.T) {
	for _, n := range []int{1, 2, 17, 100} {
		for _, plen := range []int{1, 40, 300} {
			var files []*touchedFile
			for i := 0; i < n; i++ {
				files = append(files, &touchedFile{rel: strings.Repeat("p", plen) + string(rune('a'+i%26)) + strings.Repeat("q", i)})
			}
			sum := strings.Repeat("f", 64)
			var before, applied []session.CheckpointFile
			for _, f := range files {
				before = append(before, session.CheckpointFile{Path: f.rel, Pre: &session.FileState{Exists: true, Mode: "0777", Src: session.CheckpointSrcCopy, SHA256: sum}})
				applied = append(applied, session.CheckpointFile{Path: f.rel, Post: &session.FileState{Exists: true, Mode: "0777", SHA256: sum}})
			}
			b, err := session.CheckpointLineBytes(session.CheckpointPhaseBefore, 9999, strings.Repeat("a", 64), session.CheckpointBaseStash, before)
			if err != nil {
				t.Fatal(err)
			}
			a, err := session.CheckpointLineBytes(session.CheckpointPhaseApplied, 9999, "", "", applied)
			if err != nil {
				t.Fatal(err)
			}
			if a > b {
				t.Errorf("%d files of %d bytes: worst applied line %d is longer than the worst before line %d", n, plen, a, b)
			}
			err = measureCheckpoint(9999, files)
			if (b > session.MaxCheckpointEventBytes) != (err != nil) {
				t.Errorf("%d files of %d bytes: before line %d, applied %d, measureCheckpoint error %v", n, plen, b, a, err)
			}
		}
	}

	// A patch whose real before line fits but whose worst case does not is refused.
	e := newCPEnv(t, false, nil)
	var names []string
	for i := 0; i < session.MaxCheckpointFiles; i++ {
		names = append(names, strings.Repeat("g", 190)+string(rune('a'+i%26))+strings.Repeat("h", i/26)+"/"+strings.Repeat("i", 185)+".txt")
	}
	// Nothing exists: the real line has a short "exists":false entry per file and
	// is about 42 KiB, which fits; the worst case is about 52 KiB, which does not.
	var real []session.CheckpointFile
	for _, n := range names {
		real = append(real, session.CheckpointFile{Path: n, Pre: &session.FileState{Exists: false}})
	}
	if n, err := session.CheckpointLineBytes(session.CheckpointPhaseBefore, 1, "", "", real); err != nil || n > session.MaxCheckpointEventBytes {
		t.Fatalf("setup: the real before line is %d bytes (%v), want it under the cap", n, err)
	}
	if _, err := e.begin(context.Background(), names...); err == nil {
		t.Error("a patch whose worst-case record is over the cap was accepted")
	}
	// A normal patch is sealed.
	e2 := newCPEnv(t, false, map[string]string{"a.txt": "a\n"})
	e2.mustApply(modifyDiff("a.txt", "a\n", "b\n"))
	if cps := e2.cps(); len(cps) != 1 || !cps[0].Sealed {
		t.Errorf("checkpoints = %+v, want one sealed", cps)
	}
}

// TestCheckpointPathValidationRefusalHasThePrefix: entry point apply_patch through
// the app. A file whose name holds a backslash or a control character cannot be
// written to a checkpoint event (session path validation refuses it), and the
// patch is refused with the fixed prefix like every other checkpoint failure, the
// file is untouched, and nothing is left behind.
func TestCheckpointPathValidationRefusalHasThePrefix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a backslash is a path separator on windows")
	}
	const prefix = "patch not applied: could not save a checkpoint:"
	for name, file := range map[string]string{"backslash": `we\ird.txt`, "control character": "tab\there.txt"} {
		t.Run(name, func(t *testing.T) {
			e := newCPEnv(t, false, map[string]string{file: "old\n"})
			res := e.apply(modifyDiff(file, "old\n", "new\n"))
			if res.OK {
				t.Fatal("a patch to a file that cannot be recorded was applied")
			}
			if !strings.Contains(res.Content, prefix) {
				t.Errorf("result %q lacks the fixed prefix %q", res.Content, prefix)
			}
			if got := e.read(file); got != "old\n" {
				t.Errorf("file = %q, want it untouched", got)
			}
			if got := e.copyFolders(); len(got) != 0 {
				t.Errorf("copy folders %v left behind", got)
			}
			if cps := e.cps(); len(cps) != 0 {
				t.Errorf("checkpoints = %+v, want none", cps)
			}
			// The slot is free: the next patch is not stuck behind the refused one.
			e.write("fine.txt", "x\n")
			if res := e.apply(modifyDiff("fine.txt", "x\n", "y\n")); !res.OK {
				t.Errorf("the next patch failed: %s", res.Content)
			}
		})
	}
}

// TestHeadlessCheckpointFailureHasDistinctMessage: entry point apply_patch in a
// headless App. A checkpoint failure in a headless run carries the fixed prefix,
// so a program reading `kirsch run` output can tell it from a conflict or denial,
// and the patch is not applied.
func TestHeadlessCheckpointFailureHasDistinctMessage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a backslash is a path separator on windows")
	}
	e := newCPEnv(t, false, map[string]string{`we\ird.txt`: "old\n"})
	a := e.newApp()
	a.sendFn = nil
	if err := a.StartNewSession(); err != nil {
		t.Fatal(err)
	}
	fe := newStubFE()
	fe.decide = func(event.ApprovalRequested) event.ApprovalDecision {
		return event.ApprovalDecision{Verdict: event.ApprovalOnce, Source: event.ApprovalSourceDecider}
	}
	if err := a.SetHeadless(fe); err != nil {
		t.Fatal(err)
	}
	setAllowFile(t, a, "[patches]\nlevel = \"all\"\npaths = [\"**\"]\n")
	res := e.applyOn(a, modifyDiff(`we\ird.txt`, "old\n", "new\n"))
	if res.OK || !strings.Contains(res.Content, "patch not applied: could not save a checkpoint:") {
		t.Errorf("result %+v, want the fixed prefix", res)
	}
	if got := e.read(`we\ird.txt`); got != "old\n" {
		t.Errorf("file = %q, want it untouched", got)
	}
	if res.ErrorKind != string(tool.KindInternal) {
		t.Errorf("error kind %q, want %q", res.ErrorKind, tool.KindInternal)
	}
}

// TestHeadlessPatchStillCheckpointed: entry point apply_patch in a headless App.
// A headless run takes a checkpoint before each applied patch like an
// interactive one.
func TestHeadlessPatchStillCheckpointed(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "old\n"})
	a := e.newApp()
	a.sendFn = nil
	if err := a.StartNewSession(); err != nil {
		t.Fatal(err)
	}
	fe := newStubFE()
	fe.decide = func(event.ApprovalRequested) event.ApprovalDecision {
		return event.ApprovalDecision{Verdict: event.ApprovalOnce, Source: event.ApprovalSourceDecider}
	}
	if err := a.SetHeadless(fe); err != nil {
		t.Fatal(err)
	}
	setAllowFile(t, a, "[patches]\nlevel = \"all\"\npaths = [\"**\"]\n")
	if res := e.applyOn(a, modifyDiff("a.txt", "old\n", "new\n")); !res.OK {
		t.Fatalf("headless patch failed: %s", res.Content)
	}
	sess, _ := a.checkpointSession()
	if err := sess.store.Flush(); err != nil {
		t.Fatal(err)
	}
	cps, err := session.LoadCheckpoints(sess.path)
	if err != nil || len(cps) != 1 || !cps[0].Sealed {
		t.Fatalf("checkpoints = %+v, %v, want one sealed", cps, err)
	}
}

// TestCheckpointCommitFailureCleanup: entry point PatchCheckpoint.Failed. After a
// commit failure that rolled back cleanly the copies are removed and the "before"
// event stays, with no note. After a partial_rollback the copies stay, and the
// note and the notice name the checkpoint and its saved copies.
func TestCheckpointCommitFailureCleanup(t *testing.T) {
	ctx := context.Background()
	t.Run("clean rollback", func(t *testing.T) {
		e := newCPEnv(t, false, map[string]string{"a.txt": "old\n"})
		cp, err := e.begin(ctx, "a.txt")
		if err != nil {
			t.Fatal(err)
		}
		if got := e.copyFolders(); len(got) != 1 {
			t.Fatalf("copy folders %v after Begin, want one", got)
		}
		if note := cp.Failed(ctx, &patch.ApplyError{Kind: "rename_failed", Message: "x"}); note != "" {
			t.Errorf("note %q after a clean rollback, want none", note)
		}
		if got := e.copyFolders(); len(got) != 0 {
			t.Errorf("copy folders %v after a clean failure, want none", got)
		}
		cps := e.cps()
		if len(cps) != 1 || cps[0].Sealed {
			t.Errorf("checkpoints = %+v, want the before event kept and unsealed", cps)
		}
		e.noNotice("checkpoint")
	})
	t.Run("partial rollback", func(t *testing.T) {
		e := newCPEnv(t, false, map[string]string{"a.txt": "old\n"})
		cp, err := e.begin(ctx, "a.txt")
		if err != nil {
			t.Fatal(err)
		}
		note := cp.Failed(ctx, &patch.ApplyError{Kind: "partial_rollback", Message: "x"})
		if !strings.Contains(note, "checkpoint 1") || !strings.Contains(note, ".checkpoints/1") {
			t.Errorf("note %q must name the checkpoint and the copy folder", note)
		}
		if got := e.copyFolders(); len(got) != 1 {
			t.Errorf("copy folders %v after a partial rollback, want the copies kept", got)
		}
		e.waitNotice("checkpoint 1")
	})
	t.Run("an error that is not an apply error", func(t *testing.T) {
		e := newCPEnv(t, false, map[string]string{"a.txt": "old\n"})
		cp, err := e.begin(ctx, "a.txt")
		if err != nil {
			t.Fatal(err)
		}
		if note := cp.Failed(ctx, errors.New("boom")); note == "" {
			t.Error("no note after an unknown failure, which may have half changed the tree")
		}
		if got := e.copyFolders(); len(got) != 1 {
			t.Errorf("copy folders %v, want the copies kept", got)
		}
	})
}

// closingCheckpointer wraps a checkpointer so that Applied first closes the
// session store, which makes the write of the "applied" event fail.
type closingCheckpointer struct {
	tool.Checkpointer
	closeStore func()
}

// Begin implements tool.Checkpointer.
func (c closingCheckpointer) Begin(ctx context.Context, ch []patch.FileChange) (tool.PatchCheckpoint, error) {
	cp, err := c.Checkpointer.Begin(ctx, ch)
	if err != nil {
		return nil, err
	}
	return closingCheckpoint{PatchCheckpoint: cp, closeStore: c.closeStore}, nil
}

// closingCheckpoint is the open checkpoint of a closingCheckpointer.
type closingCheckpoint struct {
	tool.PatchCheckpoint
	closeStore func()
}

// Applied implements tool.PatchCheckpoint.
func (c closingCheckpoint) Applied(ctx context.Context) string {
	c.closeStore()
	return c.PatchCheckpoint.Applied(ctx)
}

// TestAppliedFailureAddsNoteToResult: entry point apply_patch through the app. When
// the "applied" event cannot be written the patch is still applied, the result
// the model reads carries the note, the checkpoint stays unsealed and the user is
// told through a notice.
func TestAppliedFailureAddsNoteToResult(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "old\n"})
	got, _ := e.a.reg.Get("apply_patch")
	ap := got.(*tool.ApplyPatch)
	sess, _ := e.a.checkpointSession()
	ap.Checkpoints = closingCheckpointer{Checkpointer: ap.Checkpoints, closeStore: func() { _ = sess.store.Close() }}

	res := e.apply(modifyDiff("a.txt", "old\n", "new\n"))
	if !res.OK {
		t.Fatalf("the patch failed: %s", res.Content)
	}
	if !strings.Contains(res.Content, "checkpoint not recorded") || !strings.Contains(res.Content, "/undo cannot restore this patch") {
		t.Errorf("result %q lacks the note", res.Content)
	}
	if got := e.read("a.txt"); got != "new\n" {
		t.Errorf("a.txt = %q, want the patch applied", got)
	}
	e.waitNotice("not recorded")
	if cps, err := session.LoadCheckpoints(sess.path); err != nil || len(cps) != 1 || cps[0].Sealed {
		t.Errorf("checkpoints = %+v, %v, want one unsealed", cps, err)
	}
}

// TestCheckpointNoteReachesUserOnCancelledTurn: entry point PatchCheckpoint
// Applied and Failed with a cancelled turn context. A cancelled turn drops the
// tool result, so the notes must reach the user through SendNotice: an unsealed
// checkpoint (the "applied" write fails) and a partial_rollback each.
func TestCheckpointNoteReachesUserOnCancelledTurn(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	t.Run("unsealed", func(t *testing.T) {
		e := newCPEnv(t, false, map[string]string{"a.txt": "old\n"})
		cp, err := e.begin(context.Background(), "a.txt")
		if err != nil {
			t.Fatal(err)
		}
		sess, _ := e.a.checkpointSession()
		_ = sess.store.Close()
		if note := cp.Applied(cancelled); note == "" {
			t.Error("Applied returned no note though its write failed")
		}
		e.waitNotice("checkpoint 1 was not recorded")
	})
	t.Run("partial rollback", func(t *testing.T) {
		e := newCPEnv(t, false, map[string]string{"a.txt": "old\n"})
		cp, err := e.begin(context.Background(), "a.txt")
		if err != nil {
			t.Fatal(err)
		}
		cp.Failed(cancelled, &patch.ApplyError{Kind: "partial_rollback"})
		n := e.waitNotice("half changed")
		if !strings.Contains(n, "checkpoint 1") {
			t.Errorf("notice %q does not name the checkpoint", n)
		}
	})
}

// TestCheckpointCancelledTurnStillSeals: entry point PatchCheckpoint.Applied. A
// turn cancelled while Commit ran must still have its checkpoint sealed: the
// "applied" event is written although the context passed in is done.
func TestCheckpointCancelledTurnStillSeals(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "old\n"})
	ctx, cancel := context.WithCancel(context.Background())
	cp, err := e.begin(ctx, "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	e.write("a.txt", "new\n") // what Commit does
	cancel()
	if note := cp.Applied(ctx); note != "" {
		t.Fatalf("Applied = %q on a cancelled turn, want it sealed", note)
	}
	if cps := e.cps(); len(cps) != 1 || !cps[0].Sealed {
		t.Errorf("checkpoints = %+v, want one sealed", cps)
	}
}

// TestCheckpointSeqContinuesAfterResume: entry points checkpointer.Begin and
// ResumeLastSession. A resumed session numbers its checkpoints on from where the
// file ended, and its first checkpoint is undone in the order of the file.
func TestCheckpointSeqContinuesAfterResume(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "0\n"})
	e.mustApply(modifyDiff("a.txt", "0\n", "1\n"))
	e.mustApply(modifyDiff("a.txt", "1\n", "2\n"))
	e.a.Close()

	a2 := e.newApp()
	if err := a2.ResumeLastSession(); err != nil {
		t.Fatalf("ResumeLastSession: %v", err)
	}
	if res := e.applyOn(a2, modifyDiff("a.txt", "2\n", "3\n")); !res.OK {
		t.Fatalf("patch after resume: %s", res.Content)
	}
	sess, _ := a2.checkpointSession()
	if err := sess.store.Flush(); err != nil {
		t.Fatal(err)
	}
	cps, err := session.LoadCheckpoints(sess.path)
	if err != nil {
		t.Fatal(err)
	}
	var seqs []int
	for _, cp := range cps {
		seqs = append(seqs, cp.Seq)
	}
	if len(seqs) != 3 || seqs[0] != 1 || seqs[1] != 2 || seqs[2] != 3 {
		t.Errorf("seqs = %v, want [1 2 3]", seqs)
	}
}

// TestMalformedCheckpointRecordRefusesPatchWithAdvice: entry point apply_patch
// through the app, on a resumed session whose file holds a second "before" record
// with an already used number. Every patch is refused, the refusal says to start
// a new session with /new, and the file the patch named is not changed. The
// refusal repeats on each call: the failure is not cached, and the check is not
// skipped.
func TestMalformedCheckpointRecordRefusesPatchWithAdvice(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "0\n"})
	e.mustApply(modifyDiff("a.txt", "0\n", "1\n"))
	var before string
	for _, l := range e.sessionLines() {
		if strings.Contains(l, `"phase":"before"`) {
			before = l
		}
	}
	if before == "" {
		t.Fatal("the session file has no before record")
	}
	if err := os.WriteFile(e.sessionPath(), append(e.sessionBytes(), []byte(before+"\n")...), 0o600); err != nil {
		t.Fatal(err)
	}

	a2 := resumed(t, e)
	for i := 0; i < 2; i++ {
		res := e.applyOn(a2, modifyDiff("a.txt", "1\n", "2\n"))
		if res.OK {
			t.Fatal("a patch was applied over a malformed checkpoint record")
		}
		if !strings.Contains(res.Content, "/new") {
			t.Errorf("the refusal gives no way out: %s", res.Content)
		}
		if got := e.read("a.txt"); got != "1\n" {
			t.Errorf("a.txt = %q after a refused patch, want it unchanged", got)
		}
	}
}

// TestCheckpointSweepKeepsCopyFolders: entry point checkpointer.Begin. The sweep
// at the start of Begin removes an aged tmp-* folder and leaves the numbered copy
// folders of earlier checkpoints alone.
func TestCheckpointSweepKeepsCopyFolders(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
	e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
	root := e.checkpointsRootDir()
	stale := filepath.Join(root, "tmp-stale")
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, "index.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := timeLongAgo()
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	before := e.copyFolders()
	if len(before) != 1 {
		t.Fatalf("copy folders %v before, want one", before)
	}

	e.mustApply(modifyDiff("b.txt", "b\n", "B\n"))
	if _, err := os.Lstat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the aged tmp folder was not swept: %v", err)
	}
	if got := e.copyFolders(); len(got) != 2 || got[0] != "1" {
		t.Errorf("copy folders %v, want 1 kept and 2 new", got)
	}
}
