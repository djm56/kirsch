# Providers and models

Kirsch sends model requests to a **provider endpoint**. This page explains what an
endpoint is, how the model catalog works, which endpoint plays each role, and how
you switch models during a session.

> **What this page covers.** Endpoints, the model catalog, the three roles and the
> fallback list, `/model` switching, and the data-flow notice for each host. Every
> key is listed in [Configuration](configuration.md#key-reference). This page does
> not repeat that reference.

Kirsch speaks one wire format: the **Anthropic Messages** format. Every endpoint
Kirsch can use today must accept requests in that format. Other formats, such as
OpenAI Chat Completions, are planned for a later milestone (see
[ADR 0011](../plan/adr/0011-wire-format-adapters.md), which is proposed and not yet
accepted). They are not available.

---

## Endpoints

An endpoint is a named block under `[provider]`. It tells Kirsch where to send
requests, which key to use, and which model to name. Two endpoints ship built in:

| Endpoint | Base URL | Auth | Key variable | Default model |
|---|---|---|---|---|
| `opencode` (default) | `https://opencode.ai/inference/go/anthropic/v1` | `x-api-key` | `OPENCODE_API_KEY` | `minimax-m3` |
| `anthropic` | `https://api.anthropic.com/v1` | `x-api-key` | `ANTHROPIC_API_KEY` | `claude-sonnet-5-5` |

Both built-in endpoints turn prompt caching on and thinking off. You can change any
field in your global config.

You can also define your own endpoint under a name of your choice. It must set
`base_url`, `auth`, `api_key_env` and `model`, because nothing is inherited:

```toml
# ~/.config/kirsch/config.toml
[provider.local]
base_url = "http://localhost:8080/v1"
auth = "bearer"
api_key_env = "LOCAL_API_KEY"
model = "my-model"
```

An endpoint's fields are:

- **`base_url`**: the address Kirsch sends requests to. Kirsch appends `/messages`
  to it. The URL must use `https`. The one exception is a loopback host written as
  `localhost`, an address in `127.0.0.0/8`, or `[::1]`. A URL with a username or
  password is refused.
- **`auth`**: `x-api-key` sends the key in an `x-api-key` header. `bearer` sends it
  as `Authorization: Bearer`.
- **`api_key_env`**: the name of the environment variable that holds the key. Keys
  are never read from a config file. Kirsch looks for `KIRSCH_` followed by this
  name first, then the name alone.
- **`model`**: the model id named in every request to this endpoint.

Kirsch checks every endpoint in the file at startup, including the ones you are not
using. A malformed endpoint stops startup. The full key reference is in
[Configuration](configuration.md#provider).

### Where a project file stands

A project's `.kirsch/config.toml` cannot define, choose or change an endpoint. A
`[provider]` table in a project file is ignored, and Kirsch warns about the keys it
ignored. See [What the project file may set](configuration.md#what-the-project-file-may-set).

---

## The model catalog

The catalog holds facts about each model: its context window, its output limit and
its pricing. Kirsch uses those facts to size requests and to show cost.

- **The snapshot.** Kirsch embeds a copy of the catalog, `internal/model/models.toml`,
  in the binary. Run `kirsch models` to see the rows in effect.
- **Your file.** `~/.config/kirsch/models.toml` (or `$XDG_CONFIG_HOME/kirsch/models.toml`)
  adds rows or replaces them. A row with the same `id` as a built-in row replaces the
  whole built-in row. A row with a new `id` is added.
- **A model not in the catalog.** Kirsch still works. It gives the model the most
  conservative figures: a context window of at most 128,000 tokens (the smallest
  window among the rows, capped at 128,000), an output limit of 16,384 tokens, and
  pricing shown as unknown (`$?`). Only the cost display is affected. Add a row to
  give the model real figures.

The catalog format, its keys and their validation are in
[Configuration](configuration.md#the-model-catalog). The table of catalog rows
for `kirsch models` is described in [Usage](usage.md#listing-your-models).

---

## Roles

A role is a job that sends a request. Kirsch has three roles, each set by one key
under `[models]`. Each value is the name of an endpoint.

| Role | Key | Sends | When it is unset |
|---|---|---|---|
| `main` | `models.main` | Every model turn | `provider.default` |
| `compact` | `models.compact` | The summary request of a compaction | The main endpoint in effect |
| `quick` | `models.quick` | Nothing of its own. A profile whose role is `quick` runs its main role here | The main endpoint |

The main endpoint is chosen in this order:

1. `/model` or `--model`, for the session or the run. The config file is not changed.
2. `models.main`, when it is set.
3. `provider.default`, when `models.main` is not set.

When `models.main` and `provider.default` are both set and name different endpoints,
`models.main` wins. `kirsch doctor` shows a warning that names both.

A compaction sends its summary request to the `compact` endpoint, with that
endpoint's model. A separate `compact` endpoint has no fallback. If its call fails,
the compaction fails. See [Compaction](usage.md#compaction).

The `quick` role does not send a request by itself. An agent profile whose role is
`quick` runs its main role on the `quick` endpoint. See
[Agent profiles](usage.md#agent-profiles).

Every role name must point at an endpoint that exists. Kirsch checks this at
startup and names the key that is wrong, for example `models.compact = "nope"`.

### Fallback

`models.fallback` is an ordered list of endpoint names. It is not a role. Kirsch
uses it only when a request to the main endpoint fails before any reply text or
tool call has arrived. It sends the request once more to the first listed endpoint
whose key is set. It never picks a fallback by its own choice.

Each entry must exist, must not repeat, and must not be the main endpoint. The
behaviour is described in [When the main endpoint fails](usage.md#when-the-main-endpoint-fails).

---

## Switching model during a session

`/model` opens a list of the endpoints whose key is set, one row each, as
`endpoint/model`. Choose a row and press Enter. The switch lasts for the rest of the
run, including after `/new`. The change is written to the session file as a
`model_changed` line. It is not written to the config file.

On `kirsch resume`, Kirsch restores the last choice when that endpoint still exists
and has its key set. The full behaviour is in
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
  of it, whatever its name.

For an OpenCode host, Kirsch shows this notice in `/status` and on the onboarding
screen:

> Using opencode sends prompts and file contents to OpenCode's gateway and to whoever
> hosts the chosen model, not to Anthropic.

The notice covers the endpoint that answers the main role, and the `compact` endpoint
when a summary goes there. Kirsch also sends OpenCode's session header to these hosts.
You cannot set that header in a config file.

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

## Related

- [Configuration](configuration.md): every key, the catalog format and the secrets rules.
- [Usage](usage.md): `--model`, `/model`, compaction and fallback.
- [How it works](how-it-works.md): where the provider sits in the whole program.
- The decisions behind this page: [ADR 0003](../plan/adr/0003-provider-abstraction.md),
  [ADR 0008](../plan/adr/0008-provider-endpoints.md) and
  [ADR 0010](../plan/adr/0010-model-catalog-and-roles.md).
