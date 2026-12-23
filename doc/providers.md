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
[ADR 0011](../plan/adr/0011-wire-format-adapters.md), which is accepted). The Chat-format
adapter is not built yet and arrives in Milestone 7 (v0.3.0). They are not available.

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
`api_key_env`, unless `auth` is `none`. This example is a local server that needs
no key:

```toml
# ~/.config/kirsch/config.toml
[provider.local]
base_url = "http://localhost:8080/v1"
auth = "none"
model = "my-model"
```

An endpoint's fields are:

- **`base_url`**: the address Kirsch sends requests to. Kirsch appends `/messages`
  to it. The rules for the URL are in the
  [key reference](configuration.md#provider).
- **`auth`**: `x-api-key` sends the key in an `x-api-key` header. `bearer` sends it
  as `Authorization: Bearer`. `none` sends no key and no auth header, and is
  allowed for any `base_url` and `api`.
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

An `openai-chat` endpoint with `discover = true` adds the models its server lists
to that output. `kirsch models` asks the server (`GET <base_url>/models`, 2 second
limit) and shows each id other than your configured `model` as a `(discovered)`
row. If the catalog has the id, the row uses the catalog's figures. If it does not,
the row has the fallback figures above and its pricing is `flat` for a server on
your own machine (a loopback `base_url`, such as LM Studio on `127.0.0.1`) and
`unknown` for a remote one. If the server cannot be reached, Kirsch prints one
line to stderr and still lists your configured rows. The `/model` picker lists the
same discovered ids and switches the main role to the one you choose; see
[Switching model mid-session](usage.md#switching-model-mid-session).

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
  of it, whatever its name.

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

## Related

- [Configuration](configuration.md): every key, the catalog format and the secrets rules.
- [Usage](usage.md): `--model`, `/model`, compaction and fallback.
- [How it works](how-it-works.md): where the provider sits in the whole program.
- The decisions behind this page: [ADR 0003](../plan/adr/0003-provider-abstraction.md),
  [ADR 0008](../plan/adr/0008-provider-endpoints.md) and
  [ADR 0010](../plan/adr/0010-model-catalog-and-roles.md).
