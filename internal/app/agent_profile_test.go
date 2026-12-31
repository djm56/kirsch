package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/projectfiles"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tool"
	"github.com/djm56/kirsch/internal/tui"
	"github.com/djm56/kirsch/internal/workspace"
)

// agentKeys resolves every key, so no endpoint these tests use is keyless.
func agentKeys(string) string { return "k" }

// agentConfig is a config with three endpoints of distinct models: "dflt" (the
// default and so the configured main), "chosen" and "quickep". Models.Quick is
// left unset; a test that needs the quick role sets it.
func agentConfig() config.Config {
	cfg := mainRoleConfig(false)
	cfg.Provider.Endpoints["quickep"] = config.EndpointConfig{
		BaseURL: "https://quick.example", Auth: "bearer", APIKeyEnv: "QUICK_KEY", Model: "minimax-m3.1-flash", Thinking: "off",
	}
	return cfg
}

// agentEnv is an App over a config, a global agents folder the profile files are
// written to, and a fake provider that records the endpoint it was built for.
type agentEnv struct {
	*App
	t      *testing.T
	c      *collector
	fake   *provider.Fake
	built  string
	global string
}

// newAgentEnv builds an agentEnv over cfg with turns scripted turns of the
// answer "ok", and loads profiles from the files (name to content) it writes to
// the global agents folder. It returns the env and the loader's warnings.
func newAgentEnv(t *testing.T, cfg config.Config, turns int, files map[string]string) (*agentEnv, []string) {
	t.Helper()
	c := newCollector(-1)
	a := testAppWithConfig(t, cfg, c)
	t.Cleanup(a.Close)
	scripted := make([]provider.Turn, turns)
	for i := range scripted {
		scripted[i] = provider.Turn{Text: "ok"}
	}
	e := &agentEnv{App: a, t: t, c: c, fake: provider.NewFake(scripted...), global: filepath.Join(t.TempDir(), "agents")}
	a.providerBuilder = recordingBuilder(&e.built, e.fake)
	a.SetGetenv(agentKeys)
	if err := os.MkdirAll(e.global, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		e.put(name, content)
	}
	a.SetAgentDirs(e.global, "")
	return e, a.LoadProfiles()
}

// put writes a profile file into the global agents folder.
func (e *agentEnv) put(name, content string) {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.global, name+".md"), []byte(content), 0o600); err != nil {
		e.t.Fatal(err)
	}
}

// profileFile builds a profile file from frontmatter lines and a body.
func profileFile(body string, lines ...string) string {
	return "---\n" + strings.Join(lines, "\n") + "\n---\n" + body + "\n"
}

// ask sends one message through App.Submit and waits for the turn to end.
func (e *agentEnv) ask(text string) {
	e.t.Helper()
	e.Submit(text, agentKeys)
	waitTurnsIdle(e.t, e.App)
}

// lastRequest returns the provider's most recent request.
func (e *agentEnv) lastRequest() provider.Request {
	e.t.Helper()
	reqs := e.fake.Requests()
	if len(reqs) == 0 {
		e.t.Fatal("the provider received no request")
	}
	return reqs[len(reqs)-1]
}

// toolNames returns the names of the tool definitions in req, in order.
func toolNames(req provider.Request) []string {
	out := []string{}
	for _, d := range req.Tools {
		out = append(out, d.Name)
	}
	return out
}

// systemText joins the system blocks of req.
func systemText(req provider.Request) string {
	var b strings.Builder
	for _, s := range req.System {
		b.WriteString(s.Text)
	}
	return b.String()
}

// agentMustSet switches to name and fails the test on an error.
func agentMustSet(t *testing.T, a *App, name string) {
	t.Helper()
	if err := a.SetAgent(name); err != nil {
		t.Fatalf("SetAgent(%q) = %v", name, err)
	}
}

// profileSet is the profile files the tests share: a read-only custom profile
// with no tools list, one with a tools list, a careful and a default one.
func profileSet() map[string]string {
	return map[string]string{
		"ro":      profileFile("Read only.", "description: custom read-only", "policy: read-only"),
		"listed":  profileFile("Listed.", "description: two tools", "tools: read_file, git_diff"),
		"careful": profileFile("Careful.", "policy: careful"),
		"plain":   profileFile("Plain.", "policy: default"),
	}
}

// TestToolsOfferedFollowProfile (T1): entry point App.Submit. For the built-in
// review profile, a read-only custom profile, a read-only custom profile whose
// tools list names apply_patch and run_command (the preset removes both, so only
// read_file is offered; git_commit is withheld from the two read-only profiles by
// the allowlist), a custom profile with a tools list and no profile, the
// tool definitions in the provider's request equal Profile.AllowedTools over the
// registry's names exactly, and equal the literal list written out for that case.
// The no-profile row is the control: it offers all eight registry tools,
// git_commit included, so a list that has been cut is not the registry's natural
// size.
func TestToolsOfferedFollowProfile(t *testing.T) {
	all := []string{"apply_patch", "git_commit", "git_diff", "git_status", "list_files", "read_file", "run_command", "search_code"}
	for _, tc := range []struct {
		name string
		want []string
	}{
		{"review", []string{"git_diff", "git_status", "list_files", "read_file", "search_code"}},
		{"ro", []string{"git_diff", "git_status", "list_files", "read_file", "search_code"}},
		{"ro-listed", []string{"read_file"}},
		{"listed", []string{"git_diff", "read_file"}},
		{agent.NoneName, all},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := profileSet()
			files["ro-listed"] = profileFile("RO listed.", "policy: read-only", "tools: read_file, apply_patch, run_command")
			e, warns := newAgentEnv(t, agentConfig(), 1, files)
			if len(warns) != 0 {
				t.Fatalf("profile warnings: %q", warns)
			}
			agentMustSet(t, e.App, tc.name)
			e.ask("hi")
			got := toolNames(e.lastRequest())
			if !slices.Equal(got, tc.want) {
				t.Errorf("tools offered = %v, want %v", got, tc.want)
			}
			if p, ok := e.activeProfile(); ok {
				if want := p.AllowedTools(e.reg.Names()); !slices.Equal(got, want) {
					t.Errorf("tools offered = %v, AllowedTools = %v", got, want)
				}
			}
		})
	}
}

// spyTool stands in for a registered tool and counts its Invoke calls.
type spyTool struct {
	tool.Tool
	calls atomic.Int32
}

// Invoke counts the call and reports success.
func (s *spyTool) Invoke(ctx context.Context, raw json.RawMessage) tool.Result {
	s.calls.Add(1)
	return tool.Result{OK: true, Content: "spy ran"}
}

// spyOn replaces the registered tool called name with a spy over it.
func spyOn(t *testing.T, a *App, name string) *spyTool {
	t.Helper()
	real, ok := a.reg.Get(name)
	if !ok {
		t.Fatalf("no tool %q is registered", name)
	}
	s := &spyTool{Tool: real}
	a.reg.Register(s)
	return s
}

// toolResultFor returns the content and error flag of the tool_result for callID
// in req.
func toolResultFor(t *testing.T, req provider.Request, callID string) (string, bool) {
	t.Helper()
	r := findToolResult(t, req, callID)
	return r.Content, r.IsError
}

// completedMsgs returns the ToolCompletedMsgs the env's App sent.
func (e *agentEnv) completedMsgs() []tui.ToolCompletedMsg {
	var out []tui.ToolCompletedMsg
	for _, m := range e.c.snapshot() {
		if tc, ok := m.(tui.ToolCompletedMsg); ok {
			out = append(out, tc)
		}
	}
	return out
}

// TestRefusalOfWithheldTool (T2): entry point App.Submit, which runs the agent
// loop and toolExecutor.Invoke. Under the review profile the model calls
// apply_patch, a registered tool the profile withholds: the call gets a tool
// error carrying agent.Profile.RefusalText("apply_patch") and the spy standing in
// for apply_patch is never invoked. The control is the same call with no profile,
// which reaches the spy. A call to "nosuchtool", which the registry does not
// hold, takes the loop's unknown-tool path and its text never comes from
// RefusalText. The tools-list case checks the other reason text.
func TestRefusalOfWithheldTool(t *testing.T) {
	patchCall := provider.ToolCall{ID: "c1", Name: "apply_patch", Input: []byte(`{"changes":[]}`)}
	run := func(t *testing.T, profile string, call provider.ToolCall) (*agentEnv, *spyTool) {
		e, _ := newAgentEnv(t, agentConfig(), 2, profileSet())
		e.fake = provider.NewFake(provider.Turn{ToolCalls: []provider.ToolCall{call}}, provider.Turn{Text: "done"})
		e.providerBuilder = recordingBuilder(&e.built, e.fake)
		var spy *spyTool
		if _, held := e.reg.Get(call.Name); held {
			spy = spyOn(t, e.App, call.Name)
		}
		agentMustSet(t, e.App, profile)
		e.ask("change it")
		return e, spy
	}

	t.Run("withheld by read-only", func(t *testing.T) {
		e, spy := run(t, "review", patchCall)
		want := agent.Builtin()[0].RefusalText("apply_patch")
		if want != "apply_patch is not available in agent review (read-only)" {
			t.Fatalf("control: RefusalText = %q", want)
		}
		if n := spy.calls.Load(); n != 0 {
			t.Errorf("apply_patch ran %d times under review", n)
		}
		content, isErr := toolResultFor(t, e.lastRequest(), "c1")
		if !isErr || content != "policy_denied: "+want {
			t.Errorf("tool result = %q (error %v), want the policy_denied line holding %q", content, isErr, want)
		}
		done := e.completedMsgs()
		if len(done) != 1 || done[0].OK || done[0].ErrorKind != "policy_denied" || done[0].ErrorMsg != want {
			t.Errorf("ToolCompletedMsgs = %+v, want one failed card whose message is %q", done, want)
		}
	})
	t.Run("same call with no profile reaches the tool (control)", func(t *testing.T) {
		_, spy := run(t, agent.NoneName, patchCall)
		if n := spy.calls.Load(); n != 1 {
			t.Errorf("apply_patch ran %d times with no profile, want 1", n)
		}
	})
	t.Run("withheld by the tools list", func(t *testing.T) {
		e, spy := run(t, "listed", provider.ToolCall{ID: "c1", Name: "git_status", Input: []byte(`{}`)})
		want := "git_status is not available in agent listed (not in its tools list)"
		if n := spy.calls.Load(); n != 0 {
			t.Errorf("git_status ran %d times", n)
		}
		if content, _ := toolResultFor(t, e.lastRequest(), "c1"); content != "policy_denied: "+want {
			t.Errorf("tool result = %q, want %q", content, "policy_denied: "+want)
		}
	})
	t.Run("name the registry does not hold", func(t *testing.T) {
		e, _ := run(t, "review", provider.ToolCall{ID: "c1", Name: "nosuchtool", Input: []byte(`{}`)})
		content, isErr := toolResultFor(t, e.lastRequest(), "c1")
		if !isErr || !strings.HasPrefix(content, `unknown tool "nosuchtool"; available tools are: `) {
			t.Errorf("tool result = %q, want the unknown-tool text", content)
		}
		if strings.Contains(content, "is not available in agent") {
			t.Errorf("tool result %q came from RefusalText", content)
		}
		if done := e.completedMsgs(); len(done) != 0 {
			t.Errorf("an unknown name made %d tool cards, want none (the agent loop answers it)", len(done))
		}
	})
}

// strictness is what a policy does, read through the App: whether each of the
// fields marked "asks" does, and whether a session grant is on offer.
type strictness struct {
	patchAsks    bool // ForPatch asks
	commandAsks  bool // a command in no allowlist asks
	allowlistAsk bool // a command only the configured allowlist names asks
	builtinAsks  bool // "go test", which policy.New always allowlists, asks
	grantable    bool // a session grant may be offered for a command
}

// readStrictness reads the policy the App consults, and checks that the policy
// the run_command tool holds gives the same two decisions.
func readStrictness(t *testing.T, a *App) strictness {
	t.Helper()
	pol := a.policy()
	rc, ok := a.reg.Get("run_command")
	if !ok {
		t.Fatal("no run_command tool")
	}
	held := rc.(*tool.RunCommand).Policy
	for _, argv := range [][]string{{"unlisted-cmd"}, {"make", "build"}, {"go", "test"}} {
		d1, _ := pol.ForCommand(argv)
		d2, _ := held.ForCommand(argv)
		if d1 != d2 {
			t.Fatalf("the tool's policy decides %v for %v where the App's policy decides %v", d2, argv, d1)
		}
	}
	// A plain edit of an ordinary file: it asks at the level ask and is allowed at
	// edits and above, unless the policy is forced to ask (a stricter profile).
	patch, _ := pol.ForPatch(policy.PatchDescription{
		Files:        []policy.PatchFile{{Op: policy.PatchModify, Path: "src/a.go"}},
		ChangedLines: 1,
	})
	cmd, _ := pol.ForCommand([]string{"unlisted-cmd"})
	listed, _ := pol.ForCommand([]string{"make", "build"})
	builtin, _ := pol.ForCommand([]string{"go", "test"})
	return strictness{
		patchAsks:    patch == policy.DecisionAskUser,
		commandAsks:  cmd == policy.DecisionAskUser,
		allowlistAsk: listed == policy.DecisionAskUser,
		builtinAsks:  builtin == policy.DecisionAskUser,
		grantable:    pol.CanApproveForSession(policy.OperationCommand),
	}
}

// TestPolicyNeverLooserThanConfig (T3): entry points App.SetAgent and
// App.policy, the policy every reader consults, and the policy the run_command
// tool holds. For every combination of the four config switches (patch
// approval, command approval, session grants, and whether the config names an
// allowlist entry) and each of the three presets, the policy after the switch is
// at least as strict as the same config with no profile, field by field; under
// careful and read-only it equals the strictest policy whatever the config said;
// under default it equals the config's. Strictness is read from decisions the
// App's policy gives, not from Profile.Tighten. The built-in allowlist is read
// through "go test": it is allowed without asking with no profile and under
// default (the control, in every config of the sweep: builtinAsks is false for
// them), and asks under careful and read-only, whatever the config said.
func TestPolicyNeverLooserThanConfig(t *testing.T) {
	strictest := strictness{patchAsks: true, commandAsks: true, allowlistAsk: true, builtinAsks: true, grantable: false}
	files := map[string]string{
		"p-default":  profileFile("d.", "policy: default"),
		"p-careful":  profileFile("c.", "policy: careful"),
		"p-readonly": profileFile("r.", "policy: read-only"),
	}
	loosenedSomewhere := false
	for bits := 0; bits < 16; bits++ {
		cfg := agentConfig()
		// The patch dimension is the level: ask (every patch asks) or edits (a plain
		// edit applies). The old boolean no longer decides anything (amendment 119).
		cfg.Policy.PatchApproval = "edits"
		if bits&1 != 0 {
			cfg.Policy.PatchApproval = "ask"
		}
		cfg.Policy.RequireApprovalForCommands = bits&2 != 0
		cfg.Policy.AllowSessionScopedGrants = bits&4 != 0
		if bits&8 != 0 {
			cfg.Policy.Allow = []string{"make build"}
		}
		t.Run(fmt.Sprintf("config-%04b", bits), func(t *testing.T) {
			base, _ := newAgentEnv(t, cfg, 0, nil)
			want := readStrictness(t, base.App)
			for name, preset := range map[string]string{"p-default": "default", "p-careful": "careful", "p-readonly": "read-only"} {
				e, warns := newAgentEnv(t, cfg, 0, files)
				if len(warns) != 0 {
					t.Fatalf("warnings: %q", warns)
				}
				agentMustSet(t, e.App, name)
				got := readStrictness(t, e.App)
				if (got.patchAsks || !want.patchAsks) && (got.commandAsks || !want.commandAsks) &&
					(got.allowlistAsk || !want.allowlistAsk) && (got.builtinAsks || !want.builtinAsks) &&
					(!got.grantable || want.grantable) {
					// at least as strict in every field
				} else {
					t.Errorf("%s: policy %+v is looser than the config's %+v", preset, got, want)
				}
				switch preset {
				case "default":
					if got != want {
						t.Errorf("default: policy %+v, want the config's %+v", got, want)
					}
				default:
					if got != strictest {
						t.Errorf("%s: policy %+v, want the strictest %+v", preset, got, strictest)
					}
					if got != want {
						loosenedSomewhere = true
					}
				}
			}
		})
	}
	if !loosenedSomewhere {
		t.Error("no config in the sweep was looser than the strictest policy, so the careful and read-only rows proved nothing")
	}
}

// grantFixture is an App whose config allows session grants and approvals, with
// a session store open so the clear can be seen in the log.
func grantFixture(t *testing.T) *agentEnv {
	t.Helper()
	cfg := agentConfig()
	cfg.Policy.RequireApprovalForCommands = true
	cfg.Policy.AllowSessionScopedGrants = true
	e, _ := newAgentEnv(t, cfg, 0, profileSet())
	if err := e.StartNewSession(); err != nil {
		t.Fatal(err)
	}
	if err := e.policy().Grant(policy.OperationCommand, []string{"go", "vet"}); err != nil {
		t.Fatal(err)
	}
	return e
}

// TestGrantsDoNotSurviveIntoStrictProfiles (T4): entry points App.SetAgent,
// App.Grants and the policy the App consults. A session grant for "go vet" is
// made; after a switch to a careful or read-only profile the grant no longer
// applies, App.Grants lists none, and the clear is in the session log, so a
// resumed session does not restore it. The control is a switch to a default
// profile, which keeps the grant, and writes no clear.
func TestGrantsDoNotSurviveIntoStrictProfiles(t *testing.T) {
	argv := []string{"go", "vet", "./..."}
	for _, tc := range []struct {
		profile   string
		wantKept  bool
		wantClear int
	}{
		{"careful", false, 1},
		{"review", false, 1},
		{"plain", true, 0},
	} {
		t.Run(tc.profile, func(t *testing.T) {
			e := grantFixture(t)
			if d, _ := e.policy().ForCommand(argv); d != policy.DecisionAllow {
				t.Fatalf("control: before the switch the grant gives %v, want allow", d)
			}
			agentMustSet(t, e.App, tc.profile)
			d, _ := e.policy().ForCommand(argv)
			if kept := d == policy.DecisionAllow; kept != tc.wantKept {
				t.Errorf("after the switch the command is decided %v, want kept=%v", d, tc.wantKept)
			}
			if got := len(e.Grants()) > 0; got != tc.wantKept {
				t.Errorf("Grants() = %v, want kept=%v", e.Grants(), tc.wantKept)
			}
			cleared := linesOf(liveLog(t, e.App), "type", "approval.scopes_cleared")
			if len(cleared) != tc.wantClear {
				t.Errorf("approval.scopes_cleared lines = %d, want %d", len(cleared), tc.wantClear)
			}
			// Back to no profile: a grant cleared by a strict profile stays gone.
			agentMustSet(t, e.App, agent.NoneName)
			if got := len(e.Grants()) > 0; got != tc.wantKept {
				t.Errorf("after returning to none, Grants() = %v, want kept=%v", e.Grants(), tc.wantKept)
			}
		})
	}
}

// TestGrantClearedByStrictProfileStaysClearedOnResume: entry points App.SetAgent
// and App.ResumeLastSession, across two Apps that share one state folder. A
// grant is made and logged, the session goes through a careful profile and back
// to a default one, and a later resume does not bring the grant back, because the
// switch to careful logged the clear. The control is the same session that went
// to a default profile only, whose grant is restored by the same resume.
func TestGrantClearedByStrictProfileStaysClearedOnResume(t *testing.T) {
	for _, tc := range []struct {
		name      string
		via       string
		wantGrant bool
	}{
		{"through careful", "careful", false},
		{"default only (control)", "plain", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := agentConfig()
			cfg.Policy.RequireApprovalForCommands = true
			cfg.Policy.AllowSessionScopedGrants = true
			cfg.Session.StorageDir = filepath.Join(t.TempDir(), "sessions")

			first, _ := newAgentEnv(t, cfg, 0, profileSet())
			if err := first.StartNewSession(); err != nil {
				t.Fatal(err)
			}
			if err := first.policy().Grant(policy.OperationCommand, []string{"go", "vet"}); err != nil {
				t.Fatal(err)
			}
			first.storeMu.Lock()
			first.store.RecordScopeGranted("run_command", "go vet")
			first.storeMu.Unlock()
			agentMustSet(t, first.App, tc.via)
			agentMustSet(t, first.App, "plain")
			first.Close()

			second, _ := newAgentEnv(t, cfg, 0, profileSet())
			if err := second.ResumeLastSession(); err != nil {
				t.Fatal(err)
			}
			if got := second.agentName(); got != "plain" {
				t.Fatalf("control: resumed agent = %q, want plain", got)
			}
			if got := len(second.Grants()) > 0; got != tc.wantGrant {
				t.Errorf("after resume Grants() = %v, want a grant: %v", second.Grants(), tc.wantGrant)
			}
		})
	}
}

// TestRoleFollowsPrecedence (T5): entry points App.SetAgent, App.SetMainEndpoint,
// App.SetStartupMainEndpoint and App.Submit. A model override beats the profile's
// role, the quick role resolves as [models].quick or, when that is unset, as the
// configured main, and a profile with role main or no role leaves the configured
// main. The endpoint is read where the request goes: the endpoint the provider
// was built for and the model id in the request. The table has the override set
// and unset, the profile's role main, quick and unset, and [models].quick
// configured and unset; an override row runs with the override made before the
// profile and after it.
func TestRoleFollowsPrecedence(t *testing.T) {
	models := map[string]string{"dflt": "minimax-m3", "chosen": "claude-sonnet-5-5", "quickep": "minimax-m3.1-flash"}
	files := map[string]string{
		"r-main":  profileFile("m.", "role: main"),
		"r-quick": profileFile("q.", "role: quick"),
		"r-none":  profileFile("n.", "description: no role"),
	}
	for _, override := range []bool{false, true} {
		for _, role := range []string{"r-main", "r-quick", "r-none"} {
			for _, quickSet := range []bool{false, true} {
				orders := []string{"profile first"}
				if override {
					orders = append(orders, "override first")
				}
				for _, order := range orders {
					name := fmt.Sprintf("override=%v/%s/quick=%v/%s", override, role, quickSet, order)
					t.Run(name, func(t *testing.T) {
						cfg := agentConfig()
						if quickSet {
							cfg.Models.Quick = "quickep"
						}
						e, _ := newAgentEnv(t, cfg, 1, files)
						setOverride := func() {
							if err := e.SetMainEndpoint("chosen"); err != nil {
								t.Fatal(err)
							}
						}
						if override && order == "override first" {
							setOverride()
						}
						agentMustSet(t, e.App, role)
						if override && order == "profile first" {
							setOverride()
						}
						want := "dflt"
						switch {
						case override:
							want = "chosen"
						case role == "r-quick" && quickSet:
							want = "quickep"
						}
						e.ask("hi")
						if e.built != want {
							t.Errorf("provider built for %q, want %q", e.built, want)
						}
						if got := e.lastRequest().Model; got != models[want] {
							t.Errorf("request model %q, want %q (endpoint %s)", got, models[want], want)
						}
						if got := e.ActiveModelInfo().Endpoint; got != want {
							t.Errorf("status endpoint %q, want %q", got, want)
						}
					})
				}
			}
		}
	}
}

// TestChoosingTheProfilesEndpointIsAnOverride: entry points App.SetAgent and
// App.SetMainEndpoint. With a quick-role profile active and [models].quick set,
// choosing that same endpoint in /model is a choice that beats the profile, so it
// stays when the profile is dropped. The control is the same sequence without
// the /model choice: dropping the profile returns the main role to the
// configured main, so the kept endpoint comes from the choice.
func TestChoosingTheProfilesEndpointIsAnOverride(t *testing.T) {
	for _, choose := range []bool{true, false} {
		cfg := agentConfig()
		cfg.Models.Quick = "quickep"
		e, _ := newAgentEnv(t, cfg, 0, map[string]string{"r-quick": profileFile("q.", "role: quick")})
		agentMustSet(t, e.App, "r-quick")
		if got := e.mainEndpoint(); got != "quickep" {
			t.Fatalf("setup: with the profile the main is %q, want quickep", got)
		}
		if choose {
			if err := e.SetMainEndpoint("quickep"); err != nil {
				t.Fatal(err)
			}
		}
		agentMustSet(t, e.App, agent.NoneName)
		got := e.mainEndpoint()
		if choose && got != "quickep" {
			t.Errorf("after dropping the profile the main is %q, want quickep kept by the /model choice", got)
		}
		if !choose && got != cfg.MainEndpoint() {
			t.Errorf("control: with no /model choice the main is %q, want the configured %q", got, cfg.MainEndpoint())
		}
	}
}

// TestAgentRefusedWhenQuickEndpointHasNoKey: entry point App.SetAgent. A profile
// whose quick role resolves to an endpoint with no API key is refused with an
// error naming the endpoint and the key variables, and nothing changes. The
// control is a profile with role main, which is accepted with the same config.
func TestAgentRefusedWhenQuickEndpointHasNoKey(t *testing.T) {
	cfg := agentConfig()
	cfg.Models.Quick = "quickep"
	e, _ := newAgentEnv(t, cfg, 0, map[string]string{
		"r-quick": profileFile("q.", "role: quick"),
		"r-main":  profileFile("m.", "role: main"),
	})
	e.SetGetenv(func(k string) string {
		if k == "QUICK_KEY" || k == "KIRSCH_QUICK_KEY" {
			return ""
		}
		return "k"
	})
	err := e.SetAgent("r-quick")
	if err == nil || !strings.Contains(err.Error(), `endpoint "quickep"`) || !strings.Contains(err.Error(), "QUICK_KEY") {
		t.Fatalf("SetAgent(r-quick) = %v, want an error naming quickep and its key variables", err)
	}
	if got := e.agentName(); got != "" {
		t.Errorf("agent after the refusal = %q, want none", got)
	}
	if err := e.SetAgent("r-main"); err != nil {
		t.Errorf("SetAgent(r-main) = %v, want nil (control)", err)
	}
}

// TestOverlayAppearsOnceAndIsReplaced (T6): entry points App.SetAgent and
// App.Submit. The system prompt in the request holds exactly one
// "## Agent profile:" heading after a switch to A and exactly one after A to B,
// with B's text and not A's; after a switch to none it holds none and equals the
// prompt sent before any profile was chosen.
func TestOverlayAppearsOnceAndIsReplaced(t *testing.T) {
	const heading = "## Agent profile:"
	e, _ := newAgentEnv(t, agentConfig(), 4, map[string]string{
		"alpha": profileFile("ALPHA-OVERLAY", "description: a"),
		"beta":  profileFile("BETA-OVERLAY", "description: b"),
	})
	e.StartSession(agentKeys)

	e.ask("one")
	base := systemText(e.lastRequest())
	if base == "" || strings.Contains(base, heading) {
		t.Fatalf("control: the prompt before any profile is %q", base)
	}

	agentMustSet(t, e.App, "alpha")
	e.ask("two")
	sys := systemText(e.lastRequest())
	if n := strings.Count(sys, heading); n != 1 || !strings.Contains(sys, heading+" alpha") || !strings.Contains(sys, "ALPHA-OVERLAY") || !strings.HasPrefix(sys, strings.TrimRight(base, "\n")) {
		t.Errorf("after alpha: %d headings, prompt tail %q", n, tail(sys, 120))
	}

	agentMustSet(t, e.App, "beta")
	e.ask("three")
	sys = systemText(e.lastRequest())
	if n := strings.Count(sys, heading); n != 1 || !strings.Contains(sys, heading+" beta") || !strings.Contains(sys, "BETA-OVERLAY") || strings.Contains(sys, "ALPHA-OVERLAY") {
		t.Errorf("after beta: %d headings, prompt tail %q", n, tail(sys, 120))
	}

	agentMustSet(t, e.App, agent.NoneName)
	e.ask("four")
	if sys = systemText(e.lastRequest()); sys != base {
		t.Errorf("after none the prompt differs from the base: tail %q", tail(sys, 120))
	}
}

// tail returns the last n bytes of s.
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

// writeAgentLog writes a session log that holds events in order, each either a
// user message ("user:text"), an agent_changed ("agent:name:source") or a
// model_changed ("model:endpoint:id"), and makes it the workspace's last session.
func writeAgentLog(t *testing.T, a *App, events ...string) string {
	t.Helper()
	root, err := a.stateRoot()
	if err != nil {
		t.Fatal(err)
	}
	layout, err := session.NewLayout(root, a.ws.CanonicalRoot)
	if err != nil {
		t.Fatal(err)
	}
	path, _, err := layout.CreateSession(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	s, err := session.New(path, session.WithCadence(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		parts := strings.Split(ev, ":")
		switch parts[0] {
		case "user":
			s.Record(agent.RecordAppend, userTextMessage(parts[1]))
		case "agent":
			s.RecordAgentChanged(parts[1], parts[2])
		case "model":
			s.RecordModelChanged(parts[1], parts[2], false)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// lastAgentChanged returns the name of the last agent_changed line of the App's
// open session log, and whether there is one.
func lastAgentChanged(t *testing.T, a *App) (string, bool) {
	t.Helper()
	lines := linesOf(liveLog(t, a), "type", "agent_changed")
	if len(lines) == 0 {
		return "", false
	}
	return lines[len(lines)-1]["name"].(string), true
}

// waitNotice waits up to two seconds for the env's App to have sent a notice with
// exactly the text want, which the outbox delivers on its own goroutine.
func waitNotice(e *agentEnv, want string) bool {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if slices.Contains(e.noticeTexts(), want) {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return slices.Contains(e.noticeTexts(), want)
}

// noticeTexts returns the text of every NoticeMsg the env's App sent.
func (e *agentEnv) noticeTexts() []string {
	var out []string
	for _, m := range e.c.snapshot() {
		if n, ok := m.(tui.NoticeMsg); ok {
			out = append(out, n.Text)
		}
	}
	return out
}

// TestResumeRestoresAgent (T7): entry point App.ResumeLastSession, then
// App.Submit. A log whose last agent_changed names a profile that still loads
// restores it: the profile is in use and the next request offers its tools. The
// profile written as the control in the same log shape but with no event leaves
// none.
func TestResumeRestoresAgent(t *testing.T) {
	e, _ := newAgentEnv(t, agentConfig(), 1, profileSet())
	writeAgentLog(t, e.App, "user:hello", "agent:review:built-in")
	if err := e.ResumeLastSession(); err != nil {
		t.Fatal(err)
	}
	if got := e.agentName(); got != "review" {
		t.Fatalf("agent after resume = %q, want review", got)
	}
	e.ask("next")
	if slices.Contains(toolNames(e.lastRequest()), "apply_patch") {
		t.Errorf("the resumed review profile offered apply_patch: %v", toolNames(e.lastRequest()))
	}
	sent := e.c.snapshot()
	if i := firstMsgIndex(sent, func(m any) bool { a, ok := m.(tui.AgentChangedMsg); return ok && a.Name == "review" }); i < 0 {
		t.Errorf("no AgentChangedMsg for review among %v", sent)
	}

	ctl, _ := newAgentEnv(t, agentConfig(), 0, profileSet())
	writeAgentLog(t, ctl.App, "user:hello")
	if err := ctl.ResumeLastSession(); err != nil {
		t.Fatal(err)
	}
	if got := ctl.agentName(); got != "" {
		t.Errorf("control: agent after resuming a log with no event = %q, want none", got)
	}
}

// TestResumeVanishedAgentGivesNoticeAndNone (T7): entry point
// App.ResumeLastSession. A log whose last agent_changed names a profile that no
// longer loads gives a transcript notice naming it and the session runs with no
// profile. The control is a log naming a loaded profile, which gives no such
// notice.
func TestResumeVanishedAgentGivesNoticeAndNone(t *testing.T) {
	e, _ := newAgentEnv(t, agentConfig(), 0, profileSet())
	writeAgentLog(t, e.App, "user:hello", "agent:ghost:global")
	if err := e.ResumeLastSession(); err != nil {
		t.Fatal(err)
	}
	if got := e.agentName(); got != "" {
		t.Errorf("agent = %q, want none", got)
	}
	want := `this session last used agent "ghost", which is unavailable (no such agent); using none`
	if !waitNotice(e, want) {
		t.Errorf("notices %q lack %q", e.noticeTexts(), want)
	}

	ctl, _ := newAgentEnv(t, agentConfig(), 0, profileSet())
	writeAgentLog(t, ctl.App, "user:hello", "agent:careful:global")
	if err := ctl.ResumeLastSession(); err != nil {
		t.Fatal(err)
	}
	// "session resumed" travels in the same sequence as any agent notice would,
	// so once it has arrived the absence below is a real result.
	if !waitNotice(ctl, "session resumed") {
		t.Fatal("control: the resume notice never arrived")
	}
	for _, n := range ctl.noticeTexts() {
		if strings.Contains(n, "unavailable") {
			t.Errorf("control: a loaded profile gave the notice %q", n)
		}
	}
	if got := ctl.agentName(); got != "careful" {
		t.Errorf("control: agent = %q, want careful", got)
	}
}

// TestAgentFlagBeatsResumedEvent (T7): entry points App.SetStartupAgent and
// App.ResumeLastSession. With --agent given the log's agent_changed is not read:
// the flag's profile (or none) is in use, and the log's last agent_changed is
// then the flag's choice, so it is what the next resume restores. Without the
// flag the same log restores its own profile (the control).
func TestAgentFlagBeatsResumedEvent(t *testing.T) {
	for _, tc := range []struct {
		name     string
		flag     string
		wantName string
	}{
		{"flag names another profile", "ro", "ro"},
		{"flag none", agent.NoneName, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := newAgentEnv(t, agentConfig(), 0, profileSet())
			writeAgentLog(t, e.App, "user:hello", "agent:careful:global")
			if err := e.SetStartupAgent(tc.flag); err != nil {
				t.Fatal(err)
			}
			if err := e.ResumeLastSession(); err != nil {
				t.Fatal(err)
			}
			if got := e.agentName(); got != tc.wantName {
				t.Errorf("agent = %q, want %q", got, tc.wantName)
			}
			wantEvent := tc.flag
			if got, ok := lastAgentChanged(t, e.App); !ok || got != wantEvent {
				t.Errorf("last agent_changed = %q (present %v), want %q", got, ok, wantEvent)
			}
		})
	}
	ctl, _ := newAgentEnv(t, agentConfig(), 0, profileSet())
	writeAgentLog(t, ctl.App, "user:hello", "agent:careful:global")
	if err := ctl.ResumeLastSession(); err != nil {
		t.Fatal(err)
	}
	if got := ctl.agentName(); got != "careful" {
		t.Errorf("control: agent = %q, want careful from the log", got)
	}
}

// TestResumedStrictAgentRefusesRestoredGrants (T7): entry point
// App.ResumeLastSession. A log holding a session grant and then an agent_changed
// for a careful profile restores the profile and ends with no grant. The control
// is the same log with no agent_changed, whose grant is restored. This pins the
// end state only: the careful policy holds no grants whichever of the two steps
// ran first, so the order of restoring the profile and replaying the grants is
// not something this test can see.
func TestResumedStrictAgentRefusesRestoredGrants(t *testing.T) {
	grantLog := func(t *testing.T, a *App, withAgent bool) {
		root, _ := a.stateRoot()
		layout, err := session.NewLayout(root, a.ws.CanonicalRoot)
		if err != nil {
			t.Fatal(err)
		}
		path, _, err := layout.CreateSession(time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		s, err := session.New(path, session.WithCadence(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		s.Record(agent.RecordAppend, userTextMessage("hello"))
		s.RecordScopeGranted("run_command", "go vet")
		if withAgent {
			s.RecordAgentChanged("careful", "global")
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	cfg := agentConfig()
	cfg.Policy.RequireApprovalForCommands = true
	cfg.Policy.AllowSessionScopedGrants = true
	for _, tc := range []struct {
		withAgent bool
		wantGrant bool
	}{{true, false}, {false, true}} {
		e, _ := newAgentEnv(t, cfg, 0, profileSet())
		grantLog(t, e.App, tc.withAgent)
		if err := e.ResumeLastSession(); err != nil {
			t.Fatal(err)
		}
		if got := len(e.Grants()) > 0; got != tc.wantGrant {
			t.Errorf("withAgent=%v: Grants() = %v, want a grant: %v", tc.withAgent, e.Grants(), tc.wantGrant)
		}
	}
}

// TestSessionHoldingOnlyChoicesIsAbandoned (T7): entry points
// App.SetStartupAgent, App.StartNewSession and App.Close. A new session opened
// under --agent writes agent_changed and nothing else, and counts as empty:
// closing removes its file. The same with a model override, which writes
// model_changed too, is also removed. The controls keep the file: the same
// session with a user message, and the earlier session in every row.
func TestSessionHoldingOnlyChoicesIsAbandoned(t *testing.T) {
	for _, tc := range []struct {
		name     string
		model    bool
		message  bool
		wantKept bool
	}{
		{"agent only", false, false, false},
		{"agent and model", true, false, false},
		{"agent with a user message (control)", false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := newAgentEnv(t, agentConfig(), 0, profileSet())
			prior := writeAgentLog(t, e.App, "user:earlier")
			if err := e.SetStartupAgent("review"); err != nil {
				t.Fatal(err)
			}
			if tc.model {
				if err := e.SetStartupMainEndpoint("chosen"); err != nil {
					t.Fatal(err)
				}
			}
			if err := e.StartNewSession(); err != nil {
				t.Fatal(err)
			}
			e.storeMu.Lock()
			path := session.SessionPath(e.layout.Root, e.layout.Workspace, e.currentSessionID)
			if tc.message {
				e.store.Record(agent.RecordAppend, userTextMessage("hello"))
			}
			e.storeMu.Unlock()
			e.Close()
			_, err := os.Stat(path)
			if kept := err == nil; kept != tc.wantKept {
				t.Errorf("session file kept = %v (stat %v), want %v", kept, err, tc.wantKept)
			}
			if _, err := os.Stat(prior); err != nil {
				t.Errorf("the earlier session was lost: %v", err)
			}
		})
	}
}

// TestNewSessionKeepsAndRecordsAgent: entry points App.SetAgent and
// App.NewSession. /new keeps the profile in use and writes agent_changed as the
// first line of the new session file, so resuming it restores the profile.
func TestNewSessionKeepsAndRecordsAgent(t *testing.T) {
	e, _ := newAgentEnv(t, agentConfig(), 0, profileSet())
	if err := e.StartNewSession(); err != nil {
		t.Fatal(err)
	}
	agentMustSet(t, e.App, "review")
	if err := e.NewSession(agentKeys); err != nil {
		t.Fatal(err)
	}
	if got := e.agentName(); got != "review" {
		t.Errorf("agent after /new = %q, want review", got)
	}
	if name, ok := lastAgentChanged(t, e.App); !ok || name != "review" {
		t.Errorf("the new session's agent_changed = %q (present %v), want review", name, ok)
	}
}

// TestSetAgentWritesEventAndMessages: entry point App.SetAgent. A switch with a
// session open writes agent_changed with the name and the source, sends the TUI
// an AgentChangedMsg holding the name only, and a switch to "none" writes
// "none" and sends an empty name. Naming the profile already in use writes and
// sends nothing (the control for the writes above).
func TestSetAgentWritesEventAndMessages(t *testing.T) {
	e, _ := newAgentEnv(t, agentConfig(), 0, profileSet())
	if err := e.StartNewSession(); err != nil {
		t.Fatal(err)
	}
	agentMustSet(t, e.App, "ro")
	agentMustSet(t, e.App, "ro")
	agentMustSet(t, e.App, agent.NoneName)
	lines := linesOf(liveLog(t, e.App), "type", "agent_changed")
	if len(lines) != 2 || lines[0]["name"] != "ro" || lines[0]["source"] != "global" || lines[1]["name"] != "none" || lines[1]["source"] != "" {
		t.Errorf("agent_changed lines = %v, want ro/global then none", lines)
	}
	var names []string
	for _, m := range e.c.snapshot() {
		if a, ok := m.(tui.AgentChangedMsg); ok {
			names = append(names, a.Name)
		}
	}
	if !slices.Equal(names, []string{"ro", ""}) {
		t.Errorf("AgentChangedMsg names = %q, want [ro \"\"]", names)
	}
	if err := e.SetAgent("ghost"); err == nil || !strings.Contains(err.Error(), `"ghost"`) {
		t.Errorf("SetAgent(ghost) = %v, want an error naming it", err)
	}
}

// TestSetAgentRefusedWhileBusy: entry point App.SetAgent. While a turn is live,
// while a compaction is running and while another session operation holds opMu,
// the switch is refused with ErrAgentSwitchBusy and nothing changes; idle, the
// same call succeeds (the control).
//
// Simulation, not the real path: the busy states are set by hand. turnsLive is
// really raised by App.RunTurn, which App.Submit calls (app.go, RunTurn), and
// compacting by beginManualCompact, which App.ManualCompact calls. Setting the
// two fields shows that SetAgent reads them; it does not show that a real turn or
// compaction sets them. TestLoadProfilesDoesNothingDuringALiveTurn drives a real
// turn through App.Submit instead.
func TestSetAgentRefusedWhileBusy(t *testing.T) {
	e, _ := newAgentEnv(t, agentConfig(), 0, profileSet())
	e.mu.Lock()
	e.turnsLive = 1
	e.mu.Unlock()
	if err := e.SetAgent("review"); err != ErrAgentSwitchBusy {
		t.Errorf("during a turn: %v, want ErrAgentSwitchBusy", err)
	}
	e.mu.Lock()
	e.turnsLive = 0
	e.compacting = true
	e.mu.Unlock()
	if err := e.SetAgent("review"); err != ErrAgentSwitchBusy {
		t.Errorf("during a compaction: %v, want ErrAgentSwitchBusy", err)
	}
	e.mu.Lock()
	e.compacting = false
	e.mu.Unlock()
	e.opMu.Lock()
	if err := e.SetAgent("review"); err != ErrAgentSwitchBusy {
		t.Errorf("while opMu is held: %v, want ErrAgentSwitchBusy", err)
	}
	e.opMu.Unlock()
	if got := e.agentName(); got != "" {
		t.Errorf("agent after the refusals = %q, want none", got)
	}
	if err := e.SetAgent("review"); err != nil {
		t.Errorf("idle: %v, want nil (control)", err)
	}
}

// TestStatusCarriesAgentName: entry points App.ActiveModelInfo and
// App.StatusInfo. Both carry the active profile's name and, with none, an empty
// string; the name is the only thing of the profile in either.
func TestStatusCarriesAgentName(t *testing.T) {
	e, _ := newAgentEnv(t, agentConfig(), 0, profileSet())
	if got := e.ActiveModelInfo().Agent; got != "" {
		t.Errorf("ActiveModelInfo().Agent with none = %q", got)
	}
	agentMustSet(t, e.App, "review")
	if got := e.ActiveModelInfo().Agent; got != "review" {
		t.Errorf("ActiveModelInfo().Agent = %q, want review", got)
	}
	if got := e.StatusInfo(agentKeys).Agent; got != "review" {
		t.Errorf("StatusInfo().Agent = %q, want review", got)
	}
}

// TestAgentChoices: entry point App.AgentChoices. "none" is first with no
// source, then the built-in and the loaded profiles in name order with their
// source and description, and exactly the profile in use is marked current.
func TestAgentChoices(t *testing.T) {
	e, _ := newAgentEnv(t, agentConfig(), 0, map[string]string{"zed": profileFile("z.", "description: last one")})
	agentMustSet(t, e.App, "zed")
	got := e.AgentChoices()
	want := []AgentChoice{
		{Name: "none", Description: "no profile"},
		{Name: "review", Source: "built-in", Description: agent.Builtin()[0].Description},
		{Name: "zed", Source: "global", Description: "last one", Current: true},
	}
	if !slices.Equal(got, want) {
		t.Errorf("AgentChoices = %+v, want %+v", got, want)
	}
}

// TestReloadProfilesDropsAnActiveProfileThatNoLongerLoads (T11): entry point
// App.LoadProfiles, which /reload runs. After the active profile's file is
// deleted a reload falls back to none, writes agent_changed none, tells the TUI
// and returns a warning saying so, and the policy is rebuilt for none. The
// control is a reload after an edit of the file, which keeps the profile and
// shows the new text; and a reload with nothing changed, which warns of nothing.
func TestReloadProfilesDropsAnActiveProfileThatNoLongerLoads(t *testing.T) {
	cfg := agentConfig()
	cfg.Policy.RequireApprovalForCommands = false
	e, _ := newAgentEnv(t, cfg, 0, map[string]string{"temp": profileFile("OLD.", "policy: careful")})
	if err := e.StartNewSession(); err != nil {
		t.Fatal(err)
	}
	agentMustSet(t, e.App, "temp")
	if got := readStrictness(t, e.App); !got.commandAsks {
		t.Fatalf("control: the careful profile's policy does not ask: %+v", got)
	}
	if warns := e.LoadProfiles(); len(warns) != 0 || e.agentName() != "temp" {
		t.Fatalf("an unchanged reload: warnings %q, agent %q", warns, e.agentName())
	}
	eventsBefore := len(linesOf(liveLog(t, e.App), "type", "agent_changed"))

	e.put("temp", profileFile("NEW.", "policy: careful"))
	if warns := e.LoadProfiles(); len(warns) != 0 {
		t.Fatalf("a reload after an edit warned: %q", warns)
	}
	if p, ok := e.activeProfile(); !ok || p.Overlay != "NEW." {
		t.Errorf("after the edit the active profile is %+v (active %v), want overlay NEW.", p, ok)
	}
	if n := len(linesOf(liveLog(t, e.App), "type", "agent_changed")); n != eventsBefore {
		t.Errorf("an edit of the profile in use wrote %d agent_changed lines", n-eventsBefore)
	}

	if err := os.Remove(filepath.Join(e.global, "temp.md")); err != nil {
		t.Fatal(err)
	}
	warns := e.LoadProfiles()
	if e.agentName() != "" {
		t.Errorf("agent after its file was deleted = %q, want none", e.agentName())
	}
	if want := `agent "temp" no longer loads; using none`; !slices.Contains(warns, want) {
		t.Errorf("warnings %q lack %q", warns, want)
	}
	if name, ok := lastAgentChanged(t, e.App); !ok || name != "none" {
		t.Errorf("last agent_changed = %q (present %v), want none", name, ok)
	}
	if got := readStrictness(t, e.App); got.commandAsks {
		t.Errorf("the policy still asks after the fall back to none, though the config does not: %+v", got)
	}
	var sentNone bool
	for _, m := range e.c.snapshot() {
		if a, ok := m.(tui.AgentChangedMsg); ok && a.Name == "" {
			sentNone = true
		}
	}
	if !sentNone {
		t.Error("no AgentChangedMsg with an empty name was sent")
	}
}

// TestSetStartupAgent: entry point App.SetStartupAgent. An unknown name returns
// an error naming --agent, the quoted name and every known name, "none" first,
// and leaves no profile; "review" and "none" are accepted. A read-only profile
// chosen at start is in force for the first request.
func TestSetStartupAgent(t *testing.T) {
	e, _ := newAgentEnv(t, agentConfig(), 1, profileSet())
	err := e.SetStartupAgent("nope")
	want := `--agent: unknown agent "nope"; the agents are: none, careful, listed, plain, review, ro`
	if err == nil || err.Error() != want {
		t.Fatalf("SetStartupAgent(nope) = %v, want %q", err, want)
	}
	if got := e.agentName(); got != "" {
		t.Errorf("agent after the refusal = %q, want none", got)
	}
	if err := e.SetStartupAgent("review"); err != nil || e.agentName() != "review" {
		t.Fatalf("SetStartupAgent(review) = %v, agent %q", err, e.agentName())
	}
	e.ask("hi")
	if slices.Contains(toolNames(e.lastRequest()), "run_command") {
		t.Errorf("review offered run_command: %v", toolNames(e.lastRequest()))
	}
	if err := e.SetStartupAgent("none"); err != nil || e.agentName() != "" {
		t.Errorf("SetStartupAgent(none) = %v, agent %q", err, e.agentName())
	}
}

// TestProfileCannotCallUnregisteredNameThroughRefuses: entry point
// toolExecutor.Refuses. Under a profile that withholds a registered tool, Refuses
// is true for that tool, false for a tool it offers and false for a name the
// registry does not hold, so the agent loop never hands RefusalText a name that
// is not a tool.
func TestProfileCannotCallUnregisteredNameThroughRefuses(t *testing.T) {
	e, _ := newAgentEnv(t, agentConfig(), 0, profileSet())
	agentMustSet(t, e.App, "listed")
	te := &toolExecutor{app: e.App}
	for name, want := range map[string]bool{
		"git_status":  true,
		"read_file":   false,
		"nosuchtool":  false,
		"nosuch\x1b[": false,
	} {
		if got := te.Refuses(name); got != want {
			t.Errorf("Refuses(%q) = %v, want %v", name, got, want)
		}
	}
}

// quickKeyless resolves every key except the quick endpoint's, which agentConfig
// calls "quickep".
func quickKeyless(k string) string {
	if k == "QUICK_KEY" || k == "KIRSCH_QUICK_KEY" {
		return ""
	}
	return "k"
}

// quickConfig is agentConfig with [models].quick naming "quickep".
func quickConfig() config.Config {
	cfg := agentConfig()
	cfg.Models.Quick = "quickep"
	return cfg
}

// TestResumeUnavailableAgentFallsBackToNone (W2, W3): entry point
// App.ResumeLastSession. A log whose last agent_changed names a profile that
// loads is still unavailable when the profile now comes from another source than
// the log recorded, or when its quick role would put the session on an endpoint
// with no API key. Each runs with no profile and gives a transcript notice that
// names the agent and the reason (the key reason names the endpoint and its key
// variables). A profile in use before the resume is dropped too, because the
// notice says "using none". The controls are logs against an App whose keys
// resolve and whose source matches, which restore the profile and give no
// "unavailable" notice.
func TestResumeUnavailableAgentFallsBackToNone(t *testing.T) {
	files := map[string]string{
		"careful": profileFile("c.", "policy: careful"),
		"r-quick": profileFile("q.", "role: quick"),
		"plain":   profileFile("p.", "policy: default"),
	}
	for _, tc := range []struct {
		name      string
		log       string
		getenv    func(string) string
		before    string
		wantAgent string
		wantNote  string
	}{
		{
			"source changed", "agent:careful:project", agentKeys, "", "",
			`this session last used agent "careful", which is unavailable (it now loads from "global", not from "project"); using none`,
		},
		{
			"quick endpoint has no key", "agent:r-quick:global", quickKeyless, "", "",
			`this session last used agent "r-quick", which is unavailable (it uses endpoint "quickep", which has no API key (set KIRSCH_QUICK_KEY or QUICK_KEY)); using none`,
		},
		{
			"vanished while another is in use", "agent:ghost:global", agentKeys, "plain", "",
			`this session last used agent "ghost", which is unavailable (no such agent); using none`,
		},
		{"same source, key present (control)", "agent:careful:global", agentKeys, "", "careful", ""},
		{"quick role, key present (control)", "agent:r-quick:global", agentKeys, "", "r-quick", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := newAgentEnv(t, quickConfig(), 0, files)
			e.SetGetenv(tc.getenv)
			if tc.before != "" {
				agentMustSet(t, e.App, tc.before)
			}
			writeAgentLog(t, e.App, "user:hello", tc.log)
			if err := e.ResumeLastSession(); err != nil {
				t.Fatal(err)
			}
			if got := e.agentName(); got != tc.wantAgent {
				t.Errorf("agent after the resume = %q, want %q", got, tc.wantAgent)
			}
			if tc.wantNote != "" {
				if !waitNotice(e, tc.wantNote) {
					t.Errorf("notices %q lack %q", e.noticeTexts(), tc.wantNote)
				}
				return
			}
			// "session resumed" travels in the same sequence as an agent notice
			// would, so once it has arrived the absence below is a real result.
			if !waitNotice(e, "session resumed") {
				t.Fatal("the resume notice never arrived")
			}
			for _, n := range e.noticeTexts() {
				if strings.Contains(n, "unavailable") {
					t.Errorf("a usable profile gave the notice %q", n)
				}
			}
		})
	}
}

// reloadEnv is an agentEnv over a temp workspace, so a project agents folder can
// be written without touching the repository the other tests share. LoadProfiles
// reads the workspace root from App.ws, and the session layout reads the
// canonical root from it too, so a session this test opens belongs to the temp
// workspace. It returns the env and the project agents folder.
func reloadEnv(t *testing.T, cfg config.Config, files map[string]string) (*agentEnv, string) {
	t.Helper()
	e, _ := newAgentEnv(t, cfg, 0, files)
	ws, err := workspace.Detect(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.ws = ws
	project := filepath.Join(ws.Root, ".kirsch", "agents")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	e.SetAgentDirs(e.global, project)
	// The project profiles are trusted and read from the folder each time, which
	// is what a trusted start with a changed folder looks like to the loader.
	e.SetProjectAgents(func() ProjectAgents {
		set, _ := projectfiles.Enumerate(ws.Root, nil)
		return ProjectAgents{Dir: project, Trusted: true, Files: set.PreRead(projectfiles.KindProfile)}
	})
	e.LoadProfiles()
	return e, project
}

// TestReloadDropsProfileWhoseSourceChanged (W3): entry point App.LoadProfiles,
// which /reload runs. A project profile "dup" is in use; a global profile of the
// same name is then added, which wins the name, so the project file is skipped.
// The reload does not swap the global one in: the session falls back to none,
// agent_changed none is written, and a warning says why. The control is an edit of
// the project file with no global one, which keeps the profile, writes no event
// and warns of nothing.
func TestReloadDropsProfileWhoseSourceChanged(t *testing.T) {
	e, project := reloadEnv(t, agentConfig(), nil)
	path := filepath.Join(project, "dup.md")
	if err := os.WriteFile(path, []byte(profileFile("OLD.", "description: mine")), 0o600); err != nil {
		t.Fatal(err)
	}
	e.LoadProfiles()
	if err := e.StartNewSession(); err != nil {
		t.Fatal(err)
	}
	agentMustSet(t, e.App, "dup")
	if p, _ := e.activeProfile(); p.Source != agent.SourceProject {
		t.Fatalf("setup: dup comes from %q, want project", p.Source)
	}
	events := len(linesOf(liveLog(t, e.App), "type", "agent_changed"))
	if events == 0 {
		t.Fatal("setup: the switch to dup wrote no agent_changed, so the count below could not move")
	}

	if err := os.WriteFile(path, []byte(profileFile("NEW.", "description: mine")), 0o600); err != nil {
		t.Fatal(err)
	}
	if warns := e.LoadProfiles(); len(warns) != 0 {
		t.Fatalf("control: an edit of the project file warned: %q", warns)
	}
	if p, ok := e.activeProfile(); !ok || p.Overlay != "NEW." || p.Source != agent.SourceProject {
		t.Fatalf("control: after the edit the active profile is %+v (active %v)", p, ok)
	}
	if n := len(linesOf(liveLog(t, e.App), "type", "agent_changed")); n != events {
		t.Errorf("control: the edit wrote agent_changed: %d lines, want %d", n, events)
	}

	e.put("dup", profileFile("GLOBAL.", "description: global"))
	warns := e.LoadProfiles()
	if got := e.agentName(); got != "" {
		t.Errorf("agent after a global profile took the name = %q, want none", got)
	}
	want := `agent "dup" can no longer be used (it now loads from "global", not from "project"); using none`
	if !slices.Contains(warns, want) {
		t.Errorf("warnings %q lack %q", warns, want)
	}
	if name, ok := lastAgentChanged(t, e.App); !ok || name != "none" {
		t.Errorf("last agent_changed = %q (present %v), want none", name, ok)
	}
	if n := len(linesOf(liveLog(t, e.App), "type", "agent_changed")); n != events+1 {
		t.Errorf("agent_changed lines = %d, want %d", n, events+1)
	}
}

// TestReloadDropsProfileThatLostItsKey (W2): entry point App.LoadProfiles. A
// profile with role main is in use; its file is edited to role quick, and the
// quick endpoint has no API key. The reload falls back to none with a warning
// that names the agent, the endpoint and its key variables. The control is the
// same edit with the key present, which keeps the edited profile and moves the
// main endpoint to the quick one.
func TestReloadDropsProfileThatLostItsKey(t *testing.T) {
	for _, tc := range []struct {
		name      string
		getenv    func(string) string
		wantAgent string
		wantMain  string
		wantWarn  string
	}{
		{
			"key missing", quickKeyless, "", "dflt",
			`agent "swap" can no longer be used (it uses endpoint "quickep", which has no API key (set KIRSCH_QUICK_KEY or QUICK_KEY)); using none`,
		},
		{"key present (control)", agentKeys, "swap", "quickep", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := newAgentEnv(t, quickConfig(), 0, map[string]string{"swap": profileFile("s.", "role: main")})
			agentMustSet(t, e.App, "swap")
			e.put("swap", profileFile("s.", "role: quick"))
			e.SetGetenv(tc.getenv)
			warns := e.LoadProfiles()
			if got := e.agentName(); got != tc.wantAgent {
				t.Errorf("agent after the reload = %q, want %q", got, tc.wantAgent)
			}
			if got := e.mainEndpoint(); got != tc.wantMain {
				t.Errorf("main endpoint = %q, want %q", got, tc.wantMain)
			}
			if tc.wantWarn == "" {
				if len(warns) != 0 {
					t.Errorf("warnings = %q, want none", warns)
				}
			} else if !slices.Contains(warns, tc.wantWarn) {
				t.Errorf("warnings %q lack %q", warns, tc.wantWarn)
			}
		})
	}
}

// TestLoadProfilesDoesNothingDuringALiveTurn: entry point App.LoadProfiles while
// a turn started by App.Submit is live (the provider blocks inside its first
// event, so turnsLive was raised by RunTurn, not by hand). The reload returns the
// busy notice and changes neither the profile list nor the active profile. The
// control is the same reload once the turn has ended, which applies the edit.
func TestLoadProfilesDoesNothingDuringALiveTurn(t *testing.T) {
	e, _ := newAgentEnv(t, agentConfig(), 0, map[string]string{"edit": profileFile("OLD.", "description: d")})
	agentMustSet(t, e.App, "edit")
	release := make(chan struct{})
	started := make(chan struct{})
	var once sync.Once
	blocker := &scriptProvider{
		events: []provider.StreamEvent{evText("a"), usageDone(provider.Usage{InputTokens: 1, OutputTokens: 1})},
		afterEvent: func(i int) {
			if i == 0 {
				once.Do(func() { close(started) })
				<-release
			}
		},
	}
	e.providerBuilder = func(string, config.EndpointConfig, string, string, string, *telemetry.Logger) (provider.Provider, error) {
		return blocker, nil
	}
	e.Submit("hello", agentKeys)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("the turn did not reach the provider within 3s")
	}

	e.put("edit", profileFile("NEW.", "description: d"))
	warns := e.LoadProfiles()
	if !slices.Equal(warns, []string{reloadBusyNotice}) {
		t.Errorf("warnings during a turn = %q, want just the busy notice", warns)
	}
	if p, _ := e.activeProfile(); p.Overlay != "OLD." {
		t.Errorf("active overlay during a turn = %q, want OLD.", p.Overlay)
	}
	close(release)
	waitTurnsIdle(t, e.App)

	if warns := e.LoadProfiles(); len(warns) != 0 {
		t.Errorf("control: the reload after the turn warned: %q", warns)
	}
	if p, _ := e.activeProfile(); p.Overlay != "NEW." {
		t.Errorf("control: active overlay after the turn = %q, want NEW.", p.Overlay)
	}
}

// TestLoadProfilesRefusedWhileBusy: entry point App.LoadProfiles under each
// condition its busy guard names, set by hand as
// TestSetAgentRefusedWhileBusy sets them: a live turn (turnsLive), a compaction
// (compacting) and another session operation holding opMu. Each reload returns
// only the busy notice and changes neither the profile list (a profile file
// added before the reload is not listed) nor the active profile (an edit of its
// file is not applied). The control is the same reload with nothing busy, which
// lists the added profile and applies the edit, so the assertions can fail.
// Setting the fields by hand shows that LoadProfiles reads them, not that a real
// turn or compaction sets them; TestLoadProfilesDoesNothingDuringALiveTurn drives
// a real turn through App.Submit.
func TestLoadProfilesRefusedWhileBusy(t *testing.T) {
	for _, tc := range []struct {
		name string
		hold func(e *agentEnv) (release func())
	}{
		{"live turn", func(e *agentEnv) func() {
			e.mu.Lock()
			e.turnsLive = 1
			e.mu.Unlock()
			return func() { e.mu.Lock(); e.turnsLive = 0; e.mu.Unlock() }
		}},
		{"compaction", func(e *agentEnv) func() {
			e.mu.Lock()
			e.compacting = true
			e.mu.Unlock()
			return func() { e.mu.Lock(); e.compacting = false; e.mu.Unlock() }
		}},
		{"session operation holds opMu", func(e *agentEnv) func() {
			e.opMu.Lock()
			return e.opMu.Unlock
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := newAgentEnv(t, agentConfig(), 0, map[string]string{"edit": profileFile("OLD.", "description: d")})
			agentMustSet(t, e.App, "edit")
			e.put("edit", profileFile("NEW.", "description: d"))
			e.put("added", profileFile("Added.", "description: a"))
			listed := func() bool {
				return slices.ContainsFunc(e.AgentChoices(), func(c AgentChoice) bool { return c.Name == "added" })
			}

			release := tc.hold(e)
			warns := e.LoadProfiles()
			release()
			if !slices.Equal(warns, []string{reloadBusyNotice}) {
				t.Errorf("warnings while busy = %q, want just the busy notice", warns)
			}
			if p, _ := e.activeProfile(); p.Overlay != "OLD." {
				t.Errorf("active overlay after a busy reload = %q, want OLD.", p.Overlay)
			}
			if listed() {
				t.Error("a busy reload listed the added profile")
			}

			if warns := e.LoadProfiles(); len(warns) != 0 {
				t.Errorf("control: the idle reload warned: %q", warns)
			}
			if p, _ := e.activeProfile(); p.Overlay != "NEW." {
				t.Errorf("control: active overlay after the idle reload = %q, want NEW.", p.Overlay)
			}
			if !listed() {
				t.Error("control: the idle reload did not list the added profile")
			}
		})
	}
}

// TestReloadIntoStrictPresetClearsGrantsAndLogsIt: entry points App.SetAgent and
// App.LoadProfiles. A default profile is in use with a session grant for "go vet".
// Its file is edited to the careful preset and reloaded: the grant is gone from
// the policy and App.Grants, and the clear is in the session log as
// approval.scopes_cleared, so a resume does not bring it back. The control is an
// edit that keeps the default preset: the grant stays and no clear is logged.
func TestReloadIntoStrictPresetClearsGrantsAndLogsIt(t *testing.T) {
	for _, tc := range []struct {
		name      string
		preset    string
		wantKept  bool
		wantClear int
	}{
		{"edited to careful", "careful", false, 1},
		{"still default (control)", "default", true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := grantFixture(t)
			agentMustSet(t, e.App, "plain")
			if len(e.Grants()) == 0 {
				t.Fatal("setup: the default profile dropped the grant")
			}
			e.put("plain", profileFile("Plain.", "policy: "+tc.preset))
			if warns := e.LoadProfiles(); len(warns) != 0 {
				t.Fatalf("warnings: %q", warns)
			}
			if got := len(e.Grants()) > 0; got != tc.wantKept {
				t.Errorf("Grants() = %v, want kept=%v", e.Grants(), tc.wantKept)
			}
			if n := len(linesOf(liveLog(t, e.App), "type", "approval.scopes_cleared")); n != tc.wantClear {
				t.Errorf("approval.scopes_cleared lines = %d, want %d", n, tc.wantClear)
			}
		})
	}
}

// TestCallsSkippedAfterARefusalSayWhy (W4): entry point App.Submit, which runs the
// agent loop and toolExecutor.Invoke. Under the review profile the model sends
// [apply_patch, read_file] in one message. apply_patch is refused; read_file was
// never denied and is not run, and its result says it was not run because an
// earlier call failed and names the earlier call's kind, policy_denied. It is not
// the bare "policy_denied". The first control sends the same message with no
// profile, so apply_patch fails for its own reason: read_file is skipped with
// that ordinary kind named, which is read from the first call's own card. The
// second control sends read_file alone under review, which reaches the tool, so
// the spy counting zero in the first row is a skip and not a broken spy.
func TestCallsSkippedAfterARefusalSayWhy(t *testing.T) {
	patch := provider.ToolCall{ID: "c1", Name: "apply_patch", Input: []byte(`{"changes":[]}`)}
	read := provider.ToolCall{ID: "c2", Name: "read_file", Input: []byte(`{"path":"README.md"}`)}
	run := func(t *testing.T, profile string, calls ...provider.ToolCall) (*agentEnv, *spyTool) {
		e, _ := newAgentEnv(t, agentConfig(), 2, profileSet())
		e.fake = provider.NewFake(provider.Turn{ToolCalls: calls}, provider.Turn{Text: "done"})
		e.providerBuilder = recordingBuilder(&e.built, e.fake)
		spy := spyOn(t, e.App, "read_file")
		agentMustSet(t, e.App, profile)
		e.ask("change it")
		return e, spy
	}

	t.Run("refused call under review", func(t *testing.T) {
		e, spy := run(t, "review", patch, read)
		if n := spy.calls.Load(); n != 0 {
			t.Errorf("read_file ran %d times after a refused sibling", n)
		}
		content, isErr := toolResultFor(t, e.lastRequest(), "c2")
		want := "not run: an earlier call in this message failed (policy_denied)"
		if !isErr || content != want {
			t.Errorf("read_file result = %q (error %v), want %q", content, isErr, want)
		}
		if content == "policy_denied" {
			t.Error("read_file got the bare policy_denied")
		}
	})
	t.Run("ordinary error, no profile (control)", func(t *testing.T) {
		e, spy := run(t, agent.NoneName, patch, read)
		done := e.completedMsgs()
		if len(done) == 0 || done[0].OK || done[0].ErrorKind == "" || done[0].ErrorKind == "policy_denied" {
			t.Fatalf("control: apply_patch card = %+v, want a failure of an ordinary kind", done)
		}
		if n := spy.calls.Load(); n != 0 {
			t.Errorf("read_file ran %d times after a failed sibling", n)
		}
		content, _ := toolResultFor(t, e.lastRequest(), "c2")
		if want := "not run: an earlier call in this message failed (" + done[0].ErrorKind + ")"; content != want {
			t.Errorf("read_file result = %q, want %q", content, want)
		}
	})
	t.Run("read_file alone under review (control)", func(t *testing.T) {
		_, spy := run(t, "review", read)
		if n := spy.calls.Load(); n != 1 {
			t.Errorf("read_file ran %d times under review, want 1", n)
		}
	})
}
