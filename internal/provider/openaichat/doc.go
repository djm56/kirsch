// Package openaichat translates between the neutral internal/provider types and
// the OpenAI Chat Completions wire format.
//
// It is the Chat Completions wire adapter shared by every endpoint that speaks
// that format (ADR 0011): OpenCode Go, LM Studio, Ollama and the like. The
// package also holds the single-attempt HTTP client (client.go): it sets the
// request headers, sends the API key as a Bearer token, refuses redirects so the
// key is never resent to another host, and fails a request that receives no
// bytes for the idle timeout. There are no retries. Server error text is made
// safe to display, and the key is never shown. Reasoning the model streams
// (reasoning_content, or <think> tags in the text) is decoded to thinking blocks
// and is never sent back (O33).
package openaichat
