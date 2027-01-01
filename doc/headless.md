# Running Kirsch without a screen

`kirsch run` gives Kirsch one task, works on it with no terminal interface, and exits. Its standard output is meant for a program to read: with `--json` it is a stream of events, one JSON object per line. This page is the reference for whoever writes that program, such as a script, a scheduler or a harness that runs Kirsch on a task. It covers the flags and exit codes, the event stream and its schema, the approval file that answers what a run would otherwise ask, shadow runs, worktree runs and a short driver example.

Nobody is at the other end of a run to answer a question, so a run never asks one. Every request that needs an approval is refused unless an approval file answers it ([The approval file](#the-approval-file)).

## Running a task

```bash
kirsch run [flags] "task"
kirsch run [flags] --task-file <path>     # - reads standard input
kirsch run [flags] < task.txt
```

The task is the one argument, or the contents of `--task-file` (`-` means standard input), or, with neither, standard input. Give exactly one of the three. A task is refused when it is empty, when it is over 1 MiB, when a second argument follows it (quote the task), and when it would be read from a terminal. Flags come before the task, and `--` ends them, so a task that starts with `-` is written after `--`.

**Standard output and standard error.** With `--json`, standard output holds the event stream and nothing else, one JSON object per line ([The stream](#the-stream)). Without `--json`, standard output holds only the final report, which is the text of the last `text` event, so `kirsch run "task" > report.md` holds the report and nothing else. A shadow run adds its list of proposed patches after the report. In the plain form, one progress line for each notable event (a tool started, a notice, a warning, an error, a denied approval) and a closing line, `kirsch: <status> (exit <n>)`, go to standard error, each starting `kirsch: `.

Standard error is not a contract. The plain form is not a stable format, and `--json` is the contract. With `--json`, standard error still holds a few lines, for example `kirsch: approval file <path>` (the approval file's absolute path; the stream carries only a digest of the file), and `kirsch run: <error>` when a run fails to start. Their text can change. The absolute path of a `--worktree` is written to standard error only in the plain form (`kirsch: worktree <path>`); with `--json` it is in neither stream.

**A run that fails to start writes nothing to standard output.** A bad flag, an unreadable task or configuration, a refused approval file, a shadow run that may not start and a worktree that cannot be made each write one `kirsch run: <error>` line on standard error and exit 1 (a signal during a worktree create ends with the signal's code). No session has started, so there is no `session_started` and no `session_ended`: the exit code is the whole result. A consumer that sees an exit with an empty standard output treats it as a failure to start. A failure after `session_started` still ends with `session_ended`. A `session_start` hook with `on_error = "block"` that fails puts an `error` line of kind `hook_blocked` before it, and the run exits 4; a start the hooks could not finish for another reason, such as no open session, puts an `error` line of kind `session_start`, and the run exits 1. A `session_start` hook with `on_error = "warn"` that fails writes a `notice` line, and the run goes on. A failure to open the session store puts no `error` line in the stream: its message goes to standard error only, as `kirsch run: <error>`, the run exits 1, and `session_ended` carries the status `error` (`interrupted` when a signal came). The workspace lock never stops a run. When another Kirsch holds it, the run goes on with the `warning` line `another Kirsch is running here`; when it cannot be taken at all, with `lock unavailable — single-instance guard off`; when the data root cannot be found, with no line, and the session store then fails to open as well. While this Kirsch does not hold the lock an approval file approves nothing, so a run with a file that asks for any approval exits 4, unless a code that outranks it applies (5, 3 or 2; see the order under [Exit codes](#exit-codes)) ([`commit` in full](#commit-in-full), step 1).

**The settings a run reads.** No setting is specific to a run. A run reads the ordinary ones: `session.max_cost_usd` (`--budget-usd` overrides it, see [`[session]`](configuration.md#session)), `agent.max_tool_rounds` (`--max-turns` replaces it, see [`[agent]`](configuration.md#agent)), `provider.offline` (`--offline` turns it on, see [Offline mode](configuration.md#offline-mode)), [`[[hooks]]`](configuration.md#hooks) and [`[verify]`](configuration.md#verify).

### Flags

Flags go before the task.

| Flag | What it does |
| --- | --- |
| `--json` | Write the event stream to standard output, one JSON object per line. |
| `--max-turns <n>` | Stop after n tool rounds, from 1 to 200. It replaces `agent.max_tool_rounds` for this run. |
| `--budget-usd <n>` | Cap the session cost in US dollars. 0 means no cap. It overrides `session.max_cost_usd`. |
| `--agent <name>` | Use this agent profile. `none` means no profile. |
| `--model <name>` | Use this endpoint, or `endpoint/model`, as the main model. |
| `--task-file <path>` | Read the task from a file. `-` reads standard input. |
| `--workspace <path>` | The workspace root. It defaults to the enclosing Git repository. |
| `--offline` | Call only endpoints on this machine (loopback) and refuse the rest. |
| `--approve <path>` | The approval file that answers approval requests ([The approval file](#the-approval-file)). Given once, outside the workspace and outside every repository checkout. An empty path, and a second `--approve`, are refused. |
| `--shadow` | Propose patches and apply none ([Shadow runs](#shadow-runs)). Every command is refused and no hook runs. Without `--approve` every patch is denied, so none is proposed and the run exits 4. Given twice, it is refused. Not with `--worktree`. |
| `--worktree <name>` | Run in the git worktree `.kirsch/worktrees/<name>` on the branch `kirsch/<name>`, made when it does not exist. `auto` makes one with a generated name ([Worktree runs](#worktree-runs)). Not with `--shadow`. |
| `-h`, `--help` | Show the help and exit 0. |

`--worktree` takes a name, so a one-word task after `--worktree` is read as the name and creates a branch and a worktree. Kirsch removes neither one; remove them by hand with `git worktree remove` and `git branch -D`.

### Exit codes

The `status` of the `session_ended` line is the word in the second column.

| Code | Status | Meaning |
| --- | --- | --- |
| `0` | `done` | The run finished. |
| `1` | `error` | Any other failure: a usage or configuration error, a session that could not start, an output stream that failed or lost lines, a turn that ended in a way no other code names. |
| `2` | `max_turns` | The limit on tool rounds was reached. |
| `3` | `budget` | The cost cap was reached. |
| `4` | `denied` | A request was denied by policy, or a hook with `on_error = "block"` failed and caused the exit: a failed `session_start` hook (the run ends before any model call), a failed `session_end` hook, or a failed `patch_applied` or `command_finished` hook that put the run in a read-only state (the run goes on and only its exit code is 4). Which refusals count as a denial depends on whether there is an approval file: see [The denial count](#the-denial-count). |
| `5` | `provider_error` | The model provider failed. |
| `129` | `interrupted` | Interrupted by SIGHUP. |
| `130` | `interrupted` | Interrupted by SIGINT. |
| `143` | `interrupted` | Interrupted by SIGTERM. |

The code is the first of these that applies: a signal (the first one that came); then a failure of the output stream, which is 1; then the run's own result, in the order 5, 3, 2, 4, 1, 0. A run whose session did not start, or whose last events did not arrive in time, is 1 whatever the rest says (4 for a failed `block` `session_start` hook), and a 0 whose stream lost lines at the close is 1. A failed `block` hook can also turn a 0 or a 1 into 4, as [Exit codes in `kirsch run`](hooks.md#exit-codes) sets out.

## The stream

With `--json`, every line of standard output is one JSON object with three keys, and nothing else is ever written there:

```json
{"type":"session_started","seq":1,"data":{"session_id":"0f8e6d5c4b3a29180716253443526170","endpoint":"local","model":"example-model","version":"0.0.0","shadow":false}}
```

`type` names the event ([The event schema](#the-event-schema)), `seq` is the line's number, and `data` holds the event's fields. An event with no fields writes `"data":{}`.

**What the stream guarantees.**

- **Order.** One writer writes the lines, in order. `seq` starts at 1 and rises by one for each line, so a line lost on the way shows as a gap. A consumer that sees a gap knows lines were lost, and `session_ended.proposed` lets it check the count of proposals in a shadow run.
- **The ends.** `session_started` is the first line. The lines of the start follow it (the start's `notice` and `warning` lines, and the `activity` and `context_added` lines of `session_start` hooks, for example), then the turn. `session_ended` is the last line: whatever reaches the frontend after it is counted as lost and not written. A stream can also end with no `session_ended`: when the output stream fails, the frontend stops writing and the run exits 1, and a run that a signal cuts short can lose the lines still queued ([Signals and the end of a run](hooks.md#signals-and-the-end-of-a-run)). A consumer that reaches the end of its input with no `session_ended` treats the run as not finished cleanly, and the exit code still says how it ended.
- **It never hangs.** A write error, or a consumer that completes no line for a whole write timeout, stops the writing: nothing more is written, the run ends, and its exit code is 1.
- **Text is joined.** The deltas of one block of the model's reply are joined and written as one `text` line. A line ends when another event is written, or when a different block starts; the block then continues in a new `text` line with the same `block_id`. To read a whole block, join the `text` lines with equal `block_id` in `seq` order.
- **Strings are cleaned.** Every string is cleaned before it is written: terminal escape sequences are removed, CRLF becomes LF, and any other control character is replaced by `·`. Tabs and newlines are kept. A list with nothing in it is written `[]`, never `null`.
- **Nothing here answers an approval.** The stream is output only. A driver has no way to answer a request; the approval file is the only answer.

**The final report is the last `text` line.** The last `text` line of the stream holds everything the model wrote in its last block after the last other event, which is its closing reply, and that is the run's final report. It is what standard output holds without `--json`.

```json
{"type":"text","seq":31,"data":{"block_id":9,"text":"Both tests pass."}}
```

**Widths.** A string has no width limit, with six exceptions. The three tool targets, `tool_started.target`, `tool_target.target` and `tool_completed.target`, are one line each: a newline or a carriage return becomes a space, tabs are expanded, and each line of the original text is cut at 2000 columns with `⋯`. For a commit request, `approval_requested.description`, `approval_requested.subject` and `approval_requested.detail` are built piece by piece: each piece (the branch, a line of the message, a file's status, a file's path, a left-out path and its reason, a note) is cut at 2000 columns, and the fixed text around it is added after the cut. So each is one line, and a value can be longer than 2000 columns by its fixed text; a message of several lines is several elements of `detail`, not one string with newlines. Every other string field is written as given, after cleaning.

## The event schema

The section below lists every line type in the order the frontend writes them. It is generated from the event types by `scripts/headless-schema`, and a test fails when the text differs from the types, or from what the stream really writes. To change it, change the Go type and run `go generate ./scripts/headless-schema`.

Each type has the doc comment of its Go type as its description, as written, so the descriptions speak of Go names such as `ErrorKind`. The Go field column gives the name a description uses for each wire name. The Type column reads `integer`, `number`, `string`, `boolean`, `array of strings` or `object`; `elapsed_ns` is an integer of nanoseconds. Present says whether the key is always written (`always`) or can be left out (`sometimes`); only `worktree` can be. A nested object has a row for each member, with a dotted name. Fields that hold text a model, a tool or a repository wrote say so in the description. Some types carry `data` with no fields. `context_added` is written without the added lines, and a line that says `Not written` under a table names a field the stream leaves out on purpose. Three internal events, the model's reasoning text, the budget and the agent change, are never written. The six fields cut at a width are in [The stream](#the-stream).

<!-- BEGIN GENERATED: event-schema -->
<!-- Generated by scripts/headless-schema from the event types; do not edit by hand. Regenerate with: go generate ./scripts/headless-schema -->

### `session_started` (`event.SessionStarted`)

> SessionStarted opens a headless run's stream: which session this is, the endpoint and model it will use, and the version of Kirsch running it. The driver, not the app, sends it.

| Field | Go field | Type | Present | Notes |
| --- | --- | --- | --- | --- |
| `session_id` | `SessionID` | string | always |  |
| `endpoint` | `Endpoint` | string | always |  |
| `model` | `Model` | string | always |  |
| `version` | `Version` | string | always |  |
| `shadow` | `Shadow` | boolean | always | Shadow is true for a shadow run, in which patches are recorded as PatchProposed events and never applied. It is always written, false included. |
| `worktree` | `Worktree` | object | sometimes | Worktree names the linked worktree the run uses (m8-d5). It is nil, and the key is omitted, for a run with no worktree, so the line of such a run is what it was before the field existed. |
| `worktree.name` | `Worktree.Name` | string | always |  |
| `worktree.path` | `Worktree.Path` | string | always |  |
| `worktree.branch` | `Worktree.Branch` | string | always |  |
| `worktree.base` | `Worktree.Base` | string | always |  |
| `worktree.created` | `Worktree.Created` | boolean | always |  |

### `session_ended` (`event.SessionEnded`)

> SessionEnded closes a headless run's stream. Status says how the run ended and Turns how many turns it ran. Proposed is the number of PatchProposed events the run wrote, 0 outside a shadow run; a consumer that lost a line can compare it with the count it saw. The driver, not the app, sends it, after the last turn has finished.

| Field | Go field | Type | Present | Notes |
| --- | --- | --- | --- | --- |
| `status` | `Status` | string | always |  |
| `turns` | `Turns` | integer | always |  |
| `proposed` | `Proposed` | integer | always |  |

### `text` (`event.AssistantText`)

> AssistantText is one piece of the model's reply, whole, as a headless frontend writes it: the deltas of one text block joined together. BlockID is the AssistantTextDelta block it came from. A block can produce more than one AssistantText, when another event is written between two of its deltas; joining those in order gives the block. The last one written in a run holds the model's closing reply.

| Field | Go field | Type | Present | Notes |
| --- | --- | --- | --- | --- |
| `block_id` | `BlockID` | integer | always |  |
| `text` | `Text` | string | always |  |

### `tool_started` (`event.ToolStarted`)

> ToolStarted announces that the app has begun running a tool. ID is the app's number for this tool run and ties the event to the ToolTarget, CommandOutputChunk and ToolCompleted events that follow for the same run. Name is the tool's name and Target a one-line description of what it acts on (a file path, a command line), which can be empty when the model's call had not yet been received in full: a ToolTarget then supplies it. Both can hold text the model wrote.

| Field | Go field | Type | Present | Notes |
| --- | --- | --- | --- | --- |
| `id` | `ID` | integer | always |  |
| `name` | `Name` | string | always |  |
| `target` | `Target` | string | always |  |

### `tool_target` (`event.ToolTarget`)

> ToolTarget supplies the target of a tool run once the complete call is known. A provider's start event can carry the call's name and no input, so a ToolStarted sent at that point has an empty Target. ID is the one the ToolStarted carried. The app sends it only when it has a non-empty target to give, so a call whose input names none produces no ToolTarget.

| Field | Go field | Type | Present | Notes |
| --- | --- | --- | --- | --- |
| `id` | `ID` | integer | always |  |
| `target` | `Target` | string | always |  |

### `tool_output` (`event.CommandOutputChunk`)

> CommandOutputChunk is one piece of output from a command that is still running. ID is the run's ID from ToolStarted. Chunks are cut wherever the operating system cut the command's writes, so one can end in the middle of a character or a line. The complete output arrives in ToolCompleted.Content.

| Field | Go field | Type | Present | Notes |
| --- | --- | --- | --- | --- |
| `id` | `ID` | integer | always |  |
| `chunk` | `Chunk` | string | always |  |

### `tool_completed` (`event.ToolCompleted`)

> ToolCompleted reports that a tool run has finished, with its result already flattened to plain values. ID is the run's ID from ToolStarted. OK is false when the tool failed; ErrorKind then names the class of failure (it is a stable word to compare, not text for a person) and ErrorMsg describes it. Summary is a short result line and Content the tool's full output, which Truncated marks as cut short by the tool. Name and Target repeat what the run began with. Elapsed is how long the run took. Name, Target, Summary, ErrorMsg and Content can hold text a model or a command wrote.

| Field | Go field | Type | Present | Notes |
| --- | --- | --- | --- | --- |
| `id` | `ID` | integer | always |  |
| `name` | `Name` | string | always |  |
| `target` | `Target` | string | always |  |
| `ok` | `OK` | boolean | always |  |
| `summary` | `Summary` | string | always |  |
| `content` | `Content` | string | always |  |
| `truncated` | `Truncated` | boolean | always |  |
| `error_kind` | `ErrorKind` | string | always |  |
| `error_msg` | `ErrorMsg` | string | always |  |
| `elapsed_ns` | `Elapsed` | integer | always |  |

### `approval_requested` (`event.ApprovalRequested`)

> ApprovalRequested says the app needs an answer before it goes on: a tool wants to run a command, apply a patch or make a commit, or the agent is repeating a call. ID identifies the request and is what the answer refers to. ToolID is the run it belongs to when it belongs to one, and zero otherwise. Kind is "command", "patch", ApprovalKindCommit or ApprovalKindLoop. For a commit, Description is the title ("Commit N files to &lt;branch&gt;"), Subject is "N files to &lt;branch&gt;" and Detail holds the message, the files, the files left out and the fixed notes, as the card shows them. In general Description is a short description of what is asked (a command's may span more than one line), and Subject a short form of what is asked (for example "2 files changed", or the start of a command line).
>
> Detail is further lines the app worked out for a person to read when they expand the request, such as a patch's files or a command's description and arguments. For a command, Argv is the full argument vector and GrantScope the prefix a session grant would cover; both are empty for a patch. CanApproveForSession says whether a session grant may be offered at all. For a patch, DiffFilename, DiffLines, DiffAdded and DiffRemoved describe the first file only: DiffLines are its hunks from the "@@" line on, with no "diff --git", "---" or "+++" header, and the counts are its added and removed lines.

| Field | Go field | Type | Present | Notes |
| --- | --- | --- | --- | --- |
| `id` | `ID` | integer | always |  |
| `tool_id` | `ToolID` | integer | always |  |
| `description` | `Description` | string | always |  |
| `kind` | `Kind` | string | always |  |
| `can_approve_for_session` | `CanApproveForSession` | boolean | always |  |
| `subject` | `Subject` | string | always |  |
| `detail` | `Detail` | array of strings | always |  |
| `grant_scope` | `GrantScope` | string | always |  |
| `argv` | `Argv` | array of strings | always |  |
| `diff_filename` | `DiffFilename` | string | always |  |
| `diff_lines` | `DiffLines` | array of strings | always |  |
| `diff_added` | `DiffAdded` | integer | always |  |
| `diff_removed` | `DiffRemoved` | integer | always |  |

### `approval_denied` (`event.ApprovalDenied`)

> ApprovalDenied records that a headless frontend refused an ApprovalRequested without asking anyone. ID is the request's ID, Source says who refused it (the value of an ApprovalSource: "policy-file" or "decider") and Reason says why. It is written after the request it answers, so a consumer reads a request and then its answer.

| Field | Go field | Type | Present | Notes |
| --- | --- | --- | --- | --- |
| `id` | `ID` | integer | always |  |
| `source` | `Source` | string | always |  |
| `reason` | `Reason` | string | always |  |

### `approval_granted` (`event.ApprovalGranted`)

> ApprovalGranted records that a headless frontend approved an ApprovalRequested once, without asking anyone: the counterpart of ApprovalDenied, so a consumer reads every request followed by exactly one answer line. ID is the request's ID, Source says who approved it (the value of an ApprovalSource) and Reason says why. A frontend writes it only after the line is queued, and an approval whose line cannot be queued is denied instead.

| Field | Go field | Type | Present | Notes |
| --- | --- | --- | --- | --- |
| `id` | `ID` | integer | always |  |
| `source` | `Source` | string | always |  |
| `reason` | `Reason` | string | always |  |

### `notice` (`event.Notice`)

> Notice is a one-line message from the app about the session, such as a setting that changed or a turn that was cut off. It is not model output.
>
> BeforeTool is optional. When it is the ID of a ToolStarted already sent, the notice belongs just ahead of that tool's run; when it is zero, the notice belongs at the end of what has been sent so far. The cut-off notice uses it: the app learns why a reply stopped only at the end of the message, after the message's tool runs have started.

| Field | Go field | Type | Present | Notes |
| --- | --- | --- | --- | --- |
| `text` | `Text` | string | always |  |
| `before_tool` | `BeforeTool` | integer | always |  |

### `warning` (`event.StatusWarning`)

> StatusWarning reports a condition that stays true for the whole session and that the operator should keep in view, such as another Kirsch running in the same project. Text says what it is. Unlike a Notice, it is not tied to a point in the turn.

| Field | Go field | Type | Present | Notes |
| --- | --- | --- | --- | --- |
| `text` | `Text` | string | always |  |

### `error` (`event.Error`)

> Error reports an infrastructure failure: something in Kirsch or the connection to the model broke, as opposed to a tool failing in a way the model could handle. Kind classifies it, Message says what happened in one line and Detail carries any further text.

| Field | Go field | Type | Present | Notes |
| --- | --- | --- | --- | --- |
| `kind` | `Kind` | string | always |  |
| `message` | `Message` | string | always |  |
| `detail` | `Detail` | string | always |  |

### `turn_error` (`event.TurnError`)

> TurnError reports that a request ended with a failure. Kind is a plain word. "max\_turns\_exceeded" is a turn that started and failed. "busy", "config", "auth", "session\_store" and "provider" are a request refused before any turn began. "context\_overflow" is both: the app sends it before the turn starts when compaction cannot make the request fit (or fails), and inside a turn when the provider reports the overflow. Message says what happened in one line and Detail carries any further text. It is the last event of the turn or request that ended this way, except that a failure to flush the session log can send an Error after it.
>
> So a TurnError is not one per started turn, and its Kind does not always say whether a turn started. A consumer that counts turns must not count them from TurnComplete, TurnError or TurnCancelled events by kind. The app numbers a turn when it starts, at the point it records the turn's start in the session log, and that count is the one to use.

| Field | Go field | Type | Present | Notes |
| --- | --- | --- | --- | --- |
| `kind` | `Kind` | string | always |  |
| `message` | `Message` | string | always |  |
| `detail` | `Detail` | string | always |  |

### `turn_complete` (`event.TurnComplete`)

> TurnComplete reports that the app is idle again after a request that ended without an error or a cancel. It has no fields. It ends a turn that ran to the end, the reply and the tool runs having been reported as they happened. It also ends a request the app refused before any turn began, when the cost cap is reached: a Notice then TurnComplete, and no turn started. It is the last event of the turn or request that ended this way, except that a failure to flush the session log can send an Error after it.

No fields; data is {}

### `turn_cancelled` (`event.TurnCancelled`)

> TurnCancelled reports that a request was cut short on request. It has no fields. It ends a turn that was cancelled while it ran, or that stopped because the user rejected a repeated call (a Notice comes first), and it also ends a compaction that was cancelled before the turn began. It is the last event of the turn or request that ended this way, except that a failure to flush the session log can send an Error after it.

No fields; data is {}

### `usage` (`event.Usage`)

> Usage reports the tokens one model call used: those sent, those received, and the portions of the input read from and written to the provider's prompt cache. The app sends one each time the provider reports usage for a call.

| Field | Go field | Type | Present | Notes |
| --- | --- | --- | --- | --- |
| `input_tokens` | `InputTokens` | integer | always |  |
| `output_tokens` | `OutputTokens` | integer | always |  |
| `cache_read_tokens` | `CacheReadTokens` | integer | always |  |
| `cache_write_tokens` | `CacheWriteTokens` | integer | always |  |

### `session_usage` (`event.SessionUsage`)

> SessionUsage reports cumulative token and cost totals for the session so far.
>
> CostState is "unknown" (no pricing figures), "flat" (a subscription) or "per\_token" (charged by the token). CostUSD means something only for "per\_token", where it is the sum of each call priced at its own model's rates.
>
> ModelKnown says whether the current model is in the model table. It is a separate signal from CostState: a known model can have unknown pricing, and only an unknown model runs on the conservative budget. Its zero value reads as unknown.

| Field | Go field | Type | Present | Notes |
| --- | --- | --- | --- | --- |
| `tokens_in` | `TokensIn` | integer | always |  |
| `tokens_out` | `TokensOut` | integer | always |  |
| `cache_read` | `CacheRead` | integer | always |  |
| `cache_write` | `CacheWrite` | integer | always |  |
| `cost_usd` | `CostUSD` | number | always |  |
| `cost_state` | `CostState` | string | always |  |
| `model_known` | `ModelKnown` | boolean | always |  |

### `model_changed` (`event.ModelChanged`)

> ModelChanged reports that the session now uses another main endpoint and model. Endpoint is the endpoint's name, Model the model's id and ContextWindow the model's context size in tokens.

| Field | Go field | Type | Present | Notes |
| --- | --- | --- | --- | --- |
| `endpoint` | `Endpoint` | string | always |  |
| `model` | `Model` | string | always |  |
| `context_window` | `ContextWindow` | integer | always |  |

### `compacting` (`event.Compacting`)

> Compacting reports that the app is summarising the conversation to free context. It has no fields and is sent before the model call that does the summary begins; SessionCompacted follows when it succeeds.

No fields; data is {}

### `compacted` (`event.SessionCompacted`)

> SessionCompacted reports that the conversation was summarised and replaced by the summary. It has no fields.

No fields; data is {}

### `activity` (`event.Activity`)

> Activity tells a frontend that something the app is doing is running, or has stopped. Kind says what sort of activity (for example "hook"), Label names this one (the hook's name, say) and Active is true while it runs and false when it is over, which clears it.

| Field | Go field | Type | Present | Notes |
| --- | --- | --- | --- | --- |
| `kind` | `Kind` | string | always |  |
| `label` | `Label` | string | always |  |
| `active` | `Active` | boolean | always |  |

### `context_added` (`event.ContextAdded`)

> ContextAdded reports that extra context was put in front of the model by something other than the operator. Source says where it came from (for example "hook:name"), Summary is the one line a frontend shows, Bytes is its size and Lines is the added text itself, for a frontend that offers a view of it.

| Field | Go field | Type | Present | Notes |
| --- | --- | --- | --- | --- |
| `source` | `Source` | string | always |  |
| `summary` | `Summary` | string | always |  |
| `bytes` | `Bytes` | integer | always |  |

Not written: `lines`

### `read_only` (`event.ReadOnly`)

> ReadOnly reports that the session entered or left a read-only state, in which the app refuses changes. Active is true on entering and false on leaving; Reason says why. Source names what caused it (for a hook, the hook's name) and Event names the event it was handling (for a hook, \`patch\_applied\`). Both are empty when the sender has no more to say than Reason.

| Field | Go field | Type | Present | Notes |
| --- | --- | --- | --- | --- |
| `active` | `Active` | boolean | always |  |
| `reason` | `Reason` | string | always |  |
| `source` | `Source` | string | always |  |
| `event` | `Event` | string | always |  |

### `patch_proposed` (`event.PatchProposed`)

> PatchProposed records a patch a shadow run validated, had approved and did not apply. N is the proposal's number in the run, from 1. Call is the provider's id for the apply\_patch call, empty when unknown. Description is the model's description of the patch. Paths, Ops, OldPaths and AfterSHA256 hold one entry per change, in patch order: the workspace-relative path, the operation ("create", "modify", "delete" or "rename"), the rename source or "", and the SHA-256 of the content the change would leave or "" for a delete. Added and Removed count the diff's added and removed lines. Moves has one text per hunk applied away from its declared position. Overlaps holds the numbers of the earlier proposals that touch a file this one touches, each as a decimal string, because an event holds no list of ints. Diff is the diff the model sent, as the frontend writes it: scrubbed of terminal escapes, with CRLF turned into LF and other control characters replaced, so it equals the exact diff only when the diff held none. DiffBytes and DiffSHA256 are the size and SHA-256 of the exact diff, so a consumer that finds the hash of Diff differs reads the exact diff from the session file. Every field is always written. The app sends it after the session file holds the line.

| Field | Go field | Type | Present | Notes |
| --- | --- | --- | --- | --- |
| `n` | `N` | integer | always |  |
| `call` | `Call` | string | always |  |
| `description` | `Description` | string | always |  |
| `paths` | `Paths` | array of strings | always |  |
| `ops` | `Ops` | array of strings | always |  |
| `old_paths` | `OldPaths` | array of strings | always |  |
| `after_sha256` | `AfterSHA256` | array of strings | always |  |
| `added` | `Added` | integer | always |  |
| `removed` | `Removed` | integer | always |  |
| `moves` | `Moves` | array of strings | always |  |
| `overlaps` | `Overlaps` | array of strings | always |  |
| `diff` | `Diff` | string | always |  |
| `diff_bytes` | `DiffBytes` | integer | always |  |
| `diff_sha256` | `DiffSHA256` | string | always |  |

### `nudge` (`event.Nudge`)

> Nudge says a turn ended with text only while applied patches had no command run after them (m8-d8). Reason names the case and is always "unverified\_patches" today. Patches is how many patches were applied since the last command that ran to an exit, 1 or more. Command is the argv of the operator's configured test command (the global \[verify\] test\_command), or an empty list when none is set. Every field is always written. It is a note for the person or the consumer of a run: nothing runs, no model turn starts and no exit code changes because of it, and the model is not told it was sent. It arrives after the reply's final text and usage and before TurnComplete. The text a frontend shows for it is the frontend's own; the event carries facts only.

| Field | Go field | Type | Present | Notes |
| --- | --- | --- | --- | --- |
| `reason` | `Reason` | string | always |  |
| `patches` | `Patches` | integer | always |  |
| `command` | `Command` | array of strings | always |  |

<!-- END GENERATED: event-schema -->

## Approvals

Whatever asks for an approval in a run, whether a command, a patch, a commit or a repeated call, is written as an `approval_requested` line and then as exactly one answer, `approval_granted` or `approval_denied`. The answer carries the same `id`, the `source` that answered and the `reason`. The `kind` of the request is `command`, `patch`, `commit` or `loop`. A commit is a request of kind `commit` and adds no event type.

The stream cannot answer a request. The approval file is the only answer, and a request it does not answer is denied.

## The approval file

**What a run does with and without a file.** Without one, every approval request is denied, with the source `decider` and the reason `no approval policy (headless default)`, and a run in which any approval was refused exits 4. With `--approve <path>` the file answers. Anything it does not answer is denied with the source `policy-file` and a reason that says why, such as `not approved by the approval file`. A request of kind `loop` (the agent repeating a call), or of any kind other than command, patch and commit, is denied first, with a reason that starts `not answered by the approval file` (`not answered by the approval file: repeated call` for a loop). A command, a patch or a commit is then denied while the file approves nothing ([`commit` in full](#commit-in-full), step 1: the lock, a stricter agent profile, a cancel). After that, a request the file has no key for is denied only once the checks before the key have passed, and each reason below is the one it gets then:

- **A command** with no `commands.allow` entry still goes through the code-running forms, `paths_deny` and the matcher (How a command is decided, under [Keys](#keys)), and is denied with `not approved by the approval file: ` and the matcher's reason, or `denied by the approval file: ` and the reason of a deny entry.
- **A patch** is first bounded (256 files, 4096 bytes of path), then described (each path resolved, lines counted) and checked for two changes to one file. Then a file with no `[patches]` table gives `not approved by the approval file: the file has no [patches] table, so it approves no patch`, and `patches.level = "ask"` gives `not approved by the approval file: patches.level is "ask", so the file approves no patch`.
- **A commit** with no commit payload is denied first, then one past the bounds (256 files, 4096 bytes of path), and then a file with no `commit = "allow"` gives `not approved by the approval file: commit is not allowed (the file has no commit = "allow")`.

A file never grants a session-wide approval: each answer approves that one request.

**The stream lines of an approval.** An `approval_requested` line, then exactly one of `approval_granted` or `approval_denied` with the same `id`, `source` and `reason`. A request the frontend could not record is denied with the source `decider` and the reason `approval not recorded: <cause>`, and no `approval_granted` line is written for it, so no approval is ever unrecorded. Two runs that refuse the same thing can exit differently: see [The denial count](#the-denial-count).

### Keys

A file is TOML with four top-level keys, in lower case. Any other key, or a key in another case, refuses the file, and so does a value of the wrong type.

| Key | What it is | Conditions and limits |
| --- | --- | --- |
| `commands.allow` | The command patterns the file approves. | Each entry has the form of a `policy.allow` entry of the config ([Allow entries and project trust](configuration.md#allow-entries-and-project-trust)). A refused entry refuses the whole file, and the error names its position and never its text. |
| `commands.deny` | The command patterns the file refuses. | Each entry has the form of a `policy.deny` entry of the config ([Deny entries](configuration.md#deny-entries)). A command a deny entry matches is refused whatever the allow entries say. The config's own deny entries also apply. |
| `patches.level` | How much of a patch the file approves: `ask`, `edits`, `files` or `all`, exactly as written. | Required when `[patches]` is present. `ask` approves no patch. `edits` approves a patch that only changes existing files, `files` also new files (a delete and a rename are refused), and `all` every operation. Above `ask` it needs `patches.paths`. |
| `patches.paths` | The globs a patch may touch. | Required, and not empty, above `ask`. `["**"]` is the whole workspace: an empty list never means that. |
| `patches.max_lines` | The most changed lines in one patch. | An integer from 1 to 10000. The default is 200. |
| `paths_deny` | Globs no command and no patch may touch. | Applied to every element of a command and to its working folder, and to every path of a patch or a commit. |
| `commit` | Approves a `git_commit` request. | The string `"allow"` exactly, in lower case; any other value or type refuses the file. It applies only to a run that created its own `--worktree`, on its own `kirsch/<name>` branch, and never on a protected branch. The commit lists at least one file and at most 256, each path at most 4096 bytes and none matching `paths_deny`. The full order of the checks is in [`commit` in full](#commit-in-full). |

**What the file replaces.** A run with a file does not use the config's `policy.allow` entries, its patch level, its auto paths or its size cap: the file replaces them. The config's deny entries, the deny entries a `session_start` hook returns, and the config's patch ask paths still apply.

**How a command is decided.** In order, the first failure is the denial. An empty command or argument, or an absolute working folder, is denied. A code-running form is denied (warnings 3 and 4 below). `paths_deny` is applied to the working folder and to every element. Then the entries decide: a deny entry, a shell or runner, a command that cannot be split, and any part that no allow entry matches are denials. A patch is denied in the same way where the config would ask a person: a mode change, a path under `.kirsch` or `.git`, a config ask path or one of Kirsch's built-in build and CI files, a path outside `patches.paths`, a patch over `max_lines`, two changes to one path, and any operation the level does not cover.

**Limits.** A file is at most 64 KiB. A list holds at most 256 entries, and an entry is at most 512 bytes with no control character. `patches.max_lines` is from 1 to 10000. A NUL byte, invalid UTF-8, a TOML syntax error (a duplicate key included) or a value of the wrong type refuses the file. An error names a position and a fixed reason, and it never repeats a value from the file.

**A file that approves nothing is refused.** It needs a `commands.allow` entry or a `patches.level` above `ask`. A file whose only key is `commit` is refused.

### Warnings

Read these before you copy an example. They are the limits of the approval file, stated as the code has them.

- **The file is not a sandbox.** An allowed command runs whatever code it runs: `go test ./...` runs the tests the agent has just written. The same holds of a `deny` entry in the config. No list of commands is complete.
- **An approved patch plus an allowed command that runs repository code lets the agent run code it wrote, with no person present.** The built-in ask list for build and CI files narrows this and does not remove it.
- **An entry such as `go test *` lets the agent choose the flags, and a flag that names a program to run, such as `-exec` or `-vettool`, is refused for every command.** `go test -exec <program>` and `go vet -vettool=<program>`, which run a program of the agent's choice, are refused: the flag names `exec`, `execdir`, `ok`, `okdir`, `vettool`, `toolexec`, `extld` and `extar` are matched after one or two dashes on every argument after the command word, whatever the command is. The list was written from each tool's own help, and Kirsch's authors did not run it against each tool. The risk that remains is a flag the list does not name, and what the next two warnings say: an entry for a program that runs what it is told.
- **The list of refused code-running forms guards against known spellings, and it is not a complete list.** Besides the flags above it holds forms for `git`, `tar`, `rsync` and `go`. It does not cover `sed`'s `e` command, `awk`'s `system()`, a `perl` or `python` one-liner, `make`, a package manager's scripts, a Go command whose program name is not exactly `go`, or a program armed by a file it reads. An entry for such a program is as open as one for a shell. A false denial is the cost: an argument that only looks like a listed form, such as `--check`, is refused through the abbreviation rule.
- **The file's author owns every entry.** An entry for any program that runs what it is told, such as an interpreter, a build or task runner, a package manager, `find`, `git` with a trailing `*`, `tar`, `rsync`, `sed` or `awk`, approves running whatever the agent supplies.
- **`paths_deny` guards the paths named on the command line, not what a program reads by itself.** Repository-wide readers approved by an allow entry, such as `git log -p`, `git show HEAD`, `git diff HEAD~5`, `git grep x`, `git archive HEAD` and `git stash show -p`, print the contents and the history of a denied folder, from the workspace root and from any working folder the folder test lets through (a working folder that is the denied folder, or inside it, is denied, and so, for a glob with a folder root, is a working folder other than the workspace root that holds the denied folder).
- **A search of the working folder with no path word** (`rg x`, `grep -r x`, `find -name k`, `du -a`, `ls -R`) is approved from a working folder that is the workspace root even when a glob has a folder root. From another folder that holds a denied folder it is denied for a glob with a folder root, and for a glob without one it is denied only when the working folder is the denied folder or inside it.
- **`paths_deny` has other named limits for commands:**
  - a program that opens paths on its own: `go test ./...` reads any file, a build tool follows a link the workspace holds, and a program reads its own configuration or an include file;
  - a path inside a word in another form: only the parts after `=`, `:`, `@` and `,`, after a two-character `-X` prefix and, for a word with a single dash, from its first `/`, are read, so `tar -cCsecrets -f o.tgz k` is not read as `secrets`;
  - a word read from the folder another word names, such as `tar -C dir`, `git -C dir` and `make -C dir`;
  - a glob with no folder root, such as `**/*.pem` or `**/secrets/**`, which the test of a folder that holds a denied folder cannot catch: write a folder root where one exists.
- **A patch or a commit is bounded before the globs are read.** More than 256 files, or a path of more than 4096 bytes, is denied with a fixed reason, whatever the globs say. A generated patch of more than 256 files is refused falsely.
- **The location rule recognises a checkout by its repository marker, and a working tree can lack one:** a `core.worktree` or `--work-tree` layout (a bare-repository dotfiles setup), a project unpacked from an archive with no version control, and a version-control system not on the marker list. With `--workspace <top>/sub` in any of them, a file elsewhere under `<top>` but outside a folder named `.kirsch` is accepted. Two more limits of the same walk: a bind mount or similar alias of a repository subfolder (the same folder reached by a second path, with no marker in the aliased folder itself) is not seen, and a folder renamed between the check of the open file and the walk of the names above it is not seen. These are stated limits, not closed cases.
- **Keep the file read-only, in a folder no run writes.** An approved command can write anywhere its user can, so it can edit the file, and the next run reads the edit. The start notice carries the first 12 hex digits of the file's SHA-256, `approval file loaded: ..., sha256 <12 hex>`, so a harness log records what governed the run.
- **A denial counts toward exit 4 only for some refusals when there is no file.** See [The denial count](#the-denial-count).

### The denial count

With `--approve`, or with `--shadow`, every refusal counts toward exit 4: a command a config deny entry matches, a working folder or a patch path the workspace refuses, and every command in a shadow run are counted whatever source refused them. No `approval_denied` line is written for them, because they have no request `id`.

Without a file, and not in a shadow run, a refusal of that kind writes no `approval_denied` line and does not make exit 4. A denial that reaches the approval decision does count: with no file, every request is denied there. So two runs that refuse the same thing can exit differently.

### `commit` in full

With a file, a commit request goes through the checks below, in this order. Steps 1 to 4 stop at the first that fails, and step 5 always runs after the decision. Step 1 returns its denial at once, and nothing after it runs. Steps 2 to 4 produce the decision: the first of them that fails gives a denial, and no later one of the three runs. Step 5 then runs before the decision is tested, so a commit that steps 2 to 4 already denied still goes through step 5. The reason a denied commit carries is therefore step 1's; or step 5's, when the lock, the agent profile or the cancel state changed while the decision ran, which replaces the decision's reason; or else the reason of the one of steps 2 to 4 that failed.

1. **The file approves nothing right now.** This Kirsch does not hold the workspace lock, a stricter agent profile is in use, or the turn or the run is cancelled. The reason is `not approved by the approval file: ` plus the cause.
2. **No commit payload.** The reason is `not approved by the approval file: the commit request carries no commit`.
3. **More than 256 files, then a path longer than 4096 bytes.** A denial before the decider reads any of it.
4. **The decider,** in its own order. The file has no `commit = "allow"`. The run is not a Kirsch worktree: a worktree is set, this run created it, the commit's branch is the worktree's branch and starts `kirsch/`. The main checkout, a branch you made, a worktree you made by hand and a worktree the run reused are all denied, and so is an empty branch. The branch is `main`, `master`, `staging`, `development` or `develop`, in any case. The commit lists no file. A file has an empty path, an absolute path or a `..` part, or matches `paths_deny`. Two of these reasons quote the path, cut to 80 bytes and escaped: an absolute path or a `..` part (the path and `cannot be placed in the workspace`), and a `paths_deny` match (the path and the glob). Every other reason is fixed text.
5. **The file approves nothing after the decision,** because the decision read the disk. It is step 1 again. It runs whatever steps 2 to 4 answered, an allow or a denial, and when it fails its reason replaces the decision's.

**The one exception.** A panic that reaches the approval's own recovery is a denial with the fixed reason `not approved by the approval file: the decision failed`, and step 5 does not run after it. A panic inside the decider is caught there with the same reason, and step 5 still runs.

Without a file there is no order to state: every request, a commit included, is denied by the frontend's default, with the source `decider`. A denied commit exits 4. The start notice says `commit allow` whenever the file has the key, also in a run that cannot use it. The rules of the tool itself, such as what is left out of a commit, hooks and signing, are in [Committing](usage.md#committing).

### Where the file may live

The loader refuses a file inside the workspace, inside any folder that holds a repository marker (the main checkout of a linked worktree included), inside any folder named `.kirsch`, a symbolic link, a folder or a device, a file with a second hard link, and every file on a platform where it cannot make all of these checks. The path is read once, relative to the current folder as `--task-file` is, and given once. Three errors name the location refusals, and each gives a fixed reason:

- `lies inside the workspace; keep the approval file outside it, where the run cannot reach it`
- `lies inside a folder named .kirsch, which holds content a repository supplies`
- `lies inside a folder that holds a repository (<marker>); keep the approval file outside every checkout`, which names the marker it found

The examples on this page give the file as `"$policy"` or as `~/kirsch-approve.toml`, which is outside any repository unless your home folder is itself a checkout. The limits of the rule and the advice to keep the file read-only are in [Warnings](#warnings).

### Examples

A file that approves one command, approves patches up to `edits` under `src/**`, and refuses `secrets/**`:

```toml
# Kept outside every repository, and read-only.
# The entries are exact. An entry with a trailing " *" would approve more than it shows.
paths_deny = ["secrets/**"]

[commands]
allow = ["go test ./..."]

[patches]
level = "edits"
paths = ["src/**"]
```

A file that lets a run commit. It also carries one command, because a file whose only key is `commit` approves nothing:

```toml
# Used with a run that creates its own worktree: kirsch run --worktree t1
commit = "allow"

[commands]
allow = ["go test ./..."]
```

Used with `kirsch run --json --approve ~/kirsch-approve.toml --worktree t1 -- "task"`.

#### A file the code refuses

```toml
commit = "allow"
```

It has no `commands.allow` entry and no `patches.level` above `ask`, so it approves nothing, and Kirsch refuses it.

## Shadow runs

`--shadow` makes a run propose and not apply. A patch is validated in memory, goes through the same approval as in any run, and is recorded as a `patch_proposed` line with its full diff. Every command is refused, no hook runs, `git_diff` is refused, and the git reads are the read-only form. The final report lists the proposals. The run changes nothing in the workspace or its repository.

- **Start.** `session_started` carries `shadow: true`, and two `notice` lines say so: `shadow run: patches are proposed and not applied, commands are refused, hooks are not run`, then, when there is no approval file, a second one that says every patch is denied. The run does not start when the data root or the debug log lies inside the workspace, the repository's git directory or its common directory: a shadow run writes its session and logs outside the repository.
- **Patches.** Without `--approve` every patch is denied, so none is proposed and the run exits 4. Pass `--approve` with a file that answers patches ([Keys](#keys)). Each proposal is a `patch_proposed` line, and `session_ended.proposed` is the number the run recorded, so a consumer that lost a line can compare it with the count it saw.
- **Commands and other tools.** A refusal is a `tool_completed` line with `ok` false and `error_kind` `policy_denied`, and its text starts `shadow mode: `. The refusal of a command says no command can be proved read-only.
- **Exit 4.** A refusal counts toward exit 4 whether or not there is a file ([The denial count](#the-denial-count)), so a harness that reads exit 0 can believe nothing was refused.
- **Not with `--worktree`.** A create writes the repository.

**The guarantee, and what it does not cover.** For every path under the workspace root and under the repository's git directory and common directory, the existence, type, mode, size, modification time, link target and content hash recorded before the run starts equal those recorded after it ends, whatever the model asks. Four things are outside it:

- **Access times.** Reading a file may update its access time by the volume's own rule, and the comparison leaves access times out.
- **Kirsch's own files.** What a run writes besides the model's patches goes outside the workspace, and a run that would write them inside does not start, so the guarantee says nothing about those files.
- **Programs your own configuration names.** Git hashes a file whose stat data changed, which runs a clean filter configured for the repository, and a filter can write under `.git`. Kirsch does not cause this and cannot rule it out.
- **Another process.** Anything else that writes the workspace while the run goes on, another process for example, is outside Kirsch's control.

Hooks are not run in a shadow run ([Hooks in `kirsch run`](hooks.md#hooks-in-kirsch-run)), and the verify note does not count a patch a shadow run proposed ([Verify before done](usage.md#verify-before-done)).

## Worktree runs

`--worktree <name>` runs the task in its own git worktree on its own branch, so the work does not touch your main checkout; [Working in a worktree](usage.md#working-in-a-worktree) says what it makes, when it reuses one and where it is refused. With `--json`, `session_started` carries a `worktree` object ([The event schema](#the-event-schema)), and a create that fails or is stopped writes no stream at all. A commit is approved only in a worktree the run created ([`commit` in full](#commit-in-full)), and the hooks of a run are in [Hooks in `kirsch run`](hooks.md#hooks-in-kirsch-run).

## The verify note in a run

When a turn ends with text only, and patches were applied earlier with no command run since, Kirsch adds a note. In `kirsch run --json` the note is a `nudge` line:

```json
{"type":"nudge","seq":41,"data":{"reason":"unverified_patches","patches":2,"command":["go","test","./..."]}}
```

Its `data` has `reason` (always `"unverified_patches"` today), `patches` (the applied patches since the last command that ran, 1 or more) and `command` (the configured test command as a list of strings, `[]` when none is set). It comes after the reply's last `text` line and its `usage` and `session_usage` lines, and before `turn_complete`. It changes no exit code, no `session_ended` field and no number of turns, and it starts no turn. Without `--json`, `kirsch run` prints nothing for it. The session file keeps a `nudge` line with the turn, the patch count and the command. The card, the triggers and the test command are in [Verify before done](usage.md#verify-before-done).

## A driver

This bash script runs one task, prints the lines worth reading, and keeps the exit code. It needs `kirsch` and `jq`, and it is shown as a sketch: it is read by a test and never run by one. The approval file is a variable, and it is a file outside the repository ([Where the file may live](#where-the-file-may-live)).

```bash
#!/usr/bin/env bash
# Run one task and watch its events. Needs kirsch and jq.
set -u
task="$1"; policy="$2"; name="$3"; stream="$(mktemp)"
trap 'rm -f "$stream"' EXIT   # the stream file is the driver's own copy; remove it on any exit

# "--" ends the flags, so a task that starts with "-" is not read as one; --task-file reads it from a file.
kirsch run --json --approve "$policy" --worktree "$name" -- "$task" | tee "$stream" | jq -r '
  if   .type == "session_started"    then "session \(.data.session_id)"
  elif .type == "approval_requested" then "asked: \(.data.kind) \(.data.subject)"
  elif .type == "approval_denied"    then "denied: \(.data.reason)"
  elif .type == "nudge"              then "\(.data.patches) patches, no command since"
  elif .type == "session_ended"      then "ended: \(.data.status) after \(.data.turns) turns"
  else empty end'
code=${PIPESTATUS[0]}

# A gap in seq means a lost line; no session_ended means the run did not finish cleanly.
jq -s -e 'map(.seq) == [range(1; length + 1)]' "$stream" >/dev/null || echo "lost lines" >&2
jq -s -e 'last | .type == "session_ended"' "$stream" >/dev/null || echo "no session_ended" >&2

# The final report is the last text line (see "The stream").
jq -rs '[.[] | select(.type == "text")] | last | .data.text // empty' "$stream"

case $code in
  0) echo "done" ;;
  4) echo "refused: a request was denied, a block hook failed, or the run went read-only" >&2 ;;
  *) echo "exit $code" >&2 ;;
esac
exit "$code"
```

The exit code comes from `PIPESTATUS`, not from the last command of the pipe. Exit 4 is not only a denial: the [exit code table](#exit-codes) lists every cause. The report is the last `text` line, as [The stream](#the-stream) says. Every field it reads is data: a task, a path or a reason can hold text a model, a tool or a repository wrote, so the script prints them and never runs them.

## After the run

A run's session is kept like any other. `kirsch session list` finds it, and `kirsch session export --md <id>` writes it out ([Exporting a session](usage.md#exporting-a-session)). `kirsch session list` lists one workspace's sessions. Sessions are kept under the data root, in a folder keyed by the workspace's root, and a run that used `--worktree` has the worktree as its workspace, so pass `--workspace <the worktree's folder>` to `kirsch session list` and to `kirsch session export`, which find the session the same way, and do not run either from the main checkout. With `--json`, that folder is the main checkout's root joined to `session_started.worktree.path`, which is relative to it. The export refuses while a Kirsch holds the workspace lock, when the lock cannot be read, for 2 minutes after the session file was last written, for a session that holds no turn, and when the file changed while it was read, so a harness exports after the run has ended and waits out that time. The `session_id` of `session_started` is an identifier made for this invocation, normally a random 32-digit hex value, and is not the id those commands take.
