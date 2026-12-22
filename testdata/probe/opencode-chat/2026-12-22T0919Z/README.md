# OpenCode Go chat recording, 2026-12-22

These files were RECORDED from the live OpenCode Go gateway by `kirsch-probe` in Chat Completions mode. They are not constructed.

- Date: 2026-12-22 (run started 09:19 UTC; `summary.json` is stamped 09:19:20Z).
- Server: the OpenCode Go gateway, `https://opencode.ai/inference/go/v1`.
- Model: `minimax-m3.1-flash`. Its results are in `minimax-m3.1-flash/`.
- Auth: bearer. The probe sent `Authorization: Bearer <key>`; the key is never written to a file.
- Command:

  ```bash
  npm run probe -- -run -api openai-chat -name opencode-chat -base-url https://opencode.ai/inference/go/v1 -models minimax-m3.1-flash
  ```

`_global/C0-models.*` is the `GET /v1/models` answer. Its `Access-Control-Allow-Headers` header lists the names `Authorization` and `X-Api-Key`. That is the server's own list of header names, not a value.

## What each scenario shows

Figures are from `summary.json`. C1 to C3 returned 200 and ended with `data: [DONE]`.

- `C1-text`: `finish_reason` `stop`. Reasoning arrives as `reasoning_content` (46 characters), then 4 characters of text. Usage arrives in a final chunk that has an empty `choices` list. It carries `prompt_tokens_details.cached_tokens` (128), `completion_tokens_details.reasoning_tokens`, a `cost` field and an `opencode` object (`billing_source`, `list_cost`, `allowance` and a `tokens` breakdown).
- `C2-tool-call`: `finish_reason` `tool_calls`. One call to `read_file` at index 0, with arguments of 20 characters that are valid JSON once joined. The call `id` has a `call_` form. There is no reasoning, and 37 characters of text arrive before the call. Usage arrives at the end.
- `C3-reasoning`: `finish_reason` `stop`. Reasoning arrives as `reasoning_content` (32 characters), then 3 characters of text. Usage arrives at the end.
- `C4-error`: see below.

## C4-error: the unknown-model error

`C4-error.request.json` asks for the model `kirsch-probe-no-such-model`. `C4-error.status` is `400`. The probe saves the response body in `C4-error.sse`. It is one JSON object, not an event stream: there is no `data:` prefix, no `[DONE]` and no chunk. Its shape is:

```json
{"error":{"type":"server_error","message":"Model kirsch-probe-no-such-model isn't included in OpenCode Go. See the models it includes at https://opencode.ai/console/go."}}
```

So the error is an `error` object holding a `type` and a `message`. The `type` is `server_error` even though the status is 400, so `type` should not be read as a status class. The response `Content-Type` is `application/json`, not `text/event-stream` (`C4-error.headers.json`). `summary.json` records `done` false and no usage.

This is the only recorded error response of Milestone 7 (HTTP 400, JSON body, before any stream). No recording in m7-d1 shows a mid-stream SSE error event. LM Studio gives no error for an unknown model (see `testdata/probe/lmstudio/`).
