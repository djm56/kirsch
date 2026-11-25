# Milestone 6 — manual testing

Living checklist for Milestone 6: More than one model (v0.2.0).

This file follows ADR 0009. It holds no ticks. At the end of each sprint, @lambert copies
that sprint's sections byte for byte, with every box unticked, into
`user-testing/milestone-6-sprint-N-donovan-YYYY-MM-DD.md` (N is the sprint number; the date
is the day the copy is made); only the operator ticks.
Tick counts are built by `scripts/plan-status.sh`, never typed by hand.

Every test step names something that either appears on screen or doesn't. Steps are checked
against the code and the rendered screen before they reach the operator.

Deliverables covered: m6-d1 through m6-d15. See `../milestones/milestone-6.md` for the
full deliverables table, and `../../PROGRESS.md` for live status.

---

## Sprints

| Sprint | Deliverables | Sections copied into the results file |
|--------|--------------|---------------------------------------|
| 1 — Catalog and roles | m6-d1, m6-d2, m6-d3 (+ `scripts/m6-test-env.sh`) | Model catalog and roles (all steps) |
| 2 — Surviving provider failures | m6-d4, m6-d5 | Reliability (the m6-d4 and m6-d5 steps only) |
| 3 — Quota guards | m6-d6, m6-d7, m6-d8 | Reliability (the m6-d6 and m6-d7 steps only); Budget (all steps) |
| 4 — Choosing models in the TUI | m6-d9, m6-d10 | TUI model controls (the m6-d9 steps only); Sessions and routing (the m6-d10 steps only) |
| 5 — Project customisation | m6-d11, m6-d12, m6-d13 | Sessions and routing (the m6-d11 and m6-d13 steps only); TUI model controls (the m6-d12 steps only) |
| 6 — Docs, acceptance, tag | m6-d14, m6-d15 | Acceptance (all steps) |

Each section's steps are written in the mission that delivers the code, and each deliverable's
steps are labelled with its ID, so a partial copy is unambiguous.

---

## Model catalog and roles

Covers: m6-d1 (model catalog in data), m6-d2 (roles and resolution), m6-d3 (`kirsch models`).

### m6-d1 — Model catalog in data

**Technical checks (crew)**

Run these from the top folder of Kirsch. Each command names its expected result.

1. `go test -count=1 ./internal/model/ ./internal/app/ ./internal/doctor/ ./cmd/kirsch/ ./internal/arch/`
   Expected: one line per package named in the command, each starting `ok`, then the prompt returns. `internal/app` alone takes about 100 seconds.

   ```
   ok  	github.com/djm56/kirsch/internal/model
   ok  	github.com/djm56/kirsch/internal/app
   ok  	github.com/djm56/kirsch/internal/doctor
   ok  	github.com/djm56/kirsch/cmd/kirsch
   ok  	github.com/djm56/kirsch/internal/arch
   ```

2. `test ! -e internal/provider/models.go; echo "exit $?"`
   Expected: `exit 0`.

3. `grep -rn "provider\.LookupModel" --include='*.go' internal cmd; echo "exit $?"`
   Expected: no lines of output, then `exit 1`. `grep` exits 1 when nothing matches.

**Your steps (operator)**

Every step below runs in a Terminal where the setup script has been sourced (see
the setup below). The script points `XDG_CONFIG_HOME` at a test folder,
`~/kirsch-m6-test/config`, so your real `~/.config` is never read or written, and
points session data at `~/kirsch-m6-test/data`. Delete the `~/kirsch-m6-test`
folder yourself when you have finished with it.

**m6-d1 setup (run once).** In a Terminal, from the Kirsch folder:

```bash
cd <kirsch folder>
npm run build
source scripts/m6-test-env.sh
```

`npm run build` writes `bin/kirsch`. The script replaces the manual `mkdir`,
`git init`, `printf` and `export` commands this block used to list: it makes the
test folders and a practice Git repository, writes the base `config.toml`, and
points `XDG_CONFIG_HOME` and `XDG_STATE_HOME` at the test folder. It also exports
`KIRSCH_BIN`, the path to `bin/kirsch` in the Kirsch folder. Every command below
that runs Kirsch uses `"$KIRSCH_BIN"`, so run the setup in the same Terminal
first.

`Ready.` followed by the summary means the setup is done. This is a real run
under a scratch home folder. Your paths replace `<scratch-home>` and
`<kirsch folder>`. The key line names the variable that is set, never its value,
and says `not set` when neither is exported:

```
Ready.
  Test folder:    <scratch-home>/kirsch-m6-test
  Test project:   <scratch-home>/kirsch-m6-test/repo  (a practice Git repository)
  Settings:       <scratch-home>/kirsch-m6-test/config/kirsch/config.toml
  Sessions:       <scratch-home>/kirsch-m6-test/data
  kirsch:         <kirsch folder>/bin/kirsch
  OpenCode key:   not set. m6-d1 step 5 needs KIRSCH_OPENCODE_API_KEY or OPENCODE_API_KEY exported.
Opened a new terminal window? Source this file again there.
When you have finished testing, type: m6_done
```

To undo the setup in this Terminal, type `m6_done`. It puts `XDG_CONFIG_HOME` and
`XDG_STATE_HOME` back as they were before you first sourced the script, unsets
`KIRSCH_BIN`, and prints the line that deletes the test folder. It deletes
nothing itself; paste that line only when you have finished with the folder.

**m6-d1 step 1 — Doctor with no models.toml.** Run:

```bash
rm -f ~/kirsch-m6-test/config/kirsch/models.toml
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" doctor
```

You should see this line. The other lines depend on your machine.

```
ok  model: endpoint opencode, model minimax-m3: context window 128000 tokens
```

- [ ] m6-d1 step 1: the `model` line reads exactly as above.

**m6-d1 step 2 — A row that replaces minimax-m3.** Write this file, then run doctor.

```bash
cat > ~/kirsch-m6-test/config/kirsch/models.toml <<'EOF'
[[model]]
id = "minimax-m3"
context_window = 256000
max_output = 4096
pricing = "per_token"
input_per_mtok = 0.30
output_per_mtok = 1.20
cache_read_per_mtok = 0.06
cache_write_per_mtok = 0
unverified = true
source = "https://opencode.ai/data/minimax/minimax-m3.md (read 2026-11-25)"
EOF
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" doctor
```

You should see this line:

```
ok  model: endpoint opencode, model minimax-m3: context window 256000 tokens
```

- [ ] m6-d1 step 2: the window reads 256000, not 128000.

**m6-d1 step 3 — A typo key.** Write the same file as step 2, but with
`context_windw` in place of `context_window`. Then start Kirsch:

```bash
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN"
```

You should see one line that starts `kirsch: `, ends with
`/kirsch-m6-test/config/kirsch/models.toml: unknown key(s): model.context_windw`,
and returns you to the shell. The Kirsch screen does not open.

- [ ] m6-d1 step 3a: the start line starts `kirsch: ` and ends with the suffix above.

Then run doctor:

```bash
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" doctor
```

You should see the `model` line start with `fail  model: `, followed by the same
path and the same text, ending `unknown key(s): model.context_windw`.

- [ ] m6-d1 step 3b: the doctor `model` line reads `fail` and ends with the same suffix.

**m6-d1 step 4 — A new model id.** `m6-test-model` is a test id, not a real
model. Use a test id so no real price or limit is implied.

a. Write this config, which points the opencode endpoint at the test id.
Remove models.toml, then run doctor.

```bash
cat > ~/kirsch-m6-test/config/kirsch/config.toml <<'EOF'
[session]
storage_dir = "~/kirsch-m6-test/data"

[provider.opencode]
model = "m6-test-model"
EOF
rm -f ~/kirsch-m6-test/config/kirsch/models.toml
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" doctor
```

You should see:

```
warn  model: endpoint opencode, model m6-test-model: not in the table; conservative fallback, context window 128000 tokens
```

- [ ] m6-d1 step 4a: the `model` line reads `warn` and says `not in the table`.

b. Write this models.toml, then run doctor again.

```bash
cat > ~/kirsch-m6-test/config/kirsch/models.toml <<'EOF'
[[model]]
id = "m6-test-model"
context_window = 200000
max_output = 8192
pricing = "unknown"
EOF
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" doctor
```

You should see:

```
ok  model: endpoint opencode, model m6-test-model: context window 200000 tokens
```

- [ ] m6-d1 step 4b: the `model` line reads `ok` and does not say `not in the table`.

**m6-d1 step 5 — Minimax cost in the status bar.** *(model — costs tokens)*
This step needs your OpenCode key. Set it in this Terminal the way you normally
do, as `KIRSCH_OPENCODE_API_KEY` or `OPENCODE_API_KEY`. Do not put the key in a
file. Then reset the test folder and start Kirsch:

```bash
rm -f ~/kirsch-m6-test/config/kirsch/models.toml
printf '[session]\nstorage_dir = "~/kirsch-m6-test/data"\n' > ~/kirsch-m6-test/config/kirsch/config.toml
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" --new
```

Type `say hello in one sentence`, press `Enter`, and wait until the composer is
idle.

You should see the status bar name the model `minimax-m3`. After the reply, the
status bar shows a cost that ends `$0.` followed by four digits, for example
`$0.0004`. If no `$` cost appears, widen the window and send the prompt again.
The cost shows only in the widest status-bar layout that fits.

- [ ] m6-d1 step 5: a cost ending `$0.` and four digits appears in the status bar.

**m6-d1 step 6 — Operator decision (answer in writing; not a tick).**

> **Question for the operator.** Confirm or correct the minimax rates (input $0.30, output $1.20, cache read $0.06, cache write: m3 0 / m2.7 $0.38 per million tokens) and whether to use OpenCode's published limits (m3 1M/512K, m2.7 205K/131K) instead of 128000/4096.
>
> Answer:

### m6-d2 — Roles and resolution

**Technical checks (crew)**

Run these from the top folder of Kirsch. Each command names its expected result.
The outputs were captured on 2026-11-25 with Go 1.26.11 on the commit that
holds m6-d1 (`7331901`) plus the m6-d2 changes.

1. `go test -count=1 ./internal/model/ ./internal/config/ ./internal/doctor/`
   Expected: one line per package, each starting `ok`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/internal/model
   ok  	github.com/djm56/kirsch/internal/config
   ok  	github.com/djm56/kirsch/internal/doctor
   ```

2. `go test -count=1 -v -run 'MainEndpoint|ModelsMain|Roles' ./internal/app/ | grep -E '^(--- |ok|FAIL)'`
   Expected: one `--- PASS:` line for each test that matches the name pattern,
   then a final `ok` line. Any `--- FAIL:` line is a failure. The run takes a few seconds.

   ```
   --- PASS: TestSubmitUsesMainEndpoint (0.17s)
   --- PASS: TestGetActiveModelUsesMainEndpoint (0.02s)
   --- PASS: TestStatusInfoUsesMainEndpoint (0.04s)
   --- PASS: TestCheckOnboardingUsesMainEndpoint (0.01s)
   --- PASS: TestManualCompactUsesMainEndpoint (0.14s)
   --- PASS: TestResumeLastSessionPricesAtMainEndpoint (0.07s)
   ok  	github.com/djm56/kirsch/internal/app	3.732s
   ```

   The timings differ from run to run. The names and the `PASS` lines must match.

3. `go test -count=1 ./internal/config/`
   Expected: `ok` on one line. This runs `TestKeyCoverage_PageDocumentsEveryKey`, which
   fails if `doc/configuration.md` does not list every config key, including the
   `[models]` keys.

   ```
   ok  	github.com/djm56/kirsch/internal/config
   ```

**Your steps (operator)**

**Execution context for this section.** Every step runs with the m6-d1 setup
above: `XDG_CONFIG_HOME` points at `~/kirsch-m6-test/config`, session data goes to
`~/kirsch-m6-test/data`, and the repository is `~/kirsch-m6-test/repo`. The setup
also points `XDG_STATE_HOME` at `~/kirsch-m6-test/state`, so the debug log stays in
the test folder too. Each step rewrites
`~/kirsch-m6-test/config/kirsch/config.toml` in full, so a value from an earlier
step does not carry into a later one. Remove `models.toml` when a step says so.
The output lines below were captured with the test folder in a scratch location.
Where a line starts with a path, the path is your own and the rest of the line
must match.

**m6-d2 step 1 — `[models].main` routes the main endpoint.** Write this config,
then run doctor:

```bash
rm -f ~/kirsch-m6-test/config/kirsch/models.toml
cat > ~/kirsch-m6-test/config/kirsch/config.toml <<'EOF'
[session]
storage_dir = "~/kirsch-m6-test/data"

[models]
main = "anthropic"
EOF
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" doctor
```

You should see this `model` line:

```
ok  model: endpoint anthropic, model claude-sonnet-5-5: context window 1000000 tokens
```

You should see no `warn  config:` line that mentions `[models].main`. The `key`
line may read `warn` with `no key found`. That is expected when no Anthropic key
is set, and it does not change this step.

- [ ] m6-d2 step 1: the `model` line names endpoint `anthropic`, and no `config` line mentions `[models].main`.

**m6-d2 step 2 — `[provider].default` names a different endpoint.** Add a
`[provider]` table to the same file, then run doctor:

```bash
cat > ~/kirsch-m6-test/config/kirsch/config.toml <<'EOF'
[session]
storage_dir = "~/kirsch-m6-test/data"

[provider]
default = "opencode"

[models]
main = "anthropic"
EOF
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" doctor
```

You should see this `config` warning. The path before the colon is your own
`config.toml`. The rest of the line must match exactly:

```
warn  config: …/kirsch-m6-test/config/kirsch/config.toml: [models].main = "anthropic" and [provider].default = "opencode" name different endpoints; [models].main is used
```

The `model` line still names `anthropic`. `[models].main` wins.

- [ ] m6-d2 step 2: the `config` line reads `warn` with the exact text above, and the `model` line still names `anthropic`.

**m6-d2 step 3 — An endpoint name that does not exist.** Write this config,
then start Kirsch and run doctor:

```bash
cat > ~/kirsch-m6-test/config/kirsch/config.toml <<'EOF'
[session]
storage_dir = "~/kirsch-m6-test/data"

[models]
main = "anthropic"
compact = "nope"
EOF
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN"; echo "exit $?"
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" doctor; echo "exit $?"
```

Start should print one line and return you to the shell. The Kirsch screen does
not open. The line is exactly:

```
kirsch: models.compact = "nope"; endpoint does not exist
exit 1
```

Doctor's `config` line reads `fail`. The part of it that names the config
files depends on your machine. The line must end with
`models.compact = "nope"; endpoint does not exist`, and doctor exits with
`exit 1`.

- [ ] m6-d2 step 3a: start prints exactly the line above and exits 1.
- [ ] m6-d2 step 3b: the doctor `config` line reads `fail` and ends with `models.compact = "nope"; endpoint does not exist`.

**m6-d2 step 4 — Fallback names the main endpoint.** Write this config, then
start Kirsch:

```bash
cat > ~/kirsch-m6-test/config/kirsch/config.toml <<'EOF'
[session]
storage_dir = "~/kirsch-m6-test/data"

[models]
main = "anthropic"
fallback = ["anthropic"]
EOF
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN"; echo "exit $?"
```

You should see exactly this, and the Kirsch screen does not open:

```
kirsch: models.fallback entry "anthropic"; is the main endpoint
exit 1
```

- [ ] m6-d2 step 4: start prints exactly the line above and exits 1.

**m6-d2 step 5 — A project file cannot set `[models]`.** Write this config and
this project file, then run doctor:

```bash
cat > ~/kirsch-m6-test/config/kirsch/config.toml <<'EOF'
[session]
storage_dir = "~/kirsch-m6-test/data"
EOF
rm -f ~/kirsch-m6-test/config/kirsch/models.toml
mkdir -p ~/kirsch-m6-test/repo/.kirsch
cat > ~/kirsch-m6-test/repo/.kirsch/config.toml <<'EOF'
[models]
main = "anthropic"
EOF
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" doctor
```

You should see this `config` warning. The path before the colon is your project
file, `…/kirsch-m6-test/repo/.kirsch/config.toml`:

```
warn  config: …/kirsch-m6-test/repo/.kirsch/config.toml: key "models.main" ignored (a project config may set only [context].project_files)
```

The `model` line still names the opencode endpoint, because the project file was
ignored:

```
ok  model: endpoint opencode, model minimax-m3: context window 128000 tokens
```

The same warning also goes to the debug log. Start Kirsch once with the debug log
on, then quit it the way you usually do:

```bash
cd ~/kirsch-m6-test/repo && KIRSCH_DEBUG=1 "$KIRSCH_BIN"
grep 'models.main' ~/kirsch-m6-test/state/kirsch/debug.log
```

The `grep` prints one line that contains `"msg":"config"` and ends with
`key \"models.main\" ignored (a project config may set only [context].project_files)"}`.
The setup already sets `XDG_STATE_HOME` to `~/kirsch-m6-test/state`, so the log is
written there. Leave it set for the later steps. The debug log is off in normal
runs, so the warning is not shown on screen during a start without `KIRSCH_DEBUG=1`.

Finally, remove the project file, so later steps start clean:

```bash
rm -f ~/kirsch-m6-test/repo/.kirsch/config.toml
```

- [ ] m6-d2 step 5a: the doctor `config` line reads `warn` with the text above, and the `model` line names `opencode`.
- [ ] m6-d2 step 5b: the debug log holds the `models.main` warning, on a line with `"msg":"config"`.

**m6-d2 step 6 — The status bar names the anthropic model.** *(model — costs
tokens; optional)*

This step is **optional**. It sends one prompt to Anthropic and uses Anthropic
tokens, which cost money. The operator prefers not to spend Anthropic tokens, so
skip this step unless you want to check the status bar directly. Step 1's doctor
line already shows that turns are routed to `anthropic`, and it does so without
sending a request.

**Not observed by the crew.** The crew did not run this step, because it needs a
live Anthropic key and sends a real request. The expectation below comes from the
code: `Config.MainEndpoint` returns `[models].main`, and the status bar reads the
main endpoint's model (`TestGetActiveModelUsesMainEndpoint` pins that read).

If you run it, set `KIRSCH_ANTHROPIC_API_KEY` or `ANTHROPIC_API_KEY` in this Terminal,
the way you normally do, and never put the key in a file. Then:

```bash
cat > ~/kirsch-m6-test/config/kirsch/config.toml <<'EOF'
[session]
storage_dir = "~/kirsch-m6-test/data"

[models]
main = "anthropic"
EOF
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" --new
```

Type `say hello in one sentence`, press `Enter`, and wait until the composer is idle.

You should see the status bar name `claude-sonnet-5-5`, the model of the
`anthropic` endpoint, and not `minimax-m3`.

- [ ] m6-d2 step 6 (optional, unobserved): the status bar names `claude-sonnet-5-5`.

### m6-d3 — `kirsch models` and the test setup script

**Technical checks (crew)**

Run these from the top folder of Kirsch. Each command names its expected result.
The outputs were captured on 2026-11-25 with Go 1.26.11, on the build that holds
the m6-d3 changes.

1. `go test -count=1 -run Models ./cmd/kirsch/`
   Expected: one line starting `ok`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/cmd/kirsch	0.366s
   ```

   The time differs from run to run. The `ok` and the package name must match.

2. `npm run test:m6-test-env`
   Expected: npm first prints a short banner, then one line per case, each
   starting `PASS`. No line starts with `FAIL`, and the last line ends with
   `0 failed, 0 skipped`. The run runs each case under bash and under zsh, in a
   temporary home folder, and changes nothing in your real one.

   ```
   PASS bash: fresh setup makes the layout, marker, base config, repo and exports
   PASS bash: an existing models.toml is deleted and announced, a neighbour stays
   PASS bash: sourcing again rewrites a changed config.toml and says so
   PASS bash: a folder without the marker gives Not ready: and nothing is created or changed
   PASS bash: running it as a program prints the must-be-sourced message and exits non-zero
   PASS bash: m6_done restores set XDG variables, unsets its own, prints the delete line
   PASS bash: m6_done unsets XDG variables that were unset before sourcing
   PASS bash: API key variables set before sourcing are unchanged after sourcing and after m6_done
   PASS bash: summary shows the key variable name, never its value, and says not set when none is
   PASS bash: m6_check passes on a good setup and fails when repo/.git is gone
   PASS zsh: fresh setup makes the layout, marker, base config, repo and exports
   PASS zsh: an existing models.toml is deleted and announced, a neighbour stays
   PASS zsh: sourcing again rewrites a changed config.toml and says so
   PASS zsh: a folder without the marker gives Not ready: and nothing is created or changed
   PASS zsh: running it as a program prints the must-be-sourced message and exits non-zero
   PASS zsh: m6_done restores set XDG variables, unsets its own, prints the delete line
   PASS zsh: m6_done unsets XDG variables that were unset before sourcing
   PASS zsh: API key variables set before sourcing are unchanged after sourcing and after m6_done
   PASS zsh: summary shows the key variable name, never its value, and says not set when none is
   PASS zsh: m6_check passes on a good setup and fails when repo/.git is gone
   20 passed, 0 failed, 0 skipped
   ```

**Your steps (operator)**

**Execution context for this section.** Run the steps in a Terminal in which you
have sourced `scripts/m6-test-env.sh` (the setup above), so `KIRSCH_BIN` is set.
Sourcing the script deletes any `models.toml` in the test folder, so the table
comes from the built-in catalog unless a step writes one. Each step that needs a
particular `config.toml` writes it in full. Step 1 starts from the base config the
setup writes. The outputs below were captured with no API key exported, with
`HOME` set to a scratch folder. Where a pasted line starts with a path, your path
replaces it.

**m6-d3 step 1 — The table from the repository.** Run:

```bash
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" models
```

You should see exactly this table:

```
ENDPOINT   MODEL              WINDOW   MAX OUTPUT  PRICING                 ROLES
anthropic  claude-sonnet-5-5  1000000  128000      per_token               -
opencode   minimax-m3         128000   4096        per_token (unverified)  main, compact, quick
```

- [ ] m6-d3 step 1: the table matches the block above; `opencode` lists `main, compact, quick` and `anthropic` shows `-`.

**m6-d3 step 2 — The same table outside any repository.** Run:

```bash
cd ~ && "$KIRSCH_BIN" models
```

If `git -C ~ rev-parse --show-toplevel` prints a path, your home folder is inside
a repository: use a folder for which it prints nothing. You should see the same
table as step 1, and no line that mentions Git or a workspace.

- [ ] m6-d3 step 2: the table is the same as in step 1, and no line mentions Git or a workspace.

**m6-d3 step 3 — Roles move with the config.** Write this config, then run the
command:

```bash
cat > ~/kirsch-m6-test/config/kirsch/config.toml <<'EOF'
[session]
storage_dir = "~/kirsch-m6-test/data"

[models]
main = "anthropic"
compact = "opencode"
EOF
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" models
```

You should see exactly this table. `quick` is not set, so it follows `main` to
`anthropic`:

```
ENDPOINT   MODEL              WINDOW   MAX OUTPUT  PRICING                 ROLES
anthropic  claude-sonnet-5-5  1000000  128000      per_token               main, quick
opencode   minimax-m3         128000   4096        per_token (unverified)  compact
```

- [ ] m6-d3 step 3: `main, quick` is on the `anthropic` row and `compact` is on the `opencode` row.

**m6-d3 step 4 — The JSON.** Write the base config, then run the command:

```bash
printf '[session]\nstorage_dir = "~/kirsch-m6-test/data"\n' > ~/kirsch-m6-test/config/kirsch/config.toml
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" models --json
```

You should see a JSON array with one object per endpoint in step 1, and exit
status 0. Each object has exactly these keys, in this order: `endpoint`,
`model`, `known`, `context_window`, `max_output`, `pricing`, `unverified`,
`roles`. This is the `opencode` object:

```
  {
    "endpoint": "opencode",
    "model": "minimax-m3",
    "known": true,
    "context_window": 128000,
    "max_output": 4096,
    "pricing": "per_token",
    "unverified": true,
    "roles": [
      "main",
      "compact",
      "quick"
    ]
  }
```

- [ ] m6-d3 step 4: the output is a JSON array; each object has exactly the keys above, in that order; `pricing` reads `per_token` with no `(unverified)` on it, and `unverified` is `true` for `opencode`.

**m6-d3 step 5 — `--json` without `models`.** Run:

```bash
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" --json; echo "exit $?"
```

You should see exactly these lines, and the Kirsch screen does not open:

```
kirsch: --json is only valid with `kirsch models`
exit 1
```

- [ ] m6-d3 step 5: the output is the lines above, and the Kirsch screen does not open.

**m6-d3 step 6 — Undo the setup (run this last).** Run:

```bash
echo "$XDG_CONFIG_HOME"
m6_done
echo "$XDG_CONFIG_HOME"
```

The first `echo` prints the test folder's config path. After `m6_done` you should
see these lines, and the last `echo` prints the value your Terminal had
before you first sourced the script. If that was unset, it prints an empty line.

```
Test setup forgotten in this terminal.
The test folder is still on disk. To delete it, paste this line (nothing here deletes it for you):
rm -rf -- <scratch-home>/kirsch-m6-test
```

`m6_done` removes the setup from this Terminal, so source the script again before
any further step. Running the `rm -rf` line is your call; the crew does not run it.

- [ ] m6-d3 step 6: `m6_done` prints the lines above, and the last `echo` shows the value from before sourcing (or an empty line when it was unset).

---

## Reliability

Covers: m6-d4 (retry with backoff), m6-d5 (fallback endpoint), m6-d6 (truncation guard),
m6-d7 (doom-loop approval card).

*Test steps to be added when m6-d4 through m6-d7 land.*

---

## Budget

Covers: m6-d8 (budget cap).

*Test steps to be added when m6-d8 lands.*

---

## TUI model controls

Covers: m6-d9 (`/model` picker and `--model`), m6-d12 (Markdown slash commands).

*Test steps to be added when m6-d9 and m6-d12 land.*

---

## Sessions and routing

Covers: m6-d10 (compaction on `compact`), m6-d11 (per-project policy, command splitting),
m6-d13 (agent profiles).

*Test steps to be added when m6-d10, m6-d11 and m6-d13 land.*

---

## Acceptance

Covers: m6-d14 (docs and ADR), m6-d15 (acceptance and tag).

*Test steps to be added when m6-d14 and m6-d15 are prepared.*
