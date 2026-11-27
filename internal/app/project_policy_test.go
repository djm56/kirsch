package app

import (
	"testing"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/policy"
)

// TestStatusInfoProjectPolicy: entry point App.StatusInfo. The ProjectPolicy
// field in each of its forms: trusted with the entry count (singular for one
// entry, plural otherwise), not trusted, and empty when the project file has no
// accepted allow entries. A trusted
// config whose ProjectAllow is empty is the control that the trust flag alone
// shows nothing.
func TestStatusInfoProjectPolicy(t *testing.T) {
	cases := []struct {
		name         string
		projectAllow []string
		trusted      bool
		want         string
	}{
		{"trusted", []string{"make *", "ls -a"}, true, "project policy trusted (2 entries)"},
		{"trusted one entry", []string{"make *"}, true, "project policy trusted (1 entry)"},
		{"not trusted", []string{"make *"}, false, "project policy not trusted"},
		{"no entries", nil, false, ""},
		{"no entries but flag set", nil, true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Defaults()
			cfg.Policy.ProjectAllow = tc.projectAllow
			cfg.Policy.ProjectAllowTrusted = tc.trusted
			a := testAppWithConfig(t, cfg, newCollector(0))
			defer a.Close()
			if got := a.StatusInfo(getenvKey).ProjectPolicy; got != tc.want {
				t.Errorf("StatusInfo().ProjectPolicy = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestAppPolicyUsesTrustedProjectAllow: entry point app.New. The policy the App
// builds holds the global allow entries always and the project entries only when
// ProjectAllowTrusted is set. The decision is read from App's policy through
// ForCommand.
func TestAppPolicyUsesTrustedProjectAllow(t *testing.T) {
	for _, trusted := range []bool{false, true} {
		cfg := config.Defaults()
		cfg.Policy.Allow = []string{"make build"}
		cfg.Policy.ProjectAllow = []string{"cargo test *"}
		cfg.Policy.ProjectAllowTrusted = trusted
		a := testAppWithConfig(t, cfg, newCollector(0))

		if got, _ := a.pol.ForCommand([]string{"make", "build"}); got != policy.DecisionAllow {
			t.Errorf("trusted=%v: global entry decision = %v, want allow", trusted, got)
		}
		want := policy.DecisionAskUser
		if trusted {
			want = policy.DecisionAllow
		}
		if got, _ := a.pol.ForCommand([]string{"cargo", "test", "-q"}); got != want {
			t.Errorf("trusted=%v: project entry decision = %v, want %v", trusted, got, want)
		}
		a.Close()
	}
}
