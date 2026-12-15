package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/command"
	"github.com/djm56/kirsch/internal/projectfiles"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tui"
)

// TestCommandDirs: entry point commandDirs. The global directory follows
// XDG_CONFIG_HOME, then the home, and is empty with neither; the project one is
// under the workspace root.
func TestCommandDirs(t *testing.T) {
	for _, c := range []struct{ name, xdg, home, wantGlobal string }{
		{"xdg wins", "/x/cfg", "/h", "/x/cfg/kirsch/commands"},
		{"home fallback", "", "/h", "/h/.config/kirsch/commands"},
		{"neither", "", "", ""},
	} {
		global, project := commandDirs("/ws", c.xdg, c.home)
		if global != c.wantGlobal {
			t.Errorf("%s: global = %q, want %q", c.name, global, c.wantGlobal)
		}
		if project != "/ws/.kirsch/commands" {
			t.Errorf("%s: project = %q, want /ws/.kirsch/commands", c.name, project)
		}
	}
}

// TestCommandLoaderUsesBuiltinsAndRereads: entry point commandLoader, the
// function run gives the TUI as Reload. A file named like a built-in, including
// reload, is shadowed with a warning; a file with another name loads. A global
// file added afterwards appears on the next call (the global directory is read
// from disk each time); a project file added afterwards does not, because the
// project commands are the bytes read for the trust check (amendment 116).
func TestCommandLoaderUsesBuiltinsAndRereads(t *testing.T) {
	root := t.TempDir()
	g, p := filepath.Join(t.TempDir(), "g"), filepath.Join(root, ".kirsch", "commands")
	for _, d := range []string{g, p} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	put := func(dir, name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("body"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(g, "reload.md")
	put(g, "help.md")
	put(p, "ship.md")

	set, _ := projectfiles.Enumerate(root, nil)
	load := commandLoader(g, &command.DirFiles{Dir: p, Files: set.PreRead(projectfiles.KindCommand)})
	cmds, warns := load()
	if len(cmds) != 1 || cmds[0].Name != "ship" {
		t.Errorf("commands = %+v, want only ship", cmds)
	}
	for _, name := range []string{"reload.md", "help.md"} {
		found := false
		for _, w := range warns {
			found = found || strings.Contains(w, name)
		}
		if !found {
			t.Errorf("no shadow warning for %s in %q", name, warns)
		}
	}

	put(g, "later-global.md")
	put(p, "later.md")
	cmds, _ = load()
	if len(cmds) != 2 || cmds[0].Name != "later-global" || cmds[1].Name != "ship" {
		t.Errorf("after adding a global and a project file the loader returned %+v, want later-global and ship", cmds)
	}
}

// TestAnnounceCommandWarnings: entry point announceCommandWarnings, the call
// run() makes after the program is attached. Each warning reaches the TUI as a
// tui.NoticeMsg, in order; an empty list sends nothing (the control).
func TestAnnounceCommandWarnings(t *testing.T) {
	e := newTrustEnv(t, projectAllowTrue)
	a, _, _ := startup(t, e)
	got := make(chan string, 4)
	a.SetSendFn(func(m any) {
		if n, ok := m.(tui.NoticeMsg); ok {
			got <- n.Text
		}
	})
	log, err := telemetry.New(telemetry.Options{Enabled: false})
	if err != nil {
		t.Fatal(err)
	}

	announceCommandWarnings(a, log, nil)
	select {
	case n := <-got:
		t.Fatalf("an empty warning list sent %q", n)
	case <-time.After(100 * time.Millisecond):
	}

	announceCommandWarnings(a, log, []string{"first", "second"})
	for _, want := range []string{"first", "second"} {
		select {
		case n := <-got:
			if n != want {
				t.Errorf("notice = %q, want %q", n, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("notice %q did not reach the TUI", want)
		}
	}
}

// TestRunWiresCustomCommandsToTheTUI reads main.go's syntax tree; it does not
// run run(). It checks that run assigns something to a field named Reload and
// sets a composite-literal key named Commands, the two routes the loaded
// commands take into the TUI. It cannot tell the TUI's fields from another
// type's with the same names; that is the gap.
func TestRunWiresCustomCommandsToTheTUI(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var reload, commands bool
	for _, decl := range file.Decls {
		fd, ok := decl.(*ast.FuncDecl)
		if !ok || fd.Name.Name != "run" || fd.Body == nil {
			continue
		}
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.AssignStmt:
				for _, lhs := range x.Lhs {
					if sel, ok := lhs.(*ast.SelectorExpr); ok && sel.Sel.Name == "Reload" {
						reload = true
					}
				}
			case *ast.KeyValueExpr:
				if id, ok := x.Key.(*ast.Ident); ok && id.Name == "Commands" {
					commands = true
				}
			}
			return true
		})
	}
	if !reload {
		t.Error("run() assigns no Reload field")
	}
	if !commands {
		t.Error("run() sets no Commands key")
	}
}
