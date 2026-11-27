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
// only when the trust record in the data root holds the project file's hash for
// this workspace and the data root is not inside the workspace; the policy is
// built from cfg afterwards, so entries that are not trusted never reach it.
//
// It returns the notices to show the user, in order. A project file with no
// accepted allow entries gives none. A data root that cannot be resolved or
// checked, or a trust record that cannot be read, gives a notice saying nothing
// is trusted, then the not-trusted notice; a data root inside the workspace
// gives insideWorkspaceNotice in the same place, and no record is read.
// canonicalRoot is the workspace's canonical root, the key the trust record uses.
func resolveProjectPolicy(cfg *config.Config, canonicalRoot string) []string {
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
	trusted, err := session.IsTrusted(root, canonicalRoot, cfg.ProjectConfigSHA256)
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

// announcePolicyNotices writes each notice from resolveProjectPolicy to the debug
// log and queues it to the TUI as a transcript notice, in order. The program must
// be attached first, which is why run calls it after startupPostAttach.
func announcePolicyNotices(a *app.App, log *telemetry.Logger, notices []string) {
	for _, n := range notices {
		log.Warn("policy", "detail", n)
		a.SendNotice(n)
	}
}

// runTrust implements `kirsch trust`. cfg is the loaded config, projectPath the
// project file's path and canonicalRoot the workspace's canonical root.
//
// It prints the project file's path and each accepted allow entry, one per
// line, then asks "trust these entries? [y/N] " and reads one line from stdin.
// "y" or "Y" records the file's hash in the trust record; anything else, and
// end of input, records nothing. yes skips the question. A project file that is
// missing or has no accepted allow entries prints a line saying there is
// nothing to trust. Each of these ends with a nil error. Refused entries are
// reported on stderr. An error is returned when the data root cannot be
// resolved or checked (the error says the trust record is unavailable), when it
// is the workspace or inside it (the error names insideWorkspaceRemedy) -- in
// both cases nothing is printed, asked or recorded -- when stdin cannot be read,
// or when the record cannot be written.
func runTrust(stdin io.Reader, stdout, stderr io.Writer, cfg config.Config, warnings []config.Warning, projectPath, canonicalRoot string, yes bool) error {
	for _, w := range warnings {
		if w.Kind == config.WarnAllowRefused {
			if err := say(stderr, "warning: %s\n", visible(w.String())); err != nil {
				return err
			}
		}
	}

	if _, err := os.Stat(projectPath); errors.Is(err, os.ErrNotExist) {
		return say(stdout, "nothing to trust: no project config at %s\n", visible(projectPath))
	}
	entries := cfg.Policy.ProjectAllow
	if len(entries) == 0 {
		return say(stdout, "nothing to trust: %s has no policy.allow entries\n", visible(projectPath))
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

	if err := say(stdout, "project config: %s\n", visible(projectPath)); err != nil {
		return err
	}
	for _, e := range entries {
		if err := say(stdout, "  %s\n", visible(e)); err != nil {
			return err
		}
	}

	if !yes {
		if err := say(stdout, "trust these entries? [y/N] "); err != nil {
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

	if err := session.RecordTrust(root, canonicalRoot, cfg.ProjectConfigSHA256); err != nil {
		return err
	}
	return say(stdout, "trusted %d allow entries from %s\n", len(entries), visible(projectPath))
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
