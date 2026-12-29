package policy

import (
	"path"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// The decider tests need no disk: ParseFile is pure and everything that would
// touch the workspace is injected through FileEnv. testRoot and testCanon stand
// for the workspace root as given and as canonical.
const (
	testRoot  = "/work/proj/ws"
	testCanon = "/real/proj/ws"
)

// q renders items as a TOML array of strings.
func q(items ...string) string {
	parts := make([]string, len(items))
	for i, s := range items {
		parts[i] = strconv.Quote(s)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// build renders a file: paths_deny first (top-level keys must precede tables),
// then [patches] with the given body, then [commands].
func build(pathsDeny, allow, deny []string, patches string) string {
	var b strings.Builder
	if len(pathsDeny) > 0 {
		b.WriteString("paths_deny = " + q(pathsDeny...) + "\n")
	}
	if patches != "" {
		b.WriteString("[patches]\n" + patches + "\n")
	}
	if len(allow)+len(deny) > 0 {
		b.WriteString("[commands]\n")
		if len(allow) > 0 {
			b.WriteString("allow = " + q(allow...) + "\n")
		}
		if len(deny) > 0 {
			b.WriteString("deny = " + q(deny...) + "\n")
		}
	}
	return b.String()
}

// fakeFS stands in for the App's resolver: links maps a workspace-relative link
// to its target, and bad lists words that cannot be placed. The decider never
// passes it an absolute word (FileEnv.Spellings); it says "cannot place" if
// one arrives, and TestCommandPathsDenyAbsoluteSpellings proves none does.
type fakeFS struct {
	links map[string]string
	bad   map[string]bool
}

// follow resolves a link in the first segment of p.
func (f fakeFS) follow(p string) string {
	first, rest, _ := strings.Cut(p, "/")
	if t, ok := f.links[first]; ok {
		if rest == "" {
			return t
		}
		return t + "/" + rest
	}
	return p
}

// spellings is FileEnv.Spellings over the fake.
func (f fakeFS) spellings(cwd, word string) ([]string, bool) {
	if f.bad[word] {
		return nil, false
	}
	if strings.HasPrefix(word, "/") {
		return nil, false
	}
	var rels []string
	for _, p := range []string{path.Clean(word), path.Join(cwd, word)} {
		rels = append(rels, p, f.follow(p))
	}
	return rels, true
}

// env is the FileEnv the tests share.
func (f fakeFS) env() FileEnv {
	return FileEnv{
		PathCheck: fakePathCheck,
		Roots:     []string{testRoot, testCanon},
		Spellings: f.spellings,
	}
}

// mustParse parses text and fails the test on an error.
func mustParse(t *testing.T, text string) *File {
	t.Helper()
	f, err := ParseFile([]byte(text))
	if err != nil {
		t.Fatalf("ParseFile: %v\n%s", err, text)
	}
	return f
}

// newDecider parses text and builds its decider over env.
func newDecider(t *testing.T, text string, env FileEnv) *FileDecider {
	t.Helper()
	return mustParse(t, text).Decider(env)
}

// broadAllow covers every command the path tests run, so that only the file's
// own guards can deny them.
var broadAllow = []string{
	"cat *", "grep *", "ls *", "tar *", "dd *", "curl *", "git *", "tool *",
	"echo *", "go test *", "rg *", "find *", "du *",
}

// pathsDecider is a decider over broadAllow with the given paths_deny and fs.
func pathsDecider(t *testing.T, pathsDeny []string, fs fakeFS) *FileDecider {
	t.Helper()
	return newDecider(t, build(pathsDeny, broadAllow, nil, ""), fs.env())
}

// wantCommand runs one command line, split on spaces, and checks the answer. A
// denial must carry reasonPart, so a test of a file guard cannot pass because
// the matcher happened to deny first.
func wantCommand(t *testing.T, d *FileDecider, cwd, line string, allow bool, reasonPart string) {
	t.Helper()
	got := d.Command(cwd, strings.Fields(line))
	if got.Allow != allow {
		t.Errorf("cwd %q %q: Allow = %v (%s), want %v", cwd, line, got.Allow, got.Reason, allow)
		return
	}
	if got.Reason == "" {
		t.Errorf("cwd %q %q: empty reason", cwd, line)
	}
	if !allow && !strings.Contains(got.Reason, reasonPart) {
		t.Errorf("cwd %q %q: reason %q lacks %q", cwd, line, got.Reason, reasonPart)
	}
}

// ── ParseFile ───────────────────────────────────────────────────────────────

// TestParseFileRefuses: every refusal, fail-closed rows first, each naming its
// key. A refused file never returns a File.
func TestParseFileRefuses(t *testing.T) {
	const okPatches = "level = \"edits\"\npaths = [\"**\"]\n"
	over := make([]string, 257)
	for i := range over {
		over[i] = "a"
	}
	overAllow := make([]string, 257)
	for i := range overAllow {
		overAllow[i] = "ls"
	}
	cases := []struct {
		name string
		data []byte
		want string
	}{
		// What cannot be decided at all.
		{"empty bytes", nil, "approves nothing"},
		{"only comments", []byte("# nothing here\n# at all\n"), "approves nothing"},
		{"invalid UTF-8", []byte("paths_deny = [\"\xff\"]\n"), "not valid UTF-8"},
		{"a NUL byte", []byte("[commands]\nallow = [\"ls\"]\n\x00"), "NUL byte"},
		{"over 64 KiB", []byte("[commands]\nallow = [\"ls\"]\n" + strings.Repeat("#", FileMaxBytes)), "more than the limit"},
		{"duplicate key", []byte("paths_deny = [\"a\"]\npaths_deny = [\"b\"]\n"), "not valid TOML at line 2"},
		{"table defined twice", []byte("[commands]\nallow = [\"ls\"]\n[commands]\n"), "not valid TOML at line 3"},

		// Keys.
		{"unknown top key allow", []byte(`allow = ["ls"]`), `unknown key "allow"`},
		{"unknown top key commit", []byte(`commit = "allow"`), `unknown key "commit"`},
		{"unknown top key version", []byte(`version = 1`), `unknown key "version"`},
		{"unknown key under patches", []byte("[patches]\n" + okPatches + "foo = 1\n"), `unknown key "patches.foo"`},
		{"unknown key under commands", []byte("[commands]\nallow = [\"ls\"]\nbar = 1\n"), `unknown key "commands.bar"`},
		{"Level in the wrong case", []byte("[patches]\nLevel = \"all\"\n"), `unknown key "patches.Level"`},
		{"PATCHES in the wrong case", []byte("[PATCHES]\n" + okPatches), `unknown key "PATCHES"`},
		{"date value as an unknown key", []byte("when = 1979-05-27T07:32:00Z\n"), `unknown key "when"`},

		// Types.
		{"level an integer", []byte("[patches]\nlevel = 1\npaths = [\"**\"]\n"), "patches.level: must be a string, not an integer"},
		{"paths a string", []byte("[patches]\nlevel = \"all\"\npaths = \"**\"\n"), "patches.paths: must be an array of strings, not a string"},
		{"max_lines 200.0", []byte("[patches]\n" + okPatches + "max_lines = 200.0\n"), "patches.max_lines: must be an integer, not a float"},
		{"max_lines a string", []byte("[patches]\n" + okPatches + "max_lines = \"200\"\n"), "patches.max_lines: must be an integer, not a string"},
		{"max_lines 0", []byte("[patches]\n" + okPatches + "max_lines = 0\n"), "patches.max_lines: must be from 1 to 10000"},
		{"max_lines -1", []byte("[patches]\n" + okPatches + "max_lines = -1\n"), "patches.max_lines: must be from 1 to 10000"},
		{"max_lines 10001", []byte("[patches]\n" + okPatches + "max_lines = 10001\n"), "patches.max_lines: must be from 1 to 10000"},
		{"max_lines a date", []byte("[patches]\n" + okPatches + "max_lines = 1979-05-27\n"), "patches.max_lines: must be an integer, not a date or time"},
		{"allow a string", []byte("[commands]\nallow = \"ls\"\n"), "commands.allow: must be an array of strings, not a string"},
		{"allow holds an integer", []byte("[commands]\nallow = [\"ls\", 1]\n"), "commands.allow: entry 2 must be a string, not an integer"},
		{"paths_deny holds an integer", []byte("paths_deny = [1]\n[commands]\nallow = [\"ls\"]\n"), "paths_deny: entry 1 must be a string"},
		{"paths_deny holds a date", []byte("paths_deny = [1979-05-27]\n[commands]\nallow = [\"ls\"]\n"), "must be a string, not a date or time"},
		{"paths_deny a table", []byte("paths_deny = { a = 1 }\n[commands]\nallow = [\"ls\"]\n"), "paths_deny: must be an array of strings, not a table"},
		{"patches an integer", []byte("patches = 1\n"), "patches: must be a table, not an integer"},
		{"patches an array of tables", []byte("[[patches]]\nlevel = \"all\"\n"), "patches: must be a table, not an array of tables"},
		{"commands a string", []byte("commands = \"x\"\n"), "commands: must be a table, not a string"},

		// The level and the paths.
		{"level ALL", []byte("[patches]\nlevel = \"ALL\"\npaths = [\"**\"]\n"), "patches.level: must be"},
		{"level auto", []byte("[patches]\nlevel = \"auto\"\npaths = [\"**\"]\n"), "patches.level: must be"},
		{"level empty", []byte("[patches]\nlevel = \"\"\npaths = [\"**\"]\n"), "patches.level: must be"},
		{"patches with no level", []byte("[patches]\npaths = [\"**\"]\n"), "patches.level: required"},
		{"edits with no paths", []byte("[patches]\nlevel = \"edits\"\n"), "patches.paths: required"},
		{"edits with empty paths", []byte("[patches]\nlevel = \"edits\"\npaths = []\n"), "patches.paths: required"},

		// Entries: the allow and deny parsers refuse the whole file.
		// The error names the entry's position and a fixed reason, never the entry.
		{"allow entry empty", []byte("[commands]\nallow = [\"\"]\n"), "commands.allow: entry 1 refused: entry is empty"},
		{"allow entry bare star", []byte("[commands]\nallow = [\"*\"]\n"), "commands.allow: entry 1 refused: a bare"},
		{"allow entry shell", []byte("[commands]\nallow = [\"sh -c x\"]\n"), "commands.allow: entry 1 refused: a shell or runner"},
		{"allow entry separator", []byte("[commands]\nallow = [\"go test ;\"]\n"), "commands.allow: entry 1 refused: the entry contains a separator"},
		{"allow entry glob first word", []byte("[commands]\nallow = [\"g* test\"]\n"), "commands.allow: entry 1 refused: the first word"},
		{"allow entry bad bracket", []byte("[commands]\nallow = [\"go [\"]\n"), "commands.allow: entry 1 refused: a word is not a valid pattern"},
		{"one refused allow entry among good ones", []byte("[commands]\nallow = [\"ls\", \"git status\", \"sh\"]\n"), "commands.allow: entry 3 refused"},
		{"deny entry empty", []byte("[commands]\nallow = [\"ls\"]\ndeny = [\"\"]\n"), "commands.deny: entry 1 refused: entry is empty"},
		{"deny entry bare star", []byte("[commands]\nallow = [\"ls\"]\ndeny = [\"*\"]\n"), "commands.deny: entry 1 refused: a bare"},

		// Globs, in paths_deny and in patches.paths.
		{"paths_deny absolute", []byte("paths_deny = [\"/abs\"]\n[commands]\nallow = [\"ls\"]\n"), "paths_deny: entry 1 refused: must be relative"},
		{"paths_deny dot dot", []byte("paths_deny = [\"../x\"]\n[commands]\nallow = [\"ls\"]\n"), "paths_deny: entry 1 refused"},
		{"paths_deny empty segment", []byte("paths_deny = [\"a//b\"]\n[commands]\nallow = [\"ls\"]\n"), "paths_deny: entry 1 refused: has an empty path segment"},
		{"paths_deny backslash", []byte("paths_deny = [\"a\\\\b\"]\n[commands]\nallow = [\"ls\"]\n"), "paths_deny: entry 1 refused: must not contain a backslash"},
		{"paths_deny four stars", []byte("paths_deny = [\"**/**/**/**\"]\n[commands]\nallow = [\"ls\"]\n"), "more than 3 ** segments"},
		{"paths_deny 257 bytes", []byte("paths_deny = [\"" + strings.Repeat("a", 257) + "\"]\n[commands]\nallow = [\"ls\"]\n"), "is longer than 256 bytes"},
		{"paths_deny second entry", []byte("paths_deny = [\"ok/**\", \"/abs\"]\n[commands]\nallow = [\"ls\"]\n"), "paths_deny: entry 2 refused"},
		{"patches.paths absolute", []byte("[patches]\nlevel = \"all\"\npaths = [\"/abs\"]\n"), "patches.paths: entry 1 refused"},
		{"patches.paths dot dot", []byte("[patches]\nlevel = \"all\"\npaths = [\"a/../x\"]\n"), "patches.paths: entry 1 refused"},

		// Characters and limits.
		{"control character in allow", []byte("[commands]\nallow = [\"ls\\u0007\"]\n"), "commands.allow: entry 1 holds a control character"},
		{"control character in paths_deny", []byte("paths_deny = [\"a\\u007fb\"]\n[commands]\nallow = [\"ls\"]\n"), "paths_deny: entry 1 holds a control character"},
		{"C1 control character", []byte("[commands]\nallow = [\"ls\\u0085\"]\n"), "holds a control character"},
		{"257 paths_deny entries", []byte("paths_deny = " + q(over...) + "\n[commands]\nallow = [\"ls\"]\n"), "paths_deny: holds 257 entries, more than the limit of 256"},
		{"257 allow entries", []byte("[commands]\nallow = " + q(overAllow...) + "\n"), "commands.allow: holds 257 entries"},
		{"513-byte entry", []byte("[commands]\nallow = [\"" + strings.Repeat("a", 513) + "\"]\n"), "more than the limit of 512"},

		// A file that approves nothing.
		{"only deny", []byte("[commands]\ndeny = [\"git push *\"]\n"), "approves nothing"},
		{"only paths_deny", []byte("paths_deny = [\"secrets/**\"]\n"), "approves nothing"},
		{"level ask alone", []byte("[patches]\nlevel = \"ask\"\n"), "approves nothing"},
		{"empty tables", []byte("[patches]\nlevel = \"ask\"\n[commands]\nallow = []\n"), "approves nothing"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, err := ParseFile(c.data)
			if err == nil {
				t.Fatalf("ParseFile accepted it: %+v", f)
			}
			if f != nil {
				t.Errorf("ParseFile returned a File with an error")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("error %q lacks %q", err, c.want)
			}
			if strings.ContainsFunc(err.Error(), unicode.IsControl) {
				t.Errorf("error %q holds a control character", err)
			}
		})
	}
}

// exampleFile is the example of section 2.1 of the design.
const exampleFile = `# Approvals for one ` + "`kirsch run`" + `. Anything not answered here is denied.

paths_deny = ["secrets/**", "**/*.pem"]

[patches]
level = "edits"                       # "ask", "edits", "files" or "all"
paths = ["internal/**", "cmd/**"]     # where a patch may be approved
max_lines = 200                       # most changed lines in one patch

[commands]
allow = ["go test ./...", "go vet ./...", "git status"]
deny  = ["git push *"]
`

// TestParseFileAcceptsTheExample: the example parses, Summary counts it, and
// none of its allow entries is extendable. The boundaries of every limit are
// accepted too.
func TestParseFileAcceptsTheExample(t *testing.T) {
	f := mustParse(t, exampleFile)
	want := FileSummary{Allow: 3, Deny: 1, PathsDeny: 2, PatchLevel: PatchEdits, PatchPaths: 2, MaxLines: 200}
	if got := f.Summary(); got != want {
		t.Errorf("Summary = %+v, want %+v", got, want)
	}
	for _, e := range f.allow {
		if e.extendable {
			t.Errorf("allow entry %q is extendable", e)
		}
	}
	if (*File)(nil).Summary() != (FileSummary{}) {
		t.Error("a nil file does not summarise as empty")
	}

	pad := "[commands]\nallow = [\"ls\"]\n"
	atLimits := []struct{ name, text string }{
		{"max_lines 1", "[patches]\nlevel = \"all\"\npaths = [\"**\"]\nmax_lines = 1\n"},
		{"max_lines 10000", "[patches]\nlevel = \"all\"\npaths = [\"**\"]\nmax_lines = 10000\n"},
		{"level ask with an allow entry", "[patches]\nlevel = \"ask\"\n[commands]\nallow = [\"ls\"]\n"},
		{"256 entries", "paths_deny = " + q(slices.Repeat([]string{"a"}, 256)...) + "\n" + pad},
		{"512-byte entry", "[commands]\nallow = [\"ls " + strings.Repeat("a", 509) + "\"]\n"},
		{"256-byte glob", "paths_deny = [\"" + strings.Repeat("a", 256) + "\"]\n" + pad},
		{"exactly 64 KiB", pad + strings.Repeat("#", FileMaxBytes-len(pad))},
	}
	for _, c := range atLimits {
		if _, err := ParseFile([]byte(c.text)); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	if f := mustParse(t, "[patches]\nlevel = \"files\"\npaths = [\"**\"]\n"); f.Summary().MaxLines != DefaultPatchAutoMaxLines {
		t.Errorf("default max_lines = %d", f.Summary().MaxLines)
	}
}

// TestParseFileReportsTheLine: a syntax error carries its line and none of the
// file's content, not even the text on that line.
func TestParseFileReportsTheLine(t *testing.T) {
	for _, text := range []string{
		"paths_deny = [\"ok\"]\n[commands]\nallow = [\"SECRET_ALLOW\" \"x\"]\n",
		"paths_deny = [\"ok\"]\n[commands]\nallow = [\"SECRET_ALLOW\n",
		"paths_deny = [\"ok\"]\n[commands]\nSECRET_ALLOW ===\n",
	} {
		_, err := ParseFile([]byte(text))
		if err == nil {
			t.Fatalf("accepted %q", text)
		}
		if !strings.Contains(err.Error(), "line 3") {
			t.Errorf("error %q has no line number", err)
		}
		if strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), "paths_deny") {
			t.Errorf("error %q quotes the file", err)
		}
	}

	// No other error repeats a value or an entry either: the key, the entry's
	// position and a fixed reason only (design section 3.1).
	for _, c := range []struct{ text, key string }{
		{"[commands]\nallow = [\"sh SECRET\"]\n", "commands.allow: entry 1"},
		{"[commands]\nallow = [\"ls SECRET[\"]\n", "commands.allow: entry 1"},
		{"[commands]\nallow = [\"ls\"]\ndeny = [\"x SECRET[\"]\n", "commands.deny: entry 1"},
		{"paths_deny = [\"/SECRET\"]\n[commands]\nallow = [\"ls\"]\n", "paths_deny: entry 1"},
		{"[patches]\nlevel = \"all\"\npaths = [\"SECRET/../x\"]\n", "patches.paths: entry 1"},
		{"[patches]\nlevel = \"SECRET\"\npaths = [\"**\"]\n", "patches.level"},
		{"[patches]\nlevel = \"all\"\npaths = [\"**\"]\nmax_lines = 987654321\n", "patches.max_lines"},
	} {
		_, err := ParseFile([]byte(c.text))
		if err == nil {
			t.Fatalf("accepted %q", c.text)
		}
		if !strings.Contains(err.Error(), c.key) {
			t.Errorf("error %q does not name %q", err, c.key)
		}
		if strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), "987654321") {
			t.Errorf("error %q repeats the file's content", err)
		}
	}
}

// ── Commands ────────────────────────────────────────────────────────────────

// TestCommandDeniesTheUnlisted: the file's allow set is all there is. The four
// built-in entries of New are not inherited.
func TestCommandDeniesTheUnlisted(t *testing.T) {
	d := newDecider(t, build(nil, []string{"git status"}, nil, ""), FileEnv{PathCheck: fakePathCheck})
	for _, line := range []string{"ls", "go build", "go test", "git log", "git status extra", "git", "make"} {
		wantCommand(t, d, ".", line, false, "not approved by the approval file")
	}
	wantCommand(t, d, ".", "git status", true, "")
	if got := d.Command(".", []string{"git", "status"}); got.Reason != "allowed by commands.allow" {
		t.Errorf("reason = %q", got.Reason)
	}

	// A patches-only file approves no command at all.
	p := newDecider(t, build(nil, nil, nil, "level = \"all\"\npaths = [\"**\"]"), FileEnv{PathCheck: fakePathCheck})
	wantCommand(t, p, ".", "ls", false, "not approved by the approval file")
}

// TestCommandExactAndExtendable: an exact entry takes no further word; a
// trailing star takes any.
func TestCommandExactAndExtendable(t *testing.T) {
	exact := newDecider(t, build(nil, []string{"go test"}, nil, ""), FileEnv{PathCheck: fakePathCheck})
	wantCommand(t, exact, ".", "go test", true, "")
	wantCommand(t, exact, ".", "go test ./...", false, "not approved")

	wide := newDecider(t, build(nil, []string{"go test *"}, nil, ""), FileEnv{PathCheck: fakePathCheck})
	wantCommand(t, wide, ".", "go test", true, "")
	wantCommand(t, wide, ".", "go test ./...", true, "")
}

// TestCommandCompound: every segment must be allowed and none denied; a
// construct the matcher cannot split is a denial.
func TestCommandCompound(t *testing.T) {
	d := newDecider(t, build(nil, []string{"ls", "git *", "echo *"}, []string{"git push *"}, ""), FileEnv{PathCheck: fakePathCheck})
	rows := []struct {
		argv  []string
		allow bool
		want  string
	}{
		{[]string{"ls", "&&", "git", "status"}, true, ""},
		{[]string{"ls", ";", "git", "status"}, true, ""},
		{[]string{"ls", "|", "git", "status"}, true, ""},
		{[]string{"ls", "||", "git", "status"}, true, ""},
		{[]string{"ls", "\n", "git", "status"}, true, ""},
		{[]string{"ls", "&&", "make"}, false, "not approved by the approval file"},
		{[]string{"ls", "&&", "git", "push", "origin"}, false, "deny entry"},
		{[]string{"git", "push", "origin", ";", "ls"}, false, "deny entry"},
		{[]string{"ls", "&&"}, false, "not approved"},
		{[]string{"echo", "a;b"}, false, "not approved"},
		{[]string{"echo", "a|b"}, false, "not approved"},
		{[]string{"echo", "a&&b"}, false, "not approved"},
		{[]string{"echo", "a\nb"}, false, "not approved"},
		{[]string{"echo", "$(id)"}, false, "not approved"},
		{[]string{"echo", "`id`"}, false, "not approved"},
		{[]string{"eval", "x"}, false, "not approved"},
	}
	for _, r := range rows {
		got := d.Command(".", r.argv)
		if got.Allow != r.allow {
			t.Errorf("%q: Allow = %v (%s), want %v", r.argv, got.Allow, got.Reason, r.allow)
		}
		if !r.allow && !strings.Contains(got.Reason, r.want) {
			t.Errorf("%q: reason %q lacks %q", r.argv, got.Reason, r.want)
		}
	}
}

// TestCommandDenyBeatsAllow: a deny entry wins whichever list holds the
// matching allow entry, and a runner is a valid first word of a deny entry.
func TestCommandDenyBeatsAllow(t *testing.T) {
	both := newDecider(t, build(nil, []string{"ls", "git *"}, []string{"ls", "git push *"}, ""), FileEnv{PathCheck: fakePathCheck})
	wantCommand(t, both, ".", "ls", false, "deny entry")
	wantCommand(t, both, ".", "git push origin", false, "deny entry")
	wantCommand(t, both, ".", "git status", true, "")

	config, refused := ParseDeny([]string{"go test *"})
	if len(refused) != 0 {
		t.Fatalf("setup: %v", refused)
	}
	env := FileEnv{PathCheck: fakePathCheck, ExtraDeny: config}
	d := newDecider(t, build(nil, []string{"go test *"}, nil, ""), env)
	wantCommand(t, d, ".", "go test ./...", false, "deny entry")

	runner := newDecider(t, build(nil, []string{"ls"}, []string{"sudo *"}, ""), FileEnv{PathCheck: fakePathCheck})
	wantCommand(t, runner, ".", "sudo ls", false, `matches deny entry "sudo *"`)
	wantCommand(t, runner, ".", "ls", true, "")
}

// TestCommandShellsNeverApproved: a shell or runner is denied wherever it
// stands, also when a wildcard entry would otherwise cover the rest.
func TestCommandShellsNeverApproved(t *testing.T) {
	d := newDecider(t, build(nil, []string{"ls *", "echo *", "git *"}, nil, ""), FileEnv{PathCheck: fakePathCheck})
	for _, line := range []string{
		"sh -c x", "bash", "env x", "xargs x", "zsh", "/bin/sh -c x", "BASH",
		"ls a | sh", "ls a && bash -c x", "echo hi ; zsh", "ls x | env y", "git status || xargs rm",
	} {
		wantCommand(t, d, ".", line, false, "not approved by the approval file")
	}
}

// TestCommandPathWords: a word an allow wildcard covers goes through the
// injected path check; a nil check denies a path-like word.
func TestCommandPathWords(t *testing.T) {
	d := newDecider(t, build(nil, []string{"cat *"}, nil, ""), FileEnv{PathCheck: fakePathCheck})
	for _, line := range []string{"cat ../x", "cat /etc/passwd", "cat ~/x", "cat id_rsa", "cat a/../../x"} {
		wantCommand(t, d, ".", line, false, "not approved")
	}
	wantCommand(t, d, ".", "cat docs/a.md", true, "")
	wantCommand(t, d, "sub", "cat a.md", true, "")

	nilCheck := newDecider(t, build(nil, []string{"cat *"}, nil, ""), FileEnv{})
	wantCommand(t, nilCheck, ".", "cat docs/a.md", false, "not approved")
	wantCommand(t, nilCheck, ".", "cat ./a", false, "not approved")
	wantCommand(t, nilCheck, ".", "cat plain", true, "")
}

// TestCommandFirstWordIsExact: allow entries compare the first word exactly;
// deny entries compare its base name after case folding.
func TestCommandFirstWordIsExact(t *testing.T) {
	d := newDecider(t, build(nil, []string{"go test *", "git *"}, []string{"Git push *"}, ""), FileEnv{PathCheck: fakePathCheck})
	wantCommand(t, d, ".", "GO test", false, "not approved")
	wantCommand(t, d, ".", "go test", true, "")
	wantCommand(t, d, ".", "git push", false, "deny entry")
	wantCommand(t, d, ".", "/usr/bin/git push", false, "deny entry")
	wantCommand(t, d, ".", "GIT push", false, "deny entry")
}

// TestCommandEmptyArgvDenied: nothing to decide is a denial, and so is an
// argument that is the empty string, whose meaning no path rule can read.
func TestCommandEmptyArgvDenied(t *testing.T) {
	d := newDecider(t, build(nil, []string{"ls *", "echo *"}, nil, ""), FileEnv{PathCheck: fakePathCheck})
	for _, argv := range [][]string{nil, {}, {""}, {"ls", ""}, {"echo", "a", ""}} {
		if got := d.Command(".", argv); got.Allow || got.Reason == "" {
			t.Errorf("%q: %+v", argv, got)
		}
	}
	if got := d.Command("/abs", []string{"ls"}); got.Allow {
		t.Errorf("an absolute working folder was approved: %+v", got)
	}
}

// ── paths_deny for commands ─────────────────────────────────────────────────

// TestCommandPathsDeny: a word that matches a glob denies, in every spelling.
func TestCommandPathsDeny(t *testing.T) {
	d := pathsDecider(t, []string{"secrets/**"}, fakeFS{})
	for _, line := range []string{
		"cat secrets/key", "cat ./secrets/key", "tool --out=secrets/x",
		"cat SECRETS/key", "cat Secrets/Key",
		"cat " + testRoot + "/secrets/key", "cat " + testCanon + "/secrets/key",
		"cat " + testRoot + "/./secrets/key",
		"cat /WORK/PROJ/WS/secrets/key", "cat " + testCanon + "/SECRETS/key",
	} {
		wantCommand(t, d, ".", line, false, "matches paths_deny")
	}
	for _, line := range []string{"cat docs/readme.md", "cat a/secrets/key", "cat secret", "cat secrets.txt"} {
		wantCommand(t, d, ".", line, true, "")
	}

	// The spellings themselves: joined to the working folder, and the part
	// under each root.
	rels, ok := d.candidates("a", "k.pem")
	if !ok || !slices.Equal(rels, []string{"k.pem", "a/k.pem"}) {
		t.Errorf("candidates(a, k.pem) = %v, %v", rels, ok)
	}
	for _, root := range []string{testRoot, testCanon} {
		rels, ok := d.candidates(".", root+"/secrets/key")
		if !ok || !slices.Contains(rels, "secrets/key") {
			t.Errorf("candidates under %s = %v, %v", root, rels, ok)
		}
	}
}

// TestCommandPathsDenyEmbeddedForms: a path carried inside other text is read.
func TestCommandPathsDenyEmbeddedForms(t *testing.T) {
	cmds := []string{
		"tool -Csecrets", "tool -fsecrets/key", "tool -osecrets/x", "curl -d @secrets/key",
		"curl --data=@secrets/key", "git show HEAD:secrets/key", "git show :secrets/key",
		"dd if=secrets/key", "tool --out=secrets/x",
	}
	d := pathsDecider(t, []string{"secrets/**"}, fakeFS{})
	for _, line := range cmds {
		wantCommand(t, d, ".", line, false, "matches paths_deny")
		wantCommand(t, d, ".", strings.ReplaceAll(line, "secrets", "SECRETS"), false, "matches paths_deny")
	}
	for _, line := range []string{"git show HEAD:other/key", "tool -Cother", "curl -d @other/key", "dd if=other/key"} {
		wantCommand(t, d, ".", line, true, "")
	}

	// An accented folder root: the NFD spelling is the same folder on APFS.
	nfc, nfd := "s\u00e9c", norm.NFD.String("s\u00e9c")
	if nfc == nfd {
		t.Fatal("setup: NFC and NFD are equal")
	}
	acc := pathsDecider(t, []string{nfc + "/**"}, fakeFS{})
	for _, line := range cmds {
		for _, spelling := range []string{nfc, nfd, strings.ToUpper(nfd)} {
			wantCommand(t, acc, ".", strings.ReplaceAll(line, "secrets", spelling), false, "matches paths_deny")
		}
	}

	// Both separators of one word are tried.
	parts := wordParts("--data=@secrets/key")
	for _, want := range []string{"--data=@secrets/key", "@secrets/key", "secrets/key", "data=@secrets/key"} {
		if !slices.Contains(parts, want) {
			t.Errorf("wordParts = %q, lacks %q", parts, want)
		}
	}
}

// TestCommandPathsDenyDotDot: a ".." part is denied outright while paths_deny
// is set, whatever it would clean to.
func TestCommandPathsDenyDotDot(t *testing.T) {
	fs := fakeFS{links: map[string]string{"alias": "secrets/sub"}}
	d := pathsDecider(t, []string{"secrets/**"}, fs)
	for _, line := range []string{
		"cat alias/../key", "cat a/../b", "cat ..", "cat x/..", "tool --out=../x",
		"git show HEAD:../x", "tool -C..", "cat ../x", "cat docs/../secrets/key",
	} {
		wantCommand(t, d, ".", line, false, `".." part`)
	}
	// A raw working folder handed straight to the decider. Through run_command
	// the folder arrives cleaned, as `.`, so this is not an end-to-end claim.
	for _, cwd := range []string{"a/..", "..", "../x", "a/../b"} {
		wantCommand(t, d, cwd, "ls other", false, `".." part`)
	}
	for _, line := range []string{"go test ...", "go test ./...", "echo ...", "git log HEAD~5..HEAD"} {
		wantCommand(t, d, ".", line, true, "")
	}

	// With no paths_deny entry this rule does not apply.
	plain := newDecider(t, build(nil, []string{"ls ..", "cat a/../b"}, nil, ""), fs.env())
	wantCommand(t, plain, ".", "ls ..", true, "")
	wantCommand(t, plain, ".", "cat a/../b", true, "")
	wantCommand(t, plain, "a/..", "cat a/../b", true, "")
}

// TestCommandPathsDenyLiteralAllow: the rule covers every word, whatever allows
// it. An allow entry that names the word in full covers no wildcard word, so
// the path check never sees it, and paths_deny still does.
func TestCommandPathsDenyLiteralAllow(t *testing.T) {
	for _, allow := range [][]string{{"cat secrets/key"}, {"cat *"}, {"cat secrets/key", "cat *"}} {
		d := newDecider(t, build([]string{"secrets/**"}, allow, nil, ""), fakeFS{}.env())
		wantCommand(t, d, ".", "cat secrets/key", false, "matches paths_deny")
	}
	d := newDecider(t, build([]string{"secrets/**"}, []string{"cat docs/readme", "cat secrets/key"}, nil, ""), fakeFS{}.env())
	wantCommand(t, d, ".", "cat docs/readme", true, "")
}

// TestCommandPathsDenyEmptyParts: a word that names no path never denies by
// itself, and an empty part is never a candidate.
func TestCommandPathsDenyEmptyParts(t *testing.T) {
	approves := []string{
		"go test -v ./...", "ls -l", "grep -r x internal", "git log -p", "git diff --stat",
		"git checkout -- f", "go test ./... -- -flag", "git log @", "git log --pretty=format:",
		"echo =", "echo :", "echo @", "echo -", "echo --", "git show HEAD:",
	}
	fs := fakeFS{}
	for _, globs := range [][]string{{"secrets/**"}, {"a/b/*.pem"}, {"**/secrets/**"}} {
		d := pathsDecider(t, globs, fs)
		for _, line := range approves {
			wantCommand(t, d, ".", line, true, "")
			for _, w := range strings.Fields(line) {
				for _, p := range wordParts(w) {
					if p == "" {
						t.Errorf("wordParts(%q) holds an empty part", w)
					}
					rels, ok := d.candidates(".", p)
					if !ok {
						t.Errorf("%q: part %q cannot be placed", w, p)
					}
					for _, c := range rels {
						if c == "" || c == "." {
							t.Errorf("%q: part %q has candidate %q, which names the root or nothing", w, p, c)
						}
					}
				}
			}
		}
	}

	// The root as a real part still denies (test 3), and the root is then a
	// candidate.
	d := pathsDecider(t, []string{"secrets/**"}, fs)
	for _, line := range []string{"tool -C.", "tool --out=.", "ls " + testRoot, "tool -C" + testRoot, "tool ."} {
		wantCommand(t, d, ".", line, false, "matches paths_deny")
	}
	for _, p := range wordParts("-C.") {
		if rels, _ := d.candidates(".", p); p == "." && !slices.Contains(rels, ".") {
			t.Errorf("the part %q does not name the root: %v", p, rels)
		}
	}
	// A non-empty part still denies.
	for _, line := range []string{"tool -Csecrets", "tool --out=secrets/x", "curl -d @secrets/key", "git show :secrets/key"} {
		wantCommand(t, d, ".", line, false, "matches paths_deny")
	}
}

// TestCommandPathsDenyFolderForms: a command that names a folder holding
// denied paths, or lies inside one, is denied; the limits are pinned.
func TestCommandPathsDenyFolderForms(t *testing.T) {
	nfc, nfd := "s\u00e9c", norm.NFD.String("s\u00e9c")
	cases := []struct {
		globs   []string
		deny    []string
		approve []string
	}{
		{
			globs: []string{"secrets/**"},
			deny: []string{
				"grep -r x secrets", "tar czf o.tgz secrets", "ls secrets/old", "cat ./secrets", "grep -r x .",
				"grep -r x SECRETS", "tar czf o.tgz Secrets", "ls SECRETS/old",
			},
			approve: []string{"go test ./...", "ls other"},
		},
		{
			globs:   []string{nfc + "/**"},
			deny:    []string{"ls " + nfd, "ls " + nfd + "/old", "grep -r x " + nfc, "ls " + strings.ToUpper(nfd)},
			approve: []string{"ls other"},
		},
		{
			// A folder root of a/b: the folder, the folder above it, and (the
			// cost of reading every word as a path) a flag cluster whose strip
			// remainder is `a`.
			globs:   []string{"a/b/*.pem"},
			deny:    []string{"ls a", "ls a/b", "ls a/b/c", "ls -la"},
			approve: []string{"ls other", "ls -l", "ls b"},
		},
		{
			// No folder root: the word `.` is not denied by test 3 (a stated limit).
			globs:   []string{"**/*.pem"},
			deny:    []string{"cat x/k.pem", "cat k.pem"},
			approve: []string{"grep -r x .", "ls x"},
		},
		{
			globs: []string{"secrets/key"},
			deny:  []string{"ls secrets", "cat secrets/key"},
		},
		{
			// No folder root, a last segment `**`: the folder and a nested one
			// are named by the glob; a folder that merely holds one is not.
			globs:   []string{"**/secrets/**"},
			deny:    []string{"ls secrets", "ls a/secrets", "ls ./a/secrets", "ls SECRETS", "ls a/Secrets", "ls secrets/old"},
			approve: []string{"ls a", "grep -r x .", "ls other", "ls secret"},
		},
		{
			// A last segment that restricts the name: the old probe c/x missed it.
			globs:   []string{"**/secrets/*.pem"},
			deny:    []string{"grep -r x secrets", "grep -r x a/secrets", "cat secrets/k.pem"},
			approve: []string{"ls a", "ls secrets/old", "grep -r x ."},
		},
		{
			// A glob that cannot match a path one segment below the folder.
			globs:   []string{"**/secrets/*/**"},
			deny:    []string{"grep -r x secrets", "ls a/secrets", "ls secrets/old", "ls secrets/old/x"},
			approve: []string{"ls a", "ls other"},
		},
		{
			// Globs that the probe name x used to collide with: every word was
			// denied. They now deny only what they match.
			globs:   []string{"**/x*"},
			deny:    []string{"ls xfile", "ls a/xdir"},
			approve: []string{"ls other", "go test ./...", "ls -v"},
		},
		{
			globs:   []string{"**/?"},
			deny:    []string{"ls a", "ls q/z"},
			approve: []string{"ls other", "go test ./...", "ls -v"},
		},
		{
			// A root-level name glob: only that name at the root.
			globs:   []string{"*.env"},
			deny:    []string{"cat prod.env"},
			approve: []string{"cat a/prod.env", "ls ."},
		},
		{
			// A wildcard-only first segment anchors nothing: the folder `a` is
			// not named (a stated limit), or every one-segment word would be.
			globs:   []string{"*/secrets/**"},
			deny:    []string{"ls a/secrets", "ls x/Secrets"},
			approve: []string{"ls a", "ls .", "cat ls", "ls SECRETS"},
		},
		{
			// A glob whose first segment is a wildcard and holds a literal one
			// after: the literal anchors the folder.
			globs:   []string{"*/k.pem"},
			deny:    []string{"cat a/k.pem"},
			approve: []string{"ls a", "ls ."},
		},
		{
			// A word read from a folder another word names (the -C limit of
			// section 2.6): the folder word is a candidate itself.
			globs: []string{"a/k.pem"},
			deny:  []string{"tar -C a -cf o.tar k.pem"},
		},
		{
			globs: []string{"**/a/k.pem"},
			deny:  []string{"tar -C a -cf o.tar k.pem"},
		},
		{
			// What is left: nothing in the glob anchors the folder `a`.
			globs:   []string{"*/secret.txt"},
			approve: []string{"tar -C a -cf o.tar secret.txt"},
		},
	}
	for _, c := range cases {
		d := pathsDecider(t, c.globs, fakeFS{})
		for _, line := range c.deny {
			t.Run(strings.Join(c.globs, ",")+"/deny/"+line, func(t *testing.T) {
				wantCommand(t, d, ".", line, false, "matches paths_deny")
			})
		}
		for _, line := range c.approve {
			t.Run(strings.Join(c.globs, ",")+"/approve/"+line, func(t *testing.T) {
				wantCommand(t, d, ".", line, true, "")
			})
		}
	}
}

// TestCommandPathsDenyWorkingFolder: the working folder is a candidate in its
// own right, with test 3 off only for the root as given.
func TestCommandPathsDenyWorkingFolder(t *testing.T) {
	nfc, nfd := "s\u00e9c", norm.NFD.String("s\u00e9c")
	fs := fakeFS{links: map[string]string{"up": "."}}
	d := pathsDecider(t, []string{"secrets/**"}, fs)
	for _, cwd := range []string{"secrets", "secrets/old", "SECRETS", "up"} {
		wantCommand(t, d, cwd, "grep -r x .", false, "matches paths_deny")
		wantCommand(t, d, cwd, "ls other", false, "matches paths_deny")
	}
	acc := pathsDecider(t, []string{nfc + "/**"}, fs)
	wantCommand(t, acc, nfd, "ls other", false, "matches paths_deny")
	wantCommand(t, acc, strings.ToUpper(nfd), "ls other", false, "matches paths_deny")
	wantCommand(t, d, "other", "ls other", true, "")
	wantCommand(t, d, "", "ls other", true, "")
	wantCommand(t, d, ".", "ls other", true, "")

	// A folder that holds a denied folder (test 3), for a glob with a folder root.
	pem := pathsDecider(t, []string{"a/b/*.pem"}, fs)
	wantCommand(t, pem, "a", "ls other", false, "matches paths_deny")
	wantCommand(t, pem, "a/b", "ls other", false, "matches paths_deny")
	wantCommand(t, pem, ".", "ls other", true, "")
	wantCommand(t, pem, "", "ls other", true, "")
	wantCommand(t, pem, "other", "ls other", true, "")

	// A glob with no folder root: test 3 does not apply to a folder that holds a
	// denied one (the limit of section 2.6), and the folder itself is denied.
	nested := pathsDecider(t, []string{"**/secrets/**"}, fs)
	wantCommand(t, nested, "a", "ls other", true, "")
	wantCommand(t, nested, "a/b", "ls other", true, "")
	wantCommand(t, nested, "a/secrets", "ls other", false, "matches paths_deny")
	wantCommand(t, nested, "SECRETS", "ls other", false, "matches paths_deny")
	wantCommand(t, nested, "a/Secrets", "ls other", false, "matches paths_deny")
	wantCommand(t, nested, "secrets/old", "ls other", false, "matches paths_deny")
	wide := pathsDecider(t, []string{"**/secrets/*/**"}, fs)
	wantCommand(t, wide, "a", "ls other", true, "")
	wantCommand(t, wide, "a/secrets", "ls other", false, "matches paths_deny")

	// A program that searches the working folder with no path word is approved
	// from the root, and denied from a folder that holds a denied folder.
	implicit := []string{"rg x", "grep -r x", "find -name k", "du -a", "ls -R"}
	for _, globs := range [][]string{{"secrets/**"}, {"a/b/*.pem"}} {
		g := pathsDecider(t, globs, fs)
		for _, line := range implicit {
			wantCommand(t, g, ".", line, true, "")
			wantCommand(t, g, "", line, true, "")
		}
	}
	for _, line := range implicit {
		wantCommand(t, pem, "a", line, false, "matches paths_deny")
	}

	// Repository-wide readers name no path and are approved from anywhere.
	for _, line := range []string{"git log -p", "git show HEAD", "git diff HEAD~5", "git grep x", "git archive HEAD", "git stash show -p"} {
		wantCommand(t, d, ".", line, true, "")
		wantCommand(t, d, "other", line, true, "")
	}
}

// TestCommandPathsDenyResolvedSpelling: the resolved spelling of a word is
// tried as well, so a workspace link cannot carry a path past a glob. An
// absolute word outside both roots is denied whatever it would resolve to: the
// decider places absolute words itself and never asks Spellings about one.
func TestCommandPathsDenyResolvedSpelling(t *testing.T) {
	outside := "/other/place"
	fs := fakeFS{links: map[string]string{"alias": "secrets"}}
	allow := append([]string{"cat " + outside + "/link", "cat " + outside + "/ok", "cat " + testRoot + "/docs/key"}, broadAllow...)
	d := newDecider(t, build([]string{"secrets/**"}, allow, nil, ""), fs.env())
	wantCommand(t, d, ".", "cat alias/key", false, "matches paths_deny")
	wantCommand(t, d, ".", "grep -r x alias", false, "matches paths_deny")
	wantCommand(t, d, ".", "cat "+testRoot+"/alias/key", false, "matches paths_deny")
	wantCommand(t, d, ".", "cat /WORK/proj/WS/alias/key", false, "matches paths_deny")
	// Outside both roots: denied, the one that leads into secrets/ and, as the
	// cost of the rule (U20), the one that does not.
	wantCommand(t, d, ".", "cat "+outside+"/link", false, "outside the workspace")
	wantCommand(t, d, ".", "cat "+outside+"/ok", false, "outside the workspace")
	wantCommand(t, d, ".", "cat docs/key", true, "")
	wantCommand(t, d, ".", "cat "+testRoot+"/docs/key", true, "")
}

// TestCommandPathsDenyUnplaceable: a word that cannot be placed denies.
func TestCommandPathsDenyUnplaceable(t *testing.T) {
	fs := fakeFS{bad: map[string]bool{"loop": true, "a/loop": true}}
	d := pathsDecider(t, []string{"secrets/**"}, fs)
	wantCommand(t, d, ".", "cat loop", false, "cannot be placed")
	wantCommand(t, d, ".", "tool --out=a/loop", false, "cannot be placed")
	wantCommand(t, d, "loop", "ls other", false, "cannot be placed")
	// A word that does not exist is placed by its spelling alone.
	wantCommand(t, d, ".", "cat nofile", true, "")
	wantCommand(t, d, ".", "cat no/such/file", true, "")

	nilSpell := newDecider(t, build([]string{"secrets/**"}, broadAllow, nil, ""), FileEnv{PathCheck: fakePathCheck, Roots: []string{testRoot}})
	wantCommand(t, nilSpell, ".", "cat a/b", false, "cannot be placed")
	wantCommand(t, nilSpell, ".", "cat ./x", false, "cannot be placed")
	wantCommand(t, nilSpell, "a/b", "ls plain", false, "cannot be placed")
	wantCommand(t, nilSpell, ".", "cat plain", true, "")
	wantCommand(t, nilSpell, ".", "cat secrets", false, "matches paths_deny")
}

// TestCommandPathsDenyAncestorOfRoot: an absolute word, or a part of a word,
// that is a proper ancestor of either workspace root is denied whenever
// paths_deny holds any entry: such a folder holds the workspace, and every
// denied folder in it, and no other rule sees it because it lies outside the root.
func TestCommandPathsDenyAncestorOfRoot(t *testing.T) {
	ancestors := []string{
		"tar -czf o.tgz -C/work/proj ws", "tar -czf o.tgz --directory=/work/proj ws",
		"ls /", "ls /work", "ls /real", "ls /work/proj/", "tar -czf o.tgz -C/real/proj ws",
		"tool -C/", "tool --dir=/work/proj/../proj",
	}
	for _, globs := range [][]string{{"secrets/**"}, {"**/*.pem"}, {"**/secrets/**"}} {
		for _, line := range ancestors {
			if strings.Contains(line, "..") {
				continue // the ".." rule takes it first; pinned in TestCommandPathsDenyDotDot
			}
			d := newDecider(t, build(globs, []string{line}, nil, ""), fakeFS{}.env())
			wantCommand(t, d, ".", line, false, "folder above the workspace")
		}
	}

	// Not an ancestor: the root itself (test 3 governs it), a folder inside it,
	// a sibling and a longer name that only shares a prefix. The last two lie
	// outside the workspace and are denied as such (U20).
	for _, line := range []string{"ls " + testRoot + "/docs", "ls /real/proj/ws/x"} {
		d := newDecider(t, build([]string{"secrets/**"}, []string{line}, nil, ""), fakeFS{}.env())
		wantCommand(t, d, ".", line, true, "")
	}
	for _, line := range []string{"ls /work/proj/other", "ls /work/proj/ws2"} {
		d := newDecider(t, build([]string{"secrets/**"}, []string{line}, nil, ""), fakeFS{}.env())
		wantCommand(t, d, ".", line, false, "outside the workspace")
	}
	rootWord := "ls " + testRoot
	folderRoot := newDecider(t, build([]string{"secrets/**"}, []string{rootWord}, nil, ""), fakeFS{}.env())
	wantCommand(t, folderRoot, ".", rootWord, false, "matches paths_deny")
	noFolderRoot := newDecider(t, build([]string{"**/*.pem"}, []string{rootWord}, nil, ""), fakeFS{}.env())
	wantCommand(t, noFolderRoot, ".", rootWord, true, "")

	// No paths_deny entry: this rule is off.
	for _, line := range append(ancestors, "ls /work/proj/other", "ls /other/x") {
		if strings.Contains(line, "..") {
			continue
		}
		d := newDecider(t, build(nil, []string{line}, nil, ""), fakeFS{}.env())
		wantCommand(t, d, ".", line, true, "")
	}
}

// TestCommandPathsDenyAbsoluteSpellings (C1 of review 5): an absolute word or
// part that names the root, a path under it or a folder above it by any other
// spelling is placed by keyed segments, or denied. Each row runs under an allow
// entry that covers it, so only the file's own guard can deny.
func TestCommandPathsDenyAbsoluteSpellings(t *testing.T) {
	d := pathsDecider(t, []string{"secrets/**"}, fakeFS{})

	// Under a root by another spelling: placed, then matched.
	for _, line := range []string{
		"dd if=/WORK/PROJ/WS/secrets/key", "curl -d @/Work/proj/ws/secrets/key", "tool -f/Work/proj/ws/secrets/key",
		"cat /work//proj/./ws/SECRETS/key", "cat /work/proj/ws/secrets/", "cat //work/proj/ws/secrets/key",
		"dd if=/REAL/proj/ws/secrets/key", "curl -d @/Real/Proj/Ws/secrets/key", "tool -C/WORK/PROJ/WS/secrets",
		// The root itself by another spelling is the root `.` (test 3).
		"tool -C/WORK/PROJ/WS", "dd if=/Work/Proj/Ws/", "curl -d @/real/PROJ/ws",
	} {
		wantCommand(t, d, ".", line, false, "matches paths_deny")
	}
	// A folder above a root by another spelling.
	for _, line := range []string{
		"tar -czf o.tgz -C/WORK/proj ws", "dd if=/Work", "curl -d @/WORK/PROJ", "ls /work/proj//",
		"ls /work/./proj", "tool -C/REAL", "tool --directory=/Real/Proj/",
	} {
		wantCommand(t, d, ".", line, false, "folder above the workspace")
	}
	// Spellings text cannot place: a firmlink and a link above the root name the
	// workspace from outside it. Denied, in the whole word and in every part.
	for _, line := range []string{
		"cat /System/Volumes/Data/work/proj/ws/secrets/key", "dd if=/System/Volumes/Data/work/proj/ws/secrets/key",
		"curl -d @/System/Volumes/Data/real/proj/ws", "tool -f/link/to/ws/secrets/key",
		"tar -czf o.tgz -C/System/Volumes/Data/work/proj ws",
	} {
		wantCommand(t, d, ".", line, false, "outside the workspace")
	}
	// Inside the workspace by another spelling and outside every glob: approved.
	// A whole absolute word needs a literal entry, since the wildcard path check
	// refuses absolute words.
	for _, line := range []string{"dd if=/WORK/PROJ/WS/docs/a.md", "dd if=/work/proj/ws/docs/x", "tool -f/Real/proj/ws/docs/x"} {
		wantCommand(t, d, ".", line, true, "")
	}
	lit := newDecider(t, build([]string{"secrets/**"}, []string{"cat /WORK/PROJ/WS/docs/a.md"}, nil, ""), fakeFS{}.env())
	wantCommand(t, lit, ".", "cat /WORK/PROJ/WS/docs/a.md", true, "")

	// An NFD spelling of an accented root, in an embedded part.
	nfcRoot, nfdRoot := "/work/caf\u00e9/ws", norm.NFD.String("/work/caf\u00e9/ws")
	if nfcRoot == nfdRoot {
		t.Fatal("setup: NFC and NFD are equal")
	}
	acc := newDecider(t, build([]string{"secrets/**"}, broadAllow, nil, ""), FileEnv{
		PathCheck: fakePathCheck, Roots: []string{nfcRoot}, Spellings: fakeFS{}.spellings,
	})
	for _, line := range []string{
		"dd if=" + nfdRoot + "/secrets/key", "curl -d @" + strings.ToUpper(nfdRoot) + "/secrets/key",
		"tool -f" + nfdRoot + "/secrets/key", "tool -C" + nfdRoot,
	} {
		wantCommand(t, acc, ".", line, false, "matches paths_deny")
	}
	for _, line := range []string{
		"dd if=" + norm.NFD.String("/work/caf\u00e9"), "curl -d @" + strings.ToUpper(norm.NFD.String("/work/caf\u00e9")),
		"tool -C" + norm.NFD.String("/WORK/CAF\u00c9"),
	} {
		wantCommand(t, acc, ".", line, false, "folder above the workspace")
	}
	wantCommand(t, acc, ".", "dd if="+nfdRoot+"/docs/a", true, "")

	// Spellings never sees an absolute word. It gets the placed remainder, from
	// the root, so a link inside the workspace is still followed.
	var asked []string
	spy := func(cwd, word string) ([]string, bool) {
		asked = append(asked, cwd+"|"+word)
		if strings.HasPrefix(word, "/") || strings.HasPrefix(cwd, "/") {
			t.Errorf("Spellings was given an absolute path: cwd %q word %q", cwd, word)
		}
		return fakeFS{links: map[string]string{"alias": "secrets"}}.spellings(cwd, word)
	}
	sd := newDecider(t, build([]string{"secrets/**"}, broadAllow, nil, ""), FileEnv{PathCheck: fakePathCheck, Roots: []string{testRoot, testCanon}, Spellings: spy})
	wantCommand(t, sd, "sub", "cat /WORK/PROJ/WS/alias/key", false, "matches paths_deny")
	if !slices.Contains(asked, "|alias/key") {
		t.Errorf("Spellings was not asked for the placed remainder from the root: %q", asked)
	}
	wantCommand(t, sd, ".", "dd if=/System/Volumes/Data/work/proj/ws/alias/key", false, "outside the workspace")

	// A Spellings that breaks its contract, with a spelling that leads out of
	// the root, denies instead of being dropped.
	for _, bad := range [][]string{{"/work/proj/ws/secrets/key"}, {"../ws/secrets/key"}, {".."}} {
		out := func(cwd, word string) ([]string, bool) { return bad, true }
		od := newDecider(t, build([]string{"secrets/**"}, broadAllow, nil, ""), FileEnv{PathCheck: fakePathCheck, Roots: []string{testRoot}, Spellings: out})
		wantCommand(t, od, ".", "cat link", false, "cannot be placed")
		wantCommand(t, od, "link", "ls other", false, "cannot be placed")
	}
}

// TestCommandPathsDenyNoRoot (C2 of review 5): with paths_deny set and no
// absolute root known, every absolute word and part is denied; relative words
// are still decided. With no paths_deny entry, roots are not read at all.
func TestCommandPathsDenyNoRoot(t *testing.T) {
	for _, roots := range [][]string{nil, {}, {"ws"}, {"relative/root"}} {
		env := FileEnv{PathCheck: fakePathCheck, Roots: roots, Spellings: fakeFS{}.spellings}
		d := newDecider(t, build([]string{"secrets/**"}, broadAllow, nil, ""), env)
		for _, line := range []string{
			"tar -czf o.tgz -C/ ws", "tar -czf o.tgz -C/work/proj ws", "ls /", "cat /work/proj/ws/secrets/key",
			"dd if=/etc/hosts", "curl -d @/x", "tool -f/x",
		} {
			wantCommand(t, d, ".", line, false, "no workspace root is known")
		}
		wantCommand(t, d, ".", "ls other", true, "")
		wantCommand(t, d, ".", "cat secrets/key", false, "matches paths_deny")

		off := newDecider(t, build(nil, broadAllow, nil, ""), env)
		wantCommand(t, off, ".", "tar -czf o.tgz -C/ ws", true, "")
	}
}

// TestCommandPathsDenyLimits (W3 of review 5): a word, a candidate or a command
// past a work limit is denied, never checked in part; one at the limit is
// checked as usual. With no paths_deny entry no limit applies.
func TestCommandPathsDenyLimits(t *testing.T) {
	d := pathsDecider(t, []string{"secrets/**"}, fakeFS{})
	wantCommand(t, d, ".", "echo "+strings.Repeat("a", pathsWordMaxBytes), true, "")
	wantCommand(t, d, ".", "echo "+strings.Repeat("a", pathsWordMaxBytes+1), false, "longer than 4096 bytes")
	wantCommand(t, d, strings.Repeat("a", pathsWordMaxBytes+1), "ls other", false, "longer than 4096 bytes")
	wantCommand(t, d, ".", "echo "+strings.Repeat("a=", pathsWordMaxSeparators), true, "")
	wantCommand(t, d, ".", "echo "+strings.Repeat("a=", pathsWordMaxSeparators+1), false, "holds more than 31")
	wantCommand(t, d, ".", "echo "+strings.Repeat("@", pathsWordMaxSeparators+1), false, "holds more than 31")
	deep := func(n int) string { return strings.TrimSuffix(strings.Repeat("d/", n), "/") }
	wantCommand(t, d, ".", "ls "+deep(pathsMaxSegments), true, "")
	wantCommand(t, d, ".", "ls "+deep(pathsMaxSegments+1), false, "more than 64 segments")
	wantCommand(t, d, deep(pathsMaxSegments+1), "ls other", false, "more than 64 segments")
	wantCommand(t, d, "sub", "ls "+deep(pathsMaxSegments), false, "more than 64 segments") // joined to cwd

	// The test budget: 200 globs, so about 1300 one-candidate words fill it.
	globs := make([]string, 200)
	for i := range globs {
		globs[i] = "g" + strconv.Itoa(i) + "/**"
	}
	many := pathsDecider(t, globs, fakeFS{})
	words := func(n int) string {
		w := make([]string, n)
		for i := range w {
			w[i] = "w" + strconv.Itoa(i)
		}
		return "echo " + strings.Join(w, " ")
	}
	wantCommand(t, many, ".", words(100), true, "")
	wantCommand(t, many, ".", words(pathsMaxTests/len(globs)+10), false, "path tests")

	off := newDecider(t, build(nil, broadAllow, nil, ""), fakeFS{}.env())
	wantCommand(t, off, ".", "echo "+strings.Repeat("a", 2*pathsWordMaxBytes), true, "")
	wantCommand(t, off, ".", "echo "+strings.Repeat("a=", 2*pathsWordMaxSeparators), true, "")

	// The reach test is memoised: one call visits at most two states per
	// (pattern position, name position) pair, whatever the name repeats.
	name := strings.Split(deep(pathsMaxSegments), "/")
	pat := strings.Split("**/d/**/d/**/x", "/")
	b := belowMatcher{pat: pat, name: name}
	if !b.below(0, 0, false) {
		t.Error("**/d/**/d/**/x does not reach below d/.../d (through d/.../d/x)")
	}
	if limit := 2 * (len(pat) + 1) * (len(name) + 1); len(b.memo) > limit {
		t.Errorf("the reach test kept %d states, more than %d", len(b.memo), limit)
	}
	if reach, _ := reachesBelow("**/d/**/d/**/x", deep(3)); !reach {
		t.Error("the memoised reach test lost a match")
	}
}

// TestCommandPanicDenies: a PathCheck or a Spellings that panics yields a
// denial with the fixed reason, through the recover in Command.
func TestCommandPanicDenies(t *testing.T) {
	boom := func(string, string) bool { panic("path check") }
	pc := newDecider(t, build(nil, []string{"cat *"}, nil, ""), FileEnv{PathCheck: boom})
	if got := pc.Command(".", []string{"cat", "a"}); got.Allow || got.Reason != "not approved by the approval file: the decision failed" {
		t.Errorf("a panicking PathCheck: %+v", got)
	}
	spell := func(string, string) ([]string, bool) { panic("spellings") }
	sp := newDecider(t, build([]string{"secrets/**"}, []string{"cat *"}, nil, ""), FileEnv{PathCheck: fakePathCheck, Roots: []string{testRoot}, Spellings: spell})
	if got := sp.Command(".", []string{"cat", "a"}); got.Allow || got.Reason != "not approved by the approval file: the decision failed" {
		t.Errorf("a panicking Spellings: %+v", got)
	}
}

// TestCommandCodeRunningFlags: every form of the table in section 2.4 denies
// under an allow entry that would cover it; the stated limits are pinned.
func TestCommandCodeRunningFlags(t *testing.T) {
	allow := []string{"go *", "find *", "git *", "tar *", "rsync *", "sed *", "ls *", "echo *"}
	d := newDecider(t, build(nil, allow, nil, ""), FileEnv{PathCheck: fakePathCheck})
	denies := []string{
		"go test -exec x", "go test --exec=x", "go vet -vettool=x", "go build -toolexec x",
		"find . -ok x", "find . -okdir x", "find . -execdir x", "find . -exec x",
		"git grep -Ocmd x", "git grep --open-files-in-pager=cmd x",
		"git rebase -x cmd", "git rebase -ix cmd", "git rebase --exec cmd",
		"git difftool -x cmd", "git difftool --extcmd=cmd",
		"git bisect run cmd", "git submodule foreach cmd", "git -c k=v log", "git --config-env=k=V log",
		"tar --to-command=cmd -xf a", "tar -I prog -xf a", "tar --use-compress-program=prog -xf a",
		"tar --checkpoint-action=exec=cmd -xf a", "tar Icf a b",
		"rsync -e cmd a b", "rsync -avze cmd a b", "rsync --rsh=cmd a b",
		"go run .", "go generate ./...", "go tool x", "/usr/bin/git rebase -x cmd",
		"GIT rebase -x cmd", "find . --exec-path",
		// After a separator.
		"ls && git rebase -x cmd", "echo hi ; go run .", "ls | find . -ok x", "ls || tar Icf a b",
		// Unique-prefix abbreviations of a long option (review 5, W1).
		"git rebase --exe=cmd", "git rebase --exe cmd", "git difftool --extc=cmd", "git grep --open-files=cmd x",
		"tar --to-comm=cmd -xf a", "tar --use-compress=prog -xf a", "tar --checkpoint-act=exec=cmd -xf a",
		"git fetch --upload=cmd origin", "rsync --rs=cmd a b",
		// Further git forms: the transport programs, a glued -c, config, clone -u.
		"git fetch --upload-pack=cmd origin", "git push --receive-pack=cmd origin", "git ls-remote --upload-pack cmd o",
		"git clone -u cmd url", "git clone -qu cmd url", "git ls-remote -u cmd url",
		"git -ccore.fsmonitor=x status", "git -c core.fsmonitor=x status", "git -c alias.x=!cmd x",
		"git config core.fsmonitor x", "git config --global core.sshCommand x",
		// Further tar forms.
		"tar -F script -cf a b", "tar cFf script a b", "tar --info-script=s -cf a b",
		"tar --new-volume-script=s -cf a b", "tar --rsh-command=c -cf a b", "tar --rmt-command=c -cf a b",
		// go env -w arms later runs.
		"go env -w GOFLAGS=-toolexec=x", "go env --w GOFLAGS=x", "go env -u GOFLAGS",
		// The cost of prefix matching, pinned: these only look like a prefix.
		"ls --check", "ls --config=x", "ls --info", "ls --to",
	}
	for _, line := range denies {
		wantCommand(t, d, ".", line, false, "runs a program")
	}
	for _, line := range []string{
		"tar -xf a", "git rebase -i", "git log", "rsync -av a b", "go version", "find . -name x",
		"git add -u", "git push -u origin x", "go env GOPATH", "git log --stat", "tar -cf a b",
		"ls --", "ls --color=auto", "git log --reverse", "ls -- --x",
	} {
		wantCommand(t, d, ".", line, true, "")
	}
	// The stated limit: sed's e command is script text and is not covered.
	wantCommand(t, d, ".", "sed -e s/a/b/e f", true, "")

	exact := newDecider(t, build(nil, []string{"go test ./..."}, nil, ""), FileEnv{PathCheck: fakePathCheck})
	wantCommand(t, exact, ".", "go test ./...", true, "")
	if got := d.Command(".", []string{"go", "test", "-exec", "x"}); !strings.Contains(got.Reason, `"-exec" runs a program`) {
		t.Errorf("reason = %q", got.Reason)
	}
}

// ── Patches ─────────────────────────────────────────────────────────────────

// patchDecider builds a decider whose file allows one command and the patches
// the body describes.
func patchDecider(t *testing.T, pathsDeny []string, body string, env FileEnv) *FileDecider {
	t.Helper()
	return newDecider(t, build(pathsDeny, []string{"ls"}, nil, body), env)
}

// edit is a patch of one modified file.
func edit(op PatchOp, p string, lines int) PatchDescription {
	return PatchDescription{Files: []PatchFile{{Op: op, Path: p}}, ChangedLines: lines}
}

// TestPatchLevelsAndOperations: ask approves nothing; each level covers the
// operations the interactive level does.
func TestPatchLevelsAndOperations(t *testing.T) {
	rename := PatchDescription{Files: []PatchFile{{Op: PatchRename, Path: "internal/b.go", OldPath: "internal/a.go"}}, ChangedLines: 1}
	for _, level := range []string{"ask", "edits", "files", "all"} {
		d := patchDecider(t, nil, "level = "+strconv.Quote(level)+"\npaths = [\"**\"]", FileEnv{})
		want := map[PatchOp]bool{
			PatchModify: level != "ask",
			PatchCreate: level == "files" || level == "all",
			PatchDelete: level == "all",
		}
		for op, ok := range want {
			if got := d.Patch(edit(op, "internal/a.go", 1)); got.Allow != ok {
				t.Errorf("level %s op %d: Allow = %v (%s), want %v", level, op, got.Allow, got.Reason, ok)
			}
		}
		if got := d.Patch(rename); got.Allow != (level == "all") {
			t.Errorf("level %s rename: Allow = %v (%s)", level, got.Allow, got.Reason)
		}
		if got := d.Patch(edit(PatchModify, "internal/a.go", 1)); got.Allow && got.Reason != "allowed by patches.level "+level {
			t.Errorf("reason = %q", got.Reason)
		}
	}

	// No [patches] table, and level ask, say so.
	none := newDecider(t, build(nil, []string{"ls"}, nil, ""), FileEnv{})
	if got := none.Patch(edit(PatchModify, "a.go", 1)); got.Allow || !strings.Contains(got.Reason, "no [patches] table") {
		t.Errorf("no table: %+v", got)
	}
	ask := patchDecider(t, nil, "level = \"ask\"", FileEnv{})
	if got := ask.Patch(edit(PatchModify, "a.go", 1)); got.Allow || !strings.Contains(got.Reason, `"ask"`) {
		t.Errorf("ask: %+v", got)
	}
}

// TestPatchPathsRequired: patches.paths is never "the whole workspace".
func TestPatchPathsRequired(t *testing.T) {
	hand := &File{hasPatches: true, level: PatchAll, maxLines: 200}
	d := hand.Decider(FileEnv{})
	for _, p := range []string{"a.go", "a/b.go", "internal/x.go"} {
		if got := d.Patch(edit(PatchModify, p, 1)); got.Allow || !strings.Contains(got.Reason, "patches.paths is empty") {
			t.Errorf("%s: %+v", p, got)
		}
	}
	noTable := &File{level: PatchAll, paths: []string{"**"}, maxLines: 200}
	if got := noTable.Decider(FileEnv{}).Patch(edit(PatchModify, "a.go", 1)); got.Allow {
		t.Errorf("a file with no [patches] table approved a patch: %+v", got)
	}

	all := patchDecider(t, nil, "level = \"all\"\npaths = [\"**\"]", FileEnv{})
	for _, p := range []string{"a.go", "a/b.go", "x/y/z/w.txt"} {
		if got := all.Patch(edit(PatchModify, p, 1)); !got.Allow {
			t.Errorf("%s with ** denied: %+v", p, got)
		}
	}
	root := patchDecider(t, nil, "level = \"all\"\npaths = [\"*.go\"]", FileEnv{})
	if got := root.Patch(edit(PatchModify, "a.go", 1)); !got.Allow {
		t.Errorf("*.go denied a root file: %+v", got)
	}
	if got := root.Patch(edit(PatchModify, "a/b.go", 1)); got.Allow {
		t.Errorf("*.go approved a nested file: %+v", got)
	}
	nested := patchDecider(t, nil, "level = \"all\"\npaths = [\"**/*.go\"]", FileEnv{})
	if got := nested.Patch(edit(PatchModify, "a/b.go", 1)); !got.Allow {
		t.Errorf("**/*.go denied a nested file: %+v", got)
	}
}

// TestPatchDeniesWhatInteractiveWouldAsk: where the interactive policy asks, the
// file denies, at every level.
func TestPatchDeniesWhatInteractiveWouldAsk(t *testing.T) {
	d := patchDecider(t, nil, "level = \"all\"\npaths = [\"**\"]\nmax_lines = 200", FileEnv{AskPaths: []string{"docs/locked/**"}})
	nfc, nfd := "caf\u00e9.go", norm.NFD.String("caf\u00e9.go")
	files := func(fs ...PatchFile) PatchDescription { return PatchDescription{Files: fs, ChangedLines: 1} }
	mod := func(p string) PatchFile { return PatchFile{Op: PatchModify, Path: p} }

	for _, p := range []string{
		"Makefile", "go.mod", ".github/x", "scripts/a.sh", "x/Makefile", "docs/locked/a.md",
		".kirsch/x", ".git/x", "a/.git/config", "MAKEFILE",
	} {
		if got := d.Patch(files(mod(p))); got.Allow {
			t.Errorf("%s approved: %+v", p, got)
		}
	}
	rows := map[string]PatchDescription{
		"mode change":           files(PatchFile{Op: PatchModify, Path: "a.go", ModeChange: true}),
		"executable create":     files(PatchFile{Op: PatchCreate, Path: "run.sh", ModeChange: true}),
		"two changes one path":  files(mod("a.go"), mod("a.go")),
		"two by case":           files(mod("A.go"), mod("a.go")),
		"two by NFD":            files(mod(nfc), mod(nfd)),
		"alias shares a path":   files(mod("a.go"), PatchFile{Op: PatchModify, Path: "b.go", Aliases: []string{"a.go"}}),
		"empty file list":       {},
		"unknown operation":     files(PatchFile{Op: PatchOp(9), Path: "a.go"}),
		"one line over the cap": {Files: []PatchFile{mod("a.go")}, ChangedLines: 201},
		"a file with no path":   files(PatchFile{Op: PatchModify}),
		"negative line count":   {Files: []PatchFile{mod("a.go")}, ChangedLines: -1},
		"an absolute path":      files(mod("/etc/passwd")),
		"a dot dot part":        files(mod("a/../b.go")),
	}
	for name, desc := range rows {
		if got := d.Patch(desc); got.Allow || got.Reason == "" {
			t.Errorf("%s approved or has no reason: %+v", name, got)
		}
	}
	if got := d.Patch(PatchDescription{Files: []PatchFile{mod("a.go")}, ChangedLines: 200}); !got.Allow {
		t.Errorf("exactly at the cap denied: %+v", got)
	}
	if got := d.Patch(files(mod("a.go"), mod("b.go"))); !got.Allow {
		t.Errorf("two distinct files denied: %+v", got)
	}
}

// TestPatchPathsDenyTheSpellings: paths_deny denies on the path, a rename's old
// path, an alias, and the case and Unicode-normalisation variants.
func TestPatchPathsDenyTheSpellings(t *testing.T) {
	nfc, nfd := "s\u00e9c", norm.NFD.String("s\u00e9c")
	d := patchDecider(t, []string{"secrets/**", nfc + "/**"}, "level = \"all\"\npaths = [\"**\"]", FileEnv{})
	deny := map[string]PatchFile{
		"the path":         {Op: PatchModify, Path: "secrets/k"},
		"a rename source":  {Op: PatchRename, Path: "docs/k", OldPath: "secrets/k"},
		"a rename target":  {Op: PatchRename, Path: "secrets/k", OldPath: "docs/k"},
		"an alias":         {Op: PatchModify, Path: "docs/link/k", Aliases: []string{"secrets/k"}},
		"a case variant":   {Op: PatchModify, Path: "SECRETS/k"},
		"an NFD variant":   {Op: PatchModify, Path: nfd + "/k"},
		"an NFC spelling":  {Op: PatchModify, Path: nfc + "/k"},
		"an upper NFD":     {Op: PatchModify, Path: strings.ToUpper(nfd) + "/k"},
		"an unclean path":  {Op: PatchModify, Path: "docs/./../x"},
		"a double slash":   {Op: PatchModify, Path: "secrets//k"},
		"a trailing slash": {Op: PatchModify, Path: "secrets/k/"},
	}
	for name, f := range deny {
		got := d.Patch(PatchDescription{Files: []PatchFile{f}, ChangedLines: 1})
		if got.Allow {
			t.Errorf("%s approved: %+v", name, got)
		}
	}
	for _, p := range []string{"docs/k", "a/secrets/k", "secret/k"} {
		if got := d.Patch(edit(PatchModify, p, 1)); !got.Allow {
			t.Errorf("%s denied: %+v", p, got)
		}
	}
	got := d.Patch(edit(PatchModify, "secrets/k", 1))
	if !strings.Contains(got.Reason, `matches paths_deny "secrets/**"`) || !strings.HasPrefix(got.Reason, "denied by the approval file") {
		t.Errorf("reason = %q", got.Reason)
	}
}

// TestPathsDenyNestedForm: globs are matched from the workspace root, and as a
// patch path a glob never denies the folder name itself.
func TestPathsDenyNestedForm(t *testing.T) {
	root := patchDecider(t, []string{"secrets/**"}, "level = \"all\"\npaths = [\"**\"]", FileEnv{})
	nested := patchDecider(t, []string{"**/secrets/**"}, "level = \"all\"\npaths = [\"**\"]", FileEnv{})
	for _, c := range []struct {
		d    *FileDecider
		path string
		deny bool
	}{
		{root, "secrets/k", true},
		{root, "a/secrets/k", false},
		{root, "secrets", false},
		{nested, "secrets/k", true},
		{nested, "a/secrets/k", true},
		{nested, "secrets", false},
		{nested, "a/secrets", false},
	} {
		if got := c.d.Patch(edit(PatchModify, c.path, 1)); got.Allow == c.deny {
			t.Errorf("%s: Allow = %v (%s), want %v", c.path, got.Allow, got.Reason, !c.deny)
		}
	}
}

// TestPatchMultiFile: one failing file denies the whole patch.
func TestPatchMultiFile(t *testing.T) {
	d := patchDecider(t, []string{"secrets/**"}, "level = \"all\"\npaths = [\"internal/**\"]", FileEnv{})
	desc := func(paths ...string) PatchDescription {
		var fs []PatchFile
		for _, p := range paths {
			fs = append(fs, PatchFile{Op: PatchModify, Path: p})
		}
		return PatchDescription{Files: fs, ChangedLines: len(paths)}
	}
	if got := d.Patch(desc("internal/a.go", "internal/b.go")); !got.Allow {
		t.Errorf("two inside files: %+v", got)
	}
	for _, bad := range []string{"cmd/x.go", "secrets/k", "Makefile", "internal/Makefile"} {
		if got := d.Patch(desc("internal/a.go", bad, "internal/b.go")); got.Allow {
			t.Errorf("a patch with %s approved: %+v", bad, got)
		}
	}
}

// TestPatchIgnoresTheConfigsAutoSettings: the decider has no input for the
// config's level, auto paths or cap, so a file's own paths decide.
func TestPatchIgnoresTheConfigsAutoSettings(t *testing.T) {
	typ := reflect.TypeOf(FileEnv{})
	for i := 0; i < typ.NumField(); i++ {
		switch typ.Field(i).Name {
		case "PathCheck", "Roots", "ExtraDeny", "AskPaths", "Spellings":
		default:
			t.Errorf("FileEnv has an unexpected field %s: a setting that approves must not reach the file", typ.Field(i).Name)
		}
	}
	env := FileEnv{AskPaths: []string{"other/**"}}
	d := patchDecider(t, nil, "level = \"edits\"\npaths = [\"internal/**\"]\nmax_lines = 5", env)
	if got := d.Patch(edit(PatchModify, "internal/a.go", 5)); !got.Allow {
		t.Errorf("inside the file's paths: %+v", got)
	}
	if got := d.Patch(edit(PatchModify, "internal/a.go", 6)); got.Allow {
		t.Errorf("over the file's cap: %+v", got)
	}
	if got := d.Patch(edit(PatchModify, "other/a.go", 1)); got.Allow {
		t.Errorf("outside the file's paths: %+v", got)
	}
	held := patchDecider(t, nil, "level = \"all\"\npaths = [\"**\"]", env)
	if got := held.Patch(edit(PatchModify, "other/a.go", 1)); got.Allow {
		t.Errorf("a config ask path approved: %+v", got)
	}
}

// TestAnswerHasNoSessionAndZeroIsDenial: the answer type has no session or ask
// value, the zero value denies, and a nil or empty decider denies everything.
func TestAnswerHasNoSessionAndZeroIsDenial(t *testing.T) {
	if (FileAnswer{}).Allow {
		t.Error("the zero FileAnswer allows")
	}
	typ := reflect.TypeOf(FileAnswer{})
	if typ.NumField() != 2 || typ.Field(0).Type.Kind() != reflect.Bool || typ.Field(1).Type.Kind() != reflect.String {
		t.Errorf("FileAnswer is not {Allow bool; Reason string}: %v", typ)
	}
	var nilDecider *FileDecider
	for _, d := range []*FileDecider{nilDecider, {}, (*File)(nil).Decider(FileEnv{}), (&File{}).Decider(FileEnv{})} {
		if got := d.Command(".", []string{"ls"}); got.Allow || got.Reason == "" {
			t.Errorf("Command: %+v", got)
		}
		if got := d.Patch(edit(PatchModify, "a.go", 1)); got.Allow || got.Reason == "" {
			t.Errorf("Patch: %+v", got)
		}
	}
}

// TestFileDeciderIsImmutable: the decider does not change the file, and two
// deciders over one file do not share state.
func TestFileDeciderIsImmutable(t *testing.T) {
	f := mustParse(t, exampleFile)
	before := f.Summary()
	a := f.Decider(FileEnv{PathCheck: fakePathCheck})
	b := f.Decider(FileEnv{PathCheck: fakePathCheck, ExtraDeny: mustDeny(t, "git status")})
	wantCommand(t, a, ".", "git status", true, "")
	wantCommand(t, b, ".", "git status", false, "deny entry")
	wantCommand(t, a, ".", "git status", true, "")
	if f.Summary() != before {
		t.Error("the file changed")
	}
}

// mustDeny parses deny entries and fails the test on a refusal.
func mustDeny(t *testing.T, entries ...string) []DenyEntry {
	t.Helper()
	out, refused := ParseDeny(entries)
	if len(refused) != 0 {
		t.Fatalf("ParseDeny: %v", refused)
	}
	return out
}

// ── Fuzzing ─────────────────────────────────────────────────────────────────

// FuzzParseFile: no panic for any input; an accepted file approves something, its
// summary is within the limits, and no error line holds a control character. The
// seed corpus runs under go test.
func FuzzParseFile(f *testing.F) {
	for _, s := range []string{
		exampleFile, "", "# c\n", "[commands]\nallow = [\"ls\"]\n", "[patches]\nlevel = \"all\"\npaths = [\"**\"]\n",
		"paths_deny = [\"a\"]\n", "allow = 1", "[patches]\nlevel = 1", "max_lines = 1e400", "[[x]]\n[x]",
		"a = \"\\u0000\"", "[commands]\nallow = [\"ls\\u0085\"]", "\xff\xfe", "[patches\n", "paths_deny = [\"" + strings.Repeat("**/", 5) + "x\"]",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		file, err := ParseFile(data)
		if err != nil {
			if file != nil {
				t.Fatalf("an error and a File: %v", err)
			}
			if strings.ContainsFunc(err.Error(), unicode.IsControl) {
				t.Fatalf("error holds a control character: %q", err)
			}
			return
		}
		s := file.Summary()
		if s.Allow == 0 && s.PatchLevel == PatchAsk {
			t.Fatalf("an accepted file approves nothing: %+v", s)
		}
		if s.MaxLines < FileMaxLinesMin || s.MaxLines > FileMaxLinesMax || s.Allow > FileMaxEntries || s.Deny > FileMaxEntries {
			t.Fatalf("summary out of range: %+v", s)
		}
		if s.PatchLevel > PatchAsk && s.PatchPaths == 0 {
			t.Fatalf("a level above ask with no paths: %+v", s)
		}
		d := file.Decider(fakeFS{}.env())
		_ = d.decideCommand(".", []string{"ls", "secrets"})
		_ = d.decidePatch(edit(PatchModify, "a.go", 1))
	})
}

// FuzzCommand: no panic for any argv and working folder, and a command that a
// deny entry matches is never approved (checked against the independent
// reference refDenyMatch). The seed corpus runs under go test.
func FuzzCommand(f *testing.F) {
	deny := []string{"git push *", "rm *", "sudo *"}
	text := build([]string{"secrets/**", "**/*.pem"}, []string{"git *", "ls *", "cat *", "echo *", "go test *"}, deny, "level = \"all\"\npaths = [\"**\"]")
	file, err := ParseFile([]byte(text))
	if err != nil {
		f.Fatalf("setup: %v", err)
	}
	d := file.Decider(fakeFS{links: map[string]string{"alias": "secrets"}}.env())
	for _, s := range [][2]string{
		{"git\x00push\x00origin", "."},
		{"git\x00status", "."},
		{"ls\x00secrets", "."},
		{"cat\x00a/../b", "."},
		{"ls\x00&&\x00git\x00push", "."},
		{"echo\x00$(x)", "."},
		{"cat\x00--out=secrets/x", "a"},
		{"ls\x00", "."},
		{"ls\x00-la", "secrets"},
		{"sudo\x00ls", "."},
		{"git\x00-c\x00k=v\x00log", "."},
		{"", ""},
		{"cat\x00alias/k", ".."},
		{"ls\x00/work/proj", "."},
		{"ls\x00\xff", "\x00"},
		{"cat\x00if=/WORK/PROJ/WS/secrets/key", "."},
		{"cat\x00@/System/Volumes/Data/work/proj/ws", "sub"},
		{"git\x00rebase\x00--exe=x", "."},
		{"ls\x00" + strings.Repeat("a=", 40), "."},
	} {
		f.Add(s[0], s[1])
	}
	f.Fuzz(func(t *testing.T, argvText, cwd string) {
		argv := strings.Split(argvText, "\x00")
		got := d.decideCommand(cwd, argv)
		if got.Reason == "" {
			t.Fatalf("empty reason for %q", argv)
		}
		if strings.ContainsFunc(got.Reason, unicode.IsControl) {
			t.Fatalf("reason holds a control character: %q", got.Reason)
		}
		if !got.Allow {
			return
		}
		for _, entry := range deny {
			if refDenyMatch(entry, argv) {
				t.Fatalf("approved %q although the deny entry %q matches", argv, entry)
			}
		}
		for _, w := range argv {
			if w == "" {
				t.Fatalf("approved %q with an empty element", argv)
			}
		}
	})
}
