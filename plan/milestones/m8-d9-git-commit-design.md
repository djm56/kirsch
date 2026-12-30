# m8-d9: `git_commit` tool, design

Status: draft for review. No Go code is written by this document. The build implements it as six coding steps, 4a to 4f (section 9), each followed by its own review.

Done-when, from `milestone-8.md:41` (m8-d9):

> Commits only files touched by approved patches this session; model proposes the message, user approves; trailers `Kirsch-Session:` and `Kirsch-Model:`; never stages outside the touched set; never pushes

The row's "Owns" column is `internal/tool/git_commit.go` + tests, a `commit` approval kind, and `system_static.md` (`internal/agent/prompt/system_static.md`). O37 (`milestone-8.md:64`): "Yes, approval-gated; policies need explicit `commit = "allow"`". The acceptance line (`milestone-8.md:51`): "`git_commit` after two patches; `git log -1` shows both trailers; no stray staged files."

Decisions already made that bind this note:

- **Operator instruction of 2026-12-29** (mission brief): lanes run in parallel, each open question takes the restrictive choice and is listed (section 10), one integration PR, build only after this note is reviewed.
- **ADR 0005 leaves the door open** (`plan/adr/0005-patch-only-editing.md:43`: "a future `git commit` tool built on reviewed diffs"); no ADR changes. Its line 32 (git writes not exposed) is what this deliverable narrows, to one tool.
- **m8-d3 reserved the key** (`m8-d3-policy-file-design.md:97` and `:114`): `commit` is refused as an unknown key until m8-d9 adds it with its approval kind. Step 4b lifts that refusal and no earlier step does.
- **m8-d4 closed the shadow tool set by name** (`m8-d4-shadow-design.md`, and `kirsch-plan.md:1692` item 3: "a later `git_commit` included, is refused"). This note relies on it and adds a test.

Citations name the file and line at the head of the mission worktree (63571a6, the v0.4.0 integration branch). A merge may move a line. Where the plan text and the code disagree, the code is followed, and section 0 says where. Git behaviour is marked **documented** (git's manual or source, not run here) unless the text says it was run. Nothing was run to write this note; every statement about the code is read from it. The tests of section 8 are what turn the documented git claims into observed ones, and a claim a test could not arm is skipped by that test with a message that names it, as `m8-d5-worktree-design.md:211` does.

**Mission filter** (`milestone-8.md:8`):

- *Approval-first.* Every commit asks. No session grant, no patch level, no allowlist entry approves one (section 5). The user approves the exact message and the exact file list.
- *Patch-only editing.* The model gains one git write, a commit of files that approved patches changed. It cannot stage, branch, amend, reset, tag, push or choose a path.
- *Local-first.* No network, no new dependency, no remote. The tool cannot push (section 6).
- *Tool output as data.* Every string the card, the result and the session line show (message, paths, branch, git's own error text) is cleaned before display (section 4).

## 0. What the code does today

- **`system_static.md` says there is no commit.** `internal/agent/prompt/system_static.md:15-18`: "You do not have any git write operations: no commits, no branches, no merges, no pushes, no tags, no stashes, no resets, and no force operations." The spec repeats it (`kirsch-plan.md:348`: "no git write operations exist"). Both change in this deliverable (sections 1 and 9). `internal/agent/prompt/prompt_test.go` checks markers and stability (`:66-71`, `:149-154`), not the git sentence; a search of `internal` and `doc` finds no test or page that quotes it, except `doc/how-it-works.md:82-84` ("The model has no tool to commit, push, or write a whole file"), which step 4f rewrites.
- **There is no git write in Kirsch except the tool-less ones.** `internal/tool/git.go` holds `git_status` and `git_diff` and the helpers `RunGit` (`:480`) and `RunGitWith` (`:524`). Both build `git -C <dir> ...` with a literal binary, no shell (`:481`, `:528`), and filter the environment through `gitEnv` (`:460`), which removes the pathspec and repository variables (`:425-454`) and leaves `GIT_CONFIG_*` alone. `RunGitWith` cancels with SIGINT and kills only after a wait delay (`:524-555`). `GitStatus` already refuses a non-repository with `KindToolInputInvalid` (`:55-60`), the precedent for the refusals below. `m8-d6` runs git for its own purposes with `gitArgs` (`internal/app/checkpoint.go:224-234`): `--no-optional-locks`, `core.fsmonitor=false`, `core.hooksPath` at the null device, `commit.gpgsign=false`, and a fake identity. This deliverable copies the first three and **must not copy the last two** (sections 3.7 and 3.8). The m8-d5 design adds per-event hook switches for config-defined hooks (`m8-d5-worktree-design.md:137-145`, flag list built in `internal/workspace/worktree.go:197`, `worktreeFlags`, unexported).
- **A touched-files record exists and is the wrong shape for a commit.** `App.touchedFiles` (`internal/app/app.go:1063-1070`) is filled by `recordTouchedFilesFromDiff` (`:1232-1260`) from the `apply_patch` input, path and rename source both, cleaned with `path.Clean`, when the call returned OK in a non-shadow App (`:525-526`). It is in memory only, "a resumed session starts empty" (`:1063-1066`), cleared by `installSession` (`:2143-2146`, which `/new` reaches), not touched by `/undo`, and read only by the `/files` command (`cmd/kirsch/main.go:1316-1318`, `internal/tui/update.go:2072-2075`). It says nothing about what a file held before the patch or whether the user changed it since, which a commit needs (section 2). It is left as it is; the commit set is a second record beside it.
- **`apply_patch` is the model for an approved, undoable change.** It parses and resolves every path (`apply_patch.go:185-212`), stages, asks the approver with `Operation: policy.OperationPatch` (`:231-236`), and returns `patch rejected` as `KindPolicyDenied` on a no (`:241-247`). `tool.ApprovalRequest` (`:129-140`) carries `Operation`, `Description`, `Changes`, `Argv`, `Cwd`. A commit needs one more payload field (section 5).
- **The approval kinds are a closed pair plus the loop.** `policy.Operation` is `Unspecified`, `Command`, `Patch` (`internal/policy/policy.go:30-34`). `CanApproveForSession` and `validateGrant` switch on it (`:279-290`, `:296-310`); patches can never be granted (`:302-305`). `App.Request` switches on it to build the card text (`internal/app/app.go:4569-4578`) and derives the kind string with `kindString` (`:100-105`), which says "patch" for everything that is not a command, so a new operation would silently render as a patch card. The TUI does the same: `receiveApprovalRequest` defaults the card to `ApprovalPatch` for any other kind string (`internal/tui/update.go:825-831`), `actionRow` offers `[d] view diff` to patch cards only (`internal/tui/cards.go:358-362`), and `toolNameFor` falls through to `"run_command"` (`:366-378`). `event.ApprovalRequested.Kind` is a free string documented as `"command"`, `"patch"` or `loop` (`internal/event/event.go:94-130`).
- **A patch level approves a patch with no card, a command grant approves a command.** Both live in `RequestToolApproval`: `decidePatch` for `OperationPatch` only (`app.go:4757-4769`), `Grant` through `Resolve` for session outcomes (`:4689-4714`, which names the action `"apply_patch"` or `"run_command"` at `:4707-4711`). A commit must reach neither.
- **The headless path.** `askApproval` hands every request to `fileAnswer` when a frontend is headless (`app.go:4626-4647`). `fileAnswer` answers only command and patch and denies "an unknown kind of request" (`internal/app/approval_file.go:154-161`). The file's top-level keys are exactly `commands`, `patches`, `paths_deny` (`internal/policy/file.go:50-54`), an unknown key refuses the file (`:148`), and a file that approves no command and no patch is refused (`:170-172`). `TestEveryOperationHasAnAnswer` (`approval_file_test.go:327-351`) checks that every other operation value is denied.
- **Registration and the closed sets.** Tools are registered in `New` (`app.go:1120-1127`). A shadow run replaces every registered tool not on its six-name list with a refusing tool of the same name and schema (`internal/app/shadow.go:162-190`), and gates each call by type (`shadowAllow`, `:460-469`). The M8.5 read-only latch refuses every tool not in `readOnlyTools` (`internal/app/hooks.go:863`, refusal `:1056-1062`, used at `app.go:513`). An agent profile withholds a tool the profile does not list, and the read-only policy removes exactly `apply_patch` and `run_command` by name (`internal/agent/profile.go:53-59`, `:126-129`, `:135-148`); the built-in `review` profile lists its five read tools (`:205`). A custom `policy: read-only` profile with no `tools:` line would therefore keep any tool not named in `readOnlyRemoves`, so `git_commit` must be added there (section 1.4).
- **Hooks fire by tool name.** `fireToolEnd` switches on `"apply_patch"` and `"run_command"` (`internal/app/hooks.go:1812`, `:1820`); any other tool fires none of the four events. Nothing changes for a commit (section 5).
- **The identity of the session and the model are readable.** `App.currentSessionID` (`app.go:983-985`, set at `:1681`, `:2112`, `:2247`) and `mainEndpointConfig()` (`:2499-2505`: endpoint name plus the endpoint's configured model with the session override applied). `ActiveModelInfo` reads the same pair (`:3002-3008`).
- **A workspace can be a subfolder or a worktree.** `Detect` accepts `--workspace <dir>` with any folder of a repository (`internal/workspace/workspace.go:85-99`), so `Root` need not be the top level; `kirsch run --worktree` makes `Root` a linked worktree on a branch `kirsch/<name>` (`m8-d5-worktree-design.md:63`, `:170`) whose own checks refuse a non-top-level root (`worktree.go:53`, `:599-604`).
- **`/undo`.** `App.Undo` (`checkpoint.go:1162`) restores one checkpoint's files; the plan's `paths()` lists them (`:1296-1304`); it refuses in a headless App (m8-d6 design 7). Success is an `UndoOutcome` with an empty `Refusal`; a restore that failed part way also sets `Refusal` (`m8-d8-verify-nudge-design.md` section 1.6, citing `checkpoint.go:125-127`).

## 1. The tool

### 1.1 Surface

- **Name:** `git_commit`. File `internal/tool/git_commit.go`, type `GitCommit`, `Name()` returns it.
- **Input schema:** one field, `message`, a required string.

  ```json
  {"type":"object","properties":{"message":{"type":"string","description":"The commit message: a subject line of at most 100 characters, then optionally a blank line and a body. Do not add Kirsch-Session or Kirsch-Model lines; Kirsch adds them."}},"required":["message"],"additionalProperties":false}
  ```

  Decoded with `DecodeInput` (`internal/tool/tool.go:315-328`), so an unknown field is `tool_input_invalid` and names the field. **No `files` field:** the model cannot name, narrow or add a path (Q4). The set is whatever the approved patches changed and the checks of section 2 leave in.
- **Description** (what the model reads): "Commit the files changed by patches the user approved in this session, with the message you give. Kirsch adds the Kirsch-Session and Kirsch-Model trailers. The user approves the message and the file list first. It never stages other files, never pushes, and cannot amend or create an empty commit. Use it only when the user asked you to commit."
- **Result, success** (`OKResult(content, summary, false)`): summary `committed <12 hex> · N files`; content:

  ```
  committed <12 hex> on <branch>: <subject>
  files (N):
    M path/a.go
    A path/b.go
    D path/c.go
  not committed (M):
    path/d.go: had uncommitted changes before the first patch
  not pushed: git_commit never pushes
  ```

  Statuses are `M`, `A`, `D`. Path lists are capped at 50 lines each with a `… and K more` line. Every path and the branch name go through `textsafe.SanitizeSingleLine` (`internal/textsafe/textsafe.go:81`). The content holds no diff and no file text.
- **Errors** are `Fail(kind, ...)` with the existing kinds (`tool.go:25-40`); no new kind is added, because the kinds are the model's vocabulary and "the set is the contract" (`:22-24`). Each is worded for a model that can correct itself:

  | Case | Kind | Message starts |
  | --- | --- | --- |
  | unknown field, wrong type, bad message (section 4) | `tool_input_invalid` | the rule that failed, with the limit |
  | not a git workspace, subfolder of a repository, detached or unborn HEAD, merge, rebase, cherry-pick, revert or bisect in progress, signing configured, no identity, nothing eligible, too many files | `tool_input_invalid` (the `git_status` precedent, `git.go:55-60`) | `git_commit: <reason>; nothing was committed` |
  | user or policy said no, or the turn was cancelled during approval | `policy_denied` | `commit rejected` (as `patch rejected`, `apply_patch.go:246`) |
  | the state changed while the approval was open (section 3.5) | `tool_input_invalid` | `git_commit: <what changed> while the approval was open; nothing was committed` |
  | git failed, or the committed list differed from the approved list | `internal_error` | `git commit failed: <git's line, cleaned and cut to 200 runes>` |
  | cancelled | `cancelled` | `cancelled during git commit` (`gitFailure`'s form, `git.go:557-562`) |

  Git's own text is run through `textsafe` and cut to one line of 200 runes, as `shortText` does for checkpoint (`checkpoint.go:72-73`, `:610-620`). It never includes a path of the machine: the repository root is replaced by `.`.
- **What the model is told in the schema and description:** the one-line description above; the full rules live in `system_static.md` (1.3).

### 1.2 Registration and who gets it

- **Registered in `New`**, beside the other git tools (`app.go:1123-1127`): `a.reg.Register(&tool.GitCommit{...})`, with the workspace, the approver (`&approvalAdapter{app: a}`), the commit set (section 2.1), an identity function and the session recorder hook (section 5.6). It is registered whether or not the workspace is a repository, like `git_status`; a non-repository gets the refusal of 1.1.
- **Every agent profile that lists no tools gets it**, and a profile's `tools:` line may name it (the loader checks names against `a.reg.Names()`, `agent_profile.go:446`, so naming it needs no loader change). `readOnlyRemoves` (`profile.go:127-129`) gains `git_commit`, so the read-only policy removes it by name from a profile with no list. The built-in `review` profile is unchanged (`:205`). A careful or read-only preset already asks for every approval and forbids grants (`profile.go:113-124`); a commit asks under every preset.
- **A headless App** (`kirsch run`) registers it the same way. Its approval comes from the policy file (5.3) or is denied.

### 1.3 How the model learns of it: `system_static.md`

Section 1 of the prompt (`system_static.md:15-18`) is rewritten to:

> You edit files with patches only. You do not perform whole-file rewrites unless a patch covers the entire file. Your only git write is `git_commit`, which commits the files your approved patches changed, with a message you write and the user approves. You have no other git write operations: no staging, no branches, no merges, no pushes, no tags, no stashes, no resets, no amends and no force operations.

Section 2 gets one bullet after "Verify with run_command":

> - Commit only when the user asked you to. Call `git_commit` with a message of a subject line and, if needed, a short body. Do not write `Kirsch-Session` or `Kirsch-Model` lines; Kirsch adds them. If the commit is rejected, do not retry it with the same message; ask what to change.

The static prompt is byte-stable (`prompt_test.go:149-154`, "no date"), and the new text holds no date, no id and no path. `kirsch-plan.md:348` and §3 (the tool table, `:122-123`) are amended in step 4d (the same commit as the session line, section 5.6).

### 1.4 Where the tool lives and what it takes

`GitCommit` is a struct, not an App method, so it is testable with real repositories and a fake approver, like `ApplyPatch`:

```go
type GitCommit struct {
    WS       *workspace.Workspace
    Approver Approver                  // the same narrow interface apply_patch takes
    Set      *TouchSet                 // the commit set (section 2.1)
    Identity func() (sessionID, model string, ok bool)
    Outcome  ...                       // via WithCommitOutcome(ctx), section 5.6
}
```

`Identity` is supplied by the App: the current session id and `endpoint + "/" + model` from `mainEndpointConfig()`, `ok` false when either is empty (then the tool refuses, since a trailer must never be blank).

## 2. The touched set

### 2.1 What it is and where it lives

A new type `tool.TouchSet` (file `internal/tool/commit_set.go`; the brief lists `git_commit.go`, and the set is its own file so the tool file stays one thing), one per App, created in `New`, held by the App and by the registered `GitCommit`. It is concurrency safe (`toolExecutor.Invoke` runs on the turn goroutine; `/new` and `/undo` run on the TUI's; the same reason as `App.mu` at `app.go:1063-1070`). One entry per path, keyed by `pathkey.Key` (the folding `shadow.go:482` uses for overlap) so `A.go` and `a.go` are one entry on a case-insensitive disk, and keeping the spelling the patch used:

```go
type touchEntry struct {
    Path   string // as the patch wrote it, path.Clean'd, slash form
    Before BaseState // clean, dirty or unknown, taken before the FIRST applied patch that touched it
    After  string    // fingerprint after the LAST applied patch that touched it
}
```

Methods: `Begin(ctx, ws, paths) *PendingTouch` (reads state, writes nothing), `(*PendingTouch).Applied()` (merges into the set), `Forget(paths)`, `Reset()`, `Snapshot() []touchEntry`. A `PendingTouch` that is dropped records nothing.

### 2.2 Which paths count: applied patches only

A path enters the set when, and only when, `apply_patch` returned OK in a **non-shadow** App, the condition already used at `app.go:525`: `res.OK && c.Name == "apply_patch" && !te.app.shadow.on.Load()`. That covers every route to an applied patch (a person's approval, a patch level, a policy file), because they all end at `res.OK`, as m8-d8 section 1.2 reads the same line. It excludes:

- **rejected, denied, cancelled and failed patches** (`OK == false`), including a patch that failed after approval and may have half-written files (Q8 of m8-d8, same restrictive answer: such a path is not offered; the user can commit it by hand);
- **shadow-proposed patches**: a shadow App's `apply_patch` is replaced by `ShadowApplyPatch`, which returns OK for a proposal (`shadow_apply_patch.go:314`), and the `!shadow` half of the condition keeps it out; `git_commit` is itself refused in a shadow run (5.4);
- **a path changed by a hook** (a `patch_applied` hook that rewrites a patched file): the fingerprint is taken before hooks run (the call goes beside `:526`, before `fireToolEnd` at `:544-545`), so the hook's change shows as "changed outside Kirsch" (2.4);
- **a path changed by `/undo`** (2.5).

### 2.3 Moves, renames, deletes, creates

Both paths of a change enter: `Path`, and `OldPath` when set, exactly as `recordTouchedFilesFromDiff` reads them (`app.go:1254-1258`, from `patch.Parse`). A rename is therefore two entries: the old name will show as `D` and the new as `A`. A create is one entry (`A`), a delete one (`D`), a modify one (`M`). Which status each gets is not decided here: it is read from git at commit time (3.3), so a path created and then deleted by a second patch, or a rename source that was never tracked, simply has no change to commit and is dropped from the offer without an error.

### 2.4 Files the user also changed outside Kirsch: the restrictive choice

A file's content is committed whole; git cannot take half of a file's changes without staging by hunk, which this tool must not do. So a file that holds changes Kirsch did not make is **left out, and the result says so** (Q7):

- **Changed before Kirsch touched it.** `Begin` (called from `toolExecutor.Invoke` immediately before `apply_patch` runs, non-shadow only, at the same place as the checkpoint seam) runs one `git status --porcelain=v1 -z --no-renames --untracked-files=all` over the patch's paths as literal pathspecs. A path with any entry (modified, staged, untracked, unmerged) is `dirty`; a path with none is `clean`; any failure to ask (git missing, timeout, not a repository) is `unknown`. The `Before` state is kept from the **first** patch that touches the path and is not overwritten by later patches. A path whose `Before` is `dirty` or `unknown` is not committed: `had uncommitted changes before the first patch` or `could not tell whether it had uncommitted changes before the first patch`.
- **Changed after Kirsch's last patch.** `Applied` stores a fingerprint of each path right after the patch: for a regular file, `f:` plus the SHA-256 of its content plus the executable bit; for a missing path, `absent`; for anything else (a symlink, a directory, a file over 32 MiB), `unknown`. The commit recomputes it. A path whose fingerprint is `unknown`, or differs, is not committed: `changed after the last patch (not by Kirsch)`. A hook rewrite and an editor save both land here.
- **Residual, stated.** The `Before` read happens before the approval wait; an edit the user makes to a patched file during that wait is overwritten by the patch (m8-d6 design 2.1, "defect P1", fixed elsewhere) and is not seen as dirty. A change in the milliseconds between the commit's last check and git reading the file cannot be closed. Neither is a case of Kirsch committing a hunk the user did not see: the card shows the path and status, and the user already approved the patch that wrote it.
- **The cost, named.** A user who edits a file by hand and then asks Kirsch to continue in it will find that file left out of the commit. That is the intended trade; the alternative (Q7) is to commit the whole file with a warning.

### 2.5 After `/undo`, `/new`, resume, and a commit

| Event | Effect on the set | Where |
| --- | --- | --- |
| `/undo` succeeds (`Refusal` empty) | `Forget` the paths of the undone checkpoint (`undoPlan.paths()`, `checkpoint.go:1296`): the path leaves the set even if an earlier patch to it still stands, so it is never committed on a guess. A refusal, or a restore that failed part way, changes nothing (Q6) | `App.Undo`, beside the verify reset of m8-d8 |
| `/new` | `Reset()` | `installSession`, beside `a.touchedFiles = nil` (`app.go:2143-2146`) |
| Resume | **Not rebuilt.** The set starts empty, as `touchedFiles` does (`:1063-1066`). The session file holds sealed `applied` checkpoint lines, but not what each path held before the first patch (`Before`) in a form the set can use, and the user's tree may have changed since; a rebuild would guess. After a resume, `git_commit` says there is nothing touched in this process (Q5) | `ResumeLastSession`: no change |
| A successful commit | `Forget` the committed paths. Left-out paths stay, so a later commit of the rest is still possible | the tool, after the post-check (3.6) |
| `/model`, `/agent`, compaction | none: the set is not part of the conversation | |

`kirsch run` never resumes (`run_driver.go:632-638`, as m8-d8 section 0 cites) and has no `/undo` or `/new`, so its set only grows and shrinks by commits.

### 2.6 Why not reuse `touchedFiles`

It is shared with `/files`, whose contract is "every path an applied patch changed, de-duplicated", and it carries no state. Extending it would change what `/files` prints or add state a display list should not have. The commit set is separate; `recordTouchedFilesFromDiff` is untouched. A small shared helper that extracts the paths of a diff (`patch.Parse`, both paths) is factored out so the two records read the same paths.

## 3. Staging and commit mechanics

### 3.1 How git is invoked

Always through `tool.RunGitWith` (`git.go:524`): a literal `git`, no shell, `git -C <root>`, the filtered environment of `gitEnv` (`:460`), SIGINT on cancel then a kill after the wait delay. One helper in `git_commit.go`, `commitGit(ctx, root, sub string, args ...string)`, adds the flag list to **every** call so no call misses a flag (the m8-d5 rule, `m8-d5-worktree-design.md:137`), and refuses a `sub` that is not in a closed set (3.9). The flag list:

1. `--literal-pathspecs` (the whole call reads every pathspec as a literal, `git.go:387`'s form), `--no-optional-locks`, `-c core.fsmonitor=false` (as `gitArgs`, `checkpoint.go:224-234`, and `GitStatus`'s read-only form, `git.go:62-66`).
2. `-c core.hooksPath=<os.DevNull>` and the per-event switches `-c hook.<event>.enabled=false` for `pre-commit`, `prepare-commit-msg`, `commit-msg`, `post-commit`, `reference-transaction` and `post-index-change`, the config-defined-hook layer of `m8-d5-worktree-design.md:141-145`. A git without `hook.*` ignores the keys (observed by m8-d6 on 2.48, per m8-d5 `:145`), so on it the null path is the only layer; the hooks test (section 8, test 8) plants a configured hook only when `git version` knows the key.
3. **Not** `commit.gpgsign=false` and **not** a fake `user.name`/`user.email`, which `gitArgs` sets for `stash create` and a commit must never inherit (3.7, 3.8).

The list is a copy of the m8-d5 list, not a call into it (`worktreeFlags` is unexported in another package); a test pins the list, and the review should compare it with `worktreeFlags` (Q18 records the drift risk and the alternative, exporting one function).

### 3.2 Pathspec handling

- Every path goes after a `--` terminator, under `--literal-pathspecs`, so a leading dash (`-n`, `--amend`, `-m x`), a glob (`*.go`, `[abc]`), a magic prefix (`:(top)x`, `:!x`) and a space are each one literal name. The message goes as the value of `-m` (the next argv element is its value, never an option).
- **Compare by key, commit by git's spelling.** The set is matched against git's own entries with `pathkey.Key`; the pathspec handed to `commit` is the spelling git printed. On a case-insensitive disk a patch's `A.go` and git's `a.go` meet, and the commit names `a.go`.
- Names come from `patch.Parse`, which reads a text diff, so they are valid UTF-8 and hold no NUL. A repository's other files may have non-UTF-8 names; they never enter the set and `-z` output is read as bytes, so one cannot be mistaken for a set path. A touched path that is itself non-UTF-8 cannot arise from a diff; a test creates one at the tool level (skipped on a filesystem that refuses the name) to pin that it is committed by exact bytes.
- Pathspecs travel as arguments. Argument size is bounded by refusing more than 200 files or 64 KiB of path bytes (the `diffArgBudget` figure, `git.go:200`), with `git_commit: N files is more than the 200 this tool commits at once`. `--pathspec-from-file` would lift the limit but `RunGitWith` has no stdin; not built (Q17).

### 3.3 Which entries are eligible: one status read

After the preflight (3.4), one call: `git status --porcelain=v1 -z --no-renames --untracked-files=all -- <every path of the set>`. Each entry `XY path` is judged:

| Entry | Decision |
| --- | --- |
| no entry for a set path | nothing to commit for it: dropped from the offer (it equals HEAD, was undone, or is an untracked ignored file, which `status` does not list). The result says `no change to commit (unchanged or ignored)`; it does not try to tell the two apart (Q14) |
| exactly one column non-blank: ` M`, `M `, ` T`, `T `, ` D`, `D `, `A `, or `??` | eligible; `M` for modified or type change, `D` for deleted, `A` for added or untracked |
| both columns non-blank (`MM`, `AM`, `MD`) | **left out**: `staged and unstaged changes differ`. Committing the work tree would silently discard a partial staging the user made (Q7) |
| `U` in either column, `AA`, `DD` | the preflight already refuses a merge; if one appears anyway, the whole call is refused |
| a path under a gitlink (submodule), found beforehand with `git ls-files --stage -z` entries of mode `160000` | **left out**: `inside a submodule`. `git commit -- sub/file` is an error in git (documented), so the path is filtered before the status call, not left to fail the whole commit (Q15) |
| an entry whose path is not one of the set's (a set path that is now a directory, or a nested repository shown as `dir/`) | refuse the whole call: `git_commit: <path> is now a folder or a nested repository` |

The set, minus the left-out paths, is the **offer**. An empty offer is refused: `nothing to commit`, with each left-out path and its reason in the message. There is no empty commit and no `--allow-empty`.

### 3.4 Preflight: refuse before asking

Run in this order, all read-only, before any card is shown, so the user is never asked about a commit that would be refused:

1. `ws.IsGit`; and the workspace is the **top level** of its repository (`git rev-parse --show-prefix` is empty). A workspace below the top level is refused: pathspecs, status paths and the commit's own paths would each need translating, and the m8-d5 design refuses the same root for worktrees (`worktree.go:599-604`). The restrictive answer is to refuse (Q12).
2. Not detached: `git symbolic-ref -q HEAD` succeeds. A commit on a detached HEAD is easily lost (Q19).
3. Not unborn: `git rev-parse --verify --quiet HEAD` succeeds (Q13). The first commit of a repository is the user's.
4. No operation in progress: none of `MERGE_HEAD`, `CHERRY_PICK_HEAD`, `REVERT_HEAD`, `BISECT_LOG`, `rebase-merge/`, `rebase-apply/`, `sequencer/` exists at the path `git rev-parse --git-path <name>` names (that form follows a linked worktree's own git folder, which `GitDirs` also resolves, `workspace.go:581`). A partial commit during a merge is an error in git (documented), and a rebase's HEAD is not a branch the user chose.
5. Identity: `git var GIT_AUTHOR_IDENT` and `git var GIT_COMMITTER_IDENT` both succeed (strict mode: git refuses an identity it had to guess from the host name, documented). The author is whoever git is configured as for this user, the process environment included (`GIT_AUTHOR_*`, which `gitEnv` keeps, `git.go:456-470`). Kirsch **never** supplies a name or email, never sets `Co-authored-by`, and refuses with `git has no user.name and user.email for this repository; set them and ask again`.
6. Signing: `git config --type=bool --get commit.gpgsign` is not `true`. Signing runs `gpg` or an SSH agent through a program from config, may ask for a passphrase on the terminal Kirsch's TUI owns, and cannot be told that no prompt is possible (Q1). Refuse with `commit signing is configured; commit by hand, or turn it off for this repository`. Kirsch does **not** override it to `false`: that would write unsigned commits where the repository's rule is signing.
7. The set is non-empty after 2.5; otherwise `no files have been changed by approved patches in this session`.
8. The eligibility read of 3.3. HEAD is read once here (`rev-parse HEAD`) and kept as `head0`.

### 3.5 After the user approves, and a second look

The approval wait is unbounded in time. Immediately after it returns allow, the tool repeats 3.4 steps 1 to 6 and 3.3, and refuses, with `<what changed> while the approval was open; nothing was committed`, when: HEAD is not `head0`; the offer differs in any path, status or left-out reason from the one the card showed; or the workspace stopped being eligible. It never silently commits something other than what was approved. The residual window is one git call (milliseconds).

### 3.6 The commit itself: `git commit --only`, not a private index

**Choice: `git commit --only -m <message> -- <paths>`**, with `--no-verify`, `--cleanup=whitespace`, no `--amend`, no `--allow-empty`, no `-a`, no `--signoff`, no `--author`, no `--date`.

Why `--only` over the alternatives:

- **The user's staged work outside the set is untouched.** `commit --only` builds the commit from a temporary index that holds HEAD plus the named paths' work-tree content, then updates the real index only for those paths (documented). A file the user staged and Kirsch did not touch stays staged and out of the commit. That is the acceptance criterion "no stray staged files", and test 2 pins it with a control (a bare `git commit` would include the stray file).
- **A private index** (`GIT_INDEX_FILE` set, as m8-d6 does for `stash create`) would need `commit-tree` and `update-ref` to move the branch, and then a separate step to refresh the real index for the committed paths. That re-implements `commit`, and loses the identity rules, `reference-transaction` and `HEAD` reflog message, and the signing refusal path for free. Rejected.
- **`git add` then `git commit`** would stage into the user's index and fail open on a partial failure. Rejected for tracked paths.

One exception, forced by git: `commit --only` refuses a path "not known to git" (documented), and a file Kirsch created is untracked. For each eligible `??` path, before the commit, the tool runs `git add --intent-to-add -- <path>`, which records only the file's name in the real index. This is the only write to the index outside `commit` itself. The paths it adds are recorded in a local list; **if the commit then fails or the second look refuses, the tool runs `git reset -q -- <those paths>` and only those** (they were absent from the index before, so reset removes exactly the entry Kirsch added, and nothing of the user's). Test 5 forces a failure with a held `index.lock` and asserts the index is byte-identical afterwards. (Git writes the index through a lock file; a held lock fails the add before any change, so the rollback is a belt for a failure that comes after it.)

After the call, the tool reads `git rev-parse HEAD`. If git returned an error but HEAD moved off `head0` (a cancel that landed after the commit completed), the commit **is** treated as made, not as a failure, so the set is not left claiming a pending file that is already committed. Then `git diff-tree --no-commit-id --name-status -r -z --no-renames HEAD` lists what the commit holds; if it is not exactly the approved list, the result is `internal_error`: `commit <12 hex> was made but its file list differs from the approved list: <differences>. Review it with git show; the tool did not change it.` The tool never rewrites a commit it made.

### 3.7 Hooks: none run (Q2)

Git's own hooks (`pre-commit`, `commit-msg`, `prepare-commit-msg`, `post-commit`) are code the repository's owner configured, in a folder or at a `core.hooksPath` that can point into the tracked tree, so a patch the model wrote (approved, but for what it says it does) can change a hook script that the next `git commit` would then run, outside any command approval (the m8-d5 design makes the same point, `:140`). The restrictive choice: **no git hook runs for this commit** (the flag list of 3.1 plus `--no-verify`), and the card says so: `git hooks: not run`. The cost is real: a team that relies on a `pre-commit` linter or a `commit-msg` rule gets commits that did not pass them. The user sees the line on the card and can reject and commit by hand. `commit.template` is unused (`-m` is given), and `core.editor` never starts. Aliases cannot shadow `commit` (documented: git ignores an alias named like a built-in).

### 3.8 Author, committer, dates, signing

All from the user's git configuration and environment, as above. No `--author`, no `-c user.*`. The checkpoint's `user.name=Kirsch` (`checkpoint.go:230-231`) is for objects the user never sees and is not used here.

### 3.9 The closed set of git subcommands

`commitGit` accepts only: `rev-parse`, `symbolic-ref`, `config`, `var`, `status`, `ls-files`, `add` (only with `--intent-to-add`), `reset` (only `-q --` and paths), `commit`, `diff-tree`, `log` (read for the post-check). Anything else is a programming error that returns `internal_error` without running git. Section 6 builds the no-push proof on this set.

## 4. The message

- **Proposed by the model**, in the one `message` field. It is **not** edited by Kirsch beyond the normalisation below, so the text the user approves is the text git records plus the trailers.
- **Rules**, checked before the card, each refusing with a `tool_input_invalid` the model can act on:
  - valid UTF-8, no NUL; no control character other than `\n` and `\t`; no `\r` (a CRLF pair is read as `\n`, a lone CR refused); no Unicode format character and no U+2028 or U+2029 (the class `checkVerifyCommand` of m8-d8 section 2 refuses, so a bidi override cannot make a log line read differently from what was approved);
  - after normalisation, non-empty; the first line non-empty and at most **100 runes**; the whole at most **4096 bytes**; at most 100 lines;
  - no line that, case-insensitively, starts `Kirsch-Session:` or `Kirsch-Model:`. The model may not write the trailers; this is refused, not stripped, so the user is never approving text different from what the model sent.
- **Normalisation** (so the text on the card is the final text): trailing spaces and tabs removed from each line, leading and trailing blank lines removed, one `\n` at the end, runs of three or more newlines left as they are. `--cleanup=whitespace` is passed so git does not strip a body line that starts with `#`, and does the same normalisation a second time (idempotent).
- **Trailers appended by Kirsch, not the model, directly and not through `git interpret-trailers`.** `interpret-trailers` honours `trailer.*` config, which can run a command (documented), and re-parses the model's text. Kirsch writes, after one blank line, in its own final paragraph:

  ```
  Kirsch-Session: <session id>
  Kirsch-Model: <endpoint>/<model>
  ```

  A model message that ends in its own trailer block (`Co-authored-by:`) is not merged with ours: git reads only the last paragraph as trailers, so `%(trailers)` lists only Kirsch's two, which is what the acceptance line needs; the model's lines remain in the body (Q16). Both values are cleaned: the session id must match `[A-Za-z0-9_-]{1,64}` (else the tool refuses, since an id is Kirsch's own), and the model string keeps `[A-Za-z0-9._:/@+-]` with every other rune replaced by `_`, cut to 200 bytes. The trailer text is shown on the card exactly as written.
- **Length of what the user reads:** the full message with trailers is the first block of the card (5.2); there is no truncation, because 4096 bytes is bounded.
- **Editing in the TUI: no** (Q3). The card is approve or reject. A rejected commit returns `commit rejected` to the model, which asks the user what to change, as it does for a patch.

## 5. Approval

### 5.1 A new `commit` kind, end to end

- `policy.OperationCommit` (new, after `OperationPatch`, `policy.go:30-34`). `CanApproveForSession` returns false for it explicitly and `validateGrant` returns a new `ErrCommitGrantForbidden` for it, as `ErrPatchGrantForbidden` (`:22`, `:302-305`), so the exhaustive linters and the "never grantable" rule both hold by name, not by falling through.
- `tool.ApprovalRequest` gains `Commit *CommitProposal` (`apply_patch.go:129-140`): the final message (trailers included), the branch, the eligible files with their statuses, the left-out files with reasons, and the list `git hooks: not run`. `app.ApprovalRequest` (`app.go:79-86`) gains the same field; `RequestToolApproval` copies it (`:4773-4780`).
- `kindString` (`app.go:100-105`) returns `"commit"` for the new operation; everything else still reads `"patch"`. `event.ApprovalKindCommit = "commit"` joins `ApprovalKindLoop` (`event.go:94-96`), with the `tui` alias (`messages.go:77`) and the docblock of `ApprovalRequested` (`event.go:98-115`) amended to list it.
- **`RequestToolApproval` never auto-approves a commit**: the `decidePatch` shortcut is inside `if req.Operation == policy.OperationPatch` (`:4761`) and is not reached. Test 20 sets the patch level to `all` and shows a patch auto-approved and a commit still asking.

### 5.2 The TUI card

- New `ApprovalCommit` in `tui.ApprovalKind` (`transcript.go:145-151`); `receiveApprovalRequest` maps `"commit"` to it (`update.go:825-831`) and sets no grant scope.
- **What it shows** (all text through `SanitizeSingleLine` or `sanitizeAndSplitLines`, `update.go:836-847`): title `Commit N files to <branch>`; the detail block, in order:

  ```
  message:
    <the full message, each line indented>
    <blank>
    Kirsch-Session: ...
    Kirsch-Model: ...
  files:
    M path/a.go
    A path/b.go
  not committed:
    path/c.go: had uncommitted changes before the first patch
  git hooks: not run
  signing: not configured
  ```

  No diff and no diff stat: the diffs were each approved when the patches were. (An optional `git diff --stat` would need a second git read per commit and cannot cover untracked files; Q20.)
- **Keys:** `[y] approve`, `[n] reject`, `[d] detail`. `OffersSessionGrant` is already false for any kind but `ApprovalCommand` (`transcript.go:234-236`), so no `[a]`; `actionRow` is amended so a commit card does not offer `[d] view diff` (`cards.go:358-362`). `d` opens the content modal with the detail lines (the command card's behaviour, `update.go:1640-1645`), which is where a long message or file list scrolls. `toolNameFor` returns `git_commit` (`cards.go:366-378`; its fall-through to `run_command` is exactly the bug this avoids).
- **Session grants: not allowed** (Q8). Every commit asks. A session outcome that arrives anyway is downgraded to allow-once by the existing `Resolve` path with its notice (`app.go:4689-4701`), and `Resolve`'s `RecordScopeGranted` branch is not reached because `Grant` refuses; its action-name choice (`:4707-4711`) is not extended.

### 5.3 `kirsch run`: the approval file and `commit = "allow"`

- `internal/policy/file.go` adds the top-level key `commit` (`fileTopKeys`, `:50-54`). Its value must be the string `allow`, exactly as written, lower case; any other value or type (`"deny"`, `true`, `"ALLOW"`, a table) refuses the file with a fixed message that does not repeat the value, as `patches.level` does (`:225-229`). Absent means a commit is not approved. `File` holds `commit bool`; `FileSummary` gets `Commit bool` so the start notice of m8-d3 (`approval file loaded: ...`) says `commit allow`.
- **The "approves nothing" rule is unchanged** (`file.go:170-172`): a file whose only key is `commit = "allow"` approves no command and no patch, so no commit can ever have anything to commit, and it stays refused with the existing message (Q9).
- `FileDecider.Commit(files []string, branch string) FileAnswer` decides: deny unless `f.commit`; deny when the branch is `main`, `master`, `staging`, `development` or `develop` (the five protected names the project keeps, `m8-d5-worktree-design.md:59`; a headless run commits into a branch an operator did not choose to protect, Q9); deny when any file matches `paths_deny` (the decider's own matcher, `file.go:1251`), defence in depth since such a patch was already denied. Reasons, fixed text: `allowed by commit = "allow"`; `not approved by the approval file: commit is not allowed (the file has no commit = "allow")`; `not approved by the approval file: the branch is a protected name`; `denied by the approval file: <path> matches paths_deny`.
- `fileAnswer` (`approval_file.go:154-161`) gets a `policy.OperationCommit` case that calls it, after the same `fileHolds` checks every request gets (lock, strict profile, cancelled turn, `:163-175`). A file never returns a session verdict (`:180`). `approval.commit` carries the payload (`app.go:4547-4554`).
- With **no file**, the request is denied with source `decider` and the standing reason, and the run exits 4 through the observer's denial count (`m8-d3-policy-file-design.md:397`, `:415`). With a file that lacks the key, source `policy-file`, exit 4. Test 23.
- The approved commit is still limited by everything in section 3: the set, the left-out reasons, the trailers, no hooks. The file approves a commit; it cannot widen it.

### 5.4 Shadow mode (m8-d4)

Refused, like `run_command`. `SetShadow` replaces any registered tool not on its list with a `RefusingTool` of the same name and schema (`shadow.go:162-190`) and `shadowAllow` refuses a tool that is not one of the six forms (`:460-469`); `git_commit` is neither, so it is refused with the shadow refusal and **counted toward exit 4** (`kirsch-plan.md:1692`). Nothing in this deliverable changes `shadow.go`. A test (24) runs a shadow session that proposes patches and then calls `git_commit` and asserts the refusal, the count, the exit code and that the repository is unchanged. The commit set is never fed in a shadow run (2.2).

### 5.5 `--worktree`, the read-only latch, profiles

- **`--worktree`:** the root is the linked worktree (`m8-d5` `:170`), a top level on branch `kirsch/<name>`; the commit lands on that branch, the card names it, and the main checkout's branch, index and files are untouched (test 29 asserts the main checkout's `HEAD` and status are byte-equal after a worktree commit).
- **Read-only latch (M8.5):** `readOnlyTools` (`hooks.go:863`) is a list of what may run, so `git_commit` is refused while the session is read-only without a change (`:1056-1062`, `app.go:513`); a test pins it.
- **Agent profiles:** 1.2.

### 5.6 Hooks (M8.5), the stream and the session record

- **Kirsch hooks:** a commit fires no event. `fireToolEnd` switches on tool name (`hooks.go:1812`, `:1820`) and ignores others; the four events stay `session_start`, `patch_applied`, `command_finished`, `session_end`. `doc/hooks.md:43-46` is unchanged except one sentence in the read-only section (`:431-435`) saying a commit is refused like any tool not listed there. No new event, so no `PROGRESS.md` hook-spec change.
- **`kirsch run --json`:** the stream already carries a commit completely, with **no new event type** (Q10): `tool_started`/`tool_completed` for `git_commit` (the result content above holds the short hash), `approval_requested` with `kind: "commit"` and its `detail` lines, then `approval_granted` or `approval_denied` with the source and reason (`event.go:270-291`, `jsonfe.go:759-809`). `Kind` is a free string, so the line's schema is unchanged and the value is additive; `jsonfe`'s string scrub (`jsonfe.go:188-212`) cleans every field. m8-d11's generated schema needs no entry.
- **The session record.** One new line type `commit`, written once per commit by `Store.RecordCommit(turn int, id string, subject string, files []string)` (no return value, queued and not flushed, the form of `RecordHookRan` and `RecordNudge`, `store.go:350`, `:392`, `:402`): `{"v":1,"type":"commit","turn":4,"id":"<full object id>","subject":"...","files":["a.go","b.go"]}`. `subject` is the first message line, cleaned and cut to 200 runes; `files` is at most 200 names, each cleaned and cut to 512 bytes; no body, no trailers, no author. The tool reports what it did through a `CommitOutcome` holder put in the context with `WithCommitOutcome(ctx, *CommitOutcome)` (the `WithCommandOutcome` pattern, `tool.go:249-285`); `toolExecutor.Invoke` writes the line after the call returns OK, beside the verify handling (`app.go:532-539`), because the tool package cannot reach the Store. Resume and repair ignore the type like every type they do not list (`kirsch-plan.md:442-446`); a commit line can only follow a turn, so `HoldsNoTurns` and `HoldsOnlyChoices` need no change (the reasoning of m8-d8 section 4, `model_choice.go:106-110`). The spec §7 paragraph and a numbered amendment (next free number at build time, after `kirsch-plan.md:1687`) land **in the same commit** as the first write, step 4d, as amendment 94 requires for any new line type. The line is a record for m8-d10's export (`milestone-8.md:42`), which today would have to infer a commit from `tool.completed`, a line that carries no tool name (`session/event.go:342-348`).

### 5.7 What a commit does to the verify nudge

Nothing. m8-d8's tracker is written by `apply_patch` and `run_command` only (`app.go:525-539`); a commit is neither.

## 6. Never push

- **No code path can push.** `commitGit` accepts a closed set of subcommands (3.9), and none is `push`, `fetch`, `pull`, `remote`, `send-pack`, `receive-pack` or any other network command. Only the arguments of section 3 are ever passed; a model-controlled string appears in exactly one place, as the value of `-m`, and as pathspecs after `--` under `--literal-pathspecs`. The binary is a literal (`git.go:481`).
- **Config cannot push either.** `git commit` does not push whatever `push.*`, `branch.*.pushRemote` or `remote.*.pushurl` say; hooks, the one route by which a commit could trigger a push (`post-commit`), are off (3.7); aliases cannot shadow built-ins.
- **A test asserts the argv set** (test 14), three ways: a recording seam on `commitGit` collects every git argument list across the success, refusal and rollback paths and asserts each subcommand is in the closed set, none is `push`, and no argument is `--amend`, `--allow-empty`, `-a`, `--all`, `--author`, `--signoff` or `--no-gpg-sign`; a source scan of `git_commit.go` and `commit_set.go` asserts they contain no `"push"` literal; and an observation: a repository with a bare `origin`, `push.default`, `branch.<name>.pushRemote`, `remote.origin.pushurl` and a `post-commit` hook that runs `git push` commits through the tool, and the bare remote's refs are identical before and after. **Control:** the harness itself runs `git push` and the remote's refs change, so the observation could fail.

## 7. Both frontends: every call site

| Site | File:line (head) | Change | Frontends |
| --- | --- | --- | --- |
| The tool | new `internal/tool/git_commit.go`, `commit_set.go` | `GitCommit`, `TouchSet`, `commitGit`, message rules, `CommitOutcome`, `WithCommitOutcome` | both |
| Approval payload | `internal/tool/apply_patch.go:129-140` | `ApprovalRequest.Commit *CommitProposal` | both |
| Operation | `internal/policy/policy.go:30-34`, `:279-290`, `:296-310` | `OperationCommit`, `ErrCommitGrantForbidden` | both |
| Registration | `internal/app/app.go:1123-1127` | register `GitCommit` | both |
| Set recorded | `app.go:525-531` (next to `recordTouchedFilesFromDiff`), and before `:519` for `Begin` | `Begin` before `apply_patch` runs, `Applied` when `res.OK && !shadow`, before the hooks at `:544` | both |
| Set cleared | `app.go:2143-2146` (`installSession`) | `Reset()` | TUI only (`/new`) |
| Set after undo | `internal/app/checkpoint.go:1195` (`Undo`, with m8-d8's reset) | `Forget(plan.paths())` when `Refusal` is empty | TUI only |
| Approval request | `app.go:79-86`, `:4547-4594`, `:4757-4808` | `Commit` field, `formatCommitDisplay`, `kindString` `"commit"`, switch case, no `decidePatch` | both |
| Headless answer | `internal/app/approval_file.go:154-175` | `OperationCommit` case calling `FileDecider.Commit` | `run` |
| Policy file | `internal/policy/file.go:50-54`, `:131-174`, `:78-101` | `commit` key, `File.commit`, `FileSummary.Commit`, `FileDecider.Commit` | `run` |
| Event kind | `internal/event/event.go:94-130`, `internal/tui/messages.go:77` | `ApprovalKindCommit`, docblock, alias | both |
| TUI card | `internal/tui/transcript.go:145-151`, `update.go:825-831`, `:1633-1648`, `cards.go:347-378` | `ApprovalCommit`, mapping, detail modal, action row, `toolNameFor` | TUI |
| Profiles | `internal/agent/profile.go:126-129` | `readOnlyRemoves` adds `git_commit` | both |
| Prompt | `internal/agent/prompt/system_static.md:15-18`, `:25-27` | section 1.3 | both |
| Session line | `internal/session/event.go` (new `eventTypeCommit`), `store.go` (`RecordCommit`), `app.go:532` area | 5.6 | both |
| Stream | `internal/jsonfe/jsonfe.go` | none (no new event type; `Kind` is a free string) | `run` |
| Observer | `cmd/kirsch/run_observe.go` | none: a denial is counted by the existing `Decide` rule (`m8-d3` `:415`) | `run` |
| Shadow, latch | `internal/app/shadow.go`, `hooks.go:863` | none (closed sets already refuse it); tests only | `run` |
| `doc/` | section 9, step 4f | | |

The TUI path is `toolExecutor.Invoke` → `GitCommit.Invoke` → `approvalAdapter.Request` → `App.Request` → `askApproval` → card. The `kirsch run` path is the same chain with `askApproval`'s headless branch (`app.go:4626-4647`) answering from `fileAnswer`. One implementation of the tool serves both.

### Class check (the repository-wide tests that iterate over what this adds)

Searched `internal`, `cmd` and the check scripts at the head of the worktree; **nothing was run**. A search that finds no test is a statement about the search; `npm run check` at the end of every step is the real gate.

| New symbol | Step | Test or linter that iterates over it | Satisfied in |
| --- | --- | --- | --- |
| `policy.OperationCommit` | 4a | `exhaustive` linter: switches over `policy.Operation` with no `default`: `CanApproveForSession` (`policy.go:279`), `App.Request` (`app.go:4569`). `validateGrant` and `kindString` are `if` chains | 4a (the `app.go` case is one line in 4a) |
| `OperationCommit` through `fileAnswer` | 4b | `TestEveryOperationHasAnAnswer` (`approval_file_test.go:327-351`) skips only command and patch and expects a denial for the rest | 4b (skip `OperationCommit`, add its own rows) |
| `commit` as a top key | 4b | the m8-d3 test that pins `commit` as an unknown key (`m8-d3-policy-file-design.md:97`: a row of `TestParseFileRefuses`, found by search at build time) | 4b |
| `git_commit` in the registry | 4c | `agent_profile_test.go:155-163` (the full tool list and the per-profile offered lists), `shadow_test.go:219-222` and `:316` (the type map of a shadow registry), `tool/tools_test.go:598` (the read-tool list), `agent/profile_test.go:17` (`realTools`) and `:159` | 4c |
| `ApprovalCommit` | 4b | `receiveApprovalRequest` default, `actionRow`, `toolNameFor`, `openDetail` (`update.go:1633-1648`, `exhaustive` switch over `ApprovalKind`) | 4b |
| `event.ApprovalKindCommit` | 4b | `messages_alias_test.go:56-57` pins the alias of `ApprovalKindLoop` and gets a twin | 4b |
| session line type `commit` | 4d | no test enumerates the `eventType*` constants (m8-d8 section 9 table) | 4d |
| prompt text | 4c | `prompt_test.go` markers and stability | 4c |

## 8. Tests

Real git repositories in `t.TempDir()` for every tool test: a helper `newRepo(t)` runs `git init`, sets `user.name`, `user.email`, `commit.gpgsign=false` and `core.hooksPath` unset **in the repository**, makes one commit, and returns the root and a `*workspace.Workspace`. The process `HOME` and `XDG_CONFIG_HOME` are set to empty temp folders so the developer's own git config cannot leak in, and `GIT_CONFIG_NOSYSTEM=1`. A fake `Approver` records the request and returns a scripted decision. Each test lists what it pins and its **control**, the case that must be able to fail.

**Step 4a, `internal/tool` (and `internal/policy`):**

1. `TestGitCommitTwoPatches`: two patches modify `a.txt` and add `b.txt` (recorded through `Begin`/`Applied` as the executor does); one `git_commit`; `git log -1 --format=%B` ends with exactly the two trailers; `git status --porcelain` is empty for both files. Control: the same call with `Identity` returning `ok=false` is refused and HEAD does not move.
2. `TestGitCommitNoStrayStaged`: `other.txt` staged by the user, `loose.txt` modified and unstaged; set is `{a.txt}`. After the commit `git diff --cached --name-only` is `other.txt`, `git diff-tree` of the commit lists only `a.txt`, `loose.txt` is still modified. Control: a plain `git commit -m x` in a copy of the same repository commits `other.txt` (the test proves the stray file would have been taken).
3. `TestGitCommitOutsideChanges`: (a) `a.txt` was modified by the user before the first patch (`Begin` sees it): not committed, reason `had uncommitted changes before the first patch`; (b) `b.txt` edited by the user after the patch: not committed, `changed after the last patch`; (c) `c.txt` patched and untouched: committed. A second patch to `a.txt` does not turn its `Before` clean. A `Before` of `unknown` (git unavailable) is left out. Control: (c).
4. `TestGitCommitRename`: tracked `old.go` renamed to `new.go` by one patch (both entries). The commit, read with `--no-renames`, holds `D old.go` and `A new.go`; the tree is clean. Control: a patch that touches only `new.go` of an untracked file leaves `old.go` untouched.
5. `TestGitCommitNewFilesAndRollback`: an untracked file and a deleted tracked file commit together. Then, with `.git/index.lock` created beforehand, the same call fails and afterwards the index file is byte-identical to before, `git ls-files` does not list the new file, HEAD is unmoved, and the set still offers both. Control: without the lock it commits.
6. `TestGitCommitOddPaths`: files named `-n`, `--amend`, `-m x`, `a b.txt`, `*.go`, `[abc].txt`, `:(top)x`, `:!x`, a name with a newline, and a non-UTF-8 name (skipped where the filesystem refuses it). Each is committed by exact name; bystander files `a.go` and `a.txt` are not. Control: the same call with `--literal-pathspecs` removed through the argument-list seam commits a bystander.
7. `TestGitCommitRefusals`: not a repository; workspace below the top level; detached HEAD; unborn HEAD; `MERGE_HEAD`; `CHERRY_PICK_HEAD`; `rebase-merge/`; a path in a submodule (that path is left out and the rest commits; with only submodule paths, refused); no identity (`user.useConfigOnly=true`, empty `HOME`); `commit.gpgsign=true`; empty offer; more than 200 files. Each refusal leaves HEAD and the index bytes unchanged and writes no `.git/index.lock`. Control: a clean repository commits.
8. `TestGitCommitRunsNoHook`: `pre-commit`, `prepare-commit-msg`, `commit-msg` and `post-commit` in `.git/hooks`, each writing its own marker; then again from a tracked folder named by `core.hooksPath`; then a `hook.<name>.command` for `pre-commit` and `post-commit` when `git version` knows the key. After a commit through the tool **no marker exists**. Controls, one per hook, each proving it is armed: a plain `git commit` in a copy writes the marker (a hook that is not armed on the build's git is reported and not counted, as m8-d5 test 3).
9. `TestGitCommitMessageRules`: a table of refusals (a control byte, NUL, a bidi override, U+2028, a lone CR, invalid UTF-8, empty, blank first line, a 101-rune subject, a 4097-byte body, 101 lines, `kirsch-session: x` and `Kirsch-Model:` lines in any case) and of normalisations (CRLF, trailing spaces, extra leading and trailing blank lines) with the exact expected text. A message starting `-`, `--amend` or `#` is committed verbatim. Control: a plain two-line message passes.
10. `TestGitCommitTrailers`: the exact two lines, in their own final paragraph, readable by `git interpret-trailers --parse`; an endpoint or model holding a space, a newline or an escape is cleaned to `_`; a model message ending in `Co-authored-by:` keeps its line in the body and ours is still the parsed trailer block; a session id outside `[A-Za-z0-9_-]{1,64}` is refused. Control: the byte string recorded by git equals the string shown on the approval request (test 13).
11. `TestGitCommitApprovalDenied`: the approver says no, then says cancelled. Result `policy_denied` and `commit rejected`; HEAD, the index bytes and the work tree are unchanged; no intent-to-add entry remains. Control: allow commits.
12. `TestGitCommitStateChangesDuringApproval`: a hook in the fake approver (run between request and answer) in turn: edits a set file; moves HEAD with a plain commit; stages another file; starts a merge. Each yields `tool_input_invalid` naming what changed and **no commit**. Control: no change commits.
13. `TestGitCommitApprovalRequest`: the request carries `OperationCommit`, the exact final message with trailers, the branch, the files with statuses, the left-out files with reasons, and `git hooks: not run`; a request is made exactly once per call; the message git records is byte-equal to the one in the request.
14. `TestGitCommitNeverPushes`: section 6, all three parts and the control.
15. `TestGitCommitPostCheck`: a seam makes the commit hold an extra file: `internal_error` with the short hash and the differences, and the tool made no further git write. Control: the normal case.
16. `TestGitCommitCancelledAfterCommit`: a seam cancels the context after git commits: HEAD moved, so the result is success and the set drops the files. Control: a cancel before the commit leaves the set intact and no commit.
17. `TestGitCommitIsNotRepeatable`: a second call right after a success is `nothing to commit`; after a new patch, offered again. No `--amend` ever appears in any argv.
18. `TestTouchSet`: `Begin`/`Applied`/`Forget`/`Reset`; a dropped `PendingTouch` records nothing (a failed patch); the first `Before` is kept; fingerprints (regular, executable bit, absent, symlink, directory, over the cap, unreadable); `A.go`/`a.go` are one entry on a folding key; concurrent use under `-race`. Control: a second patch changes `After` and not `Before`.
19. `TestGitCommitFlagList`: the exact flag list of 3.1 is on every recorded argument list; a subcommand outside the closed set is refused without running git. Control: `commit` and `status` are allowed.
20. `TestOperationCommitIsNeverGrantable` (policy): `CanApproveForSession(OperationCommit)` is false; `Grant(OperationCommit, ...)` returns `ErrCommitGrantForbidden`. Control: a command grant works.

**Step 4b, `internal/app`, `internal/policy`, `internal/tui`, `internal/event`:**

21. `TestCommitApprovalNeverAutoApproves` (app): with the patch level `all`, a patch approves with no card and a commit still sends `ApprovalRequestedMsg{Kind: "commit", CanApproveForSession: false}` with no grant scope; `Resolve` with a session outcome is downgraded to allow-once with the notice and **no** `scope_granted` line is written. Control: the patch at the same level is auto-approved.
22. `TestFileCommitKey` (policy): `commit = "allow"` parses; `"ALLOW"`, `"deny"`, `true`, `1`, a table and a duplicate key each refuse the file without repeating the value; a file whose only key is `commit` is refused as approving nothing; the summary reports it. `FileDecider.Commit`: no key denies with the fixed reason; key and `kirsch/t1` approves; each of the five protected branch names denies; a file under `paths_deny` denies. Control: the same call with the key set approves. The m8-d3 row that pinned `commit` as unknown is changed, with its own control that `comit` still is.
23. `TestEveryOperationHasAnAnswer` (changed): `OperationCommit` is answered by the commit branch; every other value is still denied; the lock-not-held, strict-profile and cancelled-turn denials apply to a commit as to a patch.
24. `TestApprovalCommitCard` (tui): a `commit` request renders the title, the message block, the files, the left-out block and `git hooks: not run`; the action row is `[y] approve   [n] reject   [d] detail`, with no `[a]` and no `[d] view diff`; pressing `a` leaves the approval pending; `d` opens the detail modal; the resolved line names `git_commit`; escape sequences and newlines in the message and in a path render as neither. Control: a command card still offers `[a]`.
25. `TestApprovalKindCommitAlias`: `tui.ApprovalKindCommit == event.ApprovalKindCommit == "commit"`.

**Step 4c, `internal/app`, `internal/agent`, prompt:**

26. `TestCommitSetLifecycle` (app): a patch that is approved and applied enters; rejected, denied by policy, failed to stage and failed after approval do not; a shadow App's OK proposal does not; `/new` clears; a resumed session starts empty and `git_commit` says there is nothing; `/undo` success forgets the undone paths and a refused or part-failed undo keeps them; a `patch_applied` hook that rewrites the file makes it `changed after the last patch`; a successful commit drops the committed paths and keeps the left-out ones. Control: the applied patch is offered.
27. `TestGitCommitProfilesAndLatch`: the read-only policy removes `git_commit` by name from a profile with no list; `review` is unchanged; a `tools:` line may name it; a careful profile asks; the read-only latch refuses it with the latch text. Control: the default profile offers it. The tool-list expectations named in the class check are updated here.
28. `TestShadowRefusesGitCommit`: shadow run, patches proposed and approved, then `git_commit`: the shadow refusal, counted, repository unchanged, set empty. Control: the same session without `--shadow` commits.
29. `TestGitCommitInWorktree` (app, a real linked worktree): the commit lands on `kirsch/<name>`; the main checkout's `HEAD`, index and status are byte-equal before and after. Control: the worktree's own `HEAD` moved.
30. `TestGitCommitFiresNoKirschHook`: a configured `patch_applied` and `command_finished` hook does not run for a commit. Control: it runs for an `apply_patch` in the same session.
31. `TestSystemPromptGitCommit`: the static prompt says `git_commit` is the only git write, still lists no push, branch, merge, tag, stash, reset, amend and force, says to commit only when asked, holds no `Kirsch-Session` value and is byte-stable. Control: the old sentence "no commits" is gone.

**Step 4d, `internal/session`:**

32. `TestCommitSessionLine`: after a commit the file holds one `commit` line with the turn, the full id, the subject and the files; it comes after the `tool.completed` of the call; subject and names are cleaned and capped; no body, no trailer, no author. A failed or rejected commit writes none. Resume and repair ignore it, and `HoldsNoTurns` and `HoldsOnlyChoices` are false for a file that holds turns and a `commit` line. Control: an unknown type `zzz` is treated the same way.

**Step 4e, `cmd/kirsch` (the fake model of `run_approve_e2e_test.go`, `newE2E`):**

33. `TestRunCommitNeedsTheKey`: patch approved by the file, then `git_commit`; (a) no file: exit 4, `approval_denied` source `decider`, HEAD unchanged; (b) a file without the key: exit 4, `approval_denied` source `policy-file`, HEAD unchanged; (c) with `commit = "allow"` and `--worktree`: `approval_granted`, one commit on the worktree branch with both trailers, exit 0, the stream's event types are those of `TestRunNoHooksUnchanged` plus the approval and tool lines and **no `commit_made` or other new type**. Control: (c) against (a) and (b).
34. `TestRunCommitProtectedBranch`: the same file in a run on `main` (no worktree): denied with the protected-branch reason, exit 4. Control: `--worktree` makes it approve.
35. `TestAcceptanceTwoPatchesOneCommit`: the milestone's acceptance line, end to end with a stray staged file: two patches, `git_commit`, `git log -1` shows both trailers, `git diff --cached --name-only` is the stray file only.

**Step 4f:** docs; no test requires them (the doc tests read `usage.md` for slash commands and highlights only, as m8-d8 section 9 found), so the check is `npm run check` and the review.

## 9. Build split

Each step is reviewed on its own before the next starts, and **each step leaves `npm run check` green on its own** and leaves Kirsch's behaviour unchanged for a user until 4c registers the tool. No step relies on a later one to satisfy a test, a linter or a doc check (the class check of section 7).

- **4a. The tool, the set, the operation.** `internal/tool/git_commit.go`, `internal/tool/commit_set.go`, `internal/policy/policy.go` (`OperationCommit`, `ErrCommitGrantForbidden`, the two switch cases), the one-line `case policy.OperationCommit:` in `App.Request`'s switch (`app.go:4569`) because the `exhaustive` linter fails it the moment the constant exists, and tests 1 to 20. The tool is not registered and nothing calls it. Behaviour of the program: none.
- **4b. The approval kind, both frontends.** `event.ApprovalKindCommit` and its docblock, `tui` alias, card kind and rendering, `policy.File` `commit` key and `FileDecider.Commit` and the summary, `fileAnswer` case, `App.Request` display, `kindString`, `approval.commit`, `tool.ApprovalRequest.Commit`. Tests 21 to 25, and the changed existing tests (`TestEveryOperationHasAnAnswer`, the m8-d3 `commit`-unknown row). With no registered tool, no commit request can arise, so the new paths are exercised by tests that call `App.Request` directly.
- **4c. Wiring and the prompt.** Register the tool in `New`, create the `TouchSet`, `Begin` and `Applied` in `toolExecutor.Invoke`, `Reset` in `installSession`, `Forget` after `Undo`, the identity function, `readOnlyRemoves`, `system_static.md`, and the updated tool-list expectations of the class check. Tests 26 to 31. After this step a user can commit.
- **4d. The session line and the spec.** `session.eventTypeCommit`, `Store.RecordCommit`, `CommitOutcome` and its write in `toolExecutor.Invoke`, and the §7 paragraph, the §3 tool-table row, the amended `kirsch-plan.md:348` sentence and the numbered amendment in `plan/spec/kirsch-plan.md`, **in the same commit**. Test 32.
- **4e. End-to-end.** `cmd/kirsch` tests 33 to 35. No production behaviour changes in this step.
- **4f. Docs and plan.** `doc/usage.md` (a "Committing" subsection near "Patches", `:1631`, and the approval-model text at `:1571`, saying: when the model may call it, that every commit asks, no `[a]`, what the card shows, what is left out and why, that hooks are not run and signing refuses, that it never pushes, and the `kirsch run` key), `doc/how-it-works.md:82-90` (the sentence "The model has no tool to commit" and the table row), `doc/hooks.md:431-435` (one sentence), `CHANGELOG.md` (bullets under the single `## [Unreleased]`, never a second heading), `plan/milestones/milestone-8.md:41` (an "amended" note in the style of row 40) and the m8-d11 note (no new event type; the policy file's `commit` key is for `doc/headless.md`, which does not exist yet: no page documents the approval file today, a search of `doc/` for `paths_deny` finds none), `plan/PROGRESS.md` at merge. No tick in the master checklist. `doc/configuration.md` is unchanged (no config key is added). `doc/wiki/` is a release-prep item, as m8-d8 says.

## 10. Open questions, restrictive defaults

**The reading of "restrictive" used here** (stated once, so the operator can overturn any default by naming its row): the operator's instruction is that each open question takes the restrictive choice. For a commit that means two things. First, **nothing the user did not see is committed**: a file with changes Kirsch did not make is left out, a mismatch between the approved and the committed list is an error, and the card shows the exact message and file list. Second, **everywhere else the tool does less**: no code runs on commit (no hooks, no signing program), no grant, no editing, no model choice of paths, no push, no event beyond the existing ones.

| ID | Question | Default taken | Other way |
| --- | --- | --- | --- |
| Q1 | `commit.gpgsign=true` configured | Refuse, with a line telling the user to commit by hand or turn it off for the repository. Kirsch neither signs nor overrides signing off | Let git sign with no terminal and fail if gpg cannot; or add an `--no-gpg-sign` path the user approves on the card |
| Q2 | Git's own hooks | None run (null `core.hooksPath`, per-event switches, `--no-verify`); the card says so | Run `pre-commit` and `commit-msg`, accepting that a patch can edit a tracked hook script |
| Q3 | Edit the message in the card | No: approve or reject | An edit key that returns the edited text to the tool, which re-validates and re-shows it |
| Q4 | Can the model name the files | No `files` input; the whole eligible set | An optional `files` that may only narrow the set |
| Q5 | Resume | The set is not rebuilt; after a resume nothing is touched in this process | Rebuild from sealed `applied` checkpoint lines with fingerprints, and treat `Before` as unknown |
| Q6 | After `/undo` | The undone paths leave the set, even when an earlier patch to a path still stands | Keep the paths and let the fingerprint check leave them out |
| Q7 | A file with changes Kirsch did not make (before the first patch, after the last, or staged differently) | Left out, with the reason in the card and the result | Commit the whole file with a warning; or refuse the whole commit |
| Q8 | Session grants and a patch level for commits | None: every commit asks | A session grant of `git_commit` for a stated number of commits |
| Q9 | `kirsch run` with `commit = "allow"` | Approves only off the five protected branch names and only for paths outside `paths_deny`; a file that has only `commit` stays refused as approving nothing | Approve on any branch; or a `commit_branches` key; or let `commit` alone count as approving something |
| Q10 | A `commit_made` event on the stream | None: `tool_completed`, the approval lines and the session line carry it | A new event type with the id, subject and files, added to `jsonfe.Types` and m8-d11's schema |
| Q11 | Is the `commit` session line flushed | No: queued, like `nudge` and `hook_ran`; a crash between the commit and the next flush can lose the line, never the commit | A flushing form that returns an error into the turn |
| Q12 | A workspace below the repository top level | Refuse | Pass `--relative`-style translation for paths and statuses |
| Q13 | The first commit of a repository (unborn `HEAD`) | Refuse | Allow it, with `--only` replaced by adding the paths |
| Q14 | A set path that is ignored | Not committed (it has no status entry), and the result says `unchanged or ignored` | Refuse the whole commit naming it, so an ignored patched file is never silent |
| Q15 | A set path inside a submodule | Left out, `inside a submodule` | Refuse the whole commit |
| Q16 | A model message that ends in its own trailers | Kirsch's trailers are always a separate last paragraph | Merge into one block, which makes git list the model's trailers as well |
| Q17 | Size limits | At most 200 files and 64 KiB of path bytes per commit; message 4096 bytes, subject 100 runes, 100 lines | `--pathspec-from-file` with a stdin helper in `RunGitWith`, no file cap |
| Q18 | The hook flag list | A copy of m8-d5's, pinned by a test | Export one function from `internal/workspace` and use it from both |
| Q19 | Detached `HEAD` | Refuse | Allow, naming the commit's loss risk on the card |
| Q20 | `git diff --stat` on the card | Not shown; file list and statuses only | A stat line for tracked paths, computed with the same flags |

## 11. What is not in this deliverable

- No other git write: no `git_add`, branch, amend, reset, stash, tag or push, and no `files` input.
- No hook of Kirsch's own for a commit, and no change to the four events or `doc/hooks.md` beyond one sentence.
- No config key; the only new file key is `commit` in the approval file.
- No change to the verify nudge, the checkpoint format, the shadow list or the read-only list (the latter two refuse by being closed).
- No `doc/headless.md` (m8-d11).
- No push, and no code path that could, by design (section 6).
