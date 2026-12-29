// Package arch holds the architecture tests.
//
// Plan §2's dependency rules are enforced here rather than by code review, and
// they bind a guarded package's test files (in-package and external) as well as
// its own. The value is entirely in the timing: the day internal/provider first
// appears is precisely the day nobody is thinking about import rules, and this
// test is already in place to catch it.
package arch

import (
	"os/exec"
	"strings"
	"testing"
)

const modulePrefix = "github.com/djm56/kirsch/"

// forbidden lists the edges plan §2 and architecture.md §3 rule out.
//
// architecture.md is stricter than the plan for internal/agent — it adds policy
// and session — and architecture.md wins on structure, so the stricter form is
// what is enforced.
var forbidden = map[string][]string{
	"internal/agent": {
		// Amendment 92 allows model interfaces; this entry forbids the package.
		"internal/model",
		"internal/tui",
		"internal/provider",
		"internal/tool",
		"internal/policy",
		"internal/session",
	},
	"internal/agent/prompt": {
		// Amendment 92 allows model interfaces; this entry forbids the package.
		"internal/model",
		"internal/tui",
		"internal/provider",
		"internal/tool",
		"internal/policy",
		"internal/session",
	},
	"internal/tui": {
		"internal/model", // amendment 92: the UI receives role and model names as strings
		"internal/provider",
		"internal/tool",
		"internal/workspace",
		"internal/agent",
		// The approval policy file belongs to `kirsch run` alone (m8-d3, design 8.3):
		// the TUI never reads one, and the package that parses and applies it is
		// out of its reach altogether. TestTUIImportsNoPolicy pins this entry and
		// TestTUIDepsExcludePolicy checks it transitively.
		"internal/policy",
	},
	// Doctor only reports. The rule forbids the UI, the app and the agent loop,
	// and leaves session, tool and provider open for its probes. Because the
	// match is by prefix, "internal/agent" also covers internal/agent/prompt;
	// doctor's one exception, listed in allowed below, is internal/agent/prompt
	// itself (the project-context loader). internal/agent and every other
	// package under it stay forbidden.
	"internal/doctor": {
		"internal/tui",
		"internal/app",
		"internal/agent",
	},
	// The clipboard package is a leaf: it imports no internal package at all, so
	// the one prefix "internal" bans every package of ours (architecture.md §3
	// rule 6).
	"internal/clipboard": {
		"internal",
	},
	// The model catalog is a leaf: it imports no internal package at all
	// (callers pass the user-file path in), so the one prefix "internal" bans
	// every package of ours.
	"internal/model": {
		"internal",
	},
	// The command loader is a leaf: callers pass the directories and the
	// built-in names in, so the one prefix "internal" bans every package of ours.
	"internal/command": {
		"internal",
	},
	// The project file enumerator is a leaf apart from internal/command, whose
	// directory rules it shares (amendment 116): the one prefix "internal" bans
	// every package of ours and allowed below lets internal/command back in. Its
	// test that compares it with the agent loader lives in cmd/kirsch, so that
	// no exception for internal/agent is needed.
	"internal/projectfiles": {
		"internal",
	},
	// The path key is a leaf: internal/patch, internal/policy and
	// internal/workspace all compare file names through it, so it must import
	// none of them, or any package of ours (plan amendment 119 (15)).
	"internal/pathkey": {
		"internal",
	},
	"internal/session": {
		"internal/tui",
		"internal/provider",
		"internal/tool",
		"internal/policy",
		"internal/workspace",
	},
	// The event package is a leaf: plain event types, imported by the TUI and by
	// the headless path alike, so it must reach neither (m8-d1).
	"internal/event": {
		"internal",
	},
	// The sanitiser is a leaf apart from the ANSI stripper it shares with the
	// clipboard: the one prefix "internal" bans every package of ours and allowed
	// below lets internal/clipboard back in (m8-d1).
	"internal/textsafe": {
		"internal",
	},
	// The JSON frontend is the headless path's output. It may import the event
	// types and the sanitiser and no other package of ours, so it cannot import
	// tui, app, agent, provider, tool, policy, session or workspace (m8-d1). The
	// one prefix "internal" bans every package of ours and allowed below lets event
	// and textsafe back in. TestJSONFrontendDepsExcludeTUI checks the same thing
	// transitively.
	"internal/jsonfe": {
		"internal",
	},
	// The hook runner is a leaf: it starts one command and reports what happened,
	// so the one prefix "internal" bans every package of ours (m85-d2, D1, D10).
	// That is also what keeps a hook's output from reaching policy, config or the
	// patch path: the runner cannot import any of them.
	"internal/hook": {
		"internal",
	},
}

// allowed lists, per guarded package, imports that a prefix in forbidden would
// otherwise ban. Each entry is matched exactly: allowing internal/agent/prompt
// does not allow internal/agent or any other package under it.
var allowed = map[string][]string{
	"internal/doctor":       {"internal/agent/prompt"},
	"internal/projectfiles": {"internal/command"},
	"internal/textsafe":     {"internal/clipboard"},
	"internal/jsonfe":       {"internal/event", "internal/textsafe"},
}

// isAllowed reports whether pkg may import dep despite a forbidden prefix.
func isAllowed(pkg, dep string) bool {
	for _, a := range allowed[pkg] {
		if dep == a {
			return true
		}
	}
	return false
}

// importSource names where in a package an import was found, for the error
// message: the package's own files, its in-package tests (package x, _test.go)
// or its external tests (package x_test).
type importSource string

const (
	fromPackage       importSource = "the package"
	fromInPackageTest importSource = "its in-package tests"
	fromExternalTest  importSource = "its external tests"
)

// TestImportRules fails if any forbidden edge exists.
//
// It runs go list over the module and checks, for each package the forbidden
// table guards, the imports of the package, of its in-package tests
// (TestImports) and of its external tests (XTestImports), against the same
// table and the same allowed mechanism. An entry whose package is missing is
// skipped. The test fails when no guarded package is inspected at all, and when
// the total count of in-package test imports across the guarded packages is
// zero: go list reports in-package test imports for the guarded packages in
// this tree, so a zero total means the TestImports field is not being read.
func TestImportRules(t *testing.T) {
	// "|" cannot occur in an import path, so it separates the four lists safely.
	out, err := exec.Command("go", "list", "-deps=false", "-f",
		"{{.ImportPath}}|{{join .Imports \" \"}}|{{join .TestImports \" \"}}|{{join .XTestImports \" \"}}",
		"../...").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}

	checked, testImports := 0, 0
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		parts := strings.Split(line, "|")
		if len(parts) != 4 {
			t.Fatalf("go list line has %d |-separated fields, want 4: %q", len(parts), line)
		}
		pkg := strings.TrimPrefix(strings.TrimSpace(parts[0]), modulePrefix)
		banned, guarded := forbidden[pkg]
		if !guarded {
			continue
		}
		checked++
		testImports += len(strings.Fields(parts[2]))
		for _, src := range []struct {
			from importSource
			imps string
		}{
			{fromPackage, parts[1]},
			{fromInPackageTest, parts[2]},
			{fromExternalTest, parts[3]},
		} {
			for _, imp := range strings.Fields(src.imps) {
				dep := strings.TrimPrefix(imp, modulePrefix)
				if dep == imp {
					continue // not one of ours
				}
				if isAllowed(pkg, dep) {
					continue
				}
				for _, b := range banned {
					if dep == b || strings.HasPrefix(dep, b+"/") {
						t.Errorf("illegal import: %s must not import %s, found in %s "+
							"(rule %q in the forbidden table, internal/arch/imports_test.go)",
							pkg, dep, src.from, b)
					}
				}
			}
		}
	}

	if checked == 0 {
		t.Fatal("no guarded package was inspected; the go list invocation is probably wrong")
	}
	if testImports == 0 {
		t.Fatal("no in-package test import of a guarded package was inspected; the go list template is probably wrong")
	}
	t.Logf("checked %d guarded package(s) of %d rules", checked, len(forbidden))
}

// TestAllowedIsExact pins the exceptions: doctor may import
// internal/agent/prompt and nothing else under internal/agent, projectfiles may
// import internal/command and nothing else, and no other guarded package gains
// either exception. Called directly, because the
// subpackages that must stay forbidden do not exist to import.
func TestAllowedIsExact(t *testing.T) {
	for _, tc := range []struct {
		pkg, dep string
		want     bool
	}{
		{"internal/doctor", "internal/agent/prompt", true},
		{"internal/doctor", "internal/agent", false},
		{"internal/doctor", "internal/agent/prompt/sub", false},
		{"internal/doctor", "internal/agent/other", false},
		{"internal/doctor", "internal/agent/promptx", false},
		{"internal/tui", "internal/agent/prompt", false},
		{"internal/session", "internal/agent/prompt", false},
		{"internal/projectfiles", "internal/command", true},
		{"internal/projectfiles", "internal/agent", false},
		{"internal/projectfiles", "internal/command/sub", false},
		{"internal/doctor", "internal/command", false},
		{"internal/textsafe", "internal/clipboard", true},
		{"internal/textsafe", "internal/clipboard/sub", false},
		{"internal/textsafe", "internal/tui", false},
		{"internal/event", "internal/clipboard", false},
		{"internal/event", "internal/textsafe", false},
		{"internal/jsonfe", "internal/event", true},
		{"internal/jsonfe", "internal/textsafe", true},
		{"internal/jsonfe", "internal/tui", false},
		{"internal/jsonfe", "internal/app", false},
		{"internal/jsonfe", "internal/clipboard", false},
		{"internal/jsonfe", "internal/event/sub", false},
	} {
		if got := isAllowed(tc.pkg, tc.dep); got != tc.want {
			t.Errorf("isAllowed(%q, %q) = %v, want %v", tc.pkg, tc.dep, got, tc.want)
		}
	}
}

// TestGuardedPackagesAreReal keeps part of the rule table honest: a typo in the
// package name of one of the entries it names would make TestImportRules skip
// that entry and pass.
func TestGuardedPackagesAreReal(t *testing.T) {
	out, err := exec.Command("go", "list", "../...").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	exists := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		exists[strings.TrimPrefix(line, modulePrefix)] = true
	}
	// The packages below must exist. TestImportRules skips a table
	// entry whose package is missing, so a typo in one of these names would
	// pass silently. The other entries are not checked here.
	if !exists["internal/tui"] {
		t.Error("internal/tui not found; the rule table or the module path is wrong")
	}
	if !exists["internal/clipboard"] {
		t.Error("internal/clipboard not found; the rule table or the module path is wrong")
	}
	if !exists["internal/model"] {
		t.Error("internal/model not found; the rule table or the module path is wrong")
	}
	if !exists["internal/command"] {
		t.Error("internal/command not found; the rule table or the module path is wrong")
	}
	if !exists["internal/projectfiles"] {
		t.Error("internal/projectfiles not found; the rule table or the module path is wrong")
	}
	if !exists["internal/pathkey"] {
		t.Error("internal/pathkey not found; the rule table or the module path is wrong")
	}
	if !exists["internal/doctor"] {
		t.Error("internal/doctor not found; the rule table or the module path is wrong")
	}
	if !exists["internal/event"] {
		t.Error("internal/event not found; the rule table or the module path is wrong")
	}
	if !exists["internal/textsafe"] {
		t.Error("internal/textsafe not found; the rule table or the module path is wrong")
	}
	if !exists["internal/jsonfe"] {
		t.Error("internal/jsonfe not found; the rule table or the module path is wrong")
	}
	if !exists["internal/hook"] {
		t.Error("internal/hook not found; the rule table or the module path is wrong")
	}
}

// TestTUIImportsNoPolicy pins the table entry that keeps internal/tui from
// internal/policy (m8-d3, design 8.3 layer 3). TestImportRules enforces the table
// only for what it lists, so dropping the entry would pass it silently; this test
// fails when the entry is gone. It also runs the one edge through the same
// matching, so a dependency of the form "internal/policy/..." is covered too.
func TestTUIImportsNoPolicy(t *testing.T) {
	banned, ok := forbidden["internal/tui"]
	if !ok {
		t.Fatal("internal/tui has no rule in the forbidden table")
	}
	found := false
	for _, b := range banned {
		if b == "internal/policy" {
			found = true
		}
	}
	if !found {
		t.Error("the forbidden table does not keep internal/tui from internal/policy (m8-d3: the TUI never reads the approval file)")
	}
	if isAllowed("internal/tui", "internal/policy") {
		t.Error("internal/tui is allowed to import internal/policy")
	}
}

// TestTUIDepsExcludePolicy fails if the TUI can reach internal/policy, directly or
// through a dependency. TestImportRules checks direct imports only; the claim that
// the TUI never reads the approval file is the transitive one (m8-d3, design 8.3
// layer 3), in the style of TestJSONFrontendDepsExcludeTUI. Today it holds with no
// code change: the TUI's dependencies are event, textsafe, command and clipboard.
func TestTUIDepsExcludePolicy(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", "../tui").Output()
	if err != nil {
		t.Fatalf("go list -deps: %v", err)
	}
	deps := strings.Fields(string(out))
	if len(deps) == 0 {
		t.Fatal("go list -deps returned nothing; the invocation is probably wrong")
	}
	sawEvent := false
	for _, dep := range deps {
		switch {
		case dep == modulePrefix+"internal/event":
			sawEvent = true
		case dep == modulePrefix+"internal/policy" || strings.HasPrefix(dep, modulePrefix+"internal/policy/"):
			t.Errorf("the TUI reaches %s through its dependencies", dep)
		}
	}
	if !sawEvent {
		t.Error("internal/event is missing from the TUI's dependencies; the listing is probably wrong")
	}
}

// TestJSONFrontendDepsExcludeTUI fails if the JSON frontend can reach the TUI,
// the app or Bubble Tea, directly or through a dependency. TestImportRules checks
// direct imports only; the headless output path's claim is the transitive one.
func TestJSONFrontendDepsExcludeTUI(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", "../jsonfe").Output()
	if err != nil {
		t.Fatalf("go list -deps: %v", err)
	}
	deps := strings.Fields(string(out))
	if len(deps) == 0 {
		t.Fatal("go list -deps returned nothing; the invocation is probably wrong")
	}
	sawEvent := false
	for _, dep := range deps {
		switch {
		case dep == modulePrefix+"internal/event":
			sawEvent = true
		case dep == modulePrefix+"internal/tui",
			dep == modulePrefix+"internal/app",
			strings.HasPrefix(dep, "github.com/charmbracelet/"):
			t.Errorf("the JSON frontend reaches %s through its dependencies", dep)
		}
	}
	if !sawEvent {
		t.Error("internal/event is missing from the JSON frontend's dependencies; the listing is probably wrong")
	}
}
