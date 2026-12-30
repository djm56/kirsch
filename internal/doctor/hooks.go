package doctor

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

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
// Doctor never runs a hook and starts no process. It calls HookEntries, lookPath
// (Options.LookPath, or exec.LookPath) and read-only file calls on the path: stat,
// access(2), lstat, readlink and filepath.EvalSymlinks.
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
	// The report line already reads "hooks: ", so the counts sit in parentheses
	// rather than after a second colon.
	summary := plural(global+project, "hook", "hooks") + " (" + strconv.Itoa(global) + " global, " + strconv.Itoa(project) + " project); " +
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
//   - run[0] is missing, or is a file the host would refuse to start, and the hook
//     is taken, with on_error "block" on session_start: fail, because the start
//     would stop (the O5 rule). "Refuse to start" covers what makes the host's
//     exec fail whatever the file: a PATH hit that is a relative path (exec.ErrDot)
//     and a path whose stat fails with ENOTDIR, EACCES or ELOOP, which the same
//     user's exec meets too (see resolveRun0);
//   - run[0] is missing or will not start in any other case: warn;
//   - run[0] could not be checked (no workspace to place a relative path, or a
//     lookup or stat that failed for a reason doctor cannot decide): warn, never
//     fail, and never "the start would stop", since doctor cannot say it is missing;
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
	// A global hook needs no trust, so its source says only "global"; a project
	// hook adds the trust state after its file.
	trust := ""
	if h.Source == config.HookSourceProject {
		switch {
		case e.Taken:
			trust = ", trusted"
		case state == trustNotChecked:
			trust = ", trust not checked"
		default:
			trust = ", not trusted"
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

	// Only how many arguments follow run[0] is shown, never their text: they can be
	// long or hold a secret, and `kirsch trust` lists the full argv.
	args := 0
	if len(h.Run) > 1 {
		args = len(h.Run) - 1
	}
	detail := quotePath(h.Name) + " on " + quotePath(h.Event) + ": source " + quotePath(h.Source) + " " + file + trust +
		"; run[0] " + strconv.Quote(argv0) + " (+" + plural(args, "arg", "args") + ") " + res.text
	if len(notes) > 0 {
		detail += "; " + strings.Join(notes, "; ")
	}
	return Result{status, checkHook, detail}
}

// hookFileText renders the config file a hook was read from: workspace-relative
// when it lies inside the workspace (the project file), as given otherwise.
func hookFileText(file string, ws *workspace.Workspace) string {
	if ws != nil && file != "" {
		if rel, ok := relBelow(ws.Root, file); ok {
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
	// a reason doctor cannot decide). It is never read as "missing". An error whose
	// outcome doctor does know, because the host's exec fails the same way, is not
	// unchecked: it leaves found false.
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
//     absolute path is read as it is. Doctor stats the file. A relative word is
//     placed by joining the root and the word as text with no cleaning, so the
//     kernel resolves any ".." after the links on the way, as it does for exec:
//     with a workspace root that is a link, "../bin/x" is read beside the link's
//     target, not beside the link. The links are read from that same spelling
//     (insideWorkspace, linkTargetInside). The text printed is the cleaned path,
//     unless the word holds "..", when it is the spelling that was read.
//
// A path counts as found when it is a file the current user can execute (see
// executableFile); a folder or a file that user cannot execute would fail to start.
// With no workspace a relative path cannot be placed, and the text says so.
//
// An error whose outcome doctor knows is read as "will not start", which is a
// missing run[0] (found false), not as unchecked, because the host's exec fails the
// same way when it runs as the same user:
//   - a lookup that returns exec.ErrDot: the name resolves only to a relative PATH
//     entry, and the host refuses that (exec.CommandContext keeps the error and
//     Start returns it, see internal/hook.Run);
//   - a stat that fails with ENOTDIR (a folder on the way is a file), EACCES (a
//     folder on the way cannot be searched) or ELOOP (too many links): exec's path
//     walk meets the same error.
//
// Any other error, and a relative path with no workspace, stay unchecked.
func resolveRun0(argv0 string, ws *workspace.Workspace, lookPath func(string) (string, error)) run0 {
	if argv0 == "" {
		return run0{text: "is empty"}
	}
	if !strings.ContainsRune(argv0, '/') && !strings.ContainsRune(argv0, os.PathSeparator) {
		path, err := lookPath(argv0)
		if err != nil {
			switch {
			case errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist):
				return run0{text: "not found on PATH"}
			case errors.Is(err, exec.ErrDot):
				return run0{text: "is found on PATH only as a relative path, which Kirsch will not start"}
			}
			return run0{unchecked: true, text: "cannot be looked up on PATH: " + strconv.Quote(oneLine(err.Error()))}
		}
		return run0{found: true, inside: insideWorkspace(path, ws), text: "found at " + quotePath(path)}
	}
	// raw is the path every call below reads; path is only the text printed.
	raw, path := argv0, argv0
	if !filepath.IsAbs(raw) {
		if ws == nil {
			return run0{unchecked: true, text: "is a relative path and there is no workspace to read it against, not checked"}
		}
		// The root and the word are joined as text with no cleaning, so the kernel
		// resolves any ".." the way it does for the host's child: after the links on
		// the way. filepath.Join would remove "dir/.." as text first, which reaches a
		// different file when dir is a link (and ws.Root may be one).
		raw = strings.TrimSuffix(ws.Root, string(os.PathSeparator)) + string(os.PathSeparator) + argv0
		path = filepath.Join(ws.Root, argv0)
		if hasDotDot(argv0) {
			// The cleaned text would name a file the kernel does not read, so print
			// the spelling that was read.
			path = raw
		}
	}
	inside := insideWorkspace(raw, ws)
	info, err := os.Stat(raw)
	switch {
	case err != nil && errors.Is(err, fs.ErrNotExist):
		return run0{inside: inside, text: "not found at " + quotePath(path)}
	case err != nil && (errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.ELOOP)):
		return run0{inside: inside, text: "cannot be started at " + quotePath(path) + ": " + strconv.Quote(oneLine(err.Error()))}
	case err != nil:
		return run0{unchecked: true, inside: inside, text: "cannot be checked at " + quotePath(path) + ": " + strconv.Quote(oneLine(err.Error()))}
	case info.IsDir():
		return run0{inside: inside, text: quotePath(path) + " is a folder"}
	case !executableFile(raw, info):
		return run0{inside: inside, text: quotePath(path) + " is not executable"}
	}
	return run0{found: true, inside: inside, text: "found at " + quotePath(path)}
}

// hasDotDot reports whether a path has a ".." segment.
func hasDotDot(path string) bool {
	for _, seg := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == os.PathSeparator }) {
		if seg == ".." {
			return true
		}
	}
	return false
}

// insideWorkspace reports whether the file path names is one the repository
// controls: true when the path as written, or the place its links lead to, lies
// inside the workspace. Both are tested on the kernel's spelling (kernelSpelling),
// never on cleaned text, so a ".." is applied after the links before it, as exec
// does. So a link in the repository that points elsewhere, and a path outside that
// is a link into the repository, both count. The second test resolves the longest
// part of the path that exists with filepath.EvalSymlinks (which only reads) and
// adds the rest as text, so a file that is missing is still placed. A link that
// dangles cannot be resolved, so its target is read as written (linkTargetInside)
// and counts too: the repository can make that file appear. It is false with no
// workspace or a relative path.
func insideWorkspace(path string, ws *workspace.Workspace) bool {
	if ws == nil || !filepath.IsAbs(path) {
		return false
	}
	if insideWorkspaceAs(path, ws) {
		return true
	}
	if insideWorkspaceAs(resolveExisting(kernelSpelling(path)), ws) {
		return true
	}
	return linkTargetInside(path, ws)
}

// maxLinkHops bounds the links linkTargetInside follows, so a loop of links ends.
const maxLinkHops = 40

// linkTargetInside follows path as a chain of links, one hop at a time with
// os.Lstat and os.Readlink, and reports whether any target lies inside the
// workspace. It is for a dangling link, which filepath.EvalSymlinks refuses: a link
// outside the workspace to a file inside it that does not exist yet. It reads only,
// and is false when path is not a link.
//
// A relative target is added, with no cleaning, to the folder text that holds its
// link, and every hop is tested on the kernel's spelling (insideWorkspaceAs), so a
// ".." in the joined text is applied after the links before it. The limits: only
// the last word of each hop is read as a link (the kernel resolves the folders on
// the way inside Lstat), and the walk ends at maxLinkHops, at a path that is not a
// link, and at any error.
func linkTargetInside(path string, ws *workspace.Workspace) bool {
	for range maxLinkHops {
		fi, err := os.Lstat(path)
		if err != nil || fi.Mode()&fs.ModeSymlink == 0 {
			return false
		}
		target, err := os.Readlink(path)
		if err != nil {
			return false
		}
		if !filepath.IsAbs(target) {
			// The folder is cut off as text and the target added with no cleaning
			// (filepath.Dir and Join would clean), so the kernel resolves any ".."
			// as the host's exec does.
			dir := "." + string(os.PathSeparator)
			if i := strings.LastIndexAny(path, "/"+string(os.PathSeparator)); i >= 0 {
				dir = path[:i+1]
			}
			target = dir + target
		}
		path = target
		if insideWorkspaceAs(path, ws) {
			return true
		}
	}
	return false
}

// kernelSpelling returns path as the kernel reads it: each ".." is applied to the
// folder the path has reached by then, after the links on the way, and "." and doubled
// separators drop out. Links that no ".." follows are left as written, so a link in
// the workspace that leads out still shows its place inside. filepath.Clean cannot
// do this, because it removes "dir/.." as text and reaches a different file when dir
// is a link. A path that is not absolute is only cleaned. The folder a ".." leaves
// is placed by resolveExisting, so a part that does not exist is taken as text.
func kernelSpelling(path string) string {
	if !filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	vol := filepath.VolumeName(path)
	cur := vol + string(os.PathSeparator)
	for _, seg := range strings.FieldsFunc(path[len(vol):], func(r rune) bool { return r == '/' || r == os.PathSeparator }) {
		switch seg {
		case ".":
		case "..":
			cur = filepath.Dir(resolveExisting(cur))
		default:
			cur = filepath.Join(cur, seg)
		}
	}
	return cur
}

// resolveExisting resolves the links in the longest leading part of path that
// exists, with filepath.EvalSymlinks, and adds the rest as text. path must hold no
// ".." (see kernelSpelling), since the rest is joined and cleaned as text. The part
// that does not exist cannot be a link, and the kernel would fail on it anyway. A
// dangling link does exist (it can be lstat-ed), but EvalSymlinks fails on it, so it
// and everything below it join as text and its target is not followed. When nothing can be resolved, it returns path.
func resolveExisting(path string) string {
	dir, rest := path, ""
	for {
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(resolved, rest)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return path
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = parent
	}
}

// insideWorkspaceAs is the containment test on one spelling of a path. It is true
// when the kernel's spelling of the path (kernelSpelling, not cleaned text) is below
// the workspace's root or canonical root, or when the path as written, or a folder
// above it, is the workspace by file identity (os.SameFile). The second test walks
// up the written path one folder at a time, stat-ing each (which follows links) and
// skipping any that does not exist; any other stat error ends the walk with false.
// It is the identity test dataRootInsideWorkspace in cmd/kirsch/trust.go makes,
// which is how the trust code catches a spelling the file system treats as the
// workspace (a different letter case on a case-insensitive volume, say) where
// comparing text would miss it.
func insideWorkspaceAs(path string, ws *workspace.Workspace) bool {
	path = kernelSpelling(path)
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
		if _, ok := relBelow(root, path); ok {
			return true
		}
	}
	return false
}

// relBelow returns path relative to root and true when path is root or lies below
// it. The test is on whole path segments: "../x" is outside, while a folder whose
// name only starts with two dots ("..x") is below the root.
func relBelow(root, path string) (string, bool) {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", false
	}
	return rel, true
}
