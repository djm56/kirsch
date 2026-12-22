# kirsch-probe

A command-line tool to probe a model endpoint and record how it speaks: models, streaming, thinking blocks, caching, tool calls, usage and error handling.

## Overview

`kirsch-probe` is an **opt-in** tool that the operator runs in their own shell, with their own API key where the endpoint needs one. It has two modes, chosen by `-api`:

- **`-api anthropic-messages`** (the default) probes OpenCode Go's Messages endpoint. It is described in this section and the ones below it.
- **`-api openai-chat`** probes an OpenAI Chat Completions endpoint (LM Studio, Ollama, a gateway). See [Chat Completions mode](#chat-completions-mode--api-openai-chat).

Everything below, up to that section, describes the Messages mode. Its security rules also hold in chat mode. The Messages mode probes five models, testing nine scenarios per model:

- S1: Text completion
- S2: Tool call
- S3: Tool result round trip
- S4a–S4b: Prompt caching
- S5a–S5d: Thinking block forms
- S6: Version header presence (first model only)
- S0: Model listing (once)

**Total: 47 requests per run** (with all five models).

## Security

The probe follows strict security rules:

1. **Key from environment only:** Set `KIRSCH_OPENCODE_API_KEY` or `OPENCODE_API_KEY` in your shell. The prefixed variable takes precedence if both are set. Never pass the key as a flag or in a config file.

   To avoid leaving the key in shell history:
   ```bash
   read -rs OPENCODE_API_KEY && export OPENCODE_API_KEY
   ```

2. **Key is guarded on every output path:** The probe checks every file's contents before writing it and refuses to create a file that includes the key, which fails the run. Everything it prints to stdout or returns as an error has the key replaced with `<redacted>`, and server-derived text is redacted before it is truncated, so no key prefix is left behind. Note that a server which reflects the key into a response header therefore stops the run when that header file is refused.

3. **Redirects are never followed:** A redirect (3xx status) is recorded as an error and stops the probe immediately; it is never followed.

4. **Sequential requests with pauses:** Requests run 1 second apart (configurable) to respect subscription limits.

5. **Stop on auth/rate/gateway errors:** A 401, 403, 429, or 3xx response stops the entire run immediately. So does a 400 whose error `type` is `MissingSessionID` or contains `Session` (a gateway policy error: the client is not identifying itself properly, and every later request would fail the same way). A plain 400 for a bad request body does not stop the run, because S5's thinking forms are expected to 400 on some models. Everything collected so far is still written, and the stopping response's body is saved truncated to 4KB.

6. **Server-derived text is sanitised:** Anything the server controls that the probe prints or puts in a summary (a redirect's `Location`, an `error` event's message, a decode failure) is reduced to printable ASCII and length-capped. A redirect's `Location` is shown as its host only; a relative one shows `<no-host>` and one that cannot be parsed shows `<unparseable>`.

7. **`headers.json` keeps the full `Location`:** The saved response headers are the evidence record, so a redirect's `Location` is stored there verbatim (JSON-escaped, never printed to the terminal). Only `Set-Cookie` is dropped. A `Location` can carry a path or query string, so look at `*.headers.json` for any 3xx before you commit the directory.

## Identity headers

The gateway only routes clients that identify themselves. Its docs ([Where can I use it](https://opencode.ai/docs/go/#where-can-i-use-it)) ask a client to send a user agent of its own, rather than a generic SDK or HTTP-library name, and a stable session ID per conversation. The probe sends both on every request, `/models` included:

- `User-Agent: kirsch-probe/0.1`. Go's default `Go-http-client/...` is never sent.
- `x-opencode-session: <id>`. The ID is 128 random bits from `crypto/rand`, hex-encoded (32 characters), generated fresh on every run, so no ID is reused across runs. It is not a secret; the API key is never recorded.

One ID per conversation: S2 and S3 share one, because S3 continues S2's conversation. S4-1 and S4-2 share one, because prompt caching is routed by session. Every other scenario, and `/models`, has its own.

The ID used is recorded for every scenario, as `session` in its `summary.json` entry and as a `<scenario>.session` file next to its other output. `/models` has only the `.session` file, in `_global/`.

The 2026-10-02 14:00 UTC run sent neither header. `x-api-key` was accepted (no 401), but every Messages request returned 400 `MissingSessionID`: "Request is missing x-opencode-session and cannot be routed efficiently."

## Usage

### Dry run (plan only)

```bash
npm run probe
```

Shows the planned requests and total count without connecting to the network.

### Live run

```bash
npm run probe -- -run
```

Executes all scenarios against the live endpoint. Output is saved to `testdata/probe/opencode/<YYYY-MM-DDTHHMMZ>/` (UTC, to the minute), a new directory per run so a re-run never mixes with an earlier run's files. A live run refuses an output directory that already exists and is non-empty, before any request is made.

### Custom flags

- `-base-url <URL>` — Change the endpoint (default: `https://opencode.ai/inference/go/v1`; Kirsch itself defaults to `.../go/anthropic/v1`, but S0 calls `/models`, which returned 404 there and 200 under `/v1` on 2026-10-22). For tests only; must be `https://` or a literal loopback host.
- `-models <list>` — Comma-separated model list (default: `minimax-m3,minimax-m2.7,qwen3.8-max,qwen3.8-flash,qwen3.7-plus`). Names must be unique (compared case-insensitively) and `_global` is reserved for the S0 output directory; either is refused before any request is made.
- `-out <dir>` — Output directory (default: `testdata/probe/opencode/<YYYY-MM-DDTHHMMZ>`, UTC). Must not exist or must be empty for a live run.
- `-auth <mode>` — How the key is sent: `x-api-key` (default; sends `x-api-key: <key>`) or `bearer` (sends `Authorization: Bearer <key>`). Exactly one auth header is sent, on every request including `/models`. Any other value is refused before any request is made. The mode is shown in the dry-run plan header, and recorded in `summary.json` (`auth`) and the `SUMMARY.md` heading; the key never is.

Example:

```bash
export OPENCODE_API_KEY=your_key
npm run probe -- -run -models minimax-m3,qwen3.8-max
```

## Output

Results are saved under `testdata/probe/opencode/<YYYY-MM-DDTHHMMZ>/`:

```
<YYYY-MM-DDTHHMMZ>/
├── _global/
│   ├── S0-models.headers.json
│   ├── S0-models.sse
│   ├── S0-models.session
│   └── S0-models.status
├── minimax-m3/
│   ├── S1-text.request.json
│   ├── S1-text.sse
│   ├── S1-text.headers.json
│   ├── S1-text.status
│   ├── S1-text.session
│   ├── S2-tool-call.request.json
│   ├── S2-tool-call.sse
│   ├── ...
├── qwen3.8-max/
│   ├── ...
├── summary.json
└── SUMMARY.md
```

- **`.request.json`** — The request body sent to the endpoint.
- **`.sse`** — The raw SSE response (server-sent events stream).
- **`.headers.json`** — Response headers (with `Set-Cookie` filtered out).
- **`.status`** — HTTP status code.
- **`.session`** — The `x-opencode-session` ID sent with that request (not a secret). Scenarios in one conversation share it.
- **`summary.json`** — Machine-readable summary of the probe run. A scenario's `error` field carries stream problems (an `error` event, an event that would not decode, a `tool_use` whose streamed input was not valid JSON) and the reason an S3 was skipped.
- **`SUMMARY.md`** — Human-readable summary table of results. A status shown as `200*` is a 200 whose stream carried an error or an undecodable event; the detail is in `summary.json`.

`testdata/probe/opencode/2026-10-22/qwen3.8-flash/` is a hand-captured stream, not a probe run: that is why its directory is a date with no time, and why it holds only `say-hello.request.json` and `say-hello.sse`, with no `.session`, `.status` or `.headers.json` file.

## Review and commit

After running the probe:

1. Review `SUMMARY.md` to confirm which models and scenarios succeeded.
2. Commit the `testdata/probe/opencode/` directory:

   ```bash
   git add testdata/probe/opencode/
   git commit -m "Add OpenCode Go endpoint probe results"
   ```

The recorded fixtures are used by Milestone 3's adapter tests to replay real streams without hitting the network again.

## Data flow

The probe has two modes (`-api`). The lists below say where they differ.

**What the probe sends to the network:**

- `User-Agent: kirsch-probe/0.1` and a random `x-opencode-session` ID (see Identity headers), in both modes.
- Your API key in one auth header. Messages mode: `x-api-key` by default, or `Authorization: Bearer` with `-auth bearer`. Chat mode: the key goes only where it was issued (see "The key" below). It is sent to `opencode.ai`, and to any other host only with `-send-key`. On a loopback host no auth header is sent at all unless you give `-send-key`, even with a key in your environment. When it is sent it is `Authorization: Bearer` by default, or `x-api-key` with `-auth x-api-key`.
- Fixed literal prompts defined in the probe code (no repository data, no user input).
- Query model names from the `-models` flag.

**Where it goes:**

- Messages mode: to OpenCode Go's gateway at `https://opencode.ai/inference/go/v1`, and from there to the chosen model's host (e.g., Minimax, Alibaba Qwen).
- Chat mode: to the `-base-url` you give, which is `https://` or a literal loopback host. There is no default, so a forgotten flag cannot send a probe anywhere.

**What it stores locally:**

- Responses from the endpoint (SSE streams, headers, status codes).
- Fixed literal prompts that are defined in the probe code.
- Model outputs (thinking text, generated responses).
- No credentials (API keys, bearer tokens).

## Chat Completions mode (`-api openai-chat`)

Probes an OpenAI Chat Completions endpoint and records what it sends back, so that the `openai-chat` adapter (ADR 0011) is written against real streams. Run it by hand, one target at a time. Unlike the Messages mode it has no defaults for what it talks to: `-base-url`, `-models` and `-name` are all required.

### Flags

- `-api openai-chat` — Selects this mode. Any value other than `anthropic-messages` and `openai-chat` is refused before any request is made.
- `-base-url <URL>` — Required. `https://`, or a literal loopback host (`localhost`, `127.0.0.0/8`, `::1`). The probe appends `/chat/completions` and `/models`, so give the `/v1` root.
- `-models <list>` — Required. Comma-separated. Give the names the server reports, such as `qwen3:8b` or `lmstudio-community/qwen3-8b`: the exact name goes in each request. The results go in a directory named from it, with every character other than letters, digits, `.`, `-` and `_` replaced by `_` (`qwen3_8b`, `lmstudio-community_qwen3-8b`). Refused before any request: an empty name, any whitespace or control character, a name that maps to `_global` (reserved for C0), `.` or `..`, and two names that map to the same directory (compared case-insensitively). `summary.json` lists each exact name with its directory in `model_dirs`.
- `-name <target>` — Required. A short label for the target, such as `lmstudio` or `opencode-chat`. It keeps the strict rules (letters, digits, `.`, `-`, `_` only; `_global` is reserved), because it becomes a directory name as it is.
- `-out <dir>` — Overrides the output directory. The default is `testdata/probe/<name>/<YYYY-MM-DDTHHMMZ>` (UTC), a new directory per run; a live run refuses one that exists and is not empty.
- `-auth <mode>` — `bearer` (the default here; sends `Authorization: Bearer <key>`) or `x-api-key`. It chooses only the header form; whether the key is sent at all is decided as in "The key".
- `-send-key` — Opt in to sending the key to a host that would not get it otherwise: a loopback host, or any host other than `opencode.ai`. Off by default. A live run with `-send-key` and no key set is refused.
- `-run` — Execute the requests. Without it the probe prints the plan and the request count and makes no network call.

### The key

The key comes from the environment exactly as in the Messages mode: `KIRSCH_OPENCODE_API_KEY`, then `OPENCODE_API_KEY`. The key is bound to where it was issued. The base URL's hostname decides:

- **`opencode.ai`** (exactly that host): the key is sent, and a live run with no key is refused before any request.
- **A literal loopback host** (`localhost`, `127.0.0.0/8`, `::1`): no auth header is sent, even with a key in your environment. Add `-send-key` to send it.
- **Any other `https://` host**: the probe refuses to run, in a dry run too, with an error naming the host and `-send-key`. With `-send-key` the key is sent there, and a live run with no key is refused.

There is no other variable or flag for this. The dry-run header and `summary.json` show `auth: none` whenever no key will be sent.

### Scenarios

Per run, one `GET <base>/models` (`C0-models`, saved under `_global/`), then four scenarios per model. Every POST goes to `<base>/chat/completions` with `"stream": true` and `"stream_options": {"include_usage": true}`.

| Scenario | What it sends | What it records |
| --- | --- | --- |
| `C1-text` | A fixed short prompt. | The text, `finish_reason`, whether `usage` arrives. |
| `C2-tool-call` | One `read_file` function tool in OpenAI `tools` format (the same tool as the Messages S2) and a prompt that asks for it. | Tool calls, with their arguments joined from the deltas by `index`, and whether the joined arguments are valid JSON. |
| `C3-reasoning` | A short arithmetic question. | The reasoning form: `reasoning_content`, `reasoning`, `think-tags` (`<think>` in the content), `think-close-tag` (only `</think>` in the content, as when the template opened the block in the prompt), several joined with `+`, or `none`. |
| `C4-error` | C1's request, with the model `kirsch-probe-no-such-model`. | The error response. A 4xx here is expected and does not stop the run. |

**Total: 1 + 4 × models requests.** For each streaming scenario the probe also records the status, the number of bytes of text, whether `[DONE]` ended the stream, whether the final chunk before `[DONE]` carried `usage` (checked on C1 to C3), and any `error` object in the stream or the body. `max_tokens` is sent (256 for C1 and C4, 512 for C2, 1024 for C3) because some servers have no limit by default; a server that rejects it will show up as a 4xx on C1.

### Stop rules

The same as the Messages mode: a 3xx (never followed), 401, 403 or 429 stops the run, as does a 400 whose error `type` names a gateway session policy. Anything else, including C4's 404, does not. What was collected is written before the probe exits. The security rules above hold too: the key is redacted everywhere, no file that contains it is written, server-derived text is sanitised and `Set-Cookie` is dropped from saved headers.

### Output

Each run writes the same files per scenario as the Messages mode (`.request.json`, `.sse`, `.headers.json`, `.status`, `.session`), plus `summary.json` and `SUMMARY.md`. `summary.json` records `"api": "openai-chat"`, the `name`, the base URL host (`base_host`), the auth mode, or `"none"` when no key was sent, and `model_dirs` (each exact model name with its directory name); never the key. Its per-scenario entries carry `finish_reason`, `text_len`, `tool_calls` (name, argument length, `arguments_valid_json`), `reasoning`, `usage_at_end` and `error`. A status shown as `200*` in `SUMMARY.md` is a 200 whose stream carried an error, ended without `[DONE]`, or was not a stream.

### Re-recording each target

Dry-run first to see the plan; add `-run` to record. Look through `SUMMARY.md` and the files for anything that should not be committed before you commit them.

**LM Studio.** Load a model in LM Studio and start its server (default `http://127.0.0.1:1234`). No key is needed, and the probe sends no auth header to a loopback host even if `OPENCODE_API_KEY` is set in your shell (it would send one only with `-send-key`). `<model>` is the model's identifier as LM Studio shows it, such as `publisher/model-name`.

```bash
npm run probe -- -run -api openai-chat -name lmstudio -base-url http://127.0.0.1:1234/v1 -models <model loaded in LM Studio>
```

**OpenCode Go chat gateway.** The key is read from the environment, as for the Messages mode. To keep it out of your shell history:

```bash
read -rs OPENCODE_API_KEY && export OPENCODE_API_KEY
npm run probe -- -run -api openai-chat -name opencode-chat -base-url https://opencode.ai/inference/go/v1 -models minimax-m3.1-flash
```

**Ollama.** Its fixtures are constructed from Ollama's documentation, not recorded. See [`testdata/probe/ollama/constructed/README.md`](../../testdata/probe/ollama/constructed/README.md), which also says how to replace them with a real recording.

## Troubleshooting

### `no API key set`

```bash
read -rs OPENCODE_API_KEY && export OPENCODE_API_KEY
npm run probe -- -run
```

This avoids leaving the key in your shell history.

### `probe stopped: received 401 response`

Your API key is invalid or expired. Regenerate it from your OpenCode Go account.

**401 `Missing API key` → try `-auth bearer`.** The endpoint wants the key in a header it did not receive. The default `x-api-key` was an inference (OpenCode's docs name `@ai-sdk/anthropic` for this endpoint, which sends `x-api-key`); live runs on 2026-10-22 succeeded with `x-api-key`. The 2026-10-02 run sent `Authorization: Bearer` and got a 401 `Missing API key` on the first Messages request (`GET /models` returned 200). Re-run with the other mode:

```bash
npm run probe -- -run -auth bearer
```

### `probe stopped: received 400 response ... gateway error type MissingSessionID`

**400 `MissingSessionID` → headers not sent.** The gateway wants `x-opencode-session` (and a non-generic `User-Agent`) and did not get them. The probe sends both on every request, so seeing this again means the headers were removed or altered, for example by a proxy or a code change. The probe stops after the first such response rather than send the rest of the plan. The saved `.request.json`, `.sse` and `.session` files for that scenario show what was sent and returned; see Identity headers.

### `probe stopped: received 429 response`

Your subscription's usage limit (5-hour or weekly) has been reached. Wait for the limit window to reset, or upgrade your plan.

### Redirects in output

If a response status is 3xx, the probe stops and records the redirect. This is a network or infrastructure issue, not the probe. The terminal output shows only the host of the `Location`; the full header is in `_global/S0-models.headers.json` (see Security item 7).
