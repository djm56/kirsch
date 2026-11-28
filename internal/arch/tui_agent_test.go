package arch

import (
	"os/exec"
	"strings"
	"testing"
)

// depsOf returns the import path of every package that pkg depends on, directly
// or through another package, including the dependencies of its own tests. pkg is
// a path under the module, such as "internal/tui".
func depsOf(t *testing.T, pkg string) []string {
	t.Helper()
	out, err := exec.Command("go", "list", "-test", "-deps", "-f", "{{.ImportPath}}", modulePrefix+pkg).Output()
	if err != nil {
		t.Fatalf("go list -deps %s: %v", pkg, err)
	}
	return strings.Fields(string(out))
}

// agentDeps returns the entries of deps that are internal/agent or a package
// under it.
func agentDeps(deps []string) []string {
	var out []string
	for _, d := range deps {
		if d == modulePrefix+"internal/agent" || strings.HasPrefix(d, modulePrefix+"internal/agent/") {
			out = append(out, d)
		}
	}
	return out
}

// TestTUIReceivesNoAgentTypes (T10): entry point go list -deps over internal/tui,
// its test files included. The UI is given an agent profile's name as a string and
// nothing else of it, so no package under internal/agent may be among everything
// internal/tui depends on, directly or through another package. The forbidden
// table already bars the direct import; this asks the same of the whole
// dependency closure, so a type that reached the UI through a third package would
// be caught here.
//
// Two controls run in the same invocation. internal/app, which does import
// internal/agent, must report it: the check can fail. internal/tui must list
// internal/command, which it does import: the dependency list is read, and an
// empty or unparsed list could not pass for "no agent".
func TestTUIReceivesNoAgentTypes(t *testing.T) {
	appHits := agentDeps(depsOf(t, "internal/app"))
	if len(appHits) == 0 {
		t.Fatal("control: internal/app reports no dependency on internal/agent, so the check could not fail")
	}
	tuiDeps := depsOf(t, "internal/tui")
	hasCommand := false
	for _, d := range tuiDeps {
		if d == modulePrefix+"internal/command" {
			hasCommand = true
		}
	}
	if !hasCommand {
		t.Fatalf("control: internal/tui's dependency list (%d entries) lacks internal/command", len(tuiDeps))
	}
	if hits := agentDeps(tuiDeps); len(hits) != 0 {
		t.Errorf("internal/tui depends on %v; it may be given an agent profile's name only", hits)
	}
}
