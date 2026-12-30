# m8-d8: Verify-before-done nudge, design

Status: approved after review 3 and two revisions; being built. No Go code is written by this document. The build implements it as six coding steps, 4a to 4f (section 9), each followed by its own review.

Build note (step 4a): tests 1 to 5 live in `internal/agent/nudge_test.go`, a new file, not in `agent_test.go` as sections 8 and 9 say. The code wins. The same file holds `TestEventTypeString`, which pins every `EventType` name including `EventNudge`.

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
- **Which `run_command` results did not run** (`run_command.go`): empty argv and the single-string mistake (`:138-148`), a path the workspace refuses (`:154-158`), a policy deny (`:167-170`), an approver's "no" (`:191-193`), a bad timeout (`:220-223`), no `/dev/null` (`:236-239`) and a failed start (`:285-288`). The process ran, and the outcome is filled (`:304-313`, before any of the checks that follow): a clean exit (`:357-363`), a non-zero exit (`:342-351`), a timeout (`:319-323`), a cancel by the turn or the user (`:324-337`, kind `cancelled`), and any other wait error such as `ErrWaitDelay` (`:354`). **The outcome does tell them apart**: the exit code is forced to -1 whenever the timeout context or the outer context is done, or when the process has no exit status (`:305-308`), and is the process's own status otherwise. So `ExitCode >= 0` means the process ended by itself with a status; `-1` means a timeout, a cancel or a signal (`tool.go:252-253`). A cancel and a timeout that are seen at `:306` are therefore not mistaken for an exit by reading the filled outcome. One case is not seen there: a cancel or a deadline that lands after `:306` and before the re-reads at `:319` and `:331` leaves a status of `>= 0` in the outcome while the result's kind is `cancelled` or `command_timeout`. The process did exit by itself in that case, which fits "ran to an exit" (section 1.3).
- **Notices.** `event.Notice` is a one-line message with `Text` and `BeforeTool` (`internal/event/event.go:81-92`); the TUI aliases it as `NoticeMsg` (`internal/tui/messages.go:62-67`) and draws it as a dim line with a bullet: `NoticeCard` (`internal/tui/transcript.go:247-248`), `renderNotice` (`internal/tui/cards.go:411-417`), created in `update.go:415-426` through `m.notice` (`update.go:2571-2572`). Its text goes through `SanitizeSingleLine` (`transcript.go:580-582`, which calls `textsafe.SanitizeSingleLine`). A notice card has no key handling and no action.
- **The two frontends get one message stream.** `RunTurn`'s `emit` closure (`app.go:3995-4009`) turns each agent event into messages (`adaptTurnEvent`, `:4272-4362`, `turnEventMsgs`, `:4371-4374`) and queues them with `sendAsyncSequenceFenced`; the TUI and the headless frontend both receive them. The turn's end is queued after `ag.Turn` returns (`:4011-4040`): `TurnComplete` on success.
- **What `kirsch run` does with a message.** The driver's observer sees every message first (`cmd/kirsch/run_observe.go:197-200`) and keeps a `runOutcome`; its `observe` switch has a case per event that matters (`:279-329`) and ignores the rest. The exit code is a function of the outcome only (`exitCodeFor`, `:379-394`; `statusFor`, `:397-414`). `jsonfe` writes a line for each type listed in `Types` (`internal/jsonfe/jsonfe.go:90-118`), scrubs every string field with `textsafe.Scrub` (`:188-212`, `encodeEvent` `:227-244`) and, for any type but the few with special cases, flushes buffered text first and then writes the event's line (`planLocked`, default branch, `:602-607`). A new `internal/event` struct must be in `Types`, `NotEmitted` or `Consumed`, or `TestEveryEventIsInTypes` fails (docblock `jsonfe_test.go:825`, function `:829-903`). In plain mode the report is the last `text` line (`reportSink`, `run_observe.go:433-444`).
- **Session lines.** The log's `v` is 1 and each type is a constant (`internal/session/event.go:19-87`); `Resume` and repair ignore a type they do not list, and the spec says so for each recent type (`kirsch-plan.md:442-446`). Writers are `Store.Record*` methods (`store.go:199`, `:350`). `tool.completed` is written with the call id, `ok` and the content only, no tool name (`event.go:342-348`).
- **The session starts and changes only in the TUI.** `NewSession` refuses on a headless App (`app.go:1963-1965`); `/undo` refuses on one (`checkpoint.go:82-85`, `:1080`); a run never resumes (`cmd/kirsch/run_driver.go:632-638`: `startSession` calls `StartNewSession`). So in `kirsch run` the state only ever goes forward through one prompt.
- **No config key exists.** `grep` of `internal` for `test_command` finds nothing. Two separate paths read a file, and they differ:
  - The **global** file is decoded straight into `Config` (`mergeFile`, `internal/config/config.go:817`; the struct is `:37-47`). A key no field names comes back from `md.Undecoded()` and becomes a `WarnUnknownKey` (`:823-831`, text at `:537-539`). A value of the wrong type for a field that exists makes `toml.Decode` return an error, and the load fails (`:818-820`), so Kirsch does not start. `HookList.UnmarshalTOML` (`hooks.go:84`) is a custom decoder, but it returns its errors, so it is not tolerant either.
  - The **project** file is decoded to a map and walked key by key (`mergeProjectFile`). A leaf key not handled is dropped with `WarnProjectIgnored` (`:1082-1089`, message `:527`). `knownSections` (`:1001-1013`) is a local of that function and only decides the second, table-level warning for an unknown table (`:1091-1097`). It is not consulted when the global file is read.
  - The tunable-limits table `AgentConfig` holds only integers with direction rules (`internal/config/limits.go:123-127`), so a string list does not belong in it. `doc/configuration.md:62-108` is the user-facing statement of the project allowlist.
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

`run_command` whose process **ran to an exit**: `len(outcome.Argv) > 0 && outcome.ExitCode >= 0` after `Invoke`. The first half is the rule of `hooks.go:1820-1823` and `tool.go:244-247` (the process started and was waited for). The second half is new and is the cancel and timeout rule (section 0: `-1` is a timeout, a cancel or a signal).

- **Reset on:** a clean exit, a non-zero exit (the model saw the failure, which is a verdict), and a wait error after an exit such as `ErrWaitDelay`, where the process's own status is `>= 0`.
- **Not reset by:**
  - a command the user or the turn cancelled (`KindCancelled`, `:324-337`);
  - a command that timed out (`KindCommandTimeout`, `:319-323`);
  - a process ended by a signal (exit code `-1`, no status of its own);
  - a policy deny, an approver's "no", an input-invalid call, a workspace refusal, a start failure, a read-only refusal, a profile withholding the tool, a loop rejection, or the model never calling it.
- **Why:** this is the reading of "restrictive" stated at the head of section 10: a reminder is never dropped on the strength of a check that did not finish. A cancelled or timed-out run did not reach a verdict, and the partial output the model saw is not one. The earlier draft of this note let both clear the state, because the outcome is filled before the cancel checks; the exit-code rule above is how the build tells them apart, with no new field.
- **How the build tells them apart.** One condition in `toolExecutor.Invoke`, on the outcome already in hand: `outcome != nil && len(outcome.Argv) > 0 && outcome.ExitCode >= 0`. It does not read `res.Error.Kind`: the outcome's own exit code is the one rule, and a second condition on the kind would only be a way for the two to drift. The two do not agree in every case: a cancel or a deadline that lands between `run_command.go:306` and the re-reads at `:319` and `:331` can give a kind of `cancelled` or `command_timeout` with `ExitCode >= 0`. The process did exit by itself, which fits "ran to an exit", so that narrow case resets the state; the exit code, not the kind, decides. Test 9 pins the ordinary cases: a command cancelled or timed out while it runs leaves the state pending.
- Q4 lists the other readings: only a clean exit, a count of cancel and timeout as "ran", and any attempt.

To read `outcome` for every `run_command`, the build attaches a `tool.CommandOutcome` holder always, not only when hooks are configured (`app.go:490-494`). The holder is a small struct allocated per command; the hook code still runs only when `hs != nil`, so its behaviour is unchanged. A test pins that (section 8, test 11).

### 1.4 What "text-only end" means

At `agent.go:575`, when the model's message has no tool calls and the Turn is about to return nil, the Agent asks the tracker. It nudges only when all of these hold:

1. `a.Verify != nil` and `emit != nil` (see "No `emit`, no check" below the table).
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

A nudge is emitted after the assistant message is appended and recorded and before `Turn` returns, so on the stream it follows the final text and the reply's usage events (`EventUsage` is emitted by `streamAssistant`, `agent.go:674-676`, before the turn-end check) and precedes `turn_complete`.

**No `emit`, no check.** `Turn` accepts a nil `emit` (its docblock, `agent.go:516`). A nudge has nowhere to go then, and spending `Take` on it would silence the next one, so the check is skipped when `emit` is nil. The App always passes one (`RunTurn`'s closure, `app.go:3995`), so the skip is for other callers and tests only.

### 1.5 Once per stretch, not once per turn-end

`Take` sets `nudged`. A second text-only end with no new patch in between does not nudge again; a new applied patch clears `nudged` (`PatchApplied`), so a new stretch can nudge. This is the restrictive reading: a user who sees the card and carries on is not told again at every answer (Q1 lists "every text-only end").

### 1.6 Reset points

| Event | Effect | Frontends | Where |
| --- | --- | --- | --- |
| `/undo` succeeds | `Reset()` (no patches pending) | TUI only | `Undo` keeps the outcome `restorePlan` returns (`checkpoint.go:1195`) and resets only when its `Refusal` is empty. `Refusal` is also set when a restore failed part way (`checkpoint.go:125-127`); that outcome is not a success, so the state stays as it was |
| `/new` | `Reset()` | TUI only | `installSession`, beside `a.conv = ...` (`app.go:2091`) |
| Resume | `Reset()`: no nudge until a new patch in this process | TUI only | `ResumeLastSession`, beside `a.conv = conv` (`app.go:2213`) |
| Compaction (automatic or `/compact`) | None | TUI, `run` | The tracker is not part of `conv`; compaction rewrites `conv.Messages` only (`app.go:3960`) |
| Model switch, profile switch | None | | Not part of the tracker |

**Resume is a reset, and cannot be rebuilt exactly.** The session file holds half of what the state needs. Applied patches are recorded: a sealed checkpoint has an `applied` line (`kirsch-plan.md:444`), so the patch count could be read back. What is missing is whether a command ran after them: `hook_ran` exists only when a hook is configured, and `tool.completed` carries no tool name and only `ok` (`session/event.go:342-348`), so a command would have to be guessed by re-pairing call ids with the earlier `assistant.message` lines, and a cancelled or timed-out run could not be told from an exit. A rebuild would guess; a reset errs quiet (Q5).

**`/undo` is a reset.** `/undo` restores one checkpoint, the last patch. Earlier unverified patches may remain, so a reset can miss one; a decrement would be exact only if the undone patch was after the last command. A reset is the quiet, simple reading (Q6).

### 1.7 The model is not told

The nudge is not added to the conversation, the request, or any tool result. It is a message to the user (or the consumer of `run`), as `/undo` is (`kirsch-plan.md:134`: "the model is not told"). So the model's next turn is identical with or without a nudge, and no nudge can steer the model.

## 2. "The project test command"

**Decision: a global-only config key, an argv list; none by default; nothing from a project file; nothing detected from the repository.**

```toml
[verify]
test_command = ["go", "test", "./..."]
```

- **How the global file reaches it** (section 0 has the two paths). `Config` gains one field, `Verify VerifyConfig` with the tag `toml:"verify"`, beside `Tools` (`config.go:37-47`). `VerifyConfig` has one field, `TestCommand VerifyCommand` with the tag `toml:"test_command"`. The `Config` tag is what makes the global decode see the table and what `TestKeyCoverage_PageDocumentsEveryKey` reads (section 9, the check). **`knownSections` is not changed** and `mergeProjectFile` is not changed: `knownSections` plays no part in the global path.
- **A wrong type must warn, not stop Kirsch.** With a plain `[]string` field, `test_command = "go test"` would make `toml.Decode` fail at `config.go:817` and the load would fail. The design decision is a **custom `UnmarshalTOML` on the field's type**, not a decode through a throwaway map: `VerifyCommand` is a named `[]string` whose `UnmarshalTOML(data any) error` checks the value with one function, `checkVerifyCommand(data any) (argv []string, problem string)`, keeps the argv only when `problem` is empty, and **always returns nil**. (BurntSushi/toml v1.6.0, the version in `go.mod`, marks a struct field's key decoded before it unifies the value (`decode.go:326-330`) and calls an `Unmarshaler` there (`:240`), so `md.Undecoded()` does not list the key; test 6 pins this with a control.) The unmarshaler cannot return a warning, so `noteGlobalVerify(md, path, throwaway)` runs beside `notePatchGlobal` (`config.go:834-840`), reads the same value from the `throwaway` map `mergeFile` already holds (`:806-807`), calls `checkVerifyCommand` again for the problem text, and appends a `WarnVerifyIgnored` warning. One function decides, so the value and the warning cannot disagree. `WarnVerifyIgnored` is a new `WarningKind` appended after `WarnHookNotTrusted` (`:508`, "so no earlier value moves") and printed as `File: Msg`, in the same `case` as the other message-carrying kinds (`:528`). `verify = "x"` (the table itself of the wrong type) still fails the load, as `ui = "x"` does today: that is the existing behaviour for every section and is not changed.
- **A project file's `[verify]`** needs no code. `verify.test_command` is a leaf the project walk does not handle, so it gets `WarnProjectIgnored` for the key `verify.test_command` (`:1082-1089`); the `[verify]` table is not in `knownSections`, so it also gets a second `WarnProjectIgnored` for the key `verify` (`:1091-1097`). Both warnings appear, and the value is never read. That is the restrictive choice: a repository is untrusted input (`doc/configuration.md:93-97`), and a test command is a command line. Test 7 asserts both warnings. The "project" in "the project test command" is, in this design, the operator's own global setting for how to test their projects, which the card shows verbatim.
- **An older Kirsch** that reads a global file with `[verify]` finds no field for it. `md.Undecoded()` lists every key of the document, key groups included (the toml library's `meta.go:82-90`, `Keys` at `:67`), so the older Kirsch gives **two** `WarnUnknownKey` warnings, one for `verify` and one for `verify.test_command` (`config.go:823-831`), and neither fails startup (`:511-513`). The page `doc/configuration.md` says so in one sentence that names both keys (step 4b).
- Validation at load, global file: a list of 1 to 32 strings, each 1 to 256 bytes with no control or format character; otherwise the key is ignored with a `WarnVerifyIgnored` that names it, and no command is configured. An empty list or no key means "no command configured", with no warning.
- **No detection.** `go.mod`, `package.json` `scripts.test` and a `Makefile` target would each be a guess, and the last two are read from repository content, which is untrusted (a `scripts.test` can be any shell). Reading only a file's existence (`go.mod` implies `go test ./...`) would be a fixed table, but a wrong guess on an offer to a person is cheap and a wrong guess on a card in a `kirsch run` event is noise. Detection is Q2's alternative, not built.
- **A trusted project value** would follow `policy.allow` (`config.go:321-333`): recorded, applied only when the trust manifest matches. It is more machinery and more surface; it is Q2's other alternative, not built.

**What "offering" does.** The card names the command in its text and does nothing else (section 3.1). It does not run the command, does not put it in the composer and does not call `run_command`. The user who wants it types the request, and the model's `run_command` call then goes through the normal approval (`tool/run_command.go:160-201`). A test asserts that after a nudge no `run_command` invocation happened (section 8, test 15). The alternatives are Q3: fill the composer on a key, or start the command through the approval path; the second needs a user-initiated command path that does not exist (section 0, last bullet).

**Untrusted text.** The command text shown is global config: the operator's own, but it is still passed through the same cleaning as every other string a card shows: `SanitizeSingleLine` in the TUI (`transcript.go:580`), `textsafe.Scrub` in `jsonfe` (`jsonfe.go:188-212`), and a per-element cap in the session line (section 4). Nothing from the model or a project reaches the card (section 6).

## 3. The two frontends

### 3.1 TUI: a notice card

A new message `event.Nudge` reaches the TUI through the same path as every message. The TUI adds a case in `Update` beside `NoticeMsg` (`update.go:415`) that builds the card text and calls the existing `m.notice(text)` (`:2571`), so the card is a `NoticeCard`: a dim single line with a bullet, no border, no keys. No new card kind, no key handling, no focus change, no composer change.

Text (the TUI owns the wording; the event carries facts only):

- No command configured: `N patches applied; no command has run since the last patch. No test command is set ([verify] test_command).`
- Configured: `N patches applied; no command has run since the last patch. Test command: go test ./...`

The card states facts and names the command; it does not speak as the model, which is never told it was shown (section 1.7), and it contains no instruction to anyone. `1 patch applied` for one, `N patches applied` otherwise (a test pins both).

**How the argv is shown.** The elements are joined with single spaces. An element that is empty or holds a space, a tab, a double quote or a backslash is written in double quotes with `strconv.Quote`, so `["go","test","-run","A B"]` reads `go test -run "A B"` and an empty argument is not lost. That is unambiguous without being shell syntax: the card does not claim the line can be pasted into a shell. The joined text then goes through `SanitizeSingleLine`. A test pins the quoting (section 8, test 17). The card is appended at the end of the transcript when the message arrives, between the final reply and the idle state, so it reads as a note on that reply. The TUI keeps no other state about it. `hookstatus.go:62-72` re-prints notice text after teardown; a nudge is not a hook warning and is not re-printed.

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
- **When emitted:** once, after the model's final `text` line and the `usage` and `session_usage` lines of that reply, and before `turn_complete` (and so before `session_ended`). The agent emits it before `Turn` returns (section 1.4); `RunTurn` queues `TurnComplete` after `Turn` returns (`app.go:4011-4040`). Both go through the one outbox, in order.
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
| Agent's own switch | `agent.go:966-1035` (`assembly.accept`) | `EventNudge` joins the no-op case (a model stream never carries it); the `exhaustive` linter requires a case (`.golangci.yml:12-22`; the switch has no `default`) | both |
| Agent field | `agent.go:445-466` | `Verify *VerifyTracker` | both |
| Agent built | `internal/app/app.go:3297` | `Verify: a.verify` | both |
| Patch counted | `app.go:522` | `a.verify.PatchApplied()` beside `recordTouchedFilesFromDiff` | both |
| Command counted | `app.go:490-494`, after `:516` | always attach the holder; `a.verify.CommandRan()` when `outcome != nil && len(outcome.Argv) > 0 && outcome.ExitCode >= 0` (section 1.3) | both |
| Emit | `app.go:3995-4009` | write the session line (queued, not flushed, section 4), then queue the message through the fenced sender (`TestTurnPathsUseOnlyFencedSenders`, `session_fence_test.go:862`) | both |
| Adapt | `app.go:4272-4362` | `agent.EventNudge` becomes `event.Nudge`. The switch has no `default` and lists every kind, so **step 4a** already adds `case agent.EventNudge: return nil` (the `exhaustive` linter), and 4c replaces that body | both |
| Cut-off tracker | `app.go:4416-4420` | list `EventNudge` among "nothing to track". Same switch rule: this is **step 4a** | both |
| `/undo` | `checkpoint.go:1195` | `Reset()` when the outcome's `Refusal` is empty | TUI only |
| `/new` | `app.go:2091` | `Reset()` | TUI only |
| Resume | `app.go:2213` | `Reset()` | TUI only |
| Config | `config.go:37-47`, `:834-840`, `:508-509`, `:528` | `Config.Verify`, `VerifyConfig`, `VerifyCommand` with its `UnmarshalTOML`, `noteGlobalVerify` in `mergeFile`, `WarnVerifyIgnored`. `knownSections`, `mergeProjectFile` and `limits.go` are not touched | both |
| TUI card | `internal/tui/update.go:415`, `messages.go:62` | `NudgeMsg = event.Nudge`, a case that calls `m.notice` | TUI |
| Stream | `internal/jsonfe/jsonfe.go:117` | `Types` entry. It lands with the event type in **step 4c**, because `TestEveryEventIsInTypes` fails without it (section 9) | `run` |
| Observer | `cmd/kirsch/run_observe.go:279` | none (deliberately no case; a comment says so) | `run` |

## 4. The session record

A new line type `nudge`, written once per nudge: `{"v":1,"type":"nudge","turn":3,"patches":2,"command":["go","test","./..."]}`.

**The line is queued, not flushed.** `RecordNudge` is modelled on `RecordHookRan` (`store.go:350-357`): it builds the line and hands it to `postLine` (`:378-395`), the writer goroutine's queue, and returns nothing. A marshal or queue failure goes to `s.report`, the same channel every other queued line uses. That is also what the spec says of the `Record*` methods that are not checkpoint or proposal lines: they neither flush nor return an error (`kirsch-plan.md:444`). The other form, which flushes and returns an error as `RecordPatchProposed` does (`proposal.go:181-221`), exists because a proposal is the run's output and must be on disk before its tool result returns; a reminder is not worth a new failure path in the turn's end, and no reader depends on it being durable at any instant. The code shows no reason to pick the flushing form. So the guarantee is the weaker one and test 13 says exactly that: the `nudge` line comes **before the `turn.completed` line in the file**, since both go through the one queue in call order, and `RecordNudge` is called before the message is queued. A crash between the two can lose the line and nothing else.

- `turn` is `a.turnCount` at the time (`app.go:3988`). `patches` is the count. `command` is omitted when none is configured; each element is cleaned and cut to 256 bytes, at most 32 elements, by the same shape of function as `cleanHookText` (`session/event.go:552-567`). No model text, no file path, no diff, no timestamp.
- Written by a new `Store.RecordNudge(turn, patches int, command []string)` with no return value (modelled on `RecordHookRan`, `store.go:350`, as the paragraph above says); a constant `eventTypeNudge = "nudge"` beside the others (`event.go:19-87`).
- **Resume and repair ignore it**, as they ignore every type they do not list; `HoldsNoTurns` and `HoldsOnlyChoices` need no change, because a nudge line can only follow a turn, so a file that holds one holds turns (`model_choice.go:106-110`, the default branch). A test pins both (section 8, test 14).
- **The spec amendment, in the same commit as the first write** (amendment 94, `kirsch-plan.md:1375`): step 4c adds a "Verify nudge (m8-d8, amendment N)" paragraph to §7 beside the others (`:442-446`) with the fields above, the statement that the line is queued and not flushed and `RecordNudge` returns no error, and the rule that Resume and repair ignore the type, and a numbered amendment entry after the latest (`:1687`), N being the next free number at build time.

## 5. Interactions

- **`--shadow`.** No nudge. A shadow run applies nothing (`app.go:522` excludes it) and refuses every command (m8-d4); the tracker is never touched. Test 8 covers the shadow App's `OK` proposal; test 21 runs a shadow session whose proposals are approved and finds no `nudge` line and no event.
- **`--approve` policy file.** Patches the file approves are applied and count; a patch the file denies is not applied and does not (`res.OK` false). Commands the file approves that ran to an exit reset the state; commands it denies did not run and do not, and an approved command that is cancelled or times out does not either (section 1.3). No new reading of the file.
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

  *Revision 2026-12-30 (review 5e S1):* the sentence above assumed a hostile command could be loaded. It cannot: `checkVerifyCommand` rejects control, format and U+2028/U+2029 characters at load, so the config check is the first layer and the three cleaners above are the second. Test 19 is built as the config-layer route plus `jsonfe`'s `TestEveryStringFieldIsScrubbed`, with a U+FFFD row for the stream scrub (section 8, test 19). The old text stays as written.
- **Nothing runs.** There is no code path from `event.Nudge` to a tool call, a composer write or a model request. The only effect of a nudge is a card, a stream line and a session line. A test counts `run_command` invocations (test 15).
- **Project config.** A project file cannot set `[verify]`; the existing ignore-and-warn path handles it (test 7). No trust record, no hash, no change to `kirsch trust`.
- **Nothing service-specific.** No product, harness or service is named anywhere in code, text or tests. The test command is whatever the operator writes.
- **Not a gate.** The nudge changes no approval, policy, grant or exit code, and never blocks the turn's end.

## 7. Docs

- **`doc/usage.md`**: one new subsection, "Verify before done", near "A reply that stops early" (`:578`): what triggers the card, that it is once per stretch, that a cancelled or timed-out command does not clear it, that it runs nothing, and the `[verify]` key; plus one sentence for the `nudge` stream event of `kirsch run --json` (its three fields, and that it comes after the last `text` line and before `turn_complete`), in the way the `worktree` object of `session_started` is stated at `doc/usage.md:163-166`. The notice text is added to the notices table style used at `:1388-1399`. No test requires any of this, so it is in step 4f.
- **`doc/configuration.md`** (step 4b, because `TestKeyCoverage_PageDocumentsEveryKey` needs it with the key): `[verify]` in the key reference (`:213` onward) and one line in "What the project file may set" (`:62-108`): `[verify]` is global only, and that an older Kirsch warns about the unknown keys `verify` and `verify.test_command` and starts.
- **`doc/wiki/Configuration.md`** is not changed by this deliverable, in 4b or in 4f. The wiki pages are written for a released version and re-published by the operator at a release: the page names no `[hooks]` (a search for "hook" finds none), which shipped after the page was last revised, and its version note is v0.2.0. `[verify]` joins the other v0.4.0 additions at the release's wiki update; that is a release-prep item and is named here so it is not lost.
- **Event list.** Run's events are not listed in any doc today (`doc/headless.md` does not exist; m8-d11 writes it and generates its schema from `jsonfe.Types`, `milestone-8.md:43`). The contract today is the docblocks of `internal/event/event.go` (its header, `:1-14`, says the tags are the contract), so the `Nudge` docblock is the documentation for this step and m8-d11 picks it up from `Types`. A note for m8-d11 goes in `milestone-8.md` at merge: the `nudge` type and its three fields.
- **`CHANGELOG.md`**: one bullet under `### Added` of the single `## [Unreleased]` heading (`CHANGELOG.md:8-10`). Never a second unreleased heading.
  *Revision 2026-12-30 (review 5f S1):* three bullets shipped, not one: the note and its trigger, the `[verify] test_command` key, and the `nudge` event and session line. The bullets are kept as written.
- **`plan/PROGRESS.md`**: one dated line at merge, in the style of `:37` and `:46`. No master-checklist tick (ADR 0009).
- **`plan/spec/kirsch-plan.md`**: §7 paragraph and the amendment entry (section 4), in step 4c.
- **`plan/milestones/milestone-8.md:40`**: the row gets an "amended" note: the card is text only; the key is `[verify] test_command`.

## 8. Tests

Each done-when clause, mapped to named tests, with the control that must be able to fail. Fakes follow `agent_test.go` (`fakeModel`, `fakeTools`, `newHarness`, `:80-234`).

| Clause | Test | Control |
| --- | --- | --- |
| Text-only end | 1 `TestNudgeAtTextOnlyEnd` (agent) | The same Turn ending in `ErrMaxTurnsExceeded`, a stream error and a cancel emits no `EventNudge`: a `Take` that ignored how the turn ended would fail it |
| After applied patches | 2 `TestNudgeNeedsAnAppliedPatch` (agent); 8 (app) | The same text-only end with no `PatchApplied` call emits none |
| With no command since | 3 `TestNudgeClearedByCommand` (agent); 9, 10 (app) | patch, command, text: none; patch, command, patch, text: one; patch, cancelled or timed-out command, text: one (test 9) |
| A notice card offering the command | 15, 17 `TestNudgeRunsNothing`, `TestNudgeCardText` | With and without a command; singular and plural |
| In `run` mode a `nudge` event only | 18 `TestRunNudgeEventOnly` (cmd); 19 | Same task with the nudge removed: identical exit code, status, turns, final report |

**Step 4a, `internal/agent`:**

1. `TestNudgeAtTextOnlyEnd`: `Verify` set, one `PatchApplied`, a text-only model message: one `EventNudge` with `Patches == 1` is emitted after the message's events and before `Turn` returns; `Take` is spent. Errors table (max rounds, stream error, protocol error, cancel mid-tool, rejected loop, hallucination retries used up): none emits it. With a nil `emit` the text-only end emits nothing and does not spend `Take` (section 1.4).
2. `TestNudgeNeedsAnAppliedPatch`: no patch, none; control above. `TestNudgeNilVerifyIsUnchanged`: with `Verify == nil` the emitted event list equals `TestEmitForwarding`'s (`agent_test.go:457`), so existing behaviour is untouched.
3. `TestNudgeClearedByCommand`: the sequences of the table. `TestNudgeOncePerStretch`: patch, text (one), text again (none), patch, text (one).
4. `TestNudgeNotOnCutOffOrThinkingOnly`: `StopReason == StopMaxTokens` with text and no calls: none, and `nudged` is not spent (a later clean end still nudges); thinking-only message: none. Control: the same text with a normal stop reason nudges.
5. `TestVerifyTrackerConcurrent`: parallel `PatchApplied`, `CommandRan`, `Take` under `-race`; `Reset` clears.

**Step 4b, `internal/config`:**

6. `TestVerifyTestCommandGlobal`: through `Load` of a global file. A valid list applies, with no warning of any kind (in particular no `WarnUnknownKey`: the key is decoded). `test_command = []` means none configured, with no warning. The bad forms (an empty string element, 33 elements, 257 bytes, a control character, and the wrong types `"go test"`, `5` and `["a", 1]`) **do not fail the load**: each loads, leaves no command configured and returns one `WarnVerifyIgnored` whose message names `verify.test_command`. Control: the valid form applies. Control for the "does not fail" half: `ui = "x"` (a wrong-type section) still fails the load, which shows the test can see a failure. Also checks that `checkVerifyCommand` and the unmarshaler agree on every row.
7. `TestVerifyProjectKeyIgnored`: a project file with `[verify]` and `test_command` returns exactly two `WarnProjectIgnored` warnings, for the keys `verify` and `verify.test_command` (sections 0 and 2), and the value is not applied, whether the project is trusted or not. Control: the same table in the global file applies.

**Step 4c, `internal/app`, `internal/session`:**

8. `TestExecutorCountsOnlyAppliedPatches`: table: `apply_patch` OK counts; denied, refused by a workspace path, failed to stage and failed after approval do not; a shadow App's OK proposal does not. Control: the non-shadow OK case counts.
9. `TestExecutorCommandResetsOnlyWhenRan`: with a real short process, a `run_command` that exits 0 and one that exits 1 reset (the state was pending, now it is not). These do **not** reset, and the state stays pending: a command the turn's context cancels while it runs; a command that passes its timeout; a process ended by a signal that is not Kirsch's; denied by policy; approver "no"; bad input; workspace-refused; failed to start; read-only refused; profile-withheld. Control: exit 0 resets. Outcome pin (section 1.3): for the cancel and the timeout row the test also reads the filled `CommandOutcome` and requires `Argv` non-empty and `ExitCode == -1`, so a change in `run_command` that filled a status for a command cancelled or timed out while it runs would fail here, not silently clear the state. The narrow case of a cancel landing after the status was read (section 0) is not tested: it cannot be timed.
10. `TestNudgeHooksDoNotCount`: a configured `patch_applied` and `command_finished` hook that fires does not reset or increment; control: the same session without hooks nudges the same.
11. `TestCommandOutcomeAttachedWithoutHooks`: with no hooks the holder is still attached and read; the hook host's behaviour for a configured hook is identical to before (the existing hook tests stay green).
12. `TestNudgeSurvivesCompaction`: patch, compaction, text-only end: nudges. `TestNudgeResets`: `/undo` success, `NewSession` and `ResumeLastSession` each clear a pending state; an undo that returns a `Refusal` does not, whether it refused before touching a file or failed part way (`checkpoint.go:125-127`), and the state stays as it was. Control: with no reset call the state is pending.
13. `TestNudgeSessionLineOrder`: after the store is closed, the `nudge` line is in the file, **before the `turn.completed` line of the same turn**; a recording sender shows `RecordNudge` was called before the message was queued; fields are as section 4; the command is cleaned and capped. The test does not claim the line is on disk before `Close` (section 4: queued, not flushed). Control: a turn with no nudge has no such line.
14. `TestNudgeLineIgnoredByResumeAndRepair`: a file with a `nudge` line resumes to the same conversation; `HoldsNoTurns` and `HoldsOnlyChoices` are false for a file that holds turns and a `nudge`. Control: a file with an unknown type `zzz` is treated the same way.
15. `TestNudgeRunsNothing`: after a nudge with a command configured, no `run_command` was invoked, the registry's tool set is unchanged, and no model request was made beyond the turn's.
22. Existing tests changed in this step so it stays green (the class check of section 9): `internal/event/event_test.go` gets `Nudge{}` in the `all` list (`:18-49`) and the count in `TestAllIsComplete` goes from 30 to 31, with its message updated (`:129-131`); `TestJSONShape` (`event_test.go:228`) gets one `Nudge` row pinning `{"reason":"unverified_patches","patches":2,"command":["go","test"]}`; `jsonfe.Types` gets its entry, so `TestEveryEventIsInTypes` (docblock `jsonfe_test.go:825`, function `:829-903`) passes, and `TestEveryStringFieldIsScrubbed` (`:692`) and the nil-slice walk (`:232`) cover `Nudge` with no new code. Control: removing the `Types` entry fails `TestEveryEventIsInTypes`, and removing `Nudge{}` from `all` fails `TestAllIsComplete`. Existing `cmd/kirsch` and `internal/app` tests that approve a patch and end with text and assert the whole stream or message list may now hold a nudge; step 4c finds them by running `go test ./...` and updates only those expectations (candidates by search: `run_approve_e2e_test.go`, `run_hooks_e2e_test.go`, `run_shadow_e2e_test.go`, and the `internal/app` tests that apply a patch).

**Step 4d, `internal/tui`:**

16. `TestNudgeCardSanitised`: a command argv holding an escape sequence and a newline renders with neither. Control: the raw string does hold them.
17. `TestNudgeCardText`: the four texts of section 3.1 (none/some command, 1/many patches); the argv quoting rule of section 3.1 (`["go","test","-run","A B"]` reads `go test -run "A B"`; an empty element is shown as `""`; a plain element is not quoted); the card is a `KindNotice`; the composer content and the key map are unchanged after it arrives; the text holds no "ask me" or other second-person instruction.

**Step 4e, `internal/jsonfe`, `cmd/kirsch`:**

18. `TestRunNudgeEventOnly`: an end-to-end `kirsch run --json` with a fake model that applies one approved patch and ends with text: the stream's types are, in this order, `session_started`, `text`, `usage`, `session_usage`, `nudge`, `turn_complete`, `session_ended` (the usage lines come first because the agent emits `EventUsage` at the end of the model's stream, `agent.go:674-676`, before the check at the turn's end; the run with no nudge is the list of `TestRunNoHooksUnchanged`, `run_hooks_e2e_test.go:390`), `nudge.data` as section 3.2, exit 0, `turns` 1. The same run with the model also calling an approved `run_command` after the patch has no `nudge`. Exit code, status and `turns` equal in both. Controls: a run with a denied patch (exit 4) has no `nudge` and still exits 4; a run with an applied patch and then a denied `run_command` has a `nudge` (a denied command did not run) and still exits 4, so the nudge changes nothing about the code.
19. `TestNudgeStreamScrubbed`: a configured command holding an escape sequence and a newline reaches the stream with neither (test 16's twin for the stream). The `Types` entry and `TestEveryEventIsInTypes` are in step 4c (test 22).

    *Revision 2026-12-30 (review 5e S1, step 4e and 4f):* test 19 is **not** built as the text above says, and the old text is kept as it was written. `checkVerifyCommand` rejects control, format and U+2028/U+2029 characters at load, so an escape sequence or a newline cannot reach the nudge through the global file, contrary to the assumption of this section and of section 6. Test 19 is built as the config-layer route plus `jsonfe`'s `TestEveryStringFieldIsScrubbed`: a hostile command is refused at load (the run holds a `notice` that names `verify.test_command`, the nudge line has `command: []` and the stream holds no escape byte), and the stream scrub is proved end to end by a third row, `["go", "a\uFFFDb"]`: U+FFFD is neither a control nor a format character, so the config accepts it, and `textsafe.Scrub` turns it into `·`, so the nudge line's command reads `a·b`. That row fails if the stream skips `Scrub` on `Command`.

20. `TestNoNudgeNoChange`: a run with no patch writes the stream types of `TestRunNoHooksUnchanged` (`run_hooks_e2e_test.go:390`: `session_started`, `text`, `usage`, `session_usage`, `turn_complete`, `session_ended`) and a session file with no `nudge` line; the plain-mode report is the model's last `text` and standard error has no new line (`observer` has no case). There is **no golden file of bytes**: no golden for a `run --json` stream exists under `cmd/kirsch`, `session_started` carries values that change per run, and a golden recorded from the tree after the change would prove nothing (`TestRunNoHooksUnchanged`, `run_hooks_e2e_test.go:369-374`, states this same weakness). The test cites and reuses that exact type-list check, which already fails if a `nudge` line appears in a run with no patch. It pins the shape, not that nothing else moved, and says so in its docblock. Control: the same run with an approved patch has a `nudge` line.
21. `TestShadowRunNoNudge`: a shadow run with approved proposals writes no `nudge` line or event. Control: the same task without `--shadow`, with the approval file, writes one.

## 9. Build split

Each step is reviewed on its own before the next starts, and **each step leaves `npm run check` green on its own**: no step may rely on a later one to satisfy a test, a linter or a doc check. The split below was rebuilt on that rule (review 3, C1); the check that produced it is the next subsection.

- **4a. Agent.** `internal/agent/agent.go` (`VerifyTracker`, `EventNudge`, `Event.Patches`, `Agent.Verify`, the check at the text-only end, the no-op case in `assembly.accept`, docblocks, and the `Turn` comment that lists forwarded events) and `agent_test.go`, tests 1 to 5. **Plus two one-line cases in `internal/app/app.go`**: `case agent.EventNudge: return nil` in `adaptTurnEvent` and `EventNudge` in the no-op list of `cutOffTracker.observe`, because the `exhaustive` linter fails both switches the moment the constant exists. With `Verify` nil nothing changes at run time.
- **4b. Config.** `internal/config` (`Config.Verify`, `VerifyConfig`, `VerifyCommand` and its `UnmarshalTOML`, `checkVerifyCommand`, `noteGlobalVerify`, `WarnVerifyIgnored` and its `String` case; no change to `knownSections`, `mergeProjectFile` or `limits.go`), **and `doc/configuration.md` in the same step**: the heading ``### `[verify]` ``, the table row ``| `verify.test_command` | ``, the one line in "What the project file may set" that `[verify]` is global only, and the one sentence for an older Kirsch. Tests 6 and 7. `TestKeyCoverage_PageDocumentsEveryKey` passes in this step.
- **4c. App, record and stream type.** `internal/event/event.go` (`Nudge`), **`internal/event/event_test.go` (`all` list and the count 31)**, **`internal/jsonfe/jsonfe.go` (the `Types` entry)**, `internal/session` (`eventTypeNudge`, `marshalNudge`, `Store.RecordNudge`), `internal/app` (tracker held by the App, `toolExecutor` calls, always-on outcome holder, emit through the fenced sender, the real body of the `adaptTurnEvent` case, the three resets) and the §7 paragraph and amendment in `plan/spec/kirsch-plan.md` **in the same commit**. Tests 8 to 15 and 22. After this step a headless `kirsch run --json` already writes a `nudge` line (the `Types` entry is what makes `TestEveryEventIsInTypes` pass), and the TUI has no case for the message until 4d. Existing stream and message-list expectations that now hold a nudge are updated here (test 22).
- **4d. TUI card.** `internal/tui` (`NudgeMsg`, the case, the card text) and tests 16 and 17. No test requires the alias entry (the list in `messages_alias_test.go:18-43` stops at the first twenty moved messages), so `NudgeMsg` is added for the case's sake only.
- **4e. `run` tests and observer comment.** `cmd/kirsch/run_observe.go` (a comment that `Nudge` is deliberately not observed) and tests 18 to 21. No production behaviour changes in this step: the stream line has been written since 4c.
- **4f. Docs and plan.** `doc/usage.md` (the "Verify before done" subsection, which also states the `nudge` stream event in one sentence, as `session_started`'s `worktree` object is stated at `doc/usage.md:163-166`; no doc test requires it, so it can wait for 4f), `CHANGELOG.md` (the single `[Unreleased]`), `plan/milestones/milestone-8.md:40` (the amended note and the m8-d11 note), `plan/PROGRESS.md` at merge. No tick in the master checklist; accepted ADR bodies are not touched. `doc/configuration.md` is already done in 4b.

### Coverage and consistency check (review 3, C1)

For each step, the repository-wide tests, linters and doc checks that iterate over the thing the step adds, and where each is satisfied. This was done by searching `internal` and `cmd` (the test files, `.golangci.yml`, `package.json`) at the head of the worktree; **nothing was run**. A search that finds no test is a statement about the search, not a proof that none exists; the build runs `npm run check` at the end of every step, which is the real gate.

| New symbol | Step | Test, linter or check that iterates over it | Satisfied in |
| --- | --- | --- | --- |
| `agent.EventNudge` (an `EventType`) | 4a | `exhaustive` linter (`.golangci.yml:12-22`, `default-signifies-exhaustive`): switches over `EventType` with no `default` are `assembly.accept` (`agent.go:966`), `adaptTurnEvent` (`app.go:4273`) and `cutOffTracker.observe` (`app.go:4405`) | 4a (the two `app.go` cases are in 4a) |
| `Config.Verify` and its tagged key | 4b | `TestKeyCoverage_PageDocumentsEveryKey` (`key_coverage_test.go:54-75`, `:215-225`): needs the heading and the row on `doc/configuration.md`. `reflect.TypeOf(Config{})` is read nowhere else | 4b |
| `[verify]` table | 4b | `knownSections` is read only inside `mergeProjectFile` (it is not read by any test); not changed | none needed |
| `WarnVerifyIgnored` | 4b | `Warning.String` (`config.go:521-544`) is an exhaustive switch over `WarningKind`; the new kind needs its case, which is the existing message-carrying `case` at `:528`. No test lists every `WarningKind` (a search for the last kind, `WarnHookNotTrusted`, finds hook tests only) | 4b (the `String` case is part of 4b, as section 9's 4b entry says) |
| `event.Nudge` | 4c | `TestAllIsComplete` (`event_test.go:112-132`): `all` list and the count 30; `TestEventsArePlain` (field kinds: `[]string` is allowed, tags are snake_case); `TestDocBlocksStartWithTheName` (the docblock starts "Nudge "); `TestEveryEventIsInTypes` (docblock `jsonfe_test.go:825`, function `:829-903`) | 4c (`all`, the count and the `Types` entry are all in 4c) |
| `jsonfe.Types` entry | 4c | `TestEveryStringFieldIsScrubbed` (`:692`) and the nil-slice walk (`:232`) range over `Types`; they cover `Nudge` with no new code | 4c |
| Session line type `nudge` | 4c | No test enumerates the `eventType*` constants; `HoldsNoTurns` and `HoldsOnlyChoices` fall to their `default` (`model_choice.go:106-110`); spec §7 has no coverage test (the only tests that read `kirsch-plan.md` are `highlight_test.go` and a comment in `app_test.go`) | 4c (the spec paragraph is in 4c by the amendment rule) |
| Emit in `RunTurn` | 4c | `TestTurnPathsUseOnlyFencedSenders` (`session_fence_test.go:862`) | 4c |
| A message the TUI has no case for | 4c to 4d | `NudgeMsg` is in no alias list | 4d |
| Nudge in the stream of a headless run | 4c | Existing `cmd/kirsch` and `internal/app` expectations that apply a patch and end with text | 4c (test 22) |
| Slash commands | none added | `slash_coverage_test.go` unaffected | none needed |
| Doc pages for events and notices | 4f | A search of the tests that read `doc/usage.md` (`header_test.go`, `highlight_test.go`, `slash_coverage_test.go`) finds none that needs an event or a notice documented | 4f |

The two corrections to the earlier split that this table made: the `Types` entry and the `event_test.go` edits moved from 4e to 4c, and `doc/configuration.md` moved from 4f to 4b. A third, found by the same search, is that 4a must touch two `app.go` switches, which the earlier split said it did not.

Lane note: lane A's m8-d6 and m8-d5 already touched `app.go`, `checkpoint.go` and `cmd/kirsch`; step 4c edits `app.go` in five small places and expects only line-level conflicts.

## 10. Open questions, restrictive defaults

**The reading of "restrictive" used throughout** (the orchestrator's choice for this feature, stated once so the operator can overturn any default in this one place). The operator's instruction is that each open question takes the restrictive choice. For this feature that has two parts:

1. **A reminder is never suppressed on the strength of a check that did not finish.** A command the user or the turn cancelled, a command that timed out and a process killed by a signal do not clear the pending state; neither does a command that was refused or never started. Only a command that ran to an exit, zero or not, does (section 1.3).
2. **Everywhere else the feature does less**: no auto-run, no project-level value, no detection of a test command, one nudge per stretch of patches, no standard-error line in plain `run`, a reset (not a rebuild) on resume and after `/undo`, and no count of a patch that failed.

The table lists, for each question, the default this reading gives and the other way. The operator overturns a default by naming its row. Where the two parts pull apart there is no such case in this note: a reset on resume or `/undo` is a "does less" default and no check was left unfinished by it.

| ID | Question | Default taken | Other way |
| --- | --- | --- | --- |
| Q1 | Nudge at every text-only end while unverified, or once per stretch? | Once per stretch: a new applied patch re-arms it. | Every text-only end until a command runs, which repeats at each answer. |
| Q2 | Where does "the project test command" come from? | A global `[verify] test_command` argv list; none by default; a project file's value is ignored with a warning; nothing is detected from the repository. With none the card still shows, without a command. | A project value honoured only when the project is trusted (as `policy.allow`); or detection from file existence (`go.mod`, `package.json`, `Makefile`), where `scripts.test` text is untrusted. |
| Q3 | What does "offering" do in the TUI? | Text only: the card names the command; the user asks for it. | A key on the card puts the command in the composer for the user to send; or starts it through the normal approval path, which needs a new user-initiated command path. |
| Q4 | What counts as "a command since"? | A `run_command` whose process **ran to an exit** (`ExitCode >= 0`): a clean exit or a non-zero exit. A command cancelled by the user or the turn, one that timed out and one ended by a signal (a crash such as SIGSEGV or SIGABRT, or an out-of-memory kill) do **not** count, so the reminder stays. | Only a clean exit (a failing test run still nudges); or a cancel and a timeout also count as "ran", as the first draft of this note had it; or any attempt, refused ones included. |
| Q5 | A resumed session: is "patched, no command since" rebuilt? | Reset: no nudge until a patch is applied in this process. The log records applied patches (`applied` checkpoint lines) but not whether a command ran (`tool.completed` has no tool name; `hook_ran` exists only with hooks). | Rebuild by pairing call ids with assistant lines, guessing "ran" from `ok`. |
| Q6 | After `/undo`? | Reset when the undo succeeded: nothing pending. An undo that refused, or failed part way, leaves the state as it was. | Subtract one when the undone patch followed the last command. |
| Q7 | A progress line on standard error for the nudge in plain `kirsch run`? | None: an event only, as the row says. | `kirsch: nudge: N patches applied, no command since`. |
| Q8 | Does a patch that failed after approval (files possibly half changed) count? | No: only `res.OK`. | Count it, since the tree may have changed. |
| Q9 | Nudge when the final message was cut off or held only thinking? | No. | Yes for the cut-off message. |

## 11. What is not in this deliverable

- No `/verify` or other command, no key on the card, no composer write, no auto-run.
- No new tool, no model-visible change, no system prompt text.
- No detection of a project's test command and no project-level key.
- No change to exit codes, `session_ended`, approvals, grants or policy.
- No `doc/headless.md` (m8-d11).

## Revision 2026-12-30 (review 3)

Where each finding of review 3 was answered. Every citation was re-read at the head of the worktree before it was relied on.

| Finding | Answered in | What changed |
| --- | --- | --- |
| C1 (two steps leave the suite failing) | Section 9 (split and the coverage table), section 3.3, section 8 test 22 | `doc/configuration.md` moved into 4b; the `jsonfe.Types` entry, the `event_test.go` `all` entry and the count 30 to 31 moved into 4c. The class check found a third case: the `exhaustive` linter fails `adaptTurnEvent` and `cutOffTracker.observe` as soon as `EventNudge` exists, so 4a now carries two one-line `app.go` cases (and the no-op case in `assembly.accept`). The check is stated in section 9, with what was searched and the caveat that nothing was run. |
| W1 (config mechanism) | Section 0 (config bullet), section 2 (four bullets), section 3.3 (Config row), section 8 tests 6 and 7, section 9 (4b) | `knownSections` is a local of `mergeProjectFile` and is not changed. The global path needs `Config.Verify`. A wrong type is made non-fatal by a custom `UnmarshalTOML` on `VerifyCommand` (named; not a decode through `any`), with `noteGlobalVerify` and a new `WarnVerifyIgnored`. `limits.go` is out of the design. The older-Kirsch behaviour (`WarnUnknownKey`, non-fatal) is stated. A project `[verify]` gets two `WarnProjectIgnored` warnings (`verify` and `verify.test_command`), asserted in test 7. |
| W2 (session line guarantee) | Section 4 (opening paragraph and the writer bullet), section 3.3 (Emit row), section 8 test 13 | The queued form was chosen, with the reasons: `RecordHookRan` and `postLine` queue; the spec says the other `Record*` methods neither flush nor return an error; the code shows no reason to flush. The guarantee is "before the `turn.completed` line in the file" and test 13 is restated to match. The analogy to `patch_proposed` is removed. |
| W3 (cancelled and timed-out commands) | Section 0 (the `run_command` bullet), section 1.3, section 8 tests 9 and the table row, section 5 (policy file), section 10 Q4 | Cancel and timeout do not clear the state. The mechanism is the filled outcome itself: `ExitCode >= 0`, since `run_command.go:305-308` forces -1 for both (and for a signal). No new field and no second condition on the error kind. Test 9 has the rows and an equivalence pin. |
| W4 (reading of "restrictive") | Section 10, the paragraph before the table; Q4, Q5, Q6 | Stated once, as the orchestrator's choice, overturnable by the operator per row: never suppress a reminder on an unfinished check; otherwise do less. |
| S1 (resume reasoning) | Section 1.6 (resume paragraph), Q5 | Checkpoint `applied` lines do record patches; what is missing is whether a command ran. The conclusion (reset) stands. |
| S2 (card wording and argv) | Section 3.1, section 8 test 17 | The card no longer speaks as the model: `N patches applied; no command has run since the last patch. Test command: ...`. The argv rule is stated (a space, tab, quote, backslash or empty element is shown with `strconv.Quote`) and pinned by test 17. |
| S3 (`nudge` in `doc/usage.md`) | Section 7, section 9 (4f) | One sentence for the stream event, after `doc/usage.md:163-166`. No doc test requires it, so it stays in 4f. |
| S4 (partial undo failure) | Section 1.6 (the `/undo` row), section 3.3, section 8 test 12, Q6 | `Reset()` only when `Refusal` is empty; a restore that failed part way keeps the pending state. |
| S5 (test 18 control) | Section 8 test 18 | Added: an applied patch, then a denied `run_command`, gives a nudge and still exits 4. |

## Revision 2 (review 3-f)

Where each finding of review 3-f was answered. Citations were re-read at the head of the worktree (6a4bdde).

| Finding | Answered in | What changed |
| --- | --- | --- |
| W-a (test 20 golden) | Section 8 test 20 | No golden file of bytes exists and none could be made honestly. Test 20 now cites and reuses the exact type-list check of `TestRunNoHooksUnchanged` (`run_hooks_e2e_test.go:390`), which already fails if a `nudge` line appears, states that it pins the shape and not that nothing else moved, and adds a control. |
| S-a ("agree by construction") | Section 0 (`run_command` bullet), section 1.3 (last "How" bullet), section 8 test 9 | The wording now names the window between `run_command.go:306` and the re-reads at `:319` and `:331`, where a cancel or deadline gives a kind of `cancelled` or `command_timeout` with `ExitCode >= 0`; the process exited by itself, which fits "ran to an exit". "Pins the equivalence from both sides" is gone; test 9 is an outcome pin for the ordinary cases and says the narrow case cannot be timed. |
| S-b (`WarnVerifyIgnored` row) | Section 9 coverage table | The row names `Warning.String` (`config.go:521-544`, exhaustive) and puts its case in 4b, as the 4b entry already said. |
| S-c (older Kirsch warnings) | Section 2 (older-Kirsch bullet), section 7 (`doc/configuration.md` bullet) | Two `WarnUnknownKey` warnings, for `verify` and `verify.test_command` (`md.Undecoded()` lists key groups); the planned sentence names both. |
| S-d (test 18 sequence) | Section 8 test 18, section 3.2 ("When emitted"), section 1.4 | The full type list is given, with `usage` and `session_usage` before `nudge`, and why. |
| S-e (a crash) | Section 10 Q4 | A crash (SIGSEGV, SIGABRT, an out-of-memory kill) is named as a signal that keeps the reminder. |
| S-f (nil `emit`) | Section 1.4 (condition 1 and the paragraph "No `emit`, no check"), section 8 test 1 | The check is skipped when `emit` is nil, so `Take` is not spent with nowhere to deliver; the App always passes `emit`. |
| S-g (`TestEveryEventIsInTypes` citations) | Section 0 (jsonfe bullet), section 8 test 22, section 9 table | Docblock `jsonfe_test.go:825`, function `:829-903`. |
| S-h (`doc/wiki/Configuration.md`) | Section 7 | Not changed by this deliverable (4b or 4f): the wiki page is written for a released version and re-published at release, and has no `[hooks]` either. `[verify]` is a release-prep item for the v0.4.0 wiki update. |
