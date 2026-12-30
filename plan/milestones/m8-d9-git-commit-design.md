# m8-d9: `git_commit` tool, design

Status: draft for review, revision 1 (section 12 lists what changed and why). No Go code is written by this document. The build implements it as six coding steps, 4a to 4f (section 9), each followed by its own review.

Done-when, from `milestone-8.md:41` (m8-d9):

> Commits only files touched by approved patches this session; model proposes the message, user approves; trailers `Kirsch-Session:` and `Kirsch-Model:`; never stages outside the touched set; never pushes

The row's "Owns" column is `internal/tool/git_commit.go` + tests, a `commit` approval kind, and `system_static.md` (`internal/agent/prompt/system_static.md`). O37 (`milestone-8.md:64`): "Yes, approval-gated; policies need explicit `commit = "allow"`". The acceptance line (`milestone-8.md:51`): "`git_commit` after two patches; `git log -1` shows both trailers; no stray staged files."

Decisions already made that bind this note:

- **Operator instruction of 2026-12-29** (mission brief): lanes run in parallel, each open question takes the restrictive choice and is listed (section 10), one integration PR, build only after this note is reviewed.
- **ADR 0005 leaves the door open** (`plan/adr/0005-patch-only-editing.md:43`: "a future `git commit` tool built on reviewed diffs"); no ADR changes. Its line 32 (git writes not exposed) is what this deliverable narrows, to one tool.
- **m8-d3 reserved the key** (`m8-d3-policy-file-design.md:97` and `:114`): `commit` is refused as an unknown key until m8-d9 adds it with its approval kind. Step 4b lifts that refusal and no earlier step does.
- **m8-d4 closed the shadow tool set by name** (`m8-d4-shadow-design.md`, and `kirsch-plan.md:1692` item 3: "a later `git_commit` included, is refused"). This note relies on it and adds a test.

Citations name the file and line at the head of the mission worktree (63571a6, the v0.4.0 integration branch). A merge may move a line. Revision 1 re-read every line it cites, or adds, against that same code. Where the plan text and the code disagree, the code is followed, and section 0 says where. Git behaviour is marked **documented** (git's manual or source, not run here) unless the text says it was run. Nothing was run to write this note; every statement about the code is read from it. The tests of section 8 are what turn the documented git claims into observed ones, and a claim a test could not arm is skipped by that test with a message that names it, as `m8-d5-worktree-design.md:211` does.

**Mission filter** (`milestone-8.md:8`):

- *Approval-first.* Every commit asks. No session grant, no patch level, no allowlist entry approves one (section 5). The user approves the exact message and the exact file list.
- *Patch-only editing.* The model gains one git write, a commit of files that approved patches changed. It cannot stage, branch, amend, reset, tag, push or choose a path.
- *Local-first.* No network, no new dependency, no remote. The tool cannot push (section 6).
- *Tool output as data.* Every string the card, the result and the session line show (message, paths, branch, git's own error text) is cleaned before display (section 4).

## 0. What the code does today

- **`system_static.md` says there is no commit.** `internal/agent/prompt/system_static.md:15-18`: "You do not have any git write operations: no commits, no branches, no merges, no pushes, no tags, no stashes, no resets, and no force operations." The spec repeats it (`kirsch-plan.md:348`: "no git write operations exist"). Both change in this deliverable (sections 1 and 9). `internal/agent/prompt/prompt_test.go` checks markers and stability (`:66-71`, `:149-154`), not the git sentence; a search of `internal` and `doc` finds no test or page that quotes it, except `doc/how-it-works.md:82-84` ("The model has no tool to commit, push, or write a whole file"), which step 4f rewrites. The sentence is narrower than the truth: `run_command` can already run `git commit` or `git push` when the user approves, a policy allows it, or a session grant covers it (`doc/how-it-works.md:83-90`). Section 1.3 and step 4f say "no other git write tool", not "no git write", for that reason.
- **There is no git write in Kirsch except the tool-less ones.** `internal/tool/git.go` holds `git_status` and `git_diff` and the helpers `RunGit` (`:480`) and `RunGitWith` (`:524`). Both build `git -C <dir> ...` with a literal binary, no shell (`:481`, `:528`), and filter the environment through `gitEnv` (`:460-470`), which removes only the pathspec and repository variables (`:425-454`) and **keeps every other `GIT_*` variable**, among them `GIT_CONFIG_PARAMETERS`, `GIT_CONFIG_COUNT`, `GIT_CONFIG_KEY_<n>`, `GIT_CONFIG_VALUE_<n>`, `GIT_EXEC_PATH`, `GIT_TRACE*`, `GIT_AUTHOR_*`, `GIT_COMMITTER_*`. `RunGitWith` takes its environment from `gitEnv()` at `:529` and has no option to replace it (`GitOptions`, `:497-509`). It cancels with SIGINT and kills only after a wait delay (`:524-555`), and sets no time limit and no output cap. `GitStatus` already refuses a non-repository with `KindToolInputInvalid` (`:55-60`), the precedent for the refusals below. `m8-d6` runs git for its own purposes with `gitArgs` (`internal/app/checkpoint.go:224-234`): `--no-optional-locks`, `core.fsmonitor=false`, `core.hooksPath` at the null device, `commit.gpgsign=false`, and a fake identity. This deliverable copies the first three and **must not copy the last two** (sections 3.4 and 3.8).
- **m8-d5 already holds the policy this tool needs, and it is stricter than `gitEnv`.** `internal/workspace/worktree.go`: `worktreeFlags` (`:191-206`) is the one flag list every m8-d5 git call carries: `--no-optional-locks`, `core.fsmonitor=false`, `core.hooksPath` at the null device, and `hook.<event>.enabled=false` for three events. `worktreeEnv` (`:208-234`) removes every variable whose name starts `GIT_` except `GIT_CONFIG_GLOBAL`, `GIT_CONFIG_SYSTEM` and `GIT_CONFIG_NOSYSTEM`, then sets `GIT_TERMINAL_PROMPT=0` and `GIT_NO_LAZY_FETCH=1`. `checkFilters` (`:698-722`) refuses when a `filter.*.smudge` or `filter.*.process` or any `hook.*.command` is configured, and `checkNotPartialClone` (`:724-748`) refuses a partial clone. Both helpers are unexported, and `worktreeRunner.run` (`:335-376`) holds the timeout (`worktreeGitTimeout`, 2 minutes, `:238`). Section 3.1 adopts them by exporting two functions, not by copying.
- **A touched-files record exists and is the wrong shape for a commit.** `App.touchedFiles` (`internal/app/app.go:1063-1070`) is filled by `recordTouchedFilesFromDiff` (`:1232-1260`) from the `apply_patch` input, path and rename source both, cleaned with `path.Clean`, when the call returned OK in a non-shadow App (`:525-526`). It is in memory only, "a resumed session starts empty" (`:1063-1066`), cleared by `installSession` (`:2143-2146`, which `/new` reaches), not touched by `/undo`, and read only by the `/files` command (`cmd/kirsch/main.go:1316-1318`, `internal/tui/update.go:2072-2075`). It says nothing about what a file held before the patch or whether the user changed it since, which a commit needs (section 2). It is left as it is; the commit set is a second record beside it.
- **`apply_patch` is the model for an approved, undoable change.** It parses and resolves every path (`apply_patch.go:185-212`), stages (`:215`), asks the approver with `Operation: policy.OperationPatch` (`:231-236`), and returns `patch rejected` as `KindPolicyDenied` on a no (`:241-247`). After the approval it checks the context (`:254-257`), takes the checkpoint (`t.Checkpoints.Begin`, `:262-279`), writes with `handle.Commit()` (`:281`) and seals the checkpoint with `cp.Applied` (`:294-298`). `tool.ApprovalRequest` (`:129-140`) carries `Operation`, `Description`, `Changes`, `Argv`, `Cwd`. A commit needs one more payload field (section 5).
- **The approval kinds are a closed pair plus the loop.** `policy.Operation` is `Unspecified`, `Command`, `Patch` (`internal/policy/policy.go:30-34`). `CanApproveForSession` and `validateGrant` switch on it (`:279-290`, `:296-310`); patches can never be granted (`:302-305`). `App.Request` switches on it, with no `default`, to build the card text (`internal/app/app.go:4569-4578`) and derives the kind string with `kindString` (`:100-105`), which says "patch" for everything that is not a command, so a new operation would silently render as a patch card. The TUI does the same: `receiveApprovalRequest` defaults the card to `ApprovalPatch` for any other kind string (`internal/tui/update.go:825-831`), `actionRow` offers `[d] view diff` to patch cards only (`internal/tui/cards.go:358-362`), and `toolNameFor` falls through to `"run_command"` (`:366-378`). `event.ApprovalRequested.Kind` is a free string documented as `"command"`, `"patch"` or `loop` (`internal/event/event.go:94-130`).
- **A patch level approves a patch with no card, a command grant approves a command.** Both live in `RequestToolApproval`: `decidePatch` for `OperationPatch` only (`app.go:4757-4769`), `Grant` through `Resolve` for session outcomes (`:4689-4714`, which names the action `"apply_patch"` or `"run_command"` at `:4707-4711`). A commit must reach neither.
- **The headless path.** `askApproval` hands every request to `fileAnswer` when a frontend is headless (`app.go:4626-4647`). `fileAnswer` answers only command and patch and denies "an unknown kind of request" (`internal/app/approval_file.go:154-161`). The file's top-level keys are exactly `commands`, `patches`, `paths_deny` (`internal/policy/file.go:50-54`), an unknown key refuses the file (`:148`; its message lists the known keys at `:196`), and a file that approves no command and no patch is refused (`:170-172`). `TestEveryOperationHasAnAnswer` (`approval_file_test.go:327-351`) checks that every other operation value is denied.
- **Registration and the closed sets.** Tools are registered in `New` (`app.go:1120-1127`). A shadow run replaces every registered tool not on its six-name list with a refusing tool of the same name and schema (`internal/app/shadow.go:162-190`; the set it leaves is pinned at `shadow_test.go:215-225`, `apply_patch` becoming `*tool.ShadowApplyPatch`), and gates each call by type (`shadowAllow`, `:460-469`). The M8.5 read-only latch refuses every tool not in `readOnlyTools` (`internal/app/hooks.go:863`, refusal `:1056-1062`, used at `app.go:513`). An agent profile withholds a tool the profile does not list, and the read-only policy removes exactly `apply_patch` and `run_command` by name, a denylist (`internal/agent/profile.go:53-59`, `:126-129`, `:135-148`); the built-in `review` profile lists its five read tools (`:205`). A custom `policy: read-only` profile with no `tools:` line would therefore keep any tool not named in `readOnlyRemoves`, so `git_commit` must be added there (section 1.2).
- **Hooks fire by tool name.** `fireToolEnd` switches on `"apply_patch"` and `"run_command"` (`internal/app/hooks.go:1812`, `:1820`); any other tool fires none of the four events. Nothing changes for a commit (section 5). The tool-side hooks run after the tool returned (`app.go:519` is the call, `:544-545` the hooks).
- **The identity of the session and the model are readable.** `App.currentSessionID` (`app.go:983-985`, set at `:1681`, `:2112`, `:2247`) and `mainEndpointConfig()` (`:2499-2505`: endpoint name plus the endpoint's configured model with the session override applied). `ActiveModelInfo` reads the same pair (`:3002-3008`). `App.WorktreeInfo()` (`internal/app/worktree.go:65`) returns the linked worktree a `--worktree` run stored (`event.WorktreeInfo`, `internal/event/event.go:316`, with `Branch`).
- **A workspace can be a subfolder or a worktree.** `Detect` accepts `--workspace <dir>` with any folder of a repository (`internal/workspace/workspace.go:85-99`), so `Root` need not be the top level; `kirsch run --worktree` makes `Root` a linked worktree on a branch `kirsch/<name>` (`m8-d5-worktree-design.md:63`, `:170`) whose own checks refuse a non-top-level root (`worktree.go:53`, `:599-604`).
- **`/undo`.** `App.Undo` (`checkpoint.go:1162`) restores one checkpoint's files; the plan's `paths()` lists them, workspace-relative (`:1296-1304`); it refuses in a headless App (m8-d6 design 7). Success is an `UndoOutcome` with an empty `Refusal`; a restore that failed part way also sets `Refusal` (`m8-d8-verify-nudge-design.md` section 1.6, citing `checkpoint.go:125-127`).
- **`pathkey.Key` folds case, always.** `internal/pathkey/pathkey.go:46-52`: NFD, full case folding, upper-casing, folding again, NFC, "errs toward merging" (`:40-45`): `a.go` and `A.go` share a key on a case-sensitive disk too. It is the right tool to **detect** that two names might be one file, and the wrong one to **identify** an entry (section 2.1).

## 1. The tool

### 1.1 Surface

- **Name:** `git_commit`. File `internal/tool/git_commit.go`, type `GitCommit`, `Name()` returns it.
- **Input schema:** one field, `message`, a required string.

  ```json
  {"type":"object","properties":{"message":{"type":"string","description":"The commit message: a subject line of at most 100 characters, then optionally a blank line and a body. Do not add Kirsch-Session or Kirsch-Model lines; Kirsch adds them."}},"required":["message"],"additionalProperties":false}
  ```

  Decoded with `DecodeInput` (`internal/tool/tool.go:315-328`), so an unknown field is `tool_input_invalid` and names the field. **No `files` field:** the model cannot name, narrow or add a path (Q4). The set is whatever the approved patches changed and the checks of section 2 leave in.
- **Description** (what the model reads): "Commit the files changed by patches the user approved in this session, with the message you give. Kirsch adds the Kirsch-Session and Kirsch-Model trailers. The user approves the message and the file list first. This tool never stages other files, never pushes, and cannot amend or create an empty commit. Use it only when the user asked you to commit."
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
  | not a git workspace, subfolder of a repository, detached or unborn HEAD, merge, rebase, cherry-pick, revert or bisect in progress, a configured hook command, filter or include, a partial clone, signing configured or unreadable, no identity, nothing eligible, too many files | `tool_input_invalid` (the `git_status` precedent, `git.go:55-60`) | `git_commit: <reason>; nothing was committed` |
  | user or policy said no, or the turn was cancelled during approval | `policy_denied` | `commit rejected` (as `patch rejected`, `apply_patch.go:246`) |
  | the state changed while the approval was open (section 3.5) | `tool_input_invalid` | `git_commit: <what changed> while the approval was open; nothing was committed` |
  | git failed, or the committed list differed from the approved list | `internal_error` | `git commit failed: <git's line, cleaned and cut to 200 runes>` |
  | cancelled | `cancelled` | `cancelled during git commit` (`gitFailure`'s form, `git.go:557-562`) |

  Git's own text is run through `textsafe` and cut to one line of 200 runes, as `shortText` does for checkpoint (`checkpoint.go:72-73`, `:610-620`). It never includes a path of the machine: the repository root is replaced by `.`.
- **What the model is told in the schema and description:** the one-line description above; the full rules live in `system_static.md` (1.3).

### 1.2 Registration and who gets it

- **Registered in `New`**, beside the other git tools (`app.go:1123-1127`): `a.reg.Register(&tool.GitCommit{...})`, with the workspace, the approver (`&approvalAdapter{app: a}`), the commit set (section 2.1), an identity function and the session recorder hook (section 5.6). It is registered whether or not the workspace is a repository, like `git_status`; a non-repository gets the refusal of 1.1.
- **Every agent profile that lists no tools gets it**, and a profile's `tools:` line may name it (the loader checks names against `a.reg.Names()`, `agent_profile.go:446`, so naming it needs no loader change). `readOnlyRemoves` (`profile.go:127-129`) gains `git_commit`, so the read-only policy removes it by name from a profile with no list. The built-in `review` profile is unchanged (`:205`). A careful or read-only preset already asks for every approval and forbids grants (`profile.go:113-124`); a commit asks under every preset.
- **The denylist stays, and a test turns it into an allowlist in effect** (Q27). `readOnlyRemoves` names what a read-only profile loses, so a tool added after this one is kept by default. Switching it to an allowlist of the five read tools would be the safer shape, but it changes what `policy: read-only` means for every custom profile and is outside this deliverable. Test 34 pins instead that, over the real registry, a read-only profile with no `tools:` line is offered exactly the five tools of `Builtin()`'s `review` profile (`profile.go:205`), so a tool added later without a decision fails the test.
- **A headless App** (`kirsch run`) registers it the same way. Its approval comes from the policy file (5.3) or is denied.

### 1.3 How the model learns of it: `system_static.md`

Section 1 of the prompt (`system_static.md:15-18`) is rewritten to:

> You edit files with patches only. You do not perform whole-file rewrites unless a patch covers the entire file. Your only git write tool is `git_commit`, which commits the files your approved patches changed, with a message you write and the user approves. You have no other git write tool: none for staging, branches, merges, pushes, tags, stashes, resets, amends or force operations. Do not use `run_command` to commit or push in its place.

The last sentence is guidance, not a barrier: `run_command` can still run any git command the user approves or a policy allows (section 0). Saying "no other git write tool" keeps the prompt true.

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
    seam     *commitSeam               // unexported; tests only (section 3.1)
}
```

`Identity` is supplied by the App: the current session id and `endpoint + "/" + model` from `mainEndpointConfig()`, `ok` false when either is empty (then the tool refuses, since a trailer must never be blank).

## 2. The touched set

### 2.1 What it is and where it lives

A new type `tool.TouchSet` (file `internal/tool/commit_set.go`; the brief lists `git_commit.go`, and the set is its own file so the tool file stays one thing), one per App, created in `New`, held by the App, by the registered `GitCommit` and by the registered `ApplyPatch` (2.2). It is concurrency safe (`toolExecutor.Invoke` runs on the turn goroutine; `/new` and `/undo` run on the TUI's; the same reason as `App.mu` at `app.go:1063-1070`).

**The set is keyed by the exact cleaned path**, the string the patch wrote after `path.Clean`, slash form. It is **not** keyed by `pathkey.Key`. `pathkey.Key` folds case unconditionally (section 0), so keying by it would merge two different files (`a.go` and `A.go` on a case-sensitive disk) into one entry, keep one spelling, and commit a file the user never saw named. Folding is used for one thing only: to **detect** that two distinct entries might be one file (the collision rule below).

```go
type touchEntry struct {
    Path   string    // exact path as the patch wrote it, path.Clean'd, slash form; the key
    Before BaseState // clean, dirty or unknown, taken before the FIRST applied patch that touched it
    After  string    // fingerprint after the LAST applied patch that touched it
    Left   string    // "" or the reason this entry is left out; once set it never clears (2.4)
}
```

Methods:

- `Begin(ctx, ws, changes) *PendingTouch`: called as a patch is about to be written (2.2). For a path **not yet in the set** it reads its state with one status call (2.4). For a path **already in the set** it compares the file's fingerprint now with the stored `After`, and sets `Left` on the entry when they differ (2.4). Setting `Left` is the only write `Begin` makes, and it only ever shrinks what a later commit offers, so it is kept even when the patch that follows fails.
- `(*PendingTouch).Applied(ctx)`: merges the patch's paths into the set and records each path's `After` fingerprint. A `PendingTouch` that is dropped records no entry.
- `Forget(paths)`: removes every entry whose `pathkey.Key` equals the key of a given path. Forget is the one operation that folds, because removing more entries only shrinks the offer.
- `Reset()`, `Snapshot() []touchEntry`. `Snapshot` also computes, and does not store, the **collision reason**: entries are grouped by `pathkey.Key`; every entry in a group of more than one carries `shares a name with <other path> (a file system may treat them as one file)`. A colliding entry is left out of the offer, **both** of them, so `a.go` and `A.go` are never committed on a guess (Q25).

### 2.2 Which paths count: applied patches only, recorded inside `apply_patch`

**Placement (decided).** `ApplyPatch` gains an optional field `Touches *TouchSet` (nil: nothing is recorded, as `Checkpoints` is optional at `apply_patch.go:264`). Inside `ApplyPatch.Invoke`:

- `Begin` is called **after the approval, after the context check (`:254-257`) and after the checkpoint is taken (`:262-279`), immediately before `handle.Commit()` (`:281`)**, with the patch's original relative changes (path and rename source both, as `recordTouchedFilesFromDiff` reads them, `app.go:1254-1258`).
- `Applied` is called **immediately after `handle.Commit()` returned nil and before `cp.Applied` (`:294-298`)**, so each path's `After` fingerprint is taken as close to the write as possible and before any hook can run (the tool-side hooks run after `Invoke` returned, `app.go:519` then `:544-545`).
- A patch that returns an error after `Begin` (a failed `Commit`, a panic) never calls `Applied`: the pending touch is dropped.

*Why here and not at `toolExecutor.Invoke`.* The first draft put `Begin` before `reg.Invoke` (`app.go:519`), before the approval. Approval can wait minutes, and an edit the user made to a patched file during that wait would then be invisible to `Begin` (the defect P1 of m8-d6 design 2.1: the patch overwrites it). Inside `ApplyPatch`, after the approval, `Begin` sees the file as it is a moment before the write: such an edit shows as `dirty` (new path) or as a fingerprint mismatch (path already in the set) and the file is left out. The patch still overwrites that edit (P1 is fixed elsewhere), but the overwritten file is never committed. Recording inside the tool also means `Applied` is called only on the real success path, with no dependence on `res.OK` and the shadow test at `app.go:525`, and a rename's two paths cannot be split from their patch. The cost: `ApplyPatch` gains a field and two calls; the field is nil in production until step 4c sets it, so step 4a changes no behaviour.

**Shadow.** A shadow App replaces `apply_patch` with `*tool.ShadowApplyPatch` (`shadow_test.go:220`), which never touches a `TouchSet`, and `git_commit` is refused there (5.4). The set stays empty in a shadow run by construction, not by a condition that could be missed.

A path enters the set when, and only when, `ApplyPatch` wrote it. It does not enter on:

- **rejected, denied, cancelled and failed patches**, including a patch that failed after approval and may have half-written files (Q8 of m8-d8, same restrictive answer: such a path is not offered; the user can commit it by hand);
- **a path changed by a hook after the patch** (a `patch_applied` hook that rewrites a patched file): the hook runs after `Applied` took the fingerprint, so the commit-time recompute differs and the path is left out (2.4). A rewrite **between two patches** to the same file is caught by the next `Begin` (2.4), so it cannot ride into the commit with the second patch;
- **a path changed by `/undo`** (2.5).

### 2.3 Moves, renames, deletes, creates

Both paths of a change enter: `Path`, and `OldPath` when set, exactly as `recordTouchedFilesFromDiff` reads them (`app.go:1254-1258`, from `patch.Parse`). A rename is therefore two entries: the old name will show as `D` and the new as `A`. A create is one entry (`A`), a delete one (`D`), a modify one (`M`). Which status each gets is not decided here: it is read from git at commit time (3.3), so a path created and then deleted by a second patch, or a rename source that was never tracked, simply has no change to commit and is dropped from the offer without an error. A rename that differs only in case is two entries with one key, and both are left out (2.1, test 24).

### 2.4 Files the user also changed outside Kirsch: the restrictive choice

A file's content is committed whole; git cannot take half of a file's changes without staging by hunk, which this tool must not do. So a file that holds changes Kirsch did not make is **left out, and the result says so** (Q7, Q26). There are three ways a change outside Kirsch is seen, and the last two are what closes the gap between two patches:

- **Changed before Kirsch touched it.** For a path **not yet in the set**, `Begin` makes two calls with the flags and the environment of section 3.1 (the same `commitGit` as the commit itself): the configuration check of 3.4 step 5, then `git status --porcelain=v1 -z --no-renames --untracked-files=all` over the patch's new paths as literal pathspecs. A path with any entry (modified, staged, untracked, unmerged, intent-to-add) is `dirty`; a path with none is `clean`; any failure to ask, **and a refusal by the configuration check** (a filter or hook command configured would make status run code, and `Begin` runs no code the commit would refuse), is `unknown`. `Before` is kept from the **first** patch that touches the path and is not overwritten by later patches. A path whose `Before` is `dirty` or `unknown` is not committed: `had uncommitted changes before the first patch` or `could not tell whether it had uncommitted changes before the first patch`. **`Before` lasts for the whole session** (S3): committing, stashing or reverting the file by hand does not clear it, because the set does not watch git. A fresh start (`/new`, or a new process, since a resume does not rebuild the set) is the way back.
- **Changed between two patches.** For a path **already in the set**, `Begin` computes the fingerprint now and compares it with the stored `After`. Any difference, and any `unknown` fingerprint, sets the entry's `Left` to `changed between two patches (not by Kirsch)`. `Left` is sticky: it is not cleared when the user reverts the edit, when the second patch succeeds, or when it fails. The first draft had no such comparison, so an edit made after patch 1 and before patch 2 was committed whole, with `After` taken from the end of patch 2 (the C1 case of review 3). `Before` and `After` alone cannot see it: `Before` comes from the first patch only and `After` from the last.
- **Changed after Kirsch's last patch.** `Applied` stores a fingerprint of each path right after the write: for a regular file, `f:` plus the SHA-256 of its content plus the executable bit; for a missing path, `absent`; for anything else (a symlink, a directory, a file over 32 MiB), `unknown`. The commit recomputes it. A path whose fingerprint is `unknown`, or differs, is not committed: `changed after the last patch (not by Kirsch)`. A hook rewrite and an editor save both land here.
- **Residual, stated.** (1) The `Before` and fingerprint reads in `Begin` happen after the approval wait, a moment before `handle.Commit()`. An edit the user makes to a patched file during the wait is overwritten by the patch (P1, fixed elsewhere), is seen by `Begin` as dirty or as a mismatch, and is left out of every commit. What `Begin` cannot see is an edit in the milliseconds between its read and the write. (2) A change in the milliseconds between the commit's last check and git reading the file cannot be closed. Neither is a case of Kirsch committing a hunk the user did not see: the card shows the path and status, and the user already approved the patch that wrote it. What the card cannot show is content, so the guarantee is the narrower one of section 10: no change Kirsch did not make is committed, within these windows.
- **The cost, named.** A user who edits a file by hand and then asks Kirsch to continue in it will find that file left out of the commit, and left out for the rest of the session. That is the intended trade; the alternative (Q7, Q26) is to commit the whole file with a warning, or to let the reason clear.

### 2.5 After `/undo`, `/new`, resume, and a commit

| Event | Effect on the set | Where |
| --- | --- | --- |
| `/undo` succeeds (`Refusal` empty) | `Forget` the paths of the undone checkpoint (`undoPlan.paths()`, `checkpoint.go:1296`, workspace-relative): the path leaves the set even if an earlier patch to it still stands, so it is never committed on a guess. `Forget` matches by `pathkey.Key`, so a spelling that differs from the patch's still forgets the entry. A refusal, or a restore that failed part way, changes nothing (Q6) | `App.Undo`, beside the verify reset of m8-d8 |
| `/new` | `Reset()` | `installSession`, beside `a.touchedFiles = nil` (`app.go:2143-2146`) |
| Resume | **Not rebuilt.** The set starts empty, as `touchedFiles` does (`:1063-1066`). The session file holds sealed `applied` checkpoint lines, but not what each path held before the first patch (`Before`) in a form the set can use, and the user's tree may have changed since; a rebuild would guess. After a resume, `git_commit` says there is nothing touched in this process (Q5) | `ResumeLastSession`: no change |
| A successful commit | `Forget` the committed paths. Left-out paths stay, so a later commit of the rest is still possible | the tool, after the post-check (3.6) |
| `/model`, `/agent`, compaction | none: the set is not part of the conversation | |

`kirsch run` never resumes (`run_driver.go:632-638`, as m8-d8 section 0 cites) and has no `/undo` or `/new`, so its set only grows and shrinks by commits.

### 2.6 Why not reuse `touchedFiles`

It is shared with `/files`, whose contract is "every path an applied patch changed, de-duplicated", and it carries no state. Extending it would change what `/files` prints or add state a display list should not have. The commit set is separate; `recordTouchedFilesFromDiff` is untouched. A small shared helper that extracts the paths of a diff (`patch.Parse`, both paths) is factored out so the two records read the same paths.

## 3. Staging and commit mechanics

### 3.1 How git is invoked: one helper, one flag list, one environment

Always through `commitGit(ctx, root, sub string, args ...string)` in `git_commit.go`, which runs `tool.RunGitWith` (`git.go:524`): a literal `git`, no shell, `git -C <root>`, SIGINT on cancel then a kill after the wait delay. It adds the flag list and the environment below to **every** call, `Begin`'s status and configuration reads included, so no call misses one (the m8-d5 rule, `m8-d5-worktree-design.md:137`), refuses a `sub` that is not in a closed set (3.9), and puts a 2 minute limit on each call (`context.WithTimeout`, the figure of `worktreeGitTimeout`, `worktree.go:238`).

**Flag list**, in this order:

1. `workspace.GitCallFlags(events...)`: the m8-d5 list, now one exported function (see below): `--no-optional-locks`, `-c core.fsmonitor=false`, `-c core.hooksPath=<os.DevNull>`, and `-c hook.<event>.enabled=false` for each event given. This tool gives `pre-commit`, `prepare-commit-msg`, `commit-msg`, `post-commit`, `reference-transaction`, `post-index-change` and `pre-auto-gc`. The switch is documented as turning off **every** hook of the event, configured or in the hooks folder, whatever the hook's own name (`hook.<event>.enabled`, git-hook manual); a git without the key ignores it (observed by m8-d6 on 2.48, per m8-d5 `:145`), so on it the null path covers the folder hooks and the refusal of 3.4 step 5 is the only guard against a configured one. That refusal is why this layer is not the guard, only a second one.
2. `--literal-pathspecs` (the whole call reads every pathspec as a literal, `git.go:387`'s form).
3. `-c gc.auto=0` and `-c maintenance.auto=false`: `git commit` can start automatic maintenance after it finishes (documented), which would run `gc` and its own hook outside the closed set of 3.9.

**Environment.** `workspace.GitCallEnv(os.Environ())`, m8-d5's `worktreeEnv` (`worktree.go:208-234`): every variable whose name starts `GIT_`, compared in upper case, is removed **except** `GIT_CONFIG_GLOBAL`, `GIT_CONFIG_SYSTEM` and `GIT_CONFIG_NOSYSTEM`; then `GIT_TERMINAL_PROMPT=0` and `GIT_NO_LAZY_FETCH=1` are set. This is stricter than `gitEnv` on purpose, and each variable `gitEnv` keeps is one this tool does not want:

| Kept by `gitEnv`, removed here | Why it must go |
| --- | --- |
| `GIT_CONFIG_PARAMETERS`, `GIT_CONFIG_COUNT`, `GIT_CONFIG_KEY_<n>`, `GIT_CONFIG_VALUE_<n>` | each can set any config key for the call, `core.hooksPath` or a `filter.*.clean` command among them, after every `-c` flag above |
| `GIT_EXEC_PATH` | names the folder git runs its own helper programs from |
| `GIT_TRACE`, `GIT_TRACE2*`, `GIT_TRACE_*` | write to files or descriptors the caller names |
| `GIT_AUTHOR_NAME`, `GIT_AUTHOR_EMAIL`, `GIT_AUTHOR_DATE`, `GIT_COMMITTER_*` | choose who and when. Kept, they would make an inherited variable decide the author of a commit the user approved; removed, the author is the one in git's configuration (3.4 step 6) |
| `GIT_EDITOR`, `GIT_SSH*`, `GIT_ASKPASS`, `GIT_PAGER` and every other `GIT_*` | none is needed by the closed set of 3.9, and a name git adds later is gone too (removal by prefix) |

`GIT_NO_LAZY_FETCH=1` and the refusal of a partial clone (3.4 step 5) together mean no call fetches a missing object from a remote, so the "never touches the network" claim holds for partial clones as well. `GIT_TERMINAL_PROMPT=0` means git never waits on a prompt Kirsch's TUI owns.

**Reuse, not copy** (Q18, decided in review 3 as the preferred form). Step 4a exports from `internal/workspace`, with no change of behaviour: `GitCallFlags(events ...string) []string` and `GitCallEnv(env []string) []string`, the bodies of `worktreeFlags` and `worktreeEnv`. `worktreeFlags()` and `worktreeEnv` stay as one-line wrappers (`GitCallFlags("post-checkout", "reference-transaction", "post-index-change")` and `GitCallEnv`), because the m8-d5 tests call them by name (`worktree_test.go:111`, `:240`, `:910`, `:919`, `:1052`); those tests are the pin that m8-d5 did not change. `internal/tool` already imports `internal/workspace`. Test 19 pins what the commit's own calls carry. `RunGitWith` gains one option, `GitOptions.Env []string`: when non-nil it is the child's whole environment and `gitEnv()` is not applied (`git.go:529`); nil keeps today's behaviour for `git_status` and `git_diff` (test 27).

**The configuration check is the guard against code the flags cannot reach** (3.4 step 5). It is **not** copied from m8-d5: its pattern differs (it adds `clean` and the include directives, below), so `git_commit.go` owns it, and test 22 feeds it the keys m8-d5's `checkFilters` refuses (`filter.lfs.smudge`, `filter.lfs.process`, `hook.x.command`) to pin that it refuses a superset.

**Never in the list:** `commit.gpgsign=false` and a fake `user.name` / `user.email`, which `gitArgs` sets for `stash create` and a commit must never inherit (3.4 step 7, 3.8).

**The test seam.** `commitSeam` (unexported, nil in production) has four hooks, the pattern of `worktreeSeam` (`worktree.go:256-273`): `record(call)` sees every call's full argument list and environment before it runs; `argv(sub, args)` rewrites the arguments actually run, so a test can take one flag out and show the control fires; `step(name) error` is called at `after-add`, `before-commit` and `after-commit` and can fail the run or cancel the context there; `output(sub, out) string` rewrites a call's standard output, so a test can show the parser a status entry git would not print here. A fifth switch, `skipConfigCheck`, exists only so test 8 and test 14 can show that the flag layers alone stop a hook; no production path sets it.

### 3.2 Pathspec handling

- Every path goes after a `--` terminator, under `--literal-pathspecs`, so a leading dash (`-n`, `--amend`, `-m x`), a glob (`*.go`, `[abc]`), a magic prefix (`:(top)x`, `:!x`) and a space are each one literal name. The message goes as the value of `-m` (the next argv element is its value, never an option).
- **Compare exactly; fold only to refuse.** The set is matched against git's own status entries by the **exact** string. A status entry whose path differs from every set path as a string but shares a `pathkey.Key` with one (a patch wrote `A.go` into a tracked `a.go` on a case-insensitive disk, so git calls it `a.go`) is **left out**, `git lists it as <path>`; the tool never swaps in git's spelling for the patch's. The first draft committed "by git's spelling", which on a case-insensitive disk could name a file the patch did not.
- Names come from `patch.Parse`, which reads a text diff, so they are valid UTF-8 and hold no NUL. A repository's other files may have non-UTF-8 names; they never enter the set and `-z` output is read as bytes, so one cannot be mistaken for a set path. A touched path that is itself non-UTF-8 cannot arise from a diff; a test creates one at the tool level (skipped on a filesystem that refuses the name) to pin that it is committed by exact bytes.
- Pathspecs travel as arguments. Argument size is bounded by refusing more than 200 files or 64 KiB of path bytes (the `diffArgBudget` figure, `git.go:200`), with `git_commit: N files is more than the 200 this tool commits at once`. `--pathspec-from-file` would lift the limit but `RunGitWith` has no stdin; not built (Q17).

### 3.3 Which entries are eligible: set checks first, then one status read

The offer is built in four layers, in this order, each only shrinking it. Every left-out path keeps its reason, shown on the card and in the result.

1. **The set's own reasons** (section 2): `Left` (changed between two patches), `Before` dirty or unknown, a changed or `unknown` fingerprint, and the name-collision reason of 2.1.
2. **A symbolic link in the path.** Each remaining path is `Lstat`ed component by component below `Root`; a link anywhere in it (a parent folder, not only the leaf) leaves the path out: `under a symbolic link`. Git fails a whole call whose pathspec is "beyond a symbolic link" (documented), so one such path would otherwise sink the commit. `apply_patch` may well have written through an in-workspace link (it resolves paths, `apply_patch.go:196`), and git tracks the real path, not the link's; the real path is not in the set and is not committed.
3. **A path under a gitlink (submodule)**, found with `git ls-files --stage -z` entries of mode `160000`: `inside a submodule`. `git commit -- sub/file` is an error in git (documented), so the path is filtered before the status call, not left to fail the whole commit (Q15).
4. **One status call** over the remaining paths: `git status --porcelain=v1 -z --no-renames --untracked-files=all -- <paths>`. Each entry `XY path` is judged, and **an entry not in this table is left out**, `unexpected status XY`:

| Entry | Decision |
| --- | --- |
| no entry for a set path | nothing to commit for it: dropped from the offer (it equals HEAD, was undone, or is an untracked ignored file, which `status` does not list). The result says `no change to commit (unchanged or ignored)`; it does not try to tell the two apart (Q14) |
| exactly one column non-blank: ` M`, `M `, ` T`, `T `, ` D`, `D `, `A `, or `??` | eligible; `M` for modified or type change, `D` for deleted, `A` for added or untracked |
| ` A` (an intent-to-add entry: made by the user's `git add -N`, or left by a Kirsch rollback that could not run, 3.6) | **left out**: `already has an intent-to-add entry`. Documented: git shows an intent-to-add path as ` A`, and committing it would take whatever the user meant by it |
| both columns non-blank (`MM`, `AM`, `MD`, `AD`) | **left out**: `staged and unstaged changes differ`. Committing the work tree would silently discard a partial staging the user made (Q7) |
| more than one entry for one path (for example `D ` and `??`) | **left out**: `more than one status entry` |
| `U` in either column, `AA`, `DD` | the preflight already refuses a merge; if one appears anyway, the whole call is refused |
| an entry whose path equals no set path, and whose key equals no set path's key (a set path that is now a directory, or a nested repository shown as `dir/`) | refuse the whole call: `git_commit: <path> is now a folder or a nested repository` |
| an entry whose path differs from a set path only by key (3.2) | **left out**: `git lists it as <path>` |
| anything else, including `!!`, `R`, `C` (not printed under `--no-renames`) | **left out**: `unexpected status XY` |

The set, minus the left-out paths, is the **offer**. An empty offer is refused: `nothing to commit`, with each left-out path and its reason in the message. There is no empty commit and no `--allow-empty`.

### 3.4 Preflight: refuse before asking

Run in this order, all read-only, before any card is shown, so the user is never asked about a commit that would be refused:

1. `ws.IsGit`; and the workspace is the **top level** of its repository (`git rev-parse --show-prefix` is empty). A workspace below the top level is refused: pathspecs, status paths and the commit's own paths would each need translating, and the m8-d5 design refuses the same root for worktrees (`worktree.go:599-604`). The restrictive answer is to refuse (Q12).
2. Not detached: `git symbolic-ref -q HEAD` succeeds. A commit on a detached HEAD is easily lost (Q19).
3. Not unborn: `git rev-parse --verify --quiet HEAD` succeeds (Q13). The first commit of a repository is the user's.
4. No operation in progress: none of `MERGE_HEAD`, `CHERRY_PICK_HEAD`, `REVERT_HEAD`, `BISECT_LOG`, `rebase-merge/`, `rebase-apply/`, `sequencer/` exists at the path `git rev-parse --git-path <name>` names (that form follows a linked worktree's own git folder, which `GitDirs` also resolves, `workspace.go:581`). A partial commit during a merge is an error in git (documented), and a rebase's HEAD is not a branch the user chose.
5. **No configuration that runs code or reaches a remote.** One call: `git config --no-includes --name-only --get-regexp '^(filter[.].*[.](clean|smudge|process)|hook[.].*[.]command|include(if[.].*)?[.]path|extensions[.]partialclone|remote[.].*[.]promisor)$'`. Exit 1 means none are set; any other failure refuses (a check that cannot be made refuses, the m8-d5 rule, `worktree.go:674-696`). Any key it lists refuses, naming the key, cleaned:
   - **`filter.<name>.clean` and `.process`** run on `git status` and on `git commit --only` for any file a tracked `.gitattributes` assigns to the filter; **`smudge`** is refused with them as m8-d5 does (`worktree.go:705`), because git-lfs sets all three and one rule is easier to state. The attribute is not read: a configured filter refuses whether or not any file uses it (the restrictive choice, Q23). Cost: a machine with git-lfs in its global config cannot use this tool.
   - **`hook.<name>.command`** is a hook defined in config. The per-event switches of 3.1 stop it on a git that has them; the refusal does not depend on that (`worktree.go:713-720`).
   - **`include.path` and `includeIf.<cond>.path`** pull another file into the configuration, and that file can define a filter or hook command; if the file is tracked, a patch the model wrote could change it. `--no-includes` lists the directive itself instead of expanding it (documented), so the check sees the key. With none present, the config seen here is the whole config git will read, and every later read in this section is complete. The restrictive choice is to **refuse when any include directive is set, in any scope** (Q21). Cost: a user whose global config uses `includeIf` for a work and a personal identity cannot use this tool until it is removed.
   - **`extensions.partialclone` and `remote.<name>.promisor`** mark a partial clone, where `status` or `commit` could fetch a missing blob from a remote (`worktree.go:724-748`); refused with `GIT_NO_LAZY_FETCH=1` as a second layer (Q24).
6. Identity: `git var GIT_AUTHOR_IDENT` and `git var GIT_COMMITTER_IDENT` both succeed (strict mode: git refuses an identity it had to guess from the host name, documented). Under the environment of 3.1 the author is whoever git's **configuration** names for this repository (`user.name`, `user.email`) and, where git reads it, the `EMAIL` variable, which is not a `GIT_*` name. `GIT_AUTHOR_*` and `GIT_COMMITTER_*` in the process environment are ignored (Q22). Kirsch **never** supplies a name or email, never sets `Co-authored-by`, and refuses with `git has no user.name and user.email for this repository; set them and ask again`.
7. Signing: `git config --type=bool --get commit.gpgsign`. Exit 1 (unset) passes; exit 0 with `false` passes; exit 0 with `true` refuses, and **any other outcome refuses too**: an invalid value (`maybe`), a crash, a timeout (S4). Signing runs `gpg` or an SSH agent through a program from config, may ask for a passphrase on the terminal Kirsch's TUI owns, and cannot be told that no prompt is possible (Q1). Refuse with `commit signing is configured or could not be read; commit by hand, or turn it off for this repository`. Kirsch does **not** override it to `false`: that would write unsigned commits where the repository's rule is signing.
8. The set is non-empty after 2.5; otherwise `no files have been changed by approved patches in this session`.
9. The eligibility read of 3.3. HEAD is read once here (`rev-parse HEAD`) and kept as `head0`.

### 3.5 After the user approves, and a second look

The approval wait is unbounded in time. Immediately after it returns allow, the tool repeats 3.4 steps 1 to 7 (**the configuration check included**: a hook command, a filter or an include added while the card was open refuses) and 3.3, and refuses, with `<what changed> while the approval was open; nothing was committed`, when: HEAD is not `head0`; the offer differs in any path, status or left-out reason from the one the card showed; or the workspace stopped being eligible. It never silently commits something other than what was approved. **The second look runs before the intent-to-add of 3.6**, so it sees the paths in the state the card showed (`??` for a new file, not ` A`). The residual window is one git call (milliseconds).

### 3.6 The commit itself: `git commit --only`, not a private index

**Choice: `git commit --only -m <message> -- <paths>`**, with `--no-verify`, `--cleanup=whitespace`, no `--amend`, no `--allow-empty`, no `-a`, no `--signoff`, no `--author`, no `--date`.

Why `--only` over the alternatives:

- **The user's staged work outside the set is untouched.** `commit --only` builds the commit from a temporary index that holds HEAD plus the named paths' work-tree content, then updates the real index only for those paths (documented). A file the user staged and Kirsch did not touch stays staged and out of the commit. That is the acceptance criterion "no stray staged files", and test 2 pins it with a control (a bare `git commit` would include the stray file).
- **A private index** (`GIT_INDEX_FILE` set, as m8-d6 does for `stash create`) would need `commit-tree` and `update-ref` to move the branch, and then a separate step to refresh the real index for the committed paths. That re-implements `commit`, and loses the identity rules, `reference-transaction` and `HEAD` reflog message, and the signing refusal path for free. Rejected.
- **`git add` then `git commit`** would stage into the user's index and fail open on a partial failure. Rejected for tracked paths.

One exception, forced by git: `commit --only` refuses a path "not known to git" (documented), and a file Kirsch created is untracked. For each eligible `??` path, **after the second look and just before the commit**, the tool runs `git add --intent-to-add -- <path>`, which records only the file's name in the real index. This is the only write to the index outside `commit` itself. The paths it adds are recorded in a local list. **If the commit then fails, or the context ends before git commit ran, the tool runs `git reset -q -- <those paths>` and only those** (they were absent from the index before, so reset removes exactly the entry Kirsch added, and nothing of the user's). The rollback is a belt for a failure after the add, so it is tested through a seam (test 21), not only by a held lock, which fails the add itself before any change (test 5).

**If the rollback `reset` itself fails**, the tool does not hide it: the result is `internal_error` naming the paths that still carry an intent-to-add entry and the exact command to clear them (`git reset -q -- <path>`, paths cleaned), and the set keeps them. A later call sees them as ` A` (3.3) and leaves them out, so a stuck entry is never committed or staged further by Kirsch.

After the call, the tool reads `git rev-parse HEAD`. If git returned an error but HEAD moved off `head0` (a cancel that landed after the commit completed), the commit **is** treated as made, not as a failure, so the set is not left claiming a pending file that is already committed. Then `git diff-tree --no-commit-id --name-status -r -z --no-renames HEAD` lists what the commit holds; if it is not exactly the approved list, the result is `internal_error`: `commit <12 hex> was made but its file list differs from the approved list: <differences>. Review it with git show; the tool did not change it.` The tool never rewrites a commit it made.

### 3.7 Hooks and filters: none run (Q2, Q23)

Git's own hooks (`pre-commit`, `commit-msg`, `prepare-commit-msg`, `post-commit`) are code the repository's owner configured, in a folder or at a `core.hooksPath` that can point into the tracked tree, or as `hook.<name>.command` in config, so a patch the model wrote (approved, but for what it says it does) can change a hook script that the next `git commit` would then run, outside any command approval (the m8-d5 design makes the same point, `:140`). The restrictive choice: **no git hook runs for this commit**, by four independent layers:

1. the preflight refuses when any `hook.<name>.command` is configured (3.4 step 5), and again after the approval (3.5);
2. `core.hooksPath` is the null device, which stops the hook files and a `hooksPath` that points at a tracked folder;
3. `hook.<event>.enabled=false` for each event the commit can fire (3.1), which stops a configured hook by event, whatever its name, on a git that has the key;
4. `--no-verify`, which skips `pre-commit` and `commit-msg` in any case.

The same preflight refuses a configured clean, smudge or process filter, which is code too (3.4 step 5). The card says `git hooks: not run`. The cost is real: a team that relies on a `pre-commit` linter or a `commit-msg` rule gets commits that did not pass them, and a repository with git-lfs cannot use the tool. The user sees the line on the card and can reject and commit by hand. `commit.template` is unused (`-m` is given), and `core.editor` never starts. Aliases cannot shadow `commit` (documented: git ignores an alias named like a built-in).

### 3.8 Author, committer, dates, signing

All from the user's git configuration (the environment's `GIT_AUTHOR_*` and `GIT_COMMITTER_*` are removed, 3.1). No `--author`, no `-c user.*`. The checkpoint's `user.name=Kirsch` (`checkpoint.go:230-231`) is for objects the user never sees and is not used here.

### 3.9 The closed set of git subcommands

`commitGit` accepts only: `rev-parse`, `symbolic-ref`, `config` (only the two read forms of 3.4: `--no-includes --name-only --get-regexp <pattern>` and `--type=bool --get commit.gpgsign`), `var`, `status`, `ls-files`, `add` (only with `--intent-to-add`), `reset` (only `-q --` and paths), `commit`, `diff-tree`, `log` (read for the post-check). Anything else is a programming error that returns `internal_error` without running git. Section 6 builds the no-push proof on this set.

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

- `policy.OperationCommit` (new, after `OperationPatch`, `policy.go:30-34`). `CanApproveForSession` returns false for it explicitly (its `switch` has a `default` that already returns false, `policy.go:287-288`, so the explicit case is for the reader, not for the linter) and `validateGrant` returns a new `ErrCommitGrantForbidden` for it, as `ErrPatchGrantForbidden` (`:22`, `:302-305`), so the "never grantable" rule holds by name, not by falling through.
- `tool.ApprovalRequest` gains `Commit *CommitProposal` (`apply_patch.go:129-140`) **in step 4a**, because the tool's own test 13 reads it: the final message (trailers included), the branch, the eligible files with their statuses, the left-out files with reasons, and the list `git hooks: not run`. `app.ApprovalRequest` (`app.go:79-86`) gains the same field in step 4b; `RequestToolApproval` copies it (`:4773-4780`).
- `kindString` (`app.go:100-105`) returns `"commit"` for the new operation; everything else still reads `"patch"`. `event.ApprovalKindCommit = "commit"` joins `ApprovalKindLoop` (`event.go:94-96`), with the `tui` alias (`messages.go:77`) and the docblock of `ApprovalRequested` (`event.go:98-115`) amended to list it.
- **`RequestToolApproval` never auto-approves a commit**: the `decidePatch` shortcut is inside `if req.Operation == policy.OperationPatch` (`:4761`) and is not reached. Test 28 sets the patch level to `all` and shows a patch auto-approved and a commit still asking.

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
- **What "every commit asks" does not cover.** A `run_command` grant or allowlist entry that matches `git commit` approves that command with no commit card, no file list and none of the checks of section 3 (`doc/how-it-works.md:83-90`). The claim is about `git_commit`; step 4f says so in the docs.

### 5.3 `kirsch run`: the approval file and `commit = "allow"`

- `internal/policy/file.go` adds the top-level key `commit` (`fileTopKeys`, `:50-54`) and updates the known-keys message at `:196` to name it. Its value must be the string `allow`, exactly as written, lower case; any other value or type (`"deny"`, `true`, `"ALLOW"`, a table) refuses the file with a fixed message that does not repeat the value, as `patches.level` does (`:225-229`). Absent means a commit is not approved. `File` holds `commit bool`; `FileSummary` gets `Commit bool` so the start notice of m8-d3 (`approval file loaded: ...`) says `commit allow`.
- **The "approves nothing" rule is unchanged** (`file.go:170-172`): a file whose only key is `commit = "allow"` approves no command and no patch, so no commit can ever have anything to commit, and it stays refused with the existing message (Q9).
- `FileDecider.Commit(files []string, branch string, kirschWorktree bool) FileAnswer` decides. `fileAnswer` computes `kirschWorktree` as `info, ok := a.WorktreeInfo()` with `ok`, `info.Branch == branch` and `branch` starting `kirsch/` (`internal/app/worktree.go:65`, `event.go:316`). The restrictive default (Q9): **a headless commit is approved only in a run started with `--worktree`, on the branch Kirsch made for it**. It is denied when: the file has no `commit = "allow"`; the run is not in a Kirsch worktree (the main checkout, a branch the user checked out, a worktree the user made by hand); the branch, compared **case-insensitively** (`strings.EqualFold`), is one of the five protected names the project keeps, `main`, `master`, `staging`, `development`, `develop` (`m8-d5-worktree-design.md:59`; it cannot equal them while it starts `kirsch/`, and the check stays as a second layer); or any file matches `paths_deny` (the decider's own matcher, `file.go:1251`), defence in depth since such a patch was already denied. Reasons, fixed text: `allowed by commit = "allow"`; `not approved by the approval file: commit is not allowed (the file has no commit = "allow")`; `not approved by the approval file: commit = "allow" applies only to a run started with --worktree, on its own branch`; `not approved by the approval file: the branch is a protected name`; `denied by the approval file: <path> matches paths_deny`.
- `fileAnswer` (`approval_file.go:154-161`) gets a `policy.OperationCommit` case that calls it, after the same `fileHolds` checks every request gets (lock, strict profile, cancelled turn, `:163-175`). A file never returns a session verdict (`:180`). `approval.commit` carries the payload (`app.go:4547-4554`).
- With **no file**, the request is denied with source `decider` and the standing reason, and the run exits 4 through the observer's denial count (`m8-d3-policy-file-design.md:397`, `:415`). With a file that lacks the key, source `policy-file`, exit 4. Test 40.
- The approved commit is still limited by everything in section 3: the set, the left-out reasons, the trailers, no hooks. The file approves a commit; it cannot widen it.

### 5.4 Shadow mode (m8-d4)

Refused, like `run_command`. `SetShadow` replaces any registered tool not on its list with a `RefusingTool` of the same name and schema (`shadow.go:162-190`) and `shadowAllow` refuses a tool that is not one of the six forms (`:460-469`); `git_commit` is neither, so it is refused with the shadow refusal and **counted toward exit 4** (`kirsch-plan.md:1692`). Nothing in this deliverable changes `shadow.go`. A test (35) runs a shadow session that proposes patches and then calls `git_commit` and asserts the refusal, the count, the exit code and that the repository is unchanged. The commit set is never fed in a shadow run (2.2).

### 5.5 `--worktree`, the read-only latch, profiles

- **`--worktree`:** the root is the linked worktree (`m8-d5` `:170`), a top level on branch `kirsch/<name>`; the commit lands on that branch, the card names it, and the main checkout's branch, index and files are untouched (test 36 asserts the main checkout's `HEAD` and status are byte-equal after a worktree commit).
- **Read-only latch (M8.5):** `readOnlyTools` (`hooks.go:863`) is a list of what may run, so `git_commit` is refused while the session is read-only without a change (`:1056-1062`, `app.go:513`); test 34 pins it.
- **Agent profiles:** 1.2.

### 5.6 Hooks (M8.5), the stream and the session record

- **Kirsch hooks:** a commit fires no event. `fireToolEnd` switches on tool name (`hooks.go:1812`, `:1820`) and ignores others; the four events stay `session_start`, `patch_applied`, `command_finished`, `session_end`. `doc/hooks.md:43-46` is unchanged except one sentence in the read-only section (`:431-435`) saying a commit is refused like any tool not listed there. No new event, so no `PROGRESS.md` hook-spec change.
- **`kirsch run --json`:** the stream already carries a commit completely, with **no new event type** (Q10): `tool_started`/`tool_completed` for `git_commit` (the result content above holds the short hash), `approval_requested` with `kind: "commit"` and its `detail` lines, then `approval_granted` or `approval_denied` with the source and reason (`event.go:270-291`, `jsonfe.go:759-809`). `Kind` is a free string, so the line's schema is unchanged and the value is additive; `jsonfe`'s string scrub (`jsonfe.go:188-212`) cleans every field. m8-d11's generated schema needs no entry.
- **The session record.** One new line type `commit`, written once per commit by `Store.RecordCommit(turn int, id string, subject string, files []string)` (no return value, queued and not flushed, the form of `RecordHookRan` and `RecordNudge`, `store.go:350`, `:392`, `:402`): `{"v":1,"type":"commit","turn":4,"id":"<full object id>","subject":"...","files":["a.go","b.go"]}`. `subject` is the first message line, cleaned and cut to 200 runes; `files` is at most 200 names, each cleaned and cut to 512 bytes; no body, no trailers, no author. The tool reports what it did through a `CommitOutcome` holder put in the context with `WithCommitOutcome(ctx, *CommitOutcome)` (the `WithCommandOutcome` pattern, `tool.go:249-285`); `toolExecutor.Invoke` writes the line after the call returns OK, beside the verify handling (`app.go:532-539`), because the tool package cannot reach the Store. Resume and repair ignore the type like every type they do not list (`kirsch-plan.md:442-446`); a commit line can only follow a turn, so `HoldsNoTurns` and `HoldsOnlyChoices` need no change (the reasoning of m8-d8 section 4, `model_choice.go:106-110`). The spec §7 paragraph and a numbered amendment (next free number at build time, after `kirsch-plan.md:1687`) land **in the same commit** as the first write, step 4d, as amendment 94 requires for any new line type. The line is a record for m8-d10's export (`milestone-8.md:42`), which today would have to infer a commit from `tool.completed`, a line that carries no tool name (`session/event.go:342-348`).

### 5.7 What a commit does to the verify nudge

Nothing. m8-d8's tracker is written by `apply_patch` and `run_command` only (`app.go:525-539`); a commit is neither.

## 6. Never push

- **No code path can push.** `commitGit` accepts a closed set of subcommands (3.9), and none is `push`, `fetch`, `pull`, `remote`, `send-pack`, `receive-pack` or any other network command. Only the arguments of section 3 are ever passed; a model-controlled string appears in exactly one place, as the value of `-m`, and as pathspecs after `--` under `--literal-pathspecs`. The binary is a literal (`git.go:481`).
- **Config cannot push either.** `git commit` does not push whatever `push.*`, `branch.*.pushRemote` or `remote.*.pushurl` say; hooks, the one route by which a commit could trigger a push (`post-commit`), are off in four layers (3.7), and `GIT_CONFIG_*` variables that could re-enable one are removed (3.1); aliases cannot shadow built-ins.
- **A test asserts the argv set** (test 14), three ways: a recording seam on `commitGit` collects every git argument list across the success, refusal and rollback paths and asserts each subcommand is in the closed set, none is `push`, and no argument is `--amend`, `--allow-empty`, `-a`, `--all`, `--author`, `--signoff` or `--no-gpg-sign`; a source scan of `git_commit.go` and `commit_set.go` asserts they contain no `"push"` literal; and an observation: a repository with a bare `origin`, `push.default`, `branch.<name>.pushRemote`, `remote.origin.pushurl`, a `post-commit` hook file that runs `git push`, and a `hook.pusher.event = post-commit` with `hook.pusher.command = git push` (a configured hook whose friendly name differs from its event) commits through the tool, and the bare remote's refs are identical before and after. With the configuration check active the configured hook makes the tool refuse; with `skipConfigCheck` the flag layers alone must hold. **Control:** the harness itself runs `git push` and the remote's refs change, so the observation could fail.

## 7. Both frontends: every call site

| Site | File:line (head) | Change | Frontends |
| --- | --- | --- | --- |
| The tool | new `internal/tool/git_commit.go`, `commit_set.go` | `GitCommit`, `TouchSet`, `commitGit`, message rules, `CommitOutcome`, `WithCommitOutcome` | both |
| Shared git policy | `internal/workspace/worktree.go:191-234` | export `GitCallFlags`, `GitCallEnv`; `worktreeFlags` and `worktreeEnv` become wrappers | both |
| Git runner | `internal/tool/git.go:497-509`, `:529` | `GitOptions.Env` | both |
| Approval payload | `internal/tool/apply_patch.go:129-140` | `ApprovalRequest.Commit *CommitProposal` (4a) | both |
| Operation | `internal/policy/policy.go:30-34`, `:279-290`, `:296-310` | `OperationCommit`, `ErrCommitGrantForbidden`, the two cases | both |
| Registration | `internal/app/app.go:1123-1127` | register `GitCommit` | both |
| Set recorded | `internal/tool/apply_patch.go` at `:262-281` (`Begin`) and `:281-299` (`Applied`); `app.go` `New` sets `ApplyPatch.Touches` | `Begin` after approval and checkpoint, `Applied` right after `handle.Commit()`; `toolExecutor.Invoke` is **not** changed for the set | both |
| Set cleared | `app.go:2143-2146` (`installSession`) | `Reset()` | TUI only (`/new`) |
| Set after undo | `internal/app/checkpoint.go:1195` (`Undo`, with m8-d8's reset) | `Forget(plan.paths())` when `Refusal` is empty | TUI only |
| Approval request | `app.go:79-86`, `:4547-4594`, `:4757-4808` | `Commit` field, `formatCommitDisplay`, `kindString` `"commit"`, switch case, no `decidePatch` | both |
| Headless answer | `internal/app/approval_file.go:154-175` | `OperationCommit` case calling `FileDecider.Commit` with `WorktreeInfo` | `run` |
| Policy file | `internal/policy/file.go:50-54`, `:131-174`, `:78-101`, `:196` | `commit` key, `File.commit`, `FileSummary.Commit`, `FileDecider.Commit`, known-keys text | `run` |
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

| New symbol or change | Step | Test or linter that iterates over it | Satisfied in |
| --- | --- | --- | --- |
| `policy.OperationCommit` | 4a | `exhaustive` linter (`.golangci.yml:12-18`, `default-signifies-exhaustive: true`): `App.Request`'s switch has **no** `default` (`app.go:4569-4578`) and is flagged the moment the constant exists. `CanApproveForSession` has a `default` (`policy.go:287-288`) and is not flagged. `validateGrant` and `kindString` are `if` chains | 4a (a one-line `case policy.OperationCommit:` in `App.Request`; the explicit case in `CanApproveForSession` is for the reader) |
| `tool.ApprovalRequest.Commit` | 4a | test 13 reads it; `app.ApprovalRequest` copies it later | 4a (tool side), 4b (app side) |
| `ApplyPatch.Touches` (nil by default) | 4a | the existing `apply_patch` tests build `ApplyPatch` with named fields and keep passing with the field nil | 4a |
| `workspace.GitCallFlags`, `GitCallEnv` | 4a | `internal/workspace/worktree_test.go:111`, `:240`, `:910`, `:919`, `:1052` call `worktreeEnv` and `worktreeFlags`, kept as wrappers | 4a |
| `GitOptions.Env` | 4a | the `RunGitWith` tests in `internal/tool`; test 27 | 4a |
| `OperationCommit` through `fileAnswer` | 4b | `TestEveryOperationHasAnAnswer` (`approval_file_test.go:327-351`) skips only command and patch and expects a denial for the rest | 4b (skip `OperationCommit`, add its own rows) |
| `commit` as a top key | 4b | `internal/policy/file_test.go:194` (the `unknown top key commit` row of `TestParseFileRefuses`); the known-keys text at `file.go:196`, matched by tests only as the substring `unknown key at the top level` (`file_test.go:193-195`, `:199-200`) | 4b (the row at `:194` changes to a rejection of a bad value, with the `comit` control; the text at `:196` names `commit`) |
| `ApprovalCommit` | 4b | `receiveApprovalRequest` default, `actionRow`, `toolNameFor`, `openDetail` (`update.go:1633-1648`, `exhaustive` switch over `ApprovalKind`) | 4b |
| `event.ApprovalKindCommit` | 4b | `messages_alias_test.go:56-57` pins the alias of `ApprovalKindLoop` and gets a twin | 4b |
| `git_commit` in the registry | 4c | `agent_profile_test.go:155-163` (the full tool list and the per-profile offered lists), `shadow_test.go:215-225` and `:316` (the type map of a shadow registry; `:211` registers a stand-in named `git_commit` over the real tool, which `Register` replaces by name, `tool.go:97-101`, so that test still passes and the real tool is covered by test 35), `tool/tools_test.go:598` (the read-tool list), `agent/profile_test.go:17` (`realTools`) and `:159` | 4c |
| `git_commit` called in an existing test | 4c | `cmd/kirsch/run_shadow_e2e_test.go:468` calls `git_commit` as an unknown tool today; once registered the call meets the shadow refusal, counted toward exit 4, and the expectation for that call changes. `internal/app/hooks_failure_test.go:263` calls it under the read-only latch, which refuses before the registry (`app.go:513`), so its expectation (a `policy_denied` refusal naming the hook) does not change. `internal/tool/shadow_tools_test.go:62-72` uses the name only | 4c |
| `readOnlyRemoves` | 4c | `agent/profile_test.go` read-only cases; test 34's exact offered list | 4c |
| session line type `commit` | 4d | no test enumerates the `eventType*` constants (m8-d8 section 9 table) | 4d |
| prompt text | 4c | `prompt_test.go` markers and stability | 4c |

## 8. Tests

Real git repositories in `t.TempDir()` for every tool test: a helper `newRepo(t)` runs `git init`, sets `user.name`, `user.email`, `commit.gpgsign=false` and `core.hooksPath` unset **in the repository**, makes one commit, and returns the root and a `*workspace.Workspace`. The process `HOME` and `XDG_CONFIG_HOME` are set to empty temp folders so the developer's own git config cannot leak in, and `GIT_CONFIG_NOSYSTEM=1`. A fake `Approver` records the request and returns a scripted decision. Each test lists what it pins and its **control**, the case that must be able to fail. Where a test arms a git feature (a hook, a filter, `hook.<event>.enabled`, intent-to-add) its control is a plain `git` call in a copy of the repository that **does** run or show it; a feature that is not armed on the build's git is reported and skipped with a message, not counted.

**Step 4a, `internal/tool`, `internal/policy`, `internal/workspace`:**

1. `TestGitCommitTwoPatches`: two patches modify `a.txt` and add `b.txt` (recorded through `ApplyPatch` with a `TouchSet`, as the app wires it); one `git_commit`; `git log -1 --format=%B` ends with exactly the two trailers; `git status --porcelain` is empty for both files. Control: the same call with `Identity` returning `ok=false` is refused and HEAD does not move.
2. `TestGitCommitNoStrayStaged`: `other.txt` staged by the user, `loose.txt` modified and unstaged; set is `{a.txt}`. After the commit `git diff --cached --name-only` is `other.txt`, `git diff-tree` of the commit lists only `a.txt`, `loose.txt` is still modified. Control: a plain `git commit -m x` in a copy of the same repository commits `other.txt` (the test proves the stray file would have been taken).
3. `TestGitCommitOutsideChanges`: (a) `a.txt` was modified by the user before the first patch (`Begin` sees it): not committed, reason `had uncommitted changes before the first patch`; (b) `b.txt` edited by the user after the patch: not committed, `changed after the last patch`; (c) `c.txt` patched and untouched: committed; (d) **the edit between two patches**: patch 1 changes `d.txt`, the user edits `d.txt`, patch 2 changes `d.txt` again: `d.txt` is left out, `changed between two patches (not by Kirsch)`, and it **stays left out after the user reverts their edit** (the mark is sticky); (e) a file rewritten by a stand-in for a `patch_applied` hook after patch 1 and not patched again: left out through the commit-time fingerprint; (f) patch 1 and patch 2 to `e.txt` with no edit between: committed, with both patches' content. A second patch to `a.txt` does not turn its `Before` clean. A `Before` of `unknown` (git unavailable) is left out. Control: (c) and (f), and (d) with the edit step removed.
4. `TestGitCommitRename`: tracked `old.go` renamed to `new.go` by one patch (both entries). The commit, read with `--no-renames`, holds `D old.go` and `A new.go`; the tree is clean. Control: a patch that touches only `new.go` of an untracked file leaves `old.go` untouched.
5. `TestGitCommitNewFilesAndIndexLock`: an untracked file and a deleted tracked file commit together. Then, with `.git/index.lock` created beforehand, the same call fails (the add itself fails, before any change) and afterwards the index file is byte-identical to before, `git ls-files` does not list the new file, HEAD is unmoved, and the set still offers both. Control: without the lock it commits.
6. `TestGitCommitOddPaths`: files named `-n`, `--amend`, `-m x`, `a b.txt`, `*.go`, `[abc].txt`, `:(top)x`, `:!x`, a name with a newline, and a non-UTF-8 name (skipped where the filesystem refuses it). Each is committed by exact name. **Bystander files `a.go` and `a.txt` hold uncommitted modifications** (tracked, edited, unstaged, not in the set), so a glob (`*.go`, `a.*`) would take them if the call read pathspecs as patterns; after the commit they are still modified and not in the commit. Control: the same call with `--literal-pathspecs` removed through the `argv` seam commits a bystander.
7. `TestGitCommitRefusals`: not a repository; workspace below the top level; detached HEAD; unborn HEAD; `MERGE_HEAD`; `CHERRY_PICK_HEAD`; `rebase-merge/`; a path in a submodule (that path is left out and the rest commits; with only submodule paths, refused); no identity (`user.useConfigOnly=true`, empty `HOME`); `commit.gpgsign=true`; empty offer; more than 200 files. Each refusal leaves HEAD and the index bytes unchanged and writes no `.git/index.lock`. Control: a clean repository commits.
8. `TestGitCommitRunsNoHook`: with `skipConfigCheck` set (so the flag layers are what is tested; test 22 covers the refusal): `pre-commit`, `prepare-commit-msg`, `commit-msg` and `post-commit` in `.git/hooks`, each writing its own marker; then again from a tracked folder named by `core.hooksPath`; then configured hooks whose **friendly name differs from the event name** (`hook.lint.event = pre-commit` with `hook.lint.command`, `hook.notify.event = post-commit` with `hook.notify.command`), and one whose friendly name equals its event, when `git version` knows the keys. After a commit through the tool **no marker exists**. Controls, one per hook, each proving it is armed: a plain `git commit` in a copy writes the marker; and the `argv` seam removing `hook.<event>.enabled=false` lets the configured hook run (a hook that is not armed on the build's git is reported and not counted, as m8-d5 test 3).
9. `TestGitCommitMessageRules`: a table of refusals (a control byte, NUL, a bidi override, U+2028, a lone CR, invalid UTF-8, empty, blank first line, a 101-rune subject, a 4097-byte body, 101 lines, `kirsch-session: x` and `Kirsch-Model:` lines in any case) and of normalisations (CRLF, trailing spaces, extra leading and trailing blank lines) with the exact expected text. A message starting `-`, `--amend` or `#` is committed verbatim. Control: a plain two-line message passes.
10. `TestGitCommitTrailers`: the exact two lines, in their own final paragraph, readable by `git interpret-trailers --parse`; an endpoint or model holding a space, a newline or an escape is cleaned to `_`; a model message ending in `Co-authored-by:` keeps its line in the body and ours is still the parsed trailer block; a session id outside `[A-Za-z0-9_-]{1,64}` is refused. Control: the byte string recorded by git equals the string shown on the approval request (test 13).
11. `TestGitCommitApprovalDenied`: the approver says no, then says cancelled. Result `policy_denied` and `commit rejected`; HEAD, the index bytes and the work tree are unchanged; no intent-to-add entry remains. Control: allow commits.
12. `TestGitCommitStateChangesDuringApproval`: a hook in the fake approver (run between request and answer) in turn: edits a set file; moves HEAD with a plain commit; stages another file; starts a merge; **adds a `hook.x.command`; adds a `filter.x.clean`; adds an `include.path`** (the configuration check of the second look, 3.5). Each yields `tool_input_invalid` naming what changed and **no commit**. Control: no change commits.
13. `TestGitCommitApprovalRequest`: the request carries `OperationCommit`, the exact final message with trailers, the branch, the files with statuses, the left-out files with reasons, and `git hooks: not run`; a request is made exactly once per call; the message git records is byte-equal to the one in the request.
14. `TestGitCommitNeverPushes`: section 6, all three parts and the control, including the configured `post-commit` hook with a friendly name that differs from its event.
15. `TestGitCommitPostCheck`: a seam makes the commit hold an extra file: `internal_error` with the short hash and the differences, and the tool made no further git write. Control: the normal case.
16. `TestGitCommitCancelledAfterCommit`: the `step("after-commit")` seam cancels the context after git commits: HEAD moved, so the result is success and the set drops the files. Control: a cancel at `before-commit` leaves the set intact, no commit, and the rollback of test 21 runs.
17. `TestGitCommitIsNotRepeatable`: a second call right after a success is `nothing to commit`; after a new patch, offered again. No `--amend` ever appears in any argv.
18. `TestTouchSet`: `Begin`/`Applied`/`Forget`/`Reset`; a dropped `PendingTouch` records no entry (a failed patch) but a mark `Begin` made on an existing entry stays; the first `Before` is kept; fingerprints (regular, executable bit, absent, symlink, directory, over the cap, unreadable); **entries are keyed by the exact path**: `A.go` and `a.go` are **two** entries, `Snapshot` marks **both** with the collision reason, neither is offered, and `Forget("a.go")` removes both; a sticky `Left` survives the second patch; concurrent use under `-race`. Control: a second patch changes `After` and not `Before`; two paths with different keys are not marked.
19. `TestGitCommitFlagListAndEnv`: through the `record` seam, **every** call (the commit's own, the configuration read, the status, `ls-files`, and the `Begin` calls of a patch) carries exactly the flag list of 3.1 and an environment equal to `workspace.GitCallEnv` of the process environment: no `GIT_*` name except `GIT_CONFIG_GLOBAL`, `GIT_CONFIG_SYSTEM`, `GIT_CONFIG_NOSYSTEM`, and `GIT_TERMINAL_PROMPT=0`, `GIT_NO_LAZY_FETCH=1` present; a subcommand outside the closed set is refused without running git. **A poisoned parent environment** (`GIT_CONFIG_COUNT=1`, `GIT_CONFIG_KEY_0=core.hooksPath`, `GIT_CONFIG_VALUE_0=<a folder with a hook that writes a marker>`, `GIT_CONFIG_PARAMETERS`, `GIT_AUTHOR_NAME=intruder`, `GIT_EXEC_PATH=<an empty folder>`, `GIT_TRACE=<a file>`): after a commit through the tool no marker exists, the author is the configured one, the trace file was not written, and the commit succeeded. Controls: a plain `git commit` under the same environment writes the marker, the intruder as author and the trace (so each variable is armed); `commit` and `status` are allowed subcommands.
20. `TestOperationCommitIsNeverGrantable` (policy): `CanApproveForSession(OperationCommit)` is false; `Grant(OperationCommit, ...)` returns `ErrCommitGrantForbidden`. Control: a command grant works.
21. `TestGitCommitRollback`: with a new untracked file, the `step("before-commit")` seam fails the run after the add: the result is a failure, `git ls-files --stage` is identical to before (the entry is gone; byte equality is not asked, because `reset` may rewrite stat data), HEAD is unmoved, the set still offers the file. Then the `argv` seam makes the rollback `reset` fail: the result is `internal_error` naming the path and `git reset -q -- <path>`, the set keeps the path, and the next call leaves it out as `already has an intent-to-add entry`. Controls: with the rollback removed through the `argv` seam the entry **remains** in the index (the test could fail); a failure before the add leaves nothing to roll back.
22. `TestGitCommitConfigRefusals`: each of these refuses before any card (the approver is never called), with HEAD and the index bytes unchanged, no `.git/index.lock`, and no marker written: `hook.x.command`; `filter.x.clean`; `filter.x.process`; `filter.x.smudge`; `include.path`; `includeIf.gitdir:/x/.path`; `extensions.partialclone`; `remote.origin.promisor`; `commit.gpgsign=true`; `commit.gpgsign=maybe` (invalid: `git config --type=bool` exits non-zero, S4); a failing config read (the `argv` seam breaks the call). **The `.gitattributes` filter case**: a tracked `.gitattributes` with `*.txt filter=x` and `filter.x.clean` set to a script that writes a marker: the tool refuses and the marker does not exist, and a patch to a `.txt` file through `Begin` does not run it either (its status call is not made, `Before` is `unknown`). The parity pin: the keys m8-d5's `checkFilters` refuses (`filter.lfs.smudge`, `filter.lfs.process`, `hook.x.command`) are all refused here. Controls: (i) a plain `git status` in a copy with the filter configured **does** write the marker, so the filter is armed; (ii) a `.gitattributes` naming a filter `y` with no configuration commits; (iii) `filter.x.required` alone, `hook.x.enabled` alone and `commit.gpgsign=false` or unset commit (the check is by key, not by section).
23. `TestGitCommitIgnoredFile`: `.gitignore` holds `*.log`; a patch creates `x.log` and `ok.txt`. `ok.txt` commits; `x.log` is not committed and the result says `no change to commit (unchanged or ignored)`, with HEAD's tree not holding it. Control: without the ignore rule `x.log` commits.
24. `TestGitCommitNameCollisions`: two set entries `A.go` and `a.go` (both real files on a case-sensitive disk) are both left out, `shares a name with`, and the rest commits. **On a case-insensitive disk** (skipped with a message otherwise): a patch that renames `Readme.md` to `README.md` is two entries with one key, both left out; a patch to `A.go` where git tracks `a.go` is left out as `git lists it as a.go`. Controls: an ordinary rename of `old.md` to `new.md` commits; a patch to `a.go` where git tracks `a.go` commits.
25. `TestGitCommitSymlinkedParent`: `real/` is a folder and `link` a symlink to it inside the workspace (skipped where symlinks cannot be made); a patch records `link/x.go` and another records `real/y.go`. `link/x.go` is left out, `under a symbolic link`, the call does **not** fail, and `real/y.go` commits; a leaf that is itself a symlink is left out through its `unknown` fingerprint. Control: with only `real/y.go` the commit is the same; a plain `git status -- link/x.go` in a copy fails with the "beyond a symbolic link" fatal (the reason the pre-filter exists).
26. `TestGitCommitStatusTable`: one row each for ` A` made by the user's `git add -N` before the patch (`Before` dirty) and after it (an intent-to-add entry at commit time), both left out; `AD` and `MM` left out; a path with both `D ` and `??` left out (`more than one status entry`); an entry the `output` seam injects (`!! x`) left out as `unexpected status`; a staged `A ` of a patched file with an unchanged work tree commits. Control: a plain modified file commits.
27. `TestRunGitWithEnv` (`internal/tool`): with `GitOptions.Env` set, the child sees exactly that environment (a `GIT_` variable `gitEnv` would keep is present because the caller put it there); with it nil, `gitEnv()` still removes the pathspec and repository variables as today. Control: the existing `RunGitWith` tests pass unchanged.

**Step 4b, `internal/app`, `internal/policy`, `internal/tui`, `internal/event`:**

28. `TestCommitApprovalNeverAutoApproves` (app): with the patch level `all`, a patch approves with no card and a commit still sends `ApprovalRequestedMsg{Kind: "commit", CanApproveForSession: false}` with no grant scope; `Resolve` with a session outcome is downgraded to allow-once with the notice and **no** `scope_granted` line is written. Control: the patch at the same level is auto-approved.
29. `TestFileCommitKey` (policy): `commit = "allow"` parses; `"ALLOW"`, `"deny"`, `true`, `1`, a table and a duplicate key each refuse the file without repeating the value; a file whose only key is `commit` is refused as approving nothing; the summary reports it; the unknown-key message names `commit`. `FileDecider.Commit`: no key denies with the fixed reason; the key, `kirschWorktree` true and `kirsch/t1` approves; the key with `kirschWorktree` false (the main checkout, a branch the user made) denies with the worktree reason, **including a branch named `kirsch/t1` that is not a Kirsch worktree**; each of the five protected branch names denies, in lower, upper and mixed case; a file under `paths_deny` denies. Control: the same call with the key set and the worktree true approves. The m8-d3 row at `file_test.go:194` is changed, with its own control that `comit` still is unknown.
30. `TestEveryOperationHasAnAnswer` (changed): `OperationCommit` is answered by the commit branch; every other value is still denied; the lock-not-held, strict-profile and cancelled-turn denials apply to a commit as to a patch.
31. `TestApprovalCommitCard` (tui): a `commit` request renders the title, the message block, the files, the left-out block and `git hooks: not run`; the action row is `[y] approve   [n] reject   [d] detail`, with no `[a]` and no `[d] view diff`; pressing `a` leaves the approval pending; `d` opens the detail modal; the resolved line names `git_commit`; escape sequences and newlines in the message and in a path render as neither. Control: a command card still offers `[a]`.
32. `TestApprovalKindCommitAlias`: `tui.ApprovalKindCommit == event.ApprovalKindCommit == "commit"`.

**Step 4c, `internal/app`, `internal/agent`, prompt, `cmd/kirsch`:**

33. `TestCommitSetLifecycle` (app): a patch that is approved and applied enters; rejected, denied by policy, failed to stage and failed after approval do not; a shadow App's OK proposal does not; `/new` clears; a resumed session starts empty and `git_commit` says there is nothing; `/undo` success forgets the undone paths and a refused or part-failed undo keeps them; a `patch_applied` hook that rewrites the file makes it `changed after the last patch`; a successful commit drops the committed paths and keeps the left-out ones. **After an undo of a later patch**: patch 1 changes `a.go`, patch 2 changes `b.go`, `/undo` undoes patch 2: the offer holds `a.go` and not `b.go`, and `b.go` is back to its earlier content; and with patch 1 and patch 2 both changing `a.go`, `/undo` forgets `a.go` although patch 1 stands, so the offer is empty. Control: the applied patch is offered, and without the undo both files are.
34. `TestGitCommitProfilesAndLatch`: the read-only policy removes `git_commit` by name from a profile with no list; **over the real registry, a read-only profile with no `tools:` line is offered exactly `read_file`, `list_files`, `search_code`, `git_status`, `git_diff`** (Q27); `review` is unchanged; a `tools:` line may name it; a careful profile asks; the read-only latch refuses it with the latch text. Control: the default profile offers it. The tool-list expectations named in the class check are updated here, with `run_shadow_e2e_test.go:468`.
35. `TestShadowRefusesGitCommit`: shadow run, patches proposed and approved, then `git_commit`: the shadow refusal, counted, repository unchanged, set empty. Control: the same session without `--shadow` commits.
36. `TestGitCommitInWorktree` (app, a real linked worktree): the commit lands on `kirsch/<name>`; the main checkout's `HEAD`, index and status are byte-equal before and after. Control: the worktree's own `HEAD` moved.
37. `TestGitCommitFiresNoKirschHook`: a configured `patch_applied` and `command_finished` hook does not run for a commit. Control: it runs for an `apply_patch` in the same session.
38. `TestSystemPromptGitCommit`: the static prompt says `git_commit` is the only git write **tool**, still lists no push, branch, merge, tag, stash, reset, amend and force tool, says to commit only when asked, tells the model not to use `run_command` to commit or push in its place, holds no `Kirsch-Session` value and is byte-stable. Control: the old sentence "no commits" is gone.

**Step 4d, `internal/session`:**

39. `TestCommitSessionLine`: after a commit the file holds one `commit` line with the turn, the full id, the subject and the files; it comes after the `tool.completed` of the call; subject and names are cleaned and capped; no body, no trailer, no author. A failed or rejected commit writes none. Resume and repair ignore it, and `HoldsNoTurns` and `HoldsOnlyChoices` are false for a file that holds turns and a `commit` line. Control: an unknown type `zzz` is treated the same way.

**Step 4e, `cmd/kirsch` (the fake model of `run_approve_e2e_test.go`, `newE2E`):**

40. `TestRunCommitNeedsTheKey`: patch approved by the file, then `git_commit`; (a) no file: exit 4, `approval_denied` source `decider`, HEAD unchanged; (b) a file without the key: exit 4, `approval_denied` source `policy-file`, HEAD unchanged; (c) with `commit = "allow"` and `--worktree`: `approval_granted`, one commit on the worktree branch with both trailers, exit 0, the stream's event types are those of `TestRunNoHooksUnchanged` plus the approval and tool lines and **no `commit_made` or other new type**. Control: (c) against (a) and (b).
41. `TestRunCommitOnlyInWorktree`: the same file in a run **without** `--worktree`, on `main` and on a feature branch the test checked out (named `kirsch/other`): both denied with the worktree reason, exit 4, HEAD unchanged. Control: `--worktree` approves.
42. `TestAcceptanceTwoPatchesOneCommit`: the milestone's acceptance line, end to end with a stray staged file: two patches, `git_commit`, `git log -1` shows both trailers, `git diff --cached --name-only` is the stray file only.

**Step 4f:** docs; no test requires them (the doc tests read `usage.md` for slash commands and highlights only, as m8-d8 section 9 found), so the check is `npm run check` and the review.

## 9. Build split

Each step is reviewed on its own before the next starts, and **each step leaves `npm run check` green on its own** and leaves Kirsch's behaviour unchanged for a user until 4c registers the tool. No step relies on a later one to satisfy a test, a linter or a doc check (the class check of section 7).

- **4a. The tool, the set, the operation, the shared git policy.** `internal/tool/git_commit.go`, `internal/tool/commit_set.go`; `internal/tool/apply_patch.go` (`ApprovalRequest.Commit *CommitProposal`, and the optional `Touches` field with its `Begin` and `Applied` calls, nil in production); `internal/tool/git.go` (`GitOptions.Env`); `internal/workspace/worktree.go` (export `GitCallFlags` and `GitCallEnv`, with the m8-d5 names kept as wrappers, so its tests are the pin that nothing changed); `internal/policy/policy.go` (`OperationCommit`, `ErrCommitGrantForbidden`, the two switch cases); the one-line `case policy.OperationCommit:` in `App.Request`'s switch (`app.go:4569`) because the `exhaustive` linter fails it the moment the constant exists; and tests 1 to 27. The tool is not registered, `Touches` is not set and nothing calls either. Behaviour of the program: none.
- **4b. The approval kind, both frontends.** `event.ApprovalKindCommit` and its docblock, `tui` alias, card kind and rendering, `policy.File` `commit` key (with the known-keys text at `file.go:196`) and `FileDecider.Commit` and the summary, `fileAnswer` case with the `WorktreeInfo` read, `App.Request` display, `kindString`, `app.ApprovalRequest.Commit` and its copy in `RequestToolApproval`, `approval.commit`. Tests 28 to 32, and the changed existing tests (`TestEveryOperationHasAnAnswer`, the m8-d3 `commit`-unknown row at `file_test.go:194`). With no registered tool, no commit request can arise, so the new paths are exercised by tests that call `App.Request` directly.
- **4c. Wiring and the prompt.** Register the tool in `New`, create the `TouchSet` and set `ApplyPatch.Touches` and `GitCommit.Set`, `Reset` in `installSession`, `Forget` after `Undo`, the identity function, `readOnlyRemoves`, `system_static.md`, and the updated tool-list expectations of the class check (with `run_shadow_e2e_test.go:468`). `toolExecutor.Invoke` is not changed for the set. Tests 33 to 38. After this step a user can commit.
- **4d. The session line and the spec.** `session.eventTypeCommit`, `Store.RecordCommit`, `CommitOutcome` and its write in `toolExecutor.Invoke`, and the §7 paragraph, the §3 tool-table row, the amended `kirsch-plan.md:348` sentence and the numbered amendment in `plan/spec/kirsch-plan.md`, **in the same commit**. Test 39.
- **4e. End-to-end.** `cmd/kirsch` tests 40 to 42. No production behaviour changes in this step.
- **4f. Docs and plan.** `doc/usage.md` (a "Committing" subsection near "Patches", `:1631`, and the approval-model text at `:1571`, saying: when the model may call it, that every `git_commit` asks, no `[a]`, what the card shows, what is left out and why, that hooks and filters are not run and that a configured hook, filter, include or partial clone refuses, that signing refuses, that it never pushes, and the `kirsch run` key and its `--worktree` condition), `doc/how-it-works.md:82-92` (the sentence "The model has no tool to commit" and the table row; **the paragraph on `run_command` running a git write, `:83-90`, stays**, reworded to "no other git write tool", and gains one sentence: a `run_command` approval, allow entry or session grant that matches `git commit` approves that command with no commit card, no file list and none of the checks of `git_commit`, so "every commit asks" is a claim about `git_commit` only), `doc/hooks.md:431-435` (one sentence), `CHANGELOG.md` (bullets under the single `## [Unreleased]`, never a second heading), `plan/milestones/milestone-8.md:41` (an "amended" note in the style of row 40) and the m8-d11 note (no new event type; the policy file's `commit` key is for `doc/headless.md`, which does not exist yet: no page documents the approval file today, a search of `doc/` for `paths_deny` finds none), `plan/PROGRESS.md` at merge. No tick in the master checklist. `doc/configuration.md` is unchanged (no config key is added). `doc/wiki/` is a release-prep item, as m8-d8 says.

## 10. Open questions, restrictive defaults

**The reading of "restrictive" used here** (stated once, so the operator can overturn any default by naming its row): the operator's instruction is that each open question takes the restrictive choice. For a commit that means two things. First, **no change that Kirsch did not make, and the user did not approve as a patch, is committed**: a file with changes Kirsch did not make is left out (before the first patch, between two patches, after the last patch, or staged differently), a mismatch between the approved and the committed list is an error, and the card shows the exact message and file list. This holds within the residual windows named in 2.4 (milliseconds around a write and around git's read), and it is a statement about files and paths: the card shows names, not content, because the content was approved when each patch was. Second, **everywhere else the tool does less**: no code runs on commit (no hooks, no filters, no included configuration, no signing program, no inherited git variable that changes behaviour), no grant, no editing, no model choice of paths, no push, no event beyond the existing ones.

| ID | Question | Default taken | Other way |
| --- | --- | --- | --- |
| Q1 | `commit.gpgsign=true` configured, or unreadable | Refuse, with a line telling the user to commit by hand or turn it off for the repository. Kirsch neither signs nor overrides signing off. An invalid value (`maybe`) refuses too | Let git sign with no terminal and fail if gpg cannot; or add an `--no-gpg-sign` path the user approves on the card |
| Q2 | Git's own hooks | None run: refusal when a `hook.*.command` is configured, null `core.hooksPath`, per-event switches, `--no-verify`; the card says so | Run `pre-commit` and `commit-msg`, accepting that a patch can edit a tracked hook script |
| Q3 | Edit the message in the card | No: approve or reject | An edit key that returns the edited text to the tool, which re-validates and re-shows it |
| Q4 | Can the model name the files | No `files` input; the whole eligible set | An optional `files` that may only narrow the set |
| Q5 | Resume | The set is not rebuilt; after a resume nothing is touched in this process | Rebuild from sealed `applied` checkpoint lines with fingerprints, and treat `Before` as unknown |
| Q6 | After `/undo` | The undone paths leave the set, even when an earlier patch to a path still stands | Keep the paths and let the fingerprint check leave them out |
| Q7 | A file with changes Kirsch did not make (before the first patch, after the last, or staged differently) | Left out, with the reason in the card and the result | Commit the whole file with a warning; or refuse the whole commit |
| Q8 | Session grants and a patch level for commits | None: every `git_commit` asks. A `run_command` grant for `git commit` is a separate thing and is not blocked (5.2) | A session grant of `git_commit` for a stated number of commits; or refuse `git commit` in `run_command` while `git_commit` exists |
| Q9 | `kirsch run` with `commit = "allow"` | Approves only in a run started with `--worktree`, on the `kirsch/<name>` branch Kirsch made, off the five protected names (compared case-insensitively) and for paths outside `paths_deny`; a file that has only `commit` stays refused as approving nothing | Approve on any `kirsch/<name>` branch, or on any branch off the five protected names; or a `commit_branches` key; or let `commit` alone count as approving something |
| Q10 | A `commit_made` event on the stream | None: `tool_completed`, the approval lines and the session line carry it | A new event type with the id, subject and files, added to `jsonfe.Types` and m8-d11's schema |
| Q11 | Is the `commit` session line flushed | No: queued, like `nudge` and `hook_ran`; a crash between the commit and the next flush can lose the line, never the commit | A flushing form that returns an error into the turn |
| Q12 | A workspace below the repository top level | Refuse | Pass `--relative`-style translation for paths and statuses |
| Q13 | The first commit of a repository (unborn `HEAD`) | Refuse | Allow it, with `--only` replaced by adding the paths |
| Q14 | A set path that is ignored | Not committed (it has no status entry), and the result says `unchanged or ignored` | Refuse the whole commit naming it, so an ignored patched file is never silent |
| Q15 | A set path inside a submodule | Left out, `inside a submodule` | Refuse the whole commit |
| Q16 | A model message that ends in its own trailers | Kirsch's trailers are always a separate last paragraph | Merge into one block, which makes git list the model's trailers as well |
| Q17 | Size limits | At most 200 files and 64 KiB of path bytes per commit; message 4096 bytes, subject 100 runes, 100 lines | `--pathspec-from-file` with a stdin helper in `RunGitWith`, no file cap |
| Q18 | The git flag list and environment | Reuse: step 4a exports `GitCallFlags` and `GitCallEnv` from `internal/workspace` and m8-d5 calls them through wrappers, so there is one list | A copy in `git_commit.go`, pinned by a parity test (the first draft's choice); costs drift risk, spares a small edit of m8-d5's file |
| Q19 | Detached `HEAD` | Refuse | Allow, naming the commit's loss risk on the card |
| Q20 | `git diff --stat` on the card | Not shown; file list and statuses only | A stat line for tracked paths, computed with the same flags |
| Q21 | Any `include.path` or `includeIf.*.path` in git configuration | Refuse, in any scope. An included file can define a filter or hook command, and a tracked one can be changed by a patch. Cost: a user whose global config uses `includeIf` (a common work and personal identity split) cannot use the tool until it is removed | Check the merged configuration instead of refusing on the directive (every key of the included files is then seen at the check, leaving a window of milliseconds between check and commit); or refuse only an include whose resolved path lies inside the work tree |
| Q22 | `GIT_AUTHOR_*` and `GIT_COMMITTER_*` (and every other `GIT_*`) in the process environment | Ignored: removed by prefix, as m8-d5 does; the author comes from git configuration. Cost: a user who sets identity only through those variables gets the no-identity refusal | Keep the identity variables and the dates, and document that they decide the author |
| Q23 | A configured clean, smudge or process filter | Refuse whenever one is configured, whether or not a `.gitattributes` file uses it. Cost: a machine with git-lfs in its global config cannot use the tool | Read `.gitattributes` and refuse only when a file of the set matches; or allow `smudge` alone, which a commit never runs |
| Q24 | A partial clone | Refuse, and set `GIT_NO_LAZY_FETCH=1` as the second layer | Allow it and accept a lazy fetch from the promisor remote during `status` |
| Q25 | Two set paths that share a `pathkey.Key`, or a status path that differs from the patch's path only by key | Both entries are left out; git's spelling is never substituted. Cost: a case-only rename is never committed by the tool, and neither are two real files that differ only in case | Commit them when the disk is known to be case-sensitive; or refuse the whole call |
| Q26 | A path edited between two patches, or dirty before the first | Left out for the rest of the session; reverting the edit does not clear it | Let a mark clear when the fingerprint matches `After` again, or when the user says so on a card |
| Q27 | `readOnlyRemoves` is a denylist | Keep it, add `git_commit`, and pin by test 34 that a read-only profile with no `tools:` line is offered exactly the five read tools, so a later tool fails the test until someone decides | Make it an allowlist of the five read tools in code: safer by construction, but it changes what `policy: read-only` means for every custom profile and is outside this deliverable |

## 11. What is not in this deliverable

- No other git write: no `git_add`, branch, amend, reset, stash, tag or push, and no `files` input.
- No hook of Kirsch's own for a commit, and no change to the four events or `doc/hooks.md` beyond one sentence.
- No config key; the only new file key is `commit` in the approval file.
- No change to the verify nudge, the checkpoint format, the shadow list or the read-only list (the latter two refuse by being closed).
- No change to m8-d5's behaviour: two of its helpers are exported and kept under their old names, and its tests are unchanged.
- No `doc/headless.md` (m8-d11).
- No push, and no code path that could, by design (section 6).

## 12. Revision 1 (2026-12-30): answers to review 3

Review 3 (code-reviewer, NOT APPROVED) found three CRITICAL and eight WARNING items and four SUGGESTIONS. Where an answer changes a decision, the restrictive choice was kept and is a row of section 10. Every line cited by a new statement was re-read at the head named above.

| Finding | Answer | Where |
| --- | --- | --- |
| C1 an edit between two patches is committed | `Begin` on a path already in the set compares the file with the stored `After` and sets a sticky `Left` on any difference; 2.2's hook claim and section 10's wording corrected | 2.1, 2.2, 2.4, 10; tests 3 (d, e, f), 18; Q26 |
| C2 `pathkey.Key` merges two files into one entry | the set is keyed by the exact cleaned path; the fold only detects collisions, and every colliding entry (and a status path that differs only by key) is left out | 2.1, 3.2, 3.3; tests 18, 24; Q25 |
| C3 hooks, filters, inherited environment | m8-d5's environment policy adopted by export; configuration check (hook commands, filters, includes, partial clone) in the preflight, in the second look and in `Begin`; flags and environment on every call; per-event switches kept as a second layer | 0, 3.1, 3.4 step 5, 3.5, 3.7, 3.9, 2.4; tests 8, 12, 14, 19, 22, 27; Q2, Q18, Q21 to Q24 |
| W1 `Begin` placement contradicts | decided: inside `ApplyPatch`, after approval and checkpoint, before `handle.Commit()`; `Applied` right after it; P1 residual restated | 2.2, 2.4, 7, 9 |
| W2 status table | ` A` added; "anything else is left out"; the second look runs before the intent-to-add | 3.3, 3.5, 3.6; test 26 |
| W3 rollback untested | `commitSeam` with `step`, `argv`, `record`, `output`; a reset that fails is reported and leaves a ` A` entry that the next call leaves out | 3.1, 3.6; tests 5, 16, 21 |
| W4 weak controls | bystanders modified; hook friendly name differs from its event; configured `post-commit` hook in the push test | tests 6, 8, 14 |
| W5 Q9 | default is `--worktree` only, on the `kirsch/<name>` branch Kirsch made, protected names compared case-insensitively | 5.3, 10 (Q9); tests 29, 40, 41 |
| W6 build split and class check | `ApprovalRequest.Commit` in 4a; `file.go:196` text in 4b; `CanApproveForSession` has a `default`, the class-check row is corrected to `App.Request`; `run_shadow_e2e_test.go:468` and the m8-d3 row at `file_test.go:194` listed | 5.1, 7, 9 |
| W7 prompt and docs | "no other git write tool"; the `run_command` paragraph stays in 4f; a `run_command` grant bypasses "every commit asks", said in 5.2 and 4f | 0, 1.3, 5.2, 9 (4f) |
| W8 missing tests | ignored file, case-only rename, symlinked parent, `/undo` of a later patch, user's intent-to-add, `.gitattributes` filter, invalid gpgsign, the C1 case, each with a control | tests 3, 22, 23, 24, 25, 26, 33 |
| S1 `readOnlyRemoves` denylist | kept, with an exact-offer test as an allowlist in effect; allowlist listed as an open question | 1.2, 10 (Q27); test 34 |
| S2 export one workspace function | `GitCallFlags` and `GitCallEnv` exported | 3.1, 7, 9; Q18 |
| S3 `Before` dirty lasts the session | said in 2.4 | 2.4 |
| S4 an error from the gpgsign read means refuse | any outcome other than unset or a valid `false` refuses | 3.4 step 7; test 22 |

New or changed open questions in this revision: Q9 (worktree only), Q18 (export is now the default), Q21 (includes), Q22 (inherited `GIT_*`, identity), Q23 (filters), Q24 (partial clone), Q25 (name collisions), Q26 (sticky left-out), Q27 (read-only denylist). Q1, Q2 and Q8 are reworded.
