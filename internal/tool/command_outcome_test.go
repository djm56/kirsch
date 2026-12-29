package tool

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/policy"
)

// originApprover is a fakeApprover that, like a non-interactive decider, says
// where its answer came from before it answers. delay is how long it takes to
// answer, standing in for a user at a prompt.
type originApprover struct {
	*fakeApprover
	origin string
	delay  time.Duration
}

// Request reports the origin, waits delay, and answers with the fake decision.
func (o *originApprover) Request(ctx context.Context, req ApprovalRequest) policy.Decision {
	if o.origin != "" {
		ReportApprovalOrigin(ctx, o.origin)
	}
	time.Sleep(o.delay)
	return o.fakeApprover.Request(ctx, req)
}

// invokeCommand runs argv through a RunCommand built on pol and approver, with a
// fresh outcome holder in the context, and returns the result and the holder.
func invokeCommand(ctx context.Context, t *testing.T, pol *policy.Policy, approver Approver, argv []string, timeoutSeconds int) (Result, *CommandOutcome) {
	t.Helper()
	conf := config.Defaults()
	rc := &RunCommand{WS: newTestWorkspace(t), Config: &conf, Policy: pol, Approver: approver}
	raw, err := json.Marshal(runCommandInput{Argv: argv, Cwd: ".", TimeoutSeconds: timeoutSeconds})
	if err != nil {
		t.Fatalf("marshal input: %v", err)
	}
	out := &CommandOutcome{}
	return rc.Invoke(WithCommandOutcome(ctx, out), raw), out
}

// TestCommandOutcomeApproval pins each Approval value: the policy's own allow
// (command approval off, or a session grant), the user's one-off and session
// answers, and the two headless origins an approver can report.
func TestCommandOutcomeApproval(t *testing.T) {
	argv := []string{"true"}
	grantPolicy := func(t *testing.T) *policy.Policy {
		t.Helper()
		p := policy.New(true, true, true)
		if err := p.Grant(policy.OperationCommand, argv); err != nil {
			t.Fatalf("Grant: %v", err)
		}
		return p
	}
	cases := []struct {
		name       string
		pol        func(t *testing.T) *policy.Policy
		approver   *originApprover
		want       string
		wantCalled bool
	}{
		{
			"policy allows with approval off", func(*testing.T) *policy.Policy { return policy.New(true, true, false) },
			&originApprover{fakeApprover: newFakeApprover(policy.DecisionAllow)}, ApprovalPolicy, false,
		},
		{
			"policy allows by session grant", grantPolicy,
			&originApprover{fakeApprover: newFakeApprover(policy.DecisionAllow)}, ApprovalPolicy, false,
		},
		{
			"user approves once", func(*testing.T) *policy.Policy { return policy.New(true, true, true) },
			&originApprover{fakeApprover: newFakeApprover(policy.DecisionAllow)}, ApprovalManual, true,
		},
		{
			"user approves for the session", func(*testing.T) *policy.Policy { return policy.New(true, true, true) },
			&originApprover{fakeApprover: newFakeApprover(policy.DecisionSession)}, ApprovalSession, true,
		},
		{
			"headless policy file", func(*testing.T) *policy.Policy { return policy.New(true, true, true) },
			&originApprover{fakeApprover: newFakeApprover(policy.DecisionAllow), origin: ApprovalPolicyFile}, ApprovalPolicyFile, true,
		},
		{
			"headless decider", func(*testing.T) *policy.Policy { return policy.New(true, true, true) },
			&originApprover{fakeApprover: newFakeApprover(policy.DecisionSession), origin: ApprovalDecider}, ApprovalDecider, true,
		},
		{
			"an unknown origin is ignored", func(*testing.T) *policy.Policy { return policy.New(true, true, true) },
			&originApprover{fakeApprover: newFakeApprover(policy.DecisionAllow), origin: "something-else"}, ApprovalManual, true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, out := invokeCommand(context.Background(), t, tc.pol(t), tc.approver, argv, 10)
			if !res.OK {
				t.Fatalf("command failed: %+v", res.Error)
			}
			if tc.approver.called != tc.wantCalled {
				t.Fatalf("approver called = %v, want %v", tc.approver.called, tc.wantCalled)
			}
			if out.Approval != tc.want {
				t.Errorf("Approval = %q, want %q", out.Approval, tc.want)
			}
			if !reflect.DeepEqual(out.Argv, argv) {
				t.Errorf("Argv = %v, want %v", out.Argv, argv)
			}
		})
	}
}

// TestCommandOutcomeOriginNotCarriedOver pins that an origin one call reported
// does not colour the next call that uses the same holder.
func TestCommandOutcomeOriginNotCarriedOver(t *testing.T) {
	conf := config.Defaults()
	pol := policy.New(true, true, true)
	rc := &RunCommand{WS: newTestWorkspace(t), Config: &conf, Policy: pol}
	raw, _ := json.Marshal(runCommandInput{Argv: []string{"true"}, Cwd: "."})
	out := &CommandOutcome{}
	ctx := WithCommandOutcome(context.Background(), out)

	rc.Approver = &originApprover{fakeApprover: newFakeApprover(policy.DecisionAllow), origin: ApprovalDecider}
	if res := rc.Invoke(ctx, raw); !res.OK || out.Approval != ApprovalDecider {
		t.Fatalf("first call: result %+v, Approval %q", res, out.Approval)
	}
	rc.Approver = &originApprover{fakeApprover: newFakeApprover(policy.DecisionAllow)}
	if res := rc.Invoke(ctx, raw); !res.OK || out.Approval != ApprovalManual {
		t.Fatalf("second call: result %+v, Approval %q, want %q", res, out.Approval, ApprovalManual)
	}
}

// TestCommandOutcomeExitCode pins the exit code for a clean exit, a failing one,
// a death by signal, a timeout and a cancel. The last three read -1.
func TestCommandOutcomeExitCode(t *testing.T) {
	pol := func() *policy.Policy { return policy.New(true, true, false) } // approval off: no prompt
	ask := func() *policy.Policy { return policy.New(true, true, true) }  // a shell always asks

	t.Run("success", func(t *testing.T) {
		res, out := invokeCommand(context.Background(), t, pol(), newFakeApprover(policy.DecisionAllow), []string{"true"}, 10)
		if !res.OK || out.ExitCode != 0 {
			t.Fatalf("result %+v, ExitCode %d, want OK and 0", res, out.ExitCode)
		}
	})
	t.Run("failure", func(t *testing.T) {
		res, out := invokeCommand(context.Background(), t, ask(), newFakeApprover(policy.DecisionAllow),
			[]string{"sh", "-c", "exit 3"}, 10)
		if res.OK || out.ExitCode != 3 {
			t.Fatalf("result %+v, ExitCode %d, want a failure and 3", res, out.ExitCode)
		}
	})
	t.Run("signal", func(t *testing.T) {
		res, out := invokeCommand(context.Background(), t, ask(), newFakeApprover(policy.DecisionAllow),
			[]string{"sh", "-c", "kill -KILL $$"}, 10)
		if res.OK || out.ExitCode != -1 {
			t.Fatalf("result %+v, ExitCode %d, want a failure and -1", res, out.ExitCode)
		}
	})
	t.Run("timeout", func(t *testing.T) {
		res, out := invokeCommand(context.Background(), t, pol(), newFakeApprover(policy.DecisionAllow),
			[]string{"sleep", "30"}, 1)
		if res.Error == nil || res.Error.Kind != KindCommandTimeout || out.ExitCode != -1 {
			t.Fatalf("result %+v, ExitCode %d, want a timeout and -1", res, out.ExitCode)
		}
	})
	t.Run("cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		time.AfterFunc(300*time.Millisecond, cancel)
		res, out := invokeCommand(ctx, t, pol(), newFakeApprover(policy.DecisionAllow), []string{"sleep", "30"}, 60)
		if res.Error == nil || res.Error.Kind != KindCancelled || out.ExitCode != -1 {
			t.Fatalf("result %+v, ExitCode %d, want a cancel and -1", res, out.ExitCode)
		}
	})
}

// TestCommandOutcomeDurationExcludesApprovalWait pins that Duration is the
// process's own wall time: a command of about 300 ms behind a 1 s approval wait
// reads as about 300 ms. The bounds are at least 300 ms (the command's own
// sleep, which cannot end early) and under 1 s (the approval wait). A Duration
// that counted the wait reads 1.3 s or more and fails the upper bound; the upper
// bound leaves 700 ms of room over the command's 300 ms, so a slow runner does
// not make it fail. The lower bound has no slack to give or need.
func TestCommandOutcomeDurationExcludesApprovalWait(t *testing.T) {
	approver := &originApprover{fakeApprover: newFakeApprover(policy.DecisionAllow), delay: time.Second}
	res, out := invokeCommand(context.Background(), t, policy.New(true, true, true), approver,
		[]string{"sh", "-c", "sleep 0.3"}, 10)
	if !res.OK {
		t.Fatalf("command failed: %+v", res.Error)
	}
	if out.Duration < 300*time.Millisecond || out.Duration >= time.Second {
		t.Errorf("Duration = %v, want at least 300ms and under the 1s approval wait", out.Duration)
	}
}

// TestCommandOutcomeUntouchedWhenNothingRan pins that a refused command and a
// command that cannot start leave the holder empty.
func TestCommandOutcomeUntouchedWhenNothingRan(t *testing.T) {
	t.Run("denied by the approver", func(t *testing.T) {
		res, out := invokeCommand(context.Background(), t, policy.New(true, true, true),
			newFakeApprover(policy.DecisionDeny), []string{"true"}, 10)
		if res.OK || !reflect.DeepEqual(*out, CommandOutcome{}) {
			t.Fatalf("result %+v, outcome %+v, want a refusal and an empty outcome", res, *out)
		}
	})
	t.Run("does not start", func(t *testing.T) {
		res, out := invokeCommand(context.Background(), t, policy.New(true, true, false),
			newFakeApprover(policy.DecisionAllow), []string{"kirsch-no-such-binary"}, 10)
		if res.OK || !reflect.DeepEqual(*out, CommandOutcome{}) {
			t.Fatalf("result %+v, outcome %+v, want a start failure and an empty outcome", res, *out)
		}
	})
}

// TestCommandOutcomeNoHolder pins that a context with no holder changes nothing:
// the result is the same, and ReportApprovalOrigin is a harmless no-op.
func TestCommandOutcomeNoHolder(t *testing.T) {
	conf := config.Defaults()
	rc := &RunCommand{
		WS: newTestWorkspace(t), Config: &conf, Policy: policy.New(true, true, true),
		Approver: &originApprover{fakeApprover: newFakeApprover(policy.DecisionAllow), origin: ApprovalPolicyFile},
	}
	raw, _ := json.Marshal(runCommandInput{Argv: []string{"true"}, Cwd: "."})
	if res := rc.Invoke(context.Background(), raw); !res.OK {
		t.Fatalf("result %+v, want OK with no holder in the context", res)
	}
}
