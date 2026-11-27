package tool

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/workspace"
)

// foldedTreeSecret is the content written to every entry named with a folded
// spelling of a denied name; foldedTreePublic is the control's content.
const (
	foldedTreeSecret = "folded-secret-7f3a"
	foldedTreePublic = "folded-public-7f3a"
)

// foldedTree builds a workspace whose entries are named on disk with spellings
// that fold to denied names: a folder .kirſch (U+017F, long s) holding
// config.toml, a file server.Key (U+212A, Kelvin sign) and a file .ENV, each
// holding foldedTreeSecret. server.txt holds foldedTreePublic and is the control.
// The names are stored as written on both case-sensitive filesystems and APFS.
func foldedTree(t *testing.T) *workspace.Workspace {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".kir\u017fch"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		".kir\u017fch/config.toml": foldedTreeSecret,
		"server.\u212aey":          foldedTreeSecret,
		".ENV":                     foldedTreeSecret,
		"server.txt":               foldedTreePublic,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ws, err := workspace.Detect(root)
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

// TestListFilesHidesFoldedSpellings drives the list_files tool through the
// registry with include_hidden on a tree from foldedTree. No entry named with a
// folded spelling of a denied name, and nothing under one, is listed; the
// control, server.txt, is listed by the same call.
func TestListFilesHidesFoldedSpellings(t *testing.T) {
	ws := foldedTree(t)
	res := registryFor(ws).Invoke(context.Background(), "list_files",
		mustJSON(t, map[string]any{"path": ".", "max_depth": -1, "include_hidden": true}))
	if !res.OK {
		t.Fatalf("list_files: %v", res.Error)
	}
	for _, bad := range []string{"\u017f", "\u212a", ".ENV", "config.toml"} {
		if strings.Contains(res.Content, bad) {
			t.Errorf("list_files listed a denied entry (%q):\n%s", bad, res.Content)
		}
	}
	if !strings.Contains(res.Content, "server.txt") {
		t.Errorf("control: server.txt not listed:\n%s", res.Content)
	}
}

// TestSearchCodeHidesFoldedSpellings drives search_code's Invoke on each
// backend over a tree from foldedTree. Neither backend searches hidden entries,
// so .kirſch and .ENV are not reached; server.Key is, and its name matches no
// ripgrep glob searchRipgrep passes, so on the ripgrep backend it is
// SearchCode.excluded (workspace.Resolve) that drops the hit, and on the
// pure-Go backend the workspace walker. Neither may return the secret. The
// control is the same query shape for the public string in server.txt, which
// both return. The ripgrep row skips when rg is not on PATH.
func TestSearchCodeHidesFoldedSpellings(t *testing.T) {
	ws := foldedTree(t)
	backends := map[string]*SearchCode{
		"pure-go": {WS: ws, ForcePureGo: true},
		"ripgrep": {WS: ws},
	}
	for name, tool := range backends {
		t.Run(name, func(t *testing.T) {
			if name == "ripgrep" {
				if _, err := exec.LookPath("rg"); err != nil {
					t.Skip("rg not on PATH")
				}
			}
			if got := tool.Backend(); got != name {
				t.Fatalf("backend = %s, want %s", got, name)
			}
			res := tool.Invoke(context.Background(), mustJSON(t, map[string]any{"query": foldedTreeSecret}))
			if !res.OK {
				t.Fatalf("search: %v", res.Error)
			}
			if strings.Contains(res.Content, foldedTreeSecret) {
				t.Errorf("search surfaced a denied file's content:\n%s", res.Content)
			}
			ctl := tool.Invoke(context.Background(), mustJSON(t, map[string]any{"query": foldedTreePublic}))
			if !ctl.OK || !strings.Contains(ctl.Content, "server.txt:1: "+foldedTreePublic) {
				t.Errorf("control: the public string was not found:\n%s", ctl.Content)
			}
		})
	}
}

// TestRipgrepListsFoldedSpellingWithoutTheFilter runs rg itself, with the
// arguments searchRipgrep builds for a literal query, over a tree from
// foldedTree. It shows that ripgrep alone returns the secret from server.Key
// (Kelvin sign), so the exclusion TestSearchCodeHidesFoldedSpellings sees on
// the ripgrep backend is SearchCode.excluded's and not ripgrep's. Skips when rg
// is not on PATH.
func TestRipgrepListsFoldedSpellingWithoutTheFilter(t *testing.T) {
	if _, err := exec.LookPath("rg"); err != nil {
		t.Skip("rg not on PATH")
	}
	ws := foldedTree(t)
	args := []string{"--json", "--no-config", "--fixed-strings"}
	for _, ig := range []string{".git", ".kirsch", "node_modules", "vendor"} {
		args = append(args, "--glob", "!"+ig+"/**")
	}
	args = append(args, "--", foldedTreeSecret, ".")
	cmd := exec.Command("rg", args...) // #nosec G204 -- literal binary, test arguments
	cmd.Dir = ws.CanonicalRoot
	out, _ := cmd.Output()
	if !strings.Contains(string(out), "server.\u212aey") {
		t.Errorf("rg did not return server.\u212aey, so the filter test proves less than it says:\n%s", out)
	}
}
