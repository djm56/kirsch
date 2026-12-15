package app

import (
	"testing"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/policy"
)

// TestStatusInfoProjectTrust: entry point App.SetProjectTrust then
// App.StatusInfo. The ProjectTrust field in each of its forms: trusted with the
// file count (singular for one file, plural otherwise), not trusted, and empty
// when the project has no covered files. A trusted flag with no files is the
// control that the flag alone shows nothing; a never-set App shows nothing.
func TestStatusInfoProjectTrust(t *testing.T) {
	cases := []struct {
		name    string
		files   int
		trusted bool
		want    string
	}{
		{"trusted", 3, true, "project files trusted (3 files)"},
		{"trusted one file", 1, true, "project files trusted (1 file)"},
		{"not trusted", 2, false, "project files not trusted"},
		{"no files", 0, false, ""},
		{"no files but flag set", 0, true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := testAppWithConfig(t, config.Defaults(), newCollector(0))
			defer a.Close()
			a.SetProjectTrust(tc.files, tc.trusted)
			if got := a.StatusInfo(getenvKey).ProjectTrust; got != tc.want {
				t.Errorf("StatusInfo().ProjectTrust = %q, want %q", got, tc.want)
			}
		})
	}
	a := testAppWithConfig(t, config.Defaults(), newCollector(0))
	defer a.Close()
	if got := a.StatusInfo(getenvKey).ProjectTrust; got != "" {
		t.Errorf("an App that was never told the project files has ProjectTrust = %q, want empty", got)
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
