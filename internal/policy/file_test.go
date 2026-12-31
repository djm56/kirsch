package policy

import (
	"path"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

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

// wantArgv is wantCommand for an argv given as it is, for a word that holds a
// space, a tab or a newline and so cannot be written as a split line.
func wantArgv(t *testing.T, d *FileDecider, cwd string, argv []string, allow bool, reasonPart string) {
	t.Helper()
	got := d.Command(cwd, argv)
	if got.Allow != allow {
		t.Errorf("cwd %q %q: Allow = %v (%s), want %v", cwd, argv, got.Allow, got.Reason, allow)
		return
	}
	if got.Reason == "" {
		t.Errorf("cwd %q %q: empty reason", cwd, argv)
	}
	if !allow && !strings.Contains(got.Reason, reasonPart) {
		t.Errorf("cwd %q %q: reason %q lacks %q", cwd, argv, got.Reason, reasonPart)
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
		{"unknown top key allow", []byte(`allow = ["ls"]`), "unknown key at the top level"},
		// m8-d9 step 4b: commit is a known key now. Alone it is refused as approving
		// nothing, with a bad value as a bad value, and the misspelling comit (the
		// control that the key check still works) is unknown.
		{"commit alone approves nothing", []byte(`commit = "allow"`), "approves nothing"},
		{"commit with a bad value", []byte("commit = \"deny\"\n[commands]\nallow = [\"ls\"]\n"), "commit: must be the string"},
		{"unknown top key comit", []byte(`comit = "allow"`), "unknown key at the top level"},
		{"unknown top key version", []byte(`version = 1`), "unknown key at the top level"},
		{"unknown key under patches", []byte("[patches]\n" + okPatches + "foo = 1\n"), "unknown key in [patches]"},
		{"unknown key under commands", []byte("[commands]\nallow = [\"ls\"]\nbar = 1\n"), "unknown key in [commands]"},
		{"Level in the wrong case", []byte("[patches]\nLevel = \"all\"\n"), "unknown key in [patches]"},
		{"PATCHES in the wrong case", []byte("[PATCHES]\n" + okPatches), "unknown key at the top level"},
		{"date value as an unknown key", []byte("when = 1979-05-27T07:32:00Z\n"), "unknown key at the top level"},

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

	// An unknown key is text of the file: the error names the table and a
	// fixed reason, never the key (review 5-s, S3).
	for _, c := range []struct{ data, key, want string }{
		{"token_ghp_0123456789 = 1\n[commands]\nallow = [\"ls\"]\n", "token_ghp_0123456789", "unknown key at the top level"},
		{"[patches]\n" + okPatches + "hunter2_password = 1\n", "hunter2_password", "unknown key in [patches]"},
		{"[commands]\nallow = [\"ls\"]\n\"keys/deploy_key\" = 1\n", "keys/deploy_key", "unknown key in [commands]"},
	} {
		_, err := ParseFile([]byte(c.data))
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), c.key) {
			t.Errorf("unknown key %q: error %v, want %q without the key", c.key, err, c.want)
		}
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
		"cat " + testRoot + "/./secrets/key", "cat " + testCanon + "/SECRETS/key",
	} {
		wantCommand(t, d, ".", line, false, "matches paths_deny")
	}
	// A root in another case is not placed: it is denied as such (U20).
	wantCommand(t, d, ".", "cat /WORK/PROJ/WS/secrets/key", false, "another spelling of the workspace")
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
		"tool -Csecrets", "curl -d @secrets/key",
		"curl --data=@secrets/key", "git show HEAD:secrets/key", "git show :secrets/key",
		"dd if=secrets/key", "tool --out=secrets/x", "tool --list=a,secrets/key",
	}
	d := pathsDecider(t, []string{"secrets/**"}, fakeFS{})
	for _, line := range cmds {
		wantCommand(t, d, ".", line, false, "matches paths_deny")
		wantCommand(t, d, ".", strings.ReplaceAll(line, "secrets", "SECRETS"), false, "matches paths_deny")
	}
	// A single-dash word holding a "/" also yields the text from its first "/"
	// (the cluster rule), which is absolute and lies outside the workspace, so
	// that denial comes first; the stripped part is still a candidate.
	for _, line := range []string{"tool -fsecrets/key", "tool -osecrets/x"} {
		wantCommand(t, d, ".", line, false, "outside the workspace")
		w := strings.Fields(line)[1]
		if !slices.Contains(wordParts(w), w[2:]) {
			t.Errorf("wordParts(%q) = %q, lacks the stripped part", w, wordParts(w))
		}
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
		// W1 of review 5-s2: a ".." glued after more than one flag letter is a
		// folder above the workspace that no part yields on its own.
		"tar -cvC.. -f o.tgz ws/secrets", "tar -xC../x", "tool --dir=a/../..",
		"tool -cvC..", "tool -Wl,-L..,-lz", "tool -x...", "git log HEAD~5..",
	} {
		wantCommand(t, d, ".", line, false, `".." part`)
	}
	// A raw working folder handed straight to the decider. Through run_command
	// the folder arrives cleaned, as `.`, so this is not an end-to-end claim.
	for _, cwd := range []string{"a/..", "..", "../x", "a/../b"} {
		wantCommand(t, d, cwd, "ls other", false, `".." part`)
	}
	// S1 of review 5-s2: each of the four separators ends a piece, so a ".."
	// before it is a piece of its own.
	for _, line := range []string{"tool -C..:x", "tool -x..=y", "tool -x..@y", "tool -x..,y"} {
		wantCommand(t, d, ".", line, false, `".." part`)
	}
	// W1 of review 5-s2: a ".." followed by any other byte ends its piece too. A
	// space, a tab, a newline, ";", "|", "+", "&" and ")" are the bytes the
	// review named, none a cut before; each is a word a program may split.
	for _, argv := range [][]string{
		{"go", "build", "-ldflags=-s -L.. -lz"},
		{"make", "VPATH=.. src"},
		{"cmake", "-DCMAKE_PREFIX_PATH=..;x"},
		{"tool", "+cd ..|w ws/secrets/k"},
		{"tool", "a..\tb"},
		{"tool", "a..\nb"},
		{"tool", "a..;b"},
		{"tool", "a..|b"},
		{"tool", "a..+b"},
		{"tool", "a..&b"},
		{"tool", "a..)b"},
		{"tool", "(a..)"},
		{"tool", "a..\"b"},
		{"tool", "a..'b"},
		{"tool", "a..$b"},
		{"tool", "a..\\b"},
		{"tool", "a..\xc3\xa9"}, // a byte of 0x80 or more cuts as well
	} {
		wantArgv(t, d, ".", argv, false, `".." part`)
	}
	// The review's own first example also holds `-extld`, which the code-running
	// list denies first, so its reason is that one; the line above it is the same
	// shape with the `..` rule as the only denial.
	wantArgv(t, d, ".", []string{"go", "build", "-ldflags=-extldflags -L.. -lz"}, false, "runs a program")
	// A ".." with piece bytes after it in the same piece, and a piece of dots
	// alone, is not a folder above.
	for _, line := range []string{"go test ...", "go test ./...", "echo ...", "git log HEAD~5..HEAD", "echo a..b", "cat a..b/c", "echo -a..b", "ls ....", "echo a.._b", "echo a..-b", "echo a..~b"} {
		wantCommand(t, d, ".", line, true, "")
	}
	// The piece rule is pinned from both sides: the same piece bytes that stay
	// inside a piece approve, and the one cut each separator makes denies.
	for _, b := range "abzAZ09._~-" {
		wantCommand(t, d, ".", "echo a.."+string(b)+"z", true, "")
	}

	// With no paths_deny entry this rule does not apply.
	plain := newDecider(t, build(nil, []string{"ls ..", "cat a/../b"}, nil, ""), fs.env())
	wantCommand(t, plain, ".", "ls ..", true, "")
	wantCommand(t, plain, ".", "cat a/../b", true, "")
	wantCommand(t, plain, "a/..", "cat a/../b", true, "")
}

// TestCommandPathsDenyPercentAndFileURL (W2 of review 5-s2): while paths_deny is
// set, a word that holds a percent escape and a part that starts with "file:"
// are denied, because a URL reader decodes the first and opens the second:
// `curl file:///work/proj/ws/%73ecrets/key` reaches `secrets/key` with no glob
// matching the text, and `%2e%2e` reaches the parent folder.
func TestCommandPathsDenyPercentAndFileURL(t *testing.T) {
	d := pathsDecider(t, []string{"secrets/**"}, fakeFS{})
	for _, line := range []string{
		"curl file:///work/proj/ws/%73ecrets/key",
		"curl file:///work/proj/ws/docs/%2e%2e/%73ecrets/key",
		"curl file:///real/proj/ws/%2E%2E/x",
		"curl %73ecrets/key", "echo %2e", "echo %2E", "echo a%41", "echo %00", "echo %ff", "echo %Fa",
		"echo 100%25", "echo x%61y",
	} {
		wantCommand(t, d, ".", line, false, "percent-encoded")
	}
	for _, line := range []string{
		"curl file:///work/proj/ws/docs/a", "curl FILE:///work/proj/ws/docs/a", "curl File:x", "echo file:",
		"tool --url=file:///work/proj/ws/docs/a", "tool -ofile:x", "tool x:file:y", "tool @file:x",
		"tool a,file:x", "tool --url=FILE:x",
	} {
		wantCommand(t, d, ".", line, false, `"file:" URL`)
	}
	// What is not a percent escape or a file: part still approves: a "%" with
	// fewer than two hex digits after it, a non-hex digit among them, and "file"
	// without the colon or not at the start of a part.
	for _, line := range []string{
		"echo 100%", "echo %", "echo %1", "echo %z1", "echo %1z", "echo %%", "echo %g1", "echo 5%x",
		"git log --format=%H", "echo file", "echo xfile:y", "echo profile:y", "echo fil:e", "echo filex:",
	} {
		wantCommand(t, d, ".", line, true, "")
	}
	// The cost, pinned: a git placeholder of two hex letters is a percent escape.
	wantCommand(t, d, ".", "git log --format=%ad", false, "percent-encoded")
	wantCommand(t, d, ".", "git log --format=%ae", false, "percent-encoded")
	// The rule is for words only: a working folder is a path read from the disk
	// as written, and no program decodes it.
	wantCommand(t, d, "a%73b", "echo x", true, "")
	// With no paths_deny entry neither rule applies.
	plain := newDecider(t, build(nil, []string{"curl *", "echo *"}, nil, ""), fakeFS{}.env())
	for _, line := range []string{"curl %73ecrets/key", "curl file:///x", "echo %2e"} {
		wantCommand(t, plain, ".", line, true, "")
	}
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
	wantCommand(t, d, ".", "cat "+testCanon+"/alias/key", false, "matches paths_deny")
	wantCommand(t, d, ".", "cat /WORK/proj/WS/alias/key", false, "another spelling of the workspace")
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
		"tool -C/", "tar -cC/work/proj -f o.tgz ws",
	}
	for _, globs := range [][]string{{"secrets/**"}, {"**/*.pem"}, {"**/secrets/**"}} {
		for _, line := range ancestors {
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
		d := newDecider(t, build(nil, []string{line}, nil, ""), fakeFS{}.env())
		wantCommand(t, d, ".", line, true, "")
	}
}

// TestCommandPathsDenyAbsoluteSpellings (C1 of reviews 5 and 5-s): an absolute
// word or part is placed only under a root whose text it repeats byte for byte
// (after filepath.Clean); a root in another case or normalisation, a folder
// above a root and any other absolute path are denied. Each row runs under an
// allow entry that covers it, so only the file's own guard can deny.
func TestCommandPathsDenyAbsoluteSpellings(t *testing.T) {
	d := pathsDecider(t, []string{"secrets/**"}, fakeFS{})

	// Under a root as written, after Clean: placed, then matched. The rest of
	// the word keeps its case and is matched as written and keyed.
	for _, line := range []string{
		"cat /work//proj/./ws/SECRETS/key", "cat /work/proj/ws/secrets/", "cat //work/proj/ws/secrets/key",
		"dd if=/real/proj/ws/Secrets/key", "curl -d @/real/proj/ws/secrets/key", "tool -C/work/proj/ws/secrets",
		// The root itself is the root `.` (test 3).
		"tool -C/work/proj/ws", "dd if=/work/proj/ws/", "curl -d @/real/proj/ws",
	} {
		wantCommand(t, d, ".", line, false, "matches paths_deny")
	}
	// A root in another case: on a case-sensitive volume that is a sibling
	// folder, so it is denied, never placed, whatever follows it.
	for _, line := range []string{
		"dd if=/WORK/PROJ/WS/secrets/key", "curl -d @/Work/proj/ws/secrets/key", "tool -f/Work/proj/ws/secrets/key",
		"dd if=/REAL/proj/ws/secrets/key", "curl -d @/Real/Proj/Ws/secrets/key", "tool -C/WORK/PROJ/WS/secrets",
		"tool -C/WORK/PROJ/WS", "dd if=/Work/Proj/Ws/", "curl -d @/real/PROJ/ws",
		"dd if=/WORK/PROJ/WS/docs/a.md", "tool -f/Real/proj/ws/docs/x", "cat /work/proj/WS",
	} {
		wantCommand(t, d, ".", line, false, "another spelling of the workspace")
	}
	lit := newDecider(t, build([]string{"secrets/**"}, []string{"cat /WORK/PROJ/WS/docs/a.md"}, nil, ""), fakeFS{}.env())
	wantCommand(t, lit, ".", "cat /WORK/PROJ/WS/docs/a.md", false, "another spelling of the workspace")

	// A folder above a root, compared keyed: denied in any spelling.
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
	// Inside the workspace as written and outside every glob: approved. A whole
	// absolute word needs a literal entry, since the wildcard path check refuses
	// absolute words.
	for _, line := range []string{"dd if=/work/proj/ws/docs/a.md", "dd if=/real/proj/ws/docs/x", "tool -f/real/proj/ws/docs/x"} {
		wantCommand(t, d, ".", line, true, "")
	}
	litExact := newDecider(t, build([]string{"secrets/**"}, []string{"cat /work/proj/ws/docs/a.md"}, nil, ""), fakeFS{}.env())
	wantCommand(t, litExact, ".", "cat /work/proj/ws/docs/a.md", true, "")

	// An accented root: only the spelling the root was given in is placed. NFD,
	// and NFD in upper case, are other spellings and are denied.
	nfcRoot, nfdRoot := "/work/caf\u00e9/ws", norm.NFD.String("/work/caf\u00e9/ws")
	if nfcRoot == nfdRoot {
		t.Fatal("setup: NFC and NFD are equal")
	}
	acc := newDecider(t, build([]string{"secrets/**"}, broadAllow, nil, ""), FileEnv{
		PathCheck: fakePathCheck, Roots: []string{nfcRoot}, Spellings: fakeFS{}.spellings,
	})
	for _, line := range []string{"dd if=" + nfcRoot + "/secrets/key", "tool -C" + nfcRoot} {
		wantCommand(t, acc, ".", line, false, "matches paths_deny")
	}
	for _, line := range []string{
		"dd if=" + nfdRoot + "/secrets/key", "curl -d @" + strings.ToUpper(nfdRoot) + "/secrets/key",
		"tool -f" + nfdRoot + "/secrets/key", "tool -C" + nfdRoot, "dd if=" + nfdRoot + "/docs/a",
	} {
		wantCommand(t, acc, ".", line, false, "another spelling of the workspace")
	}
	for _, line := range []string{
		"dd if=" + norm.NFD.String("/work/caf\u00e9"), "curl -d @" + strings.ToUpper(norm.NFD.String("/work/caf\u00e9")),
		"tool -C" + norm.NFD.String("/WORK/CAF\u00c9"),
	} {
		wantCommand(t, acc, ".", line, false, "folder above the workspace")
	}
	wantCommand(t, acc, ".", "dd if="+nfcRoot+"/docs/a", true, "")

	// Two roots that differ: a word repeating either one's text is placed, even
	// when it is another spelling of the other.
	two := newDecider(t, build([]string{"secrets/**"}, broadAllow, nil, ""), FileEnv{
		PathCheck: fakePathCheck, Roots: []string{"/a/ws", "/A/ws"}, Spellings: fakeFS{}.spellings,
	})
	wantCommand(t, two, ".", "dd if=/A/ws/docs/x", true, "")
	wantCommand(t, two, ".", "dd if=/A/ws/secrets/x", false, "matches paths_deny")
	wantCommand(t, two, ".", "dd if=/a/WS/docs/x", false, "another spelling of the workspace")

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
	wantCommand(t, sd, "sub", "cat "+testRoot+"/alias/key", false, "matches paths_deny")
	if !slices.Contains(asked, "|alias/key") {
		t.Errorf("Spellings was not asked for the placed remainder from the root: %q", asked)
	}
	asked = nil
	wantCommand(t, sd, ".", "cat /WORK/PROJ/WS/alias/key", false, "another spelling of the workspace")
	if slices.ContainsFunc(asked, func(s string) bool { return strings.Contains(s, "alias") }) {
		t.Errorf("Spellings was asked about a word that is another spelling of the root: %q", asked)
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

// TestCommandPathsDenyCaseSiblingChain (C1 of review 5-s): on a case-sensitive
// volume /work/proj/WS is a sibling of the workspace /work/proj/ws that the
// agent can create and fill with a link back into it. Every step of the
// reviewer's chain is denied, so no step reaches the next, for a rootless glob
// and for a glob with a folder root.
func TestCommandPathsDenyCaseSiblingChain(t *testing.T) {
	chain := []string{
		"curl --create-dirs -o/work/proj/WS/z/f file:///work/proj/ws/README.md",
		"ln -s /work/proj/ws --target-directory=/work/proj/WS/z",
		"dd if=/work/proj/WS/z/ws/a/secrets/k",
		"dd if=/work/proj/WS/z/l/keys/k",
	}
	env := FileEnv{PathCheck: fakePathCheck, Roots: []string{testRoot}, Spellings: fakeFS{}.spellings}
	for _, globs := range [][]string{{"*/secrets/**"}, {"secrets/**"}} {
		d := newDecider(t, build(globs, []string{"curl *", "ln *", "dd *"}, nil, ""), env)
		for _, line := range chain {
			// Under secrets/** the ln step's earlier word, the root itself,
			// is denied first by test 3; the sibling is denied either way.
			want := "another spelling of the workspace"
			if globs[0] == "secrets/**" && strings.HasPrefix(line, "ln ") {
				want = "matches paths_deny"
			}
			wantCommand(t, d, ".", line, false, want)
		}
		// The same commands with the root as written are decided on the real
		// workspace path.
		wantCommand(t, d, ".", "dd if="+testRoot+"/docs/a", true, "")
	}
	rootless := newDecider(t, build([]string{"*/secrets/**"}, []string{"dd *"}, nil, ""), env)
	wantCommand(t, rootless, ".", "dd if="+testRoot+"/a/secrets/k", false, "matches paths_deny")
}

// TestCommandPathsDenyGluedAbsolute (W2 of review 5-s): an absolute path glued
// into a short-option cluster, or after a ",", is a part of its own, so it is
// placed or denied like any other absolute part.
func TestCommandPathsDenyGluedAbsolute(t *testing.T) {
	d := pathsDecider(t, []string{"secrets/**"}, fakeFS{})
	for _, c := range []struct{ line, want string }{
		{"tar -cC/work/proj -f o.tgz ws", "folder above the workspace"},
		{"tar -xOf/abs/x.tar", "outside the workspace"},
		{"grep -rf/abs/key x", "outside the workspace"},
		{"tool -Wl,/abs/lib", "outside the workspace"},
		{"tool -Wl,-rpath,/abs/lib", "outside the workspace"},
		{"tool --list=a,/abs/x", "outside the workspace"},
		{"tar -cC/WORK/PROJ/WS -f o.tgz secrets", "another spelling of the workspace"},
		{"tar -cC" + testRoot + "/secrets -f o.tgz k", "matches paths_deny"},
		{"grep -rf" + testRoot + "/secrets/key x", "matches paths_deny"},
		{"tool -Wl," + testRoot, "matches paths_deny"},
		// The cost: a single-dash word holding a relative path with a "/".
		{"tool -Iinclude/sub", "outside the workspace"},
		{"go test -run=TestA/b", "outside the workspace"},
	} {
		wantCommand(t, d, ".", c.line, false, c.want)
	}
	for _, line := range []string{"tar -cC" + testRoot + "/docs -f o.tgz k", "tool -Wl," + testRoot + "/docs", "tool -Iinclude", "go test -run TestA/b"} {
		wantCommand(t, d, ".", line, true, "")
	}
	// With no absolute root, the glued part is denied as every absolute part is.
	noRoot := newDecider(t, build([]string{"secrets/**"}, broadAllow, nil, ""), FileEnv{PathCheck: fakePathCheck, Spellings: fakeFS{}.spellings})
	for _, line := range []string{"tar -cC/work/proj -f o.tgz ws", "tool -Wl,/abs", "grep -rf/abs/key x"} {
		wantCommand(t, noRoot, ".", line, false, "no workspace root is known")
	}
	// With no paths_deny entry none of this applies.
	off := newDecider(t, build(nil, broadAllow, nil, ""), fakeFS{}.env())
	wantCommand(t, off, ".", "tar -cC/work/proj -f o.tgz ws", true, "")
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

	// Both matchers are memoised and linear: one call visits a bounded number of
	// states per (pattern position, name position) cell, however many `**` the
	// pattern holds and whatever the name repeats.
	name := strings.Split(deep(pathsMaxSegments)+"/z", "/")
	pat := strings.Split("**/d/**/d/**/x", "/")
	cells := (len(pat) + 1) * (len(name) + 1)
	b := newBelowMatcher(pat, name)
	if b.below(0, 0, false) {
		t.Error("**/d/**/d/**/x reaches below d/.../d/z")
	}
	if limit := 4*cells + 1; b.calls > limit {
		t.Errorf("the reach test made %d calls, more than %d", b.calls, limit)
	}
	if reach, _ := reachesBelow("**/d/**/d/**/x", deep(3)); !reach {
		t.Error("the memoised reach test lost a match")
	}
	m := newSegMatcher(pat, name)
	if m.match(0, 0) {
		t.Error("**/d/**/d/**/x matches d/.../d/z")
	}
	if limit := 2*cells + 1; m.calls > limit {
		t.Errorf("globMatch made %d calls, more than %d", m.calls, limit)
	}

	// The cell budget: 200 globs of 128 segments make one 64-segment candidate
	// cost 200×129×65 cells, so two such words fit under pathsMaxCells and a
	// third is refused before any glob is tried on it.
	long := make([]string, 200)
	for i := range long {
		long[i] = strings.Repeat("q/", 127) + "g" + strconv.Itoa(i%10)
	}
	heavy := newDecider(t, build(long, broadAllow, nil, ""), fakeFS{}.env())
	per := heavy.globCells * (pathsMaxSegments + 1)
	if 2*per > pathsMaxCells || 3*per <= pathsMaxCells {
		t.Fatalf("setup: %d cells a word do not put the limit between two and three words", per)
	}
	dw := deep(pathsMaxSegments)
	wantCommand(t, heavy, ".", "ls "+dw+" "+dw, true, "")
	wantCommand(t, heavy, ".", "ls "+dw+" "+dw+" "+dw, false, "cells, which paths_deny does not do")

	// The byte budget: 200 one-segment globs of 250 bytes against words of
	// 4095 bytes cost about 2×10^8 match bytes a word, so five fit and the
	// sixth is refused.
	starSeg := strings.Repeat("*a", 124) + "*"
	wide := make([]string, 200)
	for i := range wide {
		wide[i] = starSeg + "b" + strconv.Itoa(i%10)
	}
	wd := newDecider(t, build(wide, broadAllow, nil, ""), fakeFS{}.env())
	ww := strings.Repeat("a", pathsWordMaxBytes-1)
	perWord := wd.globBytes * int64(len(ww)+1)
	if 5*perWord+5*wd.globBytes > pathsMaxMatchBytes || 6*perWord <= pathsMaxMatchBytes {
		t.Fatalf("setup: %d match bytes a word do not put the limit between five and six words", perWord)
	}
	wantCommand(t, wd, ".", "ls"+strings.Repeat(" "+ww, 5), true, "")
	wantCommand(t, wd, ".", "ls"+strings.Repeat(" "+ww, 6), false, "bytes, which paths_deny does not do")
}

// TestGlobMatchAgreesWithMatchGlob: the memoised matcher of paths_deny answers
// exactly as the interactive matcher does, over every pattern and name built
// from a small alphabet, and the rewritten reach test answers exactly as the
// earlier recursion did (refReach).
func TestGlobMatchAgreesWithMatchGlob(t *testing.T) {
	patSegs := []string{"**", "a", "*", "?", "a*", "[ab]", "b"}
	nameSegs := []string{"a", "b", "ab", "x"}
	var pats [][]string
	var grow func(cur []string)
	grow = func(cur []string) {
		if len(cur) > 0 {
			pats = append(pats, slices.Clone(cur))
		}
		if len(cur) == 4 {
			return
		}
		for _, s := range patSegs {
			grow(append(cur, s))
		}
	}
	grow(nil)
	var names [][]string
	var growName func(cur []string)
	growName = func(cur []string) {
		if len(cur) > 0 {
			names = append(names, slices.Clone(cur))
		}
		if len(cur) == 4 {
			return
		}
		for _, s := range nameSegs {
			growName(append(cur, s))
		}
	}
	growName(nil)
	checked := 0
	for _, p := range pats {
		pattern := strings.Join(p, "/")
		if validateGlob(pattern) != "" {
			continue
		}
		for _, n := range names {
			name := strings.Join(n, "/")
			want, _ := matchGlob(pattern, name)
			if got := globMatch(p, n); got != want {
				t.Fatalf("globMatch(%q, %q) = %v, matchGlob says %v", pattern, name, got, want)
			}
			if got, want := reachSegments(p, n), refReach(p, n, 0, 0, false); got != want {
				t.Fatalf("reachSegments(%q, %q) = %v, the earlier recursion says %v", pattern, name, got, want)
			}
			checked++
		}
	}
	if checked < 100000 {
		t.Fatalf("only %d pairs checked", checked)
	}
}

// refReach is the reach test as written before it was memoised: the loop over
// every split at a `**`, kept here as the reference the memoised one must
// agree with.
func refReach(pat, name []string, p, n int, anchored bool) bool {
	if n == len(name) {
		return anchored && p < len(pat)
	}
	if p == len(pat) {
		return false
	}
	if pat[p] == "**" {
		for i := n; i < len(name); i++ {
			if refReach(pat, name, p+1, i, anchored) {
				return true
			}
		}
		return false
	}
	ok, err := path.Match(pat[p], name[n])
	if err != nil {
		return true
	}
	return ok && refReach(pat, name, p+1, n+1, anchored || strings.Trim(pat[p], "*") != "")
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
		// go env -w arms later runs, in every spelling the flag package reads
		// (review 5-s, W1).
		"go env -w GOFLAGS=-toolexec=x", "go env --w GOFLAGS=x", "go env -u GOFLAGS",
		"go env -w=true GOFLAGS=-toolexec=./x", "go env -u=true GOFLAGS", "go env --w=1 GOFLAGS=x", "go env --u=t GOFLAGS",
		// The linker's program flags, alone and inside -ldflags (review 5-s, W1).
		"go build -ldflags=-extld=./x", "go build -ldflags=-extar=./x", "go build -ldflags -extld=./x",
		"go build -ldflags=all=-extld=./x", "go test -ldflags=-extldflags=-fuse-ld=./x ./...",
		"go build -extld=./x", "ls -extar x",
		// git filter-branch filters, send-email, instaweb; rsync --rsync-path
		// (review 5-s, S4).
		"git filter-branch --tree-filter cmd", "git filter-branch --index-filter=cmd", "git filter-branch --msg-filter cmd",
		"git filter-branch --env-filter cmd", "git filter-branch --commit-filter cmd", "git filter-branch --parent-filter cmd",
		"git filter-branch --tag-name-filter cmd", "git filter-branch --setup cmd", "git filter-branch --tree cmd",
		"git send-email --smtp-server=./x p.patch", "git instaweb --httpd=./x", "git instaweb -d ./x", "git instaweb -b ./x",
		"git instaweb --browser=./x", "rsync --rsync-path=./x a b", "rsync --rsync=./x a b",
		// The cost of prefix matching, pinned: these only look like a prefix.
		"ls --check", "ls --config=x", "ls --info", "ls --to", "git apply --index", "ls --env",
	}
	for _, line := range denies {
		wantCommand(t, d, ".", line, false, "runs a program")
	}
	for _, line := range []string{
		"tar -xf a", "git rebase -i", "git log", "rsync -av a b", "go version", "find . -name x",
		"git add -u", "git push -u origin x", "go env GOPATH", "git log --stat", "tar -cf a b",
		"ls --", "ls --color=auto", "git log --reverse", "ls -- --x",
		"go env -json", "go env GOFLAGS", "go build -ldflags=-s ./...", "git filter-branch --subdirectory-filter d",
		"git send-email p.patch", "rsync --delete a b",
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

// ── Benchmarks ──────────────────────────────────────────────────────────────

// fillBudget builds a decider over globs and one command `ls word word ...`
// with as many copies of word as the paths_deny budget allows (pathsMaxTests,
// pathsMaxCells and pathsMaxMatchBytes, whichever is reached first), and
// checks that the command is approved, so that every test of it runs in full.
func fillBudget(tb testing.TB, globs []string, word string) (*FileDecider, []string) {
	tb.Helper()
	f, err := ParseFile([]byte(build(globs, []string{"ls *"}, nil, "")))
	if err != nil {
		tb.Fatalf("setup: %v", err)
	}
	d := f.Decider(FileEnv{PathCheck: fakePathCheck, Roots: []string{testRoot}, Spellings: fakeFS{}.spellings})
	// The working folder "." and the word "ls" are candidates as well.
	tests := 2 * len(d.globs)
	cells := 4 * d.globCells
	bytes := 2*d.globBytes + 3*d.globBytes
	segs := int64(strings.Count(word, "/") + 2)
	argv := []string{"ls"}
	for tests+len(d.globs) <= pathsMaxTests && cells+d.globCells*segs <= pathsMaxCells &&
		bytes+d.globBytes*int64(len(word)+1) <= pathsMaxMatchBytes {
		tests += len(d.globs)
		cells += d.globCells * segs
		bytes += d.globBytes * int64(len(word)+1)
		argv = append(argv, word)
	}
	if got := d.Command(".", argv); !got.Allow {
		tb.Fatalf("setup: the worst case was denied: %s", got.Reason)
	}
	tb.Logf("%d globs, %d words: %d tests, %d cells, %d match bytes", len(globs), len(argv)-1, tests, cells, bytes)
	return d, argv
}

// manyGlobs returns as many globs make(i) as the file's limits allow
// (FileMaxEntries, maxGlobLen and FileMaxBytes, with room for the rest).
func manyGlobs(make func(i int) string) []string {
	var globs []string
	total := 0
	for i := 0; len(globs) < FileMaxEntries; i++ {
		g := make(i)
		if len(g) > maxGlobLen || total+len(g)+4 > FileMaxBytes-200 {
			break
		}
		globs = append(globs, g)
		total += len(g) + 4
	}
	return globs
}

// BenchmarkCommandPathsDenyWorstCase is the most paths_deny work one command
// can cause under the limits (W3 of review 5-s), at the corners of the budget,
// each command approved so that no test stops early. Upper case is used so
// that the keyed form of every test runs as well. Section 2.6 of the design
// states the figures measured on the build machine.
//
//   - cells: globs with three `**` and short segments that backtrack over
//     64-segment candidates and never match (the cell limit is reached first);
//   - bytes: globs whose one ordinary segment is as long as a glob can be,
//     against candidates of 64 segments as long as a word can be, so that each
//     path.Match is as costly as it gets (the byte limit is reached first).
func BenchmarkCommandPathsDenyWorstCase(b *testing.B) {
	cellWord := strings.Repeat("A/", pathsMaxSegments-1) + "Z" // never matched, never reached
	byteSeg := strings.Repeat("A", pathsWordMaxBytes/pathsMaxSegments-1)
	byteWord := strings.TrimSuffix(strings.Repeat(byteSeg+"/", pathsMaxSegments), "/")
	cases := []struct {
		name  string
		globs []string
		word  string
	}{
		{"cells-A", manyGlobs(func(i int) string { return "**/A/**/A/**/B" + strconv.Itoa(i) }), cellWord},
		{"cells-Astar", manyGlobs(func(i int) string { return "**/A*/**/A*/**/B" + strconv.Itoa(i) }), cellWord},
		{"cells-star8", manyGlobs(func(i int) string {
			mid := strings.TrimSuffix(strings.Repeat("*/", 8), "/")
			return "**/" + mid + "/**/" + mid + "/**/B" + strconv.Itoa(i)
		}), cellWord},
		{"bytes-starA", manyGlobs(func(i int) string {
			seg := strings.Repeat("*A", (maxGlobLen-8)/2) + "*B"
			return "**/" + seg[:len(seg)-1] + strconv.Itoa(i%10)
		}), byteWord},
		{"bytes-class", manyGlobs(func(i int) string {
			seg := strings.Repeat("[A-Z]", (maxGlobLen-8)/5)
			return "**/" + seg + strconv.Itoa(i%10)
		}), byteWord},
	}
	for _, c := range cases {
		d, argv := fillBudget(b, c.globs, c.word)
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if !d.Command(".", argv).Allow {
					b.Fatal("denied")
				}
			}
		})
	}
}

// BenchmarkGlobOneTest compares one worst-case glob test (three `**`, 64
// segments, no match) through the interactive matcher and through globMatch.
func BenchmarkGlobOneTest(b *testing.B) {
	pat := "**/A/**/A/**/B"
	name := strings.Repeat("A/", pathsMaxSegments-1) + "Z"
	b.Run("matchGlob", func(b *testing.B) {
		for b.Loop() {
			if ok, _ := matchGlob(pat, name); ok {
				b.Fatal("matched")
			}
		}
	})
	ps, ns := strings.Split(pat, "/"), strings.Split(name, "/")
	b.Run("globMatch", func(b *testing.B) {
		for b.Loop() {
			if globMatch(ps, ns) {
				b.Fatal("matched")
			}
		}
	})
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
		_ = d.decideCommit([]string{"a.go", "secrets/k"}, "kirsch/t1", true)
	})
}

// commitFile is a file with a command allowed and the commit key, the shape every
// commit decision below starts from. extra is more top-level text (paths_deny),
// which has to come before any table.
func commitFile(extra string) string {
	return "commit = \"allow\"\n" + extra + "[commands]\nallow = [\"ls\"]\n"
}

// TestFileCommitKey (m8-d9 test 29, the parser half): commit = "allow" parses and the
// summary reports it; every other value, in any case or type, refuses the file with a
// fixed message that does not repeat the value; a file whose only key is commit is
// refused as approving nothing; a duplicate key is a syntax error; the unknown-key
// message names commit. Control: a file with no commit key still parses and
// summarises Commit false.
func TestFileCommitKey(t *testing.T) {
	f := mustParse(t, commitFile(""))
	if !f.Summary().Commit {
		t.Errorf("Summary().Commit = false for commit = \"allow\"")
	}
	if mustParse(t, "[commands]\nallow = [\"ls\"]\n").Summary().Commit {
		t.Errorf("control: Summary().Commit = true for a file with no commit key")
	}
	if (*File)(nil).Summary().Commit {
		t.Errorf("a nil file summarises as Commit true")
	}

	const tail = "[commands]\nallow = [\"ls\"]\n"
	for _, c := range []struct{ name, data, secret string }{
		{"uppercase", "commit = \"ALLOW\"\n" + tail, "ALLOW"},
		{"deny", "commit = \"deny\"\n" + tail, "deny"},
		{"ask", "commit = \"ask-for-it-x7\"\n" + tail, "ask-for-it-x7"},
		{"empty", "commit = \"\"\n" + tail, ""},
		{"a boolean", "commit = true\n" + tail, ""},
		{"an integer", "commit = 1\n" + tail, ""},
		{"a table", "commit = { allow = true }\n" + tail, ""},
		{"an array", "commit = [\"allow\"]\n" + tail, ""},
		{"a padded string", "commit = \" allow\"\n" + tail, " allow"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := ParseFile([]byte(c.data))
			if err == nil || got != nil {
				t.Fatalf("ParseFile accepted it: %+v", got)
			}
			if !strings.Contains(err.Error(), "commit: must be the string") {
				t.Errorf("error %q lacks the commit refusal", err)
			}
			if c.secret != "" && strings.Contains(err.Error(), c.secret) {
				t.Errorf("error %q repeats the value %q", err, c.secret)
			}
		})
	}

	// Only commit: the file approves nothing, so it is refused with the old message.
	if _, err := ParseFile([]byte("commit = \"allow\"\n")); err == nil || !strings.Contains(err.Error(), "approves nothing") {
		t.Errorf("commit alone: error %v, want the approves-nothing refusal", err)
	}
	// A duplicate key is a TOML error, not a second chance.
	if _, err := ParseFile([]byte("commit = \"allow\"\ncommit = \"allow\"\n" + tail)); err == nil || !strings.Contains(err.Error(), "not valid TOML at line 2") {
		t.Errorf("a duplicate commit key: error %v", err)
	}
	// The unknown-key message names commit and still refuses a misspelling.
	_, err := ParseFile([]byte("comit = \"allow\"\n" + tail))
	if err == nil || !strings.Contains(err.Error(), "unknown key at the top level") || !strings.Contains(err.Error(), "commit") {
		t.Errorf("a misspelt key: error %v, want the unknown-key message naming commit", err)
	}
}

// TestFileDeciderCommit (m8-d9 test 29, the decider half): without the key a commit
// is denied with the fixed reason; with the key, a Kirsch worktree and a kirsch/ branch
// it is approved; the key with kirschWorktree false denies with the worktree reason,
// including for a branch named kirsch/t1; each of the five protected names denies in
// lower, upper and mixed case even with the worktree flag set; a file under
// paths_deny denies. Control: the same call with everything in place approves.
func TestFileDeciderCommit(t *testing.T) {
	files := []string{"internal/a.go", "doc/b.md"}
	ok := newDecider(t, commitFile(""), fakeFS{}.env())

	// The control every denial below is a change of.
	if got := ok.Commit(files, "kirsch/t1", true); !got.Allow || got.Reason != `allowed by commit = "allow"` {
		t.Fatalf("control: Commit = %+v, want an approval", got)
	}

	want := func(t *testing.T, got FileAnswer, allow bool, reason string) {
		t.Helper()
		if got.Allow != allow || (reason != "" && !strings.Contains(got.Reason, reason)) || got.Reason == "" {
			t.Errorf("answer = %+v, want Allow %v with reason holding %q", got, allow, reason)
		}
	}

	t.Run("no key denies", func(t *testing.T) {
		d := newDecider(t, "[commands]\nallow = [\"ls\"]\n", fakeFS{}.env())
		want(t, d.Commit(files, "kirsch/t1", true), false, `the file has no commit = "allow"`)
	})
	t.Run("a nil and a zero decider deny", func(t *testing.T) {
		want(t, (*FileDecider)(nil).Commit(files, "kirsch/t1", true), false, `the file has no commit = "allow"`)
		want(t, (&FileDecider{}).Commit(files, "kirsch/t1", true), false, `the file has no commit = "allow"`)
		want(t, (*File)(nil).Decider(FileEnv{}).Commit(files, "kirsch/t1", true), false, `the file has no commit = "allow"`)
	})
	t.Run("not a Kirsch worktree denies, whatever the branch is called", func(t *testing.T) {
		for _, branch := range []string{"kirsch/t1", "feature/x", "kirsch/main"} {
			want(t, ok.Commit(files, branch, false), false, "applies only to a run that created its own --worktree")
		}
	})
	t.Run("an empty branch denies", func(t *testing.T) {
		want(t, ok.Commit(files, "", true), false, "applies only to a run that created its own --worktree")
	})
	t.Run("a protected name denies in any case", func(t *testing.T) {
		for _, name := range []string{"main", "master", "staging", "development", "develop"} {
			for _, branch := range []string{name, strings.ToUpper(name), strings.ToUpper(name[:1]) + name[1:]} {
				want(t, ok.Commit(files, branch, true), false, "the branch is a protected name")
			}
		}
		// Control: a name that only starts with a protected one is not protected.
		want(t, ok.Commit(files, "kirsch/main", true), true, "")
		want(t, ok.Commit(files, "maintenance", true), true, "")
	})
	t.Run("no files denies", func(t *testing.T) {
		want(t, ok.Commit(nil, "kirsch/t1", true), false, "the commit lists no files")
	})
	t.Run("a file under paths_deny denies", func(t *testing.T) {
		d := newDecider(t, commitFile("paths_deny = [\"secrets/**\", \"**/*.pem\"]\n"), fakeFS{}.env())
		want(t, d.Commit([]string{"internal/a.go", "secrets/key.txt"}, "kirsch/t1", true), false, "denied by the approval file: \"secrets/key.txt\" matches paths_deny")
		want(t, d.Commit([]string{"tls/x.pem"}, "kirsch/t1", true), false, "matches paths_deny")
		want(t, d.Commit([]string{"/abs/x.go"}, "kirsch/t1", true), false, "cannot be placed")
		want(t, d.Commit([]string{"../x.go"}, "kirsch/t1", true), false, "cannot be placed")
		// Control: the same decider approves files outside the globs.
		want(t, d.Commit([]string{"internal/a.go"}, "kirsch/t1", true), true, "")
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
	// approvedSeeds are commands the decider must approve. They are in the corpus
	// so that the invariant below, which runs only on an approved command, runs
	// under plain go test, and the loop after the corpus proves each one is
	// approved: a seed that a later rule starts to deny would otherwise leave the
	// invariant with nothing to check, and nothing would say so (W3 of review
	// 5-s2).
	approvedSeeds := [][2]string{
		{"cat\x00if=/work/proj/ws/docs/a", "."},
		{"ls\x00-Wl,/real/proj/ws/docs", "."},
		{"ls\x00-cC/work/proj/ws/docs", "."},
		{"ls\x00a,/work/proj/ws/docs", "."},
		{"ls\x00--/work/proj/ws/docs", "."},
	}
	for _, s := range approvedSeeds {
		if got := d.decideCommand(s[1], strings.Split(s[0], "\x00")); !got.Allow {
			f.Fatalf("the approved seed %q is not approved: %s", s[0], got.Reason)
		}
	}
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
		{"cat\x00if=/work/proj/WS/z/ws/a/secrets/k", "."},
		{"ls\x00-cC/work/proj", "."},
		{"ls\x00-Wl,/work/proj/ws/secrets", "."},
		{"go\x00env\x00-w=true\x00GOFLAGS=x", "."},
		// Denied only through the "," separator and the cluster rule: if either
		// were dropped from wordParts, these would be approved, and the
		// invariant's own extraction would fail them.
		{"ls\x00a,/work/proj", "."},
		{"ls\x00-cC/etc", "."},
	} {
		f.Add(s[0], s[1])
	}
	for _, s := range approvedSeeds {
		f.Add(s[0], s[1])
	}
	// byteExact is the placement rule restated independently of placeAbs: an
	// absolute path is inside the workspace only when, cleaned, it is a root or
	// starts with a root and a slash, as text.
	byteExact := func(p string) bool {
		c := path.Clean(p)
		for _, r := range []string{testRoot, testCanon} {
			if c == r || strings.HasPrefix(c, r+"/") {
				return true
			}
		}
		return false
	}
	// absParts restates, independently of wordParts, which absolute texts in
	// a word paths_deny must place: from the start of the word and from after
	// each "=", ":", "@" and ",", the text itself when it starts with "/";
	// when the text starts with a dash, what follows the dash and one rune,
	// if that starts with "/" (`--/x`, `-C/x`); and, when the text is a
	// single-dash word, the text from its first "/" (the cluster rule). It
	// reads bytes by index and calls nothing from the package under test, so
	// a part that wordParts stops yielding is still checked here.
	absParts := func(w string) []string {
		var out []string
		starts := []int{0}
		for i := 0; i < len(w); i++ {
			switch w[i] {
			case '=', ':', '@', ',':
				starts = append(starts, i+1)
			}
		}
		for _, s := range starts {
			rest := w[s:]
			if strings.HasPrefix(rest, "/") {
				out = append(out, rest)
			}
			if !strings.HasPrefix(rest, "-") || len(rest) < 2 {
				continue
			}
			if _, n := utf8.DecodeRuneInString(rest[1:]); strings.HasPrefix(rest[1+n:], "/") {
				out = append(out, rest[1+n:])
			}
			if rest[1] != '-' {
				if j := strings.IndexByte(rest, '/'); j >= 0 {
					out = append(out, rest[j:])
				}
			}
		}
		return out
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
			// paths_deny is set, so every absolute part of an approved word
			// must lie in the workspace by its exact text.
			for _, p := range absParts(w) {
				if !byteExact(p) {
					t.Fatalf("approved %q, whose part %q is not inside a root as written", argv, p)
				}
			}
		}
	})
}
