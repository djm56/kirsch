package policy

import (
	"bytes"
	"errors"
	"fmt"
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
	fileTopKeys     = []string{"commands", "commit", "patches", "paths_deny"}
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
	commit     bool // the top-level key commit = "allow" was present
}

// FileSummary is what the start notice says about a file: counts, the patch
// level and whether commits are allowed, never an entry.
type FileSummary struct {
	Allow      int        // commands.allow entries
	Deny       int        // commands.deny entries
	PathsDeny  int        // paths_deny entries
	PatchLevel PatchLevel // patches.level, PatchAsk when [patches] is absent
	PatchPaths int        // patches.paths entries
	MaxLines   int        // patches.max_lines, or the default
	Commit     bool       // commit = "allow" (m8-d9)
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
		Commit:     f.commit,
	}
}

// ParseFile reads the bytes of an approval file. It is pure and refuses, with
// an error that names the known key (for an unknown key, only the table that
// holds it), for an entry its position, for a TOML syntax error the line, and a
// reason of fixed text. No error repeats a value, an entry, an unknown key or
// any other content of the file:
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
//   - a top-level commit that is not the string "allow" exactly as written (any
//     other string, another case, or any other type);
//   - a list over FileMaxEntries, an entry over FileMaxEntryBytes, an entry with
//     a control character or invalid UTF-8, and any entry that ParseAllow,
//     ParseDeny or validateGlob (the glob check ParsePatchGlobs makes) refuses,
//     each entry checked on its own (the first refusal
//     refuses the file; nothing is dropped, because a dropped deny entry widens
//     the rule);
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
	if v, ok := doc["commit"]; ok {
		// Only the exact string "allow" turns commits on; the refusal is fixed text,
		// so it never repeats the value (as patches.level's does not).
		if s, isString := v.(string); !isString || s != "allow" {
			return nil, errors.New(`commit: must be the string "allow" exactly as written, in lower case`)
		}
		f.commit = true
	}
	// commit = "allow" does not count: a file that only allows commits approves no
	// command and no patch, so there could never be anything to commit (design
	// m8-d9, Q9).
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

// rejectUnknownKeys returns an error when m holds a key that is not in known.
// The error names the table and gives a fixed reason; it never repeats the key,
// which is text of the file like any other (a key can be as long as an entry,
// and a misspelt key may be a value pasted into the wrong place). table is the
// table's name, or empty at the top.
func rejectUnknownKeys(table string, m map[string]any, known []string) error {
	for k := range m {
		if !slices.Contains(known, k) {
			if table == "" {
				return errors.New("unknown key at the top level (the known keys are commands, commit, patches and paths_deny, in lower case)")
			}
			return fmt.Errorf("unknown key in [%s] (the known keys are %s, in lower case)", table, strings.Join(known, ", "))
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
	if err := rejectUnknownKeys("patches", tbl, filePatchKeys); err != nil {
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
		// The value is not repeated: an error names the key and a fixed reason.
		return errors.New(`patches.level: must be "ask", "edits", "files" or "all" exactly as written`)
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
			return fmt.Errorf("patches.max_lines: must be from %d to %d", FileMaxLinesMin, FileMaxLinesMax)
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
	if err := rejectUnknownKeys("commands", tbl, fileCommandKeys); err != nil {
		return err
	}
	if av, ok := tbl["allow"]; ok {
		list, err := fileStrings("commands.allow", av)
		if err != nil {
			return err
		}
		// One entry at a time, so the error can name the entry's position and
		// never its text.
		for i, s := range list {
			accepted, refused := ParseAllow([]string{s})
			if len(refused) > 0 {
				return refusalError("commands.allow", i, entryReason(refused[0].Reason))
			}
			f.allow = append(f.allow, accepted...)
		}
	}
	if dv, ok := tbl["deny"]; ok {
		list, err := fileStrings("commands.deny", dv)
		if err != nil {
			return err
		}
		for i, s := range list {
			accepted, refused := ParseDeny([]string{s})
			if len(refused) > 0 {
				return refusalError("commands.deny", i, entryReason(refused[0].Reason))
			}
			f.deny = append(f.deny, accepted...)
		}
	}
	return nil
}

// parseFileGlobs reads a list of path globs: the list rules of fileStrings,
// then validateGlob, the check ParsePatchGlobs makes, on every entry. Its
// reasons hold no text of the glob (sizes, counts and the fixed syntax error of
// path.Match only), so they are passed through as they are.
func parseFileGlobs(key string, v any) ([]string, error) {
	list, err := fileStrings(key, v)
	if err != nil {
		return nil, err
	}
	for i, g := range list {
		if reason := validateGlob(g); reason != "" {
			return nil, refusalError(key, i, reason)
		}
	}
	return list, nil
}

// fixedEntryReasons are the reasons of ParseAllow and ParseDeny that are fixed
// text. The one other reason the entry parser gives quotes the entry's word, so
// it is replaced by entryReason.
var fixedEntryReasons = []string{
	refuseEmpty, refuseBareStar, refuseBareStarDen, refuseShell, refuseUnmatchable, refuseFirstGlob,
}

// entryReason returns reason when it is fixed text, and a fixed stand-in for the
// parser's one reason that quotes a word of the entry.
func entryReason(reason string) string {
	if slices.Contains(fixedEntryReasons, reason) {
		return reason
	}
	return "a word is not a valid pattern"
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

// refusalError words one refused entry: the list, the entry's position from 1
// and a reason of fixed text. The entry itself is never repeated: an error names
// where the problem is, never what the file holds (design section 3.1).
func refusalError(key string, index int, reason string) error {
	return fmt.Errorf("%s: entry %d refused: %s", key, index+1, reason)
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
// disk nor the workspace. A zero field never approves anything the file alone
// would not, but the fields differ in what zero means:
//
//   - PathCheck nil: a path-like word an allow wildcard covers is denied.
//   - Roots empty, or holding no absolute path: no absolute word can be placed,
//     so while paths_deny holds an entry every absolute word, and every absolute
//     part of a word, is denied.
//   - Spellings nil: while paths_deny holds an entry, every path-like word is
//     denied, because none can be resolved.
//   - ExtraDeny empty: no config deny entry is added. The file's own deny
//     entries still apply.
//   - AskPaths empty: no config ask path is added. The built-in build and CI
//     list still holds a patch back, which here is a denial.
//
// The first three only narrow. The last two carry the config's own refusals:
// zero adds none of them, so the App must pass the config's values (design
// section 8.2); zero never removes a rule of the file or the built-in list.
type FileEnv struct {
	// PathCheck is the wildcard path check for words an allow entry's wildcard
	// covers (see PathCheck). Nil denies a path-like covered word. paths_deny is
	// not part of it; the decider applies paths_deny to every word itself.
	PathCheck PathCheck
	// Roots are the workspace root as given and as canonical. After
	// filepath.Clean (which removes a doubled slash, a "." segment and a
	// trailing slash), an absolute word or part is placed under a root only when
	// its leading segments equal the root's byte for byte; the rest of the word is
	// kept as written. A root that is not absolute is ignored. While paths_deny
	// holds an entry, an absolute word or part that no root places is denied,
	// whatever Spellings would say:
	//
	//   - one whose leading segments equal a root's only after pathkey.Key (a
	//     case or Unicode-normalisation spelling): Key merges names that a
	//     case-sensitive or normalisation-sensitive volume keeps apart, so the
	//     text may name a sibling folder the agent can create, not the workspace;
	//   - a proper ancestor of a root, compared through pathkey.Key, where the
	//     keyed comparison only adds denials;
	//   - any other absolute path: text cannot prove that it lies outside the
	//     workspace (a firmlink such as /System/Volumes/Data, or a link anywhere
	//     above, gives the root another spelling).
	Roots []string
	// ExtraDeny are the config's deny entries, applied before the file's own.
	ExtraDeny []DenyEntry
	// AskPaths are the config's effective patch_ask_paths. A patch they hold back
	// is denied, since nobody is there to ask. The built-in build and CI list is
	// added by the decider.
	AskPaths []string
	// Spellings returns the workspace-relative spellings of one relative word as
	// a program run in cwd would reach it, with every symlink followed. The
	// decider adds the cleaned spellings itself. cwd is relative to the root, ""
	// for the root itself.
	//
	// The decider calls it only with a relative word, never an absolute one: it
	// places an absolute part itself (see Roots) and passes the placed,
	// root-relative remainder with cwd "". So nothing Spellings returns can
	// approve an absolute word. An implementation (step B, on Workspace.Resolve)
	// must guarantee:
	//
	//   - ok false for every error that is not a plain "does not exist": a link
	//     cycle, a read error, a path the workspace refuses;
	//   - ok false for a word whose resolution leaves the workspace by any
	//     spelling (a link to a folder outside, or to the root by another
	//     spelling), unless it returns the workspace-relative path the word
	//     reaches by file identity. Such a word is never left out of rels;
	//   - every rel relative to the root and slash-separated.
	//
	// The decider can check only the shape of what comes back: a rel that is
	// absolute, or that leads out of the root with ".." after cleaning, denies
	// the command. It cannot tell whether a resolution left the workspace by
	// another spelling, or whether ok was true for an error that was not a plain
	// "does not exist"; those two are the implementation's to keep, and its
	// tests must pin them. Nil denies every path-like word while paths_deny is
	// set. A panic is a denial.
	Spellings func(cwd, word string) (rels []string, ok bool)
}

// FileDecider answers approval requests from a File and a FileEnv. It holds no
// mutable state and is safe for concurrent use as long as FileEnv.PathCheck and
// FileEnv.Spellings are. A nil or zero FileDecider denies everything.
type FileDecider struct {
	cmd       *Policy // allow entries of the file, deny entries of config and file
	patch     *Policy // the file's level, its paths and the ask list
	patchWhy  string  // why no patch is approved; empty when patches are possible
	level     PatchLevel
	globs     []denyGlob
	globCells int64 // the sum over globs of segments plus one (pathsMaxCells)
	globBytes int64 // the sum over globs of bytes plus one (pathsMaxMatchBytes)
	roots     []absRoot
	spell     func(cwd, word string) ([]string, bool)
	commit    bool // the file has commit = "allow"
}

// absRoot is one absolute workspace root, cleaned, with its segments as written
// (segs, the only ones that place a word) and each passed through pathkey.Key
// (keys, which only add denials). The filesystem root has no segments.
type absRoot struct {
	clean string
	segs  []string
	keys  []string
}

// keyedSegments returns the segments of a cleaned absolute path as written and
// as keyed (pathkey.Key on each). "/" has none.
func keyedSegments(abs string) (segs, keys []string) {
	trimmed := strings.Trim(filepath.ToSlash(abs), "/")
	if trimmed == "" {
		return nil, nil
	}
	segs = strings.Split(trimmed, "/")
	keys = make([]string, len(segs))
	for i, s := range segs {
		keys[i] = pathkey.Key(s)
	}
	return segs, keys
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

	d.commit = f.commit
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
		dg := newDenyGlob(g)
		d.globs = append(d.globs, dg)
		// The keyed glob has more segments than the raw one only if Key turns
		// some character into a slash, which is not expected; it can be longer
		// in bytes (ß becomes ss). The larger of the two is counted, so that the
		// bounds hold whatever Key does.
		d.globCells += int64(max(len(dg.rawSegs), len(dg.keyedSegs)) + 1)
		d.globBytes += int64(max(len(dg.raw), len(dg.keyed)) + 1)
	}
	for _, r := range env.Roots {
		if !filepath.IsAbs(r) {
			continue // ignored: with no absolute root, absolute words are denied
		}
		c := filepath.Clean(r)
		if slices.ContainsFunc(d.roots, func(a absRoot) bool { return a.clean == c }) {
			continue
		}
		segs, keys := keyedSegments(c)
		d.roots = append(d.roots, absRoot{clean: c, segs: segs, keys: keys})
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
//     folder that holds one, a word that cannot be placed, a ".." part, an
//     absolute word or part that no workspace root places byte for byte (a
//     folder above the workspace, and the root in another case or
//     normalisation, among them), and a word past the work limits are all
//     denials.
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
// need, worked out once: the glob is validated and split here, not once per
// test.
type denyGlob struct {
	raw        string   // the glob as written
	keyed      string   // pathkey.Key of the glob
	rawSegs    []string // raw split on "/"
	keyedSegs  []string // keyed split on "/"
	rawValid   bool     // validateGlob accepts raw (ParseFile makes it so)
	keyedValid bool     // validateGlob accepts keyed (Key can grow it too long)
	root       string   // the folder root: leading segments up to the first wildcard
	keyedRoot  string   // pathkey.Key of the folder root
	hasRoot    bool
}

// newDenyGlob prepares g. The folder root of `secrets/**` is `secrets`, of
// `a/b/*.pem` is `a/b`, of `**/*.pem` is none, and of a glob with no wildcard
// the whole path.
func newDenyGlob(g string) denyGlob {
	dg := denyGlob{raw: g, keyed: pathkey.Key(g)}
	dg.rawSegs, dg.keyedSegs = strings.Split(dg.raw, "/"), strings.Split(dg.keyed, "/")
	dg.rawValid, dg.keyedValid = validateGlob(dg.raw) == "", validateGlob(dg.keyed) == ""
	n := 0
	for n < len(dg.rawSegs) && !strings.ContainsAny(dg.rawSegs[n], "*?[") {
		n++
	}
	if root := strings.Join(dg.rawSegs[:n], "/"); root != "" {
		dg.root, dg.keyedRoot, dg.hasRoot = root, pathkey.Key(root), true
	}
	return dg
}

// pathCandidate is one candidate path, cleaned, slash-separated and relative to
// the workspace root, as written and keyed, split once for every glob.
type pathCandidate struct {
	text, keyed     string
	segs, keyedSegs []string
}

// newPathCandidate prepares c.
func newPathCandidate(c string) pathCandidate {
	kc := pathkey.Key(c)
	return pathCandidate{text: c, keyed: kc, segs: strings.Split(c, "/"), keyedSegs: strings.Split(kc, "/")}
}

// keyedAddsNothing reports whether the keyed form of a test would read exactly
// the inputs the written form read, so that it cannot add a hit and is skipped.
func (g *denyGlob) keyedAddsNothing(c *pathCandidate) bool {
	return g.keyed == g.raw && c.keyed == c.text
}

// matches reports test 1 alone: the glob matches c as a patch path is matched
// (matchGlob), as written and keyed. A glob that does not parse counts as a
// match, as matchesAskPath counts it, so a bad glob can only deny.
func (g *denyGlob) matches(c *pathCandidate) bool {
	if !g.rawValid || globMatch(g.rawSegs, c.segs) {
		return true
	}
	if g.keyedAddsNothing(c) {
		return false
	}
	return !g.keyedValid || globMatch(g.keyedSegs, c.keyedSegs)
}

// hits reports whether the candidate c is denied by g. Each test is made as
// written and keyed, and a hit in either denies:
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
func (g *denyGlob) hits(c *pathCandidate, skipHolds bool) bool {
	if c.text != "." {
		if g.matches(c) {
			return true
		}
		if g.hasRoot && (within(c.text, g.root) || within(c.keyed, g.keyedRoot)) {
			return true
		}
		if !g.rawValid || reachSegments(g.rawSegs, c.segs) {
			return true
		}
		if !g.keyedAddsNothing(c) && (!g.keyedValid || reachSegments(g.keyedSegs, c.keyedSegs)) {
			return true
		}
	}
	if g.hasRoot && !skipHolds && (holds(c.text, g.root) || holds(c.keyed, g.keyedRoot)) {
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
	return reachSegments(strings.Split(pattern, "/"), strings.Split(name, "/")), true
}

// reachSegments is reachesBelow over a pattern already validated and split.
func reachSegments(pat, name []string) bool {
	b := newBelowMatcher(pat, name)
	return b.below(0, 0, false)
}

// Memo cells of the two matchers below: unknown, then the answer.
const (
	memoUnknown int8 = iota
	memoFalse
	memoTrue
)

// memoAnswer turns a bool into the memo cell that records it.
func memoAnswer(b bool) int8 {
	if b {
		return memoTrue
	}
	return memoFalse
}

// belowMatcher is the recursive part of reachesBelow. Every state is
// memoised, and a `**` is handled as "this segment, or the one after"
// (orBelow) rather than as a loop over every split, so one call visits each
// (pattern position, name position, anchored) state at most twice: its cost
// is linear in len(pat)×len(name), whatever the number of `**` segments.
// calls counts the visits, for the test that pins the bound.
type belowMatcher struct {
	pat, name []string
	memo      []int8 // below: index (p*(len(name)+1)+n)*2+anchored
	memoOr    []int8 // orBelow, indexed the same way
	calls     int
}

// newBelowMatcher allocates the memo for pat against name.
func newBelowMatcher(pat, name []string) *belowMatcher {
	cells := (len(pat) + 1) * (len(name) + 1) * 2
	return &belowMatcher{pat: pat, name: name, memo: make([]int8, cells), memoOr: make([]int8, cells)}
}

// index is the memo index of one state.
func (b *belowMatcher) index(p, n int, anchored bool) int {
	i := (p*(len(b.name)+1) + n) * 2
	if anchored {
		i++
	}
	return i
}

// below reports whether pat[p:] can match a path strictly below name[n:].
// anchored is true once a segment of the pattern that is not only wildcard
// characters has matched a segment of the name. When every segment of name is
// consumed, any segment still left in pat can match something below it.
func (b *belowMatcher) below(p, n int, anchored bool) bool {
	b.calls++
	if n == len(b.name) {
		return anchored && p < len(b.pat)
	}
	if p == len(b.pat) {
		return false
	}
	i := b.index(p, n, anchored)
	if b.memo[i] != memoUnknown {
		return b.memo[i] == memoTrue
	}
	var res bool
	if b.pat[p] == "**" {
		// ** absorbs name[n:k] for some k from n, but never the last segment
		// of name: the rest of the pattern starts at some k < len(name).
		res = b.orBelow(p+1, n, anchored)
	} else if ok, err := path.Match(b.pat[p], b.name[n]); err != nil {
		res = true // validated away already; a doubt denies
	} else {
		res = ok && b.below(p+1, n+1, anchored || strings.Trim(b.pat[p], "*") != "")
	}
	b.memo[i] = memoAnswer(res)
	return res
}

// orBelow reports whether below(q, k, anchored) holds for some k from n up to,
// but not including, len(name): the loop of a `**`, written as a recursion on
// n so that each step is one memoised state.
func (b *belowMatcher) orBelow(q, n int, anchored bool) bool {
	b.calls++
	if n >= len(b.name) {
		return false
	}
	i := b.index(q, n, anchored)
	if b.memoOr[i] != memoUnknown {
		return b.memoOr[i] == memoTrue
	}
	res := b.below(q, n, anchored) || b.orBelow(q, n+1, anchored)
	b.memoOr[i] = memoAnswer(res)
	return res
}

// globMatch reports exactly what matchSegments(pat, name) reports (the matcher
// of matchGlob, which the interactive policy keeps using unchanged), with each
// state memoised. matchSegments tries every split of the name at each `**`,
// which with three `**` and 64 segments is tens of thousands of calls for one
// test; globMatch visits each (pattern position, name position) state at most
// twice, so one test costs at most about 2×(len(pat)+1)×(len(name)+1) segment
// matches. pat must already be validated (validateGlob).
func globMatch(pat, name []string) bool {
	m := newSegMatcher(pat, name)
	return m.match(0, 0)
}

// segMatcher is the memoised state of globMatch. calls counts the visits, for
// the test that pins the bound.
type segMatcher struct {
	pat, name []string
	memo      []int8 // match: index p*(len(name)+1)+n
	memoAny   []int8 // anyFrom, indexed the same way
	calls     int
}

// newSegMatcher allocates the memo for pat against name.
func newSegMatcher(pat, name []string) *segMatcher {
	cells := (len(pat) + 1) * (len(name) + 1)
	return &segMatcher{pat: pat, name: name, memo: make([]int8, cells), memoAny: make([]int8, cells)}
}

// match reports whether pat[p:] matches name[n:] by the rules of matchSegments:
// a run of `**` segments counts as one; a trailing `**` matches one or more
// segments, and one in the middle or at the start matches zero or more.
func (m *segMatcher) match(p, n int) bool {
	m.calls++
	if p == len(m.pat) {
		return n == len(m.name)
	}
	i := p*(len(m.name)+1) + n
	if m.memo[i] != memoUnknown {
		return m.memo[i] == memoTrue
	}
	var res bool
	if m.pat[p] == "**" {
		q := p
		for q+1 < len(m.pat) && m.pat[q+1] == "**" {
			q++
		}
		if q == len(m.pat)-1 {
			res = n < len(m.name)
		} else {
			res = m.anyFrom(q+1, n)
		}
	} else if n < len(m.name) {
		ok, err := path.Match(m.pat[p], m.name[n])
		res = err == nil && ok && m.match(p+1, n+1)
	}
	m.memo[i] = memoAnswer(res)
	return res
}

// anyFrom reports whether match(q, k) holds for some k from n to len(name)
// inclusive: the loop of a `**` that is not the last segment, written as a
// recursion on n so that each step is one memoised state.
func (m *segMatcher) anyFrom(q, n int) bool {
	m.calls++
	i := q*(len(m.name)+1) + n
	if m.memoAny[i] != memoUnknown {
		return m.memoAny[i] == memoTrue
	}
	res := m.match(q, n) || (n < len(m.name) && m.anyFrom(q, n+1))
	m.memoAny[i] = memoAnswer(res)
	return res
}

// Work limits of paths_deny for one command (design section 2.6). A word, a
// candidate or a command past one of them is denied, never checked in part, so
// the work of one decision is bounded whatever the agent writes.
const (
	// pathsWordMaxBytes is the longest argv element or working folder read.
	pathsWordMaxBytes = 4096
	// pathsWordMaxSeparators is the most `=`, `:`, `@` and `,` one element may
	// hold. It bounds its parts (wordParts) at four times that plus four.
	pathsWordMaxSeparators = 31
	// pathsMaxSegments is the most segments one candidate may have.
	pathsMaxSegments = 64
	// pathsMaxTests is the most candidate-and-glob tests one command may need.
	pathsMaxTests = 1 << 18
	// pathsMaxCells and pathsMaxMatchBytes bound the matching work of one
	// command, which has two parts. A test of a candidate of n segments
	// against a glob of p segments costs (p+1)×(n+1) cells: each matcher of
	// the test (globMatch and the reach test, as written and keyed) visits at
	// most a small fixed number of states per cell. Each state matches at most
	// one glob segment against one candidate segment with path.Match, whose
	// cost grows with the product of the two lengths, so all the segment
	// matches of one test cost at most a fixed multiple of (bytes of the glob
	// + 1)×(bytes of the candidate + 1), counted against pathsMaxMatchBytes.
	// Past either limit the command is denied. Section 2.6 of the design
	// states the measured worst case of each.
	pathsMaxCells      = 1 << 22
	pathsMaxMatchBytes = 1 << 30
)

// pathsBudget is the work one command has spent on paths_deny so far, against
// pathsMaxTests, pathsMaxCells and pathsMaxMatchBytes. It lives for one call of
// pathsReason. The sums are int64 so that they cannot wrap on a 32-bit build.
type pathsBudget struct {
	tests int
	cells int64
	bytes int64
}

// pathsReason applies paths_deny to the working folder and to every element of
// argv, and returns the reason of the first denial, or "" when none. With no
// paths_deny entry it does nothing. See wordReason for the rule on a word.
func (d *FileDecider) pathsReason(cwd string, argv []string) string {
	if len(d.globs) == 0 {
		return ""
	}
	var budget pathsBudget
	if reason := d.folderReason(cwd, &budget); reason != "" {
		return reason
	}
	for _, w := range argv {
		if reason := d.wordReason(cwd, w, &budget); reason != "" {
			return reason
		}
	}
	return ""
}

// candidateReason applies the globs to one candidate c of the word or folder
// that label names, and returns the reason of a denial, or "". A candidate
// past pathsMaxSegments, or a command past pathsMaxTests or pathsMaxCells, is
// denied before any glob is tried on it.
func (d *FileDecider) candidateReason(label, c string, skipHolds bool, budget *pathsBudget) string {
	if strings.Count(c, "/")+1 > pathsMaxSegments {
		return fmt.Sprintf("%s has a path of more than %d segments, which paths_deny does not read", label, pathsMaxSegments)
	}
	budget.tests += len(d.globs)
	if budget.tests > pathsMaxTests {
		return fmt.Sprintf("the command needs more than %d path tests, which paths_deny does not make", pathsMaxTests)
	}
	pc := newPathCandidate(c)
	budget.cells += d.globCells * int64(max(len(pc.segs), len(pc.keyedSegs))+1)
	if budget.cells > pathsMaxCells {
		return fmt.Sprintf("the command needs more path matching than the limit of %d cells, which paths_deny does not do", pathsMaxCells)
	}
	budget.bytes += d.globBytes * int64(max(len(pc.text), len(pc.keyed))+1)
	if budget.bytes > pathsMaxMatchBytes {
		return fmt.Sprintf("the command needs more path matching than the limit of %d bytes, which paths_deny does not do", pathsMaxMatchBytes)
	}
	if g, hit := d.denied(&pc, skipHolds); hit {
		return fmt.Sprintf("%s matches paths_deny %s", label, quoteText(g))
	}
	return ""
}

// folderReason applies paths_deny to the working folder as a candidate in its
// own right, in every spelling. Test 3 (a folder that holds a denied folder)
// is not applied when the folder as given is the root, "" or ".": the usual
// working folder is the root, and every command would be denied whenever a glob
// has a folder root. A link to the root is not the root as given, so test 3
// applies to its resolved spelling `.`.
func (d *FileDecider) folderReason(cwd string, budget *pathsBudget) string {
	label := "working folder " + quoteText(cwd)
	if len(cwd) > pathsWordMaxBytes {
		return fmt.Sprintf("%s is longer than %d bytes, which paths_deny does not read", label, pathsWordMaxBytes)
	}
	if hasDotDotPart(cwd) {
		return label + " has a \"..\" part, which paths_deny cannot place"
	}
	atRoot := cwd == "" || cwd == "."
	rels := []string{"."}
	if !atRoot {
		var ok bool
		if rels, ok = d.candidates("", cwd); !ok {
			return label + " cannot be placed"
		}
	}
	for _, c := range rels {
		if reason := d.candidateReason(label, c, atRoot, budget); reason != "" {
			return reason
		}
	}
	return ""
}

// wordReason applies paths_deny to one argv element. Every part of the word is
// a candidate (wordParts), in every spelling, and the first failure denies:
//
//   - a word past pathsWordMaxBytes or pathsWordMaxSeparators;
//   - a word that holds a percent escape (`%` and two hex digits), and a part
//     that starts with "file:" in any case: a URL reader decodes the first and
//     opens the second, so neither can be matched as written;
//   - a ".." in the word or any part, as a component or glued after other text
//     (hasGluedDotDot: `-cvC..`, `-xC../x`). Resolve and path.Clean cut a ".."
//     as text before the disk is walked, so `alias/../key` would read as `key`
//     while the program follows `alias` first, and a glued `..` is a folder
//     above the workspace that no part yields as a path of its own;
//   - an absolute part that no workspace root places byte for byte
//     (absoluteReason): a folder above the workspace, the filesystem root
//     included (`-C/abs/parent`), a case or normalisation spelling of a root,
//     and every other absolute path, since text cannot prove one lies outside
//     the workspace. A part is absolute only in the forms wordParts yields: the
//     whole word, the text after a separator, the text after a `-X` prefix, and
//     the text from the first `/` of a single-dash word;
//   - a part that cannot be placed (candidates);
//   - a candidate that a glob denies (denyGlob.hits), or one past the limits
//     of candidateReason.
func (d *FileDecider) wordReason(cwd, w string, budget *pathsBudget) string {
	label := quoteText(w)
	if len(w) > pathsWordMaxBytes {
		return fmt.Sprintf("%s is longer than %d bytes, which paths_deny does not read", label, pathsWordMaxBytes)
	}
	if countPartSeparators(w) > pathsWordMaxSeparators {
		return fmt.Sprintf(`%s holds more than %d of "=", ":", "@" and ",", which paths_deny does not read`, label, pathsWordMaxSeparators)
	}
	// A program that reads a URL decodes it, so a path written in percent
	// escapes (`file:///work/proj/ws/%73ecrets/key`, `%2e%2e` for "..") reaches a
	// folder no glob and no `..` test sees as written. No spelling of the word
	// can be matched without decoding as that program would, so the word is
	// denied (review 5-s2, W2).
	if holdsPercentEscape(w) {
		return label + " holds a percent-encoded byte, which paths_deny cannot read"
	}
	parts := wordParts(w)
	for _, p := range parts {
		if hasFileURLPrefix(p) {
			return label + ` is or holds a "file:" URL, which paths_deny cannot read`
		}
	}
	for _, p := range parts {
		if hasGluedDotDot(p) {
			return label + " has a \"..\" part, which paths_deny cannot place"
		}
	}
	for _, p := range parts {
		if reason := d.absoluteReason(label, p); reason != "" {
			return reason
		}
	}
	for _, p := range parts {
		rels, ok := d.candidates(cwd, p)
		if !ok {
			return label + " cannot be placed"
		}
		for _, c := range rels {
			if reason := d.candidateReason(label, c, false, budget); reason != "" {
				return reason
			}
		}
	}
	return ""
}

// absoluteReason returns why the absolute part p of the word that label names
// is denied, or "" when p is relative or a workspace root places it byte for
// byte (placeAbs). An absolute part that no root places is denied: with no
// absolute root known; when it is a folder above a root (it holds the
// workspace, and so every denied folder in it); when it spells a root in
// another case or normalisation (on a case-sensitive or normalisation-sensitive
// volume that is a different folder, which the agent may have created and
// filled with links); and otherwise because it lies outside the workspace by its
// text only. Text cannot prove that last one: a firmlink
// (/System/Volumes/Data/...) or a link anywhere above the root can name the
// workspace from outside it. Step B's Spellings never sees such a part, so it
// cannot widen this.
func (d *FileDecider) absoluteReason(label, p string) string {
	if !filepath.IsAbs(p) {
		return ""
	}
	if len(d.roots) == 0 {
		return label + " is an absolute path and no workspace root is known, so paths_deny cannot place it"
	}
	switch _, where := d.placeAbs(p); where {
	case absAbove:
		return label + " is a folder above the workspace, which paths_deny cannot guard"
	case absRespelled:
		return label + " is another spelling of the workspace (case or Unicode normalisation), which paths_deny cannot place"
	case absOutside:
		return label + " is an absolute path outside the workspace, which paths_deny cannot place"
	case absPlaced:
		return "" // the placed remainder is tested as a candidate (candidates)
	}
	return label + " cannot be placed" // an absPlacement this switch does not know
}

// absPlacement is what placeAbs found for one absolute path.
type absPlacement int

const (
	// absOutside: no root places the path, and it is neither a folder above a
	// root nor a root in another spelling.
	absOutside absPlacement = iota
	// absPlaced: the leading segments equal a root's byte for byte.
	absPlaced
	// absAbove: the path is a proper ancestor of a root, compared keyed.
	absAbove
	// absRespelled: the leading segments equal a root's only once keyed.
	absRespelled
)

// placeAbs places the absolute path abs against every workspace root, after
// filepath.Clean (which removes a doubled slash, a "." segment and a trailing
// slash). In order:
//
//  1. absAbove when abs is a proper ancestor of any root, its segments compared
//     through pathkey.Key, the filesystem root included. Keying here can only
//     add a denial.
//  2. absPlaced when abs's leading segments equal some root's byte for byte.
//     rels holds, per root that places abs, the remaining segments as written
//     ("." for the root itself). Only text equal to a root's is placed: the
//     root as given and as canonical are both the workspace, so a path that
//     starts with either's exact text names it.
//  3. absRespelled when abs's leading segments equal a root's only through
//     pathkey.Key. Key merges names that one filesystem may keep apart (ß and
//     ss, or WS and ws on a case-sensitive volume), so such a path may be a
//     sibling of the workspace, and placing it would test the glob on the
//     wrong folder and turn a denial into an approval. It is denied instead,
//     so keying here too can only add a denial.
//  4. absOutside otherwise.
//
// rels is empty unless the answer is absPlaced.
func (d *FileDecider) placeAbs(abs string) (rels []string, where absPlacement) {
	segs, keys := keyedSegments(filepath.Clean(abs))
	for _, r := range d.roots {
		if len(keys) < len(r.keys) && slices.Equal(keys, r.keys[:len(keys)]) {
			return nil, absAbove
		}
	}
	respelled := false
	for _, r := range d.roots {
		if len(segs) < len(r.segs) {
			continue
		}
		if slices.Equal(segs[:len(r.segs)], r.segs) {
			rel := "."
			if rest := segs[len(r.segs):]; len(rest) > 0 {
				rel = strings.Join(rest, "/")
			}
			if !slices.Contains(rels, rel) {
				rels = append(rels, rel)
			}
		} else if slices.Equal(keys[:len(r.keys)], r.keys) {
			respelled = true
		}
	}
	switch {
	case len(rels) > 0:
		return rels, absPlaced
	case respelled:
		return nil, absRespelled
	}
	return nil, absOutside
}

// denied returns the first paths_deny glob that candidate c hits.
func (d *FileDecider) denied(c *pathCandidate, skipHolds bool) (glob string, hit bool) {
	for i := range d.globs {
		if d.globs[i].hits(c, skipHolds) {
			return d.globs[i].raw, true
		}
	}
	return "", false
}

// hasDotDotPart reports whether s, split on "/", has a component that is
// exactly "..". It is the rule for a working folder and a patch path, which
// carry no flag letters; a command word takes hasGluedDotDot.
func hasDotDotPart(s string) bool {
	return slices.Contains(strings.Split(s, "/"), "..")
}

// hasGluedDotDot reports whether w holds a ".." that a program may read as the
// parent folder, glued to other text or not. w is cut into pieces at every byte
// that is not an ASCII letter, a digit, ".", "_", "~" or "-" (isDotDotPieceByte),
// and a piece counts when it ends with ".." and is not made of dots alone. So it
// catches "..", "../x", "a/..", "--dir=a/../..", and a ".." glued after any
// number of flag letters ("-cvC..", "-xC../x", "-Wl,-L..,-lz"), where no reading
// of the cluster can tell that the letters end before the dots. It also catches
// a ".." that a program reads from inside a longer value, which the cuts at "/",
// "=", ":", "@" and "," alone missed: whatever follows it in the value, a space,
// a tab, a newline, ";", "|", "+", "&", ")" or any other byte, ends the piece
// (`-ldflags=-extldflags -L.. -lz`, `VPATH=.. src`, `+cd ..|w ws/secrets/k`).
// A piece of three or more dots alone ("...", "./...") names a plain file and
// does not count, and neither does ".." with piece bytes after it in the same
// piece ("a..b", "HEAD~5..HEAD").
//
// Why the cut set is the complement of a short allow set and not a list of
// separators: a list of the characters a program may treat as a break is never
// complete (reviews 5-s2, W1), so every byte that is not plainly part of a name
// or a flag ends the piece, and the rule errs toward denying. A byte of 0x80 or
// more cuts as well.
//
// Cost: a false denial, while paths_deny is set, for a piece that only ends
// with ".." as text: a git range open on the right ("HEAD~5..", "main..."), a
// file or folder name that ends with "..", and any word that holds a "..", an
// ellipsis ("..." after a letter) or a run of dots at the end of a piece, as
// prose does: a commit message "wait.. what" or "loading..." under `git commit
// -m`. Each has a spelling that avoids the rule.
func hasGluedDotDot(w string) bool {
	start := 0
	for i := 0; i <= len(w); i++ {
		if i < len(w) && isDotDotPieceByte(w[i]) {
			continue
		}
		piece := w[start:i]
		if piece == ".." || (strings.HasSuffix(piece, "..") && strings.Trim(piece, ".") != "") {
			return true
		}
		start = i + 1
	}
	return false
}

// holdsPercentEscape reports whether w holds a "%" followed by two hex digits,
// the escape a URL reader decodes.
func holdsPercentEscape(w string) bool {
	for i := 0; i+2 < len(w); i++ {
		if w[i] == '%' && isHexDigit(w[i+1]) && isHexDigit(w[i+2]) {
			return true
		}
	}
	return false
}

// isHexDigit reports whether b is an ASCII hex digit, either case.
func isHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

// hasFileURLPrefix reports whether the part p starts with "file:", in any case.
// Parts come from wordParts, so a URL given as a flag value (`--url=file:///x`),
// after another separator or after a `-X` prefix is read too.
func hasFileURLPrefix(p string) bool {
	return len(p) >= len("file:") && strings.EqualFold(p[:len("file:")], "file:")
}

// isDotDotPieceByte reports whether b stays inside a piece of hasGluedDotDot:
// an ASCII letter or digit, ".", "_", "~" or "-". Every other byte, "/" and the
// four part separators among them, ends the piece.
func isDotDotPieceByte(b byte) bool {
	switch {
	case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9':
		return true
	}
	return b == '.' || b == '_' || b == '~' || b == '-'
}

// wordParts returns the parts of one argv element that can carry a path inside
// other text, none of them empty, the whole word first:
//
//   - the whole word;
//   - the text after each `=`, `:`, `@` and `,` in it (`--out=secrets/x`,
//     `dd if=secrets/key`, `git show HEAD:secrets/key`, `git show :secrets/key`,
//     `curl -d @secrets/key`, `-Wl,/abs/lib`);
//   - for each of those that is a single-dash word (a dash, then anything but a
//     dash) holding a `/`, the text from its first `/` on. A short-option
//     cluster can carry a glued value after any number of flag letters
//     (`tar -cC/abs/dir`, `tar -xOf/abs/x.tar`, `grep -rf/abs/key`), and no
//     reading of the cluster can tell where the letters end, so the text from
//     the first `/` is always tried: it is absolute, so it is placed or denied
//     (absoluteReason). A `/` further on cannot start the value, because the
//     text before it already holds a `/`, which is not a flag letter;
//   - each of the parts above with a two-character prefix removed when it
//     starts with a dash, a dash and one other character (`-Csecrets`,
//     `-fsecrets/key`; also `--stat`, which leaves `stat`).
//
// An empty part is dropped and never cleaned: path.Clean("") is ".", the root,
// which test 3 denies, so an empty text after a trailing separator, or an empty
// remainder of a prefix strip (`-v`, `-r`, `--`), must not become a candidate.
// The whole word is still one: `--` and `-v` clean to themselves. The cost of
// reading every word as a path is a false denial for text that only looks like
// one; the cost of the cluster rule is that a single-dash word holding a
// relative path with a `/` (`-Iinclude/sub`, `-run=TestA/b`, `-o./bin/x`) also
// yields an absolute part (`/sub`, `/b`, `/bin/x`) that lies outside the
// workspace and is denied.
func wordParts(w string) []string {
	base := []string{w}
	for i := 0; i < len(w); i++ {
		if isPartSeparator(w[i]) {
			base = append(base, w[i+1:])
		}
	}
	for _, s := range slices.Clone(base) {
		if len(s) > 1 && s[0] == '-' && s[1] != '-' {
			if i := strings.IndexByte(s, '/'); i >= 0 {
				base = append(base, s[i:])
			}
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

// isPartSeparator reports whether b is one of the characters after which
// wordParts reads a new part: `=`, `:`, `@` and `,`.
func isPartSeparator(b byte) bool {
	return b == '=' || b == ':' || b == '@' || b == ','
}

// countPartSeparators counts the bytes of w that isPartSeparator accepts.
func countPartSeparators(w string) int {
	n := 0
	for i := 0; i < len(w); i++ {
		if isPartSeparator(w[i]) {
			n++
		}
	}
	return n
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
// of which are tried: for a relative part, the cleaned part and the same joined
// to cwd when cwd is not the root (a program reads a relative word from where it
// runs); for an absolute part, its remainder under each root that places it
// byte for byte (placeAbs); and, for either, what FileEnv.Spellings resolves.
// Spellings gets the relative part with cwd, or each placed remainder with cwd
// "", and never an absolute word. ok is false when the part cannot be placed: an
// absolute part no root places byte for byte, Spellings says so, Spellings is
// nil and the part looks like a
// path, or a spelling leads out of the root (absolute, or ".." after cleaning),
// which only a Spellings that breaks its contract returns. No candidate is ever
// empty: an empty resolved spelling is the root `.`.
func (d *FileDecider) candidates(cwd, part string) (rels []string, ok bool) {
	escaped := false
	add := func(rel string) {
		rel = filepath.ToSlash(rel)
		if rel == "" {
			rel = "."
		}
		rel = path.Clean(rel)
		if rel == ".." || strings.HasPrefix(rel, "../") || strings.HasPrefix(rel, "/") {
			escaped = true // leads out of the root: denied, never dropped
			return
		}
		if !slices.Contains(rels, rel) {
			rels = append(rels, rel)
		}
	}
	spellCwd, words := cwd, []string{part}
	if filepath.IsAbs(part) {
		placed, where := d.placeAbs(part)
		if where != absPlaced {
			return nil, false
		}
		spellCwd, words = "", placed
		for _, r := range placed {
			add(r)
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
		return rels, !escaped
	}
	for _, w := range words {
		resolved, placed := d.spell(spellCwd, w)
		if !placed {
			return nil, false
		}
		for _, r := range resolved {
			add(r)
		}
	}
	if escaped {
		return nil, false
	}
	return rels, true
}

// ── Code-Running Forms ──────────────────────────────────────────────────────

// codeRunningForms is the guard against known spellings of an argument that
// makes a program run another program. Command denies any command that carries
// one, whatever allow entry covers it. The forms (all documented from each
// tool's own help, not run):
//
//   - any program: `-exec`, `-execdir`, `-ok`, `-okdir`, `-vettool`,
//     `-toolexec`, `-extld` and `-extar` after one or two dashes, as the
//     element or as a prefix of it (so `--exec-path` and `-extldflags` are
//     denied too); and the long options of codeRunningForms.long, as the
//     element, as `=value`, or abbreviated: git and GNU tar accept any
//     unambiguous prefix of a long option, so an element `--name` or
//     `--name=value` whose name is a prefix of one of them is denied (`--exe`,
//     `--extc`, `--to-comm`, `--use-compress`, `--checkpoint-act`,
//     `--open-files`, `--tree`, `--rsync`; also `--check`, `--config`,
//     `--info`, `--to`, `--index`, `--commit`, `--env`, false denials on the
//     safe side);
//   - git: a single-dash cluster holding `x` with `rebase` or `difftool` among
//     the elements, one holding `O` with `grep`, one holding `u` with `clone`
//     or `ls-remote`, one holding `d` or `b` with `instaweb`, the element `-c`
//     and a glued `-c<name>=<value>`, the element `config` (it can arm a
//     program for later runs: `core.fsmonitor`, `core.sshCommand`,
//     `alias.x=!cmd`), and the adjacent words `submodule foreach` and
//     `bisect run`;
//   - tar: a single-dash cluster holding `I` or `F`, and the first argument read
//     as a cluster, since tar takes its options without a dash;
//   - rsync: a single-dash cluster holding `e`;
//   - go: the elements `run`, `generate` and `tool`; any element holding
//     `-extld` or `-extar`, which reach the linker inside a flag value
//     (`-ldflags=-extld=x`); and `env` with a flag named `w` or `u` in any
//     form the flag package reads (`-w`, `--w`, `-w=true`), since it writes the
//     go env file, which arms later runs (`GOFLAGS=-toolexec=x`).
//
// A program is found as splitArgv finds it: the first element of each segment,
// by its base name. No list is complete and this one is not a sandbox: it holds
// the forms named above and nothing else. It does not cover `sed`'s `e`
// command, `awk`'s `system()`, an interpreter's one-liner, `make`, a package
// manager's scripts, a Go command whose program name is not exactly `go`
// (`go1.22`), or a program that is armed by a file it reads (a repository's own
// configuration): an entry that allows such a program is as open as one for a
// shell.
//
// The table below holds the forms that apply to any program; the forms tied to
// one program are in segmentRunsProgram.
var codeRunningForms = struct {
	// prefixes are the flag names matched after one or two dashes, by prefix.
	prefixes []string
	// long are the long options matched as the whole element, as the option and
	// "=value", or by any prefix of the option's name (see runsProgramFlag).
	long []string
}{
	prefixes: []string{"exec", "execdir", "ok", "okdir", "vettool", "toolexec", "extld", "extar"},
	long: []string{
		// git
		"--exec", "--extcmd", "--open-files-in-pager", "--config-env",
		"--upload-pack", "--receive-pack",
		// git filter-branch: each filter is shell text git evaluates.
		"--tree-filter", "--index-filter", "--msg-filter", "--env-filter",
		"--commit-filter", "--parent-filter", "--tag-name-filter", "--setup",
		// git send-email, git instaweb: a program to run.
		"--smtp-server", "--httpd", "--browser",
		// tar
		"--to-command", "--use-compress-program", "--checkpoint-action",
		"--info-script", "--new-volume-script", "--rsh-command", "--rmt-command",
		// rsync
		"--rsh", "--rsync-path",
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
		for _, e := range args {
			// -c alone takes the next element; a glued -c<name>=<value> is
			// denied too, whether or not this git accepts it.
			if e == "-c" || (strings.HasPrefix(e, "-c") && strings.Contains(e, "=")) {
				return e, true
			}
		}
		if has("config") {
			return "config", true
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
		if has("clone") || has("ls-remote") {
			if e, ok := firstWithShortFlag(args, 'u'); ok {
				return e, true
			}
		}
		if has("instaweb") {
			// -d is --httpd and -b is --browser.
			for _, letter := range []rune{'d', 'b'} {
				if e, ok := firstWithShortFlag(args, letter); ok {
					return e, true
				}
			}
		}
		for i := 0; i+1 < len(args); i++ {
			if (args[i] == "submodule" && args[i+1] == "foreach") || (args[i] == "bisect" && args[i+1] == "run") {
				return args[i] + " " + args[i+1], true
			}
		}
	case "tar":
		for _, letter := range []rune{'I', 'F'} {
			if e, ok := firstWithShortFlag(args, letter); ok {
				return e, true
			}
		}
		// The first argument is read as a cluster even without a dash.
		if len(args) > 0 && !strings.HasPrefix(args[0], "--") && strings.ContainsAny(args[0], "IF") {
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
			// The linker's -extld and -extar name a program, and reach it inside
			// a flag value too: -ldflags=-extld=x, -ldflags="-s -extld x".
			// -extldflags is caught as well (it can carry -fuse-ld=<program>).
			if strings.Contains(e, "-extld") || strings.Contains(e, "-extar") {
				return e, true
			}
		}
		if has("env") {
			// The flag package reads -w and --w alike, and a boolean flag takes
			// a glued value: -w=true, -w=1, --u=t.
			for _, e := range args {
				if goFlagName(e) == "w" || goFlagName(e) == "u" {
					return "env " + e, true
				}
			}
		}
	}
	return "", false
}

// runsProgramFlag reports whether one element is a code-running form that
// applies to any program. A double-dash element is matched against the long
// list by prefix: its name (the text after "--" and before any "=") denies
// when it is not empty and some long option starts with it, because git and GNU
// tar take any unambiguous abbreviation of a long option.
func runsProgramFlag(e string) bool {
	if rest, ok := strings.CutPrefix(e, "-"); ok {
		rest = strings.TrimPrefix(rest, "-")
		for _, f := range codeRunningForms.prefixes {
			if strings.HasPrefix(rest, f) {
				return true
			}
		}
	}
	if rest, ok := strings.CutPrefix(e, "--"); ok {
		name, _, _ := strings.Cut(rest, "=")
		if name != "" {
			for _, f := range codeRunningForms.long {
				if strings.HasPrefix(f, "--"+name) {
					return true
				}
			}
		}
	}
	return false
}

// goFlagName returns the name of a flag as Go's flag package reads it: the text
// after one or two dashes and before any "=". It returns "" for an element that
// is not a flag. "-w", "--w", "-w=true" and "--w=1" all give "w".
func goFlagName(e string) string {
	rest, ok := strings.CutPrefix(e, "-")
	if !ok {
		return ""
	}
	rest = strings.TrimPrefix(rest, "-")
	name, _, _ := strings.Cut(rest, "=")
	return name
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
			pc := newPathCandidate(c)
			for i := range d.globs {
				if d.globs[i].matches(&pc) {
					return fmt.Sprintf("%s matches paths_deny %s", quoteText(s), quoteText(d.globs[i].raw))
				}
			}
		}
	}
	return ""
}

// ── Commits ─────────────────────────────────────────────────────────────────

// The fixed reasons of a commit answer (design m8-d9, section 5.3). None quotes
// the branch.
const (
	commitAllowReason   = `allowed by commit = "allow"`
	commitNoKeyReason   = `not approved by the approval file: commit is not allowed (the file has no commit = "allow")`
	commitWorktreeWhy   = `not approved by the approval file: commit = "allow" applies only to a run that created its own --worktree, on its own branch`
	commitProtectedWhy  = "not approved by the approval file: the branch is a protected name"
	commitNoFilesReason = "not approved by the approval file: the commit lists no files"
)

// protectedBranches are the five branch names the project never commits on
// headless, compared case-insensitively (m8-d5 design, the branch names).
var protectedBranches = []string{"main", "master", "staging", "development", "develop"}

// Commit answers a commit request: files are the paths the commit holds (as the
// tool lists them, workspace-relative), branch is the branch it lands on, and
// kirschWorktree says whether the run created its own --worktree and branch is
// the branch Kirsch made for it (the App works that out; see fileAnswer). It
// approves only when every one of these holds, and the first failure is the
// denial:
//
//   - the file has commit = "allow";
//   - kirschWorktree is true (the main checkout, a branch the user made, a
//     worktree the user made by hand or one this run reused are all false, whatever
//     the branch is called);
//   - the branch is not main, master, staging, development or develop in any case;
//   - the commit holds at least one file, and none matches paths_deny.
//
// The zero decider denies. A panic is a denial.
func (d *FileDecider) Commit(files []string, branch string, kirschWorktree bool) (ans FileAnswer) {
	defer func() {
		if recover() != nil {
			ans = denyAnswer("not approved by the approval file: the decision failed")
		}
	}()
	return d.decideCommit(files, branch, kirschWorktree)
}

// decideCommit is Commit without the recover (see decideCommand).
func (d *FileDecider) decideCommit(files []string, branch string, kirschWorktree bool) FileAnswer {
	if d == nil || !d.commit {
		return denyAnswer(commitNoKeyReason)
	}
	if !kirschWorktree || branch == "" {
		return denyAnswer(commitWorktreeWhy)
	}
	for _, p := range protectedBranches {
		if strings.EqualFold(branch, p) {
			return denyAnswer(commitProtectedWhy)
		}
	}
	if len(files) == 0 {
		return denyAnswer(commitNoFilesReason)
	}
	for _, f := range files {
		if reason := d.patchFileReason(PatchFile{Path: f}); reason != "" {
			return denyAnswer("denied by the approval file: " + reason)
		}
	}
	return FileAnswer{Allow: true, Reason: commitAllowReason}
}
