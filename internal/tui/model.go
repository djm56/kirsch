// Package tui renders Kirsch's terminal interface.
//
// The internal packages this package imports are leaves that import no internal
// package themselves: internal/clipboard, text functions and a result type, and
// internal/command, the custom Markdown command loader. The real copy routes
// (the host clipboard tool, the terminal) are supplied from cmd/kirsch through
// Model.Copy, and the command directories through Model.Reload.
// architecture.md §3 rule 2 forbids tui from importing provider, tool,
// workspace and agent, and internal/arch enforces it.
package tui

import (
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/djm56/kirsch/internal/clipboard"
	"github.com/djm56/kirsch/internal/command"
)

// BaseMode is the resting focus: the composer, or the transcript.
type BaseMode uint8

const (
	BaseComposing BaseMode = iota
	BaseBrowsing
)

// Mode is the effective input mode. ui-spec §5.1.
type Mode uint8

const (
	ModeComposing Mode = iota
	ModeBrowsing
	ModeConfirm
	ModeApprovalPending
	ModeModal
)

// String names the mode, for test failure messages.
func (m Mode) String() string {
	switch m {
	case ModeBrowsing:
		return "Browsing"
	case ModeConfirm:
		return "Confirm"
	case ModeApprovalPending:
		return "ApprovalPending"
	case ModeModal:
		return "Modal"
	default:
		return "Composing"
	}
}

// Busy is an orthogonal flag, not a mode: it dims the composer and drives the
// status-bar spinner, but does not change which mode is active. ui-spec §5.1.
type Busy struct {
	Active bool
	Verb   string
}

// SessionInfo is the header's data. Injected, never read from git — otherwise
// every golden would break the moment tests ran on a feature branch.
type SessionInfo struct {
	Project   string
	Branch    string
	Dirty     bool
	Compacted bool
	Version   string
}

// OnboardingState carries the plain, provider-free facts the empty-session
// onboarding screen needs to render. internal/app wires these at start-up;
// internal/tui never imports provider/config/workspace to compute them.
// ui-spec §7.5, screen 12.
type OnboardingState struct {
	NoAPIKey     bool      // true when no API key was found for the endpoint
	KeyVars      [2]string // prefixed, then bare: e.g. KIRSCH_OPENCODE_API_KEY, OPENCODE_API_KEY
	NotGitRepo   bool      // true when the working directory is not inside a git repo
	UnknownModel bool      // true when the active model is not in the cost table
	Endpoint     string    // active endpoint name, e.g. "opencode" or "anthropic"
	// ShowDataFlowNotice is true when the ADR 0008 notice is shown, as decided
	// by internal/app (the main endpoint, or a usable compact endpoint, is opencode).
	ShowDataFlowNotice bool
}

// ModelChoice is one row of the /model picker: an endpoint name, a model id,
// whether the row is the one the session uses as main, and whether the model id
// was discovered from the endpoint (GET /v1/models) and not configured for it.
// internal/app builds the list; internal/tui only shows it. A discovered id is
// server text: it is neutralised for display (SanitizeSingleLine) and passed on
// unchanged when the row is chosen.
type ModelChoice struct {
	Endpoint   string
	Model      string
	Current    bool
	Discovered bool
}

// ModelDiscoveryFailure is one endpoint whose discovery request failed: its name
// and the reason. Both are shown only after SanitizeSingleLine.
type ModelDiscoveryFailure struct {
	Endpoint string
	Reason   string
}

// ModelDiscoverySkip is one endpoint some of whose discovered ids were left out
// because they were too long or held spaces or control characters: its name and
// how many. The name is shown only after SanitizeSingleLine.
type ModelDiscoverySkip struct {
	Endpoint string
	Count    int
}

// ModelDiscovery is the answer of Model.DiscoverModels: the discovered rows, in
// the order to show them (grouped by endpoint), the endpoints that failed, and
// the endpoints some of whose ids were skipped.
type ModelDiscovery struct {
	Choices  []ModelChoice
	Failures []ModelDiscoveryFailure
	Skipped  []ModelDiscoverySkip
}

// ModelDiscoveredMsg carries a finished discovery to Update. Seq is the request
// it answers; a message that is not the latest /model's is ignored.
type ModelDiscoveredMsg struct {
	Seq    int
	Result ModelDiscovery
}

// AgentChoice is one row of the /agent picker: a profile's name, where it came
// from ("built-in", "global" or "project"; empty for none), its description and
// whether it is the profile in use. internal/app builds the list from the loaded
// profiles; internal/tui sees only these strings and imports no agent package.
type AgentChoice struct {
	Name        string
	Source      string
	Description string
	Current     bool
}

// PatchLevelsInfo is what the PatchLevels callback returns for /patches. All four
// are plain strings, so internal/tui imports no policy package. Session, Configured
// and Effective are level names; Reason is empty unless Effective is not Session.
type PatchLevelsInfo struct {
	Session    string
	Configured string
	Effective  string
	Reason     string
}

// DiffResult is what the GetDiff callback returns for /diff. A clean tree is
// empty Lines with empty Err. Truncated reports that Lines was cut to CapBytes;
// CapBytes is the cap that applied (zero when unknown).
type DiffResult struct {
	Lines     []string
	Added     int
	Removed   int
	Truncated bool
	CapBytes  int
	Err       string
}

// Options configures a Model. Everything environment-dependent arrives here so
// that no fallback state requires touching process globals to reach.
type Options struct {
	Version    string
	Caps       Caps
	Session    SessionInfo
	Status     Status
	Now        func() time.Time
	Onboarding *OnboardingState

	// RenderMarkdown draws a finished assistant reply as markdown (config key
	// ui.render_markdown, ui-spec §3.2). The zero value draws every reply plain.
	RenderMarkdown bool

	// PasteWarnBytes is the paste size above which the user is asked first (config
	// key ui.paste_warn_kib times 1024). PreviewLines is the lines a tool card
	// preview shows (ui.preview_lines). Each zero value means the built-in default,
	// the constants of the same name in styles.go.
	PasteWarnBytes int
	PreviewLines   int

	// Commands are the custom Markdown commands loaded at start. Nil means none.
	Commands []command.Command
}

// Model is the root Bubble Tea model.
//
// There is no `mode` field. The mode is derived from four independent facts —
// see mode() — which is what makes both of ui-spec §5.1's easy-to-get-wrong
// subtleties disappear rather than needing to be handled.
type Model struct {
	width, height int

	caps Caps
	sty  *Styles
	gly  Glyphs
	rend *lipgloss.Renderer

	// renderMD is Options.RenderMarkdown. md holds the laid-out rows of rendered
	// replies; see mdCache for why it is a pointer.
	renderMD bool
	md       *mdCache

	// pasteWarnBytes and previewLines are Options.PasteWarnBytes and
	// Options.PreviewLines, already defaulted: never zero for a Model built by New.
	pasteWarnBytes int
	previewLines   int

	tr         Transcript
	sel        ItemID
	expanded   map[ItemID]bool // true = expanded (for non-tool items)
	collapsed  map[ItemID]bool // true = collapsed (for tool items); zero value means preview
	scroll     Scroll
	lines      []string  // flattened transcript, styled
	plainLines []string  // the same lines with identity styles
	rows       []itemRow // per-item extents into lines

	// Mode inputs. Each is independent; precedence lives in mode().
	base              BaseMode
	pendingApproval   ItemID // transcript item ID of the pending approval card
	pendingApprovalID int64  // app-side approval ID for resolving
	approvalReleased  bool   // true when a stray key released the card; cleared by Tab/Shift+↑
	modal             *ModalState
	confirm           *ConfirmState

	busy       Busy
	sess       SessionInfo
	status     Status
	onboarding *OnboardingState

	comp Composer

	// custom is the loaded custom Markdown commands, sorted by name. /reload
	// replaces it with what Reload returns.
	custom []command.Command

	// Callbacks into internal/app. Function fields rather than an interface
	// so the TUI depends on behaviour it names itself and cannot be handed a
	// package it is forbidden to import.
	Submit func(text string)
	Cancel func()
	// CommitSettling reports whether a git_commit call is running, so a cancel will
	// wait for it to settle before the turn ends. Esc reads it right after Cancel; when
	// it is true the TUI stays busy with a notice until the turn's ending message
	// (turnEnding). It reads App state without blocking. Nil means never.
	CommitSettling  func() bool
	ResolveApproval func(id int64, outcome ApprovalOutcome)
	GetGrants       func() []string
	GetGrantCount   func() int
	ClearGrants     func()
	StatusInfo      func() StatusInfoMsg
	GetDiff         func() DiffResult
	// Copy delivers text to the clipboard by every route and returns what
	// worked. It blocks for up to the local tool's timeout, so the TUI calls it
	// only from a tea.Cmd. Nil means no route is wired, and a copy reports
	// "copy failed: no clipboard route".
	Copy            func(text string) clipboard.Result
	GetTouchedFiles func() []string
	NewSession      func(getenv func(string) string) error
	// ManualCompact runs a manual compaction to completion and returns its real
	// outcome. It blocks, so the TUI calls it only from a tea.Cmd.
	ManualCompact func() ManualCompactMsg
	// ModelChoices lists the endpoints /model offers, in the order to show them.
	// Nil, or an empty answer, means there is nothing to pick.
	ModelChoices func() []ModelChoice
	// SetMainEndpoint switches the session to the named endpoint and returns
	// the App's refusal when it cannot. It does not block, so the TUI calls it
	// from the key handler. Nil means no route is wired; an Enter in the picker
	// then shows the notice noModelSwitchNotice.
	SetMainEndpoint func(name string) error
	// DiscoverModels asks the endpoints that serve a model list (discover = true)
	// for their models and returns them as discovered rows, and one failure per
	// endpoint that did not answer. It makes network requests and blocks for up to
	// their timeout (2 s), so the TUI calls it only from a tea.Cmd, never from
	// Update; /model opens its picker first and adds the rows when the answer
	// arrives (ModelDiscoveredMsg). Nil, or an empty answer, means nothing to add.
	DiscoverModels func() ModelDiscovery
	// SetMainModel switches the session to the named endpoint running the named
	// discovered model and returns the App's refusal when it cannot. Like
	// SetMainEndpoint it does not block. Nil means no route is wired; an Enter on a
	// discovered row then shows the notice noModelSwitchNotice.
	SetMainModel func(endpoint, model string) error
	// AgentChoices lists the rows /agent offers: "none" first, then each profile,
	// in the order to show them. Nil, or an empty answer, means there is nothing
	// to pick.
	AgentChoices func() []AgentChoice
	// SetAgent switches the session to the named profile ("none" for no profile)
	// and returns the App's refusal when it cannot. It does not wait for a turn
	// to end, since a busy session is refused, and it makes no network call. It
	// can write to disk: a switch that clears session grants flushes the session
	// log (App.ClearGrants), a short local write that the TUI accepts in the key
	// handler. Nil means no route is wired; an Enter in the picker then
	// shows the notice noAgentSwitchNotice.
	SetAgent func(name string) error
	// PatchLevels reports the patch levels /patches shows: the session's, the
	// configured one, the one in force and the reason when it is not the session's.
	// Nil means no route is wired, and /patches shows noPatchesNotice.
	PatchLevels func() PatchLevelsInfo
	// SetPatchLevel sets the session's patch level to the named one (ask, edits,
	// files or all) and returns the App's refusal when it cannot: while a turn or
	// compaction runs, and under a stricter agent profile. It never writes the
	// config, does not block and makes no network call. Nil means no route is
	// wired, and /patches shows noPatchesNotice.
	SetPatchLevel func(level string) error
	// Reload re-reads the custom command directories and returns the commands,
	// and the warnings of that read and of any other reload the caller adds to
	// it (cmd/kirsch adds the agent profiles'), each naming what it is about.
	// Each loader bounds its own list at command.MaxWarnings plus one summary
	// line. It reads small files and does not block on the network, so /reload
	// calls it from the key handler. Nil means no route is wired, and /reload
	// shows noReloadNotice.
	Reload func() ([]command.Command, []string)
	// UndoPlan reports what /undo would restore, or why it will not. It reads the
	// session file and runs git, so the TUI calls it only from a tea.Cmd. Nil
	// means no route is wired, and /undo shows "undo not available".
	UndoPlan func() UndoPlanMsg
	// Undo restores the files of checkpoint seq in the session the plan named. It
	// re-checks everything and refuses when the live session is another one, or
	// the last patch is not seq any more. It writes files, so the TUI calls it
	// only from a tea.Cmd, and only after the user has pressed y.
	Undo func(seq int, session string) UndoResultMsg
	// Hooks reports what /hooks shows: the configured hooks and the context they
	// supplied. It reads the App's state and starts nothing, so /hooks calls it from
	// the key handler. Nil means no hook is configured, and then /hooks is not a
	// command at all: it is not listed in /help, Tab does not complete it and typing
	// it is the unknown-command hint, so a session with no hooks reads as it did
	// before hooks existed (H18). cmd/kirsch sets it only when a hook is configured.
	Hooks func() HooksInfo
	// ReadOnlyState reports the app's read-only latch (milestone 8.5, D7): the hook,
	// the event and the reason of the failure that put the process in read-only
	// state, and whether it is set. It is a read of App state and starts nothing, so
	// the status bar calls it on every render and /hooks when it opens: the segment
	// is computed from it, not stored from an event, so a cleared transcript or a
	// dropped message cannot hide it. Nil means no hook is configured and the state
	// is never read-only.
	ReadOnlyState func() (hook, event, reason string, ok bool)
	// TakeNewSessionMsgs returns the hook messages the last /new produced and clears
	// them (milestone 8.5, D3, What the user sees after /new). The /new command's
	// tea.Cmd calls it right after NewSession returns, on the same goroutine, and
	// returns what it got in NewSessionDoneMsg.Msgs, so the messages are shown after
	// the reset and not wiped by it. Nil means no hook is configured: Msgs is then
	// always nil and /new reads as it did before hooks existed.
	TakeNewSessionMsgs func() []tea.Msg

	projectTypes []string
	toolCards    map[int64]ItemID // app-side tool id → transcript card

	// textBlocks correlates an adapter-owned BlockID to the streaming assistant
	// text item it created. A single turn has one active text block.
	textBlocks map[int64]ItemID

	// thinkingBlocks correlates an adapter-owned BlockID to the thinking card
	// it created. A single turn may open at most one thinking block.
	thinkingBlocks map[int64]ItemID

	// approvalCards correlates an ApprovalResolvedMsg back to its card. It is
	// populated in receiveApprovalRequest, keyed by the app-side approval ID
	// (ApprovalRequestedMsg.ID / ApprovalResolvedMsg.ID) — a counter the app
	// owns independently of the transcript's item IDs. Without this map the
	// only candidates are m.pendingApproval, which resolveApproval clears
	// synchronously on keypress before app.Resolve's asynchronous reply can
	// reach Update, and ItemID(msg.ID), which silently conflates the two ID
	// spaces whenever the approval card is not the transcript's first item.
	// Same shape as toolCards above, for the same keying reason: msg.ID there
	// is also drawn from a counter the transcript does not own. The cleanup
	// differs, though: toolCards is deleted unconditionally in
	// applyToolResult, because the tool executor sends a ToolCompletedMsg on
	// every path including its early error return. approvalCards has no such
	// guarantee —
	// app.Resolve (app.go) only sends an ApprovalResolvedMsg when it attempted
	// a session grant, so an entry for any other outcome is deleted eagerly by
	// resolveApproval itself (update.go) instead of waiting for a message that
	// will never arrive.
	approvalCards map[int64]ItemID

	frame        int  // spinner frame; advanced only by a tick message
	spinnerAlive bool // a tick chain is in flight; see tickSpinnerOnce
	now          func() time.Time
	lastCtrlC    time.Time

	// quitReason is why the TUI asked to quit (QuitReason); "" until it does.
	// hookAct is the running hook the status bar names, nil when none is (m85-d4).
	quitReason string
	hookAct    *hookActivity
	// refusedNotices are the notice lines a refused /new handed over (build B, review
	// 5 W-1), kept for the exit tail: the program quits at once, so the transcript
	// they were applied to is never seen. Set only on that path; see RefusedNotices.
	refusedNotices []string

	pendingDiffSeq int // sequence number for /diff requests; ignored if stale. Only ever increases.
	// pendingModelSeq is the sequence number of the latest /model discovery; a
	// ModelDiscoveredMsg with another number is stale and ignored. Only ever
	// increases.
	pendingModelSeq int

	// copySeq numbers /copy invocations that start a copy or show a copy notice;
	// the usage hint is not a copy notice and does not take a number. A copy that
	// starts carries the value in its CopyResultMsg, so a result older than the
	// latest such invocation is ignored. Only ever increases.
	copySeq int

	// compacting is set from /compact until its ManualCompactMsg arrives (or
	// resetForNewSession runs), and newSessionPending from /new until its
	// NewSessionDoneMsg arrives. Each is set together with busy, and while
	// either is set Esc does not clear busy (cancelTurn returns first). Update
	// holds busy for the whole /new window. Nothing holds it for /compact: a
	// message whose case in update clears busy can still clear it before the
	// ManualCompactMsg arrives (see the Update docblock).
	compacting        bool
	newSessionPending bool

	// undoPending is set from /undo until its UndoResultMsg arrives, or the user
	// declines the confirm. It spans the plan, the open confirm and the restore,
	// and is set together with busy. While it is set /new is refused and Esc does
	// not clear busy (an undo cannot be interrupted), so the session cannot change
	// under a plan the user is looking at.
	undoPending bool

	// turnEnding is set by every Esc that cancels a turn: the turn's ending message
	// is queued behind the app's outbox backlog, so busy is held until it arrives.
	// With a git_commit call running it is set together with busy ("finishing git
	// commit") and a notice, and the turn will not end until the call settles (up to
	// about 35 seconds); otherwise the label is "cancelling". It is cleared by the
	// turn's ending message (TurnCancelledMsg,
	// TurnCompleteMsg or TurnErrorMsg) or resetForNewSession. While it is set Update
	// holds busy against every other message, as it does for /new and /undo, so no
	// prompt is sent before the ending message has been handled and the late ending
	// cannot be taken for a later turn's (m8-d9 step 4d-fp, review 5d-f W1).
	turnEnding bool

	// unknownModelNoticeShown is set when the unknown-model transcript notice
	// has been appended in this session (ui-spec §7.5). resetForNewSession
	// clears it along with the transcript that held the notice.
	unknownModelNoticeShown bool

	// readOnlyNoticeShown is set when the read-only notice has been appended to this
	// transcript, so an event.ReadOnly that arrives again adds none: one notice per
	// transcript (D7). resetForNewSession clears it with the transcript.
	readOnlyNoticeShown bool
}

// itemRow records where an item landed in the flattened transcript, which is
// what makes "scroll only as far as needed" implementable.
type itemRow struct {
	ID    ItemID
	Start int
	N     int
}

// positiveOr returns v when it is above zero, otherwise def.
func positiveOr(v, def int) int {
	if v > 0 {
		return v
	}
	return def
}

// New builds a Model with an empty transcript.
func New(o Options) Model {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Session.Project == "" {
		o.Session = SessionInfo{Project: "my-project", Branch: "main", Dirty: true}
	}
	o.Session.Version = o.Version
	if o.Status.Model != "" && o.Status.Family == "" {
		o.Status.Family = deriveFamily(o.Status.Model)
	}

	rend := NewRenderer(o.Caps.Colour)
	m := Model{
		caps:           o.Caps,
		rend:           rend,
		renderMD:       o.RenderMarkdown,
		pasteWarnBytes: positiveOr(o.PasteWarnBytes, PasteWarnBytes),
		previewLines:   positiveOr(o.PreviewLines, PreviewLines),
		md:             newMdCache(),
		sty:            NewStyles(rend, o.Caps.Colour),
		gly:            NewGlyphs(o.Caps.Unicode),
		expanded:       map[ItemID]bool{},
		collapsed:      map[ItemID]bool{},
		toolCards:      map[int64]ItemID{},
		thinkingBlocks: map[int64]ItemID{},
		textBlocks:     map[int64]ItemID{},
		approvalCards:  map[int64]ItemID{},
		scroll:         Scroll{Pinned: true},
		sess:           o.Session,
		status:         o.Status,
		onboarding:     o.Onboarding,
		custom:         o.Commands,
		comp:           newComposer(),
		now:            o.Now,
	}
	return m
}

// NewWithFixture is New with loadFixture's transcript preloaded — a reduced
// subset of ui-spec §8, not the whole of it; see loadFixture. Used by the
// golden tests and by `--demo`; the plain constructor starts empty so the
// first thing anyone sees is the onboarding screen (§7.5, screen 01).
func NewWithFixture(o Options) Model {
	m := New(o)
	m.loadFixture()
	m.relayout(m.layout())
	return m
}

// deriveFamily returns the short family name used by the status-bar truncation
// ladder. It drops the leading vendor token ("claude-" or "minimax-") so that
// "claude-sonnet-5-5" becomes "sonnet-5-5" and "minimax-m3" becomes "m3".
// A model with no hyphen is returned unchanged.
func deriveFamily(model string) string {
	i := strings.Index(model, "-")
	if i < 0 {
		return model
	}
	return model[i+1:]
}

// Init starts the single spinner tick chain.
func (m Model) Init() tea.Cmd {
	return func() tea.Msg { return spinnerStartMsg{} }
}

// mode derives the effective input mode.
//
// The switch order *is* ui-spec §5.1's precedence: Modal > ApprovalPending >
// Confirm > Browsing/Composing. Deriving rather than storing is what makes an
// approval arriving during an open modal render without stealing capture — the
// derivation simply keeps returning ModeModal until the modal closes — and what
// makes Esc return to the previous mode without a returnTo field that could go
// stale. A push-down stack would get both wrong, because it grants capture by
// recency rather than by rank.
func (m *Model) mode() Mode {
	switch {
	case m.modal != nil:
		return ModeModal
	case m.pendingApproval != 0:
		return ModeApprovalPending
	case m.confirm != nil:
		return ModeConfirm
	case m.base == BaseBrowsing:
		return ModeBrowsing
	default:
		return ModeComposing
	}
}

// setBase moves focus between the composer and the transcript. Apart from the
// initial Focus() in newComposer, focus and blur belong here and nowhere else.
func (m *Model) setBase(b BaseMode) {
	m.base = b
	if b == BaseComposing {
		m.comp.ta.Focus()
		if m.sel == 0 {
			m.sel = m.tr.lastSelectable()
		}
	} else {
		m.comp.ta.Blur()
		if m.sel == 0 {
			m.sel = m.tr.lastSelectable()
		}
	}
}

func (m *Model) openModal(s ModalState) { m.modal = &s }
func (m *Model) closeModal()            { m.modal = nil }
func (m *Model) askConfirm(c ConfirmState) {
	m.confirm = &c
}

// overlayOpen reports whether a modal or a confirm prompt is on screen.
//
// It is relayout's flatten condition and dispatchKey's repaint trigger, named
// once so the two cannot drift: an overlay kind added to the flatten condition
// but not to the repaint trigger would dim the transcript and never undim it.
//
// The opposite seam is open, but not reachable. dispatchKey repaints only when
// this predicate *changes*, so a keypress that swapped one overlay for another —
// closing a modal and raising a confirm inside a single handler — would read true
// on both sides and skip the repaint. Nothing in Update does that today, and it
// would be harmless anyway while relayout gives modals and confirms the identical
// Flat() treatment: what the skipped repaint would have rebuilt is the cached
// flattened transcript, and that cache is the same either way. The two *frames*
// are not the same bytes — View draws a modal box or a confirm box over the band,
// and those differ — but the band underneath is already correct, which is the part
// a repaint would have changed. Give the two kinds different treatment in relayout
// and this stops being theoretical.
func (m *Model) overlayOpen() bool { return m.modal != nil || m.confirm != nil }

// appendBlock adds a block to the transcript and does the scroll bookkeeping
// for its arrival (noteArrival): an appended block always lands below the
// viewport top, so while the viewport is scrolled away from the bottom it is
// counted against the "↓ n new" indicator and nothing else moves.
//
// The count lives here rather than at each caller because ui-spec §2.4 defines
// it as "blocks arrived since unpinning" — one fact about arrival, not a rule
// each message handler has to remember. A handler that forgets it fails
// silently: the indicator simply never appears, which is how NewSince spent
// Milestone 0 as a field nothing ever incremented.
//
// TestAppendBlockIsTheOnlyAppendPath is the mechanical half of that rule: it
// parses this directory's non-test files and fails on any `.Append(` call
// outside this function. It matches on the method name alone, so it catches
// the spellings someone reaches for by reflex and not an append that avoids
// the word — see that test's docblock for what it knowingly does not cover.
// Treat it as a check on the obvious routes, not a proof that this one is the
// only one.
//
// Arrival is the trigger, not change. A tool card reaching a terminal state
// (MutateTool) and words streaming into an open assistant block (AppendText)
// are both blocks the user has already been counted for; counting them again
// would have "↓ n new" promise more unread blocks below the fold than exist.
func (m *Model) appendBlock(it Item) ItemID {
	id := m.tr.Append(it)
	m.noteArrival(false, 0)
	return id
}

// insertBlockBefore inserts it directly before the item with ID before and does
// the scroll bookkeeping for its arrival (noteArrival). It reports false, with
// nothing inserted, when no item has that ID.
//
// Unlike an append, an insert can land above the viewport. Whether it did is
// read from the row the target item started on before the insert; how many rows
// it added is measured by relaying out afterwards, so the figure is the
// renderer's own (the item's rows plus the separator) and not a guess.
func (m *Model) insertBlockBefore(before ItemID, it Item) bool {
	start, known := 0, false
	if r, ok := m.rowFor(before); ok {
		start, known = r.Start, true
	}
	oldLen := len(m.lines)
	if _, ok := m.tr.InsertBefore(before, it); !ok {
		return false
	}
	m.relayout(m.layout())
	// A target with no rows of its own (not expected for a tool card) has no
	// known position; treat it as below the viewport top.
	m.noteArrival(known && start <= m.scroll.Offset, len(m.lines)-oldLen)
	return true
}

// noteArrival is the scroll bookkeeping for one block that has reached the
// transcript, shared by appendBlock and insertBlockBefore. While pinned there is
// nothing to do: relayout puts the viewport back at the bottom. While unpinned,
// ui-spec §2.4 makes the scroll position the user's, so a block that arrived at
// or above the viewport top (aboveTop) pushes every row below it down by rows,
// and the viewport follows by the same amount so the visible rows do not move;
// the user has not been told of a new block below the fold, so NewSince is left
// alone. A block that arrived below the viewport top moves nothing the user is
// looking at and is counted in NewSince.
func (m *Model) noteArrival(aboveTop bool, rows int) {
	if m.scroll.Pinned {
		return
	}
	if aboveTop {
		m.scroll.Offset += rows
		return
	}
	m.scroll.NewSince++
}

// relayout rebuilds the flattened transcript and its per-item extents.
//
// This runs in Update, before key handling, not lazily inside View: minimal
// scrolling needs to know where the selected card sits and how tall the
// viewport is, and if that only existed at render time it could not be
// implemented at all.
func (m *Model) relayout(lay Layout) {
	if !lay.ShowTranscript {
		m.lines, m.plainLines, m.rows = nil, nil, nil
		return
	}
	// Content width is per item: the gutter's two columns are only reserved
	// for items that actually draw one. Reserving them everywhere shortens
	// every speaker rule and separator by two cells.
	fullW := lay.ContentW
	if fullW < 8 {
		fullW = 8
	}
	sty := m.sty
	if m.overlayOpen() {
		sty = m.sty.Flat() // the transcript recedes behind an overlay
	}

	// Rendered twice: once with the live (or, under an overlay, flattened)
	// palette, once with identity styles. The plain pass is what the "↓ n new"
	// overlay measures against and what the golden .txt files record. Both passes
	// run renderItem with only the Styles swapped, and a rendered reply draws
	// both from the same cached rows (m.md), so strip(styled) == plain holds by
	// construction rather than by inspection. ui-spec §13.
	plainSty := NewStyles(nil, false)

	lines := make([]string, 0, 64)
	plain := make([]string, 0, 64)
	rows := make([]itemRow, 0, m.tr.Len())
	lines = append(lines, "")
	plain = append(plain, "")

	// Inter-item spacing: a blank line between items, except between adjacent
	// one-line cards of the same kind, which group visually. This is the rule
	// every grid follows — screen 02's two tool cards sit together, screen 08's
	// two notices sit together, but a collapsed card followed by a boxed one is
	// always separated (screens 03, 04).
	// Skip any item whose rendered body has zero rows (e.g., a folded approval).
	items := m.tr.Items()
	prevKind := ItemKind(0)
	prevLines := 0
	for i, it := range items {
		gutter := it.ID == m.sel || it.ID == m.pendingApproval
		w := fullW
		if gutter {
			w = fullW - gutterWidth(m.gly)
		}
		ctx := renderCtx{
			ID:       it.ID,
			RenderMD: m.renderMD,
			MD:       m.md,
			W:        w,
			Gutter:   gutter,
			Expanded: m.computeExpanded(it),
			Selected: it.ID == m.sel,
			G:        m.gly,
			Frame:    m.frame,
			ShowDur:  lay.ShowDuration,

			PreviewLines: m.previewLines,
		}

		// If this is a tool card with a linked approval, resolve the approval's outcome.
		// When the approval is approved for session, also set the scope text.
		if it.Kind == KindTool && it.Tool != nil && it.Tool.ApprovalItem != 0 {
			if approvalIt, _, found := m.tr.Find(it.Tool.ApprovalItem); found && approvalIt.Kind == KindApproval && approvalIt.Approval != nil {
				ctx.LinkedApprovalOutcome = approvalIt.Approval.Outcome
				// Set the scope note at render time (do not mutate stored state).
				if approvalIt.Approval.Outcome == ApprovedSession && approvalIt.Approval.GrantScope != "" {
					ctx.LinkedApprovalScope = "session grant: " + approvalIt.Approval.GrantScope
				}
			}
		}

		ctx.Sty = sty
		body := renderItem(it, ctx)
		ctx.Sty = plainSty
		plainBody := renderItem(it, ctx)

		// Skip items with zero rows (e.g., folded approvals).
		if len(body) == 0 {
			continue
		}

		grouped := prevLines == 1 && len(body) == 1 && prevKind == it.Kind
		if i > 0 && !grouped {
			lines = append(lines, "")
			plain = append(plain, "")
		}
		rows = append(rows, itemRow{ID: it.ID, Start: len(lines), N: len(body)})
		lines = append(lines, body...)
		plain = append(plain, plainBody...)
		prevKind, prevLines = it.Kind, len(body)
	}
	lines = append(lines, "")
	plain = append(plain, "")
	m.lines, m.plainLines, m.rows = lines, plain, rows

	if m.scroll.Pinned {
		m.scroll.Offset = maxInt(0, len(lines)-lay.TranscriptH)
	}
}

// rowFor returns an item's extent in the flattened transcript.
func (m *Model) rowFor(id ItemID) (itemRow, bool) {
	for _, r := range m.rows {
		if r.ID == id {
			return r, true
		}
	}
	return itemRow{}, false
}

// computeExpanded returns true if an item should be expanded. For tool cards,
// it returns the inverse of the collapsed state (showing preview by default).
// For other items, it returns the expanded state directly.
func (m *Model) computeExpanded(it Item) bool {
	if it.Kind == KindTool {
		// Tool cards: collapsed=true means fully collapsed (head only)
		// collapsed=false or missing means preview (first 10 lines)
		return !m.collapsed[it.ID]
	}
	return m.expanded[it.ID]
}

// revealSelection scrolls the minimum distance needed to bring the selected
// item, a card or a reply, into view — and does nothing at all when it is
// already visible, which is the literal implementation of "scrolling and
// selection must not be collapsed into one". ui-spec §2.4.
func (m *Model) revealSelection(viewH int) {
	r, ok := m.rowFor(m.sel)
	if !ok || viewH <= 0 {
		return
	}
	top, bot := r.Start, r.Start+r.N-1
	total := len(m.lines)
	switch {
	case r.N > viewH:
		m.scroll.setOffset(top, total, viewH) // over-tall card or reply: align its first row (a card's head line, a reply's first line)
	case top < m.scroll.Offset:
		m.scroll.setOffset(top, total, viewH)
	case bot > m.scroll.Offset+viewH-1:
		m.scroll.setOffset(bot-viewH+1, total, viewH)
	}
}

// transcriptRows renders the visible window, plus the unpinned indicator.
func (m Model) transcriptRows(lay Layout) []string {
	h := lay.TranscriptH
	if h <= 0 {
		return nil
	}
	if !lay.ShowTranscript {
		out := make([]string, h)
		if h > 0 {
			out[0] = m.sty.Dim("terminal too narrow")
		}
		return out
	}

	// Onboarding, while nothing has been said yet. §7.5, screens 01 and 12.
	// Start-up notices (for example "no previous session — starting fresh")
	// arrive before the user types and are shown under it, but only when every
	// notice row fits; otherwise this falls through to the normal transcript.
	if rows, ok := m.introRows(lay); ok {
		return rows
	}

	out := make([]string, 0, h)
	for i := 0; i < h; i++ {
		idx := m.scroll.Offset + i
		if idx >= 0 && idx < len(m.lines) {
			out = append(out, m.lines[idx])
		} else {
			out = append(out, "")
		}
	}

	// The indicator overlays the last row rather than occupying one of its
	// own: a row would change the line count between pinned and unpinned,
	// which the "identical structure" rule forbids.
	if !m.scroll.Pinned && m.scroll.NewSince > 0 && h > 0 {
		tail := m.gly.New + " " + itoa(m.scroll.NewSince) + " new"
		idx := m.scroll.Offset + h - 1
		plain := ""
		if idx >= 0 && idx < len(m.plainLines) {
			plain = m.plainLines[idx]
		}
		keep := lay.ContentW - cellWidth(tail) - 1
		out[h-1] = pad(truncEnd(plain, maxInt(0, keep), m.gly.Trunc), maxInt(0, keep)) +
			" " + m.sty.Accent(tail)
	}
	return out
}

// nothingSaidYet reports whether the transcript holds nothing but notices,
// which includes holding nothing at all. The context-added card counts as a
// notice here: a session_start hook sends it before the first turn, beside its
// warning notices, and it is no more the user's conversation than they are, so it
// does not end the onboarding. The first item of any other kind (user, assistant,
// tool, approval, error, thinking) ends it. It is half of the rule in introRows,
// its only caller outside the tests.
func (m Model) nothingSaidYet() bool {
	for _, it := range m.tr.Items() {
		if it.Kind != KindNotice && it.Kind != KindContext {
			return false
		}
	}
	return true
}

// introRows is the one rule for "the onboarding (or the empty state) is
// showing", asked by the transcript region (transcriptRows) and by the
// composer's placeholder (View, through showIntro). ok is true exactly when
// all three hold for this frame:
//
//   - the transcript region draws a transcript: lay.ShowTranscript (not the
//     "terminal too narrow" line) and at least one row (lay.TranscriptH > 0);
//   - nothing but notices has been said (nothingSaidYet);
//   - there are no notice rows, or the onboarding (or empty-state) rows, one
//     blank separator and every notice row fit in lay.TranscriptH. With no
//     notices nothing is tested for fit: the onboarding and empty-state
//     renderers cut their own rows to the region.
//
// rows are then exactly lay.TranscriptH rows: the onboarding (or empty-state)
// rows, then the separator and the notice rows if there are any, then blank
// padding. Otherwise ok is false, rows is nil, and transcriptRows draws the
// region as it would for any other transcript. The answer is worked out afresh
// from the transcript and the layout on every call; nothing latches it. A
// larger window can make notices that stopped fitting fit again, and /new
// (resetForNewSession) empties the transcript, so the onboarding can come back.
func (m Model) introRows(lay Layout) (rows []string, ok bool) {
	h := lay.TranscriptH
	if !lay.ShowTranscript || h <= 0 || !m.nothingSaidYet() {
		return nil, false
	}
	// m.lines is "", the notice rows with their spacing, "". Both outer blanks
	// are dropped; the separator below replaces the leading one.
	var notices []string
	if n := len(m.lines); n > 2 {
		notices = m.lines[1 : n-1]
	}

	top := m.emptyStateRows(lay)
	if m.onboarding != nil {
		top = m.onboardingRows(lay)
	}
	used := len(top)
	for used > 0 && top[used-1] == "" {
		used--
	}
	if len(notices) > 0 && used+1+len(notices) > h {
		return nil, false
	}

	out := make([]string, 0, h)
	out = append(out, top[:used]...)
	if len(notices) > 0 {
		out = append(out, "")
		out = append(out, notices...)
	}
	for len(out) < h {
		out = append(out, "")
	}
	return out, true
}

// showIntro reports introRows' ok for lay. View sets the composer placeholder
// from it with the same layout it passes to transcriptRows, and transcriptRows
// returns the intro rows exactly when introRows says ok (its own early returns,
// for no rows and for a narrow terminal, are cases where introRows says no). So
// within one frame the placeholder is on exactly when transcriptRows returns
// the onboarding or empty-state rows. An open modal or confirm is drawn over
// the region afterwards; that is not decided here.
func (m Model) showIntro(lay Layout) bool {
	_, ok := m.introRows(lay)
	return ok
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
