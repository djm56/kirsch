package policy

import (
	"testing"
)

// TestPrefixMatching verifies that allowlist patterns match exact argv
// correctly, and extended calls require approval (now that defaults are exact-match).
// Tests the default allowlist against various argv calls.
func TestPrefixMatching(t *testing.T) {
	cases := []struct {
		name     string
		argv     []string
		expected Decision
	}{
		// Exact matches against default allowlist entries (extendable=false)
		{
			name:     "exact match go test",
			argv:     []string{"go", "test"},
			expected: DecisionAllow,
		},
		{
			name:     "exact match go build",
			argv:     []string{"go", "build"},
			expected: DecisionAllow,
		},
		// Extended calls now ask (since defaults are exact-match)
		{
			name:     "extended call go test .../... asks",
			argv:     []string{"go", "test", "./..."},
			expected: DecisionAskUser,
		},
		{
			name:     "extended call git diff HEAD~1 asks",
			argv:     []string{"git", "diff", "HEAD~1"},
			expected: DecisionAskUser,
		},
		{
			name:     "extended call go build -v asks",
			argv:     []string{"go", "build", "-v"},
			expected: DecisionAskUser,
		},
		// Near-misses that must NOT match
		{
			name:     "partial match go testfoo rejected",
			argv:     []string{"go", "testfoo"},
			expected: DecisionAskUser,
		},
		{
			name:     "partial match go buildfail rejected",
			argv:     []string{"go", "buildfail"},
			expected: DecisionAskUser,
		},
		{
			name:     "partial match gotk rejected",
			argv:     []string{"gotk"},
			expected: DecisionAskUser,
		},
		// Argv split property: semicolon in argv does not bypass matching
		{
			name:     "argv split does not bypass matcher go+semicolon+rm",
			argv:     []string{"go test; rm -rf /"},
			expected: DecisionAskUser,
		},
		{
			name:     "argv with pipes is not split",
			argv:     []string{"go test | cat"},
			expected: DecisionAskUser,
		},
		// Unknown commands
		{
			name:     "unknown command curl",
			argv:     []string{"curl"},
			expected: DecisionAskUser,
		},
		{
			name:     "unknown command docker",
			argv:     []string{"docker"},
			expected: DecisionAskUser,
		},
		// Git near-misses (git diff exists, git checkout does not)
		{
			name:     "git log exact matches",
			argv:     []string{"git", "log"},
			expected: DecisionAllow,
		},
		{
			name:     "git checkout rejected",
			argv:     []string{"git", "checkout"},
			expected: DecisionAskUser,
		},
		{
			name:     "git commit rejected",
			argv:     []string{"git", "commit"},
			expected: DecisionAskUser,
		},
		// ls cases (now exact-match)
		{
			name:     "ls -la asks (extended)",
			argv:     []string{"ls", "-la"},
			expected: DecisionAskUser,
		},
		{
			name:     "ls / asks (extended)",
			argv:     []string{"ls", "/"},
			expected: DecisionAskUser,
		},
		{
			name:     "ls exact matches",
			argv:     []string{"ls"},
			expected: DecisionAllow,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := New(true, true, true)
			got, _ := p.ForCommand(tc.argv)
			if got != tc.expected {
				t.Errorf("ForCommand(%v) = %v, want %v", tc.argv, got, tc.expected)
			}
		})
	}
}

// TestShellsCanNeverBeAllowlisted verifies that shells and shell runners
// always require approval, specifically DecisionAskUser, never DecisionAllow.
func TestShellsCanNeverBeAllowlisted(t *testing.T) {
	cases := []struct {
		name string
		argv []string
	}{
		// Direct shell invocations
		{
			name: "sh",
			argv: []string{"sh"},
		},
		{
			name: "bash",
			argv: []string{"bash"},
		},
		{
			name: "zsh",
			argv: []string{"zsh"},
		},
		{
			name: "dash",
			argv: []string{"dash"},
		},
		// Runners that execute other commands
		{
			name: "env",
			argv: []string{"env"},
		},
		{
			name: "xargs",
			argv: []string{"xargs"},
		},
		{
			name: "nohup",
			argv: []string{"nohup"},
		},
		// Evasion attempts: absolute paths
		{
			name: "evasion /bin/sh",
			argv: []string{"/bin/sh"},
		},
		{
			name: "evasion /bin/bash",
			argv: []string{"/bin/bash"},
		},
		{
			name: "evasion /usr/bin/env",
			argv: []string{"/usr/bin/env"},
		},
		{
			name: "evasion /bin/env",
			argv: []string{"/bin/env"},
		},
		// Evasion attempts: via env
		{
			name: "evasion /usr/bin/env sh",
			argv: []string{"/usr/bin/env", "sh"},
		},
		{
			name: "evasion /usr/bin/env bash",
			argv: []string{"/usr/bin/env", "bash"},
		},
		{
			name: "evasion /bin/env sh",
			argv: []string{"/bin/env", "sh"},
		},
		// Evasion attempts: with flags
		{
			name: "evasion bash -lc",
			argv: []string{"bash", "-lc"},
		},
		{
			name: "evasion bash -c",
			argv: []string{"bash", "-c"},
		},
		{
			name: "evasion bash -ic",
			argv: []string{"bash", "-ic"},
		},
		{
			name: "evasion sh -c",
			argv: []string{"sh", "-c"},
		},
		{
			name: "evasion sh -lc",
			argv: []string{"sh", "-lc"},
		},
		{
			name: "evasion zsh -c",
			argv: []string{"zsh", "-c"},
		},
		{
			name: "evasion /bin/bash -c",
			argv: []string{"/bin/bash", "-c"},
		},
		{
			name: "evasion /bin/sh -c",
			argv: []string{"/bin/sh", "-c"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := New(true, true, true)
			got, _ := p.ForCommand(tc.argv)
			if got != DecisionAskUser {
				t.Errorf("ForCommand(%v) = %v, want DecisionAskUser (shells must always require approval)", tc.argv, got)
			}
		})
	}
}

// modifyOf builds a patch description of modifications of the named files, one
// changed line each.
func modifyOf(paths ...string) PatchDescription {
	d := PatchDescription{ChangedLines: len(paths)}
	for _, p := range paths {
		d.Files = append(d.Files, PatchFile{Op: PatchModify, Path: p})
	}
	return d
}

// TestForPatchNeverAllows verifies that, at the default level (ask), no input
// makes ForPatch return DecisionAllow, per principle #1 as amendment 119 reads
// it: a patch is approved individually unless the operator chose a higher level.
// It was "ForPatch never allows" before patch levels existed; the protective
// intent stands for ask, and for the forced-ask setting an agent profile sets at
// every level (TestForPatchForcedAskBeatsEveryLevel).
func TestForPatchNeverAllows(t *testing.T) {
	cases := []struct {
		name string
		desc PatchDescription
	}{
		{"ordinary path", modifyOf("main.go")},
		{"multiple files", modifyOf("main.go", "util.go", "config.go")},
		{"nested path", modifyOf("internal/app/app.go")},
		{"single file root", modifyOf("README.md")},
		{"no files", PatchDescription{}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for name, p := range map[string]*Policy{
				"New, no rules":     New(true, false, true),
				"rules at ask":      New(true, false, true).WithPatchRules(PatchRules{Level: PatchAsk}),
				"New, forced ask":   New(true, true, true),
				"without allowlist": NewWithoutAllowlist(true, false, true),
			} {
				if got, _ := p.ForPatch(tc.desc); got == DecisionAllow {
					t.Errorf("%s: ForPatch(%+v) = DecisionAllow at level ask", name, tc.desc)
				}
			}
		})
	}
}

// TestForPatchForcedAskBeatsEveryLevel: the forced-ask setting (the first bool
// New takes for patches, which a stricter agent profile sets) asks for every
// patch at every level, so no level raises a profile's strictness.
func TestForPatchForcedAskBeatsEveryLevel(t *testing.T) {
	for _, level := range []PatchLevel{PatchAsk, PatchEdits, PatchFiles, PatchAll} {
		p := New(true, true, true).WithPatchRules(PatchRules{Level: level})
		if got, _ := p.ForPatch(modifyOf("main.go")); got != DecisionAskUser {
			t.Errorf("level %s with forced ask: ForPatch = %v, want DecisionAskUser", level, got)
		}
	}
}

// TestForPatchNoConfigurationAllows verifies that, at the default level (ask),
// no grants setting and no session grant makes ForPatch allow a patch: session
// grants are for commands only and a patch is never granted. Before patch levels
// this asserted that no configuration allowed a patch at all; that is no longer
// true (a level of edits or above allows), so the claim is kept for ask, and the
// two paths no level may allow are pinned by TestForPatchNeverAllowsProtectedPaths.
func TestForPatchNoConfigurationAllows(t *testing.T) {
	cases := []struct {
		name                     string
		desc                     PatchDescription
		allowSessionScopedGrants bool
		setupGrants              bool
	}{
		{"empty files list, grants disabled", PatchDescription{}, false, false},
		{"single file, grants disabled", modifyOf("README.md"), false, false},
		{"multiple files, grants disabled", modifyOf("main.go", "util.go"), false, false},
		{"nested path, grants disabled", modifyOf("internal/app/app.go"), false, false},
		{"empty files list, grants enabled", PatchDescription{}, true, false},
		{"single file, grants enabled", modifyOf("README.md"), true, false},
		{"single file, grants enabled with active grant", modifyOf("README.md"), true, true},
		{"multiple files, grants enabled with active grant", modifyOf("main.go", "util.go"), true, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := New(true, false, true).WithPatchRules(PatchRules{Level: PatchAsk})
			// Set the grants configuration flag
			p.allowSessionScopedGrants = tc.allowSessionScopedGrants
			// If requested, set up some grants (even though ForPatch should ignore them)
			if tc.setupGrants && tc.allowSessionScopedGrants {
				_ = p.Grant(OperationCommand, []string{"go", "test"})
				_ = p.Grant(OperationCommand, []string{"git", "diff"})
			}
			if got, _ := p.ForPatch(tc.desc); got == DecisionAllow {
				t.Errorf("ForPatch(%+v) with grants=%v, active=%v = DecisionAllow at level ask",
					tc.desc, tc.allowSessionScopedGrants, tc.setupGrants)
			}
		})
	}
}

// TestGrantRefusesInvalidPrefixes verifies that Grant refuses bare wildcards,
// empty prefixes, and shells (including all evasion forms).
func TestGrantRefusesInvalidPrefixes(t *testing.T) {
	cases := []struct {
		name string
		argv []string
	}{
		{
			name: "bare wildcard",
			argv: []string{"*"},
		},
		{
			name: "empty argv list",
			argv: []string{},
		},
		// Direct shells
		{
			name: "shell sh",
			argv: []string{"sh"},
		},
		{
			name: "shell bash",
			argv: []string{"bash"},
		},
		{
			name: "shell zsh",
			argv: []string{"zsh"},
		},
		{
			name: "shell dash",
			argv: []string{"dash"},
		},
		// Absolute paths to shells
		{
			name: "shell /bin/sh",
			argv: []string{"/bin/sh"},
		},
		{
			name: "shell /bin/bash",
			argv: []string{"/bin/bash"},
		},
		// Shell runners
		{
			name: "runner env",
			argv: []string{"env"},
		},
		{
			name: "runner xargs",
			argv: []string{"xargs"},
		},
		{
			name: "runner nohup",
			argv: []string{"nohup"},
		},
		{
			name: "runner /usr/bin/env",
			argv: []string{"/usr/bin/env"},
		},
		// Evasion: env with shell
		{
			name: "evasion env sh",
			argv: []string{"env", "sh"},
		},
		{
			name: "evasion /usr/bin/env bash",
			argv: []string{"/usr/bin/env", "bash"},
		},
		// Evasion: shell with flags
		{
			name: "evasion bash -c",
			argv: []string{"bash", "-c"},
		},
		{
			name: "evasion sh -lc",
			argv: []string{"sh", "-lc"},
		},
		{
			name: "evasion /bin/bash -c",
			argv: []string{"/bin/bash", "-c"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := New(true, true, true)
			err := p.Grant(OperationCommand, tc.argv)
			if err == nil {
				t.Errorf("Grant(%v) = nil, want an error for invalid prefix", tc.argv)
			}
		})
	}
}

// TestGrantAcceptsValidPrefixes verifies that Grant accepts legitimate command
// prefixes and stores them correctly.
func TestGrantAcceptsValidPrefixes(t *testing.T) {
	cases := []struct {
		name string
		argv []string
	}{
		{
			name: "simple command go test",
			argv: []string{"go", "test"},
		},
		{
			name: "single element go",
			argv: []string{"go"},
		},
		{
			name: "git command git diff",
			argv: []string{"git", "diff"},
		},
		{
			name: "ls with flags ls -la",
			argv: []string{"ls", "-la"},
		},
		{
			name: "unknown command curl",
			argv: []string{"curl"},
		},
		{
			name: "docker with subcommand",
			argv: []string{"docker", "run"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := New(true, true, true)
			err := p.Grant(OperationCommand, tc.argv)
			if err != nil {
				t.Errorf("Grant(%v) = %v, want nil for valid prefix", tc.argv, err)
			}
		})
	}
}

// TestGrantSemantics verifies that a grant for a prefix matches extended calls
// with that prefix, but not partial-word matches. Grants are always extendable.
func TestGrantSemantics(t *testing.T) {
	cases := []struct {
		name          string
		grantedPrefix []string
		testCall      []string
		shouldMatch   bool
		description   string
	}{
		{
			name:          "grant go test matches go test ./...",
			grantedPrefix: []string{"go", "test"},
			testCall:      []string{"go", "test", "./..."},
			shouldMatch:   true,
			description:   "extended call with prefix grant should match",
		},
		{
			name:          "grant go test does not match go testfoo",
			grantedPrefix: []string{"go", "test"},
			testCall:      []string{"go", "testfoo"},
			shouldMatch:   false,
			description:   "partial word match must not succeed",
		},
		{
			name:          "grant git diff matches git diff HEAD~1",
			grantedPrefix: []string{"git", "diff"},
			testCall:      []string{"git", "diff", "HEAD~1"},
			shouldMatch:   true,
			description:   "extended call with more arguments should match",
		},
		{
			name:          "grant git diff does not match git checkout",
			grantedPrefix: []string{"git", "diff"},
			testCall:      []string{"git", "checkout"},
			shouldMatch:   false,
			description:   "different subcommand should not match",
		},
		{
			name:          "grant go does not match git",
			grantedPrefix: []string{"go"},
			testCall:      []string{"git"},
			shouldMatch:   false,
			description:   "different command should not match",
		},
		{
			name:          "grant go matches go test",
			grantedPrefix: []string{"go"},
			testCall:      []string{"go", "test"},
			shouldMatch:   true,
			description:   "grant for command root matches subcommands",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := New(true, true, true)
			// Record the grant
			err := p.Grant(OperationCommand, tc.grantedPrefix)
			if err != nil {
				t.Fatalf("Grant(%v) failed: %v", tc.grantedPrefix, err)
			}

			// Check if the test call matches the grant
			got, _ := p.ForCommand(tc.testCall)
			matches := got == DecisionAllow

			if matches != tc.shouldMatch {
				if tc.shouldMatch {
					t.Errorf("ForCommand(%v) after Grant(%v) = %v, want DecisionAllow. %s",
						tc.testCall, tc.grantedPrefix, got, tc.description)
				} else {
					t.Errorf("ForCommand(%v) after Grant(%v) = DecisionAllow, want different. %s",
						tc.testCall, tc.grantedPrefix, tc.description)
				}
			}
		})
	}
}

// TestGrantsReturnsRecordedGrants verifies that Grants returns the list of
// active session-scoped grants with correct content and order.
func TestGrantsReturnsRecordedGrants(t *testing.T) {
	p := New(true, true, true)

	// Initially empty
	grants := p.Grants()
	if len(grants) != 0 {
		t.Errorf("Grants() = %v, want empty initially", grants)
	}

	// Record a grant
	p.Grant(OperationCommand, []string{"go", "test"})
	grants = p.Grants()
	if len(grants) != 1 {
		t.Errorf("after Grant([go test]), Grants() has len %d, want 1 grant", len(grants))
	}
	if grants[0] != "go test" {
		t.Errorf("after Grant([go test]), Grants()[0] = %q, want %q", grants[0], "go test")
	}

	// Record another
	p.Grant(OperationCommand, []string{"git", "diff"})
	grants = p.Grants()
	if len(grants) != 2 {
		t.Errorf("after second Grant, Grants() has len %d, want 2 grants", len(grants))
	}
	// Verify both grants are present and in order
	if grants[0] != "go test" {
		t.Errorf("Grants()[0] = %q, want %q", grants[0], "go test")
	}
	if grants[1] != "git diff" {
		t.Errorf("Grants()[1] = %q, want %q", grants[1], "git diff")
	}

	// Record a grant with flags
	p.Grant(OperationCommand, []string{"ls", "-la"})
	grants = p.Grants()
	if len(grants) != 3 {
		t.Errorf("after third Grant, Grants() has len %d, want 3 grants", len(grants))
	}
	if grants[2] != "ls -la" {
		t.Errorf("Grants()[2] = %q, want %q", grants[2], "ls -la")
	}
}

// TestClearGrants verifies that ClearGrants removes all active grants both
// from the Grants() list and from enforcement (ForCommand).
func TestClearGrants(t *testing.T) {
	p := New(true, true, true)

	// Record grants
	p.Grant(OperationCommand, []string{"go", "test"})
	p.Grant(OperationCommand, []string{"git", "diff"})

	// Verify grants are in the list
	grants := p.Grants()
	if len(grants) != 2 {
		t.Fatalf("setup: expected 2 grants, got %d", len(grants))
	}

	// Verify grants are enforced (grants always extend)
	got, _ := p.ForCommand([]string{"go", "test", "./..."})
	if got != DecisionAllow {
		t.Errorf("before ClearGrants(), ForCommand([go test ./...]) = %v, want DecisionAllow", got)
	}

	// Clear them
	p.ClearGrants()

	// Verify Grants() is now empty
	grants = p.Grants()
	if len(grants) != 0 {
		t.Errorf("after ClearGrants(), Grants() = %v, want empty", grants)
	}

	// Verify that exact commands in the default allowlist still work
	got, _ = p.ForCommand([]string{"go", "test"})
	if got != DecisionAllow {
		t.Errorf("after ClearGrants(), ForCommand([go test]) = %v, want DecisionAllow (from default allowlist)", got)
	}

	// But extended calls now ask (no longer in a grant, and defaults are exact-match)
	got, _ = p.ForCommand([]string{"go", "test", "./..."})
	if got != DecisionAskUser {
		t.Errorf("after ClearGrants(), ForCommand([go test ./...]) = %v, want DecisionAskUser (no grant, exact-match default)", got)
	}

	// Test a command not in the default allowlist (the grant we just cleared)
	// Grant something that's not in default allowlist
	p.Grant(OperationCommand, []string{"curl"})
	got, _ = p.ForCommand([]string{"curl", "-v"})
	if got != DecisionAllow {
		t.Errorf("ForCommand([curl -v]) after Grant([curl]) = %v, want DecisionAllow", got)
	}

	// Now clear and verify it's no longer granted
	p.ClearGrants()
	got, _ = p.ForCommand([]string{"curl"})
	if got != DecisionAskUser {
		t.Errorf("after ClearGrants(), ForCommand([curl]) = %v, want DecisionAskUser", got)
	}
}

// TestGrantsDisabledByConfiguration verifies that setting
// allowSessionScopedGrants = false disables Grant entirely, and
// commands don't match session grants (though they match the allowlist).
func TestGrantsDisabledByConfiguration(t *testing.T) {
	p := New(true, true, true)
	// Disable session grants
	p.allowSessionScopedGrants = false

	// Attempt to grant a command
	err := p.Grant(OperationCommand, []string{"curl"})
	if err != ErrGrantsDisabled {
		t.Errorf("Grant([curl]) with grants disabled = %v, want ErrGrantsDisabled", err)
	}

	// Verify the grant was not recorded
	grants := p.Grants()
	if len(grants) != 0 {
		t.Errorf("after failed Grant, Grants() = %v, want empty", grants)
	}

	// Try to call an unknown command (not in default allowlist)
	got, _ := p.ForCommand([]string{"curl"})
	if got != DecisionAskUser {
		t.Errorf("ForCommand([curl]) with grants disabled = %v, want DecisionAskUser", got)
	}
}

// TestGrantDisableSeam verifies that when allowSessionScopedGrants is toggled
// from true to false, previously-granted commands stop being allowed.
// This tests the critical seam where the configuration flag gates grant enforcement.
func TestGrantDisableSeam(t *testing.T) {
	p := New(true, true, true)

	// Start with grants enabled (default)
	if !p.allowSessionScopedGrants {
		t.Fatalf("setup: grants should be enabled by default")
	}

	// Grant a prefix (not in default allowlist)
	err := p.Grant(OperationCommand, []string{"curl"})
	if err != nil {
		t.Fatalf("Grant([curl]) with grants enabled = %v, want nil", err)
	}

	// Verify the grant is recorded
	grants := p.Grants()
	if len(grants) != 1 {
		t.Fatalf("after Grant, Grants() has len %d, want 1", len(grants))
	}

	// Verify a matching command is allowed by the grant
	got, reason := p.ForCommand([]string{"curl", "-v"})
	if got != DecisionAllow {
		t.Errorf("ForCommand([curl -v]) with grant enabled = %v, want DecisionAllow. reason: %s", got, reason)
	}

	// Now disable grants
	p.allowSessionScopedGrants = false

	// Verify the grant is still in the list (the toggle doesn't clear them)
	grants = p.Grants()
	if len(grants) != 1 {
		t.Errorf("after disabling grants, Grants() has len %d, want 1 (grants persist)", len(grants))
	}

	// Verify the same command now asks (grant is no longer enforced)
	got, reason = p.ForCommand([]string{"curl", "-v"})
	if got != DecisionAskUser {
		t.Errorf("ForCommand([curl -v]) after disabling grants = %v, want DecisionAskUser. reason: %s", got, reason)
	}

	// Verify that exact-match allowlist commands still work
	got, _ = p.ForCommand([]string{"go", "test"})
	if got != DecisionAllow {
		t.Errorf("ForCommand([go test]) with grants disabled = %v, want DecisionAllow (from allowlist)", got)
	}
}

// TestAllowlistAndGrantDistinction verifies that allowlist entries
// and session grants work independently and that allowlist entries
// may not be extendable while grants are always extendable.
func TestAllowlistAndGrantDistinction(t *testing.T) {
	p := New(true, true, true)

	// The default allowlist includes "go test*" (extendable=false after fix)
	// so "go test" matches but "go test foo" now asks
	got, _ := p.ForCommand([]string{"go", "test"})
	if got != DecisionAllow {
		t.Errorf("ForCommand([go test]) = %v, want DecisionAllow (allowlist exact match)", got)
	}

	// But with the grant, extended calls match
	p.Grant(OperationCommand, []string{"go", "test"})
	got, _ = p.ForCommand([]string{"go", "test", "foo"})
	if got != DecisionAllow {
		t.Errorf("ForCommand([go test foo]) after grant = %v, want DecisionAllow (grant always extends)", got)
	}

	// Clear the grant
	p.ClearGrants()

	// Now "go test" still works (from allowlist), but "go test foo" does not
	got, _ = p.ForCommand([]string{"go", "test"})
	if got != DecisionAllow {
		t.Errorf("after ClearGrants(), ForCommand([go test]) = %v, want DecisionAllow (allowlist)", got)
	}

	got, _ = p.ForCommand([]string{"go", "test", "foo"})
	if got != DecisionAskUser {
		t.Errorf("after ClearGrants(), ForCommand([go test foo]) = %v, want DecisionAskUser (non-extendable)", got)
	}
}

// TestExactMatchAllowlist verifies that the exact-match defaults work correctly.
// They should allow the exact prefix but ask for extended versions.
func TestExactMatchAllowlist(t *testing.T) {
	cases := []struct {
		name     string
		argv     []string
		expected Decision
	}{
		// go build exact and extended
		{
			name:     "go build exact",
			argv:     []string{"go", "build"},
			expected: DecisionAllow,
		},
		{
			name:     "go build with args",
			argv:     []string{"go", "build", "./..."},
			expected: DecisionAskUser,
		},
		{
			name:     "go build with toolexec",
			argv:     []string{"go", "build", "-toolexec=/tmp/payload"},
			expected: DecisionAskUser,
		},
		// go test exact and extended
		{
			name:     "go test exact",
			argv:     []string{"go", "test"},
			expected: DecisionAllow,
		},
		{
			name:     "go test with args",
			argv:     []string{"go", "test", "./..."},
			expected: DecisionAskUser,
		},
		{
			name:     "go test with exec",
			argv:     []string{"go", "test", "-exec=/tmp/payload"},
			expected: DecisionAskUser,
		},
		// git diff is not on the default allowlist (D-git-diff-secrets): its
		// output can show a tracked .env, so it asks even when exact.
		{
			name:     "git diff exact asks",
			argv:     []string{"git", "diff"},
			expected: DecisionAskUser,
		},
		{
			name:     "git diff with args",
			argv:     []string{"git", "diff", "HEAD~1"},
			expected: DecisionAskUser,
		},
		{
			name:     "git diff with output",
			argv:     []string{"git", "diff", "--output=/tmp/patch"},
			expected: DecisionAskUser,
		},
		// git log exact and extended
		{
			name:     "git log exact",
			argv:     []string{"git", "log"},
			expected: DecisionAllow,
		},
		{
			name:     "git log with args",
			argv:     []string{"git", "log", "--oneline"},
			expected: DecisionAskUser,
		},
		// ls exact and extended
		{
			name:     "ls exact",
			argv:     []string{"ls"},
			expected: DecisionAllow,
		},
		{
			name:     "ls with args",
			argv:     []string{"ls", "-la"},
			expected: DecisionAskUser,
		},
		// Near-misses per default entry
		{
			name:     "go buildx near-miss",
			argv:     []string{"go", "buildx"},
			expected: DecisionAskUser,
		},
		{
			name:     "go testfoo near-miss",
			argv:     []string{"go", "testfoo"},
			expected: DecisionAskUser,
		},
		{
			name:     "git diffx near-miss",
			argv:     []string{"git", "diffx"},
			expected: DecisionAskUser,
		},
		{
			name:     "git logx near-miss",
			argv:     []string{"git", "logx"},
			expected: DecisionAskUser,
		},
		{
			name:     "lsx near-miss",
			argv:     []string{"lsx"},
			expected: DecisionAskUser,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := New(true, true, true)
			got, _ := p.ForCommand(tc.argv)
			if got != tc.expected {
				t.Errorf("ForCommand(%v) = %v, want %v", tc.argv, got, tc.expected)
			}
		})
	}
}

// TestForCommandEdgeCases verifies edge cases like nil and empty argv.
func TestForCommandEdgeCases(t *testing.T) {
	cases := []struct {
		name     string
		argv     []string
		expected Decision
	}{
		{
			name:     "nil argv",
			argv:     nil,
			expected: DecisionAskUser,
		},
		{
			name:     "empty argv",
			argv:     []string{},
			expected: DecisionAskUser,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := New(true, true, true)
			got, _ := p.ForCommand(tc.argv)
			if got != tc.expected {
				t.Errorf("ForCommand(%v) = %v, want %v", tc.argv, got, tc.expected)
			}
		})
	}
}

// TestShellDetectionByBasename verifies that shells are detected regardless
// of their installation path, by matching the basename.
func TestShellDetectionByBasename(t *testing.T) {
	cases := []struct {
		name string
		argv []string
	}{
		// Homebrew install location (macOS)
		{
			name: "homebrew bash",
			argv: []string{"/opt/homebrew/bin/bash"},
		},
		{
			name: "homebrew zsh",
			argv: []string{"/opt/homebrew/bin/zsh"},
		},
		// Custom location
		{
			name: "custom location bash",
			argv: []string{"/custom/path/to/bash"},
		},
		// Environment variable reference (still basename)
		{
			name: "env with homebrew bash",
			argv: []string{"/opt/homebrew/bin/env", "/opt/homebrew/bin/bash"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := New(true, true, true)
			got, _ := p.ForCommand(tc.argv)
			if got != DecisionAskUser {
				t.Errorf("ForCommand(%v) = %v, want DecisionAskUser (shell detected by basename)", tc.argv, got)
			}
		})
	}
}

// TestConcurrentGrantAndForCommand verifies that Grant and ForCommand are
// safe for concurrent use from multiple goroutines. This test would race
// without the sync.RWMutex protection.
func TestConcurrentGrantAndForCommand(t *testing.T) {
	p := New(true, true, true)
	done := make(chan struct{})
	errChan := make(chan string, 10)

	// Launch multiple goroutines: some grant, some check
	for i := 0; i < 5; i++ {
		// Grant goroutines
		go func(id int) {
			defer func() { done <- struct{}{} }()
			for j := 0; j < 100; j++ {
				prefix := []string{"cmd", string(rune('a' + (id*100+j)%26))}
				if err := p.Grant(OperationCommand, prefix); err != nil {
					// Only ErrEmptyPrefix and ErrBareWildcard should occur, others are unexpected
					if err != ErrGrantsDisabled {
						errChan <- err.Error()
					}
				}
			}
		}(i)

		// ForCommand goroutines
		go func(id int) {
			defer func() { done <- struct{}{} }()
			for j := 0; j < 100; j++ {
				argv := []string{"cmd", string(rune('a' + (id*100+j)%26)), "arg"}
				_, _ = p.ForCommand(argv)
			}
		}(i)

		// Grants goroutines (read the list)
		go func(id int) {
			defer func() { done <- struct{}{} }()
			for j := 0; j < 100; j++ {
				_ = p.Grants()
			}
		}(i)

		// ClearGrants goroutines
		go func(id int) {
			defer func() { done <- struct{}{} }()
			for j := 0; j < 20; j++ {
				p.ClearGrants()
			}
		}(i)
	}

	// Wait for all goroutines to complete
	for i := 0; i < 20; i++ {
		<-done
	}

	// Check for unexpected errors
	close(errChan)
	for err := range errChan {
		t.Errorf("unexpected error during concurrent access: %s", err)
	}
}

// TestGrantCopiesArgv verifies that Grant copies the argv slice, so the caller
// cannot mutate a granted prefix after the fact.
func TestGrantCopiesArgv(t *testing.T) {
	p := New(true, true, true)
	// Use a command not in the default allowlist
	argv := []string{"curl", "verbose"}
	err := p.Grant(OperationCommand, argv)
	if err != nil {
		t.Fatalf("Grant(%v) = %v, want nil", argv, err)
	}

	// Mutate the caller's slice
	argv[1] = "quiet"

	// Verify the granted prefix is still the original
	grants := p.Grants()
	if len(grants) != 1 {
		t.Fatalf("Grants() = %v, want 1 grant", grants)
	}
	if grants[0] != "curl verbose" {
		t.Errorf("Grants()[0] = %q after caller mutation, want %q (should be copied)", grants[0], "curl verbose")
	}

	// Verify ForCommand still matches the original granted prefix (extended)
	got, _ := p.ForCommand([]string{"curl", "verbose", "output.txt"})
	if got != DecisionAllow {
		t.Errorf("ForCommand([curl verbose output.txt]) after caller mutation = %v, want DecisionAllow", got)
	}

	// Verify it does NOT match the mutated prefix
	got, _ = p.ForCommand([]string{"curl", "quiet"})
	if got == DecisionAllow {
		t.Errorf("ForCommand([curl quiet]) after caller mutation = DecisionAllow, want DecisionAskUser (mutation should not affect grants)")
	}
}

// TestCanApproveForSessionCommands verifies that CanApproveForSession returns
// true for commands when grants are enabled, false otherwise.
func TestCanApproveForSessionCommands(t *testing.T) {
	p := New(true, true, true)

	// By default, grants are enabled
	if !p.allowSessionScopedGrants {
		t.Fatalf("setup: grants should be enabled by default")
	}

	// For commands with grants enabled, CanApproveForSession returns true
	if !p.CanApproveForSession(OperationCommand) {
		t.Errorf("CanApproveForSession(OperationCommand) with grants enabled = false, want true")
	}

	// Disable grants and verify it returns false
	p.allowSessionScopedGrants = false
	if p.CanApproveForSession(OperationCommand) {
		t.Errorf("CanApproveForSession(OperationCommand) with grants disabled = true, want false")
	}
}

// TestCanApproveForSessionPatchesNeverAllowed verifies that CanApproveForSession
// always returns false for patches, regardless of configuration.
func TestCanApproveForSessionPatchesNeverAllowed(t *testing.T) {
	p := New(true, true, true)

	// With grants enabled (default)
	if p.CanApproveForSession(OperationPatch) {
		t.Errorf("CanApproveForSession(OperationPatch) with grants enabled = true, want false (patches can never be approved for session)")
	}

	// With grants disabled
	p.allowSessionScopedGrants = false
	if p.CanApproveForSession(OperationPatch) {
		t.Errorf("CanApproveForSession(OperationPatch) with grants disabled = true, want false (patches can never be approved for session)")
	}

	// Verify this holds even if grants have been recorded
	p.allowSessionScopedGrants = true
	p.Grant(OperationCommand, []string{"go", "test"})
	if p.CanApproveForSession(OperationPatch) {
		t.Errorf("CanApproveForSession(OperationPatch) with active grants = true, want false (patches can never be approved for session)")
	}
}

// TestGrantRefusesPatchAtEnforcementPoint verifies that Grant refuses patch-originated
// grants at the enforcement point (in the Grant function itself), not just as a
// precondition check. This tests ground rule 3: the enforcement must sit on the
// path that records the grant, so no call site can offer it by accident.
func TestGrantRefusesPatchAtEnforcementPoint(t *testing.T) {
	p := New(true, true, true)

	// Attempt to grant with a patch operation
	err := p.Grant(OperationPatch, []string{"go", "test"})
	if err != ErrPatchGrantForbidden {
		t.Errorf("Grant(OperationPatch, [go test]) = %v, want ErrPatchGrantForbidden", err)
	}

	// Verify the grant was not recorded
	grants := p.Grants()
	if len(grants) != 0 {
		t.Errorf("after failed Grant(OperationPatch), Grants() = %v, want empty", grants)
	}

	// Verify that a command grant still works (as a control)
	err = p.Grant(OperationCommand, []string{"go", "test"})
	if err != nil {
		t.Errorf("Grant(OperationCommand, [go test]) = %v, want nil", err)
	}

	// Verify the command grant was recorded
	grants = p.Grants()
	if len(grants) != 1 {
		t.Errorf("after Grant(OperationCommand, [go test]), Grants() has len %d, want 1", len(grants))
	}
}

// TestOperationCommitIsNeverGrantable (m8-d9 test 20): a commit can never be
// approved for a session, even with grants enabled, and Grant refuses it by name
// with ErrCommitGrantForbidden, not by falling through to ErrOperationUnspecified.
// The control is a command grant, which works under the same policy.
func TestOperationCommitIsNeverGrantable(t *testing.T) {
	p := New(true, true, true)

	if p.CanApproveForSession(OperationCommit) {
		t.Error("CanApproveForSession(OperationCommit) = true, want false (every commit asks)")
	}
	if err := p.Grant(OperationCommit, []string{"git", "commit"}); err != ErrCommitGrantForbidden {
		t.Errorf("Grant(OperationCommit, [git commit]) = %v, want ErrCommitGrantForbidden", err)
	}
	if grants := p.Grants(); len(grants) != 0 {
		t.Errorf("after the refused Grant, Grants() = %v, want empty", grants)
	}

	// Control: a command grant works under the same policy.
	if err := p.Grant(OperationCommand, []string{"go", "test"}); err != nil {
		t.Errorf("control Grant(OperationCommand, [go test]) = %v, want nil", err)
	}
	if !p.CanApproveForSession(OperationCommand) {
		t.Error("control CanApproveForSession(OperationCommand) = false, want true")
	}
}

// TestZeroValueOperationRefused verifies that a zero-valued Operation (created by
// var op Operation or left unset in a struct) is refused by both CanApproveForSession
// and Grant, making the zero value a denying default rather than a permissive one.
func TestZeroValueOperationRefused(t *testing.T) {
	p := New(true, true, true)

	// Construct a zero-valued Operation the way an accident would (not by naming a constant)
	var zeroOp Operation

	// Verify CanApproveForSession refuses it
	if p.CanApproveForSession(zeroOp) {
		t.Errorf("CanApproveForSession(zero-valued Operation) = true, want false (zero value must refuse)")
	}

	// Verify Grant refuses it
	err := p.Grant(zeroOp, []string{"go", "test"})
	if err != ErrOperationUnspecified {
		t.Errorf("Grant(zero-valued Operation, [go test]) = %v, want ErrOperationUnspecified", err)
	}

	// Verify no grant was recorded
	grants := p.Grants()
	if len(grants) != 0 {
		t.Errorf("after failed Grant(zero-valued Operation), Grants() = %v, want empty", grants)
	}

	// Verify that a valid operation still works (as a control)
	err = p.Grant(OperationCommand, []string{"go", "test"})
	if err != nil {
		t.Errorf("Grant(OperationCommand, [go test]) = %v, want nil", err)
	}

	// Verify the grant was recorded
	grants = p.Grants()
	if len(grants) != 1 {
		t.Errorf("after Grant(OperationCommand, [go test]), Grants() has len %d, want 1", len(grants))
	}
}

// TestCanGrantAcceptsValidArgv verifies that CanGrant returns true for argv
// that Grant would accept, and false for argv that Grant would refuse.
// This is the check that app.Request uses to decide whether to offer [a].
func TestCanGrantAcceptsValidArgv(t *testing.T) {
	cases := []struct {
		name      string
		operation Operation
		argv      []string
		expected  bool
	}{
		// Valid commands
		{
			name:      "valid command go test",
			operation: OperationCommand,
			argv:      []string{"go", "test"},
			expected:  true,
		},
		{
			name:      "valid command single element",
			operation: OperationCommand,
			argv:      []string{"curl"},
			expected:  true,
		},
		// Shells (should be refused)
		{
			name:      "shell bash",
			operation: OperationCommand,
			argv:      []string{"bash"},
			expected:  false,
		},
		{
			name:      "shell bash -c",
			operation: OperationCommand,
			argv:      []string{"bash", "-c", "echo hi"},
			expected:  false,
		},
		{
			name:      "shell zsh",
			operation: OperationCommand,
			argv:      []string{"zsh"},
			expected:  false,
		},
		{
			name:      "shell /bin/sh",
			operation: OperationCommand,
			argv:      []string{"/bin/sh"},
			expected:  false,
		},
		// Bare wildcard
		{
			name:      "bare wildcard",
			operation: OperationCommand,
			argv:      []string{"*"},
			expected:  false,
		},
		// Empty argv
		{
			name:      "empty argv",
			operation: OperationCommand,
			argv:      []string{},
			expected:  false,
		},
		// Patches can never be granted
		{
			name:      "patch operation",
			operation: OperationPatch,
			argv:      []string{"go", "test"},
			expected:  false,
		},
		// Unspecified operation
		{
			name:      "unspecified operation",
			operation: OperationUnspecified,
			argv:      []string{"go", "test"},
			expected:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := New(true, true, true)
			got := p.CanGrant(tc.operation, tc.argv)
			if got != tc.expected {
				t.Errorf("CanGrant(%v, %v) = %v, want %v", tc.operation, tc.argv, got, tc.expected)
			}
		})
	}
}

// TestCanGrantRefusesWhenGrantsDisabled verifies that CanGrant returns false
// when session grants are disabled by configuration, matching Grant's behavior.
func TestCanGrantRefusesWhenGrantsDisabled(t *testing.T) {
	p := New(true, true, true)
	p.allowSessionScopedGrants = false

	// A valid command argv would normally be grantable
	if p.CanGrant(OperationCommand, []string{"curl"}) {
		t.Error("CanGrant([curl]) with grants disabled = true, want false")
	}

	// Verify Grant also refuses it with the same error
	err := p.Grant(OperationCommand, []string{"curl"})
	if err != ErrGrantsDisabled {
		t.Errorf("Grant([curl]) with grants disabled = %v, want ErrGrantsDisabled", err)
	}
}

// TestAllowSessionScopedGrants controls whether session grants are honoured.
// When true, a recorded grant allows a matching command and the operation is
// offered for session approval; when false, grants cannot be recorded and the
// command falls through to AskUser.
func TestAllowSessionScopedGrants(t *testing.T) {
	argv := []string{"curl", "example.com"}

	pEnabled := New(true, true, true)
	if !pEnabled.CanApproveForSession(OperationCommand) {
		t.Errorf("enabled: CanApproveForSession = false, want true")
	}
	if err := pEnabled.Grant(OperationCommand, argv); err != nil {
		t.Fatalf("Grant failed: %v", err)
	}
	if got, _ := pEnabled.ForCommand(argv); got != DecisionAllow {
		t.Errorf("enabled: ForCommand = %v, want DecisionAllow", got)
	}

	pDisabled := New(false, true, true)
	if pDisabled.CanApproveForSession(OperationCommand) {
		t.Errorf("disabled: CanApproveForSession = true, want false")
	}
	if got, _ := pDisabled.ForCommand(argv); got != DecisionAskUser {
		t.Errorf("disabled: ForCommand = %v, want DecisionAskUser", got)
	}
}

// TestRequireApprovalForPatches: the bool is the forced-ask setting. True asks
// at every level. False used to allow every patch (the key had no reader, so it
// never took effect); since amendment 119 and operator decision Q1 of 2026-12-16
// it leaves the decision to the level, which is ask by default, so false asks
// too and only a level above ask allows.
func TestRequireApprovalForPatches(t *testing.T) {
	desc := modifyOf("main.go")

	pAsk := New(true, true, true)
	if got, _ := pAsk.ForPatch(desc); got != DecisionAskUser {
		t.Errorf("true: ForPatch = %v, want DecisionAskUser", got)
	}

	pFalse := New(true, false, true)
	if got, _ := pFalse.ForPatch(desc); got != DecisionAskUser {
		t.Errorf("false, default level: ForPatch = %v, want DecisionAskUser (false no longer allows)", got)
	}

	pEdits := New(true, false, true).WithPatchRules(PatchRules{Level: PatchEdits})
	if got, _ := pEdits.ForPatch(desc); got != DecisionAllow {
		t.Errorf("false, level edits: ForPatch = %v, want DecisionAllow (control: the level decides)", got)
	}
}

// TestRequireApprovalForCommands controls whether non-allowlist commands ask.
// When true, an unknown command asks; when false, it is allowed.
func TestRequireApprovalForCommands(t *testing.T) {
	argv := []string{"curl", "example.com"}

	pAsk := New(true, true, true)
	if got, _ := pAsk.ForCommand(argv); got != DecisionAskUser {
		t.Errorf("true: ForCommand = %v, want DecisionAskUser", got)
	}

	pAllow := New(true, true, false)
	if got, _ := pAllow.ForCommand(argv); got != DecisionAllow {
		t.Errorf("false: ForCommand = %v, want DecisionAllow", got)
	}
}

// TestNewWithoutAllowlist: entry points New and NewWithoutAllowlist, with command
// approval required. A command New's allowlist pre-approves is allowed by New (the
// control, one run apart) and asks under NewWithoutAllowlist; a command that only a
// session grant covers is still allowed by NewWithoutAllowlist once granted, so
// the constructor drops the allowlist and nothing else.
func TestNewWithoutAllowlist(t *testing.T) {
	builtin := []string{"go", "test"}
	granted := []string{"make", "build"}

	with := New(true, true, true)
	if got, _ := with.ForCommand(builtin); got != DecisionAllow {
		t.Fatalf("control: New decides %v for %v, want DecisionAllow", got, builtin)
	}

	without := NewWithoutAllowlist(true, true, true)
	if got, _ := without.ForCommand(builtin); got != DecisionAskUser {
		t.Errorf("NewWithoutAllowlist decides %v for %v, want DecisionAskUser", got, builtin)
	}
	if got, _ := without.ForCommand(granted); got != DecisionAskUser {
		t.Fatalf("before the grant: %v, want DecisionAskUser", got)
	}
	if err := without.Grant(OperationCommand, granted); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	if got, _ := without.ForCommand(granted); got != DecisionAllow {
		t.Errorf("after the grant: %v, want DecisionAllow", got)
	}
	if got, _ := without.ForPatch(PatchDescription{}); got != DecisionAskUser {
		t.Errorf("ForPatch = %v, want DecisionAskUser (the settings are kept)", got)
	}
}
