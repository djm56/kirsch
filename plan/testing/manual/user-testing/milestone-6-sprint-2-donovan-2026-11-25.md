# Milestone 6, Sprint 2 — your test

Date: 2026-11-25

This test covers m6-d4 (retry with backoff) and m6-d5 (fallback endpoint).

Copied byte for byte from `plan/testing/manual/milestone-6.md`, sections *m6-d4 — Retry with backoff* and *m6-d5 — Fallback endpoint*, under *Reliability*. Only you tick. Every box below is unticked.

## What you need before you start

Each item was checked against the two sections.

- **Go toolchain.** Not needed to run the steps. The steps run `bin/kirsch`. The setup warns if it is missing, and then `npm run build` from the Kirsch folder rebuilds it with `go build`. The `go test` lines in *Technical checks (crew)* are the crew's checks and are not operator steps.
- **python3.** Needed. Both sections start `scripts/m6-fake-endpoint.py` with `python3`. m6-d4 says it needs Python 3 only.
- **expect.** Not needed. The crew drove these steps with expect. Your hand run is the check that counts.
- **`scripts/m6-test-env.sh`.** Needed. Source it in the Terminal you use for Kirsch, before step 1 of each section: `source scripts/m6-test-env.sh`. It sets up `~/kirsch-m6-test` and `KIRSCH_BIN`.
- **A second Terminal tab per fake copy.** m6-d4 runs one copy on port 8789. m6-d5 runs two, on ports 8789 and 8790. Ports 8789 and 8790 must be free.
- **No provider key.** Both sections use the local fake endpoint on `127.0.0.1`, so no OpenCode or Anthropic key is needed and no tokens are spent. The steps export a dummy `FAKE_ENDPOINT_KEY`; any non-empty value does.

## How to use it

1. Work through the sections in order: m6-d4 first, then m6-d5.
2. Follow each step's commands in the order written. Restart the fake copies with the sequence the step names.
3. Tick a box only when the step's *You should see* text matches what you saw.
4. m6-d4 step 5 is not observed by the crew. Its box is not a pass until you have seen the result yourself. Write down what you saw.

## Where results go

- Tick the boxes in this file, as you go.
- Write anything the test turns up in the *Notes* section at the bottom.
- Do not tick `plan/testing/manual/milestone-6.md`. It is the living checklist and holds no ticks.

---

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

- [✅] m6-d4 step 1: the reply appears; the fake shows request 1 at 529, request 2 at 529 and request 3 at 200; the debug log has exactly two `provider retry` lines, with waits `1s` and `4s`.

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

- [✅] m6-d4 step 2: the card's text matches the line above; the fake shows exactly three requests, all 529; the debug log has exactly two `provider retry` lines.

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

- [✅] m6-d4 step 3: the card appears at once with the text above; the fake shows exactly one request; the grep prints nothing.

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

- [✅] m6-d4 step 4: the reply appears; the fake shows `Retry-After sent` on request 1 and 200 on request 2; the debug log's one `provider retry` line has `"wait":"2s"`.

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

- [✅] m6-d4 step 5: the turn stops with no error card. Write down the number of request lines the fake printed (one, or two) and whether Esc was sent during a wait. This is not a pass until you have seen it.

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

- [✅] m6-d5 step 1: the notice line and the reply appear as above; the main copy shows 401 for request 1, and the fallback copy shows 200 for request 1.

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

- [✅] m6-d5 step 2: the notice reads `fake failed (auth); fake2 failed too`; the card's text names `fake2`; each copy shows one request, at 401.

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

- [✅] m6-d5 step 3: no notice; the card's text names `fake` and not `fake2`; the main copy shows one request, at 401; the grep prints nothing.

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

- [✅] m6-d5 step 4: the step 1 attempt shows `"ok":true`; the step 2 attempt shows `"ok":false`; each attempt is one line.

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

- [✅] m6-d5 step 5: the first command prints `0`; the `provider fallback` line has the fields above and no key.

When you finish, stop the copies with Ctrl-C.

---

*Test steps for m6-d6 and m6-d7 to be added when those land.*

---

## Notes

For the operator. Write anything the test turns up here.
