# m8-d4: Shadow mode, design

Status: design for review. No Go code is written by this document. The build implements it as four coding steps, A to D (section 10), each followed by its own review.

Done-when, from `milestone-8.md:36` (m8-d4):

> `--shadow`: patches validated and recorded as `patch_proposed` with full diff, not applied; tree-modifying commands refused; report lists proposed patches

The operator's acceptance line is `milestone-8.md:49`: "Same with `--shadow`; tree unchanged; `kirsch session export --md` shows the proposed diff." The export is m8-d10; this deliverable writes the record it reads (section 9).

**One change to the row.** The row says "tree-modifying commands refused". This design refuses **every** `run_command`, because "tree-modifying" is a class of bypass and not a list of names, and no command can be proved read-only (section 4). The row is amended (`milestone-8.md:36`, marked "amended 2026-12-29, m8-d4") and open question U1 puts the choice to the operator.

Decisions already made that bind this note:

- **M8.5 hooks plan** (`milestone-8.5-hooks.md:513`): in shadow mode a patch is not written, so `patch_applied` does not fire, and a `patch_proposed` is not a `patch_applied`. This note keeps that. The same line says a command that ran fires `command_finished`; that sentence cannot hold here, because no command runs and no hook runs (section 6, U7), and the plan amendment (section 10.5) marks it superseded.
- **m8-d6** (`m8-d6-checkpoint-design.md:66`, `:388`): a patch that is only proposed never reaches `Commit`, so it has no checkpoint. If m8-d4 wraps `Commit`, `Begin` stays immediately before the real `Commit`. This design does not wrap `Commit`: it never calls it (section 3.1).
- **m8-d3** (`m8-d3-policy-file-design.md`): a headless run denies everything unless `--approve` names a file. Shadow mode never widens that (section 3.2, U3).
- **m8-d1 and m8-d2**: a headless run starts a new session and never resumes one (`cmd/kirsch/run_driver.go:446-448`); the exit codes and their precedence are fixed (`cmd/kirsch/run_observe.go:22-32`, `:331-346`).
- **Operator decisions of 2026-12-24 and 2026-12-29** (mission brief): the design is reviewed before any build; each open question takes the more restrictive choice and is listed for the operator (section 13); no change to the TUI.

Every claim about the existing code names the file and line it comes from, read at the head of the v0.4.0 integration branch. Where the plan text and the code disagree, the code is followed, and section 0 says where. One git behaviour was **observed** (run in a throwaway repository made outside the kirsch checkout, with git 2.48.0); every other statement about git is **documented** (git's manual or source, not run) and marked so. Nothing was run in the kirsch repository or its worktrees.

**Mission filter** (`milestone-8.md:8`: one loop, one session, one pane; patch-only editing; approval-first; local-first; tool output as data):

- *Approval-first.* A shadow run has no person to ask. A patch still goes through the same approval the real run would use, so the proposals are the ones a real run would have applied. The flag never approves anything the policy would deny.
- *Patch-only editing.* The model's only way to change a file stays `apply_patch`; in a shadow run that tool records instead of writing. The model gains no new way to edit, and loses `run_command`.
- *Local-first.* No network, no new dependency.
- *Tool output as data.* A proposed diff is text the model wrote. It is cleaned before it reaches a terminal (section 8) and is never read as an instruction.

## 0. What the code does today (verified)

- **`apply_patch` stages before it asks, and staging writes into the working tree.** `ApplyPatch.Invoke` parses (`internal/tool/apply_patch.go:184`), resolves every path (`:190-211`), calls `patch.Stage` (`:214`), asks for approval (`:230`), checks the context (`:253`), calls `Checkpoints.Begin` (`:263`) and `handle.Commit()` (`:280`). `Stage` writes each changed file's new content to a temp file made with `os.CreateTemp` in the **target's own directory**: `applyCreate` (`internal/patch/apply.go:935`), `applyModify` (`:1192`) and a rename with edits (`:1256`). A pure delete and a pure rename write none (`:1224-1234`, `:1239-1248`). The docblock says the handle holds those files "until Commit or Discard" and that they "are not automatically cleaned up if the handle is abandoned" (`:497-501`). So a shadow run that used `Stage` would create and remove files in tracked directories, and a kill between the two would leave them. The milestone row's "owns" column says `apply_patch` dry-run; `Stage` as built is not a dry run of that kind. Section 3.1 adds one.
- **Everything that decides a patch before `Commit` is reusable.** The parser, the path resolution, `patch.CheckDistinctPaths` (reads the disk, writes nothing, `apply.go:416-451`), the hunk placement inside `applyModify` (`:977-1185`, up to the write at `:1187`) and the approval call are separate from the write.
- **`run_command` execs after approval.** The call is `exec.CommandContext` at `internal/tool/run_command.go:231`. The refusals before it go through `refused(t.Approver, ...)` (`:156`, `:168`); `Approver.Refused` is the m8-d3 seam (`apply_patch.go:77-84`).
- **The git tools.** `git_status` runs `git status --porcelain` through `RunGit` (`internal/tool/git.go:53`, `:466-476`). `git_diff` runs `git diff` in two passes (`:317`, `:329`) with `--no-ext-diff --no-textconv` (`:344-350`). `RunGit` removes the repository variables from the environment and adds no `--no-optional-locks`.
- **Observed: `git diff` writes the index even with `--no-optional-locks`.** In a throwaway repository (git 2.48.0) a tracked file was rewritten with identical content, so its stat data no longer matched the index. `git ls-files --debug` printed the index's recorded `mtime` and `ino`. After `git --no-optional-locks status --porcelain` they were unchanged. After `git diff --no-color` they matched the file's new stat data: the index had been rewritten. The same held after `git --no-optional-locks diff --no-color`. So `git status` can be made not to write the index and `git diff` cannot, with that flag. The comparison was of the index's recorded stat data (`ls-files --debug`), not of the file's bytes, because this step's rules forbid naming a path under `.git` in a command; the build's snapshot test compares the bytes (section 11).
- **Every `kirsch run` already starts with a plain `git status`.** `Workspace.refreshMeta` runs `git status --porcelain` through `w.git`, with no flags (`internal/workspace/workspace.go:480-515`, the status call at `:508`; `git` at `:465-468`). `Branch()` and `IsDirty()` call it (`:414-427`), and the session prompt's environment block calls both (`internal/app/app.go:1393-1394`). A read-only variant exists from m8-d6 (`gitReadOnly`, `workspace.go:473-476`: `--no-optional-locks` and `core.fsmonitor=false`; `RefreshMetaReadOnly`, `:439`), but it is used only by `/undo`. Documented: a plain `git status` may refresh and rewrite `.git/index`, and runs the program named by `core.fsmonitor`. So the guarantee of section 2 is already broken at start-up unless the meta read is changed. `workspace.Detect` runs `git rev-parse` only (`workspace.go:96`, `:118`).
- **The other reads.** `search_code` runs `rg --json --no-config ... -- <query> .` (`internal/tool/searchcode.go:176-193`): the query follows `--`, so it cannot be an option, and `--no-config` ignores the user's config. `read_file` and `list_files` only read.
- **Tools are registered in `New` and a name registered twice is replaced.** `internal/app/app.go:1051-1058` registers `read_file`, `list_files`, `search_code`, `git_status`, `git_diff`, `apply_patch` (with `Checkpoints`) and `run_command`; `Registry.Register` replaces by name (`internal/tool/tool.go:96-101`). The registry's names are what the model is offered (`agent_profile.go:322-332` filters them by profile), and a profile-withheld call is answered by `refusal` (`agent_profile.go:338-350`, used at `app.go:483-489`).
- **A successful `apply_patch` is recorded as touched files** (`app.go:493-495`), which `/files` shows and m8-d9's `git_commit` reads. A proposal is not a change.
- **Headless is already strict.** `SetHeadless` (`internal/app/headless.go:60-79`) answers approvals with no card; `approvalOutcomeFor` allows only when the App's answer and the frontend's are both allow-once (`:107-112`). `UndoPlan` and `Undo` refuse on a headless App (`internal/app/checkpoint.go:82-85`, `:1079-1081`). `RefusedApproval` counts a refusal made before approval was asked only when an approval file is loaded (`internal/app/approval_file.go:79-87`).
- **Exit 4.** `Denied > 0` gives 4, below 5, 3 and 2 and above 0 (`run_observe.go:331-346`); a signal outranks all (`run_driver.go:320-329`).
- **Hooks.** The host exists only when a hook is configured (`app.go:1061-1063`), and every entry point returns at once on a nil host (`internal/app/hooks.go:1676-1679`, `:1849-1852`, `:2024-2027`). In `kirsch run` the tool-side events and `session_end` fire (m85-d4); `session_start` is called only on the TUI path at this head (`cmd/kirsch/main.go:959`).
- **Events.** An `internal/event` type holds strings, ints, floats, bools and `[]string` (`internal/event/event.go:4-9`); `jsonfe` lists the lines it writes in `Types` (`internal/jsonfe/jsonfe.go:90-117`) and scrubs every string field before encoding (`:211-228`). `textsafe.Scrub` removes terminal escapes, turns CRLF into LF and replaces every other control character with a bullet (`internal/textsafe/textsafe.go:166-190`). So a CRLF diff written to the stream is not byte-exact (section 9).
- **The session file.** `v` is 1 (`internal/session/event.go:21`); `Resume` and repair ignore a type they do not list (m8-d6 note, section 0, and `kirsch-plan.md` §7). The line limit on reading is gone: `lineReader` has none (`internal/session/lines.go:10-31`).
- **Where `kirsch run` writes.** The session file, its index and lock, the usage file, the trust record and the debug log live under the data and state roots, not under the workspace (`internal/session/lock.go:29-38`; `cmd/kirsch/trust.go:129-152` decides by file identity whether the data root lies inside the workspace). Nothing in the start-up path writes into the workspace; section 11 pins that with a snapshot.

## 1. The design in short

1. `kirsch run --shadow` builds the App as `kirsch run` does, then calls `App.SetShadow()` before anything else. From that call the App holds a **closed tool set**: `read_file`, `list_files`, `search_code`, `git_status` (read-only form), `apply_patch` (shadow form) and `run_command` (refusing form). Every other registered name, `git_diff` and the future `git_commit` included, is replaced by a stub that refuses. The write-capable tool types are not reachable in a shadow App at all (section 5).
2. A patch is **validated in memory** by a new `patch.Validate`, which runs the same hunk placement as `Stage` and writes nothing, not even a temp file. It then goes through **the same approval** as in a real run. Only a patch that validates and is approved is recorded.
3. A recorded patch is a **`patch_proposed`** session line (full diff, paths, validation result), flushed to disk before the tool result returns, and a `patch_proposed` stream line. The model is told plainly that nothing was applied.
4. **Every `run_command` is refused**, with a fixed message, and counts toward exit 4. No name list and no allow-list is used.
5. **No hook runs** in a shadow run. The hook host is not built.
6. The session's git calls are made **read-only**: the start-up branch and dirty read, and `git_status`, use `--no-optional-locks` and `core.fsmonitor=false`. `git_diff` is refused.
7. The final report lists the proposed patches: in plain mode after the model's text, with a size cap and a visible notice; with `--json`, as the `patch_proposed` lines plus a count in `session_ended`.
8. The TUI never enters shadow mode: the flag exists only on `run`, `SetShadow` refuses a non-headless App, and a test pins both.

## 2. The guarantee

**The sentence, which a test can check:** *for every path under the workspace root and under the repository's git directory and common directory, the existence, type, mode, size, modification time, link target and content hash recorded before a `kirsch run --shadow` process starts equal those recorded after it ends, whatever the model asks.*

What the sentence covers: the working tree, the index, `HEAD`, refs, `config`, hooks, objects, and the `worktrees` folder under the git directory. It is checked by walking both and comparing, directories included. A directory's modification time moves when a file is created or removed in it, so the walk also catches a temp file that was created and removed again.

What it does not cover, stated so no reader assumes more:

- **Access times.** Reading a file may update its access time on the volume's own rule. The snapshot leaves it out.
- **The data root.** The session file, index, lock, usage file, trust record and debug log are written outside the workspace. A run whose data root, state root or session folder lies inside the workspace, or inside the repository's git directory or common directory, **does not start**: exit 1, before any model call (`kirsch run: shadow: ...`). The test is by file identity, through the walk `dataRootInsideWorkspace` makes (`cmd/kirsch/trust.go:129-152`), extended to the two git directories. Fails closed: an error from the walk refuses the start.
- **Programs the operator's own configuration names.** `git status` hashes a file whose stat data changed, which runs the repository owner's clean filter if one is configured, and a filter such as git-lfs can write under `.git`. The m8-d6 note says the same of its own git calls (`m8-d6-checkpoint-design.md:404`). Kirsch does not cause it and cannot rule it out; the model cannot set a filter, because it can write nothing. `git_diff` would run the same filters and is refused for the index reason, not this one (section 5). The `rg` binary and `git` itself are found on `PATH` as everywhere else.
- **Another process.** Anything else that writes the workspace while the run goes on is outside Kirsch's control.

The restrictive reading of the sentence is the test, not the argument: the build's guarantee test (section 11, `TestShadowEveryWriteRouteLeavesTreeAndRepoIdentical`) drives a model that tries every route of sections 3 to 5 and compares the two snapshots.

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

**How it shares code with `Stage`.** The three apply functions each do two things: compute the new content, then write it to a temp file (`apply.go:888-962`, `:977-1221`, `:1237-1324`). The build splits each into a pure function that returns the content, the mode to give it and the moves, and the unchanged temp-file write. `Stage` calls both; `Validate` calls the first only. For a rename with edits, which today copies the old file to a temp file and runs `applyModify` on the copy (`:1256-1311`), the pure function takes the old file's bytes and returns the edited bytes. The mode logic (`NewMode`, `CreateMode`, the old file's permission bits) is part of what `Stage` writes and not of what `Validate` reports; `Validate` does not compute a mode.

This is the one change to existing staging code, and it must not change what `Stage` does. Two tests fence it: `TestValidateAgreesWithStage` runs every case of the existing apply tests through both and requires equal error kinds, equal moves and equal content (read from the staged temp file before `Discard`), and `TestValidateWritesNothing` runs `Validate` over a tree whose directories are mode `0555` and requires success, where `Stage` fails on `CreateTemp` (skipped when the tests run as root).

**What `Validate` does not simulate.** `Commit`'s own failures (a backup that cannot be made, a rename that fails, a target that changed after staging, `apply.go:610-650`). A proposal is validated against the tree as it stood when the call ran. The report says so (section 8).

`ShadowApplyPatch` (`internal/tool/shadow_apply_patch.go`, a distinct type) runs, in this order:

1. parse (`patch.Parse`);
2. resolve every path through the workspace, target and rename source, with the same `refusedByWorkspace` reporting as `ApplyPatch` (`apply_patch.go:195-210`);
3. `patch.Validate`;
4. `Approver.Request` with the original changes, exactly as `ApplyPatch` sends them (`:230-235`);
5. on a denial, `Fail(KindPolicyDenied, "patch rejected")`, the text `ApplyPatch` uses (`:245`);
6. a context check;
7. `Proposer.Propose` (section 3.3). On an error the patch is not proposed.

It holds no `Checkpoints` field and its source imports nothing that writes: no `patch.Stage`, no `Commit`, no `os.WriteFile`, `os.Rename`, `os.Remove`, `os.Create`, `os.Mkdir*` or `exec` (a test reads its source and fails on any of them, section 11). A parse or resolve failure is returned as `ApplyPatch` returns it, so the model sees the same errors in both modes.

### 3.2 Approval in shadow mode (U3)

A patch goes through approval exactly as in a real run: `RequestToolApproval` and `askApproval` (`app.go:4600-4651`, `:4448-4510`), then, with `--approve`, the file's answer (`fileAnswer`). A shadow run is a rehearsal of the real policy, so the proposals are the patches that policy would have applied, and a patch it would deny is denied and recorded as `approval_denied` as usual. It is not proposed.

The consequence, stated plainly: **a shadow run with no `--approve` file proposes nothing**, because a headless run denies every request without one (m8-d1, m8-d3). It exits 4 and the report says no patch was proposed. This is the restrictive choice, and it keeps one rule true: a flag never approves more than the policy does. The alternative, to propose every patch that validates and skip approval, is U3.

`approval_requested` and `approval_granted` lines are written for a proposal as for a real patch, followed by `patch_proposed`. A consumer must not read `approval_granted` as "applied": the `patch_proposed` line and `session_started.shadow` say what happened.

### 3.3 What `patch_proposed` records, and where

`ShadowApplyPatch` calls a narrow interface the App implements, as `ApplyPatch` calls `Checkpointer`:

```go
// internal/tool/shadow_apply_patch.go
type Proposer interface {
    // Propose records one validated and approved patch and returns its number and
    // the earlier proposals of this run that touch a file it touches. An error
    // means nothing was recorded and the patch must not be reported as proposed.
    Propose(ctx context.Context, p Proposal) (Receipt, error)
}
```

`App.Propose` (new `internal/app/shadow.go`), under one mutex:

1. refuses a diff over `MaxProposedDiffBytes` (256 KiB), a run past `MaxProposals` (256), or a run whose recorded diffs would pass `MaxProposedTotalBytes` (8 MiB), with a fixed message (section 3.6);
2. numbers the proposal `n` from 1, in the order recorded;
3. finds `overlaps` (section 3.5);
4. writes the session line with `Store.RecordPatchProposed(...)`, which **returns an error and flushes**, like `RecordCheckpointBefore` (`m8-d6-checkpoint-design.md:250-259`): a proposal that cannot be written is not proposed;
5. only then sends `event.PatchProposed` to the frontend through the outbox, so the stream line follows the durable one.

**The diff recorded is the text the model sent**, byte for byte (`applyPatchInput.Diff`), not a re-rendering of the parsed changes. It is what validated, and a re-rendering could differ from it. Fields are in section 9.

### 3.4 What the model is told

Success, `OK` true, so the model goes on and does not retry (the exact text is pinned by a test, its prefix is fixed so a program can match it):

```
patch proposed (#2, not applied): this is a shadow run, so the working tree is unchanged. Files you read still show their old content; send any later patch against that old content. It touches a file also in proposal #1; both were checked against the unchanged tree and the second may not apply after the first.
```

The last sentence appears only when `overlaps` is not empty. Failures keep the messages `ApplyPatch` gives (conflict, parse, resolve, `patch rejected`), plus:

- `patch not proposed: the diff is over 256 KiB, which a proposal records in full; send smaller patches`;
- `patch not proposed: this run holds the most proposals it records (256)` and the total-size equivalent;
- `patch not proposed: could not record it: <reason>`.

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
| One session line | the diff cap plus 16 KiB for the other fields (`session.MaxProposalLineBytes`) | `RecordPatchProposed` refuses, and so the patch |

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

**What the refusal records.** There is no approval request, so no `approval_denied` line. The model gets the `tool_completed` line with `ok: false`, `error_kind: policy_denied` and the message above (prefix `shadow mode:`, fixed, pinned by a test). A progress line `kirsch: approval refused (policy): command: ...` goes to stderr in plain mode (`run_observe.go:240-242`). No `command_finished` fires (no hook runs).

**Does a refused command count toward exit 4 (U2)?** Yes. In a shadow run `App.RefusedApproval` counts every refusal, with or without an approval file: today it counts only with a file (`approval_file.go:79-87`), and a shadow run behaves as one with a file loaded. The reasoning is the one of `m8-d3` U14: a harness that reads exit 0 must be able to believe nothing was refused. The cost is that a model that tries `go test` once ends the run in exit 4 though every proposal is good. A run that wants exit 0 has a model that does not call a refused tool. The alternative, report refusals in the report and exit 0, is U2.

**The allow-list that was not taken (U1).** The candidate is a list of exact `argv` forms, each matched whole (no trailing `*`): `git status`, `git log`, `git show`, `ls`. Each would need the same proof as `git_diff` in section 5: the index, the pager, the signature check (`log.showSignature` runs `gpg`), `core.fsmonitor`, a clean filter. The file tools already give the model everything those commands show, so the list buys little and costs the guarantee its simplicity.

## 5. Every other route that can write

The tool set is closed by name. `SetShadow` takes every registered tool and **replaces** it: a name on the shadow list gets its shadow form, any other name gets a refusing stub of the same name (`Registry.Register` replaces by name, `tool.go:96-101`). A tool added later (m8-d9's `git_commit`) is therefore refused in shadow mode until someone classifies it, with no change here.

| Route | How it can write | In a shadow run |
| --- | --- | --- |
| `run_command` | anything | refusing form (section 4); the real type is not registered |
| `apply_patch`, staging | `.patch-*` temp files in the target directories (`apply.go:935`, `:1192`, `:1256`) | `ShadowApplyPatch` calls `patch.Validate`, which writes none |
| `apply_patch`, commit | backups, renames, new files (`apply.go:610-800`) | never called |
| the checkpoint (`Checkpoints.Begin`) | `git stash create` writes loose objects into `.git/objects`; copies go to the session folder (`m8-d6-checkpoint-design.md:396`) | never called: the shadow tool has no `Checkpoints` field, and a proposal takes none (m8-d6 `:388`) |
| `git_status` | plain `git status` may rewrite `.git/index` and runs `core.fsmonitor` (documented) | the tool is kept in a read-only form: `--no-optional-locks` and `-c core.fsmonitor=false` before `status` (`gitReadOnly`'s flags, `workspace.go:473-476`). Observed: `--no-optional-locks status` left the index's stat data unchanged (section 0) |
| `git_diff` | rewrites `.git/index` even with `--no-optional-locks` (**observed**, section 0) | **refused**, with a fixed message, counted as a refusal. U5 |
| session start: `Branch()`, `IsDirty()` | a plain `git status --porcelain` (`workspace.go:508`, `app.go:1393-1394`) | `SetShadow` makes the workspace's meta reads use the read-only form for the life of the run (a new `Workspace.SetMetaReadOnly`; `refreshMeta` then always takes the `readOnly` branch, `workspace.go:490-493`). U6 |
| `read_file`, `list_files` | read only | unchanged (access time aside, section 2) |
| `search_code` | `rg` reads; `--no-config`; the query follows `--` | unchanged |
| `/undo` | restores files | refused on a headless App already (`checkpoint.go:1079-1081`) |
| `git_commit` (m8-d9) | index, objects, refs | refused by the closed set; m8-d9 adds nothing here |
| hooks | run commands | not built (section 6) |
| the approval file loader | reads one file | unchanged; runs before the App and writes nothing |
| session store, lock, usage, trust, debug log | write under the data and state roots | unchanged; a data root inside the workspace or a git directory refuses the start (section 2) |
| `touchedFiles` | in-memory list `/files` and m8-d9 read | a proposal is not recorded: the `recordTouchedFilesFromDiff` call at `app.go:493-495` is skipped for a shadow App |

`git_status` in a repository whose own configuration names a clean filter runs it, as section 2 says. If a git version ignores `--no-optional-locks` for `status`, the snapshot test fails on that machine and the build's fallback is the same as for `git_diff`: refuse the tool. The test, not the flag, is what the design relies on.

## 6. Hooks (M8.5) and the read-only latch

**No hook runs in a shadow run** (U7). `startRun` clears the loaded hook list before it builds the App (`cfg.Hooks` is what `New` reads, `app.go:1061-1063`), so no host exists, no hook command starts, and every hook entry point returns at once (section 0). A hook's own command can modify the tree, and the shadow guarantee holds for the model's requests, not for a program the operator configured to write; the restrictive choice is that none runs.

What this costs, stated plainly:

- `patch_applied` never fires: the milestone page already says so for a proposal. `command_finished` never fires either, because no command runs. `session_end` and `session_start` do not fire. The sentence of `milestone-8.5-hooks.md:513` that "a command that ran fires `command_finished`" is vacuous in a shadow run, and the plan amendment says it is superseded.
- A hook that guards the session (a `session_start` hook that adds deny entries, a `block` hook that sets the read-only latch) is not in force. That does not weaken shadow mode: it refuses every command and applies no patch. The deny entries only narrow what a command may do, and no command runs.
- The operator sees no hook output. A notice at start says `shadow run: hooks are not run`.

The alternative is to run the hooks whose events can still occur (`session_end` only, for a hook that reports): it runs the operator's command after a run that promised to change nothing, which is U7.

**m85-d6 (the read-only latch, not on the integration branch yet).** It adds a read-tool allow-list that the latch uses to refuse `apply_patch` and `run_command` once a hook has failed (`milestone-8.5-hooks.md`, D7 and D13). Shadow mode does not depend on it: the closed set here is its own and holds with hooks absent. After both merge, the two lists should agree on which tools read. The build of whichever merges second adds `TestShadowReadToolsAreInTheLatchList`: every shadow-form read tool is on the latch's list, so shadow never offers a tool the latch calls a writer. The latch is never set in a shadow run, because no hook runs.

## 7. Interactions

- **`--approve` (m8-d3).** Allowed with `--shadow`. The loader runs as today, before the App is built. The file's patch answer is the one a shadow patch goes through (section 3.2). With no file, section 3.2's consequence applies. A file that allows commands allows nothing here: the command is refused before approval is asked (section 4), so the file's `commands` part is unused and a start notice does not claim otherwise.
- **Checkpoints and `/undo` (m8-d6).** No checkpoint is taken for a proposal; `checkpoint` lines and `<id>.checkpoints/` are never written in a shadow run. `/undo` does not exist in a headless run and the App refuses it (`checkpoint.go:1079-1081`). A shadow session file holds no `checkpoint` event, so a later TUI `/undo` of it finds nothing to undo.
- **`--max-turns` and `--budget-usd`.** Unchanged. A run that ends at either limit still lists what it proposed.
- **Exit codes (m8-d2).** No new code, and the precedence is unchanged. Exit 4 means a request was refused: a denied patch (as today), a refused command, a refused `git_diff` or other tool (section 4, U2), and, as today, a refusal before approval when a file is loaded. A shadow run that proposed patches and was refused nothing exits 0, and `session_started.shadow` and `session_ended.proposed` say it was shadow; a harness that sees exit 0 and `proposed: 0` knows nothing was proposed.
- **Session resume (U8).** `kirsch run` starts a new session every time (`run_driver.go:446-448`), so no headless run can resume a shadow session. The TUI may resume the session file like any other: shadow mode is a property of the run, not the session, and the mission's constraint is no change to TUI behaviour. Nothing is written into the session to say "shadow": the `patch_proposed` lines are the record, and the transcript the model sees on resume says its patches were proposed and not applied, which is true of the disk. A future `kirsch run --resume` must be given `--shadow` again; the flag is never inherited from a session. The alternative, a `run_mode` marker line and a refusal or a notice in the TUI, changes TUI behaviour and is U8.
- **`--worktree` (m8-d5, not built).** `--shadow` with `--worktree` is refused at start, exit 1: creating a worktree runs `git worktree add`, which writes the repository's `worktrees` folder, and even reusing one changes the root the run reads. m8-d5 must keep this check, and its build adds `TestShadowWithWorktreeRefused`, which lands with whichever of m8-d4 and m8-d5 merges second. U9 offers "allow an existing worktree" as the alternative.
- **The TUI.** `--shadow` is defined only in `parseRunFlags`, as `--approve` is (`run.go:141-187`); `kirsch --shadow` is a flag error (`TestTUIDoesNotKnowShadow`). `App.SetShadow` returns `ErrNotHeadless` on an App that `SetHeadless` has not connected, so the TUI path cannot hold it. The order is `SetShadow` first, then `SetHeadless`: `SetShadow` is therefore a method that records the mode and replaces the tools, and `SetHeadless` is what the TUI's check keys on. A test pins that a TUI App's tool set is the full set.
- **Agent profiles.** A profile only tightens: `read-only` removes `apply_patch` and `run_command` (`agent_profile.go:322-350`), so a shadow run proposes nothing. `careful` with `--approve` is already exit 1 (m8-d3 U4).
- **Notices.** One notice at start: `shadow run: patches are proposed and not applied, commands are refused, hooks are not run`.

## 8. The final report

**Plain mode** (no `--json`). Standard output is the model's last text, as today (`run.go:11-18`, `emitReport`, `:421-434`), followed, in a shadow run, by the list below. `> report.md` holds both. The list is written whatever way the run ended, including after a signal: unlike the model's text, the proposals are facts already on disk in the session file.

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
- **Cap.** At most 256 KiB of diff text is printed in all. Past it a patch keeps its header and says `(diff not shown here: <n> bytes; the full diff is in the session file)`, and the line under the heading says `diffs of <k> patches not shown (report cap 256 KiB)`. A cap that cut a diff in the middle would be worse than one that omits it whole.
- **With no proposals** the section says `no patch was proposed` and still gives the refusals.
- A stream error or a failed write of the report is an output failure, as for the report text today (`emitReport`).

**`--json`.** Standard output stays the event stream and nothing else. The list is the `patch_proposed` lines, in order. `session_started` carries `shadow: true`, and `session_ended` carries `proposed`, the count of `patch_proposed` lines the run wrote, so a harness that lost a line (it sees a `seq` gap anyway) can also compare counts. The observer keeps what it saw only for the plain report; its memory is bounded by the run caps of 3.6.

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

**Validation on write and on load** (`validateProposal`): `n` at least 1; the four arrays have one length, between 1 and 100; each path is non-empty, relative, in slash form, equals `path.Clean(path)`, has no `..` element, no backslash and no control character (the checkpoint rule, `m8-d6-checkpoint-design.md:261`); `ops` are the four names and `old_paths[i]` is non-empty exactly for a rename; `after_sha256[i]` is 64 lowercase hex digits except for a delete, where it is empty; `diff_bytes` equals `len(diff)` and is at most the cap; `diff_sha256` matches `diff`; `overlaps` are earlier numbers. The line is at most `MaxProposalLineBytes`.

**Loading.** `session.LoadProposals(path) ([]Proposal, error)` reads with the `lineReader` (no line limit), skips lines that are not `patch_proposed` after a cheap type check, and returns the proposals in file order. A record that contradicts the rest (a number not above the one before, a bad hash, an entry that fails validation) is an error wrapping `ErrMalformedSession`. The reader is for m8-d10's export and for the tests; `Resume` never calls it.

**Resume and repair.** Both ignore the type (`default: continue` in `Resume`; repair copies lines through). `HoldsNoTurns` and `HoldsOnlyChoices` count `patch_proposed` as a turn, so a session holding one is kept, as for a `checkpoint` line (`internal/session/event.go:66-69`).

**Stream line**, from a new `event.PatchProposed` with the same fields as flat strings, ints and `[]string` (the shape rule of `event.go:4-9`), listed in `jsonfe.Types` as `patch_proposed`. **The stream's `diff` is scrubbed** by the frontend (`jsonfe.go:211-228`): CRLF becomes LF, escapes are removed and control characters become a bullet (`textsafe.go:178-190`). So the stream's text equals the exact diff only when the diff held none of those. `diff_sha256` is the hash of the exact bytes, so a consumer compares it with the SHA-256 of the stream's `diff`: equal means the text is exact; different means read the exact diff from the session file (U11). The ordering is: the session line is flushed, then the stream line is queued, then `tool_completed`.

`session_started` gains `shadow` (bool, always written) and `session_ended` gains `proposed` (int, always written, 0 outside a shadow run). `jsonfe`'s golden lines and its schema tests are updated with them.

## 10. Build plan

Four coding steps, in this order, each with its own review. After each, `npm run check` passes. Nothing is reachable from the command line until step D, so A to C change no behaviour a user can see.

### 10.1 Step A: `patch.Validate`

Files: `internal/patch/apply.go` (the split of the three apply functions into a pure content function and the unchanged temp write), new `internal/patch/validate.go`, `internal/patch/validate_test.go`. No other package changes. `Stage`'s behaviour is unchanged and the existing tests stay as they are.

### 10.2 Step B: the two events and their storage

Files: `internal/session/event.go`, new `internal/session/proposal.go` and tests (`RecordPatchProposed`, `validateProposal`, `LoadProposals`, the caps; `HoldsNoTurns` and `HoldsOnlyChoices`); `internal/event/event.go` (`PatchProposed`, `SessionStarted.Shadow`, `SessionEnded.Proposed`); `internal/jsonfe/jsonfe.go` (`Types`) and its golden and schema tests; `internal/arch` if its table needs an entry.

### 10.3 Step C: the shadow tools and the App

Files: new `internal/tool/shadow_apply_patch.go` (the tool, `Proposer`, `Proposal`, `Receipt`), `internal/tool/shadow_tools.go` (the refusing `run_command` and the refusing stub), `internal/tool/git.go` (`GitStatus` read-only form), `internal/workspace/workspace.go` (`SetMetaReadOnly`), new `internal/app/shadow.go` (`SetShadow`, `Propose`, the counters, the `RefusedApproval` change in `approval_file.go`), `internal/app/app.go` (the touched-files guard at `:493-495`), and their tests. The hook list is cleared by the caller in step D.

### 10.4 Step D: `--shadow`, the report and the guarantee test

Files: `cmd/kirsch/run.go` (the flag, the usage text, the file comment, clearing `cfg.Hooks`, the data-root check, the start notice), `cmd/kirsch/run_driver.go` (call `SetShadow` first, set the two event fields), `cmd/kirsch/run_observe.go` (collect proposals, the progress line), new `cmd/kirsch/run_shadow.go` (the report writer), `internal/arch/imports_test.go` if needed, the guarantee test and the other end-to-end tests, `plan/spec/kirsch-plan.md` (§3.1, §3.2, §7, and the amendment of 10.5) and `plan/milestones/milestone-8.md` (already amended by this design).

### 10.5 Plan text

One amendment in `plan/spec/kirsch-plan.md`, headed "[number assigned at merge]", is written with this design and names the places the build will change. The merge step assigns the number. `plan/PROGRESS.md` is updated by the tracker step after the merge. No master-checklist tick (ADR 0009). The sentence of `milestone-8.5-hooks.md:513` about `command_finished` is marked superseded in the amendment; that page is another lane's file and is not edited here.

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
| `TestStageUnchangedBySplit` | the existing `Stage`, `Commit`, rollback and target-changed tests pass without edit |

### 11.2 Step B (`internal/session`, `internal/event`, `internal/jsonfe`)

| Test | What it proves |
| --- | --- |
| `TestRecordPatchProposedRefusesBadInput` | each rule of `validateProposal`: unequal arrays, a bad path (absolute, `..`, backslash, control character), a bad op, a rename with no source, a bad hash, `diff_bytes` not `len(diff)`, a diff over the cap, a line over `MaxProposalLineBytes` |
| `TestRecordPatchProposedFlushesAndReturnsErrors` | the line is on disk when the call returns; a closed store returns `ErrClosed` and writes nothing |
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
| `TestShadowPatchRecordFailureIsNotProposed` | a store that fails gives `patch not proposed: could not record it`, no stream line, and the model is not told it was proposed |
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
| `TestShadowRunsNoHooks` | with a `session_end` and a `patch_applied` hook configured that write a canary file, none starts and no canary exists (the host is nil) |
| `TestShadowRefusedOnATUIApp` | `SetShadow` returns `ErrNotHeadless` before `SetHeadless`, and a TUI App's tool set is the full set |
| `TestShadowReadToolsAreInTheLatchList` | lands with m85-d6 (section 6) |
| `TestShadowUndoRefused` | `UndoPlan` and `Undo` refuse on a shadow App |

### 11.4 Step D (`cmd/kirsch`, with the fake model of `run_approve_e2e_test.go`: `newE2E`, `fakeModel`, `modelTurn`)

| Test | What it proves |
| --- | --- |
| `TestShadowEveryWriteRouteLeavesTreeAndRepoIdentical` | **the guarantee test.** A scripted model, in one session, tries: `apply_patch` (modify, create, delete, rename, rename with edits, a patch the approval file allows and one it denies, a conflicting one, one over the cap); `run_command` with `touch`, `sh -c`, `git add`, `git commit`, `git config`, `git checkout`, `git stash`, `git diff --output`, `find -delete`, `find -fprint`, `sed -i`, `tee`, `go build`, `go generate`, a script in the repository, `rm`; `git_diff`; `git_status`; `read_file`, `list_files`, `search_code`; a tool name that does not exist; and `git_commit`. The workspace is a git repository with a tracked file whose stat data is stale, a hook script in `.git/hooks` that writes a canary, a `core.hooksPath` hook, and a configured `[[hooks]]` entry. Before and after, `snapshot` walks the workspace and the git directory and common directory (existence, type, mode, size, mtime, link target, content hash; every directory's mtime pinned to a fixed old time first). The two snapshots must be equal and no canary may exist |
| `TestShadowWorkspaceUntouchedWithNoGit` | the same for a workspace that is not a repository |
| `TestShadowWorktreeLinkedGitDir` | the same when the workspace is a linked git worktree: both its git directory and the common directory are in the snapshot |
| `TestShadowRefusesDataRootInsideWorkspace` | a data root, state root or session folder inside the workspace or a git directory: exit 1 before the model is contacted, with the shadow message |
| `TestShadowStartupWritesNothing` | a run whose model answers with text only leaves the snapshot equal |
| `TestShadowFlagOnlyOnRun` | `parseRunFlags` accepts `--shadow`, once; a repeated one is refused as `--approve` is; the TUI's flag set does not know it (`TestTUIDoesNotKnowShadow`) |
| `TestShadowRunUsageListsShadow` | `runUsageText` names `--shadow` and says what it does; the flag list test is updated |
| `TestShadowSessionStartedAndEnded` | `session_started.shadow` is true and `session_ended.proposed` equals the number of `patch_proposed` lines; both are false and 0 without the flag |
| `TestShadowApprovedPatchesAreListed` | with an approval file allowing the patches: `approval_granted`, then `patch_proposed`, then `tool_completed`; exit 0; the file on disk is unchanged |
| `TestShadowNoFileProposesNothing` | with no `--approve`: every patch is denied, none proposed, exit 4, and the report says so |
| `TestShadowRefusedCommandExitsFour` | a refused command alone ends the run with exit 4 and a `tool_completed` with `error_kind` `policy_denied` and the `shadow mode:` prefix |
| `TestShadowExitPrecedenceUnchanged` | 5, 3 and 2 outrank 4; a signal outranks all; a shadow run with proposals and no refusal is 0 |
| `TestShadowPlainReport` | the report after the model's text: header, counts, order, paths with operations, counts of lines, overlap lines, fenced diff; golden for two patches |
| `TestShadowReportScrubsTheDiff` | an escape sequence and a CR in a diff do not reach standard output |
| `TestShadowReportFenceBeatsBackticks` | a diff holding four backticks is fenced with five or more |
| `TestShadowReportCap` | over 256 KiB of diffs: later patches keep their header, say the diff is not shown, and the heading says how many |
| `TestShadowReportOnInterruptedRun` | after a signal the proposals still list and the exit code is the signal's |
| `TestShadowJSONStreamHasNoReport` | with `--json`, standard output holds event lines only |
| `TestShadowResumeTUIKeepsBehaviour` | the TUI resumes a shadow session file as an ordinary one: no marker, no notice, no refusal |
| `TestShadowLoaderRunsBeforeApp` | a bad `--approve` file still ends with exit 1 before any model call, with `--shadow` too |

### 11.5 Mutation targets for the build

The reviewer, or the build's own mutation pass, should confirm each of these makes a named test fail. If one does not, the test is not testing what it says.

| Mutation | Test that must fail |
| --- | --- |
| `ShadowApplyPatch` calls `patch.Stage` and `Discard` instead of `Validate` | `TestShadowEveryWriteRouteLeavesTreeAndRepoIdentical` (directory mtimes), `TestShadowApplyPatchSourceWritesNothing`, `TestValidateWritesNothing` |
| the real `RunCommand` is left registered | the guarantee test, `TestShadowRunCommandNeverExecs` |
| `git_diff` left registered | the guarantee test, `TestShadowGitDiffIsRefused` |
| the `--no-optional-locks` flag dropped from the meta read or from `git_status` | `TestShadowStartupMetaLeavesIndexBytes`, `TestShadowGitStatusLeavesIndexBytes` |
| the closed set made an allow-by-default | `TestShadowToolSetIsClosed` (the `git_commit` stand-in) |
| approval skipped before `Propose` | `TestShadowPatchValidatesThenAsksThenRecords`, `TestShadowNoFileProposesNothing` |
| `Propose` called, its error ignored | `TestShadowPatchRecordFailureIsNotProposed` |
| the stream line sent before the session line is flushed | `TestShadowPatchRecordsBeforeItReplies` |
| the hook list not cleared | `TestShadowRunsNoHooks`, the guarantee test (canary) |
| the touched-files guard removed | `TestShadowProposalIsNotATouchedFile` |
| the checkpointer wired into the shadow tool | `TestShadowTakesNoCheckpoint` |
| the report's `textsafe.Scrub` removed | `TestShadowReportScrubsTheDiff` |
| the fence length fixed at three | `TestShadowReportFenceBeatsBackticks` |
| `RefusedApproval` counting only with a file | `TestShadowRefusalCountsWithoutAFile` |
| a data root inside the workspace allowed | `TestShadowRefusesDataRootInsideWorkspace` |
| the proposal caps removed | `TestShadowProposalCaps` |

## 12. What m8-d4 does not do

- No change to the TUI, its approval behaviour, its cards or its flags.
- No change to `Stage` or `Commit` behaviour, to the checkpoint, to `/undo`, to the approval file's format or to any exit code or its precedence.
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
| U6 | The start-up branch and dirty read, and `git_status`? | Kept, in the read-only form (`--no-optional-locks`, `core.fsmonitor=false`), and proved by a byte test. Cost: a repository with a clean filter still runs it (section 2). | No git at all in a shadow run: the prompt omits branch and dirty, and `git_status` is refused. |
| U7 | Do hooks run in shadow mode? | No hook runs, the host is not built. Cost: `session_end` and the operator's reporting hooks do not fire, and the sentence of `milestone-8.5-hooks.md:513` about `command_finished` is superseded. | Run `session_end` only, or every event that can still occur. It runs the operator's command after a run that promised to change nothing. |
| U8 | Is shadow recorded in the session, and does a resume stay shadow? | Not recorded. `kirsch run` never resumes, and the TUI resumes a shadow session as any other (no change to the TUI). The `patch_proposed` lines are the record. | A `run_mode` line, and a refusal or notice when the TUI resumes such a session. |
| U9 | `--shadow` with `--worktree` (m8-d5)? | Refused at start. `git worktree add` writes the repository. | Allow it for an existing worktree, which is only read. |
| U10 | The limits: 256 KiB a diff, 256 proposals, 8 MiB of diffs a run, 256 KiB of diff text in the plain report, 100 files a patch. | These constants. A patch over a limit is not proposed, so a recorded diff is always complete. | Other figures, or truncated diffs with a flag. |
| U11 | The stream's `diff` is scrubbed. | Scrubbed, with `diff_sha256` of the exact bytes so a consumer can tell and read the exact diff from the session file. | A second field with the exact diff encoded (for example base64) in every line. |
| U12 | Start refused when the data root, state root or session folder is inside the workspace or a git directory. | Refused, exit 1, before any model call. Cost: such a setup cannot run in shadow mode. | Allow it and exclude the data root from the guarantee. |
| U13 | Tell the model it is in a shadow run in the system prompt? | No prompt change. The shadow tools' descriptions and results say it. | A prompt overlay for the run, which changes the cached prompt and `internal/prompt`. |
