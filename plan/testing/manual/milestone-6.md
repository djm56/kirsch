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

Every step below runs with `XDG_CONFIG_HOME` pointed at a fresh test folder,
`~/kirsch-m6-test/config`, so your real `~/.config` is never read or written.
The setup also points session data at `~/kirsch-m6-test/data`. To undo this,
run `unset XDG_CONFIG_HOME`. Delete the `~/kirsch-m6-test` folder when you are
finished with it.

**m6-d1 setup (run once).** In a Terminal:

```bash
mkdir -p ~/kirsch-m6-test/config/kirsch ~/kirsch-m6-test/data ~/kirsch-m6-test/repo
cd ~/kirsch-m6-test/repo && git init
printf 'A test folder for Kirsch.\n' > README.md
printf '[session]\nstorage_dir = "~/kirsch-m6-test/data"\n' > ~/kirsch-m6-test/config/kirsch/config.toml
export XDG_CONFIG_HOME=~/kirsch-m6-test/config
```

Build Kirsch from its top folder with `npm run build`. It writes `bin/kirsch`.
The commands below use `~/path/to/kirsch/bin/kirsch`. Replace that with the
folder where you cloned Kirsch.

**m6-d1 step 1 — Doctor with no models.toml.** Run:

```bash
rm -f ~/kirsch-m6-test/config/kirsch/models.toml
cd ~/kirsch-m6-test/repo && ~/path/to/kirsch/bin/kirsch doctor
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
cd ~/kirsch-m6-test/repo && ~/path/to/kirsch/bin/kirsch doctor
```

You should see this line:

```
ok  model: endpoint opencode, model minimax-m3: context window 256000 tokens
```

- [ ] m6-d1 step 2: the window reads 256000, not 128000.

**m6-d1 step 3 — A typo key.** Write the same file as step 2, but with
`context_windw` in place of `context_window`. Then start Kirsch:

```bash
cd ~/kirsch-m6-test/repo && ~/path/to/kirsch/bin/kirsch
```

You should see one line that starts `kirsch: `, ends with
`/kirsch-m6-test/config/kirsch/models.toml: unknown key(s): model.context_windw`,
and returns you to the shell. The Kirsch screen does not open.

- [ ] m6-d1 step 3a: the start line starts `kirsch: ` and ends with the suffix above.

Then run doctor:

```bash
cd ~/kirsch-m6-test/repo && ~/path/to/kirsch/bin/kirsch doctor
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
cd ~/kirsch-m6-test/repo && ~/path/to/kirsch/bin/kirsch doctor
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
cd ~/kirsch-m6-test/repo && ~/path/to/kirsch/bin/kirsch doctor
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
cd ~/kirsch-m6-test/repo && ~/path/to/kirsch/bin/kirsch --new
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
`~/kirsch-m6-test/data`, and the repository is `~/kirsch-m6-test/repo`. Step 5 adds
`XDG_STATE_HOME` so the debug log stays in the test folder too. Each step rewrites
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
cd ~/kirsch-m6-test/repo && ~/path/to/kirsch/bin/kirsch doctor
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
cd ~/kirsch-m6-test/repo && ~/path/to/kirsch/bin/kirsch doctor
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
cd ~/kirsch-m6-test/repo && ~/path/to/kirsch/bin/kirsch; echo "exit $?"
cd ~/kirsch-m6-test/repo && ~/path/to/kirsch/bin/kirsch doctor; echo "exit $?"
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
cd ~/kirsch-m6-test/repo && ~/path/to/kirsch/bin/kirsch; echo "exit $?"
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
cd ~/kirsch-m6-test/repo && ~/path/to/kirsch/bin/kirsch doctor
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
export XDG_STATE_HOME=~/kirsch-m6-test/state
cd ~/kirsch-m6-test/repo && KIRSCH_DEBUG=1 ~/path/to/kirsch/bin/kirsch
grep 'models.main' ~/kirsch-m6-test/state/kirsch/debug.log
```

The `grep` prints one line that contains `"msg":"config"` and ends with
`key \"models.main\" ignored (a project config may set only [context].project_files)"}`.
The `export` line is for this step only. Run `unset XDG_STATE_HOME` afterwards.
The debug log is off in normal runs, so the warning is not shown on screen
during a start without `KIRSCH_DEBUG=1`.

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
cd ~/kirsch-m6-test/repo && ~/path/to/kirsch/bin/kirsch --new
```

Type `say hello in one sentence`, press `Enter`, and wait until the composer is idle.

You should see the status bar name `claude-sonnet-5-5`, the model of the
`anthropic` endpoint, and not `minimax-m3`.

- [ ] m6-d2 step 6 (optional, unobserved): the status bar names `claude-sonnet-5-5`.

*m6-d3 steps to be added when they land.*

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
