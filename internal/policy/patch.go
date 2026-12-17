package policy

import (
	"fmt"
	"path"
	"strings"
	"sync/atomic"

	"github.com/djm56/kirsch/internal/pathkey"
)

// This file holds patch approval levels (plan amendment 115 (6), built in
// amendment 119): the four levels, the glob lists that refine them, the
// description of a patch that ForPatch decides from, and the glob syntax of the
// path lists. The only package of ours it imports is internal/pathkey, a leaf
// that gives every layer the same key for one file's spellings; the caller turns
// a parsed patch into a PatchDescription.

// PatchLevel is how much of a patch the policy approves without asking.
type PatchLevel uint8

// The four patch levels, from the strictest. The zero value is PatchAsk, so a
// Policy that was never given rules asks for every patch, as it always did.
const (
	// PatchAsk asks for every patch. It is the default and today's behaviour.
	PatchAsk PatchLevel = iota
	// PatchEdits approves a patch that only changes existing files.
	PatchEdits
	// PatchFiles approves changes and new files; a delete and a rename ask.
	PatchFiles
	// PatchAll approves every operation, still subject to the refinements.
	PatchAll
)

// PatchLevelNames are the level names a config file or /patches may use, in the
// order of the levels.
var PatchLevelNames = []string{"ask", "edits", "files", "all"}

// String returns the level's name, or "ask" for a value that is not a level.
func (l PatchLevel) String() string {
	if int(l) < len(PatchLevelNames) {
		return PatchLevelNames[l]
	}
	return PatchLevelNames[PatchAsk]
}

// ParsePatchLevel reads a level name, exactly as written in lower case. ok is
// false for anything else, an empty string included.
func ParsePatchLevel(s string) (PatchLevel, bool) {
	for i, n := range PatchLevelNames {
		if s == n {
			return PatchLevel(i), true
		}
	}
	return PatchAsk, false
}

// patchLevels maps a stored value to its level. AtomicPatchLevel.Load indexes it
// instead of converting the stored integer, so no narrowing conversion exists
// and a value past the end cannot become a level.
var patchLevels = [...]PatchLevel{PatchAsk, PatchEdits, PatchFiles, PatchAll}

// AtomicPatchLevel holds a PatchLevel that goroutines may read and set at once.
//
// The zero value holds PatchAsk. Store keeps only the four levels, and Load reads
// any other stored value as PatchAsk, so the type fails closed: no value it holds
// reads as a level above ask unless that level was stored. Every reader of a
// shared patch level goes through Load, the one place the stored integer becomes
// a PatchLevel. Like the sync/atomic types it wraps, it must not be copied after
// first use (go vet's copylocks check reports a copy).
type AtomicPatchLevel struct {
	// v is the stored level as an integer, since sync/atomic has no 8-bit type.
	// Only Store writes it, and only Load turns it back into a PatchLevel.
	v atomic.Uint32
}

// Load returns the level held now, or PatchAsk when the stored value is not one
// of the four levels.
func (a *AtomicPatchLevel) Load() PatchLevel {
	if v := a.v.Load(); v < uint32(len(patchLevels)) {
		return patchLevels[v]
	}
	return PatchAsk
}

// Store sets the level. A value that is not one of the four levels is stored as
// PatchAsk.
func (a *AtomicPatchLevel) Store(l PatchLevel) {
	if l > PatchAll {
		l = PatchAsk
	}
	a.v.Store(uint32(l))
}

// PatchOp is the operation a patch performs on one file.
type PatchOp uint8

// The four operations of a file in a patch.
const (
	PatchModify PatchOp = iota
	PatchCreate
	PatchDelete
	PatchRename
)

// PatchFile describes one file of a patch for ForPatch.
type PatchFile struct {
	// Op is the operation. A value that is not one of the four asks.
	Op PatchOp
	// Path is the workspace-relative path with forward slashes: the file for a
	// modify, create or delete, and the new path for a rename.
	Path string
	// OldPath is the rename source, and empty for every other operation.
	OldPath string
	// Aliases are other workspace-relative spellings of the same files, such as
	// the paths left after symlinks are followed. A path list is matched against
	// each of them as well, so a link cannot carry a file past a list.
	Aliases []string
	// ModeChange is true when the patch changes the file's mode, or creates it
	// with an execute bit. A mode change asks at every level: setting an
	// executable bit can make a file run that did not before.
	ModeChange bool
}

// PatchDescription is what ForPatch decides from: the files of a patch and the
// number of lines it changes.
type PatchDescription struct {
	// Files lists every file the patch touches. An empty list asks.
	Files []PatchFile
	// ChangedLines is the lines this one patch changes, over every file. For a
	// modify or a create it is the added lines plus the removed lines, so a line
	// that is replaced counts twice. For a delete it is every line of the file as
	// it is on disk, whatever hunks the patch carries, since a delete removes the
	// whole file; a rename counts its edits as a modify does, plus the lines of a
	// file at the new path that it replaces. It is a count for this patch alone,
	// never a total across patches.
	ChangedLines int
}

// DefaultPatchAutoMaxLines is the built-in patch_auto_max_lines.
const DefaultPatchAutoMaxLines = 200

// defaultPatchAskPaths is the built-in part of patch_ask_paths: build, CI and
// tooling files that run code on their own, which an allowlisted command, a git
// hook, an editor or a CI run executes. Every entry carries a leading "**/", so a
// nested copy is held as well as the root one: a nested Makefile runs through
// `make -C`, a nested package.json or Cargo.toml through a workspace, a nested
// conftest.py or scripts/ folder through the test runner or a build step, and a
// stray nested file asking costs one card at worst. They are matched as written
// and after pathkey.Key, which folds case and Unicode normalisation; either match
// asks (see matchesAskPath).
//
// The list is a guard against the common files, not a complete one.
var defaultPatchAskPaths = []string{
	// make and task runners
	"**/Makefile", "**/GNUmakefile", "**/*.mk", "**/Taskfile.yml", "**/justfile",
	"**/Rakefile", "**/CMakeLists.txt", "**/noxfile.py", "**/tox.ini",
	// package, project and build manifests that carry scripts or build code
	"**/package.json", "**/go.mod", "**/go.sum",
	"**/pyproject.toml", "**/setup.py", "**/setup.cfg", "**/conftest.py",
	"**/Cargo.toml", "**/build.rs", "**/Gemfile",
	"**/Dockerfile",
	// hooks and tools that run when a folder is entered, a commit is made or a
	// project is opened
	"**/.envrc", "**/.husky/**", "**/.pre-commit-config.yaml", "**/.vscode/tasks.json",
	// folders of scripts
	"**/scripts/**",
	// CI and release configuration
	"**/.github/**", "**/.gitlab/**", "**/.gitlab-ci.yml", "**/.circleci/**",
	"**/.buildkite/**", "**/.travis.yml", "**/azure-pipelines.yml",
	"**/bitbucket-pipelines.yml", "**/.goreleaser.yml", "**/.goreleaser.yaml",
	"**/Jenkinsfile",
}

// DefaultPatchAskPaths returns a copy of the built-in patch_ask_paths entries,
// the build and CI files that ask at every level.
func DefaultPatchAskPaths() []string {
	return append([]string(nil), defaultPatchAskPaths...)
}

// PatchRules are the settings ForPatch reads, from the config.
type PatchRules struct {
	// Level is the level at start. SetPatchLevel changes it for the session.
	Level PatchLevel
	// AutoPaths are the globs where auto-approval applies. Empty means the whole
	// workspace.
	AutoPaths []string
	// AskPaths are globs that always ask. They are added to the built-in list
	// (DefaultPatchAskPaths); nothing removes a built-in entry.
	AskPaths []string
	// AutoMaxLines is the most changed lines a patch may hold and still be
	// auto-approved. Zero or less means DefaultPatchAutoMaxLines.
	AutoMaxLines int
}

// patchRules is PatchRules in the form ForPatch reads: the ask list already
// holds the built-in entries; the ask list is matched both as written and keyed
// (pathkey.Key), either match asking, and the auto list is matched exactly.
type patchRules struct {
	autoPaths    []string
	askPaths     []string
	autoMaxLines int
}

// WithPatchRules sets the patch level and its refinements and returns p. Call it
// while building the policy, before it is shared: it is not safe to call while
// other goroutines use p. A policy without it asks for every patch. Use
// SetPatchLevel to change the level afterwards.
func (p *Policy) WithPatchRules(r PatchRules) *Policy {
	rules := patchRules{autoMaxLines: r.AutoMaxLines}
	if rules.autoMaxLines <= 0 {
		rules.autoMaxLines = DefaultPatchAutoMaxLines
	}
	rules.autoPaths = append([]string(nil), r.AutoPaths...)
	rules.askPaths = append(DefaultPatchAskPaths(), r.AskPaths...)
	p.patch = rules
	p.patchLevel.Store(r.Level)
	return p
}

// PatchLevel returns the level ForPatch uses now: PatchAsk for any value that is
// not one of the four levels (AtomicPatchLevel.Load).
func (p *Policy) PatchLevel() PatchLevel {
	return p.patchLevel.Load()
}

// SetPatchLevel sets the level ForPatch uses; a value that is not one of the four
// levels sets PatchAsk. It is safe to call while the policy is in use. It changes
// nothing else: the refinements, the force-ask setting of New and the denylist
// all apply as before.
func (p *Policy) SetPatchLevel(l PatchLevel) {
	p.patchLevel.Store(l)
}

// ForPatch decides whether a patch is applied without asking. It returns
// DecisionAllow, with a reason that names the level, only when the level, the
// operations, the path lists and the size all allow it; every other case is
// DecisionAskUser. It never returns DecisionDeny: a denylisted path and .kirsch/
// are refused earlier, when the tool resolves each path (workspace.Resolve), and
// a patch that touches one never reaches the approval at all.
//
// The rules, in order:
//   - requireApprovalForPatches (the first argument of New and
//     NewWithoutAllowlist that concerns patches) set: every patch asks. An agent
//     profile with a stricter preset sets it.
//   - level ask: every patch asks.
//   - an empty file list, or a file with an unknown operation: ask.
//   - two files of the patch that share a path in any spelling (compared by
//     pathkey.Key, so case and NFC or NFD do not tell them apart): ask.
//   - more than patch_auto_max_lines changed lines in this patch: ask.
//   - per file, by level: edits allows modify; files allows modify and create;
//     all allows every operation. A delete and a rename need all.
//   - per file, at any level: a mode change, or a new file created executable, asks.
//   - per file, at any level: a path (a rename's old path and new path, and every
//     alias) that matches patch_ask_paths, or that is outside patch_auto_paths,
//     asks.
//
// A patch of several files is allowed only when every one of its files is.
func (p *Policy) ForPatch(d PatchDescription) (Decision, string) {
	if p.requireApprovalForPatches {
		return DecisionAskUser, "every patch requires approval"
	}
	level := p.PatchLevel()
	if level == PatchAsk {
		return DecisionAskUser, "file patches require approval"
	}
	if len(d.Files) == 0 {
		return DecisionAskUser, "patch lists no files"
	}
	limit := p.patch.autoMaxLines
	if limit <= 0 {
		limit = DefaultPatchAutoMaxLines
	}
	if d.ChangedLines > limit {
		return DecisionAskUser, fmt.Sprintf("patch changes %d lines, more than patch_auto_max_lines (%d)", d.ChangedLines, limit)
	}
	if shared := sharedPatchPath(d.Files); shared != "" {
		return DecisionAskUser, fmt.Sprintf("more than one change in the patch touches %q", shared)
	}
	for _, f := range d.Files {
		if reason := p.patchFileAsks(level, f); reason != "" {
			return DecisionAskUser, reason
		}
	}
	return DecisionAllow, "auto-approved by patch level " + level.String()
}

// sharedPatchPath returns a path that two different files of a patch both touch,
// or "" when there is none. Every spelling of a file counts (its path, a rename's
// old path and its aliases) and spellings compare by pathkey.Key after
// path.Clean, the key internal/patch's CheckDistinctPaths uses too: Small.go and
// small.go, café.go in NFC and in NFD, or a symlink and its target (through the
// alias) are one path. The changed lines of such a patch cannot be counted from
// the disk as it is now, because a later change acts on what an earlier one
// leaves, so it never auto-approves. It reads nothing but files; the
// filesystem's own answer (os.SameFile) is asked by the caller, which holds the
// disk (see App.decidePatch).
func sharedPatchPath(files []PatchFile) string {
	seen := map[string]bool{}
	for _, f := range files {
		own := map[string]string{}
		for _, s := range append([]string{f.Path, f.OldPath}, f.Aliases...) {
			if s != "" {
				own[pathkey.Key(path.Clean(s))] = s
			}
		}
		for key, spelling := range own {
			if seen[key] {
				return spelling
			}
		}
		for key := range own {
			seen[key] = true
		}
	}
	return ""
}

// patchFileAsks returns why file f needs approval at level, or "" when f may be
// auto-approved.
func (p *Policy) patchFileAsks(level PatchLevel, f PatchFile) string {
	var opOK bool
	switch f.Op {
	case PatchModify:
		opOK = level >= PatchEdits
	case PatchCreate:
		opOK = level >= PatchFiles
	case PatchDelete, PatchRename:
		opOK = level >= PatchAll
	}
	if !opOK {
		return fmt.Sprintf("%s of %q needs approval at patch level %s", patchOpName(f.Op), f.Path, level)
	}
	if f.ModeChange {
		return fmt.Sprintf("%q changes a file mode or creates an executable file, which always asks", f.Path)
	}
	spellings := append([]string{f.Path}, f.Aliases...)
	if f.OldPath != "" {
		spellings = append(spellings, f.OldPath)
	}
	for _, s := range spellings {
		if protectedPath(s) {
			return fmt.Sprintf("%q is under a protected folder and is never auto-approved", s)
		}
		if matchesAskPath(p.patch.askPaths, s) {
			return fmt.Sprintf("%q matches patch_ask_paths", s)
		}
		if !matchesAutoPath(p.patch.autoPaths, s) {
			return fmt.Sprintf("%q is outside patch_auto_paths", s)
		}
	}
	return ""
}

// protectedPath reports whether name has a path segment that is .kirsch or .git,
// compared by pathkey.Key. The workspace layer refuses a patch to .kirsch/
// and to the denylist before approval is ever asked, so such a patch does not
// reach ForPatch; this is the second line, so that even a caller that skipped
// that check never gets an automatic approval for these folders. It is not the
// denylist, which lives in internal/workspace and may not be imported here.
func protectedPath(name string) bool {
	for _, seg := range strings.Split(pathkey.Key(name), "/") {
		if seg == ".kirsch" || seg == ".git" {
			return true
		}
	}
	return false
}

// patchOpName words an operation for a reason. An unknown value reads "this
// operation".
func patchOpName(op PatchOp) string {
	switch op {
	case PatchModify:
		return "modify"
	case PatchCreate:
		return "create"
	case PatchDelete:
		return "delete"
	case PatchRename:
		return "rename"
	}
	return "this operation"
}

// matchesAskPath reports whether name matches any glob of the ask list. Each glob
// is tried twice, and either match is enough:
//
//   - raw: the glob as written against name as given, the exact match a reader
//     of the glob expects;
//   - keyed: both put through pathkey.Key, so Makefile and makefile, or a folder
//     named in NFC in the glob and in NFD in the path, are one name, as the
//     filesystems that treat them as one file (common) see them.
//
// The keyed match alone is not enough. Key leaves every glob character as it is,
// but it rewrites the text around them, and that changes what `?`, a class, a
// negation or a range means: `?` matches the one character ß but not the ss Key
// turns it into, so x/?.sh would stop holding x/ß.sh; [^A-Z]* becomes [^a-z]*
// and stops matching lower-case names; [Z-a] becomes [z-a], which matches
// nothing. The raw match keeps every name the glob holds as written, so the
// union is never narrower than either match alone and keying can only add
// names to the list. Asking for more never approves anything, and
// patch_auto_paths is matched by matchesAutoPath, exactly and on its own, so
// this cannot widen it.
//
// A glob that does not parse, raw or keyed, counts as a match, so the patch
// asks. ParsePatchGlobs and the built-in list leave only valid raw globs, so in
// practice this is a keyed glob Key has grown past maxGlobLen, the one way keying
// can make a valid glob invalid.
func matchesAskPath(globs []string, name string) bool {
	keyed := pathkey.Key(name)
	for _, g := range globs {
		if ok, valid := matchGlob(g, name); ok || !valid {
			return true
		}
		if ok, valid := matchGlob(pathkey.Key(g), keyed); ok || !valid {
			return true
		}
	}
	return false
}

// matchesAutoPath reports whether name is inside the auto-approval paths: no
// globs means the whole workspace. The match is exact, neither case-folded nor
// normalised, because either would widen what auto-approves: on a filesystem
// that tells café.go in NFC and in NFD apart, a glob for one would then approve
// the other, a different file. A spelling that differs from the glob therefore
// asks. A glob that does not parse matches nothing, so the patch asks.
func matchesAutoPath(globs []string, name string) bool {
	if len(globs) == 0 {
		return true
	}
	for _, g := range globs {
		if ok, _ := matchGlob(g, name); ok {
			return true
		}
	}
	return false
}

// maxGlobLen and maxDoubleStars bound a glob so matching stays cheap: each "**"
// segment can try every split of the rest of the path.
const (
	maxGlobLen     = 256
	maxDoubleStars = 3
)

// matchGlob matches the slash-separated workspace-relative path name against
// pattern. The syntax is Go's path.Match for each segment (`*`, `?` and
// `[...]`, none of which matches a `/`), with one addition: a segment that is
// exactly `**` matches any number of whole segments. In the middle or at the
// start of a pattern it may match none, so `**/Makefile` matches both `Makefile`
// and `a/b/Makefile`. At the end it matches one or more, so `scripts/**`
// matches everything below scripts and not `scripts` itself. A pattern with no
// `/` matches only a name at the workspace root. A `*` matches a leading dot.
// valid is false when the pattern has a syntax error, and then ok is false.
func matchGlob(pattern, name string) (ok, valid bool) {
	if validateGlob(pattern) != "" {
		return false, false
	}
	return matchSegments(strings.Split(pattern, "/"), strings.Split(name, "/")), true
}

// matchSegments is the recursive part of matchGlob.
func matchSegments(pat, name []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			for len(pat) > 1 && pat[1] == "**" {
				pat = pat[1:]
			}
			if len(pat) == 1 {
				return len(name) > 0
			}
			for i := 0; i <= len(name); i++ {
				if matchSegments(pat[1:], name[i:]) {
					return true
				}
			}
			return false
		}
		if len(name) == 0 {
			return false
		}
		if ok, err := path.Match(pat[0], name[0]); err != nil || !ok {
			return false
		}
		pat, name = pat[1:], name[1:]
	}
	return len(name) == 0
}

// validateGlob returns why pattern is not a usable path glob, or "" when it is.
// A usable glob is non-empty, within maxGlobLen bytes, relative (no leading `/`),
// free of empty segments, `.` and `..` segments and of control characters and
// backslashes, holds at most maxDoubleStars `**` segments, and has segments that
// path.Match accepts. A `**` inside a longer segment (`a**`) is two ordinary
// `*` and is accepted.
func validateGlob(pattern string) string {
	switch {
	case pattern == "":
		return "is empty"
	case len(pattern) > maxGlobLen:
		return fmt.Sprintf("is longer than %d bytes", maxGlobLen)
	case strings.HasPrefix(pattern, "/"):
		return "must be relative to the workspace, not start with /"
	case strings.ContainsRune(pattern, '\\'):
		return `must not contain a backslash`
	}
	stars := 0
	for _, r := range pattern {
		if r < 0x20 || r == 0x7f {
			return "must not contain a control character"
		}
	}
	for _, seg := range strings.Split(pattern, "/") {
		switch seg {
		case "":
			return "has an empty path segment"
		case ".", "..":
			return `must not contain a "." or ".." segment`
		case "**":
			stars++
			continue
		}
		if _, err := path.Match(seg, ""); err != nil {
			return fmt.Sprintf("is not a valid glob: %v", err)
		}
	}
	if stars > maxDoubleStars {
		return fmt.Sprintf("has more than %d ** segments", maxDoubleStars)
	}
	return ""
}

// ParsePatchGlobs checks a patch_auto_paths or patch_ask_paths list. It returns
// the entries that are usable globs, in order and unchanged, and a refusal for
// each one that is not, naming the entry and the reason. It reads nothing but
// the entries.
func ParsePatchGlobs(entries []string) (kept []string, refused []AllowRefusal) {
	for _, e := range entries {
		if reason := validateGlob(e); reason != "" {
			refused = append(refused, AllowRefusal{Entry: e, Reason: reason})
			continue
		}
		kept = append(kept, e)
	}
	return kept, refused
}
