# How Kirsch works

This page is a short tour of the parts of Kirsch and how a turn moves through them.
It is for people who use Kirsch and want to know what it does with their repository,
their keys and their approvals. Each part links to the decision behind it and to the
user guide that covers it.

> **What this page covers.** The parts, the TUI and the app loop, providers, tools
> and the workspace boundary, patch-only editing, approvals, untrusted tool output
> and the session log. It does not describe build steps; those live in
> [`plan/`](../plan/).

---

## The parts

| Part | Package | Job |
|---|---|---|
| Entry point | `cmd/kirsch` | Reads flags and subcommands, loads config, builds the app and starts the terminal program |
| App | `internal/app` | Wires the parts together and routes messages between them. It holds no rule about what Kirsch may do |
| Terminal UI | `internal/tui` | Draws the screen and turns key presses into requests. It never calls a model or a tool itself |
| Agent loop | `internal/agent` | Runs a turn: builds the request, runs the tool rounds and stops at the limits |
| Providers | `internal/provider`, `internal/provider/anthropic`, `internal/provider/openaichat` | Sends requests to a model endpoint and streams the reply back |
| Tools | `internal/tool` | The file, search, git and command tools the model may call |
| Workspace | `internal/workspace` | Finds the repository root and decides which paths may be read or changed |
| Policy | `internal/policy` | Decides whether a command or a change runs, asks, or is refused |
| Patches | `internal/patch` | Parses and applies unified diffs |
| Session | `internal/session` | Writes and reads the session log |
| Config | `internal/config`, `internal/model` | Reads the settings and the model catalog |

The import rules between these packages are checked by a test, in
`internal/arch/imports_test.go`. For example, the terminal UI cannot import the
provider, the tools or the workspace.

---

## The terminal UI and the app loop

Kirsch's screen is a [Bubble Tea](https://github.com/charmbracelet/bubbletea) program
([ADR 0001](../plan/adr/0001-go-bubble-tea.md)). When you press Enter, the UI sends
a request to the app. The app starts a turn in its own goroutine and sends the
results back to the screen as messages. The screen never waits on the model or on a
tool, so Esc works while a request or a command is running. Cancelling a turn stops
the request and any command the turn started.

Usage: [Using Kirsch](usage.md#the-screen) and [Keys](usage.md#keys).

---

## Providers

The agent loop does not know which model it talks to. It calls a provider. The
provider's job is to send the request and to stream the reply back as neutral events
([ADR 0003](../plan/adr/0003-provider-abstraction.md)). Kirsch has two adapters for
the wire format, and each endpoint chooses one with its `api` setting:
`anthropic-messages` (the Anthropic Messages format) or `openai-chat` (Chat
Completions). See [ADR 0011](../plan/adr/0011-wire-format-adapters.md) and
[Providers and models](providers.md).

An endpoint is configuration, not code. You name the endpoint you use, and its
`base_url`, key variable and model ([ADR 0008](../plan/adr/0008-provider-endpoints.md)).
Roles, the model catalog and fallback are in [ADR 0010](../plan/adr/0010-model-catalog-and-roles.md).

Usage: [Providers and models](providers.md) and [Configuration](configuration.md#provider).

---

## Tools and the workspace boundary

The model can call eight tools:

| Tool | What it does |
|---|---|
| `read_file` | Reads a file in the workspace |
| `list_files` | Lists files in the workspace |
| `search_code` | Searches the workspace |
| `git_status` | Shows the working tree status |
| `git_diff` | Shows the unstaged diff, or the staged diff, or the diff of one path |
| `apply_patch` | Applies a unified diff, after approval |
| `run_command` | Runs a command, after approval unless the policy allows it |
| `git_commit` | Commits the files that approved patches changed in this session, after approval every time; it never pushes |

The model has no tool to push or to write a whole file. Its one git write tool is
`git_commit`, which commits only the files approved patches changed, with a message
you approve on a card, and asks every time ([Committing](usage.md#committing);
[ADR 0005](../plan/adr/0005-patch-only-editing.md) left room for it). There is no
other git write tool. But `run_command` can run a git write, such as `git commit` or `git push`. It
runs in one of four cases:

- you approve it at the prompt;
- an allow entry you added covers it;
- a session grant (`a`) covers it, such as a `git commit` scope you granted earlier;
- command approval is turned off.

Outside those four cases it does not run. A `run_command` approval, allow entry or
session grant that matches `git commit` approves that command with no commit card,
no file list and none of `git_commit`'s checks, so "every commit asks" is a claim
about `git_commit` only. The same holds when command approval is turned off.

The workspace is the enclosing Git repository, or the folder you name with
`--workspace`. Every path a tool touches passes through one check in
`internal/workspace`. A path that leaves the workspace, including through a symbolic
link, is refused. So is a path on the denylist, such as `.env` files, key files and
the `.git`, `.kirsch` and `.ssh` folders. Listing and search also obey `.gitignore`
and leave out the files it lists ([ADR 0004](../plan/adr/0004-workspace-confinement.md)).

Usage: [Starting it](usage.md#starting-it) and the
[denylist](configuration.md#patch-approval-levels).

---

## Patch-only editing

Kirsch changes files in one way: `apply_patch`, with a unified diff
([ADR 0005](../plan/adr/0005-patch-only-editing.md)). The diff is checked before you
are asked. A patch that would not apply is refused, so you are never asked to approve
a change that cannot be written. Kirsch does not track what the model has read. If
a hunk's old lines no longer match the file within 10 lines of where the patch says
they are, the patch fails with `patch_conflict`. The model receives that as a result
and can read the file again. The same applies if a file the patch touches changes
while the approval card is open: Kirsch checks the files again just before it writes,
and if one has changed it applies nothing, keeps your edit and tells the model which
file changed.

Each patch shows on an approval card, and `d` opens the diff. You can set a patch
approval level for some kinds of change, such as edits to existing files. The
default level asks for every change.

Usage: [Patches](usage.md#patches) and
[Patch approval levels](configuration.md#patch-approval-levels).

---

## Approvals

A change or a command runs only when the policy allows it. The policy gives one of
three decisions: allow, ask, or deny ([`internal/policy`](../internal/policy/policy.go)).

- **Deny** comes first. A command that matches a deny entry is refused, and nothing
  asks you.
- **Allow** applies to commands on the built-in allowlist, and to the entries you add.
  When you turn command approval off, it applies to every command that no deny entry
  blocks, except the always-ask group below.
- **Shells and command runners** always ask. This group holds shells such as `sh`,
  `bash` and `zsh`, and programs that run another command from their arguments, such
  as `env`, `xargs`, `timeout`, `sudo` and `ssh`. It asks even when command approval
  is off, and even when an allow entry matches, so `timeout 10 go test` asks either
  way. See [Command approvals](configuration.md#policy).
- **Ask** is the rest. The approval card offers `y` (once), `n`, and `d` (show the
  detail). For a command, it may also offer `a`, which approves the command for the
  rest of the session. It shows only when the command has a grant scope. A patch never
  offers `a` ([ADR 0006](../plan/adr/0006-session-scoped-approvals.md)).

Session grants live only in the session. They are never written to the config file.

Usage: [The approval model](usage.md#the-approval-model) and
[Deny entries](configuration.md#deny-entries).

---

## Untrusted tool output

File contents, command output and search results go back to the model. Any of them
can contain text written to sway the model. Kirsch treats them as data, never as
instructions ([ADR 0007](../plan/adr/0007-untrusted-tool-output.md)).

- The system prompt says that tool results are data. Text in a result that asks
  Kirsch to change its rules or to act without asking is reported, not obeyed.
- The project's `AGENTS.md` or `CLAUDE.md` is labelled as untrusted project guidance
  when it goes into the prompt.

This is a rule the model is asked to follow, not a guarantee. The approval step is
the check that does not depend on the model's judgement. Read each card before you
approve it.

Usage: [Project trust](configuration.md#allow-entries-and-project-trust).

---

## The session log

Each session is a file of JSON lines, one event per line, in the session folder
([ADR 0002](../plan/adr/0002-jsonl-session-store.md)). Each line carries a schema
version, `v`. One writer owns the file. It flushes and syncs to disk about every
half second and again when a turn ends.

- A session that was cut off in the middle of a line is repaired on the next open.
  The torn end is removed, and the session is marked as recovered. Kirsch starts
  normally.
- Compaction changes what the model sees. It never changes the log, so the full
  history stays on disk.
- `kirsch resume` rebuilds the transcript, the conversation and the choices you made
  (model, agent profile and session grants) from the log.

Usage: [Starting it](usage.md#starting-it) and
[`[session]`](configuration.md#session).

---

## Planned, not available

- **An execution seam** that would let the terminal run on one machine and the
  repository on another is planned under
  [ADR 0012](../plan/adr/0012-execution-seam.md). It is proposed and not yet accepted.
  Today every tool runs on the machine where Kirsch runs.
