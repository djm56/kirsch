# m85-d9: headless hook forms, design delta note

Status: design for review. No product code is written until this note is reviewed.
Base: the v0.4.0 integration branch at `b14090a`. Spec: `milestone-8.5-hooks.md`
(row m85-d9 at line 39, D13 at 501-523 with the `session_end` block rule at 520 and
the precedence at 514, D3 at 156, D4 at 264, D6 at 340, D12 at 470, H4 at 629,
H31, H35, H41, the test table at 594-618, the file table row at 585).

This note says what `kirsch run` already does, what m85-d9 adds, in which order,
and which tests pin it. Every file:line below was read on this tree.

## 1. Inventory

Two frontends call the same `App`. The hook host (`internal/app/hooks.go`) is shared;
what differs is who calls it. "TUI" is `cmd/kirsch/main.go`; "run" is
`cmd/kirsch/run.go` and `run_driver.go`.

### 1.1 Row 39, clause by clause

| # | Clause | TUI | `kirsch run` | Verdict |
| --- | --- | --- | --- | --- |
| 1 | `session_start` runs after the session exists, before any model call | `startSessionHooks` at main.go:1042, after `initSession`, before `startSessionCheck` (prompt) at :1045 | `startSession` (run_driver.go:481-493) is `AcquireLock`, `StartNewSession`, `StartSession`, `Announce`. No call. The doc of `RunSessionStart` (hooks.go:2156) says run does not call it until m85-d9 | **missing** |
| 2 | A `block` failure of it ends the run with exit 4 before any model call | exit 1 through `main` (D7). Pinned by `TestBlockSessionStartStopsTheStart` (app, hooks_failure_test.go:473), `TestStartSessionHooks` (cmd, hook_signal_test.go:406) | none. `startErr` from `startSession` is exit 1 (run_driver.go:390-392) | **missing** |
| 3 | A `block` failure writes `hook_ran` then the run's error event | `hook_ran` is written by the host (shared). No `event.Error` is sent by anything: `jsonfe` lists it (jsonfe.go:103) but no producer exists in `internal` or `cmd` | none | **missing** (the error event) |
| 4 | Context: one `context_added` line, `source`, `summary`, `bytes`; no text, no `lines` | host sends `event.ContextAdded{Source:"hook", Summary, Bytes}` with `Lines` never filled (hooks.go:2093); TUI card exists | `jsonfe` writes the line with `Lines` omitted: `Types` row jsonfe.go:115, `TestContextAddedWritesNoLines` (jsonfe_test.go:251). It can never fire in run because of row 1 | **half**: line shape built; the trigger and the canary test missing |
| 5 | Hook `deny` entries reach the approval file | `addHookDeny` (agent_profile.go:271) feeds the policy; `fileDenyEntries` (approval_file.go:109) hands the same list to the file decider on every decision, so the order of `SetApprovalFile` and `RunSessionStart` does not matter. Pinned in app by `approval_file_test.go:553-573` and `hook_deny_test.go` | the route exists, but nothing in run calls `RunSessionStart`, so no entry ever arrives | **half**: route built and unit-tested; no run-level test |
| 6 | A failing `block` `patch_applied` or `command_finished` writes one `read_only` line (`source`, `event`) | `enterReadOnly`/`announceReadOnly` (hooks.go:996-1025) send `event.ReadOnly{Active, Reason, Source, Event}`; same path for run, because `notify` (hooks.go:1083) goes to the App's outbox and so to the headless frontend. App tests: `TestBlockToolEventSetsReadOnly` (hooks_failure_test.go:193), `TestReadOnlyFirstFailureWins` (:303). Line shape: `TestReadOnlyLineCarriesSourceAndEvent` (jsonfe_test.go:355) | the line is expected to come from the shared path; **no test drives it through `kirsch run`** | **built in App, unproven in run** |
| 7 | ... and the run continues read-only | refusal at app.go:510 (`readOnlyRefusal`) for every non-read tool; `TestReadOnlyRefusesNonReadToolsAndKeepsReadToolsWorking` (hooks_failure_test.go:246) | same code (shared) | **built, unproven in run** |
| 8 | Exit status of a read-only run is 4 (D13, 514) | n/a | `exitCodeFor` (run_observe.go:361-376) never learns of read-only: `observe` (run_observe.go:275-312) has no `event.ReadOnly` arm and the refusals are not approval denials, so `Denied` stays 0 | **missing** |
| 9 | `session_end` after `WaitTurns`, before `SendEvent(session_ended)`; its `activity` and `notice` lines precede it; close does not fail | `run` tail, main.go (D3) | `drive`: `endNormally` calls `endSession` at run_driver.go:397 and then sends `session_ended`; seam set at run.go:472. Order pinned by `TestDriveEndSessionSeam` (run_driver_test.go:687) against a spy. No test with a real hook proves the lines arrive and `CloseFrontend` reports nothing | **built (m85-d4)**; real-hook test missing |
| 10 | On SIGINT: fires, reason `cancel`, context not derived from the cancelled root, on the `rootCancel` fallback too; driver waits before `CloseFrontend` and `App.Close` | TUI has its own signal path | `endInterrupted` (run_driver.go:424-455): `CancelTurn`, bounded `WaitTurns`, `CancelRoot` on fallback, `endSession(hurryCtx, "cancel")`, `session_ended`, `CloseFrontend`, `closeApp`. Seam `headlessEndSession` (:567-597) waits for `App.EndSession`, bounded by `EndBound()` plus `HookKillGrace`. Spy tests: `TestDriveFallbackWhenWaitBoundRunsOut` (run_driver_test.go:612), `TestDriveInterruptRunsOnSubmitGoroutineAfterSubmit` (:502), `TestDriveSecondSignalHurries` (:649), `TestHeadlessEndSessionWaits` / `...Bounds` / `...BoundEndsHookContext` (hook_signal_test.go:1091, 1129, 1178) | **built (m85-d4)**; no test with a real hook and the built binary |
| 11 | `session_end` `block` failure: `notice` line, no `read_only` line, exit 4 (130 on SIGINT), reason chosen before the hook | TUI: `App.EndBlockFailure` (hooks.go:2494) read at main.go:712, exit 1; `TestEndTUIReturnsSessionEndBlockFailure` (hook_new_test.go:100); no read-only state (`TestBlockSessionEndSetsNoReadOnly`, hooks_failure_test.go:450) | the host already sends the failure's warning as a `notice` line and enters no read-only state (shared). The reason is already chosen first (run_driver.go:393-397). Nothing reads `EndBlockFailure`: the seam ignores it (run_driver.go:576, "already sent"), so the exit stays 0 and `session_ended.status` stays `done`. hooks.go:2493 says "wired by m85-d9" | **missing** (the exit) |
| 12 | `/new` hooks and the refused latch not wired in headless (D3) | TUI only (`NewSession`) | `headlessApp` (run_driver.go:22-54) has no `NewSession`, so run cannot call it. The latch is set only by `NewSession`; a `block` `session_start` in run uses `unadmit` (hooks.go:2195) | **already true**; a compile-time fact, add a one-line test (see 4) |
| 13 | Running hook is an `activity` line pair; a warning is a `notice` line | `activity` card in TUI; at start the status goes to a writer (`startOut`, hooks.go:1226) | `RunSessionStart(ctx, nil)` sends `event.Activity` instead (hooks.go:2154-2159); `jsonfe` has `activity` (jsonfe.go:112). Notices: `notify` -> `SendNotice` | **built**, needs the call (row 1) |
| 14 | `patch_applied` / `command_finished` fire for what the policy file approves, with the `approval` of D4 | shared `askApproval` headless branch maps origin; `TestReportApprovalOriginReadsTheDecisionItIsGiven` (hooks_test.go:403), `TestHeadlessApprovalOriginIsTheAnswersNeverTheFrontends` (:432) | the hooks fire from the shared tool path; **no run-level test** that a policy-file approval gives `"approval": "policy-file"` in the payload | **built, unproven in run** |
| 15 | Shadow: no hook runs | n/a | two layers: `runAdjusts` clears `cfg.Hooks` (run.go:505-519) and `App.SetShadow` clears the App's copy. `TestRunPathGatesProjectHooks` and run_shadow_test.go:610 pin the count. **No test that a configured hook does not start in a real shadow run** | **built, unproven end to end** |

### 1.2 The m85-d9 tests of the spec (table rows 600-618)

| Spec test | State |
| --- | --- |
| `TestHeadlessSigintRunsSessionEnd` (built binary, `kirsch run`, hook payload `reason` `cancel`, lines before `session_ended`, `hook_ran` in file, exit 130) | **missing**. Spy tests cover order only |
| `TestHeadlessSecondSigintKillsEndHook` (process group killed, marker absent, exit 130 in bound) | **missing** at binary level. The TUI twin is `TestSessionEndSignalKillsHookGroup` (hook_signal_test.go:241) |
| `TestHeadlessEndCtxNotDerivedFromRoot` | **partly**: `TestHeadlessEndSessionBoundEndsHookContext` (hook_signal_test.go:1178) pins the seam's context; no app-level test that `EndSession` under a `WithoutCancel` context still starts the hook with the root cancelled. **Missing** under the spec's description |
| `TestHeadlessSigintFallbackStillRunsSessionEnd` (real hook, `ErrEventsDropped`, exit 130) | spy form exists (run_driver_test.go:612); real-hook form **missing** |
| `TestHeadlessDriverWaitsForEndSession` (gated fake runner, no `ErrClosed`) | seam form exists (hook_signal_test.go:1091); the driver-level one with spies on `CloseFrontend` and `Close` is **missing** |
| `TestHeadlessSigintSequenceOnSubmitGoroutine` | **exists** as `TestDriveInterruptRunsOnSubmitGoroutineAfterSubmit` (run_driver_test.go:502); no rename |
| Canary: a string in a hook's context never on stdout; `context_added` has no `lines` key | **missing** (only the jsonfe half exists) |
| Headless forms (further tests, row 618): exit 4, event lines, no model call after a `session_start` block, `activity` pair, `notice` for a warning, `read_only` with `source` and `event`, `approval` `policy-file` and `decider` | **missing** in run, except the App-level `approval` mapping |

## 2. Design for what is missing

### 2.1 The call order in `drive`

Today (run_driver.go:227-316): `SetHeadless`, [`SetShadow`], [`SetApprovalFile`], start
the signal watcher, `SetSessionID`, `SetVersion`, send `session_started`,
`startSession` (`AcquireLock`, `StartNewSession`, `StartSession`, `Announce`), `Submit`.

New order. Only `startSession` changes, and it gains the stop context:

1. `SetHeadless`
2. `SetShadow` (shadow only)
3. `SetApprovalFile` (when a file is loaded)
4. signal watcher starts (unchanged)
5. `SetSessionID`, `SetVersion`
6. `SendEvent(session_started)`
7. `AcquireLock`
8. `StartNewSession`
9. **`RunSessionStart(hookCtx, nil)`**, skipped when `c.Shadow`
10. `StartSession(getenv)` (prompt assembly; reads the hook context block on every read, so it already holds the context)
11. `Announce`
12. `Submit`

Reasons for the places:

- After `SetApprovalFile` (3) so the file decider exists; harmless because
  `fileDenyEntries` reads `hookDeny` on every decision (approval_file.go:109-116).
- After `SetHeadless` (1) so the `activity`, `context_added` and `notice` lines
  are not dropped, as the lock warnings are not (run_driver.go:301-303).
- After `session_started` (6) so it opens the stream.
- After `AcquireLock` and `StartNewSession` (7, 8): the TUI order, and
  `RunSessionStart` needs the session (`currentHookSession`, hooks.go:2182).
- Before `StartSession` (10), the TUI order (main.go:1039-1045).
- Before `Announce` (11): the policy and agent notices then follow the hook lines,
  as the TUI notices follow its start. Open question Q4.
- Before `Submit` (12): no model call can happen first.

`hookCtx` follows D6's row for `session_start (start)` (spec line 351): that row
says the start context descends from `a.RootContext()` and a signal cancels it. The TUI
does that with `signal.NotifyContext(root, ...)` (main.go:1093-1094). Headless has no
signal wrapper (the driver owns the signals, D13), so the signal is `stopCtx`:

```go
hookCtx, cancel := context.WithCancel(c.App.RootContext())
defer cancel()
defer context.AfterFunc(stopCtx, cancel)() // first signal or output failure cuts the hook
```

So `hookCtx` descends from the root, which keeps the invariant the D6 amendment at
spec line 363 relies on ("every context the host gives a hook, except [run's
`session_end`], descends from the root"), and it also ends on `stopCtx`. No D6
amendment is needed. A signal already received has ended `stopCtx`, so `AfterFunc`
cancels `hookCtx` at once. A hook killed by the signal returns `cancelled`, and
`RunSessionStart` returns before the driver goes on, so the group is dead first.
`status` is `nil`, so the host sends `event.Activity` lines (hooks.go:2154).

Shadow: `startSession` does not call `RunSessionStart` when `c.Shadow`, a third layer
beside the two that clear the list (run.go:505-519, `App.SetShadow`). With no host the
call returns nil anyway (hooks.go:2175); the skip keeps a later change to either layer
from starting a hook in a shadow run unnoticed, and a spy test can assert it.

`headlessApp` (run_driver.go:22) gains `RunSessionStart(ctx, io.Writer) error`,
`WaitHookRuns(time.Duration) bool`, `RootContext() context.Context` and
`HasSessionStartHook() bool` (W-B: the driver reads it once, before the call, to decide
whether a signal can cut the start). `*app.App`
satisfies all four; `spyApp` in run_driver_test.go gets them (its `RootContext`
returns a context the test owns, so a test can also cancel the root).

### 2.2 A `block` failure of `session_start`: exit 4, before any model call

`RunSessionStart` returns `fmt.Errorf` for a block failure (hooks.go:2196) and a
different `errors.New` for "no session is open" (:2184). The driver must tell them
apart: only the first is exit 4. So `internal/app/hooks.go` gets a small typed error,
`SessionStartBlockedError` (fields `Hook`, `Reason`; the same `Error()` text as now,
so the TUI message does not change), returned for the block case only. The driver
tests it with `errors.As`. This is the one change outside `cmd/kirsch` in step A.

On a block failure `startSession` returns that error and `drive`:

1. writes the existing stderr line `kirsch run: <error>` (run_driver.go:309),
2. sends `event.Error{Kind: "hook_blocked", Message: <error text>}`, so the stream
   carries one `error` line before `session_ended`,
3. skips `StartSession`, `Announce` and `Submit` (no model call),
4. takes `endNormally` with `blocked = true`: the code is `exitDenied` (4) instead of
   `exitFailure`, in both places `endNormally` computes it (run_driver.go:390-392 and
   :413-415). `session_ended.status` is `denied`. The reason sent to `EndSession` is
   `exit`, not `error` (S-b): it follows the code, and the reason rule gives `error`
   only for 1 and 5 (D13, line 521), so once the code is 4 the reason is `exit`. The
   session is unadmitted, so no hook receives it either way. A start error that is not
   a block stays code 1 and reason `error`.

Lines on stdout, in order: `session_started`, the hook's `activity` pair, a `notice`
(the host's one warning line for the failed hook; it exists for `block` too), the
`error` line, `session_ended`. The host wrote `hook_ran` with the failure to the
session file before it returned. The session is unadmitted, so `EndSession` fires no
`session_end` (hooks.go:2469), and `App.Close` keeps the file and restores
`index.json` (D9, as in the TUI).

`event.Error` sets `Errored` in the observer, which would give exit 1 through
`exitCodeFor`; the driver's `blocked` flag decides the code before that function
runs, so exit 4 wins. A non-block error from `RunSessionStart` stays exit 1 with the
same `error` line and kind `session_start`.

A signal during `session_start` (first signal ends `hookCtx`) matches the TUI: a start
error, signal included, returns from `run` at main.go:467-468 without `EndSession`, and
`startSessionHooks` reports the signal only after `WaitHookRuns` (main.go:1100-1104).
So, whatever the cut hook's `on_error`, the run ends with 130 and **no `session_end`
hook runs** (Q9). How, without touching the normal end path: `startSession` tests
`stopCtx.Err()` right after `RunSessionStart` returns, before it looks at the error,
and returns a `cut` flag beside the error. A signal that comes later (after the hooks
finished) is not a cut start: it takes today's interrupted path, `session_end` included.

**When `cut` applies (W-B).** Only when a `session_start` hook is configured
(`HasSessionStartHook()`, which `headlessApp` also gains) and the run is not shadow,
the rule the TUI applies at main.go:1090. Without one, `RunSessionStart` returns nil
at once (hooks.go:2179-2181), so a signal that lands during `AcquireLock` or
`StartNewSession` is not a cut: it takes today's interrupted path, `session_end`
included (row 39, "on SIGINT it still fires"). A run with only `session_end` hooks
therefore keeps its `session_end` on an early SIGINT. A shadow run has no hooks at all
and never cuts. With a start hook configured, a signal during `AcquireLock` or
`StartNewSession` already ended `hookCtx`, so the hook does not start, the start counts
as cut, and no `session_end` runs: it is the same decision as a signal during the hook.
If `cut` is set:

1. `WaitHookRuns(HookKillGrace)`, so the cut hook's `cancelled` record is queued,
2. no `StartSession`, `Announce`, `Submit` and no `error` line (a block failure that a
   signal caused is a signal, not a block: 130 wins over 4, D13 precedence),
3. `endInterrupted` with a new argument `startCut = true`: it skips only its
   `c.endSession(...)` call. `CancelTurn`, the bounded `WaitTurns` (nothing to wait
   for), `session_ended`, `CloseFrontend` and `App.Close` run as
   before. `endInterrupted` keeps choosing the `session_ended` status as it does
   today (S-d): `interrupted` for a signal, `error` for an output failure, never
   `denied`. `endNormally` and every call of `endInterrupted` with `startCut = false`
   are unchanged, so the end paths of a started run are not weakened.

**A cancelled root (review 5a, W1).** The root can end while a start hook runs without
a signal (a test, or any caller of `CancelRoot`). It kills the hook, and the host then
reports the kill by the hook's `on_error`: a `block` hook that the root killed comes
back as a block failure (`firstBlock` selects it), a `warn` hook as no failure, so
`RunSessionStart` returns `*SessionStartBlockedError` or nil. Neither means a hook
refused the start. After the cut rule and before it reads the error's type,
`startSession` therefore tests `RootContext().Err()`, when a start hook is
configured: a cancelled root is a plain start error (code 1, status `error`, one
`error` line of kind `session_start`, reason `error`, no `StartSession`, `Announce` or
`Submit`), whatever the hook's `on_error`. The error is rebuilt as a plain one (the
block error's text without its type, or a fixed text when the host returned nil). The
TUI draws the same line at main.go:1100 (`ctx.Err() != nil && root.Err() == nil`
is a signal). With the real App the root's cancel also makes the outbox discard what it
holds, the `error` and `session_ended` lines among it (2.8), so the stream of such a
run may lack both; the exit code and the driver's stderr line carry the failure.

An output failure during the start also cuts the hook and takes the same path, with
exit 1 (Q7). The cut hook's `activity` and `notice` lines are not dropped, unlike the
TUI, which writes no warnings on a signal (main.go:1083-1088). Dropping them is
possible in cmd/kirsch without a host change (W-C): every line passes through
`observer.Send` (run_observe.go:193-196), so the driver could hold the start's lines
there and release or drop them once it knew whether the start was cut. This note does
not do that. The lines are kept because they carry no context text (the `activity`
line names the hook, the `notice` quotes only the hook's own reason) and they help
diagnose why the run stopped. Holding them has a cost: the start's lines would reach
stdout late, after the hook finished, and not while it runs (Q9). A blocked start's
file and lock follow the TUI (D9): `App.Close` keeps the file, restores `index.json`
and releases the lock.

### 2.3 Hook deny entries and the approval file

No new code. `RunSessionStart` applies each accepted deny entry through
`addHookDeny` as the output is read (hooks.go:1963); `fileDenyEntries` reads the list
under `polMu.RLock` on every decision. What step A adds is the run-level proof (4.1,
`TestRunSessionStartDenyReachesApprovalFile`). A command a deny entry matches is a
refusal that counts: `RefusedApproval` adds to `RefusedApprovals` while a file is
loaded (approval_file.go:82), the driver adds it to `Denied` (run_driver.go:375), so
the run exits 4.

### 2.4 The `context_added` line and the canary

Nothing to build in the host or in `jsonfe`. Once row 1 is wired, a hook that prints
`{"context": "..."}` produces one line: `source` `hook`, `summary` the hook names
(plus `; truncated` when the 16 KiB cap cut), `bytes`, and no `lines` key.
`observer.observe` gains an arm that prints a progress line in plain mode,
`context added: <summary> (<bytes> bytes)`, with the text never in it. The canary
test puts a unique string in the hook's context and asserts it is in none of: the
stdout of a `--json` run, the stdout of a plain run, the stderr of either; and, as the
control, that the same string **is** in the request body the fake model received (so
the absence is not a context that never arrived). The fake model needs to keep the
request bodies; that is an addition to `fakeModel` in run_approve_e2e_test.go.

### 2.5 `read_only` for `patch_applied` and `command_finished`

The line and the refusals come from the shared host. What run lacks is the exit
code and the proof.

- `runOutcome` (run_observe.go:58) gains `ReadOnly bool`, set by an `event.ReadOnly`
  with `Active` true (new `observe` arm; also a progress line `read-only: <source>
  (<event>): <reason>`).
- `exitCodeFor` (run_observe.go:361): the `Denied` case becomes `o.Denied > 0 ||
  o.ReadOnly`. So 5, 3 and 2 still win, 4 wins over 1 and 0, as for a denial today.
- The `read_only` line is written once, by the host (first failure wins, hooks.go:1016
  and `TestReadOnlyFirstFailureWins`). A refused `apply_patch` or `run_command` comes
  back to the model as a tool result naming the hook; it is not an approval event and
  writes no `approval_denied` line. Tests assert that too, so the count of denials
  stays honest.
- Read-only never begins from a hook cut off by a signal (`quitBegun`, hooks.go:968).

### 2.6 `session_end` `block`: notice, exit 4 (130 on SIGINT)

The notice already exists (the host's warning line for the failed hook, sent as a
`notice` while `EndSession` runs, before `session_ended`). Adding a second line would
repeat it (the comment in `headlessEndSession` in run_driver.go says so). So the design adds no
new line. It adds the exit.

The rule is H4's (spec line 629: exit 4 applies "also for read-only denials and a
failed `session_end` block. 130, 5, 3 and 2 take precedence") and D13's (lines 514 and
520: "130, 5, 3 and 2 win over 4; 4 wins over 0"). Exit 1 is in neither list, so 4 beats
1, as it does for a read-only run (2.5), a denial and a blocked start (2.2). There is
no special case for `session_end`.

- `driveConfig.EndSession` changes from `func(ctx, reason)` to
  `func(ctx, reason) (blocked bool)`. `endSessionApp` gains
  `EndBlockFailure() *app.EndBlockError` and `HasBlockSessionEndHook() bool`.
- **What `blocked` means, and when it is read.** The host keeps a `block` failure of
  `session_end` even when a signal cut the hook: `App.EndSession` in hooks.go sets
  `endBlock` from `firstBlock` of every failure, and its comment says "A failure cut
  short by a signal is kept too: the caller gives the signal's status precedence."
  So a cut `block` hook already counts, where `EndSession` returned, and the driver
  does the same: fail closed, as D3a does for `/new`. 130 still wins on a signal.
  - *`EndSession` returned* (the `done` case, also inside the second-signal grace):
    `blocked = a.EndBlockFailure() != nil`. Nothing is still writing it.
  - *The bound ran out* (`EndSession` may still be blocked on `opMu` or killing a
    hook): the seam never reads `EndBlockFailure`, since a read now could precede a
    store from the still-running call and depend on timing. It reads a fact that does
    not move: `blocked = a.HasBlockSessionEndHook()`, a new accessor beside
    `HasSessionStartHook` (hooks.go:2205) that reports whether any effective
    `session_end` hook has `on_error = "block"` (false in a shadow run). A `block` hook
    that was cut or never started counts (fail closed); all-`warn` hooks give `false`.
    The exit is then 4 over 0 and 1, and 130 on a signal. Bound expiry without a
    signal is not expected (`EndBound` covers every step); 4 is the fail-closed answer
    for a run that could not show its `block` hook passed.
- `endNormally` and `endInterrupted` read the result. The reason was already chosen
  before the call (in `endNormally` and `endInterrupted`), so a block failure cannot
  change it.
- The code after the call: a pure helper `withEndBlock(code int, blocked bool) int`
  returns 4 when `blocked` and `code` is `exitDone` or `exitFailure`; every other code
  is unchanged (2, 3, 5, 130, 129 and 143 win over 4). It runs before `session_ended`
  is built, so `status` is `denied`, and again where `endNormally` recomputes `final`.
  The precedence switch in `drive` is not touched, so a signal and an output failure
  still come after it, as they do for a denial today.
- On SIGINT, `drive`'s precedence switch makes the code 130 whatever the hook did.
  `session_ended.status` is `interrupted` when the signal came before the line was
  queued: before the end began (the interrupted path), and, since polish 4b-p (review
  5b W2), during a normal-path `session_end` hook, because `endNormally` reads the first
  signal's code just before it builds the line and gives `interrupted` for a nonzero
  one. A signal that arrives during the drain after `session_ended` is queued still
  leaves the status the run chose, `done` or `denied`, with exit 130 (review 5b-p
  W-B). The exit code is the authoritative result. The host sends no warning for a
  hook a signal cut (`EndSession`: "a hook a quit cut off warns nothing"), so such a
  run has the hook's `activity` pair and no `notice`. That departs from D13 and step D
  amends it (section 3).
- An output failure still gives 1 over a `session_end` block (S-a), through the same
  switch: the output failure case comes before the run's own result, and 4 is only
  ever part of the run's own result.
- No `read_only` line for `session_end` (D13, H31): the host does not send one
  (`TestBlockSessionEndSetsNoReadOnly`); a test asserts there is none in run.

### 2.7 `/new` and the latch

Nothing is wired. `headlessApp` does not list `NewSession`, so run cannot call it.
A test fails to compile if someone adds it to the interface and calls it: not
testable as such, so the test is a source scan of run_driver.go and run.go. The
pattern is `regexp.MustCompile(`\bNewSession\b|\bRefused\(`)` on the file's non-comment
lines. `\b` is not a boundary inside `StartNewSession` (run_driver.go:27, :485), so
those two do not match, and `RefusedApprovals` (:50, :53, :375) has no `(` right after
`Refused`. On this tree the scan finds nothing. The control is a source string with
`a.NewSession()` that matches, and one with `a.StartNewSession()` that must not.

### 2.8 W-a of m8-d2: `session_ended` lost after `CancelRoot`

The title ("session_ended discarded after CancelRoot") is the one the
design step's brief gave; I could not trace it further. The repository holds no carry
file that names this W-a (the "W-a" entries in `plan/PROGRESS.md` are other missions'
findings), so the original review text was not available. This is my reading of the gap, from the code. `drainOutbox`
(in app.go) discards every item once the root is cancelled, `session_ended` among
them (counted in `out.lost`). `endInterrupted` calls `CancelRoot`
before it sends `session_ended` on the fallback, and the
seam does the same when the end bound runs out. In both cases the real stream ends
without `session_ended` and `CloseFrontend` reports `ErrEventsDropped`. The spy tests
do not see it, because the spy does not discard (`TestDriveFallbackWhenWaitBoundRunsOut` asserts the
last line is `session_ended` against the spy).

Decision: **do not fix in m85-d9; record it.** Why: the loss exists so a stuck turn is
cut off (root cancel is the cut), the outcome is already the right exit (130 on any signal; where the seam's bound runs
out with no signal, 4 when a `block` `session_end` hook is configured, by `withEndBlock`
in `endNormally`, and otherwise 1, because the close error turns a 0 into 1 in `drive`'s
precedence switch), and a fix needs an App change (a way to queue a line past the cancel
or to send it directly), which is a public-contract change to Lane A's outbox that
this deliverable must not make. What m85-d9 does: (a) writes the gap into
H35/H41 as a dated amendment, (b) adds the one test
`TestHeadlessSigintFallbackStillRunsSessionEnd` (4.3), which also pins the gap: real
`App`, fallback path, `session_ended` absent, the close reports `ErrEventsDropped`
(asserted on the error itself), the exit is 130, the hook's `hook_ran` line is in the
file. That turns a silent gap into a pinned one. Open question Q5.

Amended 2026-12-30 (m85-d10, review 5d-p W-1; the code is `cmd/kirsch/run_driver.go`).
This block corrects "130 on any signal" in the Decision paragraph above: the exit on a
signal is the signal's own code, as the first paragraph below says. The end exit rule,
exactly:

> A run that a signal or an output failure (a write error on the event stream) has
> stopped before the end branch (`run_driver.go:402-406`) takes `endInterrupted`; any
> other run takes `endNormally`. A signal or output failure that arrives later, while
> `endNormally` runs, does not change the branch.
>
> The exit is fixed by one precedence switch in `drive` (`run_driver.go:419-428`), for
> both ends: a signal gives its own code (130 for SIGINT, 143 for SIGTERM, 129 for
> SIGHUP), whatever the hooks did; with no signal, an output failure gives 1; otherwise
> the run's own result, where a close error turns a 0 into 1.
>
> `endInterrupted` calls `CancelRoot` only when `WaitTurns` does not finish: its bound
> runs out, or a second signal cancels `hurryCtx` (only signals cancel it). So an output
> failure reaches the fallback only when the bound runs out, and a second signal reaches
> it at once. `CancelRoot` has one other call, in the end-bound path of the `EndSession`
> seam (`headlessEndSession`), which runs at a normal end too and needs no signal. When
> that bound runs out with no signal and no output failure, a configured `block`
> `session_end` hook turns the run's own 0 or 1 into 4 (the seam cannot tell whether the
> hook passed, so it fails closed; `withEndBlock`), and with no such hook the lost
> `session_ended` makes the close report `ErrEventsDropped`, which turns 0 into 1. 2, 3,
> 5 and a 4 that came from a denial or the read-only state are kept.

Step C, 2026-12-30: the six tests of 4.3 are in `cmd/kirsch/run_hooks_signal_test.go`
and `internal/app/hooks_end_test.go`, and all pass with no product change. The W-a pin
holds as read above: on the fallback the hook still runs with `cancel`, the stream has
no `session_ended` and the close error is `app.ErrEventsDropped`. The real App cannot be
made to outlast `WaitBound` with a held model request (a cancelled request ends at
once), so that test replaces only `WaitTurns` with a wait that ends on its context.
Two departures from the wording of 4.3. In `TestHeadlessSecondSigintKillsEndHook` the
control is not "no second signal": it waits for the marker to appear and then sends the
second SIGINT, which ends the run, and checks the marker is there (4.3 says "wait past
the marker delay with no second signal"). The child's marker is also due 4 s after the
hook starts, not the 1 s of the TUI twin, so a slow poll in the early-kill case cannot
let the child win the race. And `TestHeadlessDriverWaitsForEndSession` uses "Close not
yet called" as its stand-in for `session.ErrClosed`, since the spy App has no store to
refuse a late record.

## 3. Carried items (step D, each with its file)

From review 5-p of m85-d8 (graded WARNING, no polish step was left), and its
suggestions. None of these touch run.

| Item | File | Work |
| --- | --- | --- |
| **W-1** containment test works on cleaned text, so it can disagree with the kernel | `internal/doctor/hooks.go`: `insideWorkspaceAs` (:369-394, `filepath.Clean` at :370), `linkTargetInside` (:332-358), `insideWorkspace` (:310-321) | Test containment on the kernel's spelling: resolve the longest existing ancestor with `EvalSymlinks`, append the rest as text, then test that. Keep the dangling-link walk. Add the two disagreement cases the review names: `./sub/../x` with `sub` a link out of the workspace, and `./a/../../x` with `a` a link into the workspace and the file missing |
| W-1 test | `internal/doctor/hooks_test.go` | `TestInsideWorkspaceAgreesWithKernelSpelling` (table; control: a path with no `..` and no link gives the old answer) |
| S-1 | `internal/doctor/hooks.go:326-331` | docblock says "(no resolution of folders on the way)" and the target line is too wide: rewrite after W-1 |
| S-2 | `plan/milestones/milestone-8.5-hooks.md:430` | amendment cites "review 5-p"; it should read "polish 4-p, answering review 5" |
| S-3 | same file, same paragraph | say which path is printed: the cleaned path, or the spelling that was read when the word holds `..` (hooks.go:223-224 already says it) |
| S-4 (optional) | `doc/configuration.md:963-965`, `doc/troubleshooting.md:663-665` | one sentence each on `..` handling |
| S2 | `internal/doctor/doctor.go:13-14` | package doc says "one line for each" and omits the summary line (`hookResults` returns it first, hooks.go:75): say "a summary line and one line for each" |
| S3 | `doc/troubleshooting.md:702`, `doc/configuration.md:974` | unwrapped lines: wrap |
| S4 | `doc/troubleshooting.md:654-655` | sample summary says 2 hooks and 2 taken but shows one hook line: show two lines or say 1 |
| S5 | `internal/doctor/hooks.go:326-331` | state the text-join limit in the docblock (with S-1) |
| S6 | `internal/doctor/hooks_test.go:421` | ENAMETOOLONG test comment: give the reason |
| S7 | `internal/doctor/hooks_test.go:621-636` | `TestHooksGoStartsNoProcess` scans only hooks.go: also scan `access_unix.go` and `access_other.go`, keep the control |
| S1 (verify) | `internal/doctor/hooks.go` call-list docblock (:36-38) | the review says done in polish 4-p; check it names stat, access(2), lstat, readlink and EvalSymlinks (it does on this tree: no work unless a reviewer says otherwise) |

Step D also amends D13, H31, H35 and H41 in the milestone file with dated notes for
what A to C chose (typed error, `error` kind, the exit rule of H4 applied to
`session_end`, a signalled start runs no `session_end`, W-a). It amends no D6 row.

The D13 amendment names these departures from the spec text, each with the line it
amends (review 5b W2 and W3; none is a code change in the host):

- **A `block` `session_end` hook a signal cut writes no `notice` line.** D13 line 511
  (the SIGINT case) and line 520 (a failed `block` `session_end` hook "writes one
  `notice` line naming the hook and the reason") both promise one. The host warns
  nothing for a hook a quit cut off (`App.EndSession` in hooks.go), so the stream has
  the hook's `activity` pair, `session_ended`, and exit 130, and no line naming the
  hook. The spec is what changes, not the host: a hook the user's own signal killed is
  not news to the user.
- **The bound path exits 4 and names no hook.** When the seam's bound runs out with no
  signal, `blocked` is read from `HasBlockSessionEndHook` (2.6), not from a recorded
  failure, so the run exits 4 (over 0 and 1) and no line names the hook, since none
  was sent. D13 line 520 says the notice names the hook and the reason; on this path
  there is no reason to name. Not expected in practice (`EndBound` covers every step).
- **`session_ended.status` is `interrupted` when a signal comes before the line is
  queued.** D13 lines 511 and 514 give 130 and are silent on the line's status; the
  amendment says it is `interrupted` when the signal arrives before `session_ended` is
  queued, which includes a signal during a normal-path `session_end` hook (the fix of
  review 5b W2). A signal during the drain after the line is queued still leaves
  `done` or `denied` with exit 130, and the exit code is the authoritative result
  (review 5b-p W-B).

Accepted ADR bodies and the CHANGELOG `[0.3.0]` section stay unchanged. No
master-checklist tick.

## 4. Tests

All new `kirsch run` tests are in-process (`runCommand`, fake model, isolated home)
unless marked "binary". Hooks are `sh` scripts written by `writeHookScript`
(hook_new_test.go:196); config is a global `[[hooks]]` in the isolated user config.
Every test has a control: the same setup with one thing changed that must give the
opposite result, so the test cannot pass by never running the hook.

### 4.1 Step A (`session_start`)

| Package / test | Asserts | Control |
| --- | --- | --- |
| `cmd/kirsch` `TestDriveSessionStartOrder` | calls in order: `SetHeadless`, `SetApprovalFile`, `AcquireLock`, `StartNewSession`, `RunSessionStart`, `StartSession`, `Submit`; `RunSessionStart` gets a non-nil ctx and a nil writer | a run with no approval file has the same order minus `SetApprovalFile` |
| `cmd/kirsch` `TestDriveSessionStartBlockExits4` | spy returns `*app.SessionStartBlockedError`: code 4, status `denied`, one `error` line (kind `hook_blocked`) before `session_ended`, no `StartSession`, `Announce` or `Submit` call, stderr has the line, the `EndSession` seam gets reason `exit` (S-b) | spy returns a plain error: code 1, `error` kind `session_start`, same skips, reason `error` |
| `cmd/kirsch` `TestDriveShadowSkipsSessionStart` | `Shadow: true`: `RunSessionStart` never called | `Shadow: false`: called once |
| `cmd/kirsch` `TestDriveSignalWithoutStartHookTakesInterruptedPath` (W-B) | the spy reports no `session_start` hook and a signal lands during `StartNewSession`: `EndSession` **is** called (reason `cancel`), code 130, status `interrupted`; the same holds for a shadow run whose spy reports a start hook | the spy reports a start hook: the same signal gives no `EndSession` (the cut path) |
| `cmd/kirsch` `TestDriveSignalDuringSessionStart` | spy (it reports a configured `session_start` hook) blocks on its ctx (a child of the spy's `RootContext`); first signal: ctx ends while the root is alive, `WaitHookRuns` called, no `StartSession` or `Submit`, **`EndSession` not called**, code 130, status `interrupted`, no `error` line even when the spy then returns a block error | no signal: normal run, `EndSession` called. A second case, which shows only that `hookCtx` descends from the root: the spy cancels its root, so its ctx ends while `stopCtx` is alive and `sigCode` stays 0. That is not a cut (2.2 decides `cut` from `stopCtx.Err()`), so it is a plain start error: code 1, status `error`, one `error` line of kind `session_start`, no `StartSession` or `Submit`, `EndSession` called with reason `error` |
| `cmd/kirsch` `TestRunSignalDuringSessionStartRunsNoSessionEnd` (binary, real `App`; Q9) | two subtests, a cut `warn` hook and a cut `block` hook, each beside a `session_end` hook that writes a marker: SIGINT while the `session_start` hook sleeps: exit 130, the marker is absent, last line is `session_ended` (`interrupted`), no `error` line, the cut hook's `hook_ran` is in the file with `cancelled`, the group is dead before exit, no model call, and stdout holds the cut hook's `activity` pair, which is what Q9 claims (the `cancelled` notice is asserted if the host sends one, and the test says so) | the same config without the signal: the start hook finishes, the marker is present, exit 0. The W-B side (only a `session_end` hook, signal before `Submit`) cannot be timed from outside a binary, so `TestDriveSignalWithoutStartHookTakesInterruptedPath` pins it with a spy |
| `cmd/kirsch` `TestRunSessionStartBlockExits4NoModelCall` | exit 4; model saw 0 requests; stdout order `session_started`, `activity` (active, then not), `notice`, `error`, `session_ended` (status `denied`) last; the session file holds the `hook_ran` line with the failure; no `session_end` ran; the workspace lock is released and `index.json` is as before the run | same script with `on_error = "warn"`: exit 0, model called, `notice` present |
| `cmd/kirsch` `TestRunSessionStartContextOneLineNoText` (canary) | exactly one `context_added` line, keys `source`, `summary`, `bytes` and no `lines`; the canary is in no stdout or stderr, `--json` or plain | the model's request body contains the canary |
| `cmd/kirsch` `TestRunSessionStartDenyReachesApprovalFile` | hook denies `ls *`; approval file allows `ls`; the model's `ls` is refused (result names the policy), run exits 4 | same without the hook: `ls` runs, exit 0 |
| `cmd/kirsch` `TestRunShadowRunsNoHook` | shadow run with `session_start`, `patch_applied` and `session_end` hooks that write marker files: no marker, no `activity`, no `hook_ran` in the session file | the same config without `--shadow`: all markers present |
| `cmd/kirsch` `TestRunNoHooksUnchanged` | with no `[[hooks]]` the stdout lines of a scripted run equal the lines before this step (same types, same order) | none needed (it is the control for the others) |
| `cmd/kirsch` `TestRunHasNoNewSessionPath` | source scan of run_driver.go and run.go with the pattern of 2.7: no match | `a.NewSession()` matches; `a.StartNewSession()` does not |
| `internal/app` `TestSessionStartBlockedErrorType` | the block error satisfies `errors.As` to `*SessionStartBlockedError` with the hook name; its `Error()` text is the text of today | "no session is open" is not that type |

Review 5a added tests for the cancelled root (2.2) in `cmd/kirsch`: the spy form is
`TestDriveRootCancelDuringSessionStartIsAPlainError` (a block failure, nil
and a context error with the root cancelled: code 1, kind `session_start`, no
`StartSession`, `Announce` or `Submit`; control, a block failure with the root alive:
code 4) and the real-App form is
`TestRunRootCancelDuringSessionStartIsAPlainErrorRealApp` (a sleeping `block` and a
sleeping `warn` hook, `CancelRoot` while it runs: code 1, no `hook_blocked` line, no
model call, the group dead; control, a failing `block` hook with the root alive: code
4). `TestDriveStartErrorPrintedOnce` pins that a failed start reaches stderr once, in a
plain and a `--json` run.

Changes to existing tests: `spyApp` in run_driver_test.go gets `RunSessionStart`,
`WaitHookRuns`, `RootContext` and `HasSessionStartHook` (it records the first two,
returns nil/true; the other two answer what the test set). The tests
that compare the whole call list now see `RunSessionStart` between `StartNewSession`
and `StartSession`: `TestDriveCallOrder` (run_driver_test.go:317-322) and
`TestDriveSetsTheApprovalFileInOrder` (run_approve_drive_test.go:42-47) change. The
shadow test's "with a file" list (run_shadow_test.go:131-136) does not change: a shadow
run calls no `RunSessionStart`, so it stands as a control for the skip.
The tests that slice after `Submit` do not change (`TestDriveFallbackWhenWaitBoundRunsOut`
uses `calls[i+1:]`). `fakeModel` (run_approve_e2e_test.go:36) gains a request-body
capture; no existing assertion changes.

### 4.2 Step B (`read_only`, `session_end` block, `approval`)

| Package / test | Asserts | Control |
| --- | --- | --- |
| `cmd/kirsch` `TestEndBlockExitCode` (table) | `withEndBlock`: 0 gives 4 and 1 gives 4; 2, 3, 5, 130, 129, 143 unchanged; 4 stays 4; not blocked changes nothing | the unblocked column |
| `cmd/kirsch` `TestExitCodeForReadOnly` (table, beside `TestExitCodeMapping`, run_test.go:26) | `ReadOnly` gives 4 over 0 and over 1; 2, 3 and 5 still win | `ReadOnly` false |
| `cmd/kirsch` `TestObserverReadOnlyAndContext` | an `event.ReadOnly` with `Active` sets `ReadOnly`; `ContextAdded` writes a progress line with no text | an inactive `ReadOnly` sets nothing |
| `cmd/kirsch` `TestRunBlockPatchHookEntersReadOnly` | `patch_applied` `block` hook exits 1: exactly one `read_only` line with `source` the hook name, `event` `patch_applied`; the model's next `apply_patch` and `run_command` come back refused naming the hook; `read_file` works; no extra `approval_denied` line; the session file has a `read_only` line; exit 4; the run completes | the same hook with `warn`: no `read_only` line, second patch applies, exit 0 |
| `cmd/kirsch` `TestRunBlockCommandFinishedEntersReadOnly` | the same for `command_finished` and `run_command` | `warn` |
| `cmd/kirsch` `TestRunPatchApprovalValue` | approval file with a patch level: the recorded `patch_applied` payload has `"approval": "policy-file"`; the `command_finished` payload for an allowed `ls` has the same | the payload fields other than `approval` equal the golden shape. `decider` is not reachable in `kirsch run` (no other non-interactive decider), so it stays pinned by the App tests at hooks_test.go:403 and :432: the test says so in a comment |
| `cmd/kirsch` `TestDriveEndSessionBlockedGivesExit4` | seam returns `true` at a normal end: `session_ended.status` `denied`, code 4; the same when the run would otherwise end 1 (a start error or a barrier timeout): code 4; with a signal: code 130, status `interrupted` | seam returns `false`: code 0 (and 1 stays 1) |
| `cmd/kirsch` `TestHeadlessEndSessionReportsBlock` (hook_signal_test.go) | the seam returns `true` when `EndBlockFailure` is set after `EndSession` returned. On the bound path it never calls `EndBlockFailure` (the fake counts the calls: zero) and returns `HasBlockSessionEndHook()`: `true` when it reports a `block` hook, with `EndSession` still gated and then released after the seam returned, so a late store cannot change the answer | `EndBlockFailure` nil: `false`; bound path with `HasBlockSessionEndHook` false: `false` |
| `internal/app` `TestHasBlockSessionEndHook` (hooks_failure_test.go) | true for a `session_end` hook with `on_error = "block"`; false for `warn`, for a `block` hook on another event, for no hooks, and for a shadow App | the same config as one `warn`/`block` swap |
| `cmd/kirsch` `TestRunSessionEndBlockCutBySignalKeeps130` | a sleeping `block` `session_end` hook, SIGINT then a second SIGINT kills it: exit 130 (not 4), the hook's `activity` pair and no `notice` (the host warns nothing for a cut hook), `session_ended` last, the group dead; the line's status is not asserted (see 2.6) | a failing (exit 1) `block` hook with no signal: exit 4 |
| `cmd/kirsch` `TestRunSessionEndBlockNoticeExit4` | normal run, `session_end` `block` hook records its stdin then exits 1: the payload `reason` is `exit` (chosen before); stdout has the hook's `activity` pair and one `notice` before `session_ended`; no `read_only` line; exit 4; status `denied`; `CloseFrontend` reports nothing | the same hook with exit 0: exit 0, no notice |
| `cmd/kirsch` `TestRunSessionEndWarnLinesPrecedeSessionEnded` | a failing `warn` `session_end` hook: `activity` pair and `notice` before `session_ended`, which is last; exit 0 (the close did not fail on them) | none |
| `cmd/kirsch` `TestRunSessionEndBlockKeepsMoreSpecificCode` | a run that ends exit 2 (max turns) or 5 (provider error) with a `block` `session_end` failure keeps 2 or 5 | the same runs, hook passing: 2 and 5. The 3 (budget; a cost cap needs a per-token model catalog) and the 1 to 4 cases (a barrier that never came, a plain start error) are pinned with the spy in `TestDriveEndSessionBlockedGivesExit4` |

Existing tests changed in step B: `TestDriveEndSessionSeam`,
`TestDriveFallbackWhenWaitBoundRunsOut` and the other tests that set
`cfg.EndSession` (run_driver_test.go:615, :691) change to the new signature; the
`fakeHeadlessEnd` in hook_signal_test.go:1055 gains `EndBlockFailure` and
`HasBlockSessionEndHook` (S-c), both of which the widened `endSessionApp` needs.
`TestExitCodeMapping` is not edited; the new table sits beside it. The usage text
test `TestRunUsageNamesEveryExitCode` (run_test.go:248) is checked, since exit 4
now has two causes; it is edited only if it pins the wording of the 4 line.

### 4.3 Step C (SIGINT, binary and App level)

The first five are the spec's own names (row 603; its sixth name,
`TestHeadlessSigintSequenceOnSubmitGoroutine`, is mapped by 1.2 to
`TestDriveInterruptRunsOnSubmitGoroutineAfterSubmit`). The last,
`TestHeadlessSigintKillsSessionStartHook`, is this note's own and is not in row 603.
The binary is `builtKirsch(t)`
(hook_signal_test.go:57); `kirsch run` runs with `--json`, its own session
(`Setsid`), against a fake model that keeps its first answer open until the test
releases it.

| Test | Asserts | Control |
| --- | --- | --- |
| `TestHeadlessSigintRunsSessionEnd` (binary) | SIGINT while the model answer is open: the hook runs once with payload `reason` `cancel`; its `activity` pair (and the `notice` of a failing `warn` hook) come before `session_ended`, the last line; `hook_ran` in the file; exit 130 | the same without SIGINT: reason `exit` |
| `TestHeadlessSecondSigintKillsEndHook` (binary) | the hook sleeps and starts a background child; a second SIGINT kills the group, the marker never appears, exit 130 within `EndBound` plus `HookKillGrace` | wait past the marker delay with no second signal: the marker appears |
| `TestHeadlessEndCtxNotDerivedFromRoot` (`internal/app`) | with the root already cancelled, `EndSession` under `context.WithoutCancel(root)` starts the hook and records it as run, not `cancelled` | under the root itself: `cancelled` |
| `TestHeadlessSigintFallbackStillRunsSessionEnd` (real `App` through `drive`, with a `CloseFrontend` wrapper that keeps the error; this also pins W-a) | the fake model ignores the cancel past `WaitBound`: the hook still runs with `cancel`, its `hook_ran` is in the file, the stream has no `session_ended`, the recorded close error is `app.ErrEventsDropped` (`errors.Is`), exit 130 | normal SIGINT path (turn ends in bound): `session_ended` is last and the close error is nil |
| `TestHeadlessDriverWaitsForEndSession` (driver, real seam, gated fake `EndSession` runner) | on a second signal the runner's ctx is done but its return is held: `CloseFrontend` and `Close` are not called until the gate opens; then no `ErrClosed` | gate opened at once: both called |
| `TestHeadlessSigintKillsSessionStartHook` (binary) | SIGINT during a sleeping `session_start` hook: group dead before exit, no model call, exit 130. The `session_end` side is `TestRunSignalDuringSessionStartRunsNoSessionEnd` (4.1) | none |

Timing tests keep the margins of the existing ones (10 s outer bounds around a 1 s
mechanism). The suite runs with `-race`.

## 5. Open questions (restrictive default for each)

The operator is away; each default is the restrictive reading, and each is recorded
in the milestone file as an amendment open for the operator to overturn.

| # | Question | Default |
| --- | --- | --- |
| Q1 | Kind of the `error` line for a blocked start | `hook_blocked`. A non-block `RunSessionStart` failure gets `session_start`. A stream consumer that wants one rule can match on exit 4 |
| Q2 | A `session_end` `block` failure that is cut short (a signal, or the end bound running out) | counts as a failure, fail closed, as D3a does for `/new`: 4 over 0 and 1, and 130 wins on a signal. Where `EndSession` returned the host's `endBlock` is read; where the bound ran out the seam reads `HasBlockSessionEndHook()` instead, never `EndBlockFailure` (2.6). A `session_end` failure follows H4 like every other 4: no special case for exit 1 |
| Q3 | Which context runs the start hooks in headless | derived from `RootContext()` and also cut by `stopCtx` (2.1), as D6 line 351 has it for the TUI. No D6 amendment. The one cost is `RootContext()` on `headlessApp` |
| Q4 | Do the policy and agent notices (`Announce`) come before or after the hook lines | after: the hooks run first, so a hook's failure is the first thing a reader sees. Reversing it changes no behaviour |
| Q5 | W-a: fix `session_ended` loss after `CancelRoot` | no fix in m85-d9; recorded and pinned (2.8). A fix needs an outbox change that is not Lane B's |
| Q6 | A hook `deny` entry in a run with no approval file | no change: with no file every request is already denied (m8-d2) |
| Q7 | `session_start` hook warning when the output stream has already failed | none: `stopCtx` is ended by an output failure, so the hook is cut and the run takes the interrupted path with exit 1 (output failure outranks) |
| Q8 | Does a hook's own stderr text (the reason) risk a canary in a notice? | The host quotes unprintable characters in it (`quoteUnprintable`); a hook that prints its context on stderr and fails is outside the guarantee, which covers the `context` field. The doc step (m85-d10) says so. Not tested |
| Q9 | A signal during `session_start`: does `session_end` run? Do the cut hook's lines reach stdout? | No `session_end`, whatever the cut hook's `on_error`, when a start hook is configured: exit 130, as the TUI (main.go:467-468, :1100-1104). With no start hook a signal takes today's interrupted path and `session_end` runs (W-B). The cut hook's `activity` pair and `cancelled` notice do reach stdout, unlike the TUI, which drops them (main.go:1083-1088). Dropping them is possible in cmd/kirsch by holding the start's lines at `observer.Send` (run_observe.go:193-196) and releasing or dropping them once the start's result is known; it costs delaying the start's lines until the hook is done. Kept, because the lines carry no context text and help diagnose the stop (2.2). Pinned for a `warn` and a `block` hook by `TestRunSignalDuringSessionStartRunsNoSessionEnd` |

## 6. Build split

Each step is one `junior-developer` step followed by one review. Steps are small
enough to read in one sitting. B and C depend on A; D depends on nothing and may run
in any slot.

**Step A: `session_start` in `kirsch run` (design 2.1 to 2.4, tests 4.1).**
Files: `cmd/kirsch/run_driver.go`, `cmd/kirsch/run_driver_test.go`,
`cmd/kirsch/run_observe.go` (the `context_added` progress arm only),
`cmd/kirsch/run_approve_e2e_test.go` (`fakeModel` body capture),
`cmd/kirsch/run_hooks_e2e_test.go` (new), `internal/app/hooks.go`
(`SessionStartBlockedError`, docblock of `RunSessionStart`),
`internal/app/hooks_failure_test.go`.

**Step B: `read_only` exit, `session_end` block exit (2.5, 2.6, tests 4.2).**
Files: `cmd/kirsch/run_observe.go`, `cmd/kirsch/run_driver.go`,
`cmd/kirsch/run.go` (only if the seam's construction changes; it should not),
`cmd/kirsch/run_driver_test.go`, `cmd/kirsch/run_test.go` (table beside
`TestExitCodeMapping`), `cmd/kirsch/hook_signal_test.go` (`fakeHeadlessEnd`, seam test),
`cmd/kirsch/run_hooks_e2e_test.go`, `internal/app/hooks.go` (docblock of
`EndBlockFailure`: "wired by m85-d9" becomes a fact; the new `HasBlockSessionEndHook`),
`internal/app/hooks_failure_test.go`.

**Step C: SIGINT proofs and W-a (2.8, tests 4.3).** Test code and the amendment
only; no product code unless a test finds a bug, which is then reported, not
quietly fixed. Files: `cmd/kirsch/run_hooks_signal_test.go` (new),
`internal/app/hooks_end_test.go` (new, `TestHeadlessEndCtxNotDerivedFromRoot`).

**Step D: carried items and plan amendments (section 3).**
Files: `internal/doctor/hooks.go`, `internal/doctor/hooks_test.go`,
`internal/doctor/doctor.go`, `doc/configuration.md`, `doc/troubleshooting.md`,
`plan/milestones/milestone-8.5-hooks.md` (S-2, S-3, and the D13/H31/H35/H41
amendments for every open question, Q1 to Q9, and for the three D13 departures listed
in section 3: no notice for a cut `session_end` hook at lines 511 and 520, exit 4 with
no hook named on the bound path at line 520, and status `interrupted` on a signal
during the normal end at lines 511 and 514). Q9 departs from row 39's "on SIGINT it
still fires" more than any other default (a signal during `session_start` runs no
`session_end`), and Q6 to Q8 are amendments too, so none is left out.

Out of scope for all four: `/new` in headless, the refused latch, any App outbox
change, `doc/hooks.md` and the CHANGELOG (m85-d10), the master checklist.
