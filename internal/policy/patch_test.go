package policy

import (
	"strings"
	"testing"
)

// patchPolicy is a policy at level with the given path lists and line cap, and
// no forced ask.
func patchPolicy(level PatchLevel, auto, ask []string, maxLines int) *Policy {
	return New(true, false, true).WithPatchRules(PatchRules{Level: level, AutoPaths: auto, AskPaths: ask, AutoMaxLines: maxLines})
}

// one builds a one-file description with n changed lines.
func one(op PatchOp, path string, n int) PatchDescription {
	return PatchDescription{Files: []PatchFile{{Op: op, Path: path}}, ChangedLines: n}
}

// TestForPatchLevelsByOperation: entry point Policy.ForPatch. For every level and
// every operation, a file outside the build list and inside the default
// auto paths is allowed exactly when the level covers the operation (edits:
// modify; files: modify and create; all: everything; ask: nothing).
func TestForPatchLevelsByOperation(t *testing.T) {
	allow := map[PatchLevel]map[PatchOp]bool{
		PatchAsk:   {},
		PatchEdits: {PatchModify: true},
		PatchFiles: {PatchModify: true, PatchCreate: true},
		PatchAll:   {PatchModify: true, PatchCreate: true, PatchDelete: true, PatchRename: true},
	}
	ops := map[string]PatchOp{"modify": PatchModify, "create": PatchCreate, "delete": PatchDelete, "rename": PatchRename}
	for _, level := range []PatchLevel{PatchAsk, PatchEdits, PatchFiles, PatchAll} {
		for name, op := range ops {
			t.Run(level.String()+"/"+name, func(t *testing.T) {
				f := PatchFile{Op: op, Path: "src/a.go"}
				if op == PatchRename {
					f.OldPath = "src/old.go"
				}
				got, reason := patchPolicy(level, nil, nil, 0).ForPatch(PatchDescription{Files: []PatchFile{f}, ChangedLines: 3})
				want := DecisionAskUser
				if allow[level][op] {
					want = DecisionAllow
				}
				if got != want {
					t.Errorf("level %s, %s: ForPatch = %v (%s), want %v", level, name, got, reason, want)
				}
				if want == DecisionAllow && !strings.Contains(reason, level.String()) {
					t.Errorf("allow reason %q does not name the level %s", reason, level)
				}
			})
		}
	}
}

// TestForPatchRefinements: entry point Policy.ForPatch at level all, so the
// operation never decides. An ask path, a path outside the auto paths and a
// patch past the line cap each ask; the control in each row is allowed.
func TestForPatchRefinements(t *testing.T) {
	cases := []struct {
		name  string
		auto  []string
		ask   []string
		max   int
		desc  PatchDescription
		allow bool
	}{
		{"control", nil, nil, 0, one(PatchModify, "src/a.go", 5), true},
		{"user ask path", nil, []string{"docs/**"}, 0, one(PatchModify, "docs/a.md", 1), false},
		{"user ask path, other file", nil, []string{"docs/**"}, 0, one(PatchModify, "src/a.go", 1), true},
		{"outside auto paths", []string{"src/**"}, nil, 0, one(PatchModify, "pkg/a.go", 1), false},
		{"inside auto paths", []string{"src/**"}, nil, 0, one(PatchModify, "src/x/a.go", 1), true},
		{"auto path is exact, not folded", []string{"src/**"}, nil, 0, one(PatchModify, "SRC/a.go", 1), false},
		{"at the line cap", nil, nil, 10, one(PatchModify, "a.go", 10), true},
		{"past the line cap", nil, nil, 10, one(PatchModify, "a.go", 11), false},
		{"default line cap holds", nil, nil, 0, one(PatchModify, "a.go", DefaultPatchAutoMaxLines+1), false},
		{"default line cap allows its own size", nil, nil, 0, one(PatchModify, "a.go", DefaultPatchAutoMaxLines), true},
		{"no files", nil, nil, 0, PatchDescription{}, false},
		{"unknown op", nil, nil, 0, PatchDescription{Files: []PatchFile{{Op: 99, Path: "a.go"}}}, false},
		{"alias matching an ask path", nil, []string{"secret/**"}, 0, PatchDescription{Files: []PatchFile{{Op: PatchModify, Path: "link/a.go", Aliases: []string{"secret/a.go"}}}}, false},
		{"alias outside auto paths", []string{"src/**"}, nil, 0, PatchDescription{Files: []PatchFile{{Op: PatchModify, Path: "src/a.go", Aliases: []string{"elsewhere/a.go"}}}}, false},
		{"invalid ask glob asks", nil, []string{"[bad"}, 0, one(PatchModify, "a.go", 1), false},
		{"invalid auto glob matches nothing", []string{"[bad"}, nil, 0, one(PatchModify, "a.go", 1), false},
		// S2: the ask list is matched by pathkey.Key, so an NFC glob holds the NFD
		// spelling of the same folder and the reverse; the auto list stays exact, so
		// the other spelling of an auto glob asks rather than widening it.
		{"NFC ask glob holds the NFD path", nil, []string{"café/**"}, 0, one(PatchModify, "café/a.go", 1), false},
		{"NFD ask glob holds the NFC path", nil, []string{"café/**"}, 0, one(PatchModify, "café/a.go", 1), false},
		{"NFC ask glob, other folder (control)", nil, []string{"café/**"}, 0, one(PatchModify, "cafe/a.go", 1), true},
		{"built-in ask glob holds a dotless-i spelling", nil, nil, 0, one(PatchModify, "sub/MAKEFıLE", 1), false},
		{"NFC auto glob does not take the NFD path", []string{"café/**"}, nil, 0, one(PatchModify, "café/a.go", 1), false},
		{"NFC auto glob takes the NFC path (control)", []string{"café/**"}, nil, 0, one(PatchModify, "café/a.go", 1), true},
		{"protected folder with a dotless i", nil, nil, 0, one(PatchModify, ".gıt/config", 1), false},
		// m6-d19 polish (step 2f W-A): keying a glob changes what ?, a class, a
		// negation and a range mean, so the ask list is also matched as written and
		// either match asks. Each of these asked under raw matching and must still.
		{"? holds a character Key widens (ß)", nil, []string{"x/?.sh"}, 0, one(PatchModify, "x/ß.sh", 1), false},
		{"? glob, two-letter name (control)", nil, []string{"x/?.sh"}, 0, one(PatchModify, "x/ab.sh", 1), true},
		{"negated upper-case class holds a lower-case name", nil, []string{"[^A-Z]*"}, 0, one(PatchModify, "main.go", 1), false},
		{"range across the case boundary holds _x", nil, []string{"[Z-a]*"}, 0, one(PatchModify, "_x", 1), false},
		// Control: with no user globs the built-in list holds what it held and
		// lets through what it let through.
		{"built-in list unchanged: case variant asks", nil, nil, 0, one(PatchModify, "Sub/MAKEFILE", 1), false},
		{"built-in list unchanged: source file allowed", nil, nil, 0, one(PatchModify, "src/a.go", 1), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, reason := patchPolicy(PatchAll, tc.auto, tc.ask, tc.max).ForPatch(tc.desc)
			if (got == DecisionAllow) != tc.allow {
				t.Errorf("ForPatch = %v (%s), allow want %v", got, reason, tc.allow)
			}
		})
	}
}

// TestForPatchRenameChecksBothPaths: entry point Policy.ForPatch at level all. A
// rename asks when either its old path or its new path is held back: an ask path
// on the old path, an ask path on the new path, and a new path outside the auto
// paths. A rename between two free paths is the control.
func TestForPatchRenameChecksBothPaths(t *testing.T) {
	rename := func(old, new string) PatchDescription {
		return PatchDescription{Files: []PatchFile{{Op: PatchRename, Path: new, OldPath: old}}, ChangedLines: 0}
	}
	cases := []struct {
		name  string
		auto  []string
		desc  PatchDescription
		allow bool
	}{
		{"both free", nil, rename("src/a.go", "src/b.go"), true},
		{"old path is a build file", nil, rename("Makefile", "src/notmake"), false},
		{"new path is a build file", nil, rename("src/notmake", "Makefile"), false},
		{"new path outside auto paths", []string{"src/**"}, rename("src/a.go", "pkg/a.go"), false},
		{"old path outside auto paths", []string{"src/**"}, rename("pkg/a.go", "src/a.go"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, reason := patchPolicy(PatchAll, tc.auto, nil, 0).ForPatch(tc.desc)
			if (got == DecisionAllow) != tc.allow {
				t.Errorf("ForPatch = %v (%s), allow want %v", got, reason, tc.allow)
			}
		})
	}
}

// TestForPatchMultiFile: entry point Policy.ForPatch at level edits. A patch of
// several files is allowed only when every file is: two modifies are allowed; a
// modify with a create, with a build file or with a delete asks.
func TestForPatchMultiFile(t *testing.T) {
	m := func(p string) PatchFile { return PatchFile{Op: PatchModify, Path: p} }
	cases := []struct {
		name  string
		files []PatchFile
		allow bool
	}{
		{"two modifies", []PatchFile{m("a.go"), m("b.go")}, true},
		{"modify and create", []PatchFile{m("a.go"), {Op: PatchCreate, Path: "n.go"}}, false},
		{"modify and build file", []PatchFile{m("a.go"), m("go.mod")}, false},
		{"modify and delete", []PatchFile{m("a.go"), {Op: PatchDelete, Path: "b.go"}}, false},
		{"build file last", []PatchFile{m("a.go"), m("b.go"), m("Makefile")}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, reason := patchPolicy(PatchEdits, nil, nil, 0).ForPatch(PatchDescription{Files: tc.files, ChangedLines: 2})
			if (got == DecisionAllow) != tc.allow {
				t.Errorf("ForPatch = %v (%s), allow want %v", got, reason, tc.allow)
			}
		})
	}
}

// TestForPatchNeverAllowsProtectedPaths: entry point Policy.ForPatch. A path
// under .kirsch/ or .git/ is never allowed at any level, in any case spelling,
// as a new path, an old path or an alias. This is the policy layer's second line;
// the first (a refusal before any approval is asked) is the workspace's, and is
// tested in the tool and app packages.
func TestForPatchNeverAllowsProtectedPaths(t *testing.T) {
	paths := []string{".kirsch/config.toml", "sub/.kirsch/x", ".KIRSCH/config.toml", ".git/hooks/pre-commit", "a/.Git/config"}
	for _, level := range []PatchLevel{PatchAsk, PatchEdits, PatchFiles, PatchAll} {
		for _, p := range paths {
			for _, op := range []PatchOp{PatchModify, PatchCreate, PatchDelete} {
				if got, _ := patchPolicy(level, nil, nil, 0).ForPatch(one(op, p, 1)); got == DecisionAllow {
					t.Errorf("level %s, op %d, path %q: allowed", level, op, p)
				}
			}
		}
	}
	// The same names as a rename's old path and as an alias.
	for _, p := range paths {
		d := PatchDescription{Files: []PatchFile{{Op: PatchRename, Path: "a.go", OldPath: p}}}
		if got, _ := patchPolicy(PatchAll, nil, nil, 0).ForPatch(d); got == DecisionAllow {
			t.Errorf("rename from %q allowed", p)
		}
		d = PatchDescription{Files: []PatchFile{{Op: PatchModify, Path: "a.go", Aliases: []string{p}}}}
		if got, _ := patchPolicy(PatchAll, nil, nil, 0).ForPatch(d); got == DecisionAllow {
			t.Errorf("alias %q allowed", p)
		}
	}
}

// TestDefaultPatchAskPathsAskAtEveryLevel: entry point Policy.ForPatch at level
// all. Every built-in build and CI entry asks, at the root and, for the name
// entries, nested, and a case variant asks too; a source file beside them is the
// control. A user's ask paths are added to the built-in ones, not instead of
// them.
func TestDefaultPatchAskPathsAskAtEveryLevel(t *testing.T) {
	held := []string{
		"Makefile", "sub/Makefile", "GNUmakefile", "rules.mk", "x/y/rules.mk",
		".github/workflows/ci.yml", ".gitlab/ci/a.yml", ".gitlab-ci.yml", ".circleci/config.yml",
		"package.json", "web/package.json", "go.mod", "tools/go.mod", "go.sum",
		"scripts/build.sh", "scripts/a/b.sh", "src/scripts/x.js", "a/b/scripts/c/d.sh",
		"Dockerfile", "svc/Dockerfile", "Jenkinsfile", "Taskfile.yml", "justfile",
		"makefile", "MAKEFILE", "PACKAGE.JSON",
		// Files that run code on their own, added by m6-d19 fix round 1, each at the
		// root and nested.
		".envrc", "app/.envrc", ".husky/pre-commit", "web/.husky/_/husky.sh",
		".pre-commit-config.yaml", "x/.pre-commit-config.yaml",
		".vscode/tasks.json", "x/.vscode/tasks.json",
		"pyproject.toml", "py/pyproject.toml", "setup.py", "py/setup.py", "setup.cfg",
		"conftest.py", "tests/conftest.py", "tox.ini", "noxfile.py",
		"Cargo.toml", "crates/a/Cargo.toml", "build.rs", "crates/a/build.rs",
		"Rakefile", "Gemfile", "CMakeLists.txt", "lib/CMakeLists.txt",
		"azure-pipelines.yml", "bitbucket-pipelines.yml",
		".buildkite/pipeline.yml", ".travis.yml", ".goreleaser.yml", ".goreleaser.yaml",
		"sub/.github/workflows/ci.yml", "sub/.gitlab-ci.yml", "sub/Jenkinsfile",
		"CARGO.TOML",
	}
	p := patchPolicy(PatchAll, nil, []string{"docs/**"}, 0)
	for _, f := range held {
		if got, _ := p.ForPatch(one(PatchModify, f, 1)); got != DecisionAskUser {
			t.Errorf("%q: ForPatch = %v, want DecisionAskUser (built-in ask path)", f, got)
		}
	}
	for _, f := range []string{"main.go", "internal/app/app_test.go", "README.md", "scripts.txt", "src/scriptsx/x.js", "pkg.json", "src/envrc.md", "src/build.go", "setup.go"} {
		if got, reason := p.ForPatch(one(PatchModify, f, 1)); got != DecisionAllow {
			t.Errorf("%q: ForPatch = %v (%s), want DecisionAllow (control)", f, got, reason)
		}
	}
	if got, _ := p.ForPatch(one(PatchModify, "docs/a.md", 1)); got != DecisionAskUser {
		t.Error("user ask path docs/** was not added")
	}
	if got := DefaultPatchAskPaths(); len(got) != len(defaultPatchAskPaths) {
		t.Errorf("DefaultPatchAskPaths = %v", got)
	} else {
		got[0] = "changed"
		if defaultPatchAskPaths[0] == "changed" {
			t.Error("DefaultPatchAskPaths returned the package's slice, not a copy")
		}
	}
}

// TestForPatchModeChangeAsksAtEveryLevel: entry point Policy.ForPatch. A file
// flagged ModeChange asks at every level, for every operation that a level would
// otherwise allow; the same file without the flag is the control.
func TestForPatchModeChangeAsksAtEveryLevel(t *testing.T) {
	for _, level := range []PatchLevel{PatchEdits, PatchFiles, PatchAll} {
		for _, op := range []PatchOp{PatchModify, PatchCreate, PatchDelete, PatchRename} {
			f := PatchFile{Op: op, Path: "src/run.sh"}
			if op == PatchRename {
				f.OldPath = "src/old.sh"
			}
			p := patchPolicy(level, nil, nil, 0)
			covered := op == PatchModify || (op == PatchCreate && level >= PatchFiles) || level == PatchAll
			if got, _ := p.ForPatch(PatchDescription{Files: []PatchFile{f}}); (got == DecisionAllow) != covered {
				t.Fatalf("level %s, op %d: control without ModeChange = %v, want allowed = %v", level, op, got, covered)
			}
			f.ModeChange = true
			if got, reason := p.ForPatch(PatchDescription{Files: []PatchFile{f}}); got != DecisionAskUser {
				t.Errorf("level %s, op %d with a mode change: ForPatch = %v (%s), want DecisionAskUser", level, op, got, reason)
			}
		}
	}
}

// TestSetPatchLevel: entry points Policy.SetPatchLevel and Policy.PatchLevel. The
// level changes for the next ForPatch and nothing else (the lists stay), an
// out-of-range value falls back to ask, and forced ask still wins.
func TestSetPatchLevel(t *testing.T) {
	p := patchPolicy(PatchAsk, nil, nil, 0)
	if got, _ := p.ForPatch(one(PatchModify, "a.go", 1)); got != DecisionAskUser {
		t.Fatalf("at ask: %v", got)
	}
	p.SetPatchLevel(PatchEdits)
	if p.PatchLevel() != PatchEdits {
		t.Errorf("PatchLevel = %v", p.PatchLevel())
	}
	if got, _ := p.ForPatch(one(PatchModify, "a.go", 1)); got != DecisionAllow {
		t.Errorf("at edits: %v", got)
	}
	if got, _ := p.ForPatch(one(PatchModify, "Makefile", 1)); got != DecisionAskUser {
		t.Errorf("the built-in ask list must survive a level change: %v", got)
	}
	p.SetPatchLevel(PatchLevel(77))
	if p.PatchLevel() != PatchAsk {
		t.Errorf("out of range level = %v, want ask", p.PatchLevel())
	}
	forced := New(true, true, true).WithPatchRules(PatchRules{Level: PatchAll})
	forced.SetPatchLevel(PatchAll)
	if got, _ := forced.ForPatch(one(PatchModify, "a.go", 1)); got != DecisionAskUser {
		t.Errorf("forced ask lost to SetPatchLevel: %v", got)
	}
}

// TestAtomicPatchLevelFailsClosed: entry points AtomicPatchLevel.Load and
// AtomicPatchLevel.Store, and WithPatchRules. The zero value reads ask, every
// level round-trips, Store keeps an out-of-range level as ask, and a raw stored
// value that is not a level (which Store cannot write, so it is planted directly)
// reads as ask, never as a higher level. A policy built with an out-of-range
// level asks for a patch every other level would allow.
func TestAtomicPatchLevelFailsClosed(t *testing.T) {
	var a AtomicPatchLevel
	if got := a.Load(); got != PatchAsk {
		t.Errorf("zero value = %v, want ask", got)
	}
	for _, l := range []PatchLevel{PatchAsk, PatchEdits, PatchFiles, PatchAll} {
		a.Store(l)
		if got := a.Load(); got != l {
			t.Errorf("Store(%v) then Load = %v", l, got)
		}
	}
	for _, l := range []PatchLevel{PatchAll + 1, PatchLevel(77), PatchLevel(255)} {
		a.Store(PatchAll)
		a.Store(l)
		if got := a.Load(); got != PatchAsk {
			t.Errorf("Store(%d) then Load = %v, want ask", uint8(l), got)
		}
	}
	for _, raw := range []uint32{4, 255, 256, 260, 1 << 31, ^uint32(0)} {
		a.v.Store(raw)
		if got := a.Load(); got != PatchAsk {
			t.Errorf("raw %d: Load = %v, want ask", raw, got)
		}
	}
	p := patchPolicy(PatchLevel(9), nil, nil, 0)
	if p.PatchLevel() != PatchAsk {
		t.Errorf("WithPatchRules out-of-range level = %v, want ask", p.PatchLevel())
	}
	if got, _ := p.ForPatch(one(PatchModify, "a.go", 1)); got != DecisionAskUser {
		t.Errorf("out-of-range level must ask: %v", got)
	}
}

// TestPatchLevelNames: entry points ParsePatchLevel and PatchLevel.String. Every
// name round-trips and anything else, including a different case, is refused.
func TestPatchLevelNames(t *testing.T) {
	for i, n := range PatchLevelNames {
		l, ok := ParsePatchLevel(n)
		if !ok || int(l) != i || l.String() != n {
			t.Errorf("ParsePatchLevel(%q) = %v, %v", n, l, ok)
		}
	}
	for _, bad := range []string{"", "Ask", "EDITS", "everything", "edits ", "true"} {
		if _, ok := ParsePatchLevel(bad); ok {
			t.Errorf("ParsePatchLevel(%q) accepted", bad)
		}
	}
	if PatchLevel(9).String() != "ask" {
		t.Error("an unknown level must read as ask")
	}
}

// TestMatchGlob: entry point matchGlob, the documented syntax: path.Match per
// segment, a `**` segment for any number of segments, relative to the workspace.
func TestMatchGlob(t *testing.T) {
	cases := []struct {
		pattern, name string
		want          bool
	}{
		{"**", "a", true},
		{"**", "a/b/c", true},
		{"scripts/**", "scripts/a", true},
		{"scripts/**", "scripts/a/b", true},
		{"scripts/**", "scripts", false},
		{"**/Makefile", "Makefile", true},
		{"**/Makefile", "a/b/Makefile", true},
		{"**/Makefile", "a/Makefile.bak", false},
		{"Makefile", "Makefile", true},
		{"Makefile", "sub/Makefile", false},
		{"*.go", "a.go", true},
		{"*.go", "sub/a.go", false},
		{"*.go", ".hidden.go", true},
		{"src/*/a.go", "src/x/a.go", true},
		{"src/*/a.go", "src/x/y/a.go", false},
		{"src/**/a.go", "src/a.go", true},
		{"src/**/a.go", "src/x/y/a.go", true},
		{"a/**/b/**/c", "a/b/c", true}, // a ** in the middle may match no segment
		{"a/**/b/**", "a/x/b/y", true},
		{"file?.txt", "file1.txt", true},
		{"file?.txt", "file12.txt", false},
		{"[ab].go", "a.go", true},
		{"[ab].go", "c.go", false},
		{"a**", "abc", true}, // ** inside a segment is two ordinary stars
		{"a**", "a/b", false},
	}
	for _, tc := range cases {
		got, valid := matchGlob(tc.pattern, tc.name)
		if !valid || got != tc.want {
			t.Errorf("matchGlob(%q, %q) = %v, valid %v; want %v", tc.pattern, tc.name, got, valid, tc.want)
		}
	}
}

// TestParsePatchGlobs: entry point ParsePatchGlobs. Usable globs are kept in
// order and unchanged; each unusable one is refused with a reason.
func TestParsePatchGlobs(t *testing.T) {
	kept, refused := ParsePatchGlobs([]string{
		"src/**", "", "/abs/**", "a//b", "../x", "./x", `a\b`, "a/**/**/**/**/b", "[bad", "ok.go", "tab\there", strings.Repeat("a", 300),
	})
	if want := []string{"src/**", "ok.go"}; strings.Join(kept, "|") != strings.Join(want, "|") {
		t.Errorf("kept = %q, want %q", kept, want)
	}
	if len(refused) != 10 {
		t.Errorf("refused %d entries, want 10: %+v", len(refused), refused)
	}
	for _, r := range refused {
		if r.Reason == "" {
			t.Errorf("entry %q refused without a reason", r.Entry)
		}
	}
}
