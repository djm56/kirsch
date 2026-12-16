package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/workspace"
)

// denyApp builds an App over a fresh workspace folder (a plain directory, not a
// repository) with cfg's policy section changed by edit. It returns the App and
// the workspace root.
func denyApp(t *testing.T, edit func(*config.PolicyConfig)) (*App, string) {
	t.Helper()
	root := t.TempDir()
	ws, err := workspace.Detect(root)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.Session.StorageDir = filepath.Join(t.TempDir(), "sessions")
	edit(&cfg.Policy)
	a := New(ws, cfg, telemetry.Disabled())
	t.Cleanup(a.Close)
	return a, root
}

// TestDenyRefusesThroughRunCommand: entry point toolExecutor.Invoke over the
// run_command tool. A deny entry from the config, with an allow entry that
// would otherwise run the command, gives a policy_denied result that names the
// entry, and no command runs.
func TestDenyRefusesThroughRunCommand(t *testing.T) {
	a, root := denyApp(t, func(p *config.PolicyConfig) {
		p.Allow = []string{"touch *"}
		p.Deny = []string{"touch denied.txt", "sudo *"}
	})

	res := invokeTool(context.Background(), a, "run_command", map[string]any{"argv": []string{"touch", "denied.txt"}})
	if res.OK || res.ErrorKind != "policy_denied" || !strings.Contains(res.Content, `"touch denied.txt"`) {
		t.Errorf("result = %+v, want policy_denied naming the entry", res)
	}
	if _, err := os.Stat(filepath.Join(root, "denied.txt")); err == nil {
		t.Error("the denied command ran")
	}

	// A runner first word in a deny entry is checked before the shell rule asks.
	res = invokeTool(context.Background(), a, "run_command", map[string]any{"argv": []string{"sudo", "ls"}})
	if res.OK || res.ErrorKind != "policy_denied" || !strings.Contains(res.Content, `"sudo *"`) {
		t.Errorf("sudo result = %+v, want policy_denied naming \"sudo *\"", res)
	}
}

// TestDenyHoldsWithoutAllowlistAndApproval: the policy built for a stricter
// agent preset (no allowlist) and the one built when command approval is off both
// still hold the deny entries.
func TestDenyHoldsWithoutAllowlistAndApproval(t *testing.T) {
	a, _ := denyApp(t, func(p *config.PolicyConfig) {
		p.RequireApprovalForCommands = false
		p.Deny = []string{"git push *"}
	})
	argv := []string{"git", "push", "origin"}
	if d, _ := a.policy().ForCommand(argv); d != policy.DecisionDeny {
		t.Errorf("approval off: %v, want deny", d)
	}
	strict := a.buildPolicy(a.polFlags)
	if d, _ := strict.ForCommand(argv); d != policy.DecisionDeny {
		t.Errorf("rebuilt policy: %v, want deny", d)
	}
	flags := a.polFlags
	flags.UseAllowlist = false
	if d, _ := a.buildPolicy(flags).ForCommand(argv); d != policy.DecisionDeny {
		t.Errorf("no allowlist: %v, want deny", d)
	}
}

// TestWorkspacePathCheck drives the check the App injects over a real folder:
// inside, outside, denylisted, symlinked, absolute and "~" words.
func TestWorkspacePathCheck(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	for _, d := range []string{"sub", ".ssh"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "out")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, ".env"), filepath.Join(root, "innocent")); err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Detect(root)
	if err != nil {
		t.Fatal(err)
	}
	check := workspacePathCheck(ws)

	cases := []struct {
		word string
		want bool
	}{
		{"", true},
		{"build", true},
		{"-v", true},
		{"README.md", true},
		{"./sub/file.go", true},
		{"sub", true},
		{".", true},
		{"./...", true},
		{"missing/file", true},
		{filepath.Join(root, "sub", "a.go"), true},
		{filepath.Join(ws.CanonicalRoot, "sub", "a.go"), true},
		{root, true},
		{"..", false},
		{"../x", false},
		{"sub/../../x", false},
		{"sub/../README.md", false}, // no symlink, but any ".." component fails
		{"a/b/..", false},
		{"..x/y", true}, // not a ".." component
		{"/etc/passwd", false},
		{filepath.Dir(root), false},
		{root + "-evil/x", false},
		{"~", false},
		{"~/x", false},
		{"~root/x", false},
		{".env", false},
		{"sub/.env.local", false},
		{"sub/server.KEY", false},
		{"id_rsa", false},
		{"id_rsa.pub", true},
		{".ssh/config", false},
		{".git/config", false},
		{".kirsch/config.toml", false},
		{"out", false},            // a symlink to outside the workspace
		{"out/secret.txt", false}, // through the symlink
		{"innocent", false},       // a symlink aimed at a denied file
		{filepath.Join(root, ".env"), false},
	}
	for _, tc := range cases {
		if got := check(tc.word); got != tc.want {
			t.Errorf("check(%q) = %v, want %v", tc.word, got, tc.want)
		}
	}
	if workspacePathCheck(nil)("x") {
		t.Error("a nil workspace passed a word")
	}
}

// TestWorkspacePathCheckDotDotThroughSymlink: with a real symlink link aimed
// outside the workspace, "link/../x" is cleaned lexically by Resolve to "x" (which
// passes) while a program would open the symlink target's parent. The check must
// fail it in the relative form, the root-absolute form and the canonical-absolute
// form, and must still pass an ordinary word.
func TestWorkspacePathCheckDotDotThroughSymlink(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "other", "deep")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Detect(root)
	if err != nil {
		t.Fatal(err)
	}
	check := workspacePathCheck(ws)

	for _, word := range []string{
		"link/../x",
		"link/../.aws/credentials",
		filepath.Join(root, "link") + "/../x",
		filepath.Join(ws.CanonicalRoot, "link") + "/../x",
	} {
		if check(word) {
			t.Errorf("check(%q) passed, want a refusal", word)
		}
	}
	if !check("plain/x") {
		t.Error("an ordinary word did not pass")
	}
}

// TestWildcardAllowThroughPolicy: the milestone 6 acceptance test, through the
// App's own policy: `cat *.md` is allowed for README.md and asks for .env.md; a
// trailing-star entry asks for a path outside the workspace.
func TestWildcardAllowThroughPolicy(t *testing.T) {
	a, _ := denyApp(t, func(p *config.PolicyConfig) {
		p.Allow = []string{"cat *.md", "make *"}
	})
	pol := a.policy()
	for _, tc := range []struct {
		argv []string
		want policy.Decision
	}{
		{[]string{"cat", "README.md"}, policy.DecisionAllow},
		{[]string{"cat", ".env.md"}, policy.DecisionAskUser},
		{[]string{"cat", "docs/a.md"}, policy.DecisionAskUser},
		{[]string{"make", "build"}, policy.DecisionAllow},
		{[]string{"make", "-C", "sub"}, policy.DecisionAllow},
		{[]string{"make", "-C", "../other"}, policy.DecisionAskUser},
		{[]string{"make", "/etc/passwd"}, policy.DecisionAskUser},
		{[]string{"make", "~/x"}, policy.DecisionAskUser},
		{[]string{"make", ".env"}, policy.DecisionAskUser},
	} {
		if got, reason := pol.ForCommand(tc.argv); got != tc.want {
			t.Errorf("ForCommand(%q) = %v (%s), want %v", tc.argv, got, reason, tc.want)
		}
	}
}
