# m8-d5: Worktree, design

Status: design for review. No Go code is written by this document. The build implements it as four coding steps, A to D (section 10), each followed by its own review.

Done-when, from `milestone-8.md:37` (m8-d5):

> Creates or reuses `.kirsch/worktrees/<name>` via `git worktree add`; the root becomes the worktree; the instance lock is per worktree; recorded in the session

The operator's acceptance line is `milestone-8.md:48`: `kirsch run --json --approve .kirsch/policy.toml --worktree t1 "add a test for X"`. Its `--approve` path is settled by m8-d3 (U18, `m8-d3-policy-file-design.md:378`): the file must live outside every checkout and every `.kirsch` folder, so the line is changed at m8-d12. This note keeps the `--worktree t1` part exactly as written (a space between flag and name).

Decisions already made that bind this note:

- **m8-d3** (`m8-d3-policy-file-design.md:346`, `:490`): the worktree is created before the approval-file loader runs, and the loader is not moved earlier or skipped. A refused file can leave a created worktree behind, which this deliverable reports and does not remove (section 7.1).
- **m8-d4** (`m8-d4-shadow-design.md:345`, U9 at `:640`): `--shadow` with `--worktree` is refused at start, exit 1. Its test, `TestShadowWithWorktreeRefused`, does not exist yet (searched in the tree); this build adds it (section 9).
- **Operator instruction of 2026-12-29** (mission brief): lanes run in parallel, each open question takes the restrictive choice and is listed (section 11), one integration PR, build only after this note is reviewed.
- **No behaviour change without `--worktree`.** Every new field is omitted when the flag is absent (sections 6 and 8).

Citations name the file and line at the head of the v0.4.0 integration branch (b14090a). A merge may move a line. Where the plan and the code disagree, the code is followed. Git behaviour is marked **documented** (git's manual or source, not run here) unless the text says it was run. The step A test that plants a hook (section 9, test 3) is what turns the hook claims into observed ones.

**Mission filter** (`milestone-8.md:8`):

- *Approval-first.* A new worktree is a new root with no trust and no approvals (section 7.3). The flag approves nothing.
- *Patch-only editing.* The model still edits only through `apply_patch`; it gets no way to make or remove a worktree. Kirsch itself creates it, once, at start.
- *Local-first.* No network, no new dependency. `git` only.
- *Tool output as data.* Git's error text is cleaned and capped before it is shown (section 8).

## 0. What the code does today

- **Root choice.** `workspace.Detect(flag)` returns a `Workspace`: with `--workspace` the given folder made absolute (`workspace.go:85-99`), otherwise `git rev-parse --show-toplevel` of the current folder (`:101-109`). `newWorkspace` stores `Root` and the symlink-resolved `CanonicalRoot` (`:112-118`). Every other part of Kirsch gets the root from this value: tools through `Resolve` (`:160`), the App through `a.ws`.
- **Lock.** `session.Acquire(root, workspace)` takes a non-blocking `flock` on `<data root>/sessions/<hash>/.lock`, where `<hash>` is 12 hex digits of SHA-256 of the workspace path (`session/lock.go:29-60`, `session/layout.go:103-114`). `App.AcquireLock` passes `a.ws.CanonicalRoot` (`app/app.go:1468`). A held lock does not stop the run: it sets `concurrentInstance`, disables session grants and shows a warning (`:1481-1488`). So **the lock is per root already**. A worktree has its own canonical path, so it gets its own lock with no change to the lock code.
- **Session record.** `createSessionStore` builds `session.NewLayout(root, a.ws.CanonicalRoot)` (`app/app.go:1853`) and `ResumeLastSession` does the same (`:2167`). `index.json` maps a canonical workspace path to its last session (`session/layout.go:242`). So **sessions are keyed per root too**: a worktree's sessions are separate from the main checkout's, and `kirsch resume` in one never finds the other's.
- **Session lines.** Single-line choice records exist: `model_changed` and `agent_changed` (`session/event.go:53-57`), written by `recordMainChoice` and `recordAgentChoice` when the store is made (`app/app.go:1654-1655`, `app/agent_profile.go:753`) and read back by `LoadAgentChoice` (`session/agent_choice.go:25`). `HoldsNoTurns` treats an unknown type as a turn (`session/model_choice.go:106-110`), so a new line type must be added there on purpose.
- **`kirsch run`.** `startRun` calls `workspace.Detect(f.workspace)` (`cmd/kirsch/run.go:348`), then the approval loader (`:357-365`), `loadStartConfig` (`:367`), `shadowStartCheck` (`:376`), `buildApp` (`:407`), `startAgents(a, ws.Root, ...)` (`:420`). The comment at `:352-356` already says a worktree must exist before the loader. A run never resumes (`run_driver.go:478-493`). Flags are parsed by `parseRunFlags` (`run.go:194-244`); `shadowFlag` and `approveFlag` count their calls and a repeat is refused (`:113-161`, `:233-241`).
- **TUI.** `run` in `main.go` calls `Detect` (`main.go:297`), `loadStartConfig` (`:306`), `buildApp` (`:386`), then `startupPostAttach` takes the lock before the session starts (`:1028-1048`, lock at `:1033`). `resume` and `--new` pick the session (`chooseSessionInit`, `:985`). Flag-only-for-one-subcommand checks sit at `:243-248`.
- **Project files and trust.** `loadStartConfig` reads `<root>/.kirsch/config.toml` (`main.go:899`). `resolveProject` trusts the covered files only when the trust record holds the same manifest **for this canonical root** (`trust.go:222-263`, `session/trust.go:55-96`, keyed at `:65`). Hooks run with `Dir: h.app.ws.Root` (`app/hooks.go:1611`).
- **Approval file.** `checkApprovalLocation` refuses a file inside the workspace (by identity), inside any folder that holds a repository marker (`.git` and eight others, `run_approve.go:40`) and inside any folder named `.kirsch` (`:218-251`). `.kirsch/policy.toml` is refused today with or without `--worktree` (`m8-d3-policy-file-design.md:372-378`).
- **Denylist and walks.** `.kirsch` and `.git` are denied path segments for every tool (`workspace.go:148-152`, `:350-358`). `Walk` skips them (`walk.go:21-27`) and `search_code` excludes `.kirsch` (`tool/searchcode.go:188`). So a main-checkout session cannot read, list, search or patch anything under `.kirsch/worktrees`. No change is needed; a test pins it (section 9, test 22).
- **Git helpers.** `Workspace.git` runs `git -C <root>` with the caller's environment (`workspace.go:495-498`). `gitOwnRepo` removes the seven repository variables (`:512-554`; `GitDirs` uses it, `:581`). `tool.RunGit` removes those and the four pathspec variables and **leaves `GIT_CONFIG_*` alone** (`tool/git.go:446-480`). `TestRepoEnvVarsMatchTheGitTools` keeps the two lists equal (`tool/invoke_if_test.go:173`). The checkpoint engine (m8-d6) adds `--no-optional-locks`, `-c core.fsmonitor=false`, `-c core.hooksPath=<null device>` to every git call (`app/checkpoint.go:224-234`) and asks git where the index is with `rev-parse --git-path index`, which works in a linked worktree (`:719-741`). Its tests use a hermetic repo helper (`app/checkpoint_helpers_test.go:133-143`: `GIT_CONFIG_GLOBAL` and `GIT_CONFIG_SYSTEM` at the null device, `HOME` in a temp folder) and a guard that refuses git outside a temp folder (`:102-107`). The shadow tests already make a linked worktree with `git worktree add` (`workspace/shadow_git_test.go:183-208`).

## 1. Flag shape

**One flag, both frontends: `--worktree <name>`.** It is a plain value flag: it always takes the next argument (or `=value`) as the name. That is the only way a Go `flag` set can tell the name from the positional task. An "optional value" form (`--worktree` alone, then a task) cannot be parsed without guessing: `kirsch run --worktree "fix the tests"` and `kirsch run --worktree fix` (task on standard input) both read as a name. The value form also matches the acceptance line (`--worktree t1 "add a test for X"`).

- The name `auto` asks for a generated name (section 2.3). It is a reserved word, so it can never be a real name.
- A bare `--worktree` as the last argument is the flag package's own error ("flag needs an argument"). A task given as the next argument fails the name rules (spaces), with a message that says the flag takes a name and shows `--worktree auto`. A one-word task read as a name is the one case that gets through; it then creates a worktree and reads the task from standard input, or fails with "no task" when none is given. It is documented in `kirsch run -h` and it changes nothing that is not reversible.
- Like `approveFlag` and `shadowFlag`, it counts its calls: a second `--worktree` is refused, and an empty value is refused (`run.go:233-241`, and the TUI's rule at `main.go:337`).
- `kirsch run`: add to `parseRunFlags` and `runUsageText`. TUI: add to the flag set at `main.go:217-227`, valid for the default command and `resume`. It is refused with `doctor`, `models`, `usage` and `trust` (`--worktree is only valid with kirsch and kirsch resume`, as `--yes` is at `:246`). `kirsch trust` for a worktree is `kirsch trust --workspace <worktree path>` (`main.go:316-319`).
- `kirsch resume --worktree auto` is refused: a generated name never has a session to resume. `kirsch resume --worktree t1` resumes the last session of worktree `t1`.
- `--worktree` with `--shadow` is refused in `parseRunFlags`, before anything starts and before any worktree is made.

## 2. Name rules

### 2.1 Allowlist

A name is 1 to 40 characters from `a-z`, `0-9`, `-` and `_`. The first character is a letter or digit. Nothing else: no dot (so no `..`, no leading dot, no `.lock` ending), no slash or backslash, no space, no upper case, no non-ASCII. The rule is a function of the string alone and runs before any file or git call. Upper case is refused so two names can never differ only by case on a case-insensitive volume. A leading dash is refused by the first-character rule, so a name can never be read as a git option.

### 2.2 Reserved

`auto`, `head`, `main`, `master`, `develop`, `development`, `staging`, `true`, `false`. The first is the generated-name word. The five branch names are the long-lived branches the project refuses to push; a worktree named like one would read as that branch in a listing. `true` and `false` are kept out in case the flag is ever made boolean-capable. Each is compared after `pathkey.Key` (the folding the denylist uses, `workspace.go:387-389`).

### 2.3 Generated name and branch

`auto` becomes `wt-<yyyymmdd>-<hhmmss>-<4 hex>`: the UTC time and two random bytes, 21 characters, valid by 2.1. It is made once per start. It always creates; it never reuses. The branch is `kirsch/<name>`. If that branch exists, or a worktree is registered at the path, creation is refused (section 3.2); there is no retry with another suffix.

The branch name is built by Kirsch from a validated name, never from input. The branch is created by `git worktree add -b`, which refuses an existing branch (it is never `-B`, which would move it).

## 3. Create or reuse

The path is `<main root>/.kirsch/worktrees/<name>`, where the main root is the checked top level of the repository (3.1). `.kirsch` and `.kirsch/worktrees` are created by Kirsch (mode 0755) when absent.

### 3.1 The main checkout must be a plain top level

Before anything is created, all of these hold, else exit 1 with the reason:

1. The detected workspace is a git repository (`IsGit`).
2. `ws.Root` is the repository top level: `git rev-parse --show-toplevel` equals it by file identity (`--workspace repo/sub` is refused, since `.kirsch/worktrees` would then sit in a subfolder).
3. It is not itself a linked worktree: `GitDirs()` gives equal git and common directories (`workspace.go:581`). A worktree of a worktree is refused. `kirsch run --worktree t2` from inside worktree `t1` says "run it from the main checkout".
4. `HEAD` resolves to a commit (`rev-parse --verify --quiet HEAD^{commit}`). A repository with no commit is refused.
5. `.kirsch` and `.kirsch/worktrees`, when they exist, are real folders by `Lstat`. A symlink or a file at either is refused, never followed. Creating them uses `Mkdir`, not a path that follows a link.
6. The path is ignored by git: `git check-ignore -q -- .kirsch/worktrees/<name>/x` exits 0. Otherwise the start is refused and the message gives the line to add (`/.kirsch/worktrees/`) to `.gitignore` or to the repository's `info/exclude`. **Kirsch writes neither file.** The reason is concrete: a worktree has a `.git` file, so git lists it as a nested repository, and an operator's `git add .` in the main checkout would stage it as a gitlink. `.kirsch` as a whole cannot be ignored, since the project's config, commands and agent profiles live in it and are committed.

### 3.2 Create

When nothing exists at the path and the branch `kirsch/<name>` does not exist (`rev-parse --verify --quiet refs/heads/kirsch/<name>` fails), and no filter is configured (3.4):

1. Read the base: the commit id of `HEAD` of the main checkout (section 4).
2. `git worktree add --quiet --no-checkout -b kirsch/<name> <absolute path> <commit id>`.
3. In the new folder: `git read-tree -m -u HEAD`, which fills the index and the files from the commit.
4. Check: the folder's `HEAD` is the commit id, its git directory is under the main common directory's `worktrees`, and `EvalSymlinks` of the path is still `<canonical main root>/.kirsch/worktrees/<name>`. Any mismatch is a refusal.

`--no-checkout` and `read-tree` are chosen for hooks (section 5.1). That `read-tree -m -u HEAD` fills an empty index and tree is documented, not run; test 2 decides it. If it does not, step A uses `git reset --hard HEAD` in the new folder, which also runs no hook (documented), and says so in its docblock.

### 3.3 Reuse

An existing path is reused only when all of these hold; any failure is a refusal that names the check and the manual fix. Kirsch never runs `worktree remove`, `prune`, `unlock` or `--force`.

1. The path is a real folder by `Lstat` (not a symlink, not a file), and so are its two parents (3.1, rule 5).
2. `git worktree list --porcelain`, run in the main checkout, lists it (compared after `EvalSymlinks` on both sides, since git prints its own spelling), so a plain folder, another repository's worktree and a folder that was only copied are refused.
3. That entry is not `bare`, `detached`, `locked` or `prunable`, and its branch is exactly `refs/heads/kirsch/<name>`. A locked or stale registration is for the operator: `git worktree unlock` or `prune`.
4. `<path>/.git` is a regular file by `Lstat` (never opened by Kirsch), and `GitDirs()` run in the worktree gives a common directory that is the main checkout's by `os.SameFile`. This catches a `.git` pointer retargeted to another repository.
5. The worktree's index file exists (`rev-parse --git-path index`, then `Lstat`, as the checkpoint engine finds it, `app/checkpoint.go:719-741`). A worktree whose creation stopped after step 2 of 3.2 has none, and is refused as incomplete. This is the answer to a failed step 3: nothing is deleted, and the next run names the half-made worktree instead of treating an empty tree as the user's work.
6. It is a different folder from the main root, by identity.

A reused worktree is not reset, cleaned or moved to a new base. It may hold the earlier session's changes; that is the point of reuse. The notice says "reused" (section 8).

### 3.4 Filters

A smudge or process filter named in config runs program code while files are checked out (documented: git's `filter.<name>.smudge` and `.process`). A repository cannot ship config, so the program is the operator's own; the m8-d6 note accepts the same for clean filters (`app/checkpoint.go:16-19`). The restrictive default is **create refuses when `git config --get-regexp` finds a `filter.*.smudge` or `filter.*.process` entry**, naming the filter. Reuse does not check it, since reuse runs no checkout. An operator with git-lfs makes the worktree by hand with git and then runs `--worktree <name>`. (U4.)

## 4. Base commit

The base is the commit id `HEAD` has in the main checkout at the moment of the call, whether `HEAD` is a branch or detached. The new branch `kirsch/<name>` starts there. Not carried: uncommitted changes, staged changes and untracked files of the main checkout, and ignored files. A start with a dirty main checkout still creates the worktree and sends one notice: `worktree: created from <12 hex of base>; uncommitted changes in the main checkout are not carried`. It is a notice, not a refusal, because the harness case (Bishop starts from a clean checkout) is the norm and the loss is visible. The dirty test is `DirtyCount` (`workspace.go:470`), run on the main workspace; an error reading it only drops the sentence. Submodules are not initialised (U9). `core.sparseCheckout` of the main checkout is not applied.

For a reused worktree the recorded base is the worktree's current `HEAD`, which is the creation base until the model commits there.

## 5. Git safety

### 5.1 No hook runs, no config command runs

`git worktree add` runs the `post-checkout` hook in the new folder, once the checkout is done (documented: git's manual, and in `builtin/worktree.c` the hook runs only when checkout was not turned off). The design uses two layers that each stop it alone:

1. **No checkout step that fires it.** `worktree add --no-checkout` skips the hook (documented). `read-tree -m -u` is plumbing and runs no `post-checkout` (documented). `git checkout` and `git switch` do fire it, so neither is used.
2. **Hooks pointed at the null device, as m8-d6 does** (`app/checkpoint.go:228`). Every git call of the create path takes `-c core.hooksPath=<os.DevNull>`. It covers a hook in `.git/hooks`, and the case that matters most: an operator-set `core.hooksPath` pointing at a tracked folder (a husky-style setup) whose scripts the base commit supplies. Written as Go arguments, it is not a shell command, so it does not meet the agent write guard that refuses `git -c ...hooksPath` typed in a shell. The tests set the value through Go code too.
3. Also `-c core.fsmonitor=false` and `--no-optional-locks`, as in `gitArgs`. Hooks defined in config (`hook.<name>.command`) are not covered by `core.hooksPath` (`app/checkpoint.go:21-34` says so); git 2.48 has no such variables, and the call adds `-c hook.post-checkout.enabled=false` as m8-d6 does for its event. Residual risk is the one m8-d6 states: a newer git with another hook event.

`GIT_CONFIG_PARAMETERS`, `GIT_CONFIG_COUNT` and `GIT_CONFIG_KEY_n` are an equal route for `core.hooksPath` and are removed by 5.2.

### 5.2 Environment filter

Every git call of this deliverable runs through one helper, `worktreeGit(dir, args...)`, with:

- `git -C <dir>` and a literal `git`, as the other helpers do (gosec G204).
- The environment is `os.Environ()` with **every variable whose name starts with `GIT_` removed**: the seven repository variables (`workspace.go:512-520`), the four pathspec variables, `GIT_CONFIG_*`, `GIT_TEMPLATE_DIR`, `GIT_EXEC_PATH`, `GIT_TRACE*` (which writes files), `GIT_EXTERNAL_DIFF`, `GIT_SSH*`, `GIT_ASKPASS`, `GIT_PAGER`, `GIT_EDITOR` and the rest. Removing by prefix is the restrictive reading: a variable git adds later is gone too. `GIT_TERMINAL_PROMPT=0` is then set, so git never waits on a prompt.
- This is stricter than `tool.RunGit`, which keeps `GIT_CONFIG_*` on purpose (`tool/git.go:458-459`). The difference is stated and stays: the git tools read the user's own repository the way the user does; this helper writes into it and must not be steered. The operator's global and system config files still apply (they are read through `HOME`), and the layers in 5.1 hold against them.
- A timeout of 2 minutes on the create calls, and the child gets `SIGINT` before a kill (as `RunGitWith` does, `tool/git.go:524-555`).
- Output is capped and cleaned (section 8).

`internal/workspace` cannot import `internal/tool` (the package comment at `workspace.go:508-511` says so), so the helper lives in `internal/workspace/worktree.go`. `TestRepoEnvVarsMatchTheGitTools` stays as it is; a new test keeps the new helper's dropped set a superset of it (section 9, test 5).

### 5.3 What the main checkout and its tools see

- `git status` in the main checkout shows nothing for `.kirsch/worktrees` once it is ignored (3.1, rule 6).
- The denylist, the walk and `search_code` already skip `.kirsch` (section 0), so a main-checkout session cannot see a worktree. No exclusion is added. A test pins it.
- The worktree's own `.kirsch/` (committed config, commands, profiles) is its root's project folder and is treated like any checkout's.

## 6. Root, lock, session

- **Root.** After `Detect` and the checks of 3.1 to 3.4, `workspace.OpenWorktree` returns a second `*Workspace` built with `newWorkspace(path, true)`: `Root` and `CanonicalRoot` are the worktree's. The main workspace is used only to create or check; everything after uses the worktree's value. So the config (`loadStartConfig`, `run.go:367`, `main.go:306`), the project trust check, the agent directories (`startAgents`, `run.go:420`), the hooks (`app/hooks.go:1611`), the tools, `/diff`, the header branch (`kirsch/<name>`) and `Name()` all follow, with no further change. `Name()` shows the folder name (`workspace.go:412`); the header reading `t1` and not the repository name is left as it is (U10).
- **Lock.** Per worktree with no change to `session.Acquire`, as section 0 shows. Two runs on different names do not contend. Two on the same name do, with the existing behaviour (a warning, session grants off, every patch asks, `run` goes on). `kirsch resume` skips the resume when the lock is held, as it does for the main checkout (`main.go:985-1019`).
- **Session record.** A new session line, `worktree`: `{"v":1,"type":"worktree","name":"t1","path":".kirsch/worktrees/t1","branch":"kirsch/t1","base":"<full commit id>","created":true}`. `path` is relative to the main root and slash-separated; the absolute path is never written. `base` is the worktree's `HEAD` at start. `created` is true when this start made it. It is written once per session file when the store is made, next to `recordMainChoice` and `recordAgentChoice` (`app/app.go:1654-1655`), and not rewritten on resume. `session.LoadWorktree(path)` reads it, in a new file `session/worktree.go`, with the same torn-line rule as `LoadAgentChoice`. Resume, repair and `Resume` ignore the line like `model_changed`. It is added to `HoldsNoTurns` and `HoldsOnlyChoices` so a session that holds nothing else is abandoned as before (`session/model_choice.go:106-110`). A new test pins both.
- **App.** A new `App.SetWorktree(info)` stores the record before the store is made. It is set before `AcquireLock` and the session start in both frontends. With no worktree it is never called and nothing is written.
- **Stream.** `event.SessionStarted` gains `Worktree *WorktreeInfo` with `json:"worktree,omitempty"` (`event/event.go:296-305`): name, relative path, branch, short base, created. With the flag absent the line is byte-for-byte what it is today (section 9, test 16). The absolute path goes to standard error only, as the approval file's does (`run.go:362-364`).
- **Resume.** Sessions are keyed per root, so `kirsch resume --worktree t1` finds only `t1`'s sessions. `kirsch resume --workspace <worktree path>` also works and reads the same key. `kirsch run` never resumes.

## 7. Interaction

### 7.1 Approval file

The order of m8-d3 is kept: Detect, create or reuse the worktree, then `loadApprovalFile(path, worktreeWS)` (`run.go:357`). A file under `<main>/.kirsch/` is refused three ways at once: inside a folder named `.kirsch`, inside a folder holding `.git` (the main checkout), and, if it were inside the worktree, inside the workspace (`run_approve.go:218-251`). The path is relative to the process's current folder, not to either root, as for `--task-file` (`m8-d3-policy-file-design.md:337`). When the loader refuses, the run exits 1 and **the worktree stays**. The error says so: `approval file: <reason>; the worktree .kirsch/worktrees/<name> was created and left in place (remove it with git worktree remove)`. Nothing is removed: deleting is one-way, the operator's call. The comment at `run.go:352-356` is updated to say the order is now built.

### 7.2 Shadow

Refused: `--shadow` with `--worktree` exits 1 from `parseRunFlags` with `--shadow cannot be combined with --worktree: creating a worktree writes the repository, which a shadow run promises not to do`. Reusing an existing worktree would only read it, but it also changes the root the run reads and the git directories `shadowStartCheck` measures (`run_shadow.go:57-96`), so it stays refused (m8-d4 U9; U5 here).

### 7.3 Hooks and trust

Trust is keyed by canonical root (section 0), so a new worktree starts **untrusted**: its project config allow entries, project hooks, project commands and project agent profiles are left out and the existing not-trusted notice is shown (`trust.go:44-66`). It does not inherit the main checkout's trust. To use them the operator runs `kirsch trust --workspace <worktree path>`. Trust is by manifest hash (`session/trust.go:81-96`), so a worktree that is deleted and made again with the same files is trusted again, and one whose files differ is not. A worktree holds only what the base commit tracks: an untracked `.kirsch/config.toml` in the main checkout is not there. Global hooks (the global config) run in the worktree as everywhere, with `Dir` set to the worktree root. `session_start` runs after the session exists, so the `worktree` line is already written. Stale trust entries of deleted worktrees stay in the record; they cost nothing (U8).

### 7.4 Checkpoints

m8-d6 keys its sequence numbers to the session file and finds the index through git (`app/checkpoint.go:719-741`), so `/undo` works per worktree with no change: it undoes only that session's patches, and "refuses if the tree changed outside Kirsch" is judged on the worktree. `git stash create` writes objects into the common object store, shared with the main checkout; they are unreferenced and are collected by git's normal gc. A test runs a checkpoint and an undo in a linked worktree (section 9, test 21).

## 8. Errors and exit codes

- **`kirsch run`.** Every refusal is exit 1 with `kirsch run: worktree: <reason>` on standard error, before any model call and before the session starts (`failRun`, `run.go:566`). Exit 1 is already "usage, config, session start" (`run.go:21-25`). **No new exit code**: the codes are a published contract and nothing here is a policy denial (4), a provider fault (5) or a signal. A signal during the git calls ends the child and exits as `run` does for any start-time signal.
- **TUI.** The same text is returned from `run` before the program starts, printed as `kirsch: worktree: <reason>` and exit 1 (`main.go:102-112`). No TUI card or key is added.
- **Reasons** are fixed strings naming the failed check (3.1, 3.3), the name rules, the existing branch, the configured filter, or git's own message. Git's message is run through `textsafe`, cut to one line of at most 200 runes (as `maxGitNoteRunes`, `app/checkpoint.go:73`) and never includes the absolute path of another repository.
- **Notices** at start, sent through `a.SendNotice` in `Announce` (`run.go:459`) and after the program attaches in the TUI (`main.go:470`): `worktree: created t1 (branch kirsch/t1, base <12 hex>)` or `worktree: reused t1 (branch kirsch/t1, head <12 hex>)`, and the dirty-main sentence of section 4. They carry the relative path only. In plain `run` mode the absolute path is one extra `kirsch: worktree <path>` line on standard error.

## 9. Tests

All in `t.TempDir` repositories with the hermetic git helper of `app/checkpoint_helpers_test.go:133-143` (global and system config at the null device, `HOME` in a temp folder) and its refusal to run git outside a temp folder (`:102-107`); each package gets its own copy of the helper. Skipped when `git` is absent. A test names its control, the case that must pass or the change that must show the assertion can fail.

**Step A, `internal/workspace/worktree_test.go`**

1. `TestWorktreeNameRules`: a table of 30 or more names, each refusal next to a near-miss accepted (`..`, `a/b`, `a\b`, `.a`, `-a`, empty, 41 characters, `A`, `a b`, `a.b`, a non-ASCII letter, each reserved word, `auto` as a name for create). Control: `t1`, `a-b_c`, a 40-character name pass.
2. `TestWorktreeCreateNew`: creates `.kirsch/worktrees/t1`, branch `kirsch/t1` at the base, registered in `worktree list --porcelain`, files present, `git status --porcelain` empty, `HEAD` is the base. Control: the main checkout's `HEAD`, branch and status are unchanged, and an uncommitted file in the main checkout is not in the worktree.
3. `TestWorktreeCreateRunsNoHook`: a `post-checkout` hook that writes a marker file, planted in the hooks folder by the test; then again with the repository's `core.hooksPath` set to a tracked folder holding the same hook. Create makes the worktree and the marker is absent in both. **Control: a plain `git worktree add` of the same repository runs the hook and writes the marker** (this proves the hook is armed). A second control: with `--no-checkout` taken out of the helper's arguments (a test seam on the argument list), the null `core.hooksPath` alone still stops the hook; and with the null path taken out, `--no-checkout` alone does.
4. `TestWorktreeCreateIgnoresGitEnvironment`: with `GIT_DIR` and `GIT_WORK_TREE` at another repository, `GIT_INDEX_FILE`, `GIT_CONFIG_COUNT`, `GIT_CONFIG_KEY_0=core.hooksPath` and its value at a hook folder, `GIT_CONFIG_PARAMETERS`, `GIT_TEMPLATE_DIR`, `GIT_EXEC_PATH` at an empty folder and `GIT_TRACE` at a file path: create works in the right repository, the other repository is untouched, no trace file exists, no hook ran. Control: the same environment makes a plain `git -C` call act on the other repository.
5. `TestWorktreeEnvDropsEveryGitVariable`: a pure test of the env function: every `GIT_`-prefixed name goes, `PATH`, `HOME` and `LANG` stay, `GIT_TERMINAL_PROMPT=0` is added; and the dropped set is a superset of `RepoEnvVars()`.
6. `TestWorktreeRefusesExistingBranch`: `kirsch/t1` exists with no worktree: refused, the branch still points where it did. Control: another name works.
7. `TestWorktreeReuseRefusals`: a plain folder at the path; a symlink at the path; `.kirsch` a symlink; `.kirsch/worktrees` a symlink; the path a file; a registered worktree of another repository copied or linked in; each refused with no git write. Control: the worktree made by test 2 is reused (same branch, same files, `created` false).
8. `TestWorktreeReuseOtherRepositoryPointer`: the worktree's `.git` file rewritten to name another repository's git directory: refused by the common-directory check. Control: the unmodified file passes.
9. `TestWorktreeReuseStateRefusals`: locked, prunable (folder removed), detached `HEAD`, a different branch checked out, and an incomplete one (index file removed): each refused. Control: clean registered worktree reused.
10. `TestWorktreeRefusesNotIgnored`: no ignore line: refused with the line to add and nothing created (no folder, no branch). Control: with the line in `.gitignore` it is created; with it in `info/exclude` too.
11. `TestWorktreeRefusesBadMain`: a non-repository, `--workspace repo/sub`, a linked worktree as the main, a repository with no commit: each refused before any write. Control: a plain top level works.
12. `TestWorktreeRefusesConfiguredFilter`: `filter.lfs.smudge` set: create refused naming it. Control: none set, create works; with it set, reuse of an existing worktree works.
13. `TestWorktreeWorkspace`: the returned `Workspace` has `Root` and `CanonicalRoot` of the worktree, `IsGit`, `Branch()` `kirsch/t1`; the main `Workspace` is not changed; `Resolve` of `a.go` lands in the worktree.

**Step B, `internal/session`, `internal/event`, `internal/app`**

14. `TestWorktreeLineRoundTrip`: write, `LoadWorktree`, the fields come back; a torn line reads as the end; no line reads as `ok` false. Control: an `agent_changed` line next to it is not confused.
15. `TestWorktreeLineIsAChoiceLine`: a file holding only `worktree` and `model_changed` lines reports `HoldsNoTurns` and `HoldsOnlyChoices` true and is abandoned by `Close`; one that also holds a `user.message` is not. `Resume` and repair ignore it.
16. `TestSessionStartedWithoutWorktreeIsUnchanged`: the JSON of `SessionStarted` with no worktree equals the golden bytes of today (`jsonfe_test.go`); with one it holds a `worktree` object with no absolute path. Control: a `Shadow` change shows the golden test can fail.
17. `TestAppRecordsWorktreeOnce`: an App with `SetWorktree` writes one line on a new session, none on resume, none without `SetWorktree`.
18. `TestCheckpointAndUndoInLinkedWorktree`: a patch, its checkpoint and `/undo` in a worktree made by step A: restored, main checkout untouched. Control: the same in the main checkout.

**Step C, `cmd/kirsch`**

19. `TestRunFlagsWorktree`: `--worktree t1`, `--worktree=t1`, `--worktree auto` parse; the task positional after `t1` stays the task; repeated, empty and `--worktree` with `--shadow` are refused; a one-word argument after a bare name is the task. Control: no flag leaves `runFlags` as it was.
20. `TestRunWorktreeEndToEnd` (pattern of `run_shadow_e2e_test.go`): a fake model proposes a patch; `--approve` file outside the repository allows patches; exit 0; the file changed in the worktree and not in the main checkout; `session_started` holds the `worktree` object; the session file holds the `worktree` line; two runs with different names hold their locks at once. Control: the same run with no flag changes the main checkout and its stream has no `worktree` key.
21. `TestRunWorktreeApprovalFileRefusals`: a file at `<main>/.kirsch/policy.toml` is refused exit 1; the worktree exists afterwards and the message says so; the worktree was made before the loader ran (observed through a seam); a file outside every checkout and `.kirsch` is accepted.
22. `TestMainCheckoutDoesNotSeeWorktrees`: in a main-checkout workspace `Resolve`, `list_files` and `search_code` refuse or skip `.kirsch/worktrees/t1/a.go`. Control: `a.go` at the root is found.
23. `TestWorktreeProjectNotTrusted`: the main checkout's project files are trusted (`RecordTrust`); a worktree of the same commit starts with the not-trusted notice and no project allow entry applied; after `RecordTrust` for the worktree's root they apply.
24. `TestTUIWorktreeStart` (pattern of `main_test.go`'s start tests): the TUI start with `--worktree t1` builds the App on the worktree root, takes its lock, and `kirsch resume --worktree t1` resumes `t1`'s last session and not the main checkout's. Control: `--worktree auto` with `resume` is refused. `--worktree` with `doctor` and `trust` is refused.
25. `TestShadowWithWorktreeRefused`: from m8-d4's note; exit 1, no worktree made, no folder under `.kirsch`.

## 10. Build split

Each step is reviewed on its own before the next starts.

- **A. Git side.** `internal/workspace/worktree.go` (name rules, `worktreeGit`, create, reuse, checks, `OpenWorktree`) and `internal/workspace/worktree_test.go`, tests 1 to 13. Touches nothing else. A docblock on every function that says which check it is.
- **B. Record.** `internal/session/worktree.go` (`WorktreeRecord`, `LoadWorktree`, the marshal function, a constant in `event.go`), `model_choice.go` (the two lists), `internal/event/event.go` (`WorktreeInfo` on `SessionStarted`), `internal/app` (`SetWorktree`, the write beside `recordAgentChoice`) and tests 14 to 18. No flag yet, so nothing can reach the new code from the command line.
- **C. Flags and root switch.** `cmd/kirsch/run.go` (flag, usage text, the switch after `Detect`, notices, the `Worktree` field in `driveConfig`), `cmd/kirsch/run_driver.go` (the event field), `cmd/kirsch/main.go` (flag, refusals, the switch, notices), a small `cmd/kirsch/worktree.go` shared by both frontends, and tests 19 to 25.
- **D. Docs and plan.** `doc/usage.md` and `doc/configuration.md` (the flag, the ignore line, trust, the cleanup commands), `CHANGELOG.md` (`[0.4.0]` only, never `[0.3.0]`), the `milestone-8.md:37` row (a note that the flag takes a name and `auto`), and the comment at `run.go:352-356`. The Bishop example of m8-d11 stays m8-d11's. **No tick in the master checklist** (ADR 0009). Accepted ADR bodies are not touched.

Parallel lane m85-d9 also edits `cmd/kirsch`; step C expects a merge conflict in `run.go` and `main.go`, kept small by putting the logic in the new file.

## 11. Open questions, restrictive defaults

| ID | Question | Default taken | Other way |
| --- | --- | --- | --- |
| U1 | Bare `--worktree` with an optional name? | No. A name is required; `auto` asks for a generated one. It cannot be parsed safely beside a positional task. | A boolean-style bare flag, which reads `kirsch run --worktree fix` as a task. |
| U2 | `--worktree` in the TUI as well as `run`? | Both, through one shared function. The root switch is the same code. | `run` only for v0.4.0; the TUI later. |
| U3 | Remove a worktree when creation fails part way? | Never. Report, and refuse the half-made one on reuse (3.3, check 5). | Remove what this call made, which is a delete and needs a yes. |
| U4 | Create when a smudge or process filter is configured? | Refuse; the operator makes it by hand and reuses it. | Allow, accepting that the operator's own filter runs. |
| U5 | Reuse in `--shadow`? | Refused (with m8-d4 U9). | Allow reuse only, since it is a read. |
| U6 | Write the ignore line for the operator? | No. Refuse with the line to add. | Append to the repository's `info/exclude`, a write inside `.git`. |
| U7 | Inherit the main checkout's trust? | No. A worktree is a new root and starts untrusted. | Trust a worktree whose covered files hash the same as the main checkout's trusted set. |
| U8 | Clean up stale trust records and deleted worktrees? | No command. Left to git (`worktree remove`, `prune`) and a later `kirsch worktree` command if wanted. | A `kirsch worktree list` and `rm`, a new delete path. |
| U9 | Submodules and sparse checkout in a new worktree? | Not initialised, not applied. Documented. | Initialise submodules, which runs more git and may fetch. |
| U10 | Header and `/status` show the folder name, not the repository? | Left as is. | Show `repo (worktree t1)`, a TUI change. |
| U11 | The acceptance line's `--approve .kirsch/policy.toml` | Settled by m8-d3 U18: changed at m8-d12 to a path outside every checkout. | See `m8-d3-policy-file-design.md:378`. |
| U12 | A new exit code for a refused worktree? | No. Exit 1. | A code of its own, a change to the published list. |

## 12. What is not in this deliverable

- No removal, pruning, locking or listing command. No `kirsch worktree` subcommand.
- No change to `Resolve`, the denylist, the lock, the index, the trust record's format or any exit code.
- No push, merge or branch deletion. The `kirsch/<name>` branch is left for the operator.
- No use of a worktree by the model: it cannot ask for one, and no tool takes a root.
