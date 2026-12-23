package tui

import (
	"time"

	"github.com/djm56/kirsch/internal/clipboard"
)

// Typed messages the TUI receives from internal/app.
//
// They live here, in the TUI, rather than in app, because of architecture.md
// §3 rule 2: internal/tui imports no provider, tool, workspace or agent
// package. Everything it renders arrives as one of these, carrying plain
// strings and numbers rather than a tool.Result — so the boundary is enforced
// by what the types can hold, not by remembering not to import something.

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

// ToolStartedMsg announces a tool invocation. The ID correlates it with the
// ToolCompletedMsg that follows. Name and Target may hold model-written text and
// are sanitised as single lines when the card is stored; a sender need not clean
// them. A Name that is empty once sanitised is stored empty, as an empty Name is.
type ToolStartedMsg struct {
	ID     int64
	Name   string
	Target string
}

// ToolTargetMsg gives a running tool card its target once the complete call is
// known. A provider's start event can carry the call's name and no input, so a
// card made from ToolStartedMsg may have no target until the call has been
// received in full. ID is the one ToolStartedMsg carried. Target is sanitised
// when it is stored, as ToolStartedMsg's and ToolCompletedMsg's are. A message for
// a card that is not running, or whose Target is empty once sanitised, changes
// nothing.
type ToolTargetMsg struct {
	ID     int64
	Target string
}

// ToolCompletedMsg carries a finished tool result, already flattened to
// primitives. Name, Target, Summary and ErrorMsg may hold model-written text and
// are sanitised as single lines when they are stored, and Content is sanitised line
// by line; a sender need not clean them. Name is read only when the tui holds no
// card for ID, to make one. A Target that is empty once sanitised leaves the card's
// own target alone, as an empty Target does. ErrorKind is compared, never drawn.
type ToolCompletedMsg struct {
	ID        int64
	Name      string
	Target    string
	OK        bool
	Summary   string
	Content   string
	Truncated bool
	ErrorKind string
	ErrorMsg  string
	Elapsed   time.Duration
}

// ErrorMsg is an infrastructure failure — not a tool error the model could
// handle. architecture.md §8. Kind and Message are sanitised as single lines when the
// card is stored; a sender need not clean them. Each line of the source text is cut
// at MaxRenderedLineWidth columns with a "⋯" (ui-spec §7.1), before the lines are
// joined with spaces.
type ErrorMsg struct {
	Kind    string
	Message string
	Detail  string
}

// NoticeMsg is a one-line system notice. Text is sanitised as a single line when it
// is stored; a sender need not clean it. Each line of the source text
// longer than MaxRenderedLineWidth columns is cut there with a "⋯" (ui-spec §7.1),
// before the lines are joined with spaces.
//
// BeforeTool is optional. When it is the ID of a ToolStartedMsg whose card is in
// the transcript, the notice is inserted directly before that card; otherwise,
// including when it is zero, the notice is appended. The cut-off notice uses it:
// the app learns the stop reason only at the end of the message, after the
// message's tool cards have already been started.
type NoticeMsg struct {
	Text       string
	BeforeTool int64
}

// ApprovalKindLoop is the Kind of an ApprovalRequestedMsg that asks whether a
// repeated tool call may run again. It is never offered a session grant.
const ApprovalKindLoop = "loop"

// ApprovalRequestedMsg asks the user for approval on an action. The ID
// correlates it with the Resolve call that answers it.
type ApprovalRequestedMsg struct {
	ID                   int64    // Unique approval ID
	ToolID               int64    // App-side tool ID (non-zero if linked to a tool)
	Description          string   // What is being asked for approval
	Kind                 string   // "command", "patch", etc. for the renderer
	CanApproveForSession bool     // Whether [a] button should be shown
	Subject              string   // Collapsed form summary (e.g., "2 files changed" or "go test ...")
	Detail               []string // Detailed lines for expansion
	GrantScope           string   // argv prefix for session grant; empty for patches
	Argv                 []string // Full command argv for session grant; nil for patches

	// Diff data for patch approvals (empty for command approvals).
	// For a patch touching multiple files, the modal shows the first file only.
	DiffFilename string   // The path of the first file in the patch
	DiffLines    []string // Diff lines starting from "@@ " hunks, no "diff --git", "---", "+++" headers
	DiffAdded    int      // Number of added lines (lines with '+' prefix) in the first file
	DiffRemoved  int      // Number of removed lines (lines with '-' prefix) in the first file
}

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
// BlockID is an opaque int64 owned by the adapter; the TUI correlates it to a
// transcript ItemID. ui-spec §3.2.
type AssistantTextDeltaMsg struct {
	BlockID int64
	Delta   string
}

// ThinkingDeltaMsg appends a fragment to a thinking card. BlockID is opaque to
// the TUI and owned by the adapter. ui-spec §3.5.
type ThinkingDeltaMsg struct {
	BlockID int64
	Delta   string
}

// UsageMsg reports token consumption for the turn. It carries only plain ints
// so the TUI can update the status bar without importing the agent package.
type UsageMsg struct {
	InputTokens      int
	OutputTokens     int
	CacheReadTokens  int
	CacheWriteTokens int
}

// SessionUsageMsg reports cumulative token and cost totals for the session.
// It carries only plain ints, a float and strings so the status bar can show
// real session totals without importing the provider package.
//
// CostState is one of: "unknown" (no pricing figures), "flat" (subscription),
// or "per_token" (charged by the token). CostUSD is meaningful only for
// per_token, and is the sum of each call priced at its own model's rates.
//
// ModelKnown reports whether the current model is in the model table. It is a
// separate signal from CostState: a known model can have unknown pricing, and
// only an unknown model runs on the conservative budget. The zero value reads
// as unknown, so a sender that omits it asks for the notice.
type SessionUsageMsg struct {
	TokensIn   int
	TokensOut  int
	CacheRead  int
	CacheWrite int
	CostUSD    float64
	CostState  string // "unknown", "flat", "per_token"
	ModelKnown bool
}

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

// ModelChangedMsg reports that the session now uses another main endpoint. The
// status bar takes the endpoint name, the model id and the model's context
// window from it, and derives the family from Model as New does. It carries
// plain strings and an int so internal/tui imports no model package. It clears
// the quota gauge, which belongs to the endpoint it replaces.
type ModelChangedMsg struct {
	Endpoint      string
	Model         string
	ContextWindow int
}

// AgentChangedMsg tells the status bar which agent profile is in use. Name is the
// profile's name, and empty for none. It is a plain string, so internal/tui
// imports no agent package and is given nothing else of the profile.
type AgentChangedMsg struct {
	Name string
}

// PatchLevelChangedMsg tells the status bar which patch level is in force: "ask",
// "edits", "files" or "all". It is a plain string, so internal/tui imports no
// policy package.
type PatchLevelChangedMsg struct {
	Level string
}

// BudgetMsg carries the estimated token count and model context window so the
// status bar can show the budget indicator. It crosses the TUI-implementation
// boundary as plain ints, so internal/tui imports no provider package.
type BudgetMsg struct {
	EstimatedTokens int
	ContextWindow   int
}

// TurnCompleteMsg closes a turn that finished normally. It carries no fields:
// the final assistant text and tool cards are already in the transcript.
type TurnCompleteMsg struct{}

// TurnErrorMsg reports a turn-level failure. Kind is a plain string such as
// "max_turns_exceeded" or "context_overflow". ui-spec §3.6. Kind and Message are
// sanitised as single lines when the card is stored; a sender need not clean them.
// Each line of the source text is cut at MaxRenderedLineWidth columns with a "⋯"
// (ui-spec §7.1), before the lines are joined with spaces.
type TurnErrorMsg struct {
	Kind    string
	Message string
	Detail  string
}

// TurnCancelledMsg reports that the user cancelled the in-flight turn.
type TurnCancelledMsg struct{}

// CompactingMsg indicates that compaction is in progress. It sets the status
// bar verb to "compacting". Sent before the model call begins.
type CompactingMsg struct{}

// SessionCompactedMsg indicates successful compaction. It sets SessionInfo.Compacted
// to true so the header shows "(compacted)".
type SessionCompactedMsg struct{}

// CommandOutputChunkMsg appends one chunk of output to a running command tool
// card. ID is the app-side tool ID that was sent with ToolStartedMsg.
type CommandOutputChunkMsg struct {
	ID    int64
	Chunk string
}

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
type StatusWarningMsg struct {
	Text string
}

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
// in a tea.Cmd. Err is non-nil when no new session was started; the old one
// is then still in place.
type NewSessionDoneMsg struct {
	Err error
}
