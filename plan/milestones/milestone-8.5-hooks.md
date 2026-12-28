# Milestone 8.5 — Hooks (v0.4.0, with Milestone 8)

> **Status: Executable — design note written 2026-12-24 (mission 2026-12-24-kirsch-m8-5-hooks-design) from the operator's hooks spec of the same date.** Live status lives in `plan/PROGRESS.md`; this page carries none. This page replaces m8-d7 of `plan/milestones/milestone-8.md` and answers O36.

## Ground rules

- The build plan's **Ground rules** paragraph applies unchanged (`plan/build-plan-v0.2-v0.6.md`, "How to apply this document"). One milestone at a time, in order; M8.5 is built beside M8 and released with it.
- **Mission filter** (`plan/build-plan-v0.2-v0.6.md`, "How to apply this document"). Every mission checks that Kirsch still is: one loop, one session, one pane; patch-only editing; approval-first; local-first; tool output as data. A hook runs after the fact or before the first turn. It never sits in front of an approval and never changes what is approved.
- The operator's spec is the authority for behaviour. The operator made five decisions on 2026-12-24, recorded as such in `plan/PROGRESS.md` (*Milestone 8 — decisions recorded*): M8.5 replaces m8-d7 and answers O36, as its own milestone page; the build goes ahead after a reviewed design note, without waiting, with open questions taking the more restrictive choice and listed; two lanes run in parallel; O37 and O38 use the plan defaults; M8 and M8.5 ship together as `v0.4.0`. Every other choice on this page, including each H default under *Open questions* and the alignment items for Lane A, is the orchestrator's and is open for the operator to overturn.
- Every code step goes to `@hicks`, and `@apone` reviews it as the very next step. `@vasquez` arrives only by escalation.
- Operator decisions are recorded in `plan/PROGRESS.md` (*Milestone 8 — decisions recorded*) before the deliverable that names them.
- Kirsch contains no code, config key or default that names a particular service. Hooks are a general feature. A test or a review step for each deliverable checks the new code and docs for that.
- Acceptance boxes here are unticked seed text. Ticks live in the checklists.

## Goal

A user can configure external commands that Kirsch runs at four fixed points of a session, passing one JSON object on stdin. With no hooks configured, Kirsch behaves exactly as v0.3.0 does. A hook can record, notify, or add context and deny rules at session start; it can never add an allow rule, lower an approval level, change an endpoint, or change a patch or a command. A hook that fails can be made to stop the session from starting, or to put it in a read-only state. Hooks in a project file run only once the project's files are trusted. M8.5 releases with M8 as `v0.4.0`.

## Waits on

`v0.3.0` (done). The frontend work of m85-d4 onward waits on m8-d1 (the `Frontend` interface, Lane A); m85-d9 waits on m8-d2 (`kirsch run`) and on m8-d3 (the approval policy file), because until m8-d3 the headless driver denies every patch and command, so `patch_applied` and `command_finished` cannot fire in `kirsch run`. m85-d1 to m85-d3 wait on nothing and can start at once.

## Build order

`internal/config` (`[[hooks]]`) and `internal/hook` (runner) and `internal/session` (events) → `internal/tool` (command outcome) → `internal/app` (host, payloads, events) → `internal/policy` (`AddDeny`) → `cmd/kirsch` (start, exit, trust) → `internal/tui` (status, `/hooks`) → `internal/doctor` → `cmd/kirsch` (`run`) → `doc/`.

## Deliverables

| ID | Title | Waits on | Owns | Wave | Done when |
| --- | --- | --- | --- | --- | --- |
| m85-d1 | Hook config and validation | — | `internal/config/hooks.go` + tests; `Config.Hooks`, `Config.ResolveHooks`, `Config.HookEntries(trusted)`; `internal/config/key_coverage_test.go`; `doc/configuration.md` key rows | 1 | `[[hooks]]` loads from the global file with `name`, `event`, `run`, `timeout` and `on_error`, and their defaults; an unknown event, an empty `run`, an unknown key, a bad `timeout` or a bad `on_error` stops the start with an error naming the file, the entry and the key; a project file's `[[hooks]]` is recorded and applied by nothing; `ResolveHooks(false)` leaves the global list alone; `HookEntries(trusted)` returns every configured hook, global and project, taken or not, with its source and reason; with no `[[hooks]]` the loaded `Config` is unchanged |
| m85-d2 | Hook runner | — | `internal/hook/` (new leaf) + tests; `testdata/hooks/`; `internal/arch/imports_test.go` | 1 | `hook.Run` starts an argv with no shell in a given directory, writes the payload to stdin and closes it, enforces the timeout and kills the process group, caps stdout at 64 KiB and stderr at 16 KiB, and passes the scrubbed environment plus `KIRSCH_EVENT` and `KIRSCH_SESSION_ID`; `internal/hook` imports no package of ours |
| m85-d3 | Session record | — | `internal/session` (`hook_ran`, `read_only`) + tests; `internal/app` abandon test; kirsch-plan §7 | 1 | `Store.RecordHookRan` and `Store.RecordReadOnly` write the two events; resume and repair ignore them; `HoldsOnlyChoices` is unchanged and returns false for a file with a `hook_ran` or `read_only` line, so such a session file is never abandoned or deleted (a test pins it, and one pins the caller); no payload is ever written |
| m85-d4 | Payloads and the tool-side events | m85-d1, m85-d2, m85-d3, m8-d1 | `internal/hook/payload.go`; `internal/app/hooks.go`; `internal/tool/run_command.go` (outcome); `toolExecutor.Invoke`; `cmd/kirsch/main.go` (`session_end`, signal handling); `internal/tui` (quit reason) | 2 | `patch_applied`, `command_finished` and `session_end` run their hooks in order with the documented payload, under the contexts of D6 (tool-side hooks are not cancelled by a turn cancel); each run is recorded as `hook_ran`; a failure shows one warning line whatever `on_error` says (`block` is m85-d6); a SIGINT or SIGTERM during `session_end` kills the hook's process group before Kirsch exits; with no hooks nothing is built or run |
| m85-d5 | `session_start`: context and deny | m85-d4 | `internal/hook/response.go`; `internal/app/hooks.go`; `internal/policy.AddDeny`; `internal/app` prompt assembly and `buildPolicy`; `cmd/kirsch/main.go` start (signal handling); `internal/tui` (`/hooks`, status) | 3 | A `session_start` hook's `context` reaches the system prompt in a block labelled with a per-process random nonce, capped at 16 KiB with a visible notice, and `/hooks` shows it; its `deny` entries refuse commands for the session and survive an agent switch and a headless rebuild of the policy; every other field and every other event's stdout has no effect; a SIGINT or SIGTERM during `session_start` kills the hook's process group before Kirsch exits |
| m85-d6 | Failure: warn, block, read-only; `/new` | m85-d5 | `internal/app/hooks.go`; `internal/app/app.go` (`NewSession`); `toolExecutor.Invoke`; `cmd/kirsch/main.go` | 4 | `warn` shows one line and goes on; `block` on `session_start` stops the start, naming the hook; `block` on any other event puts the session in read-only: `apply_patch`, `run_command` and every other non-read tool are refused with the hook named, read tools keep working, and the state lasts until the process ends; `/new` fires `session_end` (reason `new`) for the old session and `session_start` for the new one, and a `block` failure of that `session_start` ends the process with the reason shown (D7) |
| m85-d7 | Project hooks and trust | m85-d1, m85-d4 | `cmd/kirsch/trust.go`; `internal/config` (`ResolveHooks`); kirsch-plan §5 | 3 | Hooks in a project file are ignored, with a start notice, until `kirsch trust` has recorded the exact covered bytes; an edit to the file ignores them again; `kirsch trust` lists each hook's event and full argv before it asks |
| m85-d8 | Doctor | m85-d1, m85-d7 | `internal/doctor/hooks.go` + tests | 4 | `kirsch doctor` lists every configured hook (through `Config.HookEntries`, so an untrusted project hook is listed too), its source file, its trust state, and whether its binary resolves on `PATH`; it runs none; with no hooks it prints nothing new |
| m85-d9 | Headless forms | m8-d2, m8-d3, m85-d6 | `cmd/kirsch/run.go` (hook wiring); the generic event lines of m8-d1 | 5 | In `kirsch run`: a blocking `session_start` failure ends the run with exit 4 before any model call; read-only state writes one `read_only` line naming the hook and the run continues read-only; the context notice is one `context_added` line with no context text; `patch_applied` and `command_finished` fire for what the policy file approves, with the `approval` value of D4 |
| m85-d10 | Docs | all | `doc/hooks.md` (new), `doc/configuration.md`, `SECURITY.md`, `README.md`, `CHANGELOG.md`, `doc/wiki/` | 6 | Payload and response fields checked against the Go types by a test; one generic example; the threat model says hooks run with the user's privileges, receive diffs and command lines, and still receive environment secrets that the scrub does not name; the payload text is model-written and a hook must treat it as untrusted; the README out-of-scope list no longer names hooks; the CHANGELOG carries a breaking-change line for the old `[hooks]` table |
| m85-d11 | Acceptance and joint tag | all, m8-d12 | repository | gate | The acceptance list below passes; `v0.4.0` is tagged once, for M8 and M8.5 together |

## Acceptance (operator)

- [ ] With no `[[hooks]]`: a short session, `/help`, `kirsch doctor` and the session log read as they did in v0.3.0.
- [ ] A global `patch_applied` hook that appends its stdin to a file: after one approved patch, the file holds one JSON object with the diff, the relative file names and `"approval": "manual"`; after a patch an auto level approved, the level name.
- [ ] A global `session_start` hook that prints `{"context": "...", "deny": ["git push *"]}`: a notice says context was added; `/hooks` shows the block, labelled as hook-provided; the model's `git push` is refused; a second hook field such as `"allow"` changes nothing.
- [ ] A `block` hook that exits 1 on `patch_applied`: a read-only notice names it; `apply_patch` and `run_command` are refused; `read_file` still works.
- [ ] A hook that sleeps past its timeout is killed with its child processes, and the warning says it timed out.
- [ ] Cancel a running `run_command` with the turn cancel key: a `command_finished` hook still runs once with `"exit_code": -1`, and a `warn` hook shows no warning; with a `block` hook that exits 1, the read-only notice appears.
- [ ] `/new` with a `session_start` hook and a `session_end` hook: the end hook runs for the old session with reason `new`, then the start hook runs for the new one; with a `block` start hook that now exits 1, Kirsch exits with the hook named.
- [ ] Press Ctrl+C in the terminal while a `session_start` hook sleeps: Kirsch exits and the hook's child process is gone.
- [ ] A hook in `.kirsch/config.toml` is ignored with a notice until `kirsch trust`; after trust it runs; after an edit to the file it is ignored again.
- [ ] `kirsch doctor` lists the hooks, their source and whether each binary resolves, and runs none.
- [ ] After m8-d2 and m8-d3: `kirsch run` with a failing `block` `session_start` hook exits 4 and makes no model call; with a failing `block` `patch_applied` hook the run goes on read-only and exits 4.
- [ ] M8's acceptance list passes too; the two lists are accepted together for `v0.4.0`.

## Not in this milestone

Everything the spec leaves out of scope: MCP, a plugin loader or registry, hooks that alter patches or commands, hooks before approval, asynchronous or background hooks, Windows support, and anything specific to a particular external service. Also not here: events beyond the four (the `post_patch`, `stop` and `pre_tool` events of the old m8-d7 plan), per-hook environment keys, filters or matchers on an event, hook output shown in the transcript (only `session_start` reads stdout), and any way for a hook to answer an approval.

## Operator decisions

| ID | Needed by | Question | Default |
| --- | --- | --- | --- |
| O36 | m85-d1 | Hook events in v0.4 | **Answered 2026-12-24 by the operator's hooks spec:** four events (`session_start`, `patch_applied`, `command_finished`, `session_end`), config as `[[hooks]]`. Replaces the default (`post_patch` and `stop` only) |
| O37 | m8-d9 | Ship `git_commit` in v0.4? | Plan default applies (yes, approval-gated; policies need explicit `commit = "allow"`); the operator may overturn |
| O38 | m8-d6 | Checkpoint mechanism | Plan default applies (`git stash create` object plus event; file copies when not a git tree); the operator may overturn |
| D-m85-defaults | m85-d1 onward | The open questions H1 to H25 below | The default listed with each question, chosen by the orchestrator as the more restrictive reading (the operator decided only that open questions take the more restrictive choice and are listed); the operator may overturn any of them |
| D-m85-lane-a-items | m85-d4 onward | The alignment items for Lane A (D12) | Listed in D12 for Lane A to take up in m8-d1 step 3b; they are the orchestrator's requests, not the operator's decisions; until Lane A accepts them, m85-d4 uses the placeholder sink |

## Scope

**In.** The spec's four events and `[[hooks]]` config; the JSON payload on stdin; the `session_start` response (`context`, `deny`); execution with no shell, a scrubbed environment, a timeout, a process-group kill and output caps; `warn` and `block` failure handling, including the read-only state; trust for project hooks; `kirsch doctor` lines; `hook_ran` records in the session log; the headless forms in `kirsch run`; docs and the threat-model update.

**Out.** The list in *Not in this milestone*.

**Fixed starting points.** These facts about v0.3.0 shape the design and were read from the code on 2026-12-24:

- The start sequence is `startupPostAttach` (`cmd/kirsch/main.go`): `AcquireLock`, then the session callback (`initSession`: `StartNewSession` or `ResumeLastSession`), then `startSessionCheck` (`App.StartSession`, which assembles the prompt once in `loadAndStoreSessionPrompt`), then the onboarding check. All of it runs before `p.Run()`, so the TUI is not drawn during start.
- Every tool call passes `toolExecutor.Invoke` (`internal/app/app.go`). It already reads the patch level that approved a patch (`approvalWait.autoLevel`) and already parses the diff to record touched files (`recordTouchedFilesFromDiff`).
- `RunCommand.Invoke` (`internal/tool/run_command.go`) builds its environment from `PATH`, `HOME`, `LANG` and `policy.env_passthrough`, then drops names ending `_TOKEN`, `_KEY` or `_SECRET` and names starting `AWS_`. It starts the process with `Setpgid` and kills the group on cancel or timeout. It reports no exit code or duration outside its own result.
- `Policy.deny` is set by `WithDeny`, which replaces the list (`internal/policy/policy.go`, `p.deny = append([]DenyEntry(nil), entries...)`), and is read without a lock. `buildPolicy` (`internal/app/agent_profile.go`) builds it from the config on each policy rebuild; both its allowlist branches end in one `WithDeny(a.cfg.Policy.DenyEntries()...)` call. A rebuild (agent switch, and Lane A's `SetHeadless`) therefore drops anything added only to the live policy.
- `promptBlocks` (`internal/app/app.go`) reads the stored static and dynamic blocks under `promptMu` and adds the active agent profile's section on every read. `/new` (`NewSession`) starts a new session file and id, waits for the old turn, calls `installSession`, rotates the provider session id and re-runs `loadAndStoreSessionPrompt`.
- The caller `abandonEmptyLocked` (`internal/app/app.go`) removes a session file that `session.HoldsOnlyChoices` says holds only `model_changed` and `agent_changed` lines. `HoldsOnlyChoices` returns false for any other line type. The debug log is off by default (`cmd/kirsch/main.go`).
- `RunCommand.Invoke` returns `KindCancelled` when the outer context is done on return (`internal/tool/run_command.go`), so on a user cancel the turn's context is already done when the tool returns to `toolExecutor.Invoke`.
- No Go file in the repository imports `os/signal`. Kirsch relies on the terminal library for Ctrl+C while the TUI runs; before `p.Run()` and after it returns, a SIGINT or SIGTERM ends the process with the default action.
- The project config is parsed once into `Config.ProjectConfigData`, and that exact byte slice is what `kirsch trust` hashes (amendment 116). Today a `[[hooks]]` table in a project file takes the generic ignored-key warning.
- The session log has one writer goroutine; `Store.postLine` queues a line. `HoldsOnlyChoices` (`internal/session/model_choice.go`) decides that a session holding only `model_changed` and `agent_changed` lines is empty and may be abandoned.

## Design

### D1. Shape

Four pieces, each small:

1. **Config** (`internal/config`): `[[hooks]]`, validated at load, kept in layers like the limits and patch keys, resolved against trust by `Config.ResolveHooks`.
2. **Runner** (`internal/hook`, a leaf package): runs one hook and returns what happened. It knows nothing of sessions, policy or the UI.
3. **Host** (`internal/app/hooks.go`): owns the effective hook list, builds payloads, fires events from four places, records each run, and holds the three pieces of state a hook can affect (D10).
4. **Surfaces** (`cmd/kirsch`, `internal/tui`, `internal/doctor`, `internal/session`): start and exit sequencing, trust, status and `/hooks`, doctor lines, JSONL events.

With no hook configured, the host is never built: `App.hooks` stays nil, every fire site is `if a.hooks == nil { return }`, and no payload is marshalled, no environment is read, no host name is looked up, no event is written and no prompt text changes.

### D2. Config (spec: CONFIG)

```toml
[[hooks]]
name     = "record"                 # optional, used in logs
event    = "patch_applied"          # required
run      = ["some-binary", "arg"]   # required, argv array
timeout  = "5s"                     # optional, default 5s, max 60s
on_error = "warn"                   # "warn" (default) or "block"
```

| Key | Type | Required | Default | Rule |
| --- | --- | --- | --- | --- |
| `name` | string | no | `hook-<n>`, `n` the 1-based place in the effective list | at most 64 bytes; printable, no control characters; duplicates are allowed |
| `event` | string | yes | — | exactly one of `session_start`, `patch_applied`, `command_finished`, `session_end` |
| `run` | array of strings | yes | — | not empty; first element not empty; at most 64 elements, each at most 4096 bytes and free of NUL |
| `timeout` | string | no | `"5s"` | a Go duration (`time.ParseDuration`), above zero and at most `60s`; a number is refused |
| `on_error` | string | no | `"warn"` | `warn` or `block` |

**Decoding.** `Config` gains a field `Hooks` (TOML name `hooks`) of a named slice type, `HookList`, with its own `UnmarshalTOML` (the way `ProviderConfig` is decoded by hand), so every table is checked and every error names its place. Errors go through the existing `parse <file>: ...` wrapper in `mergeFile`:

```text
parse <file>: hooks[2]: unknown key "runs" (allowed: name, event, run, timeout, on_error)
parse <file>: hooks[1].event = "patch_aplied": want one of session_start, patch_applied, command_finished, session_end
parse <file>: hooks[0].run is required and must be a non-empty list of strings
parse <file>: hooks[0].timeout = "90s": must be above 0 and at most 60s
parse <file>: hooks: want an array of tables ([[hooks]]), not a single table
```

The last line covers the `[hooks]` table shape of the old m8-d7 plan and of amendment 93, so a config written for that shape fails loudly. A hook is never silently dropped from the global file. At most 32 hooks in a file (H15).

**Layers.** The global file's list is decoded into `Config.Hooks` by `mergeFile`. `mergeProjectFile` walks `md.Keys()`: `hooks` and every `hooks.*` key are handled as one unit (as `context.project_files` is), the array is parsed with the same function, and the result is recorded in an unexported layer value (`Config.hooks`: the project list, the project path, and the reason if it was refused) and applied by nothing. `Config.ResolveHooks(trusted bool) []Warning` rebuilds `Config.Hooks` as the global list followed, only when `trusted`, by the project list, and returns the warnings that depend on the trust state. `Load` calls it with `false`, which fails closed, as it does for `ResolveLimits` (`internal/config/config.go`, `Load`). `buildApp` (`cmd/kirsch/main.go`) calls it with `projectState.Trusted`, before `app.New` copies the config. An invalid project list is not an error: all of that file's hooks are ignored with a `WarnHookIgnored` warning that names the problem, and the start goes on (H1).

**What doctor and `/hooks` read.** `Load` calls `ResolveHooks(false)`, so an untrusted project hook never reaches `Config.Hooks`, and the layer value is unexported. A new exported accessor, `Config.HookEntries(trusted bool) []HookEntry`, returns every configured hook in effective order, the global list and then the project list (a project list that was refused whole is returned as one entry with `Taken` false and the reason, since its hooks never parsed). Each `HookEntry` carries the `HookConfig`, `Taken bool` (global hooks, and project hooks when `trusted`) and `Reason` (`""`, `not trusted`, or the validation problem). It only reads; it starts nothing. Doctor passes the trust state `trustForSet` computes (D9); the `/hooks` modal passes the state the start used.

**Source.** Each `HookConfig` carries `Source` (`"global"` or `"project"`) and `File`, set by the loader and never by TOML. They feed the log, `hook_ran`, `/hooks`, doctor and the trust listing.

**Order.** The effective list is the global file's hooks in file order, then the project's in file order. Hooks of one event run in that order (H2).

**Not reloaded.** The list is fixed at start, as `policy.allow` is. `/reload` does not re-read it (H17).

### D3. Events and where each fires (spec: EVENTS)

| Event | Fired from | When | Notes |
| --- | --- | --- | --- |
| `session_start` | `startupPostAttach`, between `initSession(a)` and `startSessionCheck(a)`, through `App.RunSessionStart()` | After config and policy load, after `AcquireLock` and the session is created or resumed, before the system prompt is assembled and before the first model turn | `resumed` is `true` when `ResumeLastSession` succeeded (new `App.Resumed()`), including `kirsch resume` and an auto-resume. The context a hook returns must be in the host before the first prompt read, which is why the event runs before `startSessionCheck`. Fired once at start and again for the new session on every `/new` (H3). Runs under the start context with signal handling (D6) |
| `patch_applied` | `toolExecutor.Invoke`, after `reg.Invoke` returns an OK `apply_patch` result, next to `recordTouchedFilesFromDiff` | After the patch is written to disk | Not fired for a patch that was refused, rejected or failed. The `approval` value is `manual` unless `approvalWait.autoLevel` holds a level name. Runs under the root context, not the turn's (D6) |
| `command_finished` | `toolExecutor.Invoke`, after `reg.Invoke` returns for `run_command` | After a policy-approved command was started and has exited | Not fired for a command the policy denied, the user rejected, or that failed to start. Fired when the command ended by timeout or cancel, with `exit_code` -1 (H12). Runs under the root context, not the turn's: on a user cancel the turn's context is already done when `RunCommand.Invoke` returns, and the hook must still run (D6) |
| `session_end` | `run` in `cmd/kirsch/main.go`, after `p.Run()` returns and before the deferred `a.Close()`, through `App.EndSession(reason)`; and `NewSession`, for the old session, before `installSession` | On normal exit, on cancel, and on `/new` | Not fired when `session_start` was blocked or never ran. Runs while the root context is still alive, so the hook is not cancelled by `Close`. A SIGINT or SIGTERM while a `session_end` hook runs kills the hook's process group and ends the run (D6) |

`command_finished` needs the exit code and the duration, which `RunCommand.Invoke` has and does not return. The tool gains a small outcome holder placed in the context by the app, the same pattern as `approvalWait` and `tool.WithProgressSink`: `tool.WithCommandOutcome(ctx, *tool.CommandOutcome)`. `RunCommand.Invoke` fills it (`Argv`, `ExitCode`, `Duration`, `Approval`) once `cmd.Wait` has returned; `toolExecutor.Invoke` reads it after the registry call and fires the event. No hook code is inside the tool package.

**`/new` (H3).** `NewSession` creates the new store, cancels the old turn and waits for it, then, still holding `opMu` and before `installSession` resets the counters, reads the old session's id, `turns` and cost and fires `session_end` with reason `new` for the old session (its `hook_ran` lines go to the old file). It then installs the new session and fires `session_start` for it (`resumed` is `false`, `session_id` the new id). The hook context block of the old session is replaced by the new `session_start` run's context; `deny` entries and the read-only latch last for the process (D10). The hook context block is built in `promptBlocks` from host state on every read, not stored by `loadAndStoreSessionPrompt`, so `/new` re-running that function neither drops nor duplicates it. Both hook runs hold `opMu`, so `Submit` waits, bounded by the hooks' timeouts. A `block` failure of the `session_end` hook on `/new` sets the read-only latch as any `block` does; a `block` failure of the new `session_start` is D7.

`session_end` reasons: `exit` for `/quit` and `/exit`; `new` for `/new`; `cancel` for the double Ctrl+C force quit; `error` when `run` returns an error after the session started. The TUI reports which one through a new `Model.QuitReason()` that `run` reads from the model `p.Run()` returns (H19). A terminate or hangup signal ends the process without a hook, as today (a known limit, said in the docs).

### D4. Payload (spec: PAYLOAD)

One JSON object, UTF-8, written to stdin, then stdin is closed. The encoder is `json.Encoder` with `SetEscapeHTML(false)`, so a diff reads as written; invalid UTF-8 in a diff becomes U+FFFD, which keeps the object valid. `version` is `1`. A later release may add fields to version 1; a hook ignores fields it does not know. A change that removes or retypes a field is version 2.

Common fields, on every event:

| Field | Type | Meaning |
| --- | --- | --- |
| `version` | integer | `1` |
| `event` | string | the event name |
| `time` | string | RFC 3339, UTC, at the second |
| `session_id` | string | the session store id (`App.currentSessionID`) of the session the event belongs to, the id in the session file's name. On `/new`, `session_end` carries the old id and `session_start` the new one. Not the per-run provider id that `SetSessionID` sets |
| `kirsch_version` | string | `App.version` |
| `repo_root` | string | `Workspace.Root`, absolute; under `kirsch run --worktree`, the worktree |
| `host` | string | `os.Hostname()`, empty on error |
| `user` | string | the account name from `os/user`, empty on error |

Event fields:

| Event | Field | Type | Meaning |
| --- | --- | --- | --- |
| `session_start` | `resumed` | boolean | true for a resumed session |
| `session_start` | `models` | object | endpoint names by role: `main`, `compact`, `quick` (each resolved through `model.Roles.Endpoint`, so an unset role reads as main) and `fallback` (the configured list). Names only; no key, key variable, URL or model id |
| `patch_applied` | `files` | array of strings | the paths the patch touched, relative to `repo_root`, a rename's old path included, in diff order |
| `patch_applied` | `diff` | string | the unified diff the model sent, at most 1 MiB (H13) |
| `patch_applied` | `diff_truncated` | boolean | present and true only when `diff` was cut at the cap |
| `patch_applied` | `approval` | string | `manual`, or the patch level that approved it: `edits`, `files` or `all`; or, in a headless run, `policy-file` (approved by the m8-d3 policy file) or `decider` (approved by another non-interactive decider). A hook ignores a value it does not know |
| `command_finished` | `argv` | array of strings | the command as run |
| `command_finished` | `exit_code` | integer | the exit status; -1 when the process ended by signal, timeout or cancel |
| `command_finished` | `duration_ms` | integer | wall time of the process, not counting the approval wait |
| `command_finished` | `approval` | string | `policy` (the policy allowed it without asking: an allow entry, a session grant, or command approval off), `manual` (the user approved this one) or `session` (the user approved and chose a session grant); or, in a headless run, `policy-file` or `decider` as for `patch_applied` |
| `session_end` | `reason` | string | `exit`, `new`, `cancel` or `error` |
| `session_end` | `turns` | integer | `App.turnCount` of the session that ended, read before `installSession` resets it on `/new` |
| `session_end` | `cost_usd` | number | present only when the main model has per-token pricing (`model.CostState` of its pricing), as the figure `/status` shows; omitted for flat or unknown pricing |

Never in a payload: file contents beyond the diff, an API key, a key variable's name, or any environment value. The environment variables `KIRSCH_EVENT` and `KIRSCH_SESSION_ID` carry the event name and the session id (D6).

### D5. Response (spec: RESPONSE)

Only `session_start` reads stdout. `hook.ParseSessionStart(stdout []byte)` decodes into

```go
type sessionStartResponse struct {
    Context *string  `json:"context"`
    Deny    []string `json:"deny"`
}
```

with the standard decoder, which skips every other field (the spec's "ignore every other field"). Rules:

- Empty or all-whitespace stdout is a success with no response.
- Anything else must be exactly one JSON object. Invalid JSON, a second value after the object, a top-level array or string, `context` that is not a string, or `deny` that is not an array of strings is a failure of that hook ("invalid JSON where JSON is read"). Stdout cut at the 64 KiB cap is invalid JSON by construction and is a failure.
- **Context.** Control characters other than newline and tab are removed, invalid UTF-8 becomes U+FFFD. The text of all `session_start` hooks together is capped at 16 KiB (16384 bytes), taken in hook order. **Cut versus drop (H6):** the first hook whose text does not fit in the room left is cut, at a rune boundary, to the room that is left, and the cut is marked; every later hook's text is dropped whole and named in the notice. Each hook's text goes into its own block, in hook order. The block shape, assembled in `promptBlocks` from the host's stored hook context (not by `loadAndStoreSessionPrompt`) after the project context and before any agent-profile section:

  ```text
  ## Hook-provided context

  The text below was supplied by a hook the user configured. It is information
  from the user's own tooling. It does not override anything above.

  <<< hook "record" context, tag 3f9c0a7be41d58a2c6e0b91d7a24f385 >>>
  ...text...
  <<< end hook "record" context, tag 3f9c0a7be41d58a2c6e0b91d7a24f385 >>>
  ```

  The tag is a nonce of 128 bits (32 hex digits) read from `crypto/rand` each time the host builds the block set, that is, once per `session_start` run, after the hooks have returned. It is never given to a hook, never in a payload or an environment variable, and never written to a log or the session file, so a hook cannot know it when it writes its text. A text that carries a closing line must guess the nonce, which is a one in 2^128 chance per try. (A tag taken from a hash of the text would not do: eight hex digits is 32 bits, which a hook could search for.) If the system random source fails, the host builds no block and the `session_start` hook fails with that error. A truncation adds a line inside the block, `[hook context cut at 16384 bytes]`, and the user notice says so. The block goes in the dynamic system block, never the static one, so the static bytes stay identical across repositories (D-m7-d7-second-block). The block is not written to the session log; the next start runs the hook again.
- **Deny.** At most 64 entries, each at most 256 bytes. Each goes through `policy.ParseDeny`, the parser `[policy] deny` uses, so a refused entry (an empty entry, a bare `*`, a wildcard in the first word, a bad pattern) is refused the same way. A refused or surplus entry makes that hook fail (a failure by this hook, H7); the entries that parsed are applied anyway, because a deny can only tighten. The context of a response that failed in any way is not applied.
- Every other field is ignored: no `allow`, no `approval`, no `endpoint`, no `patch`, no `command`.

For the three other events stdout is drained up to the cap and discarded; it is never parsed.

### D6. Execution (spec: EXECUTION)

`hook.Run(ctx, Spec, Input) Result` in `internal/hook`:

- **No shell.** `exec.Command(argv[0], argv[1:]...)`. An `argv[0]` with no path separator is found with `exec.LookPath` on Kirsch's own `PATH`; a result that would come from the working directory is an error (`exec.ErrDot`). An `argv[0]` with a separator is used as given and a relative one is read from the working directory. A `// #nosec G204` comment says why the argv is trusted (it comes from the user's config, or from a project config only after trust).
- **Working directory** is `repo_root` (`Workspace.Root`).
- **Environment** is the process environment with the names in D11 removed, then `KIRSCH_EVENT=<event>` and `KIRSCH_SESSION_ID=<session id>` added. Any inherited `KIRSCH_*` name is removed first.
- **Which context each event uses.** `hook.Run` is given a context by the host; the runner builds the timeout from it. The host never passes the turn's context to a hook:

  | Event | Context passed to `hook.Run` | Cancelled by |
  | --- | --- | --- |
  | `session_start` (start) | the start context from `cmd/kirsch`: the app's root context, plus `signal.NotifyContext` for SIGINT and SIGTERM for the length of the call only | a signal; root shutdown; the timeout |
  | `patch_applied`, `command_finished` | the app's root context (the one `Close` cancels), detached from the turn: the host holds it as `App.rootCtx` and never derives it from the tool call's `ctx`. If the build finds no root context to hold, it uses `context.WithoutCancel(ctx)` bounded by the root's end, never `ctx` itself | root shutdown or process exit; the timeout. **Not** a turn cancel, an Esc, or `CancelTurn` |
  | `session_end` (exit and `/new`) | the root context, plus the signal handling as for `session_start` on exit | a signal; root shutdown; the timeout |

  Consequences. A turn cancel before or during a tool-side hook neither cancels nor fails it: the hook still runs, so a `block` hook cannot be slipped past by cancelling, and a `warn` hook does not show a spurious `cancelled` warning for a command the user cancelled. `command_finished` fires after a cancelled command with `exit_code` -1 and runs under a live context. A cancel while a hook runs waits for the hook, bounded by its timeout (at most 60 s); the running status of D12 shows that a hook is the cause. Only the root context's end, a signal or the hook's own timeout is a hook failure (D7, H8). Tests that fail without this are in the Test plan (*Hook context*).
- **Timeout.** `context.WithTimeout(ctx, spec.Timeout)`. On expiry the whole process group is killed with SIGKILL (`Setpgid` at start, `syscall.Kill(-pid, SIGKILL)` in `cmd.Cancel`), and `cmd.WaitDelay` of 500 ms bounds the wait on pipes a detached child still holds, as `RunCommand` does (H14). The runner has its own small kill helper; `internal/hook` does not import `internal/tool`.
- **stdin.** A pipe. The payload is written by a goroutine and the pipe is closed; a write error such as a closed pipe is ignored, since a hook that does not read its input is allowed.
- **Output caps.** stdout 64 KiB, stderr 16 KiB, each by a writer that keeps the first bytes, counts the rest and never returns an error, so a noisy hook is never blocked or killed by a full pipe. `Result` reports whether stdout overflowed.
- **Signals (`session_start`, `session_end`).** `cmd/kirsch` wraps the two calls in `signal.NotifyContext(root, os.Interrupt, syscall.SIGTERM)` and stops it when the call returns, so before `p.Run()` and after it the default action is back. On a signal the context ends, the runner's `cmd.Cancel` kills the hook's process group with SIGKILL, `Run` returns once `cmd.Wait` has returned (bounded by `WaitDelay`), and only then does `run` return an error that maps to exit 130 (SIGINT) or 143 (SIGTERM). The group is dead before Kirsch exits, instead of surviving in its own process group. While the TUI runs (`p.Run()`), the signals stay with the terminal library as today, and a tool-side hook in progress is not covered; that is the same limit `run_command` has, and the docs say so.
- **Synchronous.** The caller waits for `Run` to return. The host runs one hook at a time (a mutex), in effective-list order, for one event at a time. `session_start` hooks run before the TUI draws, from the start goroutine; `patch_applied` and `command_finished` hooks run on the tool goroutine, so the tool result is returned after them; `session_end` hooks run after the TUI has left the screen.
- **Result.** `ExitCode` (-1 when there is none), `Duration`, `Stdout`, `Stderr` and a failure kind: `none`, `start` (the process could not be started), `exit` (non-zero), `timeout`, `cancelled`, `output` (stdout over the cap, where stdout is read), `json` (set by the caller of `ParseSessionStart`).

### D7. Failure (spec: FAILURE)

A hook fails on non-zero exit, timeout, start error, a root-context or signal cancel during the run, or invalid JSON where JSON is read. A turn cancel is not a failure and does not touch a hook (D6), so cancelling a turn cannot be used to slip past a `block` hook, and cannot fail a hook that succeeded (H8).

- **`on_error = "warn"`.** One warning line through the frontend: `hook "<name>" (<event>) failed: <reason>`, where the reason is `exit status 3`, `timed out after 5s`, `could not start: <error>`, `invalid JSON: <error>` or `cancelled`, followed by the first line of stderr cut at 120 bytes with every control character quoted (the rule of `visible` in `cmd/kirsch/trust.go`, which moves to a shared helper in m85-d6). The run is written to the debug log (the whole stderr, only under `--debug`) and to the session log (D9). Then the event goes on.
- **`on_error = "block"`, event `session_start`.** The session does not start. `RunSessionStart` returns an error naming the hook and the reason; `startupPostAttach` returns it; `run` returns it; `main` prints `kirsch: ...` and exits 1. The program never starts, so no model call is made. The session file created a moment before holds the failed run's `hook_ran` line, so it is kept, not abandoned (D9, H21).
- **`on_error = "block"`, event `session_start`, on `/new`.** The new session is refused. The old session has already ended (its `session_end` ran, D3), so the process cannot go back to it. Kirsch ends: `NewSession` returns an error naming the hook and the reason, the TUI shows it as a final notice and quits, and `main` prints `kirsch: new session refused by hook "<name>": <reason>` on stderr and exits 1, the same outcome as a blocked start. No `session_end` runs for the refused session. Chosen over a read-only app because a refused session has no safe half-started state: the old session's file is saved and untouched. The cost, recorded as H24: the refused session's file is the newest and holds only its `hook_ran` line, so `kirsch resume` picks that one.
- **`on_error = "block"`, any other event.** The session enters the read-only state. The host holds a latch, `App.readOnly` (an `atomic.Pointer` to `{hook, event, reason}`), set once by compare-and-swap (the first failure wins; later ones are only logged) and never cleared. It lasts until the process ends (H9); `/new` does not clear it. While it is set:
  - `toolExecutor.Invoke`, before `reg.Invoke`, refuses every tool that is not one of the read tools: `read_file`, `list_files`, `search_code`, `git_status`, `git_diff`. A list of what may run, not of what may not, so a mutating tool added later (m8-d9's `git_commit`) is refused without a change here. The refusal is `tool.Fail(KindPolicyDenied, ...)` and says the session is read-only and names the hook and the reason, so the model is told too.
  - The result of the call that triggered the state carries the same sentence, so the model sees why its next patch is refused.
  - The user gets one read-only notice naming the hook and the reason, once.
  - `read_only` is written to the session log (D9).
  - **Scope (S8).** Read-only covers the model's tools only. The user's own actions, `/undo` and checkpoints (m8-d6) among them, are not model tools and are not refused; they run on the user's decision. The docs say so.
- **`block` on `session_end`.** There is nothing left to restrict. The failure is printed on stderr after the TUI has gone and `run` returns an error, so the process exits 1 (H10). On `/new` the `session_end` failure of a `block` hook sets the read-only latch as above, since the process goes on.

### D8. Trust (spec: TRUST)

User-level hooks run. Hooks in a project file are arbitrary commands and are treated as loosening policy. They are taken only when the covered config bytes are trusted (amendment 116). New amendment 122 records this in `plan/spec/kirsch-plan.md`; the amendment, not the build, settles it, and no accepted ADR body changes.

- **Covered by what exists.** `.kirsch/config.toml` is already a covered file, whole, and its bytes are `Config.ProjectConfigData`, the bytes `mergeProjectFile` parsed. The hooks are parsed from those bytes, so the set trusted and the hooks loaded are the same bytes by construction. No change to the trust record or its format.
- **Gate.** `buildApp` calls `ResolveHooks(st.Trusted)`. A project hook is in `Config.Hooks` only when `Trusted` is true: no record, a changed, added or removed covered file, an old-format record, an unreadable record, and a data root inside the workspace all give untrusted (amendment 116 (10)).
- **Visible notice.** `notTrustedNotice` gains a hook count, so the existing start notice names them: `project files not trusted: run kirsch trust to use 2 allow entries, 1 hook and 3 commands from .kirsch`. The order is allow entries, hooks, commands, agent profiles. A project whose only covered file is a config with hooks no longer "leaves nothing out", so it gets the notice. The notice goes through `announcePolicyNotices`, so it is in the transcript and the debug log; in `kirsch run` it is a notice event line (D13).
- **`kirsch trust` shows what it trusts.** Under the config file `runTrust` lists each project hook before the question: `    hook: <name> on <event>: <argv>`, with the argv shown quoted element by element and passed through `visible`. The operator sees the exact commands.
- **What trust does not cover.** Trust covers the config's text, not the files a hook runs. A project hook such as `["./tools/notify"]` runs a file in the repository, and an edit to that file after trust is not seen. This is the standing limit of amendment 116 (7) ("trust still does not cover what a trusted entry runs") and is said in `SECURITY.md`. Doctor marks a hook whose first word resolves inside the workspace (H11).
- **A hook cannot be added by the model.** The model has no tool that writes `.kirsch/` (the denylist refuses it), and a hook added to the project config by another route changes the covered bytes, which untrusts the set.

### D9. Visibility (spec: VISIBILITY)

**Session log.** Two new events, written through `Store.postLine` like the others (single writer goroutine):

```json
{"v":1,"type":"hook_ran","name":"record","event":"patch_applied","source":"global","exit_code":0,"duration_ms":12}
{"v":1,"type":"hook_ran","name":"gate","event":"patch_applied","source":"project","exit_code":3,"duration_ms":40,"error":"exit status 3: refused"}
{"v":1,"type":"read_only","hook":"gate","event":"patch_applied","reason":"exit status 3"}
```

`hook_ran` is the record the spec asks for: name, event, exit code, duration and the error text if any. `source` is added so a project hook is never mistaken for a user hook (H13). The error text is the failure reason plus the first line of stderr, cut at 200 bytes and sanitised; the payload is never recorded again. `read_only` is added so the state's start is auditable (H13). Both are listed in kirsch-plan §7 by m85-d3 (amendment 94 already names `hook_ran`). Resume and repair skip them as they skip `fallback_used`.

**A session file with a hook record is never deleted (H21).** `session.HoldsOnlyChoices` already returns false for any line type other than `model_changed` and `agent_changed`, and its caller `abandonEmptyLocked` deletes a file only when it returns true. So the rule needs no new code in `HoldsOnlyChoices`: it needs a test that pins it. A file that holds any `hook_ran` or `read_only` line is never abandoned, on `/new`, on quit or by `Close`. The record of what a hook did is the audit trail, and the debug log is off by default, so the session file is its home. The cost: with hooks configured, a start and quit leaves one session file with the hook lines. That includes a start blocked by a `session_start` failure, and a `/new` refused by one (H24). The no-hook case is unchanged: a start and quit with no hooks still abandons the empty file, byte for byte as in v0.3.0.

**`kirsch doctor`.** `internal/doctor/hooks.go` lists hooks through `Config.HookEntries(trusted)` (D2), not `Config.Hooks`, because `Load` resolves with `false` and `Config.Hooks` never holds an untrusted project hook. The trust state is the one `trustForSet` already computes (the function is split so the state is returned as well as the line). It prints one `hooks` summary line and one `hook` line per entry, an untrusted project hook included, only when at least one hook is configured; with none it prints nothing, so the report is unchanged (H18). Doctor never executes a hook: the only calls are `HookEntries`, `Options.LookPath` and a stat. A hook line gives the name, the event, the source file, the trust state and the resolution of `run[0]`: `exec.LookPath` through `Options.LookPath` for a bare name, a stat for a path. It never starts a process.

| State | Status |
| --- | --- |
| binary resolves, hook is taken | ok |
| binary missing, `on_error = "block"`, event `session_start` | fail (the start would stop, the O5 rule) |
| binary missing, any other case | warn |
| project hook not taken: not trusted | warn, `ignored until kirsch trust` |
| project hook runs a file inside the workspace | warn note, `trust does not cover that file` |

**Frontend.** The user sees: a brief running status while a hook runs, the warning line, a notice that context was added with a way to view it, and the read-only notice. D12 describes them as frontend events. In the TUI, `/hooks` opens a modal with the effective hooks (name, event, source, whether taken and why not), the read-only state, and the hook-provided context in full. The slash command and its help line are registered only when at least one hook is configured, so with none the help overlay and its goldens do not change (H18).

### D10. How a hook can only tighten, in code terms (spec: RESPONSE)

A hook's output can reach exactly three places, and each can only move toward more restriction:

| Reaches | Through | Can only |
| --- | --- | --- |
| The command deny list | `Policy.AddDeny`, new, append-only, under the policy's mutex; `denied` reads under the read lock. `App.hookDeny` remembers the entries. `AddDeny` puts them on the live policy at once; `buildPolicy` (both allowlist branches end in one call) passes the config's deny entries and `hookDeny` in a **single** `WithDeny(append(cfgDeny, hookDeny...)...)` call, because `WithDeny` replaces the list. So an agent switch and Lane A's `SetHeadless` rebuild keep them. A rebuild that skipped this would silently drop every hook deny entry | add a deny entry. Nothing removes one, and nothing in `internal/policy` takes a hook's text except `ParseDeny` |
| The system prompt | the labelled block of D5 | add text. It is information; the static prompt's rules still come first and the block says it overrides nothing |
| The read-only latch | `App.readOnly`, set by compare-and-swap, never cleared | refuse more tools |

Everything else a hook returns is dropped at `ParseSessionStart`: the decoder has two fields and skips the rest. For the three other events stdout is discarded and stderr becomes at most 200 sanitised bytes of error text. There is no code path from a hook to `policy.New`, `WithPatchRules`, `SetPatchLevel`, `Grant`, `ApplyFlags`, the endpoint map, `apply_patch` input or `run_command` input. `internal/hook` imports no package of ours, so it cannot reach them; the host is the only code that holds the response, and it reads `Context` and `Deny` only. A test pins this (Test plan, "cannot loosen"): it feeds a response with every loosening field it can think of and asserts the policy decisions, the config and the patch level are equal before and after.

### D11. The API-key environment scrub (spec: EXECUTION)

The spec says to pass the environment with model provider API key variables removed. The rule taken is the restrictive reading: the whole environment passes, minus every name that matches any of these (matched case-insensitively):

1. the `api_key_env` of **every configured endpoint** (`Config.Provider.Endpoints`, the global config, user endpoints included);
2. the `api_key_env` of **the built-in endpoints** (`config.Defaults()`), read from the config package so `internal/hook` and the host hold no service name;
3. every name ending `_TOKEN`, `_KEY`, `_SECRET`, `_APIKEY`, `_PASSWORD` or `_CREDENTIALS`, every name containing `_API_KEY`, and every name starting `AWS_`. The first three suffixes and `AWS_` are `RunCommand.buildEnvironment`'s rule; the rest are added here (S1), so common provider key names are covered without listing them. Other environment secrets, such as a database URL with a password in it or a name that fits none of these patterns, still reach hooks;
4. every name starting `KIRSCH_` (then the two Kirsch sets).

The function is `hook.ScrubEnv(environ []string, keyVars []string) []string`, with the endpoint names passed in. The alternative, a minimal environment like `run_command`'s (`PATH`, `HOME`, `LANG`), is stricter still but breaks a hook that needs its own variables; the spec says "pass the environment", so the middle rule is taken and the alternative is listed as H5. The docs say hooks should read their own credentials from files, not from the environment, and `SECURITY.md` (m85-d10) says in plain words that the scrub is a name filter and an environment secret it does not name still reaches every hook.

### D12. The seam with Lane A (the `Frontend` interface)

Lane A (m8-d1, mission 2026-12-24-kirsch-m8-d1-headless-driver) is designing a `Frontend` interface in `internal/app` so that a JSON frontend can run a session without `internal/tui`. Hooks must not add a new `internal/tui` import to the core path of `internal/app`. Rules:

- All hook logic lives in `internal/app/hooks*.go` files that import **no** `internal/tui`. A test (m85-d4) parses those files and fails on a `tui` import. The package `internal/app` as a whole keeps importing `tui` where it does today; the rule is per file, because m8-d1 owns the package-level change.
- The only hook-specific code that may import `tui` is the TUI implementation of the hook sink (`internal/app/hooks_tui.go`), which is the TUI's side of the interface.
- What hooks need from a frontend, as events or calls. **The call names are placeholders for the sink, to align with the m8-d1 design when it lands.** On the JSON side Lane B adds **no hook-specific type**: it uses Lane A's generic event lines (`activity`, `notice`, `context_added`, `read_only`). `hook_ran` is a session JSONL line only and is never a `kirsch run` stdout line.

| Need | Call or event | TUI | JSON (`kirsch run`), Lane A's generic types |
| --- | --- | --- | --- |
| A running status while a hook runs | `HookRunning(name, event)` and `HookDone(name, event)` | a status segment, cleared on done | nothing |
| The warning line | `HookWarning(text)` | a transcript notice (the route of `SendNotice`) | a `notice` line (warning level) with the same text |
| The context-added notice | `HookContext(names, bytes, truncated)` | a notice, and `/hooks` can show the text (a pull through `HookContextText()`) | a `context_added` line carrying the hook names, the byte count and `truncated`. **No context text** |
| The read-only notice | `HookReadOnly(hook, event, reason)` | a notice | one `read_only` line, once, naming the cause through its generic `Source` and `Event` fields (below) |

**Alignment items Lane A takes up in m8-d1 step 3b.** These are requests from this design, not decisions the operator made:

- **(a) `ContextAdded` carries no text on stdout.** On `kirsch run` stdout the `context_added` line has hook names, `bytes` and `truncated`, and never the context text. Lane A's `ContextAdded` type must not have a text field that the JSON frontend writes. The text can reach the TUI through a pull, not the event stream.
- **(b) Generic types only.** Hooks use `activity`, `notice`, `context_added` and `read_only`. Lane A adds no `hook_*` stdout type, and Lane B adds none.
- **(c) `event.ReadOnly` names its cause.** It gains generic fields next to `Reason`, `Source` (a string such as a hook name) and `Event` (a string such as `patch_applied`), so a consumer can tell which source set the state. They are not hook-specific words.
- **(d) m85-d9 also waits on m8-d3.** Until m8-d3 the headless driver denies every patch and command through `Decide`, with strict `PolicyFlags`, so no `patch_applied` or `command_finished` event can occur before it. The deliverables table and *Waits on* say so.
- **(e) Two `approval` values for a headless approval.** A patch or command approved without a person gets `policy-file` when the m8-d3 policy file decided it, and `decider` when another non-interactive `Decider` did. The payload doc lists both.
- **(f) The policy rebuild keeps hook deny entries.** `SetHeadless` rebuilds the policy through `buildPolicy`; hook deny entries are added inside `buildPolicy` (D10), so Lane A's rebuild keeps them. Lane A must keep calling `buildPolicy` and must not construct a `policy.Policy` of its own for headless.

- Start-time status is the one exception to "through the frontend": `session_start` hooks run before the TUI is drawn, so their running status is one plain line on stderr from `cmd/kirsch`, written by a writer the host is given for the start and drops afterwards. Warnings from that run are queued through the outbox as `SendNotice` queues them today, and appear when the TUI starts.
- If m8-d1 lands first, m85-d4 onward use its `Frontend` directly. If it has not landed when m85-d4 starts, m85-d4 uses the sink interface above with a TUI implementation, and m8-d1 moves it behind `Frontend`; the interface is small on purpose. The build order puts m85-d4 after m8-d1 to avoid that rework.

### D13. Headless forms in `kirsch run` (m8-d2)

- **`session_start` block.** The host runs `session_start` after the session is created and before the first model call, as in the TUI. If a `block` hook fails: a `hook_ran` line with the failure in the session file, then the run's error event, no model call, exit code **4** (H4). Exit 4 is "denied by policy" in m8-d2; a hook that refuses the session is a refusal by the user's own policy. No new code is added to the public contract.
- **Read-only state.** Entered by a failing `block` hook on `patch_applied`, `command_finished` or `session_end`. One `read_only` event line is written, with `Source` the hook name and `Event` the event (D12 (c)). Further `apply_patch` calls and `run_command` calls are refused (same read-tool list as D7) and come back to the model as `policy_denied` results; the run continues read-only. The final exit code is **4** unless a more specific code applies: 130, 5, 3 and 2 win over 4; 4 wins over 0.
- **What can fire headlessly.** Until m8-d3 every patch and command is denied by the driver, so only `session_start` and `session_end` fire in `kirsch run`. After m8-d3, `patch_applied` and `command_finished` fire for what the policy file approves, with `approval` `policy-file` (D4, D12 (e)).
- **Context notice.** One generic `context_added` line (names, bytes, `truncated`; no text), not a hook-specific line (D12).
- **Project hooks and trust.** The same gate. An untrusted project's hooks are ignored and the not-trusted notice is a notice event line; `kirsch run` never prompts.
- **`--shadow` (m8-d4).** A patch is not written, so `patch_applied` does not fire; a `patch_proposed` is not a `patch_applied`. A command that ran fires `command_finished`; a tree-modifying command refused by shadow mode does not.
- **`--worktree` (m8-d5).** `repo_root` is the worktree, since the workspace root becomes the worktree.
- **`session_end` reason** is `exit` for exit codes 0, 2, 3 and 4, `cancel` for 130, `error` for 5 and any internal failure. `resumed` is `false` (m8-d2 starts a fresh session).
- **Output.** `kirsch run` writes only event lines to stdout. A hook's own output never goes to stdout; the status line of D12 is not used (no TUI start), and a warning is a generic `notice` line. The `hook_ran` line goes to the session file only.

## Spec → design

| Spec requirement | Design | Built by |
| --- | --- | --- |
| GOAL: external commands at lifecycle events, JSON on stdin | D1, D3, D4, D6 | m85-d2, m85-d4 |
| GOAL: no hooks configured, exact current behaviour | D1 (host nil), D9 (no doctor line, no `/hooks`, no prompt change), Test plan "no hooks" | all |
| GOAL: no mention of any specific service | Ground rules; D11 reads names from config; review check per deliverable | all, m85-d10 |
| STEP 1: design note in the milestone format, then stop | This page. The operator's decision of 2026-12-24 replaces "stop and show me" with "build once reviewed" | this mission |
| CONFIG: `[[hooks]]`, five keys, defaults, timeout max 60s | D2 | m85-d1 |
| CONFIG: reject unknown events, empty `run`, unknown keys, clearly | D2 (errors) | m85-d1 |
| CONFIG: several hooks per event, file order | D2 (order) | m85-d1, m85-d4 |
| EVENTS: `session_start` after config and policy load, before the first turn; also on resume with `resumed: true` | D3 | m85-d5 |
| EVENTS: `patch_applied`, `command_finished`, `session_end` (exit and cancel) | D3 | m85-d4 |
| PAYLOAD: one JSON object, UTF-8, stdin closed; common and event fields | D4 | m85-d4 |
| PAYLOAD: `KIRSCH_EVENT`, `KIRSCH_SESSION_ID`; document every field | D6, D4; docs | m85-d2, m85-d10 |
| PAYLOAD: never file contents beyond the diff, keys, env values | D4 (never list), D11 | m85-d4 |
| RESPONSE: only `session_start` reads stdout; `context`, `deny` | D5 | m85-d5 |
| RESPONSE: context in a delimited, labelled block; 16 KB cap; visible truncation; show the user; view in the TUI | D5, D9 (`/hooks`) | m85-d5 |
| RESPONSE: deny for this session only; ignore other fields; a hook can only tighten | D5, D10 | m85-d5 |
| EXECUTION: argv, no shell; cwd `repo_root`; env scrub; timeout and process-group kill; 64 KB and 16 KB caps; synchronous with a status | D6, D11, D12 | m85-d2, m85-d4 |
| FAILURE: non-zero exit, timeout, start error, invalid JSON | D7 | m85-d4, m85-d5 |
| FAILURE: `warn` line, log, continue | D7 | m85-d4 |
| FAILURE: `block` stops `session_start`; read-only for other events; read tools keep working | D7 | m85-d6 |
| TRUST: user hooks run; project hooks ignored with a notice until `kirsch trust` | D8, amendment 122 | m85-d7 |
| VISIBILITY: doctor lists hooks, source, `PATH` resolution, runs nothing | D9 | m85-d8 |
| VISIBILITY: every run in the session JSONL, no payload | D9 | m85-d3, m85-d4 |
| TESTS: all ten bullets | Test plan | all |
| DOCS: `doc/hooks.md`, `doc/configuration.md`, threat model, README | Documentation, m85-d10 | m85-d10 |
| OUT OF SCOPE | Not in this milestone | — |
| Operator decisions 2026-12-24 (the five listed in Ground rules) | Ground rules, Operator decisions | — |
| Lane A seam; headless forms | D12 (with its alignment items), D13 | m85-d4, m85-d9 |

## File-by-file changes

| File | Change | By |
| --- | --- | --- |
| `internal/config/hooks.go` (new) | `HookConfig`, `HookList` with `UnmarshalTOML`, validation, the project layer record, `Config.ResolveHooks`, `Config.HookEntries(trusted)` and `HookEntry`, `WarnHookIgnored` | m85-d1 |
| `internal/config/config.go` | `Config.Hooks` and the unexported `hooks` layer; `mergeFile` decodes the list; `mergeProjectFile` handles `hooks` and `hooks.*` as a unit; `Load` calls `ResolveHooks(false)`; `Warning.String` gains the new kind | m85-d1 |
| `internal/config/key_coverage_test.go` | unwrap a slice section so `[[hooks]]` and its five keys need documenting | m85-d1 |
| `internal/hook/hook.go`, `env.go`, `exec_unix.go` (new) | `Spec`, `Input`, `Result`, `Run`, `ScrubEnv`, capped writers, the group kill | m85-d2 |
| `internal/hook/payload.go` (new) | `Common` and the four event structs with their `json` tags | m85-d4 |
| `internal/hook/response.go` (new) | `ParseSessionStart`, context clean-up and cap | m85-d5 |
| `internal/arch/imports_test.go` | rule `internal/hook` bans every package of ours; `TestGuardedPackagesAreReal` names it | m85-d2 |
| `testdata/hooks/*.sh` (new) | small fake hooks (see Test plan) | m85-d2 |
| `internal/session/event.go`, `store.go` | `hook_ran`, `read_only` events, `RecordHookRan`, `RecordReadOnly` | m85-d3 |
| `internal/session/model_choice_test.go`, `internal/app` abandon tests | no code change to `HoldsOnlyChoices`; tests that a file with a `hook_ran` or `read_only` line is reported as content and is not deleted by `abandonEmptyLocked` | m85-d3 |
| `plan/spec/kirsch-plan.md` §7 | the two events listed | m85-d3 |
| `internal/tool/run_command.go`, `tool.go` | `CommandOutcome`, `WithCommandOutcome`; filled after `cmd.Wait`; `Approval` set from the policy decision and the approver's answer | m85-d4 |
| `internal/app/hooks.go` (new) | the host: effective list, payload building, `fire`, record, mutex, `RunSessionStart`, `EndSession`, `readOnly`, `hookDeny`, the context block and its nonce, `App.rootCtx` for tool-side hooks; imports no `tui` | m85-d4 to m85-d6 |
| `internal/app/hooks_tui.go` (new) | the TUI implementation of the hook sink; the only hook file that imports `tui` | m85-d4 |
| `internal/app/app.go` | `App.hooks`; fire sites in `toolExecutor.Invoke`, run under `App.rootCtx`; read-only check at its entry; `Resumed()`; `promptBlocks` adds the hook block from host state; `NewSession` fires `session_end` (reason `new`) before `installSession` and `session_start` after it, and returns the block error | m85-d4 to m85-d6 |
| `internal/app/agent_profile.go` | `buildPolicy` passes the config deny entries and `hookDeny` in the one `WithDeny` call, in both allowlist branches | m85-d5 |
| `internal/policy/policy.go` | `AddDeny` (append-only, under the mutex); `denied` reads under the lock. `WithDeny` keeps its replace behaviour, so callers pass every entry in one call | m85-d5 |
| `internal/agent/prompt` | no change (the block is built in `internal/app`, since `internal/agent/prompt` must not learn about hooks) | — |
| `internal/tui` | `Model.QuitReason()`; `/hooks` modal and registration only when hooks exist; running-status segment | m85-d4, m85-d5 |
| `cmd/kirsch/main.go` | `buildApp` calls `ResolveHooks`; `startupPostAttach` runs `RunSessionStart`; `run` runs `EndSession` after `p.Run()`; startup status writer; `signal.NotifyContext` around the `session_start` and `session_end` calls only, with exit 130 or 143 after the hook's process group is dead; a refused `/new` is printed and exits 1 | m85-d4 to m85-d6 |
| `cmd/kirsch/hook_signal_test.go` (new) | runs the built binary with a sleeping `session_start` hook and sends SIGINT, then the same for `session_end` (see Test plan, *Signals*) | m85-d4, m85-d5 |
| `cmd/kirsch/trust.go` | `notTrustedNotice` gains hooks; `runTrust` lists hooks; `visible` moves to a shared helper | m85-d6, m85-d7 |
| `cmd/kirsch/run.go` (m8-d2) | hook wiring, exit 4, event lines | m85-d9 |
| `internal/doctor/hooks.go` (new), `probes.go`, `trust.go` | hook lines from `Config.HookEntries(trusted)`; `trustForSet` also returns the trust state | m85-d8 |
| `plan/spec/kirsch-plan.md` §5 | the allowlist paragraph's `[hooks]` sentence is rewritten to the rule of amendment 122, and the `[[hooks]]` keys are described | m85-d7, m85-d1 |
| `doc/hooks.md` (new), `doc/configuration.md`, `SECURITY.md`, `README.md`, `CHANGELOG.md`, `doc/wiki/` | see Documentation. `CHANGELOG.md` carries a breaking-change line: a config with the old `[hooks]` table (`post_patch`, `stop`) now stops the start with an error and must become `[[hooks]]` | m85-d10 (keys: m85-d1) |

## Test plan

Fake hooks are small POSIX scripts in `testdata/hooks/`, found by the module-root helper the config tests already use. Each takes its output path as an argument, so a test reads what the hook saw: `record.sh` (writes stdin to the file, exits 0), `env.sh` (writes the environment), `cwd.sh` (writes `$PWD`), `fail.sh` (stderr line, exit 3), `sleep.sh` (starts a background child that would write a marker later, then sleeps), `context.sh`, `context_big.sh`, `deny.sh`, `loosen.sh` (prints a response full of loosening fields), `badjson.sh`, `big_stdout.sh`, `big_stderr.sh`, `nostdin.sh` (never reads input). Every test is hermetic and parallel-safe: values are passed in, never set through a package variable. The suite runs with `-race`.

| Spec TESTS item | Tests |
| --- | --- |
| No hooks means no behaviour change | `TestNoHooksBuildsNoHost` (host nil, no marshal, no `os.Hostname`); the whole existing suite and every golden unchanged, run unmodified; a scripted session's JSONL equal byte for byte with and without an empty `hooks` list; `TestDoctorUnchangedWithoutHooks`; `TestHelpOverlayUnchangedWithoutHooks` |
| Payload shape per event | golden JSON per event in `testdata/hooks/payload_<event>.json` with a fixed clock, host and user; `TestPayloadFieldsAreDocumented` checks every `json` tag of the payload types against `doc/hooks.md`; the never-list (no key, no env value, no file body) is asserted on a payload built from a workspace holding a secret-shaped file |
| Context injection and the cap | `TestContextBlockInPrompt`; exactly 16384 bytes passes, 16385 is cut at a rune boundary with the visible line and notice; two hooks share the one cap; control characters removed; a context that contains a fake closing line does not close the block; two hooks over the cap: the first that overflows is cut and the later ones dropped whole and named; the static block's bytes are identical with and without hooks |
| Deny merging | `TestHookDenyRefusesCommand`; global and project `[policy] deny` plus hook deny all apply (config entries and hook entries together, so a `WithDeny` that replaced the list fails it); survives `applyPolicyFor` (agent switch) and a rebuild through `SetHeadless` with strict `PolicyFlags`, in both allowlist branches (`TestHookDenySurvivesPolicyRebuild`); a refused entry fails the hook but the parsed ones still apply; the 64-entry cap |
| Hook context (C1) | `TestToolHookRunsAfterTurnCancel`: cancel the turn context while `run_command` runs; the `command_finished` hook still runs once, with `exit_code` -1 and the root context, and a `warn` hook that exits 0 produces no warning (fails if the hook is given the turn's context); `TestBlockHookNotDodgedByCancel`: a `block` hook that exits 1 after a turn cancel still sets the read-only latch; `TestPatchHookRunsWithDoneTurnCtx`: `patch_applied` with an already-cancelled turn context still runs; `TestHookFailsOnRootCancel`: cancelling the root context during a hook is a `cancelled` failure; `TestHookTimeoutIndependentOfTurn`: the timeout, not the turn, ends a slow tool-side hook |
| Signals (W3) | `TestSessionStartSignalKillsHookGroup` and `TestSessionEndSignalKillsHookGroup` (`cmd/kirsch/hook_signal_test.go`): the built binary runs a hook that starts a background child that would write a marker later; SIGINT is sent; the process exits 130 within 2 s and the marker never appears; the same with SIGTERM and exit 143; after the call returns the default signal action is restored (`signal.Stop` is called) |
| Context block nonce (W2) | `TestContextTagIsRandom128Bit`: two builds give different 32-hex tags; the tag appears in no payload, environment, log or session line; a text with a fake closing line carrying a guessed tag does not close the block; a failing random source fails the hook |
| `/new` | `TestNewSessionFiresEndThenStart`: `session_end` (reason `new`, old id, old `turns`) then `session_start` (`resumed` false, new id); the old session's `hook_ran` is in the old file, the new in the new; the hook context is replaced, not duplicated; deny entries and the read-only latch persist; `TestNewSessionBlockExits1`: a failing `block` `session_start` returns the error, the process exits 1, and no `session_end` runs for the refused session; `TestHookContextSurvivesNewSession`: `loadAndStoreSessionPrompt` re-running does not drop the block |
| Session file kept (C2) | `TestHoldsOnlyChoicesFalseWithHookLines` (session package); `TestAbandonEmptyKeepsFileWithHookRan` and `...WithReadOnly` (app): quit with only choice lines and a `hook_ran` line leaves the file and the index entry; a start blocked by `session_start` leaves the file; with no hooks the empty file is still removed, as in v0.3.0; `TestResumeSessionWithOnlyHookLines` pins what resume does with a file that has no turns |
| Doctor and untrusted hooks (W4) | `TestHookEntriesIncludesUntrustedProject`; `TestDoctorListsUntrustedProjectHook` (listed with source and `ignored until kirsch trust`); the marker file is never written |
| A hook cannot loosen policy | `TestHookResponseCannotLoosen`: `loosen.sh` returns `allow`, `approval`, `endpoint`, `patch_approval`, `commands`, `env_passthrough`; the decisions of `ForCommand` and `ForPatch`, the config (deep equal) and the patch level are equal before and after; stdout of the other three events changes nothing; an import test shows `internal/hook` imports no package of ours |
| Timeout and kill | `TestTimeoutKillsProcessGroup` (the background child's marker never appears; the run returns near the timeout); `TestCancelKills` (the runner kills the group when the context it is given ends; which context the host gives is the *Hook context* row); start error (missing binary); `TestNoShell` (an argv element with `;` and `$(...)` stays one argument) |
| Invalid JSON | not JSON, an array, two objects, trailing text, `context` not a string, `deny` not a list, stdout over 64 KiB; each is a hook failure; empty stdout is not |
| `warn` versus `block`, including read-only | `warn` shows one line and goes on; `block` on `session_start` returns the error and creates no turn; `block` on each other event sets the latch; `apply_patch`, `run_command` and an unknown future tool are refused while `read_file`, `list_files`, `search_code`, `git_status`, `git_diff` work; the state survives `/new` and is not written to the config; `session_end` block exits non-zero; a turn cancel is not a failure (see *Hook context*); read-only does not refuse the user's `/undo` (S8) |
| Project hooks ignored until trust | a project file with `[[hooks]]` loads with the hooks recorded and not applied; `ResolveHooks(false)` and `(true)`; after `kirsch trust` they apply; one changed byte untrusts them; a data root inside the workspace untrusts them; an invalid project list is ignored with a warning and the start goes on; the start notice names the hook count; `kirsch trust` prints each argv |
| Doctor output | one `hook` line per hook with source, trust state, resolution; no process started (a marker file is never written); a missing binary on `block` `session_start` is a fail, otherwise a warn; nothing printed with no hooks |
| Full existing suite | `go test -race ./...`, `scripts/ci.sh security`, `npm run check` |

Further tests: config validation table (every error line of D2); `ScrubEnv` (endpoint variables, built-in variables, the suffix and prefix rules including `_APIKEY`, `_API_KEY`, `_PASSWORD` and `_CREDENTIALS`, case, `KIRSCH_`; a name that fits no rule passes); stdin closed after the payload and a hook that never reads it; cwd is `repo_root`; stdout and stderr caps (`big_stdout.sh`, `big_stderr.sh`) with no deadlock; `hook_ran` and `read_only` lines (fields, no payload), resume and repair skipping them, `HoldsOnlyChoices` false for a file that holds one; `patch_applied` `approval` for manual and for each auto level; `command_finished` for a timeout (-1), a failing command, and not fired for a denied or rejected one; `session_end` reasons; a file-level import test that `internal/app/hooks.go` and the other hook files import no `internal/tui`; headless forms (exit 4, event lines, no model call after a `session_start` block). Manual check at acceptance: `grep` the new Go and docs for any service name.

## Open questions

The operator decided on 2026-12-24 that the build goes ahead after this note is reviewed and that open questions take the more restrictive choice and are listed. Each question below was taken the more restrictive way by the orchestrator; the default is what the build does. These defaults are the orchestrator's, not the operator's. The operator may overturn any of them; a change is a plan change, recorded in `plan/PROGRESS.md`.

| ID | Question | Default taken |
| --- | --- | --- |
| H1 | A project file's `[[hooks]]` is invalid. A global file's invalid hooks stop the start; should a project's? | No. All of that file's hooks are ignored with a warning, and the start goes on. A project file is untrusted input and must not be able to stop Kirsch starting. |
| H2 | Order of global and project hooks for one event | Global first, then project, each in file order. |
| H3 | Do `session_start` and `session_end` fire again on `/new`? Do deny entries, context and read-only last across `/new`? | Yes to both events. `/new` starts a new session file and id (`NewSession`), so `session_end` (reason `new`) fires for the old session and `session_start` for the new one; a hook is not skipped by starting a new session. Deny entries and the read-only latch last for the process. The hook context is replaced by the new `session_start` run's context; it is built in `promptBlocks` from host state on every read, not by `loadAndStoreSessionPrompt`. A `block` failure of the new `session_start` ends the process (D7). The earlier default, once per process, was less restrictive: it let a new session start unhooked. |
| H4 | The `kirsch run` exit code when a hook blocks | 4 (denied by policy), also for read-only denials and a failed `session_end` block. 130, 5, 3 and 2 take precedence. No new code. |
| H5 | Environment rule | The whole environment minus the names of D11. The alternative, a minimal `run_command`-style environment, is stricter and breaks hooks that need their own variables. |
| H6 | Cap for context from several hooks | 16 KiB in total for all `session_start` hooks, in hook order. The first hook whose text overflows is cut at a rune boundary with the visible cut line; every later hook is dropped whole and named in the notice. The spec does not say whether the cap is per hook. |
| H7 | A refused or surplus `deny` entry | The hook fails; parsed entries are still applied; the context is not applied. At most 64 entries of 256 bytes. |
| H8 | A hook and a cancel | A turn cancel does not cancel or fail a tool-side hook: tool-side hooks run under the root context (D6), so a `block` hook cannot be dodged by cancelling and a `warn` hook shows no spurious warning. A root shutdown, a signal during `session_start` or `session_end`, or the hook's own timeout is a failure. The price: a cancel waits for a running hook, up to its timeout. |
| H9 | How long the read-only state lasts | Until the process ends; `/new` does not clear it; it is not saved, so a restart is not read-only. The spec says "until the session ends"; the process is the longer, safer reading. |
| H10 | A `block` failure of `session_end` | Printed on stderr, exit status 1 (4 in `kirsch run`). |
| H11 | A trusted project hook that runs a file in the repository | Allowed after trust; trust does not cover the file's content; doctor and `SECURITY.md` say so. Refusing such hooks would remove the main use of project hooks. |
| H12 | When `command_finished` fires | For every started process that has exited, including timeout and cancel (`exit_code` -1). Not for denied, rejected or unstartable commands. `approval` is `policy`, `manual` or `session`. |
| H13 | Fields and events beyond the spec | `diff_truncated` and a 1 MiB cap on `diff`; `source` on `hook_ran`; a `read_only` session event. Each is small, bounded, and documented. The cap bounds the payload, which the spec leaves unbounded. |
| H14 | Kill signal at timeout | SIGKILL to the process group at once, with no terminate-first grace. `run_command` gives a 2 second grace; a hook past its timeout does not. |
| H15 | Caps on the config | 32 hooks in a file; `run` at most 64 elements of 4096 bytes; `name` at most 64 bytes. |
| H16 | Where hook stderr goes | At most 120 sanitised bytes of its first line in the warning, at most 200 in the log's error text, the whole capped text in the debug log under `--debug`. Never to the model, never to the transcript in full. |
| H17 | `/reload` and hooks | Hooks are fixed at start; `/reload` does not re-read them, as with `policy.allow`. |
| H18 | Visible change when no hook is configured | None: `/hooks`, its help line and every doctor hook line appear only when a hook is configured, so goldens stay as they are. |
| H19 | The meaning of `session_end` reasons | `exit`: `/quit` and `/exit`; `new`: `/new`; `cancel`: the double Ctrl+C quit; `error`: `run` failed after the session started. A terminate or hangup signal while the TUI runs runs no hook. |
| H20 | Where `session_start` status shows | A plain stderr line before the TUI draws, because the hook runs before the TUI starts. Running the hook after the TUI starts, with the first turn held back, would give a status in the TUI at the price of a harder start and block path. |
| H21 | Does a `hook_ran` line make a session non-empty | Yes. A session file that holds any `hook_ran` or `read_only` line is never abandoned or deleted, because the debug log is off by default and the session file is the only audit record. With hooks configured, a start and quit leaves a file. With no hooks nothing changes. |
| H22 | Where the `models` field gets its names | Role resolution through `model.Roles.Endpoint`, so an unset `compact` or `quick` reads as the main endpoint. `fallback` is the configured list. |
| H23 | Which context tool-side hooks run under | The app's root context, never the turn's (D6). Restrictive: a cancel cannot skip a `block` hook. |
| H24 | A `/new` refused by a `block` `session_start` hook | The process ends with exit 1 and the hook named (D7). The old session has already ended and is saved. The refused session's file is kept (H21) and is the newest, so `kirsch resume` picks it and the user opens an empty conversation with the hook's record. Accepted as the price of keeping the audit line; the docs say so. |
| H25 | A signal while a hook runs | During `session_start` and `session_end` a SIGINT or SIGTERM kills the hook's process group before Kirsch exits (130 or 143). While the TUI runs, tool-side hooks are not covered, as `run_command` is not: a signal ends Kirsch and may leave a hook running. The docs say so. |

## Documentation

| Milestone | Page(s) | Guard |
| --- | --- | --- |
| M8.5 | `doc/hooks.md` (concepts, config reference, payload schema per event, response schema, failure behaviour, security notes, one generic example). Its security notes say: the payload's `diff`, `argv` and file names are written by the model and are untrusted input, so a hook must never pass them to a shell or `eval` them; read-only covers the model's tools, not the user's `/undo`; a signal while the TUI runs can leave a tool-side hook running; the refused-`/new` and resume cost of H24. `doc/configuration.md` (`[[hooks]]` keys and the project-file rules); `SECURITY.md` (threat model: hooks run with the user's privileges and receive diffs and command lines; the scrub is a name filter and other environment secrets still reach hooks; the limit on files a trusted project hook runs); `CHANGELOG.md` (the breaking-change line for the old `[hooks]` table); `README.md` (out-of-scope list: hooks are in scope; MCP, LSP, subagents and a plugin loader remain out) | payload and response fields checked against the Go types by a test; `key_coverage_test.go` for the keys; every TOML example loads through the real loader |
