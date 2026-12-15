// Package projectfiles lists the files of a project that one `kirsch trust`
// covers, and compares two such lists.
//
// A repository can change what Kirsch does in three ways: its
// .kirsch/config.toml, its project slash commands (.kirsch/commands/*.md) and its
// project agent profiles (.kirsch/agents/*.md). Amendment 116 makes trust cover
// all three together. Enumerate returns the covered files with their exact bytes
// and SHA-256, so that the set the operator trusts and the set a loader reads can
// be the same bytes: a caller that loads from File.Data cannot load something
// other than what was hashed.
//
// The two Markdown directories are enumerated through command.ReadDir, the
// function both loaders read through, so the file-name rule, the symlink rule,
// the size and file-count caps and the UTF-8 rule are the loaders' own and
// cannot drift from them. The package imports only internal/command.
package projectfiles

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/djm56/kirsch/internal/command"
)

// Kind says what a covered file is.
type Kind string

// The kinds of covered file, in the order `kirsch trust` lists them.
const (
	// KindConfig is the project's .kirsch/config.toml.
	KindConfig Kind = "config"
	// KindCommand is a project slash command, a .md file in .kirsch/commands.
	KindCommand Kind = "commands"
	// KindProfile is a project agent profile, a .md file in .kirsch/agents.
	KindProfile Kind = "profiles"
)

// Kinds lists every kind in display order.
var Kinds = []Kind{KindConfig, KindCommand, KindProfile}

// ConfigPath is the project config's workspace-relative path.
const ConfigPath = ".kirsch/config.toml"

// File is one covered file.
type File struct {
	// Path is the file's path relative to the workspace root, with forward
	// slashes, as it is spelled on disk (a command file keeps its case).
	Path string
	// Kind is what the file is.
	Kind Kind
	// Data is the file's exact bytes. A loader that wants what was trusted reads
	// these and not the disk.
	Data []byte
	// SHA256 is the SHA-256 of Data, lower-case hex.
	SHA256 string
}

// Set is the covered files of one workspace, sorted by Path.
type Set []File

// Enumerate lists the covered files of the workspace at root.
//
// configData is the project config's bytes as the config loader read and parsed
// them (config.Config.ProjectConfigData), or nil when the file is absent or was
// refused. It is passed in, not read again, so that the hash is of the bytes that
// were parsed. A non-nil configData, even an empty one, makes the config a
// covered file.
//
// The commands and agents directories are read with command.ReadDir as a project
// directory (Project: true): a directory that is a symlink, or has a symlink in
// any component below root, is skipped; only regular files are read; a file that
// is not valid UTF-8, is over command.MaxFileBytes, has an invalid name, or is
// past command.MaxCommandFiles is skipped. Subdirectories are never entered.
// Neither loader's Claim or Accept hook is applied, so the set is a superset of
// what loads: a file a loader would later refuse for its text, or for a name
// already taken, is still covered. That is deliberate; covering too much only
// asks the operator to trust a file that then does nothing.
//
// The returned warnings are command.ReadDir's, one for each directory or file it
// skipped, in the loaders' wording. root is used as given (the loaders are given
// the workspace root, not its canonical form).
func Enumerate(root string, configData []byte) (Set, []string) {
	set, commandWarns, agentWarns := EnumerateSplit(root, configData)
	return set, append(commandWarns, agentWarns...)
}

// EnumerateSplit is Enumerate with the warnings kept apart by directory: those
// for .kirsch/commands, then those for .kirsch/agents. Enumerate returns them
// joined in that order. A caller that logs or caps the two folders separately,
// as the start does, uses this.
func EnumerateSplit(root string, configData []byte) (set Set, commandWarns, agentWarns []string) {
	if configData != nil {
		set = append(set, newFile(ConfigPath, KindConfig, configData))
	}
	root = filepath.Clean(root)
	for _, d := range []struct {
		sub  string
		noun string
		kind Kind
	}{
		{"commands", "command", KindCommand},
		{"agents", "agent", KindProfile},
	} {
		files, w := command.ReadDir(command.DirSpec{
			Dir:     filepath.Join(root, ".kirsch", d.sub),
			Root:    root,
			Noun:    d.noun,
			Label:   "project",
			Project: true,
		})
		if d.kind == KindCommand {
			commandWarns = append(commandWarns, w...)
		} else {
			agentWarns = append(agentWarns, w...)
		}
		for _, f := range files {
			rel, err := filepath.Rel(root, f.Path)
			if err != nil {
				// ReadDir only returns paths under root, so this cannot happen;
				// leaving the file out is the safe failure, since a file that is
				// not covered is not loaded from here either.
				continue
			}
			set = append(set, newFile(filepath.ToSlash(rel), d.kind, []byte(f.Text)))
		}
	}
	sort.Slice(set, func(i, j int) bool { return set[i].Path < set[j].Path })
	return set, commandWarns, agentWarns
}

// newFile builds a File and hashes its bytes.
func newFile(path string, kind Kind, data []byte) File {
	sum := sha256.Sum256(data)
	return File{Path: path, Kind: kind, Data: data, SHA256: hex.EncodeToString(sum[:])}
}

// ByKind returns the files of kind k, in path order.
func (s Set) ByKind(k Kind) []File {
	var out []File
	for _, f := range s {
		if f.Kind == k {
			out = append(out, f)
		}
	}
	return out
}

// PreRead returns the files of kind k (KindCommand or KindProfile) as the
// pre-read input of command.ReadFiles, command.LoadFiles and
// agent.LoadProfilesFiles: each file's name and its exact bytes, the same bytes
// Manifest hashed. The slice holds file names only, so it is meant for the one
// directory a kind comes from.
func (s Set) PreRead(k Kind) []command.PreRead {
	var out []command.PreRead
	for _, f := range s.ByKind(k) {
		out = append(out, command.PreRead{Name: path.Base(f.Path), Data: f.Data})
	}
	return out
}

// Manifest returns the set's paths and hashes, sorted by path. It holds no file
// content.
func (s Set) Manifest() Manifest {
	m := make(Manifest, 0, len(s))
	for _, f := range s {
		m = append(m, Entry{Path: f.Path, SHA256: f.SHA256})
	}
	m.sort()
	return m
}

// Entry is one line of a manifest: a file's relative path and its SHA-256.
type Entry struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// Manifest is what a trust record holds for a workspace: the covered files and
// their hashes. Trust holds only while the current covered set has exactly the
// manifest's paths and hashes.
type Manifest []Entry

// sort orders m by path.
func (m Manifest) sort() {
	sort.Slice(m, func(i, j int) bool { return m[i].Path < m[j].Path })
}

// Normalized returns a sorted copy of m, so that two manifests holding the same
// entries compare equal whatever order they were stored in.
func (m Manifest) Normalized() Manifest {
	out := append(Manifest(nil), m...)
	out.sort()
	return out
}

// Equal reports whether m and o hold the same paths with the same hashes: no
// file added, none removed, none changed. Order does not matter.
func (m Manifest) Equal(o Manifest) bool {
	if len(m) != len(o) {
		return false
	}
	a, b := m.Normalized(), o.Normalized()
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Diff names what differs between a trusted manifest and the current one. Each
// list is sorted.
type Diff struct {
	// Added are paths in the current set that the trusted manifest lacks.
	Added []string
	// Removed are paths in the trusted manifest that the current set lacks.
	Removed []string
	// Changed are paths in both whose hash differs.
	Changed []string
}

// Compare returns what changed from trusted to current.
func Compare(trusted, current Manifest) Diff {
	was := make(map[string]string, len(trusted))
	for _, e := range trusted {
		was[e.Path] = e.SHA256
	}
	var d Diff
	seen := make(map[string]bool, len(current))
	for _, e := range current {
		seen[e.Path] = true
		old, ok := was[e.Path]
		switch {
		case !ok:
			d.Added = append(d.Added, e.Path)
		case old != e.SHA256:
			d.Changed = append(d.Changed, e.Path)
		}
	}
	for _, e := range trusted {
		if !seen[e.Path] {
			d.Removed = append(d.Removed, e.Path)
		}
	}
	sort.Strings(d.Added)
	sort.Strings(d.Removed)
	sort.Strings(d.Changed)
	return d
}

// Empty reports whether nothing differs.
func (d Diff) Empty() bool {
	return len(d.Added) == 0 && len(d.Removed) == 0 && len(d.Changed) == 0
}

// String renders the diff on one line for a prompt or a notice, for example
// "added .kirsch/agents/x.md; changed .kirsch/config.toml". Each path goes
// through quote, which the caller uses to make a path safe to print; a nil quote
// leaves paths as they are. An empty diff gives "no change".
func (d Diff) String() string { return d.Render(nil) }

// Render is String with a path-quoting function.
func (d Diff) Render(quote func(string) string) string {
	if quote == nil {
		quote = func(s string) string { return s }
	}
	var parts []string
	for _, g := range []struct {
		word  string
		paths []string
	}{{"added", d.Added}, {"removed", d.Removed}, {"changed", d.Changed}} {
		if len(g.paths) == 0 {
			continue
		}
		q := make([]string, len(g.paths))
		for i, p := range g.paths {
			q[i] = quote(p)
		}
		parts = append(parts, fmt.Sprintf("%s %s", g.word, strings.Join(q, ", ")))
	}
	if len(parts) == 0 {
		return "no change"
	}
	return strings.Join(parts, "; ")
}
