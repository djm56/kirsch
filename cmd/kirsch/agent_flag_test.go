package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/app"
	"github.com/djm56/kirsch/internal/command"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tui"
	"github.com/djm56/kirsch/internal/workspace"
)

// TestAgentDirs: entry point agentDirs. The global directory follows
// XDG_CONFIG_HOME, then the home, and is empty with neither, exactly as
// commandDirs resolves the commands one beside it; the project one is under the
// workspace root. The control is commandDirs on the same inputs, whose parent
// directory must be the same.
func TestAgentDirs(t *testing.T) {
	for _, c := range []struct{ name, xdg, home, wantGlobal string }{
		{"xdg wins", "/x/cfg", "/h", "/x/cfg/kirsch/agents"},
		{"home fallback", "", "/h", "/h/.config/kirsch/agents"},
		{"neither", "", "", ""},
	} {
		global, project := agentDirs("/ws", c.xdg, c.home)
		if global != c.wantGlobal {
			t.Errorf("%s: global = %q, want %q", c.name, global, c.wantGlobal)
		}
		if project != "/ws/.kirsch/agents" {
			t.Errorf("%s: project = %q, want /ws/.kirsch/agents", c.name, project)
		}
		cmds, _ := commandDirs("/ws", c.xdg, c.home)
		if (cmds == "") != (global == "") || (cmds != "" && filepath.Dir(cmds) != filepath.Dir(global)) {
			t.Errorf("%s: agents dir %q is not beside commands dir %q", c.name, global, cmds)
		}
	}
}

// agentApp builds an App over a built-in config for startAgents tests, with its
// session state under a temp dir.
func agentApp(t *testing.T) (*app.App, string) {
	t.Helper()
	root := t.TempDir()
	ws, err := workspace.Detect(root)
	if err != nil {
		t.Fatalf("workspace.Detect: %v", err)
	}
	cfg := config.Defaults()
	cfg.Session.StorageDir = filepath.Join(t.TempDir(), "sessions")
	a := app.New(ws, cfg, telemetry.Disabled())
	t.Cleanup(a.Close)
	return a, ws.Root
}

// TestStartAgents (T8): entry point startAgents, which run calls before the TUI
// is built. "review" and "none" are accepted; with the flag not given nothing is
// chosen; an unknown name and an empty one return an error that names --agent
// and lists the known names with "none" first and a global profile among them. A
// profile in the global folder is found, which shows the folder is read.
func TestStartAgents(t *testing.T) {
	xdg := t.TempDir()
	agents := filepath.Join(xdg, "kirsch", "agents")
	if err := os.MkdirAll(agents, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agents, "tidy.md"), []byte("---\ndescription: d\n---\nbody\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		set       bool
		agent     string
		wantAgent string
		wantErr   string
	}{
		{"review", true, "review", "review", ""},
		{"none", true, "none", "", ""},
		{"global profile", true, "tidy", "tidy", ""},
		{"flag not given", false, "", "", ""},
		{"unknown name", true, "nope", "", `--agent: unknown agent "nope"; the agents are: none, review, tidy`},
		{"empty value", true, "", "", `--agent: unknown agent ""; the agents are: none, review, tidy`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, root := agentApp(t)
			// run sets the key lookup before it calls startAgents; the review
			// profile's quick role follows the main endpoint, whose key is checked.
			a.SetGetenv(func(string) string { return "k" })
			warns, err := startAgents(a, root, xdg, "/nonexistent-home", tc.set, tc.agent)
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
			} else if err != nil {
				t.Fatalf("error = %v", err)
			}
			if len(warns) != 0 {
				t.Errorf("warnings = %q", warns)
			}
			if got := a.ActiveModelInfo().Agent; got != tc.wantAgent {
				t.Errorf("agent in use = %q, want %q", got, tc.wantAgent)
			}
		})
	}
}

// TestStartAgentsRefusesProfileWithKeylessEndpoint: entry point startAgents,
// which run calls before the TUI is built, with no API key resolving. A profile
// whose quick role follows the main endpoint (review) stops start-up with an error
// that names --agent, the agent and the endpoint, and leaves no profile in use.
// The controls run through the same entry point with the same keyless App: "none"
// and a global profile that names no quick role both start, so the refusal is
// about the quick role's endpoint and not about a missing key in general.
func TestStartAgentsRefusesProfileWithKeylessEndpoint(t *testing.T) {
	xdg := t.TempDir()
	agents := filepath.Join(xdg, "kirsch", "agents")
	if err := os.MkdirAll(agents, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agents, "tidy.md"), []byte("---\ndescription: d\n---\nbody\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		agent   string
		wantErr []string
	}{
		{"quick-role profile", "review", []string{"--agent", "agent review", `endpoint "opencode"`, "OPENCODE_API_KEY"}},
		{"none (control)", "none", nil},
		{"no quick role (control)", "tidy", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, root := agentApp(t)
			a.SetGetenv(func(string) string { return "" })
			_, err := startAgents(a, root, xdg, "/nonexistent-home", true, tc.agent)
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("error = %v, want none", err)
				}
				return
			}
			if err == nil {
				t.Fatal("no error")
			}
			for _, w := range tc.wantErr {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
			if got := a.ActiveModelInfo().Agent; got != "" {
				t.Errorf("agent in use after the refusal = %q, want none", got)
			}
		})
	}
}

// TestRunStartRefusesUnknownAgent (T8): entry point run with no subcommand, the
// normal start, against a real repository. An unknown --agent exits with an error
// that names --agent and lists the known names, before the TUI is built; so does
// an empty value. The assertion's second clause, that the listing holds "review",
// the built-in, shows the list is built from the loaded profiles; it is part of
// the same check and not a separate control run.
func TestRunStartRefusesUnknownAgent(t *testing.T) {
	repo := gitRepoOrSkip(t)
	for _, arg := range []string{"--agent=nope", "--agent="} {
		isolatedEnv(t)
		var stdout, stderr bytes.Buffer
		err := run([]string{"--workspace", repo, arg}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "--agent") || !strings.Contains(err.Error(), "none, review") {
			t.Errorf("run(%s) = %v, want an error naming --agent and listing none, review", arg, err)
		}
	}
}

// TestUsageTextListsAgentFlag: entry point run with --help. The help text names
// --agent and says "none" means no profile.
func TestUsageTextListsAgentFlag(t *testing.T) {
	t.Chdir(t.TempDir())
	var stdout, stderr bytes.Buffer
	if err := run([]string{"--help"}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), `--agent <name>      use this agent profile for this run; "none" means no profile`) {
		t.Errorf("help lacks --agent:\n%s", stdout.String())
	}
}

// TestWireCallbacksWiresAgentPicker: entry point wireCallbacks, the production
// wiring. Model.AgentChoices returns the App's rows, "none" first and current,
// with the source and description; Model.SetAgent reaches the App: an unknown name
// returns its error and leaves the agent alone (the absence check), and "review",
// the control through the same callback, succeeds and shows in what
// ActiveModelInfo hands the TUI.
func TestWireCallbacksWiresAgentPicker(t *testing.T) {
	a, root := agentApp(t)
	if _, err := startAgents(a, root, t.TempDir(), "", false, ""); err != nil {
		t.Fatal(err)
	}
	// The review profile uses the quick role, which follows the main endpoint
	// here, so SetAgent checks that endpoint's key.
	a.SetGetenv(func(string) string { return "k" })
	m := tui.New(tui.Options{Caps: tui.Caps{Colour: false, Unicode: false}})
	if m.AgentChoices != nil || m.SetAgent != nil {
		t.Fatal("setup: a fresh model already has the agent callbacks wired, so this test proves nothing")
	}
	wireCallbacks(&m, a, telemetry.Disabled())

	got := m.AgentChoices()
	if len(got) != 2 || got[0] != (tui.AgentChoice{Name: "none", Description: "no profile", Current: true}) ||
		got[1].Name != "review" || got[1].Source != "built-in" || got[1].Current || got[1].Description == "" {
		t.Errorf("AgentChoices = %+v", got)
	}
	if err := m.SetAgent("ghost"); err == nil || !strings.Contains(err.Error(), `"ghost"`) {
		t.Errorf("SetAgent(ghost) = %v, want the App's error", err)
	}
	if name := a.ActiveModelInfo().Agent; name != "" {
		t.Errorf("agent after the refused switch = %q, want none", name)
	}
	if err := m.SetAgent("review"); err != nil {
		t.Fatalf("SetAgent(review) = %v", err)
	}
	if name := a.ActiveModelInfo().Agent; name != "review" {
		t.Errorf("agent after the switch = %q, want review", name)
	}
}

// TestReloaderRereadsProfilesAfterCommands: entry point reloader, the function
// run gives the TUI as Reload. It returns the commands' own warnings first and
// then the profiles'. A profile in use whose file is deleted is dropped by the
// reload, and the returned warnings say so. The control is the same reload
// before the delete, which warns of nothing.
func TestReloaderRereadsProfilesAfterCommands(t *testing.T) {
	a, root := agentApp(t)
	xdg := t.TempDir()
	agents := filepath.Join(xdg, "kirsch", "agents")
	if err := os.MkdirAll(agents, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(agents, "tidy.md")
	if err := os.WriteFile(file, []byte("---\ndescription: d\n---\nbody\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := startAgents(a, root, xdg, "", true, "tidy"); err != nil {
		t.Fatal(err)
	}
	commandWarning := "a command warning"
	reload := reloader(func() ([]command.Command, []string) { return nil, []string{commandWarning} }, a)

	_, warns := reload()
	if len(warns) != 1 || warns[0] != commandWarning {
		t.Fatalf("warnings before the delete = %q, want only the commands' (control)", warns)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	_, warns = reload()
	if len(warns) != 2 || warns[0] != commandWarning || warns[1] != `agent "tidy" no longer loads; using none` {
		t.Errorf("warnings after the delete = %q", warns)
	}
	if name := a.ActiveModelInfo().Agent; name != "" {
		t.Errorf("agent after the reload = %q, want none", name)
	}
}
