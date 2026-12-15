package policy

import (
	"errors"
	"testing"
)

// TestForCommandSegments drives Policy.ForCommand (the real entry point) on
// compound argv with a grant "make" and the built-in allowlist.
func TestForCommandSegments(t *testing.T) {
	cases := []struct {
		name string
		argv []string
		want Decision
	}{
		{"all segments on allowlist", []string{"ls", "&&", "git", "log"}, DecisionAllow},
		{"git diff is not on the allowlist", []string{"ls", "&&", "git", "diff"}, DecisionAskUser},
		{"all segments allowlist with pipe", []string{"git", "log", "|", "ls"}, DecisionAllow},
		{"one segment unknown asks", []string{"ls", "&&", "curl", "x"}, DecisionAskUser},
		{"first segment unknown asks", []string{"curl", "x", "&&", "ls"}, DecisionAskUser},
		{"grant plus allowlist segment", []string{"make", "all", "&&", "ls"}, DecisionAllow},
		{"grant alone extends", []string{"make", "all", "-j4"}, DecisionAllow},
		{"grant followed by foreign command asks", []string{"make", "all", "&&", "rm", "-rf", "x"}, DecisionAskUser},
		{"grant followed by foreign after semicolon asks", []string{"make", ";", "rm", "x"}, DecisionAskUser},
		{"attached operator asks", []string{"make", "a;b"}, DecisionAskUser},
		{"command substitution asks", []string{"make", "$(id)"}, DecisionAskUser},
		{"backtick asks", []string{"make", "`id`"}, DecisionAskUser},
		{"eval asks", []string{"make", "eval"}, DecisionAskUser},
		{"trailing separator asks", []string{"ls", "&&"}, DecisionAskUser},
		{"trailing separator after grant asks", []string{"make", "all", "&&"}, DecisionAskUser},
		{"shell in second segment asks", []string{"ls", "&&", "sh", "-c", "x"}, DecisionAskUser},
		{"shell runner in second segment asks", []string{"ls", "|", "/usr/bin/env", "x"}, DecisionAskUser},
		{"shell in first segment asks", []string{"bash", "&&", "ls"}, DecisionAskUser},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := New(true, true, true)
			if err := p.Grant(OperationCommand, []string{"make"}); err != nil {
				t.Fatalf("setup Grant: %v", err)
			}
			got, reason := p.ForCommand(tc.argv)
			if got != tc.want {
				t.Errorf("ForCommand(%q) = %v (%s), want %v", tc.argv, got, reason, tc.want)
			}
		})
	}
}

// TestForCommandReasons pins the reason words for the new outcomes.
func TestForCommandReasons(t *testing.T) {
	p := New(true, true, true)
	if err := p.Grant(OperationCommand, []string{"make"}); err != nil {
		t.Fatal(err)
	}
	reasonCases := []struct {
		name   string
		argv   []string
		want   Decision
		reason string
	}{
		{"unmatchable", []string{"ls;rm"}, DecisionAskUser, "command has an operator or construct that cannot be matched per segment"},
		{"unmatched segment", []string{"ls", "&&", "curl"}, DecisionAskUser, "not in allowlist or grants"},
		{"all allowlist", []string{"ls", "&&", "git", "log"}, DecisionAllow, "matched allowlist"},
		{"grant used", []string{"ls", "&&", "make", "x"}, DecisionAllow, "matched session grant"},
		{"shell segment", []string{"ls", "&&", "sh"}, DecisionAskUser, "shell commands require approval"},
	}
	for _, tc := range reasonCases {
		t.Run(tc.name, func(t *testing.T) {
			got, reason := p.ForCommand(tc.argv)
			if got != tc.want || reason != tc.reason {
				t.Errorf("ForCommand(%q) = %v, %q; want %v, %q", tc.argv, got, reason, tc.want, tc.reason)
			}
		})
	}
}

// TestForCommandGrantsDisabledSegments checks that with grants disabled a
// grant-style prefix never matches a segment (positive control: allowlist
// segments still allow).
func TestForCommandGrantsDisabledSegments(t *testing.T) {
	p := New(false, true, true)
	if got, _ := p.ForCommand([]string{"ls", "&&", "git", "log"}); got != DecisionAllow {
		t.Errorf("control: allowlist segments = %v, want allow", got)
	}
	if got, _ := p.ForCommand([]string{"ls", "&&", "make"}); got != DecisionAskUser {
		t.Errorf("unlisted segment with grants disabled = %v, want ask", got)
	}
}

// TestForCommandNoApprovalRequired pins what ForCommand does when command
// approval is not required: an argv with no shell at argv[0] or right after a
// separator element is allowed, including compound and unmatchable ones. A
// shell at either position asks.
func TestForCommandNoApprovalRequired(t *testing.T) {
	p := New(true, true, false)
	allowed := [][]string{
		{"curl", "x"},
		{"curl", "&&", "rm", "x"},
		{"ls;rm"},
		{"make", "$(id)"},
		{"eval", "x"},
		{"ls", "&&"},
		{"grep", "bash", "x"}, // a shell word that is not leading is an argument
		{},
	}
	for _, argv := range allowed {
		if got, _ := p.ForCommand(argv); got != DecisionAllow {
			t.Errorf("ForCommand(%q) = %v, want allow when approval not required", argv, got)
		}
	}
	asked := [][]string{
		{"sh", "-c", "x"},
		{"curl", "&&", "bash"},
	}
	for _, argv := range asked {
		if got, _ := p.ForCommand(argv); got != DecisionAskUser {
			t.Errorf("ForCommand(%q) = %v, want ask (shell) when approval not required", argv, got)
		}
	}
}

// TestForCommandShellBehindUnmatchable drives Policy.ForCommand with a shell
// leading a later segment of an argv that splitArgv calls unmatchable, in both
// approval modes. Each shell argv is paired with a control of the same shape
// whose later segment is not a shell: it must be allowed with approval off, so
// an ask on the shell argv is the shell rule and not the unmatchable rule.
func TestForCommandShellBehindUnmatchable(t *testing.T) {
	const shellReason = "shell commands require approval"
	const unmatchableReason = "command has an operator or construct that cannot be matched per segment"
	pairs := []struct {
		name    string
		shell   []string
		control []string
	}{
		{"trailing separator", []string{"ls", "&&", "bash", ";"}, []string{"ls", "&&", "curl", ";"}},
		{"command substitution", []string{"curl", "&&", "bash", "$(x)"}, []string{"curl", "&&", "tool", "$(x)"}},
		{"attached operator first", []string{"a;b", "|", "sh", "x"}, []string{"a;b", "|", "cat", "x"}},
		{"runner after newline element", []string{"ls", "\n", "/usr/bin/env", "$(x)"}, []string{"ls", "\n", "/usr/bin/tool", "$(x)"}},
	}
	for _, requireApproval := range []bool{false, true} {
		p := New(true, true, requireApproval)
		for _, tc := range pairs {
			got, reason := p.ForCommand(tc.shell)
			if got != DecisionAskUser || reason != shellReason {
				t.Errorf("approval=%v ForCommand(%q) = %v, %q; want ask, %q", requireApproval, tc.shell, got, reason, shellReason)
			}
			ctl, ctlReason := p.ForCommand(tc.control)
			if !requireApproval && ctl != DecisionAllow {
				t.Errorf("control approval=false ForCommand(%q) = %v, %q; want allow", tc.control, ctl, ctlReason)
			}
			if ctlReason == shellReason {
				t.Errorf("control approval=%v ForCommand(%q) asked for the shell reason", requireApproval, tc.control)
			}
			// Every control argv is unmatchable, so with approval required the
			// positive outcome is an ask for the unmatchable reason.
			if requireApproval && (ctl != DecisionAskUser || ctlReason != unmatchableReason) {
				t.Errorf("control approval=true ForCommand(%q) = %v, %q; want ask, %q", tc.control, ctl, ctlReason, unmatchableReason)
			}
		}
	}
}

// TestGrantShellWithCompoundArgv pins the order of checks in validateGrant: an
// argv that is both a shell and compound is refused as a shell. Each half is
// checked alone as a control, so the pair cannot pass by only one rule firing.
func TestGrantShellWithCompoundArgv(t *testing.T) {
	p := New(true, true, true)
	if err := p.Grant(OperationCommand, []string{"sh", "&&", "a"}); !errors.Is(err, ErrShellGrantForbidden) {
		t.Errorf("Grant(sh && a) = %v, want ErrShellGrantForbidden", err)
	}
	if err := p.Grant(OperationCommand, []string{"sh"}); !errors.Is(err, ErrShellGrantForbidden) {
		t.Errorf("control: Grant(sh) = %v, want ErrShellGrantForbidden", err)
	}
	if err := p.Grant(OperationCommand, []string{"x", "&&", "a"}); !errors.Is(err, ErrCompoundGrant) {
		t.Errorf("control: Grant(x && a) = %v, want ErrCompoundGrant", err)
	}
}

// TestGrantRefusesCompoundAndUnmatchable covers D8 through Policy.CanGrant and
// Policy.Grant, with a plain single-segment argv as the positive control.
func TestGrantRefusesCompoundAndUnmatchable(t *testing.T) {
	refused := [][]string{
		{"go", "test", "&&", "rm", "x"},
		{"a", "|", "b"},
		{"a", ";", "b"},
		{"a;b"},
		{"echo", "$(id)"},
		{"echo", "`id`"},
		{"eval", "x"},
		{"a", "&&"},
	}
	for _, argv := range refused {
		p := New(true, true, true)
		if p.CanGrant(OperationCommand, argv) {
			t.Errorf("CanGrant(%q) = true, want false", argv)
		}
		err := p.Grant(OperationCommand, argv)
		if !errors.Is(err, ErrCompoundGrant) {
			t.Errorf("Grant(%q) error = %v, want ErrCompoundGrant", argv, err)
		}
		if n := len(p.Grants()); n != 0 {
			t.Errorf("Grant(%q) recorded %d grants, want none", argv, n)
		}
	}

	p := New(true, true, true)
	ok := []string{"go", "test", "./..."}
	if !p.CanGrant(OperationCommand, ok) {
		t.Errorf("control: CanGrant(%q) = false, want true", ok)
	}
	if err := p.Grant(OperationCommand, ok); err != nil {
		t.Errorf("control: Grant(%q) = %v", ok, err)
	}
}

// TestGrantClosesAppendedCommandGap shows the gap D2 closes: a grant for
// "go test ./..." must not allow the same prefix followed by && and another command.
func TestGrantClosesAppendedCommandGap(t *testing.T) {
	p := New(true, true, true)
	if err := p.Grant(OperationCommand, []string{"go", "test", "./..."}); err != nil {
		t.Fatal(err)
	}
	if got, _ := p.ForCommand([]string{"go", "test", "./...", "-v"}); got != DecisionAllow {
		t.Errorf("control: extended grant = %v, want allow", got)
	}
	got, _ := p.ForCommand([]string{"go", "test", "./...", "&&", "rm", "-rf", "x"})
	if got != DecisionAskUser {
		t.Errorf("grant prefix then && foreign = %v, want ask", got)
	}
	err := p.Grant(OperationCommand, []string{"go", "test", "&&", "rm"})
	if !errors.Is(err, ErrCompoundGrant) {
		t.Errorf("Grant of a compound argv = %v, want ErrCompoundGrant", err)
	}
}
