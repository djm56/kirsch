package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/command"
	"github.com/djm56/kirsch/internal/projectfiles"
)

// writeProjectFile creates root/rel with body, making parent folders.
func writeProjectFile(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestEnumerateMatchesLoaders: the files command.Load and agent.LoadProfiles load
// from a project are all in the set projectfiles.Enumerate covers, and a
// loader-refused file is covered too (the set is a superset). The loaded names
// are read back through the loaders, so a change to ReadDir's rules moves both
// together. It lives here, not in internal/projectfiles, because that package
// may import only internal/command (internal/arch) and this test needs agent too.
func TestEnumerateMatchesLoaders(t *testing.T) {
	root := t.TempDir()
	writeProjectFile(t, root, ".kirsch/commands/alpha.md", "---\ndescription: a\n---\nAlpha\n")
	writeProjectFile(t, root, ".kirsch/commands/Beta.md", "Beta\n")
	writeProjectFile(t, root, ".kirsch/commands/help.md", "shadows a built-in\n")
	writeProjectFile(t, root, ".kirsch/commands/non-ascii.md", "café\n")
	writeProjectFile(t, root, ".kirsch/agents/scout.md", "---\ntools: read_file\n---\nScout.\n")
	writeProjectFile(t, root, ".kirsch/agents/review.md", "shadows the built-in profile\n")

	set, _ := projectfiles.Enumerate(root, nil)
	covered := map[string]bool{}
	for _, f := range set {
		covered[f.Path] = true
	}

	cmds, _ := command.Load("", filepath.Join(root, ".kirsch", "commands"), root, []string{"help"})
	if len(cmds) == 0 {
		t.Fatal("setup: no commands loaded")
	}
	for _, c := range cmds {
		found := false
		for p := range covered {
			if strings.EqualFold(p, ".kirsch/commands/"+c.Name+".md") {
				found = true
			}
		}
		if !found {
			t.Errorf("loaded command %q is not covered: %v", c.Name, covered)
		}
	}
	profiles, _ := agent.LoadProfiles("", filepath.Join(root, ".kirsch", "agents"), root, []string{"read_file"})
	loadedProject := 0
	for _, p := range profiles {
		if p.Source != agent.SourceProject {
			continue
		}
		loadedProject++
		if !covered[".kirsch/agents/"+p.Name+".md"] {
			t.Errorf("loaded profile %q is not covered: %v", p.Name, covered)
		}
	}
	if loadedProject == 0 {
		t.Fatal("setup: no project profile loaded")
	}
	// Superset: refused by a loader, covered here.
	for _, p := range []string{".kirsch/commands/help.md", ".kirsch/commands/non-ascii.md", ".kirsch/agents/review.md"} {
		if !covered[p] {
			t.Errorf("%s (refused by a loader) is not covered", p)
		}
	}
	if len(covered) != 6 {
		t.Errorf("covered %d files, want all 6 .md files: %v", len(covered), covered)
	}
}
