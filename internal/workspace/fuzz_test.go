package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/cases"
)

// Fuzzing the containment boundary.
//
// Resolve is the single place that decides whether Kirsch may touch a path, and
// from Milestone 3 its input is written by a language model against a
// repository Kirsch did not author. Both halves of that sentence are reasons to
// throw hostile input at it rather than only the cases someone thought of:
// plan §11 amendment 45 records a containment hole that the fixtures caught and
// review did not.
//
// Run properly now and then:
//   go test ./internal/workspace/ -run='^FuzzResolve$' -fuzz='^FuzzResolve$' -fuzztime=60s

// FuzzResolveNeverEscapes is the property that matters more than any other in
// this codebase: whatever Resolve returns, it is inside the workspace.
func FuzzResolveNeverEscapes(f *testing.F) {
	seeds := []string{
		"", ".", "..", "a.txt", "./a.txt", "a/../b.txt",
		"../escape", "../../etc/passwd", "/etc/passwd",
		".env", ".env.local", "x.pem", "x.key", ".git/config", ".kirsch/x",
		"a/./b/../c", strings.Repeat("../", 64) + "etc/passwd",
		"a\x00b", "a\nb", "日本語.txt", "a//b///c",
		strings.Repeat("a/", 512) + "deep.txt",
		"./././././.env",
		"sub/../../.env",
		" .env", ".env ", ".ENV",
		// Spellings that fold to a denied name by full Unicode case folding;
		// APFS opens the denied file for the first two (plan §11 amendment 51).
		".kir\u017fch/config.toml", "server.\u212aey", ".KIR\u017fCH/x",
		"id_r\u017fa.\u212aEY", "a/../.\u212airsch/x",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	root := f.TempDir()
	for _, d := range []string{"sub", "sub/nested", ".git", ".kirsch"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			f.Fatal(err)
		}
	}
	for _, name := range []string{"a.txt", "sub/b.txt", ".env", "key.pem", ".git/config"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o644); err != nil {
			f.Fatal(err)
		}
	}
	ws, err := newWorkspace(root, false)
	if err != nil {
		f.Fatal(err)
	}

	f.Fuzz(func(t *testing.T, rel string) {
		got, err := ws.Resolve(rel)
		if err != nil {
			return // a refusal is always an acceptable answer
		}

		// Accepted. Now it must genuinely be inside the workspace — checked
		// independently of the logic under test, on the returned path.
		if !filepath.IsAbs(got) {
			t.Fatalf("Resolve(%q) returned a relative path %q", rel, got)
		}
		clean := filepath.Clean(got)
		if clean != ws.CanonicalRoot &&
			!strings.HasPrefix(clean, ws.CanonicalRoot+string(filepath.Separator)) {
			t.Fatalf("Resolve(%q) escaped the workspace: %q", rel, got)
		}

		// And it must not be something the denylist forbids, however the input
		// spelled it. `./foo/../.env` is still `.env`, and so is `.ENV`. The
		// names are compared after full Unicode case folding, applied here
		// with cases.Fold directly rather than through the package's foldName,
		// so a weaker fold in the code under test is not mirrored by the
		// oracle.
		inside, relErr := filepath.Rel(ws.CanonicalRoot, clean)
		if relErr != nil {
			t.Fatalf("Resolve(%q) returned an unrelatable path %q", rel, got)
		}
		if name := deniedByFolding(inside); name != "" {
			t.Fatalf("Resolve(%q) allowed %q, which folds to the denied %s", rel, inside, name)
		}
		// The same property on the input: a relative path whose cleaned form
		// folds to a denied name is refused, whatever the filesystem holds.
		if name := deniedByFolding(rel); name != "" {
			t.Fatalf("Resolve(%q) accepted a path that folds to the denied %s", rel, name)
		}
	})
}

// deniedByFolding is the fuzz oracle. It returns the denied name that p's
// cleaned, slash-separated form reaches after full Unicode case folding -- a
// segment folding to .git or .kirsch, or a base name folding to .env, a .env.*
// name, or a name ending .pem or .key -- or "" when it reaches none. It is
// written out independently of checkDenylist.
func deniedByFolding(p string) string {
	fold := cases.Fold()
	segs := strings.Split(filepath.ToSlash(filepath.Clean(p)), "/")
	for _, seg := range segs {
		if f := fold.String(seg); f == ".git" || f == ".kirsch" {
			return f + "/"
		}
	}
	base := fold.String(segs[len(segs)-1])
	switch {
	case base == ".env", strings.HasPrefix(base, ".env."):
		return ".env"
	case strings.HasSuffix(base, ".pem"):
		return "*.pem"
	case strings.HasSuffix(base, ".key"):
		return "*.key"
	}
	return ""
}

// FuzzResolveTerminates guards against the other failure mode. A path that
// makes Resolve loop is a hang, and a hang in a tool is a hung interface with
// no error to report.
func FuzzResolveTerminates(f *testing.F) {
	f.Add("a")
	f.Add(strings.Repeat("../", 1000))
	f.Add(strings.Repeat("a/", 4000))

	root := f.TempDir()
	// A cycle, so the fuzzer can reach the link-following budget.
	_ = os.Symlink("loop", filepath.Join(root, "loop"))
	_ = os.Symlink("loop2", filepath.Join(root, "loop1"))
	_ = os.Symlink("loop1", filepath.Join(root, "loop2"))

	ws, err := newWorkspace(root, false)
	if err != nil {
		f.Fatal(err)
	}

	f.Fuzz(func(t *testing.T, rel string) {
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = ws.Resolve(rel)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("Resolve(%q) did not terminate", rel)
		}
	})
}
