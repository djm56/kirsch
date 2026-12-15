package command

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

// Pair is one line of a file's frontmatter block that is not blank and not a
// comment.
type Pair struct {
	// Key is the text before the first colon, trimmed. When the line has no colon
	// it is the whole line, trimmed, and Colon is false. It is empty when the
	// colon is the first character of the line.
	Key string
	// Value is the text after the first colon, trimmed, with one pair of matching
	// quotes removed. It is empty when the line has no colon.
	Value string
	// Line is the 1-based line of the file the pair was read from.
	Line int
	// Colon is true when the line holds a colon, so that Key and Value were cut
	// from it.
	Colon bool
}

// File is one accepted ".md" file as ReadDir hands it to a caller.
type File struct {
	// Name is the file name without ".md", lower-cased.
	Name string
	// Path is the file's path, the directory joined to the file name.
	Path string
	// Text is the whole file.
	Text string
	// Body is the file after its frontmatter. It is all of Text when the file has
	// no frontmatter, or when the block is not closed.
	Body string
	// Pairs are the frontmatter lines, in file order. A key may appear in more
	// than one pair; the reader does not choose between them.
	Pairs []Pair
	// Unclosed is true when Text opens a frontmatter block with a "---" line and
	// has no later "---" line. Pairs is empty then and Body is all of Text.
	Unclosed bool
}

// FileLine returns the line of the file that line bodyLine of the body is,
// counting both from 1.
func (f File) FileLine(bodyLine int) int {
	return bodyLine + strings.Count(f.Text, "\n") - strings.Count(f.Body, "\n")
}

// DirSpec describes one directory for ReadDir.
type DirSpec struct {
	// Dir is the directory to read. Empty means none.
	Dir string
	// Root is the workspace root. It is used only when Project is true.
	Root string
	// Noun names what the directory holds, singular, as the warnings say it:
	// "command" gives "command file" and "commands directory".
	Noun string
	// Label is the source word that opens each warning, such as "global" or
	// "project".
	Label string
	// Project is true for a directory that is repository content. It is checked
	// by checkProjectPath against Root, and neither it nor any component of it
	// below Root may be a symlink. When false the directory may itself be a
	// symlink.
	Project bool
	// Claim is called with each valid, lower-cased name before the file is read.
	// A non-empty result skips the file with that text as the reason. May be nil.
	Claim func(name string) string
	// Accept is called with each file that was read, is valid UTF-8 and fits
	// MaxFileBytes. A non-empty refuse skips the file with that text as the
	// reason; otherwise the file is accepted and each note becomes a warning
	// about it. This is where the caller applies its text rule and its reading of
	// the frontmatter, so that nothing reaches the caller's output unchecked.
	// May be nil, which accepts every file.
	Accept func(f File) (refuse string, notes []string)
}

// ReadDir reads one directory of Markdown files and returns the accepted files
// in file-name order, plus a warning for each file or directory it skipped and
// for each note Accept gave about a file it accepted. A name that does not end in
// ".md" is passed over without a warning.
//
// Dir and Root are cleaned here when Project is true, and the cleaned forms are
// what is checked and what is read, so a "link/.." element cannot make the
// check walk one path while the read goes to another. (Refusing a dir that
// differs from its cleaned form would also close it, but would reject a path a
// caller may legitimately build.) An empty path stays empty, meaning none.
//
// A project directory must lie under Root, and no component of it below Root
// may be a symlink. A directory that does not exist is not a warning. Only
// names ending in ".md" are considered, and at most MaxCommandFiles of them, in
// file-name order; the rest are not read, with a warning. The file name, as it
// is on disk, must pass validName before it is lower-cased. Only regular files
// are read, each through a bound of MaxFileBytes, and the content must be valid
// UTF-8. Subdirectories are never entered. ReadDir applies no rule to the text
// of a file: Accept does.
func ReadDir(s DirSpec) ([]File, []string) {
	dir, root := s.Dir, s.Root
	if dir == "" {
		return nil, nil
	}
	if s.Project {
		dir = filepath.Clean(dir)
		if root != "" {
			root = filepath.Clean(root)
		}
	}
	dirWord := s.Noun + "s directory"
	fileWord := s.Noun + " file"
	var warns []string
	if s.Project {
		present, why := checkProjectPath(root, dir)
		if why != "" {
			return nil, []string{fmt.Sprintf("%s %s %q skipped: %s", s.Label, dirWord, dir, why)}
		}
		if !present {
			return nil, nil
		}
	}
	info, err := os.Lstat(dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			warns = append(warns, fmt.Sprintf("%s %s %q not read: %v", s.Label, dirWord, dir, err))
		}
		return nil, warns
	}
	if info.Mode()&os.ModeSymlink != 0 {
		if s.Project {
			// checkProjectPath saw no link; one has appeared since.
			return nil, append(warns, fmt.Sprintf("%s %s %q skipped: it is a symlink", s.Label, dirWord, dir))
		}
		if info, err = os.Stat(dir); err != nil {
			return nil, append(warns, fmt.Sprintf("%s %s %q not read: %v", s.Label, dirWord, dir, err))
		}
	}
	if !info.IsDir() {
		return nil, append(warns, fmt.Sprintf("%s %ss path %q skipped: not a directory", s.Label, s.Noun, dir))
	}
	entries, err := os.ReadDir(dir) // sorted by file name
	if err != nil {
		return nil, append(warns, fmt.Sprintf("%s %s %q not read: %v", s.Label, dirWord, dir, err))
	}
	var out []File
	examined := 0
	for _, e := range entries {
		file := e.Name()
		if !strings.HasSuffix(file, ".md") {
			continue
		}
		if examined++; examined > MaxCommandFiles {
			warns = append(warns, fmt.Sprintf("%s %s %q has more than %d .md files; the rest were not read", s.Label, dirWord, dir, MaxCommandFiles))
			break
		}
		path := filepath.Join(dir, file)
		name, why := claimName(s, file, path)
		if why != "" {
			warns = append(warns, why)
			continue
		}
		data, why := readMarkdownFile(path)
		if why != "" {
			warns = append(warns, fmt.Sprintf("%s %s %q skipped: %s", s.Label, fileWord, path, why))
			continue
		}
		f, ws, ok := acceptFile(s, name, path, data)
		warns = append(warns, ws...)
		if ok {
			out = append(out, f)
		}
	}
	return out, warns
}

// PreRead is one ".md" file whose bytes the caller already holds, as ReadFiles
// takes it.
type PreRead struct {
	// Name is the file name with its ".md", with no directory part. It is checked
	// as ReadDir checks a name on disk.
	Name string
	// Data is the file's exact bytes.
	Data []byte
}

// ReadFiles does what ReadDir does for files the caller has already read, so that
// a caller which trusted a set of files by their bytes can load those same bytes
// and not read the disk again. It reads nothing from the filesystem.
//
// files are taken in file-name order, at most MaxCommandFiles of them, with the
// same warning for the rest. For each file the name rule, then s.Claim, then the
// size and UTF-8 rules, then the parse and s.Accept apply exactly as in ReadDir,
// with the same warning texts; a file path in a warning is s.Dir joined to the
// file's Name. s.Root and s.Project are not used: the directory checks belong to
// whoever read the files. An empty s.Dir means none and returns nothing, as in
// ReadDir.
func ReadFiles(s DirSpec, files []PreRead) ([]File, []string) {
	if s.Dir == "" {
		return nil, nil
	}
	dir := s.Dir
	if s.Project {
		dir = filepath.Clean(dir)
	}
	dirWord := s.Noun + "s directory"
	fileWord := s.Noun + " file"
	sorted := make([]PreRead, 0, len(files))
	for _, f := range files {
		if strings.HasSuffix(f.Name, ".md") {
			sorted = append(sorted, f)
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	var out []File
	var warns []string
	for i, pf := range sorted {
		if i >= MaxCommandFiles {
			warns = append(warns, fmt.Sprintf("%s %s %q has more than %d .md files; the rest were not read", s.Label, dirWord, dir, MaxCommandFiles))
			break
		}
		path := filepath.Join(dir, pf.Name)
		name, why := claimName(s, pf.Name, path)
		if why != "" {
			warns = append(warns, why)
			continue
		}
		if len(pf.Data) > MaxFileBytes {
			warns = append(warns, fmt.Sprintf("%s %s %q skipped: larger than %d bytes", s.Label, fileWord, path, MaxFileBytes))
			continue
		}
		if !utf8.Valid(pf.Data) {
			warns = append(warns, fmt.Sprintf("%s %s %q skipped: not valid UTF-8", s.Label, fileWord, path))
			continue
		}
		f, ws, ok := acceptFile(s, name, path, pf.Data)
		warns = append(warns, ws...)
		if ok {
			out = append(out, f)
		}
	}
	return out, warns
}

// claimName applies the name rule and s.Claim to the file called file (with its
// ".md") at path. It returns the lower-cased name, or why non-empty with the whole
// warning when the file is skipped.
func claimName(s DirSpec, file, path string) (name, why string) {
	fileWord := s.Noun + " file"
	// The name is checked as it is on disk, before lower-casing: a letter such as
	// the Kelvin sign lower-cases to ASCII "k" and would otherwise pass as a name
	// it does not spell.
	raw := strings.TrimSuffix(file, ".md")
	if !validName(raw) {
		return "", fmt.Sprintf("%s %s %q skipped: the name must be ASCII letters, digits and hyphens, starting with a letter, at most %d characters", s.Label, fileWord, path, MaxNameLen)
	}
	name = strings.ToLower(raw)
	if s.Claim != nil {
		if reason := s.Claim(name); reason != "" {
			return "", fmt.Sprintf("%s %s %q skipped: %s", s.Label, fileWord, path, reason)
		}
	}
	return name, ""
}

// acceptFile parses data as the file called name at path and applies s.Accept. It
// returns the file and the warnings for its notes, or ok false with the one
// warning for a file Accept refused.
func acceptFile(s DirSpec, name, path string, data []byte) (f File, warns []string, ok bool) {
	fileWord := s.Noun + " file"
	f = parseFile(string(data))
	f.Name, f.Path = name, path
	if s.Accept != nil {
		refuse, notes := s.Accept(f)
		if refuse != "" {
			return File{}, []string{fmt.Sprintf("%s %s %q skipped: %s", s.Label, fileWord, path, refuse)}, false
		}
		for _, n := range notes {
			warns = append(warns, fmt.Sprintf("%s %s %q: %s", s.Label, fileWord, path, n))
		}
	}
	return f, warns, true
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

// readMarkdownFile returns the content of the regular file at path. When it
// cannot, data is nil and why says in a few words.
//
// The entry is checked with Lstat before it is opened, because opening a FIFO
// blocks, and the opened file must be the one that check saw, so a link swapped
// in between is refused rather than followed.
func readMarkdownFile(path string) (data []byte, why string) {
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

// parseFile separates the optional frontmatter block of s from its body. The
// block is between a leading "---" line and the next "---" line; a file with no
// closing line has no frontmatter, so the whole file is the body and Unclosed
// is set. Blank lines and lines starting with "#" in the block are not pairs.
// The File's Name and Path are left for the caller to set.
func parseFile(s string) File {
	f := File{Text: s, Body: s}
	lines := strings.SplitAfter(s, "\n")
	if len(lines) == 0 || fenceLine(lines[0]) != "---" {
		return f
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if fenceLine(lines[i]) == "---" {
			end = i
			break
		}
	}
	if end < 0 {
		f.Unclosed = true
		return f
	}
	for i, l := range lines[1:end] {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		key, val, ok := strings.Cut(l, ":")
		p := Pair{Key: strings.TrimSpace(key), Line: i + 2, Colon: ok} // lines[0] is the file's line 1, so lines[1+i] is line i+2
		if ok {
			p.Value = unquote(strings.TrimSpace(val))
		}
		f.Pairs = append(f.Pairs, p)
	}
	f.Body = strings.Join(lines[end+1:], "")
	return f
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

// QuoteIfPrintable returns s as a Go-quoted string cut to at most maxQuoted
// characters, or "" when s is empty or holds a byte outside U+0020 to U+007E.
// Warnings use it for text a rule has not checked: only what is printable ASCII
// is echoed, so that nothing else a file holds there, in a project file or a
// global one, reaches the transcript through a warning.
func QuoteIfPrintable(s string) string {
	if s == "" || !printableASCII(s) {
		return ""
	}
	return fmt.Sprintf("%q", clip(s, maxQuoted))
}

// SpacesAsDrawn returns s with each tab replaced by the spaces the transcript
// draws for it and the spaces at the end of each line removed, which is what
// Expand does to a command before it is sent.
func SpacesAsDrawn(s string) string {
	return spacesAsDrawn(s)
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
