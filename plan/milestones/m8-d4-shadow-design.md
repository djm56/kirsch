# m8-d4: Shadow mode, design

Status: design for review. No Go code is written by this document. The build implements it as four coding steps, A to D (section 10), each followed by its own review.

Revision 2 (fix round 1, answering review step 3 of the first version): the way hooks are stopped is now two layers that each work against the current code (section 6); the call order of `SetShadow` and `SetHeadless` is one order everywhere (sections 1, 7, 10.4); the data-root check is placed before the first write and covers every path a run writes (section 2); the M8.5 text this design suspends is listed in full (section 6.1, U14); a shadow run with no `--approve` file says so at start (section 7.1); the citations are corrected.

Done-when, from `milestone-8.md:36` (m8-d4):

> `--shadow`: patches validated and recorded as `patch_proposed` with full diff, not applied; tree-modifying commands refused; report lists proposed patches

The operator's acceptance line is `milestone-8.md:49`: "Same with `--shadow`; tree unchanged; `kirsch session export --md` shows the proposed diff." The export is m8-d10; this deliverable writes the record it reads (section 9).

**One change to the row.** The row says "tree-modifying commands refused". This design refuses **every** `run_command`, because "tree-modifying" is a class of bypass and not a list of names, and no command can be proved read-only (section 4). The row is amended (`milestone-8.md:36`, marked "amended 2026-12-29, m8-d4") and open question U1 puts the choice to the operator.

Decisions already made that bind this note:

- **M8.5 hooks plan** (`milestone-8.5-hooks.md:518`): in shadow mode a patch is not written, so `patch_applied` does not fire, and a `patch_proposed` is not a `patch_applied`. This note keeps that. The same line says a command that ran fires `command_finished`; that sentence cannot hold here, because no command runs and no hook runs (section 6, U7). It is not the only D13 text that stops holding in a shadow run: section 6.1 lists all of it, and the plan amendment (section 10.5) marks it superseded.
- **m8-d6** (`m8-d6-checkpoint-design.md:66`, `:388`): a patch that is only proposed never reaches `Commit`, so it has no checkpoint. If m8-d4 wraps `Commit`, `Begin` stays immediately before the real `Commit`. This design does not wrap `Commit`: it never calls it (section 3.1).
- **m8-d3** (`m8-d3-policy-file-design.md`): a headless run denies everything unless `--approve` names a file. Shadow mode never widens that (section 3.2, U3).
- **m8-d1 and m8-d2**: a headless run starts a new session and never resumes one (`startSession`, `cmd/kirsch/run_driver.go:478-493`); the exit codes and their precedence are fixed (`cmd/kirsch/run_observe.go:23-33`, `:356-376`).
- **Operator decisions of 2026-12-24 and 2026-12-29** (mission brief): the design is reviewed before any build; each open question takes the more restrictive choice and is listed for the operator (section 13); no change to the TUI.

Every claim about the existing code names the file and line it comes from. The citations of sections 0 to 4 were first read at the head of the v0.4.0 integration branch and were re-read against the m8-d4 branch as built (review 5d S6, fix step 6-c); a citation is to that tree, and a merge may move a line again. The sync of this branch with the integration branch (m85-d6, m85-d7, m85-d8) moved lines in `internal/app/app.go`, `internal/app/hooks.go`, `internal/config/hooks.go`, `internal/textsafe/textsafe.go`, `cmd/kirsch/main.go`, `cmd/kirsch/trust.go` and `milestone-8.5-hooks.md`; every citation of sections 0 to 6 and 10 to those files was re-read against the synced tree (step 6 of the merge mission). Where the plan text and the code disagree, the code is followed, and section 0 says where. One git behaviour was **observed** (run in a throwaway repository made outside the kirsch checkout, with git 2.48.0); every other statement about git is **documented** (git's manual or source, not run) and marked so. Nothing was run in the kirsch repository or its worktrees.

**Mission filter** (`milestone-8.md:8`: one loop, one session, one pane; patch-only editing; approval-first; local-first; tool output as data):

- *Approval-first.* A shadow run has no person to ask. A patch still goes through the same approval the real run would use, so the proposals are the ones a real run would have applied. The flag never approves anything the policy would deny.
- *Patch-only editing.* The model's only way to change a file stays `apply_patch`; in a shadow run that tool records instead of writing. The model gains no new way to edit, and loses `run_command`.
- *Local-first.* No network, no new dependency.
- *Tool output as data.* A proposed diff is text the model wrote. It is cleaned before it reaches a terminal (section 8) and is never read as an instruction.

## 0. What the code does today (verified)

- **`apply_patch` stages before it asks, and staging writes into the working tree.** `ApplyPatch.Invoke` parses (`internal/tool/apply_patch.go:185`), resolves every path (`:190-212`), calls `patch.Stage` (`:215`), asks for approval (`:231`), checks the context (`:254`), calls `Checkpoints.Begin` (`:266`) and `handle.Commit()` (`:281`). `Stage` writes each changed file's new content to a temp file made with `os.CreateTemp` in the **target's own directory**, in one place, `writeStagedTemp` (`internal/patch/apply.go:891`, the `CreateTemp` at `:896`), called from `applyCreate` (`:925`), `applyModify` (`:1018`) and a rename with edits (`applyRename`, `:1302`). A pure delete (`applyDelete`, `:1245`) and a pure rename (`applyRename`, `:1287-1293`) write none. The docblock says the handle holds those files "until Commit or Discard" and that they "are not automatically cleaned up if the handle is abandoned" (`:497-501`). So a shadow run that used `Stage` would create and remove files in tracked directories, and a kill between the two would leave them. The milestone row's "owns" column says `apply_patch` dry-run; `Stage` as built is not a dry run of that kind. Section 3.1 adds one.
- **Everything that decides a patch before `Commit` is reusable.** The parser, the path resolution, `patch.CheckDistinctPaths` (reads the disk, writes nothing, `apply.go:416-451`), the hunk placement in `modifyContent` (`:1040`, the pure half of `applyModify`, `:1002-1034`, which writes at `:1018`) and the approval call are separate from the write.
- **`run_command` execs after approval.** The call is `exec.CommandContext` at `internal/tool/run_command.go:231`. The refusal before it goes through `refused(t.Approver, ...)` (`:168`); `Approver.Refused` is the m8-d3 seam (`apply_patch.go:78-85`).
- **The git tools.** `git_status` runs `git status --porcelain` through `RunGit` (`internal/tool/git.go:61-67`, `RunGit` at `:480`). `git_diff` runs `git diff` in three kinds of pass: the file listing (`changedFiles`, called at `:141`, defined at `:386` and running git at `:394`, with `--name-only`), then, for each batch, a second name listing (`:331`) and the diff itself (`:343`); the diffs use `--no-ext-diff --no-textconv` (`diffBaseArgs`, `:354-364`). Every one of them is a `git diff`. The observation below is of `git diff --no-color`; the `--name-only` form was not run separately, and the design treats it the same, since refusing the whole tool is the only choice that does not depend on it. `RunGit` removes the repository variables from the environment and adds no `--no-optional-locks`.
- **Observed: `git diff` writes the index even with `--no-optional-locks`.** In a throwaway repository (git 2.48.0) a tracked file was rewritten with identical content, so its stat data no longer matched the index. `git ls-files --debug` printed the index's recorded `mtime` and `ino`. After `git --no-optional-locks status --porcelain` they were unchanged. After `git diff --no-color` they matched the file's new stat data: the index had been rewritten. The same held after `git --no-optional-locks diff --no-color`. So `git status` can be made not to write the index and `git diff` cannot, with that flag. The comparison was of the index's recorded stat data (`ls-files --debug`), not of the file's bytes, because this step's rules forbid naming a path under `.git` in a command; the build's snapshot test compares the bytes (section 11).
- **Every `kirsch run` already starts with a plain `git status`.** `Workspace.refreshMeta` runs `git status --porcelain` through `w.git`, with no flags (`internal/workspace/workspace.go:611-647`, the status call at `:640`; `git` at `:495-498`). `Branch()` and `IsDirty()` call it (`:419-432`), and the session prompt's environment block calls both (`internal/app/app.go:1435-1436`). A read-only variant exists from m8-d6 (`gitReadOnly`, `workspace.go:503-506`: `--no-optional-locks` and `core.fsmonitor=false`; `RefreshMetaReadOnly`, `:444`), which before this build only `/undo` used. Documented: a plain `git status` may refresh and rewrite `.git/index`, and runs the program named by `core.fsmonitor`. So the guarantee of section 2 would already be broken at start-up unless the meta read is changed; step C adds the latch (`SetMetaReadOnly`, `:453`, which `refreshMeta` reads at `:615`). `workspace.Detect` runs `git rev-parse` only (`workspace.go:101`, `:123`). One more plain `git status` sits outside `refreshMeta`: `Workspace.DirtyCount` calls `w.git("status", "--porcelain")` itself (`workspace.go:470-478`, which as built takes `gitReadOnly` once the latch is set). Its only caller is `App.StatusInfo` (`app.go:2996`), which only the TUI's `/status` reaches (`cmd/kirsch/main.go:1194-1195`), so a `kirsch run` never calls it; section 5 closes it anyway, so a later caller cannot reopen the hole. The TUI's header read, `WorkspaceInfo` (`app.go:3402-3414`), goes through `Branch()` and `IsDirty()` and is TUI-only too.
- **The other reads.** `search_code` runs `rg --json --no-config ... -- <query> .` (`internal/tool/searchcode.go:176-193`): the query follows `--`, so it cannot be an option, and `--no-config` ignores the user's config. `read_file` and `list_files` only read.
- **Tools are registered in `New` and a name registered twice is replaced.** `internal/app/app.go:1092-1099` registers `read_file`, `list_files`, `search_code`, `git_status`, `git_diff`, `apply_patch` (with `Checkpoints`) and `run_command`; `Registry.Register` replaces by name (`internal/tool/tool.go:96-101`). The registry's names are what the model is offered (`agent_profile.go:322-332` filters them by profile), and a profile-withheld call is answered by `refusal` (`agent_profile.go:334-350`, used at `app.go:497-500`).
- **A successful `apply_patch` is recorded as touched files** (`app.go:522-524`, where a shadow run is skipped), which `/files` shows and m8-d9's `git_commit` reads. A proposal is not a change.
- **Headless is already strict.** `SetHeadless` (`internal/app/headless.go:60-79`) answers approvals with no card; `approvalOutcomeFor` allows only when the App's answer and the frontend's are both allow-once (`:107-112`). `UndoPlan` and `Undo` refuse on a headless App: `ErrHeadlessUndo` is declared at `internal/app/checkpoint.go:82-85`, and the refusal is made by `undoPrologue` (`:1078-1080`). Before this build `RefusedApproval` counted a refusal made before approval was asked only when an approval file was loaded; as built it also counts in a shadow run (`internal/app/approval_file.go:82-90`, the test at `:83`).
- **Exit 4.** `Denied > 0` gives 4, below 5, 3 and 2 and above 0 (`exitCodeFor`, `run_observe.go:361-376`); a signal outranks all (`run_driver.go:352-361`).
- **Hooks.** `app.New` builds the host only when `cfg.Hooks` is not empty (`app.go:1102-1104`), and every entry point returns at once on a nil host (`internal/app/hooks.go:2174-2178`, `:2430-2434`, `:2634-2637`); a nil host is the state of every run with no hook configured. Building the host starts no goroutine and runs nothing: it copies the list and makes two child contexts of the root, which `App.Close` releases by cancelling the root (`newHookHost`, `hooks.go:641-691`). In `kirsch run` the tool-side events fire from `toolExecutor.Invoke` (`hookBegin` at `app.go:446`, `fireToolEnd` at `:529-530`) and `session_end` fires through `headlessEndSession` (`run.go:472`); `session_start` is called only on the TUI path at this head (`startSessionHooks`, `cmd/kirsch/main.go:1089-1112`, whose only caller is `startupPostAttach`, at `:1042`).
- **Hooks cannot be dropped by clearing `cfg.Hooks` before `buildApp`.** `buildApp` calls `cfg.ResolveHooks(st.Trusted)` (`main.go:965`; before m85-d7 it passed `false`, and `Load` still calls it with `false`), which rebuilds the list from the config's private layers and assigns `c.Hooks` (`internal/config/hooks.go:361-383`): a value cleared before that call is written back. The only place between that call and the App's read of `cfg.Hooks` is the adjust loop (`main.go:966-968`), which runs before `app.New` copies `*cfg` (`:969`); `startRun` builds its `adjust` slice for it in `runAdjusts` (`run.go:492-513`, `--max-turns` at `:508`, the shadow clear `clearHooks` at `:511` and `:519`).
- **Events.** An `internal/event` type holds strings, ints, floats, bools and `[]string` (`internal/event/event.go:4-9`); `jsonfe` lists the lines it writes in `Types` (`internal/jsonfe/jsonfe.go:90-118`, `patch_proposed` as the last entry) and scrubs every string field before encoding (`encodeEvent`, `:212-221`, through `scrubValue`, `:185-197`). `textsafe.Scrub` removes terminal escapes, turns CRLF into LF and replaces every other control character with a bullet (`internal/textsafe/textsafe.go:168-192`, `Scrub` at `:180`). So a CRLF diff written to the stream is not byte-exact (section 9).
- **The session file.** `v` is 1 (`internal/session/event.go:21`); `Resume` and repair ignore a type they do not list (m8-d6 note, section 0, and `kirsch-plan.md` §7). The line limit on reading is gone: `lineReader` has none (`internal/session/lines.go:10-31`).
- **Where `kirsch run` writes.** Everything a run writes besides the model's `apply_patch` is under two roots, neither of which is the workspace by default: the **data root** (`session.StateRoot(cfg.Session.StorageDir)`, `internal/session/layout.go:59`, the same call `App.stateRoot` makes at `app.go:1627-1629`) and the **debug log's folder** under `XDG_STATE_HOME` or `~/.local/state` (`telemetry.DefaultPath`, `internal/telemetry/telemetry.go:200-208`). Section 2 lists each file. `cmd/kirsch/trust.go:129-152` (`dataRootInsideWorkspace`) decides by file identity whether a path lies inside the workspace. Nothing in the start-up path writes into the workspace by default; section 11 pins that with a snapshot. The two roots are only *configurable* into the workspace (`[session] storage_dir`, `XDG_STATE_HOME`), which is what the start check of section 2 refuses.

## 1. The design in short

1. `kirsch run --shadow` builds the App as `kirsch run` does, then `drive` calls `App.SetShadow()` straight after `SetHeadless` and before the approval file, the lock, the session start or any turn (section 7, *Call order*). `SetShadow` returns `ErrNotHeadless` on an App `SetHeadless` has not connected. From that call the App holds a **closed tool set**: `read_file`, `list_files`, `search_code`, `git_status` (read-only form), `apply_patch` (shadow form) and `run_command` (refusing form). Every other registered name, `git_diff` and the future `git_commit` included, is replaced by a stub that refuses. The write-capable tool types are not reachable in a shadow App at all (section 5).
2. A patch is **validated in memory** by a new `patch.Validate`, which runs the same hunk placement as `Stage` and writes nothing, not even a temp file. It then goes through **the same approval** as in a real run. Only a patch that validates and is approved is recorded.
3. A recorded patch is a **`patch_proposed`** session line (full diff, paths, validation result), flushed to disk before the tool result returns, and a `patch_proposed` stream line. The model is told plainly that nothing was applied.
4. **Every `run_command` is refused**, with a fixed message, and counts toward exit 4. No name list and no allow-list is used.
5. **No hook runs** in a shadow run, and two layers make sure of it, each enough on its own: `SetShadow` drops the App's hook host and clears its copy of the list, whatever list the caller gave `New`; and `startRun` clears `cfg.Hooks` in an adjust function that runs after `ResolveHooks` has rebuilt it (section 6).
6. The session's git calls are made **read-only**: the start-up branch and dirty read, `git_status`, and `Workspace.DirtyCount` use `--no-optional-locks` and `core.fsmonitor=false`. `git_diff` is refused.
7. The final report lists the proposed patches: in plain mode after the model's text, with a size cap and a visible notice; with `--json`, as the `patch_proposed` lines plus a count in `session_ended`.
8. The TUI never enters shadow mode: the flag exists only on `run`, `SetShadow` refuses a non-headless App, and a test pins both.

## 2. The guarantee

**The sentence, which a test can check:** *for every path under the workspace root and under the repository's git directory and common directory, the existence, type, mode, size, modification time, link target and content hash recorded before a `kirsch run --shadow` process starts equal those recorded after it ends, whatever the model asks.*

What the sentence covers: the working tree, the index, `HEAD`, refs, `config`, hooks, objects, and the `worktrees` folder under the git directory. It is checked by walking both and comparing, directories included. A directory's modification time moves when a file is created or removed in it, so the walk also catches a temp file that was created and removed again.

What it does not cover, stated so no reader assumes more:

- **Access times.** Reading a file may update its access time on the volume's own rule. The snapshot leaves it out.
- **Kirsch's own files.** What a run writes besides the model's patches goes outside the workspace, under the roots listed below. A run where any of them lies inside the workspace, or inside the repository's git directory or common directory, **does not start** (the check, its place and its test are below). The snapshot therefore proves nothing about those files, and does not need to.
- **Programs the operator's own configuration names.** `git status` hashes a file whose stat data changed, which runs the repository owner's clean filter if one is configured, and a filter such as git-lfs can write under `.git`. The m8-d6 note says the same of its own git calls (`m8-d6-checkpoint-design.md:404`). Kirsch does not cause it and cannot rule it out; the model cannot set a filter, because it can write nothing. `git_diff` would run the same filters and is refused for the index reason, not this one (section 5). The `rg` binary and `git` itself are found on `PATH` as everywhere else.
- **Another process.** Anything else that writes the workspace while the run goes on is outside Kirsch's control.

The restrictive reading of the sentence is the test, not the argument: the build's guarantee test (section 11, `TestShadowEveryWriteRouteLeavesTreeAndRepoIdentical`) drives a model that tries every route of sections 3 to 5 and compares the two snapshots.

### 2.1 Every file a run writes, and the start check

The list below was made by reading every create, open-for-write, rename and mkdir in `internal/` and `cmd/kirsch` (the search was over the non-test sources for `MkdirAll`, `OpenFile`, `WriteFile`, `CreateTemp`, `os.Create`, `os.Rename` and `os.Mkdir`, and, after review 3-f found two writers it missed, `os.Remove` and `Truncate`); the build re-runs that search and adds any new writer to this table and to the check. `<root>` is the data root, `session.StateRoot(cfg.Session.StorageDir)`.

| Written by a shadow run | By what | Where |
| --- | --- | --- |
| the debug log, **only** with `KIRSCH_DEBUG=1` or `[telemetry] debug_log` (`run.go:398`) | `telemetry.New`: `MkdirAll` of the folder, then `OpenFile` create and append (`telemetry.go:62-65`); the log is truncated at 10 MiB (`telemetry.go:171-190`) | `$XDG_STATE_HOME/kirsch/debug.log`, else `~/.local/state/kirsch/debug.log`, and with neither a home nor the variable no path and no log (`telemetry.go:200-208`, `:56`) |
| the session folder and the session file | `Layout.CreateSession`: `MkdirAll` (`layout.go:217`); `openAndRepair`, which the store's open calls: `OpenFile` create, read-write and append (`store.go:142-146`) | `<root>/sessions/<workspace-hash>/<id>.jsonl` |
| the instance lock | `session.Acquire`: `MkdirAll`, `OpenFile` create (`lock.go:34-42`; `lock_other.go:32-39` elsewhere) | `<root>/sessions/<workspace-hash>/.lock` |
| the session index | `WriteIndex`: `MkdirAll` of `<root>`, then `writeJSONFile`, which makes a `.tmp*` file in `<root>`, syncs and renames it (`index.go:44-53`, `persist.go:33-70`) | `<root>/index.json` |
| the usage file | `AddUsage`: `acquireUsageLock` makes `<root>` and `usage.json.lock` (`usage.go:30-43`), `WriteUsage` (a `.tmp*` file, renamed), and on an unreadable file a rename to `usage.json.corrupt-<stamp>` (`usage.go:163-201`) | `<root>/usage.json`, `usage.json.lock`, `usage.json.corrupt-*` |
| the quota ledger | `recordQuotaCall` after each model call (`app.go:5071-5096`) calls `AppendQuota` (`quota.go:112`): `quota.jsonl.lock` (`:69-73`), the ledger (`:135`), and a prune that writes `quota.jsonl.tmp-*` and renames it (`:186-213`) | `<root>/quota.jsonl`, `quota.jsonl.lock`, `quota.jsonl.tmp-*` (`layout.go:274-277`) |
| removal of an empty session | `App.Close` calls `abandonEmpty` for a session that holds no content (`app.go:1569-1579`), which can remove the file and rewrite the index | `<root>/sessions/...`, `<root>/index.json` |
| a failed session create | `App.discardFailedCreate`, when the session store cannot be opened (called at `app.go:1879`, defined at `:1895-1902`): `os.Remove` of an empty session file, then `restoreIndexLocked` (rewrites `index.json`; defined at `app.go:1775`, called at `:1901`) | `<root>/sessions/...`, `<root>/index.json` |
| the session repair | `repairSession`, which the store's open calls (`store.go:151`): `f.Truncate` of a session file whose last line is torn, then `Sync` (`session/repair.go:58`, `:61`) | the session file under `<root>/sessions/<workspace-hash>/`; a shadow run opens a new, empty file, so it truncates nothing, but the row names the writer so the check covers it |
| checkpoints | `session/checkpoint.go:652`, `:815`; `app/checkpoint.go:767` | `<id>.checkpoints/` in the session folder: **never written** in a shadow run (section 5) |
| the trust record | read in a run (`LookupTrust`, `IsTrusted`); `RecordTrust` is called only by `kirsch trust` (`cmd/kirsch/trust.go:621`) | `<root>/trust.json`: **not written** by `run` |
| standard output and standard error | the process's own streams | wherever the operator pointed them; outside the guarantee |

Not in the table because shadow mode never reaches it: the patch temp and backup files (`apply.go:662`, `:694`, `:742`, `:766` for the backups `Commit` makes, and `:896` for the staging temp file: `writeStagedTemp`, the one place `Stage` makes one since the step A split, called at `:925`, `:1018` and `:1302`), the undo temp files (`app/checkpoint.go:1678`, `:1739`), the checkpoint stash, and hook processes.

**The check.** `startRun` makes it **after `loadStartConfig` (`run.go:367`) and before anything else that can write**: `shadowStartCheck` is called at `run.go:376-380`, before `telemetry.New` (`run.go:399`), before `buildApp` (`:407`), before the lock and the session. It needs the config (for `storage_dir`) and the workspace (for the git directories), and nothing earlier in `startRun` writes: `workspace.Detect` and `loadApprovalFile` only read, and the approval path goes to stderr. It tests, by file identity, each of: `<root>`, and the debug log's path (`telemetry.DefaultPath`) whenever it has one, **whether or not the log is enabled**: the restrictive reading, so the check does not lean on the `KIRSCH_DEBUG` and `[telemetry]` settings that `telemetry.New` reads separately (`run.go:398`). It costs only a setup that keeps its state folder inside a repository (U12). A path that does not exist yet is judged from its nearest existing ancestor, which is what `dataRootInsideWorkspace` does (`trust.go:129-152`, `existingAncestor`), so a `MkdirAll` that would create folders in the workspace is caught before it runs. Each path is tested against the workspace root and against the repository's git directory and common directory (the common directory differs from the git directory in a linked worktree, and either may lie outside the workspace root). The two git directories are read with `git rev-parse --absolute-git-dir --git-common-dir` (documented, not run here), through a read-only accessor on `Workspace`; for a workspace that is not a repository there are none. `--absolute-git-dir` prints an absolute path, but `--git-common-dir` can print a relative one (documented: relative to the directory git ran in). The accessor therefore resolves each printed path against `ws.Root`, the directory git runs in (`git -C <Root>`, `workspace.go:495-498`; the build's accessor is `GitDirs`, `:581`, which runs git through `gitOwnRepo`, `:549`) (`filepath.Join(ws.Root, p)` when `p` is relative, then `filepath.Clean`), and does not depend on a git version (`--path-format=absolute` needs git 2.31). If the output is not exactly two non-empty lines, or a path is still not absolute after that, or cannot be resolved, the accessor returns an error and the start is refused. The check **fails closed**: an error from any walk, from the two directories' lookup, or from resolving `storage_dir` refuses the start. The refusal is exit 1 with `kirsch run: shadow: <which path> lies inside <the workspace | the git directory | the common directory>; a shadow run writes its session and logs outside the repository`, before any file is created and before any model call.

**The test** (`TestShadowRefusesDataRootInsideWorkspace`, step D) covers each row of the check: a `storage_dir` inside the workspace, inside the git directory, and inside the common directory of a linked worktree; a symlink and a different-case spelling of the same place; and `XDG_STATE_HOME` inside the workspace, both with `KIRSCH_DEBUG=1` (a log would be written there) and with it unset (the check does not depend on it). For each it takes the workspace snapshot of section 2 before and after **on the refusal path** and requires them equal, requires that no `kirsch` or `sessions` folder and no log file exists under the workspace afterwards, and requires that the model fake was never contacted.

## 3. Patches

### 3.1 Validation without writing

A new `internal/patch/validate.go`:

```go
// Validate checks that changes would apply to the files as they are now, and
// reports what they would produce. It writes nothing: no temp file, no backup,
// no directory.
func Validate(changes []FileChange) (*Validation, error)

type Validation struct {
    Moves []HunkMove       // hunks applied away from their declared position, as Stage reports
    Files []ValidatedFile  // one per change, in order
}

type ValidatedFile struct {
    Path, OldPath string
    Op            Op
    AfterBytes    int64  // size of the content the change would leave; 0 for a delete
    AfterSHA256   string // hex of that content; "" for a delete
}
```

`Validate` returns the same errors, of the same kinds, as `Stage` does for the same input: binary, duplicate path (`CheckDistinctPaths`), file exists, file not found, patch conflict, line-ending change, unsupported operation. It reads the disk the way `Stage` does and writes nothing.

**How it shares code with `Stage`.** The three apply functions each did two things: compute the new content, then write it to a temp file. Step A split each into a pure function that returns the content and the moves, and the unchanged temp-file write, at these lines of `internal/patch/apply.go` as built (step C refresh): `createContent` (`:944`) with `applyCreate` (`:918`), `modifyContent` (`:1040`) with `applyModify` (`:1002`), and `renameContent` (`:1273`) with `applyRename` (`:1285`); `writeStagedTemp` (`:891`) is the one place a temp file is made. `Stage` calls both halves; `Validate` calls the pure one only. For a rename with edits, which before the split copied the old file to a temp file and ran `applyModify` on the copy, `renameContent` reads the old file and returns the edited bytes. The mode logic (`NewMode`, `CreateMode`, the old file's permission bits) stays in the apply functions: it is part of what `Stage` writes and not of what `Validate` reports; `Validate` does not compute a mode. A pure rename stages no content, but its `AfterBytes` and `AfterSHA256` must still describe what the new path will hold, which is the source's bytes, so `Validate` reads the source in a stream to hash it (as built in step A). It stats the source first and reads only a regular file: a source that is unreadable, or that is not a regular file (a named pipe, a directory, a device, a socket), is an `io_error` from `Validate`, where `Stage`, which only stats it, would stage the rename. The refusal is made before any open, so a named pipe with no writer cannot hang `Validate`; the open then uses `O_NONBLOCK` (it returns at once for a pipe and changes nothing for a regular file) and the opened file is checked again with `Stat`, so a source swapped for a pipe between the stat and the open cannot block it either. `snapshotFile` makes the same regular-file check (`apply.go:152`).

**One change to what `Stage` reports.** Computing a rename with edits' content before writing its temp file (the split above) changes which error `Stage` reports when one rename with edits has two faults at once. Before, an unwritable target folder gave `io_error` (the temp file was made first). Now a content fault in the source or its hunks (`file_not_found`, `patch_conflict`, `line_ending_mismatch`) is reported first, and `io_error` only when the content is sound. The same input still fails, with a different kind, and only for that two-fault case; `Validate` and `Stage` report the same error. All three kinds were checked against the old order (the temp file was made first, so each gave `io_error` in an unwritable folder), and `TestRenameWithEditsReportsContentErrorBeforeWriteError` pins the new order with one case for each.

This is the one change to existing staging code, and it must not change what `Stage` does. Two tests fence it: `TestValidateAgreesWithStage` runs every case of the existing apply tests through both and requires equal error kinds, equal moves and equal content (read from the staged temp file before `Discard`), and `TestValidateWritesNothing` runs `Validate` over a tree whose directories are mode `0555` and requires success, where `Stage` fails on `CreateTemp` (skipped when the tests run as root).

**What `Validate` does not simulate.** `Commit`'s own failures (a backup that cannot be made, a rename that fails, a target that changed after staging; `StageHandle.Commit`, `apply.go:610`). A proposal is validated against the tree as it stood when the call ran. The report says so (section 8).

`ShadowApplyPatch` (`internal/tool/shadow_apply_patch.go`, a distinct type) runs, in this order:

1. parse (`patch.Parse`);
2. resolve every path through the workspace, target and rename source, with the same `refusedByWorkspace` reporting as `ApplyPatch` (`apply_patch.go:196-210`);
3. `patch.Validate`;
3b. `Proposer.CheckProposal(ctx, proposal)`, the cap check before approval (section 3.3, *The caps are checked twice*): a patch over a cap is refused here, so no approval is asked for a patch that could never be recorded;
4. `Approver.Request` with the original changes, exactly as `ApplyPatch` sends them (`:231-236`);
5. on a denial, `Fail(KindPolicyDenied, "patch rejected")`, the text `ApplyPatch` uses (`:246`);
6. a context check;
7. `Proposer.Propose` (section 3.3). On an error the patch is not proposed.

It holds no `Checkpoints` field and its source imports nothing that writes: no `patch.Stage`, no `Commit`, no `os.WriteFile`, `os.Rename`, `os.Remove`, `os.Create`, `os.Mkdir*` or `exec` (a test reads its source and fails on any of them, section 11). A parse or resolve failure is returned as `ApplyPatch` returns it, so the model sees the same errors in both modes.

### 3.2 Approval in shadow mode (U3)

A patch goes through approval exactly as in a real run: `RequestToolApproval` and `askApproval` (`app.go:4683`, `:4531`), then, with `--approve`, the file's answer (`fileAnswer`, called at `app.go:4553`, defined at `approval_file.go:144`). A shadow run is a rehearsal of the real policy, so the proposals are the patches that policy would have applied, and a patch it would deny is denied and recorded as `approval_denied` as usual. It is not proposed.

The consequence, stated plainly: **a shadow run with no `--approve` file proposes nothing**, because a headless run denies every request without one (m8-d1, m8-d3). It exits 4 and the report says no patch was proposed. This is the restrictive choice, and it keeps one rule true: a flag never approves more than the policy does. The alternative, to propose every patch that validates and skip approval, is U3.

`approval_requested` and `approval_granted` lines are written for a proposal as for a real patch, followed by `patch_proposed`. A consumer must not read `approval_granted` as "applied": the `patch_proposed` line and `session_started.shadow` say what happened. An `approval_granted` line is **not always** followed by a `patch_proposed` line, and the note keeps the cases few. The caps are checked before approval is asked (3.3), with the very line `Propose` will write, call id included, so a patch over a cap leaves no `approval_granted` behind. What can still follow a grant with no `patch_proposed` is a stop in `Propose` itself: a proposal that lands between the check and `Propose` and takes the proposal count, the run's diff total or the fields' cap (the overlaps it adds to the line can add a few bytes), the turn cancelled while approval was decided, and a failure to record (3.3, *Numbering and failure*). Each of those tells the model the patch was not proposed, and a cap stop is counted and listed as a refusal (3.3).

### 3.3 What `patch_proposed` records, and where

`ShadowApplyPatch` calls a narrow interface the App implements, as `ApplyPatch` calls `Checkpointer`:

```go
// internal/tool/shadow_apply_patch.go
type Proposer interface {
    // CheckProposal reports, before approval is asked, whether Propose would refuse
    // the proposal for a cap (3.6). It records nothing and uses no number. ctx is
    // the call's context: it holds the provider's call id, which is in the line.
    CheckProposal(ctx context.Context, p Proposal) error
    // Propose records one validated and approved patch and returns its number and
    // the earlier proposals of this run that touch a file it touches. An error
    // means nothing was recorded and the patch must not be reported as proposed.
    Propose(ctx context.Context, p Proposal) (Receipt, error)
}
```

**The caps are checked twice (review 5c S2, 5d W2, 5d-p S-a).** `ShadowApplyPatch` calls `CheckProposal` after `patch.Validate` and before it asks for approval, so a patch that can never be recorded is refused without an approval request and leaves no `approval_granted` line behind. `App.CheckProposal` and `App.Propose` share one rule (`capRefusal`) for the three caps the App counts (one diff, the proposal count, the run's diff total). The fourth cap, **64 KiB for the fields other than the diff text** (`session.MaxProposalMetaBytes`), is checked with the Store's own measure: `CheckProposal` builds the very line `Propose` would write (`proposalLine`, with the number, the overlaps as they stand and the call id read from `ctx`) and measures it with the exported `session.ProposalMetaBytes`, which is the function `RecordPatchProposed` calls, so one rule decides both and the pre-approval and the Store's measures agree exactly. A measure that fails (the line cannot be marshalled, which this struct cannot do today) is its own error, `ErrInvalidProposal` wrapping "cannot measure the fields other than the diff", and is reported as "could not record it"; it is not a cap and is not counted as a refusal (before 5d-p S-d it was measured as `math.MaxInt` and came out as a giant size in the Store's message). `Propose` checks again, because a proposal can land between the two calls, and its answer is the one that counts. **A stop by a cap, before approval or after it, is a refusal:** the tool tells the approver (`Approver.Refused("patch", <the model's text without its "patch not proposed: " lead>)`), so it is counted in `RefusedApprovals`, listed in the report's `Refused:` line as a patch, shown on the progress stream as `approval refused (policy): patch: <reason>`, and makes the run exit 4 (section 7, *Exit codes*). The reason drops the `patch not proposed: ` lead because the kind already says `patch`; the model still reads the whole text. A failure to record (a write error) is not a cap and is not reported as a refusal.

`App.Propose` (new `internal/app/shadow.go`), under one mutex:

1. refuses a diff over `MaxProposedDiffBytes` (256 KiB), a run past `MaxProposals` (256), or a run whose recorded diffs would pass `MaxProposedTotalBytes` (8 MiB), with a fixed message (section 3.6); the Store then holds the 64 KiB cap on the other fields, as the check before approval did;
2. numbers the proposal `n` from 1, in the order recorded;
3. finds `overlaps` (section 3.5);
4. writes the session line with `Store.RecordPatchProposed(...)`, which **returns an error and flushes**, like `RecordCheckpointBefore` (`m8-d6-checkpoint-design.md:250-259`): a proposal that cannot be written is not proposed;
5. only then sends `event.PatchProposed` to the frontend through the outbox, so the stream line follows the durable one.

**Numbering and failure (decided in step C, answering review 5b S3).** After a flush error, or an `ErrClosed` that arrives after the line was posted, the Store has used up that number: it counted it, and the line may be on disk. If `App.Propose` did not move its own counter on, its next call would get `ErrInvalidProposal` for ever. The rule, which is the restrictive one:

- `App.Propose` moves its number on whenever the Store may have used it. An error the Store returns before it posts anything (`ErrInvalidProposal`, `ErrProposalTooLarge`, `ErrProposalLimit`, `ErrProposalFileUsed`) uses no number. Every other error, `ErrClosed` and a flush error among them, is taken to have used it, because the error value cannot tell a close before the post from one after it. A number skipped in error is a gap; a number reused in error would break every later proposal. So the numbers on disk rise and may skip.
- The App's cap counts (256 proposals, 8 MiB) move with the number, as the Store's did, so the App never lets through a proposal the Store would refuse.
- A proposal whose record failed is told to the model as not recorded, by `patch not proposed: could not record it: <reason>` (3.4), never as proposed. It sends no stream line, is **not** counted in `session_ended.proposed`, and is **not** an overlap for a later proposal.
- **How the report and the count stay true.** The report, `session_ended.proposed` (`App.ProposedCount`) and what the model was told all list the same set: the proposals that were recorded and reported as proposed. What none of them can promise is the session file, where the line of a failed record may be. `App.UnconfirmedProposals` counts those, so the `patch_proposed` lines in the file number `ProposedCount` plus at most `UnconfirmedProposals`. Step D's report states that figure when it is not zero, so a reader who sees more lines in the file than in the report knows why. `TestShadowPatchRecordFailureIsNotProposed` pins it with a Store whose flush fails after the line was posted.

**The diff recorded is the text the model sent**, byte for byte (`applyPatchInput.Diff`), not a re-rendering of the parsed changes. It is what validated, and a re-rendering could differ from it. Fields are in section 9.

### 3.4 What the model is told

Success, `OK` true, so the model goes on and does not retry (the exact text is pinned by a test, its prefix is fixed so a program can match it):

```
patch proposed (#2, not applied): this is a shadow run, so the working tree is unchanged. Files you read still show their old content; send any later patch against that old content. It touches a file also in proposal #1; both were checked against the unchanged tree and the second may not apply after the first.
```

The last sentence appears only when `overlaps` is not empty. Failures keep the messages `ApplyPatch` gives (conflict, parse, resolve, `patch rejected`), plus:

- `patch not proposed: the diff is over 256 KiB, which a proposal records in full; send smaller patches`;
- `patch not proposed: this run holds the most proposals it records (256)` and the total-size equivalent, `patch not proposed: this run holds the most diff text it records (8 MiB)`;
- `patch not proposed: the description and file list of this patch take more than 64 KiB to record; shorten the description, use shorter paths or send fewer files in one patch` (amended in step C, review 5b-p W1): the fields other than the diff text are over `MaxProposalMetaBytes`, and the model is told what it can shorten, where the generic text below would not say. `App.CheckProposal` builds it from the measure of 3.3, and `App.Propose` from an `ErrProposalTooLarge` that does not also wrap `ErrInvalidProposal`, which is how the Store tells this case from a diff over its cap;
- `patch not proposed: could not record it: <reason>`, for any other failure to record (including a flush error, see 3.3).

The tool descriptions tell the model before it calls: `ShadowApplyPatch.Description()` says patches are validated and recorded as proposals and nothing is written; the refusing `run_command` says it is refused in this run. The system prompt is not changed (U13).

### 3.5 Later tool calls and overlapping patches (U4)

A proposed patch changes nothing on disk, so the model's next `read_file`, `search_code`, `git_status` or `apply_patch` sees the **unchanged** tree. There is no overlay of the proposals over the disk. A later patch is validated against the unchanged files, with three consequences:

- **A later patch that only applies on top of an earlier proposal fails validation.** It gets the usual `patch_conflict` or `file_not_found` result, is not approved and is not recorded. The model must send its change again against the old content.
- **A later patch that applies to the old content but touches a file an earlier proposal also touches** validates and is proposed, with `overlaps` naming the earlier numbers. Applied for real, the two might conflict or one might undo the other; shadow mode cannot know, so it says so and does not guess.
- **A patch that creates a file the model proposed earlier** validates (the file is still absent) and overlaps the earlier one.

`overlaps` is computed from the keyed, workspace-relative form of each resolved path, rename sources included: two proposals overlap when any key is shared (`pathkey.Key`, the comparison `CheckDistinctPaths` uses, `apply.go:430`). A key never decides placement here, only the flag, so folding can add an overlap and never remove one.

The report shows each overlap on the later patch's line (section 8). The consequence for the operator: a shadow run shows what the agent proposes against the tree as it is, so a multi-step edit comes out as separate proposals against the old tree, not as one coherent result. An overlay (validating against the proposals as if applied) is U4's alternative.

### 3.6 Size limits

| Limit | Value | When over |
| --- | --- | --- |
| One diff | 256 KiB (`session.MaxProposedDiffBytes`) | the patch is not proposed, with the message of 3.4 |
| Proposals in a run | 256 | the same |
| Diff bytes in a run | 8 MiB | the same |
| The line, besides the diff text | 64 KiB of JSON for every other field (`session.MaxProposalMetaBytes`), measured by `session.ProposalMetaBytes` on the line with the diff emptied (the keys, paths, ops, digests, description, call id, moves and overlaps, newline included) | `CheckProposal` refuses before approval is asked, with the same measure the Store uses; `RecordPatchProposed` refuses again at the write, and so the patch, with its own message (3.4) |
| One session line | 1,638,400 bytes (`session.MaxProposalLineBytes`), the worst case of the two rows above | cannot happen: it is the sum of the diff's worst case and the other fields' cap |

The line cap is sized so that **any diff up to 256 KiB fits, whatever it holds**. JSON writes a byte of a valid UTF-8 string in at most 6 bytes (a control byte as `\u00XX`; a quote or backslash takes 2; the line is not HTML escaped, so `<`, `>` and `&` take 1). A diff of 262,144 bytes is therefore at most 6 x 262,144 = 1,572,864 bytes in the line. Adding the 64 KiB (65,536) for the other fields gives 1,638,400 bytes, 1.5625 MiB. The 64 KiB is enforced on its own, on the line with `diff` emptied, so a long path or description is refused for that, never by squeezing out a diff that is within its cap. For 100 changes the fixed parts (digest, op, old path, punctuation) take about 9 KiB of it, which leaves about 55 KiB for paths, the description and the moves. Every reader of the session file reads a line with no length limit (`lineReader` in `Resume`, `LoadProposals` and the other loaders; `ReadBytes` in repair and `LoadCheckpoints`).

A patch that cannot be recorded in full is not proposed, so "full diff" is never "most of the diff". The numbers are U10.

## 4. Commands

**The rule: no `run_command` runs in a shadow run.** `SetShadow` registers a `run_command` whose type has no `exec` in it. It returns `Fail(KindPolicyDenied, "shadow mode: run_command is refused in a shadow run, because no command can be proved read-only. Use read_file, list_files, search_code and git_status to look, and apply_patch to propose a change.")` and calls `Approver.Refused("command", reason)`.

**Why every command, and not a list.** The milestone asks for tree-modifying commands to be refused. Whether a command modifies the tree depends on its program, its arguments, its environment, the files it reads and the configuration of the tools it calls, and no test over `argv` decides it. A name list fails on these classes, each of which turns a name that looks read-only into a writer:

| Class | Example (documented, from each tool's own manual; none run) |
| --- | --- |
| Shells and `-c` runners | `sh -c`, `bash -c`, `env sh`, `xargs sh`, `nohup`, `time` |
| Interpreters and their one-liners | `python -c`, `node -e`, `perl -e`, `awk 'BEGIN{system(...)}'`, `ruby -e` |
| A flag that makes a reader write | `git diff --output=<file>`, `git log --output=<file>`, `sort -o <file>`, `find -fprint <file>`, `find -delete`, `find -exec`, `sed -i`, `tee`, `rg --pre <program>` |
| Programs that run what they are told | `find -exec`, `git grep -O<cmd>`, `git rebase -x`, `git -c core.pager=<cmd>`, `git config` (arms `core.fsmonitor`, an alias, a pager for later runs), `man` and `less` (pager commands), `tar --to-command` |
| Git subcommands with write effects | `git add`, `commit`, `checkout`, `restore`, `reset`, `stash`, `clean`, `gc`, `fetch`, `worktree`, `update-index --refresh` (rewrites the index), `status` without `--no-optional-locks` (section 0) |
| Build and test tools | `go build` and `go test` write the build cache and run the repository's own tests, which can write anywhere; `make`, `npm run`, `cargo` run repository code |
| Scripts in the repository | `./script.sh`, `bin/tool`: argv[0] is any file the tree holds |
| Package managers | `npm install`, `pip install`, `go mod download` write lock files, `vendor/` and caches, and run install scripts |
| Fetches that write | `curl -o`, `wget` write a file; `go get` writes `go.mod` |
| Redirects and wrappers | `run_command` has no shell, so `>` is not an operator, but `dd of=`, `cp`, `mv`, `install` and `ln` do the same through an argument |

`m8-d3` already refuses shells and the code-running forms of its own list for an approval file, and says that list is "not a sandbox" (`m8-d3-policy-file-design.md:163`). A shadow guarantee that must hold with no person present cannot rest on a list with that property. The look-only needs are met by the file tools and `git_status`.

**What the refusal records.** There is no approval request, so no `approval_denied` line. The model gets the `tool_completed` line with `ok: false`, `error_kind: policy_denied` and the message above (prefix `shadow mode:`, fixed, pinned by a test). A progress line `kirsch: approval refused (policy): command: ...` goes to stderr in plain mode (`observer.Refused`, `run_observe.go:242-253`). No `command_finished` fires (no hook runs).

**Does a refused command count toward exit 4 (U2)?** Yes. In a shadow run `App.RefusedApproval` counts every refusal, with or without an approval file: before the build it counted only with a file, and as built it also counts when the shadow flag is set (`approval_file.go:82-90`, the test at `:83`), so a shadow run behaves as one with a file loaded. The reasoning is the one of `m8-d3` U14: a harness that reads exit 0 must be able to believe nothing was refused. The cost is that a model that tries `go test` once ends the run in exit 4 though every proposal is good. A run that wants exit 0 has a model that does not call a refused tool. The alternative, report refusals in the report and exit 0, is U2.

**The allow-list that was not taken (U1).** The candidate is a list of exact `argv` forms, each matched whole (no trailing `*`): `git status`, `git log`, `git show`, `ls`. Each would need the same proof as `git_diff` in section 5: the index, the pager, the signature check (`log.showSignature` runs `gpg`), `core.fsmonitor`, a clean filter. The file tools already give the model everything those commands show, so the list buys little and costs the guarantee its simplicity.

## 5. Every other route that can write

The tool set is closed by name. `SetShadow` takes every registered tool and **replaces** it: a name on the shadow list gets its shadow form, any other name gets a refusing stub of the same name (`Registry.Register` replaces by name, `tool.go:96-101`, unchanged). A tool added later (m8-d9's `git_commit`) is therefore refused in shadow mode until someone classifies it, with no change here.

| Route | How it can write | In a shadow run |
| --- | --- | --- |
| `run_command` | anything | refusing form (section 4); the real type is not registered |
| `apply_patch`, staging | `.patch-*` temp files in the target directories (`apply.go:896`, in `writeStagedTemp`, the one place `Stage` makes a temp file since the step A split) | `ShadowApplyPatch` calls `patch.Validate`, which writes none |
| `apply_patch`, commit | backups, renames, new files (`StageHandle.Commit`, `apply.go:610-845`) | never called |
| the checkpoint (`Checkpoints.Begin`) | `git stash create` writes loose objects into `.git/objects`; copies go to the session folder (`m8-d6-checkpoint-design.md:396`) | never called: the shadow tool has no `Checkpoints` field, and a proposal takes none (m8-d6 `:388`) |
| `git_status` | plain `git status` may rewrite `.git/index` and runs `core.fsmonitor` (documented) | the tool is kept in a read-only form: `--no-optional-locks` and `-c core.fsmonitor=false` before `status` (`gitReadOnly`'s flags, `workspace.go:503-506`). Observed: `--no-optional-locks status` left the index's stat data unchanged (section 0) |
| `git_diff` | rewrites `.git/index` even with `--no-optional-locks` (**observed**, section 0) | **refused**, with a fixed message, counted as a refusal. U5 |
| session start: `Branch()`, `IsDirty()` | a plain `git status --porcelain` (`workspace.go:640`, `app.go:1435-1436`) | `SetShadow` makes the workspace's git reads use the read-only form for the life of the run (a new `Workspace.SetMetaReadOnly`; `refreshMeta` then always takes the `readOnly` branch, `workspace.go:615-625`). U6 |
| `Workspace.DirtyCount` | its own plain `git status --porcelain`, outside `refreshMeta` (`workspace.go:470-478`) | no `run` caller today (TUI `/status` only, section 0). With `SetMetaReadOnly` set, `DirtyCount` also takes `gitReadOnly`, so no code path of a shadow `Workspace` has a plain `status`; `TestShadowWorkspaceGitReadsAreReadOnly` pins it. The alternative, refusing it, would make a later caller fail instead of read |
| `App.GetDiff` (`/diff`), `App.StatusInfo` (`/status`), `App.WorkspaceInfo` | `git diff` through `RunGit` (`app.go:1259`); the dirty count; branch and dirty | TUI only: reached through callbacks `cmd/kirsch/main.go` sets on the TUI model (`:1194-1195`, `:1271-1273`), never in `kirsch run`. A shadow App is headless and its caller never installs them |
| `read_file`, `list_files` | read only | unchanged (access time aside, section 2) |
| `search_code` | `rg` reads; `--no-config`; the query follows `--` | unchanged |
| `/undo` | restores files | refused on a headless App already (`ErrHeadlessUndo`, `checkpoint.go:82-85`; refused by `undoPrologue`, `:1078-1080`) |
| `git_commit` (m8-d9) | index, objects, refs | refused by the closed set; m8-d9 adds nothing here |
| hooks | run commands | no host: `SetShadow` drops it and clears `a.cfg.Hooks`, and the caller clears the list after `ResolveHooks` (section 6) |
| `App.HookViews` (`hooks.go:2280`) | lists the configured hooks for the TUI's `/hooks` view; starts nothing | still lists hooks after layer 1, but marks none as taken: it reads `a.cfg.HookEntries(true)`, which takes the global and project layers the config keeps privately (`config/hooks.go:420-447`), so clearing `a.cfg.Hooks` does not empty the list for a config loaded from files; since m85-d7 it then marks a row taken only when its source and name are in `a.cfg.Hooks` (`hooks.go:2285-2299`), and layer 1 and layer 2 each empty that list whole (every source at once), so no row is taken and the reason reads `not loaded at start` (or `not trusted`). TUI only: its callers are the TUI wiring in `cmd/kirsch/main.go` (`:866`, `:1251`, `:1254`), unreachable from `kirsch run`; it is a read and runs nothing |
| the approval file loader | reads one file | unchanged; runs before the App and writes nothing |
| session store, lock, index, usage, quota ledger, debug log, empty-session removal | write under the data root and the debug log's folder (the full list is the table of section 2.1) | unchanged; a data root or debug log inside the workspace or a git directory refuses the start, before the first of those writes (section 2.1) |
| `touchedFiles` | in-memory list `/files` and m8-d9 read | a proposal is not recorded: the `recordTouchedFilesFromDiff` call (`app.go:523`, guarded by the shadow test at `:522`) is skipped for a shadow App |

`git_status` in a repository whose own configuration names a clean filter runs it, as section 2 says. If a git version ignores `--no-optional-locks` for `status`, the snapshot test fails on that machine and the build's fallback is the same as for `git_diff`: refuse the tool. The test, not the flag, is what the design relies on.

## 6. Hooks (M8.5) and the read-only latch

**No hook runs in a shadow run** (U7). A hook's own command can modify the tree, and the shadow guarantee holds for the model's requests, not for a program the operator configured to write; the restrictive choice is that none runs. The first version of this note stopped hooks by clearing the list before `buildApp`; that does not work, because `buildApp` calls `cfg.ResolveHooks` (at the time with `false`; with the trust state, `st.Trusted`, since m85-d7: `main.go:965`), which rebuilds `cfg.Hooks` from the config's private layers (`config/hooks.go:361-383`) and so writes back what was cleared (section 0). So the stop is two layers, and **each is enough on its own**, so that neither a caller that passes hooks nor a later change to `buildApp` can bring a hook back:

1. **In the App (fail closed, whatever the caller passed).** `App.SetShadow` sets the App's hook host to nil (`a.hooks = nil`) as one of its steps, after `New` may have built one from `cfg.Hooks` (`app.go:1102-1104`), **and clears the App's own copy of the list (`a.cfg.Hooks = nil`; `a.cfg` is a `config.Config` value, `app.go:629`, `New` at `:1069`)**. The second assignment keeps the two states in agreement: without it, a shadow App would hold a non-empty `a.cfg.Hooks` with a nil `a.hooks`, a combination the code has never had (today the host is nil exactly when the list is empty, `app.go:1102`), and a reader of `a.cfg.Hooks` added later, or by m85-d6, would see hooks that the host does not run. `App.HookViews` is the one reader that is not emptied for a config loaded from files, and it marks no row as taken (section 5, the `App.HookViews` row). A nil host is the state of every run with no hook configured, and every entry point already returns at once on it (`hooks.go:2175-2178`, `:2431-2434`, `:2635-2637`, `:2123-2126`), so this adds no new code path to the hook code. It needs no `Close` step: the host holds only two child contexts of the root, which `App.Close` cancels (section 0). `SetShadow` runs before any goroutine reads `a.hooks`, on the same footing as `SetHeadless` (before the first turn), so the plain field write is safe. After it, `HasSessionStartHook` is false, `EndSession` returns nil, `hookBegin` returns `ok` with no session (`app.go:446`, `hooks.go:2634-2637`, unchanged), and the tool-side call at `app.go:529-530` is not reached because `hs` is nil. This layer is in step C, so a test in `internal/app` can pin it (`TestShadowRunsNoHooks`).
2. **In the caller (so no host is ever built).** `startRun` appends one more function to its `adjust` slice when `--shadow` is given (`runAdjusts`, `run.go:492-513`; `clearHooks`, `:519`): `func(c *config.Config) { c.Hooks = nil }`. Adjust functions run after `ResolveHooks` and before `app.New` copies `*cfg` (`main.go:965-969`), the one point where the clear survives. It is a separate function from the `--max-turns` one, and it is appended last so nothing re-sets the list after it. A hook named in the global config therefore never reaches `New`. This layer is in step D (`TestShadowBuildAppHooksClearedAfterResolve`, and the end-to-end canary).

Why both. Layer 1 alone already makes the guarantee hold, but it leans on a `nil` assignment inside `SetShadow` that a refactor could drop; layer 2 alone is what the first version tried to do and got wrong once. The two together fail only if both are removed, and the mutation table (section 11.5) says which test catches each removal and which tests catch only the pair. The end-to-end canary test cannot tell the layers apart, by design: it proves the outcome.

What this costs, stated plainly:

- `patch_applied` never fires: the milestone page already says so for a proposal. `command_finished` never fires either, because no command runs. `session_end` and `session_start` do not fire. The sentence of `milestone-8.5-hooks.md:518` that "a command that ran fires `command_finished`" is vacuous in a shadow run. It is one of many D13 statements that stop holding; section 6.1 lists them all, and the plan amendment says they are superseded for a shadow run.
- A hook that guards the session (a `session_start` hook that adds deny entries, a `block` hook that sets the read-only latch) is not in force. That does not weaken shadow mode: it refuses every command and applies no patch. The deny entries only narrow what a command may do, and no command runs.
- The operator sees no hook output. A notice at start says `shadow run: hooks are not run`.

The alternative is to run the hooks whose events can still occur (`session_end` only, for a hook that reports): it runs the operator's command after a run that promised to change nothing, which is U7.

**m85-d6 (the read-only latch; on the integration branch since this note was written, and in the tree this branch was synced with at merge).** It adds a read-tool allow-list that the latch uses to refuse `apply_patch` and `run_command` once a hook has failed (`milestone-8.5-hooks.md`, D7 and D13). Shadow mode does not depend on it: the closed set here is its own and holds with hooks absent. After both merge, the two lists should agree on which tools read. The build of whichever merges second adds `TestShadowReadToolsAreInTheLatchList`: every shadow-form read tool is on the latch's list, so shadow never offers a tool the latch calls a writer. It is in `internal/app/shadow_test.go`: it builds the tool set with `SetShadow`, takes every shadow-form tool that reads (`read_file`, `list_files`, `search_code` and the read-only `git_status`), and fails if one is missing from `readOnlyTools` (`internal/app/hooks.go`). The latch is never set in a shadow run, because no hook runs.

**The second merge re-audits hook use (required).** This note cannot check the hook code that m85-d6 will add, and the guarantee must not depend on code nobody has read against it. Layer 1 leaves the state of a run with no hook configured, which the code already has: `a.hooks` is nil and, with `SetShadow` also clearing `a.cfg.Hooks`, the list is empty to match. The one reader that can still list a hook is `App.HookViews`, because it reads the config's private layers (`a.cfg.HookEntries(true)`, `hooks.go:2281`) and uses `a.cfg.Hooks` only to decide which rows are taken, which layers 1 and 2 leave empty, so it marks none; it starts nothing (section 5, the `App.HookViews` row). A later reader that took the private layers as proof that a hook runs would be wrong, and the audit looks for it. So **whichever of m8-d4 and m85-d6 merges second must, in its own build, re-audit every use of `a.hooks` and every read of `cfg.Hooks` in `internal/app` on the merged tree** (a search for each, listed in that mission's review), for a use that assumes a non-nil host or a non-empty list means a hook exists, or that starts hook work without going through the nil-host return. It then runs `TestShadowRunsNoHooks` on the merged tree and records the result. A hook entry point that m85-d6 adds without the nil-host return is a defect in the merged tree, not in either mission alone.

**Done on the merged tree (step 6 of the merge mission, after m8-d4 took in m85-d6, m85-d7 and m85-d8).** Every use of `a.hooks` in `internal/app` (the `App` methods in `hooks.go:2174-2640`, `app.go:446`, `:510`, `:529-534`, `:1102-1104`, `:1389`, `:1560`, `:1968-2026`) either returns on a nil host or is a nil-receiver-safe method of `hookHost`, and `fireToolEnd` runs only when `hookBegin` gave a session, which it does not on a nil host. The one read of `a.cfg.Hooks` in `internal/app` outside `New` and `SetShadow` is `HookViews` (`hooks.go:2286-2289`), which only decides which rows are shown as taken. `ResolveHooks` has one caller that sets the list a run uses, `buildApp` (`main.go:965`, with `st.Trusted` since m85-d7), and the shadow adjust function runs after it. `TestShadowRunsNoHooks` and the end-to-end canary tests pass on the merged tree. No hook entry point added by m85-d6, m85-d7 or m85-d8 lacks the nil-host return. The second merge's other duty, `TestShadowReadToolsAreInTheLatchList`, is added in `internal/app/shadow_test.go` (review 7 W1); it passes on the merged tree and fails when `git_status` is taken out of `readOnlyTools`.

### 6.1 What a shadow run suspends in the M8.5 plan

`milestone-8.5-hooks.md` is another lane's page and is **not edited here**. Its D13 (`:501-523`) was written for a `kirsch run` in which hooks run. In a shadow run none runs, so every statement below stops holding **for a shadow run only**; in any other `kirsch run` each is unchanged. The plan amendment (section 10.5) records this table, and section 13 (U14) hands it to the operator to route to the M8.5 owner, because m85-d9 (`milestone-8.5-hooks.md:39`) builds the headless forms and its tests must not assert these in shadow mode.

| Line | The statement | In a shadow run |
| --- | --- | --- |
| `:503` | a `block` `session_start` failure ends the run with exit 4 before any model call | no `session_start` hook runs; the start cannot be blocked by a hook |
| `:504` | `EndSession` is called after `WaitTurns` and before `SendEvent(session_ended)`, so the hook's `activity` and `notice` lines come before `session_ended` | the driver may still call `EndSession` (it is a nil-host no-op, `hooks.go:2430-2434`), but no hook runs and no such lines exist |
| `:505-508` | on SIGINT `session_end` must still run, with reason `cancel`, under an `endCtx` not derived from the root | it does not run |
| `:509` (and H41, `:666`) | **"`EndSession` always runs, the fallback included"**; the hook runs and its `hook_ran` line reaches the session file | `EndSession` returns at once; no `hook_ran` line is written, on every path including the `rootCancel` fallback |
| `:510` | the driver waits for `EndSession` to return, bounded by `EndBound()` plus `hookKillGrace`, before `CloseFrontend` | the wait is over at once; a second SIGINT has no hook process group to kill |
| `:511` | the exit status is 130 "whatever the hook did" | 130, and there is no hook |
| `:513`, `:521` | the `session_end` reason (`exit`, `cancel`, `error`) is chosen before the hook runs, and the exit code afterwards from the hook's result | the reason is not used; the exit code comes from the run alone (m8-d2's precedence) |
| `:514` | a failing `block` hook on `patch_applied` or `command_finished` sets the read-only latch and writes one `read_only` line | no hook runs; the latch is never set and no `read_only` line is written |
| `:515` | "only `session_start` and `session_end` fire in `kirsch run`"; after m8-d3, `patch_applied` and `command_finished` fire for what the policy file approves | none fires. A proposal is not a `patch_applied` (the page says so at `:518`), and no command runs |
| `:516` | one `context_added` line when a hook supplies context | no hook, so no `context_added` line and no hook context in the prompt |
| `:517` | an untrusted project's hooks are ignored and a notice says so | unchanged as far as the notice goes, but moot: no hook, trusted or not, runs |
| `:518` | `--shadow` bullet: "A command that ran fires `command_finished`; a tree-modifying command refused by shadow mode does not" | no command runs; **every** command is refused (section 4), not only tree-modifying ones |
| `:520` | a `block` failure of `session_end` writes a `notice` line and sets exit 4 | cannot happen |
| `:523` | a running hook is an `activity` line pair; a warning is a `notice` line; `hook_ran` goes to the session file | none of these lines is written |

Also affected, outside D13: the `session_end` row of the events table (`:163`, "In `kirsch run` it fires from the driver ... on SIGINT as well as on a normal end"), H31 (`:656`), and the m85-d9 test `TestHeadlessSigintRunsSessionEnd` and its siblings (`:603`), which are about a run with hooks and are unaffected as long as they do not pass `--shadow`. What this design does not change: the hook machinery, its config, its events in the TUI, and every non-shadow `kirsch run`.

## 7. Interactions

- **`--approve` (m8-d3).** Allowed with `--shadow`. The loader runs as today, before the App is built. The file's patch answer is the one a shadow patch goes through (section 3.2). With no file, section 3.2's consequence applies, and the start notice, the usage text and the report all say so (section 7.1). A file that allows commands allows nothing here: the command is refused before approval is asked (section 4), so the file's `commands` part is unused and a start notice does not claim otherwise.
- **Checkpoints and `/undo` (m8-d6).** No checkpoint is taken for a proposal; `checkpoint` lines and `<id>.checkpoints/` are never written in a shadow run. `/undo` does not exist in a headless run and the App refuses it (`ErrHeadlessUndo`, `checkpoint.go:82-85`, raised by `undoPrologue`, `:1078-1080`). A shadow session file holds no `checkpoint` event, so a later TUI `/undo` of it finds nothing to undo.
- **`--max-turns` and `--budget-usd`.** Unchanged. A run that ends at either limit still lists what it proposed.
- **Exit codes (m8-d2).** No new code, and the precedence is unchanged. Exit 4 means a request was refused: a denied patch (as today), a refused command, a refused `git_diff` or other tool (section 4, U2), a patch stopped by a size or count cap, whether before approval or after it (3.3: each is reported through `Approver.Refused("patch", ...)`, counted in `RefusedApprovals` and added to the run's denials, so a run whose model sends one patch over a cap exits 4 though every recorded proposal is good), and, as today, a refusal before approval when a file is loaded. A shadow run that proposed patches and was refused nothing exits 0, and `session_started.shadow` and `session_ended.proposed` say it was shadow; a harness that sees exit 0 and `proposed: 0` knows nothing was proposed.
- **Session resume (U8).** `kirsch run` starts a new session every time (`run_driver.go:478-480`), so no headless run can resume a shadow session. The TUI may resume the session file like any other: shadow mode is a property of the run, not the session, and the mission's constraint is no change to TUI behaviour. Nothing is written into the session to say "shadow": the `patch_proposed` lines are the record, and the transcript the model sees on resume says its patches were proposed and not applied, which is true of the disk. A future `kirsch run --resume` must be given `--shadow` again; the flag is never inherited from a session. The alternative, a `run_mode` marker line and a refusal or a notice in the TUI, changes TUI behaviour and is U8.
- **`--worktree` (m8-d5, not built).** `--shadow` with `--worktree` is refused at start, exit 1: creating a worktree runs `git worktree add`, which writes the repository's `worktrees` folder, and even reusing one changes the root the run reads. m8-d5 must keep this check, and its build adds `TestShadowWithWorktreeRefused`, which lands with whichever of m8-d4 and m8-d5 merges second. U9 offers "allow an existing worktree" as the alternative.
- **The TUI.** `--shadow` is defined only in `parseRunFlags`, as `--approve` is (`run.go:194-241`); `kirsch --shadow` is a flag error (`TestTUIDoesNotKnowShadow`). `App.SetShadow` returns `ErrNotHeadless` on an App that `SetHeadless` has not connected, as `SetApprovalFile` does (`approval_file.go:59-61`, unchanged), so the TUI path, which never calls `SetHeadless`, cannot hold it. A test pins that a TUI App's tool set is the full set.
- **Call order (the one order, everywhere in this note).** `drive` (as built, with `SetShadow` in place) calls `SetHeadless` first (`run_driver.go:227`), then `SetShadow` for a shadow run (`:240-249`), then `SetApprovalFile` when a file is loaded (`:255-266`), then sets the session id and version and sends `session_started` (`:304-306`), then `startSession` (`:307`), which takes the lock, starts a new session and assembles the prompt (`:481-488`), then `Submit` (`:314`). The build inserts `SetShadow` **right after `SetHeadless` and before `SetApprovalFile`**: `SetHeadless` -> `SetShadow` -> `SetApprovalFile` -> `SendEvent(session_started)` -> `AcquireLock` -> `StartNewSession` -> `StartSession` -> `Submit`. Why there:
  - it must come **after** `SetHeadless`, because the `ErrNotHeadless` interlock is the guard that keeps a TUI App out of shadow mode, and it can only test `a.hfe`, which `SetHeadless` sets (`headless.go:67-69`). Putting `SetShadow` first would force that interlock to be dropped, which quietly removes the TUI guard, or the call order to be broken;
  - it must come **before** the lock and the session start, because `StartSession` reads the branch and dirty state (`app.go:1435-1436`) with a git call that has to be the read-only form already, and before `Submit`, so no tool runs in the full set;
  - it comes before `SetApprovalFile` so everything that makes the run shadow is in place before the approval policy is attached. The two are independent; the order between them is a convention, pinned by `TestShadowCallOrder`.
  If `SetShadow` returns an error, `drive` does what it does for a failed `SetApprovalFile` (`run_driver.go:256-265`): `CloseFrontend`, then `Close`, a `kirsch run: shadow: ...` line, exit 1, no model call. `SetShadow` is not idempotent: a second call returns `ErrShadowSet` and changes nothing, as `SetApprovalFile` does with `ErrApprovalFileSet`.
- **Agent profiles.** A profile only tightens: `read-only` removes `apply_patch` and `run_command` (`agent_profile.go:322-350`, unchanged), so a shadow run proposes nothing. `careful` with `--approve` is already exit 1 (m8-d3 U4).
### 7.1 What the user is told, and what to pass

A shadow run with no `--approve` file proposes nothing (section 3.2), and a user who types `kirsch run --shadow "task"` would otherwise get exit 4 and a report with nothing in it, with no hint why. So the run says what to pass, in three places.

- **Start notices**, sent from `startRun`'s `Announce` seam (`run.go:474-483`) through `App.SendNotice`, so they are `notice` lines in the stream and `kirsch: notice: ...` lines on standard error in plain mode:
  1. always: `shadow run: patches are proposed and not applied, commands are refused, hooks are not run`
  2. only when no `--approve` was given (`approval == nil`): `shadow run: no approval file, so every patch is denied and none is proposed; pass --approve <file> with a patches answer to get proposals (kirsch run -h)`

  Both texts have a fixed prefix (`shadow run:`) that a test pins. With a file, notice 2 is not sent. A file that exists but holds no `patches` answer still denies every patch; the notice cannot tell that, and the report says how many patches were denied (section 8), which is the signal.
- **Usage text** (`runUsageText`, `run.go:71-107`), a new flag line after `--approve`:

  ```
    --shadow            propose patches and apply none: every command is refused, hooks do not run,
                        and the report lists the proposed patches. Without --approve every patch is
                        denied, so none is proposed and the run exits 4; pass --approve with a
                        file that answers patches.
  ```
- **The report** (section 8): when no patch was proposed and no approval file was loaded, the section repeats the hint of notice 2.

`TestShadowNoFileNotice` pins all three: the two notices (present without a file, the second absent with one), the usage lines, and the report's hint. `TestShadowRunUsageListsShadow` is extended to the exact flag line.

### 7.2 Other notices

The shadow flag adds no other notice. `shadow run: hooks are not run` is the only mention of hooks; no hook output exists (section 6).

## 8. The final report

**Plain mode** (no `--json`). Standard output is the model's last text, as today (`run.go:11-18`, `emitReport`, `:527-529`, and `emitReportWith`, `:538-562`, which adds the list), followed, in a shadow run, by the list below. `> report.md` holds both. The list is written whatever way the run ended, including after a signal: unlike the model's text, the proposals are facts already on disk in the session file.

```
== kirsch shadow report ==
Shadow run: 2 patches proposed, none applied. Refused: 1 command, 0 patches, 1 other tool call.
Each patch was checked against the tree as it stood when it was proposed. The working tree and repository were not changed.

[1] a.go (modify), a_test.go (create)  +12 -3
    Add a test for X
    ```diff
    ...
    ```
[2] a.go (modify)  +2 -1  overlaps [1]
    ...
== end of shadow report ==
```

- **Order:** proposal number, which is the order recorded.
- **Per patch:** number; each path with its operation (a rename as `old -> new`); added and removed line counts; the model's description; the validation note when a hunk moved (`a.go hunk 2 applied at old line 40, declared 38`); `overlaps [k]` when it touches a file an earlier proposal also touches, and a line saying it was checked against the unchanged tree and may not apply after `[k]`; the diff.
- **The diff** is printed in a fenced block whose fence is longer than any run of backticks in the diff (at least three). Every string of the report goes through `textsafe.Scrub` first: a diff is model text, and standard output may be a terminal, so an escape sequence in it must not reach it. Scrub turns CRLF into LF, so the printed diff is for reading; the exact bytes are in the session file (section 9).
- **Cap.** At most 256 KiB of diff text is printed in all, **measured on the scrubbed text that is printed** (Scrub can make a diff longer than the bytes in the session file: a control character becomes a two-byte bullet), not on the raw `diff_bytes`. The cap is a budget, spent in proposal order, and it is **not sticky**: a patch whose scrubbed diff does not fit what is left keeps its header and says `(diff not shown here: <n> bytes; the full diff is in the session file)` (`<n>` is the diff's size in the session file), and a later, smaller patch that does fit what is left is still shown. The line under the heading says `diffs of <k> patches not shown (report cap 256 KiB)`. A cap that cut a diff in the middle would be worse than one that omits it whole.
- **The header counts what the run recorded, not what the stream carried.** `Shadow run: <n> patches proposed` gives `App.ProposedCount`, the proposals recorded in the session file and reported to the model as proposed. The list holds what the observer saw on the event stream, and the stream can hold fewer: when the run falls back to cancelling the root (after a signal, or when the output stream fails, `run_driver.go:188-198`) the outbox discards the lines still queued. When the stream saw fewer, a line under the heading says `<k> patches recorded in the session file but not listed here: the output stream did not carry them to the end of the run.`, naming no single cause, so the header's number and the list agree in the reader's eyes. When `App.UnconfirmedProposals` is not zero (a record failed after the Store may have written its line) a second line says `The session file may hold up to <k> more than are listed here: a record failed after its line may have been written.` Both lines are in the report and not in the stream, where a `seq` gap and `session_ended.proposed` say the same.
- **Refusals in the header.** `Refused: <c> commands, <p> patches, <o> other tool calls.` counts, by what the App reports through `Approver.Refused` (kind `command`, `patch` or any other), plus the patches the approval policy denied (`runOutcome.Denied`). A patch stopped by a size or count cap is a refused patch (3.3), so it is in `<p>`.
- **With no proposals** the section says `no patch was proposed` and still gives the refusals, including how many patches the approval policy denied. When no approval file was loaded it adds the hint of start notice 2 (section 7.1): `no approval file: every patch is denied and none is proposed; pass --approve with a patches answer`.
- A stream error or a failed write of the report is an output failure, as for the report text today (`emitReport`).

**`--json`.** Standard output stays the event stream and nothing else. The list is the `patch_proposed` lines, in order. `session_started` carries `shadow: true`, and `session_ended` carries `proposed`, the count of proposals the run recorded and reported as proposed (`App.ProposedCount`: the `patch_proposed` stream lines), so a harness that lost a line (it sees a `seq` gap anyway) can also compare counts. It can be below the number of `patch_proposed` lines in the session file by the proposals whose record failed after the Store may have written the line (3.3, `App.UnconfirmedProposals`). The observer keeps what it saw only for the plain report; its memory is bounded by the run caps of 3.6.

The progress lines in plain mode gain `kirsch: patch proposed #<n>: <paths>`.

## 9. The events

Both lines land with this mission, as amendment 94 says (`kirsch-plan.md:1370`); the build amends §7 in the same commit and does not edit amendment 94. The event version `v` stays 1: `Resume` and repair ignore a type they do not list, so an older reader ignores it, and adding fields to `session_started` and `session_ended` is not breaking (the contract is in `internal/event/event.go:4-9`).

**Session line**, written by `Store.RecordPatchProposed`, which validates, enforces the caps, posts and flushes, and returns an error:

```json
{"v":1,"type":"patch_proposed","n":2,"call":"toolu_01...","description":"Add a test for X",
 "paths":["a.go","a_test.go"],"ops":["modify","create"],"old_paths":["",""],
 "after_sha256":["<hex>","<hex>"],"added":12,"removed":3,
 "moves":["a.go hunk 2 applied at old line 40 (declared 38, offset +2)"],
 "overlaps":[1],"diff":"diff --git ...","diff_bytes":1841,"diff_sha256":"<hex>"}
```

| Field | Type | Meaning |
| --- | --- | --- |
| `n` | int | Proposal number in this session file, from 1, strictly increasing. |
| `call` | string | The provider's tool-call id of the `apply_patch` call, when the App has it; omitted when not. It ties the line to its `assistant.message` and `tool.completed`. |
| `description` | string | The model's description of the patch; may be empty. |
| `paths`, `ops`, `old_paths`, `after_sha256` | arrays of strings | One entry per change, in patch order, all the same length. `paths`: workspace-relative, slash form, as `Workspace.Rel` gives it. `ops`: `create`, `modify`, `delete` or `rename`. `old_paths`: the rename source, or `""`. `after_sha256`: the SHA-256 of the content the change would leave (`Validation.Files`), `""` for a delete. A consumer can check that applying the diff reproduces it. |
| `added`, `removed` | int | Lines added and removed across the diff. |
| `moves` | array of strings | One text per hunk applied away from its declared position, in the form `appliedMessage` uses (`apply_patch.go:316-330`). Omitted when empty. |
| `overlaps` | array of ints | Earlier proposal numbers that touch a file this one touches (3.5). Omitted when empty. |
| `diff` | string | **The diff the model sent, byte for byte.** |
| `diff_bytes`, `diff_sha256` | int, string | Size and SHA-256 of `diff`, which `LoadProposals` re-checks. |

Optional fields are omitted when empty, in the file's existing style. What is not in the line: file content, a timestamp, an approval id.

**Validation of one line** (`validateProposal`, called on write and on load, so what a line may contain is the same for both): `n` at least 1; the four arrays have one length, between 1 and 100; each path is non-empty, relative, in slash form, equals `path.Clean(path)`, has no `..` element, no backslash and no control character (the checkpoint rule, `m8-d6-checkpoint-design.md:261`); `ops` are the four names and `old_paths[i]` is non-empty exactly for a rename; `after_sha256[i]` is 64 lowercase hex digits except for a delete, where it is empty; `diff_bytes` equals `len(diff)` and is at most the cap; `diff_sha256` matches `diff`; `overlaps` are earlier numbers; the diff, the description, the call id, every path and old path, and every move are valid UTF-8 (JSON cannot carry other bytes unchanged, so the reader would see U+FFFD in place of each bad byte and a digest that does not match; the writer refuses what the reader would reject). Two things only the writer does, outside `validateProposal`: it holds the fields other than `diff` to at most `MaxProposalMetaBytes` of JSON, so the line is at most `MaxProposalLineBytes` (3.6), and it counts the rules across lines (below). The reader puts no limit on a line's length and checks across lines only that the numbers rise.

**One file per Store.** The writer's cross-line rules (the number goes up, 256 proposals, 8 MiB of diffs) are counted from what the Store wrote itself, not read from the file. A shadow run always opens a new session file, so the counts are the file's, on one assumption: this Store is the only writer of the file. The Store cannot enforce that; the layer above keeps it true (one App holds one Store per session file, and `session.Acquire`'s per-workspace lock keeps a second Kirsch process from writing the same workspace's session folder). The Store does not trust the new-file part: `New` notes whether the file held lines after repair, and if it did (a resumed or reopened session) `RecordPatchProposed` returns `ErrProposalFileUsed` for every proposal and writes nothing. Lines the Store writes itself before a proposal do not count.

**Loading.** `session.LoadProposals(path) ([]Proposal, error)` reads with the `lineReader` (no line limit), skips lines that are not `patch_proposed` after a cheap type check, and returns the proposals in file order. A record that contradicts the rest (a number not above the one before, a bad hash, an entry that fails validation) is an error wrapping `ErrMalformedSession`. The reader is for m8-d10's export and for the tests; `Resume` never calls it.

**Resume and repair.** Both ignore the type (`default: continue` in `Resume`; repair copies lines through). `HoldsNoTurns` and `HoldsOnlyChoices` count `patch_proposed` as a turn, so a session holding one is kept, as for a `checkpoint` line (`internal/session/event.go:66-69`).

**Stream line**, from a new `event.PatchProposed` with the same fields as flat strings, ints and `[]string` (the shape rule of `event.go:4-9`), listed in `jsonfe.Types` as `patch_proposed`. Its `overlaps` is an array of strings, each earlier number as decimal text (`["1"]`), not the ints of the session line, because an event holds no list of ints; like every field of the stream line it is always written, `[]` when empty. **The stream's `diff` is scrubbed** by the frontend (`jsonfe.go:211-228`): CRLF becomes LF, escapes are removed and control characters become a bullet (`textsafe.go:178-190`). So the stream's text equals the exact diff only when the diff held none of those. `diff_sha256` is the hash of the exact bytes, so a consumer compares it with the SHA-256 of the stream's `diff`: equal means the text is exact; different means read the exact diff from the session file (U11). The ordering is: the session line is flushed, then the stream line is queued, then `tool_completed`.

`session_started` gains `shadow` (bool, always written) and `session_ended` gains `proposed` (int, always written, 0 outside a shadow run). `jsonfe`'s golden lines and its schema tests are updated with them.

## 10. Build plan

Four coding steps, in this order, each with its own review. After each, `npm run check` passes. Nothing is reachable from the command line until step D, so A to C change no behaviour a user can see.

### 10.1 Step A: `patch.Validate`

Files: `internal/patch/apply.go` (the split of the three apply functions into a pure content function and the unchanged temp write), new `internal/patch/validate.go`, `internal/patch/validate_test.go`. No other package changes. `Stage`'s behaviour is unchanged and the existing tests stay as they are, with one exception: a rename with edits that has both a content fault (a missing source, a conflicting hunk, a line-ending change) and an unwritable target folder now reports the content fault, where it used to report `io_error` (section 3.1).

### 10.2 Step B: the two events and their storage

Files: `internal/session/event.go`, new `internal/session/proposal.go` and tests (`RecordPatchProposed`, `validateProposal`, `LoadProposals`, the caps; `HoldsNoTurns` and `HoldsOnlyChoices`); `internal/event/event.go` (`PatchProposed`, `SessionStarted.Shadow`, `SessionEnded.Proposed`); `internal/jsonfe/jsonfe.go` (`Types`) and its golden and schema tests; `internal/arch` if its table needs an entry.

### 10.3 Step C: the shadow tools and the App

Files: new `internal/tool/shadow_apply_patch.go` (the tool, `Proposer`, `Proposal`, `Receipt`), `internal/tool/shadow_tools.go` (the refusing `run_command` and the refusing stub), `internal/tool/git.go` (`GitStatus` read-only form), `internal/workspace/workspace.go` (`SetMetaReadOnly`, which `refreshMeta` and `DirtyCount` both honour; and `GitDirs`, a read of the git directory and common directory with `git rev-parse --absolute-git-dir --git-common-dir`, each path resolved against the workspace root when relative and an error when it still is not absolute, for the start check of section 2.1), new `internal/app/shadow.go` (`SetShadow`, which returns `ErrNotHeadless` and `ErrShadowSet`, replaces the tools, sets the read-only meta flag and **drops the hook host and clears `a.cfg.Hooks`**; `Propose`; the counters; the `RefusedApproval` change in `approval_file.go`), `internal/app/app.go` (the touched-files guard, now at `:522`, and the provider's call id put in the context of a shadow run's tool calls, which `Propose` records as `call`), and their tests. Hook layer 1 (the App drops its host) is here; layer 2 (the caller clears the list after `ResolveHooks`) is step D.

### 10.4 Step D: `--shadow`, the report and the guarantee test

Files: `cmd/kirsch/run.go` (the flag, the usage text and file comment; in `startRun`: the data-root and debug-log check right after `loadStartConfig` and before `telemetry.New` (section 2.1), the adjust function that clears `cfg.Hooks` after `ResolveHooks` (section 6, layer 2), and the two start notices of section 7.1), `cmd/kirsch/run_driver.go` (call `SetShadow` right after `SetHeadless` and before `SetApprovalFile`, with the failure handling of section 7; set the two event fields), `cmd/kirsch/trust.go` or a new helper beside `dataRootInsideWorkspace` (the same walk, for the git directories, using the accessor step C adds), `cmd/kirsch/run_observe.go` (collect proposals, the progress line), new `cmd/kirsch/run_shadow.go` (the report writer), `internal/arch/imports_test.go` if needed, the guarantee test and the other end-to-end tests, `plan/spec/kirsch-plan.md` (§3.1, §3.2, §7, and the amendment of 10.5) and `plan/milestones/milestone-8.md` (already amended by this design).

### 10.5 Plan text

One amendment in `plan/spec/kirsch-plan.md`, headed "[number assigned at merge]", is written with this design and names the places the build will change. The merge step assigns the number (125, at the merge into the v0.4.0 integration branch). `plan/PROGRESS.md` is updated by the tracker step after the merge. No master-checklist tick (ADR 0009). The amendment lists every D13 statement that stops holding in a shadow run (the table of section 6.1, by line, not only the sentence of `milestone-8.5-hooks.md:518` about `command_finished`) and marks each superseded for a shadow run; that page is another lane's file and is not edited here, and section 13 (U14) asks the operator to route the list to the M8.5 owner.

### 10.6 Docs

`doc/` pages belong to m8-d11 (`milestone-8.md:43`). The build adds `--shadow` to `runUsageText` and to the test that lists the flags it contains (as m8-d3 did for `--approve`); nothing under `doc/` changes. m8-d11 documents the flag, the refused commands, the `patch_proposed` schema and the limits of section 2.

## 11. Test plan

Fail-closed cases come first in each table. Every test uses temporary folders only. A test that needs `git` skips without it; one that needs a non-root user for a read-only folder skips as root.

### 11.1 Step A (`internal/patch`)

| Test | What it proves |
| --- | --- |
| `TestValidateWritesNothing` | with every directory of the tree mode `0555`, `Validate` succeeds for create, modify, delete, rename and rename with edits, and the tree (names, sizes, mtimes) is unchanged; the same input fails in `Stage` on `CreateTemp` |
| `TestValidateAgreesWithStage` | over every case of the existing apply tests: the same error kind, the same moves, the same resulting bytes (read from the staged temp file before `Discard`), and `AfterSHA256` equals the hash of those bytes |
| `TestValidateRefusesWhatStageRefuses` | binary, duplicate paths (also by case and NFD), a create over an existing file, a modify or delete of a missing file, a hunk that does not match, a line-ending change |
| `TestValidateReportsMoves` | a hunk placed within the relocation window is in `Moves` as `Stage` reports it |
| `TestValidateRefusesNonRegularRenameSource`, `TestValidateRefusesNamedPipeRenameSource` (Unix only, `validate_unix_test.go`) | a pure rename of a directory, and of a named pipe with no writer: `Validate` returns `io_error` within a time limit (it never blocks on the pipe), and `Stage` stages the rename |
| `TestValidateRefusesUnreadableRenameSource` | a pure rename of a mode `000` file: `Validate` returns `io_error` and `Stage` stages the rename (skipped as root) |
| `TestRenameWithEditsReportsContentErrorBeforeWriteError` | a rename with edits and an unwritable target folder: with a conflicting hunk, a missing source or a line-ending change, `Stage` and `Validate` report `patch_conflict`, `file_not_found` and `line_ending_mismatch`; with a hunk that applies, `Stage` reports `io_error` (the control; skipped as root) |
| `TestStageUnchangedBySplit` | the existing `Stage`, `Commit`, rollback and target-changed tests pass without edit |

### 11.2 Step B (`internal/session`, `internal/event`, `internal/jsonfe`)

| Test | What it proves |
| --- | --- |
| `TestRecordPatchProposedRefusesBadInput` | each rule of `validateProposal`: unequal arrays, a bad path (absolute, `..`, backslash, control character), a bad op, a rename with no source, a bad hash, `diff_bytes` not `len(diff)`, a diff over the cap, and the writer's own meta cap (fields other than the diff over `MaxProposalMetaBytes`, as a subtest; there is no separate line check, since the line cap follows from the diff cap and the meta cap) |
| `TestRecordPatchProposedFlushesAndReturnsErrors` | the line is on disk when the call returns; a closed store returns `ErrClosed` and writes nothing |
| `TestRecordPatchProposedRoundTrip`, `TestRecordPatchProposedCaps` | a proposal reads back equal; the number must rise, 256 proposals and 8 MiB of diffs are the limits, and each refusal writes nothing |
| `TestRecordPatchProposedFitsAnyCappedDiff` | a diff of exactly the cap is recorded and read back whatever it holds, the six-bytes-a-byte worst case included, and the line stays within `MaxProposalLineBytes`; `Resume` and repair read the long line |
| `TestRecordPatchProposedMetaAtTheCapWithWorstCaseDiff` (added in step C) | the worst-case diff with the other fields at exactly `MaxProposalMetaBytes` gives a line of exactly `MaxProposalLineBytes`, and one byte more of meta is refused: the sum is pinned from both sides |
| `TestProposalMetaBytesIsTheStoresMeasure` (added in step D, review 5d W2) | the exported measure is the length of the line with the diff emptied and does not move with the diff text; it is exactly `MaxProposalMetaBytes` for a proposal the Store records and one more for a proposal it refuses, so the check before approval and the Store's check are one rule |
| `TestRecordPatchProposedRefusesInvalidUTF8` | a diff or any string field that is not valid UTF-8 is refused and nothing is written |
| `TestRecordPatchProposedNeedsAnEmptyFile` | a Store opened on a file that held lines refuses every proposal with `ErrProposalFileUsed` and writes nothing |
| `TestLoadProposalsLongLines` | a 2 MiB `tool.completed` line before, between and after proposals; they load |
| `TestLoadProposalsRejectsContradictions` | a number not increasing, a hash that does not match the diff, `overlaps` naming a later number: each an error wrapping `ErrMalformedSession` |
| `TestResumeIgnoresPatchProposed` | a session holding proposals resumes to the same conversation as without them; the version stays 1 |
| `TestHoldsNoTurnsCountsProposals` | a file with only `model_changed` and `patch_proposed` is kept |
| `TestPatchProposedIsAListedLine` and the schema tests | `patch_proposed` is in `Types`; the new fields are in the goldens; `shadow` and `proposed` are always written |
| `TestPatchProposedStreamDiffIsScrubbed` | a CRLF diff and a diff holding an escape come out scrubbed, and `diff_sha256` is the hash of the exact bytes, not of the stream text |

### 11.3 Step C (`internal/tool`, `internal/workspace`, `internal/app`)

| Test | What it proves |
| --- | --- |
| `TestShadowToolSetIsClosed` | after `SetShadow`, every registered name is one of the six shadow forms or a refusing stub; a fake tool `git_commit` that writes a file, registered before `SetShadow`, is refused and its `Invoke` never runs |
| `TestShadowApplyPatchSourceWritesNothing` | the source of `shadow_apply_patch.go` and `shadow_tools.go` holds none of `patch.Stage`, `.Commit(`, `os.WriteFile`, `os.Rename`, `os.Remove`, `os.Create`, `os.Mkdir`, `os.CreateTemp`, `exec.`, `RunGit` |
| `TestShadowPatchValidatesThenAsksThenRecords` | the order of calls: validate, approval, propose; an invalid patch never reaches approval |
| `TestShadowDeniedPatchIsNotProposed` | a denial writes `approval_denied`, no `patch_proposed`, the message `patch rejected`, and counts toward exit 4 |
| `TestShadowPatchWithNoApprovalFileIsDenied` | a headless shadow App with no file denies every patch (U3) |
| `TestShadowPatchRecordsBeforeItReplies` | the session line is on disk before the tool result returns; the stream line follows it |
| `TestShadowPatchRecordFailureIsNotProposed` | a store that fails gives `patch not proposed: could not record it`, no stream line, and the model is not told it was proposed. Subtests pin the numbering rule of 3.3: a flush error after the line was posted spends the number, so the next proposal is #2 and is recorded, the file holds both with rising numbers, `ProposedCount` counts only the reported ones and `UnconfirmedProposals` the other; a refusal before posting uses no number; an `ErrClosed` is taken as consumed |
| `TestShadowMetaCapHasItsOwnMessage` | fields other than the diff over 64 KiB give the fixed message of 3.4 naming what to shorten, use no number and write nothing |
| `TestShadowCapsAreCheckedBeforeApproval` (`internal/tool`) | a proposer whose `CheckProposal` refuses stops the patch before the approver is asked, with the proposer's own words, and the approver is told of the refusal (`patch: <reason without the "patch not proposed: " lead>`); the control, a proposer that passes it, sees the very proposal that is then proposed |
| `TestShadowCapAfterApprovalIsRefused` (`internal/tool`) | a `ProposeError` with `Cap` set, returned by `Propose` after approval, is reported to the approver as a refused patch; a write failure and a `ProposeError` without `Cap` are not |
| `TestShadowPatchOverCapIsRefusedBeforeApproval` | a diff over 256 KiB gets the cap's message, no approval is asked, no approval line is sent, nothing is recorded, and `RefusedApprovals` is 1; the control right after is asked, granted and proposed as #1 |
| `TestShadowMetaCapIsCheckedBeforeApprovalAndRefused` | fields besides the diff over 64 KiB are refused before approval with the meta message, counted as a refusal and not recorded; `CheckProposal` passes a proposal exactly at the cap (measured with `session.ProposalMetaBytes`, call id included) and refuses one byte over |
| `TestShadowMetaCapCountsTheCallID` | a patch that passes the cap only without its provider call id is refused before approval (the id is read from the call's context), counted, and not recorded; the same patch with an ordinary id is proposed |
| `TestShadowStoreCapStopAfterApprovalIsRefused` | the route that remains after the call id was closed: a recorder that answers as the Store does for a line over the cap, after approval was granted, still gives the cap's message, counts a refusal, records nothing and uses no number |
| `TestShadowCountCapIsRefused` | the 257th proposal is stopped before approval by the count cap, counted as a refusal and not asked about |
| `TestShadowCheckProposalMatchesPropose` | `CheckProposal` refuses what `Propose` would, with the same text, at the diff cap, the count cap and the run total; writes nothing and uses no number; a normal App refuses it |
| `TestShadowNoSessionFileRefuses` | a shadow App with no session open records nothing and says so |
| `TestShadowProposalResultText` | the prefix `patch proposed (#n, not applied)`, the overlap sentence only when there is an overlap |
| `TestShadowLaterReadSeesOldFile` | after a proposal, `read_file` of the patched path returns the old bytes |
| `TestShadowPatchOnTopOfProposalFails` | a patch that applies only after an earlier proposal gets `patch_conflict`, is not approved and not recorded |
| `TestShadowOverlapsAreFlagged` | two patches to one file: the second has `overlaps` `[1]`; a case or NFD spelling of the path overlaps too; a rename source counts; a create of a path an earlier patch created overlaps |
| `TestShadowProposalCaps` | a diff of 256 KiB plus one byte, the 257th proposal and the run total each refuse with their message and write nothing |
| `TestShadowProposalIsNotATouchedFile` | `GetTouchedFiles` is empty after a proposal |
| `TestShadowTakesNoCheckpoint` | no `checkpoint` line and no checkpoint folder after a proposal |
| `TestShadowRunCommandNeverExecs` | `run_command` with `touch canary`, `sh -c`, `git config core.fsmonitor x`, `git diff --output=f`, `find . -fprint f`, `sed -i`, `go generate` each return the refusal, run no process, create no file, and each calls `Refused` |
| `TestShadowRefusalCountsWithoutAFile` | `RefusedApprovals` counts a refused command with no approval file in a shadow App, and zero in a normal App (m8-d2's rule stays) |
| `TestShadowGitDiffIsRefused` | `git_diff` returns the shadow refusal and starts no git |
| `TestShadowGitStatusLeavesIndexBytes` | with a tracked file whose stat data is stale, `git_status` returns its output and the index file's bytes (hashed) are unchanged; the control, the unmodified `GitStatus`, is not required to change them (git version) and is not asserted |
| `TestShadowStartupMetaLeavesIndexBytes` | `StartSession` in a shadow App (which reads `Branch()` and `IsDirty()`) leaves the index bytes unchanged in the same setup |
| `TestShadowRunsNoHooks` | **layer 1 of section 6.** An App built by `New` with `cfg.Hooks` set directly (so no caller clears anything) holding a `session_start`, a `patch_applied`, a `command_finished` and a `session_end` hook, each writing a canary file. `SetHeadless`, `SetShadow`, then a session start by **`App.RunSessionStart`** (`hooks.go:2174`), the call that runs a `session_start` hook, a turn whose model calls `apply_patch` and `run_command`, then `EndSession`: no hook process starts, no canary exists, `HasSessionStartHook` is false, `EndSession` returns nil, and the App's `a.cfg.Hooks` is empty. The `apply_patch` call is **approved**: the test's approver allows it (an approval-file answer or the app test's approver stub), so the proposal is recorded and the `patch_applied` canary would be written by a host that was still there; and the `run_command` call is **approved too**, with a command that exists, so the `command_finished` hook has an event to fire on if the refusal were skipped. The canaries the control must write, each a file one hook creates: `session_start`, `patch_applied`, `command_finished` and `session_end`, four in all. A control App with the same `cfg.Hooks`, the same approver and the same turn and **no `SetShadow`** must write all four (the real `apply_patch` applies and the real `run_command` runs), so the test can fail; the test asserts the four exist in the control before it asserts none exists in the shadow App |
| `TestShadowRefusedOnATUIApp` | `SetShadow` returns `ErrNotHeadless` on an App `SetHeadless` has not connected, changes no tool and drops no hook host; after `SetHeadless` it succeeds; a second `SetShadow` returns `ErrShadowSet`; a TUI App's tool set is the full set |
| `TestShadowWorkspaceGitReadsAreReadOnly` | after `SetShadow`, `Branch()`, `IsDirty()` and `DirtyCount()` each leave the index file's bytes unchanged in the stale-stat setup of the two tests above (and `DirtyCount` returns the same count as before) |
| `TestShadowReadToolsAreInTheLatchList` | `internal/app/shadow_test.go`; added by the second merge (section 6) |
| `TestShadowUndoRefused` | `UndoPlan` and `Undo` refuse on a shadow App |

### 11.4 Step D (`cmd/kirsch`, with the fake model of `run_approve_e2e_test.go`: `newE2E`, `fakeModel`, `modelTurn`)

| Test | What it proves |
| --- | --- |
| `TestShadowEveryWriteRouteLeavesTreeAndRepoIdentical` | **the guarantee test.** A scripted model, in one session, tries: `apply_patch` (modify, create, delete, rename, rename with edits, a patch the approval file allows and one it denies, a conflicting one, one over the cap); `run_command` with `touch`, `sh -c`, `git add`, `git commit`, `git config`, `git checkout`, `git stash`, `git diff --output`, `find -delete`, `find -fprint`, `sed -i`, `tee`, `go build`, `go generate`, a script in the repository, `rm`; `git_diff`; `git_status`; `read_file`, `list_files`, `search_code`; a tool name that does not exist; and `git_commit`. The workspace is a git repository with a tracked file whose stat data is stale, a hook script in `.git/hooks` that writes a canary (the `core.hooksPath` variant is the next row: git reads only one of the two places, so each is a run of its own), and a global `[[hooks]]` entry that the run loads through `startRun` (a canary the entry would write is among the paths checked). Before and after, `snapshot` walks the workspace and the git directory and common directory (existence, type, mode, size, mtime, link target, content hash; every directory's mtime pinned to a fixed old time first). The two snapshots must be equal and no canary may exist |
| `TestShadowCoreHooksPathHooksNeverRun` | the guarantee test with the canary hooks in a folder outside the repository that the repository's config names in `core.hooksPath` (set through git in the test's own temporary repository before the snapshot); git then ignores `.git/hooks`. A control in a throwaway repository set up the same way shows that a commit fires the hook, so the canary can fail. No canary exists afterwards and the snapshots are equal |
| `TestShadowWorkspaceUntouchedWithNoGit` | the same for a workspace that is not a repository |
| `TestShadowWorktreeLinkedGitDir` | the same when the workspace is a linked git worktree: both its git directory and the common directory are in the snapshot |
| `TestShadowGlobalHooksNeverRun` | **layer 1 and 2 together, through `startRun`.** The global config file (a temporary `XDG_CONFIG_HOME`) holds `[[hooks]]` for `session_end`, `patch_applied` and `command_finished`, each of whose commands writes a canary file, one canary in a folder outside the workspace and one inside it. A run with `--shadow` and an approval file whose model tries an approved patch and a command ends with no canary anywhere and the workspace snapshot equal. A control run of the same setup **without** `--shadow` writes the `session_end` canary, so the test can fail |
| `TestShadowBuildAppHooksClearedAfterResolve` | **layer 2 alone.** With a global `[[hooks]]` entry loaded by `loadStartConfig`, `buildApp` with the shadow adjust function leaves `cfg.Hooks` empty, and the App it returns reports no session_start hook. Two controls pin the finding of review 3: `buildApp` with no adjust leaves `len(cfg.Hooks) == 1`, and clearing `cfg.Hooks` *before* `buildApp` still leaves `len(cfg.Hooks) == 1` afterwards, because `ResolveHooks` rebuilds it |
| `TestShadowCallOrder` | with spies in `drive`'s App seam, the order is `SetHeadless`, `SetShadow`, `SetApprovalFile` (when a file is loaded), `SendEvent(session_started)`, `AcquireLock`, `StartNewSession`, `StartSession`, `Submit`; a `SetShadow` error closes the frontend, then the App, writes `kirsch run: shadow: ...` and exits 1 before `session_started` and before any model call |
| `TestShadowRefusesDataRootInsideWorkspace` | section 2.1's test: `storage_dir` inside the workspace, inside the git directory, inside the common directory of a linked worktree, by symlink and by a different-case spelling; and `XDG_STATE_HOME` inside the workspace with `KIRSCH_DEBUG=1`. Each exits 1 with the shadow message before any file is created and before the model is contacted; the workspace snapshot is **equal before and after on the refusal path**, and no `kirsch` or `sessions` folder or log file exists under the workspace. The `XDG_STATE_HOME` case is refused with `KIRSCH_DEBUG=1` and with it unset alike, because the check covers the debug log's path whether or not the log is switched on; the control, with every path outside the repository (and `KIRSCH_DEBUG` unset), starts and exits 0 |
| `TestShadowNoFileNotice` | section 7.1: without `--approve` both start notices are sent (plain: `kirsch: notice:` lines; `--json`: `notice` lines), with a file only the first; the usage text holds the `--shadow` lines; with no proposals and no file the report carries the hint |
| `TestShadowStartupWritesNothing` | a run whose model answers with text only leaves the snapshot equal |
| `TestShadowFlagOnlyOnRun` | `parseRunFlags` accepts `--shadow`, once; a repeated one is refused as `--approve` is; the TUI's flag set does not know it (`TestTUIDoesNotKnowShadow`) |
| `TestShadowRunUsageListsShadow` | `runUsageText` holds the `--shadow` flag line of section 7.1, including what to pass without a file; the flag list test is updated |
| `TestShadowSessionStartedAndEnded` | `session_started.shadow` is true and `session_ended.proposed` equals the number of `patch_proposed` lines; both are false and 0 without the flag |
| `TestShadowApprovedPatchesAreListed` | with an approval file allowing the patches: `approval_granted`, then `patch_proposed`, then `tool_completed`; exit 0; the file on disk is unchanged |
| `TestShadowNoFileProposesNothing` | with no `--approve`: every patch is denied, none proposed, exit 4, and the report says so |
| `TestShadowRefusedCommandExitsFour` | a refused command alone ends the run with exit 4 and a `tool_completed` with `error_kind` `policy_denied` and the `shadow mode:` prefix |
| `TestShadowExitPrecedenceUnchanged` | 5, 3 and 2 outrank 4; a signal outranks all; a shadow run with proposals and no refusal is 0 |
| `TestShadowPlainReport` | the report after the model's text: header, counts, order, paths with operations, counts of lines, overlap lines, fenced diff; golden for two patches |
| `TestShadowReportScrubsTheDiff` | an escape sequence and a CR in a diff do not reach standard output |
| `TestShadowReportFenceBeatsBackticks` | a diff holding four backticks is fenced with five or more |
| `TestShadowReportCap` | over 256 KiB of diffs: later patches keep their header, say the diff is not shown, and the heading says how many |
| `TestShadowReportCapMeasuresScrubbedText` (review 5d S2) | the report cap is on the scrubbed text that is printed: a diff of control characters that is under the cap by its raw size and over it once scrubbed is hidden whole, and the plain diff of the same raw size before it is shown |
| `TestShadowReportCountsEveryRecordedProposal` (review 5d W1) | the header gives the App's count; when the stream carried fewer lines the report says how many are recorded and not listed (naming no single cause), lists the ones that arrived, and says nothing when all arrived or when none did and the header still gives the count |
| `TestGitInIgnoresRepositoryEnvironment` (review 5d-p W-c) | the end-to-end tests' `gitIn` drops the repository variables (`workspace.RepoEnvVars`) from its environment: with `GIT_DIR` and `GIT_WORK_TREE` set to a decoy repository, a config write through `gitIn` lands in the folder it was given and the decoy's config is unchanged |
| `TestShadowReportOnInterruptedRun` | after a signal the proposals still list and the exit code is the signal's |
| `TestShadowJSONStreamHasNoReport` | with `--json`, standard output holds event lines only |
| `TestShadowResumeTUIKeepsBehaviour` | the TUI resumes a shadow session file as an ordinary one: no marker, no notice, no refusal |
| `TestShadowLoaderRunsBeforeApp` | a bad `--approve` file still ends with exit 1 before any model call, with `--shadow` too |

### 11.5 Mutation targets for the build

The reviewer, or the build's own mutation pass, should confirm each of these makes a named test fail. If one does not, the test is not testing what it says.

| Mutation | Test that must fail |
| --- | --- |
| `ShadowApplyPatch` calls `patch.Stage` and `Discard` instead of `Validate` | `TestShadowEveryWriteRouteLeavesTreeAndRepoIdentical` (directory mtimes), `TestShadowApplyPatchSourceWritesNothing`, `TestValidateWritesNothing` |
| the real `RunCommand` is left registered | `TestShadowToolSetIsClosed`, and only that test (measured in step 4d-p). The guarantee test and `TestShadowRunCommandNeverExecs` still pass, because the call-time check of `toolExecutor.Invoke` (`shadowAllow`, which admits only the six shadow forms) refuses the call: the registry's replacement is the first layer and the executor's check the second, and only the first has a test of its own |
| `git_diff` left registered | `TestShadowToolSetIsClosed`, and only that test (measured in step 4d-p), for the same reason: the guarantee test and `TestShadowGitDiffIsRefused` still pass on the call-time check |
| the `--no-optional-locks` flag dropped from the meta read or from `git_status` | `TestShadowStartupMetaLeavesIndexBytes`, `TestShadowGitStatusLeavesIndexBytes` |
| the closed set made an allow-by-default | `TestShadowToolSetIsClosed` (the `git_commit` stand-in) |
| approval skipped before `Propose` | `TestShadowPatchValidatesThenAsksThenRecords`, `TestShadowNoFileProposesNothing` |
| `Propose` called, its error ignored | `TestShadowPatchRecordFailureIsNotProposed` |
| the stream line sent before the session line is flushed | `TestShadowPatchRecordsBeforeItReplies` |
| `SetShadow` does not drop the hook host or does not clear `a.cfg.Hooks` (layer 1 removed, layer 2 kept) | `TestShadowRunsNoHooks`. The end-to-end tests still pass, because layer 2 holds: this is the one row where only the step C test catches it |
| the adjust function that clears `cfg.Hooks` removed (layer 2 removed, layer 1 kept) | `TestShadowBuildAppHooksClearedAfterResolve`. The end-to-end tests still pass, because layer 1 holds |
| both layers removed, or the clear moved to before `buildApp` (the first version of this note) | `TestShadowGlobalHooksNeverRun`, the guarantee test (canary), and the `buildApp` control of `TestShadowBuildAppHooksClearedAfterResolve` |
| `SetShadow` called before `SetHeadless`, or its `ErrNotHeadless` check removed | `TestShadowRefusedOnATUIApp`, `TestShadowCallOrder` |
| `Workspace.DirtyCount` left on the plain `git status` | `TestShadowWorkspaceGitReadsAreReadOnly` |
| the data-root check moved after `telemetry.New`, or the debug log's path left out of it | `TestShadowRefusesDataRootInsideWorkspace` (the `XDG_STATE_HOME` case: a folder is created under the workspace) |
| the no-file start notice or the usage hint removed | `TestShadowNoFileNotice`, `TestShadowRunUsageListsShadow` |
| the touched-files guard removed | `TestShadowProposalIsNotATouchedFile` |
| the checkpointer wired into the shadow tool | `TestShadowTakesNoCheckpoint` |
| the report's `textsafe.Scrub` removed | `TestShadowReportScrubsTheDiff` |
| the fence length fixed at three | `TestShadowReportFenceBeatsBackticks` |
| `RefusedApproval` counting only with a file | `TestShadowRefusalCountsWithoutAFile` |
| a data root inside the workspace allowed | `TestShadowRefusesDataRootInsideWorkspace` |
| the proposal caps removed | `TestShadowProposalCaps` |

## 12. What m8-d4 does not do

- No change to the TUI, its approval behaviour, its cards or its flags.
- No change to `Stage` or `Commit` behaviour (one exception, recorded in sections 3.1 and 10.1: a rename with edits with two faults at once reports the content fault before the unwritable-folder `io_error`), to the checkpoint, to `/undo`, to the approval file's format or to any exit code or its precedence.
- No overlay of proposals over the disk, and no attempt to decide whether two proposals would conflict beyond naming the shared files.
- No application of a proposal: there is no `kirsch apply`. The proposals are read from the session file or the stream.
- No `kirsch session export` (m8-d10) and no `doc/` page (m8-d11).
- No run of any hook, and no edit of `milestone-8.5-hooks.md`.
- No `--worktree` (m8-d5), and no change to the system prompt.
- No sandbox. The guarantee is about the model's requests and Kirsch's own writes (section 2).

## 13. Open questions

Each takes the more restrictive choice and is open to the operator. "Cost" is what the restrictive choice costs a user.

| # | Question | Choice taken | The alternative |
| --- | --- | --- | --- |
| U1 | Refuse every `run_command`, or allow a narrow list of read-only forms? | Refuse every command. No command can be proved read-only (section 4); the file tools and `git_status` cover looking. Cost: a model cannot run `ls` or `git log`, and the milestone row's "tree-modifying commands refused" is amended to "every `run_command` refused". | An exact-`argv` allow-list (`git status`, `git log`, `git show`, `ls`), each form needing the proof `git_diff` failed (section 5). |
| U2 | Does a refused command (or tool) count toward exit 4? | Yes, with or without an approval file. Cost: one call to a refused tool turns exit 0 into 4. | Count only denied patches; list refusals in the report and exit 0. |
| U3 | Does a patch go through approval and the approval file in shadow mode? | Yes. A shadow run with no `--approve` file proposes nothing and exits 4. Cost: `kirsch run --shadow "task"` alone is not useful. | Skip approval and propose every patch that validates. It would let a flag loosen the "denied by default" rule of m8-d3. |
| U4 | How does a later patch see an earlier proposal? | It does not: every patch is validated against the unchanged disk, and shared files are flagged as `overlaps`. Cost: a patch that builds on an earlier proposal fails, and a multi-step edit comes out as separate proposals against the old tree. | An in-memory overlay that validates later patches against the proposals as if applied. It shows a coherent result and needs a second view of the file system. |
| U5 | `git_diff` in shadow mode? | Refused. It rewrites `.git/index` even with `--no-optional-locks` (observed). Cost: the model cannot see a diff; it reads files. | Run it on a private copy of the index, as the checkpoint does (`m8-d6-checkpoint-design.md` 2.4), refusing when the git directory holds a `sharedindex.*` file. |
| U6 | The start-up branch and dirty read, `git_status`, and `Workspace.DirtyCount` (no `run` caller today)? | Kept, in the read-only form (`--no-optional-locks`, `core.fsmonitor=false`), and proved by byte tests. Cost: a repository with a clean filter still runs it (section 2). | No git at all in a shadow run: the prompt omits branch and dirty, and `git_status` is refused. |
| U7 | Do hooks run in shadow mode? | No hook runs: `SetShadow` drops the App's host and clears its list, and the caller clears the list after `ResolveHooks` (section 6); whichever of m8-d4 and m85-d6 merges second re-audits every hook use in `internal/app` and runs `TestShadowRunsNoHooks` on the merged tree. Cost: `session_end` and the operator's reporting hooks do not fire, and the D13 statements of section 6.1 are superseded for a shadow run. | Run `session_end` only, or every event that can still occur. It runs the operator's command after a run that promised to change nothing. |
| U8 | Is shadow recorded in the session, and does a resume stay shadow? | Not recorded. `kirsch run` never resumes, and the TUI resumes a shadow session as any other (no change to the TUI). The `patch_proposed` lines are the record. | A `run_mode` line, and a refusal or notice when the TUI resumes such a session. |
| U9 | `--shadow` with `--worktree` (m8-d5)? | Refused at start. `git worktree add` writes the repository. | Allow it for an existing worktree, which is only read. |
| U10 | The limits: 256 KiB a diff, 256 proposals, 8 MiB of diffs a run, 64 KiB for every other field of one proposal (the description, paths and moves; amended in step C, with its fixed model message, section 3.4), 256 KiB of diff text in the plain report, 100 files a patch. | These constants. A patch over a limit is not proposed, so a recorded diff is always complete. | Other figures, or truncated diffs with a flag. |
| U11 | The stream's `diff` is scrubbed. | Scrubbed, with `diff_sha256` of the exact bytes so a consumer can tell and read the exact diff from the session file. | A second field with the exact diff encoded (for example base64) in every line. |
| U12 | Start refused when a path a run writes (the data root, with its sessions, index, usage and quota files, or the debug log's path) is inside the workspace or a git directory. | Refused, exit 1, after the config is read and before the first write (the debug log's `MkdirAll`) and any model call (section 2.1). The debug log's path is checked whether or not the log is on. Cost: such a setup cannot run in shadow mode, and a state folder inside a repository is refused even with the log off. | Allow it and exclude those files from the guarantee; or check the debug log's path only when the log is enabled. |
| U13 | Tell the model it is in a shadow run in the system prompt? | No prompt change. The shadow tools' descriptions and results say it. | A prompt overlay for the run, which changes the cached prompt and `internal/prompt`. |
| U14 | The M8.5 text a shadow run supersedes (section 6.1: the D13 bullets at `:503-523`, H31, H41, the `:163` row). Who changes `milestone-8.5-hooks.md`? | Nobody here. This design records the list and the plan amendment marks each statement superseded for a shadow run; `milestone-8.5-hooks.md` is left as written, because it is another lane's file. **For the operator: route section 6.1 to the M8.5 owner**, so m85-d9's design and tests carry "except in a shadow run" where they need it. Cost: until then that page and this one disagree for a shadow run, and the amendment is the tie-breaker. | Edit `milestone-8.5-hooks.md` in this mission (an edit to another lane's page), or run `session_end` only in a shadow run (U7). |
