package tui

import (
	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/clipboard"
	"github.com/djm56/kirsch/internal/event"
)

// Typed messages the TUI receives from internal/app.
//
// They live here, in the TUI, or in internal/event, rather than in app, because
// of architecture.md §3 rule 2: internal/tui imports no provider, tool,
// workspace or agent package. Everything it renders arrives as one of these,
// carrying plain strings and numbers rather than a tool.Result — so the
// boundary is enforced by what the types can hold, not by remembering not to
// import something.

// DataFlowNotice is the ADR 0008 wording shared by the onboarding screen and
// the /status command. Keeping the text in the TUI package means both renderers
// read from one source, while internal/app only supplies a boolean flag.
const DataFlowNotice = "Using opencode sends prompts and file contents to OpenCode's gateway and to whoever hosts the chosen model, not to Anthropic."

// WorkspaceInfoMsg carries repository metadata for the header.
type WorkspaceInfoMsg struct {
	Project string
	Branch  string
	Dirty   bool
	Types   []string
}

// The messages below carry only plain values, so they are defined in
// internal/event and shared with the headless path. Each name here is a type
// alias for the event type, not a new type: a tui.NoticeMsg is an event.Notice,
// a literal of one is a literal of the other, and the type switches in update.go
// match either spelling. Each alias keeps a short note on how the TUI renders the
// message; what the event means is documented in event.

// ToolStartedMsg announces a tool invocation. The model's text in Name and Target is
// sanitised as single lines when the card is stored; a sender need not clean it. A
// Name that is empty once sanitised is stored empty, as an empty Name is.
type ToolStartedMsg = event.ToolStarted

// ToolTargetMsg gives a running tool card its target. It is sanitised when stored,
// as ToolStartedMsg's and ToolCompletedMsg's are. A message for a card that is not
// running, or whose Target is empty once sanitised, changes nothing.
type ToolTargetMsg = event.ToolTarget

// ToolCompletedMsg carries a finished tool result. Name, Target, Summary and
// ErrorMsg are sanitised as single lines when they are stored, and Content line by
// line; a sender need not clean them. Name is read only when the tui holds no card
// for ID, to make one. A Target that is empty once sanitised leaves the card's own
// target alone. ErrorKind is compared, never drawn.
type ToolCompletedMsg = event.ToolCompleted

// ErrorMsg is an infrastructure failure card. architecture.md §8. Kind and Message
// are sanitised as single lines when the card is stored, each line of the source
// text cut at MaxRenderedLineWidth columns with a "⋯" (ui-spec §7.1) before the
// lines are joined with spaces.
type ErrorMsg = event.Error

// NoticeMsg is a one-line system notice in the transcript. Text is sanitised as a
// single line when it is stored, each line of the source cut at MaxRenderedLineWidth
// columns with a "⋯" (ui-spec §7.1) before the lines are joined with spaces. A
// BeforeTool that is the ID of a card in the transcript inserts the notice directly
// before that card; otherwise it is appended.
type NoticeMsg = event.Notice

// NudgeMsg says a turn ended with text only while applied patches had no command
// run after them (m8-d8). The TUI draws it as a one-line notice card whose words it
// owns (nudgeText); the message carries facts only. The card runs nothing, puts
// nothing in the composer and has no key.
type NudgeMsg = event.Nudge

// ApprovalKindLoop is the Kind of an ApprovalRequestedMsg that asks whether a
// repeated tool call may run again. It is never offered a session grant.
const ApprovalKindLoop = event.ApprovalKindLoop

// ApprovalKindCommit is the Kind of an ApprovalRequestedMsg that asks whether the
// git_commit tool may make one commit. It is never offered a session grant.
const ApprovalKindCommit = event.ApprovalKindCommit

// ApprovalRequestedMsg asks the user for approval on an action, as an approval
// card. The ID correlates it with the Resolve call that answers it. The modal shows
// the first file of a patch only.
type ApprovalRequestedMsg = event.ApprovalRequested

// ApprovalResolvedMsg reports the actual outcome of an approval after validation.
// It carries the approval ID and the confirmed outcome (which may differ from
// what the user chose if validation failed, e.g., grant refused).
type ApprovalResolvedMsg struct {
	ID      int64           // Approval ID this resolves
	Outcome ApprovalOutcome // Actual confirmed outcome
}

// OnboardingStateMsg carries the plain, provider-free facts the onboarding
// screen needs. internal/app computes these from config and provider state;
// internal/tui only stores and renders them. ui-spec §7.5, screen 12.
type OnboardingStateMsg struct {
	NoAPIKey     bool
	KeyVars      [2]string // prefixed variable, then bare variable
	NotGitRepo   bool
	UnknownModel bool
	// Endpoint is the active endpoint's name, e.g. "opencode" or "anthropic".
	// Update copies it into OnboardingState, where no production code reads
	// it: ShowDataFlowNotice, not Endpoint, decides the notice. Tests in
	// internal/app and internal/tui read it.
	Endpoint string
	// ShowDataFlowNotice is true when the ADR 0008 notice applies: the main
	// endpoint, or a usable compact endpoint, is opencode. internal/app decides;
	// the screen only shows it.
	ShowDataFlowNotice bool
}

// OnboardingClearMsg removes the onboarding state, so the empty-session screen
// shows no key hint and no data-flow notice. internal/app sends it after a main
// endpoint switch when the new main needs nothing said; OnboardingStateMsg
// replaces the state when it does.
type OnboardingClearMsg struct{}

// AssistantTextDeltaMsg appends a fragment to a streaming assistant text block.
// The TUI correlates BlockID to a transcript ItemID. ui-spec §3.2.
type AssistantTextDeltaMsg = event.AssistantTextDelta

// ThinkingDeltaMsg appends a fragment to a thinking card. ui-spec §3.5.
type ThinkingDeltaMsg = event.ThinkingDelta

// UsageMsg reports token consumption for the turn, for the status bar.
type UsageMsg = event.Usage

// SessionUsageMsg carries the cumulative token and cost totals the status bar
// shows. A sender that omits ModelKnown asks for the unknown-model notice, as its
// zero value reads as unknown.
type SessionUsageMsg = event.SessionUsage

// QuotaGauge is the status bar's quota gauge (m7-d9): the fullest of the main
// endpoint's quotas. internal/app computes it from the quota ledger and the
// config; internal/tui only draws it, so it carries plain values. The zero value
// is no gauge.
//
// The status bar draws it on the right, after any warnings: "quota 7d 82%", or
// "over quota 7d 112%" at 100% or more. Percent below 80 is muted, 80 to 99 is the
// warning style and 100 and above the error style; the words carry the state when
// colour is off. When the full text cannot fit beside the narrowest left rung it is
// the short form "q 82%" or "over 112%", and it is never drawn cut. It never blocks
// a request.
type QuotaGauge struct {
	Show    bool   // false draws nothing: no quota on the main endpoint, or the ledger could not be read
	Window  string // the fullest quota's window: "5h", "7d" or "month"
	Percent int    // used as a whole percent of the limit, rounded down; can exceed 100
}

// QuotaGaugeMsg replaces the status bar's quota gauge. internal/app sends it after
// each model call is recorded in the ledger, after a /model switch (or an agent
// change that moves the main endpoint) and on resume, and only when the main
// endpoint has a quota. The one after a /model switch or an agent change is read on
// its own goroutine and queued behind the ModelChangedMsg. A ModelChangedMsg clears the gauge, so the one that follows
// it is the new endpoint's.
type QuotaGaugeMsg struct {
	Gauge QuotaGauge
}

// ModelChangedMsg updates the status bar. The status bar takes the endpoint name,
// the model id and the model's context window from it, and derives the family from
// Model as New does. It clears the quota gauge, which belongs to the endpoint it
// replaces.
type ModelChangedMsg = event.ModelChanged

// AgentChangedMsg tells the status bar which agent profile is in use, and nothing
// else of the profile.
type AgentChangedMsg = event.AgentChanged

// PatchLevelChangedMsg tells the status bar which patch level is in force: "ask",
// "edits", "files" or "all". It is a plain string, so internal/tui imports no
// policy package.
type PatchLevelChangedMsg struct {
	Level string
}

// BudgetMsg carries the estimated token count and model context window for the
// status bar's budget indicator.
type BudgetMsg = event.Budget

// TurnCompleteMsg closes a turn that finished normally: the final assistant text
// and tool cards are already in the transcript.
type TurnCompleteMsg = event.TurnComplete

// TurnErrorMsg is a turn-level failure card. ui-spec §3.6. Kind and Message are
// sanitised as single lines when the card is stored; a sender need not clean them.
// Each line of the source text is cut at MaxRenderedLineWidth columns with a "⋯"
// (ui-spec §7.1), before the lines are joined with spaces.
type TurnErrorMsg = event.TurnError

// TurnCancelledMsg reports that the user cancelled the in-flight turn.
type TurnCancelledMsg = event.TurnCancelled

// CompactingMsg sets the status bar verb to "compacting".
type CompactingMsg = event.Compacting

// SessionCompactedMsg sets SessionInfo.Compacted to true so the header shows
// "(compacted)".
type SessionCompactedMsg = event.SessionCompacted

// CommandOutputChunkMsg appends one chunk of output to a running command tool
// card.
type CommandOutputChunkMsg = event.CommandOutputChunk

// StatusInfoMsg carries the plain facts the /status command displays.
// internal/app computes these from config and environment; internal/tui only
// renders them. ui-spec §6, /status.
type StatusInfoMsg struct {
	Endpoint           string // active endpoint name, e.g. "opencode" or "anthropic"
	BaseURLHost        string // hostname of the configured base_url
	KeySource          string // name of the env variable that supplied the key; "none (auth = none)" for an endpoint that needs no key
	ProxyHost          string // proxy hostname, or empty if none is configured
	ContextFile        string // chosen project-context file, or empty if none
	ContextSize        int    // on-disk size of ContextFile in bytes
	ShowDataFlowNotice bool   // true when the ADR 0008 notice should be shown
	DirtyCount         int    // number of uncommitted changes in the workspace
	SessionID          string // current session identifier, or "none" if no session has started
	TokensIn           int    // cumulative input tokens for this session
	TokensOut          int    // cumulative output tokens for this session
	TokensCache        int    // cumulative cache tokens (read + write) for this session
	CacheWaste         string // the cache waste figure, already worded by the app ("$0.03 (3 calls)"); empty to omit it
	Quota              string // the main endpoint's quotas, already worded by the app ("7d 2400000 of 10000000 tokens (24%)", joined by "; "); empty to omit it
	CompactionPercent  int    // estimated budget consumption as a percentage, or -1 if not yet computed
	ActiveGrants       int    // number of active session grants, or 0 if none
	Budget             string // the budget line, already worded by the app; empty to omit it
	ProjectTrust       string // the project files trust part, already worded by the app; empty to omit it
	// CompactEndpoint and CompactModel name where compaction's summary request
	// goes. CompactEndpoint is empty to omit the part. CompactUnusable is true
	// when [models].compact names an endpoint that cannot be used, so main is
	// used; CompactEndpoint is then that endpoint and CompactModel is empty.
	CompactEndpoint string
	CompactModel    string
	CompactUnusable bool
	// Agent is the active agent profile's name, or empty for none, which omits
	// the part.
	Agent string
	// Patches is the patch approval part, already worded by the app ("patches
	// edits", or with what differs in brackets); empty omits it.
	Patches string
}

// DiffResultMsg delivers the outcome of the /diff command's GetDiff call, which
// runs in a tea.Cmd so that git never blocks Update.
type DiffResultMsg struct {
	Result DiffResult
	Seq    int // sequence number for /diff requests; ignored if stale (W-B)
}

// CopyResultMsg delivers the outcome of a copy, which runs in a tea.Cmd so that
// the clipboard tool never blocks Update.
type CopyResultMsg struct {
	Result clipboard.Result
	Seq    int // sequence number of the copy request; ignored if stale
}

// TranscriptLoadedMsg bulk-loads a transcript snapshot, for example when a
// session is resumed from disk. The TUI appends every item through the normal
// append path and, when Recovered is true, adds the recovered-session warning
// required by ui-spec §2.3.
type TranscriptLoadedMsg struct {
	Items     []Item // pre-built transcript items to append
	Recovered bool   // true when the session log was repaired on load
}

// StatusWarningMsg adds a persistent warning to the status bar. Warnings are
// used for conditions that must be visible to the user at all times (e.g.,
// "another Kirsch is running here").
type StatusWarningMsg = event.StatusWarning

// ManualCompactOutcome is how a manual /compact ended. The zero value is not
// an outcome, so a message built without one cannot read as success.
type ManualCompactOutcome uint8

// The manual compaction outcomes.
const (
	_ ManualCompactOutcome = iota
	// ManualCompactApplied: the conversation was replaced and recorded.
	ManualCompactApplied
	// ManualCompactNothing: too few turns to compact; no model call was made.
	ManualCompactNothing
	// ManualCompactCancelled: cancelled; the conversation and log are unchanged.
	ManualCompactCancelled
	// ManualCompactBusy: refused because a turn or another compaction is live.
	ManualCompactBusy
	// ManualCompactFailed: the summary call or the swap failed; Detail says why.
	ManualCompactFailed
)

// ManualCompactMsg reports how a manual /compact ended. The app produces it
// once, when compaction has really finished; the TUI never builds one.
type ManualCompactMsg struct {
	Outcome ManualCompactOutcome
	Detail  string // failure cause, for ManualCompactFailed
}

// NewSessionDoneMsg reports the end of the NewSession callback that /new runs
// in a tea.Cmd. Err is non-nil when no new session was started, in which case the
// old one is still in place, or when the app refused the new session it did
// start because a `block` hook failed (an Err with SessionRefused() true; the
// process then ends, milestone 8.5, D7).
//
// Msgs are the hook messages /new produced while it ran (a warning line, the
// read-only notice, the context-added card), in the order produced. The app holds
// them back and the /new command hands them over here, so they are shown after the
// reset that clears the transcript, not wiped by it (D3, What the user sees after
// /new). Nil with no hook configured.
type NewSessionDoneMsg struct {
	Err  error
	Msgs []tea.Msg
}

// UndoPlanMsg is the answer to the UndoPlan callback that /undo runs in a
// tea.Cmd: the checkpoint it would undo and the files it would restore, or why
// it will not. Files are file names from the session file, so the TUI shows
// them only through SanitizeSingleLine.
type UndoPlanMsg struct {
	// Seq is the checkpoint number; zero when Refusal is set.
	Seq int
	// Session names the session the plan was made for. The TUI hands it back
	// unread to the Undo callback, which refuses if the live session differs.
	Session string
	// Files are the workspace-relative paths the undo would change.
	Files []string
	// Refusal is the full text of why there is nothing to undo or the undo is
	// refused. Empty when a plan is offered.
	Refusal string
}

// UndoResultMsg is the answer to the Undo callback: what was restored, or why
// nothing was (or why the restore failed part way).
type UndoResultMsg struct {
	// Restored is how many files were put back (a file removed counts).
	Restored int
	// Files are the paths restored, as the plan listed them.
	Files []string
	// Refusal is the full text of why nothing was restored, or of a restore that
	// failed part way. Empty on success.
	Refusal string
	// Note is extra text for a restore that succeeded.
	Note string
}
