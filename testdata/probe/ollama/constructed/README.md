These files are CONSTRUCTED from Ollama's published documentation. They were not recorded from a server.

They stand in for a recorded Ollama run (milestone 7, m7-d1), because no Ollama server was available to record one. Treat every detail as a documented or assumed shape, never as observed behaviour. The precedent is `cmd/kirsch-probe/testdata/constructed_redacted_cache.sse`.

## Layout

Chat mode writes each model's results to a directory named by its model name, with every character other than ASCII letters, digits, `.`, `-` and `_` turned into `_` (`chatModelDirs`). So `qwen3:8b` is `qwen3_8b/`. The files use the same names chat mode writes:

- `qwen3_8b/C1-text.sse`: two content chunks.
- `qwen3_8b/C2-tool-call.sse`: one chunk carrying a whole tool call.
- `qwen3_8b/C3-reasoning.sse`: one content chunk and no reasoning (see Unverified).
- `qwen3_8b/C4-error.status` and `qwen3_8b/C4-error.sse`: a 404 and a JSON error body. As in a real run, the body is saved in the `.sse` file.

No `.request.json`, `.headers.json` or `.session` file is given: the docs say nothing a request or header file could be built from. A line starting with `:` in a `.sse` file is an SSE comment; the parser ignores it.

## Sources

All read on 2026-12-22.

- https://docs.ollama.com/api/openai-compatibility (the OpenAI compatibility page; the old `docs/openai.md` in the Ollama repository now returns 404)
- https://docs.ollama.com/capabilities/streaming
- https://docs.ollama.com/capabilities/tool-calling
- https://docs.ollama.com/capabilities/thinking
- https://docs.ollama.com/api/errors
- https://ollama.com/blog/streaming-tool
- https://ollama.com/blog/openai-compatibility

## What each file takes from the docs

- All files: `/v1/chat/completions` supports streaming, tools and `stream_options.include_usage`; the endpoint is described as OpenAI-compatible. The chunk envelope (`object`, `model`, `choices[].delta`) is the OpenAI Chat Completions shape. Ollama's docs do not show a chunk, so this is assumed from that compatibility claim.
- `C1-text.sse`: text arrives as `content` in each chunk (streaming page: "Each chunk includes the `content`").
- `C2-tool-call.sse`: the tool call arrives complete in one chunk, with its name and all its arguments (streaming tool-calling blog: the arguments "come as one complete object in that same chunk"). The name `get_current_weather` and the arguments `{"format":"celsius","location":"Toronto"}` are that blog's example. The docs show the arguments as a JSON object on Ollama's native API; here they are a JSON-encoded string, as the OpenAI shape requires and as the parser reads. That conversion is assumed.
- `C3-reasoning.sse`: nothing about reasoning on this endpoint. The docs name only `reasoning_effort` and `reasoning.effort` as request controls, and, on the native API, a `thinking` field. See Unverified.
- `C4-error.status`: the errors page lists 404 as a documented status code. That it is the code for an unknown model is assumed.
- `C4-error.sse`: the errors page says OpenAI-compatible endpoints "generally return structured objects with `error.message` and `error.type`". The body has that shape. Its values are marked `PLACEHOLDER`.

## Unverified

None of these is shown by the docs, so each is left out or marked:

- Whether the chunk envelope is exactly OpenAI's, and any envelope fields beyond `object` and `model` (`id`, `created`, `system_fingerprint`).
- Whether a stream ends with `data: [DONE]`. No file has one, so the parser sees `Done` false.
- The `finish_reason` of any chunk, including `stop` and `tool_calls`. No file has one.
- Whether usage arrives in a final chunk when `stream_options.include_usage` is set, and its shape. No file has usage.
- How reasoning arrives on `/v1/chat/completions`: as `reasoning`, as `reasoning_content`, as `<think>` in the content, or not at all. `C3-reasoning.sse` therefore carries none; it shows only that a stream without a reasoning field parses as `none`.
- How tool-call arguments are split across chunks on this endpoint, and whether a tool call carries an `id` (none is given) or a `role` or empty `content` beside it.
- The exact error body for an unknown model: its status, whether `error` is a string or an object, and its `message` and `type` text.
- Mid-stream errors on this endpoint. The errors page says only that these streams "use their own error event formats".
- The text of the model's answers. The words in `C1-text.sse` and `C3-reasoning.sse` are placeholders.

## Replacing them with a real recording

Start Ollama (it listens on loopback, port 11434) and pull the model. No key is needed, and the probe sends no auth header to a loopback host.

```bash
npm run probe -- -run -api openai-chat -name ollama -base-url http://127.0.0.1:11434/v1 -models <model>
```

The run writes the same files under its output directory, in a directory named for the model. Replace the files here with the recorded ones, delete the "constructed" wording, update the test `TestOllamaConstructedFixtures` in `cmd/kirsch-probe/chat_test.go` to what was recorded, and look through the files before committing them.
