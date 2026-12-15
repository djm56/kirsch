// Package command loads the user's Markdown slash commands, and reads
// directories of Markdown files for other callers through ReadDir.
//
// A command is one .md file in a commands directory: the global one in the
// user's config directory, or the project one in <workspace>/.kirsch/commands.
// ReadDir applies its file-name, symlink, size, file-count and UTF-8 rules to
// any such directory and hands each file that passes them to the caller's Accept
// hook, which applies the caller's own rules to the text and may still refuse the
// file. The package is a leaf: it imports no other internal package. Callers resolve
// both directories and the built-in names and pass them in, so the package
// never consults the environment.
package command

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// MaxFileBytes is the largest file ReadDir reads, which makes it the largest
// command file Load reads and the largest agent profile file. A larger file is
// skipped with a warning; a file of exactly this size is read.
const MaxFileBytes = 32768

// MaxCommandFiles is the most ".md" files ReadDir examines in one directory,
// whether each loads or is skipped; the first file past it stops the directory
// with a warning. Load and the agent profile loader both read through ReadDir.
// Each file examined costs an open and a read of up to MaxFileBytes, and each
// skip a warning, so the cap bounds both. A person keeps a handful of commands
// by hand, so 64 leaves room without letting a repository directory of thousands
// of files stall the UI goroutine, which runs /reload.
const MaxCommandFiles = 64

// MaxNameLen is the longest file name, without ".md", that ReadDir accepts, in
// characters; it limits command names and agent profile names alike. It was
// chosen for commands: the /help row is 58 cells wide and carries "/", the name,
// two spaces, a description and, for a project command, " (project)"; 32 leaves
// the description room beside the longest name and the tag.
const MaxNameLen = 32

// MaxFileWarnings is the most frontmatter warnings Load reports for one file;
// one more line says how many were left out.
const MaxFileWarnings = 3

// MaxWarnings is the most warnings Load, and the agent profile loader, return
// for their two directories together, before the one line saying how many were
// left out. Each warning becomes a transcript notice.
const MaxWarnings = 20

// maxQuoted is the most characters QuoteIfPrintable echoes of a frontmatter key
// or a tool name in a warning.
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
//
// The global directory may itself be a symlink. ReadDir cleans projectDir and
// workspaceRoot once, and the cleaned forms are what is checked and what is
// read, so a "link/.." element cannot make the check walk one path while the
// read goes to another. The project directory must lie under workspaceRoot and
// no component of it below workspaceRoot may be a symlink, since it is
// repository content and a link at any level could point it at any directory on
// the machine; workspaceRoot itself, and what is above it, are not checked. A
// project directory with no workspaceRoot is skipped with a warning. A
// directory that does not exist is not a warning. An empty directory path is
// skipped.
//
// An optional frontmatter block between a leading "---" line and the next "---"
// line may carry "description: text". Any other line in it is ignored with a
// warning, at most MaxFileWarnings per file.
func Load(globalDir, projectDir, workspaceRoot string, builtins []string) (cmds []Command, warnings []string) {
	return load(globalDir, builtins, func(taken map[string]string) ([]Command, []string) {
		return loadDir(projectDir, SourceProject, workspaceRoot, "project", taken, ReadDir)
	})
}

// DirFiles is a project directory whose files the caller has already read.
type DirFiles struct {
	// Dir is the directory the files came from. It only names them in warnings.
	Dir string
	// Files are the directory's ".md" files with their bytes.
	Files []PreRead
}

// LoadFiles is Load for a project whose files were read, and trusted, by the
// caller: the global directory is read from disk as Load reads it, and the project
// commands come from project's bytes, which LoadFiles never re-reads (see
// ReadFiles). A nil project means no project commands are loaded at all, and a
// built-in or global name keeps its meaning. The rules, precedence and warnings
// are Load's.
func LoadFiles(globalDir string, project *DirFiles, builtins []string) (cmds []Command, warnings []string) {
	return load(globalDir, builtins, func(taken map[string]string) ([]Command, []string) {
		if project == nil {
			return nil, nil
		}
		return loadDir(project.Dir, SourceProject, "", "project", taken, func(s DirSpec) ([]File, []string) {
			return ReadFiles(s, project.Files)
		})
	})
}

// load runs the global directory and then project (which loads the project
// commands against the names taken so far), sorts the commands and caps the
// warnings.
func load(globalDir string, builtins []string, project func(taken map[string]string) ([]Command, []string)) (cmds []Command, warnings []string) {
	taken := map[string]string{} // name -> what holds it, for the shadow warning
	for _, b := range builtins {
		taken[b] = "built-in /" + b
	}
	got, warns := loadDir(globalDir, SourceGlobal, "", "global", taken, ReadDir)
	cmds = append(cmds, got...)
	warnings = append(warnings, warns...)
	got, warns = project(taken)
	cmds = append(cmds, got...)
	warnings = append(warnings, warns...)
	sort.Slice(cmds, func(i, j int) bool { return cmds[i].Name < cmds[j].Name })
	if extra := len(warnings) - MaxWarnings; extra > 0 {
		warnings = append(warnings[:MaxWarnings], fmt.Sprintf("%d more command warnings not shown", extra))
	}
	return cmds, warnings
}

// loadDir reads one commands directory through read, which is ReadDir or a
// ReadFiles over bytes already read. taken maps each name already claimed to a
// description of its holder; loadDir adds the names it accepts. A global
// directory (src SourceGlobal) may be a symlink; a project directory is checked
// against root by ReadDir, which also cleans both paths.
func loadDir(dir string, src Source, root, label string, taken map[string]string, read func(DirSpec) ([]File, []string)) ([]Command, []string) {
	var out []Command
	_, warns := read(DirSpec{
		Dir:     dir,
		Root:    root,
		Noun:    "command",
		Label:   label,
		Project: src == SourceProject,
		Claim: func(name string) string {
			if holder, dup := taken[name]; dup {
				return fmt.Sprintf("/%s is already taken by %s", name, holder)
			}
			return ""
		},
		Accept: func(f File) (string, []string) {
			desc, descLine, fmWarns := readFrontmatter(f)
			if line, why := checkText(src, desc, descLine, f.Body, f.Text); line != 0 {
				return fmt.Sprintf("line %d has %s", line, why), nil
			}
			var notes []string
			for i, w := range fmWarns {
				if i == MaxFileWarnings {
					notes = append(notes, fmt.Sprintf("%d more frontmatter warnings not shown", len(fmWarns)-MaxFileWarnings))
					break
				}
				notes = append(notes, w)
			}
			taken[f.Name] = fmt.Sprintf("%s command file %q", label, f.Path)
			out = append(out, Command{Name: f.Name, Description: desc, Body: f.Body, Source: src})
			return "", notes
		},
	})
	return out, warns
}

// readFrontmatter returns the description of f, the 1-based line of the file it
// was read from (0 when there is none) and a warning for each frontmatter line
// it ignored. When the block sets the description more than once, the last line
// wins. A file whose frontmatter is not closed has one warning saying so.
//
// An ignored line is named in its warning by its line in the file. Its key,
// the text before the first colon, is quoted too, cut to maxQuoted characters,
// but only when it is all printable ASCII (U+0020 to U+007E); a value is never
// quoted. No rule checks the characters of an ignored line, so this keeps
// anything a file holds there, in a project file or a global one, from
// reaching the transcript through the warning.
func readFrontmatter(f File) (desc string, descLine int, warns []string) {
	if f.Unclosed {
		return "", 0, []string{"frontmatter is not closed with ---; the whole file is the body"}
	}
	for _, p := range f.Pairs {
		if !p.Colon || p.Key != "description" {
			named := ""
			if q := QuoteIfPrintable(p.Key); p.Colon && q != "" {
				named = " (key " + q + ")"
			}
			warns = append(warns, fmt.Sprintf("frontmatter line %d ignored%s; only description is read", p.Line, named))
			continue
		}
		desc, descLine = p.Value, p.Line
	}
	return desc, descLine, warns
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
