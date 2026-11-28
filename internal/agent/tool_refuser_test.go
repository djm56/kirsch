package agent

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// refusingTools is fakeTools plus a ToolRefuser that accepts the names in
// refused. A refused name is held but not described, as a profile withholds it.
type refusingTools struct {
	*fakeTools
	refused map[string]bool
}

// Refuses implements ToolRefuser.
func (r refusingTools) Refuses(name string) bool { return r.refused[name] }

// TestToolRefuserCallReachesInvoke: entry point Agent.Turn. A call to a name that
// Describe omits and ToolRefuser accepts reaches Tools.Invoke exactly once and its
// result comes back to the model as given. A call to a name that is neither
// described nor accepted (the control, one run apart in the same table) is
// answered as an unknown tool and is not invoked. Both rows also check that the
// request offered the described tool read_file and not the withheld one, so the
// absence of "withheld" is read against a tool list that was not empty.
func TestToolRefuserCallReachesInvoke(t *testing.T) {
	for _, tc := range []struct {
		name       string
		call       string
		wantInvoke int
		wantKind   string
		wantText   string
	}{
		{"refused name is invoked", "withheld", 1, "policy_denied", "withheld is withheld"},
		{"unknown name is not invoked", "nosuchtool", 0, toolErrInputInvalid, `unknown tool "nosuchtool"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(
				[]Event{callEnd("c1", tc.call, `{}`), msgDone()},
				[]Event{textEv("ok"), msgDone()},
			)
			h.tools.results = map[string]ToolResult{
				"withheld": {OK: false, Content: "withheld is withheld", ErrorKind: "policy_denied"},
			}
			h.agent.Tools = refusingTools{fakeTools: h.tools, refused: map[string]bool{"withheld": true}}
			h.mustTurn(t, "go")

			if len(h.tools.invoked) != tc.wantInvoke {
				t.Fatalf("Invoke called %d times, want %d", len(h.tools.invoked), tc.wantInvoke)
			}
			res := blockAt(t, h.message(t, 2).Content, 0).Result
			if res == nil || res.ErrorKind != tc.wantKind || !strings.Contains(res.Content, tc.wantText) {
				t.Fatalf("result = %+v, want kind %q holding %q", res, tc.wantKind, tc.wantText)
			}
			offered := map[string]bool{}
			for _, spec := range h.request(t, 0).Tools {
				offered[spec.Name] = true
			}
			if !offered["read_file"] {
				t.Errorf("the request did not offer read_file: %v", offered)
			}
			if offered["withheld"] {
				t.Errorf("the request offered the withheld tool")
			}
		})
	}
}

// TestToolRefuserDoesNotSpendTheHallucinationBudget: entry point Agent.Turn. Three
// rounds that each call a refused name (distinct inputs, so the loop guard sees
// no repeat) end in a normal answer with four model requests: a refused name does
// not count toward the hallucination budget. The control is three rounds that
// each call an unknown name, which exhaust the budget and return
// ErrToolNameHallucination after three requests.
func TestToolRefuserDoesNotSpendTheHallucinationBudget(t *testing.T) {
	rounds := func(name string) [][]Event {
		return [][]Event{
			{callEnd("c1", name, `{"n":1}`), msgDone()},
			{callEnd("c2", name, `{"n":2}`), msgDone()},
			{callEnd("c3", name, `{"n":3}`), msgDone()},
			{textEv("ok"), msgDone()},
		}
	}
	t.Run("refused name", func(t *testing.T) {
		h := newHarness(rounds("withheld")...)
		h.tools.results = map[string]ToolResult{
			"withheld": {OK: false, Content: "withheld is withheld", ErrorKind: "policy_denied"},
		}
		h.agent.Tools = refusingTools{fakeTools: h.tools, refused: map[string]bool{"withheld": true}}
		h.mustTurn(t, "go")
		if n := len(h.model.requests); n != 4 {
			t.Errorf("model got %d requests, want 4 (budget not spent)", n)
		}
	})
	t.Run("unknown name (control)", func(t *testing.T) {
		h := newHarness(rounds("nosuchtool")...)
		h.agent.Tools = refusingTools{fakeTools: h.tools, refused: map[string]bool{"withheld": true}}
		err := h.turn("go")
		if !errors.Is(err, ErrToolNameHallucination) {
			t.Fatalf("Turn error = %v, want ErrToolNameHallucination", err)
		}
		if n := len(h.model.requests); n != 3 {
			t.Errorf("model got %d requests, want 3 (budget spent)", n)
		}
	})
}

// TestSkippedCallSaysWhyItDidNotRun: entry point Agent.Turn with two calls in one
// message, where the first fails. The second is not invoked and its result is a
// cancelled error whose content says it was not run because an earlier call in
// the message failed and names that call's error kind, whichever kind it was:
// policy_denied from a refused tool, an ordinary kind from a described one,
// tool_input_invalid from an unknown name, and "unspecified" for a failure that
// carries no kind (shortCircuitResult's empty-kind branch, which would otherwise
// write "()"). The skipped call must not read as a
// bare policy_denied, since read_file was never denied. The control runs the same
// two-call message with a first call that succeeds: both calls are invoked and
// neither result says "not run", so the text is not produced for every sibling.
func TestSkippedCallSaysWhyItDidNotRun(t *testing.T) {
	for _, tc := range []struct {
		name       string
		first      string
		wantInvoke []string
		wantText   string
	}{
		{"refused first call", "withheld", []string{"withheld"}, "not run: an earlier call in this message failed (policy_denied)"},
		{"ordinary error first", "failing", []string{"failing"}, "not run: an earlier call in this message failed (file_not_found)"},
		{"unknown name first", "nosuchtool", nil, "not run: an earlier call in this message failed (tool_input_invalid)"},
		{"failure with no kind first", "kindless", []string{"kindless"}, "not run: an earlier call in this message failed (unspecified)"},
		{"first call succeeds (control)", "read_file", []string{"read_file", "read_file"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(
				[]Event{callEnd("c1", tc.first, `{}`), callEnd("c2", "read_file", `{}`), msgDone()},
				[]Event{textEv("ok"), msgDone()},
			)
			h.tools.specs = append(h.tools.specs,
				ToolSpec{Name: "failing", Description: "fails", InputSchema: json.RawMessage(`{"type":"object"}`)},
				ToolSpec{Name: "kindless", Description: "fails with no kind", InputSchema: json.RawMessage(`{"type":"object"}`)})
			h.tools.results["withheld"] = ToolResult{OK: false, Content: "withheld is withheld", ErrorKind: "policy_denied"}
			h.tools.results["failing"] = ToolResult{OK: false, Content: "no such file", ErrorKind: "file_not_found"}
			h.tools.results["kindless"] = ToolResult{OK: false, Content: "broke"}
			h.agent.Tools = refusingTools{fakeTools: h.tools, refused: map[string]bool{"withheld": true}}
			h.mustTurn(t, "go")

			var invoked []string
			for _, c := range h.tools.invoked {
				invoked = append(invoked, c.Name)
			}
			if strings.Join(invoked, ",") != strings.Join(tc.wantInvoke, ",") {
				t.Fatalf("invoked %v, want %v", invoked, tc.wantInvoke)
			}
			second := blockAt(t, h.message(t, 2).Content, 1).Result
			if second == nil || second.CallID != "c2" {
				t.Fatalf("second result = %+v, want the result for c2", second)
			}
			if tc.wantText == "" {
				if second.IsError || strings.Contains(second.Content, "not run") {
					t.Errorf("control: second result = %+v, want the tool's own success", second)
				}
				return
			}
			if second.Content != tc.wantText || second.ErrorKind != toolErrCancelled || !second.IsError {
				t.Errorf("second result = %+v, want a cancelled error reading %q", second, tc.wantText)
			}
			if second.Content == "policy_denied" || second.ErrorKind == toolErrPolicyDenied {
				t.Errorf("second result %+v is marked policy_denied though it was never denied", second)
			}
		})
	}
}
