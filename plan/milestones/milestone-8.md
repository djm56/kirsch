# Milestone 8 — Headless (v0.4.0)

> **Status: Executable — written 2026-10-30 (mission-20261030-05) from `plan/build-plan-v0.2-v0.6.md`.** Live status lives in `plan/PROGRESS.md`; this page carries none.

## Ground rules

- The build plan's **Ground rules** paragraph applies unchanged (`plan/build-plan-v0.2-v0.6.md`, "How to apply this document"). One milestone at a time, in order.
- **Mission filter** (`plan/build-plan-v0.2-v0.6.md`, "How to apply this document"). Every mission checks that Kirsch still is: one loop, one session, one pane; patch-only editing; approval-first; local-first; tool output as data.
- **Confidence:** Re-read each set against the code before starting it; M7–M10 against the M6 code in particular, because the catalog and role types they build on will have been reshaped by then.
- Every code step goes to `@hicks`, and `@apone` reviews it as the very next step. `@vasquez` arrives only by escalation.
- Operator decisions (O-numbers) are recorded in `plan/PROGRESS.md` before the deliverable that names them. The build plan's default applies if the operator has not answered when the mission starts.
- Layout: ADR 0009 item 4 says a milestone page holds only its goal, scope and deliverables table. This page was filed from the build plan as written and carries more than that. Trimming it, and settling the per-deliverable and checklist paths, is open (see `plan/PROGRESS.md`, *Carried from the build plan filing*).
- Acceptance boxes here are unticked seed text. Ticks live in the checklists.

## Goal

Kirsch can be driven by a program: `kirsch run` executes one task without a TUI, streams session events as JSON lines, applies a written approval policy, can run in shadow mode that applies nothing, can commit what it was allowed to change, and can undo. After M8 a harness runs a task end-to-end through Kirsch and the reviewer receives the exported session.

Milestone 8 and Milestone 8.5 (Hooks, [`milestone-8.5-hooks.md`](milestone-8.5-hooks.md)) release together as `v0.4.0` (operator decision, 2026-12-24). Hooks are not built here: m8-d7 moved to M8.5.

## Waits on

`v0.2.0` (M7 optional; if present, `--offline` works in `run`); O37–O38. O36 is answered (see Operator decisions).

## Build order

`internal/session` (export, checkpoint) → `internal/policy` (file) → `internal/tool` (`git_commit`) → `internal/app` (headless) → `cmd/kirsch` → `doc/`. (`internal/hook` moved to M8.5 with m8-d7.)

## Deliverables

| ID | Title | Waits on | Owns | Wave | Done when |
| --- | --- | --- | --- | --- | --- |
| m8-d1 | Headless driver | — | `internal/app/headless.go` + tests; `internal/arch` | 1 | `app` runs a session through a `Frontend` interface; the TUI implements it; a JSON frontend writes one event per line to stdout and reads nothing; import test proves no `tui` import |
| m8-d2 | `kirsch run` | m8-d1 | `cmd/kirsch/run.go` + tests | 1 | `kirsch run [--json] [--max-turns N] [--budget-usd X] [--agent P] [--model E/M] "task"` or `--task-file`/stdin; exit codes 0 done, 2 max-turns, 3 budget, 4 denied by policy, 5 provider, 130 interrupted; final report is the last text event |
| m8-d3 | Approval policy file | — | `internal/policy/file.go` + tests; `--approve path` | 1 | TOML answers every approval kind (`patches`, `commands` list split as m6-d11, `paths_deny`); anything unanswered is denied with exit 4; the TUI never reads it |
| m8-d4 | Shadow mode | m8-d2 | headless driver; `apply_patch` dry-run | 2 | `--shadow`: patches validated and recorded as `patch_proposed` with full diff, not applied; every `run_command` refused, since none can be proved read-only (amended 2026-12-29, m8-d4; design `m8-d4-shadow-design.md`); report lists proposed patches |
| m8-d5 | Worktree | — | `internal/workspace/worktree.go` + tests; `--worktree [name]` | 2 | Creates or reuses `.kirsch/worktrees/<name>` via `git worktree add`; the root becomes the worktree; the instance lock is per worktree; recorded in the session (amended 2026-12-30, m8-d5: the flag always takes a value, a name or `auto`; a bare `--worktree` is not accepted; design `m8-d5-worktree-design.md`) |
| m8-d6 | Checkpoint and `/undo` | O38 | `internal/session/checkpoint.go` + tests; `apply_patch`; `/undo`; §7 | 2 | A checkpoint ref is recorded before each applied patch; `/undo` restores the last one and records `undo`; works after resume; refuses if the tree changed outside Kirsch |
| m8-d7 | Hooks, two events (moved to M8.5) | O36 (answered) | Moved to Milestone 8.5 (`plan/milestones/milestone-8.5-hooks.md`, m85-d1 to m85-d11). The row is kept so the IDs stay stable | — | Not built in M8. The operator's hooks spec of 2026-12-24 replaces it: four events and `[[hooks]]` config in place of `post_patch`, `stop` and `[hooks]` |
| m8-d8 | Verify-before-done nudge | — | `internal/agent/agent.go` + test; card | 3 | Text-only end after applied patches with no command since → a notice card offering the project test command; in `run` mode a `nudge` event only (amended 2026-12-30, m8-d8: the card is text only, it offers nothing it can run; the command it names is the global `[verify] test_command`, none by default, never read from a project file; the card shows once for each stretch of patches; a cancelled or timed-out command does not clear it; design `m8-d8-verify-nudge-design.md`) |
| m8-d9 | `git_commit` tool | O37 | `internal/tool/git_commit.go` + tests; `commit` approval kind; `system_static.md` | 3 | Commits only files touched by approved patches this session; model proposes the message, user approves; trailers `Kirsch-Session:` and `Kirsch-Model:`; never stages outside the touched set; never pushes (amended 2026-12-31, m8-d9: a file that holds changes Kirsch did not make, before the first patch, between two patches, after the last one or staged differently, is left out with its reason, and stays out for the session; every commit asks, with no session grant and no patch level; no git hook runs, and a configured hook command, filter, include, partial clone or commit signing refuses; `kirsch run` approves a commit only with `commit = "allow"` in the approval file and in a run that created its own `--worktree`; the `Kirsch-Session` trailer carries the session file's id; a `commit` session line and no new stream event; the read-only profile policy became an allowlist of the five read tools; design `m8-d9-git-commit-design.md`) |
| m8-d10 | Session export | — | `internal/session/export.go` + golden test; `kirsch session export --md`, `session list` | 3 | Markdown with task, models, files read, searches, patches (applied / rejected / proposed), commands with trimmed output, cost, final report (amended 2026-12-31, m8-d10: the sections are, in order, Summary, Task, Models, Files read, Searches, Patches (applied, rejected, failed, proposed, outcome unknown), Commands, Commits, Session events, Cost, Final report and Export notes; `kirsch session list` lists the workspace's sessions to choose from; the restrictive defaults: an id is required, the export refuses while any Kirsch holds the workspace lock, while the lock cannot be read and for 2 minutes after the last write, never says a session ended, shows a diff for proposals only, counts later prompts without showing them, never shows file contents, search results or thinking, and writes `--out` as a new 0600 file only; the one default that is not restrictive is command output, included trimmed and redacted because this row asks for it, and `--no-output` drops it; money is computed only when the log names every call's model (necessary, not sufficient: the catalog must also load, no fallback endpoint may have answered and every model named must be priced); a `## Commits` section lists m8-d9's `commit` lines, at most 100 commits and 500 file names, and only when the log holds one; design `m8-d10-session-export-design.md`) |
| m8-d11 | Docs | all | `doc/headless.md` (new), `doc/configuration.md`, `doc/usage.md`, `CHANGELOG.md` | 4 | Event schema section generated from the Go types by a `scripts/` script and checked by a test; a 30-line driver example (note 2026-12-30, m8-d8: `jsonfe.Types` now holds a `nudge` type with three fields, `reason`, `patches` and `command`; the generated schema must list it, and `doc/usage.md` "Verify before done" states it in a short paragraph for m8-d11 to fold in; note 2026-12-31, m8-d9: `git_commit` adds no event type, a commit travels as `approval_requested` with `kind` `"commit"`, the approval lines and the tool lines, so the generated schema needs no new type; the approval file's new top-level `commit` key, with its `--worktree` condition, belongs in `doc/headless.md`, since no page documents the approval file yet, and `doc/usage.md` "Committing" states it in a short paragraph for m8-d11 to fold in; amended 2027-01-01, m8-d11: `doc/headless.md` is the page for `kirsch run` (the flags, the exit codes, the stream and its guarantees, the approval file with its keys and warnings, shadow and worktree runs, the verify note in a run and a driver example), and its event schema is generated from the Go types by `scripts/headless-schema` (`go generate ./scripts/headless-schema`), with tests that fail when the page and the types or the wire differ; `doc/sessions.md` is new and documents checkpoints and `/undo`; the `nudge` paragraph of `doc/usage.md` "Verify before done" and the `kirsch run` paragraph of "Committing" moved to `doc/headless.md`, and `doc/usage.md` keeps one sentence and a link for each; `doc/configuration.md` gains one sentence and one link and no key; the driver example names no product; design `m8-d11-docs-design.md`) |
| m8-d12 | Acceptance and tag | all | repository | gate | harness walkthrough passes; tag `v0.4.0`, once, together with m85-d11 (M8.5); checklist `plan/testing/manual/milestone-8.md` |

## Acceptance (operator)

- [ ] `kirsch run --json --approve .kirsch/policy.toml --worktree t1 "add a test for X"` from a harness task; the harness parses the stream; exit 0.
- [ ] Same with `--shadow`; tree unchanged; `kirsch session export --md` shows the proposed diff.
- [ ] TUI: apply a patch, `/undo`; file restored; `git status` clean.
- [ ] `git_commit` after two patches; `git log -1` shows both trailers; no stray staged files.

The hook-on-patch check moved to Milestone 8.5 (`plan/milestones/milestone-8.5-hooks.md`, Acceptance). M8 and M8.5 are accepted together for `v0.4.0`.

Note 2027-01-01 (m8-d12 prep): the approval file in the first box cannot be `.kirsch/policy.toml`: `kirsch run --approve` refuses a file inside the workspace, inside a folder holding a repository marker, or inside a folder named `.kirsch` (`cmd/kirsch/run_approve.go`, `checkApprovalLocation`). The checklist `plan/testing/manual/milestone-8.md` uses a file outside the repository.

Note 2027-01-01 (m8-d12 prep): the harness name was replaced with neutral wording (m8-d11 design Q6: no product is named in the repository's docs, code or tests).

## Not in this milestone

ACP, ssh or container executors, SDK, `pre_tool` veto hooks, fork.

## Operator decisions

| ID | Needed by | Question | Default |
| --- | --- | --- | --- |
| O36 | m85-d1 (was m8-d7) | Hook events in v0.4 | **Answered by the operator's hooks spec (2026-12-24):** four events (`session_start`, `patch_applied`, `command_finished`, `session_end`) and `[[hooks]]` config, built as Milestone 8.5. Replaces the default, `post_patch` and `stop` only |
| O37 | m8-d9 | Ship `git_commit` in v0.4? | Yes, approval-gated; policies need explicit `commit = "allow"` |
| O38 | m8-d6 | Checkpoint mechanism | `git stash create` object + event; file copies when not a git tree |

## Documentation

| Milestone | Page(s) | Guard |
| --- | --- | --- |
| M8 | `doc/headless.md`, `doc/sessions.md` | event schema generated and tested |
