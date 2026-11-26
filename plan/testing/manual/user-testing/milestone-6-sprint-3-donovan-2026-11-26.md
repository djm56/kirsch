# Milestone 6, Sprint 3 — your test

Date: 2026-11-26

This test covers m6-d6 (truncation guard), m6-d7 (doom-loop approval card) and m6-d8 (budget cap).

Copied byte for byte from `plan/testing/manual/milestone-6.md`, sections *m6-d6 — Truncation guard* and *m6-d7 — Doom-loop approval card*, under *Reliability*, and *m6-d8 — Budget cap*, under *Budget*. Only you tick. Every box below is unticked.

## What you need before you start

Each item was checked against the three sections.

- **Go toolchain.** Not needed to run the steps. The steps run `bin/kirsch`. The setup warns if it is missing, and then `npm run build` from the Kirsch folder rebuilds it with `go build`. The `go test` lines in *Technical checks (crew)* are the crew's checks and are not operator steps.
- **python3.** Needed. All three sections start `scripts/m6-fake-endpoint.py` with `python3`.
- **expect.** Not needed. Nothing in these three sections asks for it. Your hand run is the check that counts.
- **`scripts/m6-test-env.sh`.** Needed. Source it in the Terminal you use for Kirsch, before step 1 of each section: `source scripts/m6-test-env.sh`. It sets up `~/kirsch-m6-test` and `KIRSCH_BIN`. Each section's *Execution context* repeats this.
- **One fake copy on port 8789.** Needed. m6-d6 runs it with `--tool-cut-off`, m6-d7 with `--repeat-tool`, and m6-d8 with `--sequence 200 --text "..."`. Port 8789 must be free. No copy on port 8790 is used in this sprint. If a copy from Sprint 2 is still running, stop it with Ctrl-C first.
- **`models.toml`, m6-d8 only.** The m6-d8 section writes `~/kirsch-m6-test/config/kirsch/models.toml` after it sources the setup, with a test row for `fake-model`. The rates in that row are test figures, not prices. Step 4 rewrites the row to flat pricing. m6-d6 and m6-d7 write no `models.toml`.
- **No provider key.** All three sections use the local fake on `127.0.0.1`, so no OpenCode or Anthropic key is needed and no tokens are spent. Each section exports a dummy `FAKE_ENDPOINT_KEY`; any non-empty value does.

## How to use it

1. Work through the sections in order: m6-d6, then m6-d7, then m6-d8.
2. Follow each step's commands in the order written. The m6-d6 steps share one Kirsch session: step 2 resumes the session that step 1 made. The m6-d7 steps 1 to 5 also share one Kirsch session. Do not restart Kirsch between them unless the step says so. Each m6-d8 step starts Kirsch again and ends with `/quit`.
3. Tick a box only when what you saw matches the step's text.
4. The m6-d7 section records a known wording mismatch between the approval card's action words and its footer line. Write down what you see in *Notes*.
5. Items under *Not observed by the crew* were not run by the crew. If you try them, write down what you see. The m6-d6 and m6-d7 screens were captured at 80 columns, and the m6-d8 screens at 100 columns and 30 rows. Match those sizes where you can, and note the size you used.

## Safety check before any step that runs Kirsch

Before you run `"$KIRSCH_BIN"` in any step, run `echo $XDG_CONFIG_HOME`. It must print the test folder's config path, which ends in `kirsch-m6-test/config`. If it prints anything else, or nothing, source `scripts/m6-test-env.sh` first, so your real config and data are not used. Sourcing again rewrites `config.toml`, so write the section's config again after you source it.

## Where results go

- Tick the boxes in this file, as you go.
- Write anything the test turns up in the *Notes* section at the bottom.
- Do not tick `plan/testing/manual/milestone-6.md`. It is the living checklist and holds no ticks.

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

## Notes

For the operator. Write anything the test turns up here.
