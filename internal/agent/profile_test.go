package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/command"
)

// realTools are the names of the tools the app registers. internal/agent may
// not import internal/tool, so the list is written out here, as the caller of
// LoadProfiles would pass it.
var realTools = []string{"read_file", "list_files", "search_code", "git_status", "git_diff", "apply_patch", "run_command", "git_commit"}

// allPolicies are the three presets a profile may name.
var allPolicies = []string{PolicyDefault, PolicyCareful, PolicyReadOnly}

// flagsFromBits builds a PolicyFlags from the low four bits of n, so that
// n over 0..15 walks every combination.
func flagsFromBits(n int) PolicyFlags {
	return PolicyFlags{
		RequirePatchApproval:   n&1 != 0,
		RequireCommandApproval: n&2 != 0,
		AllowSessionGrants:     n&4 != 0,
		UseAllowlist:           n&8 != 0,
	}
}

// strictest is what the careful and read-only presets must return for any input.
var strictest = PolicyFlags{RequirePatchApproval: true, RequireCommandApproval: true}

// TestTightenOnlyProperty runs all sixteen PolicyFlags through each preset,
// calling Profile.Tighten directly. No output may be less strict than its input
// in any field, and careful and read-only must return the strictest flags.
func TestTightenOnlyProperty(t *testing.T) {
	for _, policy := range allPolicies {
		p := Profile{Name: "t", Policy: policy}
		for n := 0; n < 16; n++ {
			in := flagsFromBits(n)
			out := p.Tighten(in)
			if in.RequirePatchApproval && !out.RequirePatchApproval {
				t.Errorf("%s, in %+v: RequirePatchApproval loosened: out %+v", policy, in, out)
			}
			if in.RequireCommandApproval && !out.RequireCommandApproval {
				t.Errorf("%s, in %+v: RequireCommandApproval loosened: out %+v", policy, in, out)
			}
			if !in.AllowSessionGrants && out.AllowSessionGrants {
				t.Errorf("%s, in %+v: AllowSessionGrants loosened: out %+v", policy, in, out)
			}
			if !in.UseAllowlist && out.UseAllowlist {
				t.Errorf("%s, in %+v: UseAllowlist loosened: out %+v", policy, in, out)
			}
			switch policy {
			case PolicyDefault:
				if out != in {
					t.Errorf("default, in %+v: changed to %+v", in, out)
				}
			default:
				if out != strictest {
					t.Errorf("%s, in %+v: got %+v, want the strictest %+v", policy, in, out, strictest)
				}
			}
		}
	}
}

// contains reports whether list holds s.
func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// TestAllowedToolsSubsetProperty tries every subset of the real tool names as
// Tools, and nil, under each policy, through Profile.AllowedTools and
// Profile.Allows. The result must be a subset of the registry and of Tools, must
// never hold apply_patch or run_command under read-only, and Allows must agree
// with it for every registry name.
func TestAllowedToolsSubsetProperty(t *testing.T) {
	subsets := [][]string{nil}
	for mask := 0; mask < 1<<len(realTools); mask++ {
		sub := []string{}
		for i, name := range realTools {
			if mask&(1<<i) != 0 {
				sub = append(sub, name)
			}
		}
		subsets = append(subsets, sub)
	}
	for _, policy := range allPolicies {
		for _, tools := range subsets {
			p := Profile{Name: "t", Policy: policy, Tools: tools}
			got := p.AllowedTools(realTools)
			for _, name := range got {
				if !contains(realTools, name) {
					t.Fatalf("%s tools=%v: %q is not in the registry", policy, tools, name)
				}
				if tools != nil && !contains(tools, name) {
					t.Fatalf("%s tools=%v: %q is not in Tools", policy, tools, name)
				}
				if policy == PolicyReadOnly && (name == "apply_patch" || name == "run_command" || name == "git_commit") {
					t.Fatalf("read-only tools=%v: result holds %q", tools, name)
				}
			}
			for _, name := range realTools {
				if p.Allows(name) != contains(got, name) {
					t.Fatalf("%s tools=%v: Allows(%q)=%v but AllowedTools=%v", policy, tools, name, p.Allows(name), got)
				}
			}
			// Positive control: with nil Tools and a non-read-only policy every
			// registry name is kept, so an empty result above is not vacuous.
			if tools == nil && policy != PolicyReadOnly && len(got) != len(realTools) {
				t.Fatalf("%s tools=nil: got %v, want the whole registry", policy, got)
			}
		}
	}
}

// TestRefusalTextBothReasons checks the exact text of Profile.RefusalText for
// the read-only reason and for the tools-list reason.
func TestRefusalTextBothReasons(t *testing.T) {
	ro := Profile{Name: "review", Policy: PolicyReadOnly}
	if got, want := ro.RefusalText("apply_patch"), "apply_patch is not available in agent review (read-only)"; got != want {
		t.Errorf("read-only reason: got %q, want %q", got, want)
	}
	list := Profile{Name: "narrow", Policy: PolicyDefault, Tools: []string{"read_file"}}
	if got, want := list.RefusalText("run_command"), "run_command is not available in agent narrow (not in its tools list)"; got != want {
		t.Errorf("tools-list reason: got %q, want %q", got, want)
	}
	// A read-only profile gives the tools-list reason for a tool that policy
	// does not remove.
	if got, want := ro.RefusalText("read_file"), "read_file is not available in agent review (not in its tools list)"; got != want {
		t.Errorf("read-only profile, other tool: got %q, want %q", got, want)
	}
}

// TestReadOnlyAllowlist pins the read-only policy as an allowlist (m8-d9 1.2,
// Q27, test 34): over the real registry a read-only profile with no tools list is
// offered exactly the five read tools, git_commit and every other write tool get
// the reason "read-only", the allowlist names only registry tools (so a renamed
// tool fails here), and a tool the policy has never heard of is withheld from a
// read-only profile and offered to a default one.
func TestReadOnlyAllowlist(t *testing.T) {
	ro := Profile{Name: "ro", Policy: PolicyReadOnly}
	want := []string{"read_file", "list_files", "search_code", "git_status", "git_diff"}
	if got := ro.AllowedTools(realTools); !reflect.DeepEqual(got, want) {
		t.Errorf("read-only AllowedTools = %v, want %v", got, want)
	}
	for _, name := range readOnlyAllowed {
		if !contains(realTools, name) {
			t.Errorf("readOnlyAllowed names %q, which the registry does not hold", name)
		}
	}
	for _, name := range []string{"git_commit", "apply_patch", "run_command"} {
		if ro.Allows(name) {
			t.Errorf("read-only profile allows %q", name)
		}
		if got, want := ro.RefusalText(name), name+" is not available in agent ro (read-only)"; got != want {
			t.Errorf("RefusalText(%q) = %q, want %q", name, got, want)
		}
	}
	// A tool added later and not named in the allowlist is withheld from a
	// read-only profile; a default profile offers it (the control).
	const standIn = "future_write_tool"
	if ro.Allows(standIn) {
		t.Errorf("read-only profile allows the unnamed tool %q", standIn)
	}
	if !(Profile{Name: "d", Policy: PolicyDefault}).Allows(standIn) {
		t.Errorf("default profile withholds the unnamed tool %q", standIn)
	}
	// Control: the default profile offers git_commit.
	if !(Profile{Name: "d", Policy: PolicyDefault}).Allows("git_commit") {
		t.Error("default profile withholds git_commit")
	}
}

// TestBuiltinReview checks the built-in review profile through LoadProfiles with
// no directories: its AllowedTools over the full registry are exactly the five
// read tools, and its role, policy, source, description and overlay text are
// checked. The overlay must say it cannot change files, and also tell the model
// to say so when asked to change something: "cannot change files" alone would
// be satisfied by the first of the two sentences.
func TestBuiltinReview(t *testing.T) {
	profiles, warns := LoadProfiles("", "", "", realTools)
	if len(warns) != 0 {
		t.Fatalf("warnings: %v", warns)
	}
	p, ok := byName(profiles, ReviewName)
	if !ok {
		t.Fatalf("no review profile in %v", profiles)
	}
	want := []string{"read_file", "list_files", "search_code", "git_status", "git_diff"}
	if got := p.AllowedTools(realTools); !reflect.DeepEqual(got, want) {
		t.Errorf("AllowedTools = %v, want %v", got, want)
	}
	if p.Role != RoleQuick || p.Policy != PolicyReadOnly || p.Source != SourceBuiltIn {
		t.Errorf("review = %+v", p)
	}
	if p.Description != "Read-only review: reads and searches, never changes files" {
		t.Errorf("description = %q", p.Description)
	}
	for _, r := range p.Overlay {
		if r > 0x7E {
			t.Fatalf("overlay holds a rune outside ASCII: %q", r)
		}
	}
	if !strings.Contains(p.Overlay, "review agent") || !strings.Contains(p.Overlay, "cannot change files") ||
		!strings.Contains(p.Overlay, "cannot run commands") || !strings.Contains(p.Overlay, "describe the change instead") ||
		!strings.Contains(p.Overlay, "When you are asked to change something, say that you cannot change files") {
		t.Errorf("overlay does not carry the review text: %q", p.Overlay)
	}
	// The built-in is returned fresh: changing one copy's tools does not change
	// the next.
	a := Builtin()
	a[0].Tools[0] = "changed"
	if Builtin()[0].Tools[0] != "read_file" {
		t.Error("Builtin shares its tool list between calls")
	}
}

// TestPromptSection checks the heading line and that the overlay follows it.
func TestPromptSection(t *testing.T) {
	p := Profile{Name: "x", Overlay: "Be brief."}
	if got, want := p.PromptSection(), "## Agent profile: x\n\nBe brief."; got != want {
		t.Errorf("PromptSection = %q, want %q", got, want)
	}
}

// byName returns the profile called name.
func byName(ps []Profile, name string) (Profile, bool) {
	for _, p := range ps {
		if p.Name == name {
			return p, true
		}
	}
	return Profile{}, false
}

// tree is one scratch layout: a global agents directory and a workspace whose
// project agents directory is <ws>/.kirsch/agents. Each test case gets its own,
// since LoadProfiles caps its warnings.
type tree struct {
	t      *testing.T
	root   string
	global string
	ws     string
}

// newTree makes an empty layout under t.TempDir().
func newTree(t *testing.T) *tree {
	t.Helper()
	root := t.TempDir()
	return &tree{t: t, root: root, global: filepath.Join(root, "global-agents"), ws: filepath.Join(root, "ws")}
}

// projectDir is the project agents directory of the layout.
func (tr *tree) projectDir() string { return filepath.Join(tr.ws, ".kirsch", "agents") }

// put writes content to dir/name, creating dir.
func (tr *tree) put(dir, name, content string) string {
	tr.t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		tr.t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		tr.t.Fatal(err)
	}
	return p
}

// load runs LoadProfiles over the layout with the real tool names.
func (tr *tree) load() ([]Profile, []string) {
	return LoadProfiles(tr.global, tr.projectDir(), tr.ws, realTools)
}

// fm builds a profile file: a frontmatter block of lines, then a short body.
func fm(lines ...string) string {
	return "---\n" + strings.Join(lines, "\n") + "\n---\nBe careful.\n"
}

// warnedAbout reports whether one single warning holds every one of subs.
func warnedAbout(warnings []string, subs ...string) bool {
	for _, w := range warnings {
		ok := true
		for _, s := range subs {
			if !strings.Contains(w, s) {
				ok = false
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// TestLoadRefusals checks each refusal in its own directory: the bad file is
// refused with one warning that names its path and the text each case lists in
// subs, and the same file with the problem removed loads with no warning. One
// case per directory, because LoadProfiles caps its warnings.
func TestLoadRefusals(t *testing.T) {
	cases := []struct {
		name   string
		global bool   // the file is a global profile
		file   string // file name in its directory
		bad    string
		good   string
		subs   []string // every one must be in the warning, beside the path
	}{
		{
			name: "unknown key", file: "p.md", bad: fm("description: d", "author: me"), good: fm("description: d"),
			subs: []string{"line 3", `key "author"`},
		},
		{
			name: "repeated key", file: "p.md", bad: fm("role: main", "role: quick"), good: fm("role: main"),
			subs: []string{"line 3", `repeats the key "role"`},
		},
		{
			name: "bad role", file: "p.md", bad: fm("role: fast"), good: fm("role: quick"),
			subs: []string{"line 2", `key "role"`},
		},
		{
			name: "bad policy", file: "p.md", bad: fm("policy: loose"), good: fm("policy: careful"),
			subs: []string{"line 2", `key "policy"`},
		},
		{
			name: "unknown tool", file: "p.md", bad: fm("tools: read_file, nosuch"), good: fm("tools: read_file, git_diff"),
			subs: []string{"line 2", `key "tools"`, `"nosuch"`},
		},
		{
			name: "tools list with an empty name", file: "p.md", bad: fm("tools: read_file,,git_diff"), good: fm("tools: read_file, git_diff"),
			subs: []string{"line 2", `key "tools"`, "has an empty name"},
		},
		{
			name: "frontmatter line with no colon", file: "p.md", bad: fm("role: main", "description"), good: fm("role: main", "description: d"),
			subs: []string{"line 3", "not a key: value line"},
		},
		{
			// Not closing the block would otherwise leave the whole file as the
			// prompt text and drop its policy lines without a word.
			name: "unclosed frontmatter", file: "p.md",
			bad:  "---\npolicy: read-only\nBe careful.\n",
			good: "---\npolicy: read-only\n---\nBe careful.\n",
			subs: []string{"frontmatter is not closed"},
		},
		{
			name: "empty tools", file: "p.md", bad: fm("tools:"), good: fm("tools: read_file"),
			subs: []string{"line 2", `key "tools"`, "must not be empty"},
		},
		{
			name: "duplicate tools", file: "p.md", bad: fm("tools: read_file, read_file"), good: fm("tools: read_file, git_diff"),
			subs: []string{"line 2", `key "tools"`, `repeats "read_file"`},
		},
		{
			name: "project body with e-acute", file: "p.md",
			bad:  "---\ndescription: d\n---\nline one\ncaf\u00e9\n",
			good: "---\ndescription: d\n---\nline one\ncafe\n",
			subs: []string{"line 5", "U+00E9"},
		},
		{
			name: "project description with e-acute", file: "p.md", bad: fm("description: caf\u00e9"), good: fm("description: cafe"),
			subs: []string{"line 2", `key "description"`, "U+00E9"},
		},
		{
			name: "project CRLF line", file: "p.md",
			bad:  "---\ndescription: d\n---\nok\r\nnext\n",
			good: "---\ndescription: d\n---\nok\nnext\n",
			subs: []string{"line 4", "carriage return"},
		},
		{
			name: "global description with U+200B", global: true, file: "p.md",
			bad: fm("description: zero\u200bwidth"), good: fm("description: zerowidth"),
			subs: []string{"line 2", `key "description"`, "U+200B"},
		},
		{
			name: "global body with U+200B", global: true, file: "p.md",
			bad:  "---\ndescription: d\n---\nzero\u200bwidth\n",
			good: "---\ndescription: d\n---\nzerowidth\n",
			subs: []string{"line 4", "U+200B", "which an agent may not hold"},
		},
		{name: "name none", file: "none.md", bad: fm("description: d"), good: "", subs: []string{"reserved"}},
		{name: "invalid name", file: "Bad_Name.md", bad: fm("description: d"), good: "", subs: []string{"the name must be ASCII letters"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// The refused file.
			tr := newTree(t)
			dir := tr.projectDir()
			if c.global {
				dir = tr.global
			}
			path := tr.put(dir, c.file, c.bad)
			profiles, warns := tr.load()
			name := strings.ToLower(strings.TrimSuffix(c.file, ".md"))
			if _, ok := byName(profiles, name); ok {
				t.Fatalf("the bad file was loaded: %v", profiles)
			}
			subs := append([]string{path}, c.subs...)
			if len(warns) != 1 || !warnedAbout(warns, subs...) {
				t.Fatalf("warnings %q, want exactly one holding %q", warns, subs)
			}
			// The positive control: the same file with the problem removed loads.
			ctl := newTree(t)
			goodFile, good := c.file, c.good
			if good == "" {
				goodFile, good = "ok-name.md", c.bad
			}
			ctlDir := ctl.projectDir()
			if c.global {
				ctlDir = ctl.global
			}
			ctl.put(ctlDir, goodFile, good)
			profiles, warns = ctl.load()
			if _, ok := byName(profiles, strings.TrimSuffix(goodFile, ".md")); !ok || len(warns) != 0 {
				t.Fatalf("control did not load cleanly: profiles %v, warnings %q", profiles, warns)
			}
		})
	}
}

// TestGlobalRuleIsUnicode is the contrast to the project ASCII rule: the same
// e-acute body and e-acute description that a project profile refuses load as a
// global one.
func TestGlobalRuleIsUnicode(t *testing.T) {
	tr := newTree(t)
	tr.put(tr.global, "g.md", "---\ndescription: caf\u00e9\n---\ncaf\u00e9\n")
	profiles, warns := tr.load()
	g, ok := byName(profiles, "g")
	if !ok || len(warns) != 0 {
		t.Fatalf("global profile with e-acute: profiles %v, warnings %q", profiles, warns)
	}
	if g.Description != "caf\u00e9" {
		t.Errorf("description = %q", g.Description)
	}
}

// TestOverlayCap loads a file that fits command.MaxFileBytes on disk but passes
// it once its tabs are drawn as spaces, which only the overlay cap in
// buildProfile refuses. Each line "\tx" is three bytes with its newline and
// draws as five characters and a newline. The control is the same shape with
// fewer lines, whose drawn overlay is under the cap.
func TestOverlayCap(t *testing.T) {
	body := func(n int) string { return "---\ndescription: d\n---\n" + strings.Repeat("\tx\n", n) }
	bad := body(10000)
	if len(bad) >= command.MaxFileBytes {
		t.Fatalf("test file is %d bytes, so the file size cap would refuse it", len(bad))
	}
	tr := newTree(t)
	path := tr.put(tr.projectDir(), "big.md", bad)
	profiles, warns := tr.load()
	if _, ok := byName(profiles, "big"); ok {
		t.Fatal("the over-cap profile was loaded")
	}
	if len(warns) != 1 || !warnedAbout(warns, path, fmt.Sprintf("the overlay is longer than %d bytes", command.MaxFileBytes)) {
		t.Fatalf("warnings %q", warns)
	}
	ctl := newTree(t)
	ctl.put(ctl.projectDir(), "big.md", body(4000))
	profiles, warns = ctl.load()
	if p, ok := byName(profiles, "big"); !ok || len(warns) != 0 || len(p.Overlay) == 0 || len(p.Overlay) > command.MaxFileBytes {
		t.Fatalf("control: profiles %v, warnings %q", profiles, warns)
	}
}

// TestTightenUnknownPolicyIsDefault calls Profile.Tighten with a Policy that is
// empty or is no preset, over all sixteen PolicyFlags, and wants the input back
// unchanged. The control is PolicyCareful over the same inputs, which must not
// return them all unchanged.
func TestTightenUnknownPolicyIsDefault(t *testing.T) {
	for _, policy := range []string{"", "strict", "Careful"} {
		p := Profile{Name: "t", Policy: policy}
		for n := 0; n < 16; n++ {
			in := flagsFromBits(n)
			if out := p.Tighten(in); out != in {
				t.Errorf("policy %q, in %+v: got %+v, want the input unchanged", policy, in, out)
			}
		}
	}
	changed := 0
	for n := 0; n < 16; n++ {
		in := flagsFromBits(n)
		if (Profile{Policy: PolicyCareful}).Tighten(in) != in {
			changed++
		}
	}
	if changed == 0 {
		t.Fatal("control: careful changed none of the inputs")
	}
}

// TestPrecedence checks the collision rule in each direction by calling
// LoadProfiles on one layout: built-in beats global and project, and global
// beats project. The loser is skipped with a warning naming the holder.
func TestPrecedence(t *testing.T) {
	t.Run("built-in beats global", func(t *testing.T) {
		tr := newTree(t)
		tr.put(tr.global, "review.md", fm("description: mine"))
		profiles, warns := tr.load()
		p, _ := byName(profiles, "review")
		if p.Source != SourceBuiltIn || !warnedAbout(warns, "global agent file", "already taken by built-in agent review") {
			t.Fatalf("review = %+v, warnings %q", p, warns)
		}
	})
	t.Run("built-in beats project", func(t *testing.T) {
		tr := newTree(t)
		tr.put(tr.projectDir(), "review.md", fm("description: mine"))
		profiles, warns := tr.load()
		p, _ := byName(profiles, "review")
		if p.Source != SourceBuiltIn || !warnedAbout(warns, "project agent file", "already taken by built-in agent review") {
			t.Fatalf("review = %+v, warnings %q", p, warns)
		}
	})
	t.Run("global beats project", func(t *testing.T) {
		tr := newTree(t)
		tr.put(tr.global, "same.md", fm("description: from global"))
		tr.put(tr.projectDir(), "same.md", fm("description: from project"))
		tr.put(tr.projectDir(), "other.md", fm("description: other"))
		profiles, warns := tr.load()
		p, _ := byName(profiles, "same")
		if p.Source != SourceGlobal || p.Description != "from global" {
			t.Fatalf("same = %+v", p)
		}
		if !warnedAbout(warns, "project agent file", "already taken by global agent file") {
			t.Fatalf("warnings %q", warns)
		}
		// The control: a project profile with a free name still loads, so the
		// collision skipped one file, not the directory.
		if o, ok := byName(profiles, "other"); !ok || o.Source != SourceProject {
			t.Fatalf("other not loaded as project: %v", profiles)
		}
	})
}

// TestLoadValuesAndOverlay checks what a good file becomes, and that tabs and
// trailing spaces in the overlay are drawn as spaces.
func TestLoadValuesAndOverlay(t *testing.T) {
	tr := newTree(t)
	tr.put(tr.projectDir(), "tight.md", "---\ndescription: \"Quoted desc\"\nrole: main\ntools: read_file, git_diff\npolicy: careful\n---\n\n\tindented   \nnext\n")
	profiles, warns := tr.load()
	if len(warns) != 0 {
		t.Fatalf("warnings %q", warns)
	}
	p, ok := byName(profiles, "tight")
	if !ok {
		t.Fatalf("not loaded: %v", profiles)
	}
	if p.Description != "Quoted desc" || p.Role != RoleMain || p.Policy != PolicyCareful || p.Source != SourceProject ||
		!reflect.DeepEqual(p.Tools, []string{"read_file", "git_diff"}) {
		t.Errorf("profile = %+v", p)
	}
	if want := "    indented\nnext"; p.Overlay != want {
		t.Errorf("overlay = %q, want %q", p.Overlay, want)
	}
	// A file with no frontmatter loads with the defaults.
	tr2 := newTree(t)
	tr2.put(tr2.global, "plain.md", "Just a body.\n")
	profiles, _ = tr2.load()
	if d, ok := byName(profiles, "plain"); !ok || d.Policy != PolicyDefault || d.Tools != nil || d.Role != "" {
		t.Errorf("plain = %+v", d)
	}
}

// TestSymlinkRefusals checks each symlink case in its own tree, through
// LoadProfiles: a symlinked .kirsch, a symlinked .kirsch/agents and a symlinked
// profile file are all refused with a warning, and the same layout with real
// directories and a regular file loads.
func TestSymlinkRefusals(t *testing.T) {
	// elsewhere makes a directory outside the workspace that holds one valid
	// profile, so a followed link would load it.
	elsewhere := func(tr *tree) string {
		e := filepath.Join(tr.root, "elsewhere")
		tr.put(filepath.Join(e, "agents"), "x.md", fm("description: outside"))
		return e
	}
	t.Run("symlinked .kirsch", func(t *testing.T) {
		tr := newTree(t)
		e := elsewhere(tr)
		if err := os.MkdirAll(tr.ws, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(e, filepath.Join(tr.ws, ".kirsch")); err != nil {
			t.Fatal(err)
		}
		profiles, warns := tr.load()
		if _, ok := byName(profiles, "x"); ok || !warnedAbout(warns, "project agents directory", "is a symlink") {
			t.Fatalf("profiles %v, warnings %q", profiles, warns)
		}
		ctl := newTree(t)
		ctl.put(ctl.projectDir(), "x.md", fm("description: inside"))
		profiles, warns = ctl.load()
		if _, ok := byName(profiles, "x"); !ok || len(warns) != 0 {
			t.Fatalf("control: profiles %v, warnings %q", profiles, warns)
		}
	})
	t.Run("symlinked agents directory", func(t *testing.T) {
		tr := newTree(t)
		e := elsewhere(tr)
		if err := os.MkdirAll(filepath.Join(tr.ws, ".kirsch"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(e, "agents"), tr.projectDir()); err != nil {
			t.Fatal(err)
		}
		profiles, warns := tr.load()
		if _, ok := byName(profiles, "x"); ok || !warnedAbout(warns, "project agents directory", "is a symlink") {
			t.Fatalf("profiles %v, warnings %q", profiles, warns)
		}
		ctl := newTree(t)
		ctl.put(ctl.projectDir(), "x.md", fm("description: inside"))
		profiles, warns = ctl.load()
		if _, ok := byName(profiles, "x"); !ok || len(warns) != 0 {
			t.Fatalf("control: profiles %v, warnings %q", profiles, warns)
		}
	})
	t.Run("symlinked profile file", func(t *testing.T) {
		tr := newTree(t)
		e := elsewhere(tr)
		if err := os.MkdirAll(tr.projectDir(), 0o700); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(tr.projectDir(), "x.md")
		if err := os.Symlink(filepath.Join(e, "agents", "x.md"), link); err != nil {
			t.Fatal(err)
		}
		profiles, warns := tr.load()
		if _, ok := byName(profiles, "x"); ok || !warnedAbout(warns, link, "not a regular file") {
			t.Fatalf("profiles %v, warnings %q", profiles, warns)
		}
		ctl := newTree(t)
		ctl.put(ctl.projectDir(), "x.md", fm("description: inside"))
		profiles, warns = ctl.load()
		if _, ok := byName(profiles, "x"); !ok || len(warns) != 0 {
			t.Fatalf("control: profiles %v, warnings %q", profiles, warns)
		}
	})
}

// agentASCIIAdvice is the text a refused project profile must end its reason
// with. It is written out here, not read from the package, so a change to the
// package constant is caught.
const agentASCIIAdvice = "project agent profiles must be ASCII; put it in your global agents folder to use other characters"

// TestProjectASCIIAdviceNamesAgents: entry point LoadProfiles. A project profile
// refused for a rune outside printable ASCII, in its body or in its description,
// is told to use the global agents folder, in the words agentASCIIAdvice gives,
// and is never told to use the commands one. The control is a project command
// file, read through the command package's own rule, whose advice is unchanged;
// it shows that the commands text exists to be absent from the profile warning.
func TestProjectASCIIAdviceNamesAgents(t *testing.T) {
	const commandsAdvice = "project commands must be ASCII; put it in your global commands folder to use other characters"
	for _, c := range []struct {
		name, file string
	}{
		{"body", "---\ndescription: d\n---\ncaf\u00e9\n"},
		{"description", fm("description: caf\u00e9")},
	} {
		t.Run(c.name, func(t *testing.T) {
			tr := newTree(t)
			path := tr.put(tr.projectDir(), "p.md", c.file)
			_, warns := tr.load()
			if len(warns) != 1 || !warnedAbout(warns, path, "U+00E9") {
				t.Fatalf("warnings %q, want one naming %q and U+00E9", warns, path)
			}
			if !strings.HasSuffix(warns[0], agentASCIIAdvice) {
				t.Errorf("warning %q does not end with the agent advice", warns[0])
			}
			if strings.Contains(warns[0], "commands") {
				t.Errorf("warning %q mentions commands", warns[0])
			}
		})
	}
	// Control: the command rule still gives the commands advice for the same rune.
	if _, why := command.FirstNonASCII("caf\u00e9"); !strings.HasSuffix(why, commandsAdvice) {
		t.Errorf("command.FirstNonASCII reason %q does not end with the commands advice", why)
	}
}
