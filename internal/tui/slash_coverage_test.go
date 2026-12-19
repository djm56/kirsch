package tui

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// slashCoverageRoot walks up from the test's working directory to the
// directory holding go.mod and returns it. It is the same walk as moduleRoot in
// internal/config/key_coverage_test.go, kept local because a _test.go helper is
// not importable across packages.
func slashCoverageRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod found above the test's working directory")
		}
		dir = parent
	}
}

// missingSlashCommands returns every name in commands that page does not
// document, each written as "/name".
//
// "Documented" means the exact form doc/usage.md uses for its command
// reference: a table row whose first cell is the backticked command, i.e. a line
// starting "| `/<name>` |". It is not a substring match. A bare substring would
// let "/new" pass because of "/new" inside some other sentence, and would let
// "/co" style prefixes or "/copy code" rows stand in for a missing "/copy" row.
// Prose mentions elsewhere on the page do not count, so a command cannot pass
// while its reference row is gone. Rows with arguments, such as "/copy code",
// are separate rows and do not satisfy the bare command.
func missingSlashCommands(page string, commands []string) []string {
	lines := strings.Split(page, "\n")
	var missing []string
	for _, name := range commands {
		row := "| `/" + name + "` |"
		found := false
		for _, l := range lines {
			if strings.HasPrefix(l, row) {
				found = true
				break
			}
		}
		if !found {
			missing = append(missing, "/"+name)
		}
	}
	return missing
}

// TestSlashCoverage_MatcherIsSound is the positive control for the matcher:
// without it a matcher that accepts everything would let
// TestSlashCoverage_UsagePageDocumentsEveryCommand pass vacuously. An empty page
// misses every command, a prose-only mention does not count, a row for a
// longer command does not stand in for a shorter one, and a real row is
// accepted. It also checks that SlashCommands is not empty.
func TestSlashCoverage_MatcherIsSound(t *testing.T) {
	if len(SlashCommands) == 0 {
		t.Fatal("SlashCommands is empty")
	}
	if got := missingSlashCommands("", SlashCommands); len(got) != len(SlashCommands) {
		t.Errorf("empty page: %d missing, want %d", len(got), len(SlashCommands))
	}
	prose := "Type `/new` to start again.\n"
	if got := missingSlashCommands(prose, []string{"new"}); len(got) != 1 {
		t.Errorf("prose-only mention was accepted as documentation: missing=%v", got)
	}
	withArgs := "| `/copy code` | Copy the last code block |\n"
	if got := missingSlashCommands(withArgs, []string{"copy"}); len(got) != 1 {
		t.Errorf("a /copy code row was accepted for /copy: missing=%v", got)
	}
	row := "| `/new` | Start a new session |\n"
	if got := missingSlashCommands(row, []string{"new"}); len(got) != 0 {
		t.Errorf("table row was not accepted: missing=%v", got)
	}
}

// TestSlashCoverage_UsagePageDocumentsEveryCommand fails, naming every one, for
// each built-in slash command in SlashCommands that doc/usage.md does not list
// (see missingSlashCommands for what counts as listed). SlashCommands is the
// source of truth for the built-in set (ui-spec §6); custom Markdown commands
// are user files and are not checked. The page is read from the module root,
// found by walking up from the working directory to go.mod. This mirrors the
// config key-coverage test (S36, internal/config/key_coverage_test.go).
func TestSlashCoverage_UsagePageDocumentsEveryCommand(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(slashCoverageRoot(t), "doc", "usage.md"))
	if err != nil {
		t.Fatalf("read doc/usage.md: %v", err)
	}
	if missing := missingSlashCommands(string(data), SlashCommands); len(missing) > 0 {
		sort.Strings(missing)
		t.Errorf("doc/usage.md does not document:\n  %s", strings.Join(missing, "\n  "))
	}
}
