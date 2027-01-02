// Package event defines the plain values an App sends to whatever is showing
// its session: the TUI, or a headless frontend that writes them out as JSON.
//
// It is a leaf. It imports no package of ours. Its events are structs of
// strings, ints, floats, bools, []string and one time.Duration (frontend.go adds
// the frontend interfaces, ApprovalVerdict, a uint8, and ApprovalSource), so that a
// frontend can read every field without importing the UI, and so that the
// JSON shape of each event is fixed by the struct tags here. The tags are
// snake_case and are the contract: adding a field is not breaking.
//
// Each type says what the event means and when the app sends it. How the TUI
// draws one is the TUI's business and is described in internal/tui, which
// keeps a type alias for each of these under its older "Msg" name.
package event

import "time"

// ToolStarted announces that the app has begun running a tool. ID is the
// app's number for this tool run and ties the event to the ToolTarget,
// CommandOutputChunk and ToolCompleted events that follow for the same run.
// Name is the tool's name and Target a one-line description of what it acts on
// (a file path, a command line), which can be empty when the model's call had
// not yet been received in full: a ToolTarget then supplies it. Both can hold
// text the model wrote.
type ToolStarted struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Target string `json:"target"`
}

// ToolTarget supplies the target of a tool run once the complete call is
// known. A provider's start event can carry the call's name and no input, so a
// ToolStarted sent at that point has an empty Target. ID is the one the
// ToolStarted carried. The app sends it only when it has a non-empty target to
// give, so a call whose input names none produces no ToolTarget.
type ToolTarget struct {
	ID     int64  `json:"id"`
	Target string `json:"target"`
}

// ToolCompleted reports that a tool run has finished, with its result already
// flattened to plain values. ID is the run's ID from ToolStarted. OK is false
// when the tool failed; ErrorKind then names the class of failure (it is a
// stable word to compare, not text for a person) and ErrorMsg describes it.
// Summary is a short result line and Content the tool's full output, which
// Truncated marks as cut short by the tool. Name and Target repeat what the run
// began with. Elapsed is how long the run took. Name, Target, Summary, ErrorMsg
// and Content can hold text a model or a command wrote.
type ToolCompleted struct {
	ID        int64         `json:"id"`
	Name      string        `json:"name"`
	Target    string        `json:"target"`
	OK        bool          `json:"ok"`
	Summary   string        `json:"summary"`
	Content   string        `json:"content"`
	Truncated bool          `json:"truncated"`
	ErrorKind string        `json:"error_kind"`
	ErrorMsg  string        `json:"error_msg"`
	Elapsed   time.Duration `json:"elapsed_ns"`
}

// CommandOutputChunk is one piece of output from a command that is still
// running. ID is the run's ID from ToolStarted. Chunks are cut wherever the
// operating system cut the command's writes, so one can end in the middle of a
// character or a line. The complete output arrives in ToolCompleted.Content.
type CommandOutputChunk struct {
	ID    int64  `json:"id"`
	Chunk string `json:"chunk"`
}

// Error reports an infrastructure failure: something in Kirsch or the
// connection to the model broke, as opposed to a tool failing in a way the
// model could handle. Kind classifies it, Message says what happened in one
// line and Detail carries any further text.
type Error struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
	Detail  string `json:"detail"`
}

// Notice is a one-line message from the app about the session, such as a
// setting that changed or a turn that was cut off. It is not model output.
//
// BeforeTool is optional. When it is the ID of a ToolStarted already sent, the
// notice belongs just ahead of that tool's run; when it is zero, the notice
// belongs at the end of what has been sent so far. The cut-off notice uses it:
// the app learns why a reply stopped only at the end of the message, after the
// message's tool runs have started.
type Notice struct {
	Text       string `json:"text"`
	BeforeTool int64  `json:"before_tool"`
}

// ApprovalKindLoop is the Kind of an ApprovalRequested that asks whether a
// repeated tool call may run again. It is never offered a session grant.
const ApprovalKindLoop = "loop"

// ApprovalKindCommit is the Kind of an ApprovalRequested that asks whether the
// git_commit tool may make one commit. It is never offered a session grant: every
// commit asks.
const ApprovalKindCommit = "commit"

// ApprovalRequested says the app needs an answer before it goes on: a tool
// wants to run a command, apply a patch or make a commit, or the agent is
// repeating a call. ID identifies the request and is what the answer refers to.
// ToolID is the run it belongs to when it belongs to one, and zero otherwise.
// Kind is "command", "patch", ApprovalKindCommit or ApprovalKindLoop. For a
// commit, Description is the title ("Commit N files to <branch>"), Subject is
// "N files to <branch>" and Detail holds the message, the files, the files left
// out and the fixed notes, as the card shows them. In general Description is a
// short description of what is asked (a command's may span more than one line),
// and Subject a short form of what is asked (for example "2 files changed", or the start of
// a command line).
//
// Detail is further lines the app worked out for a person to read when they
// expand the request, such as a patch's files or a command's description and
// arguments. For a command, Argv is the full argument vector and GrantScope
// the prefix a session grant would cover; both are empty for a patch.
// CanApproveForSession says whether a session grant may be offered at all. For
// a patch, DiffFilename, DiffLines, DiffAdded and DiffRemoved describe the
// first file only: DiffLines are its hunks from the "@@" line on, with no
// "diff --git", "---" or "+++" header, and the counts are its added and
// removed lines.
type ApprovalRequested struct {
	ID                   int64    `json:"id"`
	ToolID               int64    `json:"tool_id"`
	Description          string   `json:"description"`
	Kind                 string   `json:"kind"`
	CanApproveForSession bool     `json:"can_approve_for_session"`
	Subject              string   `json:"subject"`
	Detail               []string `json:"detail"`
	GrantScope           string   `json:"grant_scope"`
	Argv                 []string `json:"argv"`
	DiffFilename         string   `json:"diff_filename"`
	DiffLines            []string `json:"diff_lines"`
	DiffAdded            int      `json:"diff_added"`
	DiffRemoved          int      `json:"diff_removed"`
}

// AssistantTextDelta is one fragment of the model's reply text as it streams.
// BlockID identifies the text block the fragment belongs to, and is only an
// identifier: two fragments with the same BlockID belong to one block, in the
// order they arrive. A frontend that wants whole blocks joins them.
type AssistantTextDelta struct {
	BlockID int64  `json:"block_id"`
	Delta   string `json:"delta"`
}

// ThinkingDelta is one fragment of the model's reasoning text as it streams,
// for a model that exposes it. BlockID identifies the thinking block as it does
// for AssistantTextDelta.
type ThinkingDelta struct {
	BlockID int64  `json:"block_id"`
	Delta   string `json:"delta"`
}

// Usage reports the tokens one model call used: those sent, those received,
// and the portions of the input read from and written to the provider's
// prompt cache. The app sends one each time the provider reports usage for a
// call.
type Usage struct {
	InputTokens      int `json:"input_tokens"`
	OutputTokens     int `json:"output_tokens"`
	CacheReadTokens  int `json:"cache_read_tokens"`
	CacheWriteTokens int `json:"cache_write_tokens"`
}

// SessionUsage reports cumulative token and cost totals for the session so far.
//
// CostState is "unknown" (no pricing figures), "flat" (a subscription) or
// "per_token" (charged by the token). CostUSD means something only for
// "per_token", where it is the sum of each call priced at its own model's
// rates.
//
// ModelKnown says whether the current model is in the model table. It is a
// separate signal from CostState: a known model can have unknown pricing, and
// only an unknown model runs on the conservative budget. Its zero value reads
// as unknown.
type SessionUsage struct {
	TokensIn   int     `json:"tokens_in"`
	TokensOut  int     `json:"tokens_out"`
	CacheRead  int     `json:"cache_read"`
	CacheWrite int     `json:"cache_write"`
	CostUSD    float64 `json:"cost_usd"`
	CostState  string  `json:"cost_state"`
	ModelKnown bool    `json:"model_known"`
}

// ModelChanged reports that the session now uses another main endpoint and
// model. Endpoint is the endpoint's name, Model the model's id and
// ContextWindow the model's context size in tokens.
type ModelChanged struct {
	Endpoint      string `json:"endpoint"`
	Model         string `json:"model"`
	ContextWindow int    `json:"context_window"`
}

// AgentChanged reports which agent profile is now in use. Name is the
// profile's name, or empty for none.
type AgentChanged struct {
	Name string `json:"name"`
}

// Budget reports how much of the model's context window the conversation is
// estimated to fill: EstimatedTokens of ContextWindow. The app sends it when
// it recomputes the estimate.
type Budget struct {
	EstimatedTokens int `json:"estimated_tokens"`
	ContextWindow   int `json:"context_window"`
}

// TurnComplete reports that the app is idle again after a request that ended
// without an error or a cancel. It has no fields. It ends a turn that ran to
// the end, the reply and the tool runs having been reported as they happened.
// It also ends a request the app refused before any turn began, when the cost
// cap is reached: a Notice then TurnComplete, and no turn started. It is the
// last event of the turn or request that ended this way, except that a failure
// to flush the session log can send an Error after it.
type TurnComplete struct{}

// TurnError reports that a request ended with a failure. Kind is a plain word.
// "max_turns_exceeded" is a turn that started and failed. "busy", "config",
// "auth", "session_store" and "provider" are a request refused before any turn
// began. "context_overflow" is both: the app sends it before the turn starts
// when compaction cannot make the request fit (or fails), and inside a turn
// when the provider reports the overflow. Message says what happened in one
// line and Detail carries any further text. It is the last event of the turn or
// request that ended this way, except that a failure to flush the session log
// can send an Error after it.
//
// So a TurnError is not one per started turn, and its Kind does not always say
// whether a turn started. A consumer that counts turns must not count them from
// TurnComplete, TurnError or TurnCancelled events by kind. The app numbers a
// turn when it starts, at the point it records the turn's start in the session
// log, and that count is the one to use.
type TurnError struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
	Detail  string `json:"detail"`
}

// TurnCancelled reports that a request was cut short on request. It has no
// fields. It ends a turn that was cancelled while it ran, or that stopped
// because the user rejected a repeated call (a Notice comes first), and it
// also ends a compaction that was cancelled before the turn began. It is the
// last event of the turn or request that ended this way, except that a failure
// to flush the session log can send an Error after it.
type TurnCancelled struct{}

// Compacting reports that the app is summarising the conversation to free
// context. It has no fields and is sent before the model call that does the
// summary begins; SessionCompacted follows when it succeeds.
type Compacting struct{}

// SessionCompacted reports that the conversation was summarised and replaced
// by the summary. It has no fields.
type SessionCompacted struct{}

// StatusWarning reports a condition that stays true for the whole session and
// that the operator should keep in view, such as another Kirsch running in the
// same project. Text says what it is. Unlike a Notice, it is not tied to a
// point in the turn.
type StatusWarning struct {
	Text string `json:"text"`
}

// AssistantText is one piece of the model's reply, whole, as a headless
// frontend writes it: the deltas of one text block joined together. BlockID
// is the AssistantTextDelta block it came from. A block can produce more than
// one AssistantText, when another event is written between two of its deltas;
// joining those in order gives the block. The last one written in a run holds
// the model's closing reply.
type AssistantText struct {
	BlockID int64  `json:"block_id"`
	Text    string `json:"text"`
}

// ApprovalDenied records that a headless frontend refused an
// ApprovalRequested without asking anyone. ID is the request's ID, Source says
// who refused it (the value of an ApprovalSource: "policy-file" or "decider")
// and Reason says why. It is written after the request it answers, so a
// consumer reads a request and then its answer.
type ApprovalDenied struct {
	ID     int64  `json:"id"`
	Source string `json:"source"`
	Reason string `json:"reason"`
}

// ApprovalGranted records that a headless frontend approved an
// ApprovalRequested once, without asking anyone: the counterpart of
// ApprovalDenied, so a consumer reads every request followed by exactly one
// answer line. ID is the request's ID, Source says who approved it (the value
// of an ApprovalSource) and Reason says why. A frontend writes it only after the
// line is queued, and an approval whose line cannot be queued is denied instead.
type ApprovalGranted struct {
	ID     int64  `json:"id"`
	Source string `json:"source"`
	Reason string `json:"reason"`
}

// SessionStarted opens a headless run's stream: which session this is, the
// endpoint and model it will use, and the version of Kirsch running it. The
// driver, not the app, sends it.
type SessionStarted struct {
	SessionID string `json:"session_id"`
	Endpoint  string `json:"endpoint"`
	Model     string `json:"model"`
	Version   string `json:"version"`
	// Shadow is true for a shadow run, in which patches are recorded as
	// PatchProposed events and never applied. It is always written, false
	// included.
	Shadow bool `json:"shadow"`
	// Worktree names the linked worktree the run uses (m8-d5). It is nil, and the
	// key is omitted, for a run with no worktree, so the line of such a run is
	// what it was before the field existed.
	Worktree *WorktreeInfo `json:"worktree,omitempty"`
}

// WorktreeInfo is the linked worktree a run uses, as SessionStarted carries it.
// Path is relative to the main checkout's root and slash-separated: the absolute
// path is never part of the stream (it goes to standard error only). Base is the
// first 12 hex digits of the base commit id, and Created is true when this run
// made the worktree.
type WorktreeInfo struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Branch  string `json:"branch"`
	Base    string `json:"base"`
	Created bool   `json:"created"`
}

// SessionEnded closes a headless run's stream. Status says how the run ended
// and Turns how many turns it ran. Proposed is the number of PatchProposed
// events the run wrote, 0 outside a shadow run; a consumer that lost a line can
// compare it with the count it saw. The driver, not the app, sends it, after
// the last turn has finished.
type SessionEnded struct {
	Status   string `json:"status"`
	Turns    int    `json:"turns"`
	Proposed int    `json:"proposed"`
}

// PatchProposed records a patch a shadow run validated, had approved and did
// not apply. N is the proposal's number in the run, from 1. Call is the
// provider's id for the apply_patch call, empty when unknown. Description is the
// model's description of the patch. Paths, Ops, OldPaths and AfterSHA256 hold
// one entry per change, in patch order: the workspace-relative path, the
// operation ("create", "modify", "delete" or "rename"), the rename source or "",
// and the SHA-256 of the content the change would leave or "" for a delete.
// Added and Removed count the diff's added and removed lines. Moves has one
// text per hunk applied away from its declared position. Overlaps holds the
// numbers of the earlier proposals that touch a file this one touches, each as a
// decimal string, because an event holds no list of ints. Diff is the diff the
// model sent, as the frontend writes it: scrubbed of terminal escapes, with CRLF
// turned into LF and other control characters replaced, so it equals the exact
// diff only when the diff held none. DiffBytes and DiffSHA256 are the size and
// SHA-256 of the exact diff, so a consumer that finds the hash of Diff differs
// reads the exact diff from the session file. Every field is always written. The
// app sends it after the session file holds the line.
type PatchProposed struct {
	N           int      `json:"n"`
	Call        string   `json:"call"`
	Description string   `json:"description"`
	Paths       []string `json:"paths"`
	Ops         []string `json:"ops"`
	OldPaths    []string `json:"old_paths"`
	AfterSHA256 []string `json:"after_sha256"`
	Added       int      `json:"added"`
	Removed     int      `json:"removed"`
	Moves       []string `json:"moves"`
	Overlaps    []string `json:"overlaps"`
	Diff        string   `json:"diff"`
	DiffBytes   int      `json:"diff_bytes"`
	DiffSHA256  string   `json:"diff_sha256"`
}

// Nudge says a turn ended with text only while applied patches had no command
// run after them (m8-d8). Reason names the case and is always
// "unverified_patches" today. Patches is how many patches were applied since the
// last command that ran to an exit, 1 or more. Command is the argv of the
// operator's configured test command (the global [verify] test_command), or an
// empty list when none is set. Every field is always written. It is a note for
// the person or the consumer of a run: nothing runs, no model turn starts and no
// exit code changes because of it, and the model is not told it was sent. It
// arrives after the reply's final text and usage and before TurnComplete. The
// text a frontend shows for it is the frontend's own; the event carries facts
// only.
type Nudge struct {
	Reason  string   `json:"reason"`
	Patches int      `json:"patches"`
	Command []string `json:"command"`
}
