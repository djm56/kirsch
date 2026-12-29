# m8-d6: Checkpoint and `/undo`, design

Status: design for review. No Go code is written by this document. The build step implements it, as steps 3a, 3b and 3c (section 11).

Done-when, from `milestone-8.md` (m8-d6):

1. A checkpoint ref is recorded before each applied patch.
2. `/undo` restores the last one and records `undo`.
3. It works after resume.
4. It refuses if the tree changed outside Kirsch.

O38 (operator decision, 2026-12-24, recorded in `plan/PROGRESS.md` under *Milestone 8 — decisions recorded*): the plan default applies. A `git stash create` object plus an event, and file copies when the tree is not a git tree. This note keeps that mechanism. Where it leaves a gap (a file git does not hold), the gap is closed with the same file copies, and the section says so.

"Checkpoint ref" in the done-when means an object name written into the event (a commit id and blob ids). It does not mean a git ref: this design creates none (section 8, U2). This is the operator's reading, accepted on 2026-12-29: the checkpoint is a git object id recorded in the event, Kirsch writes no ref, and a git-sourced checkpoint can expire after `git gc` (two weeks by default), when `/undo` refuses and says so.

Operator decisions of 2026-12-29 that this note records (they are not the "restrictive default" of section 14; they are the operator's choices):

- **U7, accepted as designed.** `/undo` checks and restores only the files the checkpoint's patch touched.
- **U2, accepted as designed.** The checkpoint is an object id in the event and there is no Kirsch ref (above).
- **Two existing defects are fixed outside this deliverable.** P1: `apply_patch` overwrites a file the user edited while the approval card was open (`internal/patch/apply.go`, `Stage` reads before approval and `Commit` does not compare again). P2: `Resume` fails on any session line over 64 KiB (`internal/session/resume.go`). A separate mission fixes both and merges into the v0.4.0 integration branch. m8-d6 does not design those fixes. "Works after resume" (done-when 3) relies on the P2 fix: until it lands, a session whose file holds a line over 64 KiB cannot be resumed at all, with or without checkpoints. `LoadCheckpoints` does not share that limit (3, Loading).
- **Delivery.** This work ships by merging into the v0.4.0 integration branch, not by its own pull request to `main`.

Every claim about the existing code names the file and function it comes from. Where the plan text and the code disagree, the code is followed. Git behaviour is marked **observed** (run in a throwaway repository, made with `mktemp -d` outside the kirsch checkout, during this step) or **documented** (taken from git's documentation or source and not run); section 2.4 lists both. Nothing was run in the kirsch repository or its worktrees.

**Mission filter** (`milestone-8.md`, ground rules: one loop, one session, one pane; patch-only editing; approval-first; local-first; tool output as data):

- *One loop, one session, one pane.* `/undo` is a slash command in the one pane, acts on the one session's file, and adds no loop, agent or second view.
- *Patch-only editing.* This rule binds the model: its only way to change a file is `apply_patch`. `/undo` is not a model tool and the model cannot call it; it is the user's own command, run on a user keystroke and a `y`. It writes files directly because it must put back exactly the bytes a patch replaced, and a patch cannot express that (a binary file, a mode, a file `Stage` would refuse). It writes only paths that `Workspace.Resolve` accepts, only files that equal the result a patch left, and only with the user's confirmation. The model gains no new way to edit, and is not told an undo happened (4.7).
- *Approval-first.* The patch is still approved before it is applied and checkpointed; the undo asks for its own `y` (U6).
- *Local-first.* No network, no new dependency, no content leaves the machine. Copies stay in the user's data folder.
- *Tool output as data.* Paths and messages that reach the screen are sanitised (10); nothing read back from a file or git is treated as an instruction.

## 0. What the code does today (verified)

- `apply_patch` is `tool.ApplyPatch.Invoke` (`internal/tool/apply_patch.go`). Its order is parse, resolve every path (`resolve(t.WS, ...)` for each target and rename source), dry-run (`patch.Stage`), approval (`Approver.Request`), a `ctx.Err()` check, then `handle.Commit()`. A denied, cancelled or failed-to-stage patch never reaches `Commit`. The paths handed to `Stage` are absolute, cleaned and symlink-resolved (`Stage` docblock, `internal/patch/apply.go`).
- `patch.Stage` refuses a patch in which two changes name one file (`CheckDistinctPaths`), and it does not create directories: `applyCreate` writes its temp file with `os.CreateTemp` in the target's own directory, which fails if the directory is missing. There is no `MkdirAll` in `internal/patch`. So a patch never creates or removes a directory.
- `patch.StageHandle.Commit` backs each target up by renaming it, moves the new content in, and on a failure rolls the committed entries back. A rollback that cannot finish returns an `ApplyError` of kind `partial_rollback` and names the inconsistent files; otherwise the failure is `rename_failed` or `backup_failed` and the tree is as it was.
- The `Stage` docblock already names "checkpoint" as a suspension point a caller may add between `Stage` and `Commit`; none exists.
- A file change has `Op` (modify, create, delete, rename), `Path`, `OldPath` (rename source), `NewMode` and `CreateMode` (`patch.FileChange`, `internal/patch/patch.go`).
- `workspace.Workspace.Resolve` refuses paths on the denylist (`.git`, `.kirsch`, `.ssh`, `.env`, `.env.*`, `*.pem`, `*.key`, the `id_` key names) and paths that leave `CanonicalRoot`, following symlinks hop by hop (`internal/workspace/workspace.go`: `Resolve`, `resolveWithin`, `checkDenylist`). `Workspace.Rel` returns the workspace-relative slash form. `Workspace.IsGit` is true when the workspace is anywhere inside a git repository, including a `--workspace` subdirectory of one (`Detect`, `isGitRepo`).
- `tool.RunGit(ctx, dir, args...)` runs `git -C dir ...` with `GIT_DIR`, `GIT_WORK_TREE`, `GIT_INDEX_FILE` and the other repository variables removed from the environment (`internal/tool/git.go`: `RunGit`, `gitEnv`). Both read tools use it. It builds the command with `exec.CommandContext` and the default cancel, which is SIGKILL, with no `WaitDelay` (`RunGit`, line 463). A cancelled or timed-out context therefore kills git with no chance to clean up after itself, including a `.lock` file it holds. `RunGit` also strips `GIT_INDEX_FILE`, so it cannot be pointed at another index today.
- The session file is `<root>/sessions/<workspace-hash>/<id>.jsonl` (`session.SessionPath`, `internal/session/layout.go`). Nothing in non-test code lists that folder (`grep ReadDir` in `internal/session` finds tests only), so a sibling folder is safe.
- `session.Store` buffers writes and fsyncs every 500 ms and on `Flush` (`internal/session/store.go`: `writer`, `Flush`). Its `Record*` methods return no error and report through the `onError` hook. `Flush` returns the buffered writer's error, which `bufio.Writer` keeps once set.
- `Resume`, `LoadGrants` and `HoldsOnlyChoices` read the file with `bufio.NewScanner` and no `Buffer` call, so they stop with `bufio.ErrTooLong` on a line over 64 KiB (`internal/session/resume.go`, `grants.go`, `model_choice.go`). `tool.completed` lines are not capped (`internal/session/event.go`: `read_file` output up to 2 MiB, `git_diff` up to 200 KiB), so a session that read one large file holds such a line. `LoadCheckpoints` must not copy this reader (3, Loading); `repair.go` and `quota.go` already read with `bufio.Reader.ReadBytes`, which has no limit. `Resume` ignores every event type it does not list (`default: continue`). A session whose file holds any other type than `model_changed` and `agent_changed` is not "empty" and is kept (`HoldsOnlyChoices`).
- `internal/arch/imports_test.go` forbids `internal/session` from importing `internal/tui`, `provider`, `tool`, `policy` and `workspace`. `internal/tool` has no entry in that table, so it may import `internal/session`, but this design does not need it to.
- The app builds the tool with `a.reg.Register(&tool.ApplyPatch{WS: ws, Approver: &approvalAdapter{app: a}})` (`internal/app/app.go`: `New`). After a successful `apply_patch` it calls `recordTouchedFilesFromDiff` (`toolExecutor.Invoke`).
- The agent loop runs each tool call in its own goroutine and, on a cancelled turn, stops waiting for it (`internal/agent/agent.go`, the `go func(call ToolCall)` and the `select`). A tool call can therefore still be inside `Commit` after its turn has returned. For a cancelled turn the loop records `cancelledResult` for the call and drops the tool's real result (`agent.go`, around lines 773-778), so any text a tool appends to its result is lost on that path: a note that matters must also reach the user another way (2.7). `ApplyPatch.Invoke` narrows this with its `ctx.Err()` check before `Commit`, and cannot close it (comment in `ApplyPatch.Invoke`).
- Session operations take `a.opMu`: `NewSession` and `ResumeLastSession` with `Lock`, and `Submit`, `SetPatchLevel`, `setMain` (behind `SetMainEndpoint`) and `beginManualCompact` with `TryLock` (`internal/app/app.go`, `internal/app/patch_level.go`). A live turn is `a.turnsLive > 0` under `a.mu`.
- `lockForcesAsk` (`internal/app/patch_level.go`) says whether this Kirsch does not hold the workspace lock (another Kirsch running, the lock unavailable, or not yet taken).
- A headless App is `a.headless` (`SetHeadless`, `internal/app/headless.go`); `NewSession` already returns `ErrHeadlessNewSession` for it. The JSON frontend reads nothing (m8-d1), so no slash command reaches a headless run.
- Slash commands are the `runSlash` switch in `internal/tui/update.go`. `/compact` is the model for a command that calls into the app: a function field on the model (`ManualCompact`), set in `cmd/kirsch/main.go`, run inside a `tea.Cmd` with `busy` set until its message returns. `/new` and `/approvals` use `askConfirm` with a `ConfirmAction` (`internal/tui/modal.go`) and `applyConfirm`. The built-in command names are listed in `internal/tui/composer.go`, and in `helpLines`.
- `touchedFiles` (`App.GetTouchedFiles`, `addTouchedFile`) lists files changed by successful patches in this session; `/files` shows it.

## 1. The design in short

1. Just before `Commit`, and after approval, `apply_patch` asks a `Checkpointer` for a checkpoint of the files the patch will touch. The checkpoint holds each file's state before the patch: where its content can be read back from, its mode, or that it did not exist. A `checkpoint` event (phase `before`) is written and fsynced first. If no checkpoint can be saved, the patch is not applied.
2. In a git workspace the content comes from git objects: `git stash create` makes a commit that holds the working-tree content of every tracked file, and each touched file whose content git holds exactly is read back by blob id. A touched file git does not hold (untracked, ignored, or changed by a git filter) is copied into the session folder. Outside git every touched file is copied. The session file holds no file content.
3. After `Commit` succeeds, the post-patch state (existence, mode, SHA-256) is written as a second `checkpoint` event (phase `applied`). That is the "result Kirsch left", and the only thing `/undo` compares the tree with.
4. `/undo` (TUI only) picks the highest-numbered applied checkpoint that is not undone, checks that every file it touched still matches the state the patch left, checks that every source it needs can still be read, shows the files, asks for a `y`, restores only those files, and writes an `undo` event.
5. Any check that fails refuses the undo with a reason and changes nothing.

## 2. What a checkpoint captures, and when

### 2.1 When

Inside `ApplyPatch.Invoke`, after the approval decision and the `ctx.Err()` check, immediately before `handle.Commit()`. Not earlier: approval can wait minutes, and the checkpoint must hold what `Commit` is about to replace. Not for a patch that is denied, cancelled, fails to parse, resolve or stage, or (m8-d4) is only proposed in shadow mode: none of these reaches `Commit`, so none takes a checkpoint.

```go
// internal/tool/apply_patch.go (new)
type Checkpointer interface {
    // Begin saves the state of every file the patch will touch. changes holds
    // the resolved (absolute, symlink-free) paths Stage was given.
    Begin(ctx context.Context, changes []patch.FileChange) (PatchCheckpoint, error)
}
type PatchCheckpoint interface {
    // Applied seals the checkpoint after a successful Commit. It returns a
    // note for the tool result: "" when sealed, else why it was not.
    Applied(ctx context.Context) string
    // Failed is called when Commit returned an error. It returns a note for
    // the tool result: "" after a clean rollback, else where the saved state
    // is (2.7). (As built in 3b; the first draft of this note had no result.)
    Failed(ctx context.Context, cause error) string
}
```

`ApplyPatch` gains an optional field `Checkpoints Checkpointer`. `Invoke` becomes:

```text
cp, err := t.Checkpoints.Begin(ctx, resolvedChanges)   // only when the field is set
if err: discard the handle; return the failure below
commitErr := handle.Commit()
if commitErr != nil: note := cp.Failed(ctx, commitErr); return mapApplyError(commitErr) + note
note := cp.Applied(ctx)
return OKResult(appliedMessage(changes, handle.Moves()) + note, "applied", false)
```

A deferred guard makes `Invoke` call exactly one of `Applied` or `Failed` on every path after `Begin` returned, a panic included, because `Begin` takes a lock that only they release (2.7).

**What Esc does during `Begin`** (one reading, used everywhere in this note). `Begin` runs all of its git calls on `gitCtx = context.WithoutCancel(ctx)` with **one total budget of 20 seconds for all of `Begin`'s git calls together** (`checkpointGitTimeout`; the deadline is set once, when the first git call starts, and every later call gets what is left). Esc never signals git: the call in flight runs on. `Begin` checks `ctx.Err()` before each stage and between files, so it notices Esc only after the call in flight has returned; it then stops, removes its private folder and any copies it wrote (2.4, 2.6), and returns `KindCancelled`. When the budget runs out, the runner sends SIGINT and, after the 5 second `WaitDelay`, kills git (2.4); that graceful cancel applies to the budget only, not to Esc.

The worst case is therefore about 25 seconds in `Begin`'s git stage (20 s budget plus 5 s `WaitDelay`), Esc or not, plus the time to write copies. For all of that time `Begin` holds the checkpointer's slot (2.7): a second `apply_patch` waits for it (and gives up when its own `ctx` is done), and `/undo` is refused with `a patch is being applied`. This is the accepted cost of the restrictive choice (U19): not signalling git means no half-finished git child is left behind, because `Process.Signal` reaches only the parent git and not a child such as `update-index` that it spawned. A hard kill is harmless in any case, because every `Begin` uses its own private folder that is removed whole (2.4).

A `Begin` error is returned as `Fail(KindInternal, "patch not applied: could not save a checkpoint: <reason>")`, or `Fail(KindCancelled, ...)` when `ctx` is done. No new error kind is added. A nil `Checkpoints` means no checkpoint; production always sets it (`New` in `internal/app/app.go`), and a test pins that (`TestApplyPatchIsWiredWithCheckpointer`). The tool tests, which build `&ApplyPatch{WS:, Approver:}` directly, keep working unchanged.

`Applied` and `Failed` run on `context.WithoutCancel(ctx)` bounded by a 30 second timeout. A turn can be cancelled while `Commit` is running (section 0); the checkpoint must still be sealed or abandoned.

Observation, not changed here: `Stage` builds the new content from the files as they are when it runs, before approval, and `Commit` does not compare them again. A file edited during the approval wait is overwritten by `Commit`. The checkpoint, taken after the wait, holds that edited version, so `/undo` restores what `Commit` replaced. Nothing in m8-d6 fixes the overwrite: it is defect P1, fixed by a separate mission (above).

### 2.2 The touched set

For each change, in patch order: `Path`, then `OldPath` when set. Exact duplicates are dropped (`CheckDistinctPaths` already refuses a patch whose changes share a file, except one change naming a path twice). Each absolute path is turned into its workspace-relative slash form with `Workspace.Rel` and must be inside `CanonicalRoot`. At most 100 files (`maxCheckpointFiles`); more is a `Begin` error.

A rename is two entries (old path and new path). A create, a delete and a modify are one entry. No operation needs special handling: the model is "the state of each path before, and after".

### 2.3 The state of one file

`os.Lstat` of the path, then:

- Missing: `exists:false`. Nothing else is recorded.
- A regular file: `exists:true`, `mode` (the permission bits `info.Mode().Perm()`, written as a four-digit octal string such as `"0644"`), and a source for the content (2.4).
- Anything else (a directory, a symlink, a device, a pipe, a socket): `Begin` fails with `cannot checkpoint <path>: it is not a regular file`, and the patch is not applied. The path came from `Workspace.Resolve`, which has followed symlinks, so a symlink here means the file changed under Kirsch; a pipe must not be opened (the read uses `O_NONBLOCK` and checks the opened file, as `countFileLines` in `internal/app/patch_level.go` does).

The setuid, setgid and sticky bits are not recorded and not restored (U13).

### 2.4 Where the content comes from

Per existing file, in this order:

1. **git** (`src:"git"`, `blob:<id>`), when the workspace is a git tree, a commit was obtained (below), the commit's tree holds a blob at that path, and that blob is byte-for-byte the file on disk. The test is `git hash-object --no-filters -- <paths>` (the id git would give the raw bytes, nothing written) equal to the id `git ls-tree` shows for the path. Because the compare is against the raw bytes, a git clean/smudge filter or an end-of-line conversion makes the ids differ and the file falls to step 2: the restore can never write back a filtered version. No SHA-256 is recorded for a git file; the blob id is its checksum.
2. **copy** (`src:"copy"`, `sha256:<hex>`): the file is streamed into the session folder while it is hashed (2.6). Used for every existing file outside git, and for the files git does not hold.

**Getting the commit** (git workspaces only; `Workspace.IsGit`):

**What `git stash create` really does to the repository.** Upstream `builtin/stash.c`, `do_create_stash`, starts with `repo_refresh_and_write_index`: it takes `.git/index.lock` (not gently: a lock held by someone else makes the command fail) and writes the index back, and `--no-optional-locks` does not turn that off. Writing the index can run the `post-index-change` hook. It also writes a temporary `<index file>.stash.<pid>` (built as `repo_get_index_file()` plus `.stash.<pid>`, so it sits beside whichever index file is in use, and beside the private copy when `GIT_INDEX_FILE` is set) and loose objects. So run against the user's own index, the call is not "objects only": it locks the user's index, can rewrite its stat data, can fire a hook, and a SIGKILL (the cancel `RunGit` uses today, section 0) while it holds the lock would leave a stale `index.lock` that blocks the user's next git command. A user's own git command running at the same moment would also make it fail. These points are **documented** (git source), not run: the throwaway-repository rules of this step forbid putting a path under `.git` in a command, so a held lock could not be staged.

The design therefore does not run `stash create` on the user's index:

- **A private index, in a private folder per `Begin`.** `Begin` finds the index with `git rev-parse --path-format=absolute --git-path index` (read-only; correct for a linked work tree or a `GIT_DIR` layout; `--path-format` needs git 2.31, and on an older git, or if the answer comes back relative, the answer is joined with the workspace root, which is the working directory of the call and so what a relative answer is relative to; a result that is still not an absolute path skips git capture). It makes a **fresh folder for this `Begin`**, `os.MkdirTemp("<session folder>/<id>.checkpoints", "tmp-")` (`0700`, in the session folder, never under `.git`), copies the index file to `<that folder>/index` (`0600`), and runs `stash create` with `GIT_INDEX_FILE` set to the copy. Every lock, write and stat refresh then lands in that folder. The user's `.git/index` is only read (a plain file read, and git itself replaces the index by rename, so a copy is never half written). If the index file does not exist or cannot be read, git capture is skipped for this patch (copies are used). A very large index is a cost: the copy is a full file copy, so an index over 64 MiB (`maxIndexCopyBytes`) skips git capture for that patch and copies are used, rather than spending the 20 second budget on the copy.
- **Cleanup is by folder, never by file name.** Everything git writes with the private index lands in that one folder: `index`, the private index's own `index.lock`, `index.stash.<pid>` and its `.lock`, and the files of the `update-index` child that `stash create` spawns (it inherits `GIT_INDEX_FILE`). `Begin` removes the **whole folder** (`os.RemoveAll`) on every exit, and does not list what git left. A hard kill (always on Windows, where the cancel is `Kill`; on Unix after the `WaitDelay`) can leave the folder behind with a lock inside it, but the next `Begin` makes a **new** folder, so a leftover lock can never block a later `stash create`. Before it makes its own, each `Begin` sweeps every older `tmp-*` folder under `<id>.checkpoints/` (it holds the checkpointer's slot, so none of them is live; 2.7). Leftover `tmp-*` folders are **not** counted in the 256 MiB session total (2.6: the total sums the numbered copy folders only), and they hold no user content beyond an index copy. A session that is never continued keeps its last leftover until its checkpoint folder is removed (U17).
- **What was shown about the private index.** It is **observed** that `stash create` honours `GIT_INDEX_FILE` (a private index built with `read-tree HEAD` in a throwaway repository gave a commit id and a tree holding the work-tree blob); that a copy of the real index gives the same answer as the real index is **documented**, and the build proves it (`TestCheckpointStashCreateUsesPrivateIndex`).
- **One new runner.** `internal/tool/git.go` gets `RunGitWith(ctx, dir, opts GitOptions, args...)` where `GitOptions{IndexFile string; Stdout io.Writer}`. It builds the environment like `RunGit` (`gitEnv`, then adds `GIT_INDEX_FILE` only when `IndexFile` is set, validated as absolute) and replaces the cancel: `cmd.Cancel` sends `os.Interrupt` (SIGINT; on Windows, where that cannot be sent, `Kill`) and `cmd.WaitDelay` is 5 seconds before the kill. Git's lock-file handlers remove their `.lock` and temp files on SIGINT and SIGTERM, but `Process.Signal` reaches only the parent git, not a child it spawned, and a kill removes nothing. So the graceful cancel is a courtesy, not what keeps the repository safe: safety comes from the private folder of this section, which is removed whole. `RunGit` and its callers are unchanged; `RunGitTo` of 4.4 is `RunGitWith` with `Stdout` set, and all git calls of this deliverable use `RunGitWith` for the graceful cancel.
- **No hooks of the hooks folder, no signer, no monitor, no split index.** Every git call of this deliverable (`stash create`, `rev-parse`, `ls-tree`, `hash-object`, `cat-file`) gets the same flags, `git -C <root> --no-optional-locks -c core.fsmonitor=false -c core.hooksPath=<null device> -c commit.gpgsign=false -c user.name=Kirsch -c user.email=kirsch@localhost <subcommand>` (`gitArgs` in `internal/app/checkpoint.go`). Only `stash create` adds `-c core.splitIndex=false` and `-c hook.post-index-change.enabled=false`, and it alone runs with `GIT_INDEX_FILE` from above. All of it is inside the total 20 second budget of 2.1 (`checkpointGitTimeout`). The identity flags are kept because git versions that find no identity exit 128 (observed on the version used here); a recent git may not need them, and they cost nothing. `core.hooksPath` pointing at the null device means no `post-index-change` or other hook in the repository's hooks folder is found, in the parent git and in the `update-index` child (which inherits `-c` through `GIT_CONFIG_PARAMETERS`). Section 12 pins this with a test that installs hooks (`TestCheckpointRunsNoHooks`). **Hooks defined in config are not covered by `core.hooksPath`; one event is covered by its own switch.** git's current manual describes `hook.<name>.command`, `hook.<name>.event` and `hook.<name>.enabled`, and `hook.<event>.enabled`, which it calls a switch "to enable or disable all hooks for the `<event>` hook event, configured hooks and the traditional hook in the hooks directory alike"; it does not say `core.hooksPath` affects config hooks. The only event `stash create` can fire is `post-index-change` (it writes the private index), so that call also gets `-c hook.post-index-change.enabled=false`. Which git versions honour the key: those whose manual documents it, per git's current manual (read for this step, not run). The version that introduced it was **not determined**: the manual page does not say. The git the build ran on (2.48.0) lists no `hook.*` variable in `git help --config`, so there the key is unknown; an unknown `-c` key is ignored, which is **observed** (`TestCheckpointUnknownConfigKeyIsHarmless`, and every git-backed checkpoint test passes the key), and 2.48 has no config hooks to switch off. `TestCheckpointRunsNoConfigHooks` configures a `post-index-change` config hook and runs the checkpoint; on a git that runs config hooks it asserts the hook did not run (its control, the same call without the switch, must show the hook runs), and on 2.48 it skips with that reason, so **it has not run against a git with config hooks**. What stays outside the switch: a config hook for an event other than `post-index-change` that a git newer than the manual read here might fire in these calls, which is listed in the next bullet with clean filters as a run Kirsch cannot fully rule out. The claim is "no hook of the hooks folder", and "no config hook for `post-index-change`" where the git supports the switch; not "no hooks". `core.splitIndex=false` stops `stash create` from writing a shared-index file (see the next bullet). `--no-optional-locks` is kept as belt and braces only; nothing relies on it.
- **What it still writes**, and what that leaves behind. Inside `.git`: loose objects in `.git/objects` (written by temporary file and rename). That is all the design causes itself. Three more things can happen that Kirsch does not cause and cannot fully prevent, and the list says so instead of claiming none: (0) **Config-defined hooks** (`hook.<name>.command`, above) for an event other than `post-index-change`, or on a git that has config hooks but not the `hook.<event>.enabled` switch, run by whatever git version the user has that supports them, not tried here. (1) **Clean filters.** `stash create` runs the user's own clean filters while it hashes the working tree (the raw-bytes compare of 2.4 does not stop that). A filter such as git-lfs writes under `.git/lfs/`, and any filter can do anything its configuration lets it. That is the user's configured behaviour, run by git as it would for `git status`; nothing here changes it, and it is **documented**, not run. (2) **Split index.** The index copy is read with the shared index from `.git` when the user's index is a split index. With `core.splitIndex=false` the call writes the private index as a single file, so it writes no new `sharedindex.*` file and expires no old one; reading the shared index may still refresh its modification time (**documented**; harmless; `TestCheckpointWritesOnlyObjects` in section 12 checks the set of files under `.git`). A **sparse index** needs nothing: git reads it from the copy and expands it in memory (**documented**). The temporary `index.stash.<pid>` and every lock go into the private folder, not `.git`, and are removed with it. That placement is **documented** (git source), not proven: the build's tests show only that after `Begin` nothing is left under `.git` outside `objects/` and no private folder remains, which is what the design needs, not where git put the file in between. No ref and no stash entry (observed: stash list and `for-each-ref` unchanged; table below). The user's `.git/index` is not written, locked or refreshed. After a hard kill the only things left are loose objects in `.git/objects` (an unreferenced object blocks nothing; `git gc` removes it) and, in the session folder, a `tmp-*` folder that the next `Begin` sweeps. A lock file left inside that folder blocks nothing, because no later `Begin` uses it; with one fixed folder per session it would have blocked every later `stash create`, which is why the folder is new each time.
- **A user's concurrent git command** is not blocked by this call, and this call is not blocked by a held `.git/index.lock`, because it never touches that file.
- Output is an object id: the stash commit. Record `commit:<id>`, `base:"stash"`.
- Output is empty and the exit is 0: no tracked file differs from HEAD (a clean tree, or only untracked files; observed). The commit is HEAD: `git rev-parse --verify --quiet HEAD`. Record `commit:<id>`, `base:"head"`.
- Any other result (no commits yet, an unmerged index, git missing, the index file unreadable or over 64 MiB, a failure of the private folder or of git, a timeout): no commit. Every existing file is copied. This is not an error and shows nothing, with one exception: `Begin` keeps the reason (`gitNote`, for example `git capture failed: <git's first line>` or `git capture timed out`) and, if a copy limit then refuses the patch (2.6), the refusal names that reason, so a git problem is never reported as nothing but a size limit. A **timeout** also sets a per-session flag that skips git capture for the rest of the session, so a huge repository costs one wait, not one per patch.
- The object ids are validated as 40 or 64 lowercase hex digits (`^[0-9a-f]{40}$` or 64) before use.

Then one `git -C <root> --literal-pathspecs ls-tree -z <commit> -- <existing paths>` and one `git -C <root> hash-object --no-filters -- <existing paths>` (paths are relative to the workspace root, which is the working directory of the call, so a workspace that is a subdirectory of the repository works: observed). Neither writes anything.

**Files the patch creates, moves or deletes.** A file the patch creates did not exist: `exists:false`, no source needed. A file it deletes, or a rename's old path, existed and gets its source like any other file. A tracked file already deleted in the work tree is absent from the stash tree (observed), and it is absent on disk too, so it is `exists:false` and nothing has to be read back. The new path of a rename is a create, or, when it replaces a file, an existing file with its own source.

`commit` and `base` are in the event for a person: `git stash apply <commit>` or `git diff <commit>` recovers the whole pre-patch tree by hand even where `/undo` refuses. The stash commit is made from the private index, so its index parent reflects the user's staged state as copied at that moment; that is the same content `stash create` on the real index would have recorded. `/undo` itself reads the blobs, never the commit.

**Git behaviour, observed versus documented.** Observed means run in a throwaway repository (`git init` in a fresh temporary folder outside the kirsch checkout) during this step.

| Behaviour | Status |
| --- | --- |
| A repository with no commits: `stash create` exits 1, "You do not have the initial commit yet" | observed |
| Clean tree: empty output, exit 0 | observed |
| Only an untracked file: empty output, exit 0 (untracked alone makes no stash) | observed |
| Tracked file modified, another staged as new, another deleted in the work tree, one untracked, one ignored: prints an object id; the commit has two parents (HEAD and an index commit); its tree holds the working-tree blob of the modified file, the staged new file, and the unchanged files; it does not hold the file deleted in the work tree, the untracked file or the ignored file | observed |
| After that call, run on the repository's own index: `git stash list` empty, `git for-each-ref` shows only the branch, `git status --porcelain` and `git ls-files --stage` identical to before. This does not show the index file itself is unwritten: `ls-files --stage` cannot see stat data or a lock, which is why the design uses a private index (2.4) | observed |
| `stash create` honours `GIT_INDEX_FILE`: with a private index (built by `read-tree HEAD`) it prints a commit id whose tree holds the working-tree blob | observed |
| Run with the subdirectory as the working directory: the commit is a snapshot of the whole repository (root files present); `ls-tree` from the subdirectory shows paths relative to it and a relative pathspec matches | observed |
| No usable identity (empty `user.name` and `user.email`): exit 128, "Author identity unknown". With `-c user.name -c user.email` it works (the machine's global config also had an identity, so the passing runs show only that `-c` is accepted) | observed |
| Detached HEAD: `stash create` works | observed |
| Not a repository: exit 128, "not a git repository" | observed |
| `hash-object --no-filters <file>` equals the blob id in the stash tree for an unfiltered working-tree file; without `-w` it writes nothing (`cat-file -e` of that id then exits 1); several paths give one id per line in order | observed |
| `ls-tree -z <commit> -- <paths>` with `--literal-pathspecs` lists the tracked paths asked for and omits the untracked one | observed |
| `cat-file blob <a commit id>` fails (exit 128, "bad file"); `cat-file -e <absent id>` exits 1 with no message | observed |
| An index with unmerged paths makes `stash create` fail | documented |
| `stash create` takes the lock of the index file in use (`<index>.lock`) and writes that index (`do_create_stash` starts with `repo_refresh_and_write_index`); `--no-optional-locks` does not stop that; a held lock makes it fail | documented (git source) |
| Writing the index can run the `post-index-change` hook, in the parent and in the `update-index` child; `core.hooksPath` at a path with no hooks runs none, and the child inherits `-c` through `GIT_CONFIG_PARAMETERS` | documented; at build, observed for the hooks folder on git 2.48.0 by `TestCheckpointRunsNoHooks` (its control shows the probe hook fires without the override) |
| Hooks defined in config (`hook.<name>.command`): the current manual has `hook.<event>.enabled`, a switch for all hooks of one event, configured and traditional alike, and a per-name one; git 2.48.0 lists no `hook.*` variable, and an unknown `-c` key is ignored there | the switch is documented (current manual; version of introduction not determined); the harmlessness of the unknown key on 2.48.0 is observed (`TestCheckpointUnknownConfigKeyIsHarmless`); the switch at work is not run (`TestCheckpointRunsNoConfigHooks` skips on 2.48); other events are listed with clean filters as a run Kirsch cannot fully rule out |
| `stash create` writes a temporary `<index file>.stash.<pid>` (and its `.lock`) beside the index file in use, so beside the private copy when `GIT_INDEX_FILE` is set, plus loose objects; it does not sign | documented (git source: `cmd_stash` builds the name from `repo_get_index_file()`, which honours `GIT_INDEX_FILE`) |
| A split index reads the shared index from the git directory; writing a split index can create a `sharedindex.*` file and expire old ones; `core.splitIndex=false` writes a single-file index | documented |
| A sparse index is read from the copy and expanded in memory | documented |
| A clean filter configured by the user (for example git-lfs) runs while `stash create` hashes the working tree and may write under `.git` (`.git/lfs/`) | documented |
| On SIGINT or SIGTERM git removes its lock and temporary files, but only the parent git is signalled (`Process.Signal`), not a child such as `update-index`; on SIGKILL nothing is removed | documented |
| `git rev-parse --git-path index` names the index file in use, also for a linked work tree; `--path-format=absolute` (git 2.31 and later) makes the answer absolute, otherwise it is relative to the working directory | documented |
| A copy of `.git/index` used as `GIT_INDEX_FILE` gives the same stash as the original | documented; `TestCheckpointStashCreateUsesPrivateIndex` proves it at build |
| Unreferenced loose objects are kept until `gc.pruneExpire` (two weeks by default) and then removed by `git gc` or `git prune` | documented |
| SHA-256 repositories use 64-hex ids | documented |
| `ls-tree` pathspecs are not wildcards; `--literal-pathspecs` makes that explicit | documented |
| Run time on a very large repository | not measured; the 20 second timeout and the session flag cover it |

### 2.5 Keeping the object alive

`stash create` stores the commit nowhere: nothing refers to it. A blob that is also in HEAD's tree is as durable as HEAD. A blob that exists only in the stash tree (a tracked file with uncommitted changes) is an unreferenced loose object, so git may delete it once it is older than `gc.pruneExpire` and a `git gc` or `git prune` runs. A resumed session can be older than that.

Choice (U2): **no ref**. Kirsch does not write into `refs/` at all, so no branch list, `git log --all`, `git push --mirror` or tool that lists refs ever sees a Kirsch entry, and the user's reflog and stash list stay as they were. The cost is that an old checkpoint can lose its object. `/undo` detects it (`git cat-file -e <blob>` before anything changes) and refuses with the reason (section 6); the user keeps the event's `commit` only if git still has it. A Kirsch-owned ref (`refs/kirsch/checkpoints/<session-id>/<seq>`, set with `git update-ref`) would hold the objects for as long as it exists. It is the alternative if the operator prefers durability to a clean ref namespace; it would need a cleanup rule for old sessions, which does not exist today.

### 2.6 The copy store

- Location: `<session file without .jsonl>.checkpoints/<seq>/<n>`, next to the session file, where `<n>` is the file's 0-based index in the event's `files` list. The name is built only from integers (`session.CheckpointDir(sessionPath, seq)`); no path from an event is ever joined into it. The layout block of §7 gets the new folder at build.
- Permissions: folders `0700`, files `0600`, created with `O_EXCL`; the file is fsynced before the event is written, and then so are the three folder names on the way to it (the copy folder, `<id>.checkpoints`, the session folder), on every call. The event never claims a copy that is not on disk, or whose folder names are not durable.
- Limits, all failing `Begin` (so the patch is refused): 8 MiB per copied file (`maxCheckpointFileBytes`), 32 MiB copied per patch (`maxCheckpointCopyBytes`), 256 MiB of copies in one session folder (`maxSessionCopyBytes`, found by summing the numbered `<seq>` copy folders only; the `tmp-*` folders of 2.4 are not copies and are neither summed nor can they push the total over). When git capture was not used for this patch (`gitNote`, 2.4), a limit refusal adds it: `...; git capture was not used (<reason>)`, so that a git failure is never shown as only a size problem. Git-sourced files are not copied and have no size limit. The numbers are constants, not config (U4). The session-total refusal says how to recover: `patch not applied: could not save a checkpoint: this session's saved copies are over 256 MiB; start a new session with /new to continue`. The `<id>.checkpoints/` folder sits beside the session file, so m8-d10's session listing, which reads `*.jsonl` files, must skip folders and names that do not end in `.jsonl` (today nothing lists the folder, section 0).
- A copied file is content from the workspace stored in the user's data folder: for an untracked or ignored file that is not on the denylist it can hold a secret. The folder is `0700` like the session file. Nothing is encrypted, as nothing in the session folder is.
- Deleted: on a successful `/undo`, and when the patch failed with a clean rollback (2.7). Otherwise kept. There is no age-based cleanup of old sessions' copies (U17).

### 2.7 Sealing, and a patch that fails part way

`Begin` takes the checkpointer's lock and holds it until `Applied` or `Failed` returns, so two `apply_patch` calls (possible when a cancelled turn's tool goroutine is still running, section 0) take their checkpoints one at a time, and `/undo` cannot start in the middle (it takes the lock without waiting). The lock is a one-slot channel (`chan struct{}` of capacity 1), not a `sync.Mutex`, so that `Begin` can wait for it with `select` on the slot and `ctx.Done()`: a `Begin` whose turn is cancelled while it waits returns `KindCancelled` at once, instead of waiting out another patch's `Begin` (which can take about 25 seconds, 2.1). `Undo` takes the same slot with a non-blocking send (the equivalent of `TryLock`) and holds it from its plan check through `RecordUndo` (and the copy-folder removal), so no patch can begin its checkpoint, and no checkpoint can be sealed, between `Undo`'s check of the target and its write of the `undo` event. A failed non-blocking send is the refusal `a patch is being applied`. `UndoPlan` (read-only) takes it too, for the length of its read.

Order inside `Begin`: take the slot; sweep stale `tmp-*` folders (2.4); build the touched set; check the worst-case size of both events (3, Size); take the git commit (if any), from a private index in a fresh folder (2.4); decide each file's source; write the copies; write and flush the `before` event; return. Only then does `Invoke` call `Commit`. Every stage after the first checks `ctx.Err()`, and every exit removes the whole private folder and any copies already written.

After `Commit` returns:

- **Success.** `Applied` reads each touched path again (`Lstat`, mode, SHA-256 streamed), writes and flushes the `applied` event, releases the lock. If any path is no longer a regular file or a missing path, or if the write fails, it returns a note and the checkpoint stays unsealed. The size cap cannot be the reason: `Begin` already proved the worst-case `applied` line fits (3, Size). The note is `" (checkpoint not recorded: <reason>; /undo cannot restore this patch)"`. It is appended to the tool result, which the card and the session file show **when the turn was not cancelled**. After a cancelled turn the agent loop keeps `cancelledResult` and drops the real result (section 0), so the note would be lost; therefore the checkpointer also sends the same text, with the checkpoint number, through `App.SendNotice` (`internal/app/app.go`), which the user sees as a notice whatever happened to the tool result. A headless run gets whatever its frontend does with that notice message; the tool result still carries the note for the model.
- **Failure with a clean rollback** (`rename_failed`, `backup_failed`, or any `ApplyError` that is not `partial_rollback`): `Failed` removes the checkpoint's copies. The `before` event stays in the file with no `applied` event, and `/undo` treats it as abandoned (4.2).
- **Failure with `partial_rollback`** (or any error that is not an `ApplyError`): the tree may be half changed. Copies are kept. No `applied` event is written, so `/undo` refuses it (4.2). The tool result is extended with `the state before the patch is saved as checkpoint <seq>` and, in a git tree with a commit, ` (git: <commit>)`, so the user has a manual way back. As above, this text is lost on a cancelled turn, so the checkpointer also sends it through `App.SendNotice`, with the copy folder's location (the `<id>.checkpoints/<seq>` name, under the session folder) so a user without git can find the copies.

## 3. The events (for §7)

Both types are written by this deliverable, so §7 is amended in the build's commit. Amendment 94 is the rule that a session event lands, in §7, with the mission that first writes it (amendment 108 followed it for `model_changed`); it is not edited. The build adds a new amendment entry for these events, numbered at merge like the others (11.3). Fields use the file's existing style: snake_case, `v:1`, optional fields omitted when empty, the event version stays 1, and older readers ignore the new types (`Resume` ignores them: `default: continue`).

```json
{"v":1,"type":"checkpoint","seq":4,"phase":"before","commit":"<oid>","base":"stash","files":[
  {"path":"a.go","pre":{"exists":true,"mode":"0644","src":"git","blob":"<oid>"}},
  {"path":"b.go","pre":{"exists":true,"mode":"0755","src":"copy","sha256":"<hex>"}},
  {"path":"c.go","pre":{"exists":false}}]}
{"v":1,"type":"checkpoint","seq":4,"phase":"applied","files":[
  {"path":"a.go","post":{"exists":true,"mode":"0644","sha256":"<hex>"}},
  {"path":"b.go","post":{"exists":true,"mode":"0755","sha256":"<hex>"}},
  {"path":"c.go","post":{"exists":true,"mode":"0644","sha256":"<hex>"}}]}
{"v":1,"type":"undo","seq":4,"ok":true}
```

`checkpoint` fields:

| Field | Type | Meaning |
| --- | --- | --- |
| `seq` | int | Position of the checkpoint in this session file, from 1. Both phases carry it. |
| `phase` | string | `before` (written before the patch is committed) or `applied` (after it succeeded). |
| `commit` | string | `before` only. The stash commit, or HEAD. Omitted when git gave none. For a person; `/undo` does not read it. |
| `base` | string | `before` only. `stash` or `head`. Written exactly when `commit` is. |
| `files` | array | One entry per touched path, in the order of 2.2. The `applied` entries repeat the `before` paths in the same order. |
| `files[].path` | string | Workspace-relative, slash form, as `Workspace.Rel` gives it. |
| `files[].pre` | object | `before` only. `exists` (always written). When true: `mode`, `src` (`git` or `copy`), and `blob` (git) or `sha256` (copy). When false: nothing else. |
| `files[].post` | object | `applied` only. `exists` (always written). When true: `mode` and `sha256`. |

`undo` fields: `seq` (the checkpoint undone) and `ok` (always written). `ok:true` is written after every file has been restored. `ok:false` is written only when the restore failed and its own rollback did not finish (4.4); a refusal writes nothing, since nothing happened.

What is not in an event: file content, the diff, the patch description, a tool-call id, a timestamp. `/undo` needs a path, a mode, a way to read the old content back and a way to recognise the result. Paths are file names, not content; they reach the screen only through `tui.SanitizeSingleLine`.

**Size.** A line over 64 KiB breaks `Resume` for the whole session until the P2 fix lands (section 0), and the cap is kept after it as a sanity bound. So `before` and `applied` lines are capped at 48 KiB (`session.MaxCheckpointEventBytes`). `Begin` checks both lines before it does anything else, with `session.CheckpointLineBytes`, which counts the line the `Record` method would write: a **worst-case `before` line** (a 64-digit commit id, base `stash`, every file as existing, `mode` `"0777"`, a copy source with a 64-digit `sha256`, which is at least as long as any real `before` line for those paths) and a **worst-case `applied` line** (every file as existing, `mode` `"0777"`, a 64-digit `sha256`). Either over the cap makes `Begin` fail and the patch is refused. An `applied` event therefore cannot fail the cap after the `before` event passed. As built, the worst-case `applied` line is never longer than the worst-case `before` line for the same paths (`applied` carries no commit and no `src`), so the `before` check is the one that refuses; the `applied` check is kept as the explicit guarantee. (`TestCheckpointAppliedLineNeverExceedsCap`: for many path counts and lengths the worst-case `applied` line is not longer than the worst-case `before` line, `Begin` refuses exactly when the worst-case `before` line is over the cap, including a patch whose real `before` line fits, and a patch that fits is sealed.) The 100-file cap and the path length make this rare.

**Writing.** The three new `Store` methods return an error and flush, unlike the existing `Record*` methods, because the `before` event must be on disk before `Commit` and the caller must know when it is not:

```go
// internal/session/checkpoint.go (new)
func (s *Store) RecordCheckpointBefore(seq int, commit, base string, files []CheckpointFile) error
func (s *Store) RecordCheckpointApplied(seq int, files []CheckpointFile) error
func (s *Store) RecordUndo(seq int, ok bool) error
```

Each validates its input (2.x rules below), marshals, enforces the size cap, posts the line, and calls `Flush`. A closed store returns `ErrClosed`.

**Validation, used on write and on load** (`validateCheckpointFiles`): `path` is non-empty, relative, in slash form, and equals `path.Clean(path)` with no `..` element, no backslash and no control character (both legal in a Unix file name, but refused as a defence against planted events, so a patch to such a file is refused, with the `patch not applied: could not save a checkpoint:` prefix, which is 3b's job); paths are unique; count is 1 to 100; `mode` parses as octal and is at most `0777`; `src` is `git` or `copy`; `blob` is 40 or 64 lowercase hex digits and only with `src:"git"`; `sha256` is 64 lowercase hex digits and only with `src:"copy"` (pre) or on every existing file (post); an entry with `exists:false` carries no other field.

**Loading.** `session.LoadCheckpoints(path) ([]Checkpoint, error)` reads the file with the same torn-line rule as `LoadGrants` (a line that is not valid JSON ends the log), but **not its reader**: it reads each line with `bufio.Reader.ReadBytes('\n')`, as `repair.go` and `quota.go` do, so there is no line-length limit. `LoadGrants` uses a `bufio.Scanner` with no `Buffer` call and fails with `bufio.ErrTooLong` over 64 KiB (`grants.go`); a `tool.completed` line is not capped (section 0), so a scanner would make `/undo` refuse after the model had read one large file. Lines that are not `checkpoint` or `undo` events are skipped after a cheap type check, whatever their size. Test: `TestLoadCheckpointsLongLines` puts a `tool.completed` line of over 64 KiB (and one over 2 MiB) ahead of, between and after the checkpoint events, and the checkpoints load. For each seq it returns `Commit`, `Base`, `Files` (pre and post merged), `Sealed` (an `applied` event exists), `Undone` (an `undo` with `ok:true` exists) and `UndoFailed` (an `undo` with `ok:false`). Inconsistent records return an error wrapping `ErrMalformedSession`, and `/undo` then refuses: a `before` whose seq is not greater than every earlier one, an `applied` or `undo` for an unknown seq, a second `applied` for one seq, an `applied` whose paths differ from its `before`, an `undo` for an unsealed seq, an entry that fails validation. `Resume` is not changed and never sees these errors.

## 4. `/undo`

### 4.1 Where it runs

`/undo` is a TUI slash command. It takes no argument (`/undo x` shows the hint `/undo takes no arguments`). The flow follows `/compact` and `/new` (section 0):

1. `runSlash` arm `undo`: if a turn is running (`m.busy.Active`), notice `cannot undo while a turn is running`; if the model's `UndoPlan` function is nil, notice `undo not available`; otherwise set `busy` (verb `undoing`) and run `UndoPlan` inside a `tea.Cmd`. No file or git I/O happens on the Update goroutine.
2. `UndoPlanMsg` arrives. A refusal becomes a notice and clears `busy`. A plan becomes a notice listing the files and a confirm prompt (`ConfirmUndo`, with the seq as `Payload`; `ConfirmState.Payload` is a string, so the seq is written with `strconv.Itoa` and read back with `strconv.Atoi`, and a value that does not parse is refused as `undo cancelled`): `Undo the last patch (3 files)?`. The list shows at most 8 paths, then `and N more`.
3. `y`: run `Undo(seq)` in a `tea.Cmd`; `busy` stays on. `n` or Esc: clear `busy`, notice `undo cancelled`, nothing changed.
4. `UndoResultMsg` arrives: clear `busy`, show the outcome as a notice.

The confirm is the restrictive choice (U6): `/undo` overwrites files, so it asks, even though the check of 4.5 means the files hold exactly what Kirsch last wrote. The messages and the model field are new in `internal/tui`: `UndoPlanMsg{Seq int, Session string, Files []string, Refusal string}`, `UndoResultMsg{Restored int, Files []string, Refusal string, Note string}`, model fields `UndoPlan func() UndoPlanMsg` and `Undo func(seq int, session string) UndoResultMsg`, and `ConfirmUndo` in `modal.go` (its `ConfirmState` also carries `Session`). While the undo is in flight the model holds `undoPending` (set with `busy` from `/undo` to the result or a declined confirm): `/new` is refused, Esc does not clear `busy`, and the open confirm takes only `y`, `n` and Esc, so the session cannot change under the plan on screen (review 4b, W-6). `/undo` is added to the command list (`composer.go`) and to `helpLines`. `internal/tui` imports nothing new.

On the app side:

```go
// internal/app/checkpoint.go (new)
func (a *App) UndoPlan() UndoPlanInfo   // read-only
func (a *App) Undo(seq int, session string) UndoOutcome // re-checks everything, then restores
```

As built in 3b, these return app-local types (`UndoPlanInfo{Seq, Files, Refusal}` and `UndoOutcome{Restored, Files, Refusal, Note}`; 3c adds `Session`, the session id, to `UndoPlanInfo`), because the `internal/tui` messages are step 3c's; 3c wires them to `tui.UndoPlanMsg` and `tui.UndoResultMsg` in `cmd/kirsch/main.go`.

Both first refuse when the App is headless (`ErrHeadlessUndo`, belt and braces, 7), when `opMu.TryLock()` fails, when `turnsLive > 0` or a compaction runs, when `lockForcesAsk` reports another Kirsch or no lock (a second Kirsch could be patching the same tree, so undo, like auto-approval, needs to know this one holds the lock; U18), and when the checkpointer's slot is held (a patch is being applied). `Undo` holds `opMu` for its whole run, so `Submit` (which only `TryLock`s it) is refused meanwhile, and it holds the checkpointer's slot from the plan check through `RecordUndo` (2.7), so a patch cannot be checkpointed in between. `TestUndoHoldsCheckpointerLockThroughRecord` (A, `swapHook` calls `Begin` on another goroutine) shows the second `Begin` waits until `Undo` has written its event.

`Undo(seq, session)` builds the plan again from scratch. It never trusts the earlier `UndoPlan`. If the live session is not the one named by `session` (the id `UndoPlan` reported: a checkpoint number alone does not say which session it is from), it refuses first, writing nothing: `the session changed since the list was shown; run /undo again`. If the target is not `seq` any more, it refuses with `the last patch changed since the list was shown; run /undo again`. A session change holds `opMu`, as `Undo` does, so it cannot happen during the restore.

### 4.2 Which checkpoint

The store is flushed first (`Store.Flush`), then `LoadCheckpoints` reads the file: without the flush, the newest events are still in the writer's buffer (section 0).

The target is the **highest seq that is sealed and not undone**. A checkpoint with `UndoFailed` and no `ok:true` is still not undone. Other cases:

- No checkpoint at all, or all are undone: `nothing to undo: no patch has been applied in this session`, or `nothing to undo: every patch of this session has been undone`.- The highest seq is **unsealed** (a `before` with no `applied`): it is either abandoned (the patch failed with a clean rollback, or never reached `Commit`) or its result is unknown (the process ended after `Commit`, or `partial_rollback`). Each of its files is compared with its `pre` state (existence, mode, and the content: SHA-256 for a copied file, `git hash-object --no-filters` against the blob id for a git file). If every file equals `pre`, the checkpoint is abandoned and is skipped, and the search goes on to the next lower seq. Otherwise `/undo` refuses: `cannot undo: the last patch has no completion record, so Kirsch cannot tell what it left` (U15). The refusal is correct rather than helpful, on purpose: the pre-state comparison is cheap and the alternative is guessing.
- A file `pre` that cannot be compared (its source is missing) makes the unsealed case a refusal, not a skip.

The search never crosses a session: `/new` starts a new file with no checkpoints, and `/undo` there says nothing to undo.

### 4.3 What "restores" means

Only the files in the checkpoint's list (U7 explains why also for the check). Per file, from `pre` and `post`:

| pre | post | Action | What `/undo` does |
| --- | --- | --- | --- |
| exists | exists | `restore` | Replace the file with the pre content and set the pre mode. Covers a modify and a mode-only change. |
| exists | missing | `recreate` | Write the pre content at the path with the pre mode. Covers a delete, and the old path of a rename. |
| missing | exists | `delete` | Remove the file. Covers a create, and the new path of a rename. |
| missing | missing | none | Nothing; cannot normally occur. |

A rename that replaced an existing target has the target as `pre exists`, `post exists`: it is restored with the replaced content, and the old path is recreated. `/undo` never creates or removes a **directory** (U9): the patch did not (section 0), and if a parent directory is gone now, the plan refuses (4.5, check 8) rather than rebuild a tree. Directories are not part of the checkpoint.

Two entries that name the same file on a case-insensitive file system (a case-only rename; `os.SameFile` on the existing ones, `pathkey.Key` equality otherwise) make the plan refuse, since restoring both would write one file twice (U12).

### 4.4 The restore itself

Modelled on `patch.StageHandle.Commit` (`internal/patch/apply.go`: temp files and backups in the target's own directory, then rename, then roll back on failure):

1. **Check every source first**, before anything is written (check 9 of section 5): a git blob exists (`git cat-file -e <blob>`), a copy opens (`Lstat` first: a regular file, not a link) and its SHA-256 equals `pre.sha256`. Any failure here changes nothing.
2. **Stage.** For each `restore` and `recreate`, `os.CreateTemp(<dir of the target>, ".kirsch-undo-*")` and write the content into it: a git source is streamed from `git cat-file blob <blob>` straight into the temp file (the blob id is validated as hex), a copy is streamed from the copy file while it is hashed again and compared with `pre.sha256`. Then `chmod` to the pre mode and fsync. A failure removes the temps and changes nothing. Streaming keeps a large file out of memory; it needs `RunGitWith` with `GitOptions.Stdout` set (2.4) in `internal/tool/git.go`, built like `RunGit` (same literal binary, same `gitEnv`), with the graceful cancel.
3. **Swap.** First every `restore` and `recreate`, then every `delete`, in list order. `restore`: rename the current file to `.kirsch-undo-bak-*` in the same directory, rename the temp over the path. `recreate`: hard-link the temp to the path and remove the temp, so a file that appeared at the path since the check is never overwritten (on a file system without hard links: an existence check, then a rename). `delete`: rename the current file to a backup.
4. **Verify each backup** against `post.sha256` as soon as it is made. A backup is the exact file the swap replaced, so a mismatch means the file changed between the check and the swap: the swap is rolled back and the undo is refused with `<path> changed while it was being restored`. This is what closes the window between the check of section 5 and the swap.
5. **On an error during the swap or a failed verification**: undo the swaps already made, newest first, by renaming backups back and removing created files. If that finishes, remove the temps and report `cannot undo: <reason>; every file is as it was` and write nothing. If it does not finish, write `undo` with `ok:false` and report `undo failed part way; these files may be inconsistent: <list>`.
6. **On success**: remove the backups, `RecordUndo(seq, true)` (which flushes), remove the checkpoint's copy folder (the pre content is what the tree now holds), call `Workspace.RefreshMetaReadOnly` so the header's branch and dirty state update, and report the result. `RefreshMetaReadOnly` is a forced re-read of the branch and dirty state with its git calls run as `git -C <root> --no-optional-locks -c core.fsmonitor=false ...`, so the `git status` of the footer takes no index lock and writes no refreshed stat data back, and starts no monitor; the footer reads the same. A clean filter of the user's may still run while `status` hashes a file (section 8). The periodic read the header does on every render (`Branch`, `IsDirty`) is unchanged and may refresh and rewrite the user's index like any `git status`; that is existing Kirsch behaviour and not part of `/undo`. The plain forcing variant that could write the index was removed in 3c, so it cannot be called by mistake. `TestUndoLeavesGitAsBefore` runs this production path and requires the index file itself to be unchanged.

If `RecordUndo` fails after the files were restored, the user is told (`restored N files, but the undo could not be recorded`). The next `/undo` then finds the checkpoint "not undone" and refuses at the post-state check, since the files are at `pre`. That is loud, and not silent corruption.

### 4.5 Repeated `/undo`

Each `/undo` undoes one checkpoint, the highest one that is applied and not undone, so a second `/undo` undoes the patch before the last. Each runs the full check of section 5 against its own checkpoint. After `/undo` of patch N, a file that patches N-1 and N both touched holds N-1's result, which is what N-1's `post` says, so the check passes in order. There is no redo and no `/undo <n>` (U14): going back past a gap would restore over later patches' results, and the post-state check would refuse it anyway.

### 4.6 What is shown and recorded

Success notice: `undid the last patch: restored 3 files`, then the list as the plan showed it, then `the model has not been told`. The `undo` event is the record. The `tool.completed` line of the original patch is not edited.

### 4.7 The conversation is not changed

The model still believes its patch is in place, and its next `apply_patch` against the restored files may fail with `patch_conflict`. `/undo` writes no message into the conversation, and `Resume` is unchanged, so a resumed session shows the same conversation with or without an undo (U10). The notice tells the user. `touchedFiles` is not changed either: `/files` still lists an undone file, and m8-d9's `git_commit` (which stages "files touched by approved patches this session") would stage it (U11). The case m8-d9 must handle is a file the patch **created** and `/undo` then **deleted**: it is still in `touchedFiles` and is not on disk, so staging it fails or stages a deletion of nothing. m8-d9 compares `touchedFiles` with the tree and skips a path that is absent and not tracked.

## 5. "Refuses if the tree changed outside Kirsch"

The check runs in `UndoPlan` and again in `Undo`. It is done on the touched files only: the tree outside them is not read, since `/undo` does not write there (U7).

For each file of the target checkpoint, in order, stopping at the first refusal of each kind:

| # | Check | Refusal text (after `cannot undo: `) |
| --- | --- | --- |
| 1 | Not headless, not busy, this Kirsch holds the lock, no patch is mid-apply | `undo is not available in a headless run`; `a turn or another operation is running`; `another Kirsch is running in this workspace` (or the lock text `lockForcesAsk` gives); `a tool call or its hook is still running` (U20); `a patch is being applied` (checked first, so a patch mid-apply gets this text); `Kirsch is exiting` (U21, checked when the restore would begin) |
| 2 | The log loads (4.2) | `the checkpoint records in the session file are inconsistent` |
| 3 | The event passes `validateCheckpointFiles` | the same text as 2 |
| 4 | `Workspace.Resolve(path)` succeeds (denylist and containment re-applied to whatever is in the file) and `Workspace.Rel` of the result equals `path` | `<path> no longer resolves to the same place inside the workspace` |
| 5 | `os.Lstat` agrees with `post.exists`; an existing file is regular (not a link) | `<path> changed after the patch` |
| 6 | Permission bits equal `post.mode` | `<path> changed after the patch` |
| 7 | SHA-256 of the file equals `post.sha256` (streamed) | `<path> changed after the patch` |
| 8 | For `restore` and `recreate`, the target's directory exists (`Lstat`, a real directory) | `the folder of <path> is gone` |
| 9 | The sources are readable: git blob present (`git cat-file -e <blob>`), copy present and its SHA-256 equals `pre.sha256` | `git no longer holds the earlier version of <path>; nothing was changed`; `the saved copy of <path> is missing or damaged; nothing was changed` |
| 10 | No two entries are one file (4.3) | `the last patch renamed a file only by case, which /undo does not handle` |

A refusal for 5 to 7 names up to three paths and then `and N more`, followed by `/undo restores only a result that is unchanged since the patch. Nothing was changed.` Every refusal ends with `Nothing was changed.` (the refusal tests assert the tree and the session file are byte-equal before and after).

"Changed" is judged by content, mode and existence, never by modification time, so a `touch` is not a change and a re-save with the same bytes is not either. It cannot say who changed a file. A `run_command` that reformatted a patched file, a `patch_applied` hook (M8.5) that did the same, an editor and a `git checkout` all look alike, and all refuse. That is the intent: the tree the patch left is no longer the tree there.

What it does not catch: a change to a file the patch did not touch (not read, not written by `/undo`). A change made between this check and the swap is caught by the backup comparison of 4.4 step 4, and a file that appears at a path the patch deleted is never overwritten (4.4 step 3).

## 6. After resume

Nothing is kept in memory across processes. `ResumeLastSession` (`internal/app/app.go`) reopens the same session file, and `/undo` finds its checkpoints by `Flush` then `LoadCheckpoints` on `session.SessionPath(layout.Root, layout.Workspace, a.currentSessionID)` (4.2). The checkpointer's next seq for a session is the highest seq in the file plus one, loaded once per session id and cached (`seqFor`), so a resumed session numbers on from where it ended (`TestCheckpointSeqContinuesAfterResume`).

| What is missing | Result |
| --- | --- |
| The git blob (pruned, or the repository replaced) | refusal 9: `git no longer holds the earlier version of <path>; nothing was changed` |
| git itself (not installed, or the folder is not a repository now) | the same refusal, with `git is not available` as the reason |
| A copy file or the copy folder (deleted by hand, or a session folder moved) | refusal 9: `the saved copy of <path> is missing or damaged; nothing was changed` |
| The workspace folder moved | the session folder is keyed by the canonical workspace path, so the session is not found and there is nothing to undo |
| The tail of the log (a torn last line) | the repair on open truncates it (`repairSession`); an unsealed last checkpoint then follows 4.2 |

A checkpoint is never partly honoured: one unreadable source refuses the whole undo.

## 7. Headless and approvals

- `/undo` does not exist in `kirsch run`. The JSON frontend reads nothing (m8-d1), a headless run has no slash commands, and no `kirsch undo` subcommand is added (U14). `App.UndoPlan` and `App.Undo` on a headless App return a refusal (`ErrHeadlessUndo`, like `ErrHeadlessNewSession`), and a test pins it.
- A headless run still takes a checkpoint before each applied patch: it is the same `apply_patch` code path, and the done-when says "each applied patch". A refused patch caused by a checkpoint failure carries the fixed prefix `patch not applied: could not save a checkpoint:` (2.1), so a program reading `kirsch run` output can tell it from a patch conflict or a denial; the text is part of the `internal` result and is pinned by a test (`TestHeadlessCheckpointFailureHasDistinctMessage`). If the run writes a session file, the checkpoints are in it, and a later interactive `kirsch` resume of that session can `/undo` them (the same session-file rules apply). If the checkpoint cannot be saved, the headless patch is refused like an interactive one, and the model sees the `internal` result (U3). m8-d2 owns what a headless run does with a session file; this design follows whatever store the App has.
- Approvals: `/undo` is the user's own command, not a model tool, so `internal/policy` is not consulted, no `policy.Operation` is added, and the patch level and session grants do not apply. The `y` of 4.1 is the approval. A strict agent profile, the read-only latch of M8.5 (S8 in `milestone-8.5-hooks.md`, "the user's own actions, `/undo` and checkpoints among them, are not model tools and are not refused") and `--offline` do not stop it. The m85-d6 test list says the same (`read-only does not refuse the user's /undo`); the test lands with whichever of the two merges second.
- M8.5 hooks: `patch_applied` fires after `apply_patch` returns an OK result, so after `Applied` has sealed the checkpoint. Nothing fires for `/undo`, and M8.5 defines no hook for it. A hook that rewrites patched files makes `/undo` refuse (section 5).
- `--shadow` (m8-d4): a patch that is only proposed never reaches `Commit`, so it has no checkpoint. If m8-d4 wraps `Commit`, the `Begin` call stays immediately before the real `Commit` and not before the dry run.

## 8. Interaction with git

Kirsch runs these git commands in a git workspace, and no others, for m8-d6:

| Command | Writes | Why |
| --- | --- | --- |
| `git stash create` (flags and private index of 2.4) | loose objects in the object database. The temporary `index.stash.<pid>` and every lock go into the private `tmp-*` folder in the session folder, not `.git`. Not the user's `.git/index`: it is read (copied), never locked or written; the private copy takes the lock and the stat refresh. Possible, caused by the user's own configuration and not by Kirsch: a clean filter's own writes (git-lfs: `.git/lfs/`), and a refreshed modification time on a shared-index file (2.4) | The one O38 names. The only write Kirsch causes in `.git` is loose objects. |
| `git rev-parse --path-format=absolute --git-path index` | nothing | Where the index file is, so it can be copied. |
| `git rev-parse --verify --quiet HEAD` | nothing | The commit when the tree is clean. |
| `git ls-tree -z <commit> -- <paths>` | nothing | The blob id of each touched path. |
| `git hash-object --no-filters -- <paths>` | nothing (no `-w`) | Is the blob the raw file? |
| `git cat-file -e <blob>` | nothing | Is the object still there? (plan) |
| `git cat-file blob <blob>` | nothing | Read the old content. (restore) |

Never run: `git stash` in any form that stores (`stash push`, `stash store`, `stash save`, which would add to the user's stash list), `git add`, `git reset`, `git checkout`, `git restore`, `git update-ref`, `git gc`, `git prune`. The checkpoint touches the repository in these ways: loose objects, a read of `.git/index` (and of a shared-index file, when the index is a split one), and whatever the user's own clean filters write when git runs them (2.4). It never takes `.git/index.lock`, so it neither fails because the user's own git command holds it, nor makes that command fail, and a cancel, timeout or kill cannot leave a stale lock in the user's repository: git's locks and its `index.stash.<pid>` file are in the private `tmp-*` folder, not in `.git` (a killed git leaves at most an orphan object in `.git`, which blocks nothing). The earlier wording that the call "writes objects only" was wrong for a run against the real index and is withdrawn (2.4). `/undo` writes files with the file system, not with git, so it never touches the index, HEAD or a branch; its one git `status`, the footer refresh after a successful undo, runs with `--no-optional-locks` and `core.fsmonitor=false` (`RefreshMetaReadOnly`, 4.4) and so takes no index lock, writes no refreshed index back and starts no file system monitor. It does not stop `status` from hashing a file whose stat data changed, which runs the user's own clean filters; a filter such as git-lfs can write elsewhere under `.git` (`.git/lfs/`), as in 2.4, and that is the user's configuration and not Kirsch's write. After `/undo` of a patch to a tracked file the index is as the user left it, and `git status` shows the file as it showed before the patch (which, for a file that was clean, is clean: the milestone's acceptance step "apply a patch, `/undo`; file restored; `git status` clean").

Every call goes through `tool.RunGitWith` (2.4), which removes `GIT_DIR` and its relatives like `RunGit` and sets `GIT_INDEX_FILE` only for `stash create`, to the private copy; the arguments are literals plus validated ids plus paths after `--` under `--literal-pathspecs`; the working directory is the workspace root. `-c core.fsmonitor=false`, `-c core.splitIndex=false`, `-c core.hooksPath=<null device>`, `-c hook.post-index-change.enabled=false` and `--no-optional-locks` are added to `stash create` (the read-only calls get the same `-c` flags except `core.splitIndex` and the hook switch): this is not a new exposure (`git_status` and `git_diff` run git in the same directory with the repository's own config), only less of it.

## 9. Failure handling

| Situation | Result |
| --- | --- |
| git not installed, not a repository, no commits, unmerged index, the index file unreadable or over 64 MiB, the private folder not creatable, or `stash create` fails or times out | no commit; every existing touched file is copied; the patch goes on. A timeout also turns git capture off for the session. If a copy limit then refuses the patch, the refusal names the git reason (2.4, 2.6). |
| The user's `.git/index.lock` is held by another git command | no effect: the private index is used, the lock is never touched, the commit is taken as normal. |
| Esc during `Begin`'s git call | git is not signalled. The call in flight runs to its end (at most the rest of the 20 second total budget plus 5 seconds), `Begin` then sees `ctx.Err()`, removes its private folder and copies, and returns `KindCancelled`. The checkpointer's slot is held meanwhile: a second `apply_patch` waits (and gives up on its own cancel), `/undo` says `a patch is being applied`. |
| The 20 second total budget runs out during `Begin`'s git calls | git gets SIGINT, then SIGKILL after 5 seconds (the parent only: a child may stay running until it finishes). Whatever git left, locks and `index.stash.<pid>` included, is in the private folder, which `Begin` removes whole; if the remove fails (a child still holds a file, or Windows), the folder is swept by the next `Begin`. At worst an orphan object stays in `.git`. The user's `.git/index.lock` is never involved. Git capture falls back to copies and is off for the session. |
| A `tmp-*` folder from an earlier `Begin` is left behind (hard kill, a failed remove) | the next `Begin` sweeps it before it makes its own; it was never reused, so a lock inside it blocked nothing. It is not counted in the 256 MiB total. |
| Detached HEAD | works as normal (observed). |
| A touched file is not a regular file | `Begin` fails; patch refused. |
| A copy limit or the 100-file or 48 KiB cap is exceeded | `Begin` fails with the limit named; patch refused (U3, U4). |
| The session store is nil, closed, or its flush fails | `Begin` fails; patch refused. |
| The copy folder cannot be created or written (disk full, permissions) | `Begin` fails; copies already written for this attempt are removed; patch refused. |
| `ctx` done during `Begin` (noticed between stages, or while waiting for the slot) | private folder and copies removed; `KindCancelled`; patch not applied. |
| `Commit` fails, rollback clean | `Failed` removes the copies; the `before` event stays; abandoned (4.2). |
| `Commit` fails, `partial_rollback` | copies kept; the result names checkpoint and commit for a manual way back; `/undo` refuses it. |
| The process ends between `Commit` and the `applied` event | unsealed; `/undo` compares with `pre` and refuses (4.2). |
| `Applied` cannot write | note on the result and a notice (the result is lost on a cancelled turn); unsealed. |
| `/undo`: any check of section 5 fails | refusal; nothing changed; no event. |
| `/undo`: stage or swap fails | rolled back, `every file is as it was`; or `ok:false` and a list when the rollback fails. |
| `/undo`: `RecordUndo` fails after a restore | the user is told; the next `/undo` refuses (4.4). |
| A checkpoint record in the session file is malformed (a duplicate or out-of-order number, a bad event) | `Begin` cannot work out the next number and refuses, so `apply_patch` is off for the rest of that session, a resumed one included; `/undo` refuses too (section 5, checks 2 and 3). The refusal text says so and tells the user to start a new session with `/new`. The choice is the restrictive one: a malformed record may be a planted one, so the check is not relaxed to guess a number. Nothing is cached: each refused patch reads the session file again, which is a cost of the refusal path only. |
| A folder name cannot be made durable (the fsync of a copy folder, of `<id>.checkpoints` or of the session folder fails) | `SaveCheckpointCopy` returns an error and removes the copy, so `Begin` fails and the patch is refused; no `before` event names a copy whose folder names were not synced. Every call syncs all three names, not only those it created, so a folder an earlier failed call left behind is synced by the next one. `NewCheckpointTmpDir` syncs nothing: the tmp folder is scratch and no event names it. |

## 10. Security

- **Paths stay inside the workspace.** A checkpoint is built only from paths `Workspace.Resolve` already returned (denylist, containment, symlinks followed). On `/undo` every path in the session file is resolved again through `Workspace.Resolve`, whatever the file says, and must come out as the same relative path (check 4). A hand-edited or planted event naming `../x`, `.git/hooks/pre-commit`, `.env` or a path behind a new symlink is refused. The tests craft such events.
- **Symlinks.** A touched path that is a symlink or other non-regular file is refused at capture; at `/undo` a non-regular file at a path is "changed". Temps and backups are created in the target's own directory, as `Commit` does, and written by rename, so a write never follows a link at the final component.
- **No file content in events.** Only paths, modes, SHA-256 digests and git object ids. A test writes a sentinel string into a patched file and asserts it is in no line of the session file.
- **No path from an event reaches the file system as a copy name.** Copy names are `<seq>/<n>` built from integers; `blob` ids are validated as hex before any git call, so one cannot start with `-`.
- **Copy files are checked.** Each is opened with `Lstat` (regular, not a link) and its SHA-256 must equal the event's. A copy that was corrupted, replaced or edited is refused, never restored.
- **Git objects.** `git cat-file blob <id>` returns the object under that id. Kirsch does not hash it again; it trusts git with its own object database, as it does when reading a repository with `git_diff`. A damaged object that git cannot read is a refusal.
- **Copies on disk** hold workspace content outside the workspace, in a `0700` folder (2.6).
- **Untrusted text.** Paths shown in notices are the model's or the user's file names: they go through `SanitizeSingleLine` and are never passed to a shell. No git or shell command is built from a path except as a `--`-separated literal argument.
- **No new network, no new dependency.** Standard library only.

## 11. Build plan

Three steps, each a coding step with its own review. Order follows the milestone's build order: `internal/session` first.

### 11.1 Step 3a: `internal/session/checkpoint.go` and tests

New file `internal/session/checkpoint.go`; edit `event.go` (two type constants). No other package.

- Constants: `eventTypeCheckpoint = "checkpoint"`, `eventTypeUndo = "undo"`; the limits of 2.6 and 3 (`maxCheckpointFiles`, `maxCheckpointFileBytes`, `maxCheckpointCopyBytes`, `maxSessionCopyBytes`, `maxCheckpointEventBytes`) exported where `internal/app` needs them. `maxIndexCopyBytes` (64 MiB) and `checkpointGitTimeout` (20 s, total) belong to `internal/app`.
- Types: `FileState{Exists bool; Mode, Src, Blob, SHA256 string}` (JSON as 3), `CheckpointFile{Path string; Pre, Post *FileState}`, `Checkpoint{Seq int; Commit, Base string; Files []CheckpointFile; Sealed, Undone, UndoFailed bool}`.
- `(*Store) RecordCheckpointBefore`, `RecordCheckpointApplied`, `RecordUndo` (3).
- `validateCheckpointFiles`, `LoadCheckpoints(path)`.
- `CheckpointDir(sessionPath string, seq int) string`; copy helpers: `SaveCheckpointCopy(dir string, idx int, r io.Reader, limit int64) (sha256 string, n int64, err error)` (creates folders `0700`, file `O_EXCL` `0600`, fsyncs the file and then the copy folder, `<id>.checkpoints` and the session folder on every call, removes a partial file on error), `OpenCheckpointCopy(dir string, idx int) (*os.File, error)` (`Lstat`: regular), `RemoveCheckpointCopies(sessionPath string, seq int) error`, `CheckpointCopyBytes(sessionPath string) (int64, error)` (sums the numbered `<seq>` folders only, never `tmp-*`), `NewCheckpointTmpDir(sessionPath string) (string, error)` (`os.MkdirTemp` of a `tmp-*` folder, `0700`) and `SweepCheckpointTmp(sessionPath string) error` (removes every `tmp-*` folder; the caller holds the checkpointer's slot). Tests add `TestCheckpointCopyBytesIgnoresTmpFolders`, `TestNewCheckpointTmpDirIsFreshAndPrivate` and `TestSweepCheckpointTmp` (a folder holding a stale `index.lock` is removed; numbered copy folders are kept).
- `Resume`, `HoldsOnlyChoices` and every existing reader unchanged. `internal/arch` unchanged: the package imports only the standard library and `internal/agent`.

Tests (`checkpoint_test.go`, temporary folders only, no git): `TestRecordCheckpointBeforeIsDurable`, `TestCheckpointEventsHaveNoContent`, `TestCheckpointEventLineCapped`, `TestCheckpointValidation` (a table of each rule of 3), `TestLoadCheckpointsStack` (before, applied, undo, undo `ok:false`), `TestLoadCheckpointsMalformed` (each inconsistency of 3), `TestLoadCheckpointsTornLine`, `TestLoadCheckpointsLongLines` (a `tool.completed` line over 64 KiB, and one over 2 MiB, ahead of, between and after the checkpoint events), `TestResumeIgnoresCheckpointEvents`, `TestHoldsOnlyChoicesFalseWithCheckpoint`, `TestSaveCheckpointCopyLimitsAndModes`, `TestOpenCheckpointCopyRefusesSymlink`, `TestCheckpointDirNameFromIntegers`, `TestRemoveCheckpointCopies`.

### 11.2 Step 3b: the engine and `apply_patch`

Files: `internal/tool/apply_patch.go` (the interfaces and `Invoke` of 2.1), `internal/tool/git.go` (the new `RunGitWith` of 2.4, which also serves the streaming read of 4.4), new `internal/app/checkpoint.go`, `internal/app/app.go` (`New` sets the field; no other change), new test files. No `internal/tui` change in this step.

`internal/app/checkpoint.go`:

- `type checkpointer struct{ app *App; slot chan struct{} /* capacity 1; 2.7 */; seqs map[string]int; gitOff atomic.Bool }` implementing `tool.Checkpointer`; `type patchCheckpoint` implementing `tool.PatchCheckpoint`.
- `Begin` (2.7 order): `touchedSet`, `gitCommit` (2.4), `statFile`, `gitBlobs` (`ls-tree` and `hash-object`), `saveCopies`, `RecordCheckpointBefore`. `Applied`: `postStates`, `RecordCheckpointApplied`. `Failed`: classify, remove copies.
- The undo core, shared by `UndoPlan` and `Undo`: `buildUndoPlan(ctx) (undoPlan, refusal)` (4.2, 4.3, section 5), `restorePlan(ctx, plan)` (4.4), with a nil-in-production test seam `swapHook func(i int) error`.
- `ErrHeadlessUndo`.
- A small `runGitStdout(ctx, dir, args...)` over `tool.RunGitWith`. `Begin`'s git calls run on `context.WithoutCancel` of the turn's context with one total 20 second budget for all of them (2.1); `Undo`'s read-only calls take the budget from the caller's context. A `gitRunner` field (nil in production) is the test seam for the timeout and cancel tests.
- The private index of 2.4: `privateIndex(ctx) (path string, cleanup func(), err error)`, which asks `git rev-parse --path-format=absolute --git-path index`, makes a fresh `tmp-*` folder with `session.NewCheckpointTmpDir`, copies the file into it as `index`, and returns a cleanup that removes the whole folder (`os.RemoveAll`). `Begin` calls `session.SweepCheckpointTmp` first, and keeps `gitNote` for the limit refusals (2.4, 2.6).
- A `notify func(string)` on the checkpointer, set to `App.SendNotice` in `New`, for the notes of 2.7.

Test helpers: `newTempRepo(t)` (a `t.TempDir()`, `git init`, `GIT_CONFIG_GLOBAL` and `GIT_CONFIG_SYSTEM` set to the null device and `HOME` to another temp folder, identity through `-c`) and a guard that refuses to run any git command when its directory is not under `os.TempDir()` or is inside the module root, so a test can never run `git stash create` in the kirsch checkout (`TestHelperRefusesNonTempDirectory`). Tests skip when `git` is not installed. Every test that runs git uses a repository made by that helper.

Tests: section 12, the rows marked 3b.

### 11.3 Step 3c: `/undo` in the TUI, wiring, plan text

Files: `internal/tui/update.go`, `modal.go`, `messages.go`, `model.go`, `composer.go` (command list), the help lines, `cmd/kirsch/main.go` (wire `m.UndoPlan` and `m.Undo`), golden files the help overlay changes, `plan/spec/kirsch-plan.md` (§7, section 3 text and the storage block, the slash command list near line 94 and the second list near line 534, and the amendment entry; the number is the next free one after PR #46's, taken at merge), `plan/spec/ui-spec-v0.1.md` (the slash command table, around lines 903-921: a new `/undo` row, "restores the files the last applied patch changed, after a check that they are unchanged since and a `y`; refused while a turn runs", and the help overlay text), `plan/milestones/milestone-8.md` only if a row text changes (it does not). `doc/` pages belong to m8-d11 (`doc/sessions.md`, `doc/usage.md`); not touched here, with one exception: the `/undo` row of the Slash commands table in `doc/usage.md`, which is in scope of 3c because `TestSlashCoverage_UsagePageDocumentsEveryCommand` requires every command in `SlashCommands` to be documented there. The rest of `doc/usage.md`, its prose, and `doc/sessions.md` stay with m8-d11. `plan/PROGRESS.md` is updated by the tracker step after merge, not by this deliverable's branch.

**A built-in `/undo` hides a custom command named `undo`.** The ui-spec says a custom Markdown command is reached only by a name that is not a built-in (`ui-spec-v0.1.md`, the `/name args` row, around line 921). Once `/undo` is built in, a user's `undo.md` in a commands folder stops being reachable. The build records that in the new ui-spec row and in `doc/` (m8-d11), and the existing loader already warns for it: `internal/command/command.go` takes the built-in names it is given (the list in `composer.go`, where `/undo` is added) and skips a file whose name is one, with a warning naming `built-in /<name>`. No new mechanism is added; the build adds `undo` to the list and a test that a custom `undo.md` is skipped with that warning.

Tests: section 12, the rows marked 3c, plus the golden and `npm run screens` runs, and `TestCustomCommandNamedUndoIsShadowed` (U).

## 12. Test plan

All git tests use temporary repositories (the helper of 3b). Each test is named; "S" is the session package, "T" the tool package, "A" the app package, "U" the TUI.

| Done-when clause | Test | What it proves | Step |
| --- | --- | --- | --- |
| **A checkpoint is recorded before each applied patch** | `TestCheckpointBeforeCommitSeesPreState` (T, fake checkpointer) | `Begin` runs after approval and while the files still hold the old content; `Applied` runs while they hold the new | 3b |
| | `TestCheckpointNotTakenWhenNotCommitted` (T) | denied, cancelled, parse failure, resolve failure and stage failure each leave `Begin` uncalled | 3b |
| | `TestCheckpointFailureRefusesPatch` (T) | `Begin` error: nothing written, `internal` result, handle discarded | 3b |
| | `TestCheckpointReleasedOnEveryExit` (T) | exactly one of `Applied` or `Failed` per `Begin`, also on a panic and a commit error | 3b |
| | `TestApplyPatchIsWiredWithCheckpointer` (A) | the registry's `apply_patch` has a checkpointer | 3b |
| | `TestCheckpointEventOnDiskBeforeCommit` (A, real store) | after `Begin` the session file already holds the `before` line and the tree is unchanged | 3b |
| | `TestCheckpointGitCleanTree`, `...GitDirtyTrackedFile`, `...GitStagedNewFile`, `...GitUntrackedFileIsCopied`, `...GitIgnoredFileIsCopied`, `...GitFilteredFileIsCopied` (A) | `base` and `src` per case of 2.4; no content in the event | 3b |
| | `TestCheckpointPatchCreatesMovesDeletes` (A, git and copy) | the touched set and the states for create, delete, rename, rename over an existing file, mode change | 3b |
| | `TestCheckpointNonGitTreeUsesCopies` (A) | no git call is made; copies exist with `0600` and the right hash | 3b |
| | `TestCheckpointGitFailureFallsBackToCopies` (A) | no commits yet, a failing git, and an unmerged index each fall back and the patch applies | 3b |
| | `TestCheckpointGitTimeoutDisablesGitForSession` (A, fake runner) | one timeout, then no more `stash create` calls | 3b |
| | `TestCheckpointDoesNotTouchGitState` (A) | `HEAD`, `for-each-ref`, `stash list` and the staged side (`diff --cached --raw`) identical before `Begin` and after `Applied`; and, because those cannot see the index file, every file under `.git` outside `objects/` has the same content and modification time, and none is created or removed (so no `*.lock` or `index.stash.*` is left). `status` is not compared: the patch itself changes the tree. Where `index.stash.<pid>` lands in between is not observed (2.4 says documented); the test shows only that nothing is left under `.git` | 3b |
| | `TestCheckpointWritesOnlyObjects` (A; one repository with the default config, one with `core.splitIndex=true` and a shared index, and a control) | every file and folder under `.git` outside `objects/` has the same content digest before and after, none is created or removed, and the modification time of each is unchanged except that of a `sharedindex.*` file, which git may refresh when it only reads a split index. The control creates a stray file and changes `HEAD` and shows the detector reports both. No private folder is left. A git-lfs or other filter is not installed in the test and is covered by the documented note of 2.4 | 3b |
| | `TestCheckpointRunsNoHooks` (A, not on Windows; skipped when `git` is missing) | a temp repository whose `.git/hooks` holds executable scripts for `post-index-change`, `reference-transaction`, `pre-commit`, `post-commit`, `post-checkout`, `pre-auto-gc` and `fsmonitor-watchman`, each writing a marker file in a separate temp folder. `Begin` and `Applied` run on a dirty tree: no marker exists. The control runs after that, on a private copy of the index, with the same flags except `core.hooksPath` (the identity flags are kept) and with no `core.hooksPath` in the repository's config, so nothing shadows the scripts: its marker for at least one hook must appear, or the test skips with a message, so a silent hook cannot make it pass. The case of a repository config that sets `core.hooksPath` is not run (the `-c` value wins by git's precedence; documented). The control's `stash create` goes through the guarded runner like every other call of the tests. The config-hook case is `TestCheckpointRunsNoConfigHooks`: it runs where the installed git runs config hooks and skips, with the reason, on one that does not (2.48; 2.4), and `TestCheckpointUnknownConfigKeyIsHarmless` shows an unknown `-c` key is ignored | 3b |
| | `TestCheckpointStashCreateUsesPrivateIndex` (A) | the user's `.git/index` is not opened for writing; the stash commit built from the private copy has the same tree as one built on the real index (staged, modified, deleted, untracked cases) | 3b |
| | `TestCheckpointIgnoresHeldIndexLock` (A) | a `.git/index.lock` created by the test beforehand: `Begin` still returns a stash-based checkpoint (`base` `stash`, git-sourced blobs) and the lock file is still there, unchanged | 3b |
| | `TestCheckpointEscDuringGitIsNotSignalled` (A, through the `gitRunner` seam: at `stash create` it cancels the turn's context, waits, and records the error of the context it was given) | the context git runs on is not cancelled by Esc (git is never sent a signal), the real `stash create` then runs to its end, `Begin` returns `context.Canceled`, and the private `tmp-*` folder and any copies are gone and the slot is free. (The seam shows the context, not a signal received by a process; the signal path itself is `TestRunGitWithCancelsGracefully`.) The wait of a second `Begin` and the `a patch is being applied` answer are covered by `TestUndoHoldsCheckpointerLockThroughRecord` and `TestUndoRefusesWhileAPatchIsOpen` | 3b |
| | `TestCheckpointGitTimeoutLeavesNoPrivateFolder` (A, a `gitRunner` that waits for its context at `stash create`; `gitTimeout` shortened) | the total budget runs out: `Begin` falls back to copies, git capture is off for the session, and the private folder is gone | 3b |
| | `TestCheckpointHardKillLeftoverDoesNotBlockNextBegin` (A) | a hard kill cannot be made from inside a test, and a `Begin` in the same process removes its own folder on return, so the leftover is made by hand: a `tmp-*` folder holding `index`, `index.lock` and `index.stash.<pid>`, one aged past `CheckpointTmpSweepAge` and one young. The next `Begin`, on a **fresh checkpointer** (as after a restart, not the one that made it), succeeds with a git-sourced checkpoint, sweeps the aged folder and leaves the young one. No limit refusal appears | 3b |
| | `TestCheckpointGitFailureNamedInLimitRefusal` (A, a failing fake `git`, then a file over 8 MiB) | the refusal names the file-size limit and `git capture was not used (<reason>)` | 3b |
| | `TestCheckpointSweepKeepsCopyFolders` (A) | the sweep at `Begin` removes `tmp-*` folders only; numbered copy folders of earlier checkpoints stay | 3b |
| | `TestRunGitWithCancelsGracefully` (T, not on Windows) | the cancel sends SIGINT first (a stub `git` that traps it and exits 0 is not killed), and only after `WaitDelay` is killed | 3b |
| | `TestCheckpointAppliedLineNeverExceedsCap` (A) | the worst-case `applied` line is never longer than the worst-case `before` line for the same paths (so a patch whose `before` line fits and whose `applied` line does not cannot exist); `Begin` refuses exactly when the worst-case `before` line is over the cap, also when the real `before` line fits; a patch that fits seals | 3b |
| | `TestCheckpointPathValidationRefusalHasThePrefix` (A) | a file name with a backslash or a control character is refused with the fixed prefix `patch not applied: could not save a checkpoint:`, the file is untouched and the next patch is not stuck | 3b |
| | `TestCheckpointIndexPathForms` (A, `gitRunner` seam) | the single absolute line is used; an echoed `--path-format=absolute` line, a relative answer and an unknown option each fall back to `--git-path index`, and a relative answer is joined with the root; a timeout is not retried | 3b |
| | `TestCheckpointNoteReachesUserOnCancelledTurn` (A) | an unsealed checkpoint (`Applied` write failure) and a `partial_rollback`, each with the turn cancelled, reach the user through `SendNotice` | 3b |
| | `TestUndoHoldsCheckpointerLockThroughRecord` (A) | see 4.1 | 3b |
| | `TestHeadlessCheckpointFailureHasDistinctMessage` (A) | a checkpoint failure in a headless run carries the fixed prefix of 2.1 | 3b |
| | `TestCheckpointLimits` (A) | file count, per-file, per-patch, per-session and event-size limits refuse the patch and leave no copies | 3b |
| | `TestCheckpointRefusesNonRegularFile` (A) | a FIFO and a directory at a touched path; the FIFO is not opened | 3b |
| | `TestCheckpointCommitFailureCleanup` (A) | clean rollback removes copies; `partial_rollback` keeps them and names the checkpoint | 3b |
| | `TestAppliedFailureAddsNoteToResult` (A) | unsealed note on the result | 3b |
| | `TestCheckpointCancelledTurnStillSeals` (A) | cancel the turn after `Commit`: the `applied` event is still written | 3b |
| | `TestCheckpointSeqContinuesAfterResume` (A) | numbering resumes | 3b |
| **`/undo` restores the last one and records `undo`** | `TestUndoRestores` (A, a table: modify, create, delete, rename, rename over existing, mode change; each in a git tree and a copy tree) | bytes and mode are those before the patch; the `undo` line has `ok:true` and the seq | 3b |
| | `TestUndoRestoresOnlyPatchFiles` (A) | other dirty, staged and untracked files are untouched | 3b |
| | `TestUndoLeavesGitAsBefore` (A) | dirty, partly staged repo, patch, `/undo` on the production path (the footer refresh runs): the tree is as before, no ref, stash or HEAD change, and every file under `.git` outside `objects/`, the index file included, has the same content and modification time | 3b |
| | `TestUndoFooterStillRefreshes` (A) | the read-only footer refresh still reads the tree dirty after the patch and clean after `/undo` | 3b |
| | `TestMalformedCheckpointRecordRefusesPatchWithAdvice` (A) | a duplicate `before` record: every `apply_patch` of the session, resumed or not, is refused with advice to start `/new`, on each call, and the file is unchanged | 3b |
| | `TestNewCheckpointerRefusesGitOutsideTemp` (A) | a checkpointer built by `New` in a test, with no seam, refuses (panics) to run git in the module root, a folder inside it or a folder outside the temp folder: `TestMain` sets `defaultGitRunner` to the guarded runner for the whole `internal/app` test package. The guard checks the directory only: a repository made by `newGitRepo` (older app tests) still sees the machine's git config, which only `newTempRepo` hides | 3b |
| | `TestUndoStack` (A) | two patches over one file: `/undo` twice walks back; a third says nothing to undo | 3b |
| | `TestUndoSkipsAbandonedCheckpoint` (A) | a failed patch's unsealed checkpoint is skipped | 3b |
| | `TestUndoUnsealedLastRefuses` (A) | unsealed and the tree differs from `pre`: refusal, `no completion record` | 3b |
| | `TestUndoNothingToUndo` (A) | both texts of 4.2; no event | 3b |
| | `TestUndoSwapFailureRollsBack` (A, `swapHook`) | a failure at each position leaves every file as it was and writes no `ok:true`; a failing rollback writes `ok:false` and lists files | 3b |
| | `TestUndoRefusesEditBetweenCheckAndSwap` (A, `swapHook` edits a file) | the backup comparison of 4.4 step 4 rolls back and refuses | 3b |
| | `TestUndoRecreateDoesNotOverwriteNewFile` (A, `swapHook` creates the deleted path) | the hard-link step leaves the new file alone and refuses | 3b |
| | `TestRunGitWithStreamsAndScrubsEnv` (T) | `RunGitWith` writes stdout to the writer, drops `GIT_DIR` and its relatives like `RunGit`, and passes `GIT_INDEX_FILE` only when `IndexFile` is set | 3b |
| | `TestUndoRemovesCopiesOnSuccess` (A) | copy folder gone after success, kept after a refusal | 3b |
| | `TestUndoCommandConfirmFlow` (U) | `/undo` runs the plan in a Cmd, shows the list, asks, `y` runs `Undo(seq)`, `n` and Esc change nothing | 3c |
| | `TestUndoBusyRefused`, `TestUndoNotAvailable`, `TestUndoTakesNoArguments` (U) | the notices of 4.1; no I/O on the Update goroutine | 3c |
| | `TestUndoInCommandListAndHelp` (U), goldens | `/undo` appears in completion and in the help overlay | 3c |
| | `TestUndoWiredInMain` (cmd/kirsch) | the model's `UndoPlan` and `Undo` are set | 3c |
| | `TestUndoRefusesWhenSessionChangedAfterPlan` (A) | a `/new` between the plan and the confirm, and the new session's checkpoint has the same number: `Undo(seq, session)` of the old plan refuses, and no file, session file or copy folder changes (W-6) | 3c |
| | `TestUndoOpenConfirmBlocksNewSession`, `TestUndoPendingRefusesNewSession`, `TestUndoEscDuringUndoKeepsBusy` (U) | an open confirm takes no `/new`; `/new` is refused while an undo is in flight; Esc does not clear `busy` (W-6) | 3c |
| | `TestCustomCommandNamedUndoIsShadowed` (U) | a custom `undo.md` is skipped with the built-in warning | 3c |
| **Works after resume** | `TestUndoAfterResume` (A, git and copy) | App 1 applies a patch and closes; App 2 resumes the same session and `/undo` restores | 3b |
| | `TestUndoAfterResumeTwoPatches` (A) | seqs and order hold across the resume | 3b |
| | `TestUndoAfterResumeGitObjectPruned` (A) | blob gone (`git prune --expire=now` in the temp repo): refusal 9, nothing changed | 3b |
| | `TestUndoAfterResumeCopyMissing`, `...CopyCorrupted` (A) | refusal 9 for a deleted and for an edited copy | 3b |
| | `TestUndoAfterNewSessionHasNothing` (A) | `/new` then `/undo`: nothing to undo | 3b |
| **Refuses if the tree changed outside Kirsch** | `TestUndoRefusesEditedFile`, `...DeletedFile`, `...ModeChanged`, `...ReplacedBySymlink`, `...CreatedFileEdited`, `...RenamedTargetEdited` (A) | each check 5, 6, 7 of section 5; text names the path | 3b |
| | `TestUndoIgnoresTouchOnly` (A) | a changed mtime with the same bytes is not a change | 3b |
| | `TestUndoRefusesWhenParentMissing`, `...ParentBecameSymlink` (A) | checks 4 and 8 | 3b |
| | `TestUndoRefusesWhenAnotherKirschRuns`, `...WithoutLock` (A) | check 1 | 3b |
| | `TestUndoRefusesPlantedEvents` (A) | events naming `../x`, an absolute path, `.git/hooks/pre-commit`, `.env`, a bad blob id (`--flag`), a bad `mode` and a duplicate path are refused | 3b |
| | `TestUndoRefusesCaseOnlyRename` (A) | check 10 | 3b |
| | `TestUndoRefusalChangesNothing` (A, a table over every refusal) | tree and session file byte-equal before and after; no `undo` line | 3b |
| | `TestUndoHeadlessRefused`, `TestHeadlessPatchStillCheckpointed` (A) | section 7 | 3b |

Run with `-race`. The existing suite and every golden outside the help overlay stay unchanged.

## 13. What m8-d6 does not do

- No git ref, and no write, lock or stat refresh of the user's `.git/index` by a checkpoint or by `/undo` (the footer refresh after an undo is read-only, 4.4), no change to HEAD, branches or the stash list (8). The header's own periodic `git status` is not part of m8-d6 and may refresh the index as it always has. The one thing it causes to be written into `.git` is loose objects. What the user's own clean filters write (git-lfs under `.git/lfs/`) is out of its control and listed in 2.4 and 8.
- No fix for P1 (a patch overwriting a file edited during the approval wait) or P2 (`Resume` failing on a session line over 64 KiB): a separate mission fixes both. m8-d6 relies on the P2 fix for "works after resume".
- No redo, no `/undo <n>`, no `kirsch undo`, no undo in `kirsch run` (4.5, 7).
- No restore of directories, setuid/setgid/sticky bits, or file times.
- No change to the conversation, `touchedFiles`, the policy, the patch levels, `Resume`, `Stage` or `Commit`.
- No fix for the `Stage` read before approval (2.1, observation).
- No clean-up of old sessions' copy folders (U17).
- No `doc/` page (m8-d11) and no `plan/PROGRESS.md` edit. The one exception is the single `/undo` row in the Slash commands table of `doc/usage.md`, added in 3c because the slash-coverage test requires it; the full prose and `doc/sessions.md` stay with m8-d11.

Merge notes: PR #46 (m85-d3) also adds events to `internal/session/event.go` and to §7; the two edits are adjacent and may need a rebase. Plan amendment numbers are taken at merge. m8-d4 (shadow mode) and m8-d9 (`git_commit`) read `ApplyPatch.Invoke` and `touchedFiles`: see 7 and U11.

## 14. Open questions

Each takes the more restrictive choice. The operator may overturn any of them. U7 is the one place where the restrictive reading was set aside, and it says why. On 2026-12-29 the operator accepted U7 and U2 as written; the rest are as before.

| # | Question | Choice taken | The alternative |
| --- | --- | --- | --- |
| U1 | Use `git stash create` (O38) when only the touched files matter? | Yes: the operator's O38 stands, run on a private copy of the index so it never locks or writes the user's (2.4). It also leaves the user a whole-tree commit for manual recovery. | `git hash-object -w` on just the touched, modified files: cheaper, no identity or index dependence. Needs an operator decision to replace O38. |
| U2 | Keep the stash objects alive with a Kirsch-owned ref? | **Operator-accepted, 2026-12-29.** No ref: Kirsch writes nothing under `refs/`. An old checkpoint can lose its object after `git gc` and `/undo` then refuses and says so. | `refs/kirsch/checkpoints/<session-id>/<seq>` via `git update-ref`, with a cleanup rule for old sessions. |
| U3 | A patch whose checkpoint cannot be saved (headless too)? | Refuse the patch. | Apply it with a warning and no undo. |
| U4 | Limits (100 files, 8 MiB a file, 32 MiB a patch, 256 MiB a session, 48 KiB an event, 20 s of git) | Fixed constants; a patch over a limit is refused. | Config keys, or a larger file limit. |
| U5 | When git capture fails or times out? | Fall back to copies, silently; a timeout turns git off for the session. | Refuse the patch; or retry git every time. |
| U6 | Confirm before restoring? | Yes: a plan, a list and a `y`. | Run at once; the post-state check already means nothing but the patch's own result is overwritten. |
| U7 | How far does "changed outside Kirsch" reach? | **Operator-accepted, 2026-12-29.** The files of the checkpoint only, for the check and for the restore. This is **not** the more restrictive reading: a whole-tree check would refuse on any unrelated edit (the user's editor is open beside Kirsch), cannot be done at all in a non-git tree, and protects nothing `/undo` would write. | Refuse if `git status` differs anywhere (git trees only). |
| U8 | Does an old checkpoint expire? | No expiry; it lasts as long as its object or copy does. | A time limit. |
| U9 | Rebuild a missing directory, or remove one the patch emptied? | Neither: refuse when a parent is gone; never remove a directory. | Recreate parents; prune empty ones. |
| U10 | Tell the model about an undo? | No: the conversation is not changed; the notice tells the user. | Add a user message to the conversation, which `Resume` would replay. |
| U11 | Remove an undone file from `touchedFiles`? | No. m8-d9 should know an undone file was touched; it can compare with the tree. | Remove it. |
| U12 | A case-only rename on a case-insensitive file system? | `/undo` refuses it. | Handle the one-file-two-names case. |
| U13 | setuid, setgid and sticky bits? | Not recorded, not restored. | Record the full mode. |
| U14 | A redo, `/undo <n>`, or `kirsch undo`? | None. | Later, with their own design. |
| U15 | An unsealed newest checkpoint whose files differ from `pre`? | Refuse. | Offer to restore `pre`. |
| U16 | A `partial_rollback` patch? | Not undoable; the result names the checkpoint and commit for a manual way back. | Let `/undo` restore `pre` without a post-state check. |
| U17 | Clean up copy folders of old sessions? | No; a session's copies are removed only by its own successful undo or clean failure. The folder grows until the user clears sessions. | A retention setting and a sweep. |
| U18 | Undo while another Kirsch runs here, or without the lock? | Refuse (`lockForcesAsk`). | Allow, relying on the post-state check. |
| U19 | Should Esc cancel `Begin`'s git call? | No: git is not signalled, `Begin` notices Esc after the call returns, and the slot is held for at most about 25 seconds (2.1). A cancel would reach only the parent git, not its child. | Pass the turn's context through. A kill is now harmless (each `Begin` has its own folder, 2.4), so this is safe; it shortens the wait after Esc but can leave a git child running. |
| U20 | `/undo` while a tool-side hook (`patch_applied`, `command_finished`) of the session is still running? | 2026-12-29, an orchestrator decision under the restrictive-choice rule (open for the operator to overturn): refuse with `a tool call or its hook is still running`, checked in `undoPrologue` under `opMu`, after the slot check (so a patch mid-apply is still told `a patch is being applied`), so `UndoPlan` and the confirmed `Undo` both check. The text says "tool call or hook" because the check also refuses when no hook runs yet: it tests the hook host's record-unit count and the live session's registered tool calls that fire a configured event (the gap between the slot freeing and the hook's unit beginning; a patch waiting at an approval card; a command in its group-kill grace). `/undo` restores files without firing any hook. A turn starts only under `opMu`, so no new tool call, and no hook of one, starts while a restore runs. Stated gap: a call goroutine a cancelled turn abandoned before it reached `hookBegin` is not counted, and a `run_command` that is running beside a restore is not stopped by this check (it was the case before m85-d4, since the restore and a command share the workspace). | Wait for the hook to end (bounded), then restore. A formatter that writes the patched file back after the restore is the reason not to run both at once. |
| U21 | A quit while an `/undo` restore runs? | 2026-12-29, an orchestrator decision (open for the operator to overturn): the restore is let finish, within its 2 minute `undoTimeout`, because a restore cut partway leaves the tree half undone. `EndSession` waits for `opMu` (an `/undo` does not give up, unlike `/new`); `Close` waits for a running restore before it cancels the root context, so this holds with no hook configured too; and the exit tail prints a `kirsch: finishing an undo before exiting (this can take a few minutes); pressing Ctrl+C again stops at once and may leave the undo half done` line on stderr before it blocks. The race with an `Undo` launched just before the quit is closed by a flag under `undoMu`: `BeginEnd` (the TUI exit tail, before it reads `UndoRunning`) and `Close`'s wait set it, and an `Undo` that reaches its restore afterwards is refused with `Kirsch is exiting` before it touches a file, so `UndoRunning` read after `BeginEnd` is final and the notice is printed whenever the exit has a restore to wait for. What the user sees, written down: (a) a signal does not shorten the wait: the exit tail stops waiting for `EndSession` after `HookKillGrace`, then `Close` waits for the restore, so the exit code (130, 143 or 129) arrives only after the restore ends. (b) The exit tail's signal handling ends before `Close`, so the next Ctrl+C (or SIGTERM) during `Close`'s wait takes the default action and kills the process at once: the restore is cut, the store is not closed and the workspace lock is not released. That is the escape hatch, and the notice names its cost. (A Ctrl+C within `HookKillGrace` of the first is absorbed by the signal handling; with no hook configured the first one already kills.) (c) The real bound is not 2 minutes with hooks configured: the wait for `opMu` (up to `undoTimeout`), then `EndSession`'s own steps (up to `EndBound`), then `Close`; so the notice states no figure. | Cancel the restore at the quit: faster exit, a half-restored tree. |
