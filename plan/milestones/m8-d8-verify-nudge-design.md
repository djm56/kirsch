# m8-d8: Verify-before-done nudge, design

Status: design for review. No Go code is written by this document. The build implements it as six coding steps, 4a to 4f (section 9), each followed by its own review.

Done-when, from `milestone-8.md:40` (m8-d8):

> Text-only end after applied patches with no command since → a notice card offering the project test command; in `run` mode a `nudge` event only

The row's "Owns" column is `internal/agent/agent.go` + test, and "card". The spec names the session event in amendment 94 (`kirsch-plan.md:1375`): `nudge` "lands with the mission that first writes it and §7 is amended in the same commit". This deliverable is that mission; step 4c writes the line and amends §7 in the same commit (section 8).

Decisions already made that bind this note:

- **Operator instruction of 2026-12-29** (mission brief): lanes run in parallel, each open question takes the restrictive choice and is listed (section 10), one integration PR, build only after this note is reviewed.
- **No behaviour change without a patch.** A session that applies no patch sees no new line, no new event and no new card (section 8, test 20).
- **Nothing runs by itself.** The nudge offers; it never runs a command, starts a model turn or changes an exit code (sections 2 and 3).

Citations name the file and line at the head of the mission worktree (0daa1d9, the v0.4.0 integration branch). A merge may move a line. Where the plan text and the code disagree, the code is followed, and section 0 says where. No git behaviour is used by this deliverable, and nothing was run to write this note; every statement is read from the code.

**Mission filter** (`milestone-8.md:8`):

- *Approval-first.* The nudge approves nothing and runs nothing. A command the user then asks for goes through the normal approval, exactly as today.
- *Patch-only editing.* The model gains no tool. The nudge is not a tool result and the model is not told it was shown (section 1.7).
- *Local-first.* No network, no new dependency.
- *Tool output as data.* The card holds fixed words, a count Kirsch made itself, and the operator's own global config value, all cleaned before display (section 6).

## 0. What the code does today

- **The turn loop is a pure state machine, rebuilt per prompt.** `Agent.Turn` (`internal/agent/agent.go:533`) adds the user text, streams the model, runs the tool calls and loops. The only clean end is a model message with no tool calls: `if len(calls) == 0 { return nil }` (`:575-577`). Every other exit returns an error: tool rounds used up (`:545-547`), a stream or protocol failure (`:557-560`, `:567-569`), a cancel, a rejected loop or a failed loop approval (`:604-607`), and too many hallucinated tool names (`:612-617`). `Submit` builds a new `agent.Agent` for each prompt (`internal/app/app.go:3297-3304`); only `a.conv` (`:1087`) lives across prompts. So **nothing about "patched, no command since" can live on the Agent**: it has to be held by something that outlives a prompt.
- **The agent cannot tell an applied patch from a proposed one, or a command that ran from one that did not.** `agent.ToolResult` carries `OK`, `Content`, `Truncated` and `ErrorKind` (`agent.go:144-153`). A shadow run's proposal comes back `OK` (`internal/tool/shadow_apply_patch.go:314`, "patch proposed (#n, not applied)"). `run_command` returns the error kind `command_failed` both for a command that exited non-zero (`internal/tool/run_command.go:342-351`) and for one that never started (`:285-288`, "failed to start command"), so the kind alone cannot separate them. The app can: `toolExecutor.Invoke` (`app.go:431-569`) knows the tool name, `res.OK` and, through the shadow flag, whether the patch was real. It already guards the touched-files record the same way: `res.OK && c.Name == "apply_patch" && !te.app.shadow.on.Load()` (`:520-524`).
- **"A command ran" already has a definition.** `tool.CommandOutcome` is filled "once, after the process has been waited for"; "a command that never started (refused by input checks, policy or the approver, or one that failed to start) leaves it untouched, so an empty Argv means no command ran" (`internal/tool/tool.go:240-268`; filled at `run_command.go:304-313`, after `cmd.Wait`, so a non-zero exit, a signal and a timeout are all filled). The hook host uses the same rule for `command_finished`: `outcome == nil || len(outcome.Argv) == 0` means "the command never ran" (`internal/app/hooks.go:1820-1823`). The holder is attached only when hooks are configured: `if hs != nil && c.Name == "run_command"` (`app.go:490-494`).
- **Which `run_command` results did not run** (`run_command.go`): empty argv and the single-string mistake (`:138-148`), a path the workspace refuses (`:154-158`), a policy deny (`:167-170`), an approver's "no" (`:191-193`), a bad timeout (`:220-223`), no `/dev/null` (`:236-239`) and a failed start (`:285-288`). Ran: a clean exit (`:357-363`), a non-zero exit (`:342-351`), a timeout (`:319-323`), and any other wait error such as `ErrWaitDelay` (`:354`; the outcome is filled before it).
- **Notices.** `event.Notice` is a one-line message with `Text` and `BeforeTool` (`internal/event/event.go:81-92`); the TUI aliases it as `NoticeMsg` (`internal/tui/messages.go:62-67`) and draws it as a dim line with a bullet: `NoticeCard` (`internal/tui/transcript.go:247-248`), `renderNotice` (`internal/tui/cards.go:411-417`), created in `update.go:415-426` through `m.notice` (`update.go:2571-2572`). Its text goes through `SanitizeSingleLine` (`transcript.go:580-582`, which calls `textsafe.SanitizeSingleLine`). A notice card has no key handling and no action.
- **The two frontends get one message stream.** `RunTurn`'s `emit` closure (`app.go:3995-4009`) turns each agent event into messages (`adaptTurnEvent`, `:4272-4362`, `turnEventMsgs`, `:4371-4374`) and queues them with `sendAsyncSequenceFenced`; the TUI and the headless frontend both receive them. The turn's end is queued after `ag.Turn` returns (`:4011-4040`): `TurnComplete` on success.
- **What `kirsch run` does with a message.** The driver's observer sees every message first (`cmd/kirsch/run_observe.go:197-200`) and keeps a `runOutcome`; its `observe` switch has a case per event that matters (`:279-329`) and ignores the rest. The exit code is a function of the outcome only (`exitCodeFor`, `:379-394`; `statusFor`, `:397-414`). `jsonfe` writes a line for each type listed in `Types` (`internal/jsonfe/jsonfe.go:90-118`), scrubs every string field with `textsafe.Scrub` (`:188-212`, `encodeEvent` `:227-244`) and, for any type but the few with special cases, flushes buffered text first and then writes the event's line (`planLocked`, default branch, `:602-607`). A new `internal/event` struct must be in `Types`, `NotEmitted` or `Consumed`, or `TestEveryEventIsInTypes` fails (`jsonfe_test.go:825-860`). In plain mode the report is the last `text` line (`reportSink`, `run_observe.go:433-444`).
- **Session lines.** The log's `v` is 1 and each type is a constant (`internal/session/event.go:19-87`); `Resume` and repair ignore a type they do not list, and the spec says so for each recent type (`kirsch-plan.md:442-446`). Writers are `Store.Record*` methods (`store.go:199`, `:350`). `tool.completed` is written with the call id, `ok` and the content only, no tool name (`event.go:342-348`).
- **The session starts and changes only in the TUI.** `NewSession` refuses on a headless App (`app.go:1963-1965`); `/undo` refuses on one (`checkpoint.go:82-85`, `:1080`); a run never resumes (`cmd/kirsch/run_driver.go:632-638`: `startSession` calls `StartNewSession`). So in `kirsch run` the state only ever goes forward through one prompt.
- **No config key exists.** `grep` of `internal` for `test_command` finds nothing. The project file's allowlist is closed: any key not handled is dropped with `WarnProjectIgnored` (`internal/config/config.go:1082-1089`, message at `:527`) and `knownSections` lists the tables (`:1001-1013`). The tunable-limits table `AgentConfig` holds only integers with direction rules (`internal/config/limits.go:123-127`), so a string list does not belong in it. `doc/configuration.md:62-108` is the user-facing statement of the allowlist.
- **No code path lets the user run a command without the model.** `run_command` is registered once, as a model tool (`app.go:1102`).

## 1. The trigger

### 1.1 Where the state lives

A small type in `internal/agent/agent.go`, `VerifyTracker`, held by the App (one per App, created in `New`) and given to each Agent as `Agent.Verify` (nil means the feature is off, and the Agent behaves byte for byte as today):

```go
type VerifyTracker struct { mu sync.Mutex; patches int; nudged bool }
func (v *VerifyTracker) PatchApplied()               // patches++, nudged = false
func (v *VerifyTracker) CommandRan()                 // patches = 0, nudged = false
func (v *VerifyTracker) Reset()                      // same as CommandRan; for /undo, /new, resume
func (v *VerifyTracker) Take() (patches int, ok bool) // ok when patches > 0 and not nudged; sets nudged
```

It is a plain counter behind a mutex. `toolExecutor.Invoke` runs on the turn's goroutine and `Undo` and `NewSession` run on the TUI's, so the mutex is needed. The Agent reads it; the App writes it. The agent package stays free of `tool`, `event` and `app`.

### 1.2 What "applied patch" means

`apply_patch` returned `OK` in a non-shadow App: the branch already used for the touched-files record (`app.go:522`). The new call goes beside it: `te.app.verify.PatchApplied()`.

- **Every route to an applied patch counts, because they all end at the same `res.OK`**: a person's approval in the TUI, a patch level that approves without a card (`wait.autoLevel`, `app.go:541-547`), and a headless approval by the policy file or the decider. A patch that was denied, refused, failed to stage, or failed after approval returns `OK == false` and does not count (Q8 for the last).
- **`--shadow` never counts.** Two layers: the existing `!shadow.on.Load()` test, and the fact that a shadow run refuses every `run_command` and applies nothing, so no state in it could be "patched" in the sense of the file tree. Tests 8 and 21 pin it.
- **A hook is not a patch and not a command.** `patch_applied` and `command_finished` hooks run in `fireToolEnd` (`hooks.go:1810-1835`), after the result, and they call neither tracker method. A hook's own command is run by the hook host, not by `run_command`. A `block` hook that fails after a patch puts the session in read-only, which refuses later `run_command` calls (`app.go:510-514`); the patch still counted, and the nudge still fires at the text-only end (it offers; it asks nothing of the tool layer).

### 1.3 What "command since" means

`run_command` whose process ran: `len(outcome.Argv) > 0` after `Invoke`, the rule of `hooks.go:1820-1823` and `tool.go:244-247`. Reset on: a clean exit, a non-zero exit, a timeout, and a wait error after start. **Not** reset by: a policy deny, an approver's "no", an input-invalid call, a workspace refusal, a start failure, a read-only refusal, a profile withholding the tool, a loop rejection, or the model never calling it. The restrictive reading is "the command actually ran", for these reasons: a refused or failed-to-start command verified nothing, and a failing test run did verify, since the model saw the failure (Q4 lists the stricter "only exit 0" and the looser "any attempt").

To read `outcome` for every `run_command`, the build attaches a `tool.CommandOutcome` holder always, not only when hooks are configured (`app.go:490-494`). The holder is a small struct allocated per command; the hook code still runs only when `hs != nil`, so its behaviour is unchanged. A test pins that (section 8, test 11).

### 1.4 What "text-only end" means

At `agent.go:575`, when the model's message has no tool calls and the Turn is about to return nil, the Agent asks the tracker. It nudges only when all of these hold:

1. `a.Verify != nil`.
2. The message's `StopReason` is not `StopMaxTokens` (`:49`, `:584`). A reply cut off at the output limit did not claim to be done; the existing cut-off notice already covers it (`app.go:4404-4421`).
3. The message holds at least one non-blank `BlockText`. A message made only of thinking blocks is valid and ends the Turn (`agent.go:493-495`), but says nothing to verify.
4. `Take()` returns `ok`.

| How a turn ends | Nudge? | Why |
| --- | --- | --- |
| Model message with text, no tool calls (`:575`) | Yes, if the tracker is due | The one case the row describes |
| Same, cut off at the output limit | No | Condition 2 |
| Same, thinking blocks only | No | Condition 3 |
| Tool rounds used up (`ErrMaxTurnsExceeded`, `:545`) | No | The loop returns an error; the model never ended the turn |
| Stream or protocol error, hallucination retries used up | No | Error returns (`:557-560`, `:567-569`, `:612-617`) |
| Cancel, `/stop`, a signal, a rejected loop | No | `:604-607`; `RunTurn` sends `TurnCancelled` or the cancelled ending (`app.go:4019-4027`) |
| Cost cap refuses the prompt (`app.go:3330-3336`) | No | `Turn` never runs. A turn that started under the cap and ends above it is a normal end, and nudges |
| Provider error before any turn | No | `Submit` returns first (`:3250-3287`) |

A nudge is emitted after the assistant message is appended and recorded and before `Turn` returns, so on the stream it follows the final text and precedes `turn_complete`.

### 1.5 Once per stretch, not once per turn-end

`Take` sets `nudged`. A second text-only end with no new patch in between does not nudge again; a new applied patch clears `nudged` (`PatchApplied`), so a new stretch can nudge. This is the restrictive reading: a user who sees the card and carries on is not told again at every answer (Q1 lists "every text-only end").

### 1.6 Reset points

| Event | Effect | Frontends | Where |
| --- | --- | --- | --- |
| `/undo` succeeds | `Reset()` (no patches pending) | TUI only | after `restorePlan` returns with no refusal (`checkpoint.go:1195`) |
| `/new` | `Reset()` | TUI only | `installSession`, beside `a.conv = ...` (`app.go:2091`) |
| Resume | `Reset()`: no nudge until a new patch in this process | TUI only | `ResumeLastSession`, beside `a.conv = conv` (`app.go:2213`) |
| Compaction (automatic or `/compact`) | None | TUI, `run` | The tracker is not part of `conv`; compaction rewrites `conv.Messages` only (`app.go:3960`) |
| Model switch, profile switch | None | | Not part of the tracker |

**Resume is a reset, and cannot be rebuilt.** The session file does not hold what the state needs: `tool.completed` carries no tool name (`session/event.go:342-348`), so a patch cannot be told from a command without re-pairing call ids with the earlier `assistant.message` lines, and "the command ran" is not recorded at all (only `ok`). A rebuild would guess; a reset errs quiet (Q5).

**`/undo` is a reset.** `/undo` restores one checkpoint, the last patch. Earlier unverified patches may remain, so a reset can miss one; a decrement would be exact only if the undone patch was after the last command. A reset is the quiet, simple reading (Q6).

### 1.7 The model is not told

The nudge is not added to the conversation, the request, or any tool result. It is a message to the user (or the consumer of `run`), as `/undo` is (`kirsch-plan.md:134`: "the model is not told"). So the model's next turn is identical with or without a nudge, and no nudge can steer the model.

## 2. "The project test command"

**Decision: a global-only config key, an argv list; none by default; nothing from a project file; nothing detected from the repository.**

```toml
[verify]
test_command = ["go", "test", "./..."]
```

- `[verify]` is a new table. It is added to `knownSections` (`config.go:1001-1013`) so a global file may carry it; in a **project** file the key is not handled by `mergeProjectFile` and falls to the existing "ignored" warning (`:1082-1089`, text `:527`). That is the restrictive choice: a repository is untrusted input (`doc/configuration.md:93-97`), and a test command is a command line. The "project" in "the project test command" is, in this design, the operator's own global setting for how to test their projects, which the card shows verbatim.
- Validation at load, global file: a list of 1 to 32 strings, each 1 to 256 bytes with no control or format character; otherwise the key is ignored with a warning that names it. An empty list or no key means "no command configured".
- **No detection.** `go.mod`, `package.json` `scripts.test` and a `Makefile` target would each be a guess, and the last two are read from repository content, which is untrusted (a `scripts.test` can be any shell). Reading only a file's existence (`go.mod` implies `go test ./...`) would be a fixed table, but a wrong guess on an offer to a person is cheap and a wrong guess on a card in a `kirsch run` event is noise. Detection is Q2's alternative, not built.
- **A trusted project value** would follow `policy.allow` (`config.go:321-333`): recorded, applied only when the trust manifest matches. It is more machinery and more surface; it is Q2's other alternative, not built.

**What "offering" does.** The card names the command in its text and does nothing else (section 3.1). It does not run the command, does not put it in the composer and does not call `run_command`. The user who wants it types the request, and the model's `run_command` call then goes through the normal approval (`tool/run_command.go:160-201`). A test asserts that after a nudge no `run_command` invocation happened (section 8, test 15). The alternatives are Q3: fill the composer on a key, or start the command through the approval path; the second needs a user-initiated command path that does not exist (section 0, last bullet).

**Untrusted text.** The command text shown is global config: the operator's own, but it is still passed through the same cleaning as every other string a card shows: `SanitizeSingleLine` in the TUI (`transcript.go:580`), `textsafe.Scrub` in `jsonfe` (`jsonfe.go:188-212`), and a per-element cap in the session line (section 4). Nothing from the model or a project reaches the card (section 6).

## 3. The two frontends

### 3.1 TUI: a notice card

A new message `event.Nudge` reaches the TUI through the same path as every message. The TUI adds a case in `Update` beside `NoticeMsg` (`update.go:415`) that builds the card text and calls the existing `m.notice(text)` (`:2571`), so the card is a `NoticeCard`: a dim single line with a bullet, no border, no keys. No new card kind, no key handling, no focus change, no composer change.

Text (the TUI owns the wording; the event carries facts only):

- No command configured: `N patches applied and no command has run since; consider checking the change before relying on it`
- Configured: `N patches applied and no command has run since; to check, ask me to run: go test ./...`

`N patch applied` for one (singular form chosen at build; a test pins both). The card is appended at the end of the transcript when the message arrives, between the final reply and the idle state, so it reads as a note on that reply. The TUI keeps no other state about it. `hookstatus.go:62-72` re-prints notice text after teardown; a nudge is not a hook warning and is not re-printed.

### 3.2 `kirsch run`: a `nudge` event only

The event, in `internal/event/event.go`:

```go
// Nudge says a turn ended with text only while applied patches had no command run after them.
type Nudge struct {
	Reason  string   `json:"reason"`  // always "unverified_patches" today
	Patches int      `json:"patches"` // applied patches since the last command that ran, 1 or more
	Command []string `json:"command"` // the configured test command's argv; [] when none
}
```

- **Stream line:** `{"type":"nudge","seq":N,"data":{"reason":"unverified_patches","patches":2,"command":["go","test","./..."]}}`. Every field is always written (an empty list is `[]`, never null: `scrubValue` makes a nil `[]string` an empty one, `jsonfe.go:204-209`). `jsonfe` needs one new `Types` entry: `{Type: "nudge", Event: event.Nudge{}}` (after `patch_proposed`, `jsonfe.go:117`); no special case in `planLocked`, so the default branch flushes buffered text and then writes the line (`:602-607`).
- **When emitted:** once, after the model's final `text` line and before `turn_complete` (and so before `session_ended`). The agent emits it before `Turn` returns (section 1.4); `RunTurn` queues `TurnComplete` after `Turn` returns (`app.go:4011-4040`). Both go through the one outbox, in order.
- **Not a `text` and not a `notice`.** The final report in plain mode is the last `text` line (`run_observe.go:433-444`) and stays the model's reply. A `notice` is a different type that a consumer may already match on (`jsonfe.go:101`; the observer reads its text for the budget prefix, `run_observe.go:298-302`), so the nudge gets its own type.
- **No exit-code change.** `observe` has no case for `event.Nudge` (`run_observe.go:279-329`), so `runOutcome` is untouched and `exitCodeFor` and `statusFor` cannot see it. `session_ended.turns` and `status` are unchanged. A test runs the same task with and without a nudge and compares code, status and turns (section 8, test 18).
- **No plain-mode line.** `observer.say` is not called for it, so a plain run writes nothing new to standard error (Q7 lists a progress line).
- **No new turn.** The nudge does not submit anything. A `run` makes exactly one `Submit` (`run_driver.go:374-378`) and that stays true.
- **Session file:** one line (section 4). The `kirsch run` session file is the same file the TUI writes.

### 3.3 Every call site

| Site | File:line (head) | Change | Frontends |
| --- | --- | --- | --- |
| Turn end | `internal/agent/agent.go:575` | check conditions, emit `EventNudge` | both |
| Event type | `agent.go:233-253`, `:256-279` | `EventNudge`, its `String` case, `Event.Patches` | both |
| Agent field | `agent.go:445-466` | `Verify *VerifyTracker` | both |
| Agent built | `internal/app/app.go:3297` | `Verify: a.verify` | both |
| Patch counted | `app.go:522` | `a.verify.PatchApplied()` beside `recordTouchedFilesFromDiff` | both |
| Command counted | `app.go:490-494`, after `:516` | always attach the holder; `a.verify.CommandRan()` when `len(outcome.Argv) > 0` | both |
| Emit | `app.go:3995-4009` | write the session line, then queue the message | both |
| Adapt | `app.go:4272-4362` | `agent.EventNudge` becomes `event.Nudge` | both |
| Cut-off tracker | `app.go:4416-4420` | list `EventNudge` among "nothing to track" | both |
| `/undo` | `checkpoint.go:1195` | `Reset()` on success | TUI only |
| `/new` | `app.go:2091` | `Reset()` | TUI only |
| Resume | `app.go:2213` | `Reset()` | TUI only |
| Config | `config.go:1001-1013`, `limits.go` | `[verify] test_command` | both |
| TUI card | `internal/tui/update.go:415`, `messages.go:62` | `NudgeMsg = event.Nudge`, a case that calls `m.notice` | TUI |
| Stream | `internal/jsonfe/jsonfe.go:117` | `Types` entry | `run` |
| Observer | `cmd/kirsch/run_observe.go:279` | none (deliberately no case; a comment says so) | `run` |

## 4. The session record

A new line type `nudge`, written once per nudge, before the message is queued (as `patch_proposed` is: "the app sends it after the session file holds the line", `internal/event/event.go:350-351`): `{"v":1,"type":"nudge","turn":3,"patches":2,"command":["go","test","./..."]}`.

- `turn` is `a.turnCount` at the time (`app.go:3988`). `patches` is the count. `command` is omitted when none is configured; each element is cleaned and cut to 256 bytes, at most 32 elements, by the same shape of function as `cleanHookText` (`session/event.go:552-567`). No model text, no file path, no diff, no timestamp.
- Written by a new `Store.RecordNudge(turn, patches int, command []string)` (modelled on `RecordHookRan`, `store.go:350`); a constant `eventTypeNudge = "nudge"` beside the others (`event.go:19-87`).
- **Resume and repair ignore it**, as they ignore every type they do not list; `HoldsNoTurns` and `HoldsOnlyChoices` need no change, because a nudge line can only follow a turn, so a file that holds one holds turns (`model_choice.go:106-110`, the default branch). A test pins both (section 8, test 14).
- **The spec amendment, in the same commit as the first write** (amendment 94, `kirsch-plan.md:1375`): step 4c adds a "Verify nudge (m8-d8, amendment N)" paragraph to §7 beside the others (`:442-446`) with the fields above and the rule that Resume and repair ignore the type, and a numbered amendment entry after the latest (`:1687`), N being the next free number at build time.

## 5. Interactions

- **`--shadow`.** No nudge. A shadow run applies nothing (`app.go:522` excludes it) and refuses every command (m8-d4); the tracker is never touched. Test 8 covers the shadow App's `OK` proposal; test 21 runs a shadow session whose proposals are approved and finds no `nudge` line and no event.
- **`--approve` policy file.** Patches the file approves are applied and count; a patch the file denies is not applied and does not (`res.OK` false). Commands the file approves that ran reset the state; commands it denies did not run and do not. No new reading of the file.
- **`--worktree`.** No interaction. The root is the worktree's, the App is one per process, and the tracker is per App. A configured test command is shown as text only and runs nowhere.
- **Hooks.** Section 1.2. A hook is neither a patch nor a command. No new hook event; `session_end` hooks and `activity` lines are unchanged. The nudge precedes `turn_complete`, so it also precedes the `session_end` path: `endNormally` calls `endSession` and then queues `session_ended` (`run_driver.go:480-490`).
- **Compaction.** The state is not in `conv`, so a compaction between the patch and the text-only end changes nothing: the nudge still fires (test 12).
- **`/new`, `/undo`, resume.** Section 1.6.
- **Agent profiles.** A profile that withholds `run_command` (read-only, careful) refuses it before it runs (`app.go:497-500`), so it never resets; such a profile also cannot patch, so the state cannot arise.
- **Cost cap.** Section 1.4.
- **Exit codes and `session_ended`.** Unchanged (section 3.2).

## 6. Security

- **Text on the card and in the event.** Fixed words, an integer Kirsch counted, and the global config's argv. No model output, no tool output, no project file, no file path reaches it. The model cannot cause a nudge to carry its text: the patch count is incremented by Kirsch's own code from `res.OK`, and nothing the model writes is copied into the event.
- **Untrusted text sanitiser.** The TUI uses `SanitizeSingleLine` (`transcript.go:580`, `textsafe.SanitizeSingleLine`), as for every notice. The stream uses `textsafe.Scrub` through `jsonfe` (`jsonfe.go:202`). The session line uses a per-element clean and cap (section 4). A test feeds an escape sequence and a newline in the configured command and finds neither in the card, the line or the stream (section 8, tests 16 and 19).
- **Nothing runs.** There is no code path from `event.Nudge` to a tool call, a composer write or a model request. The only effect of a nudge is a card, a stream line and a session line. A test counts `run_command` invocations (test 15).
- **Project config.** A project file cannot set `[verify]`; the existing ignore-and-warn path handles it (test 7). No trust record, no hash, no change to `kirsch trust`.
- **Nothing service-specific.** No product, harness or service is named anywhere in code, text or tests. The test command is whatever the operator writes.
- **Not a gate.** The nudge changes no approval, policy, grant or exit code, and never blocks the turn's end.

## 7. Docs

- **`doc/usage.md`**: one new subsection, "Verify before done", near "A reply that stops early" (`:578`): what triggers the card, that it is once per stretch, that it runs nothing, and the `[verify]` key. The notice text is added to the notices table style used at `:1388-1399`.
- **`doc/configuration.md`**: `[verify]` in the key reference (`:213` onward) and one line in "What the project file may set" (`:62-108`): `[verify]` is global only.
- **Event list.** Run's events are not listed in any doc today (`doc/headless.md` does not exist; m8-d11 writes it and generates its schema from `jsonfe.Types`, `milestone-8.md:43`). The contract today is the docblocks of `internal/event/event.go` (its header, `:1-14`, says the tags are the contract), so the `Nudge` docblock is the documentation for this step and m8-d11 picks it up from `Types`. A note for m8-d11 goes in `milestone-8.md` at merge: the `nudge` type and its three fields.
- **`CHANGELOG.md`**: one bullet under `### Added` of the single `## [Unreleased]` heading (`CHANGELOG.md:8-10`). Never a second unreleased heading.
- **`plan/PROGRESS.md`**: one dated line at merge, in the style of `:37` and `:46`. No master-checklist tick (ADR 0009).
- **`plan/spec/kirsch-plan.md`**: §7 paragraph and the amendment entry (section 4), in step 4c.
- **`plan/milestones/milestone-8.md:40`**: the row gets an "amended" note: the card is text only; the key is `[verify] test_command`.

## 8. Tests

Each done-when clause, mapped to named tests, with the control that must be able to fail. Fakes follow `agent_test.go` (`fakeModel`, `fakeTools`, `newHarness`, `:80-234`).

| Clause | Test | Control |
| --- | --- | --- |
| Text-only end | 1 `TestNudgeAtTextOnlyEnd` (agent) | The same Turn ending in `ErrMaxTurnsExceeded`, a stream error and a cancel emits no `EventNudge`: a `Take` that ignored how the turn ended would fail it |
| After applied patches | 2 `TestNudgeNeedsAnAppliedPatch` (agent); 8 (app) | The same text-only end with no `PatchApplied` call emits none |
| With no command since | 3 `TestNudgeClearedByCommand` (agent); 9, 10 (app) | patch, command, text: none; patch, command, patch, text: one |
| A notice card offering the command | 15, 17 `TestNudgeRunsNothing`, `TestNudgeCardText` | With and without a command; singular and plural |
| In `run` mode a `nudge` event only | 18 `TestRunNudgeEventOnly` (cmd); 19 | Same task with the nudge removed: identical exit code, status, turns, final report |

**Step 4a, `internal/agent`:**

1. `TestNudgeAtTextOnlyEnd`: `Verify` set, one `PatchApplied`, a text-only model message: one `EventNudge` with `Patches == 1` is emitted after the message's events and before `Turn` returns; `Take` is spent. Errors table (max rounds, stream error, protocol error, cancel mid-tool, rejected loop, hallucination retries used up): none emits it.
2. `TestNudgeNeedsAnAppliedPatch`: no patch, none; control above. `TestNudgeNilVerifyIsUnchanged`: with `Verify == nil` the emitted event list equals `TestEmitForwarding`'s (`agent_test.go:457`), so existing behaviour is untouched.
3. `TestNudgeClearedByCommand`: the sequences of the table. `TestNudgeOncePerStretch`: patch, text (one), text again (none), patch, text (one).
4. `TestNudgeNotOnCutOffOrThinkingOnly`: `StopReason == StopMaxTokens` with text and no calls: none, and `nudged` is not spent (a later clean end still nudges); thinking-only message: none. Control: the same text with a normal stop reason nudges.
5. `TestVerifyTrackerConcurrent`: parallel `PatchApplied`, `CommandRan`, `Take` under `-race`; `Reset` clears.

**Step 4b, `internal/config`:**

6. `TestVerifyTestCommandGlobal`: valid list applies; the bad forms (empty string element, 33 elements, 257 bytes, control character, wrong type) are ignored with a warning naming the key; control: the valid form applies.
7. `TestVerifyProjectKeyIgnored`: a project file with `[verify]` is ignored with `WarnProjectIgnored` and the value is not applied, trusted or not; control: the same table in the global file applies.

**Step 4c, `internal/app`, `internal/session`:**

8. `TestExecutorCountsOnlyAppliedPatches`: table: `apply_patch` OK counts; denied, refused by a workspace path, failed to stage and failed after approval do not; a shadow App's OK proposal does not. Control: the non-shadow OK case counts.
9. `TestExecutorCommandResetsOnlyWhenRan`: `run_command` that exits 0, exits 1 and times out reset; denied by policy, approver "no", bad input, workspace-refused, failed to start, read-only refused and profile-withheld do not. Control: exit 0 resets.
10. `TestNudgeHooksDoNotCount`: a configured `patch_applied` and `command_finished` hook that fires does not reset or increment; control: the same session without hooks nudges the same.
11. `TestCommandOutcomeAttachedWithoutHooks`: with no hooks the holder is still attached and read; the hook host's behaviour for a configured hook is identical to before (the existing hook tests stay green).
12. `TestNudgeSurvivesCompaction`: patch, compaction, text-only end: nudges. `TestNudgeResets`: `/undo` success, `NewSession` and `ResumeLastSession` each clear a pending state; a refused undo does not. Control: with no reset call the state is pending.
13. `TestNudgeSessionLineBeforeMessage`: the `nudge` line is in the flushed file when the message reaches the sender; fields are as section 4; the command is cleaned and capped.
14. `TestNudgeLineIgnoredByResumeAndRepair`: a file with a `nudge` line resumes to the same conversation; `HoldsNoTurns` and `HoldsOnlyChoices` are false for a file that holds turns and a `nudge`. Control: a file with an unknown type `zzz` is treated the same way.
15. `TestNudgeRunsNothing`: after a nudge with a command configured, no `run_command` was invoked, the registry's tool set is unchanged, and no model request was made beyond the turn's.

**Step 4d, `internal/tui`:**

16. `TestNudgeCardSanitised`: a command argv holding an escape sequence and a newline renders with neither. Control: the raw string does hold them.
17. `TestNudgeCardText`: the four texts of section 3.1 (none/some command, 1/many patches); the card is a `KindNotice`; the composer content and the key map are unchanged after it arrives.

**Step 4e, `internal/jsonfe`, `cmd/kirsch`:**

18. `TestRunNudgeEventOnly`: an end-to-end `kirsch run --json` with a fake model that applies one approved patch and ends with text: the stream holds `text`, `nudge`, `turn_complete`, `session_ended` in that order, `nudge.data` as section 3.2, exit 0, `turns` 1. The same run with the model also calling an approved `run_command` after the patch has no `nudge`. Exit code, status and `turns` equal in both. Control: a run with a denied patch (exit 4) has no `nudge` and still exits 4.
19. `TestNudgeStreamScrubbed` and `TestEveryEventIsInTypes`: the second passes only with the new `Types` entry (control: remove it and it fails); the first scrubs a configured command.
20. `TestNoNudgeNoChange`: a run with no patch has a stream equal to the golden bytes of today and a session file with no `nudge` line; the plain-mode report is the model's last `text` and standard error has no new line (`observer` has no case).
21. `TestShadowRunNoNudge`: a shadow run with approved proposals writes no `nudge` line or event. Control: the same task without `--shadow`, with the approval file, writes one.

## 9. Build split

Each step is reviewed on its own before the next starts.

- **4a. Agent.** `internal/agent/agent.go` (`VerifyTracker`, `EventNudge`, `Event.Patches`, `Agent.Verify`, the check at the text-only end, docblocks, and the `Turn` comment that lists forwarded events) and `agent_test.go`, tests 1 to 5. Touches nothing else; with `Verify` nil nothing changes.
- **4b. Config.** `internal/config` (`VerifyConfig`, `[verify]` in `knownSections`, validation, a warning kind if needed) and tests 6 and 7.
- **4c. App and record.** `internal/event/event.go` (`Nudge`), `internal/session` (`eventTypeNudge`, `marshalNudge`, `Store.RecordNudge`), `internal/app` (tracker held by the App, `toolExecutor` calls, always-on outcome holder, emit and adapt, the three resets) and the §7 paragraph and amendment in `plan/spec/kirsch-plan.md` **in the same commit**. Tests 8 to 15. No frontend yet, so nothing reaches a card or a stream.
- **4d. TUI card.** `internal/tui` (`NudgeMsg`, the case, the card text) and tests 16 and 17.
- **4e. `run`.** `internal/jsonfe` (`Types` entry), `cmd/kirsch/run_observe.go` (a comment that `Nudge` is deliberately not observed), tests 18 to 21.
- **4f. Docs and plan.** `doc/usage.md`, `doc/configuration.md`, `CHANGELOG.md` (the single `[Unreleased]`), `plan/milestones/milestone-8.md:40` (the amended note and the m8-d11 note), `plan/PROGRESS.md` at merge. No tick in the master checklist; accepted ADR bodies are not touched.

Lane note: lane A's m8-d6 and m8-d5 already touched `app.go`, `checkpoint.go` and `cmd/kirsch`; step 4c edits `app.go` in five small places and expects only line-level conflicts.

## 10. Open questions, restrictive defaults

| ID | Question | Default taken | Other way |
| --- | --- | --- | --- |
| Q1 | Nudge at every text-only end while unverified, or once per stretch? | Once per stretch: a new applied patch re-arms it. | Every text-only end until a command runs, which repeats at each answer. |
| Q2 | Where does "the project test command" come from? | A global `[verify] test_command` argv list; none by default; a project file's value is ignored with a warning; nothing is detected from the repository. With none the card still shows, without a command. | A project value honoured only when the project is trusted (as `policy.allow`); or detection from file existence (`go.mod`, `package.json`, `Makefile`), where `scripts.test` text is untrusted. |
| Q3 | What does "offering" do in the TUI? | Text only: the card names the command; the user asks for it. | A key on the card puts the command in the composer for the user to send; or starts it through the normal approval path, which needs a new user-initiated command path. |
| Q4 | What counts as "a command since"? | A `run_command` whose process ran: a clean exit, a non-zero exit, a timeout. | Only a clean exit (a failing test run still nudges); or any attempt, refused ones included. |
| Q5 | A resumed session: is "patched, no command since" rebuilt? | Reset: no nudge until a patch is applied in this process. The log cannot rebuild it (`tool.completed` has no tool name; "ran" is not recorded). | Rebuild by pairing call ids with assistant lines, guessing "ran" from `ok`. |
| Q6 | After `/undo`? | Reset: nothing pending. | Subtract one when the undone patch followed the last command. |
| Q7 | A progress line on standard error for the nudge in plain `kirsch run`? | None: an event only, as the row says. | `kirsch: nudge: N patches applied, no command since`. |
| Q8 | Does a patch that failed after approval (files possibly half changed) count? | No: only `res.OK`. | Count it, since the tree may have changed. |
| Q9 | Nudge when the final message was cut off or held only thinking? | No. | Yes for the cut-off message. |

## 11. What is not in this deliverable

- No `/verify` or other command, no key on the card, no composer write, no auto-run.
- No new tool, no model-visible change, no system prompt text.
- No detection of a project's test command and no project-level key.
- No change to exit codes, `session_ended`, approvals, grants or policy.
- No `doc/headless.md` (m8-d11).
