package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/policy"
)

// Tests of the driver's part in the approval policy file (m8-d3 step C, design
// 8.2 and 10.3): where it hands the file to the App, what a refusal there does, and
// that the exit-code precedence is the one m8-d2 built when a file is loaded.

// testFile parses an approval file for a driver test.
func testFile(t *testing.T) *policy.File {
	t.Helper()
	f, err := policy.ParseFile([]byte(approveValid))
	if err != nil {
		t.Fatalf("ParseFile: %v", err)
	}
	return f
}

// TestDriveSetsTheApprovalFileInOrder (10.3, the ordering test): with a file the
// driver calls SetApprovalFile right after SetHeadless and before the session ids,
// AcquireLock, the session start and the first Submit, with the file it was
// configured with. It fails if the call moves after AcquireLock or Submit (a request
// could then arrive with no file and be denied by default, or worse, be answered
// before the file's own checks are in place) or before SetHeadless (the App has no
// headless frontend to hold a file yet).
func TestDriveSetsTheApprovalFileInOrder(t *testing.T) {
	h := newHarness(t, 0)
	file := testFile(t)
	h.cfg.ApprovalFile = file
	h.spy.onSubmit = func(s *spyApp) { s.obs.Send(event.TurnComplete{}) }
	res := h.run(t)
	want := []string{
		"SetHeadless", "SetApprovalFile", "SetSessionID", "SetVersion", "SendEvent:session_started",
		"AcquireLock", "StartNewSession", "RunSessionStart", "StartSession",
		"Submit", "WaitTurns", "SendEvent:barrier",
		"SendEvent:session_ended", "CloseFrontend", "Close",
	}
	if got := h.spy.Calls(); !slices.Equal(got, want) {
		t.Errorf("calls:\n got %v\nwant %v", got, want)
	}
	if h.spy.fileSet != file {
		t.Errorf("SetApprovalFile was given %p, want the configured file %p", h.spy.fileSet, file)
	}
	if res.Code != exitDone {
		t.Errorf("code = %d, want 0", res.Code)
	}
}

// TestDriveWithoutAFileNeverCallsSetApprovalFile: a run with no file leaves the App
// as m8-d2 built it, so the call is never made, not even with nil.
func TestDriveWithoutAFileNeverCallsSetApprovalFile(t *testing.T) {
	h := newHarness(t, 0)
	h.spy.onSubmit = func(s *spyApp) { s.obs.Send(event.TurnComplete{}) }
	h.run(t)
	if slices.Contains(h.spy.Calls(), "SetApprovalFile") {
		t.Errorf("calls = %v, want no SetApprovalFile", h.spy.Calls())
	}
}

// TestDriveRefusedApprovalFileExitsOne: when the App refuses the file (a stricter
// agent profile is in use, or a file is already set), the run ends with exit 1
// before a session starts or any request is made: the frontend is closed and then
// the App, nothing is submitted, no lock is taken, and the line on standard error
// says "approval file:".
func TestDriveRefusedApprovalFileExitsOne(t *testing.T) {
	h := newHarness(t, 0)
	var stderr syncBuf
	h.cfg.Stderr = &stderr
	h.cfg.ApprovalFile = testFile(t)
	h.spy.setFileErr = errors.New("agent careful asks for every approval")
	res := h.run(t)
	want := []string{"SetHeadless", "SetApprovalFile", "CloseFrontend", "Close"}
	if got := h.spy.Calls(); !slices.Equal(got, want) {
		t.Errorf("calls:\n got %v\nwant %v", got, want)
	}
	if res.Code != exitFailure || res.Status != statusError {
		t.Errorf("result = %+v, want exit 1 error", res)
	}
	if got := stderr.String(); !strings.HasPrefix(got, "kirsch run: approval file: ") || !strings.Contains(got, "careful") {
		t.Errorf("stderr = %q, want a kirsch run: approval file: line naming the cause", got)
	}
}

// TestExitPrecedenceUnchanged (10.3): with a file loaded, 5, 3 and 2 still outrank 4
// and a signal outranks all, whether the denial was one the observer saw or a
// refusal the App counted (design 3.2, 8.4). A denial alone is 4. It fails if the
// file changes the ranking of exitCodeFor or the signal precedence of drive.
func TestExitPrecedenceUnchanged(t *testing.T) {
	denied := func(s *spyApp) {
		s.obs.Send(event.ApprovalRequested{ID: 7, Description: "run ls"})
		s.obs.Decide(event.ApprovalRequested{ID: 7}, event.ApprovalDecision{})
	}
	for _, tc := range []struct {
		name     string
		capUSD   float64
		refused  int
		submit   func(*spyApp)
		wantCode int
	}{
		{"a denial alone", 0, 0, func(s *spyApp) { denied(s); s.obs.Send(event.TurnComplete{}) }, 4},
		{"a counted refusal alone", 0, 1, func(s *spyApp) { s.obs.Send(event.TurnComplete{}) }, 4},
		{"nothing refused", 0, 0, func(s *spyApp) { s.obs.Send(event.TurnComplete{}) }, 0},
		{"denial, then a provider error", 0, 0, func(s *spyApp) {
			denied(s)
			s.obs.Send(event.TurnError{Kind: "turn_error", Message: "boom"})
		}, 5},
		{"refusal, then a provider error", 0, 2, func(s *spyApp) {
			s.obs.Send(event.TurnError{Kind: "turn_error", Message: "boom"})
		}, 5},
		{"denial, then max turns", 0, 0, func(s *spyApp) {
			denied(s)
			s.obs.Send(event.TurnError{Kind: "max_turns_exceeded", Message: "x"})
		}, 2},
		{"refusal, then max turns", 0, 1, func(s *spyApp) {
			s.obs.Send(event.TurnError{Kind: "max_turns_exceeded", Message: "x"})
		}, 2},
		{"denial, then a budget overrun", 1, 0, func(s *spyApp) {
			denied(s)
			s.obs.Send(event.SessionUsage{CostUSD: 1.5, CostState: "per_token"})
			s.obs.Send(event.TurnComplete{})
		}, 3},
		{"refusal, then a budget overrun", 1, 1, func(s *spyApp) {
			s.obs.Send(event.SessionUsage{CostUSD: 1.5, CostState: "per_token"})
			s.obs.Send(event.TurnComplete{})
		}, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, tc.capUSD)
			h.cfg.ApprovalFile = testFile(t)
			h.spy.refused = tc.refused
			h.spy.onSubmit = tc.submit
			if res := h.run(t); res.Code != tc.wantCode {
				t.Errorf("code = %d, want %d", res.Code, tc.wantCode)
			}
		})
	}

	t.Run("a signal outranks a denial", func(t *testing.T) {
		h := newHarness(t, 0)
		h.cfg.ApprovalFile = testFile(t)
		h.spy.refused = 1
		h.spy.onSubmit = denied
		h.spy.waitEntered = make(chan struct{})
		h.spy.waitTurns = func(call int, ctx context.Context) error {
			if call == 1 {
				<-ctx.Done()
				return ctx.Err()
			}
			return nil
		}
		done := make(chan driveResult, 1)
		go func() { done <- drive(h.cfg) }()
		<-h.spy.waitEntered
		h.sigs <- syscall.SIGTERM
		if res := <-done; res.Code != exitSIGTERM {
			t.Errorf("code = %d, want %d", res.Code, exitSIGTERM)
		}
	})
}
