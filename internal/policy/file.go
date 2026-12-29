package policy

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"github.com/djm56/kirsch/internal/pathkey"
)

// This file holds the approval policy file of `kirsch run --approve` (plan
// amendment 115 (8), design plan/milestones/m8-d3-policy-file-design.md): the
// parser of the TOML file, and the decider that answers a headless approval
// request from it. It is pure: it reads no file, runs nothing and holds no
// state beyond the parsed file, so the App injects everything that touches the
// disk or the workspace (FileEnv). The one rule that runs through all of it is
// that nothing here can approve by accident: the zero FileAnswer is a denial,
// every doubt is a denial, and a file with any refused entry is refused whole.

// ── Limits And Constants ────────────────────────────────────────────────────

// Limits of the approval file. Each is checked before the thing it limits is
// parsed or kept, and going over any of them refuses the file.
const (
	// FileMaxBytes is the largest file ParseFile reads.
	FileMaxBytes = 64 << 10
	// FileMaxEntries is the most entries one list of the file may hold.
	FileMaxEntries = 256
	// FileMaxEntryBytes is the longest entry of any list.
	FileMaxEntryBytes = 512
	// FileMaxLinesMin and FileMaxLinesMax are the range of patches.max_lines. A
	// test in internal/config ties them to the range of patch_auto_max_lines.
	FileMaxLinesMin = 1
	FileMaxLinesMax = 10000
)

// fileTopKeys, filePatchKeys and fileCommandKeys are the only keys the file
// knows. A key outside them, in any case other than the one written here, refuses
// the file.
var (
	fileTopKeys     = []string{"commands", "patches", "paths_deny"}
	filePatchKeys   = []string{"level", "max_lines", "paths"}
	fileCommandKeys = []string{"allow", "deny"}
)

// errFileApprovesNothing is the refusal of a file that could never approve
// anything. An operator who wants every request denied leaves --approve out; a
// silent deny-all file hides a typo.
var errFileApprovesNothing = errors.New("the file approves nothing: it needs a commands.allow entry or a patches.level above \"ask\"")

// ── Parsing The File ────────────────────────────────────────────────────────

// File is a parsed approval file. It is immutable: ParseFile is the only way to
// make one outside this package, and nothing changes it afterwards. The zero
// value approves nothing.
type File struct {
	allow      []AllowEntry
	deny       []DenyEntry
	pathsDeny  []string
	hasPatches bool // the [patches] table was present
	level      PatchLevel
	paths      []string
	maxLines   int
}

// FileSummary is what the start notice says about a file: counts and the patch
// level, never an entry.
type FileSummary struct {
	Allow      int        // commands.allow entries
	Deny       int        // commands.deny entries
	PathsDeny  int        // paths_deny entries
	PatchLevel PatchLevel // patches.level, PatchAsk when [patches] is absent
	PatchPaths int        // patches.paths entries
	MaxLines   int        // patches.max_lines, or the default
}

// Summary returns the counts and the patch level of f. A nil file summarises as
// an empty one.
func (f *File) Summary() FileSummary {
	if f == nil {
		return FileSummary{}
	}
	return FileSummary{
		Allow:      len(f.allow),
		Deny:       len(f.deny),
		PathsDeny:  len(f.pathsDeny),
		PatchLevel: f.level,
		PatchPaths: len(f.paths),
		MaxLines:   f.maxLines,
	}
}

// ParseFile reads the bytes of an approval file. It is pure and refuses, with
// an error that names the key and, for a TOML syntax error, the line (never the
// file's content):
//
//   - a file over FileMaxBytes, one holding a NUL byte, or one that is not UTF-8;
//   - a TOML syntax error, a duplicate key included;
//   - an unknown key, at the top or inside [patches] or [commands], and any key
//     written in another case (the walk compares every key byte for byte, and
//     the file is decoded into a generic map so that no library matching can
//     loosen it);
//   - a value of the wrong type, a date, time or float anywhere a number is
//     meant, and a table where a value is expected, or the reverse;
//   - patches.level other than "ask", "edits", "files" or "all" exactly as
//     written, a level above "ask" with no patches.paths, and patches.max_lines
//     outside FileMaxLinesMin to FileMaxLinesMax;
//   - a list over FileMaxEntries, an entry over FileMaxEntryBytes, an entry with
//     a control character or invalid UTF-8, and any entry that ParseAllow,
//     ParseDeny or ParsePatchGlobs refuses (the first refusal refuses the file;
//     nothing is dropped, because a dropped deny entry widens the rule);
//   - a file that approves nothing: no commands.allow entry and no patches.level
//     above "ask".
//
// The returned File never holds a session grant, an "ask" answer or the whole
// workspace as a default.
func ParseFile(data []byte) (*File, error) {
	if len(data) > FileMaxBytes {
		return nil, fmt.Errorf("the file is %d bytes, more than the limit of %d", len(data), FileMaxBytes)
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return nil, errors.New("the file holds a NUL byte")
	}
	if !utf8.Valid(data) {
		return nil, errors.New("the file is not valid UTF-8")
	}
	// A generic decode, not a struct: integers come back as int64 and floats as
	// float64, so max_lines = 200.0 is a visible type error and not a silent
	// conversion, and no field-name matching can read LEVEL as level.
	var doc map[string]any
	if _, err := toml.Decode(string(data), &doc); err != nil {
		return nil, tomlSyntaxError(err)
	}
	if err := rejectUnknownKeys("", doc, fileTopKeys); err != nil {
		return nil, err
	}

	f := &File{maxLines: DefaultPatchAutoMaxLines}
	if v, ok := doc["paths_deny"]; ok {
		list, err := parseFileGlobs("paths_deny", v)
		if err != nil {
			return nil, err
		}
		f.pathsDeny = list
	}
	if v, ok := doc["patches"]; ok {
		if err := f.parsePatches(v); err != nil {
			return nil, err
		}
	}
	if v, ok := doc["commands"]; ok {
		if err := f.parseCommands(v); err != nil {
			return nil, err
		}
	}
	if len(f.allow) == 0 && (!f.hasPatches || f.level <= PatchAsk) {
		return nil, errFileApprovesNothing
	}
	return f, nil
}

// tomlSyntaxError turns a TOML library error into one that carries the line
// and nothing else. The library's own message can quote the text it choked on,
// and the file's content must never reach an error line.
func tomlSyntaxError(err error) error {
	var pe toml.ParseError
	if errors.As(err, &pe) && pe.Position.Line > 0 {
		return fmt.Errorf("not valid TOML at line %d", pe.Position.Line)
	}
	return errors.New("not valid TOML")
}

// rejectUnknownKeys returns an error for the first key of m, in sorted order,
// that is not in known. prefix is the table's own name with a trailing dot, or
// empty at the top.
func rejectUnknownKeys(prefix string, m map[string]any, known []string) error {
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if !slices.Contains(known, k) {
			return fmt.Errorf("unknown key %s", quoteText(prefix+k))
		}
	}
	return nil
}

// parsePatches reads the [patches] table into f. Every rule of section 2.2 of
// the design applies: the level is required and exact, paths are required and
// not empty above "ask", and max_lines is an integer in range.
func (f *File) parsePatches(v any) error {
	tbl, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("patches: must be a table, not %s", tomlTypeName(v))
	}
	if err := rejectUnknownKeys("patches.", tbl, filePatchKeys); err != nil {
		return err
	}
	f.hasPatches = true

	lv, ok := tbl["level"]
	if !ok {
		return errors.New("patches.level: required when [patches] is present")
	}
	name, ok := lv.(string)
	if !ok {
		return fmt.Errorf("patches.level: must be a string, not %s", tomlTypeName(lv))
	}
	level, ok := ParsePatchLevel(name)
	if !ok {
		return fmt.Errorf(`patches.level: must be "ask", "edits", "files" or "all" exactly as written, not %s`, quoteText(name))
	}
	f.level = level

	if pv, ok := tbl["paths"]; ok {
		list, err := parseFileGlobs("patches.paths", pv)
		if err != nil {
			return err
		}
		f.paths = list
	}
	// Never "the whole workspace": an empty list reads that way in the
	// interactive config (matchesAutoPath), and the file must not inherit it.
	if level > PatchAsk && len(f.paths) == 0 {
		return errors.New(`patches.paths: required, and not empty, when patches.level is above "ask" (write ["**"] for the whole workspace)`)
	}

	if mv, ok := tbl["max_lines"]; ok {
		n, ok := mv.(int64)
		if !ok {
			return fmt.Errorf("patches.max_lines: must be an integer, not %s", tomlTypeName(mv))
		}
		if n < FileMaxLinesMin || n > FileMaxLinesMax {
			return fmt.Errorf("patches.max_lines: must be from %d to %d, not %d", FileMaxLinesMin, FileMaxLinesMax, n)
		}
		f.maxLines = int(n)
	}
	return nil
}

// parseCommands reads the [commands] table into f. Both lists go through the
// parsers the config uses, and the first refusal refuses the file.
func (f *File) parseCommands(v any) error {
	tbl, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("commands: must be a table, not %s", tomlTypeName(v))
	}
	if err := rejectUnknownKeys("commands.", tbl, fileCommandKeys); err != nil {
		return err
	}
	if av, ok := tbl["allow"]; ok {
		list, err := fileStrings("commands.allow", av)
		if err != nil {
			return err
		}
		accepted, refused := ParseAllow(list)
		if len(refused) > 0 {
			return refusalError("commands.allow", refused[0])
		}
		f.allow = accepted
	}
	if dv, ok := tbl["deny"]; ok {
		list, err := fileStrings("commands.deny", dv)
		if err != nil {
			return err
		}
		accepted, refused := ParseDeny(list)
		if len(refused) > 0 {
			return refusalError("commands.deny", refused[0])
		}
		f.deny = accepted
	}
	return nil
}

// parseFileGlobs reads a list of path globs: the list rules of fileStrings,
// then ParsePatchGlobs on every entry.
func parseFileGlobs(key string, v any) ([]string, error) {
	list, err := fileStrings(key, v)
	if err != nil {
		return nil, err
	}
	kept, refused := ParsePatchGlobs(list)
	if len(refused) > 0 {
		return nil, refusalError(key, refused[0])
	}
	return kept, nil
}

// fileStrings reads an array of strings and applies the limits and the
// character rules that every list obeys: at most FileMaxEntries entries, each at
// most FileMaxEntryBytes, none with a control character (C0, DEL or C1) or
// invalid UTF-8, because a reason line must never carry one.
func fileStrings(key string, v any) ([]string, error) {
	arr, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%s: must be an array of strings, not %s", key, tomlTypeName(v))
	}
	if len(arr) > FileMaxEntries {
		return nil, fmt.Errorf("%s: holds %d entries, more than the limit of %d", key, len(arr), FileMaxEntries)
	}
	out := make([]string, 0, len(arr))
	for i, e := range arr {
		s, ok := e.(string)
		if !ok {
			return nil, fmt.Errorf("%s: entry %d must be a string, not %s", key, i+1, tomlTypeName(e))
		}
		if len(s) > FileMaxEntryBytes {
			return nil, fmt.Errorf("%s: entry %d is %d bytes, more than the limit of %d", key, i+1, len(s), FileMaxEntryBytes)
		}
		if !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl) {
			return nil, fmt.Errorf("%s: entry %d holds a control character or invalid UTF-8", key, i+1)
		}
		out = append(out, s)
	}
	return out, nil
}

// refusalError words one refused entry: the list, the entry as written (quoted,
// so nothing in it can break a line) and the parser's own reason.
func refusalError(key string, r AllowRefusal) error {
	return fmt.Errorf("%s: entry %s refused: %s", key, quoteText(r.Entry), r.Reason)
}

// tomlTypeName names the type of a decoded TOML value for an error, never the
// value itself.
func tomlTypeName(v any) string {
	switch v.(type) {
	case string:
		return "a string"
	case int64:
		return "an integer"
	case float64:
		return "a float"
	case bool:
		return "a boolean"
	case time.Time:
		return "a date or time"
	case []any:
		return "an array"
	case map[string]any:
		return "a table"
	case []map[string]any:
		return "an array of tables"
	default:
		return "a value of an unsupported type"
	}
}

// quoteText quotes text that came from the file or from a command, cut to a
// fixed length, for use in an error or a reason. Quoting escapes every control
// and non-printable character, so the result is one clean line whatever the
// input holds.
func quoteText(s string) string {
	const limit = 80
	if len(s) > limit {
		return strconv.Quote(s[:limit]) + "..."
	}
	return strconv.Quote(s)
}

// ── The Decider ─────────────────────────────────────────────────────────────

// FileAnswer is the file's answer to one request. There is no session value and
// no "ask": the file is read by nobody who could be asked, so a request is
// either approved once or denied. The zero value is a denial.
type FileAnswer struct {
	// Allow is true only when the file approves this one request.
	Allow bool
	// Reason says why, in plain text with no unquoted input. A denial's reason
	// starts "denied by the approval file" when a deny rule refused the request
	// and "not approved by the approval file" when nothing approved it.
	Reason string
}

// denyAnswer is a denial with reason.
func denyAnswer(reason string) FileAnswer { return FileAnswer{Reason: reason} }

// FileEnv is what the App injects so that internal/policy touches neither the
// disk nor the workspace. Every field may be left zero, and a zero field only
// ever narrows what the decider approves.
type FileEnv struct {
	// PathCheck is the wildcard path check for words an allow entry's wildcard
	// covers (see PathCheck). Nil denies a path-like covered word. paths_deny is
	// not part of it; the decider applies paths_deny to every word itself.
	PathCheck PathCheck
	// Roots are the workspace root as given and as canonical, absolute. They
	// place an absolute word under the workspace, and name the folders above it,
	// which a command may not hold while paths_deny is set.
	Roots []string
	// ExtraDeny are the config's deny entries, applied before the file's own.
	ExtraDeny []DenyEntry
	// AskPaths are the config's effective patch_ask_paths. A patch they hold back
	// is denied, since nobody is there to ask. The built-in build and CI list is
	// added by the decider.
	AskPaths []string
	// Spellings returns the workspace-relative spellings of one word as a program
	// would find it: the cleaned form and the form with every symlink followed.
	// word is relative to cwd, or absolute. ok false means "cannot place" (a link
	// cycle, a read error, a path the workspace refuses) and denies the command.
	// Nil denies every path-like word while paths_deny is set.
	Spellings func(cwd, word string) (rels []string, ok bool)
}

// FileDecider answers approval requests from a File and a FileEnv. It holds no
// mutable state and is safe for concurrent use as long as FileEnv.PathCheck and
// FileEnv.Spellings are. A nil or zero FileDecider denies everything.
type FileDecider struct {
	cmd      *Policy // allow entries of the file, deny entries of config and file
	patch    *Policy // the file's level, its paths and the ask list
	patchWhy string  // why no patch is approved; empty when patches are possible
	level    PatchLevel
	globs    []denyGlob
	roots    []string
	spell    func(cwd, word string) ([]string, bool)
}

// Decider builds the decider for f over env. It builds two internal policies: a
// command policy over the file's allow entries only (the four entries New always
// adds are not inherited) with session grants off, command approval on, and the
// config's deny entries followed by the file's; and a patch policy over the
// file's level, paths and line cap with the ask paths of env and the built-in
// list. A nil f gives a decider that denies everything.
func (f *File) Decider(env FileEnv) *FileDecider {
	d := &FileDecider{}
	if f == nil {
		return d
	}
	allowlist := make([]allowlistEntry, 0, len(f.allow))
	for _, e := range f.allow {
		allowlist = append(allowlist, allowlistEntry(e))
	}
	deny := append(append([]DenyEntry(nil), env.ExtraDeny...), f.deny...)
	d.cmd = newPolicy(allowlist, false, true, true).WithDeny(deny...).WithPathCheck(env.PathCheck)

	d.level = f.level
	switch {
	case !f.hasPatches:
		d.patchWhy = "the file has no [patches] table, so it approves no patch"
	case f.level == PatchAsk:
		d.patchWhy = `patches.level is "ask", so the file approves no patch`
	case len(f.paths) == 0:
		// A hand-built File can reach here; ParseFile never returns one. An empty
		// list reads as the whole workspace in the matcher, so it is stopped here.
		d.patchWhy = "patches.paths is empty, so the file approves no patch"
	default:
		d.patch = newPolicy(nil, false, false, true).WithPatchRules(PatchRules{
			Level:        f.level,
			AutoPaths:    f.paths,
			AskPaths:     env.AskPaths,
			AutoMaxLines: f.maxLines,
		})
	}

	for _, g := range f.pathsDeny {
		d.globs = append(d.globs, newDenyGlob(g))
	}
	for _, r := range env.Roots {
		if filepath.IsAbs(r) && !slices.Contains(d.roots, filepath.Clean(r)) {
			d.roots = append(d.roots, filepath.Clean(r))
		}
	}
	d.spell = env.Spellings
	return d
}

// ── Commands And paths_deny ─────────────────────────────────────────────────

// Command answers a command request. It approves only when every part is
// allowed and none is denied, and it runs the file's own guards first, on every
// word, whatever allow entry covers it:
//
//   - an empty argv, an empty element or an absolute working folder is denied;
//   - a code-running form (codeRunningForms) is denied;
//   - paths_deny is applied to every element of argv and to the working folder
//     (see pathsReason): a match, a folder named or inside a denied folder, a
//     folder that holds one, a word that cannot be placed, a ".." part, and a
//     folder above the workspace are all denials.
//
// Then ForCommandIn decides over the file's allow entries and the deny entries:
// a deny entry, a shell or runner, a command that cannot be split and any
// segment no entry matches are denials. Only an allow result approves. cwd is
// the folder the command runs in, relative to the workspace root ("" or "." is
// the root). A panic is a denial.
func (d *FileDecider) Command(cwd string, argv []string) (ans FileAnswer) {
	defer func() {
		if recover() != nil {
			ans = denyAnswer("not approved by the approval file: the decision failed")
		}
	}()
	return d.decideCommand(cwd, argv)
}

// decideCommand is Command without the recover, so a fuzz test sees a panic
// that Command would turn into a denial.
func (d *FileDecider) decideCommand(cwd string, argv []string) FileAnswer {
	if d == nil || d.cmd == nil {
		return denyAnswer("not approved by the approval file: the file has no command rules")
	}
	if len(argv) == 0 {
		return denyAnswer("not approved by the approval file: the command is empty")
	}
	for i, w := range argv {
		if w == "" {
			return denyAnswer(fmt.Sprintf("not approved by the approval file: argument %d of the command is empty", i))
		}
	}
	if filepath.IsAbs(cwd) {
		return denyAnswer("not approved by the approval file: the working folder is not relative to the workspace")
	}
	if form, hit := codeRunningForm(argv); hit {
		return denyAnswer(fmt.Sprintf("denied by the approval file: %s runs a program", quoteText(form)))
	}
	if reason := d.pathsReason(cwd, argv); reason != "" {
		return denyAnswer("denied by the approval file: " + reason)
	}
	dec, why := d.cmd.ForCommandIn(cwd, argv)
	switch dec {
	case DecisionAllow:
		return FileAnswer{Allow: true, Reason: "allowed by commands.allow"}
	case DecisionDeny:
		return denyAnswer("denied by the approval file: " + why)
	default:
		// Anything the matcher would ask about is a denial: nobody is there.
		return denyAnswer("not approved by the approval file: " + why)
	}
}

// denyGlob is one paths_deny glob with what the three tests of section 2.6
// need, worked out once.
type denyGlob struct {
	raw       string // the glob as written
	keyed     string // pathkey.Key of the glob
	root      string // the folder root: leading segments up to the first wildcard
	keyedRoot string // pathkey.Key of the folder root
	hasRoot   bool
}

// newDenyGlob prepares g. The folder root of `secrets/**` is `secrets`, of
// `a/b/*.pem` is `a/b`, of `**/*.pem` is none, and of a glob with no wildcard
// the whole path.
func newDenyGlob(g string) denyGlob {
	dg := denyGlob{raw: g, keyed: pathkey.Key(g)}
	segs := strings.Split(g, "/")
	n := 0
	for n < len(segs) && !strings.ContainsAny(segs[n], "*?[") {
		n++
	}
	if root := strings.Join(segs[:n], "/"); root != "" {
		dg.root, dg.keyedRoot, dg.hasRoot = root, pathkey.Key(root), true
	}
	return dg
}

// matches reports test 1 alone: the glob matches c as a patch path is matched,
// as written and keyed. A glob that does not parse counts as a match, as
// matchesAskPath counts it, so a bad glob can only deny.
func (g denyGlob) matches(c, kc string) bool {
	if ok, valid := matchGlob(g.raw, c); ok || !valid {
		return true
	}
	ok, valid := matchGlob(g.keyed, kc)
	return ok || !valid
}

// hits reports whether the candidate c (a cleaned, slash-separated path
// relative to the workspace root; kc is its pathkey.Key) is denied by g. Each
// test is made as written and keyed, and a hit in either denies:
//
//  1. Match: g matches c.
//  2. Names the folder, or lies inside it: c equals the folder root of g or lies
//     below it; or g can match a path below c, with c anchored by a segment of g
//     that is not only a wildcard and c's last segment not absorbed by a `**`
//     (reachesBelow). The second form covers a glob with no folder root, which
//     has no first form: `secrets` and `a/secrets` for `**/secrets/**` and for
//     `**/secrets/*.pem`.
//  3. Holds the folder: g has a folder root and c is the root `.` or a proper
//     ancestor of it. skipHolds turns this one off, for a working folder that is
//     the root as given.
//
// The root `.` is governed by test 3 alone. It is a place, not a name: a glob
// such as `**/?` or `*` matches the text "." and would deny every command run
// from the root, and a glob with no folder root has no test 3, which is a stated
// limit of section 2.6.
func (g denyGlob) hits(c, kc string, skipHolds bool) bool {
	if c != "." {
		if g.matches(c, kc) {
			return true
		}
		if g.hasRoot && (within(c, g.root) || within(kc, g.keyedRoot)) {
			return true
		}
		if reach, valid := reachesBelow(g.raw, c); reach || !valid {
			return true
		}
		if reach, valid := reachesBelow(g.keyed, kc); reach || !valid {
			return true
		}
	}
	if g.hasRoot && !skipHolds && (holds(c, g.root) || holds(kc, g.keyedRoot)) {
		return true
	}
	return false
}

// within reports whether c is root or lies below it, by whole segments.
func within(c, root string) bool {
	return c == root || strings.HasPrefix(c, root+"/")
}

// holds reports whether c is the root `.` or a proper ancestor of root, by
// whole segments.
func holds(c, root string) bool {
	return c == "." || strings.HasPrefix(root, c+"/")
}

// reachesBelow reports whether a path strictly below the folder name can match
// pattern. It is a segment-prefix match that handles `**`, with two conditions
// that keep it usable. valid is false when pattern is not a usable glob.
//
//   - The last segment of name is matched by an ordinary segment of the pattern,
//     never absorbed by a `**`. Without this `**` absorbs any name, so
//     `**/secrets/**` would "reach" every folder through `x/secrets/y` and every
//     command would be denied.
//   - name is anchored: at least one segment of the pattern that matched it is
//     not only wildcard characters. Without this `*/secrets/**` would reach every
//     one-segment word through `*`.
//
// So `secrets` and `a/secrets` reach `**/secrets/*.pem` (through `secrets/k.pem`)
// and `**/secrets/*/**`, and `a` reaches neither: a folder that merely holds a
// denied folder is not named by the glob, which is a stated limit of section 2.6.
func reachesBelow(pattern, name string) (reach, valid bool) {
	if validateGlob(pattern) != "" {
		return false, false
	}
	return belowSegments(strings.Split(pattern, "/"), strings.Split(name, "/"), false), true
}

// belowSegments is the recursive part of reachesBelow. anchored is true once a
// segment of the pattern that is not only wildcard characters has matched a
// segment of the name. When every segment of name is consumed, any segment still
// left in pat can match something below it.
func belowSegments(pat, name []string, anchored bool) bool {
	if len(name) == 0 {
		return anchored && len(pat) > 0
	}
	if len(pat) == 0 {
		return false
	}
	if pat[0] == "**" {
		// ** absorbs name[:i] but never the last segment of name.
		for i := 0; i < len(name); i++ {
			if belowSegments(pat[1:], name[i:], anchored) {
				return true
			}
		}
		return false
	}
	ok, err := path.Match(pat[0], name[0])
	if err != nil {
		return true // validated away already; a doubt denies
	}
	return ok && belowSegments(pat[1:], name[1:], anchored || strings.Trim(pat[0], "*") != "")
}

// pathsReason applies paths_deny to the working folder and to every element of
// argv, and returns the reason of the first denial, or "" when none. With no
// paths_deny entry it does nothing. See wordReason for the rule on a word.
func (d *FileDecider) pathsReason(cwd string, argv []string) string {
	if len(d.globs) == 0 {
		return ""
	}
	if reason := d.folderReason(cwd); reason != "" {
		return reason
	}
	for _, w := range argv {
		if reason := d.wordReason(cwd, w); reason != "" {
			return reason
		}
	}
	return ""
}

// folderReason applies paths_deny to the working folder as a candidate in its
// own right, in every spelling. Test 3 (a folder that holds a denied folder)
// is not applied when the folder as given is the root, "" or ".": the usual
// working folder is the root, and every command would be denied whenever a glob
// has a folder root. A link to the root is not the root as given, so test 3
// applies to its resolved spelling `.`.
func (d *FileDecider) folderReason(cwd string) string {
	if hasDotDotPart(cwd) {
		return fmt.Sprintf("working folder %s has a \"..\" part, which paths_deny cannot place", quoteText(cwd))
	}
	atRoot := cwd == "" || cwd == "."
	rels := []string{"."}
	if !atRoot {
		var ok bool
		if rels, ok = d.candidates("", cwd); !ok {
			return fmt.Sprintf("working folder %s cannot be placed", quoteText(cwd))
		}
	}
	for _, c := range rels {
		if g, hit := d.denied(c, atRoot); hit {
			return fmt.Sprintf("working folder %s matches paths_deny %s", quoteText(cwd), quoteText(g))
		}
	}
	return ""
}

// wordReason applies paths_deny to one argv element. Every part of the word is
// a candidate (wordParts), in every spelling, and the first failure denies:
//
//   - a ".." component in the word or any part (Resolve and path.Clean cut a
//     ".." as text before the disk is walked, so `alias/../key` would read as
//     `key` while the program follows `alias` first);
//   - an absolute part that is a proper ancestor of a workspace root, the
//     filesystem root included (`-C/abs/parent`, `--directory=/abs/parent`):
//     such a folder holds the workspace and so every denied folder in it, and it
//     is never a candidate otherwise, because it lies outside the root;
//   - a part that cannot be placed (candidates);
//   - a candidate that a glob denies (denyGlob.hits).
func (d *FileDecider) wordReason(cwd, w string) string {
	parts := wordParts(w)
	for _, p := range parts {
		if hasDotDotPart(p) {
			return fmt.Sprintf("%s has a \"..\" part, which paths_deny cannot place", quoteText(w))
		}
	}
	for _, p := range parts {
		if d.aboveRoot(p) {
			return fmt.Sprintf("%s is a folder above the workspace, which paths_deny cannot guard", quoteText(w))
		}
	}
	for _, p := range parts {
		rels, ok := d.candidates(cwd, p)
		if !ok {
			return fmt.Sprintf("%s cannot be placed", quoteText(w))
		}
		for _, c := range rels {
			if g, hit := d.denied(c, false); hit {
				return fmt.Sprintf("%s matches paths_deny %s", quoteText(w), quoteText(g))
			}
		}
	}
	return ""
}

// denied returns the first paths_deny glob that candidate c hits.
func (d *FileDecider) denied(c string, skipHolds bool) (glob string, hit bool) {
	kc := pathkey.Key(c)
	for _, g := range d.globs {
		if g.hits(c, kc, skipHolds) {
			return g.raw, true
		}
	}
	return "", false
}

// hasDotDotPart reports whether s, split on "/", has a component that is
// exactly "..".
func hasDotDotPart(s string) bool {
	return slices.Contains(strings.Split(s, "/"), "..")
}

// wordParts returns the parts of one argv element that can carry a path inside
// other text, none of them empty, the whole word first:
//
//   - the whole word;
//   - the text after each `=`, `:` and `@` in it (`--out=secrets/x`,
//     `dd if=secrets/key`, `git show HEAD:secrets/key`, `git show :secrets/key`,
//     `curl -d @secrets/key`);
//   - each of those with a two-character prefix removed when it starts with a
//     dash, a dash and one other character (`-Csecrets`, `-fsecrets/key`; also
//     `--stat`, which leaves `stat`).
//
// An empty part is dropped and never cleaned: path.Clean("") is ".", the root,
// which test 3 denies, so an empty text after a trailing `=`, `:` or `@`, or an
// empty remainder of a prefix strip (`-v`, `-r`, `--`), must not become a
// candidate. The whole word is still one: `--` and `-v` clean to themselves. The
// cost of reading every word as a path is a false denial for text that only
// looks like one.
func wordParts(w string) []string {
	base := []string{w}
	for i := 0; i < len(w); i++ {
		switch w[i] {
		case '=', ':', '@':
			base = append(base, w[i+1:])
		}
	}
	var out []string
	add := func(s string) {
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	for _, s := range base {
		add(s)
	}
	for _, s := range base {
		add(stripFlagPrefix(s))
	}
	return out
}

// stripFlagPrefix removes a leading dash and the one character after it, and
// returns "" when s does not start with a dash or nothing is left.
func stripFlagPrefix(s string) string {
	if !strings.HasPrefix(s, "-") {
		return ""
	}
	rest := s[1:]
	_, size := utf8.DecodeRuneInString(rest)
	return rest[size:]
}

// candidates returns the workspace-relative spellings of one part of a word, all
// of which are tried: the cleaned part, the same joined to cwd when cwd is not
// the root (a program reads a relative word from where it runs), the part under
// each workspace root for an absolute part, and what FileEnv.Spellings resolves.
// ok is false when the part cannot be placed: Spellings says so, or Spellings is
// nil and the part looks like a path. No candidate is ever empty: an empty
// resolved spelling is the root `.`.
func (d *FileDecider) candidates(cwd, part string) (rels []string, ok bool) {
	add := func(rel string) {
		rel = filepath.ToSlash(rel)
		if rel == "" {
			rel = "."
		}
		rel = path.Clean(rel)
		if rel == ".." || strings.HasPrefix(rel, "../") || strings.HasPrefix(rel, "/") {
			return // outside the workspace: names nothing in it
		}
		if !slices.Contains(rels, rel) {
			rels = append(rels, rel)
		}
	}
	if filepath.IsAbs(part) {
		for _, root := range d.roots {
			if rel, under := relUnder(root, part); under {
				add(rel)
			}
		}
	} else {
		add(path.Clean(part))
		if cwd != "" && cwd != "." {
			add(path.Join(cwd, part))
		}
	}
	if d.spell == nil {
		if looksLikePath(part) {
			return nil, false
		}
		return rels, true
	}
	resolved, placed := d.spell(cwd, part)
	if !placed {
		return nil, false
	}
	for _, r := range resolved {
		add(r)
	}
	return rels, true
}

// relUnder returns abs relative to root, slash-separated, when abs is root or
// lies under it.
func relUnder(root, abs string) (string, bool) {
	r, err := filepath.Rel(root, filepath.Clean(abs))
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(r), true
}

// aboveRoot reports whether part is an absolute path that is a proper ancestor
// of a workspace root, the filesystem root included.
func (d *FileDecider) aboveRoot(part string) bool {
	if !filepath.IsAbs(part) {
		return false
	}
	p := filepath.Clean(part)
	for _, root := range d.roots {
		if root == p {
			continue
		}
		if _, under := relUnder(p, root); under {
			return true
		}
	}
	return false
}

// ── Code-Running Forms ──────────────────────────────────────────────────────

// codeRunningForms is the guard against known spellings of an argument that
// makes a program run another program. Command denies any command that carries
// one, whatever allow entry covers it. The forms (all documented from each
// tool's own help, not run):
//
//   - any program: `-exec`, `-execdir`, `-ok`, `-okdir`, `-vettool` and `-toolexec`
//     after one or two dashes, as the element or as a prefix of it (so
//     `--exec-path` is a false denial on the safe side); and `--exec`,
//     `--extcmd`, `--to-command`, `--use-compress-program`, `--checkpoint-action`,
//     `--rsh`, `--open-files-in-pager` and `--config-env`, as the element or as
//     `=value`;
//   - git: a single-dash cluster holding `x` with `rebase` or `difftool` among
//     the elements, one holding `O` with `grep`, the element `-c`, and the
//     adjacent words `submodule foreach` and `bisect run`;
//   - tar: a single-dash cluster holding `I`, and the first argument read as a
//     cluster, since tar takes its options without a dash;
//   - rsync: a single-dash cluster holding `e`;
//   - go: the elements `run`, `generate` and `tool`.
//
// A program is found as splitArgv finds it: the first element of each segment,
// by its base name. No list is complete and this one is not a sandbox. It does not
// cover `sed`'s `e` command, `awk`'s `system()`, an interpreter's one-liner,
// `make`, or a package manager's scripts: an entry that allows such a program is
// as open as one for a shell.
//
// The table below holds the forms that apply to any program; the forms tied to
// one program are in segmentRunsProgram.
var codeRunningForms = struct {
	// prefixes are the flag names matched after one or two dashes, by prefix.
	prefixes []string
	// long are the flags matched as the whole element or as the flag and "=value".
	long []string
}{
	prefixes: []string{"exec", "execdir", "ok", "okdir", "vettool", "toolexec"},
	long: []string{
		"--exec", "--extcmd", "--to-command", "--use-compress-program",
		"--checkpoint-action", "--rsh", "--open-files-in-pager", "--config-env",
	},
}

// codeRunningForm returns the element (or pair of elements) of argv that is a
// code-running form, and whether there is one. Segments are cut at separator
// elements; an argv the matcher cannot split is denied later anyway, so the cut
// here only has to find the forms.
func codeRunningForm(argv []string) (form string, hit bool) {
	start := 0
	for i := 0; i <= len(argv); i++ {
		if i < len(argv) && !isSeparator(argv[i]) {
			continue
		}
		if f, ok := segmentRunsProgram(argv[start:i]); ok {
			return f, true
		}
		start = i + 1
	}
	return "", false
}

// segmentRunsProgram applies the table of codeRunningForms to one segment.
func segmentRunsProgram(seg []string) (form string, hit bool) {
	if len(seg) == 0 {
		return "", false
	}
	args := seg[1:]
	for _, e := range args {
		if runsProgramFlag(e) {
			return e, true
		}
	}
	has := func(word string) bool { return slices.Contains(args, word) }

	switch shellKey(filepath.Base(seg[0])) {
	case "git":
		if has("-c") {
			return "-c", true
		}
		if has("rebase") || has("difftool") {
			if e, ok := firstWithShortFlag(args, 'x'); ok {
				return e, true
			}
		}
		if has("grep") {
			if e, ok := firstWithShortFlag(args, 'O'); ok {
				return e, true
			}
		}
		for i := 0; i+1 < len(args); i++ {
			if (args[i] == "submodule" && args[i+1] == "foreach") || (args[i] == "bisect" && args[i+1] == "run") {
				return args[i] + " " + args[i+1], true
			}
		}
	case "tar":
		if e, ok := firstWithShortFlag(args, 'I'); ok {
			return e, true
		}
		// The first argument is read as a cluster even without a dash.
		if len(args) > 0 && !strings.HasPrefix(args[0], "--") && strings.ContainsRune(args[0], 'I') {
			return args[0], true
		}
	case "rsync":
		if e, ok := firstWithShortFlag(args, 'e'); ok {
			return e, true
		}
	case "go":
		for _, e := range args {
			if e == "run" || e == "generate" || e == "tool" {
				return e, true
			}
		}
	}
	return "", false
}

// runsProgramFlag reports whether one element is a code-running form that
// applies to any program.
func runsProgramFlag(e string) bool {
	if rest, ok := strings.CutPrefix(e, "-"); ok {
		rest = strings.TrimPrefix(rest, "-")
		for _, f := range codeRunningForms.prefixes {
			if strings.HasPrefix(rest, f) {
				return true
			}
		}
	}
	for _, f := range codeRunningForms.long {
		if e == f || strings.HasPrefix(e, f+"=") {
			return true
		}
	}
	return false
}

// firstWithShortFlag returns the first element that is a single-dash cluster
// holding letter: `-x`, `-ix` and `-xcmd` all hold x. A double-dash element is
// not a cluster.
func firstWithShortFlag(args []string, letter rune) (string, bool) {
	for _, e := range args {
		if len(e) > 1 && e[0] == '-' && e[1] != '-' && strings.ContainsRune(e[1:], letter) {
			return e, true
		}
	}
	return "", false
}

// ── Patches ─────────────────────────────────────────────────────────────────

// Patch answers a patch request, from a description the App built from every
// file of the patch. It is the interactive decision with one change: where the
// interactive policy would ask, the file denies. In order, the first failure is
// the denial:
//
//   - no [patches] table, patches.level "ask", or no patches.paths: no patch is
//     approved;
//   - an empty file list, a negative line count, or a file with no path, an
//     absolute path or a ".." part: the patch cannot be placed;
//   - paths_deny, matched against every spelling of every file (the path, a
//     rename's old path and each alias), as written and keyed, so case and
//     Unicode-normalisation variants are denied too;
//   - ForPatch over the file's level, paths and line cap, with the config's ask
//     paths and the built-in build and CI list: a mode change, a path under
//     .kirsch or .git, an ask path, a path outside patches.paths, a patch past
//     the cap, two changes to one path, an unknown operation and any operation
//     the level does not cover are all denials.
//
// patches.paths is never read as "the whole workspace". A panic is a denial.
func (d *FileDecider) Patch(desc PatchDescription) (ans FileAnswer) {
	defer func() {
		if recover() != nil {
			ans = denyAnswer("not approved by the approval file: the decision failed")
		}
	}()
	return d.decidePatch(desc)
}

// decidePatch is Patch without the recover (see decideCommand).
func (d *FileDecider) decidePatch(desc PatchDescription) FileAnswer {
	if d == nil || d.patch == nil {
		why := "the file has no patch rules"
		if d != nil && d.patchWhy != "" {
			why = d.patchWhy
		}
		return denyAnswer("not approved by the approval file: " + why)
	}
	if len(desc.Files) == 0 {
		return denyAnswer("not approved by the approval file: the patch lists no files")
	}
	if desc.ChangedLines < 0 {
		return denyAnswer("not approved by the approval file: the patch has a negative line count")
	}
	for _, f := range desc.Files {
		if reason := d.patchFileReason(f); reason != "" {
			return denyAnswer("denied by the approval file: " + reason)
		}
	}
	dec, why := d.patch.ForPatch(desc)
	if dec != DecisionAllow {
		return denyAnswer("not approved by the approval file: " + why)
	}
	return FileAnswer{Allow: true, Reason: "allowed by patches.level " + d.level.String()}
}

// patchFileReason applies paths_deny to every spelling of one file of a patch
// and returns the reason of the first denial, or "".
func (d *FileDecider) patchFileReason(f PatchFile) string {
	if f.Path == "" {
		return "a file of the patch has no path"
	}
	for _, s := range append([]string{f.Path, f.OldPath}, f.Aliases...) {
		if s == "" {
			continue
		}
		if strings.HasPrefix(s, "/") || hasDotDotPart(s) {
			return fmt.Sprintf("%s cannot be placed in the workspace", quoteText(s))
		}
		// The path as given and cleaned: a glob reads the text, and a "./" or a
		// doubled slash must not carry a path past it.
		for _, c := range []string{s, path.Clean(s)} {
			kc := pathkey.Key(c)
			for _, g := range d.globs {
				if g.matches(c, kc) {
					return fmt.Sprintf("%s matches paths_deny %s", quoteText(s), quoteText(g.raw))
				}
			}
		}
	}
	return ""
}
