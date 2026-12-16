package app

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/patch"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/tool"
	"github.com/djm56/kirsch/internal/tui"
)

// This file holds the App's side of patch approval levels (plan amendment 119):
// the level the session runs at, the one reader that turns a parsed patch into a
// policy decision, and the /patches command's route. internal/policy decides;
// everything that reads a patch, the workspace or the process state is here.

// ErrPatchLevelBusy is returned by SetPatchLevel while a turn, a compaction or
// another session operation that holds opMu is running.
var ErrPatchLevelBusy = errors.New("cannot change the patch level while a turn or session operation is running")

// ErrPatchLevelStrict is wrapped by the error SetPatchLevel returns while an agent
// profile with a stricter preset is in use.
var ErrPatchLevelStrict = errors.New("the patch level cannot be changed under a stricter agent profile")

// autoApprovalNote is added to a successful apply_patch result that a level
// approved without a card: it is what makes the auto-approval visible on the tool
// card and in the session log (the tool.completed content). The argument is the
// level's name.
const autoApprovalNote = " (auto-approved by patch level %s)"

// configuredPatchLevel is the level the config resolves to: PatchApproval after
// the layers, and ask for an empty or unknown value (a hand-built Config).
func (a *App) configuredPatchLevel() policy.PatchLevel {
	l, _ := policy.ParsePatchLevel(a.cfg.Policy.PatchApproval)
	return l
}

// patchRules is the policy's patch settings: the session's level and the lists
// and cap from the config.
func (a *App) patchRules() policy.PatchRules {
	return policy.PatchRules{
		Level:        policy.PatchLevel(a.patchLevel.Load()),
		AutoPaths:    a.cfg.Policy.PatchAutoPaths,
		AskPaths:     a.cfg.Policy.PatchAskPaths,
		AutoMaxLines: a.cfg.Policy.PatchAutoMaxLines,
	}
}

// resetPatchLevel puts the session level back to the configured one and updates
// the policy in use. A new session starts here; so does a resumed one, since the
// level is held in memory only and never written to the session file.
//
// It returns true when the level was not already the configured one, so a caller
// that tells the TUI sends nothing for the common case of no change.
func (a *App) resetPatchLevel() bool {
	l := a.configuredPatchLevel()
	changed := policy.PatchLevel(a.patchLevel.Load()) != l
	a.patchLevel.Store(uint32(l))
	a.policy().SetPatchLevel(l)
	return changed
}

// PatchLevelInfo is what /patches shows: the level the session is set to, the
// level the config resolved to, the level in force for the next patch, and why
// that differs from the session's when it does.
type PatchLevelInfo struct {
	// Session is the session's level.
	Session string
	// Configured is the level the layers and the agent preset resolve to at start.
	Configured string
	// Effective is the level a patch is decided at now: ask while another Kirsch
	// holds the workspace lock or a stricter agent profile is in use, else Session.
	Effective string
	// Reason says why Effective is not Session, or is empty when it is.
	Reason string
}

// PatchLevelInfo returns the facts /patches and the status bar show.
func (a *App) PatchLevelInfo() PatchLevelInfo {
	session := policy.PatchLevel(a.patchLevel.Load())
	eff, reason := a.effectivePatchLevel()
	return PatchLevelInfo{
		Session:    session.String(),
		Configured: a.configuredPatchLevel().String(),
		Effective:  eff.String(),
		Reason:     reason,
	}
}

// effectivePatchLevel is the level a patch is decided at now, and the reason when
// it is ask though the session's level is higher. Another instance holding the
// workspace lock (the single-instance guard, §7) and a stricter agent profile each
// force ask.
func (a *App) effectivePatchLevel() (policy.PatchLevel, string) {
	session := policy.PatchLevel(a.patchLevel.Load())
	if session == policy.PatchAsk {
		return policy.PatchAsk, ""
	}
	if a.concurrentInstance {
		return policy.PatchAsk, "another Kirsch is running here, so every patch asks"
	}
	if p, ok := a.activeProfile(); ok && strictPolicy(&p) {
		return policy.PatchAsk, fmt.Sprintf("agent %s asks for every patch", p.Name)
	}
	return session, ""
}

// SetPatchLevel sets the patch level for the rest of this session, as /patches
// does. name is one of ask, edits, files or all. It never writes the config, and
// it can set a level above the configured one: typing /patches is the approval.
// A new session (/new) goes back to the configured level, and so does a resumed
// one.
//
// It returns ErrPatchLevelBusy while a turn, a compaction or another session
// operation is running (the rule of /model and /agent), an error wrapping
// ErrPatchLevelStrict while a stricter agent profile is in use, and an error that
// lists the four names for any other value. With another Kirsch running the level
// is accepted and recorded but every patch still asks, and PatchLevelInfo says so.
//
// On success the TUI is sent a PatchLevelChangedMsg for the status bar.
func (a *App) SetPatchLevel(name string) error {
	l, ok := policy.ParsePatchLevel(name)
	if !ok {
		return fmt.Errorf("unknown patch level %q; the levels are ask, edits, files and all", name)
	}
	if !a.opMu.TryLock() {
		return ErrPatchLevelBusy
	}
	defer a.opMu.Unlock()
	a.mu.Lock()
	busy := a.compacting || a.turnsLive > 0
	a.mu.Unlock()
	if busy {
		return ErrPatchLevelBusy
	}
	if p, ok := a.activeProfile(); ok && strictPolicy(&p) {
		return fmt.Errorf("agent %s asks for every patch: %w", p.Name, ErrPatchLevelStrict)
	}
	a.patchLevel.Store(uint32(l))
	a.policy().SetPatchLevel(l)
	a.sendAsyncSequenceFenced(a.currentGen(), []tea.Msg{a.patchLevelChangedMsg()})
	return nil
}

// patchLevelChangedMsg is the status-bar update for the level in force.
func (a *App) patchLevelChangedMsg() tui.PatchLevelChangedMsg {
	eff, _ := a.effectivePatchLevel()
	return tui.PatchLevelChangedMsg{Level: eff.String()}
}

// patchLevelStatus is the level the status bar starts on: the one in force.
func (a *App) patchLevelStatus() string {
	eff, _ := a.effectivePatchLevel()
	return eff.String()
}

// patchStatusPart is the /status part for patch approval: the level in force,
// then, in brackets, what differs from it: the session's level when another
// Kirsch or a stricter profile forces ask, and the configured level when the
// session has moved off it.
func (a *App) patchStatusPart() string {
	info := a.PatchLevelInfo()
	part := "patches " + info.Effective
	switch {
	case info.Reason != "":
		part += " (" + info.Reason + "; session level " + info.Session + ")"
	case info.Session != info.Configured:
		part += " (configured " + info.Configured + ")"
	}
	return part
}

// describePatch turns the parsed patch into what policy.ForPatch decides from.
//
// Paths are cleaned lexically (path.Clean, slash separators) so "./a/../b" is
// "b". Each path is also resolved through the workspace (Workspace.Resolve, the
// same call that refused a denylisted path before approval was asked), and when
// the canonical workspace-relative spelling after symlinks differs from the
// cleaned one it is added as an alias, so a symlink cannot carry a file past a
// path list. ok is false when a path cannot be resolved; the caller then asks.
// The changed-line count is the added plus the removed lines of every hunk.
func (a *App) describePatch(changes []patch.FileChange) (policy.PatchDescription, bool) {
	var d policy.PatchDescription
	for _, c := range changes {
		f := policy.PatchFile{Op: patchOp(c.Op)}
		var ok bool
		if f.Path, f.Aliases, ok = a.patchPathSpellings(c.Path, f.Aliases); !ok {
			return policy.PatchDescription{}, false
		}
		if c.OldPath != "" {
			var old string
			if old, f.Aliases, ok = a.patchPathSpellings(c.OldPath, f.Aliases); !ok {
				return policy.PatchDescription{}, false
			}
			f.OldPath = old
		}
		d.Files = append(d.Files, f)
		for _, h := range c.Hunks {
			for _, l := range h.Lines {
				if l.Prefix == '+' || l.Prefix == '-' {
					d.ChangedLines++
				}
			}
		}
	}
	return d, true
}

// patchPathSpellings returns the cleaned slash form of rel and adds the
// symlink-resolved workspace-relative form to aliases when it differs.
func (a *App) patchPathSpellings(rel string, aliases []string) (string, []string, bool) {
	clean := path.Clean(filepath.ToSlash(rel))
	if a.ws == nil {
		return clean, aliases, false
	}
	abs, err := a.ws.Resolve(filepath.FromSlash(clean))
	if err != nil {
		return clean, aliases, false
	}
	inside, err := filepath.Rel(a.ws.CanonicalRoot, abs)
	if err != nil {
		return clean, aliases, false
	}
	if canon := filepath.ToSlash(inside); canon != clean {
		aliases = append(aliases, canon)
	}
	return clean, aliases, true
}

// patchOp maps a parsed operation to the policy's. An operation the policy does
// not know is passed as a value it does not know, and so asks.
func patchOp(op patch.Op) policy.PatchOp {
	switch op {
	case patch.OpModify:
		return policy.PatchModify
	case patch.OpCreate:
		return policy.PatchCreate
	case patch.OpDelete:
		return policy.PatchDelete
	case patch.OpRename:
		return policy.PatchRename
	}
	return policy.PatchOp(255)
}

// decidePatch is the reader of the patch level: it decides whether req, an
// apply_patch approval request, may be answered without asking. It returns true
// and the level's name only when the policy allows the patch. It asks (false)
// when another Kirsch holds the workspace lock, when a path could not be
// resolved, and for everything the policy asks for, which includes every patch
// under a stricter agent profile (the policy is then forced to ask).
//
// It is consulted only for a patch that apply_patch already parsed, resolved and
// dry-run; a denylisted path or .kirsch/ was refused there, before any approval,
// and is never decided here.
func (a *App) decidePatch(req tool.ApprovalRequest) (auto bool, level string) {
	if a.concurrentInstance {
		return false, ""
	}
	desc, ok := a.describePatch(req.Changes)
	if !ok {
		return false, ""
	}
	pol := a.policy() // read once, so the decision and the level come from one policy
	if decision, reason := pol.ForPatch(desc); decision != policy.DecisionAllow {
		a.log.Debug("patch asks", "reason", reason)
		return false, ""
	}
	return true, pol.PatchLevel().String()
}
