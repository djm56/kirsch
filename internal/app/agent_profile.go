package app

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/command"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/tool"
	"github.com/djm56/kirsch/internal/tui"
	"github.com/djm56/kirsch/internal/workspace"
)

// This file holds the App's side of agent profiles (internal/agent/profile.go):
// loading them, choosing one, and applying the one chosen to the tool list, the
// policy, the main role and the system prompt. internal/agent holds names and
// strings only; everything that touches a tool, a policy or a session is here.

// ErrAgentSwitchBusy is returned by SetAgent while a turn, a compaction or
// another session operation that holds opMu is running.
var ErrAgentSwitchBusy = errors.New("cannot switch agent while a turn or session operation is running")

// resumeAgentNotice is the transcript notice for a resumed session whose last
// agent_changed event names a profile that no longer loads. The arguments are the
// quoted name the log held and the reason.
const resumeAgentNotice = "this session last used agent %s, which is unavailable (%s); using none"

// reloadDroppedAgentNotice is the notice /reload gives when the active profile no
// longer loads and the session falls back to none. The argument is the quoted
// name.
const reloadDroppedAgentNotice = "agent %s no longer loads; using none"

// reloadUnusableAgentNotice is the notice /reload gives when the active profile
// still loads under its name but cannot stay in use: its source changed, or its
// quick role would put the session on an endpoint with no API key. The session
// falls back to none. The arguments are the quoted name and the reason.
const reloadUnusableAgentNotice = "agent %s can no longer be used (%s); using none"

// reloadBusyNotice is what LoadProfiles returns, in place of a reload, while a
// turn, a compaction or another session operation is running.
const reloadBusyNotice = "agent profiles were not reloaded: a turn or session operation is running"

// AgentChoice is one row of the /agent picker: a profile's name, where it came
// from, its description and whether it is the one in use. "none" is the first
// row, with no source and the description "no profile".
type AgentChoice struct {
	Name        string
	Source      string
	Description string
	Current     bool
}

// appCommandPolicy is the tool.CommandPolicy the run_command tool holds. It
// reads the App's current policy on every call, so a policy swapped in by an
// agent profile is the one that decides the next command.
type appCommandPolicy struct{ app *App }

// ForCommand implements tool.CommandPolicy. It decides as if the command ran at
// the workspace root; run_command calls ForCommandIn.
func (p appCommandPolicy) ForCommand(argv []string) (policy.Decision, string) {
	return p.app.policy().ForCommand(argv)
}

// ForCommandIn implements tool.CommandPolicy: cwd is the folder the command runs
// in, relative to the workspace root, and the path check reads relative words
// against it.
func (p appCommandPolicy) ForCommandIn(cwd string, argv []string) (policy.Decision, string) {
	return p.app.policy().ForCommandIn(cwd, argv)
}

var _ tool.CommandPolicy = appCommandPolicy{}

// policy returns the policy every approval and command decision reads. Callers
// that need two answers from one policy read it once.
func (a *App) policy() *policy.Policy {
	a.polMu.RLock()
	defer a.polMu.RUnlock()
	return a.pol
}

// configPolicyFlags is the policy the config asks for, before any agent profile
// tightens it. The allowlist is in use: the entries policy.New always holds and
// the config's own, the global ones and, when the project file is trusted, its
// entries (config.PolicyConfig.AllowEntries).
//
// A headless App gets the strict set instead, the one Profile.Tighten gives the
// careful and read-only presets: every patch and every command asks, session
// grants are off and the allowlist is off. A request that asks is answered by the
// approval policy file when the run has one (SetApprovalFile) and denied when it
// has none, so the interactive auto-approval settings, which assume a person
// watching a card, have no effect: the file replaces what approves and keeps what
// refuses (design m8-d3 section 2.5).
// Deny entries still apply: buildPolicy adds them whatever the flags say. Every
// later policy build starts from this set, and Tighten only tightens, so an agent
// profile cannot loosen it.
func (a *App) configPolicyFlags() agent.PolicyFlags {
	if a.headless.Load() {
		return agent.PolicyFlags{
			RequirePatchApproval:   true,
			RequireCommandApproval: true,
			AllowSessionGrants:     false,
			UseAllowlist:           false,
		}
	}
	return agent.PolicyFlags{
		// The config never forces every patch to ask through this flag: how often a
		// patch asks is the patch level (policy.patch_approval), held by the policy
		// and changed by /patches. The flag is true only under a stricter agent
		// profile (Profile.Tighten), where it makes every patch ask at every level.
		RequirePatchApproval:   false,
		RequireCommandApproval: a.cfg.Policy.RequireApprovalForCommands,
		AllowSessionGrants:     a.cfg.Policy.AllowSessionScopedGrants,
		UseAllowlist:           true,
	}
}

// buildPolicy makes a policy from f. With f.UseAllowlist true it is policy.New
// over the config's allowlist entries, which holds the entries New always adds as
// well. With it false it is policy.NewWithoutAllowlist, which holds no entry at
// all, so no command is pre-approved.
//
// Either way the policy holds the config's deny entries (global and project) and
// the deny entries session_start hooks returned (hookDeny), which no agent profile
// can drop, and the path check for allow wildcards. Deny entries refuse a command
// even when the allowlist is off. Both lists go in one WithDeny call, after the
// two branches, because WithDeny replaces the list: a second call would silently
// drop the first one's entries.
//
// buildPolicy reads hookDeny, so the caller holds polMu, as applyPolicyFor does
// while it swaps the policy; otherwise an entry added meanwhile could land on the
// policy being discarded. New calls it before the App is shared, which needs no
// lock.
func (a *App) buildPolicy(f agent.PolicyFlags) *policy.Policy {
	var p *policy.Policy
	if !f.UseAllowlist {
		p = policy.NewWithoutAllowlist(f.AllowSessionGrants, f.RequirePatchApproval, f.RequireCommandApproval)
	} else {
		p = policy.New(f.AllowSessionGrants, f.RequirePatchApproval, f.RequireCommandApproval, a.cfg.Policy.AllowEntries()...)
	}
	deny := append(a.cfg.Policy.DenyEntries(), a.hookDeny...)
	return p.WithDeny(deny...).
		WithPathCheck(workspacePathCheck(a.ws)).
		WithPatchRules(a.patchRules())
}

// workspacePathCheck is the policy.PathCheck over ws. A word passes only when,
// read as a path, it resolves inside the workspace and is not on the path
// denylist; both are decided by workspace.Resolve, so symlinks are followed
// component by component and the denylist is matched after Unicode case folding,
// as it is for the file tools.
//
// A word with a ".." path component, anywhere in it, never passes. Resolve
// cleans a path lexically before it walks the disk, so "link/../x" is read as "x"
// there, while the program the word is handed to follows "link" first and applies
// ".." to where it points. Failing every such word closes that gap without
// changing how the file tools resolve paths.
//
// A relative word is read against cwd, the folder the command runs in (relative
// to the root; "" or "." is the root): it is checked as the path
// filepath.Join(cwd, word). A program normally finds a relative word from where it
// runs, so a symlink in a subfolder that the cwd makes reachable is seen. Known
// limit: a program that changes folder from its own arguments (`make -C sub`,
// `git -C sub`, `tar -C sub` and the like) is not followed; the words after such a
// flag are still read against cwd. An absolute
// word passes only when it lies under the root (as given or canonical) and is
// then checked as the relative path; cwd does not apply to it. A word that starts
// with "~" never passes: the argv is not run by a shell, so nothing here can say
// what the program will make of it, and a home directory is not the workspace. An
// empty word has no path to check and passes. A nil workspace passes nothing.
// Every error is a refusal, so the command asks.
func workspacePathCheck(ws *workspace.Workspace) policy.PathCheck {
	return func(cwd, word string) bool {
		if ws == nil {
			return false
		}
		if word == "" {
			return true
		}
		if strings.HasPrefix(word, "~") {
			return false
		}
		if hasDotDotComponent(word) {
			return false
		}
		rel := word
		if !filepath.IsAbs(word) && cwd != "" && cwd != "." {
			// A ".." in cwd would let the join climb out; run_command passes
			// filepath.Clean of the raw cwd input, which can still start with "..",
			// so this check does not rely on cwd being safe.
			if filepath.IsAbs(cwd) || hasDotDotComponent(cwd) {
				return false
			}
			rel = filepath.Join(cwd, word)
		}
		if filepath.IsAbs(word) {
			rel = ""
			for _, root := range []string{ws.CanonicalRoot, ws.Root} {
				if r, err := filepath.Rel(root, word); err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) {
					rel = r
					break
				}
			}
			if rel == "" {
				return false
			}
		}
		_, err := ws.Resolve(rel)
		return err == nil
	}
}

// hasDotDotComponent reports whether word, split on "/" (and on the OS separator
// where that differs), has a component that is exactly "..".
func hasDotDotComponent(word string) bool {
	parts := strings.FieldsFunc(word, func(r rune) bool {
		return r == '/' || r == filepath.Separator
	})
	for _, p := range parts {
		if p == ".." {
			return true
		}
	}
	return false
}

// effectivePolicyFlags is the config's policy with profile p (nil for none)
// applied. Profile.Tighten can only tighten it.
func (a *App) effectivePolicyFlags(p *agent.Profile) agent.PolicyFlags {
	flags := a.configPolicyFlags()
	if p == nil {
		return flags
	}
	return p.Tighten(flags)
}

// applyPolicyFor makes the policy for profile p (nil for none) the one every
// reader sees. It keeps the current policy, and so its grants, when the flags
// would not change, and otherwise swaps in a new one, which holds no grants.
func (a *App) applyPolicyFor(p *agent.Profile) {
	flags := a.effectivePolicyFlags(p)
	a.polMu.Lock()
	defer a.polMu.Unlock()
	if flags == a.polFlags {
		return
	}
	a.polFlags = flags
	a.pol = a.buildPolicy(flags)
}

// addHookDeny makes entries, parsed deny entries from a session_start hook,
// refuse commands for the rest of the process. It appends them to hookDeny, so a
// later rebuild of the policy (an agent switch, SetHeadless) keeps them, and adds
// them to the live policy. Both happen in one polMu hold, on the policy read in
// that hold: applyPolicyFor swaps the policy under the same lock, so an entry can
// never be added to a policy that is being discarded and missed by its
// replacement, and hookDeny is never read mid-append. With no entries it does
// nothing.
//
// An entry equal to one hookDeny already holds is skipped, so the session_start
// run of every /new that returns the same entries does not grow the list (U-m85d5-1,
// W2 of the m85-d5 review). Entries are never removed, so a deny from session N
// still refuses in session N+1: that is stricter than "for this session only", and a
// deny can only tighten. Equality is the entry's canonical text (DenyEntry.String).
func (a *App) addHookDeny(entries ...policy.DenyEntry) {
	if len(entries) == 0 {
		return
	}
	a.polMu.Lock()
	defer a.polMu.Unlock()
	held := make(map[string]bool, len(a.hookDeny)+len(entries))
	for _, e := range a.hookDeny {
		held[e.String()] = true
	}
	var fresh []policy.DenyEntry
	for _, e := range entries {
		if s := e.String(); !held[s] {
			held[s] = true // an entry repeated within entries is added once too
			fresh = append(fresh, e)
		}
	}
	if len(fresh) == 0 {
		return
	}
	a.hookDeny = append(a.hookDeny, fresh...)
	a.pol.AddDeny(fresh...)
}

// strictPolicy reports whether profile p's preset is careful or read-only, the
// two presets a session grant must not survive into.
func strictPolicy(p *agent.Profile) bool {
	return p != nil && (p.Policy == agent.PolicyCareful || p.Policy == agent.PolicyReadOnly)
}

// activeProfile returns a copy of the active profile and true, or false for none.
func (a *App) activeProfile() (agent.Profile, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.profile == nil {
		return agent.Profile{}, false
	}
	return *a.profile, true
}

// agentName is the active profile's name, or "" for none: what the TUI is given.
func (a *App) agentName() string {
	if p, ok := a.activeProfile(); ok {
		return p.Name
	}
	return ""
}

// offeredTools returns the set of registry tool names the active profile offers
// (Profile.AllowedTools over the registry's names), or nil when no profile is
// active, which means every tool.
func (a *App) offeredTools() map[string]bool {
	p, ok := a.activeProfile()
	if !ok {
		return nil
	}
	offered := map[string]bool{}
	for _, name := range p.AllowedTools(a.reg.Names()) {
		offered[name] = true
	}
	return offered
}

// refusal returns the tool error text for a call to name and true when the
// registry holds name and the active profile does not offer it. It returns false
// for a name the registry does not hold, so the text, which writes the name
// unquoted, is only ever made for a registry name (Profile.RefusalText's rule).
func (a *App) refusal(name string) (string, bool) {
	p, ok := a.activeProfile()
	if !ok {
		return "", false
	}
	if _, held := a.reg.Get(name); !held {
		return "", false
	}
	if p.Allows(name) {
		return "", false
	}
	return p.RefusalText(name), true
}

// profileChoosesMain reports that the active profile's role is what picks the
// main endpoint: no override is set and the profile names the quick role.
func (a *App) profileChoosesMain() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.mainOverride == "" && a.profile != nil && a.profile.Role == agent.RoleQuick
}

// SetAgentDirs sets the global agents directory LoadProfiles reads and the
// project agents directory it only names in warnings: the project profiles
// themselves come from the trusted bytes in ProjectAgents (SetProjectAgents), not
// from this directory. main calls it once, before LoadProfiles; an empty global
// directory is skipped by the loader.
func (a *App) SetAgentDirs(global, project string) {
	a.mu.Lock()
	a.agentGlobalDir, a.agentProjectDir = global, project
	a.mu.Unlock()
}

// ProjectAgents is what LoadProfiles is given for the project's agent profiles.
type ProjectAgents struct {
	// Dir is the project agents directory. It only names files in warnings.
	Dir string
	// Trusted is true when the project's files are trusted, so Files load. When it
	// is false no project profile loads, whatever Files holds.
	Trusted bool
	// Files are the project profile files with the bytes that were trusted. They
	// are loaded as they are and never read from the disk again.
	Files []command.PreRead
	// Withheld are the lower-case names of the project profile files that are not
	// loaded because they are not trusted. A --agent that names one gets the
	// "project profile that is not trusted" error and not "unknown agent".
	Withheld []string
}

// SetProjectAgents sets where LoadProfiles gets the project agent profiles. src is
// called on each LoadProfiles. Without it, or with a nil src, no project profile
// is trusted and none loads, which is the safe default. main sets it once, before
// LoadProfiles, from the check that also gates the project commands.
func (a *App) SetProjectAgents(src func() ProjectAgents) {
	a.mu.Lock()
	a.projectAgents = src
	a.mu.Unlock()
}

// LoadProfiles reads the built-in, global and project agent profiles with the
// registry's real tool names (agent.LoadProfilesFiles), replaces the App's list
// and returns the loader's warnings, each worded to be shown as a transcript
// notice. The project profiles come from SetProjectAgents' bytes when they are
// trusted and not at all otherwise; the global ones are read from disk.
//
// It takes the lock session operations hold, as SetAgent does, and does nothing
// but return reloadBusyNotice while another operation holds it or a turn or
// compaction is live, so this call does not swap a profile under a running turn.
//
// It also brings the active profile in line with what was read. A profile of the
// same name and source that still loads, and whose quick role still has a key, is
// replaced by the freshly read one, so an edited file takes effect from the next
// turn, and the policy is rebuilt for it; an edit writes no event, since the name
// and source are the same. Any other outcome drops it: the profile is gone, the
// same name now loads from another source, or the key check fails. The session
// falls back to none, an agent_changed "none" event is written when a session
// store is open, the TUI is told, and one more warning says why.
func (a *App) LoadProfiles() []string {
	if !a.opMu.TryLock() {
		return []string{reloadBusyNotice}
	}
	defer a.opMu.Unlock()
	a.mu.Lock()
	busy := a.compacting || a.turnsLive > 0
	a.mu.Unlock()
	if busy {
		return []string{reloadBusyNotice}
	}

	before := a.mainEndpoint()
	a.mu.Lock()
	global, projectDir, src := a.agentGlobalDir, a.agentProjectDir, a.projectAgents
	a.mu.Unlock()
	var project *command.DirFiles
	withheld := map[string]bool{}
	if src != nil {
		pa := src()
		if pa.Trusted {
			dir := pa.Dir
			if dir == "" {
				dir = projectDir
			}
			project = &command.DirFiles{Dir: dir, Files: pa.Files}
		}
		for _, n := range pa.Withheld {
			withheld[n] = true
		}
	}
	loaded, warnings := agent.LoadProfilesFiles(global, project, a.reg.Names())

	a.mu.Lock()
	a.withheldAgents = withheld
	a.profiles = loaded
	current := a.profile
	a.mu.Unlock()

	var next *agent.Profile
	dropped := ""
	if current != nil {
		quoted := fmt.Sprintf("%q", current.Name)
		if p, ok := findProfile(loaded, current.Name); !ok {
			dropped = fmt.Sprintf(reloadDroppedAgentNotice, quoted)
		} else if reason := a.unusableReason(&p, string(current.Source)); reason != "" {
			dropped = fmt.Sprintf(reloadUnusableAgentNotice, quoted, reason)
		} else {
			next = &p
		}
	}
	changed := !sameProfile(current, next)
	// An edit of the profile in use is not a switch: only a profile that is gone
	// or unusable is an agent_changed event.
	switched := current != nil && next == nil
	// gaugeMu is held from the change of profile to the queueing of the clear in
	// sendAgentChange (see sendQuotaGaugeAsync).
	a.gaugeMu.Lock()
	defer a.gaugeMu.Unlock()
	a.mu.Lock()
	a.profile = next
	a.mu.Unlock()
	if !changed {
		return warnings
	}
	// The grants are cleared, and the clear logged, before the policy is swapped:
	// applyPolicyFor replaces the policy that holds them, and a clear read from the
	// new, empty one would find nothing to log, as SetAgent orders it.
	if strictPolicy(next) {
		a.clearGrantsIfAny()
	}
	a.applyPolicyFor(next)
	if switched {
		a.recordAgentChange(next)
	}
	a.sendAgentChange(before)
	if dropped != "" {
		warnings = append(warnings, dropped)
	}
	return warnings
}

// unusableReason says why loaded profile p cannot be the profile in use when the
// profile in use, or recorded, came from wantSource: p now comes from another
// source, or p's quick role would put the main role on an endpoint with no API
// key. It returns "" when p can be used.
func (a *App) unusableReason(p *agent.Profile, wantSource string) string {
	if string(p.Source) != wantSource {
		return fmt.Sprintf("it now loads from %q, not from %q", p.Source, wantSource)
	}
	if problem := a.endpointProblem(p); problem != "" {
		return "it uses " + problem
	}
	return ""
}

// sameProfile reports whether a and b are the same profile with the same
// content, or are both none.
func sameProfile(a, b *agent.Profile) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Name == b.Name && a.Description == b.Description && a.Source == b.Source &&
		a.Role == b.Role && a.Policy == b.Policy && a.Overlay == b.Overlay &&
		strings.Join(a.Tools, ",") == strings.Join(b.Tools, ",") && (a.Tools == nil) == (b.Tools == nil)
}

// findProfile returns the profile called name in list.
func findProfile(list []agent.Profile, name string) (agent.Profile, bool) {
	for _, p := range list {
		if p.Name == name {
			return p, true
		}
	}
	return agent.Profile{}, false
}

// endpointFor is the endpoint that plays the main role given an override (empty
// for none) and an active profile (nil for none): the override, else the quick
// role's endpoint when the profile names the quick role, which is [models].quick
// or, when that is unset, the configured main (model.Roles.Endpoint), else the
// configured main. mainEndpoint reads it under mu, so the endpoint the status
// shows and the endpoint a check predicts come from one rule.
func (a *App) endpointFor(override string, p *agent.Profile) string {
	if override != "" {
		return override
	}
	if p != nil && p.Role == agent.RoleQuick {
		roles := model.Roles{Main: a.cfg.MainEndpoint(), Quick: a.cfg.Models.Quick}
		if name, err := roles.Endpoint(model.RoleQuick); err == nil {
			return name
		}
	}
	return a.cfg.MainEndpoint()
}

// SetStartupAgent makes the profile called name the one in use for this run, as
// --agent does; "none" means no profile. It must be called after LoadProfiles. An
// unknown name returns an error that names the flag and lists the known names,
// and so does a profile whose quick role would put the main role on an endpoint
// with no API key, naming the agent and the endpoint.
// Because the flag was given, a resumed session's agent_changed event does not
// override it. The choice is written to the session log as agent_changed when
// the session store opens, for a new session and a resumed one. Call it before
// the TUI reads ActiveModelInfo.
func (a *App) SetStartupAgent(name string) error {
	a.mu.Lock()
	var chosen *agent.Profile
	if name != agent.NoneName {
		p, ok := findProfile(a.profiles, name)
		if !ok {
			names := a.agentNamesLocked()
			withheld := a.withheldAgents[name]
			a.mu.Unlock()
			if withheld {
				// The file exists but is not trusted; "unknown agent" would send the
				// operator looking for a typo.
				return fmt.Errorf("--agent: %q is a project profile that is not trusted; run kirsch trust to use it", name)
			}
			return fmt.Errorf("--agent: unknown agent %q; the agents are: %s", name, strings.Join(names, ", "))
		}
		chosen = &p
	}
	a.mu.Unlock()
	if err := a.checkAgentEndpoint(chosen); err != nil {
		return fmt.Errorf("--agent: %w", err)
	}
	a.mu.Lock()
	a.profile = chosen
	a.profileFromFlag = true
	a.mu.Unlock()
	a.applyPolicyFor(chosen)
	return nil
}

// agentNamesLocked returns the names SetStartupAgent accepts: "none", then the
// loaded profiles in name order. The caller holds mu.
func (a *App) agentNamesLocked() []string {
	names := []string{agent.NoneName}
	for _, p := range a.profiles {
		names = append(names, p.Name)
	}
	return names
}

// AgentChoices lists the rows of the /agent picker: "none", then every loaded
// profile in name order, with the one in use marked.
func (a *App) AgentChoices() []AgentChoice {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []AgentChoice{{Name: agent.NoneName, Description: "no profile", Current: a.profile == nil}}
	for _, p := range a.profiles {
		out = append(out, AgentChoice{
			Name:        p.Name,
			Source:      string(p.Source),
			Description: p.Description,
			Current:     a.profile != nil && a.profile.Name == p.Name,
		})
	}
	return out
}

// SetAgent makes the profile called name the one in use for the rest of this
// run, from the next turn; "none" returns to no profile. The config is not
// written.
//
// It returns ErrAgentSwitchBusy while a turn, a compaction or another session
// operation is running (opMu is held, turnsLive is above zero, or compacting is
// set), an error naming the agent when it is not loaded, and, for a profile that
// would move the main role to an endpoint with no API key, an error naming that
// endpoint's key variables. Naming the profile already in use returns nil and
// does nothing else.
//
// Otherwise it swaps in the profile's policy (the current policy, and its
// grants, stay when the profile does not change the flags), clears the session
// grants first when the profile is careful or read-only, writes agent_changed
// when a session store is open (ensureStore writes it when it opens one), and
// sends the TUI an AgentChangedMsg, then a ModelChangedMsg and the onboarding
// refresh when the profile's role moved the main endpoint.
func (a *App) SetAgent(name string) error {
	if !a.opMu.TryLock() {
		return ErrAgentSwitchBusy
	}
	defer a.opMu.Unlock()

	a.mu.Lock()
	var next *agent.Profile
	if name != agent.NoneName {
		p, ok := findProfile(a.profiles, name)
		if !ok {
			a.mu.Unlock()
			return fmt.Errorf("unknown agent %q", name)
		}
		next = &p
	}
	current := a.profile
	a.mu.Unlock()

	if next == nil && current == nil || next != nil && current != nil && next.Name == current.Name {
		return nil
	}
	before := a.mainEndpoint()
	if err := a.checkAgentEndpoint(next); err != nil {
		return err
	}

	// gaugeMu is held from the change of profile, which can move main, to the
	// queueing of the clear in sendAgentChange (see sendQuotaGaugeAsync).
	a.gaugeMu.Lock()
	defer a.gaugeMu.Unlock()

	a.mu.Lock()
	if a.compacting || a.turnsLive > 0 {
		a.mu.Unlock()
		return ErrAgentSwitchBusy
	}
	a.profile = next
	a.mu.Unlock()

	if strictPolicy(next) {
		a.clearGrantsIfAny()
	}
	a.applyPolicyFor(next)
	a.recordAgentChange(next)
	a.sendAgentChange(before)
	return nil
}

// checkAgentEndpoint returns an error when switching to profile p (nil for none)
// would make the main role an endpoint whose API key does not resolve; the error
// names the agent and the endpoint (endpointProblem).
func (a *App) checkAgentEndpoint(p *agent.Profile) error {
	if problem := a.endpointProblem(p); problem != "" {
		return fmt.Errorf("agent %s uses %s", p.Name, problem)
	}
	return nil
}

// endpointProblem says why using profile p (nil for none) would leave the main
// role on an endpoint with no usable API key, and returns "" when it would not.
// Only the quick role can move the endpoint, and only when no override is set;
// every other profile leaves it where it is.
func (a *App) endpointProblem(p *agent.Profile) string {
	if p == nil || p.Role != agent.RoleQuick {
		return ""
	}
	a.mu.Lock()
	override := a.mainOverride
	a.mu.Unlock()
	if override != "" {
		return ""
	}
	name := a.endpointFor("", p)
	ep, ok := a.cfg.Provider.Endpoints[name]
	if !ok {
		return fmt.Sprintf("endpoint %q, which does not exist", name)
	}
	if !a.mayCall(ep) {
		return fmt.Sprintf("endpoint %q for its quick role, %s; offline mode calls only loopback endpoints", name, offlineWhy)
	}
	if key, _ := ep.ResolveKey(a.envLookup()); ep.NeedsKey() && key == "" {
		return fmt.Sprintf("endpoint %q, which has no API key (set %s or %s)", name, "KIRSCH_"+ep.APIKeyEnv, ep.APIKeyEnv)
	}
	return ""
}

// clearGrantsIfAny clears the session grants, and records the clear in the
// session log, when there are any. A switch to a careful or read-only profile
// calls it, so no grant made earlier is still there for a profile that allows
// none.
func (a *App) clearGrantsIfAny() {
	if len(a.Grants()) > 0 {
		a.ClearGrants()
	}
}

// recordAgentChange writes agent_changed for p (nil for none) when a session
// store is open. With no store open ensureStore writes the choice when it opens
// one.
func (a *App) recordAgentChange(p *agent.Profile) {
	a.storeMu.Lock()
	store := a.store
	a.storeMu.Unlock()
	if store == nil {
		return
	}
	if p == nil {
		store.RecordAgentChanged(agent.NoneName, "")
		return
	}
	store.RecordAgentChanged(p.Name, string(p.Source))
}

// recordAgentChoice writes agent_changed to store when a profile is active, so a
// session opened under a profile says so and resume can restore it. With no
// profile nothing is written, which keeps an empty session a zero-byte file. A
// session whose only content is this line is still abandoned (see abandonEmpty).
// It takes mu, so a caller may hold storeMu.
func (a *App) recordAgentChoice(store *session.Store) {
	if p, ok := a.activeProfile(); ok {
		store.RecordAgentChanged(p.Name, string(p.Source))
	}
}

// agentChangedMsg is the status-bar update for the profile now in use: its name,
// or "" for none.
func (a *App) agentChangedMsg() tui.AgentChangedMsg {
	return tui.AgentChangedMsg{Name: a.agentName()}
}

// sendAgentChange tells the TUI the profile changed, and the endpoint too when it
// is not before. The messages are fenced to the generation read here, as
// SetMainEndpoint's are.
//
// The TUI clears the quota gauge on ModelChangedMsg; the new endpoint's follows
// when it has a quota. It is read on a goroutine of its own and queued behind the
// clear (sendQuotaGaugeAsync), so this, which runs on the TUI's update loop, does
// not read the ledger.
func (a *App) sendAgentChange(before string) {
	msgs := []tea.Msg{a.agentChangedMsg()}
	after := a.mainEndpoint()
	changed := after != before
	if changed {
		msgs = append(msgs, a.modelChangedMsg(after), a.onboardingRefreshMsg(after))
	}
	gen := a.currentGen()
	a.sendAsyncSequenceFenced(gen, msgs)
	if changed {
		a.sendQuotaGaugeAsync(gen, after)
	}
}

// restoreAgentChoice sets the profile from the last agent_changed event of the
// session log at path. It returns whether it changed the profile in use, and a
// notice for the transcript when it could not apply the event.
//
// With --agent given, the flag wins: the event is not read, and the flag's choice
// ("none" included) is written to store as a new agent_changed line, so the log's
// last event says what the session now uses. Otherwise a profile named by the
// event is applied only if it still loads from the source the event recorded and
// its quick role has a key (unusableReason); applying it writes nothing, since the
// log already holds the event. If it is unavailable the session runs with no
// profile, including when one was in use before, nothing is written and the
// notice is returned. A last event of "none", a log with no event, and one that
// cannot be read change nothing and give no notice. The caller holds opMu and
// storeMu, so this takes neither.
func (a *App) restoreAgentChoice(path string, store *session.Store) (changed bool, notice string) {
	a.mu.Lock()
	fromFlag := a.profileFromFlag
	a.mu.Unlock()
	if fromFlag {
		if p, ok := a.activeProfile(); ok {
			store.RecordAgentChanged(p.Name, string(p.Source))
		} else {
			store.RecordAgentChanged(agent.NoneName, "")
		}
		return false, ""
	}
	choice, ok, err := session.LoadAgentChoice(path)
	if err != nil {
		a.log.Debug("failed to load session agent choice", "error", err)
		return false, ""
	}
	if !ok || choice.Name == agent.NoneName {
		return false, ""
	}
	a.mu.Lock()
	p, found := findProfile(a.profiles, choice.Name)
	a.mu.Unlock()
	reason := "no such agent"
	if found {
		reason = a.unusableReason(&p, choice.Source)
	}
	if reason != "" {
		a.mu.Lock()
		wasActive := a.profile != nil
		a.profile = nil
		a.mu.Unlock()
		if wasActive {
			a.applyPolicyFor(nil)
		}
		return wasActive, fmt.Sprintf(resumeAgentNotice, fmt.Sprintf("%q", choice.Name), reason)
	}
	a.mu.Lock()
	a.profile = &p
	a.mu.Unlock()
	a.applyPolicyFor(&p)
	return true, ""
}
