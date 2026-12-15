package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"github.com/djm56/kirsch/internal/app"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/projectfiles"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/telemetry"
)

// trustInput is where `kirsch trust` reads its answer. It is a variable so a
// test can feed it; production leaves it as the terminal's stdin.
var trustInput io.Reader = os.Stdin

// notTrustedNotice is the start-up notice for a project file whose allow
// entries are not applied because its content is not trusted. n is the number
// of entries.
func notTrustedNotice(n int) string {
	return fmt.Sprintf("project policy not trusted: run kirsch trust to use %d allow entries from .kirsch/config.toml", n)
}

// insideWorkspaceNotice is the start-up notice for a trust record that lies in
// the workspace: a patch the model writes could then edit it, so no record is
// honoured.
const insideWorkspaceNotice = "project policy trust record is inside the workspace, nothing is trusted"

// insideWorkspaceRemedy is what `kirsch trust` tells the operator to do when it
// refuses a record inside the workspace.
const insideWorkspaceRemedy = "set [session] storage_dir in the global config to a folder outside the workspace"

// existingAncestor returns the nearest folder or file on path that exists --
// path itself when it exists, otherwise its closest existing ancestor -- made
// absolute and cleaned, with every symlink in it resolved. The data root may not
// exist before the first trust, and a symlink in an existing ancestor still
// decides where it would be.
//
// A part of path that does not exist is dropped and its parent tried. That
// includes a dangling symlink, a link whose target does not exist: it is
// treated as not existing, so the check moves to the folder holding the link.
// Any other error -- a part of path that is a regular file (ENOTDIR), a folder
// that cannot be searched, a symlink cycle -- is returned. An error that names
// a path (*fs.PathError, as for a folder that cannot be searched) is returned
// as it is; one that does not is wrapped with the path being resolved.
// EvalSymlinks returns a bare "not a directory" for a part that is a regular
// file and "EvalSymlinks: too many links" for a cycle, so those two are wrapped.
//
// The filesystem root always exists, so the walk ends there at the latest; the
// parent == dir test only guarantees that the loop ends, and it returns the
// root's own error.
func existingAncestor(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	dir := abs
	for {
		resolved, err := filepath.EvalSymlinks(dir)
		if err == nil {
			return resolved, nil
		}
		parent := filepath.Dir(dir)
		if !errors.Is(err, os.ErrNotExist) || parent == dir {
			var pathErr *fs.PathError
			if errors.As(err, &pathErr) {
				return "", err
			}
			return "", fmt.Errorf("resolve %s: %w", dir, err)
		}
		dir = parent
	}
}

// dataRootInsideWorkspace reports whether the data root is the workspace or lies
// inside it. A trust record there could be rewritten by an edit the model makes.
//
// It decides by file identity, not by comparing path text. It stats the
// workspace, following symlinks, then walks from the data root's nearest
// existing ancestor (see existingAncestor, which resolves symlinks first) up to
// the filesystem root, and reports true when any folder on the way is the same
// file as the workspace (os.SameFile: the same device and inode). So a spelling
// the filesystem treats as the workspace -- different case or a different
// Unicode normalisation on a case-insensitive volume such as APFS, a symlink --
// is caught where comparing bytes would miss it.
//
// An error statting the workspace, finding the ancestor, or statting a folder
// on the way is returned with false; both callers then trust nothing.
func dataRootInsideWorkspace(dataRoot, canonicalRoot string) (bool, error) {
	ws, err := os.Stat(canonicalRoot)
	if err != nil {
		return false, err
	}
	dir, err := existingAncestor(dataRoot)
	if err != nil {
		return false, err
	}
	for {
		fi, err := os.Stat(dir)
		if err != nil {
			return false, err
		}
		if os.SameFile(fi, ws) {
			return true, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false, nil
		}
		dir = parent
	}
}

// resolveProjectPolicy decides, for a normal start, whether the project file's
// policy.allow entries apply. It sets cfg.Policy.ProjectAllowTrusted to true
// only when the trust record in the data root holds, for this workspace, a
// manifest equal to the project's current covered files (the config, the project
// commands and the project agent profiles: the same paths and hashes, none added
// or removed) and the data root is not inside the workspace; the policy is built
// from cfg afterwards, so entries that are not trusted never reach it.
//
// It returns the notices to show the user, in order. A project file with no
// accepted allow entries gives none: tightening keys apply without trust, and
// loader gating and its notices come with amendment 116's second step. A data
// root that cannot be resolved or checked, or a trust record that cannot be read,
// gives a notice saying nothing is trusted, then the not-trusted notice; a data
// root inside the workspace gives insideWorkspaceNotice in the same place, and no
// record is read. A record in the old format trusts nothing and gives only the
// not-trusted notice. wsRoot is the workspace root the loaders read, and
// canonicalRoot its canonical form, the key the trust record uses.
func resolveProjectPolicy(cfg *config.Config, wsRoot, canonicalRoot string) []string {
	cfg.Policy.ProjectAllowTrusted = false
	n := len(cfg.Policy.ProjectAllow)
	if n == 0 {
		return nil
	}

	root, err := session.StateRoot(cfg.Session.StorageDir)
	if err != nil {
		return []string{
			fmt.Sprintf("project policy trust record unavailable, nothing is trusted: %v", err),
			notTrustedNotice(n),
		}
	}
	inside, err := dataRootInsideWorkspace(root, canonicalRoot)
	if err != nil {
		return []string{
			fmt.Sprintf("project policy trust record unavailable, nothing is trusted: %v", err),
			notTrustedNotice(n),
		}
	}
	if inside {
		return []string{insideWorkspaceNotice, notTrustedNotice(n)}
	}
	// The enumeration warnings are the loaders' own and are shown by them.
	set, _ := projectfiles.Enumerate(wsRoot, cfg.ProjectConfigData)
	trusted, err := session.IsTrusted(root, canonicalRoot, set.Manifest())
	if err != nil {
		return []string{
			fmt.Sprintf("project policy trust record unreadable, nothing is trusted: %v", err),
			notTrustedNotice(n),
		}
	}
	if !trusted {
		return []string{notTrustedNotice(n)}
	}
	cfg.Policy.ProjectAllowTrusted = true
	return nil
}

// projectIgnoredText is the loud warning for a project config that was ignored
// whole (config.WarnProjectFileIgnored): its path and reason, and the two
// things the user needs to know. Every setting in it is lost, tightening keys
// included, so a policy it tightened is looser than before; and the fix is to
// make it a regular file. Both the start-up notice and `kirsch trust` use it.
func projectIgnoredText(w config.Warning) string {
	return fmt.Sprintf("%s; none of its settings apply, tightening keys included. Make it a regular file, not a link, to use it", visible(w.String()))
}

// projectIgnoredNotices returns the start-up notice for each warning in
// warnings of kind config.WarnProjectFileIgnored, in order: the project config
// was ignored whole, so the policy is looser than the file said. Other warnings
// give none; they are shown on their own route. A start with a usable or
// missing project config gives none.
func projectIgnoredNotices(warnings []config.Warning) []string {
	var notices []string
	for _, w := range warnings {
		if w.Kind == config.WarnProjectFileIgnored {
			notices = append(notices, projectIgnoredText(w))
		}
	}
	return notices
}

// announcePolicyNotices writes each notice from resolveProjectPolicy to the debug
// log and queues it to the TUI as a transcript notice, in order. The program must
// be attached first, which is why run calls it after startupPostAttach.
func announcePolicyNotices(a *app.App, log *telemetry.Logger, notices []string) {
	for _, n := range notices {
		log.Warn("policy", "detail", n)
		a.SendNotice(n)
	}
}

// trustPrompt is the question `kirsch trust` asks.
const trustPrompt = "trust these files? [y/N] "

// kindHeadings are the headings `kirsch trust` prints over each kind of covered
// file, in the order the kinds are listed.
var kindHeadings = map[projectfiles.Kind]string{
	projectfiles.KindConfig:  "config:",
	projectfiles.KindCommand: "commands:",
	projectfiles.KindProfile: "profiles:",
}

// runTrust implements `kirsch trust`. cfg is the loaded config, wsRoot the
// workspace root the loaders read and canonicalRoot its canonical form, the key
// of the trust record.
//
// It lists the covered files (see projectfiles.Enumerate): the workspace, then
// each file grouped under "config:", "commands:" and "profiles:" with its
// workspace-relative path, and under the config each accepted allow entry. When
// the workspace already has a manifest in the record that differs from the
// current set, it says which files were added, removed or changed; a record in
// the old format is named as trusting nothing. Then it asks "trust these files?
// [y/N] " and reads one line from stdin. "y" or "Y" records the manifest of the
// current set; anything else, and end of input, records nothing and prints
// "nothing trusted". yes skips the question. An empty covered set prints a line
// saying there is nothing to trust; when the project config was ignored whole
// (a symlink or not a regular file) that line names its path and says it was
// ignored, rather than that there is no project config. Each of these ends with
// a nil error. Refused entries, an ignored project config (projectIgnoredText)
// and the loaders' skip warnings are reported on stderr. An error is
// returned when the data root cannot be resolved or checked (the error says the
// trust record is unavailable), when it is the workspace or inside it (the error
// names insideWorkspaceRemedy) -- in both cases nothing is printed, asked or
// recorded -- when stdin cannot be read, or when the record cannot be written. A
// trust record that cannot be read is reported on stderr and replaced.
func runTrust(stdin io.Reader, stdout, stderr io.Writer, cfg config.Config, warnings []config.Warning, wsRoot, canonicalRoot string, yes bool) error {
	ignoredConfig := "" // path of a project config ignored whole, if any
	for _, w := range warnings {
		if w.Kind == config.WarnAllowRefused {
			if err := say(stderr, "warning: %s\n", visible(w.String())); err != nil {
				return err
			}
		}
		if w.Kind == config.WarnProjectFileIgnored {
			ignoredConfig = w.File
			if err := say(stderr, "warning: %s\n", projectIgnoredText(w)); err != nil {
				return err
			}
		}
	}

	set, enumWarnings := projectfiles.Enumerate(wsRoot, cfg.ProjectConfigData)
	for _, w := range enumWarnings {
		if err := say(stderr, "warning: %s\n", visible(w)); err != nil {
			return err
		}
	}
	if len(set) == 0 {
		if ignoredConfig != "" {
			return say(stdout, "nothing to trust: the project config at %s was ignored (see the warning), and %s has no commands or agent profiles\n", visible(ignoredConfig), visible(wsRoot))
		}
		return say(stdout, "nothing to trust: %s has no project config, commands or agent profiles\n", visible(wsRoot))
	}

	// A record in the workspace could be rewritten by a patch, so none is made
	// there; this is checked before asking so the operator is not asked.
	root, err := session.StateRoot(cfg.Session.StorageDir)
	if err != nil {
		return fmt.Errorf("trust record unavailable, nothing was recorded: %w", err)
	}
	inside, err := dataRootInsideWorkspace(root, canonicalRoot)
	if err != nil {
		return fmt.Errorf("trust record unavailable, nothing was recorded: %w", err)
	}
	if inside {
		return fmt.Errorf("the trust record would be inside the workspace (%s), nothing was recorded: %s", visible(root), insideWorkspaceRemedy)
	}

	if err := say(stdout, "workspace: %s\n", visible(canonicalRoot)); err != nil {
		return err
	}
	for _, k := range projectfiles.Kinds {
		files := set.ByKind(k)
		if len(files) == 0 {
			continue
		}
		if err := say(stdout, "%s\n", kindHeadings[k]); err != nil {
			return err
		}
		for _, f := range files {
			if err := say(stdout, "  %s\n", visible(f.Path)); err != nil {
				return err
			}
			if k != projectfiles.KindConfig {
				continue
			}
			for _, e := range cfg.Policy.ProjectAllow {
				if err := say(stdout, "    allow: %s\n", visible(e)); err != nil {
					return err
				}
			}
		}
	}

	manifest := set.Manifest()
	rec, err := session.LookupTrust(root, canonicalRoot)
	switch {
	case err != nil:
		if err := say(stderr, "warning: %s; it will be replaced\n", visible(err.Error())); err != nil {
			return err
		}
	case rec.Present && !rec.Manifest.Equal(manifest):
		diff := projectfiles.Compare(rec.Manifest, manifest)
		if err := say(stdout, "changed since it was trusted: %s\n", diff.Render(visible)); err != nil {
			return err
		}
	case rec.Legacy:
		if err := say(stdout, "the earlier trust record for this workspace is in an old format and trusts nothing\n"); err != nil {
			return err
		}
	}

	if !yes {
		if err := say(stdout, trustPrompt); err != nil {
			return err
		}
		line, err := bufio.NewReader(stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("read answer: %w", err)
		}
		if answer := strings.TrimSpace(line); answer != "y" && answer != "Y" {
			return say(stdout, "nothing trusted\n")
		}
	}

	if err := session.RecordTrust(root, canonicalRoot, manifest); err != nil {
		return err
	}
	return say(stdout, "trusted %d files in %s\n", len(manifest), visible(canonicalRoot))
}

// say writes one formatted piece of output and returns the write's error.
func say(w io.Writer, format string, args ...any) error {
	_, err := fmt.Fprintf(w, format, args...)
	return err
}

// visible returns s unchanged when every rune is printable, and as a Go quoted
// string otherwise, so a control character or escape sequence in a path or an
// entry read from a repository file cannot rewrite what the terminal shows.
func visible(s string) string {
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return strconv.Quote(s)
		}
	}
	return s
}
