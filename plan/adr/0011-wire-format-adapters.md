# ADR 0011 — Wire-format adapters

- **Status:** Accepted (2026-12-22)
- **Date:** 2026-10-30
- **Deciders:** Project owner (the operator), via the build plan (filed 2026-10-30); accepted by the operator on 2026-12-22 (mission 2026-12-22-kirsch-m7-sprint-0)

## Context

Kirsch speaks one wire format today, the Anthropic Messages format, and ADR 0008 keeps one adapter for it. The built-in endpoints `opencode` and `anthropic` use that format. ADR 0008 treats the endpoint as configuration and the adapter as code.

The build plan (`plan/build-plan-v0.2-v0.6.md`) needs a second format. Its amendment A6 is filed here as ADR 0011. The build plan proposed this number as 0010; it was renumbered because 0009 was already taken (see ADR 0010 for the same renumbering on the catalog).

The inputs are these sections of the build plan:

- **Plan amendments and new ADRs**, row A6: one adapter package per `api` value, each translating to and from the neutral types. Per-model `compat` flags replace code branches. Thinking from Chat-format servers is decoded, shown, and never echoed.
- **Plan amendments and new ADRs**, row A3: the `api` key on `[provider.endpoints.<name>]`. The value `anthropic-messages` is the default. The value `openai-chat` arrives from M7.
- **Decisions already taken**, "Wire formats in order": Anthropic Messages (have); OpenAI Chat Completions (M7); OpenAI Responses only when a wanted model needs it. No Google format, no Bedrock or Vertex signing, and no OAuth device-flow logins.
- **Operator decisions**, O33: reasoning content from Chat-format servers is decoded to `BlockThinking`, shown dimmed, and never echoed back.
- **Milestone 7**, rows m7-d1, m7-d2, m7-d3 and m7-d5: recorded Chat-format fixtures, the `openai-chat` encode and decode, an adapter registry, and compat flags.

## Decision

Once this ADR is accepted, Kirsch adopts the following.

1. **One adapter package per `api` value.** Each adapter translates to and from the neutral types defined under ADR 0010. The adapter is selected by the `api` key. An unknown value fails at config load. The built-in endpoints keep `anthropic-messages`.
2. **Compat flags replace branches.** Per-model differences are rows in `models.toml`, under a `compat` table. The planned flags are `no_between_tools`, `no_parallel_tools`, `max_tokens_field` and `strict_tools`. The Haiku `between_tools` rejection becomes a compat row, not a code branch.
3. **Thinking from Chat-format servers is shown, never echoed.** Reasoning content, whether sent as `reasoning_content` or inside `<think>` tags, decodes to `BlockThinking`. It is displayed dimmed and is not sent back in later requests (O33).
4. **Responses format is deferred.** OpenAI Responses is added only when a wanted model needs it. This ADR does not add it.

## Consequences

**Positive**

- A new server that speaks an existing format needs configuration and a catalog row, not a new code path.
- Thinking from other servers cannot leak back into requests, because it is never echoed.

**Negative / risks**

- **Needed by M7, not M6.** Milestone 6 uses only the existing Messages adapter. Milestone 7 waits on this ADR being accepted. *Done 2026-12-22 (mission 2026-12-22-kirsch-m7-sprint-0): this ADR was accepted, and Milestone 7 builds on it.*
- **Fixtures decide the detail.** The Chat-format behaviour is unverified until m7-d1 records real streams from the servers it names. Until then, the decode rules are what the plan says, not what a server does.
- **Compat flag set may grow.** The plan names these flags "at least", so the set may grow. Any further flag is a catalog change, and its test needs a fixture.
- Re-read against the code before the milestone that builds it. M7 builds on the catalog and role types that M6 reshapes.

## Addendum — 2026-12-22 (m7-d5, mission 2026-12-22-kirsch-m7-d5-compat-flags)

This addendum records a change made after the decision above. The original text
is kept as written; where the two disagree, this addendum governs. There is no
change record in the form of the earlier addenda: no plan §11 amendment covers
this addendum, and the amendment log ends at amendment 120. The record is the
operator's decisions D-m7-d5-between-tools-opt-in and D-m7-d5-typed-compat, and
the design choice D-m7-d5-per-wire-effects, 2026-12-22, in *Milestone 7 —
decisions recorded* in `plan/PROGRESS.md`.

**Decision 2, the flag names and the Haiku row.** Decision 2 lists
`no_between_tools` among the planned flags, and says the Haiku `between_tools`
rejection "becomes a compat row". Neither holds as written:

- The flag is the opt-in `between_tools`, not the deny-list `no_between_tools`
  (D-m7-d5-between-tools-opt-in). It is set on the `claude-sonnet-5-5`,
  `claude-opus-5-5` and `claude-fable-5-1` rows. A model without it, an unknown
  one included, gets no thinking field at `off`.
- Haiku gets no row flag. Without `between_tools` it is already sent no thinking
  field at `off`, so there is nothing to opt out of.
- Compat is typed (D-m7-d5-typed-compat): `between_tools`, `no_parallel_tools`
  and `strict_tools` are booleans, and `max_tokens_field` is `"max_tokens"` or
  `"max_completion_tokens"`. An unknown key or a bad value fails at load.

**Per-wire effects** (D-m7-d5-per-wire-effects). Each encoder reads the flags that
mean something on its wire and ignores the others. A model with no compat gets
the request it got before.

| Flag | openai-chat | anthropic-messages |
|---|---|---|
| `between_tools` | not read | at thinking `off`, sends `thinking.type = "between_tools"` and effort `high` |
| `no_parallel_tools` | with tools, `parallel_tool_calls: false` | with tools, `tool_choice: {"type": "auto", "disable_parallel_tool_use": true}` (unverified: no recording confirms it is accepted alongside thinking or by gateway endpoints; forced tool choices are documented as refused with extended thinking, and `auto` is not forced) |
| `strict_tools` | with tools, `strict: true` in each tool's `function` object | no-op: not sent |
| `max_tokens_field` | writes the limit as `max_tokens` or `max_completion_tokens`, never both | no-op: `max_tokens` is always written |

The two `anthropic-messages` no-ops are deliberate. The Messages API's strict
tool use is newer than ADR 0008's verification, and which requests it needs has
not been confirmed, so `strict_tools` is not sent: a named assumption, not a
fact about the API. The Messages API requires `max_tokens`, so `max_tokens_field`
has nothing to choose.

## Addendum — 2026-12-24 (m7-d10, mission 2026-12-24-kirsch-m7-d10-docs)

This addendum records how decision 3 was built. The original text is kept as
written; where the two disagree, this addendum governs. Its change record is
amendment 121 in `plan/spec/kirsch-plan.md` §11.

**Decision 3, thinking from Chat-format servers.** The decision says reasoning
arrives as `reasoning_content` or inside `<think>` tags. The decoder
(`internal/provider/openaichat/decode.go`, `applyDelta` and `settleLead`) reads it
this way:

- Reasoning text is read from `reasoning_content`, then from `reasoning`. The
  second field is the one vLLM documents; no recording in `testdata` shows it, so
  it is read from that documentation alone. When a delta carries both,
  `reasoning_content` wins and `reasoning` is ignored, so the text is not doubled.
- A `<think>` tag is recognised only at the start of the reply: after at most 256
  bytes of space, tab, carriage return or line feed. Past that many bytes of
  leading whitespace, or after any other character, `<think>` is plain text, and so
  is a `</think>` with no opening tag. The tag and the whitespace before it are not
  shown.
- Thinking is never sent back. The encoder (`internal/provider/openaichat/encode.go`,
  `EncodeRequest`) drops thinking blocks whole, and a message left with only
  thinking is omitted. Thinking made by an `openai-chat` endpoint is also not sent
  to a Messages endpoint, for example after `/model`, a fallback or a resume
  (`withoutForeignThinking`, `internal/app/provider_model.go`).
