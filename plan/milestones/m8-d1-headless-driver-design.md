# m8-d1: Headless driver, seam design

Status: design for review. No Go code is written by this document. Step 3 of the
mission implements it.

Done-when, from `milestone-8.md` (m8-d1):

1. `app` runs a session through a `Frontend` interface, and the TUI implements it.
2. A JSON frontend writes one event per line to stdout and reads nothing.
3. An import test proves no `tui` import.

m8-d2 (`kirsch run`) builds on this with the JSON frontend, exit codes 0, 2, 3, 4,
5 and 130, and a final report taken from the last `text` event. m8-d3 adds the
approval policy file. Until m8-d3, a headless approval request is denied.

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
- Approval: `askApproval` (app.go:4067) records the approval, sends an
  `ApprovalRequestedMsg`, and blocks on `app.decision`. The TUI answers through
  `App.Resolve` (app.go:4101). Two callers build the message: `Request`
  (app.go:4042) and `ApproveLoop` (app.go:387, kind `tui.ApprovalKindLoop`).
- The tui messages a headless run needs (listed in section 3) carry only plain
  strings, ints and floats. A few others do not: `ApprovalResolvedMsg` holds a
  `tui.ApprovalOutcome`, `TranscriptLoadedMsg` holds `[]tui.Item`,
  `DiffResultMsg` holds `tui.DiffResult`, `CopyResultMsg` holds
  `clipboard.Result`.
- `tui.Sanitize`, `SanitizeLines` and `SanitizeSingleLine` (transcript.go:540,
  561, 592) depend on `clipboard.StripANSI`, `runewidth`, `expandTabs`,
  `replaceControls`, `capWidth` and `MaxRenderedLineWidth` (styles.go:37).
- `internal/arch/imports_test.go` holds a `forbidden` map keyed by package, with
  an exact-match `allowed` map for exceptions. It checks direct imports of each
  guarded package, its in-package tests and its external tests.
- Existing tests sometimes read `fmt.Sprintf("%T", msg)`: app_test.go:2375-2378,
  live_tool_test.go:238 (expected strings at 316-317, 449, 722),
  capture_drift_test.go:791 and tui/chain_replay_test.go:330-446. A type alias
  changes what `%T` prints (see section 6, risks).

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
  it rendered before: goldens and capture tests do not move.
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
limit of this deliverable, not a hidden one: see section 7.

**Sanitize helpers: they move.** The JSON frontend writes model-written text to
stdout, so it needs the same cleaning the TUI applies. They go to a new leaf
`internal/textsafe` (`Sanitize`, `SanitizeLines`, `SanitizeSingleLine`, the three
private helpers, `MaxRenderedLineWidth`). `tui.Sanitize*` and
`tui.MaxRenderedLineWidth` stay as one-line wrappers or aliases, so no existing
call site changes. `textsafe` may import `internal/clipboard` (for `StripANSI`)
and nothing else of ours. One detail to confirm in step 3: `capWidth` calls
tui's `cellWidth`, which strips SGR first. After `StripANSI` has run on the same
string that strip is a no-op, so `textsafe` uses `runewidth.StringWidth`
directly; the existing tui sanitise tests must pass unchanged to show it.

## 2. The Frontend interface

In `internal/event/frontend.go`:

```go
// Frontend is where an App sends what it wants shown: one value per call,
// in the order the app's outbox delivers them.
type Frontend interface {
    // Send delivers one event. It is called from the app's outbox goroutine only,
    // never concurrently with itself, and never from the event loop. It must not
    // call back into the App. Values it does not know are ignored.
    Send(msg any)
    // Close is called once, after the last Send. A frontend with buffered
    // output flushes it. It does not stop the App.
    Close() error
}

// ApprovalDecider is implemented by a frontend that answers approvals itself
// instead of showing a card. A frontend without it is interactive: the answer
// arrives later through App.Resolve.
type ApprovalDecider interface {
    // Decide is called after the ApprovalRequested event has been delivered
    // through Send, and returns the answer. It must not block.
    Decide(req ApprovalRequested) ApprovalDecision
}

// ApprovalDecision is a headless frontend's answer to one approval.
type ApprovalDecision uint8

const (
    ApprovalDeny ApprovalDecision = iota // zero value: the restrictive default
    ApprovalOnce
    ApprovalSession
)

// FuncFrontend adapts a function to Frontend, with a no-op Close.
// It is what SetSendFn builds.
type FuncFrontend func(msg any)
```

`Send(msg any)` takes `any` on purpose. `tea.Msg` is `any`, and the app's outbox
already holds `tea.Msg`, so the type of the hand-off does not change and the
fence/ordering code in app.go is untouched.

There are no session start and end methods. The TUI's session lifetime is the
Bubble Tea program, and the headless driver (m8-d2) owns its own. Both are events
instead: `event.SessionStarted{SessionID, Endpoint, Model, Version string}` and
`event.SessionEnded{Status string; Turns int}` are defined in `internal/event`. The
driver sends them through the frontend's `Send`, and the TUI never receives them.

**How the TUI implements it, with no visible change.** `internal/tui/frontend.go`
adds `func NewFrontend(p *tea.Program) event.Frontend`. It is a struct whose
`Send` is `p.Send(msg)` and whose `Close` returns nil. In `app.go`:

- the `program *tea.Program` field (app.go:558) becomes `fe event.Frontend`;
- `Attach(p *tea.Program)` keeps its signature and does
  `a.fe = tui.NewFrontend(p)`, so `cmd/kirsch/main.go:645` and every test call
  stay as they are;
- `SetSendFn` keeps its signature and field. `deliverOne` keeps its two-way shape:
  `sendFn` first (tests), then `fe.Send`;
- the three `a.program == nil` checks become `a.fe == nil`.

A new `App.SetFrontend(event.Frontend)` (in `internal/app/headless.go`) is the
headless entry point. The app code that produces messages does not change at all.

**Approval through the interface.** `askApproval` gets one addition, after the
existing `a.send(a.turnGen(ctx), msg)`:

```go
if d, ok := a.fe.(event.ApprovalDecider); ok {
    a.Resolve(id, approvalOutcomeFor(d.Decide(msg))) // msg is the event.ApprovalRequested
}
```

`approvalOutcomeFor` (in headless.go) maps `ApprovalDeny` to
`ApprovalOutcomeDeny`, `ApprovalOnce` to `ApprovalOutcomeOnce` and
`ApprovalSession` to `ApprovalOutcomeSession`. `Resolve` is non-blocking and
idempotent (app.go:4101), and `app.decision` is already registered by then, so
the select below it returns at once. The TUI does not implement `ApprovalDecider`, so
its path is byte-for-byte what it is now. `ApproveLoop` goes through the same
function: a headless denial rejects the loop, and the turn ends as
`TurnCancelled` after the existing "turn stopped" notice.

## 3. The JSON frontend

Package `internal/jsonfe`. It imports `encoding/json`, `io`, `sync`,
`internal/event` and `internal/textsafe`, and nothing else.

```go
func New(w io.Writer) *Frontend  // *Frontend implements event.Frontend and event.ApprovalDecider
```

**Reads nothing.** The only input to `New` is an `io.Writer`. The package does not
import `os` or `bufio`. A test parses the package's non-test files with `go/parser`
and fails on either import, so a future `os.Stdin` read cannot be added silently.

**Line shape.** One JSON object per line, UTF-8, `\n`-terminated, written with
one `Write` per line under a mutex (a line is never split, and `Send` and
`Decide` may be called from different goroutines):

```json
{"type":"notice","seq":3,"data":{"text":"..."}}
```

- `type`: the event name from the table below.
- `seq`: starts at 1 and rises by 1 for each line written, so a consumer detects a lost
  line. No timestamp in m8-d1: it keeps the output deterministic, and m8-d2 can add one.
- `data`: the event's fields, as an object, snake_case. Always present, `{}` if the
  event has none.

The event structs in `internal/event` carry the `json` tags directly. They are
plain exported structs of strings, ints, floats, bools and slices, with no
interfaces, maps or unexported fields. That is what lets m8-d11 generate the
schema docs by reflecting over `internal/event` and `jsonfe`'s name table.
`jsonfe` holds that table as one exported `var Types = []TypeEntry{...}` of
`{Type string; Event any}` (zero values), which doubles as m8-d11's input.

**Events emitted** (`type` : Go type):

| `type` | Go type | Notes |
|---|---|---|
| `session_started` | `event.SessionStarted` | sent by the driver (m8-d2) |
| `session_ended` | `event.SessionEnded` | sent by the driver (m8-d2) |
| `text` | `event.AssistantText` (new) | `{block_id, text}`: see below |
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

**Text is coalesced.** m8-d2 takes the final report from "the last text event".
The app sends text as deltas, so the last delta would be a fragment. The JSON
frontend therefore buffers `AssistantTextDelta` by `BlockID` and writes one
`text` line with the whole block when the next event of any other kind arrives, a
new block starts, or `Close` is called. The last `text` line is then the
complete last block. This is the contract m8-d2 relies on, and `jsonfe` has a test
for it.

**Approvals are denied and recorded.** `Decide` always returns `ApprovalDeny` in
m8-d1, and writes `approval_denied` with the reason `no approval policy (headless
default)`. The `approval_requested` line is already written by then, because
`askApproval` sends it first and `send` waits for delivery. m8-d3 changes only
`Decide`: it consults the policy file and can return `ApprovalOnce`. m8-d2 counts
`approval_denied` lines to choose exit code 4.

**Sanitising.** Every string field of a line that holds model-, tool- or
user-written text goes through `textsafe.SanitizeSingleLine` (names, targets,
summaries, messages) or `textsafe.Sanitize` (multi-line `tool_completed.content`,
`tool_output.chunk`, `text.text`, `approval_requested.detail` and diff lines),
applied to a copy before encoding. JSON escaping already makes a raw ESC byte
safe on the wire; the sanitiser is for what a consumer prints after decoding.
Escaping is done by `encoding/json` with `SetEscapeHTML(false)`, so a `<` stays
readable.

## 4. The arch test

In `internal/arch/imports_test.go`, three entries in `forbidden` and one in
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
m8-d1. Four mappings, three of them new types in `internal/event/status.go`
(own file, so Lane B's merge touches no m8-d1 file):

| Lane B needs | Event | Fields |
|---|---|---|
| A "hook running" status | `event.Activity` (new) | `Kind string` (`"hook"`), `Label string` (for example the hook's name), `Active bool` (false clears it) |
| A one-line warning | `event.StatusWarning` (moved, exists) | `Text string`. Sent today with `App.SendStatusWarning` (app.go:3338). Lane B calls that. |
| A "context added" notice, with a way to view the context | `event.ContextAdded` (new) | `Source string` (for example `"hook:name"`), `Summary string` (one line, what the TUI shows), `Bytes int`, `Lines []string` (the added context, sanitised; the TUI's view action reads it) |
| A read-only-state notice | `event.ReadOnly` (new) | `Active bool`, `Reason string` |

How each travels:

- The app sends them like any other event: `sendAsyncSequenceFenced(gen, ...)`.
  Lane B adds small `App` helpers (`SendActivity`, `SendContextAdded` and
  `SendReadOnly`, next to `SendStatusWarning`); m8-d1 defines the types and the
  JSON mapping only.
- JSON frontend: `activity`, `context_added` (with `lines`), `read_only` and
  `warning`, in the table above.
- TUI: m8-d1 adds no `case` for the three new types. `tui/update.go` has no catch-all
  that would reject them (the message `switch` in `Update`, update.go:289-626,
  ends in a plain `return m, nil` for unknown messages), so they are ignored until Lane B adds the rendering: `Activity` drives the
  status-bar verb that `CompactingMsg` uses today, `ContextAdded` becomes a
  collapsed card whose expansion shows `Lines`, `ReadOnly` becomes a status
  segment plus a notice. Lane B refers to them as `event.Activity` and so on; no
  `tui` alias is needed for new types.
- Because the TUI ignores them, m8-d1 has no visible change.

If Lane B needs a field this design lacks, it adds it to the struct in
`internal/event/status.go` after m8-d1 lands. The `json` tags are the contract
and adding a field is not breaking.

## 6. Step 3 plan

Recommended: **the alias route above, in one reviewed step.** Files, in order:

1. `internal/textsafe/textsafe.go` + `textsafe_test.go` (new): the moved sanitiser
   and its tests, copied from the tui tests that cover it, plus a hostile-input
   case.
2. `internal/tui/transcript.go`: `Sanitize`, `SanitizeLines`, `SanitizeSingleLine`
   become wrappers; the private helpers move out. `internal/tui/styles.go`:
   `MaxRenderedLineWidth = textsafe.MaxRenderedLineWidth`. `view.go` keeps
   `cellWidth`.
3. `internal/event/event.go`, `frontend.go`, `status.go` (new): the twenty moved
   types with `json` tags, the new types (`AssistantText`, `ApprovalDenied`,
   `SessionStarted`, `SessionEnded`, `Activity`, `ContextAdded`, `ReadOnly`),
   `Frontend`, `ApprovalDecider`, `ApprovalDecision`, `FuncFrontend`. A small test
   checks the JSON tags are snake_case and the structs are plain.
4. `internal/tui/messages.go`: the twenty struct definitions become aliases to
   `event`. The docblocks move to `event`; `tui` keeps a one-line comment per alias.
5. `internal/tui/frontend.go` (new): `NewFrontend` and its test.
6. `internal/app/app.go`: `program` becomes `fe`; `Attach`, `deliverOne` and the
   three nil checks; the `askApproval` addition. `internal/app/headless.go` (new):
   `SetFrontend`, `approvalOutcomeFor`. Test: a stub `ApprovalDecider` frontend
   gets `ApprovalRequested` then is denied, and `Request` returns
   `ApprovalOutcomeDeny` without blocking.
7. `internal/jsonfe/jsonfe.go` + `jsonfe_test.go` (new): the frontend, with the
   tests listed below.
8. `internal/arch/imports_test.go`: section 4.

`jsonfe` tests: one line per event with the expected `type`, `seq` and `data`;
text coalescing (deltas of two blocks, then `Close`) giving two `text` lines, the
last complete; a hostile ESC and CR in a tool target and in content come out
sanitised; `Decide` denies and writes `approval_denied`; the no-`os`-or-`bufio`
parse test; a concurrent `Send` and `Decide` run under `-race`.

**Risk to existing tests, in order of likelihood:**

1. *`%T` expectations.* Tests that print `%T` of a moved message now read
   `event.Notice`, not `tui.NoticeMsg`. The known sites are app_test.go:2375,
   live_tool_test.go:316-317, 449 and 722, and possibly capture_drift_test.go:791 and
   tui/chain_replay_test.go:446. Step 3 edits only those expected strings, and
   says so in its report. If any golden file holds such a string, that is a
   visible change and a stop: report it and do not regenerate goldens. The
   greps in this design found none under `testdata`.
2. *Doc comments.* `go vet` and the repo's `npm run check` may lint the moved
   docblocks; a moved comment must still start with the type's name.
3. *Sanitise equivalence.* Covered by step 3's first two files: tui's sanitise
   tests must pass unchanged.
4. *The `a.program` rename.* Tests do not read `a.program` (grep of `*_test.go`
   in `internal/app` found no use). `Attach` keeps its signature.

**Fallback, if one step proves too large:** split step 3 into 3a and 3b, with a
review between them.

- 3a: items 1, 2, 3 (textsafe, event, with only the types the JSON frontend
  needs), 7 and 8, with no `tui` alias and no app change. The JSON frontend
  would then be fed by a small adapter in `internal/app/headless.go` that converts
  `tui.XMsg` to `event.X` field by field. This meets "a JSON frontend writes one
  event per line and reads nothing" and "an import test proves no tui import",
  but "`app` runs a session through a `Frontend`, which the TUI implements" is
  not yet true: `app` still holds `*tea.Program`.
- 3b: items 4, 5 and 6, which complete the `Frontend` seam and replace the adapter
  with the aliases.

I do not recommend stopping at 3a: it leaves two copies of every type and the
adapter has to be written twice. The alias route changes about 20 type
definitions mechanically and about 10 lines of app.go. I expect it to fit one
reviewed step.

## 7. What m8-d1 does not do

- `internal/app` still imports `internal/tui` (it builds `tui.Item`, `tui.Status`,
  `tui.DiffResult`, and `tui.StatusInfoMsg`, and it calls `tui.Sanitize*`). A
  rule forbidding `app` from importing `tui` needs those moved too, and would
  touch the resume path and about 40 test files. It is not part of this
  deliverable. What m8-d1 proves is the headless output path: `internal/jsonfe`, the event types and
  the sanitiser cannot reach `tui` or Bubble Tea. `kirsch run` (m8-d2) links
  the `tui` package into the binary because `app` does, and uses none of it.
  If the milestone wants the stricter reading, say so, and it becomes its own deliverable
  after m8-d2.
- No `kirsch run` command, exit codes or flags (m8-d2).
- No approval policy file (m8-d3): `Decide` always denies.
- No timestamp, thinking text, or schema doc generation (m8-d11).
- No TUI rendering of the three new Lane B events.
