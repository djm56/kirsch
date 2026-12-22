# Chat Completions Probe Results (name: lmstudio, auth: none)

| Model | C1 | C2 | C3 | C4 |
|-------|----|----|----|----|
| qwen/qwen3.5-9b | 200 | 200 | 200 | 200 |

| Model | Scenario | finish_reason | text_len | tool calls | reasoning | usage at end |
|-------|----------|---------------|----------|------------|-----------|--------------|
| qwen/qwen3.5-9b | C1-text | stop | 6 | 0 | reasoning_content | true |
| qwen/qwen3.5-9b | C2-tool-call | tool_calls | 2 | 1 | reasoning_content | true |
| qwen/qwen3.5-9b | C3-reasoning | stop | 5 | 0 | reasoning_content | true |
