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
warn  config: …/kirsch-m6-test/repo/.kirsch/config.toml: key "models.main" ignored (a project config may set only [context].project_files, policy.allow and tightening [policy] values)
```

*Text updated for m6-d11 (2026-11-27). The warning captured for m6-d2 ended `(a project config may set only [context].project_files)`. `kirsch doctor` now prints the ending above for this file. The ticks in this step are unchanged.*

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
`key \"models.main\" ignored (a project config may set only [context].project_files, policy.allow and tightening [policy] values)"}`.
*Text updated for m6-d11 (2026-11-27), as above. The m6-d2 capture ended `(a project config may set only [context].project_files)"}`. The debug-log line now ends as shown here, with `msg` set to `config`, as the crew saw on 2026-11-27.*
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
   Expected: npm prints a short banner, then one line per case, each starting
   `PASS` (or one `SKIP` line in place of the zsh cases when zsh is not
   installed). No line starts with `FAIL`. The last line reads
   `N passed, 0 failed, 0 skipped`, where N is the number of PASS lines. The
   run runs each case under bash and, where installed, under zsh, in a temporary
   home folder, and changes nothing in your real one.

   For example (captured 2026-11-25):

   ```
   34 passed, 0 failed, 0 skipped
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

### m6-d4 — Retry with backoff

**Technical checks (crew)**

Run these from the top folder of Kirsch. Each command names its expected result.
The outputs were captured on 2026-11-25 with Go 1.26.11 (the toolchain in `go.mod`),
on the working tree that holds the m6-d4 changes, before the m6-d4 commit.

1. `go test -count=1 -run 'Retry' ./internal/provider/anthropic/`
   Expected: one line starting `ok`, no line starting `FAIL`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/internal/provider/anthropic	0.375s
   ```

   The time differs from run to run. The `ok` and the package name must match.

2. `go test -count=1 -run 'ProviderEventToAgent|ProviderModelStream' ./internal/app/`
   Expected: one line starting `ok`, no line starting `FAIL`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/internal/app	0.292s
   ```

3. `npm run test:m6-fake-endpoint`
   Expected: one `PASS` line for each case, no line starting `FAIL`, and the last
   line reads `passed=N failed=0`, where N is the number of `PASS` lines.

   For example (captured 2026-11-25):

   ```
   passed=16 failed=0
   ```

**Fake endpoint**

The steps use `scripts/m6-fake-endpoint.py`, a local stand-in for the provider. It is
a test tool, not part of Kirsch, and it needs Python 3 only. Start it in a second
Terminal tab, from the kirsch folder, with the sequence the step names:

```bash
python3 scripts/m6-fake-endpoint.py --port 8789 --sequence 529,529,200
```

It listens on `127.0.0.1` only, so no other machine can reach it. It prints one line
for each request it answers, giving the request number and the status. It never prints
your key, the request headers or the request body. Stop it with Ctrl-C in its tab,
and start it again with the next step's sequence. If it prints
`cannot bind 127.0.0.1:8789`, another program is using that port: stop that program,
or pick another port and change `base_url` in the config to match.

**Your steps (operator)**

**Execution context for this section.** Run the steps in a Terminal in which you have
sourced `scripts/m6-test-env.sh` (the setup above), so `KIRSCH_BIN` is set. If the
setup warns that `bin/kirsch` does not exist, run `npm run build` from the kirsch folder
first. Sourcing the setup script rewrites `config.toml` to the base block, so write the
config below after you source it, and do not source the script again between steps.
Each step starts from an empty debug log, which the commands delete first. Session data
goes to `~/kirsch-m6-test/data`, and the repository is `~/kirsch-m6-test/repo`.

Before step 1, in the Kirsch tab, run:

```bash
source scripts/m6-test-env.sh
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
export FAKE_ENDPOINT_KEY=test
cd ~/kirsch-m6-test/repo
```

The key variable needs only a non-empty value; the fake does not check it.

For each step below, the Kirsch tab runs the same three things: delete the old debug
log, start Kirsch with the debug log on, then type the prompt, wait, and quit:

```bash
rm -f ~/kirsch-m6-test/state/kirsch/debug.log
KIRSCH_DEBUG=1 "$KIRSCH_BIN" --new
```

Type `say hello`, press Enter, wait for the reply or the card, then type `/quit` and press
Enter. Quitting is `/quit` (see [usage.md](../../../doc/usage.md#slash-commands)).

**m6-d4 step 1 — Two busy replies, then a good one.** Start the fake with
`--sequence 529,529,200`, then run the three things above.

You should see the reply `Hello from the fake endpoint.` after a few seconds. A notice
reads `· Unknown model: cost display unavailable; conservative budget in use.`; that
is expected, because `fake-model` is not in the catalog.

The fake's tab shows these lines:

```
base_url http://127.0.0.1:8789/v1 sequence 529,529,200
request 1: status 529, Retry-After not sent
request 2: status 529, Retry-After not sent
request 3: status 200, Retry-After not sent
```

Then run `grep 'provider retry' ~/kirsch-m6-test/state/kirsch/debug.log`. You should see
exactly these two lines:

```
{"time":"2026-11-25T23:03:01.072702+02:00","level":"DEBUG","msg":"provider retry","attempt":1,"status":529,"wait":"1s"}
{"time":"2026-11-25T23:03:02.085835+02:00","level":"DEBUG","msg":"provider retry","attempt":2,"status":529,"wait":"4s"}
```

Your timestamps differ; the `attempt`, `status` and `wait` fields must match.

- [ ] m6-d4 step 1: the reply appears; the fake shows request 1 at 529, request 2 at 529 and request 3 at 200; the debug log has exactly two `provider retry` lines, with waits `1s` and `4s`.

**m6-d4 step 2 — Three busy replies, then an error card.** Start the fake with
`--sequence 529`. The last entry repeats, so every request is a 529. Run the three things above.

You should see an error card titled `turn_error`. Its text, with the card's border
removed, is exactly this:

```
agent: model stream: provider_error: unavailable: service unavailable: server said "fake 529"
```

The fake's tab shows exactly three requests:

```
base_url http://127.0.0.1:8789/v1 sequence 529
request 1: status 529, Retry-After not sent
request 2: status 529, Retry-After not sent
request 3: status 529, Retry-After not sent
```

The debug log has exactly two `provider retry` lines, and the third failure gives no retry:

```
{"time":"2026-11-25T23:03:19.882577+02:00","level":"DEBUG","msg":"provider retry","attempt":1,"status":529,"wait":"1s"}
{"time":"2026-11-25T23:03:20.885767+02:00","level":"DEBUG","msg":"provider retry","attempt":2,"status":529,"wait":"4s"}
```

- [ ] m6-d4 step 2: the card's text matches the line above; the fake shows exactly three requests, all 529; the debug log has exactly two `provider retry` lines.

**m6-d4 step 3 — A refused key, no retry.** Start the fake with `--sequence 401`. Run the three things above.

You should see an error card titled `turn_error` at once. Its text is exactly this,
joined here because the card wraps it:

```
agent: model stream: provider_error: auth: provider "fake" rejected the API key (HTTP 401); set KIRSCH_FAKE_ENDPOINT_KEY or FAKE_ENDPOINT_KEY
```

The fake's tab shows exactly one request:

```
base_url http://127.0.0.1:8789/v1 sequence 401
request 1: status 401, Retry-After not sent
```

`grep 'provider retry' ~/kirsch-m6-test/state/kirsch/debug.log` prints nothing.

- [ ] m6-d4 step 3: the card appears at once with the text above; the fake shows exactly one request; the grep prints nothing.

**m6-d4 step 4 — One retry, with the provider's wait.** Start the fake with
`--sequence 429,200 --retry-after 2`. Run the three things above.

You should see the reply `Hello from the fake endpoint.`. The fake's tab shows:

```
base_url http://127.0.0.1:8789/v1 sequence 429,200
request 1: status 429, Retry-After sent
request 2: status 200, Retry-After not sent
```

The debug log has one `provider retry` line, and its wait is `2s`:

```
{"time":"2026-11-25T23:03:48.420799+02:00","level":"DEBUG","msg":"provider retry","attempt":1,"status":429,"wait":"2s"}
```

- [ ] m6-d4 step 4: the reply appears; the fake shows `Retry-After sent` on request 1 and 200 on request 2; the debug log's one `provider retry` line has `"wait":"2s"`.

**m6-d4 step 5 — Cancel during a wait (not observed by the crew).** The intended
check is: start the fake with `--sequence 529,529,200`, send the prompt, and press Esc
during the wait before the next request. Esc is the cancel key (see
[usage.md](../../../doc/usage.md#keys)). The turn should stop without an error card.
The fake should show one request, or two if Esc lands only during the second wait.

The crew could not drive this step. In the crew's runs, Kirsch processed the Esc
about six seconds after it was sent, when the third request had already returned the
reply. The 1-second and 4-second waits are too short for an automated Esc. The captured
run below shows that: the cancel came after the turn had finished, not during a wait.

Captured run (the fake's tab and the debug log; not a pass):

```
base_url http://127.0.0.1:8789/v1 sequence 529,529,200
request 1: status 529, Retry-After not sent
request 2: status 529, Retry-After not sent
request 3: status 200, Retry-After not sent
```

```
{"time":"2026-11-25T23:09:02.621625+02:00","level":"DEBUG","msg":"tui submitted","text":"say hello"}
{"time":"2026-11-25T23:09:02.625508+02:00","level":"DEBUG","msg":"provider retry","attempt":1,"status":529,"wait":"1s"}
{"time":"2026-11-25T23:09:03.637422+02:00","level":"DEBUG","msg":"provider retry","attempt":2,"status":529,"wait":"4s"}
{"time":"2026-11-25T23:09:09.136645+02:00","level":"DEBUG","msg":"tui requested cancel"}
```

What the code says should happen (not observed): a cancel during a wait ends the
request with a bare `context.Canceled`, after the requests already sent and with no
further request. The test that asserts this cancels during the first 1-second wait and
checks for one request and a bare cancel error (`internal/provider/anthropic/retry_test.go:236-265`).

- [ ] m6-d4 step 5: the turn stops with no error card. Write down the number of request lines the fake printed (one, or two) and whether Esc was sent during a wait. This is not a pass until you have seen it.

---

### m6-d5 — Fallback endpoint

**Technical checks (crew)**

Run these from the top folder of Kirsch. Each command names its expected result.
The outputs were captured on 2026-11-26 with Go 1.26.11 (the toolchain in `go.mod`),
on the working tree that holds the m6-d5 changes, before the m6-d5 commit. Before the
operator steps, `bin/kirsch` was rebuilt with `npm run build`, because the binary
from before the change does not carry it.

1. `go test -count=1 -run 'Fallback|WithoutThinking|AnsweredModel|ManualCompact' ./internal/app/`
   Expected: one line starting `ok`, no line starting `FAIL`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/internal/app	2.632s
   ```

   The time differs from run to run. The `ok` and the package name must match.

2. `go test -count=1 -run 'FallbackUsed' ./internal/session/`
   Expected: one line starting `ok`, no line starting `FAIL`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/internal/session	0.244s
   ```

3. `go test -count=1 -run 'EventType' ./internal/provider/`
   Expected: one line starting `ok`, no line starting `FAIL`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/internal/provider	0.499s
   ```

4. `npm run test:m6-fake-endpoint`
   Expected: one `PASS` line for each case, no line starting `FAIL`, and the last
   line reads `passed=N failed=0`, where N is the number of `PASS` lines.

   Captured output (2026-11-26):

   ```
   > kirsch@0.2.0-dev test:m6-fake-endpoint
   > bash scripts/m6-fake-endpoint-test.sh

   PASS 200 stream body
   PASS sequence 529,200
   PASS last entry repeats (got 200,529,529,529,)
   PASS retry-after on 429
   PASS no retry-after on 500
   PASS 404 on other path
   PASS large POST to a wrong path gets 404 (got 404; real path 200)
   PASS start fails and reaps a server that never prints (start rc 1, alive rc 1, 0s)
   PASS other methods 404 (got GET=404,PUT=404,DELETE=404,OPTIONS=404,PATCH=404,BREW=404,HEAD=404)
   PASS no key, body or path in output (leaked: none)
   PASS bad --sequence exits 2 (exit 2)
   PASS --sequence 1xx exits 2 (exit 2)
   PASS --sequence 204 exits 2 (exit 2)
   PASS --sequence 304 exits 2 (exit 2)
   PASS bad --port 70000 exits 2 (exit 2)
   PASS bad --port 0 exits 2 (exit 2)
   PASS bad --retry-after -1 exits 2 (exit 2)
   PASS bad --retry-after +5 exits 2 (exit 2)
   passed=18 failed=0
   ```

**Fake endpoint**

The steps use `scripts/m6-fake-endpoint.py`, as in m6-d4, and need a main copy
on port 8789 and a fallback copy on port 8790. Start each one in its
own Terminal tab, from the kirsch folder. Before each step, restart the copies with
the sequence that step names, so that their request numbers start at 1.

Main copy:

```bash
python3 scripts/m6-fake-endpoint.py --port 8789 --sequence 401
```

Fallback copy, for step 1 (step 2 restarts it with `--sequence 401`):

```bash
python3 scripts/m6-fake-endpoint.py --port 8790 --sequence 200 --text "Hello from the fallback endpoint."
```

Each copy listens on `127.0.0.1` only. It prints one line for each request it
answers, and never prints your key, the headers or the body. Stop a copy with
Ctrl-C in its tab. If it prints `cannot bind 127.0.0.1:8789` (or `8790`), another
program is using that port.

**Your steps (operator)**

**Execution context for this section.** As in m6-d4, run the steps in a Terminal in
which you have sourced `scripts/m6-test-env.sh`. If the setup warns that `bin/kirsch`
does not exist, run `npm run build` from the kirsch folder first. Sourcing the setup
script rewrites `config.toml`, so write the config below after you source it, and do
not source the script again between steps. Session data goes to `~/kirsch-m6-test/data`,
and the debug log goes to `~/kirsch-m6-test/state/kirsch/debug.log`.

Before step 1, in the Kirsch tab, run:

```bash
source scripts/m6-test-env.sh
cat > ~/kirsch-m6-test/config/kirsch/config.toml <<'EOF'
[session]
storage_dir = "~/kirsch-m6-test/data"

[provider.fake]
base_url = "http://127.0.0.1:8789/v1"
auth = "x-api-key"
api_key_env = "FAKE_ENDPOINT_KEY"
model = "fake-model"

[provider.fake2]
base_url = "http://127.0.0.1:8790/v1"
auth = "x-api-key"
api_key_env = "FAKE_ENDPOINT_KEY"
model = "fake2-model"

[models]
main = "fake"
fallback = ["fake2"]
EOF
export FAKE_ENDPOINT_KEY=key-m6d5-check
cd ~/kirsch-m6-test/repo
```

The key variable needs only a non-empty value; the fake does not check it. Step 5
looks for the value `key-m6d5-check` in the debug log.

For each step below, the Kirsch tab runs the same commands: delete the old debug
log, start Kirsch with the debug log on, then type the prompt, wait, and quit:

```bash
rm -f ~/kirsch-m6-test/state/kirsch/debug.log
KIRSCH_DEBUG=1 "$KIRSCH_BIN" --new
```

Type `say hello`, press Enter, wait for the reply or the card, then type `/quit` and
press Enter. Quitting is `/quit` (see [usage.md](../../../doc/usage.md#slash-commands)).

A notice reads `· Unknown model: cost display unavailable; conservative budget in use.`
at the start. That is expected, because `fake-model` is not in the catalog.

**How the crew ran these.** The crew ran every step below through a pseudo-terminal,
with expect, not by hand. It read the screen text from that output with the terminal
control codes removed. The lines quoted under each step are what the crew saw. Your
hand run is the check that counts. The crew observed every step below; none is marked
as not observed.

**m6-d5 step 1 — Main refuses the key, the fallback answers.** Restart the main copy
with `--sequence 401`, and the fallback copy with
`--sequence 200 --text "Hello from the fallback endpoint."`. Run the commands above.

You should see this line above the reply:

```
· fake failed (auth); fake2 answered (fake2-model)
```

Then the reply:

```
Hello from the fallback endpoint.
```

The main copy's tab shows `request 1: status 401, Retry-After not sent`. The fallback
copy's tab shows `request 1: status 200, Retry-After not sent`.

- [ ] m6-d5 step 1: the notice line and the reply appear as above; the main copy shows 401 for request 1, and the fallback copy shows 200 for request 1.

**m6-d5 step 2 — Both refuse the key.** Restart the main copy with `--sequence 401`,
and the fallback copy with `--sequence 401`. Run the commands above.

You should see this line above an error card:

```
· fake failed (auth); fake2 failed too
```

The card is titled `turn_error`. Its text, with the card's border removed, is below.
The card wraps the line, so it is joined here:

```
agent: model stream: provider_error: auth: provider "fake2" rejected the API key (HTTP 401); set KIRSCH_FAKE_ENDPOINT_KEY or FAKE_ENDPOINT_KEY
```

Each copy's tab shows `request 1: status 401, Retry-After not sent`.

- [ ] m6-d5 step 2: the notice reads `fake failed (auth); fake2 failed too`; the card's text names `fake2`; each copy shows one request, at 401.

**m6-d5 step 3 — No fallback in the config.** Stop the fallback copy with Ctrl-C.
Restart the main copy with `--sequence 401`. In the Kirsch tab, write this config,
which is the one above without the `fallback` line, and then run the commands above:

```bash
cat > ~/kirsch-m6-test/config/kirsch/config.toml <<'EOF'
[session]
storage_dir = "~/kirsch-m6-test/data"

[provider.fake]
base_url = "http://127.0.0.1:8789/v1"
auth = "x-api-key"
api_key_env = "FAKE_ENDPOINT_KEY"
model = "fake-model"

[provider.fake2]
base_url = "http://127.0.0.1:8790/v1"
auth = "x-api-key"
api_key_env = "FAKE_ENDPOINT_KEY"
model = "fake2-model"

[models]
main = "fake"
EOF
```

You should see no notice line. The error card is titled `turn_error`, and its text, with
the border removed and the wrap joined, is:

```
agent: model stream: provider_error: auth: provider "fake" rejected the API key (HTTP 401); set KIRSCH_FAKE_ENDPOINT_KEY or FAKE_ENDPOINT_KEY
```

The main copy's tab shows `request 1: status 401, Retry-After not sent`.
`grep 'provider fallback' ~/kirsch-m6-test/state/kirsch/debug.log` prints nothing.

- [ ] m6-d5 step 3: no notice; the card's text names `fake` and not `fake2`; the main copy shows one request, at 401; the grep prints nothing.

**m6-d5 step 4 — The session file records each attempt.** Run this after step 1, and
again after step 2 if you like. Sessions are kept, so one command shows both:

```bash
grep -rn fallback_used ~/kirsch-m6-test/data
```

The session files are under `~/kirsch-m6-test/data/sessions`, not in the state folder.
You should see one line for each attempt, with the file path, a line number and the
line. The step 1 attempt reads `"ok":true`, and the step 2 attempt reads `"ok":false`.
The step 1 line the crew saw:

```
.../data/sessions/<workspace-hash>/<session-file>.jsonl:3:{"v":1,"type":"fallback_used","from":"fake","to":"fake2","model":"fake2-model","reason":"auth","ok":true}
```

- [ ] m6-d5 step 4: the step 1 attempt shows `"ok":true`; the step 2 attempt shows `"ok":false`; each attempt is one line.

**m6-d5 step 5 — The debug log holds no key.** Run these straight after step 1, before
step 2 deletes the debug log. The debug log is on because the run used `KIRSCH_DEBUG=1`
(see [Debug log](../../../doc/configuration.md#debug-log)).

```bash
grep -c 'key-m6d5-check' ~/kirsch-m6-test/state/kirsch/debug.log
grep 'provider fallback' ~/kirsch-m6-test/state/kirsch/debug.log
```

You should see `0` from the first command. The second prints one line, with a time
at the front, and these fields:

```
"msg":"provider fallback","from":"fake","to":"fake2","model":"fake2-model","reason":"auth","ok":true
```

- [ ] m6-d5 step 5: the first command prints `0`; the `provider fallback` line has the fields above and no key.

When you finish, stop the copies with Ctrl-C.

---

### m6-d6 — Truncation guard

**Technical checks (crew)**

Run these from the top folder of Kirsch. Each command names its expected result.
The outputs were captured on 2026-11-26 with Go 1.26.11 (the toolchain in `go.mod`),
on the working tree that holds the m6-d6 changes, before the m6-d6 commit. Before the
operator steps, `bin/kirsch` was rebuilt with `npm run build`, because the binary from
before the change does not carry it.

1. `go test -count=1 -run 'CutOff|MaxTokens|UnrunReporter|StopMaxTokens' ./internal/agent/ ./internal/app/`
   Expected: a line starting `ok` for each package named, no line starting `FAIL`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/internal/agent	0.429s
   ok  	github.com/djm56/kirsch/internal/app	0.819s
   ```

2. `go test -count=1 -run 'CutOffToolInput|InvalidToolInput' ./internal/provider/anthropic/`
   Expected: a line starting `ok`, no line starting `FAIL`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/internal/provider/anthropic	0.235s
   ```

3. `go test -count=1 ./internal/arch/`
   Expected: a line starting `ok`, no line starting `FAIL`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/internal/arch	1.404s
   ```

4. `npm run test:m6-fake-endpoint`
   Expected: one `PASS` line for each case, no line starting `FAIL`, and the last
   line reads `passed=N failed=0`, where N is the number of `PASS` lines.

   Captured output (2026-11-26):

   ```
   > kirsch@0.2.0-dev test:m6-fake-endpoint
   > bash scripts/m6-fake-endpoint-test.sh

   PASS 200 stream body
   PASS sequence 529,200
   PASS last entry repeats (got 200,529,529,529,)
   PASS retry-after on 429
   PASS no retry-after on 500
   PASS 404 on other path
   PASS large POST to a wrong path gets 404 (got 404; real path 200)
   PASS start fails and reaps a server that never prints (start rc 1, alive rc 1, 0s)
   PASS other methods 404 (got GET=404,PUT=404,DELETE=404,OPTIONS=404,PATCH=404,BREW=404,HEAD=404)
   PASS no key, body or path in output (leaked: none)
   PASS tool-cut-off: cut-off call first, text after (input: invalid {"path": "README.m)
   PASS no tool-cut-off: first 200 is the text reply
   PASS tool-cut-off after a 529: the first 200 is the cut-off call
   PASS bad --sequence exits 2 (exit 2)
   PASS --sequence 1xx exits 2 (exit 2)
   PASS --sequence 204 exits 2 (exit 2)
   PASS --sequence 304 exits 2 (exit 2)
   PASS bad --port 70000 exits 2 (exit 2)
   PASS bad --port 0 exits 2 (exit 2)
   PASS bad --retry-after -1 exits 2 (exit 2)
   PASS bad --retry-after +5 exits 2 (exit 2)
   passed=21 failed=0
   ```

**Fake endpoint**

The steps use `scripts/m6-fake-endpoint.py` with one copy on port 8789, in its own
Terminal tab, from the kirsch folder. If a copy from m6-d5 is still running on 8789,
stop it with Ctrl-C first.

```bash
python3 scripts/m6-fake-endpoint.py --port 8789 --sequence 200 --tool-cut-off --text "Reply after the cut-off, m6-d6 check."
```

The first reply the copy sends is a `read_file` call cut off by the output limit. Every
later reply carries the text after `--text`. The copy listens on `127.0.0.1` only, prints
one line for each request it answers, and never prints your key, the headers or the body.
If it prints `cannot bind 127.0.0.1:8789`, another program is using that port. Stop the
copy with Ctrl-C when you finish.

**Your steps (operator)**

**Execution context for this section.** As in m6-d5, run the steps in a Terminal in
which you have sourced `scripts/m6-test-env.sh`. Sourcing the setup script rewrites
`config.toml`, so write the config below after you source it, and do not source the
script again between steps.

Before step 1, in the Kirsch tab, run:

```bash
source scripts/m6-test-env.sh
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
export FAKE_ENDPOINT_KEY=key-m6d6-check
cd ~/kirsch-m6-test/repo
```

The key variable needs only a non-empty value; the fake does not check it.

**Step 1 — the cut-off reply.** In the Kirsch tab, run `"$KIRSCH_BIN" --new`. Type
`say hello`, press Enter, and wait for the reply text. Then type `/quit` and press Enter.

You should see, in this order, the dim notice, a `read_file` card whose head row
ends with `✗ not run: …`, and then the reply text. At an 80-column window the crew saw
the head row stop at `before th`. The crew did not test other widths. The screen read:

```
 say hello
 · reply cut off — output limit reached (16384 tokens)
 ┃ ▾ read_file · ✗ not run: the reply was cut off at the output limit before th
 · cost display unavailable, conservative budget in use
 Reply after the cut-off, m6-d6 check.
```

- [ ] m6-d6 step 1: the notice, the failed `read_file` card and the reply text appear as above, and `/quit` ends Kirsch.

**Step 2 — resume.** In the Kirsch tab, run `"$KIRSCH_BIN" resume`. Do not send a new
message. Read what the screen shows, then type `/quit` and press Enter.

The crew saw the transcript come back. The failed card is shown again, but drawn
differently: the head row shows only `✗`, and the text sits in a box that ends with `⋯`
at 80 columns. The screen read:

```
 · session resumed
 ── you ───────────────────────────────────────────────────────────────────────
 say hello
 · reply cut off — output limit reached (16384 tokens)
 ▾ read_file · ✗
   ┌──────────────────────────────────────────────────────────────────────────┐
   │ not run: the reply was cut off at the output limit before this call was ⋯│
   └──────────────────────────────────────────────────────────────────────────┘
 Reply after the cut-off, m6-d6 check.
 · cost display unavailable, conservative budget in use
```

Whether the card opens to show the full text was not observed by the crew.

- [ ] m6-d6 step 2: the resume screen shows the failed card with the same text, and `/quit` ends Kirsch.

**Step 3 — the session file.** In the Kirsch tab, run:

```bash
grep -h '"type":"tool.completed"' "$(ls -t ~/kirsch-m6-test/data/sessions/*/*.jsonl | head -1)"
```

You should see one line, which carries `"ok":false` and the fixed text. The crew saw:

```
{"v":1,"type":"tool.completed","id":"toolu_cutoff_1","ok":false,"content":"not run: the reply was cut off at the output limit before this call was complete; send it again with smaller input, or split the work into smaller steps","truncated":false}
```

- [ ] m6-d6 step 3: the line has `"ok":false` and the content `not run: the reply was cut off at the output limit before this call was complete; send it again with smaller input, or split the work into smaller steps`.

---

### m6-d7 — Doom-loop approval card

**Technical checks (crew)**

Run these from the top folder of Kirsch. Each command names its expected result.
The outputs were captured on 2026-11-26 with Go 1.26.11 (the toolchain in `go.mod`),
on the working tree that holds the m6-d7 changes, before the m6-d7 commit. Before the
operator steps, `bin/kirsch` was rebuilt with `npm run build`, because the binary from
before the change does not carry it.

1. `go test -count=1 -run 'Loop|CallKey' ./internal/agent/`
   Expected: a line starting `ok`, no line starting `FAIL`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/internal/agent	0.631s
   ```

2. `go test -count=1 -run 'ApproveLoop|LoopRejection|LoopApprover|MaxTurns' ./internal/app/`
   Expected: a line starting `ok`, no line starting `FAIL`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/internal/app	0.882s
   ```

3. `go test -count=1 -run 'LoopCard' ./internal/tui/`
   Expected: a line starting `ok`, no line starting `FAIL`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/internal/tui	0.554s
   ```

4. `go test -count=1 ./internal/arch/`
   Expected: a line starting `ok`, no line starting `FAIL`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/internal/arch	1.094s
   ```

5. `npm run test:m6-fake-endpoint`
   Expected: one `PASS` line for each case, no line starting `FAIL`, and the last
   line reads `passed=N failed=0`, where N is the number of `PASS` lines.

   Captured output (2026-11-26):

   ```
   > kirsch@0.2.0-dev test:m6-fake-endpoint
   > bash scripts/m6-fake-endpoint-test.sh

   PASS 200 stream body
   PASS sequence 529,200
   PASS last entry repeats (got 200,529,529,529,)
   PASS retry-after on 429
   PASS no retry-after on 500
   PASS 404 on other path
   PASS large POST to a wrong path gets 404 (got 404; real path 200)
   PASS start fails and reaps a server that never prints (start rc 1, alive rc 1, 0s)
   PASS other methods 404 (got GET=404,PUT=404,DELETE=404,OPTIONS=404,PATCH=404,BREW=404,HEAD=404)
   PASS no key, body or path in output (leaked: none)
   PASS tool-cut-off: cut-off call first, text after (input: invalid {"path": "README.m)
   PASS no tool-cut-off: first 200 is the text reply
   PASS tool-cut-off after a 529: the first 200 is the cut-off call
   PASS repeat-tool: same call each time, new id each time (toolu_repeat_1 read_file {"path":_"README.md"} tool_use | toolu_repeat_2 read_file {"path":_"README.md"} tool_use | toolu_repeat_3 read_file {"path":_"README.md"} tool_use)
   PASS repeat-tool with tool-cut-off exits 2 (exit 2)
   PASS bad --sequence exits 2 (exit 2)
   PASS --sequence 1xx exits 2 (exit 2)
   PASS --sequence 204 exits 2 (exit 2)
   PASS --sequence 304 exits 2 (exit 2)
   PASS bad --port 70000 exits 2 (exit 2)
   PASS bad --port 0 exits 2 (exit 2)
   PASS bad --retry-after -1 exits 2 (exit 2)
   PASS bad --retry-after +5 exits 2 (exit 2)
   passed=23 failed=0
   ```

**Fake endpoint**

The steps use `scripts/m6-fake-endpoint.py` with one copy on port 8789, in its own
Terminal tab, from the kirsch folder. If a copy from m6-d6 is still running on 8789,
stop it with Ctrl-C first.

```bash
python3 scripts/m6-fake-endpoint.py --port 8789 --sequence 200 --repeat-tool
```

Every 200 reply the copy sends is the same `read_file` call on `README.md`, with the same
input each time and a new call id on each reply. Kirsch runs the call, sends the result
back, and gets the same call again, which is what a model stuck in a loop does. The copy
listens on `127.0.0.1` only, prints one line for each request it answers, and never
prints your key, the headers or the body. If it prints `cannot bind 127.0.0.1:8789`,
another program is using that port. Stop the copy with Ctrl-C when you finish.

**Your steps (operator)**

**Execution context for this section.** As in m6-d5 and m6-d6, run the steps in a
Terminal in which you have sourced `scripts/m6-test-env.sh`. Sourcing the setup script
rewrites `config.toml`, so write the config below after you source it, and do not source
the script again between steps.

Before step 1, in the Kirsch tab, run:

```bash
source scripts/m6-test-env.sh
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
export FAKE_ENDPOINT_KEY=key-m6d7-check
cd ~/kirsch-m6-test/repo
```

The key variable needs only a non-empty value; the fake does not check it.

Each step below says where a call number comes from. The crew counted the fake's replies
within one message: the first reply of a message carries call 1, the next carries call 2,
and so on. Your numbers should match the crew's, but the screen is what you check.

**Step 1 — the card, and y.** In the Kirsch tab, run `"$KIRSCH_BIN" --new`. Type
`read the README`, press Enter, and wait. Calls 1 and 2 run, each with a card that reads `✓ ok`, and no
approval card appears for them. Call 3 is held. The crew saw the card at call 3. The
screen read:

```
▾ read_file README.md · lines 1-1 · <1ms · ✓ ok
  ┌──────────────────────────────────────────────────────────────────────────┐
  │ 1   A test folder for Kirsch.                                            │
  └──────────────────────────────────────────────────────────────────────────┘
◐ read_file README.md · running
┌─ approval required ──────────────────────────────────────────────────────┐
│ repeated tool call                                                       │
│                                                                          │
│ read_file requested 3 times in a row with the same input                 │
│                                                                          │
│ [y] run it again   [n] stop the turn                                     │
└──────────────────────────────────────────────────────────────────────────┘
fake-model · ⠹ awaiting approval · in 15 out 27 cache 0/0 · $? context 1% full
>                                                (input disabled, Esc cancels)
y approve · n reject · Esc cancel
```

Press `y`. The held call runs, and its card changes to a line that reads
`▸ repeated tool call read_file · 364ms · ✓ approved`. The crew saw the next approval
card appear at call 6. The screen read the same as above, with the card's head line and
elapsed time changed. Do not press a key on this second card yet.

- [ ] m6-d7 step 1: the first card names `read_file`, the `y` makes the call run, and the second card appears later, with the same action keys.

**Step 2 — n.** On the second card, press `n`. You should see the held call's card
change to `▾ read_file README.md · ⊘`, a line `▸ repeated tool call read_file · 12.2s · ✗ rejected`
(the elapsed time varies), and the dim notice below. The crew saw:

```
▾ read_file README.md · ⊘
▸ repeated tool call read_file · 12.2s · ✗ rejected
· turn stopped — a repeated tool call was not run
fake-model · idle · in 30 out 54 cache 0/0 · $?
> ▌
↑↓ history · ⇧↑/Tab cards · /help
```

No error card appears. The prompt is back.

- [ ] m6-d7 step 2: the notice `turn stopped — a repeated tool call was not run` appears, the prompt returns, and there is no error card.

**Step 3 — a new message starts the count again.** Type `read the README again`, press
Enter, and wait. Calls 1 and 2 of this message run with `✓ ok` cards and no approval card. The card
appears at call 3 of this message. The crew saw the card read the same as
in step 1. Do not press a key yet.

- [ ] m6-d7 step 3: no approval card appears at the first call of the new message, and the card appears at its third call.

**Step 4 — a and d do nothing.** On the card from step 3, press `a`, wait two seconds,
then press `d`, and wait two seconds. The card stays on the screen with its action
keys. The footer line stays `y approve · n reject · Esc cancel`, and no detail view opens.
The crew saw both as described. Then press `n`. The notice appears as it did in step 2.

The footer line names `y approve` and `n reject`, while the card names `run it again` and
`stop the turn`. The crew saw this on each card. It is recorded as found and is carried
under *Open from m6-d7* in `plan/PROGRESS.md`.

- [ ] m6-d7 step 4: `a` and `d` leave the card as it is, and `n` then gives the notice.

**Step 5 — the session file.** Type `/quit` and press Enter in the Kirsch tab. Then run:

```bash
grep -h '"type":"turn.completed"' "$(ls -t ~/kirsch-m6-test/data/sessions/*/*.jsonl | head -1)"
grep -h 'not run: the user stopped' "$(ls -t ~/kirsch-m6-test/data/sessions/*/*.jsonl | head -1)"
```

You should see a `turn.completed` line for each turn that ended with `n`, each reading
`"status":"cancelled"`: the turn that ended in step 2 and the turn that ended in step 4.
The second command prints a `tool.completed` line for each rejected call. The crew saw:

```
{"v":1,"type":"turn.completed","status":"cancelled"}
{"v":1,"type":"turn.completed","status":"cancelled"}
{"v":1,"type":"tool.completed","id":"toolu_repeat_15","ok":false,"content":"not run: the user stopped this turn after the same call was repeated with the same input","truncated":false}
{"v":1,"type":"tool.completed","id":"toolu_repeat_18","ok":false,"content":"not run: the user stopped this turn after the same call was repeated with the same input","truncated":false}
```

The file does not contain the word `loop_rejected`. The kind of the rejected result is not
written to the session file, and the notice text is not written there either. The
rejected call is recorded by its `"ok":false` and its fixed content.

- [ ] m6-d7 step 5: each turn that ended with `n` has a `turn.completed` line with `"status":"cancelled"`, and each rejected call has a `tool.completed` line with `"ok":false` and the fixed content above.

**Not observed by the crew**

- **Esc while the card is up.** Not observed by the crew. The crew did not press Esc in
  this run, so no screen for it exists.
- **Widths other than 80 columns.** Not observed by the crew. The crew used 80 columns.
- **A real Terminal window.** Not observed by the crew. The crew ran Kirsch through a
  pseudo-terminal and read the screen with a terminal emulator.

When you finish, stop the copy with Ctrl-C.

---

## Budget

Covers: m6-d8 (budget cap).

### m6-d8 — Budget cap

**Technical checks (crew)**

Run these from the top folder of Kirsch. Each command names its expected result.
The outputs were captured on 2026-11-26 with Go 1.26.11 (the toolchain in `go.mod`),
on the working tree that holds the m6-d8 changes, before the m6-d8 commit. Before the
operator steps, `bin/kirsch` was rebuilt with `npm run build`.

1. `go test -count=1 -run 'CostCap|Budget|MaxCostUSD|SubmitRefuses|SubmitRuns|SubmitDoesNotRefuse|StatusInfoBudget' ./internal/app/ ./internal/config/ ./cmd/kirsch/`
   Expected: a line starting `ok` for each package named, no line starting `FAIL`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/internal/app	3.657s
   ok  	github.com/djm56/kirsch/internal/config	1.586s
   ok  	github.com/djm56/kirsch/cmd/kirsch	2.367s
   ```

2. `go test -count=1 -run 'StatusCommandRendersBudgetLine' ./internal/tui/`
   Expected: a line starting `ok`, no line starting `FAIL`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/internal/tui	0.578s
   ```

3. `go test -count=1 ./internal/arch/`
   Expected: a line starting `ok`, no line starting `FAIL`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/internal/arch	1.550s
   ```

**Fake endpoint**

The steps use `scripts/m6-fake-endpoint.py` with one copy on port 8789, in its own
Terminal tab, from the kirsch folder. If a copy from m6-d6 or m6-d7 is still running on
8789, stop it with Ctrl-C first.

```bash
python3 scripts/m6-fake-endpoint.py --port 8789 --sequence 200 --text "Budget check reply from the fake endpoint."
```

The copy prints a line for each request it answers, in the form
`request N: status 200, Retry-After not sent`. The model name the steps use,
`fake-model`, is not in Kirsch's built-in catalog. Its cost is unknown, so the cap is
not applied to it. The steps add a catalog row for it, as a test row, so the cap can
apply.

**Your steps (operator)**

**Execution context for this section.** As in m6-d7, run the steps in a Terminal in
which you have sourced `scripts/m6-test-env.sh`. Sourcing the setup script rewrites
`config.toml` and deletes `models.toml`, so write both files below after you source it,
and do not source the script again between steps.

Before step 1, in the Kirsch tab, run:

```bash
source scripts/m6-test-env.sh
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
cat > ~/kirsch-m6-test/config/kirsch/models.toml <<'EOF'
[[model]]
id = "fake-model"
context_window = 200000
max_output = 4096
pricing = "per_token"
input_per_mtok = 100
output_per_mtok = 100
cache_read_per_mtok = 0
cache_write_per_mtok = 0
unverified = true
EOF
export FAKE_ENDPOINT_KEY=key-m6d8-check
cd ~/kirsch-m6-test/repo
```

The key variable needs only a non-empty value; the fake does not check it. The rates in
the `models.toml` row are high on purpose, so the estimate for a first request is over
the small caps below. They are test figures, not prices. The amount after `up to` depends
on the size of the prompt, so your figure will differ from the crew's.

**Step 1 — a cap below the estimate.** In the Kirsch tab, run
`"$KIRSCH_BIN" --new --budget-usd 0.10`. Type `budget step one message`, press Enter,
and wait. The notice appears at once. The screen read (blank rows and the top of the
screen left out):

```
 ── you ───────
 budget step one message

 · budget cap reached — $0.00 spent of $0.10; this turn could cost up to $0.56
```

The composer is empty again, and the copy's tab prints no new line.

- [ ] m6-d8 step 1: the notice reads `budget cap reached — $0.00 spent of $0.10; this turn could cost up to` followed by an amount, the copy's tab prints no new line, and the composer is empty. Type `/quit`, then Enter.

**Step 2 — a cap above the estimate.** Run `"$KIRSCH_BIN" --new --budget-usd 50`.
Type `budget step two message`, press Enter, and wait for the reply. Then type
`/status` and press Enter. The screen read (the session ID is shown as `<id>`):

```
 ── you ───────
 budget step two message
 Budget check reply from the fake endpoint.
 · model fake-model · endpoint fake · base_url 127.0.0.1 · key source FAKE_ENDPOINT_KEY · context
 none · branch master · dirty 1 · session <id> · tokens in 5
 out 9 cache 0 · budget $0.00 of $50.00 · compaction 0% · grants none
```

- [ ] m6-d8 step 2: the reply arrives, the copy's tab prints a new line for the request, and the `/status` line reads `budget $0.00 of $50.00`. The spent figure is the cost of this turn at the rates above, rounded to cents, so yours may differ in the cents. Type `/quit`, then Enter.

**Step 3 — no cap.** Run `"$KIRSCH_BIN" --new`, with no `--budget-usd`. Type `/status`
and press Enter. The screen read ends:

```
 out 0 cache 0 · budget none · compaction — · grants none
```

- [ ] m6-d8 step 3: the `/status` line reads `budget none`, and the copy's tab prints no new line. Type `/quit`, then Enter.

**Step 4 — a flat-rate model.** In the Kirsch tab, run this, which rewrites the
`fake-model` row to flat pricing and starts Kirsch with a small cap:

```bash
cat > ~/kirsch-m6-test/config/kirsch/models.toml <<'EOF'
[[model]]
id = "fake-model"
context_window = 200000
max_output = 4096
pricing = "flat"
unverified = true
EOF
"$KIRSCH_BIN" --new --budget-usd 0.10
```

Type `budget step four message`, press Enter, and wait for the reply. Then type
`/status` and press Enter. The screen read ends:

```
 ── you ───────
 budget step four message
 Budget check reply from the fake endpoint.
 ...
 out 9 cache 0 · budget $0.10 cap not applied — flat-rate endpoint · compaction 0% · grants none
```

- [ ] m6-d8 step 4: the reply arrives, the copy's tab prints a new line for the request, and the `/status` line reads `budget $0.10 cap not applied — flat-rate endpoint`. Type `/quit`, then Enter.

**Step 5 — a negative value at startup.** In the Kirsch tab, run
`"$KIRSCH_BIN" --new --budget-usd -1`. Kirsch stops at once and returns to the prompt,
and the screen read is this line:

```
kirsch: --budget-usd: must not be negative, got -1
```

Then run `echo $?`. It prints `1`.

- [ ] m6-d8 step 5: the line above appears, and `echo $?` prints `1`.

When you finish, stop the copy with Ctrl-C.

**Not observed by the crew**

- **Up-arrow recovery of the refused text.** Not observed by the crew. The crew saw the
  composer empty after the refusal, and it did not press Up.
- **Later requests of a running turn, and compaction, against the cap.** Not observed by
  the crew. The steps under a cap send only the first request of each turn; the fake log
  shows no request after it.
- **A project file that sets `max_cost_usd`.** Not observed by the crew. The steps did
  not write a project file, and the debug-log warning was not read.
- **`kirsch doctor` and `kirsch models` with `--budget-usd`.** Not observed by the crew.
  Those commands do not read the flag (carried item S4 in *Open from m6-d8*).
- **Widths other than 100 columns.** Not observed by the crew. The crew set 100 columns
  and 30 rows with `stty`.
- **A real Terminal window.** Not observed by the crew. The crew ran Kirsch through a
  pseudo-terminal and read the screen with a terminal emulator.

---

## TUI model controls

Covers: m6-d9 (`/model` picker and `--model`), m6-d12 (Markdown slash commands).

### m6-d9 — /model picker and --model

**Technical checks (crew)**

Run these from the top folder of Kirsch. Each command names its expected result.
The outputs were captured on 2026-11-26 with Go 1.26.11 (the toolchain in `go.mod`),
on the working tree that holds the m6-d9 changes, before the m6-d9 commit. Before the
operator steps, `bin/kirsch` was rebuilt with `npm run build`.

1. `go test -count=1 -run 'Model|Picker|MainEndpoint|ModelChoices|ModelFlag|ModelChanged|Onboarding' ./internal/app/ ./internal/tui/ ./internal/config/ ./internal/session/ ./cmd/kirsch/`
   Expected: a line starting `ok` for each package named, no line starting `FAIL`, and no line reading `[no tests to run]`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/internal/app	5.233s
   ok  	github.com/djm56/kirsch/internal/tui	1.238s
   ok  	github.com/djm56/kirsch/internal/config	0.630s
   ok  	github.com/djm56/kirsch/internal/session	2.231s
   ok  	github.com/djm56/kirsch/cmd/kirsch	3.045s
   ```

2. `go test -count=1 ./internal/arch/`
   Expected: a line starting `ok`, no line starting `FAIL`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/internal/arch	1.065s
   ```

**Fake endpoints**

The steps use `scripts/m6-fake-endpoint.py`, with a copy on port 8789 and a copy on
port 8790, each in its own Terminal tab, from the kirsch folder. Start them after
the setup block below, so the copies answer the requests the steps send.

```bash
python3 scripts/m6-fake-endpoint.py --port 8789 --sequence 200 --text "Fake one reply: the main endpoint answered."
python3 scripts/m6-fake-endpoint.py --port 8790 --sequence 200 --text "Fake two reply: the switched endpoint answered."
```

Each copy prints a line for each request it answers, in the form
`request N: status 200, Retry-After not sent`. The model names the steps use,
`fake-model` and `fake2-model`, are not in Kirsch's built-in catalog. Their cost is
unknown, so the status bar shows `$?`, and the start shows a notice that the cost
display is unavailable.

**Your steps (operator)**

**Execution context for this section.** Each step runs in the Kirsch tab, in a
Terminal in which you have sourced `scripts/m6-test-env.sh` (without a pipe) and then
run the setup block below. Sourcing the setup script rewrites `config.toml`, and the
setup block writes it again, so run the setup block once, after sourcing. Do not
source the setup script again between steps. Only step 2 sends a request, and it goes
to the fake2 copy on port 8790, so that copy must be running for step 2. The other steps
send no request.

If `ANTHROPIC_API_KEY` or `KIRSCH_ANTHROPIC_API_KEY` is set in your shell, the picker
also lists `anthropic/…` as an extra row. The setup block unsets both, so the picker
lists only the test endpoints.

Before the setup block, in the Kirsch tab, run:

```bash
source scripts/m6-test-env.sh
unset ANTHROPIC_API_KEY KIRSCH_ANTHROPIC_API_KEY
cat > ~/kirsch-m6-test/config/kirsch/config.toml <<'EOF'
[session]
storage_dir = "~/kirsch-m6-test/data"

[provider.fake]
base_url = "http://127.0.0.1:8789/v1"
auth = "x-api-key"
api_key_env = "FAKE_ENDPOINT_KEY"
model = "fake-model"

[provider.fake2]
base_url = "http://127.0.0.1:8790/v1"
auth = "x-api-key"
api_key_env = "FAKE2_ENDPOINT_KEY"
model = "fake2-model"

[models]
main = "fake"
EOF
export FAKE_ENDPOINT_KEY=key-m6d9-check
export FAKE2_ENDPOINT_KEY=key-m6d9-check-2
cd ~/kirsch-m6-test/repo
```

The key variables need only a non-empty value; the fakes do not check them.

**Before each launch of Kirsch**, run this in the Kirsch tab:

```bash
echo "$XDG_CONFIG_HOME"
echo "$XDG_STATE_HOME"
grep -n storage_dir ~/kirsch-m6-test/config/kirsch/config.toml
```

The first line must end in `kirsch-m6-test/config`, the second in `kirsch-m6-test/state`,
and the grep must print `storage_dir = "~/kirsch-m6-test/data"`. If either XDG line does
not point into `~/kirsch-m6-test`, stop, and do not start Kirsch.

**Step 1 — start on the main endpoint.** Run `"$KIRSCH_BIN" --new`. The screen read
(blank rows and the top of the banner left out):

```
 · Unknown model: cost display unavailable; conservative budget in use.

 fake/fake-model · idle · 0 tok
```

- [ ] m6-d9 step 1: the status bar reads `fake/fake-model · idle`.

**Step 2 — switch with the picker, then send.** Type `/model` and press Enter. The
screen read (blank rows left out):

```
           ┌─ model ────────────────────────────────────────────────────────────────────┐
 █▄▀ █ █▀█ │ > fake/fake-model (current)                                                │
 █▀▄ █ █▀▄ │   fake2/fake2-model                                                        │
           ├────────────────────────────────────────────────────────────────────────────┤
 v0.2.0-dev│ ↑↓ select · Enter apply · Esc cancel                                       │
           └────────────────────────────────────────────────────────────────────────────┘
```

Press Down, then Enter. The status bar reads `fake2/fake2-model · idle · 0 tok`. Type
`m6d9 step two message`, press Enter, and wait for the reply. The screen read (blank
rows left out):

```
 ── you ───────
 m6d9 step two message

 Fake two reply: the switched endpoint answered.
```

The status bar then reads `fake2/fake2-model · idle · in 5 out 9 cache 0/0 · $?`.

- [ ] m6-d9 step 2: the picker lists `fake/fake-model (current)` above `fake2/fake2-model`, Down and Enter move the status bar to `fake2/fake2-model`, the reply reads `Fake two reply: the switched endpoint answered.`, the fake2 tab prints `request 1: status 200, Retry-After not sent`, and the fake tab prints no new line.

**Step 3 — open the picker and cancel.** Type `/model` and press Enter. The picker
reads `> fake2/fake2-model (current)`, with `fake/fake-model` above it. Press Esc. The
status bar still reads `fake2/fake2-model · idle`.

- [ ] m6-d9 step 3: the picker marks `fake2/fake2-model` as current, Esc closes it, and the status bar is unchanged. Neither fake tab prints a new line.

**Step 4 — quit, then resume.** Type `/quit`, then Enter. In the Kirsch tab run
`"$KIRSCH_BIN" resume`. The screen read ends:

```
 · session resumed
 ...
 fake2/fake2-model · idle · in 5 out 9 cache 0/0 · $?
```

- [ ] m6-d9 step 4: the status bar reads `fake2/fake2-model`, and the transcript shows the reply from step 2.

Type `/quit`, then Enter.

**Step 5 — the flag wins over the resumed choice.** Run `"$KIRSCH_BIN" --model fake resume`.
The status bar reads `fake/fake-model · idle · in 5 out 9 cache 0/0 · $?`, and no notice
appears.

- [ ] m6-d9 step 5: the status bar reads `fake/fake-model`, not `fake2/fake2-model`, and no notice appears.

Type `/quit`, then Enter. Then run `"$KIRSCH_BIN" resume` once more. The status bar
reads `fake/fake-model · idle`, because the flag's choice was recorded in the session.

- [ ] m6-d9 step 5b: the plain resume reads `fake/fake-model` and does not restore `fake2`.

Type `/quit`, then Enter.

**Step 6 — a bad --model value stops the start.** Run `"$KIRSCH_BIN" --model nosuch`.
Kirsch stops at once and returns to the prompt, and the screen read is this line:

```
kirsch: --model: unknown endpoint "nosuch"
```

Then run `echo $?`. It prints `1`.

- [ ] m6-d9 step 6: the line above appears, and `echo $?` prints `1`.

**Step 7 — an unavailable endpoint on resume.** First, make the session's last choice
`fake2`. Run `"$KIRSCH_BIN" resume`, type `/model`, press Down, then Enter. The status
bar reads `fake2/fake2-model`. Type `/quit`, then Enter.

Then, in the Kirsch tab, run `unset FAKE2_ENDPOINT_KEY`, and run
`"$KIRSCH_BIN" resume`. The screen read ends:

```
 · this session last used fake2, which is unavailable (no API key); using fake
 · cost display unavailable, conservative budget in use
 ...
 fake/fake-model · idle · in 5 out 9 cache 0/0 · $?
```

- [ ] m6-d9 step 7: the notice reads `this session last used fake2, which is unavailable (no API key); using fake`, and the status bar reads `fake/fake-model`.

Type `/quit`, then Enter. Then run `export FAKE2_ENDPOINT_KEY=key-m6d9-check-2` if you
want to use `fake2` again.

**Step 8 — the session file.** Run this in the Kirsch tab, after step 7. It prints the
`model_changed` lines of the session the steps used, which is the newest file in the
sessions folder:

```bash
grep -n '"type":"model_changed"' "$(ls -t ~/kirsch-m6-test/data/sessions/*/*.jsonl | head -1)"
```

The screen read in the crew's run, with the session's file name left out:

```
1:{"v":1,"type":"model_changed","endpoint":"fake2","model":"fake2-model"}
7:{"v":1,"type":"model_changed","endpoint":"fake","model":"fake-model"}
8:{"v":1,"type":"model_changed","endpoint":"fake2","model":"fake2-model"}
```

Line 1 is the switch in step 2, line 7 is the flag in step 5, and line 8 is the switch
in step 7. Your lines are the same in kind; the line numbers depend on the messages you
sent.

- [ ] m6-d9 step 8: the lines read `model_changed` for `fake2`, then `fake`, then `fake2`, in the order the steps made them.

When you finish, stop the fake copies with Ctrl-C, and type `/quit` if Kirsch is still open.

**Not observed by the crew**

- **A real Terminal window.** Not observed by the crew. The crew ran Kirsch through a pseudo-terminal, with the size set to 100 columns and 30 rows with `stty`, and read the screen with a terminal emulator.
- **The `k` and `j` keys, and Ctrl+C, in the picker.** Not observed by the crew. The crew used Up, Down, Enter and Esc.
- **`/model` when no endpoint has a key.** Not observed by the crew. Every run had the test endpoints keyed, so the notice `no model to switch to: no endpoint has an API key set` was not shown.
- **A switch refused while a turn or a compaction runs.** Not observed by the crew. The composer is disabled while busy, so `/model` cannot be typed then, and the refusal from a background operation was not reproduced.
- **The no-key hint and the opencode data-flow notice on the empty-session screen after a switch.** Not observed by the crew. The banner stayed and the status bar changed, but both endpoints had keys and no opencode key was set.
- **`--model` with the `endpoint/model` form.** Not observed by the crew. The crew used endpoint names. The `endpoint/model` form is checked by the flag parser's automated test only.
- **Removal of a session that holds only a model switch, on quit.** Not reproduced by the crew. In the crew's runs, a switch in a new session, and `--model` at start, each left no session file, because no message was sent. The rule rests on the automated tests.
- **Auto-resume on a plain start.** Not observed by the crew. The crew used `kirsch resume` and `kirsch --new`.
- **Widths other than 100 columns.** Not observed by the crew.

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

- [ ] m6-d12 step 1a: the user block reads `Say hello to Ada in one sentence.` after the `│` marker. Not observed on screen. Automated cover: `TestCustomCommandSubmitsExpansion`.
- [ ] m6-d12 step 1b: no message reads `/greet Ada`. Not observed on screen. Automated cover: `TestCustomCommandSubmitsExpansion`.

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

- [ ] m6-d12 step 2a: a `custom commands` heading sits below the two columns. Not observed on screen. Automated cover: `TestHelpListsCustomCommands`.
- [ ] m6-d12 step 2b: the `/review` row ends `(project)`. Not observed on screen. Automated cover: `TestHelpCustomRowKeepsSourceTag`.
- [ ] m6-d12 step 2c: the `/greet` row has no `(project)`. Not observed on screen. Automated cover: `TestHelpListsCustomCommands`.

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

- [ ] m6-d12 step 3a: the project notice reads `/review is already taken by global command file`. Not observed on screen. Automated cover: `TestPrecedence`.
- [ ] m6-d12 step 3b: the built-in notice reads `/help is already taken by built-in /help`. Not observed on screen. Automated cover: `TestBuiltinWinsOverCustomCommand`.
- [ ] m6-d12 step 3c: `/review Ada` shows `│ Global review of: Ada`, not the project body. Not observed on screen. Automated cover: `TestPrecedence`.
- [ ] m6-d12 step 3d: `/help` opens the help overlay, and no message is sent. Not observed on screen. Automated cover: `TestBuiltinWinsOverCustomCommand`.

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

- [ ] m6-d12 step 4a: before `/reload`, `/later` gives `unknown command /later`. Not observed on screen. Automated cover: `TestReloadCommand`.
- [ ] m6-d12 step 4b: after `/reload`, the notice reads `reloaded` with a count one higher. Not observed on screen. Automated cover: `TestReloadCommand`.
- [ ] m6-d12 step 4c: `/later` shows `│ Say one short sentence about the weather.`. Not observed on screen. Automated cover: `TestCustomCommandSubmitsExpansion`.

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

- [ ] m6-d12 step 5a: the notice names `cafe.md`, reads `has a character outside printable ASCII (U+00E9)`, and ends `put it in your global commands folder to use other characters`. Not observed on screen. Automated cover: `TestProjectDescriptionMustBeASCII`.
- [ ] m6-d12 step 5b: `/cafe` gives `unknown command /cafe`, and no message is sent. Not observed on screen. Automated cover: `TestUnknownCommandHintUnchangedWithCustoms`.

**Step 6 — a CRLF project file.** In the second tab, run:

```bash
printf '%s\r\n' '---' 'description: Say hi to the team' '---' 'Say hi to the team.' > "$HOME/kirsch-m6-test/repo/.kirsch/commands/hi.md"
```

In Kirsch, type `/reload` and press Enter. A notice reads
`project command file "…/hi.md" skipped: line N has a carriage return (U+000D), which Windows (CRLF) line endings put at the end of every line; save the file with Unix (LF) line endings`.

- [ ] m6-d12 step 6a: the notice names `hi.md` and reads `has a carriage return (U+000D)`. Not observed on screen. Automated cover: `TestProjectCarriageReturnAdvice`.
- [ ] m6-d12 step 6b: the notice ends with `save the file with Unix (LF) line endings`, and does not tell you to move the file. Not observed on screen. Automated cover: `TestProjectCarriageReturnAdvice`.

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

- [ ] m6-d12 step 7a: the `go build` row has five spaces between the marker and `go`. Not observed on screen. Automated cover: `TestExpand`, `TestExpandTabsMatchTranscript`.
- [ ] m6-d12 step 7b: the `go test` row has nine spaces between the marker and `go`. Not observed on screen. Automated cover: `TestExpandTabsMatchTranscript`.

**Step 8 — gutter markers on a long wrapped message.** In the composer, type the line below
and press Enter. It has a run of 120 `x` characters with no space, so the wrap has to cut
inside it:

```
Summarise this in one sentence for a reviewer who has not read the code: the gutter marks each row of my message so the rows can be read back, and a long word such as xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx is cut at the edge
```

The user block starts with `│ Summarise`. The row after the soft wrap starts with `┆ `.
The run of `x` characters is cut at the right edge, and its next row starts with `┼ x`.

- [ ] m6-d12 step 8a: the first row reads `│ Summarise`. Not observed on screen. Automated cover: `TestUserBlockRowKinds`.
- [ ] m6-d12 step 8b: a row after a soft wrap starts with `┆ `. Not observed on screen. Automated cover: `TestUserBlockDrawingIsInjective`.
- [ ] m6-d12 step 8c: the `x` run continues on a row that starts with `┼ x`. Not observed on screen. Automated cover: `TestUserBlockDrawingIsInjective`.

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

Covers: m6-d10 (compaction on `compact`), m6-d11 (per-project policy, command splitting),
m6-d13 (agent profiles).

### m6-d10 — compaction on the compact role

**Technical checks (crew)**

Run these from the top folder of Kirsch. Each command names its expected result.
The outputs were captured on 2026-11-26 with Go 1.26.11 (the toolchain in `go.mod`),
on the working tree that holds the m6-d10 changes, before the m6-d10 commit. Before the
operator steps, `bin/kirsch` was rebuilt with `npm run build`, and `bin/kirsch --version`
printed `kirsch 0.2.0-dev`.

1. `go test -count=1 -run 'Compact|Compaction|OriginalTask|DataFlow|Onboarding|StatusInfo' ./internal/app/ ./internal/session/ ./internal/tui/`
   Expected: a line starting `ok` for each package named, no line starting `FAIL`, no line reading `[no tests to run]`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/internal/app	10.037s
   ok  	github.com/djm56/kirsch/internal/session	1.655s
   ok  	github.com/djm56/kirsch/internal/tui	0.925s
   ```

   The same command with `-v` added printed 232 `--- PASS` lines, and no `--- FAIL` or `--- SKIP` line, so the pass is not an empty run.

2. `go test -count=1 ./internal/arch/`
   Expected: a line starting `ok`, no line starting `FAIL`, then the prompt returns.

   ```
   ok  	github.com/djm56/kirsch/internal/arch	1.437s
   ```

**Fake endpoints**

The steps use `scripts/m6-fake-endpoint.py`, with one copy on port 8789 and one on port 8790, each in its own Terminal tab, from the kirsch folder. Port 8789 is the main endpoint, `fake`. Port 8790 is the compact endpoint, `fake2`. Start them before the steps, so the copies answer the requests the steps send.

```bash
python3 scripts/m6-fake-endpoint.py --port 8789 --sequence 200 --text "Fake one reply: the main endpoint answered."
python3 scripts/m6-fake-endpoint.py --port 8790 --sequence 200 --text "Fake two reply: the switched endpoint answered."
```

Each copy prints a line for each request it answers, in the form `request N: status 200, Retry-After not sent`. The model names, `fake-model` and `fake2-model`, are not in Kirsch's built-in catalog, so the status bar shows `$?`.

**Your steps (operator)**

**Execution context for this section.** Each step runs in the Kirsch tab, in a Terminal in which you have sourced `scripts/m6-test-env.sh` (without a pipe) and then run the setup block below. Sourcing the setup script rewrites `config.toml`, so run the setup block once, after sourcing. Step 1 sends no request. Steps 2 and 3 send six messages each to the fake on port 8789, and each `/compact` sends its summary request to the copy named in that step. Both copies must be running before step 2.

Before the setup block, in the Kirsch tab, run:

```bash
source scripts/m6-test-env.sh
unset ANTHROPIC_API_KEY KIRSCH_ANTHROPIC_API_KEY
cat > ~/kirsch-m6-test/config/kirsch/config.toml <<'EOF'
[session]
storage_dir = "~/kirsch-m6-test/data"

[provider.fake]
base_url = "http://127.0.0.1:8789/v1"
auth = "x-api-key"
api_key_env = "FAKE_ENDPOINT_KEY"
model = "fake-model"

[provider.fake2]
base_url = "http://127.0.0.1:8790/v1"
auth = "x-api-key"
api_key_env = "FAKE2_ENDPOINT_KEY"
model = "fake2-model"

[models]
main = "fake"
compact = "fake2"
EOF
export FAKE_ENDPOINT_KEY=key-m6d10-check
export FAKE2_ENDPOINT_KEY=key-m6d10-check-2
cd ~/kirsch-m6-test/repo
```

The key variables need only a non-empty value; the fakes do not check them.

**Before each launch of Kirsch**, run this in the Kirsch tab:

```bash
echo "$XDG_CONFIG_HOME"
echo "$XDG_STATE_HOME"
echo "$(cd ~/kirsch-m6-test/data && pwd -P)"
grep -n storage_dir ~/kirsch-m6-test/config/kirsch/config.toml
```

The first line must end in `kirsch-m6-test/config`, the second in `kirsch-m6-test/state`, the third in `kirsch-m6-test/data`, and the grep must print `storage_dir = "~/kirsch-m6-test/data"`. If any of the first three does not point into `~/kirsch-m6-test`, stop, and do not start Kirsch.

**Step 1 — /status names the compact endpoint.** Run `"$KIRSCH_BIN" --new`. Wait until the status bar reads `fake/fake-model · idle`. Type `/status` and press Enter. The crew's screen read, with the session id left out and the line breaks of the notice kept:

```
 · model fake-model · endpoint fake · base_url 127.0.0.1 · key source FAKE_ENDPOINT_KEY · context
 none · branch master · dirty 1 · session … · tokens in 0
 out 0 cache 0 · budget none · compact fake2/fake2-model · compaction — · grants none
```

- [ ] m6-d10 step 1: the notice contains `compact fake2/fake2-model`, between `budget none` and `compaction —`. Crew-observed.

**Step 2 — compaction sends the summary to the compact endpoint.** Type six messages, one at a time, each followed by Enter. Wait for each reply and for the status bar to read `fake/fake-model · idle` before you type the next. Each reply reads `Fake one reply: the main endpoint answered.`

Compaction needs at least six turns. Five turns are not enough: with five messages, `/compact` shows `nothing to compact yet` and sends nothing. The crew saw this with five messages in a control run. Then type `/compact` and press Enter. The crew's screen read ends:

```
 · compaction complete

 fake/fake-model · idle · in 35 out 63 cache 0/0 · $?
```

- [ ] m6-d10 step 2a: the notice reads `compaction complete`. Crew-observed.
- [ ] m6-d10 step 2b: the fake2 tab (port 8790) prints `request 1: status 200, Retry-After not sent`, and the fake tab (port 8789) prints no new line when you press `/compact`. Its six lines came from the six messages, one for each reply. Crew-observed.

Type `/quit`, then Enter. In the Kirsch tab, run this to count the summary label in the session the steps used:

```bash
grep -c 'Original task (verbatim):' "$(ls -t ~/kirsch-m6-test/data/sessions/*/*.jsonl | head -1)"
```

The crew's run printed `1`.

- [ ] m6-d10 step 2c: the count is `1`. Crew-observed. Your count is the same in kind; the session file name is yours.

**Step 3 — the compact endpoint's key is not set.** Type `/quit`, then Enter if Kirsch is still open. In the Kirsch tab, run `unset FAKE2_ENDPOINT_KEY`. Then run the "Before each launch" checks above. Run `"$KIRSCH_BIN" --new` and wait for `fake/fake-model · idle`. Type `/status` and press Enter. The crew's screen read contains:

```
 budget none · compact fake2 not usable; main used · compaction — · grants none
```

- [ ] m6-d10 step 3a: the notice reads `compact fake2 not usable; main used`. Crew-observed.

Type six messages, as in step 2, and wait for the reply and `idle` each time. Then type `/compact` and press Enter. The crew's screen read contains, in this order:

```
 · compact endpoint fake2 is not usable (no API key); compacting on fake
 · compaction complete
```

- [ ] m6-d10 step 3b: the notice reads `compact endpoint fake2 is not usable (no API key); compacting on fake`, and `compaction complete` follows it. Crew-observed.
- [ ] m6-d10 step 3c: the fake tab (port 8789) prints one new line for the summary, numbered after the six replies. The fake2 tab (port 8790) prints no new line. Crew-observed.

When you finish, stop the two fake copies with Ctrl-C, and type `/quit` if Kirsch is still open.

**Not observed by the crew**

- **A real Terminal window.** Not observed by the crew. The crew ran Kirsch through a pseudo-terminal with the size set to 100 columns and 30 rows, answered the terminal's colour and cursor queries once each, and read the screen from its output.
- **The content of the summary.** Not observed by the crew. The fakes return fixed text, so the crew saw only that a summary was made and that its label was recorded.
- **The cost of a compaction.** Not observed by the crew. Both fake models are unpriced, so the status bar shows `$?` throughout.
- **`compaction does not fit <compact endpoint>; compacting on <main>`.** Not observed by the crew. It needs a long conversation and a compact model with a smaller window.
- **A reason other than `no API key` in the not-usable notice.** Not observed by the crew. A provider build error and `unknown endpoint` were not produced.
- **A summary call that fails on a separate compact endpoint.** Not observed by the crew. The no-fallback rule rests on the automated tests.
- **A second compaction in one session, and a resumed session.** Not observed by the crew. Each session in the steps had one compaction.
- **Compact left unset, following a `/model` or `--model` choice.** Not observed by the crew.
- **A first message longer than 8000 characters.** Not observed by the crew. The fixed line `too long to repeat here; it is the first message of this conversation, unchanged` did not appear.
- **The opencode data-flow notice with `compact` set to opencode.** Not observed by the crew.
- **Widths other than 100 columns.** Not observed by the crew.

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

- [ ] m6-d11 step 1a: the start notice reads `project policy not trusted: run kirsch trust to use 1 allow entries from .kirsch/config.toml`. Crew-observed.
- [ ] m6-d11 step 1b: `/status` shows `project policy not trusted` between `budget none` and `compact`. Crew-observed.

Type `/quit`, then Enter.

**Step 2 — `kirsch trust` records the entry, and the next start applies it.** In the Kirsch tab, run `cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" trust`. The crew's transcript reads, with the path shortened to `…`:

```
project config: …/kirsch-m6-test/repo/.kirsch/config.toml
  echo *
trust these entries? [y/N] y
trusted 1 allow entries from …/kirsch-m6-test/repo/.kirsch/config.toml
```

Type `y` and press Enter where the prompt waits. Then run `ls -l ~/kirsch-m6-test/data/trust.json`. The crew's listing begins `-rw-------`, so only your account can read the file.

- [ ] m6-d11 step 2a: the prompt lists `echo *` and reads `trust these entries? [y/N]`. Crew-observed.
- [ ] m6-d11 step 2b: after `y`, the line reads `trusted 1 allow entries from …`. Crew-observed.
- [ ] m6-d11 step 2c: `trust.json` sits in `~/kirsch-m6-test/data`, and its mode is `-rw-------`. Crew-observed.

Run `"$KIRSCH_BIN" --new` again, after the checks above. Wait for `fake/fake-model · idle`. The crew's screen read showed no `project policy` line at start, and this status card line:

```
 out 0 cache 0 · budget none · project policy trusted (1 entry) · compact fake/fake-model ·
```

- [ ] m6-d11 step 2d: the start shows no `project policy` notice. Crew-observed.
- [ ] m6-d11 step 2e: `/status` shows `project policy trusted (1 entry)` between `budget none` and `compact`. Crew-observed.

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

- [ ] m6-d11 step 3a: the byte count goes from `28` to `29`. Crew-observed.
- [ ] m6-d11 step 3b: the start notice is back, and reads `project policy not trusted`. Crew-observed.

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

- [ ] m6-d11 step 4a: the line starts `kirsch: the trust record would be inside the workspace` and the exit code is `1`. Crew-observed.
- [ ] m6-d11 step 4b: `trust` asks no question, and `~/kirsch-m6-test/repo/state-inside` is not created. Crew-observed.

Restore the test config with the block from the start of this section, so later steps start clean.

**Not observed by the crew**

- **A compound command that asks.** Not observed by the crew. The fake endpoint answers with `read_file` calls only, so it cannot request `run_command`, and no command was run through the approval card.
- **`kirsch trust --yes`.** Not observed by the crew. The crew ran the prompt form only.
- **`/status` with a project file that has no allow entries.** Not observed by the crew. Every start in these steps had one entry.
- **The start notices for an unreadable trust record, a trust record that is unavailable, and an inside-workspace data folder at start.** Not observed by the crew. Step 4 showed the refusal from `kirsch trust` only. A start with an inside-workspace data folder would create session files in the practice repository, so the crew did not run one.
- **Refused allow entries, as the operator sees them.** Not observed in a pty step. The crew saw the refusal line `warning: …: policy.allow entry "sh -c *" refused: a shell or runner cannot be allowlisted` on standard error from `kirsch trust`, in a run outside the pty.
- **A real Terminal window.** Not observed by the crew. The crew ran Kirsch through a pseudo-terminal with the size set to 100 columns and 30 rows, answered the terminal's cursor and device queries, and read the screen from its output.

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

- [ ] m6-d13 step 1a: the status bar shows `agent review` after the model. Not observed. Fake: not needed, status only.
- [ ] m6-d13 step 1b: `/status` shows `agent review` between `endpoint` and `base_url`. Not observed.

**Step 2 — a removed tool is refused, and the model is told why.**

Part A, the file-change refusal, is **fake: no.** Start with `"$KIRSCH_BIN" --agent review`, and ask for a file change. The fake cannot request `apply_patch`, so no refusal can be seen here. *Expected (from the code):* the tool error for `apply_patch` reads `apply_patch is not available in agent review (read-only)`, and no patch is applied. Not observed.

Part B is **fake: yes, with `--repeat-tool`.** In the second tab, stop the fake with Ctrl-C, then run:

```bash
python3 scripts/m6-fake-endpoint.py --port 8789 --sequence 200 --repeat-tool
```

In the Kirsch tab, run `"$KIRSCH_BIN" --agent refuse-read`, type `Read the README.`, and press Enter. The fake asks for `read_file`, which `refuse-read` does not offer. *Expected (from the code):* the tool result for `read_file` reads `read_file is not available in agent refuse-read (not in its tools list)`. Each repeat is refused the same way, so press Esc to stop the turn once you have seen the refusal.

- [ ] m6-d13 step 2a: a file change under `review` gets `apply_patch is not available in agent review (read-only)`. Not observed. Fake: no.
- [ ] m6-d13 step 2b: under `refuse-read`, the `read_file` call gets the refusal text with `(not in its tools list)`. Not observed. Fake: yes, with `--repeat-tool`.

Type `/quit`, then press Enter, and restore the plain fake: in the second tab, stop it with Ctrl-C and start it again with the command from the top of this section.

**Step 3 — the `/agent` picker: switch to a profile, and back to none.** Run `"$KIRSCH_BIN" --new`. Type `/agent` and press Enter.

*Expected (from the code, not yet run):* the first row of the picker is `none`, with `no profile` beside it. The other rows are the profiles you have, each with its source and its description. Among them: `careful-check` with source `project`, and `refuse-read` with source `project`. Use Down to select `careful-check`, and press Enter. The status bar then shows `agent careful-check`. Type `/agent` again, select `none` with Up, and press Enter. The status bar shows no agent.

- [ ] m6-d13 step 3a: the picker's first row is `none`. Not observed. Fake: not needed.
- [ ] m6-d13 step 3b: after choosing `careful-check`, the status bar shows `agent careful-check`. Not observed.
- [ ] m6-d13 step 3c: after choosing `none`, the status bar shows no `agent` part. Not observed.

Type `/quit`, then press Enter.

**Step 4 — a `policy: careful` project profile makes every command ask.** Run `"$KIRSCH_BIN" --agent careful-check`. Type `/status` and press Enter.

*Expected (from the code, not yet run):* the status bar shows `agent careful-check`, and `/status` shows `agent careful-check`.

Then ask the model to run `go test ./...`. **Fake: no.** The fake cannot request `run_command`, so no card can be seen here. *Expected (from the code):* a card asks for approval before the command runs, although `go test` normally runs without one, and no session approval is offered. Not observed.

- [ ] m6-d13 step 4a: the status bar and `/status` show `agent careful-check`. Not observed.
- [ ] m6-d13 step 4b: `go test ./...` asks for a card. Not observed. Fake: no.

Type `/quit`, then press Enter.

**Step 5 — a project profile with `é` is refused, and the same file in the global folder is accepted.** Run `"$KIRSCH_BIN" --new`.

*Expected (from the code, not yet run):* at start, the transcript shows a notice that names the file by its full path, and reads, after the path, `skipped: line 2 (key "description") has a character outside printable ASCII (U+00E9); project agent profiles must be ASCII; put it in your global agents folder to use other characters`.

Type `/quit`, then press Enter. Move the file to the global folder, in the Kirsch tab:

```bash
mv ~/kirsch-m6-test/repo/.kirsch/agents/accent.md ~/kirsch-m6-test/config/kirsch/agents/accent.md
```

Run `"$KIRSCH_BIN" --new` again, type `/agent`, and press Enter. *Expected (from the code):* `accent` is listed with source `global`, and the start shows no skip notice for it.

- [ ] m6-d13 step 5a: the start notice names the file, U+00E9, and the advice `project agent profiles must be ASCII; put it in your global agents folder to use other characters`. Not observed.
- [ ] m6-d13 step 5b: after the move, `/agent` lists `accent` with source `global`. Not observed.

Type `/quit`, then press Enter.

**Step 6 — `--agent nosuch` stops start-up.** In the Kirsch tab, run:

```bash
"$KIRSCH_BIN" --agent nosuch; echo "exit $?"
```

*Expected (from the code):* one line that names `--agent` and the unknown name, lists `none` first and then the profiles you have, and then `exit 1`. No screen opens. The crew saw this on a scratch copy (technical check 4), not in this test folder.

- [ ] m6-d13 step 6a: the line starts `kirsch: --agent: unknown agent "nosuch"`, lists `none` first, and is followed by `exit 1`, with no screen. Not observed in this folder. Crew-observed on a scratch copy.

**Step 7 — resume restores the profile.** Run `"$KIRSCH_BIN" --agent review`. Type `Hello`, and press Enter. The fake replies with `Fake one reply: the main endpoint answered.` Type `/quit`, and press Enter. Then run `"$KIRSCH_BIN" resume`. **Fake: not needed**, plain text is enough.

*Expected (from the code, not yet run):* after resume, the status bar shows `agent review`, with no notice about the profile.

- [ ] m6-d13 step 7a: after `kirsch resume`, the status bar shows `agent review`, and no fallback notice appears. Not observed.

Type `/quit`, then press Enter.

**Step 8 — resume falls back to none when the profile's file is gone.** Run `"$KIRSCH_BIN" --agent refuse-read`. Type `Hello`, and press Enter. Type `/quit`, and press Enter. In the Kirsch tab, delete the profile's file, which is inside the test folder only:

```bash
rm ~/kirsch-m6-test/repo/.kirsch/agents/refuse-read.md
```

Run `"$KIRSCH_BIN" resume`.

*Expected (from the code, not yet run):* the transcript shows `this session last used agent "refuse-read", which is unavailable (no such agent); using none`, and the status bar shows no agent.

- [ ] m6-d13 step 8a: the notice reads `this session last used agent "refuse-read", which is unavailable (no such agent); using none`, and the status bar shows no agent. Not observed.

Type `/quit`, then press Enter. Stop the fake endpoint with Ctrl-C when the steps are done.

**Not observed by the crew**

- **Every step that starts Kirsch in a terminal (steps 1 to 5, 7 and 8).** Not observed. The crew ran no pseudo-terminal session for m6-d13. Every line marked *expected* in those steps is taken from the code.
- **Step 2, part A, and step 4, the approval card for `go test`.** Not observed, and they cannot run on the fake endpoint, which cannot request `apply_patch` or `run_command`. The refusal text is checked by the tests `TestRefusalOfWithheldTool` and `TestCallsSkippedAfterARefusalSayWhy` in `internal/app`, which passed in technical check 1.
- **Step 6.** Crew-observed on a scratch copy only, with the output in technical check 4.
- **The model's reply to a refusal.** Not observed. The fake answers with fixed text, so no reply to a refused call was seen.

---

## Acceptance

Covers: m6-d14 (docs and ADR), m6-d15 (acceptance and tag).

*Test steps to be added when m6-d14 and m6-d15 are prepared.*
