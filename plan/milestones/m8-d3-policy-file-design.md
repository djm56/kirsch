# m8-d3: Approval policy file, design

Status: design for review. No Go code is written by this document. The build implements it as three coding steps, A, B and C (section 9), each followed by its own review.

Done-when, from `milestone-8.md:35` (m8-d3):

1. A TOML file answers every approval kind: `patches`, `commands` (an allow list and a deny list, split as m6-d11), and `paths_deny`.
2. Anything the file does not answer is denied, and the run exits 4.
3. The TUI never reads the file.

The row also owns `--approve path` (`milestone-8.md:35`). The operator's acceptance line is `kirsch run --json --approve .kirsch/policy.toml --worktree t1 "add a test for X"` (`milestone-8.md:48`). **As written it is incompatible with the rule on where the file may live** (section 5.3): that rule refuses any file inside a repository checkout or a `.kirsch` folder. Open question U18 puts the line to the operator.

Decisions already made that bind this note:

- **D-policy-headless** (`plan/PROGRESS.md:1157`, `kirsch-plan.md:1559`, amendment 115 (8)): the file uses the same allow and deny entry format and the same matching rules as `[policy]`, through the one matcher in `internal/policy`. Section 2.7 shows what that means key by key.
- **m8-d1** (`m8-d1-headless-driver-design.md:12-15`, `:385-393`, `:1765-1766`): until m8-d3, a headless request is denied and the interactive auto-approval settings are ignored. m8-d3 replaces that default with the file and nothing else.
- **O37** (`milestone-8.md:64`): `git_commit` policies need an explicit `commit = "allow"`. That key belongs to m8-d9. This note leaves room for it and refuses it today (section 2.2).
- **Operator decisions of 2026-12-24 and 2026-12-29** (mission brief): the design is reviewed before any build; each open question takes the more restrictive choice and is listed for the operator (section 12).

Every claim about the existing code names the file and line it comes from, read at the head of the v0.4.0 integration branch. Where the plan text and the code disagree, the code is followed, and section 0 lists the one place they do. Nothing was run for this note: it is read from source. Two statements about the TOML library (`github.com/BurntSushi/toml`, `go.mod:6`) are marked **documented**, taken from its documentation and not run (section 2.2, section 11 test `TestParseFileRefuses`); the design does not depend on either.

**Mission filter** (`milestone-8.md:8`: one loop, one session, one pane; patch-only editing; approval-first; local-first; tool output as data):

- *Approval-first.* A headless run has no person to approve. The file is the operator's written approval, made before the run, for a named set of commands and patches. Everything else is denied. It never approves more than an interactive operator could be asked to approve: shells, the path denylist, `.kirsch/` and the build and CI files stay refused (section 2.5).
- *Patch-only editing.* A patch the file approves goes through the same `apply_patch` code as one a person approves. The model gains no new way to edit.
- *Local-first.* The file is a local file. No network, no new dependency.
- *Tool output as data.* The file is read as data. A reason written into an event line is cleaned like every other string of that line (m8-d1 design 3.5).

## 0. What the code does today (verified)

- **Three kinds of approval are asked.** `App.Request` builds a command or patch request and calls `askApproval` (`internal/app/app.go:4193-4247`). `toolExecutor.ApproveLoop` asks for a repeated tool call through the same function with `Kind` `loop` and `policy.OperationUnspecified` (`app.go:381-393`, `event.ApprovalKindLoop` at `internal/event/event.go:96`). No other caller of `askApproval` exists (grep of `askApproval(` finds `app.go:388`, `:4233` and the definition at `:4258`). The kind string of a request is `kindString`, which returns `command` for `OperationCommand` and `patch` for every other operation, `OperationUnspecified` included (`app.go:94-99`). So the string is not a reliable key, and the file decides on the typed `policy.Operation` (`policy.go:28-34`), never on the string.
- **`git_commit` is planned, not built.** The `commit` approval kind is m8-d9 (`milestone-8.md:41`). No code asks for it today.
- **The headless answer is made in one place.** After `askApproval` has sent the request to the frontend it calls `h.Decide(msg)` and passes the result to `Resolve` (`app.go:4273-4275`). `approvalOutcomeFor` maps the verdict with an explicit `switch` whose `default` is a denial (`internal/app/headless.go:96-107`). The TUI path leaves `a.hfe` nil and never reaches that branch (`headless.go:64-66`, `app.go:4273`).
- **`Decide` receives too little to decide a patch.** Its argument is the `event.ApprovalRequested` (`internal/event/frontend.go:31-37`). For a patch that value holds the first file's diff and display strings, not every file, operation, symlink alias, mode change or line count (`internal/event/event.go:116-130`; the display values come from `formatPatchDisplay` and `computeDiffDisplay`, `app.go:4224-4225`). A command's value holds `Argv` but not the working folder (`event.go:125`). The m8-d1 note says "m8-d3 changes only `Decide`" (`m8-d1-headless-driver-design.md:930`); that holds for where the answer is written but not for what the answer is computed from. Section 8 fixes it, and the amendment the build writes (section 9.3) marks that sentence as superseded.
- **The data a decision needs exists in the App.** A patch is described by `describePatch`, which resolves every path through the workspace, collects symlink aliases and mode changes and counts changed lines (`internal/app/patch_level.go:251-312`); `decidePatch` adds the filesystem's own same-file check (`patch.CheckDistinctPaths`, `patch_level.go:428-449`). `tool.ApprovalRequest` carries `Changes` and `Argv` but no working folder (`internal/tool/apply_patch.go:78-84`); `run_command` has the cleaned `cwd` and passes it to the policy (`internal/tool/run_command.go:160`) but not to the approver (`run_command.go:168-173`).
- **Headless is already strict.** `configPolicyFlags` returns, for a headless App, patch approval required, command approval required, grants off and the allowlist off (`internal/app/agent_profile.go:101-109`); `SetHeadless` rebuilds the policy from them (`headless.go:57-76`); `patchAutoBlocked` is always true for a headless App (`patch_level.go:459-461`). So under those flags every command that no deny entry refuses reaches `askApproval`: `ForCommandIn` checks deny entries first and refuses (`policy.go:180-182`), a shell asks (`policy.go:185-187`), an unmatchable command asks (`policy.go:189-195`), and with an empty allowlist and no grants every other segment asks (`policy.go:205-215`). A deny entry, and a path the workspace refuses, never reach `askApproval`: `run_command` returns `policy_denied` (`run_command.go:161-163`), and `apply_patch` returns the resolve failure before approval (`apply_patch.go:140-153`). Those refusals write no `approval_denied` line, so they do not count toward exit 4 today (`internal/jsonfe/jsonfe.go:693-731` writes the line only inside `Decide`; `cmd/kirsch/run_observe.go:206-217` counts only `Decide` denials). With a file loaded the design counts them (section 3.2, U14); a run without a file keeps today's behaviour.
- **Today's answer is a constant.** `jsonfe.Decide` always returns a denial with reason `no approval policy (headless default)` (`jsonfe.go:63-66`, `:693-731`). Exit 4 is `Denied > 0`, ranked below 5, 3 and 2 and above 0 (`run_observe.go:306-321`), and a signal outranks all of them (`cmd/kirsch/run_driver.go:168-171`).
- **The matcher is one place.** `ParseAllow` and `ParseDeny` (`internal/policy/allow.go:86`, `:166`, over `parseEntry` at `:101-137`), `splitArgv` and `leadsShell` (`internal/policy/split.go:46-67`, `:73-80`), `ForCommandIn` (`policy.go:179-220`) and the path check `PathCheck` (`internal/policy/match.go:23`, `:113-135`) decide commands. `ForPatch`, `matchesAskPath`, `matchesAutoPath`, `matchGlob`, `validateGlob` and `ParsePatchGlobs` decide patches (`internal/policy/patch.go:259-286`, `:410-439`, `:457-462`, `:498-548`).
- **`policy.New` always adds four allow entries** (`go build`, `go test`, `git log`, `ls`, `policy.go:117-128`). `NewWithoutAllowlist` adds none but cannot take entries (`policy.go:136-138`). A file-built matcher needs the second shape with entries, which only code inside the package can build (`newPolicy`, `policy.go:142-150`). That is one reason the file lives in `internal/policy`.
- **An empty `patch_auto_paths` means the whole workspace** (`patch.go:429-432`). The file must not inherit that reading (section 2.5).
- **The command-line `kirsch` has no approval flag.** The headless command is dispatched before the TUI's flag set is built (`cmd/kirsch/main.go:96-98`), and `run` defines its own flags (`cmd/kirsch/run.go:88-121`). `internal/tui` imports only `event`, `textsafe`, `command` and `clipboard` of our packages (grep of its non-test files), and the arch table does not yet forbid `internal/policy` there (`internal/arch/imports_test.go:42-48`).
- **Configuration.** `PolicyConfig` holds `Allow`, `Deny`, `PatchApproval`, `PatchAutoPaths`, `PatchAskPaths`, `PatchAutoMaxLines` and the old switches (`internal/config/config.go:289-341`). After `ResolveLimits` the patch fields hold the effective values, and a project's tightening values, its deny entries and its ask paths among them, apply without trust (`config.go:309-310`, `:335-340`; plan amendment 115 (2), `kirsch-plan.md:1550`). `DenyEntries` returns every global and project deny entry (`config.go:347-350`). The range of `patch_auto_max_lines` is 1 to 10000 (`internal/config/patch.go:24`).
- **Where a file may be read from, today.** The only reader of a path outside the workspace is the data root's trust record, which is refused when it lies in the workspace, decided by file identity (`os.SameFile`) from the nearest existing ancestor up (`cmd/kirsch/trust.go:92-152`; amendment 110 (6), `kirsch-plan.md:1536`). Project config files are refused when they are symlinks (amendment 116 (4), `kirsch-plan.md:1582`). The agent's file tools and patches cannot reach `.kirsch/` or anything outside the workspace root: `Workspace.Resolve` refuses both (`internal/workspace/workspace.go:155`, `:329`).
- **Agent profiles.** `strictPolicy` is true for the `careful` and `read-only` presets (`agent_profile.go:248-250`); a profile is chosen only by `--agent` or the picker, never from a repository (amendment 112 (2), `kirsch-plan.md:1539`). `kirsch run` calls `startAgents` before the driver calls `SetHeadless` (`cmd/kirsch/run.go:308`; `run_driver.go:195`).
- **The workspace lock.** `lockForcesAsk` is true until `AcquireLock` has recorded that this Kirsch holds the lock, and when another Kirsch holds it (`patch_level.go:114-124`). The spec says a second instance approves "every patch and command individually" (`kirsch-plan.md:466`). The driver runs `AcquireLock` after `SetHeadless` (`run_driver.go:195-240`, `:405`).
- **Stale text.** These comments and strings say the file does not exist yet and must change with the build: `run.go:26-27` and `:73`, `run_observe.go:235` ("denied by default"), `jsonfe.go:63-66` and `:679-683`, `agent_profile.go:93-98`, `headless.go:49-52`, `patch_level.go:457-458`, `event.go:270-273`.

## 1. The design in short

1. `kirsch run --approve <path>` reads one TOML file at start, once. A file that cannot be read, is not a plain file, lies inside the workspace, inside any folder that holds a repository marker (a `.git` entry, or the marker of another version-control system listed in section 5.1: a repository checkout, the main one of a linked worktree included) or inside any folder named `.kirsch`, or does not parse and validate in full stops the run before any request to the model, with exit 1.
2. The file has three parts: `paths_deny`, `[patches]` and `[commands]`. It is parsed with a strict key list, exact case and exact types; every refused entry refuses the whole file.
3. The file answers two kinds of request, a command and a patch. A repeated-call (loop) request, a request of any other kind and a request the file cannot place are denied. No answer is ever a session grant.
4. A command is decided by the same `ForCommandIn` matcher the config uses, over the file's entries only, with the config's deny entries added. A patch is decided by the same `ForPatch` matcher, over the file's level and paths, with the config's ask paths and the built-in build and CI list added. Anything the matcher would "ask" about is a denial, because nobody is there to ask.
5. The file replaces every setting that makes something be approved without a person (level, auto paths, size cap, allow entries). It keeps every setting that makes something be refused or held back (deny entries, ask paths, the path denylist, shells).
6. The App computes the answer, in one place (`askApproval`), because it holds the data a patch decision needs; the frontend records it. `Decide` takes the answer as a second argument and can only keep it or tighten it, and the App enforces that itself: it approves only when the answer and the frontend's verdict are both allow-once. Anything that carries no answer is a denial.
7. A denial writes `approval_denied` with a reason and the origin `policy-file`; an approval writes a new `approval_granted` line, and an approval whose line cannot be queued is denied. With a file loaded the run ends with exit 4 when any approval was refused, whatever refused it (section 3.2).
8. The file is never read by the TUI: the flag exists only on `run`, the App refuses a file on a non-headless App, and an arch test keeps `internal/tui` from reaching `internal/policy` at all.

## 2. The file format

### 2.1 An example

```toml
# Approvals for one `kirsch run`. Anything not answered here is denied.

paths_deny = ["secrets/**", "**/*.pem"]

[patches]
level = "edits"                       # "ask", "edits", "files" or "all"
paths = ["internal/**", "cmd/**"]     # where a patch may be approved
max_lines = 200                       # most changed lines in one patch

[commands]
allow = ["go test ./...", "go vet ./...", "git status"]
deny  = ["git push *"]
```

The allow entries are exact on purpose: no trailing `*`, so none of them lets the agent add a flag. Section 2.4 says why an extendable entry such as `go test *` is not a safe example.

### 2.2 Keys, types and the rules every key obeys

| Key | Type | Required | Meaning |
| --- | --- | --- | --- |
| `paths_deny` | array of strings | no | Path globs, matched from the workspace root (`secrets/**` is the root `secrets` folder only; `**/secrets/**` is the nested form). A patch that touches a matching path, or a command with an argument or a working folder that names one, a folder holding one, a folder inside one, or a folder above the workspace, is denied (section 2.6). |
| `[patches]` | table | no | Which patches are approved. Absent means no patch is approved. |
| `patches.level` | string | yes, when `[patches]` is present | `ask`, `edits`, `files` or `all`, exactly as written in lower case. `ask` approves no patch. |
| `patches.paths` | array of strings | yes, and not empty, when `level` is not `ask` | Path globs where a patch may be approved. |
| `patches.max_lines` | integer | no, default 200 | Most changed lines in one patch, 1 to 10000. |
| `[commands]` | table | no | Which commands are approved. Absent means no command is approved. |
| `commands.allow` | array of strings | no | Allow entries, in the form `policy.ParseAllow` reads. |
| `commands.deny` | array of strings | no | Deny entries, in the form `policy.ParseDeny` reads. |

The rules:

- **Exact keys, exact case, exact types.** The file is decoded into a generic map (`map[string]any`) and walked against the table above. It is not decoded into a struct. That is deliberate: **documented, not run**, BurntSushi's struct decoding matches field names case-insensitively, so `LEVEL = "all"` would decode, and its `Undecoded` check would not flag it; and a generic decode returns integers as `int64` and floats as `float64`, so `max_lines = 200.0` is a visible type error instead of a silent conversion. Neither is relied on for safety: the walk compares every key byte for byte and checks every type, and `TestParseFileRefuses` pins both.
- **An unknown key is an error**, at the top level or inside a table. So is a key of the wrong type, a table where a value is expected and the reverse, a duplicate key (a TOML syntax error), and any date, time or float value. Plan amendment 115 (2) warns on an unknown key in `config.toml` and goes on (`kirsch-plan.md:1550`; `config.go:816-823`). The file must not copy that: an ignored key in an approval file is a rule the operator believes is in force.
- **`commit` is refused as an unknown key.** O37 says a `git_commit` policy needs an explicit `commit = "allow"` (`milestone-8.md:64`). m8-d9 adds that key and its approval kind together. Until then the key is unknown and the file is refused, so an operator cannot believe a commit is approved when the build cannot approve it.
- **Entries.** Every string of `commands.allow` goes through `policy.ParseAllow`, every string of `commands.deny` through `policy.ParseDeny`, and every string of `paths_deny` and `patches.paths` through `policy.ParsePatchGlobs` (`allow.go:86`, `:166`; `patch.go:539-548`). The first refusal in any list refuses the file, and the error names the list, the entry and the reason the parser gave. This differs from `config.toml` on purpose: there a refused allow entry is dropped (it narrows), but a refused deny entry fails open, which is why decision D-deny-refused-notice exists (`plan/PROGRESS.md:1153`). In an approval file neither may be dropped.
- **No control characters.** An entry holding a control character, DEL or an invalid UTF-8 sequence is refused. A reason line must never carry one.
- **Limits.** The file is at most 64 KiB, each list at most 256 entries, each entry at most 512 bytes. Over any of them is an error (open question U12).
- **The file must approve something.** A file with no key at all, with only comments, or with nothing that approves (no `commands.allow` entry and no `patches.level` above `ask`) is refused with `the file approves nothing`. An operator who wants every request denied leaves `--approve` out. A silent deny-all file hides typos (open question U9).
- **There is no `version` key.** The format grows by adding keys; a Kirsch that does not know a key refuses the file, which is the right failure for a security input (U13).

### 2.3 What each approval kind's answer is

The file decides on `policy.Operation`, not on the kind string (section 0).

| Kind | Where it is asked | The file's answer |
| --- | --- | --- |
| command (`OperationCommand`) | `run_command` through `App.Request` | `[commands]` and `paths_deny`, section 2.4 |
| patch (`OperationPatch`) | `apply_patch` through `App.Request` | `[patches]` and `paths_deny`, section 2.5 |
| loop (`ApproveLoop`, `OperationUnspecified`) | the doom-loop guard | always denied. A run that repeats one call is not one an unattended operator wants to continue. There is no key (U11). |
| anything else, including a value of `Operation` that does not exist yet | none today | denied. The answer function has an explicit denying `default`, and a test enumerates every `Operation` value to prove it. |
| commit (m8-d9) | not built | denied until m8-d9 adds its key and branch |
| session grant | `Resolve` with `ApprovalOutcomeSession` | never returned (section 6) |

### 2.4 `commands`

A command is approved only when every part is allowed and none is denied. The file gives `ForCommandIn` the following policy, built inside `internal/policy`:

- the allowlist is the file's `commands.allow` entries and nothing else. The four entries `policy.New` always adds are not inherited (U10), because they are built for a person watching a card and m8-d1 turned the allowlist off for headless on purpose (`agent_profile.go:101-109`);
- the deny list is the config's deny entries (global and project, trusted or not, `PolicyConfig.DenyEntries`, `config.go:347-350`) followed by the file's `commands.deny` entries;
- command approval is required (`requireApprovalForCommands` true), grants are off, and the wildcard path check is the App's `workspacePathCheck` (`agent_profile.go:167-206`) unchanged. `paths_deny` is **not** added to that check: the wildcard check runs only on the words an allow wildcard covers (`match.go:124-135`), so a literal allow entry such as `cat secrets/key` would pass it. `paths_deny` is a separate step with its own rule (section 2.6).

`FileDecider.Command` therefore runs two steps, in this order, and the first failure is the denial. Before both, an empty `argv`, an empty element (`""`) and an absolute working folder are denied: nothing the path rules can read.

1. **The file's own guards, on every word.** `paths_deny` and the code-running flag list (below) are applied to the working folder and to every element of `argv`, whatever allow entry covers it or whether any does (section 2.6). Any hit denies the command.
2. **`ForCommandIn`**, as below.

`ForCommandIn` gives, in this order (`policy.go:179-220`):

1. a segment that matches a deny entry refuses the whole command, whichever allow entry also matches (`policy.go:180-182`, `match.go:165-196`). A deny entry that holds a shell or runner as its first word works (`allow.go:120`);
2. a shell or runner leading the command or any segment asks, and asking is a denial here. An allow entry that leads with a shell or runner is refused at parse (`allow.go:120`), so the file cannot approve one;
3. a command that cannot be split reliably (a separator or operator inside an element, `$(`, a backtick, `eval`, an empty segment) asks, which is a denial (`split.go:46-67`, `policy.go:189-195`);
4. otherwise every segment must match an allow entry, by glob with the path check on each word a wildcard covers; one unmatched segment asks, which is a denial (`policy.go:205-215`).

So `go test ./... && git push origin main` is denied by the deny entry; `go test ./... && make` is denied because `make` is unlisted; `go test ./... | sh` is denied because `sh` leads a segment. Only an `Allow` result approves. The reason in the denial is the matcher's own text.

Not a sandbox. An allowed command runs whatever code it runs: `go test ./...` runs the tests the agent just wrote. Plan amendment 115 (5) says the same of `[policy] deny` (`kirsch-plan.md:1556`) and amendment 115 (6) states the cost of pairing an approved patch with an allowed command (`kirsch-plan.md:1557`). The docs of m8-d11 carry the warnings below. Four points matter most here:

- **Patch plus command.** A file that approves patches at `edits` or above, and also allows a command that runs repository code, lets the agent run code it wrote, with no person present. The built-in ask list (section 2.5) narrows it for build and CI files and does not remove it.
- **An extendable entry alone is arbitrary code execution, with no patch at all.** An entry that ends in `*` lets the agent choose the flags. `go test -exec <program> ...` runs a program of the agent's choice in place of the test binary, and `go vet -vettool=<program> ...` does the same for the vet tool (**documented**, from the `go` command's help; not run). The wildcard path check reads the value of such a flag as a path and says nothing about what it does: a program that already exists, found on the search path or in the repository, passes it. So `go test *` or `go vet *` in a file approves "run anything", and m8-d11's page says so next to the format. This is why the example in section 2.1 uses exact entries.
- **The code-running list (U16).** As a guard against known spellings, `FileDecider.Command` denies a command that carries any form in the table below, whatever allow entry covers it. A program is found as `splitArgv` splits the argv (`split.go:46-67`): the first element of each segment, by its base name, so `/usr/bin/git` counts as `git`. All of the forms are **documented, not run**: they come from each tool's own documentation.

  | Forms | Applies to | How an element matches |
  | --- | --- | --- |
  | `-exec`, `-execdir`, `-ok`, `-okdir`, `-vettool`, `-toolexec` | any program (`go test -exec`, `go vet -vettool`, `go build -toolexec`, `find -exec`, `-execdir`, `-ok`, `-okdir`) | one or two leading dashes; the element alone, the flag followed by `=value`, or any element that starts with the flag (a glued or quoted value; this also catches `--exec-path`, a false denial on the safe side) |
  | `--exec`, `--extcmd`, `--to-command`, `--use-compress-program`, `--checkpoint-action`, `--rsh`, `--open-files-in-pager`, `--config-env` | any program (`git rebase --exec`, `git difftool --extcmd`, `tar --to-command`, `--use-compress-program`, `--checkpoint-action=exec=...`, `rsync --rsh`, `git grep --open-files-in-pager`, `git --config-env`) | the element alone, or the flag followed by `=value` |
  | `-x` | `git` with `rebase` or `difftool` among the elements | a single-dash element holding the letter, so `-x`, `-ix` and `-xcmd` count |
  | `-O` | `git` with `grep` among the elements | the same: `-O<cmd>` and a cluster that holds `O` count |
  | `-c` | `git` | the element `-c` alone, anywhere in the segment |
  | `-I` | `tar` | the same cluster rule; the first argument after the program name in a `tar` segment is also read as a cluster, because `tar` takes its options without a dash |
  | `-e` | `rsync` | the same cluster rule (`-e`, `-e<cmd>`, `-avze`) |
  | the words `submodule foreach` and `bisect run`, in a row | `git` | the two elements next to each other |
  | the words `run`, `generate` and `tool` | `go` | any element equal to one of them |

  The list is a constant in `internal/policy` (`codeRunningForms`), tested by `TestCommandCodeRunningFlags`. **No list is complete, and this one is not a sandbox.** It covers the Go flags, `find`, and the git, tar and rsync forms named above, and nothing else. It does not cover `sed`'s `e` command and `e` flag (script text, not a flag, so no element test can tell it from any other script), `awk`'s `system()`, a `perl` or `python` one-liner, `make`, a package manager's scripts, or any other program that runs what it is told: an entry that allows such a program is as open as an entry for a shell. The general class goes into m8-d11's warning (next bullet). The cost of the list is a false denial for an element that only looks like one of these forms.
- **Any program that runs what it is told.** m8-d11's page carries this as the warning that sits next to the format: the file's author owns every entry. An entry for a program that runs code (an interpreter, a build or task runner, a package manager, `find`, `git` with a trailing `*`, `tar`, `rsync`, `sed`, `awk`) approves running whatever the agent supplies, with or without a flag from the list above. The page also carries the named limits of `paths_deny` for commands (section 2.6), among them this warning: `paths_deny` guards the paths named on the command line, not what a program reads by itself, so a repository-wide reader (`git log -p`, `git show HEAD`, `git grep x`, `git archive HEAD`) and a search of the working folder (`grep -r x` from the root) approved by an allow entry can print a denied folder.

### 2.5 `patches`

The patch decision is the interactive decision with one change: where the interactive policy would ask, the file denies. It runs, in this order, and the first failure is the denial:

1. `[patches]` absent, or `level = "ask"`: deny. The reason says no patch is approved by the file.
2. The App's checks (section 8.2): the context is live, this Kirsch holds the workspace lock, no stricter agent profile is in use.
3. `describePatch` must succeed and `patch.CheckDistinctPaths` over the resolved paths must pass, as in `decidePatch` (`patch_level.go:432-439`). A path that cannot be resolved, a file that cannot be counted, a binary or oversize file, or two changes that share a file by the filesystem's answer is a denial.
4. `paths_deny` is matched against every spelling of every file: the path, a rename's old path and each alias. Any match is a denial. The match is the union of the glob as written and the glob after `pathkey.Key`, as `matchesAskPath` does (`patch.go:410-421`), so case and Unicode-normalisation variants are denied too. A deny list is widened by keying, never narrowed.
5. `policy.ForPatch` is called over a policy built from: the file's level; `AutoPaths` = the file's `patches.paths`; `AskPaths` = the config's effective `patch_ask_paths` (`config.go:309-311`) with the built-in build and CI list added by `WithPatchRules` (`patch.go:154-173`, `:209-219`); `AutoMaxLines` = the file's `max_lines`. Only `DecisionAllow` approves. `ForPatch` already denies at every level a mode change, a path under `.kirsch` or `.git`, a path in the ask list, a path outside the auto paths, a patch past the line cap, two changes to one path, an empty file list, an unknown operation, and any operation the level does not cover: `edits` covers a modify, `files` a modify and a create, `all` adds a delete and a rename (`patch.go:259-286`, `:321-353`).

Two traps the build must not fall into, and tests pin:

- **`patches.paths` is required, never "the whole workspace".** `WithPatchRules` and `matchesAutoPath` treat an empty list as the whole workspace (`patch.go:205-219`, `:429-432`). The file never passes an empty list: the parser refuses a level above `ask` with no paths, and the decider denies before `ForPatch` if the list is empty anyway. To approve the whole workspace the operator writes `paths = ["**"]`. A glob with no `/` matches only a root-level name (`patch.go:454-455`), so `*.go` means root files; `**/*.go` is the nested form.
- **The ask list is a denial, not a deferral.** The built-in list (`Makefile`, `go.mod`, `package.json`, `.github/**`, `scripts/**` and the rest, `patch.go:154-173`) and the config's own entries hold a patch back for a person. With no person it is a denial. No key drops a built-in entry (decision D-patch-open-points, `plan/PROGRESS.md:1162`); the file inherits that. An operator who needs the agent to edit a build file does it in the TUI.

What is replaced and what is kept, in one rule (U7): **a setting that makes something approved without a person is replaced by the file; a setting that makes something refused or held back is kept.**

| `[policy]` setting | In a headless run with a file |
| --- | --- |
| `allow`, trusted project `allow` | ignored; `commands.allow` replaces them |
| `patch_approval` | ignored; `patches.level` replaces it |
| `patch_auto_paths` | ignored; `patches.paths` replaces it |
| `patch_auto_max_lines` | ignored; `patches.max_lines` replaces it |
| `require_approval_for_commands`, `require_approval_for_patches`, `allow_session_scoped_grants` | ignored (the strict flags of `agent_profile.go:101-109` stay) |
| `deny`, global and project | kept; applied before the file's own entries |
| `patch_ask_paths`, global and project, and the built-in list | kept; a patch they hold back is denied |
| the path denylist, `.kirsch/`, shells and runners | kept; they are refused before a request exists, or cannot be allowed |

### 2.6 `paths_deny`

`paths_deny` is checked first for a patch (section 2.5, step 4) and for every command. **For a command there is one rule: every element of `argv`, and the working folder, is tried, whatever allow entry covers it and whether any does.** It is not part of the wildcard path check (section 2.4). A hit on any of them denies the command.

The globs are matched from the workspace root (`matchGlob`, `patch.go:448-462`): `secrets/**` is the root `secrets` folder only, and `**/secrets/**` is the form that also matches a nested one. `secrets/**` does not match `secrets` itself, and neither does `**/secrets/**` (`patch.go:453-454`: a trailing `**` matches one or more segments). So a glob match alone misses the most obvious command forms (`grep -r x secrets`, `grep -r x a/secrets`, `tar czf o.tgz secrets`, a working folder of `secrets` with `grep -r x .`). The rule therefore has three tests, each applied to every spelling of the word (below), and **each made in two forms, as written and keyed**.

For a glob `g`, its **folder root** is its leading segments up to the first one that holds `*`, `?` or `[` (`secrets/**` gives `secrets`; `a/b/*.pem` gives `a/b`; `**/*.pem` gives none; a glob with no wildcard, `secrets/key`, gives the whole path). A candidate `c` (a cleaned, slash-separated path relative to the root) is denied when any of these holds:

1. **Match.** `g` matches `c`, as a patch path is matched in section 2.5, step 4.
2. **Names the folder, or lies inside it.** Either of two forms denies. (a) `c` equals the folder root of `g` or lies below it: `secrets` and `secrets/old` are denied for `secrets/**`. (b) **The reach test**, which a glob with no folder root needs, because it has no form (a): a path strictly below `c` can match `g`. It is a segment-prefix match of `g` against `c` that handles `**`, with two conditions. First, the last segment of `c` is matched by an ordinary segment of `g` and is never absorbed by a `**`. Second, `c` is anchored: at least one segment of `g` that matched it is not only `*` characters. `secrets` and `a/secrets` are denied for `**/secrets/**`, for `**/secrets/*.pem` (through `secrets/k.pem`) and for `**/secrets/*/**` (through `secrets/old/x`), and `secrets/old` is denied for the last of them. The first condition keeps `**/secrets/**` from reaching every folder through `x/secrets/y`, which would deny every command. The second keeps `*/secrets/**` from reaching every one-segment word through `*`. A real prefix test replaces an earlier probe (a path `c/x`, the name `x` standing for "anything"): the probe missed any glob that cannot match at that depth (`**/secrets/*/**`, `**/secrets/*.pem`), and it matched for every word under `**/x*`, `**/?` or `**/*`, which denied every argument. The root `.` is governed by test 3 alone: tests 1 and 2 are not applied to it, because it is a place and not a name, and a glob such as `**/?` matches the text `.`. What the reach test leaves is a stated limit (below).
3. **Holds the folder.** `c` is the root `.`, or a proper ancestor of the folder root of `g`. `.` and `a` are denied for `secrets/**` and `a/b/*.pem`, so `grep -r x .` is denied. A glob with no folder root (`**/*.pem`) adds no such case, because every folder might hold a match: `grep -r x .` is not caught by it, and neither is a folder that merely holds a denied folder (`a` for `**/secrets/**`), which is a stated limit and the reason to write a root folder where one exists.

**Keyed comparison, in all three tests.** On a case-insensitive volume such as APFS the filesystem treats `secrets`, `SECRETS` and `Secrets` as one folder, and an NFD spelling of an accented name as the NFC one. The resolved spelling does not help: `resolveWithin` joins each segment as the caller typed it (`workspace.go:237`), so it returns the caller's case and not the case on disk. So each test is the union of two comparisons, and a hit in either denies: the text as written, and both sides passed through `pathkey.Key`, which is the glob (as in test 1, `matchesAskPath`, `patch.go:410-421`), the **folder root** of the glob (tests 2 and 3) and the candidate, each as a whole path; the reach test of 2 reads the keyed glob against the keyed candidate. Keying only widens a deny list, never narrows it. So `grep -r x SECRETS`, `tar czf o.tgz Secrets` and a working folder of `SECRETS` are denied for `secrets/**`, and so are their NFD variants for a folder root with an accented name.

The candidates for one element `w` are its **spellings**, and all of them are tried:

- `path.Clean(w)` when `w` is relative, and the same joined to `cwd` when `cwd` is not the root; both are tried, because a program reads a relative word from where it runs (`match.go:9-23`);
- for an absolute `w`, the part under the workspace root, tried with the root as given and the canonical root, as `workspacePathCheck` does (`agent_profile.go:191-201`);
- **the parts of a word that carry a path inside other text.** Besides the whole word, these are tried, each spelled by the same rules: the part after **each** `=`, `:` and `@` in the word (`--out=secrets/x`, `dd if=secrets/key`, `git show HEAD:secrets/key`, `git show :secrets/key`, `curl -d @secrets/key`, `--data=@secrets/key`); and the word without a two-character `-X` prefix, a single dash and one other character (`-Csecrets`, `-fsecrets/key`, `-osecrets/x`), tried for the whole word and for each part above. The git forms read a blob from history whatever the working tree holds. The cost is a false denial for an argument whose text after one of those characters happens to match a glob, and for a `-X` strip remainder that equals an ancestor of a folder root, which test 3 denies: `ls -la` under `a/b/*.pem` leaves `a` and is denied (`TestCommandPathsDenyFolderForms` pins it);
- **An empty part is not a candidate.** `path.Clean("")` is `.`, and `.` is the root, which test 3 denies. A part that is empty must therefore be skipped, never cleaned: the text after a trailing `=`, `:` or `@` (`--pretty=format:`, `git log @`, a word that is only `=`, `:` or `@`), and the remainder of a `-X` prefix strip that is empty (`-v`, `-r`, `-l`, `--`). The whole word is still tried: `--` and `-v` clean to themselves and match nothing, for a glob that does not match the word itself (`**` and `**/*` match every word). A part that is not empty is a candidate even when it is odd (`-C.` leaves the part `.`, which names the root and is denied by test 3, as the word `.` is; `--stat` leaves `stat`, a false denial only when a glob matches the name `stat`). A word that names no path, and cannot, so never denies by itself: `go test -v ./...`, `ls -l`, `git log -p`, `git diff --stat`, `git checkout -- f` and `go test ./... -- -flag`. An absolute word that is exactly the workspace root is the root `.` and is a candidate, as the word `.` is;
- **the resolved spelling.** A patch is matched through its resolved alias as well, so a workspace link `alias -> secrets` is caught (`patchPathSpellings`, `patch_level.go:370-390`). A command word gets the same: the App resolves each spelling through `Workspace.Resolve` (symlinks followed, the same call `patchPathSpellings` makes, `patch_level.go:378`) and adds the workspace-relative result when it differs. An absolute word that lies outside both roots is resolved through its nearest existing ancestor (as `existingAncestor` does, `trust.go:92-113`) and is tried again when the result lies under a root; otherwise it names nothing in the workspace and is not a candidate.

**A folder above the workspace is denied.** When `paths_deny` holds at least one entry, an absolute word, or an absolute part of a word listed above, that is a proper ancestor of either root (the given root or the canonical one, the filesystem root `/` included) is denied, for every glob, whether or not it has a folder root. Such a folder holds the workspace, and so every denied folder in it. No other rule sees it: it lies outside both roots, so it is never a candidate, and `-C/abs/parent` or `--directory=/abs/parent` would otherwise be resolved whole as a relative path that does not exist and pass (`workspace.go:240-248`). Example: `tar -czf o.tgz -C/abs/parent ws`, under an extendable `tar` entry, would archive `secrets/`. The root itself is not a proper ancestor and is the candidate `.` (test 3 governs it); a sibling folder and a longer name that only shares a prefix are not ancestors. Cost: a false denial for any command that names a folder above the workspace, such as `ls /` or `ls /abs/parent`, when a file sets `paths_deny`.

**A `..` part is denied outright.** When `paths_deny` holds at least one entry, a word, any part of it listed above, or a working folder that has a `..` component anywhere is denied, and no cleaning is tried. Both `path.Clean` and `Workspace.Resolve` clean a path as text before they walk the disk (`workspace.go:166`), so with a workspace link `alias -> secrets/sub` the word `alias/../key` becomes `key` in every spelling here, while the program follows `alias` first and reads `secrets/key`. The code already closes this gap for the wildcard check by failing every word that has a `..` part (`agent_profile.go:148-152`, `:178`), and `paths_deny` takes the same rule. The alternative, resolving one component at a time on disk, is left out because the plain rule is shorter to read and to test. Cost: a false denial for `ls ..` or `go test ../x/...` when a file sets `paths_deny`. For the working folder the clause guards a raw cwd only: `run_command` passes `filepath.Clean(in.Cwd)` to the policy (`internal/tool/run_command.go:160`), so a cwd of `a/..` reaches the decider as `.`. The clause protects a caller of the decider that does not clean first, and the words are where it matters end to end.

**Where a word cannot be placed with certainty, the command is denied.** The App's resolver reports "cannot place" for any error that is not a plain "does not exist" (a link cycle, a read error, a path the workspace refuses), and `FileDecider.Command` denies on it. A word that does not exist is placed by its cleaned spelling alone: `resolveWithin` appends a missing tail (`internal/workspace/workspace.go:240-248`), as for a patch that creates a file.

**The working folder is a candidate in its own right**, by all three tests, in every spelling (as given, keyed and resolved), with one exception: **test 3 is not applied when the working folder as given is the root** (`.` or empty). A command that runs inside `secrets`, inside a folder `paths_deny` covers, or inside a folder that holds one (cwd `a` for `a/b/*.pem`) is denied. The exception exists because the usual working folder is the root and every command would be denied whenever any glob has a folder root. A working folder that is a link to the root (`up -> .`) is not the root as given, so test 3 applies to its resolved spelling `.` and denies. The words are still tested by 3, so `grep -r x .` from the root is denied (U17).

A word is read as a path whatever it looks like: `id_rsa` is a path to `cat`. The cost is a false denial (an argument that is only text and happens to match a glob, or a `.` where a glob has a folder root), which is the safe side of the error. `go test ./...` is not hit by test 3: `./...` cleans to `...`, which is not an ancestor of anything.

Known limits, stated plainly (the deny entry of amendment 115 (5) has the same shape, `kirsch-plan.md:1556`). `paths_deny` for commands guards the paths an argument names, in the forms above. It is a guard against the obvious forms, not a sandbox. Named, so that m8-d11's page can carry each:

- **A program that opens paths on its own.** `go test ./...` can read any file; a build tool can follow a link the workspace holds; a program reads its own configuration, an include file or a path named inside a file it was given. No argument names those paths.
- **A program that reads paths no word names.** `paths_deny` guards the paths named on the command line, not what a program reads by itself. Two kinds:
  - *The implicit working folder from the root.* A program that searches the working folder when it is given no path word (`rg x`, `grep -r x`, `find -name k`, `du -a`, `ls -R`) is approved from a working folder that is the root, even when a glob has a folder root. Test 3 is not applied to the root as a working folder (above), and no word names the folder. From any other working folder that holds a denied folder, it is denied, for a glob with a folder root (cwd `a` for `a/b/*.pem`). For a glob with no folder root, it is approved from any working folder that merely holds a denied folder: under `**/secrets/**`, a cwd of `a` that holds `a/secrets` is not denied, and only a cwd that is the folder or inside it (`a/secrets`) is.
  - *Repository-wide readers.* A program that reads the whole repository whatever its working folder, with no path word, is approved from any working folder: `git log -p`, `git show HEAD`, `git diff HEAD~5`, `git grep x`, `git archive HEAD`, `git stash show -p`. They print the contents and history of a denied folder. No git-specific rule is added; an entry that allows such a command approves what it prints.
- **A path inside a word in another form.** Only the parts after `=`, `:` and `@` and after a two-character `-X` prefix are read. A path after any other separator, a path built by the program from parts, a glob the program expands itself (a pathspec such as `:(top)secrets` or `sec*` given to `git`) and a longer glued option are not.
- **A glob with no folder root** (`**/*.pem`, `**/secrets/**`, `*/secrets/**`) is not caught by test 3, and the reach test of test 2 names only a folder that an ordinary, constraining segment of the glob names. The class left open is "a folder that holds a folder or a file the glob matches, with nothing in the glob that names the folder itself": `grep -r x .` and `grep -r x a` under `**/secrets/**` read `a/secrets`, and so does `grep -r x a` under `*/secrets/**`. The folder `secrets` and `a/secrets` are named and denied. The path itself (`secrets/k.pem`) is always denied by test 1. The reason to write a folder root, where one exists, is that it closes this class.

For patches the rule is exact, because a patch names every file it touches.

### 2.7 Same format, same matcher

| File key | `[policy]` key | Parser | Matcher |
| --- | --- | --- | --- |
| `commands.allow` | `allow` | `ParseAllow` | `ForCommandIn`, allowlist |
| `commands.deny` | `deny` | `ParseDeny` | `ForCommandIn`, deny |
| `patches.level` | `patch_approval` | `ParsePatchLevel` | `ForPatch` |
| `patches.paths` | `patch_auto_paths` | `ParsePatchGlobs` | `ForPatch`, auto paths |
| `patches.max_lines` | `patch_auto_max_lines` | range 1 to 10000, tied to `config/patch.go:24` by a test | `ForPatch` |
| `paths_deny` | none (new) | `ParsePatchGlobs` | the glob matcher of `patch_ask_paths`, section 2.6 |

No second parser or matcher is written. The two differences from the interactive reading, a required `paths` and the ask list as a denial, are the two places where an empty value or a question would otherwise mean "allow" (section 2.5).

## 3. Deny by default, and what a bad file does

### 3.1 At start: refuse to run, exit 1

Every one of these stops `kirsch run` before the model is contacted, writes `kirsch run: approval file: <reason>` to standard error and exits 1 (`run.go:20-21`: 1 is "any other failure (usage, config, ...)"):

- `--approve` given twice, or with an empty value;
- the path is missing, unreadable, a directory, a symlink, a device, a pipe or another file that is not a regular one;
- the file lies inside the workspace, inside a folder that holds a repository marker, or inside a folder named `.kirsch` (section 5.1), and the workspace root must exist when the check runs (section 5.1, order);
- the file is larger than 64 KiB, is not valid UTF-8, or holds a NUL byte;
- the file is not valid TOML, holds an unknown key, a wrong type, a value out of range, a refused entry, a list over its limit, or approves nothing (section 2.2);
- an agent profile with a stricter preset is in use (section 4).

The error names the key and, for a TOML syntax error, the line the library reports. It never prints the file's content.

**Why refuse and not start with every request denied.** Both are restrictive; refusing is clearer and safer, for three reasons.

1. All or nothing. A parser that kept what it understood and dropped the rest would run with half a policy, and a dropped deny entry widens the rule (the config's own history, D-deny-refused-notice). There is no partial result.
2. The signal is distinguishable. A run that starts with everything denied spends model budget and ends in exit 4, which a harness cannot tell from a real denial. Exit 1 with an `approval file` message says the operator's input was wrong, before any cost.
3. It matches how the project treats other security inputs that fail loud: a global `deny` of the wrong type is a load error (D-deny-refused-notice, `plan/PROGRESS.md:1153`).

The choice for a harness is exit 1 for "fix the file" and exit 4 for "the agent asked for something the file does not allow".

### 3.2 During the run: a denial, exit 4

- A request the file does not answer is denied: an unlisted command, a patch outside the rules, a loop, a request of any other kind. The tool gets the same result as when a person says no (`command rejected`, `patch rejected`, `run_command.go:174-175`, `apply_patch.go:183-189`).
- A request whose answer cannot be computed is denied: the context is done, a path cannot be resolved, a count fails, or the answer function panics (it recovers and denies; the tool goroutine must not crash the run).
- **An approval is never unrecorded.** An approval is returned only after its `approval_granted` line is queued. Where it cannot be queued, the answer is a denial. `jsonfe.Decide` already has four ways of failing to write the `approval_denied` line (`jsonfe.go:699-725`), and each has a matching rule for a grant: (1) the frontend is closed or the ID was never seen (an orphan): denied, no line; (2) the writer is latched or `session_ended` is queued: denied, the line counted as lost; (3) the line cannot be encoded: the frontend latches, denied; (4) the control lane is full: the frontend latches, denied. The denial carries source `decider` and the reason `approval not recorded: <which>`. The App also enforces the rule (section 8.1), so a frontend that returns allow-once without the answer's allow is overruled.
- Each denial writes an `approval_denied` line (section 7), and the run ends with exit 4 when no code of higher rank applies: 5 provider, 3 budget and 2 max turns outrank 4 (`run_observe.go:306-321`), and a signal outranks everything (`run_driver.go:168-171`).
- **With a file loaded, every refused approval counts toward exit 4, whatever source refused it** (U14). That includes a command a config deny entry refuses (`run_command.go:160-163`), a command whose working folder or a patch whose path the workspace refuses by policy (the denylist or containment, `run_command.go:152-155`, `apply_patch.go:140-153`), and any other refusal made before an approval is asked. The operator wrote the file to say what may run; a harness reading exit 0 would take a run in which the agent was refused as one in which nothing was. A malformed input, or a path that merely does not exist, is not an approval refusal and does not count. The way it is counted is in section 8.4. **A run without a file keeps m8-d2's behaviour exactly**: only a denial inside `Decide` counts.
- The file is read once. Nothing re-reads it, and a change on disk after start has no effect on the run.

## 4. How the file combines with config, trust, agent profiles and `--agent`

The rule: **a deny from any source wins, and the file never widens what config refuses.**

| Source | Effect on a headless run with a file |
| --- | --- |
| Config `[policy] deny`, global and project | Applied twice: by the App's own policy before approval is asked (`run_command.go:160-163`), and again inside the file's matcher. A command a config deny entry matches is refused whatever the file allows. Project deny entries apply without trust (`config.go:335-340`). |
| Config `patch_ask_paths` and the built-in list | Applied as denials (section 2.5, step 5). |
| Path denylist, `.kirsch/`, outside-workspace paths | Refused before a request exists (`workspace.go:155`, `:329`). The file cannot approve them. |
| Config allow entries, patch level, auto paths, size cap, `require_approval_*`, grants | Ignored in a headless run (m8-d1 and section 2.5). The file is the only source of approval. |
| Project trust (`kirsch trust`) | Irrelevant to the file. A project's trusted `allow` entries do not approve anything in a headless run, trusted or not. The file is not a covered project file (amendment 116 (3), `kirsch-plan.md:1581`) and nothing in a project config can name, enable or change it: there is no config key and no environment variable for it. |
| `--agent` | A profile only tightens. A profile with the `careful` or `read-only` preset (`strictPolicy`, `agent_profile.go:248-250`) asks for every approval, and in a headless run asking would be answered by the file. The restrictive reading is that a profile that asks for everything must not be turned into approving anything. `--approve` with such a profile stops the start with exit 1: `--approve cannot be used with agent "<name>", which asks for every approval`. The decision-time check denies too, in case the profile is changed some other way (U4). The `default` preset and `none` change nothing. A `read-only` profile also removes the tools that change files or run commands, so no request exists. |
| The workspace lock | `lockForcesAsk` true (another Kirsch holds the lock, the lock could not be taken, or it is not yet taken): the file approves nothing, patch or command, and denies with the reason `lockForcesAsk` gives (`patch_level.go:114-124`; `kirsch-plan.md:466` says a second instance approves "every patch and command individually", so the file follows the wider wording; U5). |

## 5. Where the file may live, and how its path is read

### 5.1 The rules

- **Source.** The path comes from `--approve <path>` and from nowhere else: no default path, no discovery in the workspace, no environment variable, no config key.
- **Relative to the current folder of the process**, as `--task-file` is (`run.go:172`). It is not relative to the workspace, which `--workspace` and a later `--worktree` choose.
- **The location rule: outside the workspace, outside every repository checkout, outside every `.kirsch` folder.** After the path is made absolute and its symlinks are resolved (the nearest-existing-ancestor resolution of `existingAncestor`, `trust.go:92-113`), the walk goes from the file's folder up to the filesystem root, and the file is refused when **any** folder on the way meets one of three tests:
  1. **It is the workspace root.** The test is by file identity, not by comparing path text: `dataRootInsideWorkspace` stats the workspace and each ancestor and compares them with `os.SameFile` (`trust.go:129-152`), so another case or Unicode spelling on a case-insensitive volume, or a link, counts. The build reuses that function for this test (or renames it in one mechanical edit).
  2. **It holds a repository marker.** One `Lstat` per folder for each name on this list: `.git`, `.hg` (Mercurial), `.svn` (Subversion), `.fslckout` and `_FOSSIL_` (Fossil), `.bzr` (Bazaar), `.pijul` (Pijul), `.sl` (Sapling) and `.jj` (Jujutsu, which includes a secondary `jj workspace add` workspace and a repository that is not colocated with git). The marker names are **documented, not run**, taken from each tool's documentation. The entry is a folder, a file (a linked git worktree's pointer) or a link; any of them counts, and an error other than "does not exist" refuses the file. The list is a constant in the loader and `TestApproveFileRepositoryMarkers` runs every name. **The entry is never opened, read or parsed, and no `git` or other version-control command is run.** This is how the repository top level of the workspace, and the main checkout when the workspace is a linked worktree, are found without running repository-controlled code (`git` would read the repository's own config, which can name programs to run) and without reading a pointer the repository controls and could make lie. Each checkout has its own `.git` folder, which is a real folder whatever a linked worktree's pointer file says, so the main checkout is refused because it is itself a checkout, found from the file's side and not by following a pointer from the workspace. A repository that holds the workspace one or more folders down (`--workspace repo/sub`), a nested repository and a worktree under `.kirsch/worktrees` are all refused for the same reason.
  3. **Its name is `.kirsch`.** Compared through `pathkey.Key`, so case and Unicode spellings count (the same function `matchesAskPath` uses, `patch.go:411`). A `.kirsch` folder holds content the repository supplies (project config, commands and agents; amendment 116 (3), `kirsch-plan.md:1581`), wherever it sits.

  The cost is that the file lives in a plain folder: not in the repository it governs, not in any other checkout, not under a `.kirsch` folder. A file kept in a dotfiles repository that has a marker on the list is refused; the operator copies it out (U2). Each test errs toward refusing: a stat error on the way refuses the file.

  **Limit, stated plainly: the rule recognises a checkout by its marker, and a working tree can lack one.** Three cases carry no marker the rule can see: a git working tree whose `.git` entry sits elsewhere (`core.worktree` or `--work-tree` layouts, such as a bare-repository dotfiles setup), a project unpacked from an archive with no version control at all, and a version-control system not on the list. With `--workspace <top>/sub` in any of them, a file elsewhere under `<top>` but outside `.kirsch` is accepted. A file kept in a bare-repository dotfiles folder is accepted for the same reason. The operator keeps the file in a folder that no run works in (the advice of section 5.2, row 3), and m8-d11's page says so.
- **Order: the location check runs after the workspace root exists.** The workspace test stats the workspace first and returns an error when it cannot (`trust.go:130`), and every error on the way refuses the file, so a root that does not exist yet makes the run exit 1. Under `--worktree` (m8-d5) the worktree must therefore be created before the loader runs. m8-d5 must keep that order and must not move the loader earlier or skip the check to make a missing root pass. The cost is that a refused file can leave a created worktree behind, which m8-d5 reports or removes; it is not a reason to reorder.
- **A plain file, not a link.** The final component is checked with `Lstat`: a symlink, directory, pipe, device or socket is refused (the project-config rule, amendment 116 (4), `kirsch-plan.md:1582`).
- **One bounded read of the open file.** The file is opened read only, without following a link, and without blocking (`O_RDONLY|O_NONBLOCK|O_NOFOLLOW`; the first two are what `countFileLines` already relies on, `patch_level.go:336`). The opened file is `fstat`ed: it must be regular and the same file (`os.SameFile`) as the `Lstat` result, so a swap between the two is refused, and where the platform reports a link count (`syscall.Stat_t`) it must be 1, so a hard link that puts the same file inside a checkout under another name is refused (the folder walk cannot see a second name). **The location walk runs after that**, on the path of the file just opened: its resolved path is `Lstat`ed again and must be the same file as the open handle, so the folders walked are the folders of the file that is read, and a move between the walk and the open is refused. It is read through a limit of 64 KiB plus one byte. The bytes are checked for UTF-8 and NUL, hashed with SHA-256, parsed, and never read again.
- **Kept in memory only.** Section 3.2.

### 5.2 Classes of bypass

The risk this section answers: a repository the run is pointed at must not be able to approve its own commands.

| Class | How it is closed |
| --- | --- |
| The repository ships the file and the operator points at it unreviewed | The file is refused when it is inside the workspace, inside any folder that holds a repository marker (a `.git` entry or the marker of Mercurial, Subversion, Fossil, Bazaar, Pijul, Sapling or Jujutsu; the workspace's repository, a nested one, and the main checkout when the workspace is a linked worktree) or inside any `.kirsch` folder (section 5.1). Whatever one of those repositories can commit or pull into a checkout is therefore never read. **Not closed, stated as a limit:** a working tree with no marker the rule can see (a `core.worktree` or `--work-tree` layout, an archive unpacked with no version control, a system not on the list). A file the repository supplies must be copied out of it by a person. No discovery exists to find it. |
| The agent edits the file during the run | The file is outside the workspace, which the file tools cannot reach (`workspace.go:155`), outside every checkout and `.kirsch` folder, and it is held in memory from the one read. |
| An approved command edits the file and the next run reads the edit | **Not closed**, stated as a limit: Kirsch is not a sandbox (section 2.4). An allowed command can write anywhere its user can. What the location rule does is keep the file out of every folder the run works in by design: the workspace, its repository and its `.kirsch` folders. The start notice carries the file's SHA-256 so a harness log records what governed the run, and m8-d11's docs tell the operator to keep the file read-only and in a folder no run writes. |
| A hard link that gives the same file a second name inside a checkout | The link count of the open file must be 1 where the platform reports it (section 5.1). |
| A symlink as the file, or as a folder above it, that leads into the workspace or a checkout | A symlink file is refused; a symlinked folder is resolved and the walk then runs over the real path, so the workspace, the repository marker or the `.kirsch` folder above it is found. |
| A different spelling of the workspace on a case-insensitive volume | The workspace test compares device and inode, not text; the `.kirsch` test compares keyed names. |
| A swap between the check and the read | `Lstat`, then one open with no link following, then `fstat` and `os.SameFile` on the open file, then the location walk over the path re-checked against that handle; one read of that handle. |
| A pipe or device that blocks the open or the read | `O_NONBLOCK` on the open and a regular-file check on the handle. |
| A very large file or list | The 64 KiB, 256 and 512 limits, checked before and during parsing. |
| An ambient source, such as a variable, a project key or a second flag | None exists. A repeated `--approve` is refused rather than letting the last one win. |

### 5.3 The acceptance line

`milestone-8.md:48` runs `kirsch run --json --approve .kirsch/policy.toml --worktree t1 ...`. **As written, the line is incompatible with the location rule, with or without `--worktree`.** The reasons:

- With `--worktree` (m8-d5, `milestone-8.md:37`) the workspace root becomes `.kirsch/worktrees/t1`, which sits inside the main checkout of the same repository. `.kirsch/policy.toml`, read from the repository root the command is run in, is therefore not inside the workspace, and an identity check against the workspace root alone would pass it. It would still be inside the main checkout and inside a `.kirsch` folder, and the repository can write to both: a file committed to the repository, or pulled into it, would be read, and the repository could supply its own approvals. That is the bypass of section 5.2, row 1, left open. The location rule (section 5.1, tests 2 and 3) refuses the file.
- It also contradicts the advice of row 3 to keep the file out of every folder a run writes: the line puts it two folders above the worktree.
- Without `--worktree`, the same path is inside the workspace and is refused by test 1.

So the line, as written, exits 1. This note does not edit `milestone-8.md`. U18 puts the line to the operator, with the restrictive default: the line is changed at m8-d12 (the acceptance run) to name a path outside the repository, for example `--approve <policy-dir>/t1.toml`. The other way out is to relax the rule for `.kirsch/policy.toml`, which reopens the bypass; if the operator chooses it, row 1 of the bypass table is not closed and the file would join the trust manifest of amendment 116 (U2's alternative).

## 6. Grants

Session grants stay off, and the file cannot return one.

- The strict flags set `AllowSessionGrants` false (`agent_profile.go:101-109`), so `Policy.Grant` refuses (`policy.go:293-295`) and `Resolve` downgrades a session answer to allow-once with a notice (`app.go:4317-4329`; m8-d1 recorded the choice, `m8-d1-headless-driver-design.md:1545-1555`). m8-d3 keeps it.
- The file's answer type has no session value. `jsonfe.Decide` passes through `ApprovalOnce` only; `ApprovalSession` and any other value are denials (section 8.1).
- Why: a grant is a literal prefix that always extends (`policy.go:246`). Approving `make build` once would then approve `make build anything` for the rest of the run, which turns a one-line rule into an open one. The file already has a way to say "any extension": a trailing `*`.

## 7. The approval origin and the event lines

- **The decision.** `event.ApprovalDecision` gains one field, `Reason string`; `Source` stays (`internal/event/frontend.go:68-86`). The file's answers carry `Source` `policy-file`. With no file, `jsonfe` answers with `decider` and the existing reason, as today (`jsonfe.go:63-66`). This is the origin that M8.5 reads (A2, `milestone-8.5-hooks.md:481`; `patch_applied` and `command_finished` fields at `:290` and `:294`). m8-d3 puts the origin into the decision and into the lines below; carrying it into the hook payloads is M8.5's change (section 11).
- **`approval_denied`** gains a `source` field next to `id` and `reason` (`internal/event/event.go:274-277`). Adding a field is not breaking (m8-d1 design section 5).
- **`approval_granted`** is a new line: `id`, `source`, `reason`, written when the verdict is allow-once, after the `approval_requested` line like the denial (U8). A consumer then reads every request followed by exactly one answer; without it, an approval is only implied by the tool lines that follow. It is a new entry in `jsonfe.Types` (`jsonfe.go:83-92`) with the schema and listing tests that go with every type.
- **Reasons**, all plain text, none quoting file content beyond an entry or glob already validated:

| Case | `source` | `reason` |
| --- | --- | --- |
| no file (every kind, loops included) | `decider` | `no approval policy (headless default)` |
| with a file: a loop, or a kind the file does not answer | `policy-file` | `not answered by the approval file: <what>` (`repeated call` for a loop). The answer is built by the App for these too (section 8.2), so the line never says no policy exists. |
| an approval whose `approval_granted` line could not be queued | `decider` | `approval not recorded: <orphan, closed, writer stopped, encode failed or lane full>` |
| command not allowed | `policy-file` | `not approved by the approval file: <the matcher's reason>` |
| command matches a deny entry | `policy-file` | `denied by the approval file: matches deny entry "<entry>"` |
| a word or the working folder matches `paths_deny` (by match, naming or holding the folder, or its resolved spelling), cannot be placed, has a `..` part, or is a folder above the workspace | `policy-file` | `denied by the approval file: "<word>" matches paths_deny "<glob>"`, or `... cannot be placed`, or `... has a ".." part, which paths_deny cannot place`, or `... is a folder above the workspace, which paths_deny cannot guard` |
| a command carries a code-running flag | `policy-file` | `denied by the approval file: "<flag>" runs a program` |
| patch not allowed | `policy-file` | `not approved by the approval file: <ForPatch's reason>` |
| the lock, a profile, a cancelled context | `policy-file` | `not approved by the approval file: <why>` |
| approved command | `policy-file` | `allowed by commands.allow` |
| approved patch | `policy-file` | `allowed by patches.level <level>` |

- **Cleaning.** Reason text goes through the same string cleaning as every other line field (m8-d1 design 3.5, `m8-d1-headless-driver-design.md:1252`); an entry cannot hold a control character in the first place (section 2.2).
- **Start notice.** One notice at start, through the existing announce route (`run.go:341-344`): `approval file loaded: <N> allow, <M> deny, patches <level>, sha256 <first 12 hex>`. The path is written to standard error only, not into the JSON stream.
- **Progress lines.** `observer.observe` says `approval requested, denied by default` for every request (`run_observe.go:235`). That is false once requests can be approved. The line becomes `approval requested: <description>`, and the observer's `Decide` adds `approval granted (<source>)` or `approval denied (<source>): <reason>` (`run_observe.go:206-217`). The observer counts a denial when the returned `Verdict` is anything other than `ApprovalOnce`, not only when it equals `ApprovalDeny` (`run_observe.go:211`), so an unknown verdict value, which the App treats as a denial, counts as one. A refusal made before an approval was asked (section 8.4) writes a progress line `approval refused (<source>): <reason>`.

## 8. How the answer reaches the frontend, and what the TUI never does

### 8.1 The seam

`event.ApprovalDecider.Decide` becomes `Decide(req ApprovalRequested, answer ApprovalDecision) ApprovalDecision`. The App computes `answer`; the frontend decides what to record. The contract:

- A frontend may keep the answer or tighten it, never loosen it. `jsonfe` returns `ApprovalOnce` only when `answer.Verdict` is `ApprovalOnce`, and a denial for everything else, `ApprovalSession` included.
- **The App enforces that rule itself and does not rely on the frontend.** In `askApproval`, after `Decide` returns, the outcome is allow-once only when **both** `answer.Verdict` and the returned `Verdict` are `ApprovalOnce`. Any other pair, including a frontend that returns allow-once for a denying answer, or `ApprovalSession` for any answer, resolves as a denial. The App computed the answer, so it can hold every frontend to it.
- The zero `ApprovalDecision` is a denial. A caller that forgets to compute an answer passes the zero value, so the default is deny. With no file loaded the zero value is the whole answer, and the recorded source is `decider`. With a file loaded the App always computes an answer, for a loop and an unknown kind too (section 8.2), so the zero value is not what is recorded then.
- The orphan rule, the seen set and the lost-request count of m8-d1 are unchanged: a request `Send` never wrote is denied and writes no line even when `answer` says allow (`jsonfe.go:693-731`, m8-d1 design 3.2).

Why a second argument and not a field of the event or a side table: an argument is checked by the compiler in every implementation (`jsonfe`, the observer in `run_observe.go`, the test stub in `internal/app/headless_test.go`), so no frontend can ignore it by accident; a field on the event would put a value that is not on the wire into the wire type, and a side table keyed by ID would be a hidden second channel (U1). The change touches every caller of `Decide` (about 25 test call sites, mechanical) and conflicts in textual terms with M8.5's use of `ApprovalDecision.Source`, which it keeps.

### 8.2 The App side

- `tool.ApprovalRequest` gains `Cwd string`; `run_command` sets it to the cleaned folder it already passes to the policy (`run_command.go:160`, `:168-173`). `app.ApprovalRequest` carries it through `RequestToolApproval` (`app.go:4401-4407`).
- **The answer is computed in one place: `askApproval`, inside the `a.hfe != nil` branch** (`app.go:4273`). The `approval` record (built at `app.go:383-387` for a loop) carries the typed operation it already has and, new, the data the decision needs: the argv and working folder of a command, the changes of a patch (`App.Request` fills it; `ApproveLoop` fills nothing, `app.go:381-393`). `askApproval` calls `a.fileAnswer(ctx, app)`, which switches on the typed operation: command, patch, and a `default` that covers `OperationUnspecified` (the loop), every other value and a record with no data, all denied with source `policy-file` and the reason of section 7. With no file set it returns the zero value. The branch becomes `v := h.Decide(msg, answer)` followed by `Resolve(id, approvalOutcomeFor(answer, v))`, where `approvalOutcomeFor` allows once only when both verdicts are `ApprovalOnce` (section 8.1). `App.Request` and `ApproveLoop` compute nothing, so 8.2 and 8.3 name the same single call site.
- `App.SetApprovalFile(f *policy.File) error` is called by the driver right after `SetHeadless` and before `AcquireLock` and the first `Submit` (`run_driver.go:195-240`), so no request can arrive before it. It returns `ErrNotHeadless` on an App that `SetHeadless` has not connected (`headless.go:36`), an error when a file is already set, and an error when a stricter agent profile is in use. `headlessApp` gains the method (`run_driver.go:20-34`).
- The answer function, `App.fileAnswer(ctx, app)`, runs the checks of sections 2.4 and 2.5 and builds the decider from: the file; `workspacePathCheck`; the roots; a `Spellings` function built on `Workspace.Resolve` for the command-word rule of section 2.6; the config's deny entries (`DenyEntries`) and ask paths (`PatchAskPaths`); and the live `lockForcesAsk`. It has a `defer recover` that denies. It never returns `ApprovalSession`.
- `kindString` is not used for the decision. A comment at `app.go:94` says why.
### 8.3 The TUI never reads the file

Four layers, each with a test:

1. **No flag.** `--approve` is defined only in `parseRunFlags` (`run.go:112-121`). The TUI's flag set (`main.go:154-188`) does not define it, so `kirsch --approve x` is a flag error and the TUI never starts.
2. **No App entry on the TUI path.** `SetApprovalFile` refuses a non-headless App, and `fileAnswer` is called only inside the `a.hfe != nil` branch of `askApproval` (`app.go:4273`), which is nil for the TUI.
3. **No import.** The arch table forbids `internal/tui` from importing `internal/policy` (new entry beside `internal/arch/imports_test.go:42-48`), and a new test, in the style of `TestJSONFrontendDepsExcludeTUI` (`imports_test.go:318-341`), asserts that `go list -deps` of `internal/tui` does not list `internal/policy`. Today the TUI reaches it through none of its dependencies, so the rule holds without a code change.
4. **One caller for the loader.** The loader lives in `cmd/kirsch/run_approve.go` and `startRun` is its only caller. A test reads the non-test Go files of `cmd/kirsch` and fails if the loader's name appears anywhere except its own file and `run.go`, so the TUI's start path in `main.go` cannot grow a second caller unnoticed.

### 8.4 Counting the refusals that never reach `Decide`

With a file loaded, a refusal made before an approval is asked still counts toward exit 4 (section 3.2). The mechanism:

- The `Approver` interface the tools call (`apply_patch.go:67`; the `Approver` field at `run_command.go:84`) gains one method, `Refused(kind string, reason string)`. `run_command` calls it where it returns `policy_denied` for a deny entry (`run_command.go:160-163`) or refuses the working folder (`:152-155`); `apply_patch` calls it where the workspace refuses a path (`:140-153`). The build reads which workspace errors are policy refusals (the denylist and containment, `workspace.go:167-190`) and which are not (a malformed path), and only the first kind calls it.
- The App counts the calls only when a file is loaded (`SetApprovalFile` sets the flag) and exposes the count. The driver adds it to `runOutcome.Denied` when it builds the final outcome (`run_observe.go:220-224`). No event line is written for these: there is no request ID to attach it to, and the tool result already reaches the stream. A progress line goes to standard error.
- A run without a file: `Refused` does nothing, the count stays zero, and m8-d2's behaviour is exactly as built.
- The change touches every implementation of `Approver`: the App and the test stubs (mechanical).

## 9. Build plan

Three coding steps, in this order, each with its own review. After each, `npm run check` passes. Nothing is reachable from the command line until step C, so A and B change no behaviour a user can see.

### 9.1 Step A: `internal/policy/file.go` and tests

New: `internal/policy/file.go`, `internal/policy/file_test.go`. No other package changes. The package gains one import, `github.com/BurntSushi/toml`, which is already a dependency (`go.mod:6`) and is the library `internal/config` decodes with. It imports no other package of ours beyond the `pathkey` it uses today.

API (each with a docblock saying what it refuses):

- `ParseFile(data []byte) (*File, error)`: pure. Applies section 2.2 to the bytes: UTF-8, NUL, size, TOML syntax, exact keys and types, every entry parser, the limits, "approves nothing". Returns a `*File` that is immutable. Every error names the key and, where the library gives one, the line.
- `(*File).Summary() FileSummary`: counts and the level, for the start notice.
- `type FileEnv struct`: `PathCheck PathCheck`, `Roots []string` (the workspace root as given and canonical), `ExtraDeny []DenyEntry` (the config's), `AskPaths []string` (the config's effective list), and `Spellings func(cwd, word string) (rels []string, ok bool)`, the App's resolver for section 2.6 (the cleaned and resolved workspace-relative spellings of a word; `ok` false means "cannot place", which denies). Like `PathCheck` it is injected, so `internal/policy` imports nothing new. A nil `Spellings` denies every path-like word while `paths_deny` holds an entry (with none, no word is read as a path).
- `(*File).Decider(env FileEnv) *FileDecider`: builds the two internal policies (a `newPolicy` over the file's allow entries with grants off, command approval on, the config's and the file's deny entries, and the injected path check unchanged (`paths_deny` is not added to it, section 2.4); a second policy for `ForPatch` with the rules of section 2.5).
- `(*FileDecider).Command(cwd string, argv []string) FileAnswer` and `(*FileDecider).Patch(desc PatchDescription) FileAnswer`.
- `type FileAnswer struct { Allow bool; Reason string }`. There is no session value and no "ask": the zero value is a denial.
- The range of `max_lines` is an exported constant, tied to `config/patch.go:24` by a test in `internal/config`.

`internal/policy` stays free of other internal imports apart from `pathkey`.

### 9.2 Step B: the seam, the tool, the App and the observer

Files: `internal/event/frontend.go` (the `Decide` signature, `ApprovalDecision.Reason`), `internal/event/event.go` (`ApprovalDenied.Source`, `ApprovalGranted`), `internal/jsonfe/jsonfe.go` (`Decide`, `Types`), `internal/tool/run_command.go` and `internal/tool/apply_patch.go` (`Cwd` on `ApprovalRequest`; the `Refused` method of section 8.4), `internal/app/app.go` (`Request`, `askApproval`, a comment at `kindString`), `internal/app/headless.go` (`approvalOutcomeFor` takes the answer too, `headless.go:96-107`), new `internal/app/approval_file.go` (`SetApprovalFile`, `fileAnswer`, the refusal count), `internal/app/headless.go` and `agent_profile.go` and `patch_level.go` (stale comments), `cmd/kirsch/run_driver.go` (`headlessApp`), `cmd/kirsch/run_observe.go` (`Decide`, progress lines), and the test files that call `Decide`. The `Decide` call sites are listed by `grep -rn 'Decide(' internal cmd`.

Nothing in this step reads a file from disk or adds a flag. The driver does not yet call `SetApprovalFile`, so every behaviour a run has is unchanged apart from the stale strings.

### 9.3 Step C: `--approve`, the loader and the arch rule

Files: `cmd/kirsch/run.go` (the flag, the usage text, the file comment), new `cmd/kirsch/run_approve.go` (the loader of section 5), `cmd/kirsch/run_driver.go` (call `SetApprovalFile` after `SetHeadless`, announce the notice), `internal/arch/imports_test.go` (the two rules of 8.3), `plan/spec/kirsch-plan.md` (one amendment, below), and the tests. A repeated `--approve` is refused through a flag value type that counts its calls.

**Order.** The driver calls the loader only after the workspace root exists, because the location check stats it first (section 5.1, `trust.go:130`). m8-d5 creates the worktree and must keep the worktree before the loader. A test pins the loader's refusal of a missing root (`TestApproveFileNeedsAnExistingWorkspace`, section 10.3).

Plan text: one amendment in `plan/spec/kirsch-plan.md` recording the format, the replace-and-keep rule, the loader and location rules and the open questions U1 to U19. **The merge step assigns the amendment number** (the next free one, as PR #46 and m8-d6 also take theirs); the build leaves it as a placeholder and does not pick one. The amendment text marks the m8-d1 sentence "m8-d3 changes only `Decide`" (`m8-d1-headless-driver-design.md:930`) as superseded: `Decide` takes the App's answer (section 8.1). Amendment 115 (8) is left as written. `plan/PROGRESS.md` is updated by the tracker step after the merge, not by this deliverable's branch. No master-checklist tick (ADR 0009).

### 9.4 Docs

`doc/` pages belong to m8-d11 (`milestone-8.md:43`). I checked what a coverage test would require for this deliverable, and nothing does:

- `internal/tui/slash_coverage_test.go` (`TestSlashCoverage_UsagePageDocumentsEveryCommand`, `:144`) is about slash commands. m8-d3 adds none.
- `internal/config/key_coverage_test.go` (`TestKeyCoverage_PageDocumentsEveryKey`, `:215`) derives its list from the `Config` struct and the provider decoder. The file's keys are not config keys, so it does not see them. This is also why the file's keys are not added to `[policy]`.
- No test requires a flag to be in `doc/`; `doc/` does not mention `kirsch run` at all today. The one text test that reads the usage is `run_test.go:255`, which lists the flags `runUsageText` must contain. The build adds `--approve` to both.

So the build touches nothing under `doc/`. m8-d11 documents the file, its two warnings (section 2.4) and the location rule.

## 10. Test plan

Fail-closed cases come first in each table. Every test uses temporary folders only.

### 10.1 Step A (`internal/policy/file_test.go`)

| Test | What it proves |
| --- | --- |
| `TestParseFileRefuses` | A table, each row an error naming its key: empty bytes; only comments; unknown top-level key (`allow`, `commit`, `version`); unknown key under `[patches]` and under `[commands]`; `Level` and `PATCHES` in the wrong case; `level` an integer; `paths` a string; `max_lines` as `200.0`, `"200"`, `0`, `-1`, `10001`; `allow` a string, an array holding an integer; `paths_deny = [1]`; `level` as `"ALL"`, `"auto"`, `""`; `[patches]` with no `level`; `level = "edits"` with no `paths` and with `paths = []`; a refused allow entry (empty, `*`, `sh -c x`, `go test ;`, `g* test`, `go [`), a refused deny entry (empty, `*`); a bad glob (`/abs`, `../x`, `a//b`, a backslash, four `**`, 257 bytes); a control character through a TOML escape; 257 entries; a 513-byte entry; a file that approves nothing (only `deny`, only `paths_deny`, `level = "ask"` alone); a duplicate key; a date value; invalid UTF-8; a NUL; a file over 64 KiB |
| `TestParseFileAcceptsTheExample` | The example of section 2.1 parses, and `Summary` says 3 allow, 1 deny, level `edits`; none of its allow entries is extendable |
| `TestParseFileReportsTheLine` | A TOML syntax error carries a line number and no file content |
| `TestCommandDeniesTheUnlisted` | An empty file-allow set approves nothing; `ls`, `go build`, `go test` and `git log` (the four built-ins) are denied unless listed |
| `TestCommandExactAndExtendable` | `go test` listed exactly approves `go test` and denies `go test ./...`; `go test *` approves both |
| `TestCommandCompound` | Every part allowed approves; one unlisted part denies; one part on the deny list denies even when the others are allowed; `a && b`, `a ; b`, `a \| b` and a newline element each split; an operator inside text, `$(x)`, a backtick and `eval` deny |
| `TestCommandDenyBeatsAllow` | The same command in both lists is denied; a config deny entry (`ExtraDeny`) beats a file allow entry; a deny entry for `sudo *` works though `sudo` is a runner |
| `TestCommandShellsNeverApproved` | `sh -c x`, `bash`, `env x`, `xargs x`, and a shell after a separator, are denied, also when a wildcard entry would otherwise cover them |
| `TestCommandPathWords` | A wildcard-covered word `../x`, an absolute path outside the roots, `~/x` and `id_rsa` (the injected check says no) deny; an inside path approves; a nil `PathCheck` denies a path-like word |
| `TestCommandFirstWordIsExact` | `GO test` does not match the entry `go test *` (allow entries compare exactly), while a deny entry `Git push *` matches `git push` and `/usr/bin/git push` |
| `TestCommandPathsDeny` | A word matching a glob denies, in the relative form, the cwd-joined form, the absolute-under-root form (given root and canonical root), the `--out=secrets/x` form, with `./`, and a case variant; a word that does not match is untouched |
| `TestCommandPathsDenyEmbeddedForms` | With `secrets/**`: `-Csecrets`, `-fsecrets/key`, `-osecrets/x`, `curl -d @secrets/key`, `--data=@secrets/key`, `git show HEAD:secrets/key`, `git show :secrets/key`, `dd if=secrets/key` and `--out=secrets/x` each deny; a case variant and an NFD variant of each deny; `git show HEAD:other/key` and `-Cother` approve; the part after each of two separators in one word is tried (`--data=@secrets/key`) |
| `TestCommandPathsDenyDotDot` | With `secrets/**`: `alias/../key` denies when `alias -> secrets/sub` is a workspace link, `a/../b`, `..`, `x/..` and `--out=../x` deny whatever they would clean to, `HEAD:../x` denies, a raw cwd of `a/..` handed to the decider denies (a unit test of the decider; through `run_command` the cwd arrives cleaned as `.`, section 2.6, so this row is not an end-to-end claim); the word `...` and `./...` approve; with no `paths_deny` entry a `..` word is not denied by this rule |
| `TestCommandPathsDenyLiteralAllow` | With `paths_deny = ["secrets/**"]`, the allow entries `cat secrets/key` (literal, covering no wildcard word) and `cat *` both leave `cat secrets/key` denied: the rule covers every word, whatever allows it (section 2.6). A literal entry for a word outside every glob still approves |
| `TestCommandPathsDenyEmptyParts` | With `paths_deny = ["secrets/**"]`, and for each command an allow entry that would otherwise approve it (so only the file's own guard can deny), these approve from cwd `.`: `go test -v ./...`, `ls -l`, `grep -r x internal`, `git log -p`, `git diff --stat`, `git checkout -- f`, `go test ./... -- -flag`, `git log @`, `git log --pretty=format:`, and words that are only `=`, `:`, `@`, `-` and `--`. The same set approves with `a/b/*.pem` and with `**/secrets/**`. The root as a real path part still denies: `-C.`, `--out=.` and the absolute workspace root as a word deny under `secrets/**` (test 3). A non-empty part still denies: `-Csecrets`, `--out=secrets/x`, `@secrets/key` and `git show :secrets/key` deny, and `git show HEAD:` approves. A test over every word of every row above proves no empty part reaches the matcher (no candidate is the empty string, and `.` is a candidate only when a word or part names the root) |
| `TestCommandPathsDenyFolderForms` | With `secrets/**`: `grep -r x secrets`, `tar czf o.tgz secrets`, `ls secrets/old` and `cat ./secrets` deny (test 2); `grep -r x .` denies (test 3); `go test ./...` and `ls other` do not. The same words in a case variant (`grep -r x SECRETS`, `tar czf o.tgz Secrets`, `ls SECRETS/old`) and, for a folder root with an accented name, in an NFD variant deny (keyed folder root and keyed candidate, tests 2 and 3). With `a/b/*.pem`, the words `a`, `a/b` and `a/b/c` deny, and so does `ls -la`, whose `-X` strip remainder is `a` (test 3; the cost of reading every word as a path, pinned either way), while `ls -l` and `ls b` approve. With `**/*.pem` alone the word `.` is not denied by test 3 (the stated limit) while `x/k.pem` is. A glob with no wildcard, `secrets/key`, denies the word `secrets`. With `**/secrets/**` (no folder root) the words `secrets`, `a/secrets` and `./a/secrets` deny by the reach test of test 2, as do `secrets/old` and the keyed variants `SECRETS` and `a/Secrets`; `a` and `.` do not deny (no test 3 for that glob, and `a` is not named by the glob). The reach test closes what the old probe left: with `**/secrets/*.pem` the words `secrets` and `a/secrets` deny (through `secrets/k.pem`) while `a`, `secrets/old` and `.` approve; with `**/secrets/*/**` the words `secrets`, `a/secrets`, `secrets/old` and `secrets/old/x` deny and `a` approves. Globs the old probe name `x` collided with deny only what they match: under `**/x*` the words `xfile` and `a/xdir` deny while `ls other`, `go test ./...` and `ls -v` approve, and likewise under `**/?`. A wildcard-only first segment anchors nothing: under `*/secrets/**` the words `a/secrets` and `x/Secrets` deny while `a`, `.`, `ls` and `SECRETS` approve, and under `*/k.pem` the word `a/k.pem` denies and `a` approves |
| `TestCommandPathsDenyWorkingFolder` | cwd `secrets` with `grep -r x .` denies; cwd `secrets/old` denies; cwd `SECRETS` and an NFD variant of an accented folder root deny (keyed); with `a/b/*.pem`, cwd `a` with `ls other` denies (test 3, a working folder that is not the root); cwd `.` and an empty cwd with `ls other` approve even though a glob has a folder root (test 3 is not applied to the root as a working folder, U17); the implicit-cwd words `rg x`, `grep -r x`, `find -name k`, `du -a` and `ls -R` from cwd `.` approve (the stated limit, section 2.6; the flags `-r`, `-a` and `-R` are empty parts and are not candidates) and from cwd `a` with `a/b/*.pem` deny; the repository-wide readers `git log -p`, `git show HEAD`, `git diff HEAD~5`, `git grep x`, `git archive HEAD` and `git stash show -p` approve from cwd `.` and from cwd `other` (the second stated limit); a cwd that is a link to the root denies; cwd `other` approves. For a glob with no folder root (`**/secrets/**`), cwd `a` with `ls other` approves (a folder that merely holds a denied folder is not denied: the stated limit, section 2.6) while cwd `a/secrets`, `SECRETS`, `a/Secrets` and `secrets/old` deny, and under `**/secrets/*/**` cwd `a` approves and cwd `a/secrets` denies |
| `TestCommandPathsDenyResolvedSpelling` | A workspace link `alias -> secrets` denies `cat alias/key` and `grep -r x alias`, as `patchPathSpellings` catches it for a patch; an absolute word outside both roots that resolves into `secrets` denies; one that resolves elsewhere approves |
| `TestCommandPathsDenyUnplaceable` | A `Spellings` that returns `ok` false (link cycle, read error, a path the workspace refuses) denies the command; a word that does not exist is placed by its spelling and approves when nothing matches; a nil `Spellings` denies a path-like word |
| `TestCommandPathsDenyAncestorOfRoot` | With `paths_deny` set, a word or part that is an absolute proper ancestor of either root denies: `-C/abs/parent`, `--directory=/abs/parent` (as in `tar -czf o.tgz -C/abs/parent ws`), `/`, a trailing-slash spelling, and the same for the canonical root, under a glob with a folder root (`secrets/**`) and under globs with none (`**/*.pem`, `**/secrets/**`), each under an allow entry that names the command in full so that only the file's own guard can deny. A folder inside the root, a sibling folder and a longer name that shares a prefix (`/abs/parent/ws2`) approve. The root itself is the candidate `.`: denied under `secrets/**` (test 3), approved under `**/*.pem`. With no `paths_deny` entry the same words approve |
| `TestCommandCodeRunningFlags` | Every form of the table in section 2.4, each with an allow entry that would cover it (a trailing `*`), denies: `go test -exec x`, `go test --exec=x`, `go vet -vettool=x`, `go build -toolexec x`, `find . -ok x`, `find . -okdir x`, `find . -execdir x`, `git grep -Ocmd x`, `git grep --open-files-in-pager=cmd x`, `git rebase -x cmd`, `git rebase -ix cmd`, `git rebase --exec cmd`, `git difftool -x cmd`, `git difftool --extcmd=cmd`, `git bisect run cmd`, `git submodule foreach cmd`, `git -c k=v log`, `git --config-env=k=V log`, `tar --to-command=cmd -xf a`, `tar -I prog -xf a`, `tar --use-compress-program=prog -xf a`, `tar --checkpoint-action=exec=cmd -xf a`, `tar Icf a b`, `rsync -e cmd a b`, `rsync -avze cmd a b`, `rsync --rsh=cmd a b`, `go run .`, `go generate ./...`, `go tool x`, and `/usr/bin/git rebase -x cmd` by base name; the same forms after a separator element deny; `tar -xf a`, `git rebase -i`, `git log`, `rsync -av a b` and the exact entry `go test ./...` approve `go test ./...`; `sed -e s/a/b/e f` under the entry `sed *` approves, which pins the stated limit that `sed`'s `e` command is not covered |
| `TestCommandEmptyArgvDenied` | no argv, an empty element |
| `TestPatchLevelsAndOperations` | `ask` approves nothing; `edits` approves a modify only; `files` a modify and a create; `all` a delete and a rename; each wrong operation denies |
| `TestPatchPathsRequired` | A hand-built file with a level above `ask` and no paths denies every patch, not "the whole workspace"; `paths = ["**"]` approves every inside path; `*.go` matches a root file and not `a/b.go` |
| `TestPatchDeniesWhatInteractiveWouldAsk` | At `all`: `Makefile`, `go.mod`, `.github/x`, `scripts/a.sh`, a nested `x/Makefile`, a path from `AskPaths`, `.kirsch/x`, `.git/x`, a mode change, an executable create, two changes to one path (also by case and NFD), an empty file list, an unknown operation, a patch one line over `max_lines` (exactly at the cap approves) each deny |
| `TestPatchPathsDenyTheSpellings` | `paths_deny` denies on the path, a rename's old path, an alias, a case variant and an NFD variant |
| `TestPathsDenyNestedForm` | `secrets/**` denies `secrets/k` and not `a/secrets/k`; `**/secrets/**` denies both (root-only matching, section 2.6); as a patch path neither glob denies the folder name `secrets` itself, which is not a file a patch touches (the command reach test of section 2.6 is `TestCommandPathsDenyFolderForms`) |
| `TestPatchMultiFile` | One failing file denies the patch |
| `TestPatchIgnoresTheConfigsAutoSettings` | A decider built with a config whose auto paths exclude the patch still approves it by the file's own paths |
| `TestAnswerHasNoSessionAndZeroIsDenial` | `FileAnswer{}` denies, and no function returns anything but allow or deny |
| `FuzzParseFile`, `FuzzCommand` | No panic for any input; a parsed file never approves a command that a deny entry matches; the seed corpus runs under `go test` |

### 10.2 Step B

| Test | Package | What it proves |
| --- | --- | --- |
| `TestDecideWithoutAnAnswerDenies` | jsonfe | the zero answer is a denial with the old reason and source `decider` |
| `TestDecideKeepsOnlyOnce` | jsonfe | `ApprovalSession`, `3` and `0xff` become denials; `ApprovalOnce` is kept |
| `TestDecideWritesGrantedAndDeniedLines` | jsonfe | the line, its `source`, its `reason`, after the request line, in the control lane |
| `TestDecideOrphanWithAnAllowAnswerDenies` | jsonfe | an unseen ID with `ApprovalOnce` is denied and writes nothing; a repeated ID likewise; after `Close` likewise |
| `TestDecideGrantedNotQueuedDenies` | jsonfe | an allow-once answer is returned as a denial, with reason `approval not recorded: ...` and source `decider`, in each case of `jsonfe.go:699-725` for a grant: orphan, closed, latched writer, `session_ended` queued, encode failure, full control lane; the last three latch and count the line as lost; no `approval_granted` line is written in any of them |
| `TestAskApprovalOverrulesALoosenFrontend` | app | a stub frontend returns `ApprovalOnce` for a denying answer, and `ApprovalSession` for an allowing one: both resolve as denials; the tool gets `command rejected` or `patch rejected` and no process starts or file changes (section 8.1) |
| `TestDecideUnknownSourceBecomesDecider` | jsonfe | a source string outside the two known |
| `TestDecideCleansTheReason` | jsonfe | a control character in a reason is cleaned |
| `TestEventTypesListed` and the schema tests | event, jsonfe | `approval_granted` is in `Types`; `ApprovalDecision` stays a seam type |
| `TestApprovalDecisionZeroIsDenial` | event | zero value still denies |
| `TestRunCommandApprovalCarriesCleanCwd` | tool | `Cwd` is the cleaned folder, `.` for none |
| `TestHeadlessWithoutAFileDeniesEverything` | app | command, patch and loop all denied with the default reason, as before |
| `TestFileCommandThroughTheRegisteredTool` | app | `a.reg.Invoke(ctx, "run_command", ...)` as the m8-d1 tests do (`m8-d1-headless-driver-design.md:437-456`): an allowed command runs; an unlisted one returns `command rejected` and no process starts; a command a config deny entry matches never reaches approval |
| `TestFilePatchThroughTheRegisteredTool` | app | an approved patch changes the file on disk; a denied one leaves it unchanged; a `Makefile` patch at `all` is denied |
| `TestFileIgnoresInteractiveAutoSettings` | app | with `patch_approval = "all"`, auto paths, `allow = ["ls"]` and both `require_approval_*` false in the config, and a file at `level = "ask"` with no allow entry, the patch and the command are denied |
| `TestConfigAskPathsHoldTheFilesPatches` | app | a config ask path denies a patch the file allows |
| `TestLoopIsDeniedWithAFile` | app | `ApproveLoop` returns false with a file loaded |
| `TestLoopUnderAFileIsRecordedAsPolicyFile` | app, jsonfe | with a file loaded, the loop's `approval_denied` line has source `policy-file` and reason `not answered by the approval file: repeated call`, not `no approval policy (headless default)`; without a file the old source and reason stay (`TestDecideWithoutAnAnswerDenies` and `TestHeadlessWithoutAFileDeniesEverything` pin that) |
| `TestEveryOperationHasAnAnswer` | app | every `policy.Operation` value from 0 to 255 other than command and patch is denied; `OperationUnspecified` with kind string `patch` is denied |
| `TestFileDeniedWhenTheLockIsNotHeld` | app | `lockForcesAsk` true denies a command and a patch the file allows, with the lock's reason |
| `TestFileRefusedUnderAStrictProfile` | app | `SetApprovalFile` errors for `careful` and `read-only`, not for `default` or none; a decision-time check denies too |
| `TestSetApprovalFileNeedsHeadlessAndOnce` | app | `ErrNotHeadless` before `SetHeadless`; a second call errors |
| `TestTUIPathNeverConsultsTheFile` | app | an App with no headless frontend sends the card and calls no decider |
| `TestAnswerPanicDenies` | app | a decider that panics yields a denial and the run goes on |
| `TestNoGrantFromAFile` | app | `Grants()` is empty after a run of approvals |
| `TestObserverCountsTheDenialsOfAFile`, `TestObserverGrantedIsNotADenial` | cmd/kirsch | exit 4 counts only denials; the progress lines of 7; a verdict that is not `ApprovalOnce` (an unknown value) counts as a denial |
| `TestRefusedApprovalsCountWithAFile` | app, tool, cmd/kirsch | with a file loaded, a command a config deny entry matches, a command whose cwd the workspace refuses and a patch to a denylisted or outside path each add one to the count and the run's `Denied`; a malformed path or a missing file adds nothing |
| `TestRefusedApprovalsIgnoredWithoutAFile` | app, tool, cmd/kirsch | the same three refusals in a run without a file leave `Denied` at 0 (m8-d2's behaviour, pinned) |

### 10.3 Step C

| Test | What it proves |
| --- | --- |
| `TestApproveFlagRepeatedOrEmpty` | refused before anything starts |
| `TestApproveFileMissingDirFifoSymlink` | each refused, with exit 1 and no model call; the FIFO test must not hang |
| `TestApproveFileInsideWorkspaceRefused` | a plain path inside, a path through `.`, and a symlinked folder that leads inside are all refused; a file outside every checkout is accepted. Case and Unicode spellings are checked where the volume folds them and skipped where it does not |
| `TestApproveFileInsideRepositoryRefused` | a repository with a `.git` folder: a file at its top level is refused when the workspace is the top level and when it is `--workspace <top>/sub`; a file in a sibling folder of the same repository is refused; a file in a nested repository is refused; the same file copied to a plain folder is accepted |
| `TestApproveFileInsideMainWorktreeRefused` | a real linked worktree made by `git worktree add` (the test skips when `git` is not installed): with the workspace at the linked worktree, a file in the main checkout (top level and a subfolder) is refused, and so is one in the linked worktree; the main checkout is found from its own `.git` folder. Another case, with the linked worktree's `.git` pointer file rewritten to name nothing real: the main checkout is still refused, and no `git` command is run by the loader |
| `TestApproveFileInsideDotKirschRefused` | `<top>/.kirsch/policy.toml` with the workspace at `<top>/.kirsch/worktrees/t1` (the acceptance-line layout) is refused, exit 1; a `.kirsch` folder in a plain folder with no `.git` anywhere is refused; the spelling `.KIRSCH` on a case-folding volume is refused where the volume folds, skipped where not |
| `TestApproveFileGitEntryKinds` | a `.git` that is a folder, a regular file and a symlink each refuse a file below the folder that holds it; a `.git` that cannot be statted (a permission error) refuses; the entry is never opened (the test makes it unreadable and the refusal is the same) |
| `TestApproveFileRepositoryMarkers` | each name of the marker list in section 5.1 (`.git`, `.hg`, `.svn`, `.fslckout`, `_FOSSIL_`, `.bzr`, `.pijul`, `.sl`, `.jj`), made as an empty folder, a file and a link, refuses a file in its folder and in a folder below it, also with `--workspace <top>/sub`; a plain folder with none of them accepts. The stated limit is pinned the other way: a folder with a `core.worktree`-style layout (no marker in the folder) accepts |
| `TestApproveFileNeedsAnExistingWorkspace` | a workspace root that does not exist refuses the file with exit 1 and never skips the location check; the same file is accepted once the root exists (section 5.1, order) |
| `TestApproveFileHardLinkRefused` | a file hard-linked into the repository (link count 2) is refused where the platform reports counts |
| `TestApproveFileMovedBetweenWalkAndOpen` | through a test seam: the path re-pointed at another file after the open is refused (the walk runs over the handle's identity, section 5.1) |
| `TestApproveFileSwappedBetweenCheckAndOpen` | through a test seam between `Lstat` and open: a link put in place is refused |
| `TestApproveFileTooLargeNotUTF8Nul` | refused |
| `TestApproveFileReadOnce` | after load, overwrite the file with an allow-all; the run's answers do not change |
| `TestRunWithABadFileExitsOneBeforeTheModel` | a fake endpoint receives no request; stderr starts `kirsch run: approval file:` and does not hold the file's content |
| `TestRunDenialExitsFour` | a file that allows nothing the model asks for: `approval_denied` with `source` `policy-file`, exit 4 |
| `TestRunApprovalExitsZero` | an allowed command and patch run; `approval_granted` lines; exit 0; `tool_completed` follows |
| `TestRunMixedAllowAndDeny` | one allowed, one denied: the run completes and exits 4 |
| `TestRunRefusedByConfigDenyExitsFour` | with a file loaded, the model asks for a command a config deny entry matches (never reaching approval) and for a patch to a denylisted path: no `approval_denied` line, exit 4; the same run without `--approve` exits 0 (U14) |
| `TestExitPrecedenceUnchanged` | 5, 3 and 2 outrank 4; a signal outranks all |
| `TestApproveWithStrictAgentExitsOne` | `--agent careful --approve f` |
| `TestTUIDoesNotKnowApprove` | `run([]string{"--approve", "x"}, ...)` in `main.go` returns a flag error and starts no program |
| `TestRunUsageListsApprove` | `runUsageText` names `--approve`, and the stale sentence is gone (updates the list at `run_test.go:255`) |
| `TestStartNoticeHasHashAndNoPath` | the JSON stream carries the notice with the digest and no path |
| `TestTUIImportsNoPolicy`, `TestTUIDepsExcludePolicy` | arch: the table entry and the transitive check |
| `TestLoaderHasOneCaller` | 8.3 layer 4 |

## 11. What m8-d3 does not do

- No change to the TUI, its approval behaviour, its cards or its flags.
- No change to `[policy]` config, to the m6-d11 splitting rules, to the deny matching, or to any patch level rule. The file calls them; it does not edit them.
- No `commit` key and no `commit` approval kind: m8-d9.
- No carrying of the origin into hook payloads: M8.5 (`milestone-8.5-hooks.md:290`, `:294`, `:481`, `:502`) reads `ApprovalDecision.Source`, and the way it reaches the hook host is its own change. The fallback in A2 (every headless approval reported as `decider`) does not apply: the field exists.
- No change to exit codes or counting for a run without a file: m8-d2's rule stays there (U14).
- No `--approve` for the TUI, no `kirsch approve` subcommand, no environment variable, no config key, no discovery of a file, no reload while a run is going.
- No second matcher, no new glob syntax, no new entry grammar.
- No sandbox. Section 2.4 and the last row of section 5.2 say what an allowed command can do.
- No `doc/` page (m8-d11) and no `plan/PROGRESS.md` edit (the tracker step).
- No edit to the acceptance line of `milestone-8.md:48`.
- No change to `internal/event` types outside `ApprovalDecision`, `ApprovalDenied` and the new `ApprovalGranted`.

## 12. Open questions

Each takes the more restrictive choice. The operator may overturn any of them. "Cost" is what the restrictive choice costs a user.

| # | Question | Choice taken | The alternative |
| --- | --- | --- | --- |
| U1 | How does the App's answer reach the frontend? | `Decide(req, answer)`, a second argument, compiler-checked. Cost: every implementation and about 25 test call sites change. | A non-wire field on `ApprovalRequested`, or a side table keyed by ID: no signature change, but easy to ignore by accident. |
| U2 | May the file live inside the workspace, inside a repository checkout, or inside a `.kirsch` folder? | No to all three: refused. A file the repository can write, commit or pull in could approve its own commands, and the main checkout of a linked worktree is as writable by the repository as the worktree is. A checkout is recognised by a marker (`.git` and the eight other names of section 5.1); a working tree with no visible marker is a stated limit. Cost: the file lives in a plain folder outside every checkout, and `--approve .kirsch/policy.toml` is refused whatever the workspace is (section 5.3, U18). | Allow a file under `.kirsch/` when the project's files are trusted, which would add it to the trust manifest of amendment 116 and leave row 1 of the bypass table (section 5.2) closed only by trust. |
| U3 | A symlink as the file itself? | Refused. | Follow it when the target is outside the workspace. |
| U4 | `--approve` with a `careful` or `read-only` agent? | Start error, exit 1. | Let the file answer for a profile that asks for everything; or ignore the file under such a profile. |
| U5 | The workspace lock not held by this Kirsch? | The file approves nothing, commands included (`kirsch-plan.md:466`). | Patches only, as `decidePatch` does. |
| U6 | `patches.paths` empty or absent with a level above `ask`? | A start error. No "whole workspace" reading. | Read it as interactive config does: the whole workspace. |
| U7 | Which `[policy]` settings still apply under a file? | Replace what approves (allow, level, auto paths, size cap); keep what refuses (deny, ask paths with the built-in list, denylist, shells). | Intersect the file with the config's level, auto paths and cap too; or ignore the config entirely, deny entries included. |
| U8 | Write an `approval_granted` line? | Yes, so every request has one answer line in the stream. Cost: one new event type and its schema entry. | Write denials only; an approval is implied by the tool lines. |
| U9 | A file that approves nothing, or is empty? | Refused at start. | Accept it as deny-all. |
| U10 | Inherit the built-in allow entries (`go build`, `go test`, `git log`, `ls`)? | No: only the file's entries approve. | Inherit them. |
| U11 | May the file approve a loop request? | No, and there is no key. | A key such as `loop = "allow"`. |
| U12 | The limits: 64 KiB, 256 entries a list, 512 bytes an entry, 1 to 10000 lines | These constants, refused when exceeded. | Other figures, or none. |
| U13 | A `version` key? | None. Unknown keys are errors, so a newer file fails on an older Kirsch. | `version = 1`, required. |
| U14 | A command refused by a config deny entry, and a path the workspace refuses, write no `approval_denied` line and so do not make exit 4 today (section 0). Should they count when a file is loaded? | Yes, with a file loaded every refused approval counts toward exit 4, whatever source refused it (section 3.2), through a counter in the tool layer (section 8.4). Runs without a file keep m8-d2's behaviour. This is not an exception to the restrictive rule: it is the restrictive choice. Cost: a run that is refused something harmless exits 4. | Count only denials made in `Decide`, as m8-d2 built it, and say in m8-d11's docs that the two differ. |
| U15 | The loader reuses `dataRootInsideWorkspace` for the workspace test of the location rule. | Reuse it, renamed in a mechanical edit if the reviewer prefers, with no behaviour change. The repository-marker test (every name on the list of section 5.1) and the `.kirsch` test are new, in the loader. | A second function of the same shape. |
| U16 | Refuse known code-running forms on every command, whatever allows it? | Yes, the table of section 2.4: the Go flags, `find`'s `-exec`, `-execdir`, `-ok` and `-okdir`, and the git, tar, rsync and `go run`, `generate`, `tool` forms. The list is never complete (`sed`'s `e` and every interpreter stay outside it) and m8-d11's page carries the general class. Cost: a false denial for an argument that only looks like one of these forms. | No list; the file's author owns every extendable entry, and m8-d11's page carries the warning. |
| U17 | Is the working folder tested by the rule "the folder holds a denied path" (test 3 of section 2.6)? | Yes, in every spelling, **except when the working folder as given is the root** (`.` or empty). A cwd of `.` would otherwise deny every command whenever a glob has a folder root. Words are tested by all three. This is the narrowest relaxation that keeps the usual run usable, and the residual is a stated limit: a program that searches the working folder with no path word (`rg x`, `grep -r x`, `find -name k`, `du -a`, `ls -R`) is approved from the root (section 2.6). | Apply test 3 to the root too: every command from the root is denied while such a glob exists. |
| U18 | The acceptance line (`milestone-8.md:48`) names `.kirsch/policy.toml`, which the location rule refuses (section 5.3). | Keep the rule. The line is changed at m8-d12 to a path outside the repository and every `.kirsch` folder, for example `--approve <policy-dir>/t1.toml`. `milestone-8.md` is not edited by this deliverable. | Relax the rule for `.kirsch/policy.toml` (U2's alternative), which reopens the bypass of section 5.2, row 1, and needs the operator's decision recorded as such. |
| U19 | How much of a command word is read as a path for `paths_deny` (section 2.6)? | The whole word, the part after each `=`, `:` and `@`, and the word without a two-character `-X` prefix, all spelled and keyed, an empty part never being a candidate; a word with any `..` part is denied when `paths_deny` is set, and so is an absolute word or part that is a proper ancestor of either root. Cost: false denials for text that only looks like such a path, for `..` words and for words naming a folder above the workspace. The rest is a stated limit. | Read the whole word and the `--flag=value` part only, and list the other forms as limits; or resolve `..` one component at a time on disk. |
