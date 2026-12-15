package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/djm56/kirsch/internal/command"
)

// TestLoadProfilesFilesGatesTheProject: entry point LoadProfilesFiles. With
// project files, they load beside the global profile and the built-in, from the
// bytes given and a folder that does not exist. With a nil project none loads, the
// global profile and the built-in keep their meaning, and a project file named
// like either is not read, so there is no warning for it.
func TestLoadProfilesFilesGatesTheProject(t *testing.T) {
	global := t.TempDir()
	if err := os.WriteFile(filepath.Join(global, "tidy.md"), []byte("---\ndescription: global\n---\nGLOBAL\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	project := &command.DirFiles{Dir: "/nowhere/.kirsch/agents", Files: []command.PreRead{
		{Name: "tidy.md", Data: []byte("---\ndescription: project\n---\nPROJECT\n")},
		{Name: "review.md", Data: []byte("---\ndescription: project\n---\nPROJECT\n")},
		{Name: "mine.md", Data: []byte("---\ndescription: mine\n---\nMINE\n")},
	}}
	byName := func(ps []Profile) map[string]Profile {
		m := map[string]Profile{}
		for _, p := range ps {
			m[p.Name] = p
		}
		return m
	}

	got, warns := LoadProfilesFiles(global, project, realTools)
	m := byName(got)
	if len(got) != 3 || m["mine"].Source != SourceProject || m["mine"].Overlay != "MINE" ||
		m["tidy"].Source != SourceGlobal || m["review"].Source != SourceBuiltIn {
		t.Errorf("profiles = %+v", got)
	}
	if len(warns) != 2 {
		t.Errorf("warnings = %q, want the two shadow warnings (tidy, review)", warns)
	}

	got, warns = LoadProfilesFiles(global, nil, realTools)
	m = byName(got)
	if len(got) != 2 || m["tidy"].Source != SourceGlobal || m["review"].Source != SourceBuiltIn || len(warns) != 0 {
		t.Errorf("nil project: profiles %+v warnings %q, want global tidy and built-in review, no warnings", got, warns)
	}
}
