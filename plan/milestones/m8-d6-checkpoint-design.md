# m8-d6: Checkpoint and `/undo`, design

Status: design for review. No Go code is written by this document. The build step implements it, as steps 3a, 3b and 3c (section 11).

Done-when, from `milestone-8.md` (m8-d6):

1. A checkpoint ref is recorded before each applied patch.
2. `/undo` restores the last one and records `undo`.
3. It works after resume.
4. It refuses if the tree changed outside Kirsch.

O38 (operator decision, 2026-12-24, recorded in `plan/PROGRESS.md` under *Milestone 8 — decisions recorded*): the plan default applies. A `git stash create` object plus an event, and file copies when the tree is not a git tree. This note keeps that mechanism. Where it leaves a gap (a file git does not hold), the gap is closed with the same file copies, and the section says so.

"Checkpoint ref" in the done-when means an object name written into the event (a commit id and blob ids). It does not mean a git ref: this design creates none (section 8, U2).

Every claim about the existing code names the file and function it comes from. Where the plan text and the code disagree, the code is followed. Git behaviour is marked **observed** (run in a throwaway repository during this step) or **documented** (taken from git's documentation or from memory and not run); section 2.4 lists both.

## 0. What the code does today (verified)

- `apply_patch` is `tool.ApplyPatch.Invoke` (`internal/tool/apply_patch.go`). Its order is parse, resolve every path (`resolve(t.WS, ...)` for each target and rename source), dry-run (`patch.Stage`), approval (`Approver.Request`), a `ctx.Err()` check, then `handle.Commit()`. A denied, cancelled or failed-to-stage patch never reaches `Commit`. The paths handed to `Stage` are absolute, cleaned and symlink-resolved (`Stage` docblock, `internal/patch/apply.go`).
- `patch.Stage` refuses a patch in which two changes name one file (`CheckDistinctPaths`), and it does not create directories: `applyCreate` writes its temp file with `os.CreateTemp` in the target's own directory, which fails if the directory is missing. There is no `MkdirAll` in `internal/patch`. So a patch never creates or removes a directory.
- `patch.StageHandle.Commit` backs each target up by renaming it, moves the new content in, and on a failure rolls the committed entries back. A rollback that cannot finish returns an `ApplyError` of kind `partial_rollback` and names the inconsistent files; otherwise the failure is `rename_failed` or `backup_failed` and the tree is as it was.
- The `Stage` docblock already names "checkpoint" as a suspension point a caller may add between `Stage` and `Commit`; none exists.
- A file change has `Op` (modify, create, delete, rename), `Path`, `OldPath` (rename source), `NewMode` and `CreateMode` (`patch.FileChange`, `internal/patch/patch.go`).
- `workspace.Workspace.Resolve` refuses paths on the denylist (`.git`, `.kirsch`, `.ssh`, `.env`, `.env.*`, `*.pem`, `*.key`, the `id_` key names) and paths that leave `CanonicalRoot`, following symlinks hop by hop (`internal/workspace/workspace.go`: `Resolve`, `resolveWithin`, `checkDenylist`). `Workspace.Rel` returns the workspace-relative slash form. `Workspace.IsGit` is true when the workspace is anywhere inside a git repository, including a `--workspace` subdirectory of one (`Detect`, `isGitRepo`).
- `tool.RunGit(ctx, dir, args...)` runs `git -C dir ...` with `GIT_DIR`, `GIT_WORK_TREE`, `GIT_INDEX_FILE` and the other repository variables removed from the environment (`internal/tool/git.go`: `RunGit`, `gitEnv`). Both read tools use it.
- The session file is `<root>/sessions/<workspace-hash>/<id>.jsonl` (`session.SessionPath`, `internal/session/layout.go`). Nothing in non-test code lists that folder (`grep ReadDir` in `internal/session` finds tests only), so a sibling folder is safe.
- `session.Store` buffers writes and fsyncs every 500 ms and on `Flush` (`internal/session/store.go`: `writer`, `Flush`). Its `Record*` methods return no error and report through the `onError` hook. `Flush` returns the buffered writer's error, which `bufio.Writer` keeps once set.
- `Resume`, `LoadGrants` and `HoldsOnlyChoices` read the file with `bufio.NewScanner` and no `Buffer` call, so they stop with `bufio.ErrTooLong` on a line over 64 KiB (`internal/session/resume.go`, `grants.go`, `model_choice.go`). `Resume` ignores every event type it does not list (`default: continue`). A session whose file holds any other type than `model_changed` and `agent_changed` is not "empty" and is kept (`HoldsOnlyChoices`).
- `internal/arch/imports_test.go` forbids `internal/session` from importing `internal/tui`, `provider`, `tool`, `policy` and `workspace`. `internal/tool` has no entry in that table, so it may import `internal/session`, but this design does not need it to.
- The app builds the tool with `a.reg.Register(&tool.ApplyPatch{WS: ws, Approver: &approvalAdapter{app: a}})` (`internal/app/app.go`: `New`). After a successful `apply_patch` it calls `recordTouchedFilesFromDiff` (`toolExecutor.Invoke`).
- The agent loop runs each tool call in its own goroutine and, on a cancelled turn, stops waiting for it (`internal/agent/agent.go`, the `go func(call ToolCall)` and the `select`). A tool call can therefore still be inside `Commit` after its turn has returned. `ApplyPatch.Invoke` narrows this with its `ctx.Err()` check before `Commit`, and cannot close it (comment in `ApplyPatch.Invoke`).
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
    // Failed is called when Commit returned an error.
    Failed(ctx context.Context, cause error)
}
```

`ApplyPatch` gains an optional field `Checkpoints Checkpointer`. `Invoke` becomes:

```text
cp, err := t.Checkpoints.Begin(ctx, resolvedChanges)   // only when the field is set
if err: discard the handle; return the failure below
commitErr := handle.Commit()
if commitErr != nil: cp.Failed(ctx, commitErr); return mapApplyError(commitErr)
note := cp.Applied(ctx)
return OKResult(appliedMessage(changes, handle.Moves()) + note, "applied", false)
```

A deferred guard makes `Invoke` call exactly one of `Applied` or `Failed` on every path after `Begin` returned, a panic included, because `Begin` takes a lock that only they release (2.7).

A `Begin` error is returned as `Fail(KindInternal, "patch not applied: could not save a checkpoint: <reason>")`, or `Fail(KindCancelled, ...)` when `ctx` is done. No new error kind is added. A nil `Checkpoints` means no checkpoint; production always sets it (`New` in `internal/app/app.go`), and a test pins that (`TestApplyPatchIsWiredWithCheckpointer`). The tool tests, which build `&ApplyPatch{WS:, Approver:}` directly, keep working unchanged.

`Applied` and `Failed` run on `context.WithoutCancel(ctx)` bounded by a 30 second timeout. A turn can be cancelled while `Commit` is running (section 0); the checkpoint must still be sealed or abandoned.

Observation, not changed here: `Stage` builds the new content from the files as they are when it runs, before approval, and `Commit` does not compare them again. A file edited during the approval wait is overwritten by `Commit`. The checkpoint, taken after the wait, holds that edited version, so `/undo` restores what `Commit` replaced. Nothing in m8-d6 fixes the overwrite.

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

- `git stash create`, run as `git -C <root> --no-optional-locks -c core.fsmonitor=false -c commit.gpgsign=false -c user.name=Kirsch -c user.email=kirsch@localhost stash create`, with a 20 second timeout (`checkpointGitTimeout`). The identity flags are required, not cosmetic: with no identity git exits 128 (observed). The other flags stop a configured signer or file-system monitor from running. The call writes objects only (observed: no ref, no stash entry, status and index unchanged; table below).
- Output is an object id: the stash commit. Record `commit:<id>`, `base:"stash"`.
- Output is empty and the exit is 0: no tracked file differs from HEAD (a clean tree, or only untracked files; observed). The commit is HEAD: `git rev-parse --verify --quiet HEAD`. Record `commit:<id>`, `base:"head"`.
- Any other result (no commits yet, an unmerged index, git missing, a timeout): no commit. Every existing file is copied. This is not an error and shows nothing. A **timeout** also sets a per-session flag that skips git capture for the rest of the session, so a huge repository costs one wait, not one per patch.
- The object ids are validated as 40 or 64 lowercase hex digits (`^[0-9a-f]{40}$` or 64) before use.

Then one `git -C <root> --literal-pathspecs ls-tree -z <commit> -- <existing paths>` and one `git -C <root> hash-object --no-filters -- <existing paths>` (paths are relative to the workspace root, which is the working directory of the call, so a workspace that is a subdirectory of the repository works: observed). Neither writes anything.

**Files the patch creates, moves or deletes.** A file the patch creates did not exist: `exists:false`, no source needed. A file it deletes, or a rename's old path, existed and gets its source like any other file. A tracked file already deleted in the work tree is absent from the stash tree (observed), and it is absent on disk too, so it is `exists:false` and nothing has to be read back. The new path of a rename is a create, or, when it replaces a file, an existing file with its own source.

`commit` and `base` are in the event for a person: `git stash apply <commit>` or `git diff <commit>` recovers the whole pre-patch tree by hand even where `/undo` refuses. `/undo` itself reads the blobs, never the commit.

**Git behaviour, observed versus documented.** Observed means run in a throwaway repository (`git init` in a fresh temporary folder outside the kirsch checkout) during this step.

| Behaviour | Status |
| --- | --- |
| A repository with no commits: `stash create` exits 1, "You do not have the initial commit yet" | observed |
| Clean tree: empty output, exit 0 | observed |
| Only an untracked file: empty output, exit 0 (untracked alone makes no stash) | observed |
| Tracked file modified, another staged as new, another deleted in the work tree, one untracked, one ignored: prints an object id; the commit has two parents (HEAD and an index commit); its tree holds the working-tree blob of the modified file, the staged new file, and the unchanged files; it does not hold the file deleted in the work tree, the untracked file or the ignored file | observed |
| After that call: `git stash list` empty, `git for-each-ref` shows only the branch, `git status --porcelain` and `git ls-files --stage` identical to before | observed |
| Run with the subdirectory as the working directory: the commit is a snapshot of the whole repository (root files present); `ls-tree` from the subdirectory shows paths relative to it and a relative pathspec matches | observed |
| No usable identity (empty `user.name` and `user.email`): exit 128, "Author identity unknown". With `-c user.name -c user.email` it works (the machine's global config also had an identity, so the passing runs show only that `-c` is accepted) | observed |
| Detached HEAD: `stash create` works | observed |
| Not a repository: exit 128, "not a git repository" | observed |
| `hash-object --no-filters <file>` equals the blob id in the stash tree for an unfiltered working-tree file; without `-w` it writes nothing (`cat-file -e` of that id then exits 1); several paths give one id per line in order | observed |
| `ls-tree -z <commit> -- <paths>` with `--literal-pathspecs` lists the tracked paths asked for and omits the untracked one | observed |
| `cat-file blob <a commit id>` fails (exit 128, "bad file"); `cat-file -e <absent id>` exits 1 with no message | observed |
| An index with unmerged paths makes `stash create` fail | documented |
| `stash create` runs no hook and does not sign | documented |
| Unreferenced loose objects are kept until `gc.pruneExpire` (two weeks by default) and then removed by `git gc` or `git prune` | documented |
| SHA-256 repositories use 64-hex ids | documented |
| `ls-tree` pathspecs are not wildcards; `--literal-pathspecs` makes that explicit | documented |
| Whether `stash create` rewrites stat information in `.git/index` | not known; the index content is unchanged (observed), and `--no-optional-locks` is passed |
| Run time on a very large repository | not measured; the 20 second timeout and the session flag cover it |

### 2.5 Keeping the object alive

`stash create` stores the commit nowhere: nothing refers to it. A blob that is also in HEAD's tree is as durable as HEAD. A blob that exists only in the stash tree (a tracked file with uncommitted changes) is an unreferenced loose object, so git may delete it once it is older than `gc.pruneExpire` and a `git gc` or `git prune` runs. A resumed session can be older than that.

Choice (U2): **no ref**. Kirsch does not write into `refs/` at all, so no branch list, `git log --all`, `git push --mirror` or tool that lists refs ever sees a Kirsch entry, and the user's reflog and stash list stay as they were. The cost is that an old checkpoint can lose its object. `/undo` detects it (`git cat-file -e <blob>` before anything changes) and refuses with the reason (section 6); the user keeps the event's `commit` only if git still has it. A Kirsch-owned ref (`refs/kirsch/checkpoints/<session-id>/<seq>`, set with `git update-ref`) would hold the objects for as long as it exists. It is the alternative if the operator prefers durability to a clean ref namespace; it would need a cleanup rule for old sessions, which does not exist today.

### 2.6 The copy store

- Location: `<session file without .jsonl>.checkpoints/<seq>/<n>`, next to the session file, where `<n>` is the file's 0-based index in the event's `files` list. The name is built only from integers (`session.CheckpointDir(sessionPath, seq)`); no path from an event is ever joined into it. The layout block of §7 gets the new folder at build.
- Permissions: folders `0700`, files `0600`, created with `O_EXCL`; the file is fsynced before the event is written. The event never claims a copy that is not on disk.
- Limits, all failing `Begin` (so the patch is refused): 8 MiB per copied file (`maxCheckpointFileBytes`), 32 MiB copied per patch (`maxCheckpointCopyBytes`), 256 MiB of copies in one session folder (`maxSessionCopyBytes`, found by summing the folder). Git-sourced files are not copied and have no size limit. The numbers are constants, not config (U4).
- A copied file is content from the workspace stored in the user's data folder: for an untracked or ignored file that is not on the denylist it can hold a secret. The folder is `0700` like the session file. Nothing is encrypted, as nothing in the session folder is.
- Deleted: on a successful `/undo`, and when the patch failed with a clean rollback (2.7). Otherwise kept. There is no age-based cleanup of old sessions' copies (U17).

### 2.7 Sealing, and a patch that fails part way

`Begin` takes the checkpointer's mutex and holds it until `Applied` or `Failed` returns, so two `apply_patch` calls (possible when a cancelled turn's tool goroutine is still running, section 0) take their checkpoints one at a time, and `/undo` cannot start in the middle (it uses `TryLock`). `Begin` waits for the lock until `ctx` is done.

Order inside `Begin`: build the touched set; take the git commit (if any); decide each file's source; write the copies; write and flush the `before` event; return. Only then does `Invoke` call `Commit`.

After `Commit` returns:

- **Success.** `Applied` reads each touched path again (`Lstat`, mode, SHA-256 streamed), writes and flushes the `applied` event, releases the lock. If any path is no longer a regular file or a missing path, if the write fails, or if the event would exceed the size cap, it returns a note and the checkpoint stays unsealed: `" (checkpoint not recorded: <reason>; /undo cannot restore this patch)"` is appended to the tool result, which the card and the session file show.
- **Failure with a clean rollback** (`rename_failed`, `backup_failed`, or any `ApplyError` that is not `partial_rollback`): `Failed` removes the checkpoint's copies. The `before` event stays in the file with no `applied` event, and `/undo` treats it as abandoned (4.2).
- **Failure with `partial_rollback`** (or any error that is not an `ApplyError`): the tree may be half changed. Copies are kept. No `applied` event is written, so `/undo` refuses it (4.2). The tool result is extended with `the state before the patch is saved as checkpoint <seq>` and, in a git tree with a commit, ` (git: <commit>)`, so the user has a manual way back.

## 3. The events (for §7)

Both types are written by this deliverable, so §7 is amended in the build's commit (plan amendment 94). Fields use the file's existing style: snake_case, `v:1`, optional fields omitted when empty, the event version stays 1, and older readers ignore the new types (`Resume` ignores them: `default: continue`).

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

**Size.** A line over 64 KiB breaks `Resume` for the whole session (section 0). So `before` and `applied` lines are capped at 48 KiB (`maxCheckpointEventBytes`); a longer one makes `Begin` fail (or leaves the checkpoint unsealed for `applied`). The 100-file cap and the path length make this rare, and the check makes it safe.

**Writing.** The three new `Store` methods return an error and flush, unlike the existing `Record*` methods, because the `before` event must be on disk before `Commit` and the caller must know when it is not:

```go
// internal/session/checkpoint.go (new)
func (s *Store) RecordCheckpointBefore(seq int, commit, base string, files []CheckpointFile) error
func (s *Store) RecordCheckpointApplied(seq int, files []CheckpointFile) error
func (s *Store) RecordUndo(seq int, ok bool) error
```

Each validates its input (2.x rules below), marshals, enforces the size cap, posts the line, and calls `Flush`. A closed store returns `ErrClosed`.

**Validation, used on write and on load** (`validateCheckpointFiles`): `path` is non-empty, relative, in slash form, and equals `path.Clean(path)` with no `..` element; paths are unique; count is 1 to 100; `mode` parses as octal and is at most `0777`; `src` is `git` or `copy`; `blob` is 40 or 64 lowercase hex digits and only with `src:"git"`; `sha256` is 64 lowercase hex digits and only with `src:"copy"` (pre) or on every existing file (post); an entry with `exists:false` carries no other field.

**Loading.** `session.LoadCheckpoints(path) ([]Checkpoint, error)` reads the file with the same torn-line rule as `LoadGrants` (a line that is not valid JSON ends the log). For each seq it returns `Commit`, `Base`, `Files` (pre and post merged), `Sealed` (an `applied` event exists), `Undone` (an `undo` with `ok:true` exists) and `UndoFailed` (an `undo` with `ok:false`). Inconsistent records return an error wrapping `ErrMalformedSession`, and `/undo` then refuses: a `before` whose seq is not greater than every earlier one, an `applied` or `undo` for an unknown seq, a second `applied` for one seq, an `applied` whose paths differ from its `before`, an `undo` for an unsealed seq, an entry that fails validation. `Resume` is not changed and never sees these errors.

## 4. `/undo`

### 4.1 Where it runs

`/undo` is a TUI slash command. It takes no argument (`/undo x` shows the hint `/undo takes no arguments`). The flow follows `/compact` and `/new` (section 0):

1. `runSlash` arm `undo`: if a turn is running (`m.busy.Active`), notice `cannot undo while a turn is running`; if the model's `UndoPlan` function is nil, notice `undo not available`; otherwise set `busy` (verb `undoing`) and run `UndoPlan` inside a `tea.Cmd`. No file or git I/O happens on the Update goroutine.
2. `UndoPlanMsg` arrives. A refusal becomes a notice and clears `busy`. A plan becomes a notice listing the files and a confirm prompt (`ConfirmUndo`, with the seq as `Payload`): `Undo the last patch (3 files)?`. The list shows at most 8 paths, then `and N more`.
3. `y`: run `Undo(seq)` in a `tea.Cmd`; `busy` stays on. `n` or Esc: clear `busy`, notice `undo cancelled`, nothing changed.
4. `UndoResultMsg` arrives: clear `busy`, show the outcome as a notice.

The confirm is the restrictive choice (U6): `/undo` overwrites files, so it asks, even though the check of 4.5 means the files hold exactly what Kirsch last wrote. The messages and the model field are new in `internal/tui`: `UndoPlanMsg{Seq int, Files []string, Refusal string}`, `UndoResultMsg{Restored int, Refusal string}`, model fields `UndoPlan func() UndoPlanMsg` and `Undo func(seq int) UndoResultMsg`, and `ConfirmUndo` in `modal.go`. `/undo` is added to the command list (`composer.go`) and to `helpLines`. `internal/tui` imports nothing new.

On the app side:

```go
// internal/app/checkpoint.go (new)
func (a *App) UndoPlan() tui.UndoPlanMsg          // read-only
func (a *App) Undo(seq int) tui.UndoResultMsg     // re-checks everything, then restores
```

Both first refuse when the App is headless (`ErrHeadlessUndo`, belt and braces, 7), when `opMu.TryLock()` fails, when `turnsLive > 0` or a compaction runs, when `lockForcesAsk` reports another Kirsch or no lock (a second Kirsch could be patching the same tree, so undo, like auto-approval, needs to know this one holds the lock; U18), and when the checkpointer's mutex is held (a patch is being applied). `Undo` holds `opMu` for its whole run, so `Submit` (which only `TryLock`s it) is refused meanwhile.

`Undo(seq)` builds the plan again from scratch. It never trusts the earlier `UndoPlan`. If the target is not `seq` any more, it refuses with `the last patch changed since the list was shown; run /undo again`.

### 4.2 Which checkpoint

The store is flushed first (`Store.Flush`), then `LoadCheckpoints` reads the file: without the flush, the newest events are still in the writer's buffer (section 0).

The target is the **highest seq that is sealed and not undone**. A checkpoint with `UndoFailed` and no `ok:true` is still not undone. Other cases:

- No checkpoint at all, or all are undone: `nothing to undo: no patch has been applied in this session`, or `nothing to undo: every patch of this session has been undone`.
- The highest seq is **unsealed** (a `before` with no `applied`): it is either abandoned (the patch failed with a clean rollback, or never reached `Commit`) or its result is unknown (the process ended after `Commit`, or `partial_rollback`). Each of its files is compared with its `pre` state (existence, mode, and the content: SHA-256 for a copied file, `git hash-object --no-filters` against the blob id for a git file). If every file equals `pre`, the checkpoint is abandoned and is skipped, and the search goes on to the next lower seq. Otherwise `/undo` refuses: `cannot undo: the last patch has no completion record, so Kirsch cannot tell what it left` (U15). The refusal is correct rather than helpful, on purpose: the pre-state comparison is cheap and the alternative is guessing.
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
2. **Stage.** For each `restore` and `recreate`, `os.CreateTemp(<dir of the target>, ".kirsch-undo-*")` and write the content into it: a git source is streamed from `git cat-file blob <blob>` straight into the temp file (the blob id is validated as hex), a copy is streamed from the copy file while it is hashed again and compared with `pre.sha256`. Then `chmod` to the pre mode and fsync. A failure removes the temps and changes nothing. Streaming keeps a large file out of memory; it needs `RunGitTo(ctx, dir, w io.Writer, args...)` in `internal/tool/git.go`, built like `RunGit` (same literal binary, same `gitEnv`).
3. **Swap.** First every `restore` and `recreate`, then every `delete`, in list order. `restore`: rename the current file to `.kirsch-undo-bak-*` in the same directory, rename the temp over the path. `recreate`: hard-link the temp to the path and remove the temp, so a file that appeared at the path since the check is never overwritten (on a file system without hard links: an existence check, then a rename). `delete`: rename the current file to a backup.
4. **Verify each backup** against `post.sha256` as soon as it is made. A backup is the exact file the swap replaced, so a mismatch means the file changed between the check and the swap: the swap is rolled back and the undo is refused with `<path> changed while it was being restored`. This is what closes the window between the check of section 5 and the swap.
5. **On an error during the swap or a failed verification**: undo the swaps already made, newest first, by renaming backups back and removing created files. If that finishes, remove the temps and report `cannot undo: <reason>; every file is as it was` and write nothing. If it does not finish, write `undo` with `ok:false` and report `undo failed part way; these files may be inconsistent: <list>`.
6. **On success**: remove the backups, `RecordUndo(seq, true)` (which flushes), remove the checkpoint's copy folder (the pre content is what the tree now holds), call `Workspace.RefreshMeta` so the header's branch and dirty state update, and report the result.

If `RecordUndo` fails after the files were restored, the user is told (`restored N files, but the undo could not be recorded`). The next `/undo` then finds the checkpoint "not undone" and refuses at the post-state check, since the files are at `pre`. That is loud, and not silent corruption.

### 4.5 Repeated `/undo`

Each `/undo` undoes one checkpoint, the highest one that is applied and not undone, so a second `/undo` undoes the patch before the last. Each runs the full check of section 5 against its own checkpoint. After `/undo` of patch N, a file that patches N-1 and N both touched holds N-1's result, which is what N-1's `post` says, so the check passes in order. There is no redo and no `/undo <n>` (U14): going back past a gap would restore over later patches' results, and the post-state check would refuse it anyway.

### 4.6 What is shown and recorded

Success notice: `undid the last patch: restored 3 files`, then the list as the plan showed it, then `the model has not been told`. The `undo` event is the record. The `tool.completed` line of the original patch is not edited.

### 4.7 The conversation is not changed

The model still believes its patch is in place, and its next `apply_patch` against the restored files may fail with `patch_conflict`. `/undo` writes no message into the conversation, and `Resume` is unchanged, so a resumed session shows the same conversation with or without an undo (U10). The notice tells the user. `touchedFiles` is not changed either: `/files` still lists an undone file, and m8-d9's `git_commit` (which stages "files touched by approved patches this session") would stage it (U11).

## 5. "Refuses if the tree changed outside Kirsch"

The check runs in `UndoPlan` and again in `Undo`. It is done on the touched files only: the tree outside them is not read, since `/undo` does not write there (U7).

For each file of the target checkpoint, in order, stopping at the first refusal of each kind:

| # | Check | Refusal text (after `cannot undo: `) |
| --- | --- | --- |
| 1 | Not headless, not busy, this Kirsch holds the lock, no patch is mid-apply | `undo is not available in a headless run`; `a turn or another operation is running`; `another Kirsch is running in this workspace` (or the lock text `lockForcesAsk` gives); `a patch is being applied` |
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
- A headless run still takes a checkpoint before each applied patch: it is the same `apply_patch` code path, and the done-when says "each applied patch". If the run writes a session file, the checkpoints are in it, and a later interactive `kirsch` resume of that session can `/undo` them (the same session-file rules apply). If the checkpoint cannot be saved, the headless patch is refused like an interactive one, and the model sees the `internal` result (U3). m8-d2 owns what a headless run does with a session file; this design follows whatever store the App has.
- Approvals: `/undo` is the user's own command, not a model tool, so `internal/policy` is not consulted, no `policy.Operation` is added, and the patch level and session grants do not apply. The `y` of 4.1 is the approval. A strict agent profile, the read-only latch of M8.5 (S8 in `milestone-8.5-hooks.md`, "the user's own actions, `/undo` and checkpoints among them, are not model tools and are not refused") and `--offline` do not stop it. The m85-d6 test list says the same (`read-only does not refuse the user's /undo`); the test lands with whichever of the two merges second.
- M8.5 hooks: `patch_applied` fires after `apply_patch` returns an OK result, so after `Applied` has sealed the checkpoint. Nothing fires for `/undo`, and M8.5 defines no hook for it. A hook that rewrites patched files makes `/undo` refuse (section 5).
- `--shadow` (m8-d4): a patch that is only proposed never reaches `Commit`, so it has no checkpoint. If m8-d4 wraps `Commit`, the `Begin` call stays immediately before the real `Commit` and not before the dry run.

## 8. Interaction with git

Kirsch runs these git commands in a git workspace, and no others, for m8-d6:

| Command | Writes | Why |
| --- | --- | --- |
| `git stash create` (with the flags of 2.4) | loose objects in the object database | The one O38 names. The only write. |
| `git rev-parse --verify --quiet HEAD` | nothing | The commit when the tree is clean. |
| `git ls-tree -z <commit> -- <paths>` | nothing | The blob id of each touched path. |
| `git hash-object --no-filters -- <paths>` | nothing (no `-w`) | Is the blob the raw file? |
| `git cat-file -e <blob>` | nothing | Is the object still there? (plan) |
| `git cat-file blob <blob>` | nothing | Read the old content. (restore) |

Never run: `git stash` in any form that stores (`stash push`, `stash store`, `stash save`, which would add to the user's stash list), `git add`, `git reset`, `git checkout`, `git restore`, `git update-ref`, `git gc`, `git prune`. `/undo` writes files with the file system, not with git, so it never touches the index, HEAD or a branch. After `/undo` of a patch to a tracked file the index is as the user left it, and `git status` shows the file as it showed before the patch (which, for a file that was clean, is clean: the milestone's acceptance step "apply a patch, `/undo`; file restored; `git status` clean").

Every call goes through `tool.RunGit`, so `GIT_DIR` and its relatives are removed; the arguments are literals plus validated ids plus paths after `--` under `--literal-pathspecs`; the working directory is the workspace root. `-c core.fsmonitor=false` and `--no-optional-locks` are added: this is not a new exposure (`git_status` and `git_diff` run git in the same directory with the repository's own config), only less of it.

## 9. Failure handling

| Situation | Result |
| --- | --- |
| git not installed, not a repository, no commits, unmerged index, or `stash create` fails or times out | no commit; every existing touched file is copied; the patch goes on. A timeout also turns git capture off for the session. |
| Detached HEAD | works as normal (observed). |
| A touched file is not a regular file | `Begin` fails; patch refused. |
| A copy limit or the 100-file or 48 KiB cap is exceeded | `Begin` fails with the limit named; patch refused (U3, U4). |
| The session store is nil, closed, or its flush fails | `Begin` fails; patch refused. |
| The copy folder cannot be created or written (disk full, permissions) | `Begin` fails; copies already written for this attempt are removed; patch refused. |
| `ctx` done during `Begin` | copies removed; `KindCancelled`; patch not applied. |
| `Commit` fails, rollback clean | `Failed` removes the copies; the `before` event stays; abandoned (4.2). |
| `Commit` fails, `partial_rollback` | copies kept; the result names checkpoint and commit for a manual way back; `/undo` refuses it. |
| The process ends between `Commit` and the `applied` event | unsealed; `/undo` compares with `pre` and refuses (4.2). |
| `Applied` cannot write | note on the result; unsealed. |
| `/undo`: any check of section 5 fails | refusal; nothing changed; no event. |
| `/undo`: stage or swap fails | rolled back, `every file is as it was`; or `ok:false` and a list when the rollback fails. |
| `/undo`: `RecordUndo` fails after a restore | the user is told; the next `/undo` refuses (4.4). |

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

- Constants: `eventTypeCheckpoint = "checkpoint"`, `eventTypeUndo = "undo"`; the limits of 2.6 and 3 (`maxCheckpointFiles`, `maxCheckpointFileBytes`, `maxCheckpointCopyBytes`, `maxSessionCopyBytes`, `maxCheckpointEventBytes`) exported where `internal/app` needs them.
- Types: `FileState{Exists bool; Mode, Src, Blob, SHA256 string}` (JSON as 3), `CheckpointFile{Path string; Pre, Post *FileState}`, `Checkpoint{Seq int; Commit, Base string; Files []CheckpointFile; Sealed, Undone, UndoFailed bool}`.
- `(*Store) RecordCheckpointBefore`, `RecordCheckpointApplied`, `RecordUndo` (3).
- `validateCheckpointFiles`, `LoadCheckpoints(path)`.
- `CheckpointDir(sessionPath string, seq int) string`; copy helpers: `SaveCheckpointCopy(dir string, idx int, r io.Reader, limit int64) (sha256 string, n int64, err error)` (creates folders `0700`, file `O_EXCL` `0600`, fsyncs, removes a partial file on error), `OpenCheckpointCopy(dir string, idx int) (*os.File, error)` (`Lstat`: regular), `RemoveCheckpointCopies(sessionPath string, seq int) error`, `CheckpointCopyBytes(sessionPath string) (int64, error)`.
- `Resume`, `HoldsOnlyChoices` and every existing reader unchanged. `internal/arch` unchanged: the package imports only the standard library and `internal/agent`.

Tests (`checkpoint_test.go`, temporary folders only, no git): `TestRecordCheckpointBeforeIsDurable`, `TestCheckpointEventsHaveNoContent`, `TestCheckpointEventLineCapped`, `TestCheckpointValidation` (a table of each rule of 3), `TestLoadCheckpointsStack` (before, applied, undo, undo `ok:false`), `TestLoadCheckpointsMalformed` (each inconsistency of 3), `TestLoadCheckpointsTornLine`, `TestResumeIgnoresCheckpointEvents`, `TestHoldsOnlyChoicesFalseWithCheckpoint`, `TestSaveCheckpointCopyLimitsAndModes`, `TestOpenCheckpointCopyRefusesSymlink`, `TestCheckpointDirNameFromIntegers`, `TestRemoveCheckpointCopies`.

### 11.2 Step 3b: the engine and `apply_patch`

Files: `internal/tool/apply_patch.go` (the interfaces and `Invoke` of 2.1), `internal/tool/git.go` (the new `RunGitTo` of 4.4), new `internal/app/checkpoint.go`, `internal/app/app.go` (`New` sets the field; no other change), new test files. No `internal/tui` change in this step.

`internal/app/checkpoint.go`:

- `type checkpointer struct{ app *App; mu sync.Mutex; seqs map[string]int; gitOff atomic.Bool }` implementing `tool.Checkpointer`; `type patchCheckpoint` implementing `tool.PatchCheckpoint`.
- `Begin` (2.7 order): `touchedSet`, `gitCommit` (2.4), `statFile`, `gitBlobs` (`ls-tree` and `hash-object`), `saveCopies`, `RecordCheckpointBefore`. `Applied`: `postStates`, `RecordCheckpointApplied`. `Failed`: classify, remove copies.
- The undo core, shared by `UndoPlan` and `Undo`: `buildUndoPlan(ctx) (undoPlan, refusal)` (4.2, 4.3, section 5), `restorePlan(ctx, plan)` (4.4), with a nil-in-production test seam `swapHook func(i int) error`.
- `ErrHeadlessUndo`.
- A small `runGitStdout(ctx, dir, args...)` over `tool.RunGit`; git calls take the 20 second budget from the caller's context.

Test helpers: `newTempRepo(t)` (a `t.TempDir()`, `git init`, `GIT_CONFIG_GLOBAL` and `GIT_CONFIG_SYSTEM` set to the null device and `HOME` to another temp folder, identity through `-c`) and a guard that refuses to run any git command when its directory is not under `os.TempDir()` or is inside the module root, so a test can never run `git stash create` in the kirsch checkout (`TestHelperRefusesNonTempDirectory`). Tests skip when `git` is not installed. Every test that runs git uses a repository made by that helper.

Tests: section 12, the rows marked 3b.

### 11.3 Step 3c: `/undo` in the TUI, wiring, plan text

Files: `internal/tui/update.go`, `modal.go`, `messages.go`, `model.go`, `composer.go` (command list), the help lines, `cmd/kirsch/main.go` (wire `m.UndoPlan` and `m.Undo`), golden files the help overlay changes, `plan/spec/kirsch-plan.md` (§7, section 3 text and the storage block, and the amendment entry; the number is the next free one after PR #46's, taken at merge), `plan/milestones/milestone-8.md` only if a row text changes (it does not). `doc/` pages belong to m8-d11 (`doc/sessions.md`, `doc/usage.md`); not touched here. `plan/PROGRESS.md` is updated by the tracker step after merge, not by this deliverable's branch.

Tests: section 12, the rows marked 3c, plus the golden and `npm run screens` runs.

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
| | `TestCheckpointDoesNotTouchGitState` (A) | `for-each-ref`, `stash list`, `HEAD`, `ls-files --stage` and `status --porcelain` identical before `Begin` and after `Applied` | 3b |
| | `TestCheckpointLimits` (A) | file count, per-file, per-patch, per-session and event-size limits refuse the patch and leave no copies | 3b |
| | `TestCheckpointRefusesNonRegularFile` (A) | a FIFO and a directory at a touched path; the FIFO is not opened | 3b |
| | `TestCheckpointCommitFailureCleanup` (A) | clean rollback removes copies; `partial_rollback` keeps them and names the checkpoint | 3b |
| | `TestAppliedFailureAddsNoteToResult` (A) | unsealed note on the result | 3b |
| | `TestCheckpointCancelledTurnStillSeals` (A) | cancel the turn after `Commit`: the `applied` event is still written | 3b |
| | `TestCheckpointSeqContinuesAfterResume` (A) | numbering resumes | 3b |
| **`/undo` restores the last one and records `undo`** | `TestUndoRestores` (A, a table: modify, create, delete, rename, rename over existing, mode change; each in a git tree and a copy tree) | bytes and mode are those before the patch; the `undo` line has `ok:true` and the seq | 3b |
| | `TestUndoRestoresOnlyPatchFiles` (A) | other dirty, staged and untracked files are untouched | 3b |
| | `TestUndoLeavesGitAsBefore` (A) | clean repo, patch, `/undo`: `git status --porcelain` empty and the index equal; no ref, stash or HEAD change | 3b |
| | `TestUndoStack` (A) | two patches over one file: `/undo` twice walks back; a third says nothing to undo | 3b |
| | `TestUndoSkipsAbandonedCheckpoint` (A) | a failed patch's unsealed checkpoint is skipped | 3b |
| | `TestUndoUnsealedLastRefuses` (A) | unsealed and the tree differs from `pre`: refusal, `no completion record` | 3b |
| | `TestUndoNothingToUndo` (A) | both texts of 4.2; no event | 3b |
| | `TestUndoSwapFailureRollsBack` (A, `swapHook`) | a failure at each position leaves every file as it was and writes no `ok:true`; a failing rollback writes `ok:false` and lists files | 3b |
| | `TestUndoRefusesEditBetweenCheckAndSwap` (A, `swapHook` edits a file) | the backup comparison of 4.4 step 4 rolls back and refuses | 3b |
| | `TestUndoRecreateDoesNotOverwriteNewFile` (A, `swapHook` creates the deleted path) | the hard-link step leaves the new file alone and refuses | 3b |
| | `TestRunGitToStreamsAndScrubsEnv` (T) | `RunGitTo` writes stdout to the writer and drops `GIT_DIR` and its relatives like `RunGit` | 3b |
| | `TestUndoRemovesCopiesOnSuccess` (A) | copy folder gone after success, kept after a refusal | 3b |
| | `TestUndoCommandConfirmFlow` (U) | `/undo` runs the plan in a Cmd, shows the list, asks, `y` runs `Undo(seq)`, `n` and Esc change nothing | 3c |
| | `TestUndoBusyRefused`, `TestUndoNotAvailable`, `TestUndoTakesNoArguments` (U) | the notices of 4.1; no I/O on the Update goroutine | 3c |
| | `TestUndoInCommandListAndHelp` (U), goldens | `/undo` appears in completion and in the help overlay | 3c |
| | `TestUndoWiredInMain` (cmd/kirsch) | the model's `UndoPlan` and `Undo` are set | 3c |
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

- No git ref, no change to the index, HEAD, branches or the stash list (8).
- No redo, no `/undo <n>`, no `kirsch undo`, no undo in `kirsch run` (4.5, 7).
- No restore of directories, setuid/setgid/sticky bits, or file times.
- No change to the conversation, `touchedFiles`, the policy, the patch levels, `Resume`, `Stage` or `Commit`.
- No fix for the `Stage` read before approval (2.1, observation).
- No clean-up of old sessions' copy folders (U17).
- No `doc/` page (m8-d11) and no `plan/PROGRESS.md` edit.

Merge notes: PR #46 (m85-d3) also adds events to `internal/session/event.go` and to §7; the two edits are adjacent and may need a rebase. Plan amendment numbers are taken at merge. m8-d4 (shadow mode) and m8-d9 (`git_commit`) read `ApplyPatch.Invoke` and `touchedFiles`: see 7 and U11.

## 14. Open questions

Each takes the more restrictive choice. The operator may overturn any of them. U7 is the one place where the restrictive reading was set aside, and it says why.

| # | Question | Choice taken | The alternative |
| --- | --- | --- | --- |
| U1 | Use `git stash create` (O38) when only the touched files matter? | Yes: the operator's O38 stands. It also leaves the user a whole-tree commit for manual recovery. | `git hash-object -w` on just the touched, modified files: cheaper, no identity or index dependence. Needs an operator decision to replace O38. |
| U2 | Keep the stash objects alive with a Kirsch-owned ref? | No ref: Kirsch writes nothing under `refs/`. An old checkpoint can lose its object and `/undo` then refuses. | `refs/kirsch/checkpoints/<session-id>/<seq>` via `git update-ref`, with a cleanup rule for old sessions. |
| U3 | A patch whose checkpoint cannot be saved (headless too)? | Refuse the patch. | Apply it with a warning and no undo. |
| U4 | Limits (100 files, 8 MiB a file, 32 MiB a patch, 256 MiB a session, 48 KiB an event, 20 s of git) | Fixed constants; a patch over a limit is refused. | Config keys, or a larger file limit. |
| U5 | When git capture fails or times out? | Fall back to copies, silently; a timeout turns git off for the session. | Refuse the patch; or retry git every time. |
| U6 | Confirm before restoring? | Yes: a plan, a list and a `y`. | Run at once; the post-state check already means nothing but the patch's own result is overwritten. |
| U7 | How far does "changed outside Kirsch" reach? | The files of the checkpoint only, for the check and for the restore. This is **not** the more restrictive reading: a whole-tree check would refuse on any unrelated edit (the user's editor is open beside Kirsch), cannot be done at all in a non-git tree, and protects nothing `/undo` would write. | Refuse if `git status` differs anywhere (git trees only). |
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
