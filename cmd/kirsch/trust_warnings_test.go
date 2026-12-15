package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/command"
)

// linkCommandsDir makes e's .kirsch/commands a symlink to another folder, the
// case the enumeration refuses whole with a warning.
func linkCommandsDir(t *testing.T, e trustEnv) {
	t.Helper()
	target := t.TempDir()
	if err := os.MkdirAll(filepath.Join(e.dir, ".kirsch"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(e.dir, ".kirsch", "commands")); err != nil {
		t.Skipf("cannot make a symlink here: %v", err)
	}
}

// startWarnings runs what run() does with the enumeration's warnings: loads the
// commands from the state, then joins and caps the warnings (startupWarnings). It
// returns the state and the command warnings shown at start.
func startWarnings(t *testing.T, e trustEnv) (projectState, []string) {
	t.Helper()
	_, st, _, _ := startupState(t, e)
	globalCmds, projectCmds := commandDirs(e.dir, os.Getenv("XDG_CONFIG_HOME"), "")
	_, loaderWarns := commandLoader(globalCmds, st.commandFiles(projectCmds))()
	cmds, _ := startupWarnings(st, loaderWarns, nil)
	return st, cmds
}

// requireLinkWarning fails the test unless warns holds one warning about the
// symlinked commands folder.
func requireLinkWarning(t *testing.T, warns []string) {
	t.Helper()
	for _, w := range warns {
		if strings.Contains(w, "symlink") {
			return
		}
	}
	t.Errorf("no start-up warning about the linked commands folder in %q", warns)
}

// TestStartupWarningsReachTheUserInEveryTrustState: entry point startupState and
// startupWarnings. A symlinked .kirsch/commands is skipped with a warning, and the
// start shows it when the covered set is empty, when the set holds other files and
// is not trusted, and when it is trusted. It never loads anything or changes the
// trust answer.
func TestStartupWarningsReachTheUserInEveryTrustState(t *testing.T) {
	t.Run("empty set", func(t *testing.T) {
		e := newTrustEnv(t, "")
		linkCommandsDir(t, e)
		st, warns := startWarnings(t, e)
		if len(st.Set) != 0 || st.Trusted {
			t.Fatalf("control: set %d files, trusted %v, want an empty untrusted set", len(st.Set), st.Trusted)
		}
		requireLinkWarning(t, warns)
	})
	t.Run("untrusted with other files", func(t *testing.T) {
		e := newTrustEnv(t, "")
		linkCommandsDir(t, e)
		writeProjectFile(t, e.dir, ".kirsch/agents/helper.md", "---\ndescription: x\n---\nbody\n")
		st, warns := startWarnings(t, e)
		if len(st.Set) != 1 || st.Trusted {
			t.Fatalf("control: set %d files, trusted %v, want one untrusted file", len(st.Set), st.Trusted)
		}
		requireLinkWarning(t, warns)
	})
	t.Run("trusted", func(t *testing.T) {
		e := newTrustEnv(t, "")
		linkCommandsDir(t, e)
		writeProjectFile(t, e.dir, ".kirsch/agents/helper.md", "---\ndescription: x\n---\nbody\n")
		if _, _, err := runTrustCmd(t, e, "y\n"); err != nil {
			t.Fatal(err)
		}
		st, warns := startWarnings(t, e)
		if !st.Trusted {
			t.Fatal("control: the set was not trusted")
		}
		requireLinkWarning(t, warns)
	})
}

// TestStartupWarningsKeepAgentFolderApart: the warnings for .kirsch/agents are
// returned with the agent profile warnings (logged under "agents"), not with the
// commands'.
func TestStartupWarningsKeepAgentFolderApart(t *testing.T) {
	st := projectState{
		EnumCommandWarnings: []string{"cmd skipped"},
		EnumAgentWarnings:   []string{"agent skipped"},
	}
	cmds, agents := startupWarnings(st, []string{"loader cmd"}, []string{"loader agent"})
	if got, want := strings.Join(cmds, "|"), "cmd skipped|loader cmd"; got != want {
		t.Errorf("command warnings = %q, want %q", got, want)
	}
	if got, want := strings.Join(agents, "|"), "agent skipped|loader agent"; got != want {
		t.Errorf("agent warnings = %q, want %q", got, want)
	}
}

// TestStartupWarningsAreCapped: entry point startupWarnings. When both the
// enumeration and the loader overflow, each folder's list is still at most
// command.MaxWarnings plus one summary line that counts the rest (amendment 111
// (7)). At the cap there is no summary line.
func TestStartupWarningsAreCapped(t *testing.T) {
	many := func(prefix string, n int) []string {
		var out []string
		for i := 0; i < n; i++ {
			out = append(out, fmt.Sprintf("%s %d", prefix, i))
		}
		return out
	}
	st := projectState{
		EnumCommandWarnings: many("enum cmd", 65),
		EnumAgentWarnings:   many("enum agent", 65),
	}
	cmds, agents := startupWarnings(st, many("load cmd", 21), many("load agent", 21))
	if len(cmds) != command.MaxWarnings+1 || cmds[command.MaxWarnings] != "66 more command warnings not shown" {
		t.Errorf("commands: %d warnings, last %q; want %d, last %q", len(cmds), cmds[len(cmds)-1], command.MaxWarnings+1, "66 more command warnings not shown")
	}
	if len(agents) != command.MaxWarnings+1 || agents[command.MaxWarnings] != "66 more agent warnings not shown" {
		t.Errorf("agents: %d warnings, last %q; want %d, last %q", len(agents), agents[len(agents)-1], command.MaxWarnings+1, "66 more agent warnings not shown")
	}
	if cmds[0] != "enum cmd 0" {
		t.Errorf("first warning = %q, want the enumeration's first", cmds[0])
	}

	// Control: exactly at the cap gives no summary line.
	cmds, _ = startupWarnings(projectState{EnumCommandWarnings: many("e", 5)}, many("l", command.MaxWarnings-5), nil)
	if len(cmds) != command.MaxWarnings {
		t.Errorf("at the cap: %d warnings, want %d", len(cmds), command.MaxWarnings)
	}
}

// TestStartupWarningsQuoteControlCharacters: a control character in an
// enumeration warning (a path from the repository) is shown quoted.
func TestStartupWarningsQuoteControlCharacters(t *testing.T) {
	st := projectState{EnumCommandWarnings: []string{"bad \x1b[2J name"}}
	cmds, _ := startupWarnings(st, nil, nil)
	if len(cmds) != 1 || strings.ContainsRune(cmds[0], 0x1b) {
		t.Errorf("warnings = %q, want the escape character quoted", cmds)
	}
}
