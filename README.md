# Kirsch

Kirsch is an open-source, **terminal-native coding agent written in Go**. Its
primary interface is a simple full-screen Bubble Tea TUI, in the spirit of
Claude Code / OpenCode / Pi.

It works inside a Git repository, where it can:

- Investigate code (read, list, search files)
- Propose and apply small, reviewable patches
- Run controlled verification commands (tests, builds, linters)
- Keep a durable, resumable local session record

**First user:** a solo developer working on real projects (WordPress/PHP, Go).

**Current release:** [v0.4.0](https://github.com/djm56/kirsch/releases/tag/v0.4.0), 2 January 2027. MIT licensed, for macOS and Linux. User documentation: [maidens.co.za/kirsch/docs](https://maidens.co.za/kirsch/docs/).

![Kirsch demo: asked to add a --name flag to a small Go program, Kirsch reads the files and proposes a patch, the patch is approved with y, and the program then greets Donovan by name](doc/images/demo.gif)

*The start screen (screenshot from the v0.1.0 build).*

## Install

> **v0.1.0 is the first release.** [`doc/install.md`](doc/install.md) covers installing from a release archive on the [releases page](https://github.com/djm56/kirsch/releases), and building from a clone. `go install` doesn't work for v0.2.1 or earlier; it works from v0.3.0, so name the version (`@v0.4.0`). v0.4.0 is the current release; upgrade from any earlier version. See [`CHANGELOG.md`](CHANGELOG.md) for what changed in each release. The user documentation is at **[maidens.co.za/kirsch/docs/](https://maidens.co.za/kirsch/docs/)**.

These are the commands for building from a clone, from the *Build from source* section of [`doc/install.md`](doc/install.md):

```bash
git clone https://github.com/djm56/kirsch.git
cd kirsch
bash scripts/build.sh
./bin/kirsch --version
```

You need Go and `git`. [`doc/install.md`](doc/install.md) gives the Go version. The binary is written to `bin/kirsch` inside the checkout. The same page covers what Kirsch needs on the machine, setting up an API key, and checking the install with `kirsch doctor`.

Developers working on Kirsch itself can run it from the clone without building a binary:

```bash
go run ./cmd/kirsch
```

## Core Ideas

1. **The agent is a partner, not an autoclicker.** It never writes to a file
   without an approved patch, and never runs a command without a policy
   decision (allowlist match, session grant, or explicit user approval).
2. **The workspace is a boundary.** Nothing outside the workspace root is
   ever touched — symlink escapes and `..` traversal are blocked outright.
3. **Everything is visible.** Every consequential action is shown in the TUI
   before it happens; every session is durable and resumable.
4. **Everything is cancellable.** No UI hang on a stuck tool or model call.
5. **Small, reviewable patches.** The unit of change is a unified diff the
   user can inspect, approve, or reject.
6. **Tool output is data, never instructions.** File contents and command
   output are treated as untrusted input, not as direction.
7. **Local-first.** JSONL session events on local disk only. No server, no
   telemetry, no cloud storage.

## Project Contract (locked for v0.1)

| Item | Value |
|---|---|
| Name | Kirsch |
| Language | Go |
| UI | Bubble Tea full-screen TUI (primary); non-interactive `kirsch run` ([`doc/headless.md`](doc/headless.md)) |
| License | MIT |
| Providers | One wire format for v0.1 (Anthropic Messages), with the built-in endpoints `opencode` (OpenCode Go, the default) and `anthropic` |
| Storage | JSONL session events, local disk only |
| CLI | stdlib `flag` + hand-rolled subcommands (no cobra) |
| Platforms | macOS + Linux, amd64/arm64 (no Windows in v0.1) |
| First user | Solo developer on real projects (WordPress/PHP, Go) |

## Explicitly Out of Scope for v0.1

Multiple wire formats (OpenAI-format adapters), `git commit`/`git push` tools, MCP, LSP, subagents,
plugins, OS keychain, web UI, session branching/search, automatic compaction
UI tuning. Do not build these early.

## Repository Layout

```
plan/     everything needed to BUILD Kirsch — spec, architecture, ADRs,
          UI spec, per-milestone instruction sets. Scaffolding; plan/ stays
          for now and will be removed in a later release.
doc/      everything needed to USE Kirsch — install, configuration, usage,
          troubleshooting. The pages are in place, and `doc/README.md`
          indexes them.
```

If you are unsure where something belongs: *is it for someone building Kirsch,
or someone using it?* Building → `plan/`. Using → `doc/`.

| Document | Purpose |
|---|---|
| [`plan/README.md`](plan/README.md) | Build index, rules for the builder |
| [`plan/PROGRESS.md`](plan/PROGRESS.md) | Live milestone status, deliverables, blocking, and claiming |
| [`plan/START-HERE.md`](plan/START-HERE.md) | Ingestion order for humans and AI assistants, first-contribution path |
| [`plan/spec/kirsch-plan.md`](plan/spec/kirsch-plan.md) | Complete v0.1 build spec with milestones and amendments |
| [`plan/spec/architecture.md`](plan/spec/architecture.md) | Why the codebase is shaped this way: dependency rules, interfaces, concurrency, cancellation, error model |
| [`plan/spec/ui-spec-v0.1.md`](plan/spec/ui-spec-v0.1.md) | Full TUI spec: layout, cards, modals, mode state machine, palette, timing, accessibility |
| [`plan/spec/kirsch-ui-screens.md`](plan/spec/kirsch-ui-screens.md) | Screen reference: every UI state as an 80-column character grid with per-region colour maps — the render target and golden-test source |
| [`plan/testing/`](plan/testing/) | Manual walkthroughs, automated-test reference, security tooling |
| [`plan/adr/`](plan/adr/) | Architecture decision records |
| [`plan/process/working-agreement.md`](plan/process/working-agreement.md) | Claiming, branches, commits, PRs, file ownership, and board discipline for shared work |
| [`plan/process/code-standards.md`](plan/process/code-standards.md) | Go code standards — file layout, naming, comments, error handling, testing, and pre-PR checklist |
| [`plan/milestones/milestone-0.md`](plan/milestones/milestone-0.md) | Instruction set — repo bootstrap + static TUI prototype |
| [`plan/milestones/milestone-1.md`](plan/milestones/milestone-1.md) | Instruction set — workspace engine + read-only tools |
| [`plan/milestones/milestone-2.md`](plan/milestones/milestone-2.md) | Instruction set — patches, commands, approvals |
| [`plan/milestones/milestone-3.md`](plan/milestones/milestone-3.md) | Instruction set — provider + agent loop |
| [`plan/milestones/milestone-4.md`](plan/milestones/milestone-4.md) | Instruction set — real task loop + sessions |
| [`plan/milestones/milestone-5.md`](plan/milestones/milestone-5.md) | Instruction set — polish + release (v0.1.0) |
| [`doc/`](doc/) | End-user documentation: install, configuration, usage, troubleshooting |
| [`doc/providers.md`](doc/providers.md) | Endpoints, the model catalog, roles and fallback |
| [`doc/how-it-works.md`](doc/how-it-works.md) | The parts of Kirsch, the app loop, tools, patch-only editing, approvals and the session log |

## Progress

> **Status: v0.1.0 is the first release. v0.4.0 is the current release (released 2027-01-02: `kirsch run` for headless runs, `--worktree`, hooks, the `git_commit` tool, the verify-before-done note, and session list and export; see [`CHANGELOG.md`](CHANGELOG.md)). See the [v0.4.0 release page](https://github.com/djm56/kirsch/releases/tag/v0.4.0). v0.3.0 is the previous release (2026-12-24: a second wire format with `openai-chat` endpoints, local endpoints and discovery, offline mode, cache hygiene and the cache-waste line, and the quota gauge and `kirsch usage`); see the [v0.3.0 release page](https://github.com/djm56/kirsch/releases/tag/v0.3.0). v0.2.1 was a patch release (2026-12-22: the path check reads a relative word against the command's folder, `kirsch trust` warns about a project `policy.deny` that is not a list of strings, plus docs); see the [v0.2.1 release page](https://github.com/djm56/kirsch/releases/tag/v0.2.1). v0.2.0 added a model catalog with a model for each role, retries and a fallback endpoint, project trust, command deny rules and patch approval levels; see the [v0.2.0 release page](https://github.com/djm56/kirsch/releases/tag/v0.2.0). While `plan/` remains, the items carried after the release are in plan/PROGRESS.md.** Kirsch runs real model turns against a repository: it reads, lists, searches and diffs the workspace through its tools, proposes small reviewable patches (by default every patch waits for your approval; at `policy.patch_approval` `edits` or above, a patch the level covers applies with no approval card, see [Patch approval levels](doc/configuration.md#patch-approval-levels)), and runs commands under a policy (built-in allowlist, session-scoped grants, or explicit approval — shells always ask). Every turn is recorded to a durable local JSONL session log, and `kirsch resume` (or auto-resume on launch) restores the transcript and session-scoped grants. A second instance in the same workspace is detected and degraded gracefully (fresh start, status-bar warning, grants disabled). Long conversations are compacted to stay within the context window, and `/compact` does so on demand. The slash commands work on real session state, the status bar shows session token and cost totals, and the system prompt asks the agent to end each task that took actions with a final-task report. The authoritative build spec is [`plan/spec/kirsch-plan.md`](plan/spec/kirsch-plan.md); progress is tracked in [`plan/PROGRESS.md`](plan/PROGRESS.md).
>
> Developer path, from a clone of the repository (for a built binary, see [Install](#install)):
> ```
> go run ./cmd/kirsch
> ```

Milestone 4 (the real task loop + sessions) was operator-accepted on 2026-10-23 and tagged `m4`. Milestone 5 (polish and release) ended with the `v0.1.0` tag on 2026-11-17. v0.1.1, v0.1.2 and v0.1.5 followed (v0.1.5 on 2026-11-24), then v0.2.0 (2026-12-17), v0.2.1 (2026-12-22), v0.3.0 (2026-12-24) and v0.4.0 (2027-01-02), which is the current release. While `plan/` remains, live status and the items carried after the release are in [`plan/PROGRESS.md`](plan/PROGRESS.md).

## What works today

This is what v0.1.0 does; the later releases add to it (see [`CHANGELOG.md`](CHANGELOG.md)). The screenshots were taken on the build made just before the v0.1.0 tag, so the start screen and the /help overlay show the version as `v0.1.0-dev`.

![Kirsch start screen showing the KIRSCH title, version line, provider notice and the typing line with its placeholder text](doc/images/start-screen.png)

![Kirsch /help overlay listing the keys and slash commands](doc/images/help-overlay.png)

Developer path, from a clone:

```
go run ./cmd/kirsch
```

Kirsch opens on a real repository, shows its project name, branch and dirty
state, and runs real model turns: the agent investigates (read, list, search,
diff), proposes small unified-diff patches — every patch waits for your
approval — and runs verification commands under the policy (a built-in
allowlist, session grant, or explicit approval; shells and runners always
ask). Every path crosses a
containment check, and the path denylist (`.env`, `.env.*`, `*.pem`, `*.key`,
`.git/**`, `.kirsch/**`) is enforced in one place. Every turn is recorded to the local JSONL
session log; quit mid-task and `kirsch resume` (or auto-resume) restores the
transcript and grants. Apart from approved commands, the only subprocesses are
read-only `git` and `rg`.

**v0.2.0 adds to the v0.1.5 build.** Patch approval levels
([`doc/configuration.md`](doc/configuration.md#patch-approval-levels)), your own
`[policy] allow` entries with wildcards, `[policy] deny` entries that refuse a
command outright, and project trust are all in v0.2.0. The path denylist also
covers SSH material: `.ssh/**` and the private-key files `id_rsa`, `id_dsa`,
`id_ecdsa` and `id_ed25519`. Worked setups for them are in the wiki
pages under [`doc/wiki/`](doc/wiki/Configuration.md), which carry the same
note. A build before v0.2.0 ignores them. The changes made after v0.2.0 are in
v0.2.1, listed under `[0.2.1]` in [`CHANGELOG.md`](CHANGELOG.md). Changes made
after v0.2.1 are in v0.3.0, listed under `[0.3.0]`. Changes made after v0.3.0 are
in v0.4.0, listed under `[0.4.0]`.

When a conversation outgrows the context budget, Kirsch compacts it: the
original task and the most recent turns are kept verbatim, and the turns
between them are replaced by a structured summary. `/compact` runs the same
step on demand. The status bar shows the session's token counts and cost. A
model Kirsch has no pricing or context-window data for shows a notice once per
session (a fresh session after `/new` shows it again), and Kirsch falls back to
the smallest known context window, at most 128,000 tokens. The system prompt asks the agent to end each
task that took actions with a final-task report.

The slash commands work on your real session. For example, `/status`
reports the session's state and `/diff` shows the unstaged diff in a modal.
The command table in [`doc/usage.md`](doc/usage.md) lists the rest.

`kirsch usage` prints what each endpoint has used over the last 5 hours, 7 days
and month, against any quota you set; see
[Checking your quota](doc/usage.md#checking-your-quota). It was added in v0.3.0
and is listed under `[0.3.0]` in [`CHANGELOG.md`](CHANGELOG.md).

`kirsch session list` lists this workspace's sessions, and
`kirsch session export --md <id>` writes one as a Markdown document for a
reviewer: the task, models, files read, searches, patches, commands with trimmed
output, commits, cost and the final report. It never shows file contents, search
results or the model's thinking, and it refuses while a Kirsch holds the
workspace's lock, so close Kirsch in that workspace first. Output is checked for
common secret patterns, which is not a guarantee: read the document before you
share it. See [Exporting a session](doc/usage.md#exporting-a-session). It was
added in v0.4.0 and is listed under `[0.4.0]` in
[`CHANGELOG.md`](CHANGELOG.md).

## Verifying it

```bash
npm run tools      # install the lint and security tooling (one-off)
npm run check      # fmt + vet + lint + test + screens
npm run security   # govulncheck + gosec + secret scan
npm run ci:local   # every CI job, run locally by scripts/ci.sh
npm run fuzz       # property tests over the untrusted-input surfaces
```

The smoke test runs one real task against `testdata/repo-go-module` with a
real model. It needs an API key (`ANTHROPIC_API_KEY` or `OPENCODE_API_KEY`, or
their `KIRSCH_` forms), and it spends tokens, so run it by hand with
`bash scripts/smoke-test.sh`. It is not one of the `npm` scripts.

`npm` is a front door, not a dependency. `npm run screens` runs
`python3 scripts/lint-screens.py`.
Nothing in the build needs Node: `scripts/build.sh` and `.goreleaser.yaml` call
no `npm` or `node`. See
[`plan/testing/`](plan/testing/) for the manual walkthroughs and for what the
suite deliberately does not cover.

## Written up

Why Kirsch exists and how each release was built: [the Building Kirsch series](https://maidens.co.za/kirsch/?mtm_campaign=github-readme&mtm_kwd=kirsch#series).

## License

[MIT](LICENSE) © 2026 Donovan Maidens
