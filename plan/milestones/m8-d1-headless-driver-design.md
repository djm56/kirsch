# m8-d1: Headless driver, seam design

Status: design for review (revised after review 2b; polished after review 2c). No Go code is written by this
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
  exactly three places: two `== nil` checks (app.go:3236, 3304) and one
  `!= nil` check (app.go:3324). Delivery is already a single seam; generation
  fencing, ordering and the outbox live above it and stay untouched.
- Four facts about shutdown bind section 2.5. (1) `Submit` (app.go:2874) calls
  `RunTurn`, which does `inFlight.Add(1)`, starts the turn goroutine
  (app.go:3396-3398) and returns at once. The only other `inFlight.Add` is
  `beginManualCompact` (app.go:4883), for `ManualCompact`. No exported method
  waits on `inFlight`: the only waits are inside `App.Close` (app.go:1338,
  bounded by `closeGrace`) and `NewSession` (app.go:1712). (2) Some producers are not
  tracked by `inFlight`: `sendQuotaGaugeAsync` starts its own goroutine
  (app.go:2525-2539) and calls `sendAsyncSequenceFenced`; `Resolve` queues with
  `sendAsyncSequence`. (3) `App.Close` calls `rootCancel` first (app.go:1334),
  and `drainOutbox` then discards what is queued (app.go:3197-3200), so
  anything not yet delivered when `Close` runs is lost, the final
  `turn_complete`, `session_ended` and last `text` line included.
  `enqueue` (app.go:3161-3173) calls `wg.Add(1)` under `out.mu` whenever it
  finds the queue idle, so an `enqueue` that runs while another goroutine is in
  `out.wg.Wait()` is a `WaitGroup` misuse unless something orders them.
  (4) A turn goroutine does not always outlive its tools. The agent runs each
  tool's `Invoke` on a goroutine of its own (agent/agent.go:767-770), and when
  the turn's context ends first it answers the call as cancelled and returns
  without waiting for that goroutine (agent.go:772-778). So `inFlight` reaching
  zero does not mean no tool goroutine is running: after a cancelled turn, an
  `Invoke` can still be running, and can still `send` its `tool_completed`, ask
  for an approval, or stream output.
- Two facts about that delivery path bind the headless design (section 3.3).
  `deliverIfCurrent` holds `genMu.RLock` across the whole `deliver` call
  (app.go:3113-3120), so a `Send` that never returns holds a read lock for as
  long as it hangs. And `drainOutbox` checks `rootDone` only before it delivers
  an item (app.go:3197-3200), so a cancelled root context cannot interrupt a
  `Send` already in progress. `send` (app.go:3235) blocks its caller, a tool
  goroutine, until its item is delivered, dropped or the root context ends
  (app.go:3241-3244): a queued `send` item that is dropped without closing its
  `done` channel leaves that goroutine blocked until the root context ends. The
  only writer of `genMu` is `bumpGeneration`
  (app.go:3102), called from `NewSession` (app.go:1815), which a headless run
  never calls; m8-d1 makes that a refusal, not a convention (section 2.4).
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
- `internal/clipboard` has its own cleaner, `clipboard.Clean` with `removedRune`
  (internal/clipboard/clean.go:62-90). It is a second control predicate, and the
  two sets differ (section 1, "Two predicates, on purpose").
- The app already sanitises some event fields itself, before the event exists:
  `describeInput` runs `tui.SanitizeSingleLine` on the tool target at
  app.go:4985, 5000 and 5013, and that target is the `Target` of
  `ToolStarted`, `ToolTarget` and `ToolCompleted` (app.go:413, 421, 467-468,
  495, 503, 505-506, 3853-3857). app.go:4379 is a different case: it is
  `buildCompactModel`'s failure reason, which app.go:4419 embeds in a compaction
  `Notice` between two endpoint names that are not sanitised there. Section 3.5
  lists them.
- The TUI's delivery is not bounded: `program.Send` blocks once the Bubble Tea
  program has stopped reading (the `App.Close` docblock, app.go:1322-1326). The
  bounded-`Send` contract of section 2.1 is therefore a contract for headless
  frontends only.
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
| `IsControl(r rune) bool` | the predicate inside `replaceControls` (C0, DEL, C1, U+FFFD, bidi controls; true for `\n` and `\t` too, since they are C0) | `ReplaceControls`, `Scrub` |
| `ReplaceControls(s string) string` | `replaceControls` | tui/markdown.go:601, 626, 656; `Sanitize` |
| `ExpandTabs(s string) string` | `expandTabs` | tui/userblock.go:101, tui/view.go:213, commands_test.go; `Sanitize` |
| `Sanitize`, `SanitizeLines`, `SanitizeSingleLine` | transcript.go:540, 561, 592 | tui (wrappers), `tui.Sanitize*` callers |
| `MaxRenderedLineWidth` | styles.go:37 | tui (`styles.go` re-exports it) |
| `Scrub(s string) string` | new, section 3.5 (named `Scrub`, not `Clean`, so it is not mistaken for `clipboard.Clean`) | `jsonfe` |
| `CarryLen(s string) int` | new, section 3.5 ("Streamed output: incomplete tails are carried") | `jsonfe` |

**Two predicates, on purpose (W-4).** `IsControl` is the TUI's set, and it stays
exactly that: moving it changes no tui behaviour. `clipboard.Clean` is a different
operation (it removes, for a paste payload) with a different set, and it is
**deliberately left separate and unchanged**, so paste behaviour does not change.
The differences:

| Code points | `textsafe.IsControl` (tui, and `Scrub`) | `clipboard.removedRune` | Why they differ |
|---|---|---|---|
| U+200E, U+200F, U+061C (directional marks) | replaced by `·` | kept | The TUI draws text around them and a mark can reorder it, so it shows a bullet. A copied reply keeps them because they are legitimate in right-to-left text the operator chose to copy. |
| U+FFFD | replaced | kept (invalid bytes already decode to it) | Same reason: a copy keeps what the text held. |
| U+E0000-U+E007F (tag characters) | not in `IsControl` | removed | Invisible, so a bullet in the TUI would only add noise, but a paste of them is a hidden-text risk. |
| `\n`, `\t` | true (they are C0), but exempt in `Scrub`; `Sanitize` has split and expanded them before `ReplaceControls` runs | kept | |

`Scrub` (section 3.5) is `IsControl` plus the tag characters U+E0000-U+E007F, so
the JSON stream matches the TUI for everything the TUI shows and also covers the
one invisible range the clipboard drops, because `jq -r` writes decoded text to a
terminal. The tag range is added in `Scrub` only, not in `IsControl`, so tui's
output is unchanged. `clipboard` does not import `textsafe`, and `textsafe`
imports `clipboard` for `StripANSI` only, so there is no cycle (clipboard imports
none of our packages).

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
//
// Every Frontend: Send is called from the app's outbox goroutine only, never
// concurrently with itself and never from the event loop, and must not call
// back into the App. Values it does not know are ignored.
//
// A HeadlessFrontend also keeps the shutdown contract: Send returns in bounded
// time, a Send after Close returns at once and delivers nothing, and Close
// returns in bounded time. The TUI's frontend (tui.NewFrontend) is exempt: its
// Send is tea.Program.Send, which blocks once the program has stopped reading,
// and App.Close's bounded wait is what keeps that from hanging the process
// (app.go:1322-1326).
type Frontend interface {
    // Send delivers one event. A headless Send that hangs would hold the app's
    // generation read lock and block every tool goroutine waiting on delivery
    // (section 3.3), which is why the headless contract bounds it.
    Send(msg any)
    // Close is called once by App.CloseFrontend, normally after the last Send.
    // A frontend with buffered output flushes it. It returns the first error the
    // frontend latched, and an error for every line it accepted but did not
    // write, or nil. It does not stop the App. For a headless frontend, Close is
    // safe to call while a Send is in progress: it makes that Send return
    // promptly without delivering, and reports the line that Send held as lost
    // (section 3.3).
    Close() error
}

// ApprovalDecider is implemented by a frontend that answers approvals itself
// instead of showing a card.
type ApprovalDecider interface {
    // Decide is called after the ApprovalRequested event has been handed to
    // Send, and returns the answer. It must never block on output, including
    // while a Send is waiting for queue space (section 3.3). After Close it
    // returns ApprovalDeny and writes nothing.
    Decide(req ApprovalRequested) ApprovalDecision
}

// HeadlessFrontend is a Frontend that also decides approvals and keeps the
// shutdown contract above. It is the only kind of frontend App.SetHeadless
// accepts (section 2.4).
type HeadlessFrontend interface {
    Frontend
    ApprovalDecider
    // Emits reports whether Send would write msg as a line, or use it toward
    // one (a text delta). It is a pure function of msg's type: no lock, no
    // side effect, no output. The app asks it about each item the outbox drops
    // during shutdown, so that only a lost line, never a dropped TUI-only
    // message, makes CloseFrontend fail (section 2.5).
    Emits(msg any) bool
}

// ApprovalVerdict is what a headless frontend decided for one approval.
type ApprovalVerdict uint8

const (
    ApprovalDeny ApprovalVerdict = iota // zero value: the restrictive default
    ApprovalOnce
    ApprovalSession
)

// ApprovalSource says who decided: the m8-d3 policy file or the decider's own
// default. It is a plain string so it goes into approval_denied unchanged.
type ApprovalSource string

const (
    ApprovalSourcePolicyFile ApprovalSource = "policy-file"
    ApprovalSourceDecider    ApprovalSource = "decider"
)

// ApprovalDecision is a headless frontend's answer to one approval (A2, asked
// for by Lane B so the m8-d3 policy file can name its own decisions). The
// verdict is the restrictive zero value, and an unknown verdict is a denial
// (section 2.3). It lives in internal/event but is a seam type, not an event:
// the event tests skip it (`seamTypes`).
type ApprovalDecision struct {
    Verdict ApprovalVerdict
    Source  ApprovalSource
}
```

`Send(msg any)` takes `any` on purpose. `tea.Msg` is `any`, and the app's outbox
already holds `tea.Msg`, so the type of the hand-off does not change and the
fence/ordering code in app.go is untouched.

There is no `FuncFrontend`. `SetSendFn` (app.go:3345) stays exactly as it is, a
test hook that holds a `func(any)` in `a.sendFn`; `deliverOne` tries `sendFn`
first and `fe.Send` second, as today. Nothing builds a frontend from a function,
so the first draft's claim that `SetSendFn` "builds a `FuncFrontend`" is dropped.

Because `sendFn` wins in `deliverOne`, a test that calls both `SetSendFn` and
`SetHeadless` never reaches `fe.Send`. With `jsonfe` as the frontend that would
make every approval an orphan (section 3.2): `Decide` has not seen the ID. So the
rule for tests is fixed here: app tests that need only the approval decision use
a stub `HeadlessFrontend` (its `Decide` keeps no seen set; its `Emits` returns
true for the `internal/event` types and false for everything else) with or without
`SetSendFn`; the app tests that must see what reaches the frontend (the
shutdown-order tests of section 2.5) use a recording stub and do **not** call
`SetSendFn`, so items reach `fe.Send`. App tests do not import `jsonfe`: the
real pairing of `App` and `jsonfe` is exercised by m8-d2's driver tests. The
orphan rule itself is tested in `jsonfe`, by calling `Send` first.

There are no session start and end methods. The TUI's session lifetime is the
Bubble Tea program, and the headless driver (m8-d2) owns its own. Both are events
instead: `event.SessionStarted{SessionID, Endpoint, Model, Version string}` and
`event.SessionEnded{Status string; Turns int}` are defined in `internal/event`.
The driver queues them through `App.SendEvent(msg) error` (in `headless.go`, a
thin wrapper over `sendAsyncSequence`), so they stay in order with every other
event and `Send` keeps its one-caller guarantee. The TUI never receives them.
`SendEvent` is queued like every other producer, so it follows the shutdown
order of section 2.5: the driver waits for the turn (`WaitTurns`), queues
`session_ended`, then calls `CloseFrontend`. `SendEvent` reads the outbox's
`closing` flag under `out.mu`, in the same critical section as the append, and
returns `ErrFrontendClosing` without queuing once `CloseFrontend` has set it, so
a driver that queues its own event too late is told so instead of losing it
silently.

### 2.2 How the TUI implements it, with no visible change

`internal/tui/frontend.go` adds `func NewFrontend(p *tea.Program) event.Frontend`.
It is a struct whose `Send` is `p.Send(msg)` and whose `Close` returns nil. It
is not a `HeadlessFrontend` and does not keep the headless shutdown contract
(section 2.1): its `Send` can block after the program stops, as today, and the
TUI never calls `CloseFrontend`. In `app.go`:

- the `program *tea.Program` field (app.go:558) becomes `fe event.Frontend`;
- `Attach(p *tea.Program)` keeps its signature and does
  `a.fe = tui.NewFrontend(p)`, so `cmd/kirsch/main.go:645` and every test call
  stay as they are;
- `SetSendFn` keeps its signature and field. `deliverOne` keeps its two-way shape:
  `sendFn` first (tests), then `fe.Send`;
- the three `a.program` checks (two `== nil`, app.go:3236 and 3304, and one
  `!= nil`, app.go:3324) become `a.fe == nil` and `a.fe != nil`.

The app code that produces messages does not change at all.

### 2.3 Approval through the interface

`askApproval` gets one addition, after the existing `a.send(a.turnGen(ctx), msg)`:

```go
if h := a.hfe; h != nil {
    a.Resolve(id, approvalOutcomeFor(h.Decide(msg))) // msg is the event.ApprovalRequested
}
```

`a.hfe` (type `event.HeadlessFrontend`) is a field set once by `SetHeadless`
(section 2.4), not a type assertion on `a.fe`, so a wrapper frontend cannot lose
it. It serves `Decide` here and `Emits` in section 2.5. `Resolve` is
non-blocking and idempotent (app.go:4101), and `app.decision` is already
registered by then, so the select below it returns at once. The `Decide` call
must not block on the frontend's output (section 3.3 gives `jsonfe` a separate
control lane for that), because it runs on the tool goroutine that `send` has
just released and the turn waits on it. The TUI path leaves
`a.hfe` nil, so it is byte-for-byte what it is now. `ApproveLoop` goes through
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
it with `ApprovalDecision{Verdict: 0xff}` and with `ApprovalDecision{Verdict: 3}`
(the first value past `ApprovalSession`) and requires `ApprovalOutcomeDeny` for both, plus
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
- `SetHeadless` then calls `applyPolicyFor` with the active profile.
  `applyPolicyFor` swaps in a new policy only when the flags change, and keeps
  the current one, grants included, when they are already equal
  (agent_profile.go:222-224). Both cases end with no grants: when the flags
  change, the new policy holds none; when they were already the strict set,
  `AllowSessionGrants` was already false, and `Policy.Grant` refuses every grant
  while it is (`validateGrant`, policy.go:292-295), so the kept policy cannot
  hold one. Test 1 checks `Grants()` is empty either way.
- Belt and braces: `patchAutoBlocked` (patch_level.go:456) also returns true when
  `a.headless` is set, so `decidePatch` cannot auto-approve even if some path
  built a loose policy. (`RequestToolApproval` reads the level only through
  `decidePatch`.)

Tests, all in `internal/app`, in a new `headless_policy_test.go`:

**Precondition for every patch case (tests 1, 2 and 4).** The test sets
`a.lockHeld` (the atomic `AcquireLock` sets) before it asks about a patch.
Without it `lockForcesAsk` forces ask (patch_level.go:114-124) and
`decidePatch` returns at its first `patchAutoBlocked` check (patch_level.go:429),
so a patch would ask with or without the headless switch and the patch half of
tests 2 and 4 would prove nothing. Test 4's control asserts the patch really is
auto-approved, which is what shows the precondition held.

1. With the config holding `patch_approval = "auto"`, `patch_auto_paths` covering
   the test file, `policy.allow = ["ls"]`, both `require_approval_*` false and a
   session grant already recorded, call `SetHeadless(stub)` and check that
   `policy().ForCommand(["ls"])` is `DecisionAskUser`, a patch description is
   `DecisionAskUser`, and `Grants()` is empty.
2. The same config, driven end to end through the **production wiring**, not a
   tool built by the test. `Request` (app.go:4002-4056) never reads policy: it
   only builds the card and calls `askApproval`. The policy decision for a
   command is made earlier, in the `run_command` tool. The test therefore calls
   the registered tool, `a.reg.Invoke(ctx, "run_command", input)` for
   `["ls"]`. That instance is the one `New` registers (app.go:940), with
   `Policy: appCommandPolicy{app: a}`, which reads `a.policy()` live on every
   call (agent_profile.go:60-76), and `Approver: &approvalAdapter{app: a}`,
   which is the `tool.Approver` (`Request` returns `policy.Decision`,
   tool/apply_patch.go:26-29); `App.Request` itself returns
   `(ApprovalOutcome, error)` and is not a `tool.Approver`. Building a
   `tool.RunCommand` with `Policy: app.policy()` would also test a snapshot
   instead of the live read. The call reaches `ForCommandIn`
   (run_command.go:160), gets `DecisionAskUser`, goes through the adapter to
   `RequestToolApproval` and `Request`, and the stub's `Decide` runs exactly
   once. The tool returns `KindPolicyDenied` "command rejected"
   (run_command.go:174-175) and no process starts. For a patch, the test calls
   the registered `apply_patch` the same way, with a patch that
   `patch_auto_paths` would have approved: `RequestToolApproval` (app.go:4185)
   reads the policy through `decidePatch`, asks, `Decide` runs exactly once, and
   the tool returns `KindPolicyDenied` "patch rejected" (tool/apply_patch.go:132,
   147) with the file unchanged on disk.
3. A deny entry still wins: a command that matches a deny entry returns
   `DecisionDeny` from `ForCommand` with no `Decide` call.
4. A control, with no `SetHeadless` (the interactive path; a recording
   `SetSendFn` collector stands in for the TUI, since no card is expected): the
   same config and the same two registered-tool calls. `ls` is allowlisted and
   runs, and the patch is auto-approved: the file changes on disk and no
   `ApprovalRequested` is collected. (The auto-approval note is added by
   `toolExecutor.Invoke`, app.go:459-465, not by the registry, so the test does
   not look for it.) So the headless switch, not the config or a missing lock,
   made test 2 deny.
5. An agent profile switch under headless (default preset) leaves test 1's
   assertions true.

The config in these tests also sets `allow_session_scoped_grants = true` and
records a session grant before `SetHeadless` (S9), so test 1 shows the grants are
dropped, and `ls` is on the built-in allowlist, so the control (test 4) is
skipped on Windows, where `ls` is not a stock command. The tests run a
`require_approval_for_commands = false` config, so a command that only an
allowlist entry would allow is also asked.

### 2.4 Who can start a headless run, and the type that enforces a decider (W5)

`internal/app/headless.go` adds:

```go
// SetHeadless connects a headless frontend. It must be called before the first
// turn, as Attach is. It returns an error if fe is nil (a nil interface or a nil
// pointer inside one: the check is fe == nil plus a reflect check for a typed
// nil), or if a frontend is already connected.
func (a *App) SetHeadless(fe event.HeadlessFrontend) error
```

It sets `a.fe = fe`, `a.hfe = fe` and `a.headless`, and rebuilds the policy as
section 2.3 says. `Attach` after `SetHeadless` **panics** with a message naming
both calls: `Attach` has no error return and keeps its signature, and a silent
replacement of `a.fe` would leave `a.hfe` and `a.headless` set against a
TUI, so approvals would be answered with no card shown. A test pins the panic.

**A headless App refuses `NewSession`.** `NewSession` returns a new
`ErrHeadlessNewSession` as its first statement when `a.headless` is set, before
it takes `opMu` or creates a file. The reason is the lock order of section 3.3:
`NewSession` is the only caller of `bumpGeneration`, which takes `genMu` for
writing, and a headless `Send` waiting on a slow consumer holds `genMu.RLock`
inside `deliverIfCurrent`. Allowing it would make every later delivery wait
behind that writer for as long as the consumer stalls. The TUI path is
unchanged. A test, in `TestSetHeadlessRejects`, calls `NewSession` after
`SetHeadless` and requires the error and no new session file.

**Call order for the driver (m8-d2).** `SetHeadless` is called before
`AcquireLock` and `ResumeLastSession`. Both send through the outbox, and the lock
warnings go through `SendStatusWarning` (app.go:1295, 1305), which does nothing
while no frontend is set (`a.fe == nil`). Calling `SetHeadless` later drops those
warnings silently. m8-d2's driver test checks the order; m8-d1 documents it in
`SetHeadless`'s docblock. There is no `SetFrontend(event.Frontend)`: an interactive
frontend arrives only through `Attach`. A headless run therefore cannot start
without something that implements `Decide` and `Emits`, and the compiler checks
it. A m8-d2 wrapper around `jsonfe` (a `Frontend` that forwards `Send` and
`Close` to an inner one) does not compile against `SetHeadless` unless it also
forwards `Decide` and `Emits`, so a wrapper cannot silently drop the decider.
Because `a.hfe` is stored at `SetHeadless` time and not recovered by assertion on
each approval, a wrapper that does forward them keeps working through any
further wrapping.
The compile-time assertion `var _ event.HeadlessFrontend = (*Frontend)(nil)` lives
in package `jsonfe` (in `jsonfe.go`), since `app` does not import `jsonfe`. In
`internal/app`, `TestSetHeadlessRejects` is a runtime test: `SetHeadless(nil)`
and a typed nil return an error, a second `SetHeadless` returns an error, a
`SetHeadless` after `Attach` returns an error, an `Attach` after `SetHeadless`
panics, and a `NewSession` after `SetHeadless` returns `ErrHeadlessNewSession`.

### 2.5 Who closes the frontend, and when (W2)

The first draft said the driver "waits for its turn goroutine first". It could
not: no exported method waits on `inFlight` (section 0). m8-d1 now provides the
wait, and puts the whole shutdown in one call so the order cannot be got wrong.

```go
// WaitTurns blocks until inFlight is zero, or ctx is done. inFlight counts every
// turn goroutine RunTurn started and a ManualCompact in progress
// (beginManualCompact, app.go:4883). It returns nil in the first case and
// ctx.Err() in the second. It never cancels anything. Like App.Close's wait it
// runs the WaitGroup wait on its own goroutine, which outlives an expired ctx
// until the count reaches zero.
//
// It must not overlap Submit, RunTurn or ManualCompact: an inFlight.Add at a zero
// count that runs concurrently with this Wait is a WaitGroup misuse. The headless
// driver calls it from the goroutine that called Submit, after Submit has
// returned, and never calls ManualCompact.
//
// A nil return does not mean that no tool goroutine is running: a cancelled turn
// returns without waiting for its tool (section 2.5, "What WaitTurns covers").
func (a *App) WaitTurns(ctx context.Context) error

// CloseFrontend flushes and closes the headless frontend, in a fixed order, and
// is the one call the headless driver makes at the end of a run. It returns nil
// only when every item queued for the frontend was handed to it and the
// frontend's Close reported no loss. Otherwise it returns errors.Join of each of
// these that applies, in this order: ErrTurnsStillRunning, ErrDrainIncomplete,
// ErrEventsDropped and the frontend's Close error. It is safe to call more than
// once; later calls return the first call's result.
func (a *App) CloseFrontend(ctx context.Context) error
```

The errors, all in `headless.go`. Each is matched with `errors.Is`; the counts are
in the message, through `fmt.Errorf("%w: ...", ...)`:

| Error | Means | Count |
|---|---|---|
| `ErrTurnsStillRunning` | step 1's wait ended with `ctx`; wraps `ctx.Err()` | none |
| `ErrDrainIncomplete` | step 3's wait ended with `ctx` while the drain was still running | items still queued, plus one when a delivery was in progress: none of them is confirmed delivered |
| `ErrEventsDropped` | the outbox dropped items the frontend `Emits`: refused by `enqueue` after step 2, or discarded by `drainOutbox` because the root context was already cancelled | those items, counted up to step 5 |
| `ErrFrontendClosing` | returned by `SendEvent`, not by `CloseFrontend` (section 2.1) | none |
| `ErrHeadlessNewSession` | returned by `NewSession` on a headless App (section 2.4) | none |

The frontend's own errors come back through `Close`: for `jsonfe`,
`ErrWriterStalled`, a `Write` error, and `ErrLinesLost` (section 3.3).

The caller of both is the headless driver (m8-d2). The TUI never calls them
(`tea.Program.Run` owns that lifetime). The driver's normal end is
`Submit`, `WaitTurns(ctx)`, `SendEvent(session_ended)`, `CloseFrontend(ctx)`, then
`App.Close`. The sequence inside `CloseFrontend(ctx)`:

1. **Wait for the tracked producers.** `WaitTurns(ctx)`. After it returns nil
   every turn goroutine has returned, so each turn's final event
   (`turn_complete`, `turn_error` or `turn_cancelled`) is already in the outbox.
   It does not prove that no tool goroutine is left: see "What WaitTurns covers"
   below. If `ctx` expires first, `CloseFrontend` records `ErrTurnsStillRunning`
   wrapping `ctx.Err()` and carries on to step 2: it must always reach `Close`.
2. **Stop new items, under the outbox's own mutex.** It takes `a.out.mu`, sets
   `a.out.closing = true`, and releases it. `enqueue` reads `closing` under the
   same `mu` it already takes, and when it is set it does not append, does not call
   `wg.Add`, and **closes the `done` channel of every item it was given that has
   one** (so a `send` that races the shutdown returns at once and its tool
   goroutine does not stay blocked, app.go:3241-3244). After releasing `mu` it
   asks `a.hfe.Emits` about each refused item and adds the ones it emits to
   `a.out.lost` (an atomic counter); it calls nothing of the frontend's while
   holding `mu`. `wg.Add` and the `closing` write are both under `mu`, so every
   `Add` that will ever happen has happened before `closing` is visible, and so
   before step 3's `Wait` starts: no `Add` at a zero count can run during `Wait`.
3. **Drain what is queued, and account for what is not.** `drainOutbox` gains
   two things. It sets `a.out.delivering` under `mu` when it takes an item off the
   queue and clears it under `mu` when that item's delivery has returned. And in
   its discard branch (the root context already cancelled, app.go:3197-3198) it
   adds each discarded item that `a.hfe.Emits` to `a.out.lost`, when `a.hfe` is
   set. Step 3 then waits for `a.out.wg` on a goroutine, bounded by `ctx`. The
   drain goroutine exits only when it finds the queue empty (app.go:3182-3191),
   so a nil wait means every queued item was handed to `fe.Send` or counted in
   `a.out.lost`.
   When `ctx` ends first, step 3 decides under `a.out.mu`, not by which channel
   won the `select`: if `running` is already false, the drain finished and there
   is no error. Otherwise it sets `a.out.abandon = true`, reads
   `n = len(queue)`, plus one if `delivering` is set, and records
   `ErrDrainIncomplete` with `n`. `drainOutbox` checks `abandon` under `mu` at the
   top of each loop; when it is set, it takes the rest of the queue, clears
   `running`, releases `mu`, closes each item's `done`, and exits without calling
   `Send` (those items are in `n`, and are not added to `a.out.lost` as well).
   So from that point the drain goroutine calls `Send` at most once more,
   for the item in delivery, and that item is already in `n`.
4. **Close the frontend once.** `sync.Once` around `a.fe.Close()`. It is called
   even when step 1 or 3 timed out. A headless `Close` is safe to call while a
   `Send` is waiting: it makes that `Send` return without delivering, and its own
   error reports that line as lost (section 3.3, `ErrLinesLost`). So a drain
   goroutine stuck on a slow consumer is released, and the line it held is
   reported twice (in `n` and by `Close`), never zero times.
5. **Report.** It reads `a.out.lost`; when it is not zero it records
   `ErrEventsDropped` with the count. It returns `errors.Join` of what steps 1,
   3, 4 and 5 recorded, in the order of the table above, or nil when nothing was.

**Why this closes the loss in the first design (CR-1).** The loss needed step 3
to time out and step 4 to close anyway: the woken `Send` returned without
enqueuing, the queued items went to a closed frontend, and `CloseFrontend`
returned `Close`'s nil. Now a step 3 timeout always returns
`ErrDrainIncomplete`, and `abandon` stops the drain goroutine from handing a
closed frontend anything but the one item already in delivery, which `n`
counts. When step 3 does not time out, the drain goroutine has exited with an
empty queue and `closing` stops a new one starting, so the app calls no `Send`
after `Close` at all. Lines the frontend accepted but did not write come back as
`Close`'s error. Items the outbox refused or discarded come back as
`ErrEventsDropped`. That is every way a line can go missing between the outbox and
`Close`'s return.

**Drops after `CloseFrontend` has returned** are outside its result, because
nothing can return them. So `enqueue` also logs every refused item that the
frontend `Emits`, at `Warn`, with its Go type, through `a.log`, whenever it
happens; a drop after the return is at least on record. The driver's own events
cannot be lost that way: `SendEvent` returns `ErrFrontendClosing` instead.

**What WaitTurns covers, and what m8-d2 may rely on (W-A).** The first draft said
that after `WaitTurns` "no tool goroutine is running". That is false for a
cancelled turn (section 0, fact 4): the agent runs `Invoke` on its own goroutine
(agent.go:767-770) and, when the turn's context ends, returns without waiting for
it (agent.go:772-778). For a turn that ended without its context ending, the
agent only went on after it received each tool's result (agent.go:779), so every
`Invoke` of that turn had returned, and its `tool_completed` was queued ahead of
the turn's final event.

A straggler `Invoke` after a cancelled turn is safe for these reasons, not because
anything waits for it:

- Its `send` before step 2 is queued and delivered like any item. Its `send` after
  step 2 is refused by `enqueue`, which closes its `done` (so it does not block),
  adds nothing to the `WaitGroup`, and counts the item in `a.out.lost`.
- If it asks for an approval, `askApproval` registers it and `send`s the
  `approval_requested` item. After step 2 that item is refused, so `jsonfe` never
  saw the ID, and `Decide` treats it as an orphan: it returns `ApprovalDeny` and
  writes no line (section 3.2). After `Close`, `Decide` returns `ApprovalDeny` and
  writes nothing (section 3.3). `Decide` never blocks. `Resolve` queues something
  only for `ApprovalSession`, which m8-d1 never returns, and that would be refused
  by `closing` too.
- `App.Close`'s `rootCancel` ends the tool's context and every `askApproval` wait,
  so the straggler ends by then at the latest, as it does in the TUI today.

m8-d2 may rely on: each turn's final event is in the outbox once `WaitTurns`
returns nil, so it precedes `session_ended`; a straggler cannot hang or panic the
shutdown; and a line a straggler loses is reported by `CloseFrontend`
(`ErrEventsDropped`). m8-d2 may **not** rely on: no tool running after `WaitTurns`
when the turn was cancelled; the straggler's side effects having ended before
`App.Close`; or no `tool_*` line following `turn_cancelled` in the stream (a
straggler's line queued between `WaitTurns` and step 2 is delivered after it).

**The untracked producers.** `sendQuotaGaugeAsync` (app.go:2525-2539) starts its
own goroutine, `Resolve` queues with `sendAsyncSequence`, and a straggler `Invoke`
is above. None can be waited for by `WaitTurns`. They compose with this shutdown by
the `closing` flag, not by being waited on: one that enqueues before step 2 is
delivered or drained like any item; one that enqueues after is refused by
`enqueue` (nothing blocks, nothing is added to the `WaitGroup`). The gauge is a
TUI-only message (`tui.QuotaGaugeMsg`), so `Emits` is false for it and its drop
is not a lost line and does not fail `CloseFrontend`. A later producer that is
neither fire-and-forget nor waited for is a bug the `closing` flag turns into a
refused item, reported if the frontend emits it, instead of a hang or a panic.

**Order against `App.Close` (enforced).** `App.Close` calls `rootCancel` first
(app.go:1334), after which `drainOutbox` discards what is still queued. So
`CloseFrontend` must come before it. `App.Close` enforces the order for a
headless App: if `a.headless` is set and `CloseFrontend` has not run (an atomic
flag set at its start), `App.Close` logs a warning through `a.log` ("App.Close
before CloseFrontend: queued events are discarded") and sets `closing` itself, so
nothing enqueued after the cancel is added to the `WaitGroup` or left blocked.
It does not close the frontend on its own authority (the cancel has happened, so
the flush would be of discarded lines). The interactive path never sets
`a.headless`, so `App.Close` is unchanged for the TUI. A test pins the warning.

**Text flush.** The coalescing buffer (section 3.4) is flushed by `Close`, before
it returns, as the last write (after any held tool-output tails, section 3.5). It is also flushed when an emitted event arrives
or a text block changes, so a run that ends normally gets its last `text` line
from the `turn_complete` flush and a run that ends by SIGINT gets it from `Close`.

**Close on SIGINT, with a true bound (W-1).** m8-d2 cancels the root context on
SIGINT. The turns end as cancelled, the outbox discards what is queued, and the
driver calls `CloseFrontend(ctx)` with a short context (m8-d2 picks it; 2s is
suggested). The bounds add up as: `WaitTurns` at most `ctx`, the drain wait at
most the rest of `ctx`, then `jsonfe.Close` at most its close limit (15s by
default), and at most its close timeout (5s) when the consumer has stopped
reading (section 3.3). A `Send` waiting on a full queue, which is the only place
a drain can sit, is woken by `Close` instead of running out its 30s write
timeout, so the old "30s + 5s" does not apply. A `Send` cannot sit in `w.Write`,
because only the writer goroutine calls it (section 3.3).

Two points, two bounds (W3, review 2c). The figures above bound
**`CloseFrontend` returning**: at most `ctx` + 15s, and at most `ctx` + 5s against
a consumer that has stopped. The driver then calls `App.Close`, which cancels the
root context and waits for `inFlight` for up to `closeGrace`, 2s
(app.go:1336-1344, 1384). On the SIGINT path `WaitTurns` may have ended with
`ctx` while a cancelled turn was still unwinding, so that wait can run its full
2s. **Exit 130 is therefore reached in at most `ctx` + 15s + 2s, and at most
`ctx` + 5s + 2s against a stopped consumer**; with the suggested 2s `ctx`, 19s
and 9s. m8-d2 states both pairs, and names which point each bounds. What follows
the wait in `App.Close` (closing the session store) is file work with no timer
of its own, and is not in either figure; it is the same work the TUI's exit does
today.

**Amended by m8-d9 (step 4d-fp, review 5d-f W2).** When a `git_commit` call is
still settling as `closeGrace` runs out, `App.Close` waits up to
`commitCloseGrace` (20s) more, so the session line of a commit that was made is
written (`m8-d9-git-commit-design.md` 5.6). The exit after a first signal is then
at most `ctx` + 15s + 2s + 20s, and `ctx` + 5s + 2s + 20s against a stopped
consumer: 39s and 29s with the 2s `ctx`. The driver closes the App with
`App.CloseHurry(hurryCtx)`, so a second signal ends that extra wait at once, and
one that came before `App.Close` skips it: the 19s and 9s figures then hold
again, and the commit stays in the history without its session line. The
figures are restated in `cmd/kirsch/run_driver.go` above `interruptWaitBound`.

On this path the outbox discards what it holds, so `CloseFrontend` normally
returns `ErrEventsDropped` (and `ErrDrainIncomplete` if `ctx` ran out). That is
the loss being reported, as section 3.3 requires; it is not a second failure.
m8-d2 maps it: a run interrupted by SIGINT exits 130 whatever `CloseFrontend`
returns (open question 7). Exit-code precedence for m8-d2 (S9): a SIGINT exits
130 first; then an output failure (`Failed()` closed); then the run's own result.

**Hand-off for m8-d2 on the first SIGINT (A4, S8).** The goroutine that called
`Submit` (never the signal handler) runs `CancelTurn`, then a bounded `WaitTurns`,
then `EndSession(endCtx, "cancel")`, then `SendEvent(session_ended)`, then
`CloseFrontend`, then `App.Close`. Cancelling the root context is the fallback,
and `EndSession` still runs after it. `CancelTurn` goes first: cancelling the
root context first would make the outbox discard the final events.

**Tests, in `internal/app`, each of which fails without the piece it covers.** All
use a recording stub `HeadlessFrontend` whose `Close` returns nil unless a test
says otherwise, and no `SetSendFn` (section 2.1), run
under `-race`, and set the `inFlight` count with the same `Add`/`Done` calls
`RunTurn` makes, since a test needs no real model:

1. `TestWaitTurnsReturnsWhenTurnsEnd`: with one `inFlight.Add(1)` held, `WaitTurns`
   with a 50ms context returns `context.DeadlineExceeded`; after `Done`, it
   returns nil. Fails if `WaitTurns` ignores `inFlight` or ignores `ctx`.
2. `TestCloseFrontendWaitsForTurnsThenDelivers`: the enqueue is forced to happen
   after `CloseFrontend` has entered its wait, by a gate, not left to timing.
   `WaitTurns` calls a test-only hook field, `waitTurnsHook` (the same pattern as
   `quotaQueueHook`), after it has started its wait goroutine and before it
   blocks. With one `inFlight.Add(1)` held, a goroutine standing for a tool
   goroutine waits on a channel the hook closes, then queues `turn_complete`
   through the outbox, then `Done`s. `CloseFrontend` must return nil only after
   the stub has received the item, and the stub's `Close` must run after that
   `Send`. Fails if step 1 is missing: the hook never runs, the item is never
   queued, and `CloseFrontend` returns with the stub empty. (Were the hook kept
   and the wait dropped, step 2 would set `closing` first and the item would be
   refused: the stub is empty again.)
3. `TestCloseFrontendBoundedWhenTurnsHang`: `inFlight` never released, nothing
   queued, `ctx` 50ms: `CloseFrontend` returns in under a second, the error
   satisfies `errors.Is(err, ErrTurnsStillRunning)` and not
   `ErrDrainIncomplete` (the drain was idle, so step 3 decides "finished" under
   `mu`), and the stub saw `Close` once. Fails if the wait is unbounded, if
   `Close` is skipped, or if step 3 decides by the `select`.
4. `TestEnqueueAfterClosingDoesNotAddToWaitGroup`, two parts.
   (a) Deterministic: after `CloseFrontend` has returned, call
   `sendAsyncSequence` with an event and `a.send` with another. Both return at
   once, the stub's count of `Send` calls is unchanged, and no `Send` reaches the
   stub after its `Close`. (b) A race: 1,000 iterations, each racing a burst of
   `sendAsyncSequence` calls against `CloseFrontend`, under `-race`. Every
   iteration ends with no panic and no `Send` reaching the stub after its
   `Close`. Fails (a "WaitGroup is reused" or misuse panic, or a delivery after
   `Close`) if `closing` is not set and read under `out.mu`.
5. `TestSendAfterClosingReturnsAtOnce`: after `CloseFrontend`, `a.send` returns
   within 1s with the root context **not** cancelled. Fails if a dropped item's
   `done` is not closed (the call then blocks until the context ends).
6. `TestCloseFrontendOnce`: two calls, the stub's `Close` runs once, the second
   returns the first's error.
7. `TestShutdownOrderKeepsFinalEvents`: queue `turn_complete`, `session_ended`
   and a last text delta, call `CloseFrontend` and then `App.Close`: the stub
   has all three and `CloseFrontend` returns nil. The control runs `App.Close`
   first, with the stub's first `Send` (`turn_complete`) held on a gate that the
   test releases only after `App.Close` has returned, so `rootCancel` has
   happened and the result does not depend on timing. The item inside `Send` is
   past the root check (app.go:3197-3200), so it is still delivered: the stub
   ends with `turn_complete` only, `session_ended` and the text delta are lost,
   and the warning of the order rule is logged. Fails if the order is not as
   stated, or the warning is missing.
8. `TestUntrackedProducerAfterClosing`: the gauge goroutine must really reach its
   enqueue, so the test gives the App a quota for the endpoint `mainEndpoint`
   returns, following the harness in quota_gauge_test.go:260-275
   (`cfg.Provider.Quotas` keyed by that endpoint, `SetGetenv`, and `holdHook` as
   `quotaQueueHook`), on an App with the recording stub and no `SetSendFn`.
   Without the quota, `sendQuotaGaugeAsync` returns before the enqueue
   (app.go:2527-2529) and the test would prove nothing. It calls
   `sendQuotaGaugeAsync(currentGen(), mainEndpoint())`, waits for the hook to
   report entry (the goroutine then holds `gaugeMu`, just before
   `sendAsyncSequenceFenced`, app.go:2535-2538), runs `CloseFrontend`, and
   releases the hook. Nothing panics or blocks, nothing is delivered, and
   `CloseFrontend` returned nil because the gauge is not emitted. Fails if a
   refused item adds to the `WaitGroup` (a panic under `-race`), or if refused
   items are counted without asking `Emits`.
9. `TestCloseFrontendReportsUndrainedItems` (CR-1, step 3 timeout): the stub's
   `Send` for the first item blocks until the stub's `Close` is called, and then
   returns without recording it, as `jsonfe`'s woken `Send` does. Queue three
   items with `sendAsyncSequence`, with `inFlight` at zero, and call
   `CloseFrontend` with a 50ms `ctx`. It returns within 1s with
   `errors.Is(err, ErrDrainIncomplete)` and a count of 3 (two queued, one in
   delivery); the stub recorded no line; and no `Send` call started after the
   stub's `Close` began. Fails without the fix in both ways the first design
   failed: `CloseFrontend` returned the stub's nil, and the second and third
   items went to `Send` after `Close`.
10. `TestCloseFrontendReportsRefusedEvents`: a test-only hook field,
    `afterClosingHook`, runs between steps 2 and 3. In it the test queues an
    `event.Notice` and a `tui.QuotaGaugeMsg`. `CloseFrontend` returns
    `ErrEventsDropped` with a count of 1, and the stub received neither. Fails if
    refused items are not counted (nil) or not filtered through `Emits` (count 2).
11. `TestCloseFrontendReportsDiscardAfterCancel`: the stub's first `Send` is held
    on a gate; three items are queued; the test cancels the root context, then
    releases the gate, then calls `CloseFrontend`. The first item is delivered,
    the other two are discarded, and `CloseFrontend` returns `ErrEventsDropped`
    with a count of 2. Fails if `drainOutbox`'s discards are not counted.
12. `TestSendEventAfterClosing`: `SendEvent` after `CloseFrontend` returns
    `ErrFrontendClosing` and the stub receives nothing; `SendEvent` before it
    returns nil and its event is delivered.

## 3. The JSON frontend

Package `internal/jsonfe`. It imports `encoding/json`, `errors`, `fmt`, `io`,
`reflect`, `slices` (the ascending-`ID` order of section 3.5's `Close` flush),
`sync`, `sync/atomic`, `time`, `internal/event` and
`internal/textsafe`, and nothing else of ours.

```go
func New(w io.Writer, opts ...Option) *Frontend  // *Frontend implements event.HeadlessFrontend
```

Options: `WithWriteTimeout(d)` (default 30s), `WithCloseTimeout(d)` (default 5s:
no line completed for this long during `Close` is a stall) and
`WithCloseLimit(d)` (default 15s: the most `Close` waits in total). Section 3.3
gives the meaning of each.

`Emits(msg)` (the `HeadlessFrontend` method of section 2.1) is true for a value
whose type is a `Types` entry or in the `consumed` list (`AssistantTextDelta`),
and false for everything else. It looks the type up in a map built once from
`Types` at package init, so it takes no lock.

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
`var Types = []TypeEntry{...}` of `{Type string; Event any; Omit []string}` (zero
values; `Omit` names the Go fields a line leaves out, today only `Lines` of
`context_added`, A1), which doubles as m8-d11's input. A nil slice encodes as `[]`,
never `null`: `jsonfe`'s encoder does it, so the event types carry no tag options
for it. Its companion is `var NotEmitted = []any{...}` of zero
values of the exported `internal/event` struct types that `jsonfe` deliberately
never writes (below), so that "not in `Types`" is always a decision on record. Escaping is done by `encoding/json` with
`SetEscapeHTML(false)`, so a `<` stays readable.

**Events emitted** (`type` : Go type):

| `type` | Go type | Notes |
|---|---|---|
| `session_started` | `event.SessionStarted` | sent by the driver (m8-d2) |
| `session_ended` | `event.SessionEnded` | sent by the driver (m8-d2) |
| `text` | `event.AssistantText` (new) | `{block_id, text}`: see section 3.4 |
| `tool_started` | `event.ToolStarted` | |
| `tool_target` | `event.ToolTarget` | |
| `tool_output` | `event.CommandOutputChunk` | incomplete tails carried per `id`: section 3.5 |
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
the table without error. The three `internal/event` types in that list,
`ThinkingDelta`, `Budget` and `AgentChanged`, are the contents of `NotEmitted`;
the tui-only messages are not in `internal/event` at all, so they need no entry.

The one rule that keeps the three lists honest: every exported struct type in
`internal/event` is either a `Types` entry (a type `jsonfe` writes as a line,
which includes `AssistantText`, written by the coalescer), listed in
`NotEmitted`, or in the short exported `Consumed` list (`AssistantTextDelta`,
input to the coalescer and never a line itself; `Emits` reads it, so it lives in
the package, not in the test). Section 3.5's tests enforce it.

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

The other direction, a request that `Send` wrote and `Decide` never answers
(the turn is cancelled between the two), leaves an `approval_requested` line with
no `approval_denied`. That is the consumer's to read as "cancelled": m8-d2's count
of denials counts only `approval_denied` lines, so it is not inflated. To keep the
seen set from growing, `Decide` deletes the ID from it when it runs, whichever
branch it takes, and `Close` discards the set. A second `Decide` for the same ID
is therefore also an orphan and writes nothing. (Tests: seen then decided writes
one line; an unseen ID writes none; a repeated ID writes one line only.)

`Close` counts each ID still in the seen set when it discards it (W1, review 4b)
as one lost event, in the same `dropped` count as an event turned away after a
latch (section 3.3). A `Decide` that comes after `Close` returns the denial and
writes nothing, so without that count the consumer would read a request with no
answer and nothing would report it, and `CloseFrontend` could return nil. The
answer to the tool is still the denial. (Test: a request is seen, `Close` runs,
`Decide` follows: `Close` returns `ErrLinesLost` with a count of 1, and `Decide`
returns the denial and writes nothing.)

### 3.3 A stalled writer: fail fast, end the run (W1)

An `io.Writer` cannot be interrupted, so a consumer that stops reading a pipe
stalls `Write` for good. The policy is the restrictive one: **a stall ends the run
with an error. It never hangs, and it never drops lines silently.** Lines are not
dropped and the run continued, because a consumer that has lost a line cannot
trust the stream, and `seq` would then carry a gap the run did not intend.

How it works:

- `Send`, `Decide` and `Close` do not call `w.Write`. A single writer goroutine
  does, one `Write` per line, in order. Each line is encoded, given its `seq`
  and put on a queue under one mutex, so order and `seq` are fixed at enqueue
  time and a line is never split.
- **The writer's three counters (W1, review 2c).** The writer takes a line off its
  lane under the mutex and then calls `Write` **without** the mutex, so a line can
  be on no lane and not yet written. Emptiness of the lanes therefore says
  nothing about whether the last line is out. Three values, all read and written
  under the mutex, carry the truth instead: `issued`, the highest `seq` handed
  out (taken when a line is put on a lane); `written`, the number of lines whose
  `Write` returned with no error; and `inWrite`, set when the writer takes a line
  and cleared when that line's `Write` returns, either way. Because `seq` starts
  at 1 and the writer stops at the first failed `Write`, `written` is also the
  highest `seq` delivered, and the lines given a `seq` but not delivered are
  exactly `issued - written`: those still on a lane, the one inside `Write`, and
  the one whose `Write` failed. Close's cases and `ErrLinesLost` are defined on
  these values below, not on the lanes.
- **Two lanes, one `seq`.** The *data lane* is a bounded queue of 256 lines, the
  lane `Send` uses. The *control lane* is the lane for callers that must never
  wait: `Decide` puts its `approval_denied` line there, and the text flush that
  `Decide` triggers (section 3.4) goes there too. It has its own cap of 1,024
  lines, which is far above the number of approvals one run can have waiting at
  once (each is a tool goroutine blocked in `askApproval`); I did not verify an
  exact bound on tool parallelism, so a full control lane latches
  `ErrWriterStalled` rather than blocking, as the safe choice. A line's `seq` is taken
  under the mutex when it is put on its lane, so the writer picks, at each step, the
  head with the lower `seq`, and the stream is in `seq` order whichever lane a line
  came from. (`approval_denied` always follows its `approval_requested`: `send`
  returned only after that line was queued, so it has the lower `seq`.)
- **`Send` does not hold the mutex while it waits.** When the data lane is full,
  `Send` releases the mutex and waits on a channel the writer signals after every
  completed line, on the `closed` channel and on the `failed` channel, then takes
  the mutex again and re-checks for space; the `seq` is taken only when the line is
  actually put on the lane. So `Decide`, `Close` and the writer can always take
  the mutex while a `Send` waits, and nothing a `Decide` needs is held by a
  waiting `Send`.
- **A stall is no progress, not a full queue.** The stall timer is progress-based:
  while the data lane stays full, `Send` waits one write timeout (default 30s) and
  then compares the writer's count of completed lines with the count it saw when it
  started waiting. If the count has moved, the consumer is slow but alive, and
  `Send` goes on waiting. If it has not, the writer has completed no line for a
  whole timeout, and the frontend **latches** `ErrWriterStalled`. A `Write` that
  returns an error latches that error at once. After a latch the frontend writes
  nothing and every later `Send` returns at once. A busy but healthy consumer
  therefore never latches a failure; neither does `Decide`, which does not wait.
- **Why the timer counts the writer's progress and not the `Send`'s wait (W-C).**
  A `Send` waits for space on the data lane, and space there frees only when a
  data-lane line is written. The writer takes the lower `seq` head, so control-lane
  lines that were queued before the data lane's head are written first, and a
  waiting `Send` sees no space for as long as they take, though the writer is
  completing lines all the time. A plain per-`Send` timer would latch a live
  consumer then, and lose the lines behind it. That happens only when approvals
  interleave with a full data lane, which is uncommon, so the progress timer buys
  little in the common case; it is kept because it costs one counter read per
  timeout and is the definition the bullet above states ("a stall is no
  progress").
  Test 4 below is built on exactly that interleaving, so it fails for a
  per-`Send` timer.
- **After `Close`.** `Close` sets `closed` under the mutex. `Send` after that
  returns at once, delivering nothing. `Decide` after that returns `ApprovalDeny`,
  writes nothing, and does not touch the lanes. The lanes are slices guarded by
  the mutex, not channels, and no channel the callers write to is ever closed
  (`closed`, `failed` and the signal channel are only closed or signalled by
  their owner, once, under `sync.Once` where needed), so there is no send on a
  closed channel by construction. `Close` also wakes any `Send` waiting for space;
  that `Send` sees `closed` and returns without enqueuing. Each waiting `Send`
  registers itself under the mutex (a `waiting` count), so when `Close` sets
  `closed` it reads, in the same critical section, how many lines are about to be
  turned away, and adds them to its lost count. A `Send` that arrives after
  `closed` is set is outside the contract the App keeps (section 2.5: the App
  calls no `Send` after `Close`, except the one item it already counts in
  `ErrDrainIncomplete`); it returns at once and is not counted again.
- The latched error is **returned by `Close`**, as the first error only, joined
  with `ErrLinesLost` when `Close` turned lines away or left them unwritten.
- `ErrLinesLost` (new) means lines `jsonfe` accepted, or was handed while
  closing, that were not delivered. The count is `issued - written` when `Close`
  stopped waiting (the lines still on the lanes, **plus the line inside `Write`**,
  plus a line whose `Write` failed), plus the `Send`s woken by `Close`, which
  never got a `seq`. Its message carries the count. The lines that were written
  are a prefix of the stream with no `seq` gap, so a consumer sees where it stops.
  The count errs toward over-reporting in one case only: a `Write` that `Close`
  gave up on can still complete after `Close` has returned, so that one line may
  reach the consumer though it was counted.

  **The count covers everything handed to the frontend (2d W-1).** It also
  includes each event `Send` or `Decide` turned away because the frontend had
  latched, each event that arrives after `session_ended` was queued, and each
  `approval_requested` still undecided when `Close` runs (section 3.2)
  (`dropped`). `Close` therefore reports
  `issued - written + woken Sends + dropped`. The units are lines for the first
  term and events for the others: an event that would have made several lines
  (held tails, a text flush) counts once. The count is an honest lower bound on
  what the consumer did not see, not a line count. A `Send` that begins after
  `Close` has returned is outside the contract and is not counted. The counts of
  `ErrDrainIncomplete`, `ErrEventsDropped` and `ErrLinesLost` can overlap, since
  each is taken at a different point and an item can be in two of them (S10); a
  consumer must not add them.
- **`session_ended` is the last line (2d W-2).** Held tool-output tails are
  written in the `session_ended` group: the text buffer, then the tails by
  ascending `ID`, then `session_ended`. After that the frontend is `ended`, and
  any later event is counted in `dropped` and not written. A tail is never
  written after `session_ended`.
- **After the writer has failed, `Close` stops at once (S3).** When the failed
  channel has closed, `Close` does not wait for progress that cannot come.
- **The writer goroutine exits after `Close` (2d S5).** It is abandoned only in
  cases 2 and 3 below; otherwise it returns once `closed` is set and the lanes
  are empty.
- **The stall baseline resets in each window (2d S4).** The timer measures time
  since the last completed line or since the line began, not since the process
  began.
- `Frontend.Failed() <-chan struct{}` closes when the error is latched. The
  m8-d2 driver watches it and cancels the root context, which discards the rest
  of the outbox, then exits with an output-error code. (The exit code is m8-d2's
  to pick, outside the codes 0, 2, 3, 4, 5 and 130 that the milestone lists, or
  under one of them: m8-d2 decides.)
- `Decide` never blocks on the writer or on a waiting `Send`: it takes the mutex
  (which a waiting `Send` has released), puts its lines on the control lane and
  returns `ApprovalDeny`. The answer does not depend on the write.
- `Close` sets `closed`, wakes any waiting `Send`, writes any held tool-output
  tails (section 3.5) and then flushes the text buffer as the last line (section
  3.4), both on the control lane, so `Close` never waits for space (a control lane
  without room latches `ErrWriterStalled`, as for `Decide`), signals the writer
  goroutine to drain what is queued,
  and waits. **The wait is progress-based within an overall bound (W-D).** It
  ends in one of three ways:
  1. **Every `seq` handed out has had its `Write` return**: `written == issued`
     and `inWrite` is false, checked together under the mutex (W1, review 2c).
     Empty lanes are not enough, because the last line can still be inside
     `Write`. `Close` returns the latched error, if any, joined with
     `ErrLinesLost` for any woken `Send`s, or nil.
  2. No line completed for one close timeout (default 5s): the consumer has
     stopped. `Close` latches `ErrWriterStalled` if nothing was latched yet.
  3. The close limit (default 15s) has passed since `Close` began, though lines
     were still completing: a slow but live consumer with a deep queue. This is
     the honest limit: a run must end, and 15s covers a full data lane
     (256 lines) plus a flush at up to about 55ms a line. Below that rate,
     lines are lost.
  If an error is already latched when `Close` begins, or is latched while it
  waits, the writer writes nothing more, so `Close` does not wait for progress
  that cannot come: it goes straight to the return of cases 2 and 3.
  In cases 2 and 3 it returns the latched error joined with `ErrLinesLost`
  counting `issued - written` plus the woken `Send`s (the bullet above), sets
  `abandoned` under the mutex, and abandons the writer goroutine, which may be
  stuck inside `Write`. The writer checks `abandoned` under the mutex before it
  takes each line, so after `Close` returns at most the one line already inside
  `Write` can still reach the consumer. The process is about to exit, so the leak
  is accepted and said so in the docblock. `Close` therefore cannot hang, and a
  line it gives up on is reported, never dropped silently. The first draft's
  fixed 5s, which turned a slow but live consumer into `ErrWriterStalled`, is
  gone.
- What the stall costs the rest of the app: a `Send` that waits holds
  `genMu.RLock` (app.go:3113-3120) and, through `send`, its tool goroutine (the
  one that called it). Until the latch, that lasts as long as the consumer makes
  no progress for one write timeout; after the latch every `Send` returns at
  once, so the outbox drains. A `Send` already waiting when the root context is
  cancelled is not interrupted by `drainOutbox` (app.go:3197-3200 checks only
  before delivery). Two things end it: the latch, and `Close`, which
  `CloseFrontend` calls once its context expires (section 2.5). The second is what
  lets m8-d2 reach exit 130 without waiting out the write timeout. No
  `bumpGeneration` can be waiting for the write lock, because a headless App
  refuses `NewSession` (section 2.4).

Tests, all under `-race`:

1. A writer that blocks forever makes `Failed()` close within the write timeout
   (the test sets 50ms), `Close` returns `ErrWriterStalled` within the close
   timeout, a later `Send` returns at once, and `Decide` returns `ApprovalDeny`
   while the writer is blocked.
2. A writer that returns an error on its second line makes `Close` return that
   error and the first line is intact.
3. **Decide while Send waits on a full queue (W-2):** the writer is held on a
   gate, 256 lines fill the data lane, one more `Send` is started in a goroutine
   and is seen to wait. `Decide` for a seen ID returns `ApprovalDeny` within
   100ms, `Failed()` is not closed, and no latch is set. Releasing the gate lets the
   waiting `Send` finish, and the output holds the `approval_denied` line, with
   every `seq` in order with no gap. Fails if `Send` holds the mutex while it waits
   or if `Decide` uses the data lane.
4. **A live consumer behind control-lane lines does not latch (W-C).** The writer
   completes one line per token from the test, and the write timeout is 100ms.
   With no tokens given: 40 `Send`s of `approval_requested` (data lane, `seq`
   1-40), then 40 `Decide`s for those IDs (control lane, `seq` 41-80). Give 40
   tokens: the writer writes `seq` 1-40 and the data lane is empty. Fill the data
   lane with 256 more lines (`seq` 81-336). **Start the token feed now, one token
   every 20ms, and only then** start one more `Send` in a goroutine (W4, review
   2c). The feed is running before that `Send` begins to wait, so every progress
   window the `Send` opens already has tokens arriving in it, however long the
   test takes to see the `Send` waiting. The order of the lanes does not depend
   on when the feed starts: `seq` 41-80 are the lower head, so they are written
   before `seq` 81 whatever the timing, and the waiting `Send` sees no space for
   about 800ms (40 tokens at 20ms), eight write timeouts, while a line completes
   every 20ms. The test records that it saw the `Send` waiting while `seq` 81 was
   still unwritten, and fails as inconclusive if not (with 800ms of margin, that
   is a test-harness fault, not a pass). `Failed()` stays open, the waiting `Send`
   completes once `seq` 81 is written, and every line arrives in `seq` order with
   no gap. Fails for a plain per-`Send` timer, which latches after 100ms, an
   eighth of the wait. The timeout is 100ms, not 50ms, so a feed goroutine
   delayed under `-race` has five token intervals of slack per window instead of
   two and a half; it stays well under the 800ms wait, which is what keeps the
   test able to fail.
5. **`Close` wakes a waiting `Send` (W-1):** with the data lane full and the writer
   on a gate, `Close` is called while a `Send` waits; that `Send` returns within
   100ms, long before the 30s default timeout (the test uses a 10s write timeout
   to show it), and `Close`'s error satisfies `errors.Is(err, ErrLinesLost)` with
   the woken line in its count. Fails if `Close` does not count the waiting
   `Send`.
6. **After `Close` (W-3):** `Send` and `Decide` after `Close` return at once, write
   nothing (the buffer's length is unchanged) and `Decide` returns `ApprovalDeny`;
   and 200 goroutines calling `Send` and `Decide` while `Close` runs end with no
   panic and no data race.
7. **`Close` waits for a slow but live consumer (W-D):** a writer that takes 10ms
   per line, 100 lines queued, close timeout 40ms, close limit 10s. `Close`
   returns nil after every line is written. Fails for a fixed close timeout,
   which gives up after 40ms.
8. **`Close`'s overall limit reports what it leaves (W-D):** the same writer
   with 200 lines and a close timeout of 40ms, close limit 300ms. `Close` returns within about 400ms with
   `errors.Is(err, ErrLinesLost)` and a count equal to 200 minus the lines
   written, and the written lines are `seq` 1 to n with no gap. Fails if `Close`
   overruns the limit or loses lines without reporting them.
9. **A stopped consumer during `Close`:** a writer that blocks forever after its
   first line, close timeout 50ms, close limit 10s. `Close` returns within about
   100ms with both `ErrWriterStalled` and `ErrLinesLost`. Fails if the stall is
   not progress-based (it would wait the full limit) or the loss is not
   reported.
10. **`Close` waits for the line inside `Write` (W1, review 2c).** Three lines are
    queued and the writer's `Write` for the third is held on a gate, so the lanes
    are empty while that line is in progress. Close timeout 50ms, close limit
    10s. (a) The gate is never released: `Close` returns within about 100ms with
    `ErrWriterStalled` and `ErrLinesLost` with a count of 1, and the output holds
    `seq` 1 and 2. (b) The gate is released 20ms after `Close` begins: `Close`
    returns nil only after the third `Write` has returned, and the output holds
    `seq` 1-3. Fails if "done" is read off the lanes: (a) would return nil with a
    line unwritten, or count 0, and (b) could return before the third line is
    out.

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

A flush triggered by `Decide` writes its `text` line on the control lane, next to
the `approval_denied` line, so `Decide` still does not wait (section 3.3).

**A flush and the event that caused it are enqueued together.** When an emitted
event arrives in `Send` with text buffered, two lines go out: the `text` line,
then the event's line. A `ToolCompleted` whose tool has output bytes held
(section 3.5, "Streamed output") adds a third, in a fixed order: the `text`
line, the held `tool_output` line, then the `tool_completed` line. `Send` waits
until the data lane has room for all of them (at most three), then encodes them
and puts them on the lane in one hold of the mutex, with consecutive `seq`
values, so no other line can fall between them and the stall timer counts one
wait, not several. The lane's cap of 256 is far above 3, so the wait always ends
once the writer progresses. (The same group is the natural place for any later
"flush before this event" rule: it is a short list of pending lines ahead of the
event, not a special case per kind.) `Decide` puts its flush and its
`approval_denied` line on the control lane the same way, in one hold; if the
control lane has fewer than two free slots it latches `ErrWriterStalled` (section
3.3), as it does for one.

**Text is scrubbed once, at flush.** The coalescer buffers the raw deltas of a
block and runs `textsafe.Scrub` over the joined text when it writes the `text`
line, not over each delta. A model can split an escape sequence or a CRLF pair
across two deltas; scrubbing each delta on its own would leave the halves (an
ESC turned into `·` followed by a printable `[31m`, or a lone `\r` turned into
`·`). Scrubbing the whole block sees each sequence whole.

**One block can still produce more than one `text` line.** A flush by an emitted
event ends the line, and later deltas of the same `block_id` (the model keeps
writing after a tool card) start a new line with that `block_id`. A consumer that
wants the whole block joins the `text` lines with equal `block_id` in `seq` order;
m8-d2's final report is the last `text` line, which holds everything written
after the last other emitted event, that is the model's closing reply. The contract in m8-d11's schema docs says so, and a `jsonfe` test covers a
block split by a tool event and joined by `block_id`.

### 3.5 Text fields: send the text with its control characters cleaned, not the TUI's rendering (W7)

**Decision: option (ii), with a small scrubber.** `jsonfe` does not apply
`textsafe.Sanitize`. Every string field goes through one new function,
`textsafe.Scrub`, which:

1. strips ANSI escape sequences (`clipboard.StripANSI`),
2. turns CRLF into LF,
3. replaces every other control character with `·`: `IsControl` (the TUI's
   predicate: C0, DEL, C1, U+FFFD, the bidi controls) except `\n` and `\t`, which
   `IsControl` reports as true (they are C0) but `Scrub` exempts, plus the Unicode
   tag characters U+E0000-U+E007F, which `IsControl` leaves alone (section 1, "Two
   predicates, on purpose"), and
4. keeps `\n` and `\t`, and does nothing else.

`clipboard.Clean` is a different function with a different set and stays as it
is; `Scrub` does not call it.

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
cost of the byte values `Scrub` replaces. That cost is the one documented loss:
colour codes in tool output, and control and bidi characters, do not survive.

The contract that m8-d11's schema docs must state: *string fields hold the text as
written, with terminal escape sequences removed and other control characters
replaced by `·`; tabs and newlines are kept; there is no width limit, except for
the fields listed next.* A consumer that prints it to a terminal may still want
its own width handling.

**Streamed output: incomplete tails are carried (W2, review 2c).** `text` is
scrubbed whole at flush (section 3.4), but `tool_output` is not coalesced: each
`CommandOutputChunk` is a raw `Write` buffer of the running command
(`capWriter.Write` hands `string(p)` to the progress sink, run_command.go:340-349),
cut wherever the operating system cut it. A chunk can therefore end inside a
multi-byte UTF-8 character, an escape sequence or a CRLF pair. Scrubbed on its
own, each half of a split `é` decodes as U+FFFD, which `IsControl` includes, so
ordinary non-ASCII output would turn into `··`; a split escape would leave a `·`
and the printable rest (`[31m`); a split CRLF would leave a `·`. The first case is
far the most common.

So `jsonfe` keeps, per tool `ID`, the bytes at the end of a chunk that cannot be
judged yet, and puts them in front of that tool's next chunk:

- `textsafe.CarryLen(s)` returns how many trailing bytes of `s` to hold back: the
  longest of (a) an incomplete UTF-8 sequence, one to three bytes that
  `utf8.FullRune` reports as not yet a whole rune (an invalid byte is a whole
  rune by that test and is never carried, so garbage does not wait for more);
  (b) a `\r` that may start a CRLF pair: the longest suffix of at most 256 bytes
  that is a `\r` followed by nothing but complete escape sequences and then
  optionally one unfinished one, or one lone trailing `0xC2` (the first byte of
  U+0085, which `Scrub` also treats as a line break). The `\r` must lie outside a
  complete escape: a `\r` inside an OSC that has its terminator is part of that
  escape and is not a CRLF candidate (`Scrub` strips escapes before it joins CRLF,
  so `\r`, an escape and `\n` scrub whole to one LF); (c) an escape sequence that has
  started but not ended: the longest suffix of at most 256 bytes that is a proper
  prefix of one of the forms `clipboard.StripANSI` removes (OSC, CSI, 8-bit CSI,
  two-byte escape, charset selection), starting at any ESC or U+009B in that
  window. A longer
  unterminated escape is not carried; its ESC is replaced by `·` as before and
  nothing executable survives.
- In `Send`, for a `CommandOutputChunk`, `jsonfe` joins the held bytes for that
  `ID` with the new chunk, holds back the new `CarryLen` tail, and writes the
  rest as the line's `chunk`. When the rest is empty (the chunk was nothing but
  an incomplete tail), no line is written for it. Chunks of other tools do not
  touch this tool's held bytes, so parallel tools interleave correctly.
- **Flush at completion.** When a `ToolCompleted` for that `ID` arrives in `Send`
  with bytes held, they are written as one last `tool_output` line just ahead of
  the `tool_completed` line, scrubbed like any chunk (an incomplete character
  becomes `·` there, as it would in the TUI). The two are enqueued together, as
  section 3.4 sets out.
- **Flush at `Close`.** Bytes still held for any `ID` (a tool whose completion
  never arrived, such as a straggler after `closing`) are written by `Close` as
  `tool_output` lines in ascending `ID` order, on the control lane, before the
  final `text` flush, which stays the last line. Then the held set is discarded.

What it costs: one small byte slice per running tool, and a delay of at most
the held tail (three bytes for a character, 256 for an escape, and for a `\r`
that is outside any complete escape, the `\r` with up to 256 bytes behind it, or
with a lone trailing `0xC2`)
until that tool's next chunk or its completion. No complete line is delayed,
so a consumer following a long command sees the same pace as before. It needs
no timer. The one piece of debt is named here: rule (c) restates, as a prefix
test in `textsafe`, the five forms whose pattern lives in `clipboard`'s
`ansiRe`. A change to `ansiRe` that `CarryLen` does not follow would make a split
escape of the new form leave debris again (`·` and printable bytes), never an
executable escape, because the ESC is still replaced. The `textsafe` table test
below ties the two together so the drift fails a test. Moving `ansiRe` into
`textsafe` would remove the duplicate but changes `clipboard`, which section 1
keeps untouched; it is left for later (open question 8).

What remains documented in the schema docs: a `tool_output` line holds whole
characters and whole escape-free text, but its boundaries are not the command's
`Write` boundaries; a chunk may produce no line; and a tool may get one extra
`tool_output` line immediately before its `tool_completed`. The full output also
survives in `tool_completed.content`, which is scrubbed whole (app.go:467-474).
It is the tool's capped result, not the raw stream: `run_command` cuts it to
`tools.command_output_kib` and marks the cut, so a consumer that needs more than
that cannot get it from this line (2d S3). The scrub removes escape sequences
(OSC included) before it joins line endings, so the text after an OSC is
whatever followed it, and a line break inside a stripped OSC is lost with the
OSC; this matches the TUI's own cleaning and is not a byte-exact copy of the
command's output (2d S2).

Tests: in `textsafe`, a table for `CarryLen` with, for each form `ansiRe`
matches, every proper prefix of a sample sequence (carry equals the prefix's
length) and the whole sequence (carry 0, and `StripANSI` removes it), plus a
two-, three- and four-byte character cut at each byte, a final `\r`, an invalid
byte (carry 0), and an unterminated OSC of 300 bytes (carry 0). In `jsonfe`,
`TestToolOutputCarriesSplitSequences`: `ID` 1 sends `"caf\xc3"` then `"\xa9 ok"`,
with a chunk of `ID` 2 in between, and the lines read `caf`, the `ID` 2 chunk,
then `é ok`, with no `·`; an ESC sequence split as `"a\x1b[3"` and `"1mb"` gives
`a` and `b`; a CRLF split as `"a\r"` and `"\nb"` gives `a` and `\nb`; a chunk
`"x\xc3"` followed by `ToolCompleted` for its `ID` gives `x`, then a
`tool_output` line `·` and the `tool_completed` line with consecutive `seq`; and
a held tail with no completion is written by `Close` before the final `text`
line.

**Fields the app has already sanitised (W-5).** The contract above is not true of
every field, because the app runs `tui.SanitizeSingleLine` on some strings before
it builds the event, and m8-d1 does not move that (3a changes no behaviour, and
moving it into the TUI would change what the transcript shows for the same input
unless every call site were re-proved byte-identical).

The fields are the three tool targets, all built by `describeInput`
(app.go:4985, 5000, 5013) through `describeToolCallInput`:

- `ToolStarted.Target` (app.go:421, 503);
- `ToolTarget.Target` (app.go:3853-3857);
- `ToolCompleted.Target` (app.go:467-468 in `Invoke`, 505-506 in `Unrun`; the
  first draft missed it).

What `SanitizeSingleLine` (transcript.go:592-601) does to them: it turns CRLF and
every `\r` into a space, then runs `Sanitize`, which splits on `\n`, expands tabs
to spaces and caps **each line** at `MaxRenderedLineWidth` columns with `⋯`, and
then turns the `\n`s into spaces. So these fields are **single-line**, have
**tabs expanded**, and each line of the original input was cut at
`MaxRenderedLineWidth` columns, but the field as a whole has **no total cap**: a
target of many lines becomes one long line. (The `buildCompactModel` docblock
says the same: "caps each line's width ... no cap on the total length",
app.go:4354-4355.)

`Scrub` run over them again is not always a no-op: they hold no ESC, no CR and no
C0 or C1 control (`Sanitize` replaced those), but `Sanitize` leaves the Unicode tag
characters U+E0000-U+E007F alone and `Scrub` replaces them with `·` (section 1,
"Two predicates, on purpose"). That is the one difference, and it is the intended
one. m8-d11's schema docs list these three fields as the exception to "no width
limit", with the per-line cap described as above.

**Not an exception: the compaction notice.** app.go:4379 is the failure reason
`buildCompactModel` returns, sanitised with `SanitizeSingleLine`, and app.go:4419
embeds it in a `Notice` text, `compact endpoint <name> is not usable (<reason>);
compacting on <main>`, where the two endpoint names are not sanitised there. So
`Notice.Text` as a whole is not single-line or capped, and only the reason inside
it is. `Notice.Text` follows the general contract: scrubbed, no width limit.

**Field coverage is by reflection, not by a list.** `jsonfe` runs `Scrub` over a
copy of the event with `reflect`, on every `string` field and every element of a
`[]string` field. Because the event structs are plain (section 3.1), those are
all the text-bearing kinds, so a field added later is cleaned without anyone
remembering it. Two tests keep that true:

- `TestEveryStringFieldIsScrubbed` walks `jsonfe.Types` with `reflect`, fills every
  `string` and every `[]string` element of each event with a hostile value (an ESC
  sequence, a bare `\r`, a C1 byte, a bidi override), sends it, decodes the
  line, and fails if any string in `data` still holds one. It also fails on a
  field of a kind it does not handle (a map, a pointer, an interface, a nested
  struct), so a new kind of field cannot be added without a decision.
  Two `Types` entries are never handed to `Send` as themselves, so "sends it"
  would test nothing for them, and the test gives each its own path.
  `AssistantText` is built by the coalescer: the test sends `AssistantTextDelta`s
  whose text holds the hostile values, including an ESC sequence and a CRLF pair
  each split across two deltas, flushes with `Close`, and checks the `text` line.
  `ApprovalDenied` is built by `Decide` with a fixed reason, so a hostile value
  cannot arrive through `Decide`. Every line, from `Send`, `Decide`, a flush or
  `Close`, is encoded by one unexported function, which scrubs; the in-package
  test calls it with a hostile `ApprovalDenied` and checks the line. That
  function being the only path to the lanes is what makes the check cover
  `Decide`, and the step 3b review checks it by reading. The walk fails if it
  meets either type without taking its path.
- `TestEveryEventIsInTypes` fails when an exported struct type in `internal/event`
  is in none of `Types`, `NotEmitted` and `Consumed`
  (`AssistantTextDelta`, the coalescer's input), so a new event cannot skip the
  table. It lists the types with `go/parser` over the non-test files of
  `internal/event` (reflection cannot enumerate a package's types), collecting
  every exported `type X struct` declaration, and compares those names to
  `reflect.TypeOf(entry.Event).Name()` for each list. It also fails on a
  `NotEmitted` or `Consumed` name that does not exist in the package, on a type
  that is in both `Types` and `NotEmitted`, and on a type in `NotEmitted` that
  `Send` still writes (a test sends each `NotEmitted` value and expects no line).
  It checks `Emits` against the lists: true for every `Types` and `Consumed`
  value, false for every `NotEmitted` value and for a tui-only stand-in (a local
  struct type of the test, since `jsonfe` cannot import `tui`).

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
- JSON frontend: `activity`, `context_added` (with the `source`, `summary` and `bytes` fields and never `lines`,
which `TypeEntry.Omit` drops from the line, A1), `read_only`, `notice`
  and `warning`, in the table above.
- TUI: m8-d1 adds no `case` for the three new types. The message `switch` is in
  `Model.update` (update.go:302-303, called by `Update` at update.go:289) and ends
  in a plain `return m, nil` for unknown messages (update.go:626), so they are ignored until Lane B adds the rendering:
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
`sync.RWMutex`, the `mu` field at policy.go:58) and `storeMu`, and queues with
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
   helpers of section 1, `Scrub` included, with the tests copied from the tui
   tests that cover the sanitiser, plus hostile-input cases for `Scrub` (an ESC
   sequence, a bare `\r`, a C1 code point, a bidi override, a tag character, a
   lone invalid byte, and `\n` and `\t` kept), and the `CarryLen` table of
   section 3.5, which ties its escape prefixes to what `clipboard.StripANSI`
   removes. A table test pins the set
   differences of section 1 between `IsControl`/`Scrub` and `clipboard.Clean`, so
   neither can drift unnoticed. `clipboard`'s own tests are not touched.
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
   `event`. The docblocks move to `event`, **rewritten, not copied**: the existing
   ones describe how the TUI renders the message (cards, status bar, colours).
   In `event` each says what the event means and when the app sends it, in terms
   a headless consumer can use, and each starts with the type's name. `tui` keeps a
   one-line comment per alias, which names the rendering.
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
- `grep -rnF 'tui.' plan/testing`: finds chain-replay.txt:10 (the one a test
  compares), and also prose that no test reads:
  `plan/testing/automated-tests.md:137-138` (`tui.FuzzSanitize` and
  `tui.FuzzSanitizeIsIdempotent`, function names that do not change) and
  `plan/testing/manual/completed/milestone-5.md`. Other plan documents
  (`plan/spec/architecture.md`, `plan/spec/kirsch-plan.md`, `plan/PROGRESS.md`,
  `plan/testing/manual/user-testing/milestone-2-donovan.md`) also mention `tui.`.
  One test does read one of them: `internal/tui/highlight_test.go:2420-2428`
  reads `plan/spec/kirsch-plan.md` (and two other docs), but only the
  excluded-lexer name lists between fixed markers, which hold no Go type names
  and do not change. No test compares a `tui.` type name in any of these files
  (I checked the `%T` and string-compare sites listed below, and the doc-reading
  test above, not every doc's text); step 3a does not edit them, and reports any
  other test it finds that reads one.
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
   `HeadlessFrontend`, `ApprovalDecision` (a `{Verdict, Source}` struct),
   `ApprovalVerdict`, `ApprovalSource` and their constants.
2. `internal/tui/frontend.go` (new): `NewFrontend` and its test.
3. `internal/app/app.go`: `program` becomes `fe`; `Attach`, `deliverOne` and the
   three `a.program` checks; the `askApproval` addition (section 2.3); the
   `hfe` and `headless` fields; the `closing`, `abandon` and `delivering` fields
   of `outbox` and the `lost` counter; the `closing` check in `enqueue`, which
   returns a bool (false when it refused the item) and is split into `tryEnqueue`
   (the append, no accounting) and `refuse` (closes the `done` of every item it
   refuses and counts the emitted ones); `SendEvent` uses `tryEnqueue`, so an event
   it refuses is reported as `ErrFrontendClosing` and is not also counted as
   dropped (S4, S7); the log line for a refused event names its Go type, read
   at the refusal; and
   the `abandon` check, `delivering` flag and discard count in `drainOutbox`
   (section 2.5); the order warning in `App.Close`; the `Attach` panic after
   `SetHeadless`; the `NewSession` refusal (section 2.4); the test-only hook
   fields `waitTurnsHook` and `afterClosingHook`.
   `internal/app/headless.go` (new): `SetHeadless`, `SendEvent`, `WaitTurns`,
   `CloseFrontend`, the errors of section 2.5 (`ErrTurnsStillRunning`,
   `ErrDrainIncomplete`, `ErrEventsDropped`, `ErrFrontendClosing`,
   `ErrHeadlessNewSession`, and `ErrNotHeadless`, which `SendEvent` and
   `CloseFrontend` return before `SetHeadless` has run, S7), `approvalOutcomeFor`.
   `CloseFrontend` runs once (a `sync.Once`; a second call returns the first's
   result) and returns an error when no frontend was set (S5). `ErrDrainIncomplete`
   counts only the items the frontend `Emits`, and a count of 0 is no error (S1).
   `Attach(nil)` is allowed and leaves the App with no frontend (S6).
   Turns are counted from the app's turn counter (the one `RecordTurnStarted`
   uses), never from event kinds, because `context_overflow` is sent both before a
   turn starts and inside one; m8-d2 supplies `SessionEnded.Turns` from it, and no
   accessor exists yet.
   `internal/app/agent_profile.go`: `configPolicyFlags`.
   `internal/app/patch_level.go`: `patchAutoBlocked`. Tests: a stub
   `HeadlessFrontend` gets `ApprovalRequested` then is denied, and `Request` returns
   `ApprovalOutcomeDeny` without blocking; the `approvalOutcomeFor` table with
   out-of-range values (section 2.3); the policy tests of section 2.3, test 2
   driven through the registered `run_command` and `apply_patch` with the
   workspace lock held; `TestSetHeadlessRejects` (section 2.4, with the
   `NewSession` case); the twelve shutdown tests of section 2.5.
4. `internal/jsonfe/jsonfe.go` + `jsonfe_test.go` (new): the frontend, with the
   tests listed below, and `var _ event.HeadlessFrontend = (*Frontend)(nil)` in
   `jsonfe.go`.
5. `internal/arch/imports_test.go`: section 4.

`jsonfe` tests: one line per event with the expected `type`, `seq` and `data`;
text coalescing (deltas of two blocks, then `Close`) giving two `text` lines, the
last complete, and a dropped type between two deltas not splitting a block; a
block split by a tool event and joined by `block_id` (section 3.4); the
reflection tests of section 3.5 (`TestEveryStringFieldIsScrubbed`,
`TestEveryEventIsInTypes` with `NotEmitted`, `Consumed` and `Emits`); the ten
queue tests of section 3.3 (stall, write error, `Decide` while `Send` waits, a
live consumer behind control-lane lines, `Close` wakes `Send` and reports it,
`Send` and `Decide` after `Close`, `Close` waits for a live consumer, `Close`'s
limit reports what it leaves, a stopped consumer during `Close`, `Close` waits
for the line inside `Write`); a flush and its event enqueued together with
consecutive `seq` (section 3.4); `TestToolOutputCarriesSplitSequences`
(section 3.5); `Decide` denies and
writes `approval_denied`, writes nothing for an unseen ID, and a repeated ID
writes one line (section 3.2); the no-`os`-or-`bufio` parse test; a concurrent
`Send` and `Decide` run under `-race`.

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
5. **A stalled output ends the run** (section 3.3): a consumer that completes no
   line for a 30s write timeout latches the failure. A close waits while lines
   keep completing, gives up after 5s with no line completed, and stops at 15s
   in all; lines it gives up on are reported as `ErrLinesLost`. A slow but live
   consumer does not trip the write timeout, and loses lines at close only if it
   cannot take a full queue in 15s (slower than about 55ms a line). On SIGINT,
   `CloseFrontend` wakes a waiting `Send`, so `CloseFrontend` returns within
   m8-d2's `CloseFrontend` context plus 15s, or plus 5s against a consumer that
   has stopped, and exit 130 comes within those figures plus `App.Close`'s
   `closeGrace` of 2s (section 2.5, "Two points, two bounds"). All three jsonfe
   limits are defaults; m8-d2 may expose them. The
   alternative, a close with no overall limit, would let a slow consumer hold
   the process open for as long as it likes.
6. **`App.Close` before `CloseFrontend` logs and does not repair** (section 2.5).
   Decided: the order is enforced by one driver call and a warning, not by
   making `App.Close` run `CloseFrontend` itself, because by then the root
   context is cancelled and the flush would be of discarded lines. The
   alternative, `App.Close` closing the frontend before it cancels, would make
   `Close` wait for running turns, which it does not do today.
7. **Any lost line makes `CloseFrontend` fail, SIGINT included** (section 2.5,
   added after review 2b). Decided: `CloseFrontend` returns an error whenever a
   line the frontend would have written did not reach it or was not written:
   an unfinished drain (`ErrDrainIncomplete`), an item the outbox refused or
   discarded (`ErrEventsDropped`, filtered by the frontend's `Emits` so a
   TUI-only message never counts), or a line `jsonfe` gave up on
   (`ErrLinesLost`). On SIGINT the outbox discards by design, so `CloseFrontend`
   normally fails there too. m8-d2 must therefore give SIGINT precedence: an
   interrupted run exits 130 whatever `CloseFrontend` returns, and a run that
   was not interrupted and gets an error from `CloseFrontend` must not exit 0.
   Cost: one more method on `HeadlessFrontend` (`Emits`), three more fields in
   the outbox (`abandon`, `delivering`, `lost`), and m8-d2 has to order its exit
   codes. The alternative, returning only
   `Close`'s error, is what review 2b showed lets m8-d2 exit 0 with a truncated
   stream.
8. **`tool_output` carries incomplete tails per tool** (section 3.5, added after
   review 2c). Decided: `jsonfe` holds back an incomplete UTF-8 character, a final
   `\r` or an unterminated escape of up to 256 bytes until that tool's next chunk,
   its `tool_completed`, or `Close`. Cost: `tool_output` line boundaries are no
   longer the command's `Write` boundaries, a chunk can produce no line, a tool
   can get one extra `tool_output` line just before its `tool_completed`, and
   `textsafe.CarryLen` restates the escape forms of `clipboard`'s `ansiRe` (tied
   by a table test, not shared code). The alternatives: document the limit and
   let non-ASCII output arrive as `·` wherever a chunk splits it, which is
   ordinary text, not an edge case; or move `ansiRe` into `textsafe` so both use
   one pattern, which removes the duplicate at the price of changing `clipboard`
   in this deliverable.
