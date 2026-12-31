# m8-d10: Session export, design

Status: draft for review. No Go code is written by this document. The build implements it as six coding steps, 5a to 5f (section 8), each followed by its own review.

Done-when, from `milestone-8.md:42` (m8-d10):

> Markdown with task, models, files read, searches, patches (applied / rejected / proposed), commands with trimmed output, cost, final report

The row's "Owns" column is `internal/session/export.go` + a golden test, and `kirsch session export --md` and `session list`. The operator's acceptance line (`milestone-8.md:49`): "Same with `--shadow`; tree unchanged; `kirsch session export --md` shows the proposed diff." The milestone goal (`milestone-8.md:17`) ends "the reviewer receives the exported session", so the reader of an export is a person who did not run the session and may not be trusted with the machine it came from.

Decisions already made that bind this note:

- **Operator instruction of 2026-12-29** (mission brief): lanes run in parallel, each open question takes the restrictive choice and is listed (section 10), one integration PR, build only after this note is reviewed.
- **The export adds no session line type and changes no writer.** It reads what m8-d4, m8-d6, m8-d8 and the earlier milestones already write (section 0). The one line type it would like and does not have, a `commit` line, is m8-d9's (section 6.1).
- **The export is read-only on everything.** It never opens a session file through `session.New`, which repairs (truncates) the file it opens (section 0, "Reading").

Citations name the file and line at the head of the mission worktree (63571a6, the v0.4.0 integration branch). A merge may move a line. Where the plan text and the code disagree, the code is followed, and section 0 says where. The m8-d9 design is read from its branch (`task/2026-12-30-kirsch-m8-d9-git-commit/main`, `plan/milestones/m8-d9-git-commit-design.md`, section 5.6), not from its worktree; its `commit` line is planned and not built. Nothing was run to write this note, and no Go code exists for the export; every statement is read from the code.

**Mission filter** (`milestone-8.md:8`):

- *Approval-first.* The export approves and runs nothing. It starts no process, makes no network call and opens no workspace file (section 3.1).
- *Patch-only editing.* The model gains no tool and is told nothing. The export is a command the user runs.
- *Local-first.* No network, no new dependency (`go.mod` is unchanged; the Markdown checker of test 31 is test code).
- *Tool output as data.* Everything in a session file that a model, a tool, a repository or a user wrote is treated as hostile text: it is cleaned, redacted and shown only inside a code fence or a code span (section 3).

## 0. What the code does today

- **Where sessions live, and how one is named.** Files are `<root>/sessions/<workspace-hash>/<id>.jsonl` (`internal/session/layout.go:112-122`), the hash being 12 hex characters of the SHA-256 of the canonical workspace path (`:26`, `:103-106`). The id is `<UTC timestamp>-<26-character ULID>`, `20060102T150405` then Crockford base32 (`:36`, `:124-136`). The folder is made 0700 (`:217`) and the file 0600 (`store.go:146`). `<root>` comes from `session.StateRoot(cfg.Session.StorageDir)` (`:59-83`). The spec says the same and adds that "filenames sort chronologically" and that "anything that lists the session folder reads `*.jsonl` files only and skips" the `<id>.checkpoints/` folder (`plan/spec/kirsch-plan.md:458-471`; the folder is `checkpoint.go:614-619`). The `.lock` file sits in the same folder (`lock.go:38`).
- **The workspace key is the canonical root of the root in force.** The App builds its layout from `a.ws.CanonicalRoot` (`internal/app/app.go:1882`, `:2199`). With `--worktree` the worktree becomes the root (`cmd/kirsch/main.go:315`, `ws = wt.rootOr(ws)`), so a worktree's sessions are in the hash folder of the worktree's own path, not of the main checkout's. `kirsch session list` run in the main checkout does not list them; the user names the worktree folder with `--workspace` (Q17).
- **`index.json` is not needed to find a session.** It maps a canonical workspace path to its last session id (`index.go:10-22`, `layout.go:237-247`). The folder listing is enough, and an index that is missing or damaged must not stop an export. The index is not read.
- **A session file is one or more runs.** `ResumeLastSession` reopens the last file and appends to it (`app.go:2218-2223`), so one file can hold several runs of turns. `kirsch run` starts a new file for each run (m8-d8 design section 0, citing `cmd/kirsch/run_driver.go:632-638`).
- **The line shapes.** Every line is `{"v":1,"type":...}` (`event.go:109-115`, `:21`). The kinds, with the type constant (`event.go:24-93`): `user.message`, `assistant.message` (text, `tool_calls` of `{id, tool, input}`, `stop_reason`, `max_tokens`; `:127-145`), `assistant.thinking` (`:148-156`), `assistant.delta` (never written by the Store; `:42-44`), `tool.completed` (`:236-246`), `turn.started` and `turn.completed` (`:249-258`; status `success`, `cancelled` or `error`, spec `kirsch-plan.md:430`), `usage` (`:261-273`), `approval.scope_granted` and `approval.scopes_cleared` (`:276-286`), `compaction.applied` (`:160-165`), `fallback_used` (`:170-177`), `model_changed` (`:184-189`), `agent_changed` (`:194-198`), `worktree` (`worktree.go:36-43`), `hook_ran` and `read_only` (`:204-222`), `checkpoint` and `undo` (`checkpoint.go:144-158`), `patch_proposed` (`proposal.go:83-119`), `nudge` (`:228-233`). The spec's amendment 94 lists three more that nothing writes yet, `patch_queued`, `patch_reviewed` and a `fork` header (`kirsch-plan.md:1377`).
- **No line carries a time.** None of the structs above has a timestamp field, and `tool.completed`'s `duration_ms` is declared but "not populated" (`event.go:243-245`; `encodeUserAppend` builds the line without it, `:369-375`). The only time in a session is the id's prefix. So an export has no clock to show, and needs none to be repeatable (section 5).
- **`tool.completed` has no tool name and no error kind.** `encodeUserAppend` writes the call id, `ok`, `content` and `truncated` only (`event.go:369-375`; the `Tool` field at `:239` is never set by a writer). The tool's name comes from pairing the id with the earlier `assistant.message`'s `tool_calls` (`:127-131`, `:423-427`), the pairing `Resume` already does (`resume.go:132-150`). A failed result's `content` leads with `"<kind>: <message>"`, because the app turns a failed tool result into text that way (`app.go:615-623`, `modelToolContent`; `tool.go:49`, `Error.Error`). A result the agent made itself is a different string: `cancelled` (`agent.go:985-993`) or `not run: an earlier call in this message failed (<kind>)` (`:1017-1027`).
- **What "applied", "rejected" and "proposed" look like in the log.** There is no line that says so. The facts are in the `apply_patch` result text and the lines around it:
  - applied: `ok:true`, content starting `patch applied` (`internal/tool/apply_patch.go:299`, `appliedMessage` `:317-331`), possibly followed by a checkpoint note (`:297-299`), by a hook note (`app.go:549`) and by ` (auto-approved by patch level <level>)` (`app.go:556-562`, `patch_level.go:40`);
  - rejected: `ok:false`, content `policy_denied: patch rejected` (`apply_patch.go:246`; the shadow tool says the same, `shadow_apply_patch.go:197`);
  - proposed, in a shadow run: `ok:true`, content starting `patch proposed (#<n>, not applied)` (`shadow_apply_patch.go:313-314`), with a `patch_proposed` line that carries the same `call` id and the diff byte for byte (`proposal.go:83-112`, `:409-454`);
  - failed: any other `ok:false` (a parse or conflict error, a cancel, a checkpoint refusal `apply_patch.go:306-311`, a commit error `:281-292`). A commit that failed after approval can leave files half changed, and the result then says so in a note (`:286-289`);
  - unknown: a call with no `tool.completed` (the process died first).
  - The diff the model sent is in the call's `input.diff` (`apply_patch.go:142-145`, `:178-182`) whatever the outcome; only a shadow run also holds it in a `patch_proposed` line. A sealed checkpoint (`applied` phase, `checkpoint.go:586-609`) is a second witness that an applied patch changed files, with the paths and the digest of what each file became, no content (spec `kirsch-plan.md:444`).
- **`run_command` results.** The input is `{argv, cwd, timeout_seconds}` (`run_command.go:88-92`). The result content is the output, cut by `tool.Truncate` to `tools.command_output_kib` (200 KiB by default) with the marker `‹… output truncated …›` (`run_command.go:344`, `:358`; `tool.go:358-369`). A non-zero exit leads with `command_failed: exit status N` and then the output (`run_command.go:342-351`, `app.go:619-622`); a timeout is `command_timeout: command timeout after N seconds` (`:322`); a cancel is `cancelled: cancelled during command execution` (`:326`, `:336`); a refusal is `policy_denied: command rejected` or `...command denied by policy: <reason>` (`:169`, `:192`). The exit code is not a field, so it is read from that text. No duration is recorded.
- **Nothing is redacted in a session file.** `grep -ril redact` over `internal` and `cmd` finds the telemetry log's redaction (`internal/telemetry/telemetry.go:23-27`, `:136-156`) and unrelated provider code, and nothing in `internal/session`. A command's own environment is filtered by name, `*_TOKEN`, `*_KEY`, `*_SECRET` and `AWS_*` removed (`run_command.go:480-493`), but `HOME` and `PATH` are always passed (`:464-469`) and any variable the config lists in `env_passthrough` that does not match those names is passed too (`:472-478`), and a command can print a file's content. The output the log keeps is the output the process wrote. `read_file` results (up to 2 MiB a line, `lines.go:10-16`), `git_diff` results and search results are in the log whole.
- **No key is in a session file.** The writers are the `marshal*` functions (`event.go:288-586`, `worktree.go:92-104`, `proposal.go:271-283`, `checkpoint.go:262-285`); none takes a header, an environment or a key, and each field is listed above. The API key is read from the environment or a key file when a request is made and never reaches those functions. That is a reading of the writers, and test 23 pins the half of it that matters here: a canary placed in every field the export does not render is absent from the output.
- **Reading.** Several functions already read a session log with no line limit, most through the `lineReader` (`lines.go:17-43`): `Resume` (`resume.go:54-181`), `LoadUsageTotals` (`usage_totals.go:55-111`), `LoadModelChoice` (`model_choice.go:29-66`), `LoadWorktree` (`worktree.go:129-166`), `LoadProposals` (`proposal.go:409-454`) and the two `Holds*` functions (`model_choice.go:76-156`); `LoadCheckpoints` does the same with `bufio.Reader.ReadBytes` (`checkpoint.go:492-525`). A line that is not valid JSON ends the log for all of them (`resume.go:83-87`; `usage_totals.go:81-84`), because Store's repair truncates a torn final line (`repair.go:20-65`) and a reader mirrors that. **They do not all agree about a bad line in the middle of a file**: `repairSession` advances its "last good" offset past every valid line (`repair.go:41-43`), so it trims only trailing garbage, while the readers stop at the first bad line and ignore what follows. A reader that ends the log there shows a prefix of the session as if it were the whole. The export does not (section 1.4). **`session.New` repairs the file it opens** (`store.go:107`, `:142-163`, `repair.go:58`), so the export must never open a session through it. Recognised lines that break a rule return `ErrMalformedSession` (`resume.go:14-18`).
- **Single-instance lock.** `Acquire` takes a `flock` on `<workspace-hash>/.lock` (`lock.go:29-60`); `ProbeLock` asks whether it is held, read only, without taking it, and says in its docblock that for the moment its shared lock is held a kirsch that is starting reads it as another instance (`lockprobe.go:13-57`, the window at `:25-30`). `doctor` already calls it (`internal/doctor/state.go:291`). The lock is per workspace, not per session file.
- **Subcommands.** `main` sends `run` straight to `runCommand` before anything else (`cmd/kirsch/main.go:99-101`) and every other subcommand through `run`, whose switch names `resume`, `doctor`, `models`, `usage` and `trust` (`:198-218`); a name it does not know is `unknown command` (`:216`). All of them put their flags after the subcommand name (`kirsch resume [flags]`, `usageText` `:143-175`), because `flag.FlagSet.Parse` stops at the first non-flag. Any error `run` returns exits 1 after `kirsch: <err>` on stderr (`:102-112`, `exitStatus` `:131-140`); only `run` has its own table (`run.go`, `milestone-8.md:34`). `models` and `usage` need no workspace and read the global config alone; `usage` is the model for a read-only report (`usage.go:33-98`: `config.Load` on the global path, `Validate`, `session.StateRoot`, a `tabwriter` table, "No calls recorded yet." for empty). `model.Load` reads the catalog (`main.go:376`), and `ModelInfo.Cost` prices only a per-token row, returning false for flat or unknown pricing (`internal/model/catalog.go:119-129`).
- **Usage and cost.** A `usage` line holds four token counts and the compaction flag and **no model id and no price** (`event.go:261-273`, `:475-484`). The App prices each call when it records it and adds the result to `usage.json` (`app.go:4251-4306`, `recordUsageCall`), but `usage.json` is the lifetime total of every session of the data root (`usage.go:69-88`), so it cannot give one session's cost. The model of a call is not in the log. What the log holds is `model_changed` lines, written "when the session store opens while a main-endpoint override is set" and on each switch, and **nothing when no override is set** (spec `kirsch-plan.md:438`). A session on the configured default names no model at all (Q3). `fallback_used` records the fallback's model for an attempt (`event.go:170-177`), but a usage line is not tied to the attempt that earned it, and compaction calls go to the `compact` role's endpoint (spec `:384`), also unnamed.
- **Text safety helpers.** `textsafe.Scrub` removes ANSI escape sequences, turns CRLF into LF and replaces every control character, the bidi controls and the Unicode tag characters with a bullet, keeping `\n` and `\t` (`internal/textsafe/textsafe.go:135-141`, `:180-192`). It does not touch zero-width and other format characters (category Cf: U+200B to U+200D, U+FEFF, U+2060) or the line and paragraph separators U+2028 and U+2029; the session package's own `cleanText` does handle those (`event.go:606-621`). `cmd/kirsch` shows untrusted strings through `visible` (`trust.go:667-671`, `textsafe.Visible`).
- **Tests and checks that matter here.** The architecture test bans `internal/session` from importing `internal/tui`, `provider`, `tool`, `policy` and `workspace` (`internal/arch/imports_test.go:96-102`), so the export cannot import `tool` to learn its result texts (section 2.4, test 37). `internal/patch` and `internal/textsafe` are not banned. Golden files elsewhere are regenerated only by a test that is skipped unless `KIRSCH_REGEN` is set (`internal/tui/regen_test.go:13-14`, `CONTRIBUTING.md:47-62`) and CI fails if the tree moved (`scripts/ci.sh:185`, `git diff --exit-code -- internal/tui/testdata`). The secret scan skips `^(testdata/|plan/|.*_test\.go$|scripts/secret-scan\.sh$)` and looks for `sk-ant-`, `AKIA...` and private-key headers (`scripts/secret-scan.sh:14-20`), so a fixture holding a fake secret must live under the repository-root `testdata/` or be built in test code. `unused` is on (`.golangci.yml:9`).

## 1. Inputs

### 1.1 Which files, and how one is chosen

- **Only the current workspace's session folder**, `SessionDir(root, workspace)` (`layout.go:112-114`). `root` is `session.StateRoot(cfg.Session.StorageDir)` from the **global** config, as `kirsch usage` does (`usage.go:34-44`). `session.storage_dir` is set from the global decode (the struct field, `config.go:375`) and expanded at `:758`; the only other write to `Session.StorageDir` is the flag overlay at `:1460-1461` (a search of `config.go` for `Session.` finds those and the cost-cap lines only), and no project-walk handler for it was found, so the app and the export resolve the same root. Step 5d re-checks this with a test that gives a project file a `storage_dir` and reads where `kirsch session list` looks (test 33). No arbitrary path is accepted: there is no `--file` option (Q1).
- **The workspace** is `workspace.Detect(--workspace)` (`internal/workspace/workspace.go:85-110`), its `CanonicalRoot` the key, as the App does. A worktree's sessions are found with `--workspace <worktree folder>` (section 0, Q17).
- **A session is selected by id**, the stem of its file name. The argument may be the full id or a **unique prefix of at least 8 characters** made only of `0-9`, `A-Z`, `a-z` and `-` (case-insensitive for the ULID part). It is never joined into a path: the folder is listed, entries whose names fit the id pattern (`^[0-9]{8}T[0-9]{6}-[0-9A-HJKMNP-TV-Z]{26}\.jsonl$`) are the candidates, and the argument is matched against those names. The path that is opened is always one of the listed names, so `../x`, an absolute path or a name with a separator can match nothing. A prefix that fits more than one session is an error that names up to five of them; a prefix that fits none is an error.
- **With no id**, the export takes the newest session that holds a turn: the largest id, among the candidates, for which `HoldsNoTurns` is false (`model_choice.go:76-113`), the rule `kirsch resume` uses to step over abandoned files (spec `kirsch-plan.md:442`). A session file with no turn (a start that wrote only a model choice or a hook line) is never exported by default; naming its id gives "this session holds no turns; nothing to export" and exit 1 (Q2).
- **Listing skips**, and counts what it skips: every directory (`<id>.checkpoints/` among them, section 0), `.lock`, every name that does not fit the id pattern, and every entry that is not a regular file (`Lstat`, so a symlink is skipped, never followed). The `.checkpoints` folders hold copies of file content (`checkpoint.go:629-694`); **the export never opens anything under them.**

### 1.2 `session list`

```
kirsch session list [--workspace <path>] [--all]
```

One row per session, newest first (id descending; ids are unique and sort chronologically, `layout.go:124-127`), as a `tabwriter` table like `kirsch usage` (`usage.go:71-84`):

```
ID  STARTED (UTC)  TURNS  STATUS  MODEL  TASK
```

| Column | Value | Source |
| --- | --- | --- |
| `ID` | the full id, 42 characters | the file name |
| `STARTED (UTC)` | `2026-12-31 10:15:00` | the id's prefix, parsed with `timestampLayout` (`layout.go:36`); a prefix that does not parse reads `-` |
| `TURNS` | the number of `turn.started` lines | one scan |
| `STATUS` | `success`, `cancelled` or `error` (the last `turn.completed`), `incomplete` (the last turn has no `turn.completed`), `torn` (the final line is not valid JSON), `unreadable` (section 1.4 refuses it) | one scan |
| `MODEL` | the last `model_changed` line's `model`, or `-` | one scan |
| `TASK` | the first `user.message`, first line, redacted (section 3.3), cut to 60 runes with `...` | one scan |

- **Limits.** The newest 20 sessions; `--all` lifts it to 200; above that a last line `N older sessions not shown`. Each shown file is scanned once, to its end, within the file-size cap of section 1.4, so the cost is bounded by the limit, not by the folder. A file with no turn is hidden and counted in a last line, `N sessions with no turn hidden`. Entries skipped by 1.1 are counted in a last line, `N other entries skipped`, when above zero.
- **Empty folder, or none**: `No sessions recorded for this workspace.` and exit 0, as `usage` prints "No calls recorded yet." (`usage.go:67`).
- **No lock probe in `list`.** An `incomplete` row may be a session running now; the export is where that is checked (1.4). `list` writes nothing and takes no lock.
- Every string in a row goes through the section 3.3 cleaning and `visible` (`trust.go:671`), so a hostile first message cannot reach the terminal; the table is a terminal report, not Markdown, and has no escape character.

### 1.3 `session export`

```
kirsch session export --md [--workspace <path>] [--out <file>] [--no-output] [<id>]
```

`--md` is required and is the only format: `kirsch session export` without it fails with `choose an output format: --md`, which keeps the name free for `--json` later (Q12). Flags come before the id. Details of the output are in sections 2, 3 and 4.

### 1.4 What state a session file may be in

The reader reads one file once, in order, and never writes. Rules, each with a test:

| State | What the export does | Why |
| --- | --- | --- |
| Not a regular file (symlink, directory, FIFO, device), or one that is not the same file after opening as before (`Lstat`, `Open`, `Stat`, `os.SameFile`, as `OpenCheckpointCopy` does, `checkpoint.go:725-741`) | Refused: `not a session file`. | A FIFO named `<id>.jsonl` would block a read for ever; a link could point anywhere. |
| Over **512 MiB** (`maxExportFileBytes`) | Refused: `session file is too large to export`. | Bounds memory: no single line can pass it (the `lineReader` has no limit of its own, `lines.go:17-43`). |
| Empty, or no turn (`HoldsNoTurns`) | Refused: `holds no turns`. | Nothing to show. |
| Valid, complete | Exported. | |
| **Torn final line**: the last line is not valid JSON and nothing follows it | Exported up to the last valid line. The Summary says `Log state: ends at a torn final line (N bytes ignored)`. | The same boundary `Resume` and repair use (`resume.go:83-87`, `repair.go:20-65`); a crash mid-write leaves exactly this. Showing what is durable is not inventing; hiding that it was cut would be. |
| **A line that is not valid JSON with more lines after it** | **Refused**: `line N is not valid JSON and the log continues after it`. Exit 1, nothing written. | The readers above would drop everything after it and show a prefix as if it were the whole; repair would keep it. The two disagree (section 0), so neither is the truth. Refusing is the restrictive reading (Q8). |
| A line whose `v` is not 1, or absent | Refused: `line N: unsupported schema version`. | Every writer sets 1 (`event.go:21`, `:110-115`). A future version is not guessed at. |
| A recognised type whose line fails to decode, or a rule across lines breaks (`ErrMalformedSession`: a `tool.completed` with no pending call, `resume.go:144-149`; a proposal whose digest does not match, `proposal.go:356-359`; a checkpoint `applied` for an unknown `seq`, `checkpoint.go:590-593`) | Refused, wrapping `ErrMalformedSession`, with the line number. | The existing readers refuse these; the export is no more forgiving. |
| An **unknown `type`** | Skipped. Counted by type name under "Export notes" (sorted; the first 32 distinct names, each cleaned; a count for the rest). | Every reader ignores a type it does not list (`resume.go:174-176`); this is how a log written by a newer Kirsch, or the unwritten `patch_queued`, `patch_reviewed` and `fork` types (spec `:1377`), are handled. Nothing about an unknown line is shown. |
| A tool call with no `tool.completed` by the end of the log | Shown, as `no result recorded`. A patch in this state is **outcome unknown**, never applied. | The process or the log stopped first. |
| **Possibly still being written** | **Refused** when `ProbeLock(root, workspace)` says `LockHeld` and the chosen session is the newest one that holds a turn: `session <id> may still be open in a running Kirsch (the workspace lock is held); end it and export again`. `LockUnknown` or a probe error exports with `Log state: lock state unknown` in the Summary. | The lock is per workspace (section 0), and only the newest session can be the one it protects. The store flushes on a 500 ms ticker (`store.go:100`, `:465-481`), so a live file may lack its last lines, and a queued line such as `nudge` can sit in memory. An older session is not live. The probe is the documented read-only form; its start-up window is a few system calls (`lockprobe.go:25-30`) and the export calls it once, only when an export is about to run (Q4). |

A resumed session (several runs in one file) is exported as one document; each user message is a prompt, and the turn numbers are the ones recorded.

## 2. Output

One document, built in memory, written once (section 4). Headings are fixed words; everything from the log is inside a fence or a code span (section 3.4). The order follows the done-when list.

```
# Kirsch session export
> note: what this is, and that it must be reviewed before it is shared
## Summary
## Task
## Models
## Files read
## Searches
## Patches
### Applied
### Rejected
### Failed
### Proposed (not applied)
### Outcome unknown
## Commands
## Commits                (only when the log holds a `commit` line; section 6.1)
## Session events
## Cost
## Final report
## Export notes
```

A subsection with nothing in it is written as `None.`, not left out, so a reader can tell "none" from "not exported". `## Commits` is the one section that is left out when empty: it exists only for logs that can hold it.

### 2.1 Sections

- **Summary.** A bullet list of fixed labels: `Session` (the id, in a code span), `Started (UTC)` (from the id), `Exported by` (`kirsch <version>`; the version is a parameter, section 5), `Turns` (a number, with a breakdown: `5 (success 3, cancelled 1, error 0, incomplete 1)`), `Prompts` (the number of user messages), `Log state` (`complete`, `ends at a torn final line (N bytes ignored)`, or `lock state unknown`), `Worktree` (name, relative path, branch and the first 12 digits of the base, from `LoadWorktree`, `worktree.go:129-166`; the record holds no absolute path, `worktree.go:13-18`), `Agent profile` (the last `agent_changed`: name and source). Nothing in it names the machine, the user or the workspace's path.
- **Task.** The first `user.message` of the file, in a fenced block, redacted and cut to 8 KiB with the marker line `[... cut: N bytes not shown ...]`. Below it, `Later prompts: N`, and for each of the first 20 a numbered line `turn T: <first line, 120 runes>` as a code span. A prompt is a `user.message` that is the first one after a `turn.started`; the log merges consecutive messages of one turn (`resume.go:211-220`, `event.go:117-121`), and so does the export. Later prompts are listed so a reviewer sees a conversation that was steered; they are cut short because a prompt is where a user pastes things (Q13).
- **Models.** From `model_changed` lines, in file order: `endpoint` / `model`, `discovered` when set (`event.go:184-189`). From `fallback_used` lines: a count per `(from, to, model, reason, ok)`, in first-seen order, each as a bullet. From the last `agent_changed`: the profile. When the log names no model: `Not recorded: the session ran on the configured default; the log names a model only after an override (spec section 7).` The export never fills the gap from today's config, which may differ from the day the session ran.
- **Files read.** The distinct paths of `read_file` calls whose result is `ok:true`, in first-read order, each in a code span with `(read N times)` when above one. Calls that failed are only counted: `N read_file calls failed (not listed)`. **No content of any read is ever shown** (test 23). A path from the input is cleaned like any string (section 3.4); an absolute path cannot be in the list, because a successful read was resolved inside the workspace and an absolute input is refused (`apply_patch.go:97-126`, the same rule for every tool's `resolve`).
- **Searches.** Each `search_code` call, numbered: `query` (a code span), `regex`, `glob`, and `ok` or `failed`. Nothing of the result is shown: a result is lines of file content. `list_files`, `git_status` and `git_diff` calls, and every other tool, are counted in one line each under "Other tool calls": the tool's name (cleaned) and counts of `ok` and `failed`, sorted by name. A call to a tool the export does not know is a name and two numbers, and nothing else (this is how `git_commit` reads in a log from before m8-d9's line exists, section 6.1).
- **Patches.** Section 2.4.
- **Commands.** Section 2.5.
- **Session events.** One bullet per event, in file order, each with its turn when one is open: a `nudge` (`turn`, `patches`, the configured command as a code span); an `undo` (`seq`, `ok`); a `read_only` (`hook`, `event`, `reason`); a `hook_ran` (`name`, `event`, `source`, `exit_code`, and `error` when set; no duration, section 5); an `approval.scope_granted` (`action` and `pattern`, redacted) and `approval.scopes_cleared`; `compaction.applied` as `compaction of messages A to B` with **no summary text**. A fence or span for every string. Up to 200 bullets, then `N more events not shown`.
- **Cost.** Section 2.6.
- **Final report.** The last `assistant.message` of the file that has text and no tool call, in a fenced block, redacted, cut to 32 KiB. That is the rule `kirsch run` uses ("the last text event", `milestone-8.md:34`). When the last assistant message has tool calls, or the log ends first: `No final report: the log ends in a tool call` or `... before a reply`. Nothing else the assistant said is shown, whether text or thinking.
- **Export notes.** What the export did to the document: counts of values redacted by rule (section 3.3), the caps that were hit (2.3), the unknown types (1.4), the unlisted tool names, the checkpoint cross-check (2.4), and `No other record was changed or left out.` is **not** written: the note says what was left out, never that nothing was.

### 2.2 How each record kind is handled

| Line type | Handling |
| --- | --- |
| `user.message` | The first is the Task; later ones are listed by their first line. |
| `assistant.message` | `tool_calls` become entries of the sections above by tool name. Its text is shown only when it is the final report. |
| `assistant.thinking` | **Never shown**, content and signature alike. Counted in no section. |
| `assistant.delta` | Ignored (a UI replay line, never a source of truth: `event.go:42-44`, `resume.go:170-172`). |
| `tool.completed` | Paired by id with its call (the latest unmatched call with that id); decides the call's outcome. Content is shown only for a command, trimmed (2.5); never for any other tool. |
| `turn.started`, `turn.completed` | Turn numbers, statuses, the turn of each entry. |
| `usage` | Tokens and cost (2.6). |
| `model_changed`, `agent_changed`, `worktree`, `fallback_used` | Models and Summary. |
| `checkpoint`, `undo` | The cross-check of 2.4, and `undo` in Session events. |
| `patch_proposed` | The Proposed subsection (2.4). |
| `nudge`, `hook_ran`, `read_only`, `approval.scope_granted`, `approval.scopes_cleared`, `compaction.applied` | Session events. |
| `commit` | `## Commits`, once m8-d9 has landed (6.1); until then it is an unknown type. |
| any other type | Unknown (1.4). |

A tool that the export has no section for is an unlisted tool: counted, not described.

### 2.3 Trimming, and the limits

All limits are constants, not configuration, and each says so in the document when it acts (a marker in the text, and a count in Export notes).

| What | Limit | Marker |
| --- | --- | --- |
| A command's output | first **20** and last **20** lines, each line cut at **240** runes, and **8 KiB** in all | `[... N lines omitted ...]` between head and tail; `...` at the end of a cut line; `[... output cut to 8 KiB ...]` when the byte cap acted |
| A command's argv | 1 KiB | `[... cut ...]` |
| One diff | the line cap **4000** and the byte cap **256 KiB** (`proposal.go:27`, the cap a proposal already has) | `[... diff cut: N more lines, sha256 <hex> of the whole diff ...]` |
| Entries rendered | 500 files read, 200 searches, 200 patches, 200 commands, 200 events | `N more not shown` |
| The task | 8 KiB | as above |
| The final report | 32 KiB | as above |
| The whole document | **16 MiB** | **No marker: the export refuses** (`export would pass 16 MiB; nothing was written`), exit 1, nothing written |

A line is cut on a rune boundary, never inside a UTF-8 sequence (the shape of `cleanText`, `event.go:612-620`). When the tool had already capped the output (`truncated:true` on the line) the command entry says `output capped by the tool`. The tool's own marker text `‹… output truncated …›` (`tool.go:362`) is ordinary output text to the export.

### 2.4 Patches

For every `apply_patch` call, in file order, the state is decided from the `tool.completed` line paired with it, by these rules, the first that matches:

| Result | State |
| --- | --- |
| no `tool.completed` | **outcome unknown** |
| `ok:true`, content begins `patch applied` | **applied** |
| `ok:true`, content begins `patch proposed (#` and a `patch_proposed` line has the same `call` id | **proposed** |
| `ok:false`, content begins `policy_denied: patch rejected` | **rejected** |
| `ok:false`, anything else | **failed**, with the text before the first `: ` when it is one of the fourteen kinds of `tool.go:25-40`, else `unrecognised` |
| `ok:true` and nothing above (a success text the export does not know) | **unclassified**, listed under Outcome unknown, with a note |

Rules that keep this honest:

- A state is read from the **result's start**, never from anywhere in its text, so a result that mentions "patch applied" later is not applied (test 15's control).
- A patch is **applied** only on that evidence. A proposal is never applied. A rejected or failed patch is never applied, even though its diff is shown.
- The result texts are the tool package's, which `internal/session` cannot import (section 0). They are constants in `export.go` with a docblock that says where each comes from, and **test 37** (in `cmd/kirsch`, which may import both) runs the real `ApplyPatch` and `ShadowApplyPatch` and `tool.Fail` and requires each text to begin with the constant. A reword of a tool message then fails a test, instead of making the export mislabel a patch.
- **Per patch** the entry shows: its ordinal and turn; the description (a code span, 200 runes); `paths` with ops (`create`, `modify`, `delete`, `rename` with the old path) and `+added / -removed`, from `patch.Parse` of the diff, the same parser `apply_patch` uses (`apply_patch.go:185`; `internal/patch` is not on the session package's banned list, `imports_test.go:96-102`); the diff in a `diff` fence; and, for a proposal, `diff sha256` and the proposal's `n`.
- **Where the diff comes from.** A proposal's diff is the one in its `patch_proposed` line, which `LoadProposals` has verified against its digest (`proposal.go:356-359`, `:445-447`). Every other patch's diff is the call's `input.diff`. When a proposal's recorded diff and its call's input differ, the entry says so (Export notes). A diff that `patch.Parse` cannot read is shown as sent with `diff could not be parsed`, with no paths.
- **The checkpoint cross-check.** The count of patches read as applied is compared with the count of sealed checkpoints that `LoadCheckpoints` returns (`checkpoint.go:127-141`). A difference, or applied patches in a log with no checkpoint line (a session from before m8-d6), is one line in Export notes. It changes no state: it is a witness, not a source.
- Where an applied patch had a hook or auto-approval note, the entry shows `approved by patch level <level>` read from the exact suffix `(auto-approved by patch level <level>)` (`patch_level.go:40`); the level name is cleaned and must be one word. An entry never says who approved a rejection: the log does not hold it.

### 2.5 Commands

For every `run_command` call, in file order: ordinal and turn; `argv` shown as the m8-d8 card shows a command (elements joined by single spaces, an element that is empty or holds a space, tab, double quote or backslash written with `strconv.Quote`; `m8-d8-verify-nudge-design.md` section 3.1), in a code span; `cwd` when not `.`; `timeout_seconds` when set; the **result**, one of:

| Result | Reads |
| --- | --- |
| `ok:true` | `exit 0` |
| `command_failed: exit status N` | `exit N` |
| `command_failed: signal: <name>` | `ended by signal <name>` |
| `command_failed: failed to start command...` or `failed to run command...` | `did not start` |
| `command_timeout:` | `timed out` |
| `cancelled:` (the tool's) or a content of exactly `cancelled` (the agent's) | `cancelled` |
| `policy_denied: command rejected` | `rejected by the user or the approval policy` |
| `policy_denied: command denied by policy` | `denied by policy` |
| `not run:` | `not run (an earlier call in the message failed)` |
| `tool_input_invalid:` and the rest | `refused (<kind>)` |
| no `tool.completed` | `no result recorded` |

Then, unless `--no-output` or one of the omissions below applies, the output in a `console` fence, redacted (3.3), with the head and tail rule of 2.3. For a `command_failed` result the leading `command_failed: ...` header and the blank line after it are removed first (`app.go:619-622`), so the fence holds the process's output only.

**Output that is omitted whole**, with the line `[output omitted: <reason>]`:

- `argv[0]`'s base name is `env`, `printenv`, `set`, `export`, `declare` or `compgen`: `the command prints environment values`;
- any argv element's base name is `.env` or starts `.env.`, `.npmrc`, `.netrc`, `.git-credentials`, `id_rsa`, `id_ed25519`, `id_ecdsa`, or ends `.pem`, `.key`, `.p12`, `.pfx` or `.kdbx`, or is `credentials`: `the command names a credential file`;
- `--no-output` is given: `omitted by --no-output`.

The model cannot read these files with `read_file`, whose workspace denylist refuses them, but `cat .env` through `run_command` is an ordinary command a user may approve. This list is a **small fixed table in `export.go`**, not a copy of the workspace denylist, which the session package cannot import; it is a backstop for the common cases and is stated as one in the docs (3.6).

Durations are not shown: the log has none (section 0).

### 2.6 Cost

- **Tokens always.** From the `usage` lines, one scan: input, output, cache read and cache write, the same sums as `LoadUsageTotals` (`usage_totals.go:93-96`), with compaction calls reported on their own line. Test 24 requires the two to agree on the same file.
- **Money only when the log makes it exact enough.** The export computes a figure only when all of these hold; otherwise the line reads `Cost: not computed (<the first reason>)`:
  1. a price function was given (the CLI passes `ModelInfo.Cost` of the catalog `model.Load` reads, `catalog.go:123-129`; when `models.toml` does not load, the reason is `the model catalog did not load`);
  2. every non-compaction `usage` line is preceded by a `model_changed` line, so its model is the last one named before it (`not computed (the log names no model)`);
  3. the session holds no `fallback_used` line with `ok:true`, because a usage line is not tied to the attempt that earned it (`not computed (a fallback endpoint answered some calls)`);
  4. every model that holds a call has a per-token row (`not computed (<model> has no per-token price)`).
- **Compaction calls are not priced.** Their endpoint is the `compact` role's, not named in the log; they are listed with their tokens as `unpriced`.
- **Shown as**: one bullet per model segment (`model`, calls, the four token counts, USD) and a total, **an estimate at today's catalog rates**, said so on the line. USD is written `$%.4f` from a `float64` sum in file order; each product is converted with an explicit `float64(...)` so no platform fuses the arithmetic, and the tests use rates with exact decimals (section 5).
- The cap-exceeded and `max_cost_usd` facts of the config are not read: they are a run-time guard, not a record.

## 3. Safety

### 3.1 What the export touches

It opens **one regular file for reading** (the chosen `.jsonl`, `O_RDONLY`, after the `Lstat` and `SameFile` checks of 1.4), and, for the live check, the folder's `.lock` file read-only through `ProbeLock`. It creates the `--out` file when asked. It opens no workspace file, no `.checkpoints` folder, no `index.json`, no `usage.json`, runs no process (so no `git` and no `rg`), starts no network call, and never constructs a `session.Store`, which would truncate a torn file (`store.go:107`, `repair.go:58`). Test 8 compares the bytes, size, modification time and folder listing before and after an export of a torn file, with a control: `session.New` on a copy of the same file changes it, so the test can see a write.

### 3.2 Which fields can hold a secret, and what is done

| Field (writer) | Can hold | Treatment |
| --- | --- | --- |
| `user.message` | whatever the user typed or pasted | Task and prompts: redacted, fenced, capped |
| `assistant.message` text | anything the model wrote | **Not shown** except the final report: redacted, fenced, capped |
| `assistant.message` `tool_calls[].input` | queries, argv, paths, diffs, any string the model chose | each field the export shows is redacted and fenced; the rest of the input is never shown |
| `tool.completed` `content` | file content (`read_file`), command output, search hits, `git_diff` | **Never shown**, except a command's output: trimmed, redacted, omitted for the cases of 2.5 |
| `apply_patch` diff and description | any text the model wrote into a patch, including a secret a patch adds | shown in a fence, redacted, capped |
| `assistant.thinking` | the model's reasoning, and a signature | **Never shown** |
| `compaction.applied` `summary` | a model-written summary of the whole conversation | **Never shown** (a range only) |
| `hook_ran.error`, `read_only.reason` | the first line of a hook's stderr, cut at 200 bytes (`event.go:546-566`) | redacted, in a code span |
| `approval.scope_granted.pattern` | an argv text | redacted, in a code span |
| `nudge.command` | the operator's own `[verify] test_command` | cleaned at write (`event.go:569-586`), redacted, in a code span |
| `fallback_used`, `model_changed`, `agent_changed`, `worktree` | endpoint, model, profile and worktree names; a branch; a base commit id | cleaned, in code spans |
| `checkpoint`, `undo`, `patch_proposed` (other than the diff) | workspace-relative paths, modes, digests | paths in code spans; digests shown as 12 hex digits |
| `usage` | numbers | numbers |

An API key is not a field of any of these (section 0).

### 3.3 Redaction

Applied to **every** free-text value the export shows (everything in the "redacted" cells above), after the cleaning of 3.4 and before the value is placed in a fence or span. The implementation is a short list of rules in `export_text.go`, each a Go `regexp` (RE2, so a pattern's running time is linear in its input; test 29 runs a 1 MiB input against a time bound):

1. A **private key block**: from `-----BEGIN <words> PRIVATE KEY-----` to the matching `END` line, or to the end of the value when there is none, becomes `[redacted: private key]`.
2. An **authorization value**: `Authorization:` followed by `Bearer`, `Basic` or `token` and a word; the word becomes `[redacted]`.
3. A **secret assignment**: a name that contains `TOKEN`, `SECRET`, `PASSWORD`, `PASSWD`, `API_KEY`, `APIKEY`, `ACCESS_KEY`, `PRIVATE_KEY` or `CREDENTIAL` (any case, so also the names the command runner already strips, `run_command.go:482-487`), followed by `=` or `:` and a value up to the next space or end of line; the value becomes `[redacted]`. A JSON-style `"name": "value"` is covered by the same rule.
4. **Known token shapes**: `sk-` and `sk-ant-` followed by 20 or more key characters, `ghp_`, `gho_`, `ghs_` and `github_pat_` tokens, `xoxb-` and `xoxp-` tokens, `AKIA` followed by 16 capitals and digits, and a JWT (three base64url parts, the first beginning `eyJ`), each becomes `[redacted]`.
5. A **URL with credentials**: in `scheme://user:password@host`, the password becomes `[redacted]`.
6. **Local paths**: the exporting user's home directory and the workspace root become `~` and `<workspace>`; whatever matches `/Users/<name>/`, `/home/<name>/` or `C:\Users\<name>\` becomes `~/` (or `~\`). The home and root are options (`Home`, `Workspace`), empty meaning skipped. This is best effort: a session written on another machine is covered by the generic form only.

**This is a backstop, not a guarantee, and says so**: the note at the top of every export reads "Review this document before sharing it. Command output and patch text are trimmed and checked for common secret patterns; that is not a guarantee." and the docs say the same. There is no entropy test (false positives would hide the thing a reviewer needs), and a secret in an unusual shape passes. The restrictive part of the design is the other half: **never showing what could hold the most** (file reads, search hits, thinking, compaction summaries, mid-session model text, and the output of the commands in 2.5's omission list), and `--no-output` for the rest. Each rule's hits are counted in Export notes, by rule and number, never by content.

### 3.4 Neutralising text, so that it cannot be Markdown

Untrusted text appears **only** inside a fenced block or a code span. A heading, list marker, link, image, HTML tag, table, reference definition or footnote written by a model, a tool, a repository or a user is therefore data, not structure, and an image link cannot be fetched by a viewer (the usual leak in a pasted export).

1. **Clean first.** `textsafe.Scrub` (ANSI sequences, CRLF, control and bidi characters, tag characters), then every remaining format character (category Cf), U+2028 and U+2029 become `·`, as `cleanText` treats them (`event.go:606-621`). A NUL, an ESC and a U+202E cannot reach the document. A string that is not valid UTF-8 is repaired by `Scrub`'s rune decoding (each bad byte becomes U+FFFD, which `IsControl` then replaces).
2. **Fences.** The fence is a run of backticks one longer than the longest run of backticks **anywhere** in the content, and at least three, with a fixed info string (`text`, `console` or `diff`). A closing fence of that length cannot appear inside the content, whatever the content's lines look like. Tildes are never used. The content's lines are copied byte for byte; none is indented.
3. **Spans.** A single-line value is made one line (newlines and tabs become a space), then wrapped in a backtick run one longer than the longest run in it, padded with one space on each side when it starts or ends with a backtick. It is never put in a table cell.
4. **Tables hold numbers and fixed words only.** Model, endpoint, file and tool names, and every other log string, are in bullets and spans.
5. **Headings and labels are constants.** The only numbers and ids in a heading are the section's own ordinal.

Test 31 is the check: a table of hostile strings (backtick runs of 3, 4 and 10, tildes, a line `</details>`, `![x](http://example.invalid/p.png)`, `[a](javascript:alert(1))`, `# heading`, `---`, `<script>`, `\r`, an ESC sequence, U+202E, U+200B, U+2028, a NUL, a one-megabyte line) in every untrusted field (task, prompt, file name, query, glob, argv, cwd, output, diff, description, final report, hook error, grant pattern, model, endpoint, profile, worktree name, branch, unknown type name, unlisted tool name), and a **small CommonMark-subset reader written in the test** that checks, for each document: every opened fence is closed by exactly the writer's own closing line; no line outside a fence or a span starts with `#`, `>`, `-`, `*`, `+`, a digit and a dot, `|`, `<` or a fence mark except the writer's fixed ones; no `![` and no `](` outside code; no byte below 0x20 other than `\n`; no bidi or format character anywhere. The control: the same checks run on a deliberately naive renderer (a fixed three-backtick fence, a raw value in a bullet) and **must fail** on it, so the checker is known to be able to fail. No Markdown library is added.

### 3.5 Absolute paths and user names

Section 3.3 rule 6, plus: the Summary and the whole document never print the workspace path or the project folder's name; the worktree record is relative (`worktree.go:13-18`); the session id and the kirsch version are the only identifiers. A path the model typed into a command or a diff that is not under the home or workspace is shown as written: it is the model's text, redacted by the rules.

### 3.6 Output size, and what the docs say

The caps of 2.3 and the refusal at 16 MiB. The docs (section 9) state that the export is a convenience for sharing a session with a reviewer, that it is trimmed and pattern-checked and not scrubbed of everything, that the file's mode is 0600, and that a person must read it before it leaves the machine.

## 4. The command line

```
kirsch session list   [--workspace <path>] [--all]
kirsch session export --md [--workspace <path>] [--out <file>] [--no-output] [<id>]
```

- **Dispatch.** `session` is handled in `main` beside `run`, before `run` and its shared flag set (`main.go:99-101`), because `list` and `export` are sub-subcommands with flags of their own, and the shared set stops at the first non-flag (section 0). `main` calls `sessionCommand(os.Args[2:], os.Stdout, os.Stderr) int`; the function prints `kirsch: <err>` to stderr for an error, as `main` does (`main.go:110`), and returns the status. It has its own `flag.FlagSet` (`ContinueOnError`, output to a buffer, `-h` to stdout with exit 0, a bad flag to stderr with the flag error, as `parseRunFlags` does, `run.go:213-237`). `usageText` gains a `session` line under Usage and Commands (`main.go:143-175`); `main_test.go:1011` compares `-h` to `usageText` itself, so it follows. `run` itself gets no `session` case: a call to `run([]string{"session"...})` is `unknown command`, which is the truth about that function.
- **Exit codes.** 0 for success, including `list` with nothing to list and `-h`. **1 for everything else**: a bad flag, no `--md`, an unknown subcommand, a missing or ambiguous session, a refused state (1.4), a refused write, a failed config load. That is `exitStatus`'s rule for every subcommand but `run` (`main.go:131-140`). The codes 2 to 5 and 130 are `run`'s (`milestone-8.md:34`) and are not reused.
- **Streams.** The document (or the list) goes to stdout and nothing else does; a diagnostic goes to stderr. Nothing is printed to stdout before the whole document has been built, so an error leaves stdout empty.
- **`--out <file>`.** The document is written to the file instead. The file is **created, never replaced**: `O_WRONLY|O_CREATE|O_EXCL` with mode 0600, so an existing file, and a symlink at that name, make it fail with `<file> already exists; nothing was written`. The parent folder must exist (nothing is created). The name `-` is refused (`write to standard output by leaving --out out`), and an empty one. The content is written whole and the file is synced and closed; on any write error the partial file this call created is removed. There is no `--force` (Q7).
- **`--no-output`** omits every command's output (2.5). It is the one switch that makes an export say less.
- **`[<id>]`** is 1.1's id or prefix. Two or more ids, or an argument after the id, is a usage error.
- **No TTY logic.** The command does not read `TERM`, does not test whether stdout is a terminal, never prompts, never colours, and behaves identically in a pipe and in a terminal. The Markdown has no escape character (3.4). Test 35 pins the output as equal across both, and that neither `export.go` nor `session.go` contains a terminal test.
- **Config.** `config.Load` on the global path, `Validate`, `StateRoot` (`usage.go:34-44`); a failure is exit 1. The catalog is loaded only for `export`, and a catalog that does not load is not an error (2.6).

## 5. Determinism, for the golden test

The document is a function of **the file's bytes and four options** (`Version`, `Home`, `Workspace`, the price function) and of nothing else.

- **No clock.** The only time shown is the id's prefix, parsed as UTC and written `2006-01-02 15:04:05` (`layout.go:36`); the document has no "exported at" line and the log has no other timestamp. `time.Local` is never read, so `TZ` cannot matter. Test 39 runs the same export with `TZ` set to `UTC` and to `Pacific/Auckland` and compares bytes.
- **Order.** Entries are in file order. Anything that would otherwise come from a map is sorted: unknown types and unlisted tools by name, fallback groups in first-seen order from a slice, model segments in first-seen order. No range over a map reaches the output.
- **Numbers.** Integers in plain decimal. Money as `$%.4f` of a `float64` built in file order, each product through an explicit `float64(...)` (Go may fuse a multiply and an add on arm64 and others, and an explicit conversion forbids it, as the Go specification says). The fixtures use rates whose results are exact decimals, so no value sits near a rounding boundary.
- **Text.** UTF-8, LF only, one trailing newline, no trailing spaces, no tab expansion difference (a tab in content is kept as the tab it was).
- **The version** is a parameter. The CLI passes `buildVersion()` (`main.go:77-83`); the golden test passes `0.0.0-test`, and test 33 checks the CLI's string reaches the document.
- **Goldens** are in the repository-root **`testdata/session-export/`**: for each scenario a hand-written `<name>.jsonl` input (under an id-shaped file name) and a `<name>.md` golden. The root `testdata/` is outside the secret scan (`secret-scan.sh:14`), and none of the files holds a secret anyway (test 29 builds its secrets in code from fragments). The golden test only compares. A **separate test**, `TestExportRegen`, rewrites the goldens and is skipped unless `KIRSCH_REGEN` is set, as `internal/tui/regen_test.go:13-14` is; CI does not set it, and `scripts/ci.sh` gains `testdata/session-export` in its `git diff --exit-code` line (`scripts/ci.sh:185`), so a changed golden that was not committed fails CI. A golden changes only in a commit that says why (the `CONTRIBUTING.md` rule for golden screens, `:62`, applies in spirit; a note is added there in step 5f). The fixtures are also **checked against the writers**: test 38 builds the same sessions with the real `Store` and requires the bytes to equal the committed `.jsonl`, so a fixture cannot drift from what Kirsch writes.

## 6. Interactions

### 6.1 m8-d9, the `commit` line

m8-d9's design (section 5.6) adds a session line `{"v":1,"type":"commit","turn":4,"id":"<object id>","subject":"...","files":["a.go","b.go"]}`, written once per commit by `Store.RecordCommit`, queued and not flushed, with a subject cut at 200 runes and at most 200 file names. The m8-d9 design names this note's export as its reader ("a record for m8-d10's export"). It is not built; nothing in this branch writes it.

- **Until m8-d9's step 4d has merged, `commit` is an unknown type** (1.4), and a `git_commit` call, if the tool exists in a log, is an unlisted tool: counted, not described. No code here reads the line.
- **Step 5e** adds the reader and the `## Commits` section once the line is in the integration branch, against the code that was merged, not against this paragraph: each commit as `turn`, `id` (12 digits), `subject` (a span, redacted) and its file names (spans, at most 200), the fields validated (`id` 40 or 64 lowercase hex, `files` a list of clean relative paths, as `validCheckpointPath`, `checkpoint.go:368-386`). A `commit` line that fails validation refuses the export, like any recognised line. Step 5e's brief starts by reading `event.go` and `store.go` for the constant and the writer; if the shape differs from section 5.6 of the m8-d9 note, the code is followed and this note is amended.
- **Not inferred.** A commit made before the line existed, or by a `run_command` of `git commit`, is shown as the command it was, nothing more.

### 6.2 Other deliverables

- **`--shadow` (m8-d4).** The Proposed subsection is the acceptance line `milestone-8.md:49`. A shadow run refuses every command (`milestone-8.md:36`), so its Commands section says `None.` and its Patches section has proposals only. Test 40's `shadow` scenario pins it.
- **`--worktree` (m8-d5).** The Summary shows the worktree record; the sessions are found by `--workspace` (Q17).
- **Checkpoints and undo (m8-d6).** Read for the cross-check (2.4) and the `undo` events (2.1).
- **Nudge (m8-d8).** A `nudge` line is a Session events bullet. The turn it names and the `turn.completed` that follows are the order spec `kirsch-plan.md:448` states.
- **Hooks (M8.5).** `hook_ran` and `read_only` bullets, no payload (none is recorded, `event.go:200-222`).
- **Compaction.** Only a bullet; the export never rebuilds the compacted conversation and does not call `Resume`.
- **Resume.** An export of a resumed file shows every run; the export does not call `Resume` (it needs the lines, not a conversation).
- **The usage report (`kirsch usage`)** and `usage.json` are separate and are not read.

## 7. Tests

Each test names what it pins and its control: a case that must be able to fail. Tests in `internal/session` are in `export_test.go`, `export_text_test.go`, `export_list_test.go` and `export_golden_test.go`; tests in `cmd/kirsch` are in `session_test.go`. A helper builds a session file in a temp folder from lines, as `long_lines_test.go:37-45` does.

**Reading and selection (step 5b)**

1. `TestExportRefusesMidFileInvalidLine`: valid lines, one invalid line, valid lines → `ErrMalformedSession`, the message names the line number, nothing is returned. Control: the same file with the bad line **last** exports, with the torn note.
2. `TestExportTornFinalLine`: a final line cut mid-token, with no newline → exported to the last valid line; the Summary says `ends at a torn final line (N bytes ignored)` with the right N; the earlier content is whole. Control: the same file complete has no note.
3. `TestExportRefusesUnsupportedVersion`: `"v":2` and a line with no `v` → refused with the line number. Control: `v:1` exports.
4. `TestExportRefusesOrphanToolResult`: a `tool.completed` with an id no earlier call holds → refused. Control: `Resume` refuses the same file (`resume.go:147-149`), run in the same test, so the two agree.
5. `TestExportUnfinishedCall`: an `apply_patch` call and a `run_command` call with no result at the end of the log → `outcome unknown` and `no result recorded`, never applied. Control: with the results present they read applied and `exit 0`.
6. `TestExportUnknownTypesCounted`: lines of types `zzz`, `patch_queued`, `fork`, a 40-character type name with an escape in it, and 40 distinct names → not shown, counted by cleaned name, sorted, the first 32 listed and the rest counted. Control: a known type is not in the list.
7. `TestExportNoTurnsRefused`: an empty file, and one with only `model_changed` and `hook_ran` lines → refused, `holds no turns`. Control: a file with one turn exports.
8. `TestExportReadsOnly`: export a torn file; bytes, size, mtime and the folder's entries are unchanged. Control: `session.New` on a copy of it truncates the copy.
9. `TestExportRefusesNonRegularFile` (unix): a symlink to a good session, a FIFO, a directory named `<id>.jsonl` → each refused without blocking. Control: the regular file exports.
10. `TestExportRefusesOversizeFile`: `maxExportFileBytes` is a package variable (a test seam, documented as such, as `syncDirFunc` is, `checkpoint.go:696-698`), lowered; a file just over → refused; just under → exported.
11. `TestSelectSession`: full id; unique prefix (8 characters); ambiguous prefix → error naming at most five ids; a prefix of 7 characters; `../x`, `/abs/path`, `a/b`, `x.jsonl` and an id with a NUL → no match, and the opened path is asserted to be in the folder listing; default selection skips an empty file and a no-turn file and takes the newest with a turn. Control: with no `index.json` and with a garbage `index.json` the same selection results.
12. `TestListSessions`: order newest first; the six columns; the limit 20 and the `N older sessions not shown` line; `--all` and its 200 cap; skipped entries counted (a `.checkpoints` folder, `.lock`, `notes.txt`, a symlink to a session, a directory); no-turn files hidden and counted; each STATUS value (`success`, `cancelled`, `error`, `incomplete`, `torn`, `unreadable`); a hostile first message cleaned and redacted; an empty or missing folder prints `No sessions recorded for this workspace.` and exits 0. Control: the table with the sort reversed differs.
13. `TestExportLiveSession` (unix): a held lock (`session.Acquire` in the test, as `lockprobe_test.go` does) → the newest session is refused; an older one is exported; a lock error path gives `lock state unknown` in the Summary. Control: a released lock exports the newest.

**Content (steps 5b and 5c)**

14. `TestExportSectionOrder`: the headings of a full session are exactly the list of section 2, in that order; an empty subsection reads `None.`; `## Commits` is absent with no `commit` line. Control: a document with two headings swapped fails the comparison helper.
15. `TestExportPatchStates`: a table of results, each its state: applied; applied with the auto-approval suffix; applied with a hook note; rejected; failed with each of `patch_conflict`, `tool_input_invalid`, `cancelled`, `internal_error` (the checkpoint refusal) and one unrecognised prefix; proposed (with its `patch_proposed` line); an `ok:true` with an unknown text → unclassified; no result → unknown. Control: an `ok:false` result whose content contains `patch applied` after its first words is **failed**, not applied.
16. `TestExportProposedUsesRecordedDiff`: the diff shown is the `patch_proposed` one; when the call's input differs, Export notes says so; a proposal with a wrong digest or an out-of-order `n` refuses the export (the error of `LoadProposals`). Control: matching input and a valid proposal give neither note nor refusal.
17. `TestExportCheckpointCrossCheck`: equal counts give no note; one fewer sealed checkpoint than applied patches gives the note; applied patches and no checkpoint line (an old session) gives the other. Control: the note never changes a patch's state.
18. `TestExportCommands`: each row of the 2.5 table, including `command_failed: signal: killed`; the argv quoting rule (a space, a tab, a quote, a backslash, an empty element); `cwd` and `timeout_seconds` shown only when set; no duration anywhere. Control: a command whose output contains the text `exit status 9` is `exit 0`.
19. `TestExportCommandOutputTrim`: 40 lines exactly → no marker; 41 → the marker with the right count; a 300-rune line is cut at 240 with `...`; the 8 KiB cap acts and says so; a multi-byte character at each cut point is not split; the tool's own truncation is reported as `output capped by the tool`; the `command_failed:` header is removed from the fence. Control: a 20-line output is shown whole.
20. `TestExportOmitsEnvAndCredentialOutput`: `env`, `/usr/bin/printenv`, `cat .env`, `cat key.pem`, `head -n 3 ~/.npmrc` → `[output omitted: ...]` with the right reason. Control: `go test ./...` shows its output.
21. `TestExportNoOutputFlag`: with `OmitOutput`, no command output appears and every marker says `omitted by --no-output`. Control: without it the output is there.
22. `TestExportFilesAndSearches`: unique files in first-read order with read counts; failed reads counted and not listed, an absolute path among them; searches show query, regex, glob and state; other tools are counted by sorted name. A canary string placed in every `read_file` and `search_code` result is absent from the document.
23. `TestExportNeverShowsWhatItDoesNotRender`: canaries in `assistant.thinking` content and signature, a `compaction.applied` summary, a mid-session `assistant.message`, an `assistant.delta`, a `git_diff` and `list_files` result, a `read_file` result, and the checkpoint paths' neighbours: none is in the output. Control: a canary in the final report **is**.
24. `TestExportModelsAndCost`: no `model_changed` → `Not recorded` and `Cost: not computed (the log names no model)`; one model, priced → the exact figure and the estimate label; two segments; a `fallback_used` with `ok:true` → not computed; a compaction call → listed, unpriced, excluded; a flat-priced model → not computed; no price function → not computed; token sums equal `LoadUsageTotals` on the same file. Control: a `fallback_used` with `ok:false` does not stop the computation.
25. `TestExportTurns`: statuses counted, including `incomplete`; prompts merged per turn; later prompts list capped at 20.
26. `TestExportFinalReport`: the last text-only assistant message; a log ending in a tool call says so; a log ending before any reply says so; the 32 KiB cap.
27. `TestExportSessionEvents`: `nudge` (with a command containing a space), `undo` ok and not ok, `hook_ran` with and without `error`, `read_only`, a grant with a secret in its pattern (redacted), `scopes_cleared`, a compaction (range only), the Summary's worktree and agent. The worktree line shows no absolute path.
28. `TestExportCommitLine`: **step 5e only**: valid `commit` lines render; an invalid id or a non-list `files` refuses. Control: a log with no `commit` line has no `## Commits`.

**Safety (steps 5a, 5c)**

29. `TestRedact`: a table, each rule with positive rows and negative rows (a sentence containing the word `token`, `PASSWORD` in prose without a value, a URL without credentials, a path ending in `.key`); secrets are built from fragments in the test (`"sk-" + "ant-" + ...`), never as literals; each hit is counted by rule; a 1 MiB input of near-misses finishes under a bound.
30. `TestExportHidesLocalPaths`: the options' home and workspace, `/Users/alice/x`, `/home/bob/x`, `C:\Users\carol\x` in argv, output, diff and final report → `~`, `<workspace>`, `~/`. Control: a relative path and `/usr/bin/go` are unchanged.
31. `TestExportNeutralisesMarkdown`: as 3.4, with the naive-renderer control that must fail.
32. `TestExportSizeLimits`: each cap of 2.3 acts with its marker; a document over the whole-document cap is refused and returns nothing (the cap is lowered with a seam variable); the diff cap's marker carries the whole diff's sha256.

**Command line (step 5d)**

33. `TestSessionExportCommand`: a state root in a temp folder (the global config's `storage_dir`; a project file with a `storage_dir` is ignored, section 1.1); `session list` and `session export --md` write only to stdout, stderr is empty, exit 0; the document contains the version `buildVersion()` returned.
34. `TestSessionCommandErrors`: no `--md`; `export --json`; an unknown subcommand; `session` alone; `-h` (stdout, exit 0); a bad flag; two ids; a missing session; an ambiguous prefix; a refused state; each exits 1 with `kirsch: ...` on stderr and an empty stdout. `--out`: an existing file (its bytes unchanged), a symlink at the name, a missing parent folder, `-`, an empty value → refused and nothing written; success creates a 0600 file whose bytes equal what stdout would have held; a failing writer removes the partial file. Control: the success case.
35. `TestSessionNoTerminalLogic`: the output with stdout a file, a pipe and a `bytes.Buffer` is identical; no `0x1b` byte; a source scan finds no `ModeCharDevice`, `isatty` or `Getenv("TERM")` in `export*.go`, `list.go` or `session.go`. Control: the scan's own self-test on a string that contains one.
36. `TestSessionWiring`: `main` reaches `sessionCommand` for `session` (the way `TestRunWiresStartThroughSharedFunctions` pins start, `main.go:954`); `usageText` names `session`; `run([]string{"session"})` is `unknown command`.
37. `TestExportToolTextsMatchTheTools`: in `cmd/kirsch`. Real `ApplyPatch` (approved, in a temp repository) → content begins with the export's `patch applied` constant; real `ShadowApplyPatch` → `patch proposed (#`; `tool.Fail(tool.KindPolicyDenied, "patch rejected").Error.Error()` → the rejected constant; the 14 kinds of `tool.go:25-40` equal the export's list; `run_command` results for exit 0, 1, a timeout and a denial begin with the table's prefixes; the agent's `cancelled` and `not run:` strings. Control: a constant altered by one character fails.

**Fixtures, determinism, fuzz (steps 5c and 5f)**

38. `TestExportFixturesMatchWriters`: each fixture is built with the real `Store` methods (`Record`, `RecordTurnStarted`, `RecordUsage`, `RecordCheckpointBefore`, `RecordPatchProposed`, `RecordNudge`, ...) into a temp file and compared with the committed `.jsonl` byte for byte. Control: a fixture edited by one byte fails.
39. `TestExportDeterministic`: 50 runs byte-equal; equal under `TZ` `UTC` and `Pacific/Auckland` and `GOMAXPROCS` 1 and 8; equal from two working directories; ends with exactly one `\n`; no `\r`.
40. `TestExportGolden`: scenarios `full` (task, two models, reads, searches, applied, rejected, failed, commands with a long output, a nudge, an undo, a final report), `shadow` (proposals with diffs, no commands), `torn`, `minimal` (one turn, no tools), `hostile` (injection strings, no secrets). The test only compares. Control: a helper `diffGolden` run on a golden with one byte changed reports a difference. `TestExportRegen` (skipped without `KIRSCH_REGEN`) rewrites them.
41. `TestExportReadsLineOver64KiB`: in `long_lines_test.go`'s list of entry points (`long_lines_test.go:47-186`): a 200 KiB `tool.completed` line, with turns before and after it, exports whole.
42. `FuzzExport`: arbitrary bytes as a session file never panic, never return text with a control character, a bidi character or an unbalanced fence, and either return an error or a document; the seed corpus runs on every `go test`, and `scripts/fuzz.sh` finds the target by itself (`fuzz.sh:26-27`).

## 8. Build split

Each step is reviewed on its own before the next starts, and **each step leaves `npm run check` green on its own**: no step relies on a later one to satisfy a test, a linter or a doc check. The package's new files are `export.go` (options, the scan, `Export`), `export_text.go` (cleaning, redaction, fences and spans, trimming), `export_render.go` (the document) and `list.go` (`ListSessions`); the row's "owns" names `export.go`, and the others keep it readable and are named here so they are not a surprise.

- **5a. Text safety.** `internal/session/export_text.go` and its tests: the cleaning, the redaction rules, the fence and span helpers, the trimming, the path hiding. Tests 29, 30 (at the helper level) and 31's checker with its naive-renderer control. Pure functions with no wiring. `unused` counts uses in test files of the same package (golangci-lint runs with tests by default); if it disagrees, 5a and 5b are merged and the split note says so.
- **5b. The scan.** `export.go` (options, `maxExportFileBytes`, the single-pass reader, the state table of 1.4, session selection `ResolveSession`, the live check) and `list.go`, with tests 1 to 13, 41. It returns the facts, not Markdown (`scanSession`), plus `ListSessions`. Callers: tests only until 5c and 5d.
- **5c. The document.** `export_render.go` and `Export`: sections 2.1 to 2.6, the patch and command rules, the tool texts as constants, the cross-check, the caps; tests 14 to 27, 32, 38 to 40, 42, and the fixtures and goldens under `testdata/session-export/`. `scripts/ci.sh` gains the golden directory in its `git diff --exit-code` line (so a golden that moved fails CI), `CONTRIBUTING.md` gets one sentence for the new goldens. Test 31 runs on the whole document here.
- **5d. The command.** `cmd/kirsch/session.go`: `sessionCommand`, `parseSessionFlags`, `runSessionList`, `runSessionExport`, the `--out` writer; `main.go` (the dispatch line and `usageText`); tests 33 to 37. After this step `kirsch session list` and `export --md` work.
- **5e. The commit section.** After m8-d9's step 4d is in the integration branch: the reader and `## Commits` (6.1), test 28. If m8-d9 has not landed when 5d is reviewed, 5e waits and the deliverable is accepted without it, with `commit` an unknown type and a line in the DEBRIEF.
- **5f. Docs and plan.** Section 9. `plan/spec/kirsch-plan.md` §7 (a paragraph, "Session export (m8-d10, amendment N)": what is exported, that no line type is added, and the contract between the export and the tool texts), `plan/milestones/milestone-8.md:42` (an "amended" note), `plan/PROGRESS.md` at merge.

### Coverage and consistency check

For each step, the repository-wide tests, linters and checks that iterate over what the step adds, and where each is satisfied. This was done by searching `internal`, `cmd`, `scripts` and the lint config at the head of the worktree; **nothing was run**. A search that finds no test is a statement about the search; the real gate is `npm run check` at the end of each step.

| New thing | Step | Test, linter or check that iterates over it | Satisfied in |
| --- | --- | --- | --- |
| Imports of `internal/session` (`internal/patch`, `internal/textsafe`) | 5a, 5c | `TestImportRules` (`internal/arch/imports_test.go:96-102`: `session` may not import `tui`, `provider`, `tool`, `policy`, `workspace`); `scripts/ci.sh:178` runs it by name. `patch` and `textsafe` are allowed; `textsafe` must stay a leaf (its own rule, `:108-113`) | 5a and 5c each run it |
| A reader of session logs | 5b | `long_lines_test.go` lists each reader as an entry point; `fuzz_test.go` holds the session fuzz target; `scripts/fuzz.sh` finds `Fuzz*` by `go test -list` | 5b (test 41), 5c (test 42) |
| Unexported helpers used only by their tests | 5a | `unused` (`.golangci.yml:9`) | 5a, with the merge fallback named above |
| A CLI subcommand | 5d | `TestUsageNamesTrust`-style tests (`trust_test.go:402`) and `main_test.go:1011` read `usageText`; `run_test.go:303`; an `unknown command` test | 5d (test 36) |
| `#nosec G304` on `os.Open` of a caller path | 5b, 5d | `gosec` in `npm run security`: existing readers carry a `// #nosec G304 -- ...` reason (`proposal.go:410-411`) | 5b, 5d, each with its reason |
| Golden files | 5c | `scripts/ci.sh:185` checks only `internal/tui/testdata` | 5c (the line gains `testdata/session-export`) |
| A fixture with a secret-looking string | 5c | `scripts/secret-scan.sh:14-20`: `testdata/` and `_test.go` are skipped, `internal/session/testdata/` would **not** be | 5c puts fixtures at the root `testdata/`; secrets are built in code |
| `Store` methods used to write fixtures | 5c | none; test 38 only calls them | 5c |
| The `commit` session line | 5e | no test enumerates the `eventType*` constants (m8-d8 section 9 table) | 5e |
| A new subcommand name in docs | 5f | a search of the tests that read `doc/usage.md` and `README.md` (`header_test.go`, `highlight_test.go`, `slash_coverage_test.go` in `internal/tui`) finds none that needs a command documented | 5f |
| `usageText` line | 5d | `TestUsageTextLists*` tests assert their own flag only | 5d |

## 9. Docs and plan

- **`doc/usage.md`**: a new subsection, "Exporting a session", beside `kirsch usage` (`doc/usage.md:930`): the two commands, how a session is chosen, what the document holds and, in the same words as the document's own note, what it does **not** show (file contents, search results, thinking, compaction summaries) and that output and diffs are trimmed and checked for common secret patterns, **not guaranteed clean**; that `--out` never overwrites and writes 0600; that a running session is refused; that a worktree's sessions are found with `--workspace`; the exit codes. The page `doc/sessions.md` that `milestone-8.md:71` names does not exist; the section lives in `usage.md` and m8-d11, which owns `doc/headless.md`, `doc/configuration.md`, `doc/usage.md` and `CHANGELOG.md` (`milestone-8.md:43`), may move it (Q14).
- **`README.md`**: one paragraph after the `kirsch usage` paragraph (`README.md:178`).
- **`doc/how-it-works.md`**: unchanged unless a search in step 5f finds it describing the session log as write-only.
- **`doc/wiki/`**: not changed. The wiki pages are written for a released version and re-published by the operator at a release (the rule m8-d8's note section 7 states); the export is a release-prep item for the v0.4.0 wiki update, named here so it is not lost.
- **`CHANGELOG.md`**: bullets under `### Added` of the single `## [Unreleased]` heading (`CHANGELOG.md:8-10`), never a second heading: `kirsch session list` and `kirsch session export --md`, with the limits and the safety statement in one sentence each. A `### Security` bullet (`CHANGELOG.md:33`) for the redaction and omission rules is warranted because the export is a data path out of the machine.
- **`plan/spec/kirsch-plan.md`**: §7, one paragraph after the *Verify nudge* paragraph (`:448`), and a numbered entry in the amendment log (`:614` onward), N being the next free number at build time (126 is the last in use; m8-d9 will take 127 or later, which is a merge conflict by construction, section 10).
- **`plan/milestones/milestone-8.md:42`**: an "amended" note in the style of rows 36 to 40: the section order, `session list`, the restrictive defaults.
- **`plan/PROGRESS.md`**: one dated line at merge. No master-checklist tick.

## 10. Open questions, restrictive defaults

**The reading of "restrictive" used throughout** (the orchestrator's choice for this feature, stated once so the operator can overturn any default in this one place): **when the log or the code leaves a doubt, the export shows less and says that it did**, and it **refuses rather than shows a part as the whole**. It never writes a thing the log does not hold, never reads anything but one session file, and never changes a file.

| ID | Question | Default taken | Other way |
| --- | --- | --- | --- |
| Q1 | Which files may be exported? | Only a session in the current workspace's folder, chosen by id or id prefix. | `--file <path>` for any JSONL file (a path from the user would need the section 1.4 checks anyway). |
| Q2 | Which session does a bare `export --md` take? | The newest that holds a turn. | The index's last session; or require an id. |
| Q3 | The log names no model unless an override was set, so cost cannot be computed for most sessions. | Tokens always; money only when the log names every model (2.6); the model section says `Not recorded`. | Write a `model_changed` line at every session start (a writer change in `internal/app`, a different deliverable, and it would change `HoldsOnlyChoices` accounting, `model_choice.go:122-156`); or take the model from today's config, which can be wrong. **This is the largest gap between the done-when ("cost") and the record, and is surfaced here for the operator.** |
| Q4 | A session that may be open? | Refuse the newest session while the workspace lock is held. | Export it with a banner and an `--allow-open` flag. |
| Q5 | Command output in the export? | Included, trimmed, redacted, and omitted whole for the env and credential-file cases; `--no-output` drops all of it. | Omit by default, with `--with-output` to include it (the spec row says "commands with trimmed output", so the default follows the row). |
| Q6 | Full diffs for applied, rejected and failed patches? | Yes, capped at 4000 lines and 256 KiB, redacted. | Diffs only for proposals; the others as paths and counts. |
| Q7 | Output file? | Stdout by default; `--out` creates and never overwrites, 0600. | `--force`; or a default file name. |
| Q8 | A bad line in the middle of a file? | Refuse. | Export up to it, as `Resume` reads it, with a banner. |
| Q9 | Redaction depth? | The rules of 3.3 and the omissions of 2.5, stated to be a backstop. | None (rely on trimming only); or an entropy rule, with false positives. |
| Q10 | Thinking and compaction summaries? | Never shown. | An `--include-thinking` switch (not built). |
| Q11 | The `commit` line? | Read in step 5e after m8-d9 lands; an unknown type until then. | Infer commits from `git_commit` tool results (the tool result text is not a stable record). |
| Q12 | Other formats and commands? | Only `--md`, only `list` and `export`; no `--json`, no deletion, no cross-workspace listing. | Each is a later deliverable. |
| Q13 | Prompts after the first? | A count and the first line of each of the first 20, 120 runes. | The first prompt only; or all prompts in full. |
| Q14 | Docs page? | A section in `doc/usage.md`; no `doc/sessions.md`. | Create `doc/sessions.md` as `milestone-8.md:71` names it. |
| Q15 | Identity in the header? | The session id, the kirsch version, no path, no project name, no user. | Add the workspace folder's base name. |
| Q16 | Does `list` probe the lock? | No. | Mark the live session with `*`; costs one probe. |
| Q17 | Sessions of a worktree? | Found with `--workspace <worktree folder>`; documented. | A `--worktree <name>` flag on both commands, reusing `cmd/kirsch/worktree.go`. |
| Q18 | Redacting known home paths of another machine? | Best effort: the exporting user's paths exactly, others by the generic form. | Record the home at session start (a writer change). |

## 11. What overlaps m8-d9

m8-d9 changes `internal/session/event.go` (the `commit` constant), `internal/session/store.go` (`RecordCommit`), `internal/app/app.go`, `internal/tool`, `internal/policy`, `plan/spec/kirsch-plan.md` (§7 paragraph, a §3 table row, an amendment), and in its docs step `doc/usage.md`, `doc/how-it-works.md`, `doc/hooks.md`, `CHANGELOG.md`, `plan/milestones/milestone-8.md:41` and `plan/PROGRESS.md` (m8-d9 design, sections 5.6, 7 and 9).

| File | m8-d10 touches | Conflict expected |
| --- | --- | --- |
| `internal/session/event.go`, `store.go` | **no** (5a to 5d add new files; 5e reads the constant m8-d9 adds) | none, but 5e depends on m8-d9's 4d |
| `plan/spec/kirsch-plan.md` | §7 paragraph and the amendment log tail | yes, line-level: the amendment numbers (both take "the next free number") and the end of the §7 paragraph run |
| `CHANGELOG.md` | bullets under `### Added` and `### Security` of `[Unreleased]` | yes, line-level at the end of the list |
| `plan/milestones/milestone-8.md` | row 42 | adjacent to row 41; a textual conflict only if the rows' lines are joined |
| `plan/PROGRESS.md` | a dated line | yes, line-level |
| `doc/usage.md`, `README.md` | a subsection near `:930` and a paragraph at `:178`; m8-d9 edits `:1571` and `:1631` | none expected (different places) |
| `cmd/kirsch/main.go` | the dispatch line near `:99` and `usageText` (`:143-175`); m8-d9 touches no part of it that this note found | none expected |
| `scripts/ci.sh`, `CONTRIBUTING.md` | one line each | none expected |

The order of the merge decides which amendment number is which; whoever merges second renumbers its entry in the same merge commit.

## 12. What is not in this deliverable

- No new session line type, no change to any writer, no change to `Resume`, repair or any existing reader.
- No `--json` or other export format, no import, no deletion or pruning of sessions, no listing across workspaces.
- No model call, no summary of the session, and no network.
- No reading of workspace files, checkpoint copies, `index.json` or `usage.json`.
- No change to exit codes of `kirsch run`, to approvals, grants or policy.
- No `doc/headless.md` or event-schema work (m8-d11).
