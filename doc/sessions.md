# Sessions, checkpoints and `/undo`

This page is the reference for two things: the checkpoint Kirsch saves before each patch it applies, and `/undo`, the slash command that puts a patch's files back. It also maps where every other session topic is written down. It moves nothing out of [`usage.md`](usage.md), which keeps its text on exporting a session, resuming one and the slash commands.

## Where the other session topics are documented

| Topic | Where |
| --- | --- |
| Starting a session, `kirsch resume` and `kirsch --new` | [Starting it](usage.md#starting-it) |
| Listing sessions and exporting one as Markdown | [Exporting a session](usage.md#exporting-a-session) |
| A session of a worktree, and finding it again | [Working in a worktree](usage.md#working-in-a-worktree) |
| What a resume restores of an agent profile | [What is recorded, and what resume restores](usage.md#what-is-recorded-and-what-resume-restores) |
| Compacting a long session | [Compaction](usage.md#compaction) |
| Capping what a session spends | [Capping what a session spends](usage.md#capping-what-a-session-spends) |
| The session a `kirsch run` leaves behind | [After the run](headless.md#after-the-run) |
| The settings of a session | [`[session]`](configuration.md#session) |
| The one-row entry for `/undo` | [Slash commands](usage.md#slash-commands) |

## Checkpoints

A checkpoint is the state of every file a patch is about to change, saved just before the patch is applied and sealed just after. Each applied `apply_patch` call takes one, in the interface and in a `kirsch run` alike. A patch that is denied, cancelled, fails to parse, resolve or stage, or is only proposed by a `--shadow` run never reaches the point where a checkpoint is taken, so it has none.

**What is saved.** For each file the patch touches, Kirsch records whether it existed, its permission bits and where its old content can be read back from. A rename touches two files, the old path and the new path. A created file has no old content, and a deleted one has no new state. The session file holds paths, permission bits, SHA-256 digests and git object ids, never file content. After the patch is applied, a second record holds the state the patch left. That second record is what `/undo` compares the tree with before it restores anything. The one other comparison is against the old state of a checkpoint that was never sealed, to decide whether to skip it ([Which checkpoint](#which-checkpoint)).

**Where the old content comes from.** In a git workspace Kirsch asks git to save the working-tree content of the tracked files as objects (`git stash create`, run against a private copy of the index), and reads a file's old content back by its object id when git holds it exactly. A file git does not hold exactly, such as an untracked or an ignored file, is copied into a folder named `<session id>.checkpoints`, beside the session file and outside the workspace. Outside git every touched file is copied. The git calls write loose objects into the repository. They take no index lock, and they change neither the index, nor `HEAD`, nor a branch, nor the stash list. Git can still run what your own configuration names: a clean filter runs while git hashes a file and can write wherever it is set up to, and Kirsch cannot rule that out.

**Limits.** A patch over a limit is refused, not clipped, and nothing is applied. The refusal text starts `patch not applied: could not save a checkpoint:`, so a program reading the output of `kirsch run` can tell it from a conflict or a denial.

| Limit | Value |
| --- | --- |
| Files in one checkpoint | 100 |
| One file copied into the copy folder | 8 MiB |
| All the files copied for one patch | 32 MiB |
| All the copies of one session | 256 MiB |

The three byte limits count only copied files, not files git holds. A patch to a path that is not a regular file, such as a symbolic link, is refused too.

## Undoing a patch

`/undo` restores the files the last applied patch changed. It takes no argument (`/undo x` shows the hint `/undo takes no arguments`). It is refused while a turn is running, and it is available in the interface only.

### Which checkpoint

`/undo` picks the checkpoint with the highest number that is sealed and not yet undone. The search stays inside the current session: after `/new` there is nothing to undo until a patch is applied. A resumed session keeps its checkpoints and numbers on from where it ended.

A checkpoint that was never sealed is one whose patch failed with a clean rollback, or whose result Kirsch never recorded. When every file of it still holds its old state, it is skipped as abandoned. Otherwise `/undo` refuses, because Kirsch cannot tell what the patch left.

With no checkpoint, or with every one already undone, the reply is `nothing to undo: no patch has been applied in this session` or `nothing to undo: every patch of this session has been undone`.

### What it checks first

Before it shows anything, `/undo` checks every file of the checkpoint, and it checks them all again after you confirm. It judges each file by existence, permission bits and content, never by modification time, so a `touch` is not a change. Each file must still be exactly what the patch left, and every old content must still be readable. It cannot say who changed a file: an editor, a `git checkout`, a command the model ran and a `patch_applied` hook all look the same, and all make `/undo` refuse. A change to a file the patch did not touch is not read and is not part of it.

### What "restores" means

`/undo` changes only the files of the checkpoint, and does one of three things to each.

- A file that existed before and after is replaced with its old content and old permission bits. This covers a modification and a change of mode alone.
- A file that existed before and is gone now is written again at its path. This covers a deletion and the old path of a rename.
- A file that did not exist before and exists now is removed. This covers a creation and the new path of a rename.

The files are staged beside their targets and swapped in, and each replaced file is checked once more against what the patch left. If a step fails, the swaps already made are undone. When that finishes, the refusal says `every file is as it was`. When it cannot finish, the reply is `undo failed part way; these files may be inconsistent:` with the list. A file that appears at a path the patch deleted since the check is not overwritten where the file system supports hard links, because a hard link makes the path only if nothing is there. Where it does not, an existence check and a rename stand in, and a file that appears between the two can be overwritten.

### The confirm, and what you see

`/undo` lists the files (up to eight, then `and N more`) and asks `Undo the last patch (N files)?`. Press `y` to go on. `n` or Esc cancels with `undo cancelled`, and nothing changes. While the undo runs, a prompt cannot be sent, Esc does not stop it, and `/new` is refused. The success notice reads `undid the last patch: restored N files`, then the list, then `the model has not been told`.

### Repeated `/undo`

Each `/undo` undoes one checkpoint, so a second one undoes the patch before the last, after the same checks against its own checkpoint. After the first undo, a file that both patches changed holds what the earlier patch left, which is exactly what the earlier checkpoint expects.

### What it refuses

A refusal reads `cannot undo: <reason>. Nothing was changed.` The reasons are these.

- `undo is not available in a headless run`.
- `the session file could not be flushed: <error>`.
- `git is not available to compare the files of the last patch`, said for a checkpoint that was never sealed.
- `cannot stage <path>: <error>`, when a file's old content cannot be written beside its target before any swap.
- `a turn or another operation is running`.
- `another Kirsch is running in this workspace`, or `this Kirsch does not hold the workspace lock`. A second Kirsch could be patching the same tree.
- `a patch is being applied`.
- `a tool call or its hook is still running`. It is said also while a patch waits at its approval card and while no hook has started yet.
- `Kirsch is exiting`.
- A file changed after the patch: the refusal names up to three paths, then `and N more`, and says `/undo restores only a result that is unchanged since the patch`.
- A path that no longer resolves to the same place inside the workspace, or a folder that is gone.
- An earlier version that is gone: `git no longer holds the earlier version of <path>`, or `the saved copy of <path> is missing or damaged`.
- The checkpoint records in the session file are inconsistent, or the last patch has no completion record.
- The last patch renamed a file only by case, which `/undo` does not handle.
- A step of the swap failed: `<path> changed while it was being restored`, or `cannot back up`, `cannot recreate` or `cannot restore` with the path. The swaps already made are undone and the reason ends `every file is as it was`. When they cannot all be undone, the reply is the `undo failed part way` one above instead.
- The session or the last patch changed between the list and your `y`: run `/undo` again.

One unreadable source refuses the whole undo; a checkpoint is never restored in part.

### What it does not do

- There is no redo. Once a patch is undone, apply it again or ask for it again.
- There is no `/undo <n>`. It undoes the last patch that is not undone, and goes back one patch at a time.
- It never creates or removes directories. The patch did not, and a missing folder refuses the undo.
- It does not restore setuid, setgid or sticky bits, or file times.
- It does not tell the model. The model still believes its patch is in place, and its next patch to the restored files may fail with `patch_conflict`. The session keeps the conversation as it was.
- It runs no hook, and it is not a model tool, so no approval setting or read-only state stops it.
- There is no `kirsch undo` command, and no undo in `kirsch run`.

### In a headless run

A `kirsch run` has no slash commands. Its checkpoints are taken and written to the session file like any other, but nothing in the run can use them. The undo itself refuses on a headless run, with `undo is not available in a headless run`, as a second guard behind the missing command.

### A custom command named `undo`

`/undo` is built in, and a built-in command wins over a custom one ([Precedence](usage.md#precedence)). A file `undo.md` in a commands folder is skipped when the commands load, with a warning that says `is already taken by built-in /undo`. Rename the file to use it.

### After the undo

A successful `/undo` also clears the count behind the verify note ([Verify before done](usage.md#verify-before-done)) and takes the restored files out of what `git_commit` offers ([Committing](usage.md#committing)).
