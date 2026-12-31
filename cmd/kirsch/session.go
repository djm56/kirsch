package main

// `kirsch session list` and `kirsch session export --md` (m8-d10, design
// sections 1.2, 1.3 and 4). Both read one workspace's session folder under the
// data root of the global config, write nothing but the requested output, and
// start no process of their own beyond the `git rev-parse` of workspace.Detect.
// The reading, the liveness gate and the document are in internal/session; this
// file chooses the folder, wires the gate and the price list, and writes the
// result.
//
// The command behaves the same whatever its output is connected to: it tests
// nothing about the terminal, never prompts and never colours (design 4, test 35).

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/workspace"
)

// sessionUsageText is the help of `kirsch session`, written to stdout for -h and
// to stderr after a bad flag, for the command and for each of its subcommands.
const sessionUsageText = `Usage:
  kirsch session list [--workspace <path>] [--all]
  kirsch session export --md [--workspace <path>] [--out <file>] [--no-output] <id>

Commands:
  list      list this workspace's sessions, newest first
  export    write one session as a Markdown document for a reviewer; read it before sharing it

Flags (before the id):
  --workspace <path>  workspace root (defaults to the enclosing Git repository);
                      a worktree's sessions are found with its folder
  --all               list up to 200 sessions instead of 20 (list only)
  --md                write Markdown, the only format (export only; required)
  --out <file>        write the document to this new file, mode 0600, instead of
                      standard output; an existing file is never replaced (export only)
  --no-output         leave every command's output out of the document (export only)
  --help, -h          show this help and exit

The export refuses while a Kirsch holds this workspace's lock, when the lock
cannot be read, and for 2 minutes after the session file was last written.
`

// Errors of the command line itself; the refusals of the export are
// internal/session's.
var (
	// errSessionNoSubcommand is `kirsch session` with nothing after it.
	errSessionNoSubcommand = errors.New("name a session command: kirsch session list, or kirsch session export --md <id>")
	// errSessionNoFormat is `kirsch session export` without --md (design 1.3); the
	// name stays free for other formats later (Q12).
	errSessionNoFormat = errors.New("choose an output format: --md")
	// errSessionOutStdout is --out -: standard output is the default already.
	errSessionOutStdout = errors.New("write to standard output by leaving --out out")
	// errSessionOutEmpty is --out given with an empty value.
	errSessionOutEmpty = errors.New("--out needs a file name")
	// errSessionTooManyIDs is more than one argument after the export's flags.
	errSessionTooManyIDs = errors.New("give one session id, after the flags")
	// errSessionListArgs is any argument after the list's flags.
	errSessionListArgs = errors.New("kirsch session list takes no arguments")
)

// sessionEnv is what the session subcommands take from the process: the
// environment values they read, the version, the clock of the liveness gate, and
// the local paths that error messages hide. sessionCommand fills it, so the
// subcommands themselves read no environment.
type sessionEnv struct {
	// xdgConfigHome and home locate the global config and the model catalog;
	// home is also the home directory the document's path hiding replaces.
	xdgConfigHome string
	home          string
	// version is the kirsch version the document names (buildVersion).
	version string
	// now is the clock of the liveness gate.
	now func() time.Time
	// hide collects the local paths the command learns, so that no error it
	// prints names them (review 4b-p S-e; design section 10, Q21).
	hide pathHider
}

// sessionFlags are the parsed flags and arguments of one session subcommand.
// Only the flags the subcommand registers can be set.
type sessionFlags struct {
	workspace string
	all       bool
	md        bool
	out       string
	outSet    bool
	noOutput  bool
	// args are the arguments after the flags: the export's id.
	args []string
}

// sessionCommand runs `kirsch session <args>` and returns the process exit
// status: 0 for success (help included, and a list with nothing in it), 1 for
// everything else, with "kirsch: <error>" on stderr (design 4). main dispatches
// to it before run's shared flag set, because list and export have flags of
// their own.
//
// It reads XDG_CONFIG_HOME, the home directory, the build version and the
// clock, and passes them inward. The error line has every local path the
// command learnt replaced by a label (the session folder, the data root, the
// workspace and the home directory; pathHider) and is shown through visible, so
// neither a path nor a control character from an argument reaches stderr as it
// was.
func sessionCommand(args []string, stdout, stderr io.Writer) int {
	home, _ := os.UserHomeDir()
	env := &sessionEnv{
		xdgConfigHome: os.Getenv("XDG_CONFIG_HOME"),
		home:          home,
		version:       buildVersion(),
		now:           time.Now,
	}
	env.hide.add(home, "~")
	if err := runSession(args, env, stdout, stderr); err != nil {
		_, _ = fmt.Fprintln(stderr, "kirsch:", visible(env.hide.apply(err.Error())))
		return 1
	}
	return 0
}

// runSession dispatches one session subcommand. -h or --help in place of the
// subcommand writes the help to stdout and returns nil. An unknown subcommand,
// or none, is an error. It returns the subcommand's error unchanged.
func runSession(args []string, env *sessionEnv, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errSessionNoSubcommand
	}
	switch args[0] {
	case "-h", "-help", "--help":
		_, err := io.WriteString(stdout, sessionUsageText)
		return err
	case "list", "export":
	default:
		return fmt.Errorf("unknown session command %q; the commands are list and export", args[0])
	}
	f, done, err := parseSessionFlags(args[0], args[1:], stdout, stderr)
	if err != nil || done {
		return err
	}
	if args[0] == "list" {
		return runSessionList(env, f, stdout)
	}
	return runSessionExport(env, f, stdout)
}

// parseSessionFlags parses the arguments after `session list` or `session
// export`, registering only the flags that subcommand has (sub is "list" or
// "export"). -h writes the help to stdout and returns done true with a nil error.
// A bad flag writes the help to stderr and returns the flag package's error; the
// flag package's own message is not written, because sessionCommand prints the
// error once, through visible. Flags stop at the first argument that is not one,
// so they come before the id.
func parseSessionFlags(sub string, args []string, stdout, stderr io.Writer) (f sessionFlags, done bool, err error) {
	set := flag.NewFlagSet("kirsch session "+sub, flag.ContinueOnError)
	set.SetOutput(io.Discard)
	set.Usage = func() {}
	set.StringVar(&f.workspace, "workspace", "", "")
	if sub == "list" {
		set.BoolVar(&f.all, "all", false, "")
	} else {
		set.BoolVar(&f.md, "md", false, "")
		set.StringVar(&f.out, "out", "", "")
		set.BoolVar(&f.noOutput, "no-output", false, "")
	}
	if err := set.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, werr := io.WriteString(stdout, sessionUsageText)
			return f, true, werr
		}
		_, _ = io.WriteString(stderr, sessionUsageText)
		return f, false, err
	}
	set.Visit(func(fl *flag.Flag) {
		if fl.Name == "out" {
			f.outSet = true
		}
	})
	f.args = set.Args()
	return f, false, nil
}

// sessionTarget is the one session folder a subcommand works on: the data root
// and the workspace key, from which the folder, the session ids and the lock are
// all derived. ResolveSession and the lock probe both take their arguments from
// the same sessionTarget, so the lock that is probed is always the lock of the
// folder the session was chosen from (review 4b S2).
type sessionTarget struct {
	// root is the data root, from the global config's storage_dir.
	root string
	// key is the workspace's canonical root, the key the App hashes for its
	// session folder and locks (app.go, session.Acquire and NewLayout).
	key string
	// workspaces are both forms of the workspace root, for the path hiding of
	// the document (design 3.3, rule 6).
	workspaces []string
}

// resolveSessionTarget loads the global config alone: it passes no project path
// to config.Load, so no project file is read (test 33 pins this with a project
// file that does not parse). The data root comes from the global storage_dir, as
// the App's does (design 1.1); the project merge ignores session.storage_dir in
// any case. It validates the config, takes the data root from it and detects the
// workspace from flagWorkspace. It
// adds the data root, the workspace roots and the session folder to env.hide as
// it learns them. A config, validation or detection error is returned.
func resolveSessionTarget(env *sessionEnv, flagWorkspace string) (sessionTarget, error) {
	cfg, _, err := config.Load(config.Options{
		GlobalPath: config.GlobalPath(env.xdgConfigHome, env.home),
		HomeDir:    env.home,
	})
	if err != nil {
		return sessionTarget{}, err
	}
	if err := cfg.Validate(); err != nil {
		return sessionTarget{}, err
	}
	root, err := session.StateRoot(cfg.Session.StorageDir)
	if err != nil {
		return sessionTarget{}, err
	}
	env.hide.add(root, "<data root>")
	ws, err := workspace.Detect(flagWorkspace)
	if err != nil {
		return sessionTarget{}, err
	}
	env.hide.add(ws.Root, "<workspace>")
	env.hide.add(ws.CanonicalRoot, "<workspace>")
	t := sessionTarget{root: root, key: ws.CanonicalRoot, workspaces: []string{ws.Root, ws.CanonicalRoot}}
	env.hide.add(session.SessionDir(t.root, t.key), "<session folder>")
	return t, nil
}

// resolve picks the session arg names in the target's folder
// (session.ResolveSession: an id or a unique prefix of at least 8 characters,
// never joined into a path).
func (t sessionTarget) resolve(arg string) (session.SessionRef, error) {
	return session.ResolveSession(t.root, t.key, arg)
}

// liveCheck is the liveness gate's input for this target (design 1.5): the
// read-only probe of this target's own workspace lock, and the clock now.
func (t sessionTarget) liveCheck(now func() time.Time) *session.LiveCheck {
	return &session.LiveCheck{
		Probe: func() (session.LockState, error) { return session.ProbeLock(t.root, t.key) },
		Now:   now,
	}
}

// runSessionList writes the table of `kirsch session list` to stdout (design
// 1.2). The table is built whole before anything is written, so an error leaves
// stdout empty. It takes no lock and probes none.
func runSessionList(env *sessionEnv, f sessionFlags, stdout io.Writer) error {
	if len(f.args) > 0 {
		return errSessionListArgs
	}
	t, err := resolveSessionTarget(env, f.workspace)
	if err != nil {
		return err
	}
	res, err := session.ListSessions(t.root, t.key, session.ListOptions{All: f.all, Home: env.home, Workspaces: t.workspaces})
	if err != nil {
		return err
	}
	var b strings.Builder
	if err := session.WriteSessionList(&b, res); err != nil {
		return err
	}
	_, err = io.WriteString(stdout, b.String())
	return err
}

// runSessionExport writes the Markdown document of one session to stdout, or to
// the new file --out names (design 1.3 and 4). The checks of the command line
// come first (--md, --out, exactly one id), then the target, the session and the
// document; nothing is written until the whole document has been built, so any
// refusal leaves stdout empty and creates no file.
//
// The export always runs the liveness gate: the LiveCheck is this target's
// probe and env's clock (review 4b S3). The price list is the model catalog's
// per-token rates; a catalog that does not load is not an error, and the
// document says why money was not computed (design 2.6).
func runSessionExport(env *sessionEnv, f sessionFlags, stdout io.Writer) error {
	if !f.md {
		return errSessionNoFormat
	}
	if f.outSet {
		switch f.out {
		case "":
			return errSessionOutEmpty
		case "-":
			return errSessionOutStdout
		}
	}
	switch len(f.args) {
	case 0:
		return session.ErrSessionNotNamed
	case 1:
	default:
		return errSessionTooManyIDs
	}
	t, err := resolveSessionTarget(env, f.workspace)
	if err != nil {
		return err
	}
	ref, err := t.resolve(f.args[0])
	if err != nil {
		return err
	}
	price, catalogFailed := sessionPrice(env)
	doc, err := session.Export(ref.Path, session.ExportOptions{
		LiveCheck:     t.liveCheck(env.now),
		Version:       env.version,
		Home:          env.home,
		Workspaces:    t.workspaces,
		Price:         price,
		CatalogFailed: catalogFailed,
		OmitOutput:    f.noOutput,
	})
	if err != nil {
		return err
	}
	if f.outSet {
		return writeSessionOut(f.out, doc)
	}
	_, err = io.WriteString(stdout, doc)
	return err
}

// sessionPrice returns the price function of the Cost section: the per-token
// rates of the model catalog (the embedded table with the user's models.toml
// over it). When the catalog does not load it returns nil and true, so the
// document says "the model catalog did not load" instead of failing.
func sessionPrice(env *sessionEnv) (session.PriceFunc, bool) {
	catalog, err := model.Load(config.ModelsPath(env.xdgConfigHome, env.home))
	if err != nil {
		return nil, true
	}
	return func(id string, input, output, cacheRead, cacheWrite int64) (float64, bool) {
		return catalog.Lookup(id).Cost(input, output, cacheRead, cacheWrite)
	}, false
}

// writeSessionOutData writes data to the file --out created and syncs it. It is
// a variable only so a test can make the write fail and check that the partial
// file is removed; no production code assigns it.
var writeSessionOutData = func(f *os.File, data []byte) error {
	if _, err := f.Write(data); err != nil {
		return err
	}
	return f.Sync()
}

// writeSessionOut creates the file name and writes doc to it (design 4,
// --out). The file is created, never replaced: O_CREATE|O_EXCL with mode 0600,
// so an existing file and a symlink at the name (even a dangling one) refuse
// with "<name> already exists; nothing was written". The parent folder must
// exist; nothing is created for it. On a failed write, sync or close the file
// this call created is removed, but only while the name is still that same file
// (os.SameFile), so a file put in its place is never deleted; the error says
// whether the removal worked.
func writeSessionOut(name, doc string) error {
	// #nosec G304 -- name is the user's own --out argument; O_EXCL refuses an
	// existing file or a link at the name, so nothing is followed or replaced.
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		switch {
		case errors.Is(err, fs.ErrExist):
			return fmt.Errorf("%s already exists; nothing was written", name)
		case errors.Is(err, fs.ErrNotExist):
			return fmt.Errorf("%s: its folder does not exist; nothing was written", name)
		}
		return fmt.Errorf("create %s: %w; nothing was written", name, pathErrCause(err))
	}
	created, statErr := f.Stat()
	werr := writeSessionOutData(f, []byte(doc))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		return nil
	}
	if statErr == nil {
		if now, err := os.Lstat(name); err == nil && os.SameFile(created, now) {
			if err := os.Remove(name); err == nil {
				return fmt.Errorf("write %s: %w; the partial file was removed", name, pathErrCause(werr))
			}
		}
	}
	return fmt.Errorf("write %s: %w; the partial file could not be removed", name, pathErrCause(werr))
}

// pathErrCause returns the cause inside a *fs.PathError, whose own message
// repeats the path, and err itself otherwise.
func pathErrCause(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// pathLabel is one local path and the label that stands for it in an error.
type pathLabel struct {
	path, label string
}

// pathHider replaces known local paths in the text of an error with labels
// (review 4b-p S-e, decided in step 5d; design section 10, Q21). The library's
// refusals carry the paths they were given (a session file, the lock file, the
// session folder), and an error line is the kind of text a user pastes into a
// report, so the command prints none of the paths it learnt, as the document
// prints none (design 3.5).
//
// A path is replaced only where it stands whole (review 4d W1):
//
//   - Start: at the start of the text, or where the byte before it in the
//     original text is not a path byte (isPathByte). The text is scanned once,
//     left to right, and every check reads the original bytes, so a path that
//     directly follows another occurrence (whose last byte is always a path
//     byte) is the tail of a longer path and is left alone.
//   - End: at the end of the text; at a separator; at a delimiter a name in an
//     error line does not end with (':', ';', a quote or backquote, ')', ']',
//     '}', '>', a tab or a line break); at '.' or ',' followed by the end or
//     whitespace (sentence punctuation); or at a space, unless the word after
//     the space holds a separator after its first byte ("/Users/al copy/x.md"
//     is one path, not the home folder followed by text). Any other byte, such
//     as a letter, '+', '@', '~', '(' or a '.' inside a name, continues the
//     name, so the path is not replaced there.
//
// The one case the rule cannot tell apart is a name that ends in a space and a
// word with no separator: "/Users/al copy" reads like the home folder followed by
// the word "copy", and is shown as "~ copy". That hides more, never less. At each
// position the longest registered path is tried first, so the session folder
// wins over the data root it lies in and the data root over the home directory.
// This hides only the paths the command knows; a path it was never told stays as
// it is.
type pathHider struct {
	pairs []pathLabel
}

// add registers path, cleaned, to be shown as label. An empty path and the
// filesystem root are ignored: replacing "/" would mangle every path.
func (h *pathHider) add(path, label string) {
	if path == "" {
		return
	}
	path = filepath.Clean(path)
	if path == string(filepath.Separator) || path == "." {
		return
	}
	h.pairs = append(h.pairs, pathLabel{path: path, label: label})
}

// apply returns s with every registered path, where it stands whole (see
// pathHider), replaced by its label. It makes one pass over s; at each position
// that may start a path the registered paths are tried longest first, and the
// first that stands whole there is replaced. Labels are never scanned again, and
// the start and end checks read only the original bytes of s.
func (h *pathHider) apply(s string) string {
	pairs := append([]pathLabel(nil), h.pairs...)
	sort.SliceStable(pairs, func(i, j int) bool { return len(pairs[i].path) > len(pairs[j].path) })
	var b strings.Builder
	for i := 0; i < len(s); {
		if i == 0 || !isPathByte(s[i-1]) {
			if p, ok := wholePathAt(s, i, pairs); ok {
				b.WriteString(p.label)
				i += len(p.path)
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// wholePathAt returns the first of pairs (ordered longest first) whose path
// starts at s[i] and ends whole there (pathEndsAt), and true; or false when none
// does. The caller has already checked that a path may start at i.
func wholePathAt(s string, i int, pairs []pathLabel) (pathLabel, bool) {
	for _, p := range pairs {
		if strings.HasPrefix(s[i:], p.path) && pathEndsAt(s, i+len(p.path)) {
			return p, true
		}
	}
	return pathLabel{}, false
}

// pathEndsAt reports whether a path that runs up to s[end] (exclusive) ends
// there, by the end rule of pathHider: the end of the text, a separator, a
// delimiter, '.' or ',' before the end or whitespace, or a space not followed by
// a word that continues the path (continuesPath).
func pathEndsAt(s string, end int) bool {
	if end == len(s) {
		return true
	}
	c := s[end]
	if isSeparator(c) {
		return true
	}
	switch c {
	case ':', ';', '"', '\'', '`', ')', ']', '}', '>', '\t', '\n', '\r':
		return true
	case '.', ',':
		return end+1 == len(s) || isSpaceByte(s[end+1])
	case ' ':
		return !continuesPath(s[end+1:])
	}
	return false
}

// continuesPath reports whether the word at the start of rest (up to the next
// whitespace or the end) holds a separator after its first byte, which makes the
// space before it part of a longer path ("al copy/x.md"). A word that starts
// with a separator is a new path, and a word with no separator is plain text.
func continuesPath(rest string) bool {
	if rest == "" || isSpaceByte(rest[0]) || isSeparator(rest[0]) {
		return false
	}
	for j := 1; j < len(rest) && !isSpaceByte(rest[j]); j++ {
		if isSeparator(rest[j]) {
			return true
		}
	}
	return false
}

// isSeparator reports whether c is a path separator: '/' or the platform's own.
func isSeparator(c byte) bool {
	return c == '/' || c == filepath.Separator
}

// isSpaceByte reports whether c is ASCII whitespace: a space, a tab or a line
// break.
func isSpaceByte(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

// isNameByte reports whether c can be part of a file name in the paths the
// command knows: a letter, a digit, '.', '_' or '-'. A byte of a multi-byte
// character counts too, so a path is never cut inside a non-ASCII name.
func isNameByte(c byte) bool {
	return c >= 0x80 || c == '.' || c == '_' || c == '-' ||
		(c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

// isPathByte reports whether c can be part of a path: a name byte or a
// separator. A known path preceded by one is the tail of a longer path and is
// left alone.
func isPathByte(c byte) bool {
	return isNameByte(c) || isSeparator(c)
}
