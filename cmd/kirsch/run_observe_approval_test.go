package main

import (
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/jsonfe"
)

// Tests of what the observer does with the approval answers of an approval policy
// file (m8-d3 step B, design sections 7 and 8.4): the count of denials, the
// progress lines, and the refusals that never reach Decide.

// verdictFE is a frontend whose Decide returns a fixed decision whatever it is
// handed, to show how the observer counts a verdict it did not write.
type verdictFE struct {
	event.HeadlessFrontend
	ret event.ApprovalDecision
}

// Decide returns the fixed decision.
func (v verdictFE) Decide(event.ApprovalRequested, event.ApprovalDecision) event.ApprovalDecision {
	return v.ret
}

// progressOf runs f with an observer over inner that writes progress to a buffer,
// stops the writer and returns the lines written.
func progressOf(t *testing.T, inner event.HeadlessFrontend, f func(o *observer)) []string {
	t.Helper()
	buf := &syncBuf{}
	o := newObserver(inner, 0, buf)
	f(o)
	if !o.stopProgress(time.Second) {
		t.Fatal("the progress writer did not stop")
	}
	return strings.Split(strings.TrimSpace(buf.String()), "\n")
}

// TestObserverCountsTheDenialsOfAFile (10.2): only a denial counts toward exit 4.
// A file's denial (source policy-file) counts once; an approval does not; and a
// verdict that is not ApprovalOnce, an unknown value, counts as a denial because
// the App treats it as one. The count follows the request Send saw, as before.
func TestObserverCountsTheDenialsOfAFile(t *testing.T) {
	for _, tc := range []struct {
		name string
		ret  event.ApprovalDecision
		want int
	}{
		{"file denial", event.ApprovalDecision{Verdict: event.ApprovalDeny, Source: event.ApprovalSourcePolicyFile, Reason: "no"}, 1},
		{"decider denial", event.ApprovalDecision{Verdict: event.ApprovalDeny, Source: event.ApprovalSourceDecider}, 1},
		{"unknown verdict 3", event.ApprovalDecision{Verdict: event.ApprovalVerdict(3)}, 1},
		{"unknown verdict 0xff", event.ApprovalDecision{Verdict: event.ApprovalVerdict(0xff)}, 1},
		{"session is not an approval once", event.ApprovalDecision{Verdict: event.ApprovalSession}, 1},
		{"the zero decision", event.ApprovalDecision{}, 1},
		{"once", event.ApprovalDecision{Verdict: event.ApprovalOnce, Source: event.ApprovalSourcePolicyFile}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := newObserver(verdictFE{HeadlessFrontend: jsonfe.New(io.Discard), ret: tc.ret}, 0, nil)
			o.Send(event.ApprovalRequested{ID: 1})
			o.Decide(event.ApprovalRequested{ID: 1}, event.ApprovalDecision{})
			o.Decide(event.ApprovalRequested{ID: 2}, event.ApprovalDecision{}) // never seen: not counted
			if got := o.Outcome().Denied; got != tc.want {
				t.Errorf("Denied = %d, want %d", got, tc.want)
			}
		})
	}
}

// TestObserverGrantedIsNotADenial (10.2): a granted request through the real
// jsonfe writes approval_granted, counts nothing and leaves exit 0. The progress
// lines are pinned in TestObserverProgressLines.
func TestObserverGrantedIsNotADenial(t *testing.T) {
	h := newHarness(t, 0)
	h.spy.onSubmit = func(s *spyApp) {
		s.obs.Send(event.ApprovalRequested{ID: 1, Description: "run ls"})
		s.obs.Decide(event.ApprovalRequested{ID: 1}, event.ApprovalDecision{Verdict: event.ApprovalOnce, Source: event.ApprovalSourcePolicyFile, Reason: "allowed by commands.allow"})
		s.obs.Send(event.TurnComplete{})
	}
	res := h.run(t)
	if res.Code != exitDone || h.obs.Outcome().Denied != 0 {
		t.Errorf("code %d, denied %d; want 0, 0", res.Code, h.obs.Outcome().Denied)
	}
	granted, denied := 0, 0
	for _, l := range h.lines(t) {
		switch l.Type {
		case "approval_granted":
			granted++
			if l.Data["source"] != "policy-file" {
				t.Errorf("approval_granted source = %v, want policy-file", l.Data["source"])
			}
		case "approval_denied":
			denied++
		}
	}
	if granted != 1 || denied != 0 {
		t.Errorf("lines: %d granted, %d denied; want 1, 0", granted, denied)
	}
}

// TestObserverProgressLines: the lines the observer writes for an approval, in
// order, for a grant, a denial from the file, a denial with no source (read as
// decider) and a refusal that never reached Decide.
func TestObserverProgressLines(t *testing.T) {
	got := progressOf(t, jsonfe.New(io.Discard), func(o *observer) {
		o.Send(event.ApprovalRequested{ID: 1, Description: "run ls"})
		o.Decide(event.ApprovalRequested{ID: 1}, event.ApprovalDecision{Verdict: event.ApprovalOnce, Source: event.ApprovalSourcePolicyFile, Reason: "allowed by commands.allow"})
		o.Send(event.ApprovalRequested{ID: 2, Description: "run rm"})
		o.Decide(event.ApprovalRequested{ID: 2}, event.ApprovalDecision{Verdict: event.ApprovalDeny, Source: event.ApprovalSourcePolicyFile, Reason: "not approved by the approval file: x"})
		o.Send(event.ApprovalRequested{ID: 3, Description: "apply a patch"})
		o.Decide(event.ApprovalRequested{ID: 3}, event.ApprovalDecision{})
		o.Refused("policy", "command: command denied by policy: matches deny entry")
	})
	// say writes every line with the "kirsch: " prefix.
	want := []string{
		"kirsch: approval requested: run ls",
		"kirsch: approval granted (policy-file)",
		"kirsch: approval requested: run rm",
		"kirsch: approval denied (policy-file): not approved by the approval file: x",
		"kirsch: approval requested: apply a patch",
		"kirsch: approval denied (decider): no approval policy (headless default)",
		"kirsch: approval refused (policy): command: command denied by policy: matches deny entry",
	}
	if len(got) != len(want) {
		t.Fatalf("progress = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d = %q, want %q", i, got[i], want[i])
		}
	}
}

// TestObserverReadOnlyAndContext (m85-d9 step B): a read_only event that enters the
// state sets runOutcome.ReadOnly and writes one progress line that names the hook,
// the event and the reason; one that leaves it sets nothing and writes nothing (the
// control). A context_added event writes a progress line that has the summary and the
// byte count and none of the text its Lines carry. It fails if the ReadOnly arm is
// removed (no flag, no line) or if it ignores Active.
func TestObserverReadOnlyAndContext(t *testing.T) {
	var entered, left, ctx runOutcome
	enteredLines := progressOf(t, jsonfe.New(io.Discard), func(o *observer) {
		o.Send(event.ReadOnly{Active: true, Reason: "exit status 3", Source: "gate", Event: "patch_applied"})
		entered = o.Outcome()
	})
	if !entered.ReadOnly {
		t.Error("an active read_only event did not set ReadOnly")
	}
	if want := []string{"kirsch: read-only: gate (patch_applied): exit status 3"}; !slices.Equal(enteredLines, want) {
		t.Errorf("progress = %q, want %q", enteredLines, want)
	}

	buf := &syncBuf{}
	o := newObserver(jsonfe.New(io.Discard), 0, buf)
	o.Send(event.ReadOnly{Active: false, Reason: "x", Source: "gate", Event: "patch_applied"})
	left = o.Outcome()
	o.stopProgress(time.Second)
	if left.ReadOnly || buf.String() != "" {
		t.Errorf("an inactive read_only event set ReadOnly %v and wrote %q; want neither", left.ReadOnly, buf.String())
	}

	const secret = "CANARY-text-of-the-context"
	ctxLines := progressOf(t, jsonfe.New(io.Discard), func(o *observer) {
		o.Send(event.ContextAdded{Source: "hook", Summary: "hook gate", Bytes: 26, Lines: []string{secret}})
		ctx = o.Outcome()
	})
	if want := []string{"kirsch: context added: hook gate (26 bytes)"}; !slices.Equal(ctxLines, want) {
		t.Errorf("progress = %q, want %q", ctxLines, want)
	}
	if strings.Contains(strings.Join(ctxLines, "\n"), secret) {
		t.Error("the context text reached a progress line")
	}
	if ctx.ReadOnly {
		t.Error("a context_added event set ReadOnly")
	}
}

// TestObserverNoLineForAnUnseenDecision: a Decide for a request Send never saw
// writes no progress line and counts nothing, as it writes no stream line.
func TestObserverNoLineForAnUnseenDecision(t *testing.T) {
	buf := &syncBuf{}
	o := newObserver(jsonfe.New(io.Discard), 0, buf)
	o.Decide(event.ApprovalRequested{ID: 9}, event.ApprovalDecision{})
	o.stopProgress(time.Second)
	if buf.String() != "" || o.Outcome().Denied != 0 {
		t.Errorf("progress %q, denied %d; want none", buf.String(), o.Outcome().Denied)
	}
}

// TestDriveCountsRefusalsAsDenied (10.2): the refusals the App counted are added
// to the run's denials, so a run that completed ends with exit 4 and the status
// denied; with none counted the same run ends with 0.
func TestDriveCountsRefusalsAsDenied(t *testing.T) {
	for _, tc := range []struct {
		name       string
		refused    int
		wantCode   int
		wantStatus string
	}{
		{"none", 0, exitDone, "done"},
		{"two refusals", 2, exitDenied, "denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, 0)
			h.spy.refused = tc.refused
			h.spy.onSubmit = func(s *spyApp) { s.obs.Send(event.TurnComplete{}) }
			res := h.run(t)
			if res.Code != tc.wantCode || res.Status != tc.wantStatus {
				t.Errorf("result = %+v, want code %d status %s", res, tc.wantCode, tc.wantStatus)
			}
			ls := h.lines(t)
			if end := ls[len(ls)-1]; end.Data["status"] != tc.wantStatus {
				t.Errorf("session_ended status = %v, want %s", end.Data["status"], tc.wantStatus)
			}
		})
	}
}
