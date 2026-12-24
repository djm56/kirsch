# Providers and models

Kirsch sends model requests to a **provider endpoint**. This page explains what an
endpoint is, how the model catalog works, which endpoint plays each role, and how
you switch models during a session.

> **What this page covers.** Endpoints, the two wire formats and what each request
> looks like, the model catalog, the three roles and the fallback list, `/model`
> switching, recipes for LM Studio, Ollama (not yet checked against a live server)
> and a Chat-format gateway, offline mode, and the data-flow notice for each host.
> Every key is listed in [Configuration](configuration.md#key-reference). This page
> does not repeat that reference.

Kirsch speaks two wire formats. Each endpoint picks one with its `api` key:

- **`anthropic-messages`** is the Anthropic Messages format. It is the default, and
  the two built-in endpoints use it.
- **`openai-chat`** is OpenAI Chat Completions, which LM Studio, Ollama (not yet
  checked against a live server; see below) and many gateways serve.

The choice is made per endpoint, so one config can hold endpoints of both formats.
The decision is in [ADR 0011](../plan/adr/0011-wire-format-adapters.md). What each
format sends is described in [The Messages request](#the-messages-request) and
[The Chat Completions request](#the-chat-completions-request).

---

## Endpoints

An endpoint is a named block under `[provider]`. It tells Kirsch where to send
requests, which key to use, and which model to name. Two endpoints ship built in:
`opencode`, which is the default, and `anthropic`. Their base URLs, key variables and
default models are in the
[`[provider]` key reference](configuration.md#provider). You can change any field in
your global config.

You can also define your own endpoint under a name of your choice. It must set
`base_url`, `auth` and `model`, because nothing is inherited. It must also set
`api_key_env`, unless `auth` is `none`. `api` is optional and defaults to
`anthropic-messages`. This example is a local server that needs no key and speaks
the Messages format:

```toml
# ~/.config/kirsch/config.toml
[provider.local]
base_url = "http://localhost:8080/v1"
auth = "none"
model = "my-model"
```

Most local servers speak Chat Completions instead. See
[Local servers and gateways](#local-servers-and-gateways) for those.

An endpoint's fields are:

- **`api`**: the wire format, `anthropic-messages` or `openai-chat`. See above.
- **`base_url`**: the address Kirsch sends requests to. Kirsch appends a path to
  it, and the path depends on `api`: `/messages` for `anthropic-messages` and
  `/chat/completions` for `openai-chat`. The rules for the URL are in the
  [key reference](configuration.md#provider).
- **`auth`**: `x-api-key` sends the key in an `x-api-key` header. `bearer` sends it
  as `Authorization: Bearer`. `none` sends no key and no auth header, and is
  allowed for any `base_url` and `api`. An `openai-chat` endpoint cannot use
  `x-api-key`: Kirsch refuses that at load and names the endpoint.
- **`discover`**: `true` lets Kirsch ask the server which models it serves. It is
  allowed only when `api` is `openai-chat`. See
  [Discovered models](#discovered-models).
- **`api_key_env`**: the name of the environment variable that holds the key. Keys
  are never read from a config file. Where Kirsch looks for the key is in
  [Secrets](configuration.md#secrets). It is required unless `auth` is `none`;
  with `none` it is optional and ignored, and Kirsch reads no key for the endpoint.
- **`model`**: the model id named in every request to this endpoint.

Kirsch checks every endpoint in the file at startup, including the ones you are not
using. A malformed endpoint stops startup. The full key reference is in
[Configuration](configuration.md#provider).

### Where a project file stands

A project's `.kirsch/config.toml` cannot define, choose or change an endpoint: the
endpoint keys under `[provider]`, and `provider.default`, are ignored in a project
file, and Kirsch warns about each key it ignored. A project file may set two limits
under `[provider]`, `provider.retry_attempts` and `provider.request_timeout_seconds`,
under the rules in [Tunable limits](configuration.md#tunable-limits). See also
[What the project file may set](configuration.md#what-the-project-file-may-set).

---

## The model catalog

The catalog holds facts about each model: its context window, its output limit and
its pricing. Kirsch uses those facts to size requests and to show cost.

- **The snapshot.** Kirsch embeds a copy of the catalog, `internal/model/models.toml`,
  in the binary. Run `kirsch models` to see the rows in effect.
- **Your file.** `~/.config/kirsch/models.toml` (or `$XDG_CONFIG_HOME/kirsch/models.toml`)
  adds rows or replaces them. A row with the same `id` as a built-in row replaces the
  whole built-in row, its compat flags included, so a row for a model that has a
  flag must repeat it (see [Compat flags](configuration.md#compat-flags)). A row
  with a new `id` is added.
- **A model not in the catalog.** Kirsch still works, but it treats the model with
  caution. The exact figures are in
  [the catalog section of Configuration](configuration.md#the-model-catalog). In
  short:
  - **A smaller window and output limit.** The context window is capped at 128,000
    tokens and the output limit is 16,384 tokens. These figures size the request
    budget and decide when compaction starts, so a model with a larger real window
    is compacted sooner than it needs to be.
  - **An unknown cost.** The cost shows as `$?`.
  - **No spending cap.** The session spending cap, `session.max_cost_usd`, is not
    applied to a model whose pricing is unknown, so a turn on it is never refused
    for cost. `/status` shows `cap not applied — cost unknown`. See
    [`[session]`](configuration.md#session).

  Add a row to give the model real figures. A row priced `per_token` also brings it
  under the cap.

The catalog format, its keys and their validation are in
[Configuration](configuration.md#the-model-catalog). The table of catalog rows
for `kirsch models` is described in [Usage](usage.md#listing-your-models).

### Discovered models

An `openai-chat` endpoint with `discover = true` adds the models its server lists
to that output. `kirsch models` asks the server (`GET <base_url>/models`, 2 second
limit, no redirect, HTTP 200 only) and shows each id other than your configured
`model` as a `(discovered)` row. If the catalog has the id, the row uses the catalog's figures. If it does not,
the row has the fallback figures above and its pricing is `flat` for a server on
your own machine (a loopback `base_url`, such as LM Studio on `127.0.0.1`) and
`unknown` for a remote one. If the server cannot be reached, Kirsch prints one
line to stderr and still lists your configured rows. An endpoint that needs a key
and has none is not asked, and gets one stderr line saying so. Ids that are too
long (over 256 bytes) or hold a space or a control character are left out, with one
stderr line that gives the count. The `/model` picker lists the same discovered ids
and switches the main role to the one you choose; see
[Switching model mid-session](usage.md#switching-model-mid-session). In
[offline mode](#offline-mode) only loopback endpoints are asked.

---

## Roles

A role is a job that sends a request. Kirsch has three roles, each set by one key
under `[models]`. Each value is the name of an endpoint.

| Role | Key | Sends | When it is unset |
|---|---|---|---|
| `main` | `models.main` | Every model turn | `provider.default` |
| `compact` | `models.compact` | The summary request of a compaction, with exceptions (see below) | The main endpoint in effect |
| `quick` | `models.quick` | Nothing of its own. A profile whose role is `quick` runs its main role here | The main endpoint |

The main endpoint is chosen in this order:

1. `/model` or `--model`, for the session or the run. The config file is not changed.
2. The `quick` endpoint, when the active agent profile's role is `quick`. That is
   `models.quick`, or the endpoint from steps 3 and 4 when `models.quick` is not set.
3. `models.main`, when it is set.
4. `provider.default`, when `models.main` is not set.

When `models.main` and `provider.default` are both set and name different endpoints,
`models.main` wins. `kirsch doctor` shows a warning that names both.

A compaction sends its summary request to the `compact` endpoint, with that
endpoint's model. It goes to the main endpoint instead, with a notice in the
transcript, when the `compact` endpoint cannot be used (for example, it needs an
API key and has none) or when the summary request does not fit the `compact`
model's context window.
A separate `compact` endpoint has no fallback. If its call fails, the compaction
fails. See [Compaction](usage.md#compaction).

The `quick` role does not send a request by itself. An agent profile whose role is
`quick` runs its main role on the `quick` endpoint. See
[Agent profiles](usage.md#agent-profiles).

Every role name must point at an endpoint that exists. Kirsch checks this at
startup and names the key that is wrong, for example `models.compact = "nope"`.

### Fallback

`models.fallback` is an ordered list of endpoint names. It is not a role. Kirsch
uses it only when a request to the main endpoint fails before any reply text or
tool call has arrived. It sends the request once more to the first listed endpoint
whose key is set, or that needs none (`auth = "none"`). It never picks a fallback
by its own choice.

The rules for the entries are in the
[`[models]` key reference](configuration.md#models). The behaviour is described in
[When the main endpoint fails](usage.md#when-the-main-endpoint-fails).

---

## Switching model during a session

`/model` opens a list of the endpoints whose key is set, and of those that need
none (`auth = "none"`), one row each, as `endpoint/model`. An endpoint with
`discover = true` also gets one `(discovered)` row for each other model its server
lists. Choose a row and press Enter. The switch lasts for the rest of the
run, including after `/new`. The change is written to the session file as a
`model_changed` line. It is not written to the config file.

On `kirsch resume`, Kirsch restores the last choice when that endpoint still exists
and has its key set (or needs none). The full behaviour is in
[Switching model mid-session](usage.md#switching-model-mid-session).

`--model` does the same at start-up. It takes an endpoint name, or `endpoint/model`
where the model is the one that endpoint is configured with.

---

## Data flow

Each endpoint sends your prompts and the file contents the agent reads to a server.
Which server depends on the endpoint.

- **`anthropic`** sends them to Anthropic's API.
- **An endpoint on an OpenCode host** sends them to OpenCode's gateway and to whoever
  hosts the chosen model, not to Anthropic. An endpoint is on an OpenCode host when
  it is named `opencode`, or when its `base_url` host is `opencode.ai` or a subdomain
  of it, whatever its name and whatever its `api`.
- **An endpoint on this machine** (a loopback `base_url`, such as LM Studio or Ollama
  on `127.0.0.1`) sends them to the server on your own machine. Kirsch connects to
  nothing else for that endpoint. What that server then does with them is up to
  it. No notice is shown for it.
- **Any other host** gets your prompts and file contents too. Kirsch shows no notice
  for it. Check where that host sends them.

For an OpenCode host, Kirsch shows this notice in `/status` and on the onboarding
screen:

> Using opencode sends prompts and file contents to OpenCode's gateway and to whoever
> hosts the chosen model, not to Anthropic.

The notice covers the endpoint that answers the main role, and the `compact` endpoint
when a summary goes there. It does not cover `models.fallback`. If a fallback entry
names an OpenCode endpoint, a request that falls back can send your prompts to
OpenCode with no notice shown. Check the endpoints in your `models.fallback` list
yourself. Kirsch also sends OpenCode's session header to these hosts. You cannot set
that header in a config file.

---

## The Messages request

Each request is a `POST` to `<base_url>/messages`, in the Anthropic Messages format.
Kirsch sends these headers:

- `anthropic-version: 2023-06-01`
- the key, in `x-api-key` or `Authorization: Bearer`, as `auth` says
- `User-Agent: kirsch/<version>`

Kirsch does not follow HTTP redirects. A 3xx response is an error that names the
status and the new host. Following a redirect would send your key to a host you did
not configure.

Thinking and prompt caching are set per endpoint: see
[`provider.<name>.thinking`](configuration.md#provider) and
[`provider.<name>.prompt_caching`](configuration.md#provider).

---

## The Chat Completions request

An endpoint with `api = "openai-chat"` gets a `POST` to `<base_url>/chat/completions`
(a trailing `/` on `base_url` is dropped first). The body is a streaming request: it
holds the model, the messages and the tools, `stream: true`, and
`stream_options: {"include_usage": true}` so that the server sends its token counts.
The output limit goes in `max_tokens`, or in `max_completion_tokens` when the model's
`max_tokens_field` compat flag says so; never both.

Kirsch sends these headers:

- `Content-Type: application/json` and `Accept: text/event-stream`
- `Authorization: Bearer <key>`, when the endpoint has a key. With `auth = "none"`
  there is no key and no auth header. There is never an `x-api-key` header, and an
  `openai-chat` endpoint with `auth = "x-api-key"` is refused when the config loads.
- `User-Agent: kirsch/<version>`
- `x-opencode-session`, on an OpenCode host only (see [Data flow](#data-flow))

It sends no `anthropic-version` header.

**Redirects.** Kirsch does not follow them. A 3xx response is an error that names
the status and the new host, so your key is never sent to a host you did not
configure. A 2xx reply whose content type is JSON and not an event stream is also an
error: a server that ignored `stream: true` would otherwise answer with one whole
completion.

**One attempt.** The Chat Completions client makes one attempt for each request. A
rate limit, a server error or a dropped connection fails the request at once, and
`provider.retry_attempts` has no effect on it. The stall timeout,
`provider.request_timeout_seconds`, does apply: see
[Configuration](configuration.md#provider).

**Reasoning.** Kirsch shows a model's reasoning as thinking. It reads it from three
places:

- `delta.reasoning_content`, which LM Studio and OpenCode Go send in their recordings.
- `delta.reasoning`, the field vLLM documents. No recording shows it. When a chunk
  carries both fields, `reasoning_content` is used and the other is ignored.
- A `<think>...</think>` block written into the reply text. Kirsch looks for this tag
  only at the start of the reply: a `<think>` that comes first opens a block, and
  `</think>` closes it. Only space, tab, carriage return and line feed count as
  leading whitespace, and at most 256 bytes of it may come before the `<think>`. Within
  that, the whitespace and the tag text are never shown. A `<think>` after any other
  character, or after more than 256 bytes of that whitespace, is plain text and its tag
  is shown. A `<think>` or `</think>` anywhere else is plain text, and so is a
  `</think>` with no opening tag. Kirsch holds back the start of a reply only while it
  could still turn out to be `<think>` split across chunks. If more than 256 bytes of
  whitespace come before any other text, Kirsch stops waiting and shows that whitespace
  as text.

Thinking is never sent back. When Kirsch builds the next request, it drops every
thinking block from the conversation, text and all. Thinking made by an `openai-chat`
endpoint is also dropped if the conversation later moves to a Messages endpoint,
because that format has no way to check it.

**Usage.** The token counts come from the last usage object in the stream, which
servers normally send in a final chunk after the finish reason. The stream is
complete at `data: [DONE]`, or at the end of the connection when a finish reason has
already arrived. A stream that ends with neither fails with `stream ended early`.
`prompt_tokens` includes cached tokens, and Kirsch splits them out: the input count
is `prompt_tokens` less `prompt_tokens_details.cached_tokens`, and the cached tokens
count as cache reads. Chat Completions has no cache-write figure, so that count stays
at 0.

**Thinking and prompt caching are not sent.** The `thinking` and `prompt_caching`
keys do nothing on an `openai-chat` endpoint: the request has no field for either,
and the cache markers on the system blocks are left out. If you set `thinking` to
anything but `off`, or `prompt_caching = true`, Kirsch starts and prints a warning
for each. See [`provider.<name>.thinking`](configuration.md#provider) and
[`provider.<name>.prompt_caching`](configuration.md#provider).

**Compat flags.** Three flags in a model's catalog row change this request:
`no_parallel_tools` (sends `parallel_tool_calls: false` when there are tools),
`strict_tools` (sends `strict: true` on each tool) and `max_tokens_field`. The
`between_tools` flag is for the Messages format and is ignored here. The values,
their checks and the warning about `strict_tools` are in
[Compat flags](configuration.md#compat-flags).

---

## Local servers and gateways

These three recipes each define one `openai-chat` endpoint in your global config,
`~/.config/kirsch/config.toml`, and make it the main role with `[models] main`.
`kirsch --model <endpoint>` does the same for one run. Check what Kirsch loaded with
`kirsch models` and `kirsch doctor`.

Two things hold for all three:

- **No key in the file.** `api_key_env` names an environment variable, and a key is
  never read from a config file. See [Secrets](configuration.md#secrets).
- **The recordings are not your setup.** Each recipe says what was recorded and
  when. The recordings show what a server sent on that day, with that model. They do
  not show that your server, your version or your model behaves the same. Kirsch's
  stream decoder is tested against the recordings. No automated test loads these exact
  config blocks, though tests load similar endpoints.

### LM Studio

```toml
# ~/.config/kirsch/config.toml
[provider.lmstudio]
api = "openai-chat"
base_url = "http://127.0.0.1:1234/v1"
auth = "none"
model = "qwen/qwen3.5-9b"
discover = true

[models]
main = "lmstudio"
```

Start LM Studio's local server and load a model first. `base_url` ends in `/v1`;
Kirsch adds `/chat/completions`. Set `model` to the id LM Studio shows for the model
you loaded. `http` is allowed here because `127.0.0.1` is on this machine. An `http`
`base_url` is accepted only on `localhost` (any case, no trailing dot), an IPv4
address in the `127.x.x.x` range written in full, or `[::1]`; the `base_url` row in the
[key reference](configuration.md#key-reference) has the full rule. Offline mode is
stricter, see [Offline mode](#offline-mode).

With `discover = true`, `kirsch models` and the `/model` picker list the ids the
server reports, as described in [Discovered models](#discovered-models). LM Studio's
list in the recording held a text-embedding model beside the chat model, so a
discovered row is not always one you can chat with.

What was recorded: on 2026-12-22, from a live LM Studio server with
`qwen/qwen3.5-9b`, Kirsch's probe tool made a plain text request, a tool call, a
reasoning request and a request for an unknown model.

- The reasoning arrived as `reasoning_content`, then the answer text.
- Usage came in a final chunk, and each stream ended with `data: [DONE]`.
- The tool call id was a bare number string, not a `call_` form.
- **LM Studio returned HTTP 200 for a model id it does not have.** It answered
  from the model that was loaded and named that model in the reply. So a wrong
  `model` does not produce an error from LM Studio, and Kirsch cannot warn you: the
  reply comes from whatever model is loaded.

A model that is not in the catalog is treated with caution: a smaller context
window, and an unknown cost. See [The model catalog](#the-model-catalog) for the
figures, and add a row with `pricing = "flat"` and the real window to your
`models.toml` to change that.

### Ollama

```toml
# ~/.config/kirsch/config.toml
[provider.ollama]
api = "openai-chat"
base_url = "http://127.0.0.1:11434/v1"
auth = "none"
model = "qwen3:8b"

[models]
main = "ollama"
```

Start Ollama and pull the model first, then set `model` to its name. Port `11434` is
Ollama's default.

**Kirsch has not been checked against a live Ollama server.** No Ollama server was
available to record from, so the Ollama files in the repository are built by hand
from Ollama's published documentation. They are partial: they have no reasoning, no
usage in the final chunk, no finish reason and no `data: [DONE]`. They show only that
Kirsch's decoder reads the shapes the documentation describes. Whether Ollama sends
reasoning, token counts or a finish reason on this endpoint, and what its error for
an unknown model looks like, is not confirmed. If a reply seems cut off or a count is
missing, that may be why. `discover` is left off in this recipe for the same reason:
Ollama's model list has not been checked either.

### A Chat-format gateway: OpenCode Go

```toml
# ~/.config/kirsch/config.toml
[provider.opencode-chat]
api = "openai-chat"
base_url = "https://opencode.ai/inference/go/v1"
auth = "bearer"
api_key_env = "OPENCODE_API_KEY"
model = "minimax-m3.1-flash"

[models]
main = "opencode-chat"
```

`OPENCODE_API_KEY` is the variable the built-in `opencode` endpoint reads, so one key
serves both. Kirsch also reads `KIRSCH_OPENCODE_API_KEY` first when it is set; see
[Secrets](configuration.md#secrets). The gateway serves `minimax-m3.1-flash` on its
Chat Completions path, not on the Messages path the built-in `opencode` endpoint
uses. The catalog has a row for it, marked `unverified`.

This host is on `opencode.ai`, so the data-flow rule for OpenCode applies whatever
the endpoint is called. Kirsch sends `x-opencode-session` with each request, and it
shows the notice in [Data flow](#data-flow) in `/status` and on the onboarding screen
when this endpoint is the main role.

What was recorded: on 2026-12-22, from the live gateway with `minimax-m3.1-flash`.
Reasoning arrived as `reasoning_content` in two of the three successful streams, usage
came in a final chunk with an empty `choices` list, and each stream ended with
`data: [DONE]`. The request for an unknown model got HTTP 400 and a JSON body with an
`error` object, not a stream.

### What is and is not confirmed

None of the three recipes has been run end to end yet. Each has been checked against
the config code and the recordings above, and against nothing else.

---

## Offline mode

Offline mode makes Kirsch call only endpoints on this machine. Turn it on with
`provider.offline = true` in the global config file, or with `kirsch --offline` for
one run. The flag can turn it on and never off. A project file cannot set it: its
value is ignored with a warning. The key rows are in
[Configuration](configuration.md#provider), the flag is in [Usage](usage.md#starting-it),
and [Configuration](configuration.md#offline-mode) has a full example. This section
says what it does.

**Which endpoints count as on this machine.** An endpoint is allowed when its
`base_url` host is the name `localhost` in lowercase, an IPv4 address in `127.0.0.0/8`
or `::1`. `LOCALHOST` is refused even though it is the same machine, because Go's
proxy handling exempts only the lowercase name, so a proxy could take a request sent
to the other spelling. Kirsch judges the text of the URL. It resolves nothing for that
check.

**Where it refuses.**

- **At start.** Kirsch stops, naming the setting and the endpoint, when `--model`
  (or, without `--model`, the main: `[models].main`, else `[provider].default`),
  `[models].compact`, `[models].quick` or a `[models].fallback` entry names a refused
  endpoint. The built-in default endpoint is `opencode`, which is remote, so set the
  main to a loopback endpoint or pass `--model`. With `--model` given, the configured
  main is not checked, because the `--model` endpoint stays the main for the whole run.
  The other roles are checked either way.
- **`/model`.** The list leaves refused endpoints out, and asking for one by name is
  refused.
- **Discovery.** `kirsch models` and `/model` ask only allowed endpoints for their
  models. A refused endpoint is skipped with no message, and `kirsch models` still
  lists its configured row.
- **Fallback and compaction.** These are checked at start, as above. As a second
  safeguard, a refused fallback entry is skipped at run time, and a refused
  `compact` endpoint is not used: the summary goes to the main endpoint instead.
- **Resume and profiles.** A resumed session whose log names a refused endpoint does
  not go back to it: Kirsch keeps the main and shows a notice. Switching to an agent
  profile whose `quick` endpoint is refused is itself refused.
- **Last guard.** Kirsch builds no provider client for a refused endpoint, so no
  request can reach one by another path.

**The network guard.** Behind the text check, Kirsch's own model requests and model
discovery use a connection that never reads `HTTP_PROXY`, `HTTPS_PROXY` or
`ALL_PROXY`, and that refuses to connect to any address that is not loopback. It
checks the address the name resolves to, just before connecting, so a name that
resolves to a remote host is refused and nothing is sent. The error reads
`offline: refusing to connect to <address> (not a loopback address)`.

**Where you see it.** The status bar shows the word `offline` while the mode is on,
and never drops it when the bar is short. `kirsch doctor` prints an `offline` line
that lists each endpoint as allowed or refused, makes no network call, and is a fail
or a warning when the config would stop the start. `kirsch doctor --offline` shows
that line as if the flag were given. The line's wording is in
[Troubleshooting](troubleshooting.md#offline).

**What it does not cover.** Offline mode covers Kirsch's own model calls and model
discovery. A command you approve for `run_command` runs as you do and can still use
the network.

---

## Related

- [Configuration](configuration.md): every key, the catalog format and the secrets rules.
- [Usage](usage.md): `--model`, `--offline`, `/model`, compaction and fallback.
- [How it works](how-it-works.md): where the provider sits in the whole program.
- [Troubleshooting](troubleshooting.md): the `offline` line of `kirsch doctor`.
- The decisions behind this page: [ADR 0003](../plan/adr/0003-provider-abstraction.md),
  [ADR 0008](../plan/adr/0008-provider-endpoints.md),
  [ADR 0010](../plan/adr/0010-model-catalog-and-roles.md) and
  [ADR 0011](../plan/adr/0011-wire-format-adapters.md).
