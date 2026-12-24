# Milestone 7 — manual testing

Living checklist for Milestone 7: More than one wire (v0.3.0).

This file follows ADR 0009. It holds no ticks. Before a run, the crew copies the sections
chosen for that run byte for byte, with every box unticked, into
`user-testing/milestone-7-YYYY-MM-DD.md` (the date is the day the copy is made); only the
operator ticks. Tick counts are built by `scripts/plan-status.sh`, never typed by hand.

Every test step names something that either appears on screen or doesn't. Each Expected
line was checked against the code that prints it when this file was written. A step that
could not be checked that way says so, in the words "(text not confirmed in code)", and
the operator's own reading of the screen decides it.

Deliverables covered: m7-d10 (each provider recipe run once) and m7-d11 (acceptance and
tag). See `../../milestones/milestone-7.md` for the full deliverables table and the five
acceptance boxes this file turns into steps, and `../../PROGRESS.md` for live status.

---

## Sections

| Section | Deliverables | What it holds |
|---------|--------------|---------------|
| Setup | m7-d10, m7-d11 | One-time test folders, a practice Go repository, how keys are entered |
| Recipes | m7-d10 | One run of each recipe in `doc/providers.md`: LM Studio, Ollama, OpenCode Go Chat |
| Acceptance boxes | m7-d11 | The five boxes of `milestone-7.md`, one subsection each |
| Cable-out session | m7-d11 | An offline session with the network physically disconnected (an assumption, stated there) |
| Live smoke on opencode | m7-d11 | `scripts/smoke-test.sh` against the default `opencode` endpoint on this release |
| Tag and publish | m7-d11 | Tagging `v0.3.0` and publishing `doc/wiki/`, after every step above passes |

Each step is labelled with its deliverable ID, so a partial copy is unambiguous.

---

## Setup

Covers: m7-d10, m7-d11.

**What you need.**

- LM Studio on this Mac, with its local server started and one chat model loaded that
  supports tool calls. Recipe, discovery and offline steps use it.
- Ollama with a model pulled, for the Ollama recipe only. If Ollama is not installed on
  this machine, write that in your copy's Notes and leave those two boxes unticked.
- An OpenCode key (OpenCode Go plan) for the gateway steps and the live smoke.
- An Anthropic key for the cache-waste steps.
- The `kirsch` repository, built with `npm run build`.

**Keys are never written to a file, and never pasted into a chat or into this document.**
Enter each key in the Terminal you are testing in, when a step says to. `read -rs`
reads it without showing it and without putting it in your shell history, and has the
same effect as `export OPENCODE_API_KEY=...`. It prints no prompt: the Terminal waits
with a blank line, so paste the key and press Enter (nothing is shown as you paste):

```bash
read -rs OPENCODE_API_KEY && export OPENCODE_API_KEY
read -rs ANTHROPIC_API_KEY && export ANTHROPIC_API_KEY
```

**Steps that spend tokens** are marked **(spends tokens)**. They are the OpenCode Go
steps, the Anthropic steps and the live smoke. The LM Studio, Ollama and offline steps
spend none.

**Test folders (run once).** In a Terminal, from the Kirsch folder. The script is the
Milestone 6 one and is reused unchanged: it makes `~/kirsch-m6-test` with a config
folder, a data folder and a practice repository, and points `XDG_CONFIG_HOME` and
`XDG_STATE_HOME` at it, so your real `~/.config` is never read or written. Sessions and
the quota ledger go to `~/kirsch-m6-test/data`. Every step that runs Kirsch uses
`"$KIRSCH_BIN"`, so run the setup in the same Terminal first.

```bash
cd <kirsch folder>
npm run build
source scripts/m6-test-env.sh
```

Expected: the last lines are `Ready.` and a summary naming the test folder, the test
project, the settings file, the sessions folder and `kirsch: <kirsch folder>/bin/kirsch`.

Then make a practice Go repository, used by the steps that read, patch and test code.
The block stops if `~/kirsch-m6-test/gorepo` already exists, because `cp -R` onto an
existing folder would nest a second copy inside it:

```bash
if [ -e ~/kirsch-m6-test/gorepo ]; then
  echo "STOP: ~/kirsch-m6-test/gorepo already exists; nothing was copied"
else
  cp -R testdata/repo-go-module ~/kirsch-m6-test/gorepo
  git -C ~/kirsch-m6-test/gorepo init -q
  git -C ~/kirsch-m6-test/gorepo add .
  git -C ~/kirsch-m6-test/gorepo commit -q -m "Initial commit"
fi
```

Expected: no `STOP` line on a first run. If `STOP` shows, the folder is left from an
earlier run: use it, after the checks at the start of m7-d11 step 4 have shown it at its
committed state (step 21 puts it back again), or, if you want a fresh copy, check the
path and delete that one folder yourself, then run the block again. This file never
deletes it for you.

**Sessions start fresh.** Started plainly, Kirsch resumes the last session for the folder
it runs in, and a resumed session brings its earlier token totals with it. So every step
that reads token figures or counts turns starts with `--new`, and `resume` is used only
where a step is about resuming.

**The quota ledger is shared.** Every model call is recorded in the ledger
(`quota.jsonl` in `~/kirsch-m6-test/data`) under its endpoint name, whether or not a quota
is set, and the ledger is not per folder. Any step that reads quota figures therefore works
from a before and an after figure.

**Config files.** Every step that needs a config writes the whole file again, with
`cat >`, so no step depends on what an earlier one left. Each file starts with the same
`[session]` table so that sessions stay in the test folder.

**When you have finished** (after the last section): type `unset OPENCODE_API_KEY
ANTHROPIC_API_KEY`, then `m6_done`. `m6_done` restores the two XDG variables and prints
the line that deletes the test folder; it deletes nothing itself, so paste that line
only when you have finished with the folder.

---

## Recipes

Covers: m7-d10 (each recipe in `doc/providers.md` run once by the operator). The three
recipes are in `doc/providers.md`, section "Local servers and gateways". The page says
none of them has been run end to end yet; these steps are that run.

### m7-d10 — LM Studio recipe

Start LM Studio's server and load a model first. Set `model` below to the id LM Studio
shows for it; the value here is the id used in the recipe.

**m7-d10 step 1 — The recipe loads.** Run:

```bash
cat > ~/kirsch-m6-test/config/kirsch/config.toml <<'EOF'
[session]
storage_dir = "~/kirsch-m6-test/data"

[provider.lmstudio]
api = "openai-chat"
base_url = "http://127.0.0.1:1234/v1"
auth = "none"
model = "qwen/qwen3.5-9b"
discover = true

[models]
main = "lmstudio"
EOF
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" models
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" doctor
```

Expected:

- `kirsch models` prints the header `ENDPOINT  MODEL  WINDOW  MAX OUTPUT  PRICING  ROLES`,
  then a row for `lmstudio` with your model id, PRICING reading `unknown (not in
  catalog)` and ROLES reading `main, compact, quick`. If LM Studio is serving other
  models, one row each follows it, with `flat (not in catalog)` and `(discovered)`.
- `kirsch doctor` prints a `model` line that names `endpoint lmstudio` and your model
  id. For an id that is not in Kirsch's table it starts `warn  model:` and reads
  `not in the table; conservative fallback, context window <N> tokens`. That warning is
  expected for a local model.

- [ ] m7-d10 step 1: the `lmstudio` row is in `kirsch models`, and the doctor `model` line names `endpoint lmstudio`.

**m7-d10 step 2 — The recipe answers a turn.** Run (`--new` starts a fresh session, so
the token figures below count this step only):

```bash
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" --new
```

Type `Say hello in one short sentence.` and press Enter. Then type `/status` and press
Enter. Then `/quit`.

Expected:

- A reply streams into the transcript.
- The `/status` notice contains `model <your model id>`, `endpoint lmstudio`,
  `base_url 127.0.0.1` and `key source none (auth = none)`, and a `tokens in <N> out
  <N> cache <N>` part with `in` and `out` above 0.
- No `cache waste` part appears: an `openai-chat` endpoint has no cache.

- [ ] m7-d10 step 2: a reply appeared, and `/status` shows `endpoint lmstudio`, `base_url 127.0.0.1` and `key source none (auth = none)`.

**m7-d10 step 3 — `/model` lists what the server serves.** Run Kirsch again as in step 2.
Type `/model` and press Enter.

Expected: a list titled `model` opens. It holds the row `lmstudio/<your model id>`
marked `(current)`. Within about 2 seconds, one row `lmstudio/<id> (discovered)` appears
for each other id LM Studio serves (an embedding model counts). Press Esc to close the
list, then `/quit`. If LM Studio serves only the one model you configured, no
`(discovered)` row appears and that is correct; say so in the Notes of your copy and
tick the box on the first two points.

- [ ] m7-d10 step 3: `/model` shows `lmstudio/<your model id>` marked `(current)`, and a `(discovered)` row for each other id LM Studio serves.

### m7-d10 — Ollama recipe

**Kirsch has not been checked against a live Ollama server.** The Ollama files in the
repository were built by hand from Ollama's documentation, and `doc/providers.md` says
what they lack: reasoning, usage in the final chunk, a finish reason and `data: [DONE]`.
This run is the first check. Anything odd you see, such as a reply cut off or token
counts that stay 0, is a finding: write it in the Notes of your copy.

Start Ollama and pull a model that supports tool calls. Set `model` to its name; the
value here is the one in the recipe.

**m7-d10 step 4 — The recipe loads.** Run:

```bash
cat > ~/kirsch-m6-test/config/kirsch/config.toml <<'EOF'
[session]
storage_dir = "~/kirsch-m6-test/data"

[provider.ollama]
api = "openai-chat"
base_url = "http://127.0.0.1:11434/v1"
auth = "none"
model = "qwen3:8b"

[models]
main = "ollama"
EOF
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" models
```

Expected: a row for `ollama` with your model name, PRICING reading `unknown (not in
catalog)` and ROLES reading `main, compact, quick`. No discovered rows: `discover` is
off in this recipe.

- [ ] m7-d10 step 4: the `ollama` row is in `kirsch models`.

**m7-d10 step 5 — The recipe answers a turn.** Run (`--new`, so the token counts are
this step's alone):

```bash
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" --new
```

Type `Say hello in one short sentence.` and press Enter. Then `/status`, then `/quit`.

Expected:

- A reply streams into the transcript, and the turn ends (the composer is ready again).
- The `/status` notice contains `endpoint ollama` and `base_url 127.0.0.1`.
- The `tokens in <N> out <N>` part: the documentation says Ollama may send no token
  counts on this endpoint, so a count of 0 is possible. Write down what you see
  (text not confirmed in code: whether Ollama sends usage is not confirmed).

- [ ] m7-d10 step 5: a reply appeared, the turn ended, and `/status` shows `endpoint ollama`. The token counts you saw are written in the Notes.

### m7-d10 — OpenCode Go Chat gateway recipe **(spends tokens)**

Enter the key in this Terminal first, as in Setup. It is the same variable the built-in
`opencode` endpoint reads, so one key serves both.

**m7-d10 step 6 — The recipe loads.** Run:

```bash
read -rs OPENCODE_API_KEY && export OPENCODE_API_KEY
cat > ~/kirsch-m6-test/config/kirsch/config.toml <<'EOF'
[session]
storage_dir = "~/kirsch-m6-test/data"

[provider.opencode-chat]
api = "openai-chat"
base_url = "https://opencode.ai/inference/go/v1"
auth = "bearer"
api_key_env = "OPENCODE_API_KEY"
model = "minimax-m3.1-flash"

[models]
main = "opencode-chat"
EOF
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" models
```

Expected: a row `opencode-chat  minimax-m3.1-flash  1000000  131072  per_token
(unverified)  main, compact, quick`. The row for `minimax-m3.1-flash` is in Kirsch's
table and marked unverified, so `(unverified)` is correct.

- [ ] m7-d10 step 6: the `opencode-chat` row reads `minimax-m3.1-flash`, `1000000`, `131072`, `per_token (unverified)`.

**m7-d10 step 7 — The recipe answers a turn.** Run (`--new`, so the token counts are
this step's alone):

```bash
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" --new
```

Type `Say hello in one short sentence.` and press Enter. Then `/status`, then `/quit`.

Expected:

- A reply streams into the transcript. If the model reasons first, a dimmed thinking
  block may come before the answer (text not confirmed in code: the recording shows
  reasoning in two of three streams, and how it is drawn is not checked here).
- The `/status` notice contains `endpoint opencode-chat`, `base_url opencode.ai`,
  `key source OPENCODE_API_KEY` and `tokens in <N> out <N>` with both above 0.
- The notice ends with `Using opencode sends prompts and file contents to OpenCode's
  gateway and to whoever hosts the chosen model, not to Anthropic.`

- [ ] m7-d10 step 7: a reply appeared, and `/status` shows `endpoint opencode-chat`, `base_url opencode.ai`, `key source OPENCODE_API_KEY`, non-zero tokens and the OpenCode data-flow sentence.

---

## Acceptance boxes

Covers: m7-d11 (acceptance). The five boxes in `milestone-7.md` under *Acceptance
(operator)*, one subsection each, in the order that file lists them.

### m7-d11 — Box 1: LM Studio discovery

The box: LM Studio on the Mac Mini; `[provider.local] api = "openai-chat" base_url =
"http://127.0.0.1:1234/v1" discover = true`; `kirsch models` lists the served model.

The step sets `model` to an id LM Studio does not serve. Discovery skips the configured
`model`, so this makes the model LM Studio really serves show up as its own row. (The
box says "Mac Mini"; run it on whichever Mac holds LM Studio.)

**m7-d11 step 1 — `kirsch models` lists the served model.** Run:

```bash
cat > ~/kirsch-m6-test/config/kirsch/config.toml <<'EOF'
[session]
storage_dir = "~/kirsch-m6-test/data"

[provider.local]
api = "openai-chat"
base_url = "http://127.0.0.1:1234/v1"
auth = "none"
model = "placeholder-not-served"
discover = true
EOF
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" models; echo "exit $?"
```

Expected:

- The header `ENDPOINT  MODEL  WINDOW  MAX OUTPUT  PRICING  ROLES`.
- Rows in endpoint-name order: `anthropic`, then `local` with `placeholder-not-served`
  (PRICING `unknown (not in catalog)`, ROLES `-`), then one `local` row for each model id
  LM Studio serves, each with PRICING `flat (not in catalog)` and ROLES `(discovered)`,
  then `opencode`.
- The id of the model you loaded in LM Studio is among the `(discovered)` rows.
- No `kirsch: models:` line on stderr, and `exit 0`.

- [ ] m7-d11 step 1: the model LM Studio serves appears as a `local` row marked `(discovered)`, and the command exits 0.

**m7-d11 step 2 — A server that is not running does not break the command.** Stop
LM Studio's server (or quit LM Studio), then run:

```bash
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" models; echo "exit $?"
```

Expected: the rows for `anthropic`, `local` (`placeholder-not-served`) and `opencode`,
and no `(discovered)` row. One line on stderr starts `kirsch: models: endpoint "local":
discovery failed:` and ends with a reason (text not confirmed in code: the wording of
the reason for a refused connection comes from the network stack). Then `exit 0`. Start
LM Studio's server again afterwards.

- [ ] m7-d11 step 2: with the server stopped, the `local` configured row still prints, one `discovery failed` line is shown, and the exit is 0.

### m7-d11 — Box 2: `kirsch --offline` with Wi-Fi off

The box: `kirsch --offline` with Wi-Fi off: read, patch, approve, `go test`, compact,
resume; no message mentions the network.

LM Studio's server stays on this Mac, so it still answers with Wi-Fi off. The model must
support tool calls. The practice repository is `~/kirsch-m6-test/gorepo`, a copy of a
small Go module with a `Divide` function that has no input checks.

**m7-d11 step 3 — Write the config and turn Wi-Fi off.** Run:

```bash
cat > ~/kirsch-m6-test/config/kirsch/config.toml <<'EOF'
[session]
storage_dir = "~/kirsch-m6-test/data"

[provider.local]
api = "openai-chat"
base_url = "http://127.0.0.1:1234/v1"
auth = "none"
model = "qwen/qwen3.5-9b"

[models]
main = "local"
EOF
```

Replace `qwen/qwen3.5-9b` with the id of the model you loaded. Then turn Wi-Fi off in the
menu bar. Check that it is off:

```bash
curl -sS -m 5 -o /dev/null https://opencode.ai; echo "exit $?"
```

Expected: a curl error line, such as `Could not resolve host: opencode.ai`, and an exit
that is not 0 (6, 7 or 28). If `exit 0` shows, the Mac is still online: stop, and turn
the network off before going on.

- [ ] m7-d11 step 3: the curl check failed with a non-zero exit, so the Mac is offline.

**m7-d11 step 4 — Start offline.** First check that the practice repository is at its
committed state, so that steps 5 to 9 start from a known one (a folder left by an earlier
run may not be). Everyone runs the three checks below, in this order.

First, check the Git version. The restore line below and step 21 need Git 2.23 or later:

```bash
git --version
```

Write the version here: ______ (it must be 2.23 or later; if it is older, stop and update
Git before going on). Wi-Fi is off by now, so if it is older, turn Wi-Fi back on, update
Git, then redo step 3 (including its curl check) before you come back to this step.

Second, check the practice repository for changes:

```bash
git -C ~/kirsch-m6-test/gorepo status --short
```

If it prints nothing, go to the third check. If it prints anything, that is left over from
an earlier run. Run the next line, which discards staged and unstaged changes to tracked
files in that one practice folder and nowhere else, then run the status check again; it
must print nothing:

```bash
git -C ~/kirsch-m6-test/gorepo restore --staged --worktree .
```

An untracked file (marked `??`) is not removed by `restore`; delete such a file by hand.

Third, check that the folder is at the setup's commit:

```bash
git -C ~/kirsch-m6-test/gorepo log --oneline -1
```

Expected: one line ending `Initial commit`. If it shows anything else, the folder is not
the one Setup made: check the path, delete that one folder yourself, then go to the Kirsch
folder (`cd <kirsch folder>` first: the block's `cp -R testdata/...` path is relative, and
you are in `~/kirsch-m6-test/repo` now) and run the practice-repository block from Setup
again (the `if [ -e ~/kirsch-m6-test/gorepo ]` block). Then repeat the three checks of this
step. This file never deletes the folder for you. When all three pass, run:

```bash
cd ~/kirsch-m6-test/gorepo && "$KIRSCH_BIN" --offline --new
```

Expected: the screen opens with no error. The status bar shows the word `offline`; it
is never dropped, however narrow the terminal. No error card and no notice mentions the
network.

- [ ] m7-d11 step 4: `git --version` was recorded at 2.23 or later, `git status --short` printed nothing, `git log --oneline -1` ended `Initial commit`, Kirsch started with `--offline`, and the status bar shows `offline`.

**m7-d11 step 5 — Read.** Type, and press Enter:

```text
Read calc/divide.go and tell me what Divide does when the divisor is zero.
```

Expected: a collapsed tool card starting `▸ read_file calc/divide.go` and ending `ok`,
then a reply from the model. No approval card appears for a read.

- [ ] m7-d11 step 5: a `read_file calc/divide.go` card ended `ok`, and the model replied.

**m7-d11 step 6 — Patch and approve.** Type, and press Enter:

```text
Add input validation to Divide so a zero divisor returns an error, and add a test for it.
```

Expected: an approval card for `apply_patch` appears (patch approval is `ask` by
default). Press `d` to see the diff, `Esc` to return, then press `y` to approve. The
card then shows the patch applied and the model carries on. In a second Terminal:
`git -C ~/kirsch-m6-test/gorepo status --short` lists `calc/divide.go` as modified (and
the test file, as modified or new).

- [ ] m7-d11 step 6: the `apply_patch` card asked for approval, `y` applied it, and `git status --short` lists `calc/divide.go`.

**m7-d11 step 7 — `go test`.** Type, and press Enter:

```text
Run go test ./calc/ and tell me whether it passed.
```

Expected: a `run_command` card for `go test ./calc/`. `go test` is on the built-in
allowlist, so the card may run without asking; if an approval card appears, press `y`.
The card ends `ok`, its output holds a line starting `ok` for the `calc` package, and the
model says the tests passed. (If the model's patch broke the build, the output shows
`FAIL`; that is a model result, not a Kirsch fault. Ask the model to fix it before going
on.)

- [ ] m7-d11 step 7: `go test ./calc/` ran in a `run_command` card, and its output shows the `calc` package passing.

**m7-d11 step 8 — Compact.** Compaction needs at least six turns, and you have sent
three. Send these three, one at a time, waiting for each reply:

```text
In one sentence, what does the new test check?
In one sentence, why is a zero divisor an error?
List the files you changed, in one line.
```

Then type `/compact` and press Enter.

Expected: no `nothing to compact yet` notice (if it appears, send one more message and
try again). The model is asked for a summary, and when it finishes the header row shows
`(compacted)`. No message mentions the network.

- [ ] m7-d11 step 8: `/compact` ran, and the header shows `(compacted)`.

**m7-d11 step 9 — Status, quit and resume.** Type `/status`, press Enter, then `/quit`.
Back in the Terminal, run:

```bash
cd ~/kirsch-m6-test/gorepo && "$KIRSCH_BIN" resume --offline
```

Expected: the `/status` notice names `endpoint local` and `base_url 127.0.0.1`. After
`resume`, the earlier conversation is in the transcript (the read card, the patch card,
your messages; text not confirmed in code: what the resumed transcript shows after a
`/compact`, and the wording of any resume notice) and the status bar shows `offline`. Send `Reply with the word ready.` and a reply arrives.
No message in the whole walk mentioned the network or a refused connection. Type
`/quit`.

- [ ] m7-d11 step 9: `resume --offline` restored the conversation, a new reply arrived, and no message in steps 4 to 9 mentioned the network.

**m7-d11 step 10 — Turn Wi-Fi back on.** Turn Wi-Fi on in the menu bar, and confirm:

```bash
curl -sS -m 10 -o /dev/null https://opencode.ai; echo "exit $?"
```

Expected: `exit 0`.

- [ ] m7-d11 step 10: Wi-Fi is back on, and the curl check printed `exit 0`.

### m7-d11 — Box 3: offline refused with a remote main

The box: `kirsch --offline` with `main = anthropic`: refused at start with the reason.

**m7-d11 step 11 — The start is refused.** Run:

```bash
cat > ~/kirsch-m6-test/config/kirsch/config.toml <<'EOF'
[session]
storage_dir = "~/kirsch-m6-test/data"

[provider.local]
api = "openai-chat"
base_url = "http://127.0.0.1:1234/v1"
auth = "none"
model = "qwen/qwen3.5-9b"

[models]
main = "anthropic"
EOF
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" --offline; echo "exit $?"
```

Expected: no screen opens, and the Terminal prints exactly this one line, then `exit 1`:

```text
kirsch: offline: [models].main names "anthropic", which offline mode refuses (base_url host must be "localhost" in lowercase or a loopback address)
```

No request was sent, and no key was needed.

- [ ] m7-d11 step 11: the start was refused with the line above, naming `[models].main` and `"anthropic"`, and the exit was 1.

**m7-d11 step 12 — Doctor says the same.** Run:

```bash
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" doctor --offline
```

Expected: an `offline` line reading `warn  offline: on; allowed: local; refused:
anthropic, opencode; start needs --model naming an allowed endpoint: [models].main names
"anthropic"`. Other lines depend on your machine. (Doctor has no `--model` flag, so it
can only warn; the start itself is refused, as in step 11.)

- [ ] m7-d11 step 12: the doctor `offline` line lists `allowed: local`, `refused: anthropic, opencode` and names `[models].main` and `"anthropic"`.

### m7-d11 — Box 4: cache waste on anthropic **(spends tokens)**

The box (amended 2026-12-23): on `anthropic`, `/status` shows cache waste after three
turns; an unchanged fourth turn does not grow it. The line reads `cache waste $x.xx (n
calls)`, counting model calls, not user turns.

An "unchanged" turn is one with nothing that rewrites the cache: no `/model`, no
`/agent`, no change to a project context file, and sent within a few minutes of the
last turn so the cache has not expired. Turns are short, so the cost is a few cents.

**m7-d11 step 13 — Three turns, then `/status`.** Run:

```bash
read -rs ANTHROPIC_API_KEY && export ANTHROPIC_API_KEY
cat > ~/kirsch-m6-test/config/kirsch/config.toml <<'EOF'
[session]
storage_dir = "~/kirsch-m6-test/data"
EOF
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" --model anthropic --new
```

`--new` matters here: on a resumed session the first Anthropic call would not be the
session's first, and its cache write would be counted as waste.

Send these three messages, one at a time, waiting for each reply:

```text
Reply with the single word: one
Reply with the single word: two
Reply with the single word: three
```

Then type `/status` and press Enter.

Expected: the notice has a `tokens in <N> out <N> cache <N>` part with `cache` above 0,
followed straight after by a part of the form `cache waste $x.xx (n calls)`. When
nothing was written again it reads `cache waste $0.00 (0 calls)`. Write down the figure
you see: `$______ (__ calls)`. If there is no `cache waste` part at all, the API reported
no cache tokens for your turns: check that the `cache` figure is above 0 and note it.

- [ ] m7-d11 step 13: `/status` shows a `cache waste $x.xx (n calls)` part after three turns, and the figure is written in the Notes.

**m7-d11 step 14 — An unchanged fourth turn.** Without leaving Kirsch, and within a few
minutes of step 13, send:

```text
Reply with the single word: four
```

Then type `/status` and press Enter.

Expected: the `cache waste` part is exactly the figure you wrote down in step 13, the
same dollars and the same `(n calls)`. The `tokens in` figures went up; the cache waste
did not. Then `/quit`.

- [ ] m7-d11 step 14: the `cache waste` part after the fourth turn is the same as after the third.

### m7-d11 — Box 5: OpenCode Go weekly cap **(spends tokens)**

The box: OpenCode Go weekly cap configured; gauge appears; `kirsch usage` matches
session totals.

The limit in the step is a number for the test. If you know your plan's real weekly
cap, use it. Use a wide Terminal window: on a narrow status bar the gauge shrinks to
`q <N>%` and then drops (the width is not a fixed number in the code). If you see
`q <N>%` instead of `quota 7d <N>%`, widen the window.

The ledger already holds the calls of earlier steps, and the `opencode-chat` endpoint of
the recipe steps wrote to it. So this box uses an endpoint name used nowhere else,
`opencode-gauge`, and compares figures from before and after. The `5h` and `7d` windows
roll: on a second run, calls from the first run can age out of them between step 15 and
step 17. So the `month` row is checked exactly, and the `5h` and `7d` rows by what always
holds (see step 17).

**m7-d11 step 15 — The gauge appears.** Run:

```bash
read -rs OPENCODE_API_KEY && export OPENCODE_API_KEY
cat > ~/kirsch-m6-test/config/kirsch/config.toml <<'EOF'
[session]
storage_dir = "~/kirsch-m6-test/data"

[provider.opencode-gauge]
api = "openai-chat"
base_url = "https://opencode.ai/inference/go/v1"
auth = "bearer"
api_key_env = "OPENCODE_API_KEY"
model = "minimax-m3.1-flash"

[[provider.opencode-gauge.quota]]
window = "7d"
unit = "tokens"
limit = 100000

[models]
main = "opencode-gauge"
EOF
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" usage
```

Expected: a table with three rows for `opencode-gauge` (WINDOW `5h`, `7d`, `month`); the
`7d` QUOTA cell reads `100000 tokens (<N>%)`, the others `-`. On a first run the TOKENS
and REQUESTS cells are 0, and `<N>` is 0. Other endpoints from earlier steps may have rows
too; ignore them. Write down the TOKENS and REQUESTS figures of all three rows (on a
first run, all 0):

```text
5h    tokens ____ requests ____
7d    tokens ____ requests ____   (this TOKENS figure is `before` in step 16)
month tokens ____ requests ____
```

Then start a fresh session:

```bash
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" --new
```

Expected: before you type anything, the right of the status bar shows the gauge
`quota 7d <N>%`, with `<N>` the same percent as in the QUOTA cell above (`0` on a first
run).

- [ ] m7-d11 step 15: `kirsch usage` listed `opencode-gauge` with the 7d quota, the TOKENS and REQUESTS figures of the `5h`, `7d` and `month` rows are written down, and the status bar shows `quota 7d <N>%` with the same percent at start.

**m7-d11 step 16 — The gauge moves, and `/status` has a `quota` part.** Send these two
messages, one at a time, waiting for each reply:

```text
Reply with one short sentence about Go.
Reply with one short sentence about tests.
```

Then type `/status` and press Enter. Write down the three figures you read:
`tokens in ____ out ____ cache ____`, and the `quota` part.

Expected:

- The gauge reads `quota 7d <N>%`, at or above the percent it showed at start on a
  first run; on a second run it can read slightly lower, because earlier calls can age out
  of the 7d window. While `<N>` is below 80 it is muted, not coloured.
- `/status` has a `quota` part of the form `quota 7d <used> of 100000 tokens (<N>%)`.
  `<used>` is at most `before` (step 15) plus the three `tokens` figures added together,
  in + out + cache (the tokens figures count this session only, because of `--new`), and
  exactly that on a first run; on a second run it can be lower, because calls from the
  first run may have aged out of the 7d window since step 15. `<N>` is the gauge's
  percent. On a first run `before` is 0, so `<used>` equals in + out + cache.

Write down `<used>`. Then type `/quit`.

- [ ] m7-d11 step 16: the gauge shows the same percent as the `/status` `quota` part, and `<used>` is at most `before` plus in + out + cache from the same notice (exactly that on a first run).

**m7-d11 step 17 — `kirsch usage` matches.** Run:

```bash
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" usage
```

Expected: a table with the header `ENDPOINT  WINDOW  TOKENS  REQUESTS  QUOTA`. It lists
every endpoint in the ledger; read the three rows for `opencode-gauge`, with WINDOW
`5h`, `7d` and `month`.

- The session total is in + out + cache from step 16. Compare each row with the figure
  you wrote down in step 15:
  - `month` TOKENS rose by exactly the session total. If the Mac clock crossed into a new
    calendar month during the run, this row alone may differ.
  - `5h` and `7d` TOKENS rose by at most the session total. Both windows roll, so on a
    second run calls from the first run can leave them between step 15 and now; a rise
    smaller than the session total is then correct. On a first run nothing can age out,
    so the rise is exactly the session total and all three rows equal `<used>`. The `7d`
    cell equals `<used>` from step 16 in that case, and on a second run it equals
    `<used>` unless calls aged out of it.
- REQUESTS rose by the number of model calls in the session on the `month` row (at least
  2, and more when a reply took a tool round); on the `5h` and `7d` rows by at most that
  number, for the same reason. It has no counterpart in `/status`.
- The QUOTA cell is `-` on the `5h` and `month` rows, and on the `7d` row it reads
  `100000 tokens (<N>%)` with the same percent as the gauge.
- Below the table, a line starting `Lifetime, all endpoints (usage.json): <N> tokens
  (input <N>, output <N>, cache read <N>, cache write <N>), cost $<x.xxxx>`. It covers
  every endpoint and every session in the test data folder, so it is not compared with
  `<used>`; it only has to print.

- [ ] m7-d11 step 17: the `month` row rose by exactly the session total, the `5h` and `7d` rows by at most it (exactly it on a first run, when the `7d` row equals `<used>`), the `7d` QUOTA cell reads `100000 tokens (<N>%)`, and the lifetime line printed.

---

## Cable-out session

Covers: m7-d11 (the cable-out session).

> **Assumption — the operator may redefine.** `milestone-7.md:41` says "Cable-out session
> passes" and nothing else, and no other plan file defines it. This section reads it as:
> an offline session with the network physically disconnected, with the Ethernet cable
> unplugged and Wi-Fi off, against a model server on this Mac. It covers the offline
> acceptance box end to end, under a stronger test than box 2: nothing else on the Mac
> could have carried a request out. If you mean something else by it, say so in the Notes
> of your copy, and the crew rewrites this section.

LM Studio's server stays on this Mac and the model must support tool calls. Keep the
Wi-Fi off and the cable out for the whole section, steps 18 to 24.

**m7-d11 step 18 — Disconnect.** Write the config, then unplug the cable and turn Wi-Fi
off:

```bash
cat > ~/kirsch-m6-test/config/kirsch/config.toml <<'EOF'
[session]
storage_dir = "~/kirsch-m6-test/data"

[provider.local]
api = "openai-chat"
base_url = "http://127.0.0.1:1234/v1"
auth = "none"
model = "qwen/qwen3.5-9b"
discover = true

[provider.opencode-chat]
api = "openai-chat"
base_url = "https://opencode.ai/inference/go/v1"
auth = "bearer"
api_key_env = "OPENCODE_API_KEY"
model = "minimax-m3.1-flash"

[models]
main = "local"
EOF
unset OPENCODE_API_KEY ANTHROPIC_API_KEY
curl -sS -m 5 -o /dev/null https://opencode.ai; echo "exit $?"
curl -sS -m 5 -o /dev/null http://127.0.0.1:1234/v1/models; echo "exit $?"
```

Replace the `qwen/qwen3.5-9b` id with the one you loaded, as before. The `unset` line
clears the keys entered in boxes 4 and 5, so the gateway endpoint in this config has no
key. Expected: the first curl fails (for example `Could not resolve host`, exit 6, 7 or
28) and the second prints `exit 0`: the machine is cut off from the outside, and LM
Studio still answers on loopback.

- [ ] m7-d11 step 18: the cable is out and Wi-Fi is off, the first curl failed and the loopback curl printed `exit 0`.

**m7-d11 step 19 — Doctor and models, offline.** Run:

```bash
cd ~/kirsch-m6-test/gorepo && "$KIRSCH_BIN" doctor --offline
cd ~/kirsch-m6-test/gorepo && "$KIRSCH_BIN" models --offline; echo "exit $?"
```

Expected:

- Doctor prints `ok  offline: on; allowed: local; refused: anthropic, opencode,
  opencode-chat`. Other lines depend on your machine; the `key` line may warn.
- `kirsch models --offline` lists the `local` row, with a `(discovered)` row for each
  other id LM Studio serves, and also lists the rows for `anthropic`, `opencode` and
  `opencode-chat`. It prints no `kirsch: models:` line for the remote endpoints (offline
  mode asks only loopback endpoints, and says nothing about the others). `exit 0`.

- [ ] m7-d11 step 19: doctor's `offline` line is `ok` with `refused: anthropic, opencode, opencode-chat`, and `models --offline` printed no discovery line for a remote endpoint.

**m7-d11 step 20 — A remote endpoint is refused, with the cable out.** Run:

```bash
cd ~/kirsch-m6-test/gorepo && "$KIRSCH_BIN" --offline --model opencode-chat; echo "exit $?"
```

Expected: no screen opens, and the Terminal prints `kirsch: --model: offline: --model
names "opencode-chat", which offline mode refuses (base_url host must be "localhost" in
lowercase or a loopback address)`, then `exit 1`. The `--model:` prefix is there because
the refusal comes from the `--model` check, which runs before the offline check of the
configured roles.

- [ ] m7-d11 step 20: `--offline --model opencode-chat` was refused with the line above (starting `kirsch: --model: offline:`) and exit 1.

**m7-d11 step 21 — Work a task.** Run:

```bash
cd ~/kirsch-m6-test/gorepo && git restore --staged --worktree . && git clean -n
cd ~/kirsch-m6-test/gorepo && "$KIRSCH_BIN" --offline --new
```

`--new` starts a fresh session, so the session of box 2 is not resumed and the turn count
below starts at zero. The first line puts the practice repository back as it was committed, then lists
(without deleting) any untracked file left by the earlier box; delete such a file by
hand if the list is not empty. Then, in Kirsch, send each message and wait for the reply:

```text
Read calc/divide.go and tell me what Divide does when the divisor is zero.
Add input validation to Divide so a zero divisor returns an error, and add a test for it.
Run go test ./calc/ and tell me whether it passed.
```

Expected: the status bar shows `offline`. A `read_file` card ends `ok`. An `apply_patch`
approval card appears; press `y`. A `run_command` card for `go test ./calc/` shows the
`calc` package passing (press `y` if a card asks). No error card or notice mentions the
network.

- [ ] m7-d11 step 21: read, patch with approval, and `go test` all completed with the cable out, and no message mentioned the network.

**m7-d11 step 22 — The `/model` list holds only local rows.** In the same session type
`/model` and press Enter.

Expected: the list holds rows for `local` only: `local/<your model id>` marked
`(current)`, and `(discovered)` rows for other ids LM Studio serves. It holds no
`opencode-chat/...` row. Press Esc to close it.

- [ ] m7-d11 step 22: the `/model` list shows `local` rows only.

**m7-d11 step 23 — Compact and resume.** Send three short messages to reach six turns,
for example `Which file did you change?`, `What does the test check?` and `Anything left
to do?`. Then `/compact`. Then `/quit`, and run:

```bash
cd ~/kirsch-m6-test/gorepo && "$KIRSCH_BIN" resume --offline
```

Expected: `/compact` finishes and the header shows `(compacted)`. After `resume --offline`,
the earlier conversation is in the transcript and the status bar shows `offline`. Send
`Reply with the word ready.` and a reply arrives. Then `/status`: it names `endpoint
local`. No message mentioned the network. Type `/quit`.

- [ ] m7-d11 step 23: `/compact` showed `(compacted)`, `resume --offline` restored the session, a reply arrived, and no message mentioned the network.

**m7-d11 step 24 — Reconnect.** Plug the cable in and turn Wi-Fi on. Then:

```bash
curl -sS -m 10 -o /dev/null https://opencode.ai; echo "exit $?"
```

Expected: `exit 0`.

- [ ] m7-d11 step 24: the network is back, and the curl check printed `exit 0`.

---

## Live smoke on opencode

Covers: m7-d11 ("opencode live smoke still passes") **(spends tokens)**.

The smoke is `scripts/smoke-test.sh`. It runs the Go test `TestSmokeLive`
(`internal/app/smoke_live_test.go`) against the endpoint your config selects, which with
no `[models]` and no `[provider] default` is the built-in `opencode` endpoint
(`minimax-m3`, over the Messages format). One live turn adds input validation to
`Divide` in a copy of `testdata/repo-go-module` and runs `go test`; the test approves every request by
itself, in that copy only.

The source of this smoke: Milestone 5's release smoke ran `bash scripts/smoke-test.sh`
(`plan/testing/manual/completed/milestone-5.md`, "Live checks"), the same script. Milestone 6's
`m6-d15` names a "live smoke on two endpoints" (`plan/milestones/milestone-6.md:50`), but
`plan/testing/manual/milestone-6.md` holds no steps for it, so this section is that
smoke for the default `opencode` endpoint only, on this release.

**m7-d11 step 25 — Back to the built-in default.** Run:

```bash
cd <kirsch folder>
source scripts/m6-test-env.sh
git rev-parse HEAD
git status --short
npm run build
"$KIRSCH_BIN" --version
cd ~/kirsch-m6-test/repo && "$KIRSCH_BIN" doctor
```

Sourcing the script writes the base config again, so no `[models]` table or endpoint
from an earlier step remains. Write down the commit id that `git rev-parse HEAD` prints:
it is the commit the smoke is run on. The tag may go on a later commit that holds the
release preparation (step 28); if it does, the smoke is run again on the tagged commit
(step 29 says when), or you accept the earlier run in your Notes.

Expected: `git status --short` lists nothing, or only files under `plan/testing/`. The
`--version` line is `kirsch <version>` (the format is in the code, `kirsch %s`; the
version string depends on how the binary was built). The doctor `model` line reads
`ok  model: endpoint opencode, model minimax-m3: context window 512000 tokens`.

- [ ] m7-d11 step 25: the commit id is written down, the tree is clean, and the doctor `model` line names `endpoint opencode, model minimax-m3`.

**m7-d11 step 26 — Run the smoke.** Run:

```bash
read -rs OPENCODE_API_KEY && export OPENCODE_API_KEY
cd <kirsch folder> && bash scripts/smoke-test.sh; echo "exit=$?"
```

Expected: the run ends with the line `--- PASS: TestSmokeLive` followed by a `PASS` line and
`ok  	github.com/djm56/kirsch/internal/app`, and then `exit=0`. A run with no key exits 2
with `No API key found.` and spends nothing. A failure prints each failed check as
`smoke check failed: ...` and then `exit=1`.

- [ ] m7-d11 step 26: `bash scripts/smoke-test.sh` printed `--- PASS: TestSmokeLive` and `exit=0`.

**m7-d11 step 27 — Clear the keys.** Run:

```bash
unset OPENCODE_API_KEY ANTHROPIC_API_KEY KIRSCH_OPENCODE_API_KEY KIRSCH_ANTHROPIC_API_KEY
for v in OPENCODE_API_KEY ANTHROPIC_API_KEY KIRSCH_OPENCODE_API_KEY KIRSCH_ANTHROPIC_API_KEY; do
  printenv "$v" > /dev/null && echo "$v is still set"
done
echo "check done"
```

Expected: only `check done`. A line ending `is still set` names a variable that is
still exported; no key value is ever printed.

- [ ] m7-d11 step 27: no key variable is set in this Terminal.

---

## Tag and publish

Covers: m7-d11 (tag `v0.3.0`) and the wiki publish.

**ONE-WAY.** A `v*` tag pushed to GitHub publishes a public release through the release
workflow. Agents cannot push tags or publish the wiki; both are the operator's. Do not
push the tag until every step above is ticked in your copy.

The release workflow fails a tag whose commit is not on `main`
(`.github/workflows/release.yml`, step "tagged commit is on main"). This checklist does
not make the release-preparation change; step 28 only confirms it is merged.

**m7-d11 step 28 — The release preparation is merged.** Not done by this checklist: it is
a change the crew prepares and the operator merges, and it is a gate before the tag. The
release version comes from the tag: `.goreleaser.yaml` stamps it into the binary. So
`package.json` and the dev version in `cmd/kirsch/main.go` (`devVersion`) are not set to
`0.3.0`; they keep a `-dev` value, and are raised to `0.3.1-dev` after the tag, as they
were after v0.2.1. Check on `main` that:

- `CHANGELOG.md` has a `[0.3.0]` section;
- `doc/wiki/Home.md` names v0.3.0 and pins the v0.3.0 download;
- `package.json` and `devVersion` in `cmd/kirsch/main.go` still read a `-dev` value;
- the release date matches the day you tag. It is written as a past fact in five
  places: the `[0.3.0]` heading in `CHANGELOG.md` (`2026-12-24`), `README.md` line 16
  (`24 December 2026`), `README.md` line 119 (`released 2026-12-24`), `README.md`
  line 126 (`v0.3.0 (2026-12-24)`) and `doc/wiki/Home.md` line 5 (`24 December 2026`).

Expected: all four hold on `origin/main` after `git fetch origin` (open each file on
`origin/main`, for example `git show origin/main:package.json`). If any does not, stop:
the tag waits until the change is merged. If the tag day is not 24 December 2026, the
five dates are corrected in a small change merged to `main` before the tag.

- [ ] m7-d11 step 28: the release-prep change is merged to `main`: a `[0.3.0]` CHANGELOG section, the wiki Home page for v0.3.0, and `package.json` and `devVersion` still at a `-dev` value (the tag supplies the release version), and the release date in the CHANGELOG `[0.3.0]` heading, README.md lines 16, 119 and 126 and doc/wiki/Home.md line 5 matches the day of the tag.

**m7-d11 step 29 — The commit is on `main` and CI is green.** Run:

```bash
cd <kirsch folder>
git fetch origin
git rev-parse origin/main
gh run list --branch main --limit 3
```

Expected: `origin/main` is the commit id you wrote down in step 25, or a later commit (the
release preparation of step 28, or other merged changes). Write down the id of the commit
the tag will go on. If it is not the commit of step 25, the live smoke (steps 25 and 26)
has not run on it: run both again on that commit, or write in your Notes that you accept
the earlier run. The newest `CI` run for that commit shows `completed` and `success`.

- [ ] m7-d11 step 29: the tag commit is on `main`, its CI run is green, and the live smoke has run on it or the earlier run is accepted in the Notes.

**m7-d11 step 30 — Tag `v0.3.0`.** ONE-WAY. Run, with the commit id you chose in step 29:

```bash
cd <kirsch folder>
git tag -a v0.3.0 -m "Kirsch v0.3.0" <commit id>
git push origin v0.3.0
gh run list --workflow release.yml --limit 1
```

Expected: the tag is pushed, and a `Release` run starts. When it finishes it shows
`completed` and `success`, and `gh release view v0.3.0` lists the archives and the
checksums file.

- [ ] m7-d11 step 30: the tag `v0.3.0` is pushed, and the `Release` run succeeded.

**m7-d11 step 31 — Publish the wiki.** `doc/wiki/Home.md` changed in the m7-d10 mission and again in the v0.3.0 release prep.
Publish the pages in `doc/wiki/` (`Home.md`, `Configuration.md`, `Command-approvals.md`,
`Patch-approval.md`) to the GitHub wiki, as for v0.2.1.

Expected: the wiki's Home page names `v0.3.0` as the current version (text not confirmed
in code: it is page text, so read the page).

- [ ] m7-d11 step 31: the wiki is published, and its Home page names `v0.3.0`.

When this section is done, tell the crew, who record the close in `plan/PROGRESS.md`.
