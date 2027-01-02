package tool

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/workspace"
)

// Tests of Registry.InvokeIf (m8-d4 step D, review 5c-p W-a), of ShadowWorkspace
// (S-2) and of the repository-variable list the workspace package shares with the
// git tools (review 5c, S1).

// markerTool is a tool that records that it ran and answers with its label.
type markerTool struct {
	name, label string
	ran         *[]string
	panics      bool
}

func (m markerTool) Name() string            { return m.name }
func (m markerTool) Description() string     { return "marker" }
func (m markerTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (m markerTool) Invoke(context.Context, json.RawMessage) Result {
	if m.panics {
		panic("boom")
	}
	*m.ran = append(*m.ran, m.label)
	return OKResult(m.label, m.label, false)
}

// TestInvokeIfRunsTheValueItChecked: the tool allow is handed is the tool that runs,
// even when allow registers another tool under the same name while it checks. A
// Get-then-Invoke pair would run the replacement; InvokeIf looks the name up once.
// The control shows the gap exists: Get, then a Register, then Invoke runs the
// replacement.
func TestInvokeIfRunsTheValueItChecked(t *testing.T) {
	var ran []string
	reg := NewRegistry()
	reg.Register(markerTool{name: "t", label: "original", ran: &ran})
	replacement := markerTool{name: "t", label: "replacement", ran: &ran}

	var seen Tool
	res := reg.InvokeIf(context.Background(), "t", nil, func(got Tool) (Result, bool) {
		seen = got
		reg.Register(replacement) // a swap between the check and the run
		return Result{}, true
	})
	if !res.OK || res.Content != "original" || !slices.Equal(ran, []string{"original"}) {
		t.Fatalf("result %+v, ran %v: want the checked tool, not the replacement", res, ran)
	}
	if seen == nil || seen.(markerTool).label != "original" {
		t.Errorf("allow saw %v, want the original", seen)
	}

	// Control: the two-lookup pattern InvokeIf replaces runs the replacement.
	ran = nil
	reg.Register(markerTool{name: "t", label: "original", ran: &ran})
	if _, ok := reg.Get("t"); !ok {
		t.Fatal("control: Get failed")
	}
	reg.Register(replacement)
	if res := reg.Invoke(context.Background(), "t", nil); res.Content != "replacement" {
		t.Errorf("control: Get then Invoke ran %q, want the replacement (the gap InvokeIf closes)", res.Content)
	}
}

// TestInvokeIfRefusalAndWrapper: a refusal is the call's result and the tool does
// not run; the wrapper still times the call, recovers a panic of the tool or of
// allow, answers an unknown name, and checks the context after allow.
func TestInvokeIfRefusalAndWrapper(t *testing.T) {
	var ran []string
	reg := NewRegistry()
	reg.Register(markerTool{name: "t", label: "t", ran: &ran})
	reg.Register(markerTool{name: "p", label: "p", ran: &ran, panics: true})
	yes := func(Tool) (Result, bool) { return Result{}, true }

	t.Run("refused", func(t *testing.T) {
		res := reg.InvokeIf(context.Background(), "t", nil, func(Tool) (Result, bool) {
			return Fail(KindPolicyDenied, "no"), false
		})
		if res.OK || res.Error == nil || res.Error.Kind != KindPolicyDenied || res.Error.Message != "no" {
			t.Errorf("result = %+v, want the refusal", res)
		}
		if len(ran) != 0 {
			t.Errorf("a refused tool ran: %v", ran)
		}
	})
	t.Run("unknown name never reaches allow", func(t *testing.T) {
		called := false
		res := reg.InvokeIf(context.Background(), "nope", nil, func(Tool) (Result, bool) { called = true; return Result{}, true })
		if res.OK || res.Error == nil || res.Error.Kind != KindToolInputInvalid || !strings.Contains(res.Error.Message, "unknown tool") {
			t.Errorf("result = %+v, want the unknown-tool failure", res)
		}
		if called {
			t.Error("allow was called for a name that is not registered")
		}
	})
	t.Run("a panic in the tool is recovered", func(t *testing.T) {
		res := reg.InvokeIf(context.Background(), "p", nil, yes)
		if res.OK || res.Error == nil || res.Error.Kind != KindInternal || !strings.Contains(res.Error.Message, "panicked") {
			t.Errorf("result = %+v, want a recovered panic", res)
		}
	})
	t.Run("a panic in allow is recovered", func(t *testing.T) {
		res := reg.InvokeIf(context.Background(), "t", nil, func(Tool) (Result, bool) { panic("gate") })
		if res.OK || res.Error == nil || res.Error.Kind != KindInternal {
			t.Errorf("result = %+v, want a recovered panic", res)
		}
	})
	t.Run("a cancelled context stops an allowed tool", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		before := len(ran)
		res := reg.InvokeIf(ctx, "t", nil, yes)
		if res.OK || res.Error == nil || res.Error.Kind != KindCancelled {
			t.Errorf("result = %+v, want cancelled", res)
		}
		if len(ran) != before {
			t.Error("a tool ran under a cancelled context")
		}
	})
	t.Run("a refusal is answered under a cancelled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		res := reg.InvokeIf(ctx, "t", nil, func(Tool) (Result, bool) { return Fail(KindPolicyDenied, "no"), false })
		if res.Error == nil || res.Error.Kind != KindPolicyDenied {
			t.Errorf("result = %+v, want the refusal, not cancelled", res)
		}
	})
	t.Run("an allowed tool runs and is timed", func(t *testing.T) {
		res := reg.InvokeIf(context.Background(), "t", nil, yes)
		if !res.OK || res.Content != "t" || res.DurationMS < 0 {
			t.Errorf("result = %+v", res)
		}
	})
}

// TestShadowWorkspaceOfEachForm: a shadow form that holds a workspace gives it, a
// RefusingTool holds none, and a type that is not a shadow form carries none.
func TestShadowWorkspaceOfEachForm(t *testing.T) {
	ws := newTestWorkspace(t)
	other := newTestWorkspace(t)
	for name, tl := range map[string]Tool{
		"read":   &ReadFile{WS: ws},
		"list":   &ListFiles{WS: ws},
		"search": &SearchCode{WS: ws},
		"git":    &GitStatus{WS: ws, ReadOnly: true},
		"patch":  &ShadowApplyPatch{WS: ws},
	} {
		if got, carries := ShadowWorkspace(tl); !carries || got != ws {
			t.Errorf("%s: ShadowWorkspace = %p, %v, want the tool's own workspace", name, got, carries)
		}
		if got, _ := ShadowWorkspace(tl); got == other {
			t.Errorf("%s: matched another workspace", name)
		}
	}
	if _, carries := ShadowWorkspace(NewRefusingTool("x", nil, nil)); carries {
		t.Error("a RefusingTool carries a workspace")
	}
	if _, carries := ShadowWorkspace(&RunCommand{WS: ws}); carries {
		t.Error("a RunCommand reports a workspace: it is not a shadow form")
	}
}

// TestRepoEnvVarsMatchTheGitTools (review 5c, S1): the list of repository variables
// the workspace package removes in GitDirs is the one RunGit removes. A variable
// added to one and not the other would make the start check and the git tools
// disagree about which repository they read.
func TestRepoEnvVarsMatchTheGitTools(t *testing.T) {
	var fromTools []string
	for name := range repoEnv {
		fromTools = append(fromTools, name)
	}
	slices.Sort(fromTools)
	fromWorkspace := workspace.RepoEnvVars()
	slices.Sort(fromWorkspace)
	if !slices.Equal(fromTools, fromWorkspace) {
		t.Errorf("workspace.RepoEnvVars = %v, tool.repoEnv = %v; they must be equal", fromWorkspace, fromTools)
	}
}
