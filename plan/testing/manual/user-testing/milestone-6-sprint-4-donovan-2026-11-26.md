# Milestone 6, Sprint 4 — your test

Date: 2026-11-26

This test covers m6-d9 (`/model` picker and `--model`) and m6-d10 (compaction on the compact role).

Copied byte for byte from `plan/testing/manual/milestone-6.md`, sections *m6-d9 — /model picker and --model*, under *TUI model controls*, and *m6-d10 — compaction on the compact role*, under *Sessions and routing*. Only you tick. Every box below is unticked.

## What you need before you start

Each item was checked against the two sections.

- **Go toolchain.** Not needed to run the steps. The steps run `bin/kirsch`. The `go test` lines in *Technical checks (crew)* are the crew's checks and are not operator steps.
- **python3.** Needed. Both sections start `scripts/m6-fake-endpoint.py` with `python3`.
- **expect.** Not needed. Nothing in these two sections asks for it. Your hand run is the check that counts.
- **`scripts/m6-test-env.sh`.** Needed. Source it in the Terminal you use for Kirsch, before the setup block of each section: `source scripts/m6-test-env.sh`. It sets up `~/kirsch-m6-test` and `KIRSCH_BIN`. Sourcing it also deletes `config/kirsch/models.toml` if that file is there. Each section's setup block then unsets `ANTHROPIC_API_KEY` and `KIRSCH_ANTHROPIC_API_KEY`.
- **`bin/kirsch` built.** Needed. The script warns if it is missing; `npm run build` from the Kirsch folder rebuilds it. The m6-d10 section's capture printed `kirsch 0.2.0-dev` for `"$KIRSCH_BIN" --version`; run that command and check the same line.
- **Two fake copies, on ports 8789 and 8790.** Needed. Both sections use the same two commands: `--port 8789 --sequence 200 --text "Fake one reply: the main endpoint answered."` and `--port 8790 --sequence 200 --text "Fake two reply: the switched endpoint answered."`. Both ports must be free. Sprint 3 used only 8789; if a Sprint 3 copy is still running, stop it with Ctrl-C first. m6-d9 step 2 and m6-d10 step 2 need the 8790 copy running.
- **Config the setup blocks write.** Each section's setup block writes `~/kirsch-m6-test/config/kirsch/config.toml` with `[provider.fake]` on port 8789, `[provider.fake2]` on port 8790, and `[models] main = "fake"`. m6-d10 adds `compact = "fake2"`. Neither section writes `models.toml`.
- **Dummy keys.** Two variables, set by each setup block to a non-empty value: `FAKE_ENDPOINT_KEY` and `FAKE2_ENDPOINT_KEY`. m6-d9 uses `key-m6d9-check` and `key-m6d9-check-2`; m6-d10 uses `key-m6d10-check` and `key-m6d10-check-2`. The fakes do not check them. m6-d9 step 7 and m6-d10 step 3 unset `FAKE2_ENDPOINT_KEY` on purpose.
- **No provider key.** Both sections use the local fakes on `127.0.0.1`, so no OpenCode or Anthropic key is needed and no tokens are spent. The setup blocks unset the Anthropic variables, so the picker lists only the test endpoints.

## How to use it

1. Work through the sections in order: m6-d9, then m6-d10.
2. Follow each step's commands in the order written. Run the *Before each launch* checks in a section before each launch of Kirsch in that section. Steps 4, 5, 5b and 7 of m6-d9 use `resume`, which picks up the session the earlier steps made, so do not run `--new` between them. Do not source the setup script again between steps.
3. The m6-d10 steps need six prompts before `/compact`. Steps 2 and 3 each type six messages, one at a time, and wait for each reply and for `fake/fake-model · idle` before the next. Five prompts are not enough: `/compact` then shows `nothing to compact yet` and sends nothing.
4. Tick a box only when what you saw matches the step's text.
5. The steps were run at 100 columns and 30 rows. Match that size where you can, and note the size you used.
6. Items under *Not observed by the crew* were not run by the crew. If you try them, write down what you see in *Notes*.
7. When you finish, stop the fake copies with Ctrl-C, as each section says.

## Safety check before any step that runs Kirsch

Before you run `"$KIRSCH_BIN"` in any step, run `echo $XDG_CONFIG_HOME`. It must print the test folder's config path, which ends in `kirsch-m6-test/config`. If it prints anything else, or nothing, source `scripts/m6-test-env.sh` first, so your real config and data are not used. Sourcing again rewrites `config.toml`, so write the section's config again after you source it.

Also run `echo $HOME`. The setup script does not set HOME. It only reads it, to place the test folder: `  d="${HOME%/}/kirsch-m6-test"` (`scripts/m6-test-env.sh`, line 210). Kirsch's default data folder is `~/.local/share/kirsch`, under the same HOME (`internal/config/config.go`, line 164). So the test relies on the config's `storage_dir = "~/kirsch-m6-test/data"` line, not on HOME, to keep sessions out of your real data folder. Confirm that `echo $HOME` prints your home folder, and that `ls -d "$HOME/kirsch-m6-test"` lists the test folder, before you run `"$KIRSCH_BIN"`. The *Before each launch* grep confirms the `storage_dir` line.

## Where results go

- Tick the boxes in this file, as you go.
- Write anything the test turns up in the *Notes* section at the bottom.
- Do not tick `plan/testing/manual/milestone-6.md`. It is the living checklist and holds no ticks.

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

*Test steps to be added when m6-d12 lands.*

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

*Test steps to be added when m6-d11 and m6-d13 land.*

---

## Notes

For the operator. Write anything the test turns up here.
