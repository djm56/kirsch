package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/tool"
)

// TestDenyRefusedNoticesTakeOnlyDenyRefusals: of the warnings Load returns, only a
// refused policy.deny entry becomes a notice here. A refused policy.allow entry
// fails closed and keeps its own route, and other kinds are not touched.
func TestDenyRefusedNoticesTakeOnlyDenyRefusals(t *testing.T) {
	warnings := []config.Warning{
		{File: "p.toml", Key: "policy.allow", Kind: config.WarnAllowRefused, Msg: `policy.allow entry "x" refused: bad`},
		{File: "p.toml", Key: "policy.deny", Kind: config.WarnAllowRefused, Msg: `policy.deny entry "*" refused: bad`},
		{File: "p.toml", Key: "agent.max_tool_rounds", Kind: config.WarnLimitIgnored, Msg: "out of range"},
	}
	got := denyRefusedNotices(warnings)
	if len(got) != 1 || !strings.Contains(got[0], `policy.deny entry "*" refused`) {
		t.Fatalf("notices = %q, want exactly the deny refusal", got)
	}
}

// TestDenyRefusedNoticeEscapesControlCharacters: a refused deny entry holding an
// escape sequence reaches the start-up notices through the real Load and buildApp
// path, and is shown quoted: no raw escape byte, the \x1b spelling instead.
func TestDenyRefusedNoticeEscapesControlCharacters(t *testing.T) {
	// The first word holds "[", so the entry is refused as a wildcard command name.
	e := newTrustEnv(t, "[policy]\ndeny = [\"\\u001b[2Jrm *\"]\n")
	_, notices, _ := startup(t, e)
	if !anyContains(notices, "policy.deny", "refused") {
		t.Fatalf("no start-up notice for the refused deny entry: %q", notices)
	}
	for _, n := range notices {
		if strings.ContainsRune(n, 0x1b) {
			t.Errorf("notice holds a raw escape byte: %q", n)
		}
	}
	if !anyContains(notices, `\x1b`) {
		t.Errorf("the escape sequence is not shown quoted: %q", notices)
	}
}

// TestUntrustedProjectDenyBeatsGlobalAllowEndToEnd: an untrusted project config
// holds deny = ["git push *"] and the global config allows "git push *". Through
// the real Load, buildApp and run_command path, git push origin main is refused
// without asking: a project deny needs no trust and wins over an allow.
func TestUntrustedProjectDenyBeatsGlobalAllowEndToEnd(t *testing.T) {
	e := newTrustEnv(t, "[policy]\ndeny = [\"git push *\"]\n")
	global := filepath.Join(e.cfgHome, "kirsch", "config.toml")
	body := fmt.Sprintf("[session]\nstorage_dir = %q\n[policy]\nallow = [\"git push *\"]\n", filepath.Join(e.dataRoot, "sessions"))
	if err := os.WriteFile(global, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	a, _, _ := startup(t, e)
	asked, res := runCommandAsks(t, a, "git", "push", "origin", "main")
	if asked || res.OK || res.Error == nil || res.Error.Kind != tool.KindPolicyDenied {
		t.Errorf("asked = %v, result = %+v, want policy_denied without asking", asked, res)
	}
}
