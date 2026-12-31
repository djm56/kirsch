# Hooks

A hook is a command you configure that Kirsch runs at four points of a session: when a
session starts, after a patch is applied, after a command finishes, and when a session
ends. A hook receives a JSON description of the event. It can keep a log, run a check,
start a notifier, or, at the start of a session, add text to the model's instructions
and refuse commands.

This page is the reference: what a hook is, what it receives and what it may answer,
what happens when it fails, what you see, and how to use hooks safely. The keys that
configure a hook are in [`configuration.md`](configuration.md#hooks).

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
- `session_end` does not run:
  - when a `session_start` hook with `on_error = "block"` stopped the start;
  - for a session that a `/new` refused, or for a `/new` session whose blocking
    `session_start` hook a quit cut short;
  - when a SIGINT, SIGTERM or SIGHUP arrives while the `session_start` hooks run at start.
    The signal ends the start and Kirsch exits with the signal's own code. This holds even
    when the hooks had just finished as the signal arrived. In `kirsch run` it holds when
    a `session_start` hook is configured, and also when an output failure (Kirsch could
    not write its event stream) cuts a `session_start` hook short. With no `session_start`
    hook, a signal at that point takes the ordinary interrupted end of `kirsch run`, and
    `session_end` runs;
  - when SIGHUP arrives while the terminal UI runs. Nothing catches it there and the
    process ends at once. See [Known limits](#known-limits);
  - in a `kirsch run --shadow` run, which runs no hook at all.
- `/new` ends the current session and starts another. It runs `session_end` with the
  reason `new` for the old session, then `session_start` for the new one, with `resumed`
  set to `false`. `/new` exists only in the terminal UI.
- In `kirsch run`, `session_start` and `session_end` run too, and `session_end` uses the
  reasons `exit`, `error` and `cancel`. What picks each one there is in
  [the reasons](#the-session_end-reasons).

### The `session_end` reasons

The `reason` field of a `session_end` payload has one of six values. A hook should ignore
a value it does not know. The terminal UI and `kirsch run` pick the value differently,
so the table has a column for each.

| Reason | In the terminal UI | In `kirsch run` |
|---|---|---|
| `exit` | You quit with `/quit` or `/exit`. | The run ended with exit code 0, 2, 3 or 4, or with a start that a `block` hook stopped. (A start that a `block` hook stopped gets no `session_end`; the value is chosen anyway.) |
| `new` | You ran `/new`. The hook gets the old session's id. | Never: there is no `/new`. |
| `cancel` | You forced a quit with a double Ctrl+C. | A SIGINT, SIGTERM or SIGHUP stopped the run, whichever of the three. |
| `error` | Kirsch ended with an error after the session started. | The run ended with exit code 1 or 5 (any other failure, or a provider error), or the event stream failed (an output failure) and stopped the run. |
| `signal` | Kirsch was stopped with SIGTERM while the terminal UI ran. | Never. SIGTERM gives `cancel`. |
| `interrupt` | Kirsch was stopped with SIGINT sent from outside, such as `kill -INT`. When Kirsch's input is a terminal, which puts it in raw mode, the Ctrl+C key sends no signal in the terminal UI: it is Kirsch's own cancel and quit, and a forced quit gives `cancel`. When the input is not a terminal, Ctrl+C arrives as a real SIGINT and gives `interrupt`. | Never. SIGINT gives `cancel`. |

In `kirsch run` the reason is chosen from how the run ended before the hook starts, and
it is not changed afterwards. A signal that arrives while a `session_end` hook of a normal
end is running changes the exit code, not the `reason` that hook was given. A hook that
treats `cancel` as "the user forced a quit" will misread a `kirsch run` that was stopped
by SIGTERM.

## What a hook receives

- **Program lookup.** A first word of `run` with no `/` is looked up on Kirsch's own
  `PATH`, and a result that would come from the current directory is refused. A first
  word with a `/` is used as written, and a relative one is read from the working
  directory.
- **Working directory.** The repository root, the same path as `repo_root` in the
  payload. Under `--worktree` it is the worktree.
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
**untrusted** text. See the [security notes](#security-notes) before a hook passes any
of them on.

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
| `repo_root` | string | always | The absolute path of the workspace root. Under `--worktree`, the worktree. |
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

- Empty output, or output of only whitespace, is a success with no response. Whitespace
  here means the four characters JSON calls whitespace: space, tab, carriage return and
  line feed. Any other character, a no-break space for one, is not trimmed and makes the
  hook fail.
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
| The read-only state | A failed hook with `on_error = "block"` on `patch_applied` or `command_finished`, or on the `session_end` that a `/new` runs | Refuse more tools. It lasts until the process ends, and a `/new` does not clear it. A `session_end` at exit restricts nothing: there is nothing left to restrict, and once a quit has begun no failure sets the state. |

Everything else a hook prints on stdout is dropped. The reader has two fields and skips
the rest, so a hook cannot allow a command, approve a patch, change a patch level,
switch a model or an endpoint, or change what a tool is asked to do. What a hook prints
on stderr is not dropped, but it only becomes text in a warning line, a session-file
record and the debug log; see [When a hook fails](#when-a-hook-fails). A hook runs as
you, so a hook that is itself unsafe can do harm directly. This section is about what
Kirsch lets a hook change in Kirsch.

## When a hook fails

A hook fails when:

- it exits with a non-zero status, or is ended by a signal that Kirsch did not send;
- it runs longer than its `timeout`;
- Kirsch cannot start it: the program is not found, or is refused (a bare name that
  would come from the current directory), or the working directory is missing;
- Kirsch cancels it: a quit, a signal or the end of its session cut it off before it
  finished (a hook cut off by a quit is treated differently, see
  [What a failure shows](#what-a-failure-shows));
- for `session_start` only, its output is refused: it is over the 64 KiB cap, it is not
  one JSON object, or its `deny` list has an entry the policy parser refuses, more than
  64 entries or an entry over 256 bytes. See [Response fields](#response-fields-session_start).

Cancelling a turn (Esc) is not a failure. A `patch_applied` or `command_finished` hook
is not cancelled by it and runs to its end, and Kirsch waits for it, at most its
`timeout`.

### What a failure shows

Every failure shows one warning line, whatever `on_error` says:

```text
hook "gate" (patch_applied) failed: exit status 3: tests are red
```

The reason is `exit status N`, `timed out after <timeout>`, `could not start: <error>`,
`cancelled`, `output over the 64 KiB cap` or `invalid JSON: <error>`, or the text that
names a refused `deny` entry or limit. A hook that something outside Kirsch ended with a
signal shows `signal: killed` (or `ended by a signal` when the system gives no text).
After it comes the first line of the hook's
standard error, when there is one. Every control character in the line is shown quoted,
so no hook text can break the line, and the standard error part is cut after the
quoting to at most 120 bytes.

A hook that a quit cut off shows no warning and sets no read-only state: the process is
ending. Its `hook_ran` record, in the session file, says `cancelled`. Once a quit has
begun, no tool-side hook sets the read-only state, not even one that fails on its own (a
non-zero exit, say); it still shows its warning.

### What `on_error` changes

| Event | `warn` | `block` |
|---|---|---|
| `session_start` | The warning line, and the session goes on. A `deny` entry that parsed still applies, and the context of a failed response is never used. | The session does not start and Kirsch makes no model call. The hooks after the failed one do not run, and the context of the hooks before it is not applied. In the terminal UI, Kirsch prints the hook's warning line and then the refusal on standard error, and exits 1. In `kirsch run` the exit is 4. On `/new`, see below. |
| `patch_applied`, `command_finished` | The warning line, and the session goes on. | The session enters the read-only state, below. The patch is already written or the command has already run: Kirsch cannot take that back. The result the model reads says the session is now read-only and names the hook. |
| `session_end` | The warning line. | At exit there is nothing left to restrict, so only the exit code changes ([exit codes](#exit-codes-in-the-terminal-ui), and [exit codes](#exit-codes) for `kirsch run`). On the `session_end` that `/new` runs, the process goes on, so the session enters the read-only state. |

A `block` `session_start` hook that fails during `/new` makes Kirsch refuse the new
session and end the process with exit 1. The old session has already ended and is saved.
After the screen has gone, Kirsch prints `kirsch: new session refused by hook "<name>":
<reason>` on standard error. A quit that is already under way is never turned into this
exit: the quit goes on as a quit.

### The read-only state

While the session is read-only, Kirsch refuses every tool the model calls except
`read_file`, `list_files`, `search_code`, `git_status` and `git_diff`. The list names
what may run, so a tool added in a later release is refused until it is listed.
`git_commit` is not on the list, so a commit is refused like any other unlisted tool. A
refused call comes back to the model as a policy-denied result that names the hook, its
event and the reason.

- It lasts until the process ends. `/new` does not clear it, and nothing is written to the
  config. The first `block` failure sets it. A later `block` failure still shows its warning and
  writes its `hook_ran` line, but it neither changes the state nor announces it again.
- It shows as a `read-only` segment in the status bar and as one notice in each
  transcript, and `/hooks` has a line for it.
- The session file of the session where it was set holds a `read_only` line that names
  the hook, the event and the reason. So does the file of each new session that a later
  `/new` starts, so a session explains its own refusals.
- It covers the model's tools. It does not refuse what you do yourself, such as `/undo`.

### Time and size limits

- **Time.** Each hook has its `timeout`, counted from before the process starts. When it
  runs out, or when Kirsch cancels the hook, Kirsch kills the hook's whole process group
  with SIGKILL, with no earlier warning, and waits at most 500 ms for pipes that a
  leftover child still holds.
- **Output.** Kirsch keeps the first 64 KiB of stdout and the first 16 KiB of stderr and
  drops the rest. A hook is never blocked or killed for printing more. Only a
  `session_start` hook fails for stdout over its cap, because only its stdout is read.
- **One at a time.** Hooks run one after another, so a slow hook delays the ones behind
  it, and a `patch_applied` or `command_finished` hook delays the model's next step.

### Where a hook's standard error goes

- The warning line holds the first line, quoted and cut to 120 bytes.
- The `hook_ran` record in the session file holds the reason and then the first line, and
  the store cuts the whole text to 200 bytes.
- The debug log, when you have turned it on, holds up to 16 KiB of the standard error of
  every hook run, failed or not. See `SECURITY.md`.

A hook's stdout is read only for `session_start`. For the other events it is dropped, and
for `session_start` everything but the two response fields is dropped (see
[How a hook can only tighten](#how-a-hook-can-only-tighten)).

### Exit codes in the terminal UI

A hook changes the exit status of the terminal UI in these cases only:

| What happened | Exit |
|---|---|
| A `block` `session_start` hook failed at start. | 1 |
| A `/new` was refused by a `block` `session_start` hook. No `session_end` runs for the refused session. | 1 |
| A SIGINT, SIGTERM or SIGHUP arrived while the `session_start` hooks ran at start. The hook is killed first. | The signal's own code: 130, 143 or 129. |
| A SIGINT, SIGTERM or SIGHUP arrived while Kirsch ran its exit steps, which include the `session_end` hooks. The hook is killed first. | The signal's own code: 130, 143 or 129. |
| The program itself failed. A SIGINT sent from outside is such a failure. If a `block` `session_end` hook also failed, Kirsch prints that failure as its own line. | 1 |
| A `block` `session_end` hook failed and nothing above applies. Kirsch prints the failure on standard error after the screen has gone. | 1 |
| SIGTERM ended the program, and no `block` hook failed. | 0 |

When two of these meet at exit, the first of them in this order decides: a refused
`/new`, a signal during the exit steps, a failure of the program, a failed `block`
`session_end` hook. At start, a signal that arrives while the `session_start` hooks run
wins over a failed hook.

A SIGINT or SIGTERM that ends the program while its screen is up gives the `session_end`
reason `interrupt` or `signal`, but not its own exit code: the exit is 1 for the SIGINT
and 0 for the SIGTERM. The signal's own code is used only when the signal arrives while
hooks or the exit steps run. `kirsch run` has its own rules, below.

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

The hooks of the global config file need no trust. They run in the order described under
[What a hook is](#what-a-hook-is): the global file's hooks first, then the project's.

Until you trust the project, Kirsch ignores its hooks and says so:

- The start shows one notice that counts what was left out, for example
  `project files not trusted: run kirsch trust to use 1 hook from .kirsch`. `kirsch run`
  writes it as a `notice` line and never asks.
- `/hooks` lists each of them as `not taken: not trusted`, and `kirsch doctor` lists each
  with a warning, `ignored until kirsch trust`.
- When the project's `[[hooks]]` list is not valid, Kirsch ignores the whole list, trusted
  or not, with a warning that names the problem, and starts as usual.

Before it asks, `kirsch trust` lists each project hook on a line of its own: its name,
event, `on_error`, timeout and argument list, each argument quoted. You read the exact
command and whether a failure of it stops the session (`block`) or only warns.

A worktree made with `--worktree` is a separate root with its own trust, so running
`kirsch trust` in the main checkout does not cover it. Trust it with
`kirsch trust --workspace .kirsch/worktrees/<name>` (`kirsch trust --worktree` is
refused). Until then its project hooks are ignored, and the start notice counts them.

Trust holds only while the project's covered files are exactly as you trusted them: the
config, the commands and the agent profiles. A change of one byte in any of them, or a
file added or removed, untrusts the project's hooks until you run `kirsch trust` again.

Trust covers the text of the config, not the files a hook runs. A project hook such as
`["./tools/notify"]` runs a file from the repository, and an edit to that file after you
trusted the project is not seen. `kirsch doctor` warns when a project hook runs a file
inside the workspace (`trust does not cover that file`). See
[Security notes](#security-notes). The other rules are in
[`configuration.md`](configuration.md#hooks).

## What you see

- **A hook is running.** At start, before the screen is drawn, Kirsch writes one line per
  `session_start` hook on standard error, `kirsch: running hook gate (limit 5s)`. After
  that, the status bar shows `hook "gate": 41s left`: the hook's name and the time left
  of its `timeout`. During a `/new` the segment shows while Kirsch waits.
- **A hook failed.** One warning line in the transcript, as in
  [What a failure shows](#what-a-failure-shows). Warnings that come after the screen has
  gone (the ones from the exit steps) are printed on standard error as `kirsch: <line>`.
  The warnings and notices of the hooks that a `/new` runs appear in the new session when
  the `/new` finishes, not while it runs.
- **Context was added.** A card of one line, `context added`, with the names of the hooks,
  the size in bytes and a pointer to `/hooks`. It never holds the text itself.
- **`/hooks`.** A modal that lists every configured hook, global first and then project,
  each as `name  event  source  taken` or `not taken: <reason>`. It adds a line when the
  session is read-only, and then the context that the `session_start` hooks added,
  exactly as the model reads it, with its label and tag. The command exists only when at
  least one hook is configured, and it runs no hook.
- **Read-only.** A `read-only` segment in the status bar and one notice per transcript,
  for example `read-only: hook "gate" (patch_applied) failed: exit status 3. Patches
  and commands are refused until Kirsch exits; read tools still work.`
- **`kirsch doctor`.** A `hooks` line with the counts and one `hook` line for each hook,
  and it runs none of them. See [`configuration.md`](configuration.md#hooks).
- **The session file.** Each hook run adds one `hook_ran` line to the file of its
  session, and each entry into the read-only state one `read_only` line. A `hook_ran`
  line holds the hook's name, event and source, the exit code (-1 when there is none),
  the duration, and the reason, which is one line cut to 200 bytes. A `read_only` line
  holds the hook's name, its event and the reason. A hook that did not run because its
  session ended first has the reason `cancelled: session ended`. Neither line ever holds
  the payload or a hook's output.

  ```json
  {"v":1,"type":"hook_ran","name":"gate","event":"patch_applied","source":"global","exit_code":3,"duration_ms":212,"error":"exit status 3: tests are red"}
  ```

  ```json
  {"v":1,"type":"read_only","hook":"gate","event":"patch_applied","reason":"exit status 3"}
  ```

  With hooks configured, a session file that holds hook lines and no turns is kept, for
  instance after a start that a `block` hook stopped. The debug log is off unless you turn
  it on, so that file is the audit record of that start. `kirsch resume` still opens the
  last session that holds turns.

## Hooks in `kirsch run`

`kirsch run` runs the same hooks with the same payloads, with these differences:

- **Which events.** `session_start` and `session_end` run. `patch_applied` and
  `command_finished` run for each patch applied and each command run. A run has nobody to
  ask, so a patch or a command that needs approval goes ahead only when `--approve`
  names a policy file that allows it, and the `approval` field then says `policy-file`
  or `decider`. The session is always a new one, so `resumed` is `false`. There is no
  `/new`. A `--shadow` run runs no hook.
- **Where you see them.** A failure is a `notice` line, a running hook is a pair of
  `activity` lines, and added context is one `context_added` line with its `source`,
  `summary` and `bytes` and no text. With `--json` these are on standard output with the
  other event lines; without it, progress lines go to standard error. What a hook prints
  on its own standard output is never written to Kirsch's standard output, and the
  `hook_ran` line goes to the session file only. The read-only state writes a `read_only`
  line.
- **Trust.** The same gate as in the terminal UI. `kirsch run` never prompts: an untrusted
  project's hooks are ignored and a `notice` line says so.
- **A blocked start.** A `block` `session_start` hook that fails writes an `error` line of
  kind `hook_blocked`, then `session_ended` with the status `denied`. Kirsch makes no
  model call and exits 4. Any other failure to start exits 1.
- **Read-only.** A `block` failure of a `patch_applied` or `command_finished` hook puts
  the run in the read-only state. The run goes on, with the refused tool calls coming back
  to the model as policy-denied results, and its exit is 4 unless a more specific code
  below applies.
- **A hook's own standard error.** A hook that prints text on standard error and then
  fails can put the first line of that text, with unprintable characters quoted and cut to
  120 bytes, into a `notice` line, which with `--json` is on standard output. Kirsch's
  guarantee that the added context never reaches standard output covers the `context`
  field only, not what a hook prints on standard error.

### Signals and the end of a run

On the first SIGINT, SIGTERM or SIGHUP, `kirsch run` cancels the turn and waits at most 2
seconds for it to end. If it has not ended by then, or on a second signal, Kirsch cancels
its root context, and the run goes on to its end. `session_end` runs on this path too,
with the reason `cancel`, except when the signal cut a `session_start` hook short (see
[Events](#events)). A second signal of any of the three kills the running `session_end`
hook's process group, and Kirsch then waits up to about 2 seconds more for the hook: at
most 1 second for it to end, and, if it has not, another second for the hook runs to be
recorded after the root context is cancelled. That is not the whole extra wait. Once the
hook is done, the output stream is closed, and that can take up to 2 seconds more for the
remaining lines to be written (a second signal that comes during this step ends that
wait at once), then up to 15 seconds (5 seconds if the reader of standard output has
stopped reading) for the output to finish closing, and up to 2 seconds more for work still
in flight.

On the fallback path the lines that were still queued, such as the hook's `notice`, can
be lost, and the stream can end without `session_ended`. The hook still runs, and its
`hook_ran` line still reaches the session file.

### Exit codes

The exit code of `kirsch run` is the first of these that applies:

1. **A signal.** 130 for SIGINT, 143 for SIGTERM, 129 for SIGHUP, the first that came,
   whatever the hooks did.
2. **An output failure**, a write error on the event stream: 1.
3. **The run's own result.** In the order of precedence, 5 (provider error), 3 (budget),
   2 (maximum turns), 4 (a request was denied, or the run entered the read-only state), 1
   (any other failure), 0. A hook then adds:

   | A hook did this | Exit |
   |---|---|
   | A `block` `session_start` hook failed. | 4, whatever the run's own result. |
   | Any other start error. | 1 |
   | A `block` `session_end` hook failed, at a normal end. | A 0 or 1 becomes 4. 5, 3, 2 and 4 stay. |
   | The end of the run did not finish in its bound, no signal and no output failure, and a `block` `session_end` hook is configured. | A 0 or 1 becomes 4, even if that hook may have passed: Kirsch cannot tell and fails closed. |
   | The same, with no such hook. | Cancelling the root context can lose the `session_ended` line. When it is lost, the close reports lost lines, which turns 0 into 1. |

A failed `block` hook never turns a 5, 3 or 2 into 4. A `block` `session_end` failure
that a signal cut short counts as a failure, and the signal's code wins.

The end of a run has two forms. When a signal or an output failure stopped the run before
its normal end, Kirsch takes the interrupted end described above, and the `session_end`
reason is `cancel` for a signal and `error` for an output failure. Otherwise it takes the
normal end. A signal or output failure that arrives later, while the normal end runs,
does not change which end it is: the `session_end` hooks run as part of the normal end,
the reason stays what it was, and only the order above decides the exit code. The
interrupted end ignores the result of a `session_end` hook, because a signal's code and
exit 1 for an output failure outrank 4.

## Security notes

1. **The payload text is untrusted.** The `diff`, the `files` and the `argv` were written
   by the model. They can hold anything, shell syntax and file names that start with `-`
   or hold a newline included. A hook must never pass them to a shell or `eval`, never
   put them in a command line without a `--` before them, and never build a path from
   them without checking it. The example hook only copies its input.
2. **Read-only covers the model's tools, not your `/undo`.** The read-only state refuses
   what the model calls. `/undo` and the other things you do yourself run on your
   decision, and `/undo` fires no hook.
3. **A SIGHUP while the terminal UI runs can leave a tool-side hook running.** Nothing
   catches SIGHUP while the screen is up, so the process ends at once, no `session_end`
   runs, and a running `patch_applied` or `command_finished` hook, which has a process
   group of its own, is not killed. SIGINT and SIGTERM do not leave one behind: Kirsch
   kills it first. Keep tool-side hooks short, and safe to run twice.
4. **A quit kills a running tool-side hook, and a force quit never waits for one.**
   `/quit` and the double Ctrl+C cancel the hook's process group before Kirsch waits for
   anything else, including during a `/new`. The `session_end` hooks do run at exit and
   Kirsch waits for them, at most their timeouts. The screen is gone by then, so a Ctrl+C
   is a SIGINT: it kills the hook and ends Kirsch with exit 130. A quit also waits for
   other things: turns still in flight (up to 2 seconds), the hooks it has just killed
   (up to 1 second), and the tools while Kirsch closes. It waits as well for a running
   `/undo` restore, which is not a hook; with an undo running, the exit 130 after a
   Ctrl+C comes only once the restore has finished. See [`usage.md`](usage.md).
5. **A refused `/new` ends the process with exit 1.** When a `block` `session_start` hook
   fails on a `/new`, Kirsch refuses the new session and exits 1, as in
   [When a hook fails](#what-on_error-changes). The refused session's file holds only
   hook lines. It is kept as the record, and `kirsch resume` still opens your last
   conversation.
6. **`/new` while a command runs waits for that command's hooks.** The old session's
   `patch_applied` and `command_finished` hooks get at most 66 seconds in all: at most 65
   seconds, counted from when the turn has stopped, for the command's kill and the hooks
   to finish, and 1 second more to kill the hooks that have not. A `block` hook of them
   that fails or is cut off makes the new session read-only, and the new session shows
   that from its first screen.
7. **`/new` also runs the session hooks to their own timeouts.** It runs the old
   session's `session_end` hooks and then the new session's `session_start` hooks, one
   after another, each up to its own `timeout`. With many slow hooks, a `/new` can take
   minutes.
8. **The warnings of a `/new` come when it finishes.** The warnings and notices of the
   hooks that `/new` runs appear in the new session when `/new` finishes, not while it
   runs. The status bar names the running hook meanwhile.
9. **A quit during `/new` exits as a quit.** It is not turned into the refusal exit 1,
   and the hooks that `/new` was running are cancelled.
10. **In `kirsch run`, `session_end` runs on SIGINT.** The reason is `cancel`, also when
    the turn does not stop in time, and a second SIGINT kills the hook. See
    [Signals and the end of a run](#signals-and-the-end-of-a-run).
11. **Hooks run with your privileges and see your diffs and commands.** A hook is an
    ordinary process of your account with no sandbox. It can write anywhere you can, and
    can send what it receives anywhere. `patch_applied` hooks receive the whole diff, up
    to 1 MiB, and `command_finished` hooks receive the command line. Every hook receives
    your user name, your host name and the repository path.
12. **The environment filter works on names.** Kirsch removes the variables named under
    [What a hook receives](#what-a-hook-receives) and passes the rest. A secret in a
    variable with any other name still reaches every hook. Read a hook's credentials from
    a file.
13. **Trust covers a project hook's text, not the file it runs.** See
    [Project hooks and trust](#project-hooks-and-trust).

## Known limits

- **SIGHUP in the terminal UI.** Kirsch does not catch SIGHUP while the screen is up. The
  process ends at once, no `session_end` hook runs, and a running tool-side hook can be
  left running (note 3).
- **A warning can be lost at a quit.** A warning line that Kirsch had queued before it
  read the quit message, and that the screen had not drawn yet, can be lost. The window
  is not short: it covers the whole backlog of lines waiting to be drawn at the moment of
  the quit. The hook's `hook_ran` line in the session file is still the record.
- **A background process outlives a clean hook.** A hook that exits 0 and leaves a child
  process behind is a clean run. Kirsch waits at most 500 ms for the pipes the child
  holds and does not kill it.
- **Kirsch's own lines on standard error in `kirsch run` have no time limit.** Kirsch
  writes its error and progress lines to standard error with an ordinary write. In a
  plain `kirsch run` (no `--json`), if a start error is still waiting when the short
  flush of the progress lines has run out of time, Kirsch writes it to standard error
  directly. If the reader of standard error has stopped reading, such as a pipe that
  nobody drains, the write blocks and the run does not end. The same holds with `--json`
  for the lines Kirsch writes itself. Keep standard error drained.
- **The terminal UI's start writes to standard error with no time limit.** Before the
  screen is drawn, Kirsch writes `kirsch: running hook ...` for each `session_start` hook
  and, when the start fails, the warning lines, to standard error. A standard error that
  nobody reads can hold the start. This is a limit of its own and not the one above.
- **Trust does not cover the files a hook runs** (note 13).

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
