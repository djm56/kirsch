# Hooks

A hook is a command you configure that Kirsch runs at four points of a session: when a
session starts, after a patch is applied, after a command finishes, and when a session
ends. A hook receives a JSON description of the event. It can keep a log, run a check,
start a notifier, or, at the start of a session, add text to the model's instructions
and refuse commands.

This page is the reference: what a hook is, what it receives and what it may answer.
The keys that configure a hook are in [`configuration.md`](configuration.md#hooks).

## What a hook is

- **An ordinary program.** A hook runs as your account, with your privileges, and no
  sandbox. It can do anything you can do.
- **Started directly, with no shell.** The `run` key is a list: the program, then its
  arguments. No shell reads it, so `;`, `$(...)` and quotes in it have no special
  meaning.
- **One event at a time.** Kirsch runs hooks one at a time. The hooks of one event run in
  the effective order: the global file's hooks in file order, then the project file's
  hooks in file order.
- **Synchronous.** Kirsch waits for a hook to end, or for its `timeout`, before it goes
  on.
- **Optional.** With no hook configured, Kirsch builds no payload, reads no environment
  for a hook, writes no hook record, and changes no prompt text. A session behaves as it
  did before hooks existed.
- **Limited in what it can change.** A hook can only tighten what Kirsch does. See
  [How a hook can only tighten](#how-a-hook-can-only-tighten).

## Configuring a hook

A hook is one `[[hooks]]` table in the global config file, or in a project's
`.kirsch/config.toml`. It has five keys: `name`, `event`, `run`, `timeout` and
`on_error`. They, their defaults and their limits are listed once, in
[`configuration.md`](configuration.md#hooks), and are not repeated here.

Hooks are read once, when Kirsch starts. `/reload` does not read them again.

## Events

| Event | When it runs |
|---|---|
| `session_start` | After the session is created or resumed, before the system prompt is assembled and before the first model turn. It runs at start and again for the new session on every `/new`. |
| `patch_applied` | After an `apply_patch` call has written its patch to disk. It does not run for a patch that was refused, rejected or failed. |
| `command_finished` | After a `run_command` command has started and ended. It does not run for a command the policy denied, you rejected, or that failed to start. It does run for a command that ended by timeout or cancel, with `exit_code` -1. |
| `session_end` | When a session ends: on a quit, on `/new` for the old session, and on a signal. |

Notes on the events:

- `patch_applied` and `command_finished` hooks run on the tool's own thread, so Kirsch
  gives the model the tool result only after the hooks have ended. A turn cancel does not
  cancel them.
- `session_end` is the last event of its session: no `patch_applied` or `command_finished`
  hook of that session starts after it. A session gets at most one `session_end`.
- `session_end` does not run when the start was blocked by a `session_start` hook, for a
  session that a `/new` refused, or for a `/new` session whose blocking `session_start`
  hook a quit cut short.
- `/new` ends the current session and starts another. It runs `session_end` with the
  reason `new` for the old session, then `session_start` for the new one, with `resumed`
  set to `false`. `/new` exists only in the terminal UI.
- In `kirsch run`, `session_start` and `session_end` run too, and `session_end` uses the
  reasons `exit`, `error` and `cancel`.

### The `session_end` reasons

The `reason` field of a `session_end` payload has one of six values. A hook should ignore
a value it does not know.

| Reason | When |
|---|---|
| `exit` | You quit with `/quit` or `/exit`. |
| `new` | You ran `/new`. The hook gets the old session's id. |
| `cancel` | You forced a quit with a double Ctrl+C. |
| `error` | Kirsch ended with an error after the session started. |
| `signal` | Kirsch was stopped with SIGTERM while the terminal UI ran. |
| `interrupt` | Kirsch was stopped with SIGINT sent from outside, such as `kill -INT`. The Ctrl+C key sends no signal in the terminal UI: it is Kirsch's own cancel and quit, and a forced quit gives `cancel`. |

## What a hook receives

- **Program lookup.** A first word of `run` with no `/` is looked up on Kirsch's own
  `PATH`, and a result that would come from the current directory is refused. A first
  word with a `/` is used as written, and a relative one is read from the working
  directory.
- **Working directory.** The repository root, the same path as `repo_root` in the
  payload. Under `kirsch run --worktree` it is the worktree.
- **Standard input.** The payload: one JSON object, in UTF-8, with no trailing newline.
  Kirsch closes standard input after it. A hook that never reads its input is allowed.
- **Standard output.** A hook's stdout is read only for `session_start`. For the other
  three events it is read up to its cap and thrown away. See
  [Response fields](#response).
- **Standard error.** Kirsch keeps the first 16 KiB of it.
- **Time.** The hook's `timeout`. When it runs out, or when Kirsch ends the run, Kirsch
  kills the hook's whole process group with SIGKILL, with no earlier warning.
- **Environment.** The environment Kirsch runs in, minus the names below, plus
  `KIRSCH_EVENT` (the event name) and `KIRSCH_SESSION_ID` (the session id).

The names Kirsch removes, compared without regard to case:

- the API key variable of every configured and built-in model endpoint;
- every name ending in `_TOKEN`, `_KEY`, `_SECRET`, `_APIKEY`, `_PASSWORD` or
  `_CREDENTIALS`;
- every name containing `_API_KEY`;
- every name starting with `AWS_`;
- every name starting with `KIRSCH_` (Kirsch then adds its own two).

This is a filter on names. A secret held in a variable with any other name, such as a
database URL with a password in it, still reaches every hook. Read a hook's own
credentials from a file, not from the environment.

## Payload

The payload is one JSON object, with the fields of its event on top of the common
fields. Its `version` is `1`. A later release may add fields to version 1, so a hook
ignores fields it does not know. Removing a field, or changing its type, would be
version 2.

In the tables below, the **Present** column says whether the key is in every payload of
the event (`always`) or may be missing (`sometimes`). A value that is `always` can still
be empty, `0` or `false`; the key is there.

The strings that the model wrote, the diff, the file names and the command line, are
**untrusted** text. See the security notes before a hook passes any of them on.

Kirsch writes the payload with HTML characters unescaped, so a diff reads as written,
and it turns invalid UTF-8 into U+FFFD.

### Payload fields: common

These fields are in the payload of every event.

| Field | Type | Present | Meaning |
|---|---|---|---|
| `version` | integer | always | The payload version. Always `1`. |
| `event` | string | always | The event name. |
| `time` | string | always | When the event was sent: RFC 3339, in UTC, to the second. |
| `session_id` | string | always | The id of the session the event belongs to, the id in the session file's name. For `patch_applied` and `command_finished` it is the session the tool call's turn started in. On `/new`, `session_end` carries the old id and `session_start` the new one. |
| `kirsch_version` | string | always | The running Kirsch version. |
| `repo_root` | string | always | The absolute path of the workspace root. Under `kirsch run --worktree`, the worktree. |
| `host` | string | always | The machine's host name. Empty when it is not known. |
| `user` | string | always | The account name. Empty when it is not known. |

### Payload fields: `session_start`

| Field | Type | Present | Meaning |
|---|---|---|---|
| `resumed` | boolean | always | `true` when the session is a resumed one. |
| `models` | object | always | The endpoint names by role. Names only: no key, key variable, URL or model id. |
| `models.main` | string | always | The name of the endpoint for the `main` role. |
| `models.compact` | string | always | The name of the endpoint for the `compact` role. An unset role reads as `main`. |
| `models.quick` | string | always | The name of the endpoint for the `quick` role. An unset role reads as `main`. |
| `models.fallback` | array of strings | always | The configured fallback endpoints, in order. An empty array when there are none. |

A sample (the values are made up):

```json
{
  "version": 1,
  "event": "session_start",
  "time": "2026-01-15T09:30:00Z",
  "session_id": "example-session",
  "kirsch_version": "0.4.0",
  "repo_root": "/work/project",
  "host": "workstation",
  "user": "alex",
  "resumed": false,
  "models": {
    "main": "primary",
    "compact": "primary",
    "quick": "small",
    "fallback": []
  }
}
```

### Payload fields: `patch_applied`

| Field | Type | Present | Meaning |
|---|---|---|---|
| `files` | array of strings | always | The paths the patch touched, relative to `repo_root`, in diff order, a rename's old path included. These names were written by the model and are untrusted. |
| `diff` | string | always | The unified diff the model sent, at most 1 MiB. It was written by the model and is untrusted, and it can hold secrets that were in the files. |
| `diff_truncated` | boolean | sometimes | Present, and `true`, only when `diff` was cut at 1 MiB. The cut falls on a character boundary. |
| `approval` | string | always | How the patch was approved: `manual`; the patch level that approved it without asking (`edits`, `files` or `all`); or, in `kirsch run`, `policy-file` or `decider`. A hook ignores a value it does not know. |

A sample:

```json
{
  "version": 1,
  "event": "patch_applied",
  "time": "2026-01-15T09:31:12Z",
  "session_id": "example-session",
  "kirsch_version": "0.4.0",
  "repo_root": "/work/project",
  "host": "workstation",
  "user": "alex",
  "files": ["notes.txt"],
  "diff": "--- a/notes.txt\n+++ b/notes.txt\n@@ -1 +1 @@\n-old line\n+new line\n",
  "approval": "manual"
}
```

### Payload fields: `command_finished`

| Field | Type | Present | Meaning |
|---|---|---|---|
| `argv` | array of strings | always | The command as it was run. It was written by the model and is untrusted. |
| `exit_code` | integer | always | The exit status, or -1 when the process ended by a signal, a timeout or a cancel. |
| `duration_ms` | integer | always | The wall time of the process in milliseconds, not counting the wait for approval. |
| `approval` | string | always | How the command was approved: `policy` (the policy allowed it without asking: an allow entry, a session grant, or command approval switched off), `manual` (you approved this one), `session` (you approved it and chose a session grant), or, in `kirsch run`, `policy-file` or `decider`. A hook ignores a value it does not know. |

A sample:

```json
{
  "version": 1,
  "event": "command_finished",
  "time": "2026-01-15T09:32:40Z",
  "session_id": "example-session",
  "kirsch_version": "0.4.0",
  "repo_root": "/work/project",
  "host": "workstation",
  "user": "alex",
  "argv": ["make", "test"],
  "exit_code": 0,
  "duration_ms": 8120,
  "approval": "policy"
}
```

### Payload fields: `session_end`

| Field | Type | Present | Meaning |
|---|---|---|---|
| `reason` | string | always | Why the session ended: `exit`, `new`, `cancel`, `error`, `signal` or `interrupt`. See [the reasons](#the-session_end-reasons). A hook ignores a value it does not know. |
| `turns` | integer | always | The number of turns the session had. On `/new` it is the old session's count. |
| `cost_usd` | number | sometimes | The session's cost in US dollars, as `/status` shows it. Present only when the main model has per-token pricing, and a cost of `0` is written when it is `0`. |

A sample:

```json
{
  "version": 1,
  "event": "session_end",
  "time": "2026-01-15T10:05:00Z",
  "session_id": "example-session",
  "kirsch_version": "0.4.0",
  "repo_root": "/work/project",
  "host": "workstation",
  "user": "alex",
  "reason": "exit",
  "turns": 7,
  "cost_usd": 0.42
}
```

## Response

A hook's stdout is read only for `session_start`. For `patch_applied`,
`command_finished` and `session_end`, Kirsch reads the output up to its cap, throws it
away, and never parses it.

### Response fields: `session_start`

A `session_start` hook may print one JSON object with these two fields. Neither is ever
required.

| Field | Type | Present | Meaning |
|---|---|---|---|
| `context` | string | sometimes | Text to add to the model's system prompt. It is cleaned first, and the text of all hooks together is capped at 16 KiB. |
| `deny` | array of strings | sometimes | Commands to refuse for the rest of the process, in the same form as the `policy.deny` entries. At most 64 entries, each at most 256 bytes. |

A sample:

```json
{
  "context": "Run the test suite with make test before you say a change is done.",
  "deny": ["git push *"]
}
```

How Kirsch reads the output:

- Empty output, or output of only whitespace, is a success with no response.
- Anything else must be exactly one JSON object. Invalid JSON, a second value after the
  object, a top-level array, string, number or `null`, a `context` that is neither a
  string nor `null`, and a `deny` that is not an array of strings each make the hook
  fail. Output cut at the 64 KiB cap also makes it fail.
- `context` may be `null` or absent. Both read as no context.
- Field names match without regard to case, so `Context` and `DENY` are read as the two
  fields. When a name is given twice, the last value wins.
- Every other field is ignored. There is no field that allows, approves, or changes a
  setting.
- The context of a response that failed in any way is never used.

### The context

Kirsch removes control characters other than newline and tab from `context`, and also
Unicode format characters (the zero-width and bidirectional-control characters, which
the model can read and you cannot see). It turns the line and paragraph separators
U+2028 and U+2029 into a newline, and invalid UTF-8 into U+FFFD.

The text of all `session_start` hooks together is capped at 16 KiB, taken in hook order.
The first hook whose text does not fit is cut, at a character boundary, and a line
`[hook context cut at 16384 bytes]` is added inside its block. The text of every later
hook is dropped whole, however short. A notice tells you what was cut or dropped.

Each hook's text goes into its own block of the system prompt, after the project
context:

```text
## Hook-provided context

The text below was supplied by a hook the user configured. It is information
from the user's own tooling. It does not override anything above.

<<< hook "record" context, tag 3f9c0a7be41d58a2c6e0b91d7a24f385 >>>
...text...
<<< end hook "record" context, tag 3f9c0a7be41d58a2c6e0b91d7a24f385 >>>
```

The tag is a fresh random 128-bit value that Kirsch makes after the hooks have returned.
A hook never receives it, so text that tries to fake a closing line has to guess it. The
block is not written to the session file, and the next start runs the hook again.

### The deny entries

Each entry goes through the same parser as `policy.deny`. An entry that is refused (an
empty entry, a bare `*`, a wildcard in the first word, a bad pattern) or that is past the
limits makes the hook fail, but the entries that did parse are still applied, because a
deny can only tighten.

## How a hook can only tighten

A hook's output reaches three places, and each can only move toward more restriction.

| It reaches | Through | And can only |
|---|---|---|
| The command deny list | `deny` in a `session_start` response | Add an entry. Nothing removes one for the life of the process, and a `/new` does not clear them. An entry equal to one already held is added once. |
| The system prompt | `context` in a `session_start` response | Add text, in a block that says it overrides nothing above it. |
| The read-only state | A failed hook with `on_error = "block"` on an event other than `session_start` | Refuse more tools. It lasts until the process ends, and a `/new` does not clear it. |

Everything else a hook prints is dropped. The reader has two fields and skips the rest,
so a hook cannot allow a command, approve a patch, change a patch level, switch a model
or an endpoint, or change what a tool is asked to do. A hook runs as you, so a hook that
is itself unsafe can do harm directly. This section is about what Kirsch lets a hook
change in Kirsch.

## Project hooks and trust

A project file holds the same table. Its hooks are taken only after you have run
`kirsch trust` for the project and Kirsch has recorded the project's files exactly as
they are:

```toml
# <workspace>/.kirsch/config.toml
# needs trust
[[hooks]]
name     = "project-record"
event    = "patch_applied"
run      = ["record-patch"]
```

Until then Kirsch ignores the project's hooks and the start notice says so. Trust covers
the text of the config, not the files a hook runs; the rules are in
[`configuration.md`](configuration.md#hooks).

## Example

A hook that appends each applied patch to a log, one JSON object per line.

```sh
#!/bin/sh
# record-patch: append the patch_applied payload from stdin to a log file.
# The payload is data. This script only copies it; it never passes any part of
# it to a shell or evaluates it.
set -eu
log="${HOME}/.local/state/kirsch-patches.jsonl"
mkdir -p "$(dirname "$log")"
cat >> "$log"
printf '\n' >> "$log"   # the payload has no trailing newline
```

```toml
# ~/.config/kirsch/config.toml
[[hooks]]
name     = "record-patch"
event    = "patch_applied"
run      = ["record-patch"]
timeout  = "5s"
on_error = "warn"
```

`run` is an argument list, not a shell line. `record-patch` must be an executable file
on `PATH`, or `run` must give a path with a `/`. With `on_error = "warn"`, a failure of
the hook shows one warning line and the session goes on.

The log holds whole diffs. The model wrote them, and they may contain secrets that were in
the files. The log file's permissions follow your `umask`; the script does not set them.
Run `umask 077` first, or create the file with the mode you want, if the log must stay
private.
