# Esc and the stale turn-ending message, design

Status: revision 2, reviewed APPROVED, and built (section 9 lists what changed and why; section 10 lists what the build added or found). This document writes no Go code.

This note answers m8-d9 review 5d-fp W1 (the operator accepted that a fix is wanted). The m8-d9 note records the hazard's remainder in its section 5.6 (a bullet at `plan/milestones/m8-d9-git-commit-design.md:437`, under "What is left"). Step 4d-fp closed the case where a `git_commit` call is settling and left this one: a turn cancelled with Esc when no commit is running.

Citations name the file and line at the head of the v0.4.0 integration branch (fb20394). A merge may move a line. Every claim below was read from the code; nothing was run to write this note. Where a claim could not be read from the code, it says so (section 8).

## 0. The problem in one paragraph

Esc on a running turn clears the busy state at once. The app then reports the turn's end with a message (`TurnCancelledMsg`, or `TurnCompleteMsg` or `TurnErrorMsg`) that is queued behind everything the turn already sent and reaches the TUI some time later. A prompt typed in that gap starts turn 2, and turn 1's late ending message then clears turn 2's busy state, marks turn 2's running tool cards cancelled and ends turn 2's streaming reply. Esc can then no longer stop turn 2, because the TUI shows idle while the app is running it.

Revision 2 found that the same hazard starts earlier, with no Esc at all: the TUI already goes idle **inside a live turn** after every tool result (section 1.3), and a prompt sent there is refused by the app. That refusal, not Esc, is what breaks the ownership of busy.

## 1. Cause, traced

Each link below is a fact in the code.

1. **Esc clears busy at once.** `keyComposing` sends Esc and Ctrl+C to `cancelTurn` when busy is active (`internal/tui/update.go:958-963`). `cancelTurn` (`:1800-1831`) calls the app's `Cancel` (`:1811-1813`). It returns early only for `/new` pending (`:1803`), `/undo` pending (`:1808`) and a manual compaction (`:1817`). When a `git_commit` call is settling it keeps busy and sets `turnEnding` (`:1820-1829`). In every other case it returns `markTurnCancelled` (`:1830`), which sets `m.busy = Busy{}`, marks running tool cards cancelled, stops streaming and relayouts (`:1861-1882`).
2. **The composer accepts a prompt again.** Enter is swallowed only while `busy.Active` (`:977-979`), and every other key returns early while busy (`:1086-1088`). With busy cleared, Enter reaches `submit` and `sendUser` (`:1892-1928`), which sets busy again for turn 2 and calls `Submit`.
3. **The app still owns turn 1 for a moment.** `RunTurn` runs the turn on a goroutine (`internal/app/app.go:4175`). After `ag.Turn` returns, `commits.finish()` waits for any `git_commit` call (`:4352-4359`). The goroutine records `turn.completed` (`:4384-4386`), calls `endTurn()`, which clears `turnOpen` (`:4186-4192`, `:4389`), and only then queues the ending message with `sendAsyncSequenceFenced(gen, final)` (`:4391`), then `flushStore` (`:4392`). The compaction paths do the same: a cancelled compaction calls `endTurn()` and queues `TurnCancelledMsg` (`:4249-4256`), and the overflow and failure paths queue `TurnErrorMsg` (`:4257-4281`, `:4288-4298`).
4. **Submit behaves in two ways in the gap.** Before `endTurn()`, `Submit` sees `turnIsOpen()` and sends a `busy` `TurnErrorMsg` (`:3481-3484`, `:4115-4121`); `RunTurn` does the same (`:4157-4160`). After `endTurn()`, the turn slot is free, so the prompt starts turn 2. The hazard case is the second one. The first one is the refusal route of section 1.3.
5. **The ending message is not delivered at once.** `sendAsyncSequenceFenced` only appends to the outbox (`:3977-3996`, `:3778-3807`). One goroutine drains the queue in order and hands each item to the program with `fe.Send` (`:3844-3890`, `:3894-3901`, `:4003-4011`), which returns only when the event loop has taken the message. So the ending message waits behind every message already queued (streamed text, tool cards, usage) and behind the event loop's own work on each. Its delay is the size of that backlog, and nothing bounds it.
6. **The late message is applied to turn 2.** `update` handles `TurnCancelledMsg` at `update.go:638-646`: `turnCancelled` (`:1838-1844`) clears `turnEnding`, returns early only for `/new`, `/undo` or `/compact` pending (`:1840`), and otherwise runs `markTurnCancelled` again. That sets turn 2's busy to idle and marks turn 2's running tool cards and streaming reply cancelled. It also resets `textBlocks` and `thinkingBlocks` (`:643-644`), so turn 2's later text deltas open a second block.

**The claim in the m8-d9 note is not right.** The m8-d9 note at `:437` says the gap is "a few microseconds between the turn's end and the delivery of its ending message". Only the part between `endTurn()` (`:4389`) and the enqueue (`:4391`) is that short. Delivery, from the enqueue to the TUI reading the message, is the outbox backlog (item 5), which is milliseconds or more. One consequence of the short part: a `Submit` that lands between `endTurn()` and the enqueue can queue turn 2's own messages ahead of turn 1's ending message, so the ending reaches the TUI in the middle of turn 2. (With the recommendation of section 4 the TUI cannot submit then, because its busy state is held until the ending arrives; a frontend that submits on the ending message is not affected, see the comment at `:4387-4388`.)

### 1.1 Can a stale `TurnCompleteMsg` or `TurnErrorMsg` do the same?

Yes. Both are ending messages with the same effect on busy.

- **`TurnCompleteMsg`** (`update.go:597-612`): ends every streaming reply (`:598-605`), empties `textBlocks` and `thinkingBlocks` (`:606-607`), sets `busy = Busy{}` and `turnEnding = false` (`:608-609`). It reaches a cancelled turn when the turn finishes normally just as Esc is pressed: `ag.Turn` returned nil before it saw the cancel, so `final` is `TurnCompleteMsg` (`app.go:4364-4366`).
- **`TurnErrorMsg`** (`update.go:614-636`): appends an error card (`:615-621`) to whatever transcript is current, so turn 2 gets turn 1's error card, then does the same resets and clears busy (`:632-633`). It reaches a cancelled turn when the provider or a tool fails during the cancel and `ag.Turn` returns an error that is not `context.Canceled` (`app.go:4376-4382`). I did not read the provider adapters to see whether any returns such an error on a cancel, so this path is **possible but unverified**; the normal-completion race is certain.
- **A `busy` refusal is a third route, and it needs no Esc.** See section 1.3.

### 1.2 What else from turn 1 can reach turn 2

Only messages that write `m.busy`, or change turn-2 cards, matter. Every `m.busy` write in `update.go` and `hookstatus.go`:

- the turn's messages: `ToolStartedMsg` (`:349`), `CompactingMsg` (`:360`), `ManualCompactMsg` (`:376`), `ErrorMsg` (`:416`), `AssistantTextDeltaMsg` on a new block (`:527`), `TurnCompleteMsg` (`:608`), `TurnErrorMsg` (`:632`), `applyToolResult` (`:815`);
- the cancel path: `cancelTurn` (`:1825`), `markTurnCancelled` (`:1870`);
- `/new`, `/undo`, `/compact` and submit: `:1541`, `:1576`, `:1593` (`resetForNewSession`), `:1922` (`sendUser`), `:2161`, `:2185`, `endUndo` (`:1330`, only while the verb is `undoing`) and `applyNewSessionDone` (`hookstatus.go:257`).

| Message | Effect on turn 2 | Can it arrive late? | After the fix (section 4) |
| --- | --- | --- | --- |
| `TurnCancelledMsg`, `TurnCompleteMsg`, `TurnErrorMsg` | clear busy, end the streaming reply, reset the block maps (`TurnCancelledMsg` also marks running cards cancelled) | yes, section 1 | cannot reach turn 2: the TUI is held until they arrive |
| `ToolCompletedMsg` (`update.go:356-357`, `applyToolResult` `:769-818`) | sets the card's state and **clears busy unconditionally** (`:815`) | **yes, and after the ending message** (below) | no longer writes busy, so it cannot clear turn 2's; it still updates its own card |
| `ToolStartedMsg` (`:340-351`) | appends a running card and sets busy to the tool's name | only ahead of the ending, in queue order | unchanged; arrives during the hold |
| `AssistantTextDeltaMsg` (`:514-529`) | appends to turn 1's block, or opens a new block and sets busy "thinking" | only ahead of the ending | unchanged; the hold keeps the held busy state (`:299-311`) |
| `ThinkingDeltaMsg`, `UsageMsg`, `BudgetMsg`, `CommandOutputChunkMsg` | cards, counters; no busy write | harmless to busy | unchanged |
| `CompactingMsg` (`:359-362`) | sets busy "compacting" | only ahead of the ending | unchanged |
| flush `ErrorMsg` (`app.go:4392`, `:4404-4409`; `update.go:404-418`) | error card, clears busy | **yes**: `flushStore` runs after the ending is queued, fenced by generation only | the arm stops writing busy (section 4 item 4) |
| `ApprovalRequestedMsg` (`update.go:472-473`, `receiveApprovalRequest` `:824`) | card, and turn 2 goes to the approval-pending mode on a dead card | **yes**, see below | known remainder (section 4 item 5) |

**A `ToolCompletedMsg` can follow the ending message.** On a cancel the agent does not wait for the tool it started: the call runs in its own goroutine and the turn returns `cancelledResult` the moment `ctx` is done (`internal/agent/agent.go:941-952`). The tool's `Invoke` then finishes on its own and sends its `ToolCompletedMsg` through `send` (`app.go:656-668`), which queues behind the ending message if the ending was queued first. Such a message, arriving while turn 2 runs, clears turn 2's busy at `update.go:815` whatever the card's state. This is the reason step 4d-f added the commit wait; for any other tool the wait does not exist.

**An `ApprovalRequestedMsg` can follow the ending message.** `askApproval` sends the request (`app.go:4931`) before it looks at `ctx`; the select that notices the cancel comes after (`:4967-4978`). The request is fenced by generation only. A cancelled tool goroutine (`agent.go:941-952`) can therefore queue a card after the turn's ending. Turn 2 then shows an approval card for a request nobody is waiting on. `Resolve` returns at once for an id that is no longer in `a.approvals` (`app.go:4991-4998`), so pressing `y` runs nothing; Esc on that card goes to `keyApproval` (`update.go:1232-1233`) and is resolved as cancelled, which does not end turn 2 (section 2). The card blocks the composer until the user dismisses it. The effect is confusing but not unsafe: no command or patch is approved by it.

### 1.3 The TUI goes idle inside a live turn (new in revision 2)

`applyToolResult` sets `m.busy = Busy{}` for every tool result (`update.go:815`). Nothing sets busy again until a later `AssistantTextDeltaMsg` on a new block (`:527`), `ToolStartedMsg` (`:349`) or `CompactingMsg` (`:360`); `ThinkingDeltaMsg` (`:531-542`) writes no busy. So after each tool result, and until the model's next message, **the composer is enabled while the turn is live**. In that window:

1. Enter reaches `sendUser` (`:1918-1928`), which shows the user's prompt, sets busy and calls `Submit` synchronously.
2. `Submit` finds `turnIsOpen()` and queues a `busy` `TurnErrorMsg` (`app.go:3481-3484`, `sendTurnOpenRefusal` `:4115-4121`). The prompt stays on screen and is never answered.
3. When that refusal R arrives, `TurnErrorMsg` clears busy (`update.go:632`) while turn 1 runs. The user sees an idle composer again during a live turn.
4. With option (a) on its own, the sequence that breaks it is: a tool completes; the user presses Enter (R is queued); the user presses Esc (the hold starts, `turnEnding` set); R arrives and is taken for the ending, so it clears `turnEnding` and busy; the user sends again; turn 2 starts; turn 1's real ending E then takes over turn 2.

The refusal and the real ending are the same message type, so the TUI cannot tell them apart. The cure is to stop the refusal from being queued at all: **busy belongs to the turn, from `sendUser` to the turn's ending message**, and nothing that a turn sends in between clears it. That is section 4. It also has a user-visible gain: Esc works during that window, where today it only resets the composer (`update.go:958-965`).

### 1.4 Where it started

The hazard is in v0.3.0, in a worse form. In v0.3.0, `TurnCancelledMsg` called `cancelTurn` itself, and `cancelTurn` called `m.Cancel()`. The lines, from `git show v0.3.0:internal/tui/update.go`:

- `update.go:607-608`: `case TurnCancelledMsg:` then `m = m.cancelTurn()`.
- `update.go:1617-1625`: `func (m Model) cancelTurn() Model {`, `if m.newSessionPending { return m }`, `if m.Cancel != nil { m.Cancel() }`.
- `update.go:1641`: `m.busy = Busy{}` (after the `m.compacting` early return at `:1629-1631`).

A late ending message therefore **cancelled turn 2 outright**, as well as clearing its busy state. m8-d9 step 4d-fp split `turnCancelled` from `cancelTurn` so that an ending message never calls `Cancel` (`update.go:1833-1844`). That removed the worst effect. The rest is what this note addresses. So the bug is in the released v0.3.0 (worse), and in the unreleased branch (milder). The idle window of section 1.3 is in v0.3.0 too: its `applyToolResult` also ends with `m.busy = Busy{}` (confirmed at the build; section 10). Whether v0.3.0's app refused a prompt sent in that window was not checked. The unreleased `CHANGELOG.md` does not mention any of it yet.

## 2. Every caller of `cancelTurn`, every way Esc reaches a busy turn, and the ending-message contract

**One caller.** `cancelTurn` is called from `keyComposing` only (`update.go:962`); no other file calls it (`grep` over `internal/tui` non-test files). The paths that lead there:

- Esc or Ctrl+C in the composer while `busy.Active` (`:958-963`).
- A double Ctrl+C within `DoubleInterrupt` is handled before mode dispatch and quits the program (`:936-942`); it never reaches `cancelTurn`.
- Esc in Browsing, a modal or a confirm does other things. Esc on an approval card goes to `keyApproval` and resolves it as cancelled (`:1232-1233`); for a **tool** approval that denies the call (`app.go:5122-5123`) and the turn goes on, while for a **loop** card the app turns it into `context.Canceled` and the turn ends (`app.go:467-477`). Neither calls `cancelTurn` or `Cancel`, and neither needs the hold: busy stays active until the turn's own ending message.

**State the function can find.** `cancelTurn` can run with: a normal turn (model stream, or a tool), a turn's own compaction, a manual compaction, `/new` pending, `/undo` pending, `turnEnding` already set, and `Cancel == nil` (tests only). After the fix there is no "busy set by a stale message" state any more (section 1.3).

**The contract the hold depends on: every way out of a turn sends exactly one ending message.** "Ending message" here means one `TurnCompleteMsg`, `TurnErrorMsg` or `TurnCancelledMsg` for each `Submit` or `RunTurn` call the TUI made. Re-checked in revision 2, path by path:

| Path | Does an ending message arrive? | What ends busy |
| --- | --- | --- |
| Turn running a model call or a tool, cancelled | yes: `TurnCancelledMsg` (`app.go:4367-4369`); or `TurnCompleteMsg`/`TurnErrorMsg` if the turn ended another way first | the ending message |
| The turn's own compaction (`CompactingMsg`) | yes: cancel returns `TurnCancelledMsg` (`:4249-4256`); a failed or too-large compaction sends `TurnErrorMsg` (`:4257-4298`) | the ending message |
| Loop card rejected | yes: a notice plus `TurnCancelledMsg` (`:4370-4375`) | the ending message |
| `git_commit` settling | yes, after the commit settles | the ending message (existing behaviour) |
| Manual compaction (`m.compacting`) | `cancelTurn` returns before the busy logic (`update.go:1817-1819`); `ManualCompactMsg` ends it (`:369-393`) | unchanged by this fix |
| `/new` pending | `cancelTurn` returns at once (`:1803-1805`); `NewSessionDoneMsg` ends it. The old turn's messages are fenced out by the generation bump (`app.go:3691-3709`), and `resetForNewSession` clears `busy`, `turnEnding` and `undoPending` (`update.go:1587-1596`) | unchanged |
| `/undo` pending | `cancelTurn` returns at once (`:1808-1810`); the undo result ends it | unchanged |
| A `Submit` that returns before `RunTurn` | every early return sends exactly one: refused session (`:3430-3433`), lock held (`:3449-3455`), compacting (`:3470-3476`), turn open (`:3481-3484`), unknown endpoint (`:3488-3495`), no key (`:3498-3504`), store (`:3511-3518`), provider (`:3520-3527`), cost cap (`TurnCompleteMsg`, `:3571-3577`) | the message each sends |
| `RunTurn` refusing (`Refused`, `openTurn`) | yes, one `TurnErrorMsg` (`:4149-4160`) | the message |
| The ending message is dropped by the generation fence after `/new` | dropped, but `/new` clears the TUI's state itself | `resetForNewSession` |
| A second `Submit` while a turn is open | one `TurnErrorMsg` (the `busy` refusal). This is the only case of an ending-type message that is not the turn's own. After the fix the TUI cannot make that second `Submit`: its busy state is not clear from `sendUser` to the ending (section 4). A frontend other than the TUI is not protected by this and keeps the app's own refusal as its only guard | n/a |
| Quit | the program ends | n/a |
| The turn goroutine panics or hangs before `final` | **no ending message** (the deferred `endTurn` runs but queues nothing) | nothing; the TUI would stay busy. The same is true today for a commit wait and for `/new`. The escape is the double Ctrl+C |
| The outbox stops (root context cancelled, `drainOutbox` discards, `app.go:3873-3880`) | no delivery | the program is shutting down |
| `turnEnding` set and a second Esc | `Cancel` is called again (harmless), busy stays, notice not repeated (`update.go:1820-1825`) | the ending message |

**What the claim now says, and what it no longer says.** Revision 1 claimed that the hold makes the wrong outcome "impossible to reach". That was too strong: it held only if no `TurnErrorMsg` other than the real ending could arrive during the hold, and section 1.3 showed one could. The claim of this revision rests on two things together: (i) busy is written idle only by an ending message, `/new`, or a manual compaction's own message, from `sendUser` on (section 4 items 1 to 4), so the TUI cannot submit while the app's turn is open and no refusal is queued; (ii) each `Submit` gets exactly one ending message (the table above), so an ending message that reaches a held TUI is the one it waits for. It holds for the TUI as the only frontend that submits while it is busy. It fails, and the note says so, in two cases: a turn goroutine that dies without an ending (stuck hold, escape by double Ctrl+C), and the dead approval card (section 1.2).

## 3. The options compared

### Option (a): hold busy on every Esc cancel until the ending message

Generalise the existing commit hold. Set `turnEnding` on every Esc, not only while a commit settles, so that `Update`'s hold (`update.go:299-311`) keeps busy, and Enter stays swallowed, until `TurnCompleteMsg`, `TurnErrorMsg` or `TurnCancelledMsg` clears `turnEnding` (`:609`, `:633`, `:1839`), or `/new` resets it (`:1596`). **On its own this is not enough** (section 1.3): a refusal queued in the idle window can end the hold early. It needs the busy ownership of section 4.

- **What the user sees.** After Esc, the composer stays dimmed with `(input disabled, Esc cancels)` and the status bar shows a busy label for as long as the ending message takes: normally a blink, longer when the outbox has a backlog (section 1, item 5). Today Esc returns the prompt at once.
- **Size.** Small: `cancelTurn` (`:1800-1831`) changes its last branch, about 15 lines; `model.go:425-433` comment; `update.go:295-298` comment.
- **Risk.** Stuck busy if an ending message never comes (section 2: none found; one app bug class). A wait the user can feel when the outbox is behind.
- **Tests.** Section 5.

### Option (b): fence the turn's messages by a turn id

Give each turn an id; tag every turn-scoped message (about 20 of the message types in `internal/tui/messages.go`: tool, text, thinking, usage, budget, compaction, ending messages) with it; the TUI records the id of the turn it started and drops messages from any other.

- **What the user sees.** Esc keeps returning the prompt at once. Nothing is dropped from the user's point of view except stale messages.
- **Size.** Large. The TUI does not know the id: `Submit` is `func(string)` (`update.go:1923-1925`), the app assigns turn numbers later (`app.go:4312`, `turnCount`), and a message fenced by id needs the id on the turn's first message before the TUI can compare. The id has to be generated in the TUI and passed through `Submit` in `cmd/kirsch`, `internal/app` and the headless frontend, or delivered by a new first message. Every emitter (`turnEventMsgs`, `toolExecutor`, `Request`) changes.
- **Risk.** Larger blast radius and new races: a message with no id, a resumed session, and messages that legitimately belong to no turn (notices, hooks). The `git_commit` hold would be kept or reworked. It would close the dead approval card (section 1.2), which (a) does not. It would not by itself close the idle window of section 1.3.
- **Tests.** Every turn-scoped message needs a stale-id case; the golden and smoke tests that build these messages change.

### Option (c): count the endings owed (third option, found in the code)

The TUI counts how many ending messages it is owed: one per Esc that cleared busy early. An ending that arrives while the count is above zero is treated as stale: the count goes down and the message does not touch busy. Small, but fragile: it assumes exactly one ending per turn (true of the app, section 2), and a refusal `TurnErrorMsg` from `Submit` (section 1.3) counts as an ending and would confuse it. Not recommended.

### Option (d): keep the turn slot until the ending is delivered (third option, app side)

Move `closeTurn` (`app.go:4097-4101`) to after the ending message has been handed to the program, so `Submit` refuses (as it does today before `endTurn()`) during the whole gap. The prompt the user typed is refused with a `busy` error card instead of starting turn 2. Changes the meaning of `turnOpen` (whether `NewSession` and `WaitTurns` read it was not checked; `Submit`, `RunTurn` and the refusal text do), needs a delivery callback from the outbox, and turns a silent race into a visible error card for the user who typed too early. Not recommended: larger app change, and a worse message than simply not accepting the prompt.

### Summary

| | (a) hold busy, busy owned by the turn | (b) turn id | (c) count endings | (d) hold slot |
| --- | --- | --- | --- | --- |
| Files | `internal/tui` only | tui, app, cmd, headless | tui | app (outbox), tui text |
| Lines | about 40 | hundreds | about 30 | about 60 |
| Esc returns the prompt | after the ending (ms, or more) | at once | at once | at once, but a typed prompt may be refused |
| Fixes late ending | yes | yes | yes, fragile | yes, with an error card |
| Fixes the refusal route (1.3) | yes | no (idle window stays) | no | no |
| Fixes late `ToolCompletedMsg` | yes | yes | no | no |
| Fixes late flush `ErrorMsg` | yes | yes | no | no |
| Fixes the dead approval card | no, remainder | yes | no | no |
| Stuck-busy risk | one app bug class | none | yes, if the count drifts | none |

## 4. Recommendation: option (a), on top of "busy belongs to the turn"

The operator is away, so this takes the safer and more restrictive option: **(a), with busy owned by the turn from `sendUser` to the ending message.** It is the smallest change that closes the sequences of sections 1 and 1.3, it is confined to the TUI, and it adds no state the app must keep in step. The cost is a short period in which Esc does not return the prompt. The code shows no unsafe path (section 2). The stuck-busy risk exists only if the app loses an ending message, which is a bug the double Ctrl+C still escapes and which the contract test (section 5) pins.

The build does this, all in `internal/tui`:

1. **`applyToolResult` stops clearing busy** (`update.go:815`). It updates the card as today. While busy is active and the hold is not on (`!turnEnding`), and the completed card was still running, it sets the verb to `thinking`, because after a tool result the model is working again (a late result for a card that Esc or an ending already settled leaves the verb alone: review 2-f-r S1); while the hold is on it leaves busy alone, and when busy is not active it leaves it idle. So a tool result can never end, or begin, a turn's busy state. This closes the idle window of section 1.3, so no refusal can be queued during a live turn, and it makes a late `ToolCompletedMsg` harmless to turn 2's busy state without a separate guard (revision 1's guard is dropped).
1a. **`ToolStartedMsg` sets busy only while busy is already active** (added at the build, from review 2-f-r W1). When a call's id is missing from `callIDs`, `Invoke` sends its own `ToolStartedMsg` (`app.go:531-538`) from the goroutine the agent does not wait for (`agent.go:941-952`), so after a cancel it can arrive after the turn's ending. With busy owned by the turn nothing would clear the busy state it set, and the next Esc would start a hold that never ends. The message still adds its card; it only relabels a busy that the turn already has (and a hold keeps its own label). The other two messages that set busy were checked and need no such guard: `AssistantTextDeltaMsg` (`update.go:527` in the fixed-up code, the new-block case) comes from `turnEventMsgs` called by `emit` inside `ag.Turn` (`app.go:4329-4352`), and `CompactingMsg` from the turn goroutine before `ag.Turn` (`app.go:4238-4250`); `RunTurn` waits for that goroutine before it queues the ending message, so both are queued ahead of the ending and cannot arrive after it. I read `emit`'s call site, not every call of `emit` in `internal/agent`; the tool goroutine at `agent.go:942-944` only calls `Tools.Invoke`. `Unrun` (`app.go:683-699`) sends its start the same way from the agent's own step, so it is in the same class as the text delta.
2. **`cancelTurn` holds on every Esc.** After the early returns for `/new`, `/undo` and a manual compaction, and after `Cancel`, it always sets `turnEnding = true` and `busy = Busy{Active: true, Verb: ...}`. The verb is `finishing git commit` when `CommitSettling` reports a commit (as today) and `cancelling` otherwise. The commit notice stays for the commit case only.
3. **What else happens at Esc.** With a commit settling, tool cards are left running (they are, today). Otherwise the running cards are marked cancelled and the streaming reply is stopped at once, as `markTurnCancelled` does today, except that it no longer clears busy (the ending message's own pass through `markTurnCancelled` still runs and settles anything that started after Esc).
4. **The flush `ErrorMsg` stops clearing busy** (`update.go:416`). It keeps adding its error card. Its only sender is `flushStore` (`app.go:4405`, the one `ErrorMsg{` literal outside tests), which runs after a turn's ending is queued, after a manual compaction's work and after `ClearGrants`. `ManualCompact` returns its `ManualCompactMsg` after `flushStore` (`app.go:5842` then `:5856-5862`), and `ManualCompactMsg` clears busy itself (`update.go:369-393`), so nothing relies on the `ErrorMsg` arm to do it. The comment at `app.go:5803-5805` already records that a flush notice can land after `ManualCompactMsg`.
5. **Known remainder, not built: the dead approval card** (section 1.2). Closing it needs either a check of `ctx` before the send in `askApproval` (an app change that narrows the window but does not close it, because the context can be cancelled between the check and the queue) or turn ids (option b). The effect is bounded: nothing is approved (`Resolve` is a no-op for an id that is gone), the user dismisses the card with `n` or Esc, and the turn goes on. Recorded in Q11.

Not done, on purpose: no timer that releases the hold (Q6), no app change, no change to which Esc states return early.

**Side effects the operator should know.**

- Esc now works in the window after a tool result and before the model's next message, where today it only resets the composer.
- While a turn runs, the composer stays disabled for the whole turn. `doc/usage.md:378` already says so ("While a turn is running it dims, refuses ordinary typing"); the idle window was a bug against that page.
- The status label between a tool result and the next message reads `thinking`, not blank.

## 5. Test plan

All new tests drive `Update` with the real message order. The tests that fail on today's code are marked **F**.

**New TUI tests** (`internal/tui`, a new file such as `esc_stale_ending_test.go`, using `settlingModel`, `drive` and `keyType` from `commit_settling_test.go`):

1. **F** `TestToolResultKeepsBusyForTheTurn`: the reviewer's sequence, first half. A busy model with a running tool card; `ToolCompletedMsg` for it; assert busy is still active with verb `thinking`; type a prompt and press Enter; assert `Submit` was not called (today it is called once, so the app would queue a `busy` refusal). Then press Esc and assert `Cancel` was called once and the hold is on (section 4 item 2). Then `AssistantTextDeltaMsg` and `TurnCompleteMsg`: idle.
2. **F** `TestEscHoldsBusyUntilTheEndingMessage`: a busy model with a running tool card; Esc; assert `Cancel` called once, busy active with verb `cancelling`, `turnEnding` set, the card marked cancelled; type a prompt and press Enter; assert `Submit` was not called (today it is called once). Then `TurnCancelledMsg`: idle, `turnEnding` false, `Cancel` not called again.
3. **F** `TestStaleEndingAfterEscCannotEndTheNextTurn`, a sequence both the current code and the fixed code accept, with assertions that differ. Setup as test 2, with turn 1's tool card 7 running. Steps: Esc; type `p2` and Enter; **assert `Submit` has been called 0 times** (today: 1); deliver the stale `TurnCancelledMsg`; type `p2` again and Enter; **assert `Submit` has been called exactly once, after the ending**; deliver turn 2's `ToolStartedMsg` for card 9; then deliver a late turn-1 `ToolCompletedMsg` for card 7 (`ErrorKind: "cancelled"`). Assert busy is still active and **card 9 is still running**. Subtests run the same steps with `TurnCancelledMsg`, `TurnCompleteMsg` and `TurnErrorMsg` as the turn-1 ending. The `TurnErrorMsg` subtest also asserts that the ending's error card sits in the transcript before turn 2's user block. The assertion that the verb is still `read_file` after the late result covers the relabel of review 2-f-r S1 as well.
4. **F** `TestLateFlushErrorDoesNotClearTheNextTurn`: a running turn 2 (busy active); deliver `ErrorMsg{Kind: "session_store"}`; assert the error card is added and busy is still active (today it is cleared).
4a. **F** `TestLateToolStartAfterTheEndingLeavesBusyIdle` (review 2-f-r W1): Esc, the ending, then a `ToolStartedMsg` from `Invoke`'s fallback. Busy stays idle and Enter sends a prompt. Also `TestLateToolResultDoesNotRelabelTheNextTurn` (S1).
4b. **Replaced test** (review 2-f-r W2): `TestManualCompactMsgDuringNewAfterBusyClearedMidCompaction` (`internal/tui/new_pending_test.go`) needed the flush `ErrorMsg` to clear busy during `/compact` so that `/new` could be typed and a `ManualCompactMsg` could arrive while `/new` was pending. That sequence is unreachable now, because nothing a cancelled turn sends clears busy and Esc holds it. It is rewritten as `TestFlushErrorMsgDuringCompactionKeepsBusyAndBlocksNew`: after the flush `ErrorMsg`, busy and `compacting` stay set, its card is kept, `/new` typed then starts nothing, and the `ManualCompactMsg` ends busy with its notice. The hold of busy against a `ManualCompactMsg` during `/new` stays pinned by the `ManualCompactMsg` case of `TestEnterWhileNewSessionPendingStaysSwallowedAfterLateTurnMessages`. The `Update` docblock (`update.go:284-293`) describing the same race is reworded.
4c. **Fixtures that started a turn with a bare `ToolStartedMsg`** (found at the build): a tool start now only relabels busy, so the fixtures set busy first, as `sendUser` does: `settlingModel`, the positive control in `new_pending_test.go`, `keyscroll_test.go`, `scroll_test.go` and `tool_target_test.go`.
4d. **Golden**: `plan/testing/manual/captures/v0.1.4/s04-approval-rejected.txt` and `.annot.txt`. The capture ends at a rejected `apply_patch` with the turn still live, and now draws the busy status row (`⠋ thinking`, `(input disabled, Esc cancels)`, the busy hint row) where it drew `idle` and an empty composer. The new frame is the truthful one for a live turn.
5. `TestSecondEscWhileEndingKeepsBusy` and `TestHeldBusyIgnoresStaleToolStart` (a `ToolStartedMsg` or `AssistantTextDeltaMsg` during the hold changes cards, not the label).
6. `TestEscHoldIsClearedByNewSession` (`resetForNewSession`, `update.go:1587-1596`) and ~~`TestEscDuringNewSessionAndUndoUnchanged`~~ **(not written; dropped from the plan at the polish step, review 4 W2)**. It was to pin that the early returns of `cancelTurn` still return. Two of its three halves are covered by existing tests, read at the polish step: Esc during `/undo` by `TestUndoEscDuringUndoKeepsBusy` (`internal/tui/undo_test.go:376`: no `Cancel` call, busy and `undoPending` kept at both the plan and the restore), and Esc during a manual compaction by `TestCompactCommandRefusesSubmitAndKeepsBusyOnEsc` (`internal/tui/update_test.go:607`: one `Cancel` call, busy and `compacting` kept). **Esc during `/new` pending has no test** (a search of `new_pending_test.go` and `newsession_hooks_test.go` finds no Esc key); the polish step allows no Go code, so that case is left as a deferred review item: `cancelTurn` returns at `update.go` before it calls `Cancel` or sets `turnEnding` when `newSessionPending` is set.
7. `TestDoubleCtrlCQuitsWhileHeld`: the escape from a stuck hold.
8. **F** `TestEscCancelsAfterAToolResult`: the side effect of section 4: after a `ToolCompletedMsg`, Esc calls `Cancel` (today it only resets the composer).

**An app-level test** (`internal/app`): `TestEveryTurnExitSendsOneEndingMessage`, a table over the exits of `Submit` and `RunTurn` (success, cancel, provider error, loop rejected, compaction cancelled, overflow, compaction failed, too large after compaction, cost cap, refused, turn open, lock held, no key, store error). Each asserts exactly one of `TurnCompleteMsg`, `TurnErrorMsg`, `TurnCancelledMsg` is sent per call, fenced to the current generation. This pins the contract of section 2. Several cases already exist in `turn_adapter_test.go`, `compaction_test.go`, `loop_approval_test.go` and `session_fence_test.go`; the table collects the missing ones. `TestPromptWhileACancelledTurnSettlesIsRefused` (`commit_record_test.go`) stays.

**An end-to-end test** (`internal/app`, if the existing harness allows a real `tui.Model` behind `SetSendFn`): a fake provider blocked on its context; Esc through `Model.Cancel = CancelTurn`; a prompt attempt; assert the attempt is not sent until the ending message is delivered. **Written at the build** as `TestEscThenPromptsNeverMeetTheAppsBusyRefusal` (`internal/app/turn_ending_contract_test.go`): the harness can feed a real `Model` (`liveModel` and `feed`, `capture_drift_test.go:187`, with the app's `sendFn` as the feed). It is a timing-dependent stress check (300 prompts in 300 ms after Esc, asserting the app sent no `busy` refusal and that the prompt after the ending started turn 2), not a deterministic reproduction; it was not run against the unfixed TUI, so whether it would have failed there is unverified. The deterministic failures are the `internal/tui` tests.

**What the contract test covers (build).** `TestEveryTurnExitSendsOneEndingMessage` covers success, provider error, cancel, no key and a prompt refused while a turn is open (two prompts, two endings). All five pass: no exit sent none or two. The other exits of the table above are not in it, and keep the tests that exist for them: a cancelled or failed compaction (`compaction_test.go`), a rejected loop card (`loop_approval_test.go`), the cost cap and a refused session (`app_test.go`, `session_fence_test.go`) and a cancel while `git_commit` settles (`commit_record_test.go`). I did not re-check that each of those asserts "exactly one" ending rather than "at least one".

**Existing tests whose expectation changes, or may:**

- `internal/tui/commit_settling_test.go:103-111`, the control in `TestEscWhileCommitSettlesStaysBusyUntilTheTurnEnds`: "no commit settling, so Esc ends the wait at once" becomes "busy is held with verb `cancelling` until the ending message". The assertion on the cancelled card (`:109-111`) stays. The commit case above it (`:84-87`: the commit's own `ToolCompletedMsg` does not clear busy) still holds, now for a second reason.
- `TestStaleTurnCancelledDoesNotCancel` (`:118-129`): the Esc control keeps its assertion (one `Cancel` call); unchanged.
- `internal/tui/turn_messages_test.go`: `TestTurnCancelledMarksStreamingTextCancelled` (`:178`) and `TestCompactingBusyIsClearedByTurnCancelledMsg` (`:367`) drive the ending message directly and should be unchanged; to be confirmed by running them.
- **Tests that rely on busy being clear after a `ToolCompletedMsg`.** Eleven test files in `internal/tui` send a `ToolCompletedMsg`: `commit_settling_test.go`, `onecard_test.go`, `scroll_test.go`, `cards_preview_test.go`, `format_duration_test.go`, `messages_alias_test.go`, `tool_target_test.go`, `capture_test.go`, `limits_test.go`, `fake_test.go` and `chain_replay_test.go`. Of those, only `scroll_test.go` and `commit_settling_test.go` also contain `busy.Active`. `scroll_test.go:600` is a precondition that busy is active after a `ToolStartedMsg` (`:599`), which does not change; its `ToolCompletedMsg` calls at `:136` and `:147` are not followed by a busy assertion. `tool_target_test.go:409` checks the busy verb after a `ToolStartedMsg`, not after a completion. `fake_test.go` sets `m.busy` itself (`:23`, `:68-120`). So, by search, no existing test asserts idle after a tool result. **What I could not check** is the rendered status row: `onecard_test.go`, `capture_test.go`, `cards_preview_test.go` and the golden files draw the status bar after tool results, and a status that used to be idle is now busy with `thinking`. The build runs `go test ./internal/tui/` and lists every golden or capture that changes.
- Any test in the 19 test files that contain `tea.KeyEsc` and press it with busy active, then expect the composer to accept input with no ending message. I did not read them all; the build greps each, runs `go test ./internal/tui/`, and lists the ones that change. `update_test.go:607` (`TestCompactCommandRefusesSubmitAndKeepsBusyOnEsc`) and `undo_test.go:376` (`TestUndoEscDuringUndoKeepsBusy`) cover the early returns and should not change.

## 6. Docs and changelog affected

Found with `grep -rnF 'Esc'` over `doc/`:

- `doc/usage.md:378`: "(input disabled, Esc cancels)" stays true. Add that after Esc the composer stays disabled until the turn has ended, which is normally at once.
- `doc/usage.md:420`: the Composing table row "Cancel the running turn; if nothing is running, clear the composer" gains the same clause.
- `doc/usage.md:432`: "`Esc` still cancels the turn" stays true.
- `doc/usage.md:476`: says Esc on an approval card "cancels the turn". That is **wrong already, and not caused by this fix**: on a tool approval card Esc denies the call and the turn goes on (`update.go:1232-1233`, `app.go:5122-5123`); only on a loop card does it end the turn (`app.go:467-477`). The build words the line to say which. `doc/usage.md:1728` is the loop card's own line ("`Esc` cancels the turn while the card is up") and is **correct**; revision 2 listed it as wrong, which was a mistake found when the build read it against `app.go:467-477`, and it is left unchanged.
- `doc/usage.md:1906-1915` ("Cancelling while a commit runs"): unchanged; add one sentence before it that a cancel without a commit behaves the same way, with the label `cancelling`.
- `doc/how-it-works.md:43` and `doc/troubleshooting.md:1262`: still true; checked, no change.
- `plan/milestones/m8-d9-git-commit-design.md:437` ("What is left"): the "few microseconds" wording is wrong (section 1); the build step adds a dated note that points here and says the remainder is closed.
- `CHANGELOG.md` `[Unreleased]` (`:8`): **the bug is user-visible** (a prompt sent right after Esc could lose its turn's busy state, so Esc no longer stopped it, and could show the previous turn's error; and between a tool result and the model's next message the composer was live and a prompt sent there was refused). **The Esc part is in v0.3.0**, in a worse form (section 1.4: the late message cancelled the new turn); the idle window is in v0.3.0 too. Suggested bullet, in the style of the file's other bullets: "**A turn keeps the composer disabled from your prompt to its end.** After Esc the composer stays disabled, with the label `cancelling`, until the turn reports that it has ended, and it stays disabled between a tool result and the model's next message, where a prompt used to be refused. A late message from a cancelled turn could clear the busy state of the next turn, leave it unstoppable with Esc, or mark its tool cards cancelled; in v0.3.0 it cancelled the next turn. Esc now also works in the pause after a tool result. Milestone 8, m8-d9 review 5d-fp."

## 7. Open questions, with the restrictive choice taken

- **Q1. Which option?** Taken: (a), the hold on every Esc, together with busy owned by the turn (section 4), for the reasons there. Other way: (b) turn ids, if the operator wants Esc to return the prompt at once.
- **Q2. What does a tool result do to busy?** Taken: nothing that ends it. While busy is active and not held, the verb becomes `thinking`; otherwise busy is left as it is. Revision 1's guard on the late tool result is dropped, since this covers it. Other way: leave `applyToolResult` alone and add the guard, which leaves the refusal route of section 1.3 open; not taken.
- **Q3. Busy label for a plain cancel.** Taken: `cancelling`. The commit case keeps `finishing git commit` and its notice. Other way: the same label for both.
- **Q4. Notice on a plain cancel.** Taken: none (the wait is normally too short to need one). Other way: the commit notice's form for every Esc.
- **Q5. Tool cards and the streaming reply at Esc with no commit.** Taken: marked cancelled at once, as today, without clearing busy. Other way: leave them running until the ending, as in the commit case.
- **Q6. A timeout that releases the hold.** Taken: none. A timer would reopen the hole on a slow ending message, and the double Ctrl+C is the escape from a stuck hold. Other way: release after a fixed time with a notice.
- **Q7. The composer's hint `(input disabled, Esc cancels)` during the hold.** Taken: unchanged; Esc is harmless (a second Esc keeps the hold). Other way: a hint that says the turn is ending.
- **Q8. App-side change.** Taken: none; option (d) is not built. The app's rule that it refuses a prompt while `turnOpen` stays as the backstop for any frontend.
- **Q9. Single Ctrl+C.** Taken: the same as Esc, as `keyComposing` already treats them (`update.go:960`).
- **Q10. CHANGELOG entry.** Taken: one bullet under `[Unreleased]`, stating that v0.3.0 has the Esc bug. Other way: no entry, as the fix is not a feature.
- **Q11. The dead approval card after a cancel (section 1.2).** Taken: a known remainder, recorded and not built; no app change and no turn ids. The card approves nothing. Other way: check `ctx` before the send in `askApproval` (narrows it), or option (b) (closes it).
- **Q12. The late flush `ErrorMsg`.** Taken: the `ErrorMsg` arm stops clearing busy (section 4 item 4); the card still shows. Other way: leave it and record it as a remainder.
- **Q13. Esc on a tool approval card.** Taken: unchanged (it denies the call, the turn goes on); the two doc lines that say it cancels the turn are corrected (section 6). Other way: make Esc on a tool card end the turn, a behaviour change and not part of this fix.
- **Q14. Status label after a tool result.** Taken: `thinking` (Q2). Other way: keep the finished tool's name until the next message, which reads as though the tool were still running.
- **Q15. A tool start that arrives when busy is idle** (review 2-f-r W1). Taken: it adds its card and does not set busy (section 4 item 1a). Other way: let it set busy, which can leave busy on for good after a cancel.
- **Q16. Relabel by a late tool result** (review 2-f-r S1). Taken: the verb becomes `thinking` only when the completed card was still running. Other way: relabel on every result, which lets a turn-1 result rename turn 2's verb.

## 8. What was not verified

- Whether any provider adapter returns an error that is not `context.Canceled` when its context is cancelled mid-stream (the `TurnErrorMsg`-after-Esc path of section 1.1). The normal-completion race needs no such error.
- Whether every tool's `Invoke` can deliver a `ToolCompletedMsg` after the ending message. The agent does not wait for the call (`agent.go:941-952`), and `send` blocks until delivery (`app.go:3919-3929`), so it is possible by the code; it was not reproduced. The same for a late `ApprovalRequestedMsg`.
- Whether v0.3.0's app refused a prompt sent in the idle window (its `applyToolResult` does clear busy, section 10).
- Whether a late `ToolCompletedMsg` for a card that `markTurnCancelled` already settled leaves the card unchanged. `markTurnCancelled` does not delete the id from `m.toolCards` (`update.go:1861-1882`), so the result goes to `MutateTool`, whose terminal-state guard the comment at `update.go:765-768` describes; the guard's code was not read here.
- How long the outbox backlog can be in practice; the code puts no bound on it.
- Which existing TUI tests press Esc while busy and expect an idle composer, and which golden or capture files draw the status row after a tool result (section 5).
- Whether `internal/app` has a harness that can feed a real `tui.Model` (the end-to-end test).
- Whether `NewSession` and `WaitTurns` read `turnOpen` (matters only for option d).
- Nothing in this note was run; every statement is read from the code at the cited line.

## 9. Revision 2 (2027-01-01): answers to the review of revision 1

- **C1 (a refusal the TUI cannot tell from the real ending).** Confirmed from the code (section 1.3). Answered by making busy belong to the turn (section 4 items 1 and 4), which stops the refusal from being queued, instead of trying to tell the two messages apart. The "impossible to reach" claim is withdrawn and restated in section 2; tests 1 and 3 of section 5 cover the sequence.
- **W1 (flush `ErrorMsg`).** Guarded: the arm stops clearing busy (section 4 item 4, Q12, test 4).
- **W2 (stale approval card).** Added to section 1.2; recorded as a known remainder with its reason and its bound (section 4 item 5, Q11).
- **W3 (the stale-ending test could not pass on the fixed code).** Replaced by test 3 of section 5, with the sequence the reviewer suggested and assertions that differ between the old and the fixed code.
- **S1.** The busy-write list of section 1.2 now names `endUndo` (`update.go:1330`) and `applyNewSessionDone` (`hookstatus.go:257`).
- **S2.** Sections 2 and 6 state what Esc does on a tool card and on a loop card, and list `doc/usage.md:476` and `:1728` as already wrong.
- **S3.** Section 1.4 gives the v0.3.0 lines quoted.
- The revision-1 guard on `applyToolResult` (Q2 of revision 1) is dropped, because section 4 item 1 makes it unneeded.
- Section 2 was re-checked path by path, now that it carries the design, and gained two rows (the `RunTurn` refusal and the second `Submit`).
- Section 5 names the existing tests that rely on busy after a `ToolCompletedMsg`, and what could not be checked.

## 10. Build notes (2027-01-01)

- Built in `internal/tui` only (`update.go`, `model.go`), as section 4 says, plus the ToolStartedMsg guard of item 1a (review 2-f-r W1) and the relabel rule of Q16 (S1).
- `markTurnCancelled` is split: `markCardsCancelled` (cards and streaming reply, no busy write) is what Esc runs; `markTurnCancelled` (busy cleared, then the same) is what the ending message runs.
- A second Esc while the hold is on calls `Cancel` again and changes nothing else, including the label.
- Section 5 lists the tests. The fixtures that started a turn with a bare `ToolStartedMsg` were the only existing tests the new rule broke (item 4c), together with one golden capture (item 4d).
- The v0.3.0 idle window was confirmed: its `applyToolResult` also ends with `m.busy = Busy{}` (`git show v0.3.0:internal/tui/update.go`, the line after the comment "A workspace violation is a tool error"). Whether v0.3.0's app refused a prompt sent in it was not checked; v0.3.0 has no `turnOpen`.
