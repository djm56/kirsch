package doctor

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/djm56/kirsch/internal/projectfiles"
	"github.com/djm56/kirsch/internal/session"
)

// checkTrust names the trust line. Report lines match "[a-z]+" for the name.
const checkTrust = "trust"

// trustResult reports whether the project's covered files (its config, project
// commands and project agent profiles, amendment 116) are trusted, reading what
// kirsch reads at start: it enumerates the files, then compares their manifest
// with the trust record. It only reads; it records nothing and prints no file
// content, only counts and workspace-relative paths.
//
// Every state kirsch can start in is a line, and none is a fail, because an
// untrusted project never stops kirsch starting; it makes kirsch ignore the
// project's allow entries, commands and profiles:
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
func trustResult(out Outcome, o Options) Result {
	switch {
	case !out.ConfigLoaded:
		return Result{StatusWarn, checkTrust, skippedNoConfig}
	case out.Workspace == nil:
		return Result{StatusWarn, checkTrust, skippedNoWorkspace}
	}
	set, _ := projectfiles.Enumerate(out.Workspace.Root, out.Config.ProjectConfigData)
	if len(set) == 0 {
		return Result{StatusOK, checkTrust, "nothing to trust: no project config, commands or agent profiles"}
	}
	covered := describeSet(set)
	root, err := stateRootFor(out.Config.Session.StorageDir, o.HomeDir)
	if err != nil {
		return Result{StatusWarn, checkTrust, "trust record unavailable, nothing is trusted: " + errText(err, "") + "; " + covered}
	}
	if o.DataRootInsideWorkspace == nil {
		return Result{StatusWarn, checkTrust, "not checked: the trust record's location was not checked against the workspace; " + covered}
	}
	inside, err := o.DataRootInsideWorkspace(root, out.Workspace.CanonicalRoot)
	if err != nil {
		return Result{StatusWarn, checkTrust, "trust record unavailable, nothing is trusted: " + errText(err, "") + "; " + covered}
	}
	if inside {
		return Result{StatusWarn, checkTrust, "trust record would be inside the workspace, nothing is trusted; set [session] storage_dir in the global config to a folder outside the workspace; " + covered}
	}
	rec, err := session.LookupTrust(root, out.Workspace.CanonicalRoot)
	if err != nil {
		return Result{StatusWarn, checkTrust, "trust record unreadable, nothing is trusted: " + errText(err, "") + "; run kirsch trust to replace it; " + covered}
	}
	manifest := set.Manifest()
	switch {
	case rec.Present && rec.Manifest.Equal(manifest):
		return Result{StatusOK, checkTrust, "trusted: " + covered}
	case rec.Present:
		diff := projectfiles.Compare(rec.Manifest, manifest)
		return Result{StatusWarn, checkTrust, oneLine("not trusted: changed since it was trusted: " + diff.Render(quotePath) + "; run kirsch trust")}
	case rec.Legacy:
		return Result{StatusWarn, checkTrust, "not trusted: the earlier trust record is in an old format and trusts nothing; run kirsch trust; " + covered}
	}
	return Result{StatusWarn, checkTrust, "not trusted: run kirsch trust; " + covered}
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
