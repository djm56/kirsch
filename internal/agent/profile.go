package agent

import (
	"fmt"
	"sort"
	"strings"

	"github.com/djm56/kirsch/internal/command"
)

// ProfileSource says where a profile came from.
type ProfileSource string

// The sources, in precedence order: an earlier one beats a later one.
const (
	// SourceBuiltIn is a profile compiled into Kirsch.
	SourceBuiltIn ProfileSource = "built-in"
	// SourceGlobal is a profile from the user's own agents directory.
	SourceGlobal ProfileSource = "global"
	// SourceProject is a profile from the workspace's .kirsch/agents. It is
	// repository content, so its text is held to the ASCII rule.
	SourceProject ProfileSource = "project"
)

// The policy presets a profile may name.
const (
	// PolicyDefault changes nothing.
	PolicyDefault = "default"
	// PolicyCareful turns the approval requirements on and the session grants
	// and the whole command allowlist off, the entries policy.New always adds as
	// well as those the config adds, so every command asks.
	PolicyCareful = "careful"
	// PolicyReadOnly does what PolicyCareful does and also offers the profile only
	// the tools of readOnlyAllowed: any other tool, one added later included, is
	// withheld.
	PolicyReadOnly = "read-only"
)

// The roles a profile may name. An empty role means the profile names none.
const (
	// RoleMain is the session's main model role.
	RoleMain = "main"
	// RoleQuick is the quick model role.
	RoleQuick = "quick"
)

// NoneName is the name that stands for no profile at all, so no profile may
// carry it.
const NoneName = "none"

// ReviewName is the name of the built-in read-only profile.
const ReviewName = "review"

// readOnlyAllowed lists the only tools the read-only policy leaves a profile: the
// five tools of the built-in review profile. The names are written out because
// this package may not import the tool package; the caller passes the registry's
// real names in. Any tool not named here, one added later included, is withheld
// from a read-only profile until someone adds it (m8-d9, Q27).
var readOnlyAllowed = []string{"read_file", "list_files", "search_code", "git_status", "git_diff"}

// asciiAdvice ends every refusal of a non-ASCII rune in project profile text. It
// is the agent counterpart of the commands advice, which would send the operator
// to a folder profiles are not read from.
const asciiAdvice = "project agent profiles must be ASCII; put it in your global agents folder to use other characters"

// profileKeys are the frontmatter keys a profile file may carry, in the order
// a refusal lists them.
var profileKeys = []string{"description", "role", "tools", "policy"}

// Profile is one named preset: a model role, a tool list, a policy preset and a
// prompt overlay. It holds names and strings only; the caller applies them.
type Profile struct {
	// Name is the file name without ".md", lower-cased, or the built-in's name.
	Name string
	// Description is the frontmatter description, or empty.
	Description string
	// Source is where the profile came from.
	Source ProfileSource
	// Role is "", RoleMain or RoleQuick. Empty means the profile names no role.
	Role string
	// Tools lists the tool names the profile keeps. nil means the profile names no
	// tools list, so it keeps every tool its Policy does not remove.
	Tools []string
	// Policy is PolicyDefault, PolicyCareful or PolicyReadOnly.
	Policy string
	// Overlay is the text appended to the system prompt, after its heading.
	Overlay string
}

// PolicyFlags are the four policy switches a profile may tighten. This package
// may not import the config package, so the caller copies its own values in
// and out.
type PolicyFlags struct {
	// RequirePatchApproval is true when every patch must be approved, whatever the
	// patch level. The config leaves it false and the patch level decides how often
	// a patch asks (amendment 119); a stricter preset sets it true.
	RequirePatchApproval bool
	// RequireCommandApproval is true when a command must be approved.
	RequireCommandApproval bool
	// AllowSessionGrants is true when an approval may be remembered for the
	// session.
	AllowSessionGrants bool
	// UseAllowlist is true when the command allowlist, the built-in entries and
	// the config's, may pre-approve a command. When false no command is
	// pre-approved.
	UseAllowlist bool
}

// Tighten returns in with p's policy preset applied. It only ever tightens: the
// default preset returns in unchanged, and the careful and read-only presets
// set both Require flags true and both Allow and Use flags false, whatever in
// held. A policy it does not know is treated as the default.
func (p Profile) Tighten(in PolicyFlags) PolicyFlags {
	switch p.Policy {
	case PolicyCareful, PolicyReadOnly:
		return PolicyFlags{
			RequirePatchApproval:   true,
			RequireCommandApproval: true,
			AllowSessionGrants:     false,
			UseAllowlist:           false,
		}
	}
	return in
}

// readOnlyAllows reports whether the read-only policy leaves tool to a profile.
// It is an allowlist: true only for the five read tools of readOnlyAllowed.
func readOnlyAllows(tool string) bool {
	for _, t := range readOnlyAllowed {
		if t == tool {
			return true
		}
	}
	return false
}

// Allows reports whether the profile offers the tool called name: it is in
// Tools (or Tools is nil) and, under the read-only policy, it is one of the five
// read tools readOnlyAllows names, so a tool the policy does not name is
// withheld. It does not consult any registry, so a name the registry does not
// hold is judged on the profile alone.
func (p Profile) Allows(name string) bool {
	if p.Policy == PolicyReadOnly && !readOnlyAllows(name) {
		return false
	}
	if p.Tools == nil {
		return true
	}
	for _, t := range p.Tools {
		if t == name {
			return true
		}
	}
	return false
}

// AllowedTools returns the names in registry that the profile offers, in the
// registry's order. It can only remove names: nothing outside registry is ever
// returned.
func (p Profile) AllowedTools(registry []string) []string {
	out := make([]string, 0, len(registry))
	for _, name := range registry {
		if p.Allows(name) {
			out = append(out, name)
		}
	}
	return out
}

// RefusalText is the tool error for a call to a tool the profile does not offer:
// "<tool> is not available in agent <name> (<reason>)". The reason is
// "read-only" when the read-only policy removed the tool and "not in its tools
// list" otherwise.
//
// tool is written into the text as it is, unquoted and unchecked, and the text
// reaches the transcript and the model. tool must therefore be a name from the
// tool registry. The one caller, App's tool executor (internal/app), calls it
// only after finding the name in the registry; a name the registry does not hold
// takes the agent loop's unknown-tool path instead, which quotes it with %q.
func (p Profile) RefusalText(tool string) string {
	reason := "not in its tools list"
	if p.Policy == PolicyReadOnly && !readOnlyAllows(tool) {
		reason = "read-only"
	}
	return fmt.Sprintf("%s is not available in agent %s (%s)", tool, p.Name, reason)
}

// PromptSection returns the text to append to the system prompt for the
// profile: the heading line "## Agent profile: <name>", a blank line, then the
// overlay.
func (p Profile) PromptSection() string {
	return "## Agent profile: " + p.Name + "\n\n" + p.Overlay
}

// reviewOverlay is the fixed text of the built-in review profile.
const reviewOverlay = "You are running in the review agent. You can read and search the project, " +
	"and you can see the git status and the git diff. You cannot change files and " +
	"you cannot run commands. When you are asked to change something, say that you " +
	"cannot change files in this agent, and describe the change instead: which file, " +
	"what to edit and why. Report the problems you find in the code as it is, with " +
	"the file and line of each."

// Builtin returns the profiles compiled into Kirsch. Each call returns fresh
// values, so changing the tool list of one call's result does not change the
// next call's.
func Builtin() []Profile {
	return []Profile{{
		Name:        ReviewName,
		Description: "Read-only review: reads and searches, never changes files",
		Source:      SourceBuiltIn,
		Role:        RoleQuick,
		Tools:       []string{"read_file", "list_files", "search_code", "git_status", "git_diff"},
		Policy:      PolicyReadOnly,
		Overlay:     reviewOverlay,
	}}
}

// LoadProfiles returns the built-in profiles plus those in the global and
// project agents directories, sorted by name, and the warnings for what it
// skipped: at most command.MaxWarnings of them, then one line saying how many
// more there were. toolNames are the registry's tool names; a profile's tools
// must all be among them.
//
// The directories are read by command.ReadDir, so the file-name rule, the
// symlink rule, the size and file-count caps and the UTF-8 rule are those of the
// slash commands. Precedence is built-in, then global, then project: a file whose
// name is already taken by an earlier source, or by an earlier file of the same
// directory, is skipped with a warning that names the file and what holds the
// name. The name "none" is refused.
//
// A file is refused, with one warning that names the file, when its frontmatter
// is not closed, has a line that is not "key: value", has a key other than the
// profile keys, repeats a key, or gives a bad value: a role other than main or
// quick, a policy other than the three presets, a tools list that is empty, has
// an empty or repeated name, or names a tool not in toolNames. Where the refusal
// is about a frontmatter line the warning names that line. The refusals of a
// repeated key, a bad value and a bad tools list also name the key, and the
// refusal of an unknown key names it only when it is printable ASCII. A refusal
// of the body names a line and no key; the refusals of unclosed frontmatter and
// of the overlay size name neither. A key that is one of the profile keys has
// been validated, so a warning quotes it with %q. An unknown key and a tool name
// come from the file unchecked and are quoted only when command.QuoteIfPrintable
// accepts them; a tool name is reached only after its frontmatter value has
// passed the text rule below. Every frontmatter value and the body are checked
// with command.FirstNonASCIIAdvised in a project file, whose refusal of a rune
// ends in advice naming the global agents folder, and command.FirstUndisplayable
// in a
// global one. The overlay is the body with each tab drawn as spaces, the spaces
// at the end of each line removed and the newlines at both ends trimmed, and it
// may not be longer than command.MaxFileBytes once drawn.
func LoadProfiles(globalDir, projectDir, workspaceRoot string, toolNames []string) ([]Profile, []string) {
	return loadProfiles(globalDir, toolNames, func(s command.DirSpec) ([]command.File, []string) {
		s.Root = workspaceRoot
		return command.ReadDir(s)
	}, projectDir)
}

// LoadProfilesFiles is LoadProfiles for a project whose files were read, and
// trusted, by the caller: the built-ins and the global directory are loaded as
// LoadProfiles loads them, and the project profiles come from project's bytes,
// which are never read again (command.ReadFiles). A nil project means no project
// profile is loaded, and a built-in or global name keeps its meaning. The rules,
// precedence and warnings are LoadProfiles'.
func LoadProfilesFiles(globalDir string, project *command.DirFiles, toolNames []string) ([]Profile, []string) {
	if project == nil {
		return loadProfiles(globalDir, toolNames, nil, "")
	}
	return loadProfiles(globalDir, toolNames, func(s command.DirSpec) ([]command.File, []string) {
		return command.ReadFiles(s, project.Files)
	}, project.Dir)
}

// loadProfiles is the body of LoadProfiles and LoadProfilesFiles. readProject
// reads the project directory projectDir; nil means there is no project source.
func loadProfiles(globalDir string, toolNames []string, readProject func(command.DirSpec) ([]command.File, []string), projectDir string) ([]Profile, []string) {
	known := map[string]bool{}
	for _, n := range toolNames {
		known[n] = true
	}
	taken := map[string]string{}
	var profiles []Profile
	for _, b := range Builtin() {
		taken[b.Name] = "built-in agent " + b.Name
		profiles = append(profiles, b)
	}
	var warnings []string
	for _, d := range []struct {
		dir  string
		src  ProfileSource
		read func(command.DirSpec) ([]command.File, []string)
	}{
		{globalDir, SourceGlobal, command.ReadDir},
		{projectDir, SourceProject, readProject},
	} {
		if d.read == nil {
			continue
		}
		label := string(d.src)
		_, warns := d.read(command.DirSpec{
			Dir:     d.dir,
			Noun:    "agent",
			Label:   label,
			Project: d.src == SourceProject,
			Claim: func(name string) string {
				if name == NoneName {
					return fmt.Sprintf("the name %q stands for no profile and is reserved", NoneName)
				}
				if holder, dup := taken[name]; dup {
					return fmt.Sprintf("agent %s is already taken by %s", name, holder)
				}
				return ""
			},
			Accept: func(f command.File) (string, []string) {
				p, refuse := buildProfile(f, d.src, known)
				if refuse != "" {
					return refuse, nil
				}
				taken[p.Name] = fmt.Sprintf("%s agent file %q", label, f.Path)
				profiles = append(profiles, p)
				return "", nil
			},
		})
		warnings = append(warnings, warns...)
	}
	sort.Slice(profiles, func(i, j int) bool { return profiles[i].Name < profiles[j].Name })
	if extra := len(warnings) - command.MaxWarnings; extra > 0 {
		warnings = append(warnings[:command.MaxWarnings], fmt.Sprintf("%d more agent warnings not shown", extra))
	}
	return profiles, warnings
}

// buildProfile turns f into a Profile, or returns the reason the file is
// refused. src decides which text rule applies.
func buildProfile(f command.File, src ProfileSource, known map[string]bool) (Profile, string) {
	if f.Unclosed {
		return Profile{}, "frontmatter is not closed with ---"
	}
	p := Profile{Name: f.Name, Source: src, Policy: PolicyDefault}
	seen := map[string]bool{}
	for _, pair := range f.Pairs {
		if !pair.Colon {
			return Profile{}, fmt.Sprintf("line %d is not a key: value line", pair.Line)
		}
		if !isProfileKey(pair.Key) {
			named := ""
			if q := command.QuoteIfPrintable(pair.Key); q != "" {
				named = " (key " + q + ")"
			}
			return Profile{}, fmt.Sprintf("line %d has a key that is not read%s; the keys are %s", pair.Line, named, strings.Join(profileKeys, ", "))
		}
		if seen[pair.Key] {
			return Profile{}, fmt.Sprintf("line %d repeats the key %q", pair.Line, pair.Key)
		}
		seen[pair.Key] = true
		if why := checkValueText(src, pair.Value); why != "" {
			return Profile{}, fmt.Sprintf("line %d (key %q) has %s", pair.Line, pair.Key, why)
		}
		switch pair.Key {
		case "description":
			p.Description = pair.Value
		case "role":
			if pair.Value != RoleMain && pair.Value != RoleQuick {
				return Profile{}, fmt.Sprintf("line %d (key %q): the role must be %s or %s", pair.Line, pair.Key, RoleMain, RoleQuick)
			}
			p.Role = pair.Value
		case "policy":
			if pair.Value != PolicyDefault && pair.Value != PolicyCareful && pair.Value != PolicyReadOnly {
				return Profile{}, fmt.Sprintf("line %d (key %q): the policy must be %s, %s or %s", pair.Line, pair.Key, PolicyDefault, PolicyCareful, PolicyReadOnly)
			}
			p.Policy = pair.Value
		case "tools":
			tools, why := parseTools(pair.Value, known)
			if why != "" {
				return Profile{}, fmt.Sprintf("line %d (key %q): %s", pair.Line, pair.Key, why)
			}
			p.Tools = tools
		}
	}
	if src == SourceProject {
		if line, why := command.FirstNonASCIIAdvised(f.Body, asciiAdvice); line != 0 {
			return Profile{}, fmt.Sprintf("line %d has %s", f.FileLine(line), why)
		}
	} else if line, why := command.FirstUndisplayable(f.Body); line != 0 {
		return Profile{}, fmt.Sprintf("line %d has %s, which an agent may not hold", f.FileLine(line), why)
	}
	overlay := strings.Trim(command.SpacesAsDrawn(f.Body), "\n")
	if len(overlay) > command.MaxFileBytes {
		return Profile{}, fmt.Sprintf("the overlay is longer than %d bytes once tabs are drawn as spaces", command.MaxFileBytes)
	}
	p.Overlay = overlay
	return p, ""
}

// isProfileKey reports whether key is one of profileKeys.
func isProfileKey(key string) bool {
	for _, k := range profileKeys {
		if k == key {
			return true
		}
	}
	return false
}

// checkValueText applies src's text rule to one frontmatter value and returns
// the reason it fails, or "". A project value is checked with
// command.FirstNonASCIIAdvised and a global one with
// command.FirstUndisplayable. The value is one line, so the reason's line is
// dropped: the caller names the file line.
func checkValueText(src ProfileSource, v string) string {
	rule := command.FirstUndisplayable
	if src == SourceProject {
		rule = func(v string) (int, string) { return command.FirstNonASCIIAdvised(v, asciiAdvice) }
	}
	if line, why := rule(v); line != 0 {
		return why
	}
	return ""
}

// parseTools splits a comma-separated tools value into names. It returns the
// reason when the list is empty, has an empty or repeated name, or names a tool
// that is not in known.
func parseTools(v string, known map[string]bool) ([]string, string) {
	if strings.TrimSpace(v) == "" {
		return nil, "the tools list must not be empty"
	}
	var out []string
	seen := map[string]bool{}
	for _, raw := range strings.Split(v, ",") {
		name := strings.TrimSpace(raw)
		switch {
		case name == "":
			return nil, "the tools list has an empty name"
		case seen[name]:
			if q := command.QuoteIfPrintable(name); q != "" {
				return nil, "the tools list repeats " + q
			}
			return nil, "the tools list repeats a name"
		case !known[name]:
			if q := command.QuoteIfPrintable(name); q != "" {
				return nil, "the tools list names " + q + ", which is not a tool"
			}
			return nil, "the tools list names something that is not a tool"
		}
		seen[name] = true
		out = append(out, name)
	}
	return out, ""
}
