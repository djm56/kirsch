// Package command loads the user's Markdown slash commands.
//
// A command is one .md file in a commands directory: the global one in the
// user's config directory, or the project one in <workspace>/.kirsch/commands.
// The package is a leaf: it imports no other internal package. Callers resolve
// both directories and the built-in names and pass them in, so the package
// never consults the environment.
package command

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

// MaxFileBytes is the largest command file Load reads. A larger file is skipped
// with a warning; a file of exactly this size is read.
const MaxFileBytes = 32768

// MaxCommandFiles is the most ".md" files Load examines in one directory,
// whether each loads or is skipped; the first file past it stops the directory
// with a warning. Each file examined costs an open and a read of up to
// MaxFileBytes, and each skip a warning, so the cap bounds both. A person keeps
// a handful of commands by hand, so 64 leaves room without letting a
// repository directory of thousands of files stall the UI goroutine, which
// runs /reload.
const MaxCommandFiles = 64

// MaxNameLen is the longest command name, in characters. The /help row is 58
// cells wide and carries "/", the name, two spaces, a description and, for a
// project command, " (project)"; 32 leaves the description room beside the
// longest name and the tag.
const MaxNameLen = 32

// MaxFileWarnings is the most frontmatter warnings Load reports for one file;
// one more line says how many were left out.
const MaxFileWarnings = 3

// MaxWarnings is the most warnings Load returns for the two directories
// together, before the one line saying how many were left out. Each warning
// becomes a transcript notice.
const MaxWarnings = 20

// maxQuoted is the most characters of a frontmatter key a warning echoes.
const maxQuoted = 60

// Source says which directory a command came from.
type Source uint8

const (
	// SourceGlobal is a command from the user's own commands directory.
	SourceGlobal Source = iota + 1
	// SourceProject is a command from the workspace's .kirsch/commands. It is
	// repository content, which is why the UI marks it.
	SourceProject
)

// String names the source as the UI shows it: "global" or "project".
func (s Source) String() string {
	if s == SourceProject {
		return "project"
	}
	return "global"
}

// Command is one loaded slash command.
type Command struct {
	// Name is the file name without ".md", lower-cased.
	Name string
	// Description is the frontmatter description, or empty.
	Description string
	// Body is the file after its frontmatter, unexpanded.
	Body string
	// Source is the directory the file was read from.
	Source Source
}

// ErrEmptyExpansion is what Expand returns when the expansion has nothing but
// whitespace in it.
var ErrEmptyExpansion = errors.New("command expands to nothing")

// placeholder is the token Expand replaces with the arguments.
const placeholder = "$ARGUMENTS"

// Load reads the global and project commands directories and returns the
// commands sorted by name, plus the warnings for what it skipped: at most
// MaxWarnings of them, and then one line saying how many more there were.
// A skipped file or directory gives a warning that names it; the list is
// never longer than MaxWarnings plus that one summary line, whatever the
// directories hold.
//
// A name is valid when it is ASCII letters, digits and hyphens, starts with a
// letter and is at most MaxNameLen long. The file name is checked as it is on
// disk, so a letter that only lower-cases to ASCII, such as the Kelvin sign, is
// refused; then it is lower-cased. Only files ending in ".md" are considered,
// and at most MaxCommandFiles of them per directory, in file-name order; the
// rest of a longer directory is not read, with a warning. Precedence is
// builtins, then global, then project: a file whose name is a built-in, or is
// already taken by an earlier source or an earlier file of the same directory,
// is skipped with a warning naming both.
//
// Only regular files are read, each through a bound of MaxFileBytes, and the
// content must be valid UTF-8. A symlink, a directory, a FIFO or any other
// entry is skipped. Subdirectories are never entered. A global command's body
// is checked with FirstUndisplayable. A project command's description and body
// are checked with FirstNonASCII instead, since they are repository content:
// a rune outside printable ASCII, tab and newline refuses the file, with a
// warning that ends by telling the operator to move it to the global commands
// directory. A file whose text fails its check is skipped with a warning naming
// the file and the first offending line, counted from the top of the file. A
// loaded body still holds its tabs and trailing spaces; Expand removes both
// from what it returns.
// The global directory may itself be a symlink. projectDir and workspaceRoot
// are each cleaned once, here, and the cleaned forms are what is checked and
// what is read, so a "link/.." element cannot make the check walk one path
// while the read goes to another. The project directory must lie under
// workspaceRoot and no component of it below workspaceRoot may be a symlink,
// since it is repository
// content and a link at any level could point it at any directory on the
// machine; workspaceRoot itself, and what is above it, are not checked. A
// project directory with no workspaceRoot is skipped with a warning. A
// directory that does not exist is not a warning. An empty directory path is
// skipped.
//
// An optional frontmatter block between a leading "---" line and the next "---"
// line may carry "description: text". Any other line in it is ignored with a
// warning, at most MaxFileWarnings per file.
func Load(globalDir, projectDir, workspaceRoot string, builtins []string) (cmds []Command, warnings []string) {
	taken := map[string]string{} // name -> what holds it, for the shadow warning
	for _, b := range builtins {
		taken[b] = "built-in /" + b
	}
	// Clean the project paths once. checkProjectPath walks the lexically
	// cleaned relative path, so a dir such as root/link/../.kirsch/commands
	// would be checked as root/.kirsch/commands while the kernel read it as
	// the parent of link's target plus .kirsch/commands. Cleaning here and
	// passing the result down makes the checked path and the read path one
	// string. (Refusing a dir that differs from its cleaned form would also
	// close it, but would reject a path a caller may legitimately build.)
	// An empty path stays empty: it means "none".
	if projectDir != "" {
		projectDir = filepath.Clean(projectDir)
	}
	if workspaceRoot != "" {
		workspaceRoot = filepath.Clean(workspaceRoot)
	}
	for _, d := range []struct {
		dir   string
		src   Source
		root  string // "" for the global directory, which may be a symlink
		label string
	}{
		{globalDir, SourceGlobal, "", "global"},
		{projectDir, SourceProject, workspaceRoot, "project"},
	} {
		got, warns := loadDir(d.dir, d.src, d.root, d.label, taken)
		cmds = append(cmds, got...)
		warnings = append(warnings, warns...)
	}
	sort.Slice(cmds, func(i, j int) bool { return cmds[i].Name < cmds[j].Name })
	if extra := len(warnings) - MaxWarnings; extra > 0 {
		warnings = append(warnings[:MaxWarnings], fmt.Sprintf("%d more command warnings not shown", extra))
	}
	return cmds, warnings
}

// loadDir reads one commands directory. taken maps each name already claimed to
// a description of its holder; loadDir adds the names it accepts. A global
// directory (src SourceGlobal) may be a symlink. A project directory is checked
// by checkProjectPath against root first; dir and root must already be
// cleaned (Load does it), since every read below uses dir as given.
func loadDir(dir string, src Source, root, label string, taken map[string]string) ([]Command, []string) {
	if dir == "" {
		return nil, nil
	}
	var warns []string
	if src == SourceProject {
		present, why := checkProjectPath(root, dir)
		if why != "" {
			return nil, []string{fmt.Sprintf("%s commands directory %q skipped: %s", label, dir, why)}
		}
		if !present {
			return nil, nil
		}
	}
	info, err := os.Lstat(dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			warns = append(warns, fmt.Sprintf("%s commands directory %q not read: %v", label, dir, err))
		}
		return nil, warns
	}
	if info.Mode()&os.ModeSymlink != 0 {
		if src == SourceProject {
			// checkProjectPath saw no link; one has appeared since.
			return nil, append(warns, fmt.Sprintf("%s commands directory %q skipped: it is a symlink", label, dir))
		}
		if info, err = os.Stat(dir); err != nil {
			return nil, append(warns, fmt.Sprintf("%s commands directory %q not read: %v", label, dir, err))
		}
	}
	if !info.IsDir() {
		return nil, append(warns, fmt.Sprintf("%s commands path %q skipped: not a directory", label, dir))
	}
	entries, err := os.ReadDir(dir) // sorted by file name
	if err != nil {
		return nil, append(warns, fmt.Sprintf("%s commands directory %q not read: %v", label, dir, err))
	}
	var out []Command
	examined := 0
	for _, e := range entries {
		file := e.Name()
		if !strings.HasSuffix(file, ".md") {
			continue
		}
		if examined++; examined > MaxCommandFiles {
			warns = append(warns, fmt.Sprintf("%s commands directory %q has more than %d .md files; the rest were not read", label, dir, MaxCommandFiles))
			break
		}
		path := filepath.Join(dir, file)
		// The name is checked as it is on disk, before lower-casing: a letter
		// such as the Kelvin sign lower-cases to ASCII "k" and would otherwise
		// pass as a name it does not spell.
		raw := strings.TrimSuffix(file, ".md")
		if !validName(raw) {
			warns = append(warns, fmt.Sprintf("%s command file %q skipped: the name must be ASCII letters, digits and hyphens, starting with a letter, at most %d characters", label, path, MaxNameLen))
			continue
		}
		name := strings.ToLower(raw)
		if holder, dup := taken[name]; dup {
			warns = append(warns, fmt.Sprintf("%s command file %q skipped: /%s is already taken by %s", label, path, name, holder))
			continue
		}
		data, why := readCommandFile(path)
		if why != "" {
			warns = append(warns, fmt.Sprintf("%s command file %q skipped: %s", label, path, why))
			continue
		}
		text := string(data)
		desc, descLine, body, fmWarns := splitFrontmatter(text)
		if line, why := checkText(src, desc, descLine, body, text); line != 0 {
			warns = append(warns, fmt.Sprintf("%s command file %q skipped: line %d has %s", label, path, line, why))
			continue
		}
		for i, w := range fmWarns {
			if i == MaxFileWarnings {
				warns = append(warns, fmt.Sprintf("%s command file %q: %d more frontmatter warnings not shown", label, path, len(fmWarns)-MaxFileWarnings))
				break
			}
			warns = append(warns, fmt.Sprintf("%s command file %q: %s", label, path, w))
		}
		taken[name] = fmt.Sprintf("%s command file %q", label, path)
		out = append(out, Command{Name: name, Description: desc, Body: body, Source: src})
	}
	return out, warns
}

// checkText applies the rule for src to a command file's text and returns the
// file's line number of the first failure and the reason, or 0 and "". A
// project file's description (on line descLine of the file) and body are held
// to FirstNonASCII; a global file's body is held to FirstUndisplayable, with
// ", which a command may not hold" after the reason, and its description is not
// checked. text is the whole file, so the body's line numbers can be offset by
// the frontmatter's.
func checkText(src Source, desc string, descLine int, body, text string) (line int, why string) {
	skipped := strings.Count(text, "\n") - strings.Count(body, "\n")
	if src == SourceProject {
		if line, why := FirstNonASCII(desc); line != 0 {
			return descLine, why
		}
		if line, why := FirstNonASCII(body); line != 0 {
			return line + skipped, why
		}
		return 0, ""
	}
	if line, why := FirstUndisplayable(body); line != 0 {
		return line + skipped, why + ", which a command may not hold"
	}
	return 0, ""
}

// checkProjectPath walks dir from root downward, one component at a time, with
// Lstat. It returns why non-empty when the path is not acceptable: it does not
// lie under root, root is empty, or a component is a symlink or not a
// directory. present is false, with no reason, when a component does not exist.
//
// Each component is checked, not only the last, because a committed
// ".kirsch -> /any/dir" makes every path below it resolve outside the
// workspace while the last component is an ordinary directory. Walking Lstat
// was chosen over comparing EvalSymlinks results because it also refuses a link
// that stays inside the workspace, which the rule forbids, and needs no path
// comparison. root itself is not checked: where the workspace sits is the
// operator's choice. dir and root must be filepath.Clean forms, so that the
// components walked here are the components the caller then reads.
func checkProjectPath(root, dir string) (present bool, why string) {
	if root == "" {
		return false, "no workspace root is known"
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false, fmt.Sprintf("it is not inside the workspace %q", root)
	}
	cur := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		switch {
		case errors.Is(err, os.ErrNotExist):
			return false, ""
		case err != nil:
			return false, fmt.Sprintf("%q cannot be read: %v", cur, err)
		case info.Mode()&os.ModeSymlink != 0:
			return false, fmt.Sprintf("%q is a symlink", cur)
		case !info.IsDir():
			return false, fmt.Sprintf("%q is not a directory", cur)
		}
	}
	return true, ""
}

// validName reports whether name is ASCII letters, digits and hyphens, starts
// with a letter and is at most MaxNameLen bytes (which is characters, as it is
// ASCII).
func validName(name string) bool {
	if name == "" || len(name) > MaxNameLen {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		if i == 0 && !letter {
			return false
		}
		digit := c >= '0' && c <= '9'
		if !letter && !digit && c != '-' {
			return false
		}
	}
	return true
}

// readCommandFile returns the content of the regular file at path. When it
// cannot, data is nil and why says in a few words.
//
// The entry is checked with Lstat before it is opened, because opening a FIFO
// blocks, and the opened file must be the one that check saw, so a link swapped
// in between is refused rather than followed.
func readCommandFile(path string) (data []byte, why string) {
	lst, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Sprintf("cannot be read: %v", err)
	}
	if !lst.Mode().IsRegular() {
		return nil, "not a regular file"
	}
	f, err := os.Open(path) // #nosec G304 -- a directory entry, checked regular above
	if err != nil {
		return nil, fmt.Sprintf("cannot be read: %v", err)
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(lst, st) {
		return nil, "not a regular file"
	}
	data, err = io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return nil, fmt.Sprintf("cannot be read: %v", err)
	}
	if len(data) > MaxFileBytes {
		return nil, fmt.Sprintf("larger than %d bytes", MaxFileBytes)
	}
	if !utf8.Valid(data) {
		return nil, "not valid UTF-8"
	}
	return data, ""
}

// splitFrontmatter separates the optional frontmatter block from the body and
// returns the description, the 1-based line of the file it was read from (0
// when there is none), the body and a warning for each line it ignored. When
// the block sets the description more than once, the last line wins. A file
// with no closing "---" line has no frontmatter: the whole file is the body,
// and one warning says so.
//
// An ignored line is named in its warning by its line in the file. Its key,
// the text before the first colon, is quoted too, cut to maxQuoted characters,
// but only when it is all printable ASCII (U+0020 to U+007E); a value is never
// quoted. No rule checks the characters of an ignored line, so this keeps
// anything a file holds there, in a project file or a global one, from
// reaching the transcript through the warning.
func splitFrontmatter(s string) (desc string, descLine int, body string, warns []string) {
	lines := strings.SplitAfter(s, "\n")
	if len(lines) == 0 || fenceLine(lines[0]) != "---" {
		return "", 0, s, nil
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if fenceLine(lines[i]) == "---" {
			end = i
			break
		}
	}
	if end < 0 {
		return "", 0, s, []string{"frontmatter is not closed with ---; the whole file is the body"}
	}
	for i, l := range lines[1:end] {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		key, val, ok := strings.Cut(l, ":")
		key = strings.TrimSpace(key)
		if !ok || key != "description" {
			named := ""
			if ok && key != "" && printableASCII(key) {
				named = fmt.Sprintf(" (key %q)", clip(key, maxQuoted))
			}
			warns = append(warns, fmt.Sprintf("frontmatter line %d ignored%s; only description is read", i+2, named))
			continue
		}
		desc = unquote(strings.TrimSpace(val))
		descLine = i + 2 // lines[0] is the file's line 1, so lines[1+i] is line i+2
	}
	return desc, descLine, strings.Join(lines[end+1:], ""), warns
}

// printableASCII reports whether every byte of s is U+0020 to U+007E.
func printableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7E {
			return false
		}
	}
	return true
}

// clip cuts s to at most n runes, ending in "..." when it cut.
func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "..."
}

// fenceLine returns line without its line ending and trailing spaces.
func fenceLine(line string) string {
	return strings.TrimRight(line, " \t\r\n")
}

// unquote removes one pair of matching double or single quotes around v.
func unquote(v string) string {
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
		return v[1 : len(v)-1]
	}
	return v
}

// Expand returns c's body with the arguments applied.
//
// Each part is held to the rule for whoever wrote it. Unless c.Source is
// SourceGlobal, the body is repository content (a Command with no Source is
// treated as a project one) and must pass FirstNonASCII; a body that fails
// returns an error wrapping ErrUndisplayable that names the body's line and
// the reason. The arguments are the operator's own and are held to
// FirstUndisplayable, which Expand applies to the whole expansion, so it also
// judges how the arguments join the body. That pass is the only check a global
// body meets here (Load has applied the same rule to it), and an ASCII body
// that passed FirstNonASCII passes it too, since both rules share the width
// and blank-line limits and every printable ASCII rune is accepted by both.
//
// args is trimmed. Every "$ARGUMENTS" in the body is replaced by it, in one
// pass, so a "$ARGUMENTS" inside args is left as typed. When the body has none
// and args is not empty, args follow the body after a blank line. An expansion
// that is only whitespace returns ErrEmptyExpansion. An expansion that
// FirstUndisplayable refuses, because the arguments (or their join with the
// body) hold a character it does not allow, returns an error wrapping
// ErrUndisplayable that names the line and the reason. On any error nothing is
// returned to send. An expansion that passes is returned through
// spacesAsDrawn, so it holds no tab and no line ends in a space.
func Expand(c Command, args string) (string, error) {
	body := c.Body
	if c.Source != SourceGlobal {
		if line, why := FirstNonASCII(body); line != 0 {
			return "", fmt.Errorf("%w: line %d of the command has %s", ErrUndisplayable, line, why)
		}
	}
	args = strings.TrimSpace(args)
	var out string
	switch {
	case strings.Contains(body, placeholder):
		out = strings.ReplaceAll(body, placeholder, args)
	case args != "":
		out = strings.TrimRight(body, "\r\n") + "\n\n" + args
	default:
		out = body
	}
	if len(bytes.TrimSpace([]byte(out))) == 0 {
		return "", ErrEmptyExpansion
	}
	if line, why := FirstUndisplayable(out); line != 0 {
		return "", fmt.Errorf("%w: line %d has %s", ErrUndisplayable, line, why)
	}
	return spacesAsDrawn(out), nil
}

// spacesAsDrawn replaces each tab in s with the spaces the transcript draws for
// it (expandTabs, line by line) and removes the spaces at the end of each line,
// which draw nothing. A tab and the spaces it draws as look the same, and so do
// a line with and without trailing spaces; after this, neither difference
// reaches the model.
func spacesAsDrawn(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(expandTabs(l), " ")
	}
	return strings.Join(lines, "\n")
}
