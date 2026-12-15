package command

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReadFilesMatchesReadDir: entry points ReadDir and ReadFiles on the same
// folder. A folder holding a good file, a bad name, a name Claim refuses, a file
// that is not UTF-8, one over MaxFileBytes and one Accept refuses gives the same
// files and the same warnings whether it is read from the disk or handed over as
// bytes.
func TestReadFilesMatchesReadDir(t *testing.T) {
	dir := t.TempDir()
	put := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("good.md", "---\ndescription: d\n---\nbody\n")
	put("Bad_Name.md", "x")
	put("taken.md", "x")
	put("binary.md", "\xff\xfe")
	put("huge.md", strings.Repeat("a", MaxFileBytes+1))
	put("refused.md", "REFUSE")
	put("note.txt", "not markdown")
	spec := DirSpec{
		Dir:   dir,
		Noun:  "command",
		Label: "project",
		Claim: func(name string) string {
			if name == "taken" {
				return "the name is taken"
			}
			return ""
		},
		Accept: func(f File) (string, []string) {
			if strings.Contains(f.Body, "REFUSE") {
				return "refused by the caller", nil
			}
			return "", []string{"a note"}
		},
	}
	wantFiles, wantWarns := ReadDir(spec)

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var pre []PreRead
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		pre = append(pre, PreRead{Name: e.Name(), Data: data})
	}
	// Hand them over in reverse, so the sort is shown to be ReadFiles' own.
	for i, j := 0, len(pre)-1; i < j; i, j = i+1, j-1 {
		pre[i], pre[j] = pre[j], pre[i]
	}
	if err := os.RemoveAll(dir); err != nil { // nothing may be read from the disk now
		t.Fatal(err)
	}
	gotFiles, gotWarns := ReadFiles(spec, pre)

	if len(wantFiles) != 1 || wantFiles[0].Name != "good" {
		t.Fatalf("control: ReadDir returned %+v, want only good", wantFiles)
	}
	if len(gotFiles) != len(wantFiles) || gotFiles[0].Name != "good" || gotFiles[0].Text != wantFiles[0].Text ||
		gotFiles[0].Path != wantFiles[0].Path {
		t.Errorf("ReadFiles files = %+v, want %+v", gotFiles, wantFiles)
	}
	if strings.Join(gotWarns, "\n") != strings.Join(wantWarns, "\n") {
		t.Errorf("ReadFiles warnings differ from ReadDir's:\n got  %q\n want %q", gotWarns, wantWarns)
	}
}

// TestReadFilesCapsAndEmptyDir: entry point ReadFiles. More than MaxCommandFiles
// files read only the first MaxCommandFiles in name order, with the warning; an
// empty Dir reads nothing.
func TestReadFilesCapsAndEmptyDir(t *testing.T) {
	var pre []PreRead
	for i := 0; i < MaxCommandFiles+3; i++ {
		pre = append(pre, PreRead{Name: fmt.Sprintf("c%03d.md", i), Data: []byte("b")})
	}
	files, warns := ReadFiles(DirSpec{Dir: "/nowhere", Noun: "command", Label: "project"}, pre)
	if len(files) != MaxCommandFiles || len(warns) != 1 || !strings.Contains(warns[0], "has more than") {
		t.Errorf("got %d files and warnings %q, want %d files and the cap warning", len(files), warns, MaxCommandFiles)
	}
	if files, warns := ReadFiles(DirSpec{Noun: "command", Label: "project"}, pre); files != nil || warns != nil {
		t.Errorf("an empty Dir read %d files, warnings %q", len(files), warns)
	}
}

// TestLoadFilesGatesTheProject: entry point LoadFiles. With project files, they
// load beside the global ones from the bytes given, from a folder that does not
// exist. With a nil project none loads, a global command and a built-in name keep
// their meaning, and no warning is made for the project file that was not read.
func TestLoadFilesGatesTheProject(t *testing.T) {
	global := t.TempDir()
	if err := os.WriteFile(filepath.Join(global, "both.md"), []byte("GLOBAL\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	project := &DirFiles{Dir: "/nowhere/.kirsch/commands", Files: []PreRead{
		{Name: "both.md", Data: []byte("PROJECT\n")},
		{Name: "help.md", Data: []byte("PROJECT help\n")},
		{Name: "only.md", Data: []byte("PROJECT only\n")},
	}}
	cmds, warns := LoadFiles(global, project, []string{"help"})
	names := map[string]Command{}
	for _, c := range cmds {
		names[c.Name] = c
	}
	if len(cmds) != 2 || names["both"].Body != "GLOBAL\n" || names["only"].Body != "PROJECT only\n" || names["only"].Source != SourceProject {
		t.Errorf("commands = %+v", cmds)
	}
	if len(warns) != 2 {
		t.Errorf("warnings = %q, want the two shadow warnings (both, help)", warns)
	}

	cmds, warns = LoadFiles(global, nil, []string{"help"})
	if len(cmds) != 1 || cmds[0].Name != "both" || cmds[0].Body != "GLOBAL\n" || len(warns) != 0 {
		t.Errorf("nil project: commands %+v warnings %q, want only the global both and no warning", cmds, warns)
	}
}
