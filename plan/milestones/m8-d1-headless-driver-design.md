# m8-d1: Headless driver, seam design

Status: design for review (revised after review 2). No Go code is written by this
document. Step 3 of the mission implements it, as steps 3a and 3b (section 6).

Done-when, from `milestone-8.md` (m8-d1):

1. `app` runs a session through a `Frontend` interface, and the TUI implements it.
2. A JSON frontend writes one event per line to stdout and reads nothing.
3. An import test proves no `tui` import.

m8-d2 (`kirsch run`) builds on this with the JSON frontend, exit codes 0, 2, 3, 4,
5 and 130, and a final report taken from the last `text` event. m8-d3 adds the
approval policy file. Until m8-d3, a headless approval request is denied, and
the interactive auto-approval settings are ignored (section 2.3).

## 0. What the code does today (verified)

- `internal/app/app.go` is 5,000-odd lines and imports `internal/tui`. `tui.` appears on
  117 lines of it.
- Every message the app sends to the UI is a `tea.Msg` (`any`) built from a `tui`
  type in `internal/tui/messages.go`. Three senders feed one outbox:
  `send` (app.go:3235), `sendAsyncSequence` and `sendAsyncSequenceFenced`
  (app.go:3279, 3293), both through `sendSequence` (app.go:3300).
- All of them end in one function, `deliverOne` (app.go:3319): it calls
  `a.sendFn` (set by tests through `SetSendFn`, app.go:3345) or
  `a.program.Send` (set by `Attach`, app.go:1153). `a.program` is read in
  exactly three places: app.go:3236, 3304 and 3324. Delivery is already a
  single seam; generation fencing, ordering and the outbox live above it and
  stay untouched.
- Two facts about that delivery path bind the headless design (section 3.3).
  `deliverIfCurrent` holds `genMu.RLock` across the whole `deliver` call
  (app.go:3113-3120), so a `Send` that never returns holds a read lock for as
  long as it hangs. And `drainOutbox` checks `rootDone` only before it delivers
  an item (app.go:3197-3200), so a cancelled root context cannot interrupt a
  `Send` already in progress. `send` (app.go:3235) blocks its caller, a tool
  goroutine, until its item is delivered, dropped or the root context ends
  (app.go:3241-3244). The only writer of `genMu` is `bumpGeneration`
  (app.go:3102), called from `NewSession` (app.go:1815), which a headless run
  never calls.
- Approval: `askApproval` (app.go:4067) records the approval, sends an
  `ApprovalRequestedMsg`, and blocks on `app.decision`. The TUI answers through
  `App.Resolve` (app.go:4101). Two callers build the message: `App.Request`
  (app.go:4002; its `askApproval` call is at app.go:4042) and
  `toolExecutor.ApproveLoop` (app.go:380; the message is built at app.go:387 with
  kind `tui.ApprovalKindLoop` at app.go:389).
- **Auto-approval paths that skip the card** (section 2.3):
  `RequestToolApproval` (app.go:4185) answers a patch through `decidePatch` with
  no card when `policy.patch_approval` and `patch_auto_paths` allow it
  (app.go:4189-4196, patch_level.go:428-449). `Policy.ForCommandIn`
  (policy.go:179; `ForCommand` at policy.go:167 calls it) allows an allowlisted
  command, a command covered by a session grant, or any command at all when
  command approval is not required. Deny entries are checked first in both.
- The tui messages a headless run needs (listed in section 3) carry only plain
  values: strings, ints, floats, bools, `[]string` and one `time.Duration`
  (`ToolCompleted.Elapsed`, tui/messages.go:68). A few others do not:
  `ApprovalResolvedMsg` holds a `tui.ApprovalOutcome`, `TranscriptLoadedMsg`
  holds `[]tui.Item`, `DiffResultMsg` holds `tui.DiffResult`, `CopyResultMsg`
  holds `clipboard.Result`.
- The sanitiser is `tui.Sanitize`, `SanitizeLines` and `SanitizeSingleLine`
  (transcript.go:540, 561, 592). It depends on `clipboard.StripANSI`, `runewidth`,
  `lastNonEmptySegment` (transcript.go:605), `expandTabs` (transcript.go:616),
  `replaceControls` (transcript.go:643), `capWidth` (transcript.go:658) and
  `MaxRenderedLineWidth` (styles.go:37). The helpers have other callers in tui:
  `expandTabs` at userblock.go:101, view.go:213 and commands_test.go:756, 786,
  799; `replaceControls` at markdown.go:601, 626 and 656. `lastNonEmptySegment`
  and `capWidth` are used only by `Sanitize`.
- `internal/arch/imports_test.go` holds a `forbidden` map keyed by package, with
  an exact-match `allowed` map for exceptions. It checks direct imports of each
  guarded package, its in-package tests and its external tests.
- A type alias changes what `%T` prints, and committed test data holds `%T`
  output. See section 6.1: there are exactly two non-Go files, and a handful of
  Go expectations.

## 1. Where the event types live: decision

**A new leaf package `internal/event`, with `tui` type aliases for the moved types.**

Rejected options:

- *Keep the tui types and adapt them in a frontend.* The JSON frontend would
  have to import `tui` to type-switch on `tui.NoticeMsg`, so "no tui import"
  cannot hold for it.
- *Move every message out of `tui`, and drop `tui` from `app`.* This is a rewrite
  of about 117 lines in app.go plus about 40 test files, and it drags in
  `tui.Item`, `tui.Status`, `tui.DiffResult`, `transcriptToItems` and the resume
  path. It is more than one reviewed step and is not needed for the headless
  path (section 7).

How the alias route works:

- `internal/event` defines the plain structs, with the docblocks moved over. The
  names drop the `Msg` suffix: `event.Notice`, `event.ToolStarted` and so on.
- `internal/tui/messages.go` keeps each name as an alias:
  `type NoticeMsg = event.Notice`. A Go alias is the same type, so every
  `tui.NoticeMsg{...}` literal in app.go and in tests compiles unchanged, and the
  type switches in `tui/update.go` match unchanged. The TUI renders exactly what
  it rendered before: every rendered golden and screen capture stays
  byte-identical. **Two non-rendered files do change, because they hold Go type
  names that `%T` prints: see section 6.1.**
- Only messages whose fields are all plain values move. Twenty types:
  `ToolStarted`, `ToolTarget`, `ToolCompleted`, `CommandOutputChunk`, `Error`,
  `Notice`, `ApprovalRequested` (with the `ApprovalKindLoop` constant),
  `AssistantTextDelta`, `ThinkingDelta`, `Usage`, `SessionUsage`, `ModelChanged`,
  `AgentChanged`, `Budget`, `TurnComplete`, `TurnError`, `TurnCancelled`,
  `Compacting`, `SessionCompacted`, `StatusWarning`.
- Everything else stays in `tui`: `WorkspaceInfoMsg`, `OnboardingStateMsg`,
  `QuotaGaugeMsg`, `StatusInfoMsg`, `ApprovalResolvedMsg`, `DiffResultMsg`,
  `CopyResultMsg`, `TranscriptLoadedMsg`, `ManualCompactMsg`, `NewSessionDoneMsg`,
  `PatchLevelChangedMsg` and `OnboardingClearMsg`. They are UI chrome and the JSON frontend
  ignores them (section 3).

**Which package must not import `internal/tui`:** `internal/event`,
`internal/textsafe` and the new `internal/jsonfe`, and none of them may reach it
transitively. `internal/app` still imports `tui` after m8-d1. That is a stated
limit of this deliverable, not a hidden one: see section 7 and open question 2.

**The sanitiser helpers move, and export, so the control-character filter exists
once.** They go to a new leaf `internal/textsafe`, which exports:

| Export | From | Used by |
|---|---|---|
| `IsControl(r rune) bool` | the predicate inside `replaceControls` (C0, DEL, C1, U+FFFD, bidi controls) | `ReplaceControls`, `Clean` |
| `ReplaceControls(s string) string` | `replaceControls` | tui/markdown.go:601, 626, 656; `Sanitize` |
| `ExpandTabs(s string) string` | `expandTabs` | tui/userblock.go:101, tui/view.go:213, commands_test.go; `Sanitize` |
| `Sanitize`, `SanitizeLines`, `SanitizeSingleLine` | transcript.go:540, 561, 592 | tui (wrappers), `tui.Sanitize*` callers |
| `MaxRenderedLineWidth` | styles.go:37 | tui (`styles.go` re-exports it) |
| `Clean(s string) string` | new, section 3.5 | `jsonfe` |

`lastNonEmptySegment` and `capWidth` move too, unexported, because only `Sanitize`
uses them. tui calls the textsafe exports at every site above, and `tui` keeps
`Sanitize`, `SanitizeLines`, `SanitizeSingleLine` and `MaxRenderedLineWidth` as
one-line wrappers or aliases, so no other call site changes. `textsafe` may import
`internal/clipboard` (for `StripANSI`) and nothing else of ours. One detail to
confirm in step 3a: `capWidth` calls tui's `cellWidth`, which strips SGR first.
After `StripANSI` has run on the same string that strip is a no-op, so `textsafe`
uses `runewidth.StringWidth` directly; the existing tui sanitise tests, and the
rendered goldens, must pass unchanged to show it.

## 2. The Frontend interface

### 2.1 The interfaces

In `internal/event/frontend.go`:

```go
// Frontend is where an App sends what it wants shown: one value per call,
// in the order the app's outbox delivers them.
type Frontend interface {
    // Send delivers one event. The app calls it from its outbox goroutine only,
    // never concurrently with itself and never from the event loop. It must not
    // call back into the App, and it must return in bounded time: a Send that
    // hangs holds the app's generation read lock and blocks every tool goroutine
    // waiting on delivery (section 3.3). Values it does not know are ignored.
    Send(msg any)
    // Close is called once, after the last Send, by App.CloseFrontend. A frontend
    // with buffered output flushes it. It returns the first error the frontend
    // latched, or nil. It must return in bounded time. It does not stop the App.
    Close() error
}

// ApprovalDecider is implemented by a frontend that answers approvals itself
// instead of showing a card.
type ApprovalDecider interface {
    // Decide is called after the ApprovalRequested event has been handed to
    // Send, and returns the answer. It must not block on output.
    Decide(req ApprovalRequested) ApprovalDecision
}

// HeadlessFrontend is a Frontend that also decides approvals. It is the only
// kind of frontend App.SetHeadless accepts (section 2.4).
type HeadlessFrontend interface {
    Frontend
    ApprovalDecider
}

// ApprovalDecision is a headless frontend's answer to one approval.
type ApprovalDecision uint8

const (
    ApprovalDeny ApprovalDecision = iota // zero value: the restrictive default
    ApprovalOnce
    ApprovalSession
)
```

`Send(msg any)` takes `any` on purpose. `tea.Msg` is `any`, and the app's outbox
already holds `tea.Msg`, so the type of the hand-off does not change and the
fence/ordering code in app.go is untouched.

There is no `FuncFrontend`. `SetSendFn` (app.go:3345) stays exactly as it is, a
test hook that holds a `func(any)` in `a.sendFn`; `deliverOne` tries `sendFn`
first and `fe.Send` second, as today. Nothing builds a frontend from a function,
so the first draft's claim that `SetSendFn` "builds a `FuncFrontend`" is dropped.

There are no session start and end methods. The TUI's session lifetime is the
Bubble Tea program, and the headless driver (m8-d2) owns its own. Both are events
instead: `event.SessionStarted{SessionID, Endpoint, Model, Version string}` and
`event.SessionEnded{Status string; Turns int}` are defined in `internal/event`.
The driver queues them through `App.SendEvent(msg)` (in `headless.go`, a thin
wrapper over `sendAsyncSequence`), so they stay in order with every other event
and `Send` keeps its one-caller guarantee. The TUI never receives them.

### 2.2 How the TUI implements it, with no visible change

`internal/tui/frontend.go` adds `func NewFrontend(p *tea.Program) event.Frontend`.
It is a struct whose `Send` is `p.Send(msg)` and whose `Close` returns nil. In
`app.go`:

- the `program *tea.Program` field (app.go:558) becomes `fe event.Frontend`;
- `Attach(p *tea.Program)` keeps its signature and does
  `a.fe = tui.NewFrontend(p)`, so `cmd/kirsch/main.go:645` and every test call
  stay as they are;
- `SetSendFn` keeps its signature and field. `deliverOne` keeps its two-way shape:
  `sendFn` first (tests), then `fe.Send`;
- the three `a.program == nil` checks become `a.fe == nil`.

The app code that produces messages does not change at all.

### 2.3 Approval through the interface

`askApproval` gets one addition, after the existing `a.send(a.turnGen(ctx), msg)`:

```go
if d := a.decider; d != nil {
    a.Resolve(id, approvalOutcomeFor(d.Decide(msg))) // msg is the event.ApprovalRequested
}
```

`a.decider` is a field set once by `SetHeadless` (section 2.4), not a type
assertion on `a.fe`, so a wrapper frontend cannot lose it. `Resolve` is
non-blocking and idempotent (app.go:4101), and `app.decision` is already
registered by then, so the select below it returns at once. The TUI path leaves
`a.decider` nil, so it is byte-for-byte what it is now. `ApproveLoop` goes through
the same function: a headless denial rejects the loop, and the turn ends as
`TurnCancelled` after the existing "turn stopped" notice.

**Mapping, closed (W4).** `approvalOutcomeFor` (in headless.go) is a `switch` with
no numeric cast:

```go
switch d {
case event.ApprovalOnce:    return ApprovalOutcomeOnce
case event.ApprovalSession: return ApprovalOutcomeSession
case event.ApprovalDeny:    return ApprovalOutcomeDeny
default:                    return ApprovalOutcomeDeny // any other value is a denial
}
```

`ApprovalOutcomeOnce` is the zero value of `ApprovalOutcome` (`iota`, app.go:258),
which is an allow, so an unmapped value that fell through to a zero would allow.
The explicit `default` and the lack of casts are what prevent that. A test calls
it with `ApprovalDecision(0xff)` and with `ApprovalDecision(3)` (the first
value past `ApprovalSession`) and requires `ApprovalOutcomeDeny` for both, plus
the three known values mapping to their outcomes.

**Headless ignores the interactive auto-approval settings until m8-d3.** This is
the restrictive default, and it is listed for the operator (open question 1). In a
headless run, until m8-d3 replaces it with the policy file, Kirsch ignores
`policy.patch_approval`, `policy.patch_auto_paths`, `policy.allow`, a trusted
project's allow entries, `require_approval_for_patches` = false,
`require_approval_for_commands` = false and every session grant. Every patch and
every command that no deny entry refuses reaches `Decide`, which denies it. Deny
entries still apply first, because they sit ahead of everything else in
`ForCommandIn` and in the patch path, and no flag below touches them.

Where the switch lives: **in the policy flags, which the App already has.**
`agent.PolicyFlags` (agent/profile.go:100-107) has the four fields a headless run
needs, and `Profile.Tighten` (profile.go:113) already sets them for the careful
and read-only agent presets: patches ask at every level, commands ask,
session grants are off, the allowlist is off. The change:

- `App.configPolicyFlags` (agent_profile.go:92) returns that same strict set when
  `a.headless` is true (a new `atomic.Bool`, set by `SetHeadless`). Every later
  policy build, including those an agent profile triggers through
  `effectivePolicyFlags` and `applyPolicyFor` (agent_profile.go:207, 218), starts
  from the strict set, and `Tighten` only tightens, so a profile switch cannot
  loosen it.
- `SetHeadless` then calls `applyPolicyFor` with the active profile so the policy
  is rebuilt at once, with no grants.
- Belt and braces: `patchAutoBlocked` (patch_level.go:456) also returns true when
  `a.headless` is set, so `decidePatch` cannot auto-approve even if some path
  built a loose policy. (`RequestToolApproval` reads the level only through
  `decidePatch`.)

Tests, all in `internal/app`, in a new `headless_policy_test.go`:

1. With the config holding `patch_approval = "auto"`, `patch_auto_paths` covering
   the test file, `policy.allow = ["ls"]`, both `require_approval_*` false and a
   session grant already recorded, call `SetHeadless(stub)` and check that
   `policy().ForCommand(["ls"])` is `DecisionAskUser`, a patch description is
   `DecisionAskUser`, and `Grants()` is empty.
2. The same config, driven end to end: `RequestToolApproval` for a patch that
   `patch_auto_paths` would have approved calls the stub's `Decide` exactly once
   and returns `DecisionDeny`; `Request` for an allowlisted command does the same.
3. A deny entry still wins: a command that matches a deny entry returns
   `DecisionDeny` from `ForCommand` with no `Decide` call.
4. A control: with `Attach` instead (interactive), the same config still
   auto-approves, so the headless switch, not the config, made test 2 deny.
5. An agent profile switch under headless (default preset) leaves test 1's
   assertions true.

### 2.4 Who can start a headless run, and the type that enforces a decider (W5)

`internal/app/headless.go` adds:

```go
// SetHeadless connects a headless frontend. It must be called before the first
// turn, as Attach is. It returns an error if a frontend is already connected.
func (a *App) SetHeadless(fe event.HeadlessFrontend) error
```

It sets `a.fe = fe`, `a.decider = fe` and `a.headless`, and rebuilds the policy as
section 2.3 says. There is no `SetFrontend(event.Frontend)`: an interactive
frontend arrives only through `Attach`. A headless run therefore cannot start
without something that implements `Decide`, and the compiler checks it. A m8-d2
wrapper around `jsonfe` (a `Frontend` that forwards `Send` and `Close` to an inner
one) does not compile against `SetHeadless` unless it also forwards `Decide`, so
a wrapper cannot silently drop the decider. Because `a.decider` is stored at
`SetHeadless` time and not recovered by assertion on each approval, a wrapper
that does forward `Decide` keeps working through any further wrapping.
A test, `TestSetHeadlessRequiresDecider`, is a compile-time assertion
(`var _ event.HeadlessFrontend = (*jsonfe.Frontend)(nil)`) plus a runtime test that
a second `SetHeadless` or a `SetHeadless` after `Attach` returns an error.

### 2.5 Who closes the frontend, and when (W2)

`App.CloseFrontend() error` in headless.go. The caller is the headless driver
(m8-d2), once, after it has finished producing: the last turn has returned and no
tool goroutine is running (`inFlight` is zero, which `RunTurn` and its turn
context guarantee when `Submit`'s goroutine has returned). The TUI never calls it
(`tea.Program.Run` owns that lifetime). The sequence inside:

1. `a.out.wg.Wait()` waits for the drain goroutine to exit. The drain goroutine
   exits only when it finds the queue empty (app.go:3182-3191), so after this
   everything queued has been delivered or, once the root context is cancelled,
   discarded. Callers must have stopped producing before calling it: an `enqueue`
   after `Wait` has begun can start a new drain goroutine that the wait does not
   cover, so `CloseFrontend` documents that precondition and the driver meets it
   by waiting for its turn goroutine first. (`CloseFrontend` also sets a
   `closing` flag that `enqueue` consults, so a late sender is dropped, not
   delivered to a closed frontend.)
2. `sync.Once` around `a.fe.Close()`, so a second call returns the first call's
   result and a `Frontend` sees `Close` once.
3. It returns `Close`'s error.

**Text flush.** The coalescing buffer (section 3.4) is flushed by `Close`, before
it returns, as the last write. It is also flushed when an emitted event arrives
or a text block changes, so a run that ends normally gets its last `text` line
from the `turn_complete` flush and a run that ends by SIGINT gets it from `Close`.

**Close on SIGINT.** m8-d2 cancels the root context on SIGINT, the outbox discards
what is queued, and the driver calls `CloseFrontend`. `jsonfe.Close` is bounded
(section 3.3), so the driver reaches its exit-130 path in at most the close
timeout, even when the output is stalled.

## 3. The JSON frontend

Package `internal/jsonfe`. It imports `encoding/json`, `errors`, `io`, `reflect`,
`sync`, `time`, `internal/event` and `internal/textsafe`, and nothing else of ours.

```go
func New(w io.Writer, opts ...Option) *Frontend  // *Frontend implements event.HeadlessFrontend
```

Options: `WithWriteTimeout(d)` (default 30s, section 3.3) and
`WithCloseTimeout(d)` (default 5s).

**Reads nothing.** The only input to `New` is an `io.Writer`. The package does not
import `os` or `bufio`. A test parses the package's non-test files with `go/parser`
and fails on either import, so a future `os.Stdin` read cannot be added silently.

### 3.1 Line shape

One JSON object per line, UTF-8, `\n`-terminated:

```json
{"type":"notice","seq":3,"data":{"text":"..."}}
```

- `type`: the event name from the table below.
- `seq`: starts at 1 and rises by 1 for each line written, so a consumer detects a lost
  line. No timestamp in m8-d1: it keeps the output deterministic, and m8-d2 can add one.
- `data`: the event's fields, as an object, snake_case. Always present, `{}` if the
  event has none.

The event structs in `internal/event` carry the `json` tags directly. They are
plain exported structs, with no interfaces, maps, pointers or unexported fields.
Their fields are strings, ints, floats, bools, `[]string` and `time.Duration`
(`ToolCompleted.Elapsed`, tagged `elapsed_ns`; `Duration` encodes as an int64
nanosecond count). The plain-structs test allows exactly those kinds. That is what
lets m8-d11 generate the schema docs by reflecting over `internal/event` and
`jsonfe`'s name table. `jsonfe` holds that table as one exported
`var Types = []TypeEntry{...}` of `{Type string; Event any}` (zero values), which
doubles as m8-d11's input. Escaping is done by `encoding/json` with
`SetEscapeHTML(false)`, so a `<` stays readable.

**Events emitted** (`type` : Go type):

| `type` | Go type | Notes |
|---|---|---|
| `session_started` | `event.SessionStarted` | sent by the driver (m8-d2) |
| `session_ended` | `event.SessionEnded` | sent by the driver (m8-d2) |
| `text` | `event.AssistantText` (new) | `{block_id, text}`: see section 3.4 |
| `tool_started` | `event.ToolStarted` | |
| `tool_target` | `event.ToolTarget` | |
| `tool_output` | `event.CommandOutputChunk` | |
| `tool_completed` | `event.ToolCompleted` | `elapsed_ns` int |
| `approval_requested` | `event.ApprovalRequested` | |
| `approval_denied` | `event.ApprovalDenied` (new) | `{id, reason}`; written by `Decide` |
| `notice` | `event.Notice` | |
| `warning` | `event.StatusWarning` | |
| `error` | `event.Error` | |
| `turn_error` | `event.TurnError` | |
| `turn_complete` | `event.TurnComplete` | |
| `turn_cancelled` | `event.TurnCancelled` | |
| `usage` | `event.Usage` | |
| `session_usage` | `event.SessionUsage` | |
| `model_changed` | `event.ModelChanged` | |
| `compacting`, `compacted` | `event.Compacting`, `event.SessionCompacted` | |
| `activity`, `context_added`, `read_only` | section 5 | |

**Not emitted:** `ThinkingDelta` (reasoning text is not part of the contract; a
later deliverable can add it behind a flag), `Budget`, `AgentChanged` and every
tui-only message (onboarding, quota gauge, status info, workspace info, diff,
copy, transcript load, manual compact, new-session). `Send` drops any value not in
the table without error.

### 3.2 Approvals are denied and recorded

`Decide` always returns `ApprovalDeny` in m8-d1, and writes `approval_denied` with
the reason `no approval policy (headless default)`. The `approval_requested` line
was queued before `Decide` is called, because `askApproval` sends first and
`send` waits for delivery. m8-d3 changes only `Decide`: it consults the policy file
and can return `ApprovalOnce`. m8-d2 counts `approval_denied` lines to choose exit
code 4.

**Orphan denial.** `askApproval` can reach `Decide` without the request having been
delivered: `send` also returns when the root context ends or the fence drops the
item. `jsonfe` records each `ApprovalRequested.ID` it wrote in `Send`. `Decide` for
an ID it has not seen returns `ApprovalDeny` and writes **no** `approval_denied`
line, so a consumer never reads a denial for a request it never saw, and
m8-d2's count of `approval_denied` lines still equals the count of denied
`approval_requested` lines. It is only reachable during shutdown, when the turn is
being cancelled anyway.

### 3.3 A stalled writer: fail fast, end the run (W1)

An `io.Writer` cannot be interrupted, so a consumer that stops reading a pipe
stalls `Write` for good. The policy is the restrictive one: **a stall ends the run
with an error. It never hangs, and it never drops lines silently.** Lines are not
dropped and the run continued, because a consumer that has lost a line cannot
trust the stream, and `seq` would then carry a gap the run did not intend.

How it works:

- `Send`, `Decide` and `Close` do not call `w.Write`. A single writer goroutine
  does, one `Write` per line, in order. Each line is encoded, given its `seq`
  and put on a bounded queue (256 lines) under one mutex, so order and `seq` are
  fixed at enqueue time and a line is never split.
- `Send` puts a line on the queue. When the queue is full it waits at most the
  write timeout (default 30s). If the timeout passes, or `Write` returns an error,
  the frontend **latches** the first such error (`ErrWriterStalled` for a
  timeout, the `Write` error otherwise) and from then on writes nothing:
  every later `Send` returns at once.
- The latched error is **returned by `Close`**, as the first error only.
- `Frontend.Failed() <-chan struct{}` closes when the error is latched. The
  m8-d2 driver watches it and cancels the root context, which discards the rest
  of the outbox, then exits with an output-error code. (The exit code is m8-d2's
  to pick, outside the codes 0, 2, 3, 4, 5 and 130 that the milestone lists, or
  under one of them: m8-d2 decides.)
- `Decide` never blocks on the writer: it puts its `approval_denied` line on the
  queue without waiting (a full queue latches the failure instead) and returns
  `ApprovalDeny` at once. The answer does not depend on the write.
- `Close` signals the writer goroutine to drain what is queued and waits at most
  the close timeout (default 5s). On timeout it returns the latched error (or
  `ErrWriterStalled` if none was latched yet) and abandons the writer goroutine,
  which may be stuck inside `Write`. The process is about to exit, so the leak is
  accepted and said so in the docblock. `Close` therefore cannot hang on a
  stalled writer, and SIGINT reaches exit code 130 in at most the close timeout.
- What the stall costs the rest of the app: a `Send` that waits holds
  `genMu.RLock` (app.go:3113-3120) and, through `send`, its tool goroutine (the
  one that called it). With the bound, that is at most one write timeout per
  stall, and after the latch every `Send` returns at once, so the outbox
  drains. No `bumpGeneration` can be waiting for the write lock, because a
  headless run never calls `NewSession`. A `Send` already blocked when the root
  context is cancelled is not interrupted by `drainOutbox` (app.go:3197-3200
  checks only before delivery); the write timeout is what ends it. That is the
  reason the timeout exists, and it is a test (below).

Tests: a writer that blocks forever makes `Failed()` close within the write
timeout (the test sets 50ms), `Close` returns `ErrWriterStalled` within the close
timeout, a later `Send` returns at once, and `Decide` returns `ApprovalDeny` while
the writer is blocked; a writer that returns an error on its second line makes
`Close` return that error and the first line is intact; all under `-race`.

### 3.4 Text is coalesced

m8-d2 takes the final report from "the last text event". The app sends text as
deltas, so the last delta would be a fragment. The JSON frontend therefore
buffers `AssistantTextDelta` by `BlockID` and writes one `text` line with the whole
block. The flush rule: it flushes when an **emitted** event is written (any type in
the table, including `approval_denied` from `Decide`), when a delta for a
different block arrives, and in `Close`. A value that is dropped (`ThinkingDelta`,
`Budget`, a tui-only message) never flushes, so a block is not split by an event
the consumer will never see. The last `text` line is then the complete last
block. This is the contract m8-d2 relies on, and `jsonfe` has a test for it,
including the dropped-type case.

### 3.5 Text fields: send the text with its control characters cleaned, not the TUI's rendering (W7)

**Decision: option (ii), with a small cleaner.** `jsonfe` does not apply
`textsafe.Sanitize`. Every string field goes through one new function,
`textsafe.Clean`, which:

1. strips ANSI escape sequences (`clipboard.StripANSI`),
2. turns CRLF into LF,
3. replaces every other control character with `·`, using the same
   `IsControl` predicate as the TUI (C0 other than `\n` and `\t`, DEL, C1,
   U+FFFD, the bidi controls), and
4. keeps `\n` and `\t`, and does nothing else.

Why not option (i), `Sanitize`: it is the TUI's view of text, and it is lossy for
a program. It expands tabs to spaces, collapses a `\r` run to its last segment,
and cuts any line past `MaxRenderedLineWidth` with `⋯`. The final report in m8-d2
and the `diff_lines` and `tool_output.chunk` that a consumer parses must not lose
their tabs or have a long line truncated. A program reading the report is not
limited by a terminal's width.

Why not raw text with no cleaning: the line is safe on the wire, because
`encoding/json` writes ESC as `\u001b`, but the usual consumer is
`kirsch run | jq -r .data.text`, and `jq -r` decodes the escape and writes a real
ESC byte to the operator's terminal. Model- and tool-written text can hold
terminal escapes. The ANSI strip and the control replacement close that, at the
cost of the byte values `Clean` replaces. That cost is the one documented loss:
colour codes in tool output, and control and bidi characters, do not survive.

The contract that m8-d11's schema docs must state: *string fields hold the text as
written, with terminal escape sequences removed and other control characters
replaced by `·`; tabs and newlines are kept; there is no width limit.* A consumer
that prints it to a terminal may still want its own width handling.

**Field coverage is by reflection, not by a list.** `jsonfe` runs `Clean` over a
copy of the event with `reflect`, on every `string` field and every element of a
`[]string` field. Because the event structs are plain (section 3.1), those are
all the text-bearing kinds, so a field added later is cleaned without anyone
remembering it. Two tests keep that true:

- `TestEveryStringFieldIsCleaned` walks `jsonfe.Types` with `reflect`, fills every
  `string` and every `[]string` element of each event with a hostile value (an ESC
  sequence, a bare `\r`, a C1 byte, a bidi override), sends it, decodes the
  line, and fails if any string in `data` still holds one. It also fails on a
  field of a kind it does not handle (a map, a pointer, an interface, a nested
  struct), so a new kind of field cannot be added without a decision.
- `TestEveryEventIsInTypes` fails when an exported type in `internal/event` that
  has a `json` tag is missing from `Types`, so a new event cannot skip the table.

## 4. The arch test

In `internal/arch/imports_test.go`, three entries in `forbidden` and two in
`allowed`:

```go
// The event package is a leaf: plain event types and the Frontend interface.
"internal/event": {"internal"},
// The sanitiser is a leaf apart from the ANSI stripper it shares with the clipboard.
"internal/textsafe": {"internal"},
// The JSON frontend is the headless path's output. It may import the event
// types and the sanitiser and no other package of ours, so it cannot import tui,
// app, agent, provider, tool, policy, session or workspace (m8-d1).
"internal/jsonfe": {"internal"},
```

```go
var allowed = map[string][]string{
    // existing entries ...
    "internal/textsafe": {"internal/clipboard"},
    "internal/jsonfe":   {"internal/event", "internal/textsafe"},
}
```

The existing machinery checks direct imports, in-package tests and external
tests. Direct imports alone do not prove "no tui import", so the transitive
guarantee gets its own test in the same file:

```go
// TestJSONFrontendDepsExcludeTUI fails if the JSON frontend can reach the TUI,
// directly or through a dependency.
func TestJSONFrontendDepsExcludeTUI(t *testing.T)
```

It runs `go list -deps -f {{.ImportPath}} ../jsonfe` and fails on
`github.com/djm56/kirsch/internal/tui`, on `internal/app`, and on any path with
the prefix `github.com/charmbracelet/`. `TestGuardedPackagesAreReal` gains the
three new package names so a typo cannot pass silently. `TestAllowedIsExact` gains
cases pinning the two new exceptions (`jsonfe` may import `event` and `textsafe`,
not `tui`).

The `internal/tui` rule is not edited: it imports `event` and `textsafe`, which
none of its forbidden prefixes cover.

## 5. Hook points for Lane B (M8.5 hooks)

Lane B builds on the frontend. Generic types only; no hook-specific type exists in
m8-d1. Three new types in `internal/event/status.go` (own file, so Lane B's merge
touches no m8-d1 file), and two mappings onto existing types:

| Lane B needs | Event | Fields |
|---|---|---|
| A "hook running" status | `event.Activity` (new) | `Kind string` (`"hook"`), `Label string` (for example the hook's name), `Active bool` (false clears it) |
| A one-line warning | `event.Notice` (moved, exists) | `Text string`. See the note below on `StatusWarning`. |
| A "context added" notice, with a way to view the context | `event.ContextAdded` (new) | `Source string` (for example `"hook:name"`), `Summary string` (one line, what the TUI shows), `Bytes int`, `Lines []string` (the added context; the TUI's view action reads it) |
| A read-only-state notice | `event.ReadOnly` (new) | `Active bool`, `Reason string` |

**Warning: Notice or StatusWarning.** `StatusWarning` is a persistent, unfenced
status-bar warning: `SendStatusWarning` (app.go:3338-3340) queues it with
`sendAsyncSequence`, and its only callers are the single-instance lock messages
(app.go:1295, 1305). A hook's one-line warning is a one-off event of one session
generation, so it fits `event.Notice`, which goes through the transcript and can be
fenced. Lane B uses `Notice` unless it wants a message that stays on screen, in
which case it calls `SendStatusWarning` and accepts that the message is unfenced.
m8-d1 leaves the choice to Lane B. (The first draft said these events travel through
`sendAsyncSequenceFenced`; that is true of `Notice` and the three new types sent
that way, not of `SendStatusWarning`.)

How each travels:

- The app sends the new types like any other event, through
  `sendAsyncSequenceFenced(gen, ...)`. Lane B adds small `App` helpers
  (`SendActivity`, `SendContextAdded` and `SendReadOnly`, next to
  `SendStatusWarning`); m8-d1 defines the types and the JSON mapping only.
- JSON frontend: `activity`, `context_added` (with `lines`), `read_only`, `notice`
  and `warning`, in the table above.
- TUI: m8-d1 adds no `case` for the three new types. The message `switch` in
  `Update` (update.go:303-626) ends in a plain `return m, nil` for unknown
  messages (update.go:626), so they are ignored until Lane B adds the rendering:
  `Activity` drives the status-bar verb that `CompactingMsg` uses today,
  `ContextAdded` becomes a collapsed card whose expansion shows `Lines`,
  `ReadOnly` becomes a status segment plus a notice. Lane B refers to them as
  `event.Activity` and so on; no `tui` alias is needed for new types.
- Because the TUI ignores them, m8-d1 has no visible change.

If Lane B needs a field this design lacks, it adds it to the struct in
`internal/event/status.go` after m8-d1 lands. The `json` tags are the contract
and adding a field is not breaking.

**Threading for Lane B and m8-d3.** In a headless run `Resolve` is now called from a
tool goroutine (inside `askApproval`), not from the Bubble Tea event loop. It is
safe there: it takes `approveMu`, then `Policy.Grant` (guarded by the policy's own
`sync.RWMutex`, policy.go:53-58) and `storeMu`, and queues with
`sendAsyncSequence`, which only appends to the outbox. It never blocks. In m8-d1
it is not reached for a grant at all, because `Decide` only denies and session
grants are off (section 2.3). m8-d3 must revisit one thing when `Decide` can
return `ApprovalSession`: under the strict headless flags `AllowSessionGrants` is
false, so `Grant` refuses, `Resolve` downgrades the answer to allow-once and
queues a notice. m8-d3 either keeps that, or turns grants on for a policy file
that asks for them.

## 6. Step 3 plan

**Two steps, with a review between them: 3a, then 3b.** The first draft proposed
one step. One step would hold the sanitiser move, twenty aliased types, a pin and
capture update, a new interface, changes inside `app.go`'s delivery and approval
paths, a policy switch, the JSON frontend and the arch test, and its review
would have to separate the mechanical moves from the two behavioural changes
(the approval hook and the policy switch). Splitting keeps 3a free of behaviour
change, so its review is a check that nothing moved, and puts every behavioural
change in 3b.

### 6.1 Step 3a: textsafe, event and the aliases, with no behaviour change

Files, in order:

1. `internal/textsafe/textsafe.go` + `textsafe_test.go` (new): the exported
   helpers of section 1, `Clean` included, with the tests copied from the tui
   tests that cover the sanitiser, plus hostile-input cases for `Clean`.
2. `internal/tui/transcript.go`, `markdown.go`, `userblock.go`, `view.go`,
   `commands_test.go`: `Sanitize`, `SanitizeLines`, `SanitizeSingleLine` become
   wrappers; the private helpers move out; the call sites listed in section 1 call
   `textsafe.ExpandTabs` and `textsafe.ReplaceControls`. `styles.go`:
   `MaxRenderedLineWidth = textsafe.MaxRenderedLineWidth`. `view.go` keeps `cellWidth`.
3. `internal/event/event.go`, `status.go` (new): the twenty moved types with `json`
   tags, and the new types (`AssistantText`, `ApprovalDenied`, `SessionStarted`,
   `SessionEnded`, `Activity`, `ContextAdded`, `ReadOnly`). A test checks the JSON
   tags are snake_case and the structs are plain (the kinds in section 3.1,
   `time.Duration` included).
4. `internal/tui/messages.go`: the twenty struct definitions become aliases to
   `event`. The docblocks move to `event`; `tui` keeps a one-line comment per alias.
5. The pin and capture updates for the `%T` change (the exception below).

**The exception to "goldens unchanged", and what it covers.** The constraint is
that every *rendered* golden and screen capture stays byte-identical. Two files
are not rendered output. They hold Go type names that `%T` prints, and a type
alias changes the printed name (`tui.NoticeMsg` becomes `event.Notice`):

- `plan/testing/manual/captures/v0.1.5/chain-replay.txt`, line 10, a header
  comment written by `chainReplay` through `msgTypes`
  (internal/tui/chain_replay_test.go:329-336, 446, 457-458) and compared by
  `TestCaptureFiles` (internal/tui/capture_test.go:1162, 1187). It reads
  `[tui.NoticeMsg tui.TranscriptLoadedMsg tui.SessionUsageMsg]`. It becomes
  `# section 10 resume: App.ResumeLastSession sends [event.Notice tui.TranscriptLoadedMsg event.SessionUsage]; this replay sends [event.Notice tui.TranscriptLoadedMsg]; not sent: [event.SessionUsage]`.
  (`TranscriptLoadedMsg` stays in tui, so it keeps its prefix.)
- `internal/tui/testdata/capture-inputs.json`, lines 147-151, the pin
  `resumeMessages`, which `TestCaptureResumeMessagesMatchProducers`
  (internal/app/capture_drift_test.go:781-807) compares to `%T` of what
  `ResumeLastSession` sends, and which `chainReplay` reads. It becomes
  `["event.Notice", "tui.TranscriptLoadedMsg", "event.SessionUsage"]`.

The regenerate path is `KIRSCH_CAPTURE_WRITE=1 go test -count=1 -run TestCapture ./internal/tui`
(capture_test.go:1179, 1188). It rewrites **every** capture file, so step 3a does
not use it as the way to make the edit: it edits line 10 and the JSON pin by hand,
runs the tests, and runs the regenerate command only as a check, followed by
`git diff --stat` on `plan/testing/manual/captures`, which must show no change
beyond the hand edit (a regenerate that touched any other capture file is a stop).
Step 3a's report quotes `git diff` for the two files and shows that no other
file under `plan/testing/` or `internal/tui/testdata/` changed.

Go test expectations that change with it (each is a string compared, not a
message): `internal/app/app_test.go:2375`, `internal/app/live_tool_test.go:316-317`,
`449` and `722` (through `msgTypeNames`, live_tool_test.go:235-240),
`internal/app/capture_drift_test.go:791`, which compares to the JSON pin above,
and `internal/tui/chain_replay_test.go:446`, which only computes the header text.
The strings map as `tui.BudgetMsg` to `event.Budget`, `tui.AssistantTextDeltaMsg`
to `event.AssistantTextDelta`, `tui.UsageMsg` to `event.Usage`, `tui.SessionUsageMsg`
to `event.SessionUsage`, `tui.TurnCompleteMsg` to `event.TurnComplete`,
`tui.ToolStartedMsg` to `event.ToolStarted`, `tui.ToolTargetMsg` to
`event.ToolTarget`, `tui.ToolCompletedMsg` to `event.ToolCompleted`,
`tui.ApprovalRequestedMsg` to `event.ApprovalRequested` and `tui.NoticeMsg` to
`event.Notice`. `tui.TranscriptLoadedMsg` is unchanged.

**The sweep behind that list** (every place a `tui.`-prefixed type name is held as
text), with the strings used:

- `grep -rnF '"tui.' internal cmd`: finds app_test.go:2375, live_tool_test.go:316,
  317, 449, 722 and capture-inputs.json:148-150, and nothing else.
- `grep -rnF 'tui.' plan/testing`: finds only chain-replay.txt:10.
- `grep -rnF 'tui.' internal/tui/testdata`: finds only capture-inputs.json:148-150.
- `grep -rlF 'tui.'` over `internal` and `cmd` for `.txt`, `.json`, `.golden`,
  `.md`, `.yaml` and `.toml`: finds only capture-inputs.json.
- `grep -rnF '%T' internal cmd --include=*.go`: finds four sites that compare:
  app_test.go:2378, live_tool_test.go:238, capture_drift_test.go:791 and
  chain_replay_test.go:333; every other hit is in a failure message and is
  never compared.
- `grep -rnF '%#v'`: failure messages only. `grep -rnF 'reflect.TypeOf'` under
  `app` and `tui`: none.
- Under `.claude/memory/workspace/` there are archived copies of old captures and
  logs that hold `tui.` names. They are archives of past missions, not read by any
  test, and step 3a does not touch them.

3a's gates: the whole `npm run check` passes; every rendered golden and capture
under `plan/testing/` is unchanged except chain-replay.txt line 10; the tui
sanitise tests pass unchanged.

### 6.2 Step 3b: the Frontend seam, the app changes and the JSON frontend

Files, in order:

1. `internal/event/frontend.go` (new): `Frontend`, `ApprovalDecider`,
   `HeadlessFrontend`, `ApprovalDecision` and its constants.
2. `internal/tui/frontend.go` (new): `NewFrontend` and its test.
3. `internal/app/app.go`: `program` becomes `fe`; `Attach`, `deliverOne` and the
   three nil checks; the `askApproval` addition (section 2.3); the `decider` and
   `headless` fields; the `closing` check in `enqueue`.
   `internal/app/headless.go` (new): `SetHeadless`, `SendEvent`, `CloseFrontend`,
   `approvalOutcomeFor`. `internal/app/agent_profile.go`: `configPolicyFlags`.
   `internal/app/patch_level.go`: `patchAutoBlocked`. Tests: a stub
   `HeadlessFrontend` gets `ApprovalRequested` then is denied, and `Request` returns
   `ApprovalOutcomeDeny` without blocking; the `approvalOutcomeFor` table with
   out-of-range values (section 2.3); the policy tests of section 2.3; the
   `SetHeadless` tests of section 2.4; `CloseFrontend` flushes, calls `Close`
   once, and returns its error (section 2.5).
4. `internal/jsonfe/jsonfe.go` + `jsonfe_test.go` (new): the frontend, with the
   tests listed below.
5. `internal/arch/imports_test.go`: section 4.

`jsonfe` tests: one line per event with the expected `type`, `seq` and `data`;
text coalescing (deltas of two blocks, then `Close`) giving two `text` lines, the
last complete, and a dropped type between two deltas not splitting a block; the
two reflection tests of section 3.5; the stalled-writer and write-error tests of
section 3.3; `Decide` denies and writes `approval_denied`, and writes nothing for
an unseen ID (section 3.2); the no-`os`-or-`bufio` parse test; a concurrent `Send`
and `Decide` run under `-race`.

**Risk to existing tests, in order of likelihood** (3a holds the first two):

1. *`%T` expectations.* Covered by section 6.1: a listed, deliberate exception.
   Any other golden or capture that changes is a stop, and the report names it.
2. *Doc comments.* `go vet` and the repo's `npm run check` may lint the moved
   docblocks; a moved comment must still start with the type's name.
3. *Sanitise equivalence.* Covered by step 3a: tui's sanitise tests must pass
   unchanged.
4. *The `a.program` rename.* Tests do not read `a.program` (grep of `*_test.go`
   in `internal/app` found no use). `Attach` keeps its signature.
5. *The policy switch.* A config that had auto-approval on still behaves as before
   in the TUI, which test 4 of section 2.3 shows.

## 7. What m8-d1 does not do

- `internal/app` still imports `internal/tui` (it builds `tui.Item`, `tui.Status`,
  `tui.DiffResult`, and `tui.StatusInfoMsg`, and it calls `tui.Sanitize*`). A
  rule forbidding `app` from importing `tui` needs those moved too, and would
  touch the resume path and about 40 test files. It is not part of this
  deliverable. What m8-d1 proves is the headless output path: `internal/jsonfe`, the event types and
  the sanitiser cannot reach `tui` or Bubble Tea. `kirsch run` (m8-d2) links
  the `tui` package into the binary because `app` does, and uses none of it.
  Removing `tui` from `internal/app` is a named later deliverable, listed as open
  question 2.
- No `kirsch run` command, exit codes or flags (m8-d2).
- No approval policy file (m8-d3): `Decide` always denies, and the interactive
  auto-approval settings are ignored (section 2.3).
- No timestamp, thinking text, or schema doc generation (m8-d11).
- No TUI rendering of the three new Lane B events.

## 8. Open questions for the operator

Each is a decision the orchestrator took so the work could go on while the operator
was away. Each can be overturned, and the design says what it costs.

1. **Headless ignores the interactive auto-approval settings until m8-d3.**
   Decided: restrictive. `patch_approval`, `patch_auto_paths`, `policy.allow`,
   trusted project allow entries, `require_approval_for_*` = false and session
   grants have no effect in a headless run; every patch and every command that
   no deny entry refuses is denied. Cost: until m8-d3, a headless run cannot run
   a command or apply a patch at all, so `kirsch run` can read and answer but
   not act. The alternative, to honour the settings, means a headless run can
   write files and run commands with no human present, on the strength of a
   setting made for a person watching a card.
2. **`internal/app` keeps importing `tui` after m8-d1.** Decided: m8-d1 meets "an
   import test proves no `tui` import" for the headless output path (`event`,
   `textsafe`, `jsonfe`, transitively), not for the `app` package. Removing `tui`
   from `internal/app` is a named later deliverable, after m8-d2. If the
   milestone means the stricter reading, it is a deliverable of its own: it
   needs `tui.Item`, `tui.Status`, `tui.DiffResult` and the resume path moved.
3. **Two non-rendered files change for the `%T` rename** (section 6.1):
   chain-replay.txt line 10 and the `resumeMessages` pin in capture-inputs.json,
   with the Go test strings that read them. The constraint "goldens unchanged"
   was taken to mean the rendered screens. If the operator reads it to include
   these two files, the alternative is to keep the old `tui.` names in the pin by
   making the test compare against a name map instead of `%T`, which costs a
   mapping table in two test files.
4. **String fields are cleaned, not rendered, in JSON** (section 3.5). Decided: ANSI
   and control characters are removed or replaced, tabs, newlines and length are
   kept. The alternative, raw text, is lossless but lets a terminal escape reach
   an operator through `jq -r`.
5. **A stalled output ends the run** (section 3.3), after a 30s write timeout and
   a 5s close timeout. Both are defaults; m8-d2 may expose them.
