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

	"github.com/djm56/kirsch/internal/app"
	"github.com/djm56/kirsch/internal/command"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/projectfiles"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/textsafe"
)

// trustInput is where `kirsch trust` reads its answer. It is a variable so a
// test can feed it; production leaves it as the terminal's stdin.
var trustInput io.Reader = os.Stdin

// countNoun words n of something: "1 command", "3 commands".
func countNoun(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// notTrustedNotice is the start-up notice for project files that are not applied
// because they are not trusted (amendments 116 and 122): it names how many allow
// entries, project hooks, project commands and project agent profiles were left
// out, in that order, for example
//
//	project files not trusted: run kirsch trust to use 2 allow entries, 1 hook and 3 commands from .kirsch
//
// A count of zero is left out and the rest are joined with commas and "and". It
// returns "" when all four are zero, because nothing was left out to name.
func notTrustedNotice(allow, hooks, commands, profiles int) string {
	var parts []string
	if allow > 0 {
		parts = append(parts, countNoun(allow, "allow entry", "allow entries"))
	}
	if hooks > 0 {
		parts = append(parts, countNoun(hooks, "hook", "hooks"))
	}
	if commands > 0 {
		parts = append(parts, countNoun(commands, "command", "commands"))
	}
	if profiles > 0 {
		parts = append(parts, countNoun(profiles, "agent profile", "agent profiles"))
	}
	if len(parts) == 0 {
		return ""
	}
	list := parts[0]
	if n := len(parts); n > 1 {
		list = strings.Join(parts[:n-1], ", ") + " and " + parts[n-1]
	}
	return "project files not trusted: run kirsch trust to use " + list + " from .kirsch"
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
	// #nosec G703 -- a read-only Stat for an identity comparison; nothing is opened or
	// written. The taint gosec follows is the --worktree name from the command line:
	// since m8-d5 the root is <canonical main root>/.kirsch/worktrees/<name>, joined by
	// the worktree code, and the name has passed workspace.ValidateWorktreeName, an
	// allowlist of [a-z0-9_-] (no dot, no separator), so it cannot climb out of that
	// folder. The root is not a path git printed.
	ws, err := os.Stat(canonicalRoot)
	if err != nil {
		return false, err
	}
	dir, err := existingAncestor(dataRoot)
	if err != nil {
		return false, err
	}
	for {
		// #nosec G703 -- a read-only Stat for an identity comparison (os.SameFile against
		// the root); nothing is opened or written. dir starts at the data root's nearest
		// existing ancestor and only climbs by filepath.Dir. gosec reports this call only
		// while the --worktree name is in the program (with the worktree start removed it
		// reports nothing), so that name is the taint it follows, by a path its output does
		// not show; dir itself comes from the data root, not from the name. The name is
		// limited by workspace.ValidateWorktreeName's allowlist before any path is built
		// from it.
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

// projectState is what the start-up trust check found. Everything that is gated
// on trust reads this one value, so what was checked and what is loaded are the
// same bytes (amendment 116, single read).
type projectState struct {
	// Set is the project's covered files with the exact bytes that were hashed.
	// The project command and profile loaders load from it and never read the
	// project directories again.
	Set projectfiles.Set
	// EnumCommandWarnings and EnumAgentWarnings are the warnings for the files and
	// directories the enumeration skipped under .kirsch/commands and .kirsch/agents.
	// A skipped file is neither covered nor loaded, so these describe files only by
	// path and reason and have no bearing on the trust decision. They are shown at
	// every start, trusted or not and whether or not the set is empty
	// (startupWarnings).
	EnumCommandWarnings []string
	EnumAgentWarnings   []string
	// Trusted is true when the trust record holds exactly Set's manifest and the
	// data root is outside the workspace.
	Trusted bool
	// Notices are the trust notices to show, in order: a notice about the record
	// when it was unavailable, unreadable or inside the workspace, then the
	// not-trusted notice. Empty when trusted or when nothing was left out.
	Notices []string
}

// projectHooks returns the hooks of the project config's valid [[hooks]] list, in
// file order, named as the host names them (hook-<n> counts the global hooks first).
// It reads the layers Load recorded, so it holds the hooks whether or not they are
// taken; a list refused whole is not in it (hookListIgnoredNotices reports that).
// They are parsed from cfg.ProjectConfigData, the bytes of the config file, which is
// one file of the covered set. Trust is decided on the whole set's manifest (config,
// commands and agent profiles), so these hooks run only when every covered file is
// as it was when the set was trusted.
func projectHooks(cfg *config.Config) []config.HookConfig {
	var out []config.HookConfig
	for _, e := range cfg.HookEntries(false) {
		if e.Hook.Source == config.HookSourceProject && e.Reason == config.HookEntryNotTrusted {
			out = append(out, e.Hook)
		}
	}
	return out
}

// resolveProject decides, for a normal start, whether the project's covered files
// (the config, the project commands and the project agent profiles) are trusted.
// It enumerates them once into the returned Set and compares the Set's manifest
// with the trust record in the data root: trusted only when it holds, for this
// workspace, a manifest with the same paths and hashes, none added or removed,
// and the data root is not inside the workspace. It sets
// cfg.Policy.ProjectAllowTrusted from that answer; the policy is built from cfg
// afterwards, so entries that are not trusted never reach it. The caller loads the
// project commands and profiles from the returned Set only when Trusted.
//
// A project with no covered files gives an empty state. Otherwise the notices
// (see projectState.Notices) are given only when something was left out: a project
// whose only covered file is a config with no allow entries and no hooks leaves
// nothing out and gives none, though it is still not trusted. A config with valid
// hooks leaves them out, so it gets the notice. A data root that cannot be resolved
// or checked, or a trust record that cannot be read, gives a notice saying nothing
// is trusted, then the not-trusted notice; a data root inside the workspace gives
// insideWorkspaceNotice in the same place, and no record is read. A record in the
// old format trusts nothing and gives only the not-trusted notice. wsRoot is the
// workspace root the loaders read, and canonicalRoot its canonical form, the key
// the trust record uses.
func resolveProject(cfg *config.Config, wsRoot, canonicalRoot string) projectState {
	cfg.Policy.ProjectAllowTrusted = false
	set, commandWarns, agentWarns := projectfiles.EnumerateSplit(wsRoot, cfg.ProjectConfigData)
	st := projectState{Set: set, EnumCommandWarnings: commandWarns, EnumAgentWarnings: agentWarns}
	if len(set) == 0 {
		return st
	}
	notTrusted := notTrustedNotice(len(cfg.Policy.ProjectAllow), len(projectHooks(cfg)), len(set.ByKind(projectfiles.KindCommand)), len(set.ByKind(projectfiles.KindProfile)))
	// deny finishes an untrusted state: the notice about the record, if any, then
	// the not-trusted notice, when there is something to name in it.
	deny := func(record string) projectState {
		if notTrusted != "" {
			if record != "" {
				st.Notices = append(st.Notices, record)
			}
			st.Notices = append(st.Notices, notTrusted)
		}
		return st
	}

	root, err := session.StateRoot(cfg.Session.StorageDir)
	if err != nil {
		return deny(fmt.Sprintf("project policy trust record unavailable, nothing is trusted: %v", err))
	}
	inside, err := dataRootInsideWorkspace(root, canonicalRoot)
	if err != nil {
		return deny(fmt.Sprintf("project policy trust record unavailable, nothing is trusted: %v", err))
	}
	if inside {
		return deny(insideWorkspaceNotice)
	}
	trusted, err := session.IsTrusted(root, canonicalRoot, set.Manifest())
	if err != nil {
		return deny(fmt.Sprintf("project policy trust record unreadable, nothing is trusted: %v", err))
	}
	if !trusted {
		return deny("")
	}
	cfg.Policy.ProjectAllowTrusted = true
	st.Trusted = true
	return st
}

// commandFiles returns the project command files to load: the Set's commands
// with their trusted bytes, under dir, or nil when the set is not trusted, so
// that no project command loads.
func (st projectState) commandFiles(dir string) *command.DirFiles {
	if !st.Trusted {
		return nil
	}
	return &command.DirFiles{Dir: dir, Files: st.Set.PreRead(projectfiles.KindCommand)}
}

// agents returns what the App's profile loader is given: the Set's profiles with
// their trusted bytes when the set is trusted, and otherwise only the names of the
// profile files that were left out, so that --agent can say so.
func (st projectState) agents(dir string) app.ProjectAgents {
	pa := app.ProjectAgents{Dir: dir, Trusted: st.Trusted}
	if st.Trusted {
		pa.Files = st.Set.PreRead(projectfiles.KindProfile)
		return pa
	}
	for _, f := range st.Set.PreRead(projectfiles.KindProfile) {
		pa.Withheld = append(pa.Withheld, strings.ToLower(strings.TrimSuffix(f.Name, ".md")))
	}
	return pa
}

// capWarnings returns warnings unchanged when there are at most
// command.MaxWarnings of them, and otherwise the first command.MaxWarnings and one
// line, "<n> more <noun> warnings not shown". It never returns more than
// command.MaxWarnings plus that line (amendment 111 (7)). A loader's own summary
// line in warnings counts as one entry here; the cap is on what the user sees.
func capWarnings(warnings []string, noun string) []string {
	extra := len(warnings) - command.MaxWarnings
	if extra <= 0 {
		return warnings
	}
	capped := append([]string(nil), warnings[:command.MaxWarnings]...)
	return append(capped, fmt.Sprintf("%d more %s warnings not shown", extra, noun))
}

// startupWarnings joins, for each of the two folders, the enumeration's skip
// warnings (project state) with the loader's own warnings, and puts the pair under
// one cap: at most command.MaxWarnings in all plus one summary line. The skip
// warnings come first. They are included whatever the trust state, because a file
// that was skipped for a reason trust cannot fix (a linked folder, a bad name, a
// file over the cap) is something the user needs told, and they hold only paths
// and reasons, never file content. It returns the command warnings and the agent
// profile warnings, each in the order they are shown.
func startupWarnings(st projectState, commandWarnings, agentWarnings []string) (commands, agents []string) {
	commands = capWarnings(append(visibleAll(st.EnumCommandWarnings), commandWarnings...), "command")
	agents = capWarnings(append(visibleAll(st.EnumAgentWarnings), agentWarnings...), "agent")
	return commands, agents
}

// visibleAll returns a new slice with each of ws passed through visible, so a
// control character in a path read from a repository cannot reach the terminal.
func visibleAll(ws []string) []string {
	out := make([]string, 0, len(ws))
	for _, w := range ws {
		out = append(out, visible(w))
	}
	return out
}

// projectIgnoredText is the loud warning for a project config that was ignored
// whole (config.WarnProjectFileIgnored): its path and reason, and the two
// things the user needs to know. Every setting in it is lost, tightening keys
// included, so a policy it tightened is looser than before; and there is a fix,
// which depends on the reason. When the .kirsch folder is the link, the folder
// has to be replaced by a real one; making the file regular inside a linked
// folder changes nothing. For the file itself, it has to be a regular file. Both
// the start-up notice and `kirsch trust` use it.
func projectIgnoredText(w config.Warning) string {
	remedy := "Make it a regular file, not a link, to use it"
	if w.Msg == config.ProjectIgnoredFolderLink {
		remedy = "Replace the .kirsch folder link with a real folder to use it"
	}
	return fmt.Sprintf("%s; none of its settings apply, tightening keys included. %s", visible(w.String()), remedy)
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

// limitIgnoredNotices returns the start-up notice for each warning in warnings of
// kind config.WarnLimitIgnored, in order: a limit key whose value Load did not
// take, because it was outside its range or not a whole number, in the global or
// the project file. Operator decision 2026-12-16 (amendment 117): these are shown
// as transcript notices at start, so an operator who sets a limit out of range
// sees that it was not used. The same route carries the warnings of kinds
// config.WarnPatchIgnored, config.WarnEndpointKeyIgnored and
// config.WarnVerifyIgnored (see the comments in the loop). Other warnings give
// none; they are shown on their own route.
func limitIgnoredNotices(warnings []config.Warning) []string {
	var notices []string
	for _, w := range warnings {
		// The patch approval keys (config.WarnPatchIgnored) take the same route: a
		// level that was not taken, an unusable glob and the old
		// require_approval_for_patches = false all change what the operator thinks
		// is in force.
		// An endpoint's thinking or prompt_caching on an openai-chat endpoint
		// (config.WarnEndpointKeyIgnored) is the same: the operator believes a
		// setting is in force and it is not.
		// A [verify] test_command that did not validate (config.WarnVerifyIgnored)
		// is the same: the operator believes a test command is set and none is, so
		// the verify nudge would not name it (m8-d8, review 5b W1). Both frontends
		// start through buildApp, so this one list covers the TUI and kirsch run.
		if w.Kind == config.WarnLimitIgnored || w.Kind == config.WarnPatchIgnored || w.Kind == config.WarnEndpointKeyIgnored || w.Kind == config.WarnVerifyIgnored {
			notices = append(notices, visible(w.String()))
		}
	}
	return notices
}

// denyRefusedNotices returns the start-up notice for each policy.deny entry Load
// refused, in order: warnings of kind config.WarnAllowRefused whose key is
// "policy.deny". A refused deny entry is dropped, so it fails open: the operator
// believes a command is blocked and it is not. Operator decision 2026-12-16: it is
// shown as a transcript notice at start, not only logged. A refused allow entry
// fails closed (the command asks) and keeps its own route. The text goes through
// visible, so a control character or escape sequence in the entry is shown quoted.
func denyRefusedNotices(warnings []config.Warning) []string {
	var notices []string
	for _, w := range warnings {
		if w.Kind == config.WarnAllowRefused && w.Key == "policy.deny" {
			notices = append(notices, visible(w.String()))
		}
	}
	return notices
}

// denyListIgnoredNotices returns the start-up notice for each project
// policy.deny that Load dropped whole because it was not a list of strings (a
// string, a table, or a list holding any non-string element, which loses its good
// entries too): warnings of kind config.WarnProjectIgnored whose key is
// "policy.deny". Dropped, it fails open like a refused entry, and for every entry
// of the file at once. Operator decision 2026-12-16, extending the one for refused
// deny entries: it is shown as a transcript notice at start. A wrong-type GLOBAL
// policy.deny needs none: it is a decode error, so Load fails and the program
// does not start. The text goes through visible, as for the refused entries.
func denyListIgnoredNotices(warnings []config.Warning) []string {
	var notices []string
	for _, w := range warnings {
		if w.Kind == config.WarnProjectIgnored && w.Key == "policy.deny" {
			// Load's message ends "; ignored", and the text below says it again, so
			// the first is dropped and the notice says "ignored" once.
			msg := strings.TrimSuffix(w.String(), "; ignored")
			notices = append(notices, visible(msg)+": the whole deny list from this file was ignored, so none of its commands are denied")
		}
	}
	return notices
}

// hookListIgnoredNotices returns the start-up notice for each project [[hooks]]
// list Load refused whole (warnings of kind config.WarnHookIgnored), in order: the
// problem Load named, then what it cost. A refused list is dropped, so none of its
// hooks run, and they are not in the not-trusted notice's count either (they never
// parsed), so without this the operator who wrote them would see nothing at start.
// The text goes through visible, as for the other project-file notices.
func hookListIgnoredNotices(warnings []config.Warning) []string {
	var notices []string
	for _, w := range warnings {
		if w.Kind == config.WarnHookIgnored {
			notices = append(notices, visible(w.String())+": none of this project file's hooks will run, trusted or not")
		}
	}
	return notices
}

// announcePolicyNotices writes each start-up policy notice to the debug log and
// queues it to the TUI as a transcript notice, in order. The notices are the ones
// buildApp returns: first one for each project config that was ignored whole
// (projectIgnoredNotices), then the trust notices from resolveProject (which count
// the project's hooks), then the limit warnings: the ones Load gave for a value
// outside its range or of the wrong type (limitIgnoredNotices), then one for each
// refused policy.deny entry (denyRefusedNotices), one for each project policy.deny
// dropped whole for its type (denyListIgnoredNotices) and one for each project
// [[hooks]] list refused whole (hookListIgnoredNotices), then those of
// cfg.ResolveLimits (a value that needs trust, a pair that broke). The program must be attached first, which is
// why run calls it after startupPostAttach.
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
// workspace-relative path, and under the config each accepted allow entry and then
// each project hook as `    hook: <name> on <event> (on_error <policy>, timeout
// <duration>): <argv>`, the argv quoted element by element (quotedArgv). When
// the workspace already has a manifest in the record that differs from the
// current set, it says which files were added, removed or changed; a record in
// the old format is named as trusting nothing. Then it asks "trust these files?
// [y/N] " and reads one line from stdin. "y" or "Y" records the manifest of the
// current set; anything else, and end of input, records nothing and prints
// "nothing trusted". yes skips the question. An empty covered set prints a line
// saying there is nothing to trust; when the project config was ignored whole
// (a symlink or not a regular file) that line names its path and says it was
// ignored, rather than that there is no project config. Each of these ends with
// a nil error. Refused entries, an ignored project config (projectIgnoredText),
// a project policy.deny dropped whole for its type (denyListIgnoredNotices), a
// project hooks list refused whole (hookListIgnoredNotices) and
// the loaders' skip warnings are reported on stderr. An error is
// returned when the data root cannot be resolved or checked (the error says the
// trust record is unavailable), when it is the workspace or inside it (the error
// names insideWorkspaceRemedy) -- in both cases nothing is listed on stdout,
// asked or recorded, but the stderr warnings above have already been printed,
// because they come first -- when stdin cannot be read, or when the record cannot
// be written. A trust record that cannot be read is reported on stderr and
// replaced.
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

	// A project policy.deny of the wrong type was dropped whole, so none of its
	// commands are denied; say so here as the start-up notice does.
	for _, n := range denyListIgnoredNotices(warnings) {
		if err := say(stderr, "warning: %s\n", n); err != nil {
			return err
		}
	}

	// A project hooks list that did not validate was dropped whole: nothing of it
	// is listed below, so say why, as the start-up notice does.
	for _, n := range hookListIgnoredNotices(warnings) {
		if err := say(stderr, "warning: %s\n", n); err != nil {
			return err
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
			// Each hook, with its exact argv, before the question: this is what the
			// operator trusts to run with their privileges (amendment 122 (5)).
			// on_error says whether a failure of the hook stops the session (block) or
			// only warns, so it is part of what is agreed to.
			for _, h := range projectHooks(&cfg) {
				if err := say(stdout, "    hook: %s on %s (on_error %s, timeout %s): %s\n", visible(h.Name), visible(h.Event), visible(h.OnError), h.Timeout, quotedArgv(h.Run)); err != nil {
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

// quotedArgv shows a hook's argv element by element, each as a Go quoted string and
// separated by a space, so the operator sees where one argument ends and the next
// begins and an argument with a space, a newline or an escape sequence cannot pass
// for something else or move the cursor. The result goes through visible as well:
// strconv.Quote already escapes every unprintable rune, so this is a second guard on
// the one string that decides what `kirsch trust` lets run.
func quotedArgv(argv []string) string {
	quoted := make([]string, len(argv))
	for i, a := range argv {
		quoted[i] = strconv.Quote(a)
	}
	return visible(strings.Join(quoted, " "))
}

// say writes one formatted piece of output and returns the write's error.
func say(w io.Writer, format string, args ...any) error {
	_, err := fmt.Fprintf(w, format, args...)
	return err
}

// visible returns s unchanged when every rune is printable, and as a Go quoted
// string otherwise, so a control character or escape sequence in a path or an
// entry read from a repository file cannot rewrite what the terminal shows. The
// rule is textsafe.Visible, shared with the hook host's warning line (m85-d6).
func visible(s string) string { return textsafe.Visible(s) }
