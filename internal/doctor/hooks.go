package doctor

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/workspace"
)

// The two hook lines. "hooks" is the one summary line and "hook" is one line per
// configured hook. Report lines match "[a-z]+" for the name.
const (
	checkHooks = "hooks"
	checkHook  = "hook"
)

// hookResults lists every configured hook for the report (milestone 8.5, D9). It
// reads Config.HookEntries and never Config.Hooks: Load resolves with trusted
// false, so Config.Hooks never holds a project hook, and the point of the listing
// is to show a project hook that trust keeps from running.
//
// It returns nil when the config did not load or no hook is configured, so with no
// hooks the report is exactly what it was before hooks existed. Otherwise it
// returns the summary line, then one line per entry in effective order (the global
// file's hooks, then the project's). state is the trust decision of the trust line:
// a project hook is taken only when it is trustTrusted. When trust was not checked
// the project hook is listed as not taken, since doctor cannot say it runs.
//
// Doctor never runs a hook and starts no process. The only calls are HookEntries,
// lookPath (Options.LookPath, or exec.LookPath) and a stat of a path.
func hookResults(out Outcome, lookPath func(string) (string, error), state trustState) []Result {
	if !out.ConfigLoaded {
		return nil
	}
	entries := out.Config.HookEntries(state == trustTrusted)
	if len(entries) == 0 {
		return nil
	}
	lines := make([]Result, 0, len(entries)+1)
	var global, project, taken, ignored, refused int
	for _, e := range entries {
		switch {
		case hookListRefused(e):
			refused++
		case e.Hook.Source == config.HookSourceProject:
			project++
		default:
			global++
		}
		if e.Taken {
			taken++
		} else if e.Reason == config.HookEntryNotTrusted {
			ignored++
		}
		lines = append(lines, hookLine(e, out.Workspace, lookPath, state))
	}
	summary := plural(global+project, "hook", "hooks") + ": " + strconv.Itoa(global) + " global, " + strconv.Itoa(project) + " project; " +
		strconv.Itoa(taken) + " taken"
	if ignored > 0 {
		summary += ", " + strconv.Itoa(ignored) + " not taken"
	}
	if refused > 0 {
		summary += "; a project hooks list was refused whole"
	}
	return append([]Result{{StatusOK, checkHooks, summary}}, lines...)
}

// hookListRefused reports whether e stands for a project [[hooks]] list that Load
// refused whole: HookEntries gives such a list as one entry that is not taken,
// whose Reason is the validation problem and whose Hook holds only Source and File.
func hookListRefused(e config.HookEntry) bool {
	return !e.Taken && e.Reason != "" && e.Reason != config.HookEntryNotTrusted
}

// hookLine is the line of one entry; see hookResults for what the entries are.
//
// The status follows the D9 table:
//   - run[0] resolves and the hook is taken: ok;
//   - run[0] is missing and the hook is taken, with on_error "block" on
//     session_start: fail, because the start would stop (the O5 rule);
//   - run[0] is missing in any other case: warn;
//   - run[0] could not be checked (no workspace to place a relative path, a lookup
//     or stat that failed for another reason): warn, never fail, and never "the
//     start would stop", since doctor cannot say it is missing;
//   - a project hook that is not taken, because the project is not trusted: warn,
//     "ignored until kirsch trust";
//   - a project hook whose run[0] is a file inside the workspace: warn, with the
//     note "trust does not cover that file".
//
// The strongest of these wins (fail over warn over ok). A refused project list is a
// warn naming the file and the problem. Every name, path and problem text is quoted
// when it holds a character that is not printable, so a repository cannot rewrite
// the line.
func hookLine(e config.HookEntry, ws *workspace.Workspace, lookPath func(string) (string, error), state trustState) Result {
	h := e.Hook
	file := hookFileText(h.File, ws)
	if hookListRefused(e) {
		return Result{StatusWarn, checkHook, "project hooks list in " + file + " was refused whole, no hook of it runs: " + oneLine(quotePath(e.Reason))}
	}

	status := StatusOK
	raise := func(s Status) {
		if s > status {
			status = s
		}
	}

	var notes []string
	trust := "not needed (global)"
	if h.Source == config.HookSourceProject {
		switch {
		case e.Taken:
			trust = "trusted"
		case state == trustNotChecked:
			trust = "not checked"
		default:
			trust = "not trusted"
		}
	}
	if !e.Taken {
		raise(StatusWarn)
		if state == trustNotChecked {
			notes = append(notes, "not taken: trust was not checked")
		} else {
			notes = append(notes, "ignored until kirsch trust")
		}
	}

	argv0 := ""
	if len(h.Run) > 0 {
		argv0 = h.Run[0]
	}
	res := resolveRun0(argv0, ws, lookPath)
	if res.unchecked {
		// Doctor could not tell whether the file is there, so it does not call it
		// missing: no fail and no "the start would stop", only a warn of its own.
		raise(StatusWarn)
		notes = append(notes, "run[0] could not be checked, so doctor cannot say whether the hook starts")
	} else if !res.found {
		if e.Taken && h.OnError == config.HookOnErrorBlock && h.Event == config.HookEventSessionStart {
			raise(StatusFail)
			notes = append(notes, "on_error block on session_start: the start would stop")
		} else {
			raise(StatusWarn)
		}
	}
	if h.Source == config.HookSourceProject && res.inside {
		raise(StatusWarn)
		notes = append(notes, "trust does not cover that file")
	}

	detail := quotePath(h.Name) + " on " + quotePath(h.Event) + ": source " + quotePath(h.Source) + " " + file +
		"; trust " + trust + "; run[0] " + strconv.Quote(argv0) + " " + res.text
	if len(notes) > 0 {
		detail += "; " + strings.Join(notes, "; ")
	}
	return Result{status, checkHook, detail}
}

// hookFileText renders the config file a hook was read from: workspace-relative
// when it lies inside the workspace (the project file), as given otherwise.
func hookFileText(file string, ws *workspace.Workspace) string {
	if ws != nil && file != "" {
		if rel, err := filepath.Rel(ws.Root, file); err == nil && !strings.HasPrefix(rel, "..") {
			file = rel
		}
	}
	return quotePath(file)
}

// run0 is the outcome of resolving a hook's first argv word.
type run0 struct {
	// found is true when the word names an executable file.
	found bool
	// unchecked is true when doctor could not tell whether the file is there (no
	// workspace to read a relative path against, or a lookup or stat that failed for
	// a reason other than "not found"). It is never read as "missing".
	unchecked bool
	// inside is true when the file it names lies inside the workspace, by its path
	// as written or by where its links lead (see insideWorkspace).
	inside bool
	// text is the detail words: "found at <path>" or why it is not found.
	text string
}

// resolveRun0 resolves argv0 the way the hook host does, without starting
// anything. The host starts a hook through exec.CommandContext(argv[0], ...) with
// Dir set to the workspace root (internal/hook.Run; the Dir is set at
// internal/app/hooks.go), so:
//   - a bare name, one with no path separator, is looked up on PATH: lookPath;
//   - a word with a separator is not looked up. The child changes into the
//     workspace root first, so a relative path such as "./tools/notify" is read
//     against the workspace root, not against the folder doctor was started in; an
//     absolute path is read as it is. Doctor stats the file.
//
// A path counts as found when it is a file and, off Windows, has an execute bit; a
// folder or a file with no execute bit would fail to start. With no workspace a
// relative path cannot be placed, and the text says so.
func resolveRun0(argv0 string, ws *workspace.Workspace, lookPath func(string) (string, error)) run0 {
	if argv0 == "" {
		return run0{text: "is empty"}
	}
	if !strings.ContainsRune(argv0, '/') && !strings.ContainsRune(argv0, os.PathSeparator) {
		path, err := lookPath(argv0)
		if err != nil {
			if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
				return run0{text: "not found on PATH"}
			}
			return run0{unchecked: true, text: "cannot be looked up on PATH: " + strconv.Quote(oneLine(err.Error()))}
		}
		return run0{found: true, inside: insideWorkspace(path, ws), text: "found at " + quotePath(path)}
	}
	path := argv0
	if !filepath.IsAbs(path) {
		if ws == nil {
			return run0{unchecked: true, text: "is a relative path and there is no workspace to read it against, not checked"}
		}
		path = filepath.Join(ws.Root, path)
	}
	inside := insideWorkspace(path, ws)
	info, err := os.Stat(path)
	switch {
	case err != nil && errors.Is(err, fs.ErrNotExist):
		return run0{inside: inside, text: "not found at " + quotePath(path)}
	case err != nil:
		return run0{unchecked: true, inside: inside, text: "cannot be checked at " + quotePath(path) + ": " + strconv.Quote(oneLine(err.Error()))}
	case info.IsDir():
		return run0{inside: inside, text: quotePath(path) + " is a folder"}
	case runtime.GOOS != "windows" && info.Mode()&0o111 == 0:
		return run0{inside: inside, text: quotePath(path) + " is not executable"}
	}
	return run0{found: true, inside: inside, text: "found at " + quotePath(path)}
}

// insideWorkspace reports whether the file path names is one the repository
// controls: true when the path as written, or the place its links lead to
// (filepath.EvalSymlinks, which only reads), lies inside the workspace. So a link in
// the repository that points elsewhere, and a path outside that is a link into the
// repository, both count. It is false with no workspace or a relative path.
func insideWorkspace(path string, ws *workspace.Workspace) bool {
	if ws == nil || !filepath.IsAbs(path) {
		return false
	}
	if insideWorkspaceAs(path, ws) {
		return true
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil && insideWorkspaceAs(resolved, ws) {
		return true
	}
	return false
}

// insideWorkspaceAs is the containment test on one spelling of a path. It is true
// when the text of the path (cleaned) is below the workspace's root or canonical
// root, or when a folder on the way up from the path's nearest existing ancestor is
// the workspace by file identity (os.SameFile). The identity test is the one
// dataRootInsideWorkspace in cmd/kirsch/trust.go makes, which is how the trust code
// catches a spelling the file system treats as the workspace (a different letter
// case on a case-insensitive volume, say) where comparing text would miss it.
func insideWorkspaceAs(path string, ws *workspace.Workspace) bool {
	path = filepath.Clean(path)
	if insideWorkspaceText(path, ws) {
		return true
	}
	root, err := os.Stat(ws.CanonicalRoot)
	if err != nil {
		return false
	}
	dir := path
	for {
		fi, err := os.Stat(dir)
		if err == nil {
			if os.SameFile(fi, root) {
				return true
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return false
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

// insideWorkspaceText is the test on the text of an absolute, cleaned path.
func insideWorkspaceText(path string, ws *workspace.Workspace) bool {
	for _, root := range []string{ws.Root, ws.CanonicalRoot} {
		if root == "" {
			continue
		}
		if rel, err := filepath.Rel(root, path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}
