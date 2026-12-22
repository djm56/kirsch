# Chat Completions Probe Results (name: opencode-chat, auth: bearer)

| Model | C1 | C2 | C3 | C4 |
|-------|----|----|----|----|
| minimax-m3.1-flash | 200 | 200 | 200 | 400 |

| Model | Scenario | finish_reason | text_len | tool calls | reasoning | usage at end |
|-------|----------|---------------|----------|------------|-----------|--------------|
| minimax-m3.1-flash | C1-text | stop | 4 | 0 | reasoning_content | true |
| minimax-m3.1-flash | C2-tool-call | tool_calls | 37 | 1 | none | true |
| minimax-m3.1-flash | C3-reasoning | stop | 3 | 0 | reasoning_content | true |
