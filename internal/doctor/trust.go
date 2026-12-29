package doctor

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/projectfiles"
	"github.com/djm56/kirsch/internal/session"
)

// checkTrust names the trust line. Report lines match "[a-z]+" for the name.
const checkTrust = "trust"

// trustState is what the trust check decided, kept apart from the line's wording
// so nothing reads the text to find out.
type trustState int

const (
	// trustNotChecked: no decision was made: the config did not load, there is no
	// workspace, there are no covered files, or the record's location was not
	// checked. A project hook notice says nothing in this state.
	trustNotChecked trustState = iota
	// trustTrusted: the trust record holds exactly the current covered files.
	trustTrusted
	// trustUntrusted: the files are not trusted, for whatever reason (no record, a
	// changed or old-format record, or a record that cannot be used).
	trustUntrusted
)

// trustResult reports whether the project's covered files (its config, project
// commands and project agent profiles, amendment 116) are trusted, reading what
// kirsch reads at start: it enumerates the files, then compares their manifest
// with the trust record. It only reads; it records nothing and prints no file
// content, only counts and workspace-relative paths.
//
// Every state kirsch can start in is a line, and none is a fail, because an
// untrusted project never stops kirsch starting; it makes kirsch ignore the
// project's allow entries, commands, profiles and hooks. The second return value
// is the decision itself (trustState), for the hook notice:
//   - config not loaded or no workspace: a warn, nothing checked, as the lines
//     around it;
//   - no covered files: ok, nothing to trust;
//   - the trust record's folder cannot be worked out or checked, is inside the
//     workspace, or the record cannot be read: a warn saying nothing is trusted;
//   - the record holds exactly the current files: ok, trusted;
//   - otherwise a warn, "not trusted", naming what changed when a record exists,
//     that the record is in an old format, or that none was made, and ending in
//     the fix, kirsch trust.
//
// o.DataRootInsideWorkspace is the same check kirsch makes at start. Without it
// the line cannot say a record is safe, so it warns.
//
// The enumeration also reports the files and folders it skipped (a linked
// folder, a bad name, a file over the cap). Those are never covered and never
// loaded, so they do not change the trust answer, but the line says so: it adds
// "skipped: ..." to whatever it would have said, and an ok becomes a warn, so it
// never reads "nothing to trust" or "trusted" while a file was passed over. The
// skip text names paths only, never file content.
func trustResult(out Outcome, o Options) (Result, trustState) {
	switch {
	case !out.ConfigLoaded:
		return Result{StatusWarn, checkTrust, skippedNoConfig}, trustNotChecked
	case out.Workspace == nil:
		return Result{StatusWarn, checkTrust, skippedNoWorkspace}, trustNotChecked
	}
	set, warns := projectfiles.Enumerate(out.Workspace.Root, out.Config.ProjectConfigData)
	if len(warns) == 0 {
		return trustForSet(out, o, set)
	}
	if len(set) == 0 {
		return Result{StatusWarn, checkTrust, "nothing to trust, but project files were skipped: " + skippedText(warns)}, trustNotChecked
	}
	res, state := trustForSet(out, o, set)
	res.Detail += "; project files were skipped: " + skippedText(warns)
	if res.Status == StatusOK {
		res.Status = StatusWarn
	}
	return res, state
}

// withHookNotice adds the count of project hooks that are not applied to the
// trust line, as a warn, when the project files are untrusted and the config holds
// valid hooks (amendment 122 (2): an untrusted project's hooks are ignored with a
// doctor warning). It adds nothing when state is not trustUntrusted (trusted, or
// no decision was made), when there are no valid project hooks, or when the config
// did not load. A project hooks list refused whole is not counted: Load already
// warns about it.
//
// This is a stopgap: m85-d8's hook listing in doctor replaces it.
func withHookNotice(out Outcome, res Result, state trustState) Result {
	if !out.ConfigLoaded || state != trustUntrusted {
		return res
	}
	n := 0
	for _, e := range out.Config.HookEntries(false) {
		if e.Reason == config.HookEntryNotTrusted {
			n++
		}
	}
	if n == 0 {
		return res
	}
	res.Status = StatusWarn
	// The line already says that nothing is trusted, so the notice does not repeat it.
	res.Detail += "; " + plural(n, "project hook", "project hooks") + " not applied"
	return res
}

// maxSkippedShown is how many skip warnings the trust line spells out; the rest
// are counted, so one line stays one line.
const maxSkippedShown = 3

// skippedText renders the enumeration's skip warnings for the one-line report:
// the first maxSkippedShown, each with control characters quoted, then a count of
// the others.
func skippedText(warns []string) string {
	shown := warns
	if len(shown) > maxSkippedShown {
		shown = shown[:maxSkippedShown]
	}
	parts := make([]string, 0, len(shown)+1)
	for _, w := range shown {
		parts = append(parts, oneLine(quotePath(w)))
	}
	if extra := len(warns) - len(shown); extra > 0 {
		parts = append(parts, fmt.Sprintf("and %d more", extra))
	}
	return strings.Join(parts, "; ")
}

// trustForSet is the trust line for a workspace whose enumeration found set; see
// trustResult for the states. An empty set needs no trust.
func trustForSet(out Outcome, o Options, set projectfiles.Set) (Result, trustState) {
	if len(set) == 0 {
		return Result{StatusOK, checkTrust, "nothing to trust: no project config, commands or agent profiles"}, trustNotChecked
	}
	covered := describeSet(set)
	root, err := stateRootFor(out.Config.Session.StorageDir, o.HomeDir)
	if err != nil {
		return Result{StatusWarn, checkTrust, "trust record unavailable, nothing is trusted: " + errText(err, "") + "; " + covered}, trustUntrusted
	}
	if o.DataRootInsideWorkspace == nil {
		return Result{StatusWarn, checkTrust, "not checked: the trust record's location was not checked against the workspace; " + covered}, trustNotChecked
	}
	inside, err := o.DataRootInsideWorkspace(root, out.Workspace.CanonicalRoot)
	if err != nil {
		return Result{StatusWarn, checkTrust, "trust record unavailable, nothing is trusted: " + errText(err, "") + "; " + covered}, trustUntrusted
	}
	if inside {
		return Result{StatusWarn, checkTrust, "trust record would be inside the workspace, nothing is trusted; set [session] storage_dir in the global config to a folder outside the workspace; " + covered}, trustUntrusted
	}
	rec, err := session.LookupTrust(root, out.Workspace.CanonicalRoot)
	if err != nil {
		return Result{StatusWarn, checkTrust, "trust record unreadable, nothing is trusted: " + errText(err, "") + "; run kirsch trust to replace it; " + covered}, trustUntrusted
	}
	manifest := set.Manifest()
	switch {
	case rec.Present && rec.Manifest.Equal(manifest):
		return Result{StatusOK, checkTrust, "trusted: " + covered}, trustTrusted
	case rec.Present:
		diff := projectfiles.Compare(rec.Manifest, manifest)
		return Result{StatusWarn, checkTrust, oneLine("not trusted: changed since it was trusted: " + diff.Render(quotePath) + "; run kirsch trust")}, trustUntrusted
	case rec.Legacy:
		return Result{StatusWarn, checkTrust, "not trusted: the earlier trust record is in an old format and trusts nothing; run kirsch trust; " + covered}, trustUntrusted
	}
	return Result{StatusWarn, checkTrust, "not trusted: run kirsch trust; " + covered}, trustUntrusted
}

// describeSet counts the covered files by kind for one line: "1 config, 2
// commands, 1 agent profile". It lists only kinds that have files.
func describeSet(set projectfiles.Set) string {
	var parts []string
	if n := len(set.ByKind(projectfiles.KindConfig)); n > 0 {
		parts = append(parts, "1 config")
	}
	if n := len(set.ByKind(projectfiles.KindCommand)); n > 0 {
		parts = append(parts, plural(n, "command", "commands"))
	}
	if n := len(set.ByKind(projectfiles.KindProfile)); n > 0 {
		parts = append(parts, plural(n, "agent profile", "agent profiles"))
	}
	return strings.Join(parts, ", ")
}

// plural words n of something: "1 command", "3 commands".
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// quotePath returns p as it is when every rune is printable, and as a Go quoted
// string otherwise, so a control character in a file name read from a repository
// cannot rewrite the report line.
func quotePath(p string) string {
	for _, r := range p {
		if !unicode.IsPrint(r) {
			return strconv.Quote(p)
		}
	}
	return p
}
