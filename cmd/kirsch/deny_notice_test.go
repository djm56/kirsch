package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/tool"
	"github.com/djm56/kirsch/internal/workspace"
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

// TestDenyListIgnoredNoticeEndToEnd: a project policy.deny that is not a list of
// strings is dropped whole by Load, and through the real Load and buildApp path the
// start-up notices say so. A list with one non-string element is dropped whole too,
// so its good entry is lost, and the notice covers it.
func TestDenyListIgnoredNoticeEndToEnd(t *testing.T) {
	for name, body := range map[string]string{
		"a string":               "[policy]\ndeny = \"git push *\"\n",
		"a list with an integer": "[policy]\ndeny = [\"git push *\", 5]\n",
	} {
		t.Run(name, func(t *testing.T) {
			e := newTrustEnv(t, body)
			_, notices, cfg := startup(t, e)
			if len(cfg.Policy.Deny) != 0 {
				t.Errorf("Deny = %q, want none (the list is dropped whole)", cfg.Policy.Deny)
			}
			if !anyContains(notices, "policy.deny must be a list of strings", "whole deny list from this file was ignored") {
				t.Fatalf("no start-up notice for the ignored deny list: %q", notices)
			}
			for _, n := range notices {
				if strings.Contains(n, "whole deny list") && strings.Count(n, "ignored") != 1 {
					t.Errorf("notice says \"ignored\" %d times, want once: %q", strings.Count(n, "ignored"), n)
				}
			}
		})
	}
}

// TestTrustWarnsOfWrongTypeProjectDeny: `kirsch trust` reports a project
// policy.deny that Load dropped whole for its type, as the start-up notice does,
// on stderr and with the word "ignored" once. A control run with a well-formed
// deny list prints no such warning, so the check is not satisfied by any stderr.
func TestTrustWarnsOfWrongTypeProjectDeny(t *testing.T) {
	bad := newTrustEnv(t, "[policy]\ndeny = \"git push *\"\n")
	_, stderr, err := runTrustCmd(t, bad, "n\n")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, "policy.deny must be a list of strings") || !strings.Contains(stderr, "whole deny list from this file was ignored") {
		t.Errorf("stderr = %q, want the wrong-type deny warning", stderr)
	}
	if n := strings.Count(stderr, "ignored"); n != 1 {
		t.Errorf("stderr says \"ignored\" %d times, want once: %q", n, stderr)
	}

	good := newTrustEnv(t, "[policy]\ndeny = [\"git push *\"]\n")
	_, stderr, err = runTrustCmd(t, good, "n\n")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stderr, "policy.deny") {
		t.Errorf("a well-formed deny list gave a warning: %q", stderr)
	}
}

// TestDenyListIgnoredNoticeEscapesControlCharacters: the file path in the notice
// goes through visible, so a control character in it is shown quoted.
func TestDenyListIgnoredNoticeEscapesControlCharacters(t *testing.T) {
	got := denyListIgnoredNotices([]config.Warning{
		{File: "a\x1b[2Jb/config.toml", Key: "policy.deny", Kind: config.WarnProjectIgnored, Msg: "policy.deny must be a list of strings; ignored"},
		{File: "p.toml", Key: "context.project_files", Kind: config.WarnProjectIgnored, Msg: "other"},
	})
	if len(got) != 1 || strings.ContainsRune(got[0], 0x1b) || !strings.Contains(got[0], `\x1b`) {
		t.Fatalf("notices = %q, want one with the escape shown quoted", got)
	}
}

// TestGlobalDenyWrongTypeFailsLoud: a global policy.deny of the wrong type is not
// dropped quietly. It is a decode error, so loadStartConfig fails and the program
// does not start; it needs no start notice. A project file of the same shape is
// the case that does (TestDenyListIgnoredNoticeEndToEnd). A control run with a
// well-formed global deny list loads, and the error of each wrong-type run must
// name policy.deny, so an unrelated load error does not pass for this one.
func TestGlobalDenyWrongTypeFailsLoud(t *testing.T) {
	load := func(t *testing.T, deny string) error {
		t.Helper()
		e := newTrustEnv(t, "")
		global := filepath.Join(e.cfgHome, "kirsch", "config.toml")
		body := fmt.Sprintf("[session]\nstorage_dir = %q\n[policy]\ndeny = %s\n", filepath.Join(e.dataRoot, "sessions"), deny)
		if err := os.WriteFile(global, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		ws, err := workspace.Detect(e.dir)
		if err != nil {
			t.Fatal(err)
		}
		home, _ := os.UserHomeDir()
		_, _, err = loadStartConfig(ws, home)
		return err
	}

	if err := load(t, `["git push *"]`); err != nil {
		t.Fatalf("control: a well-formed global policy.deny failed to load: %v", err)
	}
	for name, deny := range map[string]string{"a string": `"git push *"`, "a list with an integer": `["git push *", 5]`} {
		t.Run(name, func(t *testing.T) {
			err := load(t, deny)
			if err == nil {
				t.Fatal("loadStartConfig succeeded; a wrong-type global policy.deny must be a load error")
			}
			if !strings.Contains(err.Error(), "deny") {
				t.Errorf("load error %q does not name the deny key", err)
			}
		})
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
