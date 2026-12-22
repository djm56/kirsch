// Package openaichat translates between the neutral internal/provider types and
// the OpenAI Chat Completions wire format.
//
// It is the Chat Completions wire adapter shared by every endpoint that speaks
// that format (ADR 0011): OpenCode Go, LM Studio, Ollama and the like. HTTP
// handling, headers, retries, and key handling live elsewhere. Reasoning the
// model streams (reasoning_content, or <think> tags in the text) is decoded to
// thinking blocks and is never sent back (O33).
package openaichat
