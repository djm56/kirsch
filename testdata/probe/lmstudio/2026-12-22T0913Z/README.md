# LM Studio chat recording, 2026-12-22

These files were RECORDED from a live LM Studio server by `kirsch-probe` in Chat Completions mode. They are not constructed.

- Date: 2026-12-22 (run started 09:13 UTC; `summary.json` is stamped 09:14:46Z).
- Server: LM Studio, `http://127.0.0.1:1234/v1` (loopback).
- Model: `qwen/qwen3.5-9b`. Its results are in `qwen_qwen3.5-9b/`.
- Auth: none. The probe sends no auth header to a loopback host.
- Command:

  ```bash
  npm run probe -- -run -api openai-chat -name lmstudio -base-url http://127.0.0.1:1234/v1 -models 'qwen/qwen3.5-9b'
  ```

`_global/C0-models.*` is the `GET /v1/models` answer. It lists `qwen/qwen3.5-9b` and `text-embedding-nomic-embed-text-v1.5`.

## What each scenario shows

All four scenarios returned 200, and every stream ended with `data: [DONE]`. Figures are from `summary.json`.

- `C1-text`: `finish_reason` `stop`. Reasoning arrives as `reasoning_content` (581 characters), then 6 characters of text. Usage arrives in a final chunk (`usage_at_end` true): 17 prompt, 149 completion (145 of them reasoning, in `completion_tokens_details.reasoning_tokens`), 166 total.
- `C2-tool-call`: `finish_reason` `tool_calls`. One call to `read_file` at index 0, with arguments of 20 characters that are valid JSON once joined. The call `id` is a bare number string (`806930231`), not a `call_` form. Reasoning arrives as `reasoning_content`, and 2 characters of text arrive. Usage arrives at the end.
- `C3-reasoning`: `finish_reason` `stop`. Reasoning arrives as `reasoning_content` (1029 characters), then 5 characters of text. Usage arrives at the end (440 completion tokens, 434 of them reasoning).
- `C4-error`: see below.

## C4-error: LM Studio gives no error for an unknown model

`C4-error.request.json` asks for the model `kirsch-probe-no-such-model`. The server did not refuse it. `C4-error.status` is `200`, and `C4-error.sse` is a normal stream: every chunk names the loaded model `qwen/qwen3.5-9b`, not the requested one, and the string `no-such-model` appears nowhere in the response. The stream is all reasoning (`reasoning_content`, 1064 characters, 256 reasoning tokens) with no text, because it hit the request's `max_tokens` of 256. It ends with `finish_reason` `length`, a usage chunk, and `data: [DONE]`.

So LM Studio returns 200 and answers from the loaded model for an unknown model id. This recording has no error response. The only recorded error response in this milestone (HTTP 400, JSON body, before any stream) is OpenCode Go's, in `testdata/probe/opencode-chat/`.
