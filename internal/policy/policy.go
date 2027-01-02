// Package policy defines the command allowlist, session grants, and approval
// decisions. It stands between a model and the shell, enforcing that every
// write and execution passes a policy decision the user can see.
package policy

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/text/cases"
)

// Grant validation errors.
var (
	ErrGrantsDisabled       = errors.New("session grants are disabled")
	ErrEmptyPrefix          = errors.New("grant prefix cannot be empty")
	ErrBareWildcard         = errors.New("bare wildcard '*' cannot be granted")
	ErrShellGrantForbidden  = errors.New("shells cannot be granted")
	ErrPatchGrantForbidden  = errors.New("patches can never be approved for session")
	ErrCommitGrantForbidden = errors.New("commits can never be approved for session")
	ErrOperationUnspecified = errors.New("operation type cannot be unspecified")
	ErrCompoundGrant        = errors.New("commands with several segments or unmatchable parts cannot be granted")
)

// Operation describes the type of operation for which approval is being sought.
type Operation uint8

const (
	OperationUnspecified Operation = iota // zero value, used as default — must refuse
	OperationCommand
	OperationPatch
	// OperationCommit is a git commit made by the git_commit tool. It is never
	// auto-approved and never granted for a session.
	OperationCommit
)

// Decision is a policy outcome: allow once, allow for this session, ask the user, or deny.
type Decision uint8

const (
	DecisionAllow Decision = iota
	DecisionAskUser
	DecisionDeny
	DecisionSession // Approved for this session; grant should be recorded
)

// allowlistEntry represents a command pattern in the allowlist.
type allowlistEntry struct {
	prefix     []string // the argv prefix to match (e.g., []string{"go", "test"})
	extendable bool     // if true, matches extended argv; if false, matches only exact prefix
}

// Policy holds the command allowlist, session-scoped grants, and configuration.
// Policy is safe for concurrent use. The sync.RWMutex protects two things: the
// grants slice and the deny list. Grants are written by Grant and ClearGrants and
// read by ForCommand and Grants; the deny list is appended to by AddDeny after the
// policy is shared and read by the deny check inside ForCommand (WithDeny sets it
// only while the policy is being built, before it is shared). Everything else is
// set during New() and the With* builders and never written after, so reads
// require no lock: allowSessionScopedGrants, the patch rules and the path check.
// ForPatch and CanApproveForSession do not access the mutex.
type Policy struct {
	mu sync.RWMutex
	// allowlist holds the command patterns that pre-approve a command: the built-in
	// ones and the extra entries given to New, or nothing for NewWithoutAllowlist.
	allowlist []allowlistEntry
	// allowSessionScopedGrants controls whether Grant() is enabled (config: allow_session_scoped_grants).
	// Set during New() and never written after; no lock needed for reads.
	allowSessionScopedGrants bool
	// requireApprovalForPatches, when true, makes ForPatch ask for every patch
	// whatever the patch level is. An agent profile with a stricter preset sets
	// it; the config alone never does, because the level (patch.go) is how the
	// config says how often patches ask.
	// Set during New() and never written after; no lock needed for reads.
	requireApprovalForPatches bool
	// patch holds the lists and the line cap ForPatch reads. Set by
	// WithPatchRules before the policy is shared; never written after.
	patch patchRules
	// patchLevel is the level ForPatch uses. It is atomic so SetPatchLevel can
	// change it while the policy is in use.
	patchLevel AtomicPatchLevel
	// requireApprovalForCommands controls whether non-allowlist commands ask the user.
	// Set during New() and never written after; no lock needed for reads.
	requireApprovalForCommands bool
	// grants records session-scoped command prefixes approved by the user.
	// Protected by mu.
	grants [][]string
	// deny holds the `[policy] deny` entries. ForCommand checks them first.
	// WithDeny sets it before the policy is shared; AddDeny only appends to it
	// afterwards. Protected by mu: denied reads it under the read lock.
	deny []DenyEntry
	// pathCheck is the injected path check for words an allow wildcard covers
	// (see PathCheck). Set by WithPathCheck before the policy is shared; never
	// written after. Nil means path-like words are never matched by a wildcard.
	pathCheck PathCheck
}

// WithDeny sets the deny entries and returns p. Deny entries refuse a command
// whether or not command approval is required, before any allow entry, session
// grant or shell check (see ForCommand). Call it while building the policy,
// before it is shared: it is not safe to call while other goroutines use p.
func (p *Policy) WithDeny(entries ...DenyEntry) *Policy {
	p.deny = append([]DenyEntry(nil), entries...)
	return p
}

// AddDeny appends entries to the deny list. It is the only way a deny entry
// arrives after the policy is shared (a session_start hook's `deny`, m85-d5), and
// it can only tighten: nothing removes an entry, and WithDeny, which replaces the
// list, is for building a policy before it is shared. It takes the policy's lock,
// so it is safe to call while other goroutines decide commands, and it copies
// entries, so the caller may reuse its slice. With no entries it does nothing.
func (p *Policy) AddDeny(entries ...DenyEntry) {
	if len(entries) == 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deny = append(p.deny, entries...)
}

// WithPathCheck sets the path check for allow wildcards and returns p. Call it
// while building the policy, before it is shared. See PathCheck.
func (p *Policy) WithPathCheck(check PathCheck) *Policy {
	p.pathCheck = check
	return p
}

// New creates a Policy with the built-in allowlist, the three policy settings
// sourced from configuration, and any extra allow entries. Extra entries come
// from ParseAllow and are added after the built-in ones; they never replace
// them. The allowlist is fixed from here on.
//
// requireApprovalForPatches true makes every patch ask, whatever the patch
// level; false leaves it to the level, which is ask until WithPatchRules gives
// another (so false no longer allows every patch, as it did before amendment
// 119).
func New(allowSessionScopedGrants, requireApprovalForPatches, requireApprovalForCommands bool, extra ...AllowEntry) *Policy {
	allowlist := []allowlistEntry{
		{prefix: []string{"go", "build"}, extendable: false},
		{prefix: []string{"go", "test"}, extendable: false},
		{prefix: []string{"git", "log"}, extendable: false},
		{prefix: []string{"ls"}, extendable: false},
	}
	for _, e := range extra {
		allowlist = append(allowlist, allowlistEntry(e))
	}
	return newPolicy(allowlist, allowSessionScopedGrants, requireApprovalForPatches, requireApprovalForCommands)
}

// NewWithoutAllowlist creates a Policy whose allowlist is empty: it holds
// neither the entries New always adds nor any extra ones. With command approval
// required, a command is then allowed only by a session grant (when grants are
// enabled), and every other command asks. It exists for a caller that must
// withhold the allowlist altogether, which New cannot do. The allowlist is
// fixed from here on.
func NewWithoutAllowlist(allowSessionScopedGrants, requireApprovalForPatches, requireApprovalForCommands bool) *Policy {
	return newPolicy(nil, allowSessionScopedGrants, requireApprovalForPatches, requireApprovalForCommands)
}

// newPolicy builds a Policy over allowlist and the three settings. New and
// NewWithoutAllowlist differ only in the allowlist they pass.
func newPolicy(allowlist []allowlistEntry, allowSessionScopedGrants, requireApprovalForPatches, requireApprovalForCommands bool) *Policy {
	return &Policy{
		allowlist:                  allowlist,
		allowSessionScopedGrants:   allowSessionScopedGrants,
		requireApprovalForPatches:  requireApprovalForPatches,
		requireApprovalForCommands: requireApprovalForCommands,
		grants:                     make([][]string, 0),
	}
}

// ForCommand decides whether a command is allowed, requires user approval, or
// is denied. It returns the decision and a human-readable reason.
//
// Deny entries are checked first, before everything below, whether or not
// command approval is required: a command with a segment that matches a deny
// entry is refused whole with DecisionDeny, and the reason names the entry. An
// argv that cannot be split is scanned as Policy.denied says.
//
// A shell as argv[0], or as the element right after any separator element
// (see leadsShell), always asks, whatever the settings and whether or not the
// argv can be split. That check walks argv itself and does not depend on
// splitArgv. Past it, when command approval is not required, anything else is
// allowed, including a command splitArgv calls unmatchable. Otherwise an
// unmatchable command asks, and a matchable one is allowed only when every
// segment is matched by an allowlist entry or a session grant.
func (p *Policy) ForCommand(argv []string) (Decision, string) {
	return p.ForCommandIn("", argv)
}

// ForCommandIn is ForCommand for a command that runs in cwd, a folder relative
// to the workspace root ("" or "." is the root). The allow-wildcard path check
// reads each relative word it covers against cwd (see PathCheck), because a
// program normally finds a relative word from where it runs, not from the root.
// Known limit: a program that changes folder from its own arguments (`make -C
// sub`, `git -C sub`, `tar -C sub` and the like) is not followed; the words after
// such a flag are still read against cwd, not the folder the program moves to.
// The deny check, the shell check and the grants do not depend on cwd.
func (p *Policy) ForCommandIn(cwd string, argv []string) (Decision, string) {
	if entry, hit := p.denied(argv); hit {
		return DecisionDeny, fmt.Sprintf("matches deny entry %q", entry.String())
	}

	// A shell leading argv or any segment always asks, before any split.
	if leadsShell(argv) {
		return DecisionAskUser, "shell commands require approval"
	}

	segments, unmatchable := splitArgv(argv)
	if unmatchable {
		if !p.requireApprovalForCommands {
			return DecisionAllow, "command approval not required"
		}
		return DecisionAskUser, "command has an operator or construct that cannot be matched per segment"
	}

	// If command approval is disabled, allow everything else.
	if !p.requireApprovalForCommands {
		return DecisionAllow, "command approval not required"
	}

	// The allowlist is fixed after New, so matching it needs no lock; the path
	// check it runs can touch the disk and must not sit inside p.mu. Only the
	// grants, which Grant and ClearGrants change, are read under the lock.
	usedGrant := false
	for _, seg := range segments {
		if p.matchesAllowlist(cwd, seg) {
			continue
		}
		if p.matchesGrant(seg) {
			usedGrant = true
			continue
		}
		return DecisionAskUser, "not in allowlist or grants"
	}
	if usedGrant {
		return DecisionAllow, "matched session grant"
	}
	return DecisionAllow, "matched allowlist"
}

// matchesAllowlist reports whether one segment matches any allowlist entry, by
// glob and with the path check (see matchesAllowEntry). It reads only the
// allowlist, which never changes after New, so it needs no lock.
func (p *Policy) matchesAllowlist(cwd string, seg []string) bool {
	for _, entry := range p.allowlist {
		if p.matchesAllowEntry(cwd, entry, seg) {
			return true
		}
	}
	return false
}

// matchesGrant reports whether one segment matches a session grant. A grant is
// a literal argv prefix: it is matched with matchesLiteral, never as a glob, so a
// `*`, `?` or `[` in a granted command is an ordinary character, and no path
// check applies. It takes p.mu for reading itself, for the length of the match
// only; the caller must not hold p.mu.
func (p *Policy) matchesGrant(seg []string) bool {
	if !p.allowSessionScopedGrants {
		return false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, grant := range p.grants {
		if matchesLiteral(grant, true, seg) { // grants always extend
			return true
		}
	}
	return false
}

// CanApproveForSession returns whether an operation type may be approved for the
// current session. Commands may be approved for session if session grants are enabled.
// Patches, commits and unspecified operations can never be approved for session,
// enforcing the ground rule that apply_patch never offers session approval
// (principle #1), that every git_commit asks, and that unset Operation defaults
// to denial, not permission. Callers must check
// this before offering a session approval option in the UI.
func (p *Policy) CanApproveForSession(op Operation) bool {
	switch op {
	case OperationCommand:
		return p.allowSessionScopedGrants
	case OperationPatch:
		return false // patches can never be approved for session
	case OperationCommit:
		return false // every commit asks
	case OperationUnspecified:
		return false // zero value must refuse
	default:
		return false
	}
}

// validateGrant checks whether an argv would be accepted by Grant. It returns
// nil if all checks pass, or an error describing the first validation failure.
// This function enforces the validation rules that both CanGrant and Grant
// must apply, so the logic is defined in exactly one place.
func (p *Policy) validateGrant(op Operation, argv []string) error {
	// Refuse unspecified operations
	if op == OperationUnspecified {
		return ErrOperationUnspecified
	}

	// Refuse patches at the enforcement point (ground rule 3)
	if op == OperationPatch {
		return ErrPatchGrantForbidden
	}

	// Refuse commits by name, as patches are refused: never by falling through.
	if op == OperationCommit {
		return ErrCommitGrantForbidden
	}

	// Only commands may be granted
	if op != OperationCommand {
		return ErrOperationUnspecified
	}

	// Grants must be enabled
	if !p.allowSessionScopedGrants {
		return ErrGrantsDisabled
	}

	// Refuse empty argv
	if len(argv) == 0 {
		return ErrEmptyPrefix
	}

	// Refuse bare wildcard
	if len(argv) == 1 && argv[0] == "*" {
		return ErrBareWildcard
	}

	// Refuse a shell as argv[0]; checked before the compound check so a shell
	// with a compound argv reports ErrShellGrantForbidden.
	if isShell(argv) {
		return ErrShellGrantForbidden
	}

	// Refuse compound or unmatchable argv: a grant is one command prefix.
	if segments, unmatchable := splitArgv(argv); unmatchable || len(segments) > 1 {
		return ErrCompoundGrant
	}

	return nil
}

// CanGrant checks whether an argv would be accepted by Grant, without actually
// recording it. It returns true only if Grant would succeed (return nil). This
// allows callers to ask policy whether a session grant is possible for a specific
// command before offering the approval option.
func (p *Policy) CanGrant(op Operation, argv []string) bool {
	return p.validateGrant(op, argv) == nil
}

// Grant records a session-scoped grant for a command prefix. It returns an
// error for anything validateGrant refuses; CanGrant reports the same verdict
// as a bool. argv is copied to prevent the caller from mutating a granted
// prefix after the fact. This function enforces the ground rule that patches
// can never be approved for session — it refuses patch-originated grants at
// the enforcement point, not in the caller.
func (p *Policy) Grant(op Operation, argv []string) error {
	if err := p.validateGrant(op, argv); err != nil {
		return err
	}

	// Copy argv to prevent caller mutation
	grantCopy := make([]string, len(argv))
	copy(grantCopy, argv)

	// Record the grant
	p.mu.Lock()
	defer p.mu.Unlock()
	p.grants = append(p.grants, grantCopy)
	return nil
}

// Grants returns the list of active session-scoped grants as formatted strings.
func (p *Policy) Grants() []string {
	p.mu.RLock()
	defer p.mu.RUnlock()

	result := make([]string, len(p.grants))
	for i, grant := range p.grants {
		result[i] = strings.Join(grant, " ")
	}
	return result
}

// ClearGrants removes all active session-scoped grants.
func (p *Policy) ClearGrants() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.grants = make([][]string, 0)
}

// shellNames is the always-ask set: the base names, each in the form shellKey
// returns, that isShell treats as a shell, or as a runner that starts the
// command named in its own arguments (and so can start a shell). It is a named
// set, not a test of what a program does. Add a name here to widen what isShell
// catches; TestShellNamesAreFoldedASCII requires every name to be lower-case
// ASCII letters, digits and hyphens, and already folded.
//
// The g-prefixed names are the GNU coreutils and findutils builds Homebrew
// installs beside the BSD tools on macOS (gtimeout, gxargs and so on).
var shellNames = map[string]bool{
	// Shells.
	"sh": true, "bash": true, "rbash": true, "zsh": true, "rzsh": true,
	"dash": true, "ash": true, "ksh": true, "mksh": true, "pdksh": true,
	"oksh": true, "loksh": true, "yash": true, "posh": true, "hush": true,
	"fish": true, "csh": true, "tcsh": true, "elvish": true, "nu": true,
	"pwsh": true, "powershell": true, "xonsh": true, "osh": true, "ysh": true,
	// Multi-call binaries whose first argument can be a shell.
	"busybox": true, "toybox": true,
	// Runners: each runs the command given in its arguments.
	"env": true, "genv": true, "xargs": true, "gxargs": true,
	"nohup": true, "gnohup": true, "timeout": true, "gtimeout": true,
	"nice": true, "gnice": true, "stdbuf": true, "gstdbuf": true,
	"chroot": true, "gchroot": true, "time": true, "gtime": true,
	"exec": true, "command": true, "setsid": true, "setpriv": true,
	"sudo": true, "doas": true, "su": true, "runuser": true, "pkexec": true,
	"unshare": true, "nsenter": true, "ionice": true, "taskset": true,
	"chrt": true, "flock": true, "watch": true, "script": true,
	"arch": true, "caffeinate": true, "sandbox-exec": true,
	"xcrun": true, "parallel": true, "strace": true, "expect": true,
	// Terminal multiplexers start a shell, or the command in their arguments,
	// in a new window.
	"tmux": true, "screen": true,
	// ssh runs the command in its arguments on another host, through that
	// host's shell.
	"ssh": true,
}

// shellKey returns name in the form isShell compares: name after full Unicode
// case folding (golang.org/x/text/cases Fold). Folding is applied whatever the
// filesystem, so on a case-sensitive one it can only make more names ask.
//
// Full folding rather than ASCII or strings.ToLower, because a case-insensitive
// filesystem resolves names by full folding. Probed on APFS on 2026-11-27:
// in a scratch folder holding files named fish, stdbuf, bash and ksh, the names
// "ﬁsh" (U+FB01, fi ligature), "ﬆdbuf" (U+FB06, st ligature), "baſh"
// (U+017F, long s) and "Ksh" (U+212A, Kelvin sign) each had the same inode as
// the ASCII name; and /bin/baſh, /bin/Ksh and /usr/bin/ﬆdbuf each ran bash,
// ksh and stdbuf. Each of the four folds to its name in shellNames.
// strings.ToLower folds only the Kelvin sign of the four.
//
// No Unicode normalisation is applied. Every name in shellNames is lower-case
// ASCII letters, digits and hyphens, and already folded
// (TestShellNamesAreFoldedASCII pins both). The code points whose canonical
// decomposition is ASCII are U+212A (to K), U+037E (to ;) and U+1FEF (to `),
// checked over every code point with golang.org/x/text/unicode/norm: the first
// folds to k already, and no name contains ; or `.
func shellKey(name string) string {
	return cases.Fold().String(name)
}

// isShell reports whether the first argv element names a shell or a runner (see
// shellNames). The element may be a bare name or a path; only its base name
// counts, compared by shellKey.
//
// shellNames is a named set, so isShell does NOT catch a shell or runner it
// does not name: a renamed or symlinked copy (cp /bin/bash ./mytool), a shell
// or runner missing from the set, or an interpreter or tool that can run code
// or other commands (python, perl, make, find -exec) -- those reach the
// allowlist or approval like any other command.
func isShell(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	return shellNames[shellKey(filepath.Base(argv[0]))]
}
