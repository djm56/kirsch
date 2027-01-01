# Esc and the stale turn-ending message, design

Status: draft for review, revision 1. No Go code is written by this document.

This note answers m8-d9 review 5d-fp W1 (the operator accepted that a fix is wanted). The m8-d9 note records the hazard's remainder in its section 5.6 (a bullet at `plan/milestones/m8-d9-git-commit-design.md:437`, under "What is left"). Step 4d-fp closed the case where a `git_commit` call is settling and left this one: a turn cancelled with Esc when no commit is running.

Citations name the file and line at the head of the v0.4.0 integration branch (fb20394). A merge may move a line. Every claim below was read from the code; nothing was run to write this note. Where a claim could not be read from the code, it says so (section 8).

## 0. The problem in one paragraph

Esc on a running turn clears the busy state at once. The app then reports the turn's end with a message (`TurnCancelledMsg`, or `TurnCompleteMsg` or `TurnErrorMsg`) that is queued behind everything the turn already sent and reaches the TUI some time later. A prompt typed in that gap starts turn 2, and turn 1's late ending message then clears turn 2's busy state, marks turn 2's running tool cards cancelled and ends turn 2's streaming reply. Esc can then no longer stop turn 2, because the TUI shows idle while the app is running it.

## 1. Cause, traced

Each link below is a fact in the code.

1. **Esc clears busy at once.** `keyComposing` sends Esc and Ctrl+C to `cancelTurn` when busy is active (`internal/tui/update.go:958-963`). `cancelTurn` (`:1800-1831`) calls the app's `Cancel` (`:1811-1813`). It returns early only for `/new` pending (`:1803`), `/undo` pending (`:1808`) and a manual compaction (`:1817`). When a `git_commit` call is settling it keeps busy and sets `turnEnding` (`:1820-1829`). In every other case it returns `markTurnCancelled` (`:1830`), which sets `m.busy = Busy{}`, marks running tool cards cancelled, stops streaming and relayouts (`:1861-1882`).
2. **The composer accepts a prompt again.** Enter is swallowed only while `busy.Active` (`:977-979`), and every other key returns early while busy (`:1086-1088`). With busy cleared, Enter reaches `submit` and `sendUser` (`:1892-1928`), which sets busy again for turn 2 and calls `Submit`.
3. **The app still owns turn 1 for a moment.** `RunTurn` runs the turn on a goroutine (`internal/app/app.go:4175`). After `ag.Turn` returns, `commits.finish()` waits for any `git_commit` call (`:4352-4359`). The goroutine records `turn.completed` (`:4384-4386`), calls `endTurn()`, which clears `turnOpen` (`:4186-4192`, `:4389`), and only then queues the ending message with `sendAsyncSequenceFenced(gen, final)` (`:4391`). The compaction paths do the same: a cancelled compaction calls `endTurn()` and queues `TurnCancelledMsg` (`:4249-4256`), and the overflow and failure paths queue `TurnErrorMsg` (`:4257-4281`, `:4288-4298`).
4. **Submit behaves in two ways in the gap.** Before `endTurn()`, `Submit` sees `turnIsOpen()` and sends a `busy` `TurnErrorMsg` (`:3481-3484`, `:4115-4121`); `RunTurn` does the same (`:4157-4160`). After `endTurn()`, the turn slot is free, so the prompt starts turn 2. The hazard case is the second one. The first one has an indirect variant (section 1.1, last bullet).
5. **The ending message is not delivered at once.** `sendAsyncSequenceFenced` only appends to the outbox (`:3977-3996`, `:3778-3807`). One goroutine drains the queue in order and hands each item to the program with `fe.Send` (`:3844-3890`, `:3894-3901`, `:4003-4011`), which returns only when the event loop has taken the message. So the ending message waits behind every message already queued (streamed text, tool cards, usage) and behind the event loop's own work on each. Its delay is the size of that backlog, and nothing bounds it.
6. **The late message is applied to turn 2.** `update` handles `TurnCancelledMsg` at `update.go:638-646`: `turnCancelled` (`:1838-1844`) clears `turnEnding`, returns early only for `/new`, `/undo` or `/compact` pending (`:1840`), and otherwise runs `markTurnCancelled` again. That sets turn 2's busy to idle and marks turn 2's running tool cards and streaming reply cancelled. It also resets `textBlocks` and `thinkingBlocks` (`:643-644`), so turn 2's later text deltas open a second block.

**The claim in the m8-d9 note is not right.** The m8-d9 note at `:437` says the gap is "a few microseconds between the turn's end and the delivery of its ending message". Only the part between `endTurn()` (`:4389`) and the enqueue (`:4391`) is that short. Delivery, from the enqueue to the TUI reading the message, is the outbox backlog (item 5), which is milliseconds or more, as the reviewer noted. One consequence of the short part is worth naming: a `Submit` that lands between `endTurn()` and the enqueue can queue turn 2's own messages ahead of turn 1's ending message, so the ending reaches the TUI in the middle of turn 2 (not only at its start).

### 1.1 Can a stale `TurnCompleteMsg` or `TurnErrorMsg` do the same?

Yes. Both are ending messages with the same effect on busy.

- **`TurnCompleteMsg`** (`update.go:597-612`): ends every streaming reply (`:598-605`), empties `textBlocks` and `thinkingBlocks` (`:606-607`), sets `busy = Busy{}` and `turnEnding = false` (`:608-609`). It reaches a cancelled turn when the turn finishes normally just as Esc is pressed: `ag.Turn` returned nil before it saw the cancel, so `final` is `TurnCompleteMsg` (`app.go:4364-4366`).
- **`TurnErrorMsg`** (`update.go:614-636`): appends an error card (`:615-621`) to whatever transcript is current, so turn 2 gets turn 1's error card, then does the same resets and clears busy (`:632-633`). It reaches a cancelled turn when the provider or a tool fails during the cancel and `ag.Turn` returns an error that is not `context.Canceled` (`app.go:4376-4382`). I did not read the provider adapters to see whether any returns such an error on a cancel, so this path is **possible but unverified**; the normal-completion race is certain.
- **A `busy` refusal is a third, indirect route.** A `Submit` in the pre-`endTurn()` window (item 4) gets a `busy` `TurnErrorMsg` queued ahead of turn 1's ending. The refusal clears busy and shows an error card; if the user sends again at once, turn 2 starts, and turn 1's ending message then lands on it as above.

### 1.2 What else from turn 1 can reach turn 2

Only messages that write `m.busy` or change turn-2 cards matter. The list of every `m.busy` write in `update.go` is: `ToolStartedMsg` (`:349`), `CompactingMsg` (`:360`), `ManualCompactMsg` (`:376`), `ErrorMsg` (`:416`), `AssistantTextDeltaMsg` when it opens a new block (`:527`), `TurnCompleteMsg` (`:608`), `TurnErrorMsg` (`:632`), `applyToolResult` (`:815`), plus the slash-command and /new and /undo sites (`:1541`, `:1576`, `:1593`, `:1922`, `:2161`, `:2185`).

| Message | Effect on turn 2 | Can it arrive late? |
| --- | --- | --- |
| `TurnCancelledMsg`, `TurnCompleteMsg`, `TurnErrorMsg` | clear busy, end the streaming reply, reset the block maps (`TurnCancelledMsg` also marks running cards cancelled) | yes, section 1 |
| `ToolCompletedMsg` (`update.go:356-357`, `applyToolResult` `:769-818`) | sets the card's state and **clears busy unconditionally** (`:815`) | **yes, and after the ending message** (below) |
| `ToolStartedMsg` (`:340-351`) | appends a running card and sets busy to the tool's name | only ahead of the ending, in queue order; re-activates busy after Esc |
| `AssistantTextDeltaMsg` (`:514-529`) | appends to turn 1's block, or opens a new block and sets busy "thinking" | only ahead of the ending |
| `ThinkingDeltaMsg`, `UsageMsg`, `BudgetMsg`, `CommandOutputChunkMsg` | cards, counters; no busy write | harmless to busy |
| `CompactingMsg` (`:359-362`) | sets busy "compacting" | only ahead of the ending |
| flush `ErrorMsg` (`app.go:4404-4409`, `update.go:404-418`) | error card, clears busy | fenced by generation only, and queued after the ending message; it can reach turn 2 the same way |

**A `ToolCompletedMsg` can follow the ending message.** On a cancel the agent does not wait for the tool it started: the call runs in its own goroutine and the turn returns `cancelledResult` the moment `ctx` is done (`internal/agent/agent.go:941-952`). The tool's `Invoke` then finishes on its own and sends its `ToolCompletedMsg` through `send` (`app.go:656-668`), which queues behind the ending message if the ending was queued first. Such a message, arriving while turn 2 runs, clears turn 2's busy at `update.go:815` whatever the card's state. This is the reason step 4d-f added the commit wait; for any other tool the wait does not exist. Fixing only the ending messages (section 3, option a) leaves this path open, so section 4 adds a guard for it.

The same queue-order rule explains why the first three rows of messages are not a problem after a fix that holds busy until the ending arrives: everything turn 1 queued before its ending arrives while the TUI is still held.

### 1.3 Where it started

The hazard is in v0.3.0, in a worse form. In v0.3.0, `TurnCancelledMsg` called `cancelTurn` itself (`git show v0.3.0:internal/tui/update.go`, the `case TurnCancelledMsg:` arm, `m = m.cancelTurn()`), and `cancelTurn` called `m.Cancel()` (same file, `func (m Model) cancelTurn`). A late ending message therefore **cancelled turn 2 outright**, as well as clearing its busy state. m8-d9 step 4d-fp split `turnCancelled` from `cancelTurn` so that an ending message never calls `Cancel` (`update.go:1833-1844`). That removed the worst effect. The rest is what this note addresses. So the bug is in the released v0.3.0 (worse), and in the unreleased branch (milder). The unreleased `CHANGELOG.md` does not mention it yet.

## 2. Every caller of `cancelTurn`, and every way Esc reaches a busy turn

**One caller.** `cancelTurn` is called from `keyComposing` only (`update.go:962`); no other file calls it (`grep` over `internal/tui` non-test files). The paths that lead there:

- Esc or Ctrl+C in the composer while `busy.Active` (`:958-963`).
- A double Ctrl+C within `DoubleInterrupt` is handled before mode dispatch and quits the program (`:936-942`); it never reaches `cancelTurn`.
- Esc in Browsing, a modal, a confirm or on an approval card does other things: Browsing returns to the composer, a modal closes, a confirm declines, an approval card denies. None calls `cancelTurn`, so none calls `Cancel`. A pending approval cannot coexist with the keystroke that reaches `cancelTurn` (`:1862-1868`).

**State the function can find.** `cancelTurn` can run with: a normal turn (model stream or tool), a turn's own compaction, a manual compaction, `/new` pending, `/undo` pending, `turnEnding` already set, busy set by a stale message (section 1.2), and `Cancel == nil` (tests only).

**For option (a), is there any path where `cancelTurn` runs but no ending message arrives?** If one exists, the TUI would stay busy for ever. Each path, and what ends it:

| Path | Does an ending message arrive? | What ends busy |
| --- | --- | --- |
| Turn running a model call or a tool | yes: `TurnCancelledMsg` (`app.go:4367-4369`); or `TurnCompleteMsg`/`TurnErrorMsg` if the turn ended another way first | the ending message |
| The turn's own compaction (`CompactingMsg`) | yes: cancel returns `TurnCancelledMsg` (`:4249-4256`); a failed or too-large compaction sends `TurnErrorMsg` (`:4257-4298`) | the ending message |
| Loop card rejected | yes: a notice plus `TurnCancelledMsg` (`:4370-4375`) | the ending message |
| `git_commit` settling | yes, after the commit settles | the ending message (existing behaviour) |
| Manual compaction (`m.compacting`) | `cancelTurn` returns before the busy logic (`update.go:1817-1819`); `ManualCompactMsg` ends it (`:369-393`) | unchanged by this fix |
| `/new` pending | `cancelTurn` returns at once (`:1803-1805`); `NewSessionDoneMsg` ends it. The old turn's messages are fenced out by the generation bump (`app.go:3691-3709`), and `resetForNewSession` clears `busy`, `turnEnding` and `undoPending` (`update.go:1587-1596`) | unchanged |
| `/undo` pending | `cancelTurn` returns at once (`:1808-1810`); the undo result ends it | unchanged |
| A turn whose goroutine has not started | none exists: `RunTurn` starts the goroutine before `Submit` returns (`app.go:4175`), and a refusal before it (`Refused`, `openTurn`) sends a `TurnErrorMsg` (`:4149-4160`) | the refusal message |
| A `Submit` that returns before `RunTurn` | every early return sends one: refused session (`:3430-3433`), lock held (`:3449-3455`), compacting (`:3470-3476`), turn open (`:3481-3484`), unknown endpoint (`:3488-3495`), no key (`:3498-3504`), store (`:3511-3518`), provider (`:3520-3527`), cost cap (`TurnCompleteMsg`, `:3571-3577`) | the message each sends |
| The ending message is dropped by the generation fence after `/new` | yes, dropped, but `/new` clears the TUI's state itself (above) | `resetForNewSession` |
| Quit | the program ends | n/a |
| The turn goroutine panics or hangs before `final` | **no ending message** (the deferred `endTurn` runs but queues nothing) | nothing; the TUI would stay busy. The same is true today for a commit wait and for `/new`. The escape is the double Ctrl+C |
| The outbox stops (root context cancelled, `drainOutbox` discards, `app.go:3873-3880`) | no delivery | the program is shutting down |
| `turnEnding` set and a second Esc | `Cancel` is called again (harmless), busy stays, notice not repeated (`update.go:1820-1825`) | the ending message |

So, in the code as read, every path that can reach `cancelTurn` with a turn live ends in exactly one ending message, and every path that cannot is handled by `/new`, `/undo` or the compaction arms. The one exception is a turn goroutine that dies without sending one, which is a bug in the app, not in the fix; section 5 adds a test that pins the "one ending message per exit" contract, and section 7 (Q6) records why no timer is added.

## 3. The options compared

### Option (a): hold busy on every Esc cancel until the ending message

Generalise the existing commit hold. Set `turnEnding` on every Esc, not only while a commit settles, so that `Update`'s hold (`update.go:299-311`) keeps busy, and Enter stays swallowed, until `TurnCompleteMsg`, `TurnErrorMsg` or `TurnCancelledMsg` clears `turnEnding` (`:609`, `:633`, `:1839`), or `/new` resets it (`:1596`).

- **What the user sees.** After Esc, the composer stays dimmed with `(input disabled, Esc cancels)` and the status bar shows a busy label for as long as the ending message takes: normally a blink, longer when the outbox has a backlog (section 1, item 5). Today Esc returns the prompt at once. Tool cards and the streaming reply still show as cancelled at once if the build keeps that part of `markTurnCancelled` (section 4).
- **Size.** Small: `cancelTurn` (`:1800-1831`) changes its last branch, about 15 lines; `model.go:425-433` comment; `update.go:295-298` comment. No app change, no message type change.
- **Risk.** Stuck busy if an ending message never comes (section 2: none found; one app bug class). A wait the user can feel when the outbox is behind. It does not fix the late `ToolCompletedMsg` (section 1.2).
- **Tests.** Section 5.

### Option (b): fence the turn's messages by a turn id

Give each turn an id; tag every turn-scoped message (about 20 of the message types in `internal/tui/messages.go`: tool, text, thinking, usage, budget, compaction, ending messages) with it; the TUI records the id of the turn it started and drops messages from any other.

- **What the user sees.** Esc keeps returning the prompt at once. Nothing is dropped from the user's point of view except stale messages.
- **Size.** Large. The TUI does not know the id: `Submit` is `func(string)` (`update.go:1923-1925`), the app assigns turn numbers later (`app.go:4312`, `turnCount`), and a message fenced by id needs the id on the turn's first message before the TUI can compare. The id has to be generated in the TUI and passed through `Submit` in `cmd/kirsch`, `internal/app` and the headless frontend, or delivered by a new first message. Every emitter (`turnEventMsgs`, `toolExecutor`, `Request`) changes.
- **Risk.** Larger blast radius and new races: a message with no id, a resumed session, and messages that legitimately belong to no turn (notices, hooks). The `git_commit` hold would be kept or reworked.
- **Tests.** Every turn-scoped message needs a stale-id case; the golden and smoke tests that build these messages change.

### Option (c): count the endings owed (third option, found in the code)

The TUI counts how many ending messages it is owed: one per Esc that cleared busy early. An ending that arrives while the count is above zero is treated as stale: the count goes down and the message does not touch busy. Small, but fragile: it assumes exactly one ending per turn (true of the app, section 2), and a refusal `TurnErrorMsg` from `Submit` (section 1.1) counts as an ending for turn 2 and would confuse it. Not recommended.

### Option (d): keep the turn slot until the ending is delivered (third option, app side)

Move `closeTurn` (`app.go:4097-4101`) to after the ending message has been handed to the program, so `Submit` refuses (as it does today before `endTurn()`) during the whole gap. The prompt the user typed is refused with a `busy` error card instead of starting turn 2. Changes the meaning of `turnOpen` (whether `NewSession` and `WaitTurns` read it was not checked; `Submit`, `RunTurn` and the refusal text do), needs a delivery callback from the outbox, and turns a silent race into a visible error card for the user who typed too early. Not recommended: larger app change, and a worse message than simply not accepting the prompt.

### Summary

| | (a) hold busy | (b) turn id | (c) count endings | (d) hold slot |
| --- | --- | --- | --- | --- |
| Files | `internal/tui` only | tui, app, cmd, headless | tui | app (outbox), tui text |
| Lines | about 15 | hundreds | about 30 | about 60 |
| Esc returns the prompt | after the ending (ms, or more) | at once | at once | at once, but a typed prompt may be refused |
| Fixes late ending | yes | yes | yes, fragile | yes, with an error card |
| Fixes late `ToolCompletedMsg` | no, needs the guard | yes | no | no |
| Stuck-busy risk | one app bug class | none | yes, if the count drifts | none |

## 4. Recommendation: option (a), with three restrictions

The operator is away, so this takes the safer and more restrictive option: **(a), the hold, plus a guard on the late tool result.** It is the smallest change, confined to the TUI, with no new state the app has to keep in step, and it makes the wrong outcome impossible to reach rather than detectable: while the TUI is held, no prompt can be sent, so turn 2 cannot start before turn 1's ending arrives. The cost is a short period in which Esc does not return the prompt. The code shows no unsafe path (section 2). The stuck-busy risk exists only if the app loses an ending message, which is a bug the double Ctrl+C still escapes and which the new contract test (section 5) pins.

The build does this:

1. **`cancelTurn` holds on every Esc.** After the early returns for `/new`, `/undo` and a manual compaction, and after `Cancel`, it always sets `turnEnding = true` and `busy = Busy{Active: true, Verb: ...}`. The verb is `finishing git commit` when `CommitSettling` reports a commit (as today) and `cancelling` otherwise. The commit notice stays for the commit case only.
2. **What else happens at Esc stays as it is.** With a commit settling, tool cards are left running (they are). Otherwise the running cards are marked cancelled and the streaming reply is stopped at once, as `markTurnCancelled` does today, except that it no longer clears busy. The ending message's `markTurnCancelled` still runs and settles anything that started after Esc.
3. **A guard for the late tool result.** `applyToolResult` clears busy only when the card it updates was still running, or when the card is unknown (the `Unrun` path, `app.go:683-699`). A `ToolCompletedMsg` for a card that Esc or an ending message already marked cancelled updates the card and leaves busy alone. This is the only change outside `cancelTurn`'s branch, and it is needed because a cancelled tool's result can arrive after the turn's ending (section 1.2). While the hold is on, busy is kept anyway; the guard matters only after the hold has ended, when a card that turn 1 left cancelled gets its late result.

Not done, on purpose: no timer that releases the hold (Q6), no app change, no change to which Esc states return early.

## 5. Test plan

All new tests drive `Update` with the real message order. The tests that fail on today's code are marked **F**.

**New TUI tests** (`internal/tui`, a new file such as `esc_stale_ending_test.go`, using `settlingModel`, `drive` and `keyType` from `commit_settling_test.go`):

1. **F** `TestEscHoldsBusyUntilTheEndingMessage`: a busy model with a running tool card; Esc; assert `Cancel` called once, busy active with verb `cancelling`, `turnEnding` set, the card marked cancelled; type a prompt and press Enter; assert `Submit` was not called (today it is called once). Then `TurnCancelledMsg`: idle, `turnEnding` false, `Cancel` not called again.
2. **F** `TestStaleEndingAfterEscCannotEndTheNextTurn`: the real message order Esc, Enter, turn 2's `ToolStartedMsg`, then the stale `TurnCancelledMsg`. With the fix, Enter sends nothing, so the ending arrives while the model is held and the next prompt is accepted only after it. Assert turn 2's card is running and busy is active after the second ending. (Fails today: the late message clears busy and cancels turn 2's card.) A second subtest does the same with `TurnCompleteMsg` and `TurnErrorMsg` in place of `TurnCancelledMsg` (section 1.1), asserting no error card lands in turn 2's transcript.
3. **F** `TestLateToolResultDoesNotClearTheNextTurn`: turn 1 card 7 running; Esc; `TurnCancelledMsg`; prompt 2 accepted; `ToolStartedMsg` for card 9; then turn 1's late `ToolCompletedMsg` for card 7 (`ErrorKind: "cancelled"`). Assert busy still active with card 9's verb, and card 7 cancelled. (Fails today: `update.go:815`.)
4. `TestSecondEscWhileEndingKeepsBusy` and `TestHeldBusyIgnoresStaleToolStart` (a `ToolStartedMsg` or `AssistantTextDeltaMsg` during the hold changes cards, not the label).
5. `TestEscHoldIsClearedByNewSession` (`resetForNewSession`, `update.go:1587-1596`) and `TestEscDuringNewSessionAndUndoUnchanged` (the early returns still return).
6. `TestDoubleCtrlCQuitsWhileHeld`: the escape from a stuck hold.

**An app-level test** (`internal/app`): `TestEveryTurnExitSendsOneEndingMessage`, a table over the exits of `Submit` and `RunTurn` (success, cancel, provider error, loop rejected, compaction cancelled, overflow, compaction failed, too large after compaction, cost cap, refused, turn open, lock held, no key, store error). Each asserts exactly one of `TurnCompleteMsg`, `TurnErrorMsg`, `TurnCancelledMsg` is sent, fenced to the current generation. This pins the contract the hold depends on (section 2). Several cases already exist in `turn_adapter_test.go`, `compaction_test.go`, `loop_approval_test.go` and `session_fence_test.go`; the table collects the missing ones. `TestPromptWhileACancelledTurnSettlesIsRefused` (`commit_record_test.go`) stays.

**An end-to-end test** (`internal/app`, if the existing harness allows a real `tui.Model` behind `SetSendFn`): a fake provider blocked on its context; Esc through `Model.Cancel = CancelTurn`; a prompt attempt; assert the attempt is not sent until the ending message is delivered. Whether the harness can feed a real `Model` from `sendFn` was not checked; the build step decides.

**Existing tests that pin today's behaviour and change:**

- `internal/tui/commit_settling_test.go:103-111`, the control in `TestEscWhileCommitSettlesStaysBusyUntilTheTurnEnds`: "no commit settling, so Esc ends the wait at once" becomes "busy is held with verb `cancelling` until the ending message". The assertion on the cancelled card (`:109-111`) stays.
- `TestStaleTurnCancelledDoesNotCancel` (`:118-129`): the Esc control keeps its assertion (one `Cancel` call); unchanged.
- `internal/tui/turn_messages_test.go`: `TestTurnCancelledMarksStreamingTextCancelled` (`:178`) and `TestCompactingBusyIsClearedByTurnCancelledMsg` (`:367`) drive the ending message directly and should be unchanged; to be confirmed by running them.
- Any test in the 19 test files that contain `tea.KeyEsc` and press it with busy active, then expect the composer to accept input with no ending message. I did not read them all; the build greps each, runs `go test ./internal/tui/`, and lists the ones that change. `update_test.go:607` (`TestCompactCommandRefusesSubmitAndKeepsBusyOnEsc`) and `undo_test.go:376` (`TestUndoEscDuringUndoKeepsBusy`) cover the early returns and should not change.

## 6. Docs and changelog affected

Found with `grep -rnF 'Esc'` over `doc/`:

- `doc/usage.md:378`: "(input disabled, Esc cancels)" stays true. Add that after Esc the composer stays disabled until the turn has ended, which is normally at once.
- `doc/usage.md:420`: the Composing table row "Cancel the running turn; if nothing is running, clear the composer" gains the same clause.
- `doc/usage.md:432`: "`Esc` still cancels the turn" stays true.
- `doc/usage.md:1906-1915` ("Cancelling while a commit runs"): unchanged; add one sentence before it that a cancel without a commit behaves the same way, with the label `cancelling`.
- `doc/how-it-works.md:43` and `doc/troubleshooting.md:1262`: still true; checked, no change.
- `plan/milestones/m8-d9-git-commit-design.md:437` ("What is left"): the "few microseconds" wording is wrong (section 1); the build step adds a dated note that points here and says the remainder is closed.
- `CHANGELOG.md` `[Unreleased]` (`:8`): **the bug is user-visible** (a prompt sent right after Esc could lose its turn's busy state, so Esc no longer stopped it, and could show the previous turn's error). **It is in v0.3.0**, in a worse form (section 1.3: the late message cancelled the new turn). Suggested bullet, in the style of the file's other bullets: "**Esc no longer lets a prompt start before the cancelled turn has ended.** After Esc the composer stays disabled, with the label `cancelling`, until the turn reports that it has ended. A late message from the cancelled turn could clear the busy state of the next turn, leave it unstoppable with Esc, or mark its tool cards cancelled; in v0.3.0 it cancelled the next turn. Milestone 8, m8-d9 review 5d-fp."

## 7. Open questions, with the restrictive choice taken

- **Q1. Which option?** Taken: (a), the hold on every Esc, for the reasons in section 4. Other way: (b) turn ids, if the operator wants Esc to return the prompt at once.
- **Q2. Guard the late `ToolCompletedMsg`?** Taken: yes, in the same fix (section 4, item 3), because the hold does not cover it. Other way: leave it, and note it as a known remainder.
- **Q3. Busy label for a plain cancel.** Taken: `cancelling`. The commit case keeps `finishing git commit` and its notice. Other way: the same label for both.
- **Q4. Notice on a plain cancel.** Taken: none (the wait is normally too short to need one). Other way: the commit notice's form for every Esc.
- **Q5. Tool cards and the streaming reply at Esc with no commit.** Taken: marked cancelled at once, as today, without clearing busy. Other way: leave them running until the ending, as in the commit case.
- **Q6. A timeout that releases the hold.** Taken: none. A timer would reopen the hole on a slow ending message, and the double Ctrl+C is the escape from a stuck hold. Other way: release after a fixed time with a notice.
- **Q7. The composer's hint `(input disabled, Esc cancels)` during the hold.** Taken: unchanged; Esc is harmless (a second Esc keeps the hold). Other way: a hint that says the turn is ending.
- **Q8. App-side change.** Taken: none; option (d) is not built. The m8-d9 note's rule 1 (the app refuses a prompt while `turnOpen`) stays as the backstop for any frontend.
- **Q9. Single Ctrl+C.** Taken: the same as Esc, as `keyComposing` already treats them (`update.go:960`).
- **Q10. CHANGELOG entry.** Taken: one bullet under `[Unreleased]`, stating that v0.3.0 has the bug. Other way: no entry, as the fix is not a feature.

## 8. What was not verified

- Whether any provider adapter returns an error that is not `context.Canceled` when its context is cancelled mid-stream (the `TurnErrorMsg`-after-Esc path of section 1.1). The normal-completion race needs no such error.
- Whether every tool's `Invoke` can deliver a `ToolCompletedMsg` after the ending message. The agent does not wait for the call (`agent.go:941-952`), and `send` blocks until delivery (`app.go:3919-3929`), so it is possible by the code; it was not reproduced.
- How long the outbox backlog can be in practice; the code puts no bound on it.
- Which existing TUI tests press Esc while busy and expect an idle composer (section 5).
- Whether `internal/app` has a harness that can feed a real `tui.Model` (the end-to-end test).
- Nothing in this note was run; every statement is read from the code at the cited line.
