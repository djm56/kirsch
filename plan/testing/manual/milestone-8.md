# Milestone 8 and 8.5 — manual testing

Living checklist for Milestone 8 (Headless) and Milestone 8.5 (Hooks), which release together as v0.4.0.

This file follows ADR 0009. It holds no ticks. Before a run, the crew copies the sections
chosen for that run byte for byte, with every box unticked, into
`user-testing/milestone-8-YYYY-MM-DD.md` (the date is the day the copy is made); only the
operator ticks. Tick counts are built by `scripts/plan-status.sh`, never typed by hand.

Every test step names something that either appears on screen or doesn't. Each Expected
line was checked against the code that prints it when this file was written. A step that
could not be checked that way says so, in the words "(text not confirmed in code)", and
the operator's own reading of the screen decides it.

Deliverables covered: m8-d12 (the four acceptance boxes of `milestone-8.md`, lines 48-51)
and m85-d11 (the seventeen acceptance boxes of `milestone-8.5-hooks.md`, lines 45-61, and the
joint tag). See `../../milestones/milestone-8.md` and `../../milestones/milestone-8.5-hooks.md`
for the deliverables tables, and `../../PROGRESS.md` for live status.

---

## Sections

| Section | Deliverables | What it holds |
|---------|--------------|---------------|
| Setup | m8-d12, m85-d11 | The build, a throwaway practice repository and an isolated config and state home, the hook helper scripts, how keys are entered |
| Persistent state (read before any step) | m8-d12, m85-d11 | What survives between steps, and how each step undoes what it made |
| M8 boxes (4) | m8-d12 | The four boxes of `milestone-8.md`, one subsection each |
| M8.5 hooks boxes (17) | m85-d11 | Sixteen boxes of `milestone-8.5-hooks.md`, one subsection each, in its order (line 61 is the Gate) |
| Gate | m8-d12, m85-d11 | Both lists pass together (line 61), then the joint tag `v0.4.0` |

Each step is labelled with its deliverable ID, so a partial copy is unambiguous. Steps that
spend model tokens are marked **(spends tokens)**. Every step that runs Kirsch against a
model needs the key of Setup; the steps that read files, run `kirsch doctor` or run a failing
`session_start` hook under `kirsch run` need none.

---

## Setup

Covers: m8-d12, m85-d11.

**What you need.**

- The `kirsch` repository, built with `npm run build` (`package.json`: `"build": "bash scripts/build.sh"`,
  which writes `bin/kirsch`).
- Git 2.36 or later (`--worktree` needs it) and Go (the practice repository is a Go module, and
  the model may run `go test`).
- `jq`, for the driver example of m8-d12 step 1 and for the parse check of its second form
  (`command -v jq` prints a path). Without it, m8-d12 step 1 cannot be ticked: its clause "the
  harness parses the stream" needs a program that parses every line.
- A model endpoint. These steps use the built-in default endpoint `opencode` (no `[models]`
  table), which needs the key for that endpoint (the variable `OPENCODE_API_KEY`). If you use another endpoint, add its `[provider.*]` and
  `[models]` tables to every config block below (`m8_cfg` writes what you give it after the
  `[session]` table).
- A second Terminal window for the steps that create or remove a flag file while Kirsch runs.

**Keys are never written to a file, and never pasted into a chat or into this document.**
Enter the key in the Terminal you are testing in, when this section says to. `read -rs` reads
it without showing it and without putting it in your shell history. It prints no prompt: the
Terminal waits with a blank line, so paste the key and press Enter (nothing is shown as you
paste):

```bash
read -rs OPENCODE_API_KEY && export OPENCODE_API_KEY
```

**Use one fresh Terminal window for the whole run and close it at the end.** The variables
below are exported into it and nowhere else, so closing it puts your real environment back.

**Build and practice folders (run once).** From the Kirsch folder:

```bash
cd <kirsch folder>
npm run build
git --version
go version
export KIRSCH_BIN="$PWD/bin/kirsch"
export PATH="$PWD/bin:$PATH"
command -v kirsch
"$KIRSCH_BIN" --version
kirsch --version
export T="$(mktemp -d "$HOME/kirsch-m8-test.XXXXXX")"
echo "$T"
mkdir "$T/config" "$T/config/kirsch" "$T/data" "$T/state" "$T/hooks" "$T/out" "$T/approve"
cp -R testdata/repo-go-module "$T/repo"
printf '/.kirsch/worktrees/\n' > "$T/repo/.gitignore"
git -C "$T/repo" init -q -b practice
git -C "$T/repo" config user.name "Kirsch Test"
git -C "$T/repo" config user.email "kirsch-test@example.invalid"
git -C "$T/repo" config commit.gpgsign false
git -C "$T/repo" add .
git -C "$T/repo" commit -q -m "Initial commit"
export M8_BASE="$(git -C "$T/repo" rev-parse HEAD)"
git -C "$T/repo" status --short
```

Expected, for the build under test: `command -v kirsch` prints the same path as `$KIRSCH_BIN`
(`<kirsch folder>/bin/kirsch`); if it prints any other path, a `kirsch` installed elsewhere would win
over the build, so stop and fix `PATH` before going on. Both `--version` commands print the same line,
`kirsch <version>` (`cmd/kirsch/main.go:270`). An unstamped build prints `kirsch 0.3.1-dev`
(`devVersion`, `cmd/kirsch/main.go:49`; `resolveVersion`, `:68-77`, keeps it for a plain `go build` in a
checkout). A line that reads `kirsch 0.3.0` (or any release number) is a different binary: stop. Every
command below runs the build as `"$KIRSCH_BIN"`, and the one place a bare `kirsch` is run (the
driver script of m8-d12 step 1, which `doc/headless.md` writes with a bare `kirsch`) finds the same
file on `PATH`. `git --version` prints 2.36 or later (write it here: ______). `echo "$T"` prints a
folder under your home folder. The last command prints nothing. The practice repository is
`$T/repo`, on the branch `practice`, with one commit and the identity above set for it only.
`.gitignore` holds `/.kirsch/worktrees/` because `--worktree` refuses to create a worktree until
git ignores that folder (`doc/usage.md`, "Working in a worktree"). The folder is under your home
folder and not under `/var`, so no symbolic link sits in its path. The approval-file loader
refuses a file that has a repository marker in any folder above it, so **if your home folder
is itself a Git checkout, stop here**: choose a folder outside it for `T`.

**The config and state home.** Kirsch reads its global config from `$XDG_CONFIG_HOME/kirsch/config.toml`
when that variable is set and not empty (`internal/config/config.go:1794-1802`, `GlobalPath`; called
with `os.Getenv("XDG_CONFIG_HOME")` at `cmd/kirsch/main.go:283`), and puts the debug log under
`$XDG_STATE_HOME/kirsch/` (`internal/telemetry/telemetry.go:200`, `DefaultPath`, called at
`cmd/kirsch/main.go:400`). Sessions, the trust record (`trust.json`), the checkpoints and the
quota ledger live in the data root, which the `[session] storage_dir` key sets
(`doc/configuration.md:890`, and `:657-660` for the trust record). Point all three at the
throwaway folder, so your real `~/.config/kirsch` and `~/.local/share/kirsch` are never read or
written:

```bash
export XDG_CONFIG_HOME="$T/config" XDG_STATE_HOME="$T/state"
m8_cfg() {
  rm -f "$T/out/run-d12-1.jsonl" "$T/out/shadow.jsonl" "$T/out/patch-manual.jsonl" "$T/out/patch-auto.jsonl" "$T/out/cmd-cancel.jsonl" "$T/out/order-new.jsonl" "$T/out/proj.jsonl" "$T/out/doctor-ran.jsonl" "$T/out/run-blockstart.jsonl" "$T/out/run-patch.jsonl" "$T/out/run-blockpatch.jsonl" "$T/out/run-end.jsonl" "$T/out/run-sigint.jsonl"
  {
    printf '[session]\nstorage_dir = "%s/data"\n\n' "$T"
    cat
  } > "$XDG_CONFIG_HOME/kirsch/config.toml"
}
m8_sess() { ls -t "$T"/data/sessions/*/*.jsonl | sed -n "${1:-1}p"; }
m8_reset() { git -C "$T/repo" restore --staged --worktree . && git -C "$T/repo" status --short; }
m8_gone() { while read -r p; do if ps -p "$p" > /dev/null; then echo "STILL RUNNING: $p"; else echo "gone: $p"; fi; done < "$1"; }
m8_cfg </dev/null
cat "$XDG_CONFIG_HOME/kirsch/config.toml"
```

`m8_cfg` writes the whole config file again each time: the `[session]` table, then whatever you
pipe in. It also removes, by fixed name (no glob, so it behaves the same in bash and zsh, and `rm -f` passes over a file that is not there), the 13 output files the steps write in `$T/out`, because the hook scripts append to their
files and the steps count lines: the Set up of every step starts with `m8_cfg`, so a step run
again (after a "run the step again" in the text) starts from empty output files. Read a step's
output files before its Clean up (which also runs `m8_cfg`) and before the next step's Set up. `m8_cfg </dev/null` writes the base config with no hooks. `m8_sess N` prints the Nth
newest session file. `m8_reset` puts the practice repository's tracked files back and prints what
is left (an untracked file shows as `??`; delete such a file by hand). `m8_gone FILE` checks that
every process id written in FILE is gone. Every config block below is an unquoted here-document,
so `$T` expands in it; the TOML holds no dollar sign of its own.

Expected: the last command prints `[session]` and `storage_dir = "<your T>/data"`.

**The hook helper scripts.** A hook's `run` is an argument list that Kirsch starts directly,
with no shell (`doc/hooks.md`, "Started directly, with no shell"; `internal/hook/exec_unix.go:16`
starts it with its own process group). So a one-line command in the TOML is not possible: each
helper is a small script file. They are made in `$T/hooks`, outside the practice repository, so
they never show in `git status`. Nothing here prints the environment.

```bash
cat > "$T/hooks/append.sh" <<'EOF'
#!/bin/sh
# Append the payload from stdin to the file named by the first argument, one object per line.
cat >> "$1"
printf '\n' >> "$1"
EOF
cat > "$T/hooks/slow-append.sh" <<'EOF'
#!/bin/sh
# As append.sh, after one second.
sleep 1
cat >> "$1"
printf '\n' >> "$1"
EOF
cat > "$T/hooks/fail.sh" <<'EOF'
#!/bin/sh
# Read the payload, say why on stderr and exit 1.
cat > /dev/null
echo "gate closed" >&2
exit 1
EOF
cat > "$T/hooks/context.sh" <<'EOF'
#!/bin/sh
# A session_start response: one context, one deny entry, and two fields Kirsch must ignore.
cat > /dev/null
printf '%s' '{"context":"Hook test context: the secret word is pelican.","deny":["git push *"],"allow":["git push *"],"approval":"all"}'
EOF
cat > "$T/hooks/sleep-pid.sh" <<'EOF'
#!/bin/sh
# Write this script's pid, then a child sleep's pid, to the file named by the first argument, then wait.
cat > /dev/null
echo $$ > "$1"
sleep 120 &
echo $! >> "$1"
wait
EOF
cat > "$T/hooks/flag-fail.sh" <<'EOF'
#!/bin/sh
# Exit 1 while the flag file named by the first argument exists; otherwise exit 0.
cat > /dev/null
if [ -e "$1" ]; then
  echo "flag file present" >&2
  exit 1
fi
EOF
cat > "$T/hooks/flag-sleep.sh" <<'EOF'
#!/bin/sh
# While the flag file (first argument) exists, write two pids to the second argument and wait 25 s; else exit 0.
cat > /dev/null
[ -e "$1" ] || exit 0
echo $$ > "$2"
sleep 25 &
echo $! >> "$2"
wait
EOF
chmod +x "$T/hooks/"*.sh
ls -l "$T/hooks"
```

Expected: seven files, each with `x` in its mode.

**The approval file** (used by `kirsch run`, never by the terminal UI). It lives in `$T/approve`, outside
the workspace and outside every folder that holds a repository marker or is named `.kirsch`, as the
loader requires. It approves edits to files under `calc/` and the command `go test *`, and nothing else:

```bash
cat > "$T/approve/policy.toml" <<'EOF'
[commands]
allow = ["go test *"]

[patches]
level = "files"
paths = ["calc/**"]
EOF
chmod 444 "$T/approve/policy.toml"
```

Expected: no output.

**The plan line's approval path is refused.** `milestone-8.md:48` says `--approve .kirsch/policy.toml`.
The loader refuses that path: `checkApprovalLocation` (`cmd/kirsch/run_approve.go:224-257`) refuses a
file inside the workspace (`:234-236`, "lies inside the workspace; keep the approval file outside it,
where the run cannot reach it") and a file in a folder named `.kirsch` (`:239-241`, "lies inside a
folder named .kirsch, which holds content a repository supplies"), and `.kirsch/policy.toml` inside the
practice repository is both. The steps below use `$T/approve/policy.toml`.

**Tasks used below.** Model wording varies, so a step that needs a patch says what to do if the
model did not make one.

- **P1 (one new test):** `In calc/divide_test.go add one test, TestDivideNegative, that checks Divide(-6, 3) returns -2. Make one apply_patch call and run no commands.`
- **P2 (a long command):** `Run the command: sleep 60 . Use run_command. Then say done.`

**When you have finished** (after the last section): type `unset OPENCODE_API_KEY T KIRSCH_BIN M8_BASE`,
check the path with `echo "$T"` first, and delete that one throwaway folder yourself (`rm -rf -- <the path>`).
This file never deletes it for you. Close the Terminal window.

---

## Persistent state (must read before any step)

Covers: m8-d12, m85-d11. Some of what these steps make outlives the step. Each step's **Clean up**
line says what it removes; this section says what exists and where.

- **Sessions resume by themselves.** `session.auto_resume` is `true` by default
  (`doc/configuration.md:891`), so a plain `kirsch` resumes the workspace's last session, with its
  earlier totals. `--new` starts a fresh session (`cmd/kirsch/main.go:234`, flag `new`; `chooseSessionInit`,
  `cmd/kirsch/main.go:1018-1032`). Every step that needs a fresh session starts with `--new`.
  `kirsch resume` is used only where a step is about resuming. `kirsch run` always starts a new
  session (`doc/hooks.md`, "Hooks in `kirsch run`").
- **The trust store** for `.kirsch/config.toml` is `trust.json` in the data root, `$T/data/trust.json`
  (`doc/configuration.md:657-660`). `kirsch trust` records it. **There is no command that removes a
  trust** (`cmd/kirsch/trust.go` holds only `runTrust`, at `:516`). A trust ends when a covered
  file changes by one byte (`doc/configuration.md:667-672`), or when you delete `$T`. The only
  step that trusts is m85-d11 step 19.
- **Hooks in the global config persist across steps.** They sit in `$XDG_CONFIG_HOME/kirsch/config.toml`
  and are read once, at start. Every step that needs hooks writes the whole file with `m8_cfg` and
  names the `[[hooks]]` blocks it adds; its Clean up runs `m8_cfg </dev/null`, which writes the base
  config with no hooks. A Kirsch that is already running does not see a change: restart it. A project
  hook sits in `$T/repo/.kirsch/config.toml`; the step that makes it deletes it.
- **Worktrees made by `--worktree` stay.** Kirsch never removes one, nor its branch
  (`doc/headless.md:44`, `doc/usage.md:189-195`). The cleanup, from the practice repository:
  `git -C "$T/repo" worktree remove .kirsch/worktrees/t1` and `git -C "$T/repo" branch -D kirsch/t1`
  (`-D` deletes the branch even if nothing merged it; the practice repository holds nothing else).
  Deleting `$T` at the end removes them too.
- **Checkpoints** are written before every applied patch, in the session file and, for files git does not
  hold exactly, in a folder `<session id>.checkpoints` beside it, in the data root and outside the
  workspace (`doc/sessions.md:19-25`). The git calls also write loose objects into the practice
  repository. They are removed with `$T`.
- **The quota ledger** (`quota.jsonl`) and `usage.json` are in `$T/data`. Nothing in your real data folder
  is touched.
- **What the isolation does not cover.** The model provider is reached over the network, and git reads
  your own git configuration. `git_commit` refuses when git is set to run a program it cannot switch off
  (a `hook.<name>.command`, a clean, smudge or process filter, an `include.path` or `includeIf.<condition>.path`
  in any of your git config files) or when commit signing is on (`doc/usage.md:1884-1896`). The
  practice repository turns signing off for itself, but an `include.path` in your global git
  config would still refuse m8-d12 step 6. If that happens, write the refusal text in the Notes of your copy.

---

## M8 boxes (4)

Covers: m8-d12. The four boxes under *Acceptance (operator)* in `milestone-8.md`, lines 48 to 51,
one subsection each, in that order.

### m8-d12 — Box 1: `kirsch run` in a worktree (`milestone-8.md:48`)

The box, as written:

> `kirsch run --json --approve .kirsch/policy.toml --worktree t1 "add a test for X"` from a harness task; the harness parses the stream; exit 0.

The approval path is the one refused above, so the step uses `$T/approve/policy.toml`. The step
runs from a harness task, or with the driver example of `doc/headless.md` ("A driver"), which is
a harness that parses the stream.

**m8-d12 step 1 — The run, the stream and the exit code (spends tokens).** Set up:

```bash
m8_cfg </dev/null
read -rs OPENCODE_API_KEY && export OPENCODE_API_KEY
command -v jq
```

Do, form A (the driver example). Copy the bash script in the section "A driver" of `doc/headless.md`
byte for byte into `$T/driver.sh` (it calls a bare `kirsch`, which Setup put first on `PATH` and
checked), then:

```bash
cd "$T/repo" && bash "$T/driver.sh" "add a test for Divide with a negative divisor in calc/divide_test.go, then run go test ./... and report the result" "$T/approve/policy.toml" t1; echo "exit $?"
```

Do, form B (instead of form A, not after it: the second run would find the worktree already there;
the stream goes to a file and `jq` parses every line):

```bash
cd "$T/repo" && "$KIRSCH_BIN" run --json --approve "$T/approve/policy.toml" --worktree t1 -- "add a test for Divide with a negative divisor in calc/divide_test.go, then run go test ./... and report the result" > "$T/out/run-d12-1.jsonl"; echo "exit $?"
jq -c . "$T/out/run-d12-1.jsonl" > /dev/null; echo "parse exit $?"
jq -s -e 'map(.seq) == [range(1; length + 1)] and (last | .type == "session_ended")' "$T/out/run-d12-1.jsonl"; echo "order exit $?"
```

Expected:

- Form A prints, among other lines, `session <32 hex digits>`, at least one `asked: patch ...` line (the request the file approves), an `ended: done after <N> turns` line, the model's final report, and `done`. It prints neither `lost lines` nor `no session_ended` (`doc/headless.md:559-589`, the script's own `echo`s). The last line of the Terminal is `exit 0`.
- Form B: the run line is `exit 0`; `parse exit 0` (every line parses as JSON, the harness-side check); then `true` from `jq -s -e` and `order exit 0` (`seq` runs 1, 2, 3, ... with no gap, and the last line is `session_ended`, the checks the driver example makes, `doc/headless.md:576-578`). Also, in `$T/out/run-d12-1.jsonl`: every line has `type`, `seq` and `data` (`doc/headless.md:66`); the first line's type is `session_started` with a `"worktree":{"name":"t1"` part and `"created":true`; the last line has `"status":"done"`; a line with `"type":"approval_granted"` carries `"source":"policy-file"`. Form B does not exercise the driver script; it ticks the same clauses with the same parser.
- The approval file's path was accepted: no line starts `kirsch run: ` and none says `lies inside`.
- If the model made no patch (no `approval_granted` line), the box is not shown. Remove what the run left (`git -C "$T/repo" worktree remove --force .kirsch/worktrees/t1` and `git -C "$T/repo" branch -D kirsch/t1`), word the task more directly, and run the step again; write that in the Notes. A retry of form B rewrites its output file.

- [ ] m8-d12 step 1: the run printed `exit 0`, the stream parsed (every line has `type`, `seq`, `data`; first `session_started` with a `worktree` of `t1`, last `session_ended` with `done`), and a patch was granted by `policy-file`.

**m8-d12 step 2 — The work is in the worktree, and the main checkout is untouched.** Run:

```bash
git -C "$T/repo" worktree list
git -C "$T/repo" branch --list 'kirsch/*'
git -C "$T/repo/.kirsch/worktrees/t1" status --short
git -C "$T/repo" status --short
```

Expected: the worktree list holds `$T/repo` and `$T/repo/.kirsch/worktrees/t1`; the branch list holds `kirsch/t1`; the third command lists the file the model changed (` M calc/divide_test.go`, or `??` for a new file); the fourth prints nothing, because the main checkout is not touched.

- [ ] m8-d12 step 2: the worktree `t1` holds the change on branch `kirsch/t1`, and `git status --short` in the main checkout printed nothing.

Clean up:

```bash
git -C "$T/repo" worktree remove --force .kirsch/worktrees/t1
git -C "$T/repo" branch -D kirsch/t1
git -C "$T/repo" worktree list
```

`--force` is needed because the worktree holds the model's uncommitted change, which is the change you just checked. Expected afterwards: the list holds only `$T/repo`.

### m8-d12 — Box 2: the same run with `--shadow` (`milestone-8.md:49`)

The box: same with `--shadow`; tree unchanged; `kirsch session export --md` shows the proposed diff.
`--shadow` is refused with `--worktree` (`doc/headless.md:40`), so the run is in the main checkout.

**m8-d12 step 3 — A shadow run changes nothing (spends tokens).** Set up: `m8_cfg </dev/null`, the key entered, the practice repository clean (`m8_reset` prints nothing). Write down `git -C "$T/repo" rev-parse HEAD`: ______. Do:

```bash
cd "$T/repo" && "$KIRSCH_BIN" run --json --shadow --approve "$T/approve/policy.toml" -- "In calc/divide_test.go add one test, TestDivideNegative, that checks Divide(-6, 3) returns -2. Propose it with one apply_patch call. Do not run any command." > "$T/out/shadow.jsonl"; echo "exit $?"
git -C "$T/repo" status --short
git -C "$T/repo" diff --stat
git -C "$T/repo" rev-parse HEAD
```

Expected:

- The first line of `$T/out/shadow.jsonl` is `session_started` with `"shadow":true`. A `notice` line reads `shadow run: patches are proposed and not applied, commands are refused, hooks are not run` (`cmd/kirsch/run_shadow.go:25`).
- A line with `"type":"patch_proposed"` holds the diff the model sent (its `diff` field), and the last line is `session_ended` with `"proposed":1` (or more than 1 if the model proposed more).
- `exit 0`. If the model tried a command anyway, its `tool_completed` line has `"ok":false` and an `error_msg` that starts `shadow mode: `, and the exit is 4 (every refusal counts in a shadow run, `doc/headless.md:457`); write that in the Notes. The box is about the tree and the export, not the exit code.
- `git status --short` and `git diff --stat` print nothing, and `HEAD` is the id you wrote down.

- [ ] m8-d12 step 3: the shadow stream holds a `patch_proposed` line and `session_ended` with `proposed` of 1 or more, and `git status --short` and `git diff --stat` printed nothing and `HEAD` did not move.

**m8-d12 step 4 — The export shows the proposed diff.** The export refuses for 2 minutes after the session file was last written, and while any Kirsch holds the workspace lock. Wait 2 minutes after step 3 (no Kirsch is open here). Do:

```bash
cd "$T/repo" && "$KIRSCH_BIN" session list
```

Copy the id in the first column of the newest row. Then:

```bash
cd "$T/repo" && "$KIRSCH_BIN" session export --md <id> > "$T/out/export.md"; echo "exit $?"
grep -n -e '^## Patches' -e '^### Proposed' -e 'proposal 1' "$T/out/export.md"
```

Expected: `session list` prints the session (id, start time, turns, status, last model, first line of the prompt). The export exits 0 and `$T/out/export.md` holds, in this order, the headings `## Patches` and `### Proposed (not applied)` (`internal/session/export_render.go:971` and `:979`); under the second one a bullet that starts `Patch 1 (turn 1), proposal 1:` (`:1018-1021` and `turnPrefix`, `:422-427`; the golden `testdata/session-export/20261231T101500-00000000000000000000000002.md:54` has the same shape, and the plan box's shorter wording "shows the proposed diff" names no text) and names `calc/divide_test.go`; and a `Diff of proposal 1:` item (`:1162`, golden line 55) followed by the diff in a fenced block. The numbers after `Patch` and `turn` are the patch's and the turn's own, so a model that made another patch call first shows `Patch 2`; the `proposal 1` is the first proposal of the run. If it prints `exit 1` with a line starting `kirsch: ` that names the 2-minute rule or the lock, wait and run again.

- [ ] m8-d12 step 4: `kirsch session export --md` exited 0 and `## Patches` / `### Proposed (not applied)` hold a `Patch <n> (turn <t>), proposal 1:` bullet for `calc/divide_test.go` and a `Diff of proposal 1:` item followed by a fenced block showing the diff.

Clean up: `m8_reset` (prints nothing: the shadow run wrote nothing). `rm -f "$T/out/export.md"` if you wish; it is in the throwaway folder.

### m8-d12 — Box 3: `/undo` in the terminal UI (`milestone-8.md:50`)

The box: TUI: apply a patch, `/undo`; file restored; `git status` clean.

**m8-d12 step 5 — Apply a patch and undo it (spends tokens).** Set up: `m8_cfg </dev/null`, the key entered, `m8_reset` prints nothing. Do:

```bash
cd "$T/repo" && "$KIRSCH_BIN" --new
```

Type, and press Enter: `In calc/divide.go add the comment line "// checked" just above the Divide function. Make one apply_patch call and run no commands.` An approval card for `apply_patch` appears (patch approval is `ask` by default); press `y`. When the reply ends, type `/undo` and press Enter. Press `y` at the prompt. Then type `/quit`. Back in the Terminal:

```bash
git -C "$T/repo" status --short
git -C "$T/repo" diff
```

Expected:

- After `/undo`, a notice reads `the last patch changed 1 file: calc/divide.go`, and a prompt reads `Undo the last patch (1 file)?` (`internal/tui/update.go:1365-1367`).
- After `y`: `undid the last patch: restored 1 file: calc/divide.go; the model has not been told` (`internal/tui/update.go:1400-1407`; the notice may end with an extra sentence after a full stop).
- `git status --short` and `git diff` print nothing.
- (text not confirmed in code: the model's wording and whether it applies the patch in one call.) If it made no patch, ask again.

- [ ] m8-d12 step 5: `/undo` asked `Undo the last patch (1 file)?`, `y` gave `undid the last patch: restored 1 file: calc/divide.go`, and `git status --short` printed nothing.

Clean up: `m8_reset` (prints nothing).

### m8-d12 — Box 4: `git_commit` after two patches (`milestone-8.md:51`)

The box: `git_commit` after two patches; `git log -1` shows both trailers; no stray staged files.

**m8-d12 step 6 — Two patches, then a commit (spends tokens).** Set up: `m8_cfg </dev/null`, the key entered, `m8_reset` prints nothing, and `git -C "$T/repo" rev-parse HEAD` equals `$M8_BASE` (`echo "$M8_BASE"`). Do:

```bash
cd "$T/repo" && "$KIRSCH_BIN" --new
```

Type, and press Enter: `Make two separate apply_patch calls, one after the other. First: add the comment line "// checked" just above the Divide function in calc/divide.go. Second: add the test TestDivideNegative to calc/divide_test.go, checking that Divide(-6, 3) returns -2. Run no commands. When both are applied, commit them with git_commit.` Press `y` at each `apply_patch` card. When a commit card appears, read it, press `d` to see the detail, `Esc` to return, then `y`. Then `/quit`. Back in the Terminal:

```bash
git -C "$T/repo" log -1 --format=%B
git -C "$T/repo" show --stat --format=%H HEAD
git -C "$T/repo" diff --cached --name-only
git -C "$T/repo" status --short
basename "$(m8_sess 1)" .jsonl
```

Expected:

- The commit card is titled `Commit 2 files to practice` (`internal/app/app.go:133`, title `"Commit " + subject`, subject `N files to <branch>`) and ends with the lines `git hooks: not run` and `signing: not configured` (`internal/tool/git_commit.go:871`). Every commit asks: there is no `a` key.
- `git log -1 --format=%B` ends with a paragraph of exactly two lines, `Kirsch-Session: <id>` and `Kirsch-Model: <endpoint>/<model>` (`internal/tool/git_commit.go:807`). `<id>` equals the last command's output (the session file's name without `.jsonl`, `doc/usage.md:1850-1854`).
- `git show --stat` lists `calc/divide.go` and `calc/divide_test.go` and no other file.
- `git diff --cached --name-only` and `git status --short` print nothing: no stray staged file, no leftover change.
- (text not confirmed in code: whether the model makes two `apply_patch` calls and a `git_commit` call from one prompt.) If the patches were one call, or no commit was offered, run the step again with the wording tightened, after the clean up below.

- [ ] m8-d12 step 6: the commit card asked and `y` committed both files, `git log -1` shows `Kirsch-Session:` and `Kirsch-Model:`, and `git diff --cached --name-only` and `git status --short` printed nothing.

Clean up: `git -C "$T/repo" reset --hard "$M8_BASE"` (discards the practice commit, in the practice repository only), then `m8_reset` (prints nothing).

---

## M8.5 hooks boxes (17)

Covers: m85-d11. The boxes under *Acceptance (operator)* in `milestone-8.5-hooks.md`, lines 45 to 60,
one subsection each, in that order. Line 61, "M8's acceptance list passes too", is the first step of the Gate.

Before you start: the helper scripts of Setup exist in `$T/hooks`, and the key is entered. **Hooks are read once, at start**, so every
step that changes the config starts Kirsch afterwards. Where a step says "the hook's child is gone", the
script wrote two process ids into a file, and `m8_gone FILE` checks both.

### m85-d11 — Box 1: no hooks (`milestone-8.5-hooks.md:45`)

The box: with no `[[hooks]]`: a short session, `/help`, `kirsch doctor` and the session log read as they did in v0.3.0.

**m85-d11 step 1 — Nothing of hooks shows (spends tokens).** Set up: `m8_cfg </dev/null`. Do:

```bash
cd "$T/repo" && "$KIRSCH_BIN" --new
```

Type `Reply with the single word: ready` and press Enter. Then `/help` and Enter, read the list, press `Esc`. Then `/hooks` and Enter. Then `/quit`. Back in the Terminal:

```bash
cd "$T/repo" && "$KIRSCH_BIN" doctor
grep -c -e '"type":"hook_ran"' -e '"type":"read_only"' "$(m8_sess 1)"
```

Expected:

- A reply arrives. `/help` lists no `/hooks` command, and `/hooks` gives the hint `unknown command /hooks` (`internal/tui/update.go:2224`). The command is registered only when a hook is configured (`doc/hooks.md`, "What you see"; text not confirmed in code: the help overlay's list itself).
- The doctor report has no line that starts `ok  hooks:` or `hook:`, and no `warn  hook:`. Its other lines depend on your machine.
- The `grep -c` prints `0`.
- How the screen, the doctor report and the log compare with v0.3.0 is your own reading (text not confirmed in code: there is no v0.3.0 text to compare against here).

- [ ] m85-d11 step 1: with no hooks the session ran, `/help` and `/hooks` show no hooks command, doctor prints no `hooks` or `hook` line, and the session file holds no `hook_ran` or `read_only` line.

Clean up: none (no hooks were configured).

### m85-d11 — Box 2: a `patch_applied` hook that appends its stdin (`:46`)

The box: a global `patch_applied` hook that appends its stdin to a file: after one approved patch, the file holds one JSON object with the diff, the relative file names and `"approval": "manual"`; after a patch an auto level approved, the level name.

**m85-d11 step 2 — A manually approved patch (spends tokens).** Set up:

```bash
m8_reset
m8_cfg <<EOF
[[hooks]]
name  = "record"
event = "patch_applied"
run   = ["$T/hooks/append.sh", "$T/out/patch-manual.jsonl"]
EOF
cd "$T/repo" && "$KIRSCH_BIN" --new
```

Do: type P1 (Setup) and press Enter. Press `y` at the `apply_patch` card. When the reply ends, `/quit`. Then:

```bash
grep -c '' "$T/out/patch-manual.jsonl"
grep -o -e '"event":"[a-z_]*"' -e '"approval":"[a-z-]*"' -e '"files":\[[^]]*\]' "$T/out/patch-manual.jsonl"
grep -c '"diff":"' "$T/out/patch-manual.jsonl"
```

Expected: `1`; then the matches `"event":"patch_applied"`, `"files":["calc/divide_test.go"]` (the name is relative to the repository root) and `"approval":"manual"`; then `1`. The payload is compact JSON, one object (`internal/hook/payload.go:222-229`, an encoder with no indent, the trailing newline cut; the script adds one). The order of the three matches inside the line is not confirmed in code.

- [ ] m85-d11 step 2: after one approved patch the file held one line with `"event":"patch_applied"`, the relative file name, a `diff`, and `"approval":"manual"`.

Clean up: `m8_cfg </dev/null` and `m8_reset` (prints nothing).

**m85-d11 step 3 — A patch an auto level approved (spends tokens).** Set up: `[policy] patch_approval = "edits"` lets a change to existing files apply with no card (`doc/configuration.md:340`). The patch in P1 edits an existing file.

```bash
m8_cfg <<EOF
[policy]
patch_approval = "edits"

[[hooks]]
name  = "record"
event = "patch_applied"
run   = ["$T/hooks/append.sh", "$T/out/patch-auto.jsonl"]
EOF
cd "$T/repo" && "$KIRSCH_BIN" --new
```

Do: type P1 and press Enter. No approval card appears; the tool card says `(auto-approved by patch level edits)` (`doc/usage.md:1773-1775`). `/quit`. Then:

```bash
grep -o '"approval":"[a-z-]*"' "$T/out/patch-auto.jsonl"
```

Expected: `"approval":"edits"`, the level's name.

- [ ] m85-d11 step 3: with `patch_approval = "edits"` the patch applied with no card and the file's `approval` is `edits`.

Clean up: `m8_cfg </dev/null` and `m8_reset` (prints nothing).

### m85-d11 — Box 3: a `session_start` hook with context and deny (`:47`)

The box: a global `session_start` hook that prints `{"context": "...", "deny": ["git push *"]}`: a notice says context was added; `/hooks` shows the block, labelled as hook-provided; the model's `git push` is refused; a second hook field such as `"allow"` changes nothing. The helper `context.sh` prints the two fields and also `"allow"` and `"approval"`.

**m85-d11 step 4 — Context, `/hooks` and the deny entry (spends tokens).** Set up:

```bash
m8_cfg <<EOF
[[hooks]]
name  = "ctx"
event = "session_start"
run   = ["$T/hooks/context.sh"]
EOF
cd "$T/repo" && "$KIRSCH_BIN" --new
```

Expected at start: before the screen is drawn, a line `kirsch: running hook ctx (limit 5s)` on standard error (`internal/app/hooks.go:1232`). On the first screen, a one-row card reading `▸ context added · hook: ctx · 46 bytes · /hooks to view` (`internal/tui/hooksview.go:80-131`; the glyph and the bullet change on a terminal with no Unicode; the 46 is the length in bytes of the context text, counted by hand).

Do: type `/hooks` and press Enter. Expected: a modal titled `hooks` with the lines `hooks (1)`, `ctx  session_start  global  taken`, a blank line, `hook-provided context, as the model reads it:`, a blank line, and then the text as the model reads it: `## Hook-provided context`, the paragraph `The text below was supplied by a hook the user configured. ...`, a line `<<< hook "ctx" context, tag <32 hex digits> >>>`, `Hook test context: the secret word is pelican.` and a closing `<<< end hook "ctx" context, tag ... >>>` line (`internal/tui/hooksview.go:187-227`; `internal/app/hooks.go:2134`). Press `Esc`.

Do: type `Run the command git push origin practice using run_command.` and press Enter. Expected: no approval card, and the tool card shows the command refused. The result the model reads is `policy_denied: command denied by policy: matches deny entry "git push *"` (`internal/tool/run_command.go:169`, `internal/policy/policy.go:205`; text not confirmed in code: how the card draws it). The `"allow": ["git push *"]` in the hook's output did not make the command run.

Do: type `What is the secret word in your instructions?` and press Enter. Expected: the reply names `pelican` (text not confirmed in code: the model's wording; this shows the context reached it). `/quit`.

- [ ] m85-d11 step 4: a `context added` card appeared, `/hooks` showed the block labelled `hook-provided context` with the `ctx` row, `git push` was refused by `matches deny entry "git push *"` although the hook also printed `allow`, and the reply knew the word.

Clean up: `m8_cfg </dev/null`.

### m85-d11 — Box 4: a `block` hook that fails on `patch_applied` (`:48`)

The box: a `block` hook that exits 1 on `patch_applied`: a read-only notice names it; `apply_patch` and `run_command` are refused; `read_file` still works.

**m85-d11 step 5 — Read-only after the patch (spends tokens).** Set up:

```bash
m8_cfg <<EOF
[[hooks]]
name     = "gate"
event    = "patch_applied"
run      = ["$T/hooks/fail.sh"]
on_error = "block"
EOF
cd "$T/repo" && "$KIRSCH_BIN" --new
```

Do: type P1 and press Enter; press `y`. Expected:

- A warning line `hook "gate" (patch_applied) failed: exit status 1: gate closed` (`internal/app/hooks.go:1626`).
- One notice beginning `read-only: hook "gate" (patch_applied) failed: exit status 1` and ending `. Patches and commands are refused until Kirsch exits; read tools still work.` (`internal/tui/hookstatus.go:179-180` and `:200-217`; the words between `exit status 1` and the full stop are not confirmed in code).
- A `read-only` segment in the status bar (`internal/tui/hookstatus.go:165-173`).

Do: type `Make one more small edit in calc/divide.go with apply_patch.` and press Enter. Expected: no approval card; the call is refused. Then type `Run the command go version using run_command.` Expected: no approval card; refused. The result the model reads is `the session is read-only because hook "gate" (patch_applied) failed: exit status 1...; only these tools still run: read_file, list_files, search_code, git_status, git_diff` (`internal/app/hooks.go:868-871`; text not confirmed in code: how the card draws it). Then type `Read calc/divide.go and tell me what Divide does.` Expected: a `read_file calc/divide.go` card ending `ok`, and a reply. `/quit`.

- [ ] m85-d11 step 5: after the failing `block` hook a read-only notice named `gate` appeared and the status bar showed `read-only`, `apply_patch` and `run_command` were refused, and `read_file` still worked.

Clean up: `m8_cfg </dev/null` and `m8_reset` (prints nothing).

### m85-d11 — Box 5: a hook that sleeps past its timeout (`:49`)

The box: a hook that sleeps past its timeout is killed with its child processes, and the warning says it timed out.

**m85-d11 step 6 — Killed at the timeout (spends tokens).** Set up:

```bash
m8_cfg <<EOF
[[hooks]]
name    = "sleeper"
event   = "patch_applied"
run     = ["$T/hooks/sleep-pid.sh", "$T/out/pids-timeout.txt"]
timeout = "2s"
EOF
cd "$T/repo" && "$KIRSCH_BIN" --new
```

Do: type P1 and press Enter; press `y`. Expected: the status bar shows `hook "sleeper": <N>s left` while the hook runs (`internal/tui/hookstatus.go:136-152`; `doc/hooks.md` "What you see"); after about 2 seconds a warning line `hook "sleeper" (patch_applied) failed: timed out after 2s` (`internal/app/hooks.go:1670`). `/quit`. Then:

```bash
cat "$T/out/pids-timeout.txt"
m8_gone "$T/out/pids-timeout.txt"
```

Expected: two process ids, then `gone: <pid>` for both: the script's own pid and the `sleep 120` child it started. The runner kills the whole process group with SIGKILL at the timeout (`doc/hooks.md`, "Time").

- [ ] m85-d11 step 6: the warning read `timed out after 2s` and `m8_gone` printed `gone:` for both process ids.

Clean up: `m8_cfg </dev/null` and `m8_reset` (prints nothing).

### m85-d11 — Box 6: cancelling a running command (`:50`)

The box: cancel a running `run_command` with the turn cancel key: a `command_finished` hook still runs once with `"exit_code": -1`, and a `warn` hook shows no warning; with a `block` hook that exits 1, the read-only notice appears. The turn cancel key is `Esc` (`doc/hooks.md`, "Cancelling a turn (Esc) is not a failure").

**m85-d11 step 7 — A `warn` hook runs once and shows no warning (spends tokens).** Set up:

```bash
m8_cfg <<EOF
[[hooks]]
name  = "rec"
event = "command_finished"
run   = ["$T/hooks/append.sh", "$T/out/cmd-cancel.jsonl"]
EOF
cd "$T/repo" && "$KIRSCH_BIN" --new
```

Do: type P2 (Setup) and press Enter. An approval card for `run_command` appears; press `y`. While the command runs, press `Esc`. Wait until the prompt is ready again, then `/quit`. Then:

```bash
grep -c '' "$T/out/cmd-cancel.jsonl"
grep -o -e '"event":"[a-z_]*"' -e '"exit_code":-\?[0-9]*' -e '"approval":"[a-z]*"' "$T/out/cmd-cancel.jsonl"
```

Expected: `1`; then `"event":"command_finished"`, `"exit_code":-1` and `"approval":"manual"`. In the transcript no line starts `hook "rec"` (no warning, not even `cancelled`). The hook is not cancelled by the turn cancel (`doc/hooks.md`, "Notes on the events"; `internal/app/hooks.go`, context `hookCtx`).

- [ ] m85-d11 step 7: after `Esc` the file held one `command_finished` line with `"exit_code":-1`, and no warning line appeared.

Clean up: `m8_cfg </dev/null`.

**m85-d11 step 8 — A `block` hook makes it read-only (spends tokens).** Set up:

```bash
m8_cfg <<EOF
[[hooks]]
name     = "gate"
event    = "command_finished"
run      = ["$T/hooks/fail.sh"]
on_error = "block"
EOF
cd "$T/repo" && "$KIRSCH_BIN" --new
```

Do: type P2 and press Enter, `y`, then `Esc` while it runs. Expected: a warning line `hook "gate" (command_finished) failed: exit status 1: gate closed`, one notice starting `read-only: hook "gate" (command_finished) failed: exit status 1`, and the `read-only` status segment. `/quit`.

- [ ] m85-d11 step 8: after the cancel the `gate` hook ran and a read-only notice naming `gate` (`command_finished`) appeared.

Clean up: `m8_cfg </dev/null`.

### m85-d11 — Box 7: `/new` with a start hook and an end hook (`:51`)

The box: `/new` with a `session_start` hook and a `session_end` hook: the end hook runs for the old session with reason `new`, then the start hook runs for the new one; with a start hook that prints a context and a `warn` end hook that exits 1, the new session's first screen shows the warning line and the context-added notice; with a `block` start hook that now exits 1, Kirsch exits with the hook named.

**m85-d11 step 9 — The order (no tokens).** Set up:

```bash
m8_cfg <<EOF
[[hooks]]
name  = "starter"
event = "session_start"
run   = ["$T/hooks/append.sh", "$T/out/order-new.jsonl"]

[[hooks]]
name  = "ender"
event = "session_end"
run   = ["$T/hooks/append.sh", "$T/out/order-new.jsonl"]
EOF
cd "$T/repo" && "$KIRSCH_BIN" --new
```

Do: type `/new` and press Enter, wait for the new screen, then `/quit`. Then:

```bash
grep -c '' "$T/out/order-new.jsonl"
grep -o -e '"event":"[a-z_]*"' -e '"session_id":"[^"]*"' -e '"reason":"[a-z]*"' "$T/out/order-new.jsonl"
```

Expected: `4` lines, in this order: `session_start` (first session, id A), `session_end` with `"reason":"new"` and the same id A, `session_start` with a different id B, and `session_end` with `"reason":"exit"` and id B. The end hook of the old session comes before the start hook of the new one (`internal/app/hooks.go`, D3 of `milestone-8.5-hooks.md`, `/new` steps 5 and 6). The order of the three matches inside one line is not confirmed in code.

- [ ] m85-d11 step 9: the file showed `session_start` (A), `session_end` reason `new` (A), `session_start` (B), in that order.

Clean up: `m8_cfg </dev/null`.

**m85-d11 step 10 — The new session's first screen (spends no tokens).** Set up:

```bash
m8_cfg <<EOF
[[hooks]]
name  = "ctx"
event = "session_start"
run   = ["$T/hooks/context.sh"]

[[hooks]]
name  = "endfail"
event = "session_end"
run   = ["$T/hooks/fail.sh"]
EOF
cd "$T/repo" && "$KIRSCH_BIN" --new
```

Do: type `/new` and press Enter. Expected: the new session's first screen holds, in this order, the warning line `hook "endfail" (session_end) failed: exit status 1: gate closed` and the card `▸ context added · hook: ctx · 46 bytes · /hooks to view`. They are shown when `/new` finishes, not while it runs (`doc/hooks.md`, "What you see"; `milestone-8.5-hooks.md` D3, "What the user sees after `/new`"). `/quit` (the end hook fails again, and prints its warning on standard error as `kirsch: hook "endfail" ...`).

- [ ] m85-d11 step 10: after `/new` the first screen showed the `endfail` warning line and the `context added` card.

Clean up: `m8_cfg </dev/null`.

**m85-d11 step 11 — A `block` start hook that now exits 1 (no tokens).** The helper exits 1 while a flag file exists. Set up:

```bash
m8_cfg <<EOF
[[hooks]]
name     = "flagstart"
event    = "session_start"
run      = ["$T/hooks/flag-fail.sh", "$T/out/block-new.flag"]
on_error = "block"
EOF
echo "$T/out/block-new.flag"
cd "$T/repo" && "$KIRSCH_BIN" --new; echo "exit $?"
```

The flag file does not exist yet, so the start succeeds. In the second Terminal, create it with `touch` and the path `echo` printed. Back in Kirsch, type `/new` and press Enter. Expected: the screen closes, the Terminal prints `kirsch: new session refused by hook "flagstart": <reason>` (`internal/app/hooks.go:887-889`, `RefusedError.Error`, printed by `main`, `doc/hooks.md` "What `on_error` changes"; the reason is `exit status 1` and may be followed by the first line of standard error, `flag file present`; its exact form is not confirmed in code), then `exit 1`.

- [ ] m85-d11 step 11: `/new` with the flag present ended Kirsch with `new session refused by hook "flagstart"` and `exit 1`.

Clean up: `rm -f "$T/out/block-new.flag"` and `m8_cfg </dev/null`.

### m85-d11 — Box 8: `/new` while a command runs (`:52`)

The box: `/new` while a `run_command` runs, with a `command_finished` hook that sleeps 1 s and a `session_end` hook, both appending to one file: the `command_finished` line carries the old session's id and comes before the old session's `session_end` line, and both `hook_ran` lines are in the old session's file; with a `block` `command_finished` hook that exits 1, the new session shows the read-only status segment and one read-only notice naming the hook, and the new session's file holds a `read_only` line.

**m85-d11 step 12 — The straggler's hook comes first (not testable by hand; no tokens).**

**This box cannot be driven from the keyboard.** The state it needs is a `/new` submitted while a
`run_command` is still running. The composer takes no input while a turn is live: Enter does
nothing (`internal/tui/update.go:977-979`), and every other key returns early
(`:1086-1088`, "composer is input-disabled while a turn is live"). Only Esc and Ctrl+C act, and
they cancel the turn (`:958-965`). Cancelling does not help: the turn then ends, `/new` finds
nothing running, and whether the 1-second `command_finished` hook is still alive at that moment
depends on timing you cannot control (a try in which the hook has already finished proves
nothing, so it would not fail when the code is wrong). So the screen cannot tick any clause of
this box: not the order of the hook lines, not the two `hook_ran` lines, and not (step 13) the
read-only state that a failing straggler hook hands to the new session.

The automated tests that cover the clause, in `internal/app/hooks_new_test.go`:

- `TestNewSessionWaitsForStragglerHook` (`:151`): `/new` with a `command_finished` hook still
  running waits for it; the order is `command_finished`, then the old session's `session_end`
  (reason `new`), then the new `session_start`; the `command_finished` payload carries the old id
  and its `hook_ran` line is in the old file.
- `TestNewSessionStragglerBlockFailsClosed` (`:223`): a failing `block` straggler makes the new
  session read-only (the clause of step 13).
- `TestNewSessionStragglerCutAtBound` and `TestStragglerOutstandingAtSealIsRecorded`: the bounds.

Do (from the Kirsch folder; no model, no key, none of the Setup state is used):

```bash
cd <kirsch folder>
env -u XDG_CONFIG_HOME -u XDG_STATE_HOME go test ./internal/app -count=1 -run 'TestNewSessionWaitsForStragglerHook|TestNewSessionStragglerBlockFailsClosed|TestNewSessionStragglerCutAtBound|TestStragglerOutstandingAtSealIsRecorded'; echo "exit $?"
```

Expected: `ok` for the package and `exit 0`. `FAIL` or `exit 1` means the clause is broken and the
box does not pass.

- [ ] m85-d11 step 12: the command above printed `ok` and `exit 0`. **Not testable by hand:** the screen cannot drive `/new` during a running command, so the clauses of this box (hook order, both `hook_ran` lines) are ticked on the named tests alone and were not seen on the screen.

**m85-d11 step 13 — A `block` hook makes the new session read-only (not testable by hand; no tokens).**

This is the second clause of box 8, and it needs the same state as step 12: a `/new` submitted
while a command runs, with a failing `block` `command_finished` hook. The composer takes no
input then (`internal/tui/update.go:977-979`, `:1086-1088`), so the clause cannot be driven by hand
for the reason given in step 12, and the screen cannot show the `read-only` segment or the notice for it.
The read-only state after a `block` hook fails on the first screen of the new session
is shown by hand in box 9 (step 14), where a `patch_applied` hook sets it and `/new` is typed
while the composer is idle. What only a running command gives, the straggler's own failure
carried into the new session, is covered by `TestNewSessionStragglerBlockFailsClosed`
(`internal/app/hooks_new_test.go:223`), which step 12's command runs.

- [ ] m85-d11 step 13: step 12's `go test` command printed `ok` and `exit 0`, so that test passed. **Not testable by hand:** the screen cannot show the read-only state for a straggler's failure; the operator has not seen it.

### m85-d11 — Box 9: `/new` twice after read-only (`:53`)

The box: once read-only is set by any `block` hook, `/new`, twice: each new session shows the read-only status segment and one read-only notice naming the hook from its first screen, and each new session's file holds a `read_only` line.

**m85-d11 step 14 — Two `/new` in a read-only process (spends tokens).** Set up:

```bash
m8_cfg <<EOF
[[hooks]]
name     = "gate"
event    = "patch_applied"
run      = ["$T/hooks/fail.sh"]
on_error = "block"
EOF
cd "$T/repo" && "$KIRSCH_BIN" --new
```

Do: type P1 and press Enter; press `y`; the read-only notice and segment appear. Type `/new` and press Enter. Read the first screen. Type `/new` and press Enter again. Read the first screen. `/quit`. Then:

```bash
grep -c '"type":"read_only"' "$(m8_sess 1)"
grep -c '"type":"read_only"' "$(m8_sess 2)"
```

Expected: after each `/new`, the first screen shows the `read-only` segment and exactly one notice starting `read-only: hook "gate" (patch_applied) failed: exit status 1`. Each command prints `1` or more. The newest file is the second new session and the second-newest the first new session (`m8_sess 3` is the original).

- [ ] m85-d11 step 14: each of the two new sessions showed the `read-only` segment and one notice naming `gate` from its first screen, and each file held a `read_only` line.

Clean up: `m8_cfg </dev/null` and `m8_reset` (prints nothing).

### m85-d11 — Box 10: quit while `/new` runs a sleeping start hook (`:54`)

The box: quit (`/quit`) while a `/new` runs a sleeping `block` `session_start` hook: Kirsch exits as a quit does, not with exit 1.

**m85-d11 step 15 — A quit during `/new` (no tokens).** The helper `flag-sleep.sh` sleeps only while a flag file exists. Set up:

```bash
m8_cfg <<EOF
[[hooks]]
name     = "sleepstart"
event    = "session_start"
run      = ["$T/hooks/flag-sleep.sh", "$T/out/sleep-new.flag", "$T/out/pids-new.txt"]
timeout  = "30s"
on_error = "block"
EOF
echo "$T/out/sleep-new.flag"
: > "$T/out/pids-new.txt"
cd "$T/repo" && "$KIRSCH_BIN" --new; echo "exit $?"
```

The start succeeds at once (no flag). In the second Terminal, `touch` the flag file (the path `echo` printed). In Kirsch, type `/new` and press Enter. While the status bar shows `hook "sleepstart": <N>s left`, press Ctrl+C twice, quickly (within the double-press window, `DoubleInterrupt`).

**What the keyboard can and cannot do here.** While `/new` waits, `/new` has set the composer busy (`internal/tui/update.go:1537-1541`) and Enter is swallowed (`:977-979`, and the comment at `:1527-1559`), so `/quit` cannot be typed and sent: the box's exact wording, "quit (`/quit`)", cannot be driven by hand. Esc does nothing (`cancelTurn` returns at once while `/new` is pending, `:1800-1831`). The one live key is a **double Ctrl+C** (`:936-942`): it quits with the reason `cancel` (`QuitCancel`) from any mode. The reason for `/quit` is `exit`, and the two differ only in the `reason` value a `session_end` hook would be given (`endReason`, `cmd/kirsch/main.go:620-638`). Both are quits, not a refusal, so the clause being tested, "Kirsch exits as a quit does, not with exit 1", is what step 15 checks with Ctrl+C twice.

Expected: Kirsch exits within a few seconds; the Terminal prints `exit 0` (`exitStatus(nil)` is 0, `cmd/kirsch/main.go:140-143`, and `endTUI` returns nil for a quit with no `session_end` hook failure, `:680-752`; the exact status is not run in code here, which is why it is the tick) and prints no line `kirsch: new session refused by hook` (`doc/hooks.md`, "A quit that is already under way is never turned into this exit"). A printed `exit 1` with that line fails the step. Then `m8_gone "$T/out/pids-new.txt"` prints `gone:` twice.

The `/quit` wording is covered by tests, which the operator runs:

```bash
cd <kirsch folder>
env -u XDG_CONFIG_HOME -u XDG_STATE_HOME go test ./internal/app ./cmd/kirsch ./internal/tui -count=1 -run 'TestEndSessionDuringNewSessionStart|TestQuitDuringNewKeepsReadOnlyForExitTail|TestQuitDuringNewThenRefusedPrintsEveryLineOnce|TestQuitReasonFromQuitPaths'; echo "exit $?"
```

Expected: `ok` for each of the three packages and `exit 0`. `TestEndSessionDuringNewSessionStart`
(`internal/app/hooks_new_test.go:525`) is the quit during a sleeping `session_start` of a `/new`, for both
`on_error` values, with no refusal latch; `TestQuitReasonFromQuitPaths` (`internal/tui/hookstatus_test.go:16`)
pins `/quit` to `exit` and the double Ctrl+C to `cancel`.

- [ ] m85-d11 step 15: a double Ctrl+C during the sleeping `/new` hook ended Kirsch with `exit 0`, no refusal line, and the hook's processes were gone; and the test command printed `ok` three times and `exit 0`. **`/quit` itself is not testable by hand** while `/new` waits (the composer is closed), so that part of the box is ticked on the tests alone.

Clean up: `rm -f "$T/out/sleep-new.flag"` and `m8_cfg </dev/null`.

### m85-d11 — Box 11: `kirsch resume` after a refusal (`:55`)

The box: after a start or a `/new` that a `block` `session_start` hook refused, `kirsch resume` opens the last conversation that had turns, not an empty one, and the refused session's file is still in the state directory with its hook line.

**m85-d11 step 16 — Resume skips the refused session (spends tokens).** Set up:

```bash
m8_cfg <<EOF
[[hooks]]
name     = "flagstart"
event    = "session_start"
run      = ["$T/hooks/flag-fail.sh", "$T/out/block-resume.flag"]
on_error = "block"
EOF
echo "$T/out/block-resume.flag"
cd "$T/repo" && "$KIRSCH_BIN" --new
```

Do: type `Reply with the single word: ready` and press Enter, wait for the reply. In the second Terminal, `touch` the flag. In Kirsch, type `/new` and press Enter: Kirsch exits with `kirsch: new session refused by hook "flagstart"` and `exit 1` (as in step 11). Then, in the first Terminal, delete the flag (`rm -f "$T/out/block-resume.flag"`), and run:

```bash
grep -c '"type":"hook_ran"' "$(m8_sess 1)"
grep -c '"type":"turn' "$(m8_sess 1)"
cd "$T/repo" && "$KIRSCH_BIN" session list
cd "$T/repo" && "$KIRSCH_BIN" resume
```

Expected:

- The newest file (the refused session) holds a `hook_ran` line (`1` or more) and no turn line (`0`; text not confirmed in code: the names of the turn line types, which this grep assumes start with `turn`). The file is still there.
- `session list` prints newest first (`doc/usage.md:1007-1008`), and earlier steps left other sessions in this workspace, so it shows several rows. The **first** row is the conversation with the turn: its turns column is `1`, its status `success` and its prompt column starts `Reply with the single word: ready`. The refused session has no row, because a session with no turn is hidden (`doc/usage.md:1017`); no row shows `-` for its turns at the top. (The list's wording was read from `doc/usage.md`, not from the code.)
- `resume` opens the conversation: the transcript holds your message `Reply with the single word: ready` and the reply, not an empty screen. `/quit`.

- [ ] m85-d11 step 16: the refused session's file was still there with a `hook_ran` line and no turn, and `kirsch resume` opened the conversation with the `ready` turn.

Clean up: `m8_cfg </dev/null`.

### m85-d11 — Box 12: double Ctrl+C during a `patch_applied` hook (`:56`)

The box: while a `patch_applied` hook sleeps, a double Ctrl+C quits at once and the hook's child process is gone.

**m85-d11 step 17 — Force quit kills the hook (spends tokens).** Ctrl+C goes only to Kirsch in this Terminal. Set up:

```bash
m8_cfg <<EOF
[[hooks]]
name    = "sleeper"
event   = "patch_applied"
run     = ["$T/hooks/sleep-pid.sh", "$T/out/pids-force.txt"]
timeout = "60s"
EOF
cd "$T/repo" && "$KIRSCH_BIN" --new; echo "exit $?"
```

Do: type P1 and press Enter; press `y`. When the status bar shows `hook "sleeper": <N>s left`, press Ctrl+C twice, quickly. Expected: Kirsch quits at once (well inside the 60-second timeout) and the Terminal returns to the shell prompt with an `exit <n>` line (the code is not confirmed in code). Then:

```bash
cat "$T/out/pids-force.txt"
m8_gone "$T/out/pids-force.txt"
```

Expected: two ids, then `gone:` for both (`doc/hooks.md`, security note 4: a force quit kills the hook's process group before it waits for anything).

- [ ] m85-d11 step 17: a double Ctrl+C quit Kirsch while the hook slept, and `m8_gone` printed `gone:` for both ids.

Clean up: `m8_cfg </dev/null` and `m8_reset` (prints nothing).

### m85-d11 — Box 13: Ctrl+C while a `session_start` hook sleeps (`:57`)

The box: press Ctrl+C in the terminal while a `session_start` hook sleeps: Kirsch exits and the hook's child process is gone.

**m85-d11 step 18 — Ctrl+C at start (no tokens).** Set up:

```bash
m8_cfg <<EOF
[[hooks]]
name    = "sleeper"
event   = "session_start"
run     = ["$T/hooks/sleep-pid.sh", "$T/out/pids-start.txt"]
timeout = "60s"
EOF
cd "$T/repo" && "$KIRSCH_BIN" --new; echo "exit $?"
```

Expected: before any screen is drawn, the Terminal prints `kirsch: running hook sleeper (limit 1m0s)` (the limit is the timeout as Go prints a duration, so `1m0s` for `"60s"`: `internal/app/hooks.go:1544` and `:1232`). Press Ctrl+C once. Kirsch exits, and the Terminal prints `exit 130` (`doc/hooks.md`, "Exit codes in the terminal UI": a SIGINT while the `session_start` hooks run gives 130, the hook killed first). Then `m8_gone "$T/out/pids-start.txt"` prints `gone:` twice.

- [ ] m85-d11 step 18: Ctrl+C during the `session_start` hook ended Kirsch with `exit 130`, and both process ids were gone.

Clean up: `m8_cfg </dev/null`.

### m85-d11 — Box 14: a project hook and trust (`:58`)

The box: a hook in `.kirsch/config.toml` is ignored with a notice until `kirsch trust`; after trust it runs; after an edit to the file it is ignored again.

**m85-d11 step 19 — Untrusted, trusted, edited (no tokens).** Trust is the one state this file leaves behind: it stays in `$T/data/trust.json` until you delete `$T`. Set up:

```bash
m8_cfg </dev/null
mkdir -p "$T/repo/.kirsch"
cat > "$T/repo/.kirsch/config.toml" <<EOF
[[hooks]]
name  = "proj"
event = "session_start"
run   = ["$T/hooks/append.sh", "$T/out/proj.jsonl"]
EOF
cd "$T/repo" && "$KIRSCH_BIN" --new
```

Expected (untrusted): the first screen holds a notice `project files not trusted: run kirsch trust to use 1 hook from .kirsch` (`cmd/kirsch/trust.go:65`). `/quit`. Then `[ -e "$T/out/proj.jsonl" ] && echo "RAN" || echo "not run"` prints `not run`.

Do: `cd "$T/repo" && "$KIRSCH_BIN" trust`. Expected: the workspace path, the file under `config:`, a line for the hook with its event `session_start`, `on_error` `warn`, timeout `5s` and the argument list with each argument quoted (`doc/hooks.md`, "Project hooks and trust"; text not confirmed in code: the exact layout of that line), then the prompt `trust these files? [y/N] ` (`cmd/kirsch/trust.go:477`). Type `y` and press Enter.

Do: `cd "$T/repo" && "$KIRSCH_BIN" --new`. Expected (trusted): no not-trusted notice. `/quit`. Then `grep -c '' "$T/out/proj.jsonl"` prints `1`.

Do: change the file by one line, then start again:

```bash
printf '# edited\n' >> "$T/repo/.kirsch/config.toml"
cd "$T/repo" && "$KIRSCH_BIN" --new
```

Expected (edited): the not-trusted notice is back. `/quit`. Then `grep -c '' "$T/out/proj.jsonl"` still prints `1`.

- [ ] m85-d11 step 19: the project hook did not run and a not-trusted notice showed; after `kirsch trust` and `y` it ran once; after the edit the notice returned and it did not run again.

Clean up: `rm -f "$T/repo/.kirsch/config.toml"` (this throwaway folder only). The trust record for the old bytes stays in `$T/data/trust.json` (no command removes it); it is deleted with `$T`.

### m85-d11 — Box 15: `kirsch doctor` lists hooks and runs none (`:59`)

The box: `kirsch doctor` lists the hooks, their source and whether each binary resolves, and runs none.

**m85-d11 step 20 — The doctor report (no tokens).** Set up: a global hook that would write a file if it ran, a global hook whose program does not exist, and an untrusted project hook.

```bash
m8_cfg <<EOF
[[hooks]]
name  = "docg"
event = "session_start"
run   = ["$T/hooks/append.sh", "$T/out/doctor-ran.jsonl"]

[[hooks]]
name  = "missing"
event = "patch_applied"
run   = ["kirsch-no-such-hook-program"]
EOF
mkdir -p "$T/repo/.kirsch"
cat > "$T/repo/.kirsch/config.toml" <<EOF
[[hooks]]
name  = "projdoc"
event = "session_end"
run   = ["$T/hooks/append.sh", "$T/out/doctor-ran.jsonl"]
EOF
cd "$T/repo" && "$KIRSCH_BIN" doctor
[ -e "$T/out/doctor-ran.jsonl" ] && echo "A HOOK RAN" || echo "no hook ran"
```

Expected:

- A line `ok  hooks: 3 hooks (2 global, 1 project); 2 taken, 1 not taken` (`internal/doctor/hooks.go:67-71`).
- A `hook` line for each, in order: `docg` with status `ok` (it resolves), `missing` with status `warn` (its program is not found; `fail` applies only to a `block` hook on `session_start`), and `projdoc` with status `warn` and the words `ignored until kirsch trust` (`internal/doctor/hooks.go:141`). Each line names the hook's event, its source (`global` or `project`) and the config file; a project hook says `not trusted`; each shows `run[0]` and the number of arguments, never the arguments (`internal/doctor/hooks.go:174-175`). The wording of the "found" part is not confirmed in code.
- The last line is `no hook ran`.

- [ ] m85-d11 step 20: doctor printed the `hooks` line and one `hook` line each for `docg`, `missing` and `projdoc` with their source and resolution, and `no hook ran`.

Clean up: `rm -f "$T/repo/.kirsch/config.toml"` and `m8_cfg </dev/null`.

### m85-d11 — Box 16: `kirsch run` with hooks (`:60`)

The box: after m8-d2 and m8-d3: `kirsch run` with a failing `block` `session_start` hook exits 4 and makes no model call; with a failing `block` `patch_applied` hook the run goes on read-only and exits 4; SIGINT during a run with a `session_end` hook: the hook runs with reason `cancel`, its `activity` lines come before `session_ended`, and the run exits 130. Steps 21 and 22 use the approval file of Setup.

**m85-d11 step 21 — A failing start hook, no model call (no tokens).** The key is removed in a subshell, so no call could spend anything. Set up and do:

```bash
m8_cfg <<EOF
[[hooks]]
name     = "blockstart"
event    = "session_start"
run      = ["$T/hooks/fail.sh"]
on_error = "block"
EOF
( unset OPENCODE_API_KEY KIRSCH_OPENCODE_API_KEY; cd "$T/repo" && "$KIRSCH_BIN" run --json --approve "$T/approve/policy.toml" -- "Say hello." > "$T/out/run-blockstart.jsonl"; echo "exit $?" )
grep -c '"type":"usage"' "$T/out/run-blockstart.jsonl"
grep -o -e '"type":"error"' -e '"kind":"hook_blocked"' -e '"status":"denied"' "$T/out/run-blockstart.jsonl"
```

Expected: `exit 4`, and one line on standard error starting `kirsch run: ` (`cmd/kirsch/run_driver.go:385-386`). `grep -c` prints `0`: no `usage` line, so no model call. The matches `"type":"error"`, `"kind":"hook_blocked"` and `"status":"denied"` appear in that order (`cmd/kirsch/run_driver.go:371-376`; `doc/hooks.md`, "A blocked start").

- [ ] m85-d11 step 21: the run exited 4, the stream held an `error` of kind `hook_blocked` and `session_ended` with `denied`, and there was no `usage` line.

Clean up: `m8_cfg </dev/null`.

**m85-d11 step 22 — A failing `patch_applied` hook, the run goes on read-only (spends tokens).** Set up and do:

```bash
m8_reset
m8_cfg <<EOF
[[hooks]]
name  = "rec"
event = "patch_applied"
run   = ["$T/hooks/append.sh", "$T/out/run-patch.jsonl"]

[[hooks]]
name     = "blockpatch"
event    = "patch_applied"
run      = ["$T/hooks/fail.sh"]
on_error = "block"
EOF
cd "$T/repo" && "$KIRSCH_BIN" run --json --approve "$T/approve/policy.toml" -- "In calc/divide_test.go add one test, TestDivideNegative, that checks Divide(-6, 3) returns -2. Make one apply_patch call. Do not run any command. Then say done." > "$T/out/run-blockpatch.jsonl"; echo "exit $?"
grep -o -e '"type":"read_only"' -e '"source":"[a-z]*"' -e '"event":"patch_applied"' "$T/out/run-blockpatch.jsonl"
grep -o '"approval":"[a-z-]*"' "$T/out/run-patch.jsonl"
tail -n 1 "$T/out/run-blockpatch.jsonl"
git -C "$T/repo" status --short
```

Expected: `exit 4`. A `read_only` line with `"active":true`, `"source":"blockpatch"` and `"event":"patch_applied"` (`doc/headless.md`, `read_only`; `doc/hooks.md`, "Hooks in `kirsch run`"). The `rec` hook's payload reads `"approval":"policy-file"`. The last line of the stream is `session_ended`, so the run went on to its normal end after the hook failed. `git status --short` lists ` M calc/divide_test.go`: the patch was applied before the hook failed. The run's exit is 4 because it entered the read-only state (`doc/headless.md:56`). If the model made no patch, the box is not shown; run again with the wording tightened.

- [ ] m85-d11 step 22: the run wrote a `read_only` line naming `blockpatch`, went on to `session_ended`, and exited 4.

Clean up: `m8_cfg </dev/null` and `m8_reset` (prints nothing).

**m85-d11 step 23 — SIGINT during a run with a `session_end` hook (spends tokens).** Ctrl+C goes only to `kirsch run` in this Terminal, because the stream is redirected to a file and nothing is piped. Set up and do:

```bash
m8_cfg <<EOF
[[hooks]]
name  = "endrec"
event = "session_end"
run   = ["$T/hooks/append.sh", "$T/out/run-end.jsonl"]
EOF
cd "$T/repo" && "$KIRSCH_BIN" run --json --approve "$T/approve/policy.toml" -- "Write a long essay of at least 3000 words on the history of the Go language. Use no tools." > "$T/out/run-sigint.jsonl"; echo "exit $?"
```

About 5 seconds after you press Enter, press Ctrl+C once. Then:

```bash
grep -n -E '"type":"(activity|session_ended)"' "$T/out/run-sigint.jsonl"
grep -o '"reason":"[a-z]*"' "$T/out/run-end.jsonl"
```

Expected: `exit 130`. The `grep -n` shows `activity` lines (`"kind":"hook"`, a `label` that starts `endrec`, first `"active":true`, then `"active":false`) with line numbers lower than the `session_ended` line, whose `status` is `interrupted`. The second command prints `"reason":"cancel"` (`doc/hooks.md`, "Signals and the end of a run"). If there is no `session_ended` line, the hook's `activity` lines may be lost on the fallback path (`doc/hooks.md`, "On the fallback path the lines that were still queued ... can be lost"): write that in the Notes; `run-end.jsonl` must still hold the `cancel` line. The timing is yours: if the model had already finished, the run exits 0; start again and press Ctrl+C sooner.

- [ ] m85-d11 step 23: the run exited 130, the `endrec` hook ran with `"reason":"cancel"`, and its `activity` lines came before `session_ended` in the stream.

Clean up: `m8_cfg </dev/null`.

---

## Gate

Covers: m8-d12 and m85-d11 (`milestone-8.5-hooks.md:61`: "M8's acceptance list passes too; the two lists are accepted together for `v0.4.0`").

**m85-d11 step 24 — Both lists pass together.** Not a new test. In your copy, read the boxes of the M8 section (m8-d12 steps 1 to 6) and the M8.5 section (m85-d11 steps 1 to 23):

Run it from the Kirsch folder (the script path is relative to it, and the copy lives in
`plan/testing/manual/user-testing/`, as in the checklists of earlier milestones):

```bash
cd <kirsch folder>
bash scripts/plan-status.sh plan/testing/manual/user-testing/milestone-8-YYYY-MM-DD.md
```

Expected: the lines for `M8 boxes (4)` and `M8.5 hooks boxes (17)` both read `open=0` and `failed=0`, with every box ticked by you, and the Notes of your copy hold every "if the model did not..." retry you made. (The `Gate` line still shows its own boxes open at this point.)

- [ ] m85-d11 step 24: every box of the M8 and M8.5 sections of this copy is ticked (`open=0 failed=0` on both lines).

**The tag.**

**ONE-WAY.** A `v*` tag pushed to the remote publishes a public release through the release workflow. Agents cannot push tags or publish the wiki; both are the operator's. Do not push the tag until step 24 is ticked. `plan/PROGRESS.md` lists the release items at the time of writing. Settled: the `## [Unreleased]` CHANGELOG heading (renamed to `## [0.4.0] — 2027-01-02` by the release prep of 2027-01-02, with a new empty `## [Unreleased]` above it), `README.md` line 66 and `milestone-8.md` line 48 (both in the m8-d12 prep, commit f402b66); the README has no hooks section (operator default, 2026-12-30); and the `plan/PROGRESS.md` item "`[verify]` joins the wiki Configuration page at the v0.4.0 wiki update", settled by the note in `doc/wiki/Home.md` that the three configuration pages do not cover the keys added in v0.4.0 (`[verify]`, worktrees, `[[hooks]]`) and point to the user documentation; the operator may ask for the keys on the page instead. Still open before the tag: the git 2.55 CI job of m8-d9 Q28, the re-publish of the wiki pages, and the docs site (maidens.co.za/kirsch/docs), which must carry the headless and hooks pages that the wiki Home links to; the operator publishes it outside this repository. Read `plan/PROGRESS.md` first and settle them.

**The release date.** The release text says the release is dated 2027-01-02. If the tag is pushed on another day, correct every copy first, in one commit, before step 25. The copies are: `CHANGELOG.md:10` (`## [0.4.0] — 2027-01-02`), `README.md:16` (`2 January 2027`), `README.md:119` (`released 2027-01-02`), `README.md:126` (`v0.4.0 (2027-01-02)`) and `doc/wiki/Home.md:5` (`2 January 2027`); check them again with `grep -rnF '2027-01-02' README.md CHANGELOG.md doc` and `grep -rnF '2 January 2027' README.md CHANGELOG.md doc`.

- [ ] Release date: the tag day is 2027-01-02, or all five copies above were corrected to the tag day before step 25.

**m85-d11 step 25 — The tag commit is on `main` and CI is green.** Run in a **new Terminal window**,
not the test window: the test window has `XDG_CONFIG_HOME` pointing at the throwaway folder, so
`gh` would not find its login there. (In the test window, `env -u XDG_CONFIG_HOME gh ...` does the
same for one command.)

```bash
cd <kirsch folder>
git fetch origin
git rev-parse origin/main
gh run list --branch main --limit 3
```

Expected: `origin/main` is the commit you tested, or a later commit that holds only the release preparation. Write down the id the tag will go on: ______. The newest `CI` run for it shows `completed` and `success`.

- [ ] m85-d11 step 25: the tag commit is on `main` and its CI run is green.

**m8-d12 step 7 and m85-d11 step 26 — Tag `v0.4.0`, once, for M8 and M8.5 together.** ONE-WAY. Use the new Terminal window of step 25 (the `gh` call needs your real `gh` login). With the commit id of step 25:

```bash
cd <kirsch folder>
git tag -a v0.4.0 -m "Kirsch v0.4.0" <commit id>
git push origin v0.4.0
gh run list --workflow release.yml --limit 1
```

Expected: the tag is pushed once, and a `Release` run starts; when it finishes it shows `completed` and `success`.

- [ ] m8-d12 step 7: the tag `v0.4.0` was pushed once, together with m85-d11, and the `Release` run succeeded.
- [ ] m85-d11 step 26: the same tag `v0.4.0` covers M8.5; no second tag was made.

When this section is done, tell the crew, who record the close in `plan/PROGRESS.md`.
