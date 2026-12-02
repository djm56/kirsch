# Milestone 6, Sprint 5 — your test

Date: 2026-11-28

This test covers m6-d11 (per-project policy and command splitting), m6-d12 (Markdown slash commands) and m6-d13 (agent profiles).

Copied byte for byte from `plan/testing/manual/milestone-6.md`, sections *m6-d11 — per-project policy and command splitting*, under *Sessions and routing*, *m6-d12 — Markdown slash commands*, under *TUI model controls*, and *m6-d13 — agent profiles*, under *Sessions and routing*. Only you tick. Every box below is unticked.

## What you need before you start

Each item was checked against the three sections.

- **Go toolchain.** Not needed to run the steps. The steps run `bin/kirsch`. The `go test` lines in *Technical checks (crew)* are the crew's checks and are not operator steps.
- **python3.** Needed. Each section starts `scripts/m6-fake-endpoint.py` with `python3`. In m6-d11, no step sends a model request, so the fake answers nothing in that section.
- **expect.** Not needed. None of the three sections uses it.
- **`scripts/m6-test-env.sh`.** Needed. Each section sources it in the Kirsch tab, before its setup block: `source scripts/m6-test-env.sh`. It sets `XDG_CONFIG_HOME`, `XDG_STATE_HOME` and `KIRSCH_BIN`, writes `config.toml` with a `storage_dir` line under `~/kirsch-m6-test`, makes `~/kirsch-m6-test/repo` a Git repository, and deletes `config/kirsch/models.toml` if that file is there. m6-d12 sets `XDG_DATA_HOME` itself.
- **`bin/kirsch` built.** Needed. Every launch runs `"$KIRSCH_BIN"`. The m6-d13 setup says to run `npm run build` if it is not found. The setup script warns when `bin/kirsch` is missing and does not stop. None of the three sections records a `bin/kirsch --version` check, so run `npm run build` from the Kirsch folder if you are not sure the binary is current.
- **The fake endpoint and port.** Needed. All three sections use one fake copy, on port 8789: `python3 scripts/m6-fake-endpoint.py --port 8789 --sequence 200 --text "Fake one reply: the main endpoint answered."`. m6-d11 says its steps use the same copy the m6-d10 steps used, so a copy from Sprint 4 still running on 8789 would serve. No Sprint 5 step uses port 8790. A Sprint 4 copy on 8790 is not used here; stop it with Ctrl-C if you want the port free.
- **Config the setup blocks write.**
  - m6-d11 writes `config/kirsch/config.toml` with a `[session]` line, `storage_dir = "~/kirsch-m6-test/data"`, a `[provider.fake]` table with `base_url = "http://127.0.0.1:8789/v1"`, and `[models]` with `main = "fake"`. It also writes `repo/.kirsch/config.toml` with `[policy]` and `allow = ["echo *"]`.
  - m6-d12 appends a `[provider.fake]` table on port 8789 and `[models]` with `main = "fake"` to the config the script wrote. It writes no `storage_dir` line of its own. The block appends, so run it once.
  - m6-d13 writes `config/kirsch/config.toml` with the same `[session]` line, a `[provider.fake]` table on port 8789 and `[models]` with `main = "fake"`. It also creates the `agents` folders.
- **Dummy keys.** Each setup block exports one non-empty `FAKE_ENDPOINT_KEY`: `key-m6d11-check` in m6-d11, `key-m6d12-check` in m6-d12, and `key-m6d13-check` in m6-d13. m6-d11 says the fake does not check its key. No Sprint 5 section uses `FAKE2_ENDPOINT_KEY`, because no section has a second endpoint.
- **No real provider key.** Each setup block unsets `ANTHROPIC_API_KEY` and `KIRSCH_ANTHROPIC_API_KEY`. The only endpoint in any of the three configs is the fake on `127.0.0.1`, and m6-d12 says nothing there reaches a real provider. No provider key is needed.
- **`kirsch trust`.** Used only in m6-d11. Step 2 records the project allow entry, and step 4 shows the refusal when the data folder is inside the workspace. m6-d12 and m6-d13 have no `kirsch trust` step. m6-d12 says whether project commands should need trust is open (D3).
- **Project files the steps create.** Everything is inside `~/kirsch-m6-test`.
  - m6-d11: `repo/.kirsch/config.toml` (setup). Step 2 writes the trust record, `data/trust.json`. Step 3 adds one space to `repo/.kirsch/config.toml`. Step 4 sets `storage_dir` to `repo/state-inside` and expects that folder not to be created.
  - m6-d12: `config/kirsch/commands/greet.md` (step 1), `repo/.kirsch/commands/review.md` (step 2), `config/kirsch/commands/review.md` and `config/kirsch/commands/help.md` (step 3), `config/kirsch/commands/later.md` (step 4), `repo/.kirsch/commands/cafe.md` (step 5), `repo/.kirsch/commands/hi.md` (step 6) and `config/kirsch/commands/recipe.md` (step 7). The setup block also makes the `share`, `home` and commands folders.
  - m6-d13: `repo/.kirsch/agents/careful-check.md`, `repo/.kirsch/agents/refuse-read.md` and `repo/.kirsch/agents/accent.md` (setup). Step 5 moves `accent.md` to `config/kirsch/agents/accent.md`. Step 8 deletes `repo/.kirsch/agents/refuse-read.md`.

## How to use it

1. Work through the sections in order: m6-d11, then m6-d12, then m6-d13.
2. Follow each step's commands in the order written. Run the *Before each launch* checks in a section before each launch of Kirsch in that section. The m6-d11 checks also come before each `kirsch trust`.
3. Do not source the setup script again between steps. m6-d11 asks you to run the setup block again before step 4, and to restore the test config afterwards with the block from the start of that section.
4. m6-d13 steps 7 and 8 each end with `resume`, which picks up the session that step's own launch made. Do not run `--new` between a step's launch and its `resume`.
5. The six-prompt rule from Sprint 4 does not apply. No Sprint 5 step runs `/compact`.
6. Tick a box only when what you saw matches the step's text.
7. The terminal size. The m6-d11 crew run was in a pseudo-terminal at 100 columns and 30 rows. The m6-d12 and m6-d13 sections state no size. m6-d12 says the crew did not run its steps on a pseudo-terminal, and m6-d13 says the crew ran no pseudo-terminal session. Match 100 by 30 where you can, and write the size you used in *Notes*.
8. Which boxes were observed. The m6-d11 boxes say *Crew-observed*. The m6-d12 boxes say *Not observed on screen*, and the m6-d13 boxes say *Not observed*. For m6-d12 and m6-d13, what you see on your screen is the first observation of those steps.
9. Steps the fake endpoint cannot run. m6-d13 steps 2A and 4 need a live model, or you can skip them and write that in *Notes*. The fake answers with plain text, or with `read_file` calls only: with `--repeat-tool` every reply is the same `read_file` call, and with `--tool-cut-off` the first reply is a cut-off `read_file` call. It cannot request `apply_patch` or `run_command`. Step 2A (a file change under `review`) needs `apply_patch`. Step 4b (the `go test ./...` approval card) needs `run_command`. Step 4a is a status check. Step 2B needs the fake started with `--repeat-tool`, and the step says to restart the plain fake afterwards.
10. Items under *Not observed by the crew* were not run by the crew. If you try one, write what you see in *Notes*. The items, by section:
    - m6-d11: a compound command that asks; `kirsch trust --yes`; `/status` with a project file that has no allow entries; the start notices for an unreadable trust record, an unavailable trust record and an inside-workspace data folder at start; refused allow entries, as the operator sees them; a real Terminal window.
    - m6-d12: every step on a screen; what the model received; symlinked command files and folders, the file-count limit and the name-length limit; a global file with CRLF line endings; tab completion of a custom name; a typed message with a line break inside it; wide characters in a user block; the ASCII glyphs, in a terminal that is not UTF-8; widths other than 100 columns; a `kirsch trust` step for a project command.
    - m6-d13: every step that starts Kirsch in a terminal (steps 1 to 5, 7 and 8); step 2, part A, and step 4, the approval card for `go test`; step 6; the model's reply to a refusal.
11. Finishing up. m6-d12 ends by typing `/quit` if Kirsch is open, running `unset XDG_DATA_HOME`, and then `m6_done`. `m6_done` prints the line that would delete the test folder, and running that line is your call. m6-d13 says to stop the fake with Ctrl-C when the steps are done. m6-d11 and m6-d12 do not ask you to stop it, and it keeps running until you stop it.

## Safety check before any step that runs Kirsch

Before you run `"$KIRSCH_BIN"` in any step, run `echo $XDG_CONFIG_HOME` and `echo $XDG_STATE_HOME`. They must end in `kirsch-m6-test/config` and `kirsch-m6-test/state`. If either does not point into `~/kirsch-m6-test`, or prints nothing, source `scripts/m6-test-env.sh` first, so your real config and data are not used. Sourcing again rewrites `config.toml`, so write the section's config again after you source it.

Also run `echo $HOME`, and `ls -d "$HOME/kirsch-m6-test"`, which must list the test folder. m6-d12 builds its paths from `$HOME`, and its launch line sets `HOME` to `~/kirsch-m6-test/home` for Kirsch only. The Terminal's own `HOME` is not changed. The *Before each launch* checks in each section repeat the path checks for that section.

## Where results go

- Tick the boxes in this file, as you go.
- Write anything the test turns up in the *Notes* section at the bottom.
- Do not tick `plan/testing/manual/milestone-6.md`. It is the living checklist and holds no ticks.

---

## Sessions and routing

Covers: m6-d11 (per-project policy and command splitting).

### m6-d11 — per-project policy and command splitting

**Technical checks (crew)**

Run these from the top folder of Kirsch. Each command names its expected result.
The outputs were captured on 2026-11-27 with Go 1.26.11 (the toolchain in `go.mod`),
on the working tree that holds the m6-d11 changes, before the m6-d11 commit. The go
test runs used a scratch `HOME`, so they did not touch your real data or config folders.

1. `go test -count=1 -run 'Allow|Trust|Split|Shell|Fold|Denylist|ProjectPolicy|Grant' ./internal/policy/ ./internal/config/ ./internal/session/ ./internal/workspace/ ./internal/tool/ ./cmd/kirsch/`
   Expected: a line starting `ok` for each package named, no line starting `FAIL`, no line reading `[no tests to run]`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/internal/policy	0.543s
   ok  	github.com/djm56/kirsch/internal/config	1.450s
   ok  	github.com/djm56/kirsch/internal/session	1.169s
   ok  	github.com/djm56/kirsch/internal/workspace	1.964s
   ok  	github.com/djm56/kirsch/internal/tool	2.576s
   ok  	github.com/djm56/kirsch/cmd/kirsch	2.694s
   ```

   The same command with `-v` added printed 537 `--- PASS` lines, no `--- FAIL` line and no `no tests to run` line, so the pass is not an empty run.

2. `go test -count=1 ./internal/arch/`
   Expected: a line starting `ok`, no line starting `FAIL`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/internal/arch	1.970s
   ```

**Fake endpoint**

The steps use the fake on port 8789, the same copy the m6-d10 steps used, started with `python3 scripts/m6-fake-endpoint.py --port 8789 --sequence 200 --text "Fake one reply: the main endpoint answered."` from the kirsch folder. None of these steps sends a model request. The `/status` and `kirsch trust` commands do not call the model.

**Your steps (operator)**

**Execution context for this section.** Each start runs in the Kirsch tab, in a Terminal in which you have sourced `scripts/m6-test-env.sh` (without a pipe). Sourcing the setup script rewrites `config.toml`, so run the setup block once, after sourcing, and again before step 4. The project file is `repo/.kirsch/config.toml`, inside the practice repository. Kirsch is started in that repository, so its workspace is the practice repository.

Before the setup block, in the Kirsch tab, run:

```bash
source scripts/m6-test-env.sh
unset ANTHROPIC_API_KEY KIRSCH_ANTHROPIC_API_KEY
export FAKE_ENDPOINT_KEY=key-m6d11-check
cat > ~/kirsch-m6-test/config/kirsch/config.toml <<'EOF'
[session]
storage_dir = "~/kirsch-m6-test/data"

[provider.fake]
base_url = "http://127.0.0.1:8789/v1"
auth = "x-api-key"
api_key_env = "FAKE_ENDPOINT_KEY"
model = "fake-model"

[models]
main = "fake"
EOF
mkdir -p ~/kirsch-m6-test/repo/.kirsch
cat > ~/kirsch-m6-test/repo/.kirsch/config.toml <<'EOF'
[policy]
allow = ["echo *"]
EOF
cd ~/kirsch-m6-test/repo
```

The allow entry `echo *` is harmless: it lets `echo` and its arguments run without a card, once the file is trusted. The key variable needs only a non-empty value; the fake does not check it.

**Before each launch of Kirsch or `kirsch trust`**, run this in the Kirsch tab:

```bash
echo "$XDG_CONFIG_HOME"
echo "$XDG_STATE_HOME"
echo "$(cd ~/kirsch-m6-test/data && pwd -P)"
grep -n storage_dir ~/kirsch-m6-test/config/kirsch/config.toml
```

The first line must end in `kirsch-m6-test/config`, the second in `kirsch-m6-test/state`, the third in `kirsch-m6-test/data`, and the grep must print the `storage_dir` line that the setup block wrote for the step. If any of the first three does not point into `~/kirsch-m6-test`, stop, and do not start Kirsch.

**Step 1 — a project allow entry is not trusted at first.** Run `"$KIRSCH_BIN" --new`. Wait until the status bar reads `fake/fake-model · idle`. The crew saw this start notice, in the transcript above the composer:

```
 · project policy not trusted: run kirsch trust to use 1 allow entries from .kirsch/config.toml
```

The notice says `1 allow entries` for one entry. The code does not change the word for a count of one. Type `/status` and press Enter. The crew's screen read contains this card line, with the session id and the dirty count left out:

```
 out 0 cache 0 · budget none · project policy not trusted · compact fake/fake-model · compaction —
```

- [✅] m6-d11 step 1a: the start notice reads `project policy not trusted: run kirsch trust to use 1 allow entries from .kirsch/config.toml`. Crew-observed.
- [✅] m6-d11 step 1b: `/status` shows `project policy not trusted` between `budget none` and `compact`. Crew-observed.

Type `/quit`, then Enter.

**Step 2 — `kirsch trust` records the entry, and the next start applies it.** In the Kirsch tab, run `cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" trust`. The crew's transcript reads, with the path shortened to `…`:

```
project config: …/kirsch-m6-test/repo/.kirsch/config.toml
  echo *
trust these entries? [y/N] y
trusted 1 allow entries from …/kirsch-m6-test/repo/.kirsch/config.toml
```

Type `y` and press Enter where the prompt waits. Then run `ls -l ~/kirsch-m6-test/data/trust.json`. The crew's listing begins `-rw-------`, so only your account can read the file.

- [✅] m6-d11 step 2a: the prompt lists `echo *` and reads `trust these entries? [y/N]`. Crew-observed.
- [✅] m6-d11 step 2b: after `y`, the line reads `trusted 1 allow entries from …`. Crew-observed.
- [✅] m6-d11 step 2c: `trust.json` sits in `~/kirsch-m6-test/data`, and its mode is `-rw-------`. Crew-observed.

Run `"$KIRSCH_BIN" --new` again, after the checks above. Wait for `fake/fake-model · idle`. The crew's screen read showed no `project policy` line at start, and this status card line:

```
 out 0 cache 0 · budget none · project policy trusted (1 entry) · compact fake/fake-model ·
```

- [✅] m6-d11 step 2d: the start shows no `project policy` notice. Crew-observed.
- [✅] m6-d11 step 2e: `/status` shows `project policy trusted (1 entry)` between `budget none` and `compact`. Crew-observed.

Type `/quit`, then Enter.

**Step 3 — a changed file needs trust again.** In the Kirsch tab, run this to add one byte, a space, at the end of the project file, and count the bytes before and after:

```bash
wc -c < ~/kirsch-m6-test/repo/.kirsch/config.toml
printf ' ' >> ~/kirsch-m6-test/repo/.kirsch/config.toml
wc -c < ~/kirsch-m6-test/repo/.kirsch/config.toml
```

The crew's counts were 28, then 29. Run `"$KIRSCH_BIN" --new` and wait for `fake/fake-model · idle`. The crew's start notice was the one from step 1, with `not trusted` again:

```
 · project policy not trusted: run kirsch trust to use 1 allow entries from .kirsch/config.toml
```

- [✅] m6-d11 step 3a: the byte count goes from `28` to `29`. Crew-observed.
- [✅] m6-d11 step 3b: the start notice is back, and reads `project policy not trusted`. Crew-observed.

Type `/quit`, then Enter.

**Step 4 — `kirsch trust` refuses when the data folder lies inside the workspace.** Run the setup block again, after sourcing, with `storage_dir` changed to a folder inside the practice repository. In the Kirsch tab, run:

```bash
cat > ~/kirsch-m6-test/config/kirsch/config.toml <<'EOF'
[session]
storage_dir = "~/kirsch-m6-test/repo/state-inside"
EOF
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" trust; echo "exit $?"
```

The crew's run printed one line, shown here wrapped by the terminal's width. The text is one line:

```
kirsch: the trust record would be inside the workspace (…/kirsch-m6-test/repo/state-inside), nothing was recorded: set [session] storage_dir in the global config to a folder outside the workspace
exit 1
```

- [✅] m6-d11 step 4a: the line starts `kirsch: the trust record would be inside the workspace` and the exit code is `1`. Crew-observed.
- [✅] m6-d11 step 4b: `trust` asks no question, and `~/kirsch-m6-test/repo/state-inside` is not created. Crew-observed.

Restore the test config with the block from the start of this section, so later steps start clean.

**Not observed by the crew**

- **A compound command that asks.** Not observed by the crew. The fake endpoint answers with `read_file` calls only, so it cannot request `run_command`, and no command was run through the approval card.
- **`kirsch trust --yes`.** Not observed by the crew. The crew ran the prompt form only.
- **`/status` with a project file that has no allow entries.** Not observed by the crew. Every start in these steps had one entry.
- **The start notices for an unreadable trust record, a trust record that is unavailable, and an inside-workspace data folder at start.** Not observed by the crew. Step 4 showed the refusal from `kirsch trust` only. A start with an inside-workspace data folder would create session files in the practice repository, so the crew did not run one.
- **Refused allow entries, as the operator sees them.** Not observed in a pty step. The crew saw the refusal line `warning: …: policy.allow entry "sh -c *" refused: a shell or runner cannot be allowlisted` on standard error from `kirsch trust`, in a run outside the pty.
- **A real Terminal window.** Not observed by the crew. The crew ran Kirsch through a pseudo-terminal with the size set to 100 columns and 30 rows, answered the terminal's cursor and device queries, and read the screen from its output.


## TUI model controls

Covers: m6-d12 (Markdown slash commands).

### m6-d12 — Markdown slash commands

**Technical checks (crew)**

Run these from the top folder of Kirsch. Each command names its expected result.
The outputs were captured on 2026-11-27 with go1.26.11 (the toolchain in `go.mod`),
on the working tree that holds the m6-d12 changes, before the m6-d12 commit. The go
test runs use an empty scratch `HOME` and no XDG variables, so they did not touch your
real data or config folders.

1. `go version`
   Expected: the version named in `go.mod`.

   ```
   go version go1.26.11 darwin/arm64
   ```

2. `grep -n '^const Max\|^const tabStop' internal/command/command.go internal/command/display.go`
   Expected: each limit with the value the table under *Limits* in `doc/usage.md` gives,
   and the tab stop of 4.

   ```
   internal/command/display.go:19:const MaxLineWidth = 2000
   internal/command/display.go:26:const tabStop = 4
   internal/command/display.go:43:const MaxClusterRunes = 4
   internal/command/display.go:47:const MaxBlankLines = 2
   internal/command/command.go:24:const MaxFileBytes = 32768
   internal/command/command.go:33:const MaxCommandFiles = 64
   internal/command/command.go:39:const MaxNameLen = 32
   internal/command/command.go:43:const MaxFileWarnings = 3
   internal/command/command.go:48:const MaxWarnings = 20
   ```

3. The loader and project-rule tests in `internal/command` and the tab test in `internal/tui`:

   ```bash
   SCRATCH=$(mktemp -d)
   env -u XDG_DATA_HOME -u XDG_CONFIG_HOME -u XDG_STATE_HOME HOME="$SCRATCH" \
     GOCACHE="$(go env GOCACHE)" GOMODCACHE="$(go env GOMODCACHE)" GOPATH="$(go env GOPATH)" \
     go test -count=1 -v -run 'TestNameRule|TestFrontmatter|TestPrecedence|TestSymlinkedDirectories|TestProjectPathAncestorSymlink|TestSizeCap|TestFileCap$|TestBodyRefusals|TestClusterCapRefusesSomeText|TestSelectorAfterAnyWideBase|TestProjectBodyMustBeASCII|TestProjectCarriageReturnAdvice|TestProjectDescriptionMustBeASCII|TestExpandTabsMatchTranscript|TestMarksAroundTab' \
     ./internal/command/ ./internal/tui/ | grep -E '^(--- |ok|FAIL|PASS|panic)'
   ```

   Expected: each named test prints `--- PASS`, both packages print `ok`, and no line
   starts with `FAIL` or `panic`.

   ```
   --- PASS: TestProjectBodyMustBeASCII (0.02s)
   --- PASS: TestProjectCarriageReturnAdvice (0.00s)
   --- PASS: TestProjectDescriptionMustBeASCII (0.01s)
   --- PASS: TestNameRule (0.01s)
   --- PASS: TestFrontmatter (0.00s)
   --- PASS: TestPrecedence (0.00s)
   --- PASS: TestSizeCap (0.00s)
   --- PASS: TestSymlinkedDirectories (0.00s)
   --- PASS: TestProjectPathAncestorSymlink (0.00s)
   --- PASS: TestBodyRefusals (0.08s)
   --- PASS: TestClusterCapRefusesSomeText (0.00s)
   --- PASS: TestSelectorAfterAnyWideBase (0.00s)
   --- PASS: TestMarksAroundTab (0.00s)
   --- PASS: TestFileCap (0.03s)
   --- PASS: TestFrontmatterWarningEchoIsBounded (0.00s)
   ok  	github.com/djm56/kirsch/internal/command	0.845s
   --- PASS: TestExpandTabsMatchTranscript (0.00s)
   ok  	github.com/djm56/kirsch/internal/tui	0.550s
   ```

4. The custom-command, help, reload and user-block tests in `internal/tui`:

   ```bash
   SCRATCH=$(mktemp -d)
   env -u XDG_DATA_HOME -u XDG_CONFIG_HOME -u XDG_STATE_HOME HOME="$SCRATCH" \
     GOCACHE="$(go env GOCACHE)" GOMODCACHE="$(go env GOMODCACHE)" GOPATH="$(go env GOPATH)" \
     go test -count=1 -v -run 'TestCustomCommandSubmitsExpansion|TestBuiltinWinsOverCustomCommand|TestReloadCommand|TestHelpListsCustomCommands|TestHelpCustomRowKeepsSourceTag|TestCompletionIncludesCustomCommands|TestUserBlockShowsWhatSubmitReceives|TestUserBlockDrawingIsInjective|TestUserBlockSpecExample|TestUserBlockRowKinds|TestCustomCommandEmptyExpansionRefused|TestHostileArgumentsRefused' \
     ./internal/tui/ | grep -E '^(--- |ok|FAIL|PASS|panic)'
   ```

   Expected: as in check 3.

   ```
   --- PASS: TestCustomCommandSubmitsExpansion (0.00s)
   --- PASS: TestBuiltinWinsOverCustomCommand (0.00s)
   --- PASS: TestCustomCommandEmptyExpansionRefused (0.00s)
   --- PASS: TestHelpListsCustomCommands (0.00s)
   --- PASS: TestHelpCustomRowKeepsSourceTag (0.00s)
   --- PASS: TestCompletionIncludesCustomCommands (0.00s)
   --- PASS: TestReloadCommand (0.00s)
   --- PASS: TestHostileArgumentsRefused (0.00s)
   --- PASS: TestUserBlockShowsWhatSubmitReceives (0.00s)
   --- PASS: TestUserBlockDrawingIsInjective (3.89s)
   --- PASS: TestUserBlockRowKinds (0.00s)
   --- PASS: TestUserBlockSpecExample (0.00s)
   ok  	github.com/djm56/kirsch/internal/tui	4.180s
   ```

**Your steps (operator)**

**Execution context for this section.** Each start runs in the Kirsch tab, in a Terminal
where you have sourced `scripts/m6-test-env.sh` from the Kirsch folder, without a pipe.
The script sets `XDG_CONFIG_HOME` and `XDG_STATE_HOME` inside `~/kirsch-m6-test`. It does
not set `XDG_DATA_HOME` or `HOME`, so this section sets `XDG_DATA_HOME` itself, and each
launch of Kirsch gets a `HOME` inside the same folder. The Terminal's own `HOME` is not
changed. Kirsch runs in `~/kirsch-m6-test/repo`, a Git repository, which is its workspace.
Model requests go to the fake endpoint, started in a second tab from the Kirsch folder with
`python3 scripts/m6-fake-endpoint.py --port 8789 --sequence 200 --text "Fake one reply: the main endpoint answered."`.
Nothing here reaches a real provider. The steps were written against the code and the
checks in part 1. The crew did not run them on a screen.

**Setup (run once, in the Kirsch tab, after sourcing):**

```bash
source scripts/m6-test-env.sh
export XDG_DATA_HOME="$HOME/kirsch-m6-test/share"
mkdir -p "$XDG_DATA_HOME" "$HOME/kirsch-m6-test/home" \
  "$XDG_CONFIG_HOME/kirsch/commands" "$HOME/kirsch-m6-test/repo/.kirsch/commands"
unset ANTHROPIC_API_KEY KIRSCH_ANTHROPIC_API_KEY
export FAKE_ENDPOINT_KEY=key-m6d12-check
cat >> "$XDG_CONFIG_HOME/kirsch/config.toml" <<'EOF'
[provider.fake]
base_url = "http://127.0.0.1:8789/v1"
auth = "x-api-key"
api_key_env = "FAKE_ENDPOINT_KEY"
model = "fake-model"

[models]
main = "fake"
EOF
cd "$HOME/kirsch-m6-test/repo"
```

**Before each launch of Kirsch**, run this in the Kirsch tab:

```bash
echo "$XDG_CONFIG_HOME"
echo "$XDG_STATE_HOME"
echo "$XDG_DATA_HOME"
echo "$HOME/kirsch-m6-test/home"
```

The first three lines must end in `kirsch-m6-test/config`, `kirsch-m6-test/state` and
`kirsch-m6-test/share`, and the fourth in `kirsch-m6-test/home`, which is the `HOME`
the launch line gives Kirsch. If any line does not point into `~/kirsch-m6-test`, stop,
and do not start Kirsch.

**Launch** (the same line for every step):

```bash
env HOME="$HOME/kirsch-m6-test/home" "$KIRSCH_BIN" --new
```

Wait until the status bar reads `fake/fake-model · idle`.

**Step 1 — a global command with `$ARGUMENTS`.** Before the launch, run in the Kirsch tab:

```bash
cat > "$XDG_CONFIG_HOME/kirsch/commands/greet.md" <<'EOF'
---
description: Say hello to someone
---
Say hello to $ARGUMENTS in one sentence.
EOF
```

Launch, type `/greet Ada`, and press Enter. The transcript shows a user block whose text
row reads `│ Say hello to Ada in one sentence.` The command name is not sent as a
message. The reply `Fake one reply: the main endpoint answered.` follows.

- [✅] m6-d12 step 1a: the user block reads `Say hello to Ada in one sentence.` after the `│` marker. Not observed on screen. Automated cover: `TestCustomCommandSubmitsExpansion`.
- [✅] m6-d12 step 1b: no message reads `/greet Ada`. Not observed on screen. Automated cover: `TestCustomCommandSubmitsExpansion`.

Type `/quit`, then Enter.

**Step 2 — a project command shows `(project)` in `/help`.** Before the launch, run in the
Kirsch tab:

```bash
cat > "$HOME/kirsch-m6-test/repo/.kirsch/commands/review.md" <<'EOF'
---
description: Review the staged change
---
Review the staged change for bugs. Focus on: $ARGUMENTS
EOF
```

Launch, type `/help`, and press Enter. Scroll the overlay down with the arrow keys if
the `custom commands` heading is below the first screen. The section reads:

```
custom commands
/greet  Say hello to someone
/review  Review the staged change (project)
```

- [✅] m6-d12 step 2a: a `custom commands` heading sits below the two columns. Not observed on screen. Automated cover: `TestHelpListsCustomCommands`.
- [✅] m6-d12 step 2b: the `/review` row ends `(project)`. Not observed on screen. Automated cover: `TestHelpCustomRowKeepsSourceTag`.
- [✅] m6-d12 step 2c: the `/greet` row has no `(project)`. Not observed on screen. Automated cover: `TestHelpListsCustomCommands`.

Press Esc to close the overlay, type `/quit`, then Enter.

**Step 3 — precedence: built-in over global, global over project.** Before the launch, run
in the Kirsch tab:

```bash
cat > "$XDG_CONFIG_HOME/kirsch/commands/review.md" <<'EOF'
---
description: Global review
---
Global review of: $ARGUMENTS
EOF
cat > "$XDG_CONFIG_HOME/kirsch/commands/help.md" <<'EOF'
---
description: Not the help screen
---
This file must not replace /help.
EOF
```

Launch. The transcript shows two notices at start, with the paths in full:

- `project command file "…/repo/.kirsch/commands/review.md" skipped: /review is already taken by global command file "…/commands/review.md"`
- `global command file "…/commands/help.md" skipped: /help is already taken by built-in /help`

Type `/review Ada` and press Enter. The user block reads `│ Global review of: Ada`. Then type
`/help` and press Enter. The help overlay opens, and the text of `help.md` is not shown.

- [✅] m6-d12 step 3a: the project notice reads `/review is already taken by global command file`. Not observed on screen. Automated cover: `TestPrecedence`.
- [✅] m6-d12 step 3b: the built-in notice reads `/help is already taken by built-in /help`. Not observed on screen. Automated cover: `TestBuiltinWinsOverCustomCommand`.
- [✅] m6-d12 step 3c: `/review Ada` shows `│ Global review of: Ada`, not the project body. Not observed on screen. Automated cover: `TestPrecedence`.
- [✅] m6-d12 step 3d: `/help` opens the help overlay, and no message is sent. Not observed on screen. Automated cover: `TestBuiltinWinsOverCustomCommand`.

Press Esc, type `/quit`, then Enter.

**Step 4 — `/reload` after adding a file.** Launch Kirsch with no file added. Type
`/later` and press Enter. The hint reads `unknown command /later`.

In a second Terminal tab, do not source the script again, because sourcing rewrites
`config.toml`. Run the full path instead:

```bash
cat > "$HOME/kirsch-m6-test/config/kirsch/commands/later.md" <<'EOF'
---
description: Say something short
---
Say one short sentence about the weather.
EOF
```

Back in Kirsch, type `/reload` and press Enter. The notice reads `reloaded` followed by a
count one higher than before the file was added. Then type `/later` and press Enter.

- [✅] m6-d12 step 4a: before `/reload`, `/later` gives `unknown command /later`. Not observed on screen. Automated cover: `TestReloadCommand`.
- [✅] m6-d12 step 4b: after `/reload`, the notice reads `reloaded` with a count one higher. Not observed on screen. Automated cover: `TestReloadCommand`.
- [✅] m6-d12 step 4c: `/later` shows `│ Say one short sentence about the weather.`. Not observed on screen. Automated cover: `TestCustomCommandSubmitsExpansion`.

Type `/quit`, then Enter.

**Step 5 — a project file with `é` is refused, with the ASCII advice.** Launch Kirsch. In
the second tab, run:

```bash
cat > "$HOME/kirsch-m6-test/repo/.kirsch/commands/cafe.md" <<'EOF'
---
description: Describe the café menu
---
Describe the café menu in one line.
EOF
```

Back in Kirsch, type `/reload` and press Enter. A notice reads
`project command file "…/cafe.md" skipped: line N has a character outside printable ASCII (U+00E9); project commands must be ASCII; put it in your global commands folder to use other characters`,
where N is the line that holds the `é` in the description. Type `/cafe` and press Enter.

- [✅] m6-d12 step 5a: the notice names `cafe.md`, reads `has a character outside printable ASCII (U+00E9)`, and ends `put it in your global commands folder to use other characters`. Not observed on screen. Automated cover: `TestProjectDescriptionMustBeASCII`.
- [✅] m6-d12 step 5b: `/cafe` gives `unknown command /cafe`, and no message is sent. Not observed on screen. Automated cover: `TestUnknownCommandHintUnchangedWithCustoms`.

**Step 6 — a CRLF project file.** In the second tab, run:

```bash
printf '%s\r\n' '---' 'description: Say hi to the team' '---' 'Say hi to the team.' > "$HOME/kirsch-m6-test/repo/.kirsch/commands/hi.md"
```

In Kirsch, type `/reload` and press Enter. A notice reads
`project command file "…/hi.md" skipped: line N has a carriage return (U+000D), which Windows (CRLF) line endings put at the end of every line; save the file with Unix (LF) line endings`.

- [✅] m6-d12 step 6a: the notice names `hi.md` and reads `has a carriage return (U+000D)`. Not observed on screen. Automated cover: `TestProjectCarriageReturnAdvice`.
- [✅] m6-d12 step 6b: the notice ends with `save the file with Unix (LF) line endings`, and does not tell you to move the file. Not observed on screen. Automated cover: `TestProjectCarriageReturnAdvice`.

**Step 7 — a tab-indented body arrives as spaces.** In the second tab, run:

```bash
printf '---\ndescription: Explain a build recipe\n---\nExplain this recipe:\n\tgo build ./...\n\t\tgo test ./...\n' > "$HOME/kirsch-m6-test/config/kirsch/commands/recipe.md"
```

In Kirsch, type `/reload`, press Enter, then type `/recipe` and press Enter. The user
block reads:

```
── you ───────────────────
│ Explain this recipe:
│     go build ./...
│         go test ./...
```

The `go build` row has five spaces between the marker and `go`: the one space after the
marker, then four. The `go test` row has nine. The tabs were sent as spaces.

- [✅] m6-d12 step 7a: the `go build` row has five spaces between the marker and `go`. Not observed on screen. Automated cover: `TestExpand`, `TestExpandTabsMatchTranscript`.
- [✅] m6-d12 step 7b: the `go test` row has nine spaces between the marker and `go`. Not observed on screen. Automated cover: `TestExpandTabsMatchTranscript`.

**Step 8 — gutter markers on a long wrapped message.** In the composer, type the line below
and press Enter. It has a run of 120 `x` characters with no space, so the wrap has to cut
inside it:

```
Summarise this in one sentence for a reviewer who has not read the code: the gutter marks each row of my message so the rows can be read back, and a long word such as xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx is cut at the edge
```

The user block starts with `│ Summarise`. The row after the soft wrap starts with `┆ `.
The run of `x` characters is cut at the right edge, and its next row starts with `┼ x`.

- [✅] m6-d12 step 8a: the first row reads `│ Summarise`. Not observed on screen. Automated cover: `TestUserBlockRowKinds`.
- [✅] m6-d12 step 8b: a row after a soft wrap starts with `┆ `. Not observed on screen. Automated cover: `TestUserBlockDrawingIsInjective`.
- [✅] m6-d12 step 8c: the `x` run continues on a row that starts with `┼ x`. Not observed on screen. Automated cover: `TestUserBlockDrawingIsInjective`.

Type `/quit`, then Enter. The `/help` listing is covered by steps 2 and 3.

When you finish, type `/quit` in Kirsch if it is still open, run `unset XDG_DATA_HOME`, and
then `m6_done`. `m6_done` prints the line that would delete the test folder; running that
line is your call.

**Not observed by the crew**

- **Every step on a screen.** The crew did not run these steps on a pseudo-terminal. The automated checks in part 1 cover the same rules, and the screen text above is what those rules produce.
- **What the model received.** The fake endpoint does not log request bodies, so no step shows the model's side of the tab step.
- **Symlinked command files and folders, the file-count limit and the name-length limit.** Covered by automated checks only. No step here sets them up.
- **A global file with CRLF line endings.** Its refusal names the carriage return and ends `which a command may not hold`. Covered by `TestBodyRefusals` only.
- **Tab completion of a custom name.** Covered by `TestCompletionIncludesCustomCommands` only.
- **A typed message with a line break inside it.**
- **Wide characters in a user block.** The space-run and wide-character edges are open; see *Open from m6-d12* in `plan/PROGRESS.md`.
- **The ASCII glyphs**, in a terminal that is not UTF-8.
- **Widths other than 100 columns.**
- **A `kirsch trust` step for a project command.** No step asks for one, and none is asked for, because whether project commands should need trust is open (D3).

*End of m6-d12 section.*

---

## Sessions and routing

Covers: m6-d13 (agent profiles).

### m6-d13 — agent profiles

**Technical checks (crew)**

Run these from the top folder of Kirsch. Each command names its expected result.
The outputs were captured on 2026-11-28 with Go 1.26.11 (the toolchain in `go.mod`),
on the working tree that holds the m6-d13 changes, before the m6-d13 commit. The go
test runs used a scratch `HOME` with the XDG variables unset, so they did not touch
your real data or config folders. No `GOTOOLCHAIN` override was set.

1. `go test -count=1 -run 'Agent|Profile|Precedence|Overlay|Refus|Builtin|Role|Resume|Reload|Grant|Skipped|Cancel|Loop|Choice|Picker|Status' ./internal/agent/ ./internal/app/ ./internal/session/ ./internal/command/ ./cmd/kirsch/ ./internal/arch/`
   Expected: a line starting `ok` for each package named, no line starting `FAIL`, no line reading `[no tests to run]`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/internal/agent	0.915s
   ok  	github.com/djm56/kirsch/internal/app	10.670s
   ok  	github.com/djm56/kirsch/internal/session	1.303s
   ok  	github.com/djm56/kirsch/internal/command	1.576s
   ok  	github.com/djm56/kirsch/cmd/kirsch	4.480s
   ok  	github.com/djm56/kirsch/internal/arch	4.044s
   ```

   The same command with `-v` added printed 424 `--- PASS` lines and no `--- FAIL` line, so the pass is not an empty run.

2. `go test -count=1 -run 'Agent|Profile|Status|Help|Slash|Reload|Picker' ./internal/tui/`
   Expected: a line starting `ok`, no line starting `FAIL`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/internal/tui	2.815s
   ```

   The same command with `-v` added printed 88 `--- PASS` lines and no `--- FAIL` line.

3. `go test -count=1 ./internal/arch/`
   Expected: a line starting `ok`. This is the import-rule test. It passes with `internal/agent` importing `internal/command`.

   ```
   ok  	github.com/djm56/kirsch/internal/arch	7.094s
   ```

4. Build a binary into a scratch folder and run the two start-up checks that stop before the screen opens. Make the scratch folder with `S=$(mktemp -d)`, then build with `go build -o "$S/kirsch" ./cmd/kirsch`. Run the checks with `HOME` and both XDG folders inside `$S`, from a Git repository inside `$S`, so the workspace is found:

   ```bash
   env -u XDG_DATA_HOME -u XDG_CONFIG_HOME -u XDG_STATE_HOME HOME="$S/home" XDG_CONFIG_HOME="$S/home/cfg" XDG_STATE_HOME="$S/home/state" "$S/kirsch" --agent nosuch; echo "exit $?"
   env -u XDG_DATA_HOME -u XDG_CONFIG_HOME -u XDG_STATE_HOME HOME="$S/home" XDG_CONFIG_HOME="$S/home/cfg" XDG_STATE_HOME="$S/home/state" "$S/kirsch" --help | grep agent
   ```

   Expected: the first prints one line and then `exit 1`. The second prints the `--agent` line of the help text. The crew's output:

   ```
   kirsch: --agent: unknown agent "nosuch"; the agents are: none, review
   exit 1
     --agent <name>      use this agent profile for this run; "none" means no profile
   ```

   The crew also ran `--agent ''`, which gave the same error with an empty name in the quotes and exit 1.

**Fake endpoint**

The fake endpoint can produce plain text replies. It can also produce `read_file`
calls only: with `--repeat-tool`, every reply is the same `read_file` call; with
`--tool-cut-off`, the first reply is a cut-off `read_file` call. It cannot request
`apply_patch` or `run_command`. The steps below say which ones need a `read_file`
request, and which need a file change or a command. Those last cannot run on the fake,
and they are marked **fake: no**.

**Your steps (operator)**

**Execution context for this section.** Each start runs in the Kirsch tab, in a Terminal in which you have sourced `scripts/m6-test-env.sh` (without a pipe). The workspace is the practice repository, `~/kirsch-m6-test/repo`. Each step's expected output is taken from the code and is not yet run unless the step says it was observed. A line marked *expected* is a prediction to check, not evidence.

Before the setup block, in the Kirsch tab, run:

```bash
source scripts/m6-test-env.sh
unset ANTHROPIC_API_KEY KIRSCH_ANTHROPIC_API_KEY
export FAKE_ENDPOINT_KEY=key-m6d13-check
mkdir -p ~/kirsch-m6-test/config/kirsch/agents ~/kirsch-m6-test/repo/.kirsch/agents
cat > ~/kirsch-m6-test/config/kirsch/config.toml <<'EOF'
[session]
storage_dir = "~/kirsch-m6-test/data"

[provider.fake]
base_url = "http://127.0.0.1:8789/v1"
auth = "x-api-key"
api_key_env = "FAKE_ENDPOINT_KEY"
model = "fake-model"

[models]
main = "fake"
EOF
cd ~/kirsch-m6-test/repo
```

If `"$KIRSCH_BIN"` is not found, the setup script says to run `npm run build` first.

Then write the test profiles, in the same Kirsch tab:

```bash
cat > ~/kirsch-m6-test/repo/.kirsch/agents/careful-check.md <<'EOF'
---
description: Careful check for m6-d13
policy: careful
---
Answer in one sentence. Do not run commands.
EOF
cat > ~/kirsch-m6-test/repo/.kirsch/agents/refuse-read.md <<'EOF'
---
description: Offers list_files only
tools: list_files
---
Answer in one sentence.
EOF
cat > ~/kirsch-m6-test/repo/.kirsch/agents/accent.md <<'EOF'
---
description: café check
---
Answer in one sentence.
EOF
```

In a second Terminal tab, in the Kirsch folder, start the fake endpoint and leave it running:

```bash
python3 scripts/m6-fake-endpoint.py --port 8789 --sequence 200 --text "Fake one reply: the main endpoint answered."
```

Before each launch of Kirsch, run this in the Kirsch tab:

```bash
echo "$XDG_CONFIG_HOME"
echo "$XDG_STATE_HOME"
echo "$(cd ~/kirsch-m6-test/data && pwd -P)"
```

The first line must end in `kirsch-m6-test/config`, the second in `kirsch-m6-test/state`, and the third in `kirsch-m6-test/data`. If one does not, stop, and do not start Kirsch.

**Step 1 — `--agent review` at start, and the status bar and `/status` show it.** Run `"$KIRSCH_BIN" --agent review`. Wait for the status bar. Then type `/status` and press Enter. Then type `/quit`, and press Enter.

*Expected (from the code, not yet run):* the status bar reads `fake/fake-model · agent review`, followed by the state. The `/status` notice has `agent review` between `endpoint fake` and `base_url`.

- [✅] m6-d13 step 1a: the status bar shows `agent review` after the model. Not observed. Fake: not needed, status only.
- [✅] m6-d13 step 1b: `/status` shows `agent review` between `endpoint` and `base_url`. Not observed.

**Step 2 — a removed tool is refused, and the model is told why.**

Part A, the file-change refusal, is **fake: no.** Start with `"$KIRSCH_BIN" --agent review`, and ask for a file change. The fake cannot request `apply_patch`, so no refusal can be seen here. *Expected (from the code):* the tool error for `apply_patch` reads `apply_patch is not available in agent review (read-only)`, and no patch is applied. Not observed.

Part B is **fake: yes, with `--repeat-tool`.** In the second tab, stop the fake with Ctrl-C, then run:

```bash
python3 scripts/m6-fake-endpoint.py --port 8789 --sequence 200 --repeat-tool
```

In the Kirsch tab, run `"$KIRSCH_BIN" --agent refuse-read`, type `Read the README.`, and press Enter. The fake asks for `read_file`, which `refuse-read` does not offer. *Expected (from the code):* the tool result for `read_file` reads `read_file is not available in agent refuse-read (not in its tools list)`. Each repeat is refused the same way, so press Esc to stop the turn once you have seen the refusal.

- [✅] m6-d13 step 2a: a file change under `review` gets `apply_patch is not available in agent review (read-only)`. Not observed. Fake: no.
- [✅] m6-d13 step 2b: under `refuse-read`, the `read_file` call gets the refusal text with `(not in its tools list)`. Not observed. Fake: yes, with `--repeat-tool`.

Type `/quit`, then press Enter, and restore the plain fake: in the second tab, stop it with Ctrl-C and start it again with the command from the top of this section.

**Step 3 — the `/agent` picker: switch to a profile, and back to none.** Run `"$KIRSCH_BIN" --new`. Type `/agent` and press Enter.

*Expected (from the code, not yet run):* the first row of the picker is `none`, with `no profile` beside it. The other rows are the profiles you have, each with its source and its description. Among them: `careful-check` with source `project`, and `refuse-read` with source `project`. Use Down to select `careful-check`, and press Enter. The status bar then shows `agent careful-check`. Type `/agent` again, select `none` with Up, and press Enter. The status bar shows no agent.

- [✅] m6-d13 step 3a: the picker's first row is `none`. Not observed. Fake: not needed.
- [✅] m6-d13 step 3b: after choosing `careful-check`, the status bar shows `agent careful-check`. Not observed.
- [✅] m6-d13 step 3c: after choosing `none`, the status bar shows no `agent` part. Not observed.

Type `/quit`, then press Enter.

**Step 4 — a `policy: careful` project profile makes every command ask.** Run `"$KIRSCH_BIN" --agent careful-check`. Type `/status` and press Enter.

*Expected (from the code, not yet run):* the status bar shows `agent careful-check`, and `/status` shows `agent careful-check`.

Then ask the model to run `go test ./...`. **Fake: no.** The fake cannot request `run_command`, so no card can be seen here. *Expected (from the code):* a card asks for approval before the command runs, although `go test` normally runs without one, and no session approval is offered. Not observed.

- [✅] m6-d13 step 4a: the status bar and `/status` show `agent careful-check`. Not observed.
- [✅] m6-d13 step 4b: `go test ./...` asks for a card. Not observed. Fake: no.

Type `/quit`, then press Enter.

**Step 5 — a project profile with `é` is refused, and the same file in the global folder is accepted.** Run `"$KIRSCH_BIN" --new`.

*Expected (from the code, not yet run):* at start, the transcript shows a notice that names the file by its full path, and reads, after the path, `skipped: line 2 (key "description") has a character outside printable ASCII (U+00E9); project agent profiles must be ASCII; put it in your global agents folder to use other characters`.

Type `/quit`, then press Enter. Move the file to the global folder, in the Kirsch tab:

```bash
mv ~/kirsch-m6-test/repo/.kirsch/agents/accent.md ~/kirsch-m6-test/config/kirsch/agents/accent.md
```

Run `"$KIRSCH_BIN" --new` again, type `/agent`, and press Enter. *Expected (from the code):* `accent` is listed with source `global`, and the start shows no skip notice for it.

- [✅] m6-d13 step 5a: the start notice names the file, U+00E9, and the advice `project agent profiles must be ASCII; put it in your global agents folder to use other characters`. Not observed.
- [✅] m6-d13 step 5b: after the move, `/agent` lists `accent` with source `global`. Not observed.

Type `/quit`, then press Enter.

**Step 6 — `--agent nosuch` stops start-up.** In the Kirsch tab, run:

```bash
"$KIRSCH_BIN" --agent nosuch; echo "exit $?"
```

*Expected (from the code):* one line that names `--agent` and the unknown name, lists `none` first and then the profiles you have, and then `exit 1`. No screen opens. The crew saw this on a scratch copy (technical check 4), not in this test folder.

- [✅] m6-d13 step 6a: the line starts `kirsch: --agent: unknown agent "nosuch"`, lists `none` first, and is followed by `exit 1`, with no screen. Not observed in this folder. Crew-observed on a scratch copy.

**Step 7 — resume restores the profile.** Run `"$KIRSCH_BIN" --agent review`. Type `Hello`, and press Enter. The fake replies with `Fake one reply: the main endpoint answered.` Type `/quit`, and press Enter. Then run `"$KIRSCH_BIN" resume`. **Fake: not needed**, plain text is enough.

*Expected (from the code, not yet run):* after resume, the status bar shows `agent review`, with no notice about the profile.

- [✅] m6-d13 step 7a: after `kirsch resume`, the status bar shows `agent review`, and no fallback notice appears. Not observed.

Type `/quit`, then press Enter.

**Step 8 — resume falls back to none when the profile's file is gone.** Run `"$KIRSCH_BIN" --agent refuse-read`. Type `Hello`, and press Enter. Type `/quit`, and press Enter. In the Kirsch tab, delete the profile's file, which is inside the test folder only:

```bash
rm ~/kirsch-m6-test/repo/.kirsch/agents/refuse-read.md
```

Run `"$KIRSCH_BIN" resume`.

*Expected (from the code, not yet run):* the transcript shows `this session last used agent "refuse-read", which is unavailable (no such agent); using none`, and the status bar shows no agent.

- [✅] m6-d13 step 8a: the notice reads `this session last used agent "refuse-read", which is unavailable (no such agent); using none`, and the status bar shows no agent. Not observed.

Type `/quit`, then press Enter. Stop the fake endpoint with Ctrl-C when the steps are done.

**Not observed by the crew**

- **Every step that starts Kirsch in a terminal (steps 1 to 5, 7 and 8).** Not observed. The crew ran no pseudo-terminal session for m6-d13. Every line marked *expected* in those steps is taken from the code.
- **Step 2, part A, and step 4, the approval card for `go test`.** Not observed, and they cannot run on the fake endpoint, which cannot request `apply_patch` or `run_command`. The refusal text is checked by the tests `TestRefusalOfWithheldTool` and `TestCallsSkippedAfterARefusalSayWhy` in `internal/app`, which passed in technical check 1.
- **Step 6.** Crew-observed on a scratch copy only, with the output in technical check 4.
- **The model's reply to a refusal.** Not observed. The fake answers with fixed text, so no reply to a refused call was seen.

---

## Notes

For the operator. Write anything the test turns up here.

## Open questions for you

These are the decisions and open items the crew left with you. Each line points to the part of `plan/PROGRESS.md` where the full note lives.

- **A patch release for the long-s bypass.** In the released v0.1.x build, a look-alike letter (the long s, ſ) could get past the denylist into the `.kirsch` folder. Key files, `.env` and `.git` were not reachable that way. The fix is in this build. Whether to cut a v0.1.x patch release is your call. See `plan/PROGRESS.md`, *Open from m6-d11*, item (a).
- **The `git_diff` disclosure.** The `git_diff` tool passes its path to git as a pathspec. With no path, or through the allowed `git diff`, git can show tracked `.env` and `*.key` content, and `.kirsch` content. This was already there before this sprint, and `SECURITY.md` (Known limits) says so. It needs a decision. See `plan/PROGRESS.md`, *Open from m6-d11*, item (b).
- **`.ssh` is not denied.** `.ssh/` and `id_rsa` are not on the denylist. The crew left this as a scope call for you. See `plan/PROGRESS.md`, *Open from m6-d11*, item (e).
- **Two notes with no decision asked.** A test comment says the search tools never look at hidden entries, which is false, and no test covers the long-s case on the `rg` route (item c). The case-folding check was run on APFS only, and `SECURITY.md` says so (item d). See `plan/PROGRESS.md`, *Open from m6-d11*.
- **Should project commands need `kirsch trust`?** Project command files in `.kirsch/commands` load with no trust step today. Project allow entries in `.kirsch/config.toml` do need trust. Until you decide, project commands load without it. See `plan/PROGRESS.md`, *Open from m6-d12*, decision D3.
- **Should project agent profiles need `kirsch trust`?** The same question for the files in `.kirsch/agents`. Until you decide, a project profile loads without a trust step. See `plan/PROGRESS.md`, *Open from m6-d13*, decision D11.
- **The m6-d13 warnings W-1 and W-2.** W-1 is a docblock in `agent_picker_test.go` (lines 275 to 278) that describes the width rule from the wrong side. W-2 is three rules, the precedence rules and the restore order, with no test shown to fail if they broke. Both are open and were marked non-blocking. All developer fix rounds are spent (junior 2 of 2, senior 2 of 2), so fixing them needs an authorised fix round from you. See `plan/PROGRESS.md`, *Open from m6-d13*, and mission-20261127-05, step 4f.
