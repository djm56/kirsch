package doctor

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"sort"
	"strings"

	"github.com/djm56/kirsch/internal/agent/prompt"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/tool"
	"github.com/djm56/kirsch/internal/workspace"
)

// Names of the checks this file reports. Tests and the report share them.
// Report lines match "[a-z]+" for the name, so each is one lower-case word.
const (
	checkGit        = "git"
	checkRG         = "rg"
	checkRepository = "repository"
	checkConfig     = "config"
	checkKey        = "key"
	checkBackend    = "backend"
	checkModel      = "model"
	checkContext    = "context"
	checkOffline    = "offline"
)

// envNameRe is what a name printed by the key line must match: upper-case
// letters, digits and underscores, starting with a letter or underscore, at most
// 64 characters. That is the usual shape of an environment variable name and
// rules out the usual shapes of a pasted key (mixed case, hyphens, long tokens).
// It is a heuristic, not a proof: a pasted key that is itself 64 or fewer
// upper-case letters, digits and underscores still matches and would be printed.
var envNameRe = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,63}$`)

// skippedNoConfig is the detail of the key, model and context lines when the
// config did not load: there is no endpoint or project-file list to read, and
// guessing the built-in default would report a setting kirsch never used.
const skippedNoConfig = "skipped: config did not load"

// skippedNoWorkspace is the detail of the context line when the config loaded
// but no workspace was detected (so kirsch itself would not have started): the
// loader needs a workspace to resolve the candidate files against.
const skippedNoWorkspace = "skipped: no workspace"

// noRepoDetail is the detail of the repository check's failure when no
// --workspace was given and workspace.Detect found no enclosing repository.
const noRepoDetail = "not in a Git repository"

// Options carries what Run takes from the caller instead of reading it itself.
// workspace.Detect is not injected: it reads the process working directory and
// runs the real git found on PATH, whatever LookPath says. A test that fakes a
// missing git through LookPath therefore changes the git line, not what Detect
// sees.
type Options struct {
	// WorkspaceFlag is the value of --workspace; empty means "the enclosing
	// Git repository". It goes to workspace.Detect unchanged.
	WorkspaceFlag string
	// GlobalConfigPath is the global config file location; empty means none.
	GlobalConfigPath string
	// ModelsPath is the user's model catalog file (models.toml); empty or a
	// missing file means the embedded catalog alone. The model line loads it with
	// model.Load, the call main makes at start.
	ModelsPath string
	// HomeDir is the home directory. config.Load expands a leading ~ in
	// session.storage_dir with it, and the state and lock lines need it to find
	// the state folder. Empty turns off that ~ expansion, and the state line
	// then fails and the lock line warns, with a detail starting "cannot work
	// out the state folder: home directory unknown", for any storage_dir,
	// absolute included (unless the config did not load or no workspace was
	// found, when the state and lock lines are skipped).
	HomeDir string
	// LookPath finds an executable on PATH for the git and rg presence probes
	// only. Nil means exec.LookPath.
	LookPath func(file string) (string, error)
	// Getenv reads an environment variable for the key line only (main passes
	// os.Getenv). Nil means an empty environment: no variable is set. It is
	// not the whole environment seam: the backend line's tool.Backend reads
	// PATH itself, and the default LookPath (exec.LookPath) and
	// workspace.Detect read the process environment too.
	Getenv func(key string) string
	// DataRootInsideWorkspace reports whether the trust record's folder is the
	// workspace or inside it, the check kirsch makes at start before it honours a
	// record (main passes dataRootInsideWorkspace). The trust line needs it and
	// cannot make it itself: it compares file identity, and lives in main. Nil
	// makes the trust line warn that it did not check.
	DataRootInsideWorkspace func(dataRoot, canonicalRoot string) (bool, error)
	// Offline is the value of --offline. It can only turn offline mode on: the
	// offline line reads it as on when this or [provider] offline is true, the
	// same rule as config.ApplyFlags in main. Doctor loads the config itself, so
	// the flag comes in here instead of through a loaded config.
	Offline bool
}

// Outcome is what Run returns: the results to report, plus the facts that the
// lines reading the configuration (key, model, context) use, so the config is
// not loaded a second time.
type Outcome struct {
	// Results are the check results, in report order.
	Results []Result
	// ConfigLoaded is true only when config.Load and Config.Validate both
	// succeeded. When it is false, Config holds no usable configuration and
	// must not be read.
	ConfigLoaded bool
	// Config is the loaded, validated configuration. Meaningful only when
	// ConfigLoaded is true.
	Config config.Config
	// Workspace is the detected workspace, or nil when detection failed. It can
	// be non-nil while the repository check only warned (an explicit
	// --workspace that is not a Git repository).
	Workspace *workspace.Workspace
}

// Run performs the environment, repository and config probes: git, rg, the
// repository and the config file, then the offline line (offlineResult; a fail
// when offline mode would refuse the start), then the key, search_code backend,
// model and project-context lines (resolvedResults), then the state-folder and
// lock lines (stateResults), then the hook lines (hookResults: a summary and one
// line per configured hook, nothing when none is configured), then the project
// trust line (trustResult), which stays last. It never stops at the first
// failure; every check that can run does run. It only reads: it creates no file
// or folder and uses no network. Its lock activity is a momentary, non-blocking
// shared lock attempt on an existing .lock file (session.ProbeLock), which it
// drops at once. It never disturbs a kirsch that already holds the lock, but a
// kirsch starting in that moment is refused the lock and starts in
// concurrent-instance mode (no resume, no session grants). Two doctors at once
// share the lock harmlessly.
//
// The pass/fail rule is O5: a check fails when the problem would stop kirsch
// starting, and warns when kirsch still starts but works less well. "Would stop
// kirsch starting" is read off the steps of main.run that can return an error
// before p.Run. The git line is a fail when git is not on PATH and no
// --workspace was given, the case in which workspace.Detect fails for want of
// git; with --workspace it is a warn, because Detect then reads a failed git
// call as "not a repository" and returns no error. The model line is a fail
// when model.Load returns an error, which main returns before the TUI is built.
// After the TUI is built, startupPostAttach can return an error before p.Run:
// its session start (initSession → App.StartNewSession → createSessionStore)
// fails on a state folder kirsch cannot use, so the state line fails for those.
// The lock line is ok or warn, never a fail; stateResults gives the reason.
// Doctor does not probe main.run's other error returns.
func Run(o Options) Outcome {
	lookPath := o.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	var out Outcome

	gitPath, gitErr := lookPath("git")
	gitOK := gitErr == nil
	switch {
	case gitOK:
		out.Results = append(out.Results, Result{StatusOK, checkGit, "found at " + gitPath})
	case o.WorkspaceFlag == "":
		// Without --workspace, Detect asks git for the repository root and
		// returns ErrNoWorkspace when it cannot, so kirsch will not start.
		out.Results = append(out.Results, Result{
			StatusFail, checkGit,
			"not found on PATH; kirsch needs git to find the repository",
		})
	default:
		// An explicit --workspace skips that question: Detect marks the folder
		// as not a repository and kirsch starts without its Git features.
		out.Results = append(out.Results, Result{
			StatusWarn, checkGit,
			"not found on PATH; kirsch starts with --workspace but " + gitFeaturesOff,
		})
	}

	if rgPath, err := lookPath("rg"); err == nil {
		out.Results = append(out.Results, Result{StatusOK, checkRG, "found at " + rgPath})
	} else {
		out.Results = append(out.Results, Result{
			StatusWarn, checkRG,
			"not found on PATH; search_code uses the pure-Go fallback",
		})
	}

	ws, wsErr := workspace.Detect(o.WorkspaceFlag)
	out.Workspace = ws
	out.Results = append(out.Results, repositoryResults(ws, wsErr, gitOK)...)

	projectPath := ""
	if ws != nil {
		projectPath = config.ProjectPath(ws.Root)
	}
	out.Results = append(out.Results, loadConfig(&out, o, projectPath)...)
	out.Results = append(out.Results, offlineResult(out, o))
	out.Results = append(out.Results, resolvedResults(out, o)...)
	out.Results = append(out.Results, stateResults(out, o.HomeDir)...)
	trust, state := trustResult(out, o)
	// The trust decision is made first because the hook lines read it; the trust
	// line itself still goes last, as it always has.
	out.Results = append(out.Results, hookResults(out, lookPath, state)...)
	out.Results = append(out.Results, trust)
	return out
}

// resolvedResults returns, in report order, the lines that read the resolved
// configuration and the backend line, which reads no config and so is always
// produced. With no loaded config, a line that reads the config says
// skippedNoConfig instead. A skipped line is a warn: nothing was checked, which
// is not a pass, and it cannot fail the run because the config line has
// already failed it. loadConfig sets ConfigLoaded true only on the path that
// returns no fail, so a false ConfigLoaded means the config line is a fail.
//
// Statuses follow the O5 rule against main.run's start path: a line is a fail
// only when its problem would stop kirsch starting, and a warn when kirsch
// starts but works less well. main returns the error from loading models.toml
// before the TUI is built, so a models file that does not load makes the model
// line a fail (modelResult).
func resolvedResults(out Outcome, o Options) []Result {
	getenv := o.Getenv
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	backend := backendResult()
	if !out.ConfigLoaded {
		return []Result{
			{StatusWarn, checkKey, skippedNoConfig},
			backend,
			{StatusWarn, checkModel, skippedNoConfig},
			{StatusWarn, checkContext, skippedNoConfig},
		}
	}
	// Validate has accepted the config, so the main endpoint exists.
	epName := out.Config.MainEndpoint()
	ep := out.Config.Provider.Endpoints[epName]
	return []Result{
		keyResult(epName, ep, getenv),
		backend,
		modelResult(epName, ep, o.ModelsPath),
		contextResult(out.Config.Context, out.Workspace),
	}
}

// offlineResult is the offline line. Offline is on when --offline (Options.Offline)
// or [provider] offline is true. With it off the line is ok and reads "off". With
// it on it lists every configured endpoint by name, the ones config.MayCallEndpoint
// allows and the ones it refuses ("none" for an empty list), both in name order.
// It is a fail, with "; start refused: <setting> names "<endpoint>"" appended,
// when [models].compact, [models].quick or a [models].fallback entry names a
// refused endpoint (the first, in config.OfflineSettings order), because kirsch
// would refuse to start whatever --model says. It is a warn, with "; start needs
// --model naming an allowed endpoint: <setting> names "<endpoint>"" appended, when
// the only refusal is the configured main ([models].main, else
// [provider].default): kirsch starts with --model naming an allowed endpoint
// (D-m7-d6-model-flag-suffices) and doctor has no --model flag, so it cannot say
// the start works. A fail wins over the warn. With no loaded config it is a
// skipped warn, like the other lines that read the config.
//
// It judges base_url text only: no endpoint is contacted and no name is resolved.
func offlineResult(out Outcome, o Options) Result {
	if !out.ConfigLoaded {
		return Result{StatusWarn, checkOffline, skippedNoConfig}
	}
	cfg := out.Config
	cfg.Provider.Offline = cfg.Provider.Offline || o.Offline
	if !cfg.Provider.Offline {
		return Result{StatusOK, checkOffline, "off"}
	}
	names := make([]string, 0, len(cfg.Provider.Endpoints))
	for name := range cfg.Provider.Endpoints {
		names = append(names, name)
	}
	sort.Strings(names)
	var allowed, refused []string
	for _, name := range names {
		if config.MayCallEndpoint(true, cfg.Provider.Endpoints[name]) {
			allowed = append(allowed, name)
		} else {
			refused = append(refused, name)
		}
	}
	list := func(l []string) string {
		if len(l) == 0 {
			return "none"
		}
		return strings.Join(l, ", ")
	}
	detail := "on; allowed: " + list(allowed) + "; refused: " + list(refused)
	// OfflineSettings with no --model lists the configured main first. The roles
	// (compact, quick, fallback) are judged before it, so a refused role is a fail
	// even when the main is refused too; the main alone is only a warn.
	var mainRefused *config.OfflineSetting
	for i, s := range config.OfflineSettings(cfg, "") {
		ep, ok := cfg.Provider.Endpoints[s.Endpoint]
		if !ok || config.MayCallEndpoint(true, ep) {
			continue
		}
		if i == 0 {
			s := s
			mainRefused = &s
			continue
		}
		return Result{StatusFail, checkOffline, fmt.Sprintf("%s; start refused: %s names %q", detail, s.What, s.Endpoint)}
	}
	if mainRefused != nil {
		return Result{StatusWarn, checkOffline, fmt.Sprintf("%s; start needs --model naming an allowed endpoint: %s names %q", detail, mainRefused.What, mainRefused.Endpoint)}
	}
	return Result{StatusOK, checkOffline, detail}
}

// keyResult reports whether the main endpoint's API key can be resolved and
// which variable wins (EndpointConfig.ResolveKey: KIRSCH_<name> before <name>).
// Only the variable's name is printed. The key value is discarded where
// ResolveKey returns it and never reaches a Result. No key is a warn: kirsch
// starts, shows its onboarding notice (App.CheckOnboarding) and refuses each
// prompt with an auth error (App.Submit).
//
// config.Validate only checks that api_key_env is non-empty and its secret-key
// guard exempts that field, so the setting can hold anything, including a key
// pasted by mistake. When it does not match envNameRe it is never printed, on
// either branch; the line is a warn saying the setting does not look like a
// variable name.
//
// An endpoint with auth = "none" needs no key: the result is OK, says so, and
// skips the name check, since api_key_env is ignored there.
func keyResult(epName string, ep config.EndpointConfig, getenv func(string) string) Result {
	if !ep.NeedsKey() {
		return Result{StatusOK, checkKey, fmt.Sprintf("endpoint %s: no key needed (auth = none)", epName)}
	}
	if !envNameRe.MatchString(ep.APIKeyEnv) {
		return Result{
			StatusWarn, checkKey,
			fmt.Sprintf("endpoint %s: api_key_env does not look like an environment variable name (value withheld); fix the setting", epName),
		}
	}
	_, source := ep.ResolveKey(getenv)
	if source == "" {
		return Result{
			StatusWarn, checkKey,
			fmt.Sprintf("endpoint %s: no key found (set %s or %s); kirsch starts but cannot send a prompt",
				epName, "KIRSCH_"+ep.APIKeyEnv, ep.APIKeyEnv),
		}
	}
	return Result{StatusOK, checkKey, fmt.Sprintf("endpoint %s: key found in %s", epName, source)}
}

// backendResult reports which implementation search_code would use, from the
// tool's own Backend method on a zero-value tool (ForcePureGo unset, as the app
// registers it). Backend looks rg up through the process PATH, not through
// Options.LookPath, so this line and the rg line agree only when LookPath is
// exec.LookPath, as main passes it. pure-go is a warn: the same condition as the
// rg line's warn, search still works.
func backendResult() Result {
	b := (&tool.SearchCode{}).Backend()
	if b == "ripgrep" {
		return Result{StatusOK, checkBackend, "search_code uses " + b}
	}
	return Result{StatusWarn, checkBackend, "search_code uses " + b + " (rg is not on PATH)"}
}

// modelResult reports the main endpoint's model as the catalog resolves it:
// the id, the context window and whether the table knows the model. The catalog
// is model.Load(modelsPath), the one main builds at start. A Load error is a
// fail carrying its text, because main returns it and kirsch does not start.
// An unknown model is a warn: kirsch starts and uses the table's conservative
// fallback window (App.CheckOnboarding shows the same notice).
func modelResult(epName string, ep config.EndpointConfig, modelsPath string) Result {
	cat, err := model.Load(modelsPath)
	if err != nil {
		return Result{StatusFail, checkModel, err.Error()}
	}
	info := cat.Lookup(ep.Model)
	if !info.Known {
		return Result{
			StatusWarn, checkModel,
			fmt.Sprintf("endpoint %s, model %s: not in the table; conservative fallback, context window %d tokens",
				epName, ep.Model, info.ContextWindow),
		}
	}
	return Result{
		StatusOK, checkModel,
		fmt.Sprintf("endpoint %s, model %s: context window %d tokens", epName, info.ID, info.ContextWindow),
	}
}

// contextResult reports which project-context file the app would load, calling
// prompt.LoadProjectContext with the inputs App.loadAndStoreSessionPrompt gives
// it: cfg.ProjectFiles, cfg.MaxProjectContextBytes and the *workspace.Workspace
// as the Engine. The size is the file's size on disk. No file is ok ("none").
// A refused or non-regular candidate, or an error from the loader (it could not
// stat or read a candidate), is a warn: the app logs it and starts anyway,
// without that context. On an error no candidate was chosen, so the detail says
// a candidate could not be read and carries the loader's error, not "none". A
// nil workspace is skipped.
func contextResult(cfg config.ContextConfig, ws *workspace.Workspace) Result {
	if ws == nil {
		return Result{StatusWarn, checkContext, skippedNoWorkspace}
	}
	_, chosen, size, warnings, err := prompt.LoadProjectContext(cfg.ProjectFiles, cfg.MaxProjectContextBytes, ws)
	detail := "none; looked for " + strings.Join(cfg.ProjectFiles, ", ")
	if len(cfg.ProjectFiles) == 0 {
		detail = "none; no project files configured"
	}
	if chosen != "" {
		detail = fmt.Sprintf("%s, %d bytes", chosen, size)
	}
	status := StatusOK
	if len(warnings) > 0 {
		status = StatusWarn
		detail += "; " + strings.Join(warnings, "; ")
	}
	if err != nil {
		status = StatusWarn
		// The loader returns no chosen file with an error, so the "none; looked
		// for" prefix would be untrue: a candidate was there but unreadable.
		detail = "a candidate could not be read: " + err.Error()
		if len(warnings) > 0 {
			detail += "; " + strings.Join(warnings, "; ")
		}
	}
	return Result{status, checkContext, detail}
}

// gitFeaturesOff finishes the sentence of the warnings issued when kirsch will
// run in a folder it does not treat as a Git repository. The features named are
// examples of what Workspace.IsGit guards, not a complete list: the /diff
// command (app.GetDiff), the git_status and git_diff tools (internal/tool/git.go),
// the branch readout (refreshMeta) and the dirty count (DirtyCount, which
// returns 0 outside a repository).
const gitFeaturesOff = "the Git features are off, such as /diff, git_status, git_diff, the branch display and the dirty count"

// repositoryResults turns the outcome of workspace.Detect into zero or one
// result.
//
// The status follows kirsch's own start path (main.run):
//   - no --workspace and no repository found (ErrNoWorkspace): fail, kirsch
//     refuses to start.
//   - --workspace naming a folder that does not exist or is not a directory
//     (any other Detect error): fail, kirsch returns that error.
//   - --workspace naming an existing folder that is not a Git repository
//     (IsGit false, no error): warn, kirsch starts with its Git features off.
//   - a repository: ok, with its root.
//
// When git is missing the repository cannot be judged: Detect reports
// ErrNoWorkspace, or IsGit false, for a missing git exactly as it does for a
// folder that is not a repository. Saying "not in a Git repository" then would
// be a guess, so the check produces no line (DIR-002); the git line already
// carries the status. An error that is not about git (an explicit --workspace
// that does not exist) is still reported.
//
// Limit: Detect treats any failure of the git command, including a git that is
// present but errors (for example "dubious ownership"), as "no repository", so
// doctor cannot tell that case from a folder that really is not a repository.
func repositoryResults(ws *workspace.Workspace, err error, gitOK bool) []Result {
	switch {
	case errors.Is(err, workspace.ErrNoWorkspace):
		if !gitOK {
			return nil
		}
		return []Result{{StatusFail, checkRepository, noRepoDetail}}
	case err != nil:
		return []Result{{StatusFail, checkRepository, err.Error()}}
	case !ws.IsGit:
		if !gitOK {
			return nil
		}
		return []Result{{
			StatusWarn, checkRepository,
			ws.Root + " is not a Git repository; kirsch starts, but " + gitFeaturesOff,
		}}
	}
	return []Result{{StatusOK, checkRepository, ws.Root}}
}

// loadConfig runs config.Load and Validate, records the outcome on out, and
// returns the config results: one warn per config warning, then either one fail
// naming the problem or one ok line. Both kinds of failure are ones that stop
// main.run, so they fail here. projectPath is empty exactly when workspace
// detection failed (config.ProjectPath of a real root is never empty); the ok
// line then says the project file was not read.
//
// The ok lines say "settings valid", not "file loaded": config.Load treats a
// missing file as empty and does not report which files existed, so doctor
// cannot say whether the global or project file was actually read.
func loadConfig(out *Outcome, o Options, projectPath string) []Result {
	cfg, warnings, err := config.Load(config.Options{
		GlobalPath:  o.GlobalConfigPath,
		ProjectPath: projectPath,
		HomeDir:     o.HomeDir,
	})
	var results []Result
	for _, w := range warnings {
		results = append(results, Result{StatusWarn, checkConfig, w.String()})
	}
	if err != nil {
		// Load errors already name the file ("parse <path>: ...").
		return append(results, Result{StatusFail, checkConfig, err.Error()})
	}
	if err := cfg.Validate(); err != nil {
		// Validate checks the merged result, so it cannot name one file; it
		// names the files that were consulted instead.
		return append(results, Result{
			StatusFail, checkConfig,
			"invalid settings (" + consulted(o.GlobalConfigPath, projectPath) + "): " + err.Error(),
		})
	}
	out.ConfigLoaded = true
	out.Config = cfg
	if projectPath == "" {
		return append(results, Result{
			StatusOK, checkConfig,
			"settings valid; project file not read (no workspace)",
		})
	}
	return append(results, Result{StatusOK, checkConfig, "settings valid"})
}

// consulted names the config files Load was pointed at, skipping empty paths.
func consulted(global, project string) string {
	var parts []string
	if global != "" {
		parts = append(parts, "global "+global)
	}
	if project != "" {
		parts = append(parts, "project "+project)
	}
	if len(parts) == 0 {
		return "no config files"
	}
	return strings.Join(parts, ", ")
}
