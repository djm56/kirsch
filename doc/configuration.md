# Configuration

Kirsch reads its settings from TOML files. Every setting has a built-in
default, so Kirsch runs with no configuration file at all. This page lists
every key, what it does, and where it may be set.

> **What this page covers.** The config file locations, the order in which
> the layers apply, the key reference, and the rules for secrets. Command-line
> flags set no key on this page except `--budget-usd`, which overrides
> `session.max_cost_usd` for one run. Options such as `--new`, `--debug`, and
> `--workspace` change one run and set no key on this page.

---

## Where the config files live

Kirsch reads a global file and a project file, and an optional model catalog.
Each may be missing; a missing file is not an error.

| Scope | Path | Notes |
|---|---|---|
| Global | `$XDG_CONFIG_HOME/kirsch/config.toml` | Used when `XDG_CONFIG_HOME` is set and not empty. |
| Global | `~/.config/kirsch/config.toml` | Used otherwise. |
| Project | `.kirsch/config.toml` at the workspace root | The workspace is the enclosing Git repository, or the directory named with `--workspace`. |
| Global | `$XDG_CONFIG_HOME/kirsch/models.toml`, else `~/.config/kirsch/models.toml` | Optional. Adds or replaces model rows; see [The model catalog](#the-model-catalog). |
| Global | `commands` folder beside `config.toml` (`$XDG_CONFIG_HOME/kirsch/commands`, else `~/.config/kirsch/commands`) | Optional. Your own slash commands, one `.md` file each; see [Custom slash commands](usage.md#custom-slash-commands). |
| Project | `.kirsch/commands` at the workspace root | Optional. This repository's slash commands, one `.md` file each; see [Custom slash commands](usage.md#custom-slash-commands). |
| Global | `agents` folder beside `config.toml` (`$XDG_CONFIG_HOME/kirsch/agents`, else `~/.config/kirsch/agents`) | Optional. Your own agent profiles, one `.md` file each. A profile applies only when you choose it; see [Agent profiles](usage.md#agent-profiles). |
| Project | `.kirsch/agents` at the workspace root | Optional. This repository's agent profiles, one `.md` file each, held to the ASCII rule; see [Agent profiles](usage.md#agent-profiles). |

The project file is read from the repository you are working in. Read the
[project file rules](#what-the-project-file-may-set) before you rely on it.

## Precedence

Kirsch applies these layers, in this order. Each layer changes only the keys
it sets. Keys that a layer does not mention keep the value from the layer
before it.

1. **Built-in defaults.** The values in the key reference below.
2. **Global file.** Your personal settings.
3. **Project file.** Accepts `context.project_files`, the tightening values in
   `[policy]`, the [tunable limits](#tunable-limits) other than `[ui]`, and
   `policy.allow`, which applies only once you trust the
   project's files (the config, the commands and the agent profiles) exactly as
   they are. Every other key in it is ignored, with a warning that names the key.
   The warning goes to the [debug log](#debug-log). The rules are in
   [What the project file may set](#what-the-project-file-may-set).
4. **Command-line flag.** Only `--budget-usd`, and only for
   `session.max_cost_usd`. It applies to one run, after the files are read, so
   it overrides the value from the global file. No other flag sets a key on
   this page.

The main endpoint is `[models].main` when it is set, and `[provider].default`
when it is not. When both are set and name different endpoints, `[models].main`
wins. See [`[models]`](#models) in the key reference.

Command-line flags are a configuration layer for one key only.
`--budget-usd` sets `session.max_cost_usd` for one run. No other key on this
page can be set from a flag.

## What the project file may set

A project file may set these keys and no others:

- `context.project_files`, with the rules in the [context table](#context).
- `policy.allow`. Its entries apply only after you trust the project's files
  exactly as they are. See
  [Allow entries and project trust](#allow-entries-and-project-trust).
- `policy.deny`. A deny rule can only tighten, so its entries apply without
  trust, in addition to the global ones. See
  [Deny entries](#deny-entries).
- `policy.require_approval_for_patches` and
  `policy.require_approval_for_commands`, taken only when they are `true`. For
  patches, `true` is the level `ask`.
- `policy.allow_session_scoped_grants`, taken only when it is `false`.
- The four patch keys, `policy.patch_approval`, `policy.patch_auto_paths`,
  `policy.patch_ask_paths` and `policy.patch_auto_max_lines`. Each only
  tightens without trust and loosens only after trust. See
  [Patch approval levels](#patch-approval-levels).
- The [tunable limits](#tunable-limits) of `[agent]`, `[compaction]`, `[tools]`
  and `[provider]`, under the rules in that section. `[ui]` is global only.
- `[[hooks]]`, which run only after `kirsch trust` has recorded the project's
  covered files (config, commands and agent profiles) exactly as they are:
  until then a project hook does not run. See [`[[hooks]]`](#hooks).

`policy.deny`, the two `require_approval` keys and `allow_session_scoped_grants` can only tighten the policy, so they need no trust. A
project file may not set `policy.env_passthrough` or
`policy.default_command_timeout_seconds` at all, whatever the value. A value
of the wrong type is ignored too. Each ignored key gets a warning that names
it and says why.

A repository is untrusted input, and a project file overrides the global one,
so a value a project file could set freely, a hostile repository could set.
Kirsch therefore ignores every other key in a project file, in any table, and
names each ignored key in a warning. That warning is written to the
[debug log](#debug-log).

`[models]` is one of those ignored tables. It is global only: a project file
may not choose which endpoint a turn goes to. `[session]` is global only too,
so a project file cannot move the session store or the trust record.
`[verify]` is global only as well: a repository must not choose a command that
Kirsch names as the way to test it. A project file's `[verify]` is ignored with
a warning for the table and one for `verify.test_command`.

The rules for `context.project_files` itself are in the
[context table](#context). In short, each entry must be a relative path
inside the workspace.

A project file that sets a key whose name looks like a credential stops
startup. See [Secrets](#secrets).

## Tunable limits

Fifteen limits are keys you can set. Each has a default equal to the value
Kirsch used before the key existed, and a range. The key reference lists them
under `[agent]`, `[compaction]`, `[tools]`, `[provider]` and `[ui]`.

**Out-of-range values.** A value outside its range is ignored, with a warning
that names the key and the range, and the value from the layer below is kept.
Kirsch never clamps a value to the nearest end of the range. This holds in each
file separately. A value of the wrong type in a project file is ignored the same
way.

**What a project file may do.** A project file is repository content, so it may
make a limit tighter without trust and loosen one only after you trust the
project's files (see [Allow entries and project trust](#allow-entries-and-project-trust)).
Each key follows one of three rules:

- *Lower is tighter.* A project file may set the value at or below the value from
  the layers beneath it without trust, and above it only after trust:
  `agent.max_tool_rounds`, `agent.unknown_tool_retries`, `agent.loop_threshold`,
  `tools.command_output_kib`, `tools.max_command_timeout_seconds`,
  `tools.read_file_default_lines`, `tools.search_max_results`,
  `tools.list_max_entries` and `provider.retry_attempts`.
- *Trust for either direction.* Neither direction is plainly safer, so a project
  file may change the key only after trust: `compaction.trigger_percent`,
  `compaction.keep_recent_turns`, `compaction.min_turns` and
  `provider.request_timeout_seconds`.
- *Global only.* `ui.paste_warn_kib` and `ui.preview_lines`. A project file's
  value is ignored with the warning any key outside the project file's allowed
  set gets.

A project value that is not applied gets a warning that names the key. Until
the files are trusted, the warning also says to run `kirsch trust`.

**Where the warnings appear.** Every warning about a limit is shown as a notice
in the transcript when Kirsch starts, and is also written to the
[debug log](#debug-log). That covers a value outside its range or of the wrong
type, in the global file or the project file, a project value that is not applied,
and a pair that broke. Two warnings about `policy.deny` are shown the same way,
because a dropped deny rule leaves a command unblocked: a refused entry, and a
project `policy.deny` that is not a list of strings, which is dropped whole,
including a list that holds one non-string element. A wrong-type `policy.deny`
in the global file is not a warning: it is a load error, and Kirsch does not
start. A warning about any other config key goes to the debug log only.

**Pairs.** Two rules join keys that can each be in range and still break
Kirsch: `compaction.keep_recent_turns` must be less than `compaction.min_turns`,
and `policy.default_command_timeout_seconds` must not be more than
`tools.max_command_timeout_seconds`. They are checked after the layers are
merged. When they fail, Kirsch finds the highest layer (the project file, then
the global file) that set either key of the pair, ignores that layer's values for
the pair's keys, warns with both key names, and keeps the values from the layer
below. If the pair is still broken, it does the same for the next layer, down to
the built-in values, which always satisfy it.

Example. A global file that lowers a limit, and a project file that tries to
change two:

```toml
# ~/.config/kirsch/config.toml
[agent]
max_tool_rounds = 40
```

```toml
# <workspace>/.kirsch/config.toml
[agent]
max_tool_rounds = 20      # lower: applies at once
loop_threshold = 8        # higher than the default 3: ignored until you trust the project
```

Unknown keys still give a warning and never stop startup. A key whose name looks
like a credential still stops it (see [Secrets](#secrets)).

## Secrets

**API keys are never read from a config file.** Name the environment variable
that holds the key with `api_key_env`, and export that variable in your shell.

```bash
export OPENCODE_API_KEY="..."   # or KIRSCH_OPENCODE_API_KEY, see below
```

Kirsch looks for the key in this order, and an empty value counts as unset:

1. `KIRSCH_` followed by the `api_key_env` name, for example
   `KIRSCH_OPENCODE_API_KEY`.
2. The `api_key_env` name itself, for example `OPENCODE_API_KEY`.

If both are set, the prefixed variable wins without a message. This lets
Kirsch run alongside other tools that use the unprefixed name. The
`/status` command names the variable that supplied the key, never its value.

Kirsch also refuses to start when any config file, global or project,
contains a key whose name looks like a credential. The match is
case-insensitive and looks at the last part of each key's name. `api_key`,
`apikey`, `token`, `secret`, and `password` all count, wherever they appear in
that part. The check covers keys Kirsch does not otherwise recognise, so
`max_tokens` stops startup as well as `api_key` does. Only the last part of a
dotted key is checked, so `provider.x.max_tokens` is checked as `max_tokens`
and stops startup. The error names the key.
The one exception is `api_key_env`, which holds a variable name, not a value.

## Key reference

Keys are written with their full dotted name, as they appear in the file.
`<name>` in an endpoint key stands for the endpoint's name, such as
`opencode`.

### `[provider]`

| Key | Default | Valid values | Scope | What it does |
|---|---|---|---|---|
| `provider.default` | `"opencode"` | The name of an endpoint defined under `[provider]`, built-in or your own | Global | Chooses the endpoint that serves model turns. Startup fails when no endpoint has this name. |
| `provider.offline` | `false` | `true` or `false` | Global only; a project file's value is ignored with a warning | When `true`, Kirsch calls only endpoints on this machine: a `base_url` whose host is `localhost` written in lowercase, in `127.0.0.0/8` or `::1` (a spelling such as `LOCALHOST` is refused). Startup fails, naming the role and the endpoint, when `[models].main` (or `[provider].default`), `compact`, `quick` or a `fallback` entry names any other endpoint. `--offline` turns it on for one run; the flag cannot turn it off. Any other value fails the load. `offline` is a setting, so it cannot be used as an endpoint name: a `[provider.offline]` table fails the load. The built-in `[provider].default` is `opencode`, a remote endpoint, so offline mode needs `[models].main` or `[provider].default` set to a loopback endpoint of your own, or `--model` naming one: with `--model` given, Kirsch does not check the configured main, because the `--model` endpoint stays the main for the whole run. `compact`, `quick` and `fallback` are checked either way. See [Offline mode](#offline-mode) for an example and its limits. |
| `provider.retry_attempts` | `3` | A whole number from `1` to `6` | Global; a project file may lower it, and raise it only after trust | The number of requests one model call may send, the first included, so `3` is two retries. On an `openai-chat` endpoint there is no retry: the client makes one attempt per request and this value is not applied; a failed request there can still go to `models.fallback`. A value outside the range is ignored with a warning. |
| `provider.request_timeout_seconds` | `600` | A whole number from `30` to `3600` | Global; a project file may change it only after trust | How long a model request may go with no bytes arriving before it fails with `no data from the provider for N s`. It covers the wait for the reply to begin and each gap between the pieces of the reply. It is a stall timeout, not a cap on the whole reply: a long reply that keeps arriving is never cut by it. A request that stalls before the reply begins is retried, within `provider.retry_attempts`, like other network failures; one that stalls partway through a reply is not retried. On an `openai-chat` endpoint there is no retry, so a stall before the reply begins fails the request. A value outside the range is ignored with a warning. |

#### Offline mode

Offline mode makes Kirsch call only endpoints on this machine. Turn it on with
`provider.offline = true` in the global config file, or with `kirsch --offline` for
one run. Every role has to be on a loopback endpoint, and the built-in default is
remote, so set the main role yourself. This is a minimal setup:

```toml
# ~/.config/kirsch/config.toml
[provider]
default = "local"
offline = true

[provider.local]
base_url = "http://127.0.0.1:8080/v1"
api = "openai-chat"
auth = "none"
model = "my-model"
```

With that file, `kirsch --offline` and plain `kirsch` both work. Without `default`
(or `[models].main`) pointing at a loopback endpoint, Kirsch stops at start and
names the setting and the endpoint, unless you give `--model`.

`kirsch --offline --model local` works with the built-in default left alone:
`--model` names the main for the whole run, and Kirsch does not check the configured
main when `--model` is given. The configured main never comes into use in that run.
`/agent none`, `/reload`, `/new` and resuming a session keep the `--model` endpoint.
A resumed session whose log names a remote endpoint does not go back to that
endpoint: it stays on the `--model` endpoint. The
`--model` endpoint has to be one offline mode allows, and `compact`, `quick` and
`fallback` still have to be on loopback endpoints: `--model` does not excuse a
remote one of those.

`kirsch doctor` shows an `offline` line that lists each endpoint as allowed or
refused and makes no network call. It fails when `compact`, `quick` or a `fallback`
entry would stop the start. When the only problem is the configured main, the line is
a warning, because `kirsch doctor` has no `--model` flag and cannot tell whether you
will start with one; see [Troubleshooting](troubleshooting.md). `kirsch doctor
--offline` shows the line as if the flag were given. While offline mode is on, the
status bar shows the word `offline`.

Offline mode also guards the connection itself. Kirsch's model requests and model
discovery (`/model` and `kirsch models`) use no proxy, so `HTTP_PROXY`, `HTTPS_PROXY`
and `ALL_PROXY` are ignored. They also refuse to connect to any address that is not
loopback (`127.0.0.0/8` or `::1`). The check is made on the address the name
resolves to, just before the connection, so a name that the system turns into a
non-loopback address (an `/etc/hosts` line that maps `localhost` to a remote host,
for example) is refused and nothing is sent. The error reads `offline: refusing to
connect to <address> (not a loopback address)`; see
[Troubleshooting](troubleshooting.md#offline). Kirsch still accepts `localhost` only
in lowercase.

Limits of offline mode:

- **It covers Kirsch's own calls only.** A command you approve through
  `run_command` runs as you do, and it can still use the network.

How endpoints are used, and how the wire format and data flow work, is explained in
[Providers and models](providers.md).

Each endpoint has the fields below. The built-in endpoints are
`opencode` and `anthropic`, and the table gives their defaults. You may define
endpoints under other names. A new endpoint has no defaults for the fields the
table marks as required, so those must be set. For a new endpoint, `thinking`
and `prompt_caching` default to off, and `discover` to `false`.

| Key | Default for `opencode` / `anthropic` | Valid values | Scope | What it does |
|---|---|---|---|---|
| `provider.<name>.base_url` | `https://opencode.ai/inference/go/anthropic/v1` / `https://api.anthropic.com/v1` | Required for a new endpoint. An `https` URL with any host. An `http` URL only on loopback: `localhost` in any case, with no trailing dot (`localhost.` is refused); an IPv4 address in the `127.x.x.x` range written as a full dotted quad, such as `127.0.0.1` (`127.1` and `127.00.0.1` are refused); or `[::1]`. Other forms are refused over `http`, including `0.0.0.0`, `[::]`, an IPv4-mapped address such as `[::ffff:127.0.0.1]` and a zoned address. The port is not checked. No username or password in the URL. | Global | The address Kirsch sends model requests to. When the host is `opencode.ai` or a subdomain of it, Kirsch sends the `x-opencode-session` header and shows the data-flow notice, whatever the endpoint is named; the endpoint named `opencode` also sends the header wherever its `base_url` points. |
| `provider.<name>.api` | `anthropic-messages` / `anthropic-messages` (a new endpoint defaults to `anthropic-messages`) | `anthropic-messages` or `openai-chat`. An unknown value is a config error. `openai-chat` needs `auth = "bearer"` or `auth = "none"`; `x-api-key` is refused. | Global | The wire format of the endpoint: the Messages format or the Chat Completions format. |
| `provider.<name>.auth` | `x-api-key` / `x-api-key` | Required for a new endpoint. `x-api-key`, `bearer` or `none`. | Global | How the API key is sent with each request. `none` is for an endpoint that needs no key, such as a local server: no key is looked up and no auth header is sent. It works with any `base_url` and any `api`. `/status` shows the key source as `none (auth = none)`. |
| `provider.<name>.api_key_env` | `OPENCODE_API_KEY` / `ANTHROPIC_API_KEY` | Required for a new endpoint, unless `auth = "none"`. A variable name. | Global | The name of the environment variable that holds the key. Never the key itself. With `auth = "none"` it may be set, and is ignored. |
| `provider.<name>.model` | `minimax-m3` / `claude-sonnet-5-5` | Required for a new endpoint. A model name the endpoint accepts. | Global | The model named in each request. |
| `provider.<name>.prompt_caching` | `true` / `true` (a new endpoint defaults to `false`) | `true` or `false` | Global | Adds a cache marker to each of the two system blocks: the static block, whose bytes are identical in every repository (a cache hit across repositories also needs the same model and the same tool definitions, which change with the active profile's tool list and `tools.max_command_timeout_seconds`), and the block that holds the environment, the project context and the agent profile's section. No effect when `api = "openai-chat"`; Kirsch warns at start-up if it is `true` there. |
| `provider.<name>.discover` | `false` / `false` | `true` or `false`. `true` is allowed only when `api = "openai-chat"`; any other `api` is a config error. | Global | Lets `kirsch models` list the models the endpoint serves, by sending `GET <base_url>/models` (2 second limit, no redirect) with the endpoint's API key as a bearer token when it has one. Each model id found, other than `model`, becomes an extra row marked `(discovered)`; see [Listing your models](usage.md#listing-your-models). `model` is still required with it, and it is still the model Kirsch sends until you choose another: discovery changes no request by itself. `kirsch models` and the `/model` picker use it; Enter on a `(discovered)` row in `/model` runs the main role on that endpoint with that model id for the rest of the run, see [Switching model mid-session](usage.md#switching-model-mid-session). A discovered id the model table does not hold is priced `flat` on a loopback `base_url` and `unknown` on any other host. |
| `provider.<name>.thinking` | `off` / `off` (a new endpoint defaults to `off`) | `off`, `low`, `medium`, or `high` | Global | The thinking level requested from the model. The exact request fields depend on the model. No effect when `api = "openai-chat"`; Kirsch warns at start-up if it is not `off` there. |
| `provider.<name>.quota` | none | An array of tables, one `[[provider.<name>.quota]]` per cap, each with `window` (`"5h"`, `"7d"` or `"month"`), `unit` (`"tokens"` or `"requests"`) and `limit` (a whole number above zero). The same `window` and `unit` twice on one endpoint, an unknown value, a key other than `window`, `unit` and `limit` in a quota table, or a `limit` of zero or less is a config error. | Global; a project file's quota is ignored with a warning | The usage cap of the endpoint's plan, shown and never enforced: Kirsch does not refuse a request because a quota is reached. `5h` and `7d` are rolling windows. `month` runs from local midnight on the 1st. `tokens` counts input, output, cache read and cache write tokens as the API reports them; `requests` counts model calls that completed and reported usage, compaction summaries included (a call that failed, was cancelled, or whose stream sent no usage is not counted). An endpoint may have several, such as a 5-hour and a weekly cap. While the main endpoint has a quota, the status bar shows a gauge for the fullest of them, such as `quota 7d 82%`: it is in the warning colour from 80% and the error colour from 100%, where it reads `over quota 7d 112%`. `/status` has a `quota` part with each quota's window, use, limit, unit and percent, and `over quota` at 100% or more. `kirsch usage` prints every window. See [Checking your quota](usage.md#checking-your-quota). |

Startup checks every endpoint in the file, not only the one in use. A
malformed endpoint therefore stops startup even when `provider.default`
names a different one.

### `[models]`

Each `[models]` key names an endpoint from `[provider]`. The value is the
endpoint's name, not a model name. [Providers and models](providers.md#roles)
explains how each role is chosen. A key that names no endpoint stops startup
with an error that gives the key and the value, for example
`models.compact = "nope"; endpoint does not exist`. `models.main` sends every model
request, except a compaction's summary request when `models.compact` is set, and
`models.fallback` answers a request only when `models.main` fails. The other key in
this table, `models.quick`, sends no request of its own. A profile whose role is
`quick` runs the main role on this endpoint, unless a `/model` or `--model` choice is
in force; see [Agent profiles](usage.md#agent-profiles).

| Key | Default | Valid values | Scope | What it does |
|---|---|---|---|---|
| `models.main` | empty, which means `provider.default` | The name of an endpoint under `[provider]` | Global | The endpoint Kirsch sends model turns to. When `[provider].default` is also set in the file to a different endpoint, `[models].main` wins, and `kirsch doctor` shows a warning on its `config` line. The warning names both endpoints and reads `[models].main = "anthropic" and [provider].default = "opencode" name different endpoints; [models].main is used`, using the names from your file. `--model` and `/model` override it for the run or session without writing the file. |
| `models.compact` | empty, which means the main endpoint | The name of an endpoint under `[provider]` | Global | The endpoint the summary request of a compaction goes to, for automatic compaction and `/compact`, with that endpoint's model. When this is empty, the summary goes to the main endpoint in effect, which follows a `/model` or `--model` choice. When the endpoint cannot be used (it needs an API key and has none, or its provider does not build) or the summary does not fit the compact model's context window, the compaction runs on main, and the transcript shows a notice; see [Compaction](usage.md#compaction). A separate compact endpoint has no fallback: if its summary call fails, the compaction fails, and `models.fallback` is not tried. The compaction is priced at the model that answered it. `/status` shows the endpoint and model as `compact <endpoint>/<model>`. |
| `models.quick` | empty, which means the main endpoint | The name of an endpoint under `[provider]` | Global | Used only by a profile whose role is `quick`: that profile's main role runs on this endpoint. No request is sent to it as a role of its own. |
| `models.fallback` | `[]` (no fallback) | A list of endpoint names under `[provider]` | Global | The endpoints that may answer a request when the main endpoint fails. Kirsch goes through the list in order and uses the first entry whose API key is set (or that needs none, with `auth = "none"`) and whose endpoint builds. An entry that needs a key and has none, or one that does not build, is skipped. The failed request is re-sent to that endpoint once, after the main endpoint has failed, including any retries it made. It happens only when the main endpoint fails before any reply text or tool call has arrived, and never after you cancel. The re-sent request carries no thinking blocks, and its thinking is off. Its output limit is cut to that model's catalog limit when that is lower. Compaction is covered too when it runs on the main endpoint, which it does when `models.compact` is empty or falls back to main, but not when the summary goes to a separate `models.compact` endpoint, which has no fallback. A notice names the endpoint that answered; see [When the main endpoint fails](usage.md#when-the-main-endpoint-fails). Each entry must exist, must not repeat, and must not be the main endpoint. An entry that breaks one of these stops startup with an error naming the entry, for example `models.fallback entry "anthropic"; is the main endpoint`. |

### `[policy]`

| Key | Default | Valid values | Scope | What it does |
|---|---|---|---|---|
| `policy.default_command_timeout_seconds` | `60` | A whole number of `1` or more, and not more than `tools.max_command_timeout_seconds` (`300` by default) | Global | The timeout for a command the agent runs, when the agent names no timeout of its own. When this value is above `tools.max_command_timeout_seconds`, Kirsch ignores the keys of the pair set in the highest layer that set either one, with a notice naming both keys, and the next lower layer's values stand. If the global file alone breaks the rule, both its keys are dropped and the built-in `60` and `300` apply. If a project file lowers the maximum below the global default, the project value is ignored. |
| `policy.require_approval_for_patches` | `true` | `true` or `false` | Global; a project file may set `true` | The old patch switch, kept as an alias of `policy.patch_approval`. `true` means `patch_approval = "ask"`. In the global file, `false` also means `ask`, with a warning that names `policy.patch_approval`. In a project file, `false` is ignored, with the generic warning `would loosen the global policy; ignored`, and the level the global file set stands, which may be `edits`, `files` or `all`. This key has never turned patch approval off, and still does not. When `policy.patch_approval` is set as well, it wins. See [Patch approval levels](#patch-approval-levels). |
| `policy.patch_approval` | `"ask"` | `"ask"`, `"edits"`, `"files"` or `"all"` | Global; a project file may lower it, and raise it only after trust | Which file changes are applied without asking. `ask`: every change asks. `edits`: a change that only edits existing files applies; a new file, a delete and a rename ask. `files`: edits and new files apply; a delete and a rename ask. `all`: every change applies. At every level, the paths in `policy.patch_ask_paths`, the paths outside `policy.patch_auto_paths`, a mode change and a change over `policy.patch_auto_max_lines` still ask, and a path on the denylist or under `.kirsch/` is refused. Any other value is ignored with a warning. See [Patch approval levels](#patch-approval-levels). |
| `policy.patch_auto_paths` | `["**"]` (the whole workspace) | A list of globs, relative to the workspace | Global; a project file may narrow it, and widen it only after trust | Where automatic approval applies. A change that touches a path outside these globs asks. The glob syntax is in [Patch approval levels](#patch-approval-levels). An empty list, or one with no usable entry, is ignored with a warning and the whole workspace is kept; to stop automatic approval set `policy.patch_approval = "ask"`. |
| `policy.patch_ask_paths` | `[]` | A list of globs, relative to the workspace | Global and project; a project file's entries apply without trust | Paths that always ask, at every level. The build and CI files in [Patch approval levels](#patch-approval-levels) are always on this list as well; your entries are added to them. There is no key to remove a built-in entry. |
| `policy.patch_auto_max_lines` | `200` | A whole number from `1` to `10000` | Global; a project file may lower it, and raise it only after trust | The most lines one patch may touch and still apply without asking, as a total over all its files: lines added and removed together, or, for a delete, every line of the file. The cap is a total for the whole patch, not a limit per file, and it does not add up across separate patches. A patch that touches more lines asks. A value outside the range is ignored with a warning, and the value from the layer below is kept. |
| `policy.require_approval_for_commands` | `true` | `true` or `false` | Global; a project file may set `true` | Whether running a command asks for your approval first. Some commands always ask. See below. |
| `policy.allow_session_scoped_grants` | `true` | `true` or `false` | Global; a project file may set `false` | Whether an approval can be granted for the rest of the session, not only once. Only commands can be granted: a file change and a shell are never granted. Grants are also off while another Kirsch is running in the same workspace. |
| `policy.env_passthrough` | `[]` | A list of variable names | Global | Extra environment variables passed to commands the agent runs, on top of `PATH`, `HOME`, and `LANG`. Names ending in `_TOKEN`, `_KEY`, or `_SECRET`, and names starting with `AWS_`, are removed even when listed. The match is case-sensitive: only the upper-case forms are matched, so a listed `my_token` reaches the command, and other secret-looking names, such as `GITHUB_PAT`, are not matched either. |
| `policy.allow` | `[]` | A list of commands, each written as words separated by spaces, with no quoting. A trailing ` *` lets the entry match longer commands; without it only that exact command matches. A word holding `*`, `?` or `[` is a pattern that matches one argument. | Global; a project file's entries apply only once you trust that file | Commands that run without asking, added to the built-in ones. An entry is refused, with a warning, when it is empty, a bare `*`, led by a shell or runner, has a wildcard in its first word, holds a malformed bracket pattern, or could never match. See [Allow entries and project trust](#allow-entries-and-project-trust). |
| `policy.deny` | `[]` | A list of commands in the same form as `policy.allow`. | Global and project; a project file's entries apply without trust | Commands that are refused outright, with no prompt, whether or not command approval is on. A deny match beats allow entries and session grants. An entry is refused, with a warning, when it is empty, a bare `*`, has a wildcard in its first word, holds a malformed bracket pattern, or could never match. A shell or runner is allowed as the first word. See [Deny entries](#deny-entries). |

The `tools.max_command_timeout_seconds` limit (300 seconds by default) applies to
every command. A timeout above it that the agent names is refused. The refusal
comes after any approval prompt, so you may be asked to approve a command that is
then refused. The tool description the model sees states the limit in force. A
`default_command_timeout_seconds` above the limit is not refused command by
command. At start Kirsch finds the highest layer (the project file, then the
global file) that set either key of the pair, ignores that layer's keys of the
pair, and shows a notice naming both keys. The next lower layer's values stand.
With the global file alone, both its keys are dropped and the built-in `60` and
`300` apply. With a project file that lowers the maximum below the global
default, the project value is ignored. See [Tunable limits](#tunable-limits).

**Command approvals.** `require_approval_for_commands` governs commands that
neither the built-in allowlist nor your allow entries cover. Kirsch decides
each command in this order:

0. A command with a part that matches a [deny entry](#deny-entries) is
   refused, whatever the setting. It never asks.
1. Shells and runners always ask, even when the setting is `false`. They form
   a named set: shells, and programs that run another command from their
   arguments, such as `sh`, `env`, `xargs`, `timeout`, `sudo` and `ssh`. A
   program is matched by its base name after full Unicode case folding, so
   `/bin/bash` and `BASH` both count. A shell that follows `&&`, `||`, `;`,
   `|` or a newline asks too. A renamed copy of a shell, and an interpreter
   that can run code, such as `python` or `make`, is not caught. It is treated
   like any other command, and with the setting `false` it runs without asking.
2. The built-in allowlist runs without asking, and so does any entry in
   `[policy] allow`. The built-in entries match exact commands only, with
   nothing after them. The built-in list is `go build`, `go test`, `git log`,
   and `ls`. So `go test ./...` and `ls -la` still ask, unless an allow entry
   covers them. `git diff` is not on the list: its output can show a tracked
   `.env` or key file, so it asks.
3. A command joined to another with `&&`, `||`, `;`, `|` or a newline runs
   without asking only when each part matches on its own. See
   [Command splitting](usage.md#command-splitting).
4. Any other command asks when the setting is `true`, unless a session grant
   covers it. When the setting is `false`, every other command runs without
   asking.

### Patch approval levels

By default every file change the agent makes asks for your approval, one change
at a time. `policy.patch_approval` lets you decide ahead of time that some
changes need no prompt. It is your decision, made in your own config, or for one
session with the [`/patches`](usage.md#patches) command. A project file cannot
raise it for you unless you have run `kirsch trust`, and the model never can.

| Level | Applied without asking | Still asks |
|---|---|---|
| `ask` (the default) | Nothing | Every change |
| `edits` | A change that only edits existing files | A new file, a delete, a rename, a mode change |
| `files` | Edits and new files | A delete, a rename, a mode change, a new executable file |
| `all` | Every kind of change | Only what the rules below hold back, which includes a mode change and a new executable file |

A mode change (a patch with `old mode` and `new mode` lines, such as making a
file executable) and a new file created with an execute bit (`new file mode
100755`) ask at every level, because setting an executable bit can make a file
run that did not before.

Whatever the level, these always ask:

- a path that matches `policy.patch_ask_paths`, or the built-in list below;
- a path outside `policy.patch_auto_paths`;
- a change to a file's mode, or a new file made executable;
- a patch that touches more than `policy.patch_auto_max_lines` lines. The cap
  is a total over all the files in the patch, not a limit per file, and it does
  not add up across separate patches. For an edit it counts the lines
  added and removed (a line you replace counts twice, once removed and once
  added). For a delete it counts every line the file holds now, whatever the
  change says, because a delete removes the whole file. A rename counts its edits
  the same way, plus the lines of a file it replaces. A file that cannot be read,
  is binary or is over 4 MiB makes a delete or a rename onto it ask;
- a change to several files, unless every file in it would be applied without
  asking. The line total above is checked as well, so a patch can ask when each
  file alone would pass but together they go over the cap;
- a rename, which is checked on both its old path and its new path;
- a change in which two files resolve to the same file: the same name, a
  different case, the composed and decomposed Unicode forms of a name (NFC and
  NFD, such as `café.go` written with `é` or with `e` and a combining accent,
  which macOS treats as one file), the dotless `ı` for `i`, a symlink and its
  target, any other spelling the filesystem itself says is the same file, two
  hard links of one file, or a rename source used again. `apply_patch` refuses
  such a change outright, at every level including `ask`, because a later part
  would act on what an earlier part left behind. Send one change per file. This
  also refuses some changes a card could approve before, which now need one
  change each: a rename chain in order (rename `b` to `c`, then `a` to `b`), a
  delete of `b` followed by a rename of `a` onto `b`, and an edit of `b`
  followed by a rename of `b` to `c`. Two hard links are refused although
  changing one would not harm the other: the check cannot tell a hard link from
  a second spelling of one name. Compatibility forms, such as a fullwidth letter
  for its ASCII letter, are not treated as one name, because no supported
  filesystem does. A file name that only Windows treats as another (a trailing
  dot or space, an 8.3 short name) is not covered for a file that does not
  exist yet; Windows is not supported.

A path on the denylist (`.env`, `.env.*`, `*.pem`, `*.key`, the private-key
files `id_rsa`, `id_dsa`, `id_ecdsa` and `id_ed25519`, and anything under `.git`,
`.kirsch` or `.ssh`) is refused at every level,
including `all`, before any approval is asked. Nothing here approves it. Two more rules hold at every
level. The `a` key is never offered on a file change: there is no "always" for
patches. And a second Kirsch in the same workspace asks for every change,
whatever its level. So does a Kirsch that could not take the workspace lock for
any other reason: `/patches` and `/status` then say the lock is unavailable. A
level above `ask` applies only once this Kirsch holds the lock, so every change
asks until startup has taken it, and nothing is applied without asking once
Kirsch has begun to quit. A change whose turn is cancelled after it was approved
is not written.

A stricter [agent profile](usage.md#agent-profiles) (careful or read-only)
makes every change ask, and `/patches` is refused while one is in use.

**Security warning.** At `edits` or above, a change that applies without a
prompt, together with a command that runs without a prompt, runs code with no
prompt at all. Example: the agent edits a `_test.go` file, which `edits`
applies silently, and then runs `go test`, which is on the built-in allowlist.
The test file's code runs on your machine without you seeing either step. The
same holds for a Makefile, a package script or a CI file that an allowed
command or a later CI run executes. That is why the build, CI and tooling files
below ask by default at every level.

**Build, CI and tooling files ask by default.** The following paths are the
built-in part of `policy.patch_ask_paths`. They are files that run code on their
own: through a build tool, a test runner, a git hook, a shell that loads a
folder's settings, an editor task or a CI run. A level above `ask` still asks
for them. Every entry matches in any folder, so a nested `Makefile`, `Cargo.toml`
or `scripts/` folder is covered as well as the root one (a nested Makefile runs
with `make -C`, and a workspace runs a nested manifest). The match ignores upper
and lower case:

```text
**/Makefile   **/GNUmakefile   **/*.mk   **/Taskfile.yml   **/justfile
**/Rakefile   **/CMakeLists.txt   **/noxfile.py   **/tox.ini
**/package.json   **/go.mod   **/go.sum
**/pyproject.toml   **/setup.py   **/setup.cfg   **/conftest.py
**/Cargo.toml   **/build.rs   **/Gemfile   **/Dockerfile
**/.envrc   **/.husky/**   **/.pre-commit-config.yaml   **/.vscode/tasks.json
**/scripts/**
**/.github/**   **/.gitlab/**   **/.gitlab-ci.yml   **/.circleci/**
**/.buildkite/**   **/.travis.yml   **/azure-pipelines.yml
**/bitbucket-pipelines.yml   **/.goreleaser.yml   **/.goreleaser.yaml
**/Jenkinsfile
```

The list is a guard against the common files, not a complete one. Add your own
(a `Procfile`, a `docker-compose.yml`, a `lefthook.yml`, anything your project
runs) to `policy.patch_ask_paths`. The entries you put there are added to this
list. There is no key to remove one of them: a level of `all` still asks for
these files, and you approve those changes one at a time.

**Glob syntax.** A glob is relative to the workspace and uses `/` on every
system. Each segment follows Go's `path.Match`: `*` matches any run of
characters except `/` (a leading dot included), `?` matches one character, and
`[a-z]` matches a class. A segment that is exactly `**` matches any number of
whole folders. In the middle or at the start it may match none, so
`**/Makefile` matches `Makefile` and `a/b/Makefile`. At the end it matches one
or more, so `scripts/**` matches everything below `scripts`. A glob with no `/`
matches only at the workspace root. A glob that is empty, starts with `/`,
holds a `.` or `..` segment, an empty segment, a backslash, a control character
or more than three `**` segments, or is longer than 256 bytes, is refused with a
warning and dropped. Globs in `patch_ask_paths` are matched twice, and a path
asks when either match succeeds: once exactly as written, and once after case
folding and Unicode normalisation of both the glob and the path. The second
match makes `café/**` hold back a folder whose name is written with a composed
`é` or with `e` and a combining accent, and makes the dotless `ı` count as `i`.
The first keeps every path the glob holds as written, because folding a glob
can change what `?`, a class or a range means (`[^A-Z]*` folds to `[^a-z]*`,
and `?` matches `ß` but not the `ss` it folds to). So the folded match only
adds paths, and a glob never holds back less than it does as written. Globs in
`patch_auto_paths` are matched exactly, so a path spelled differently from the
glob (another case, the other normalisation form) is outside it and asks.

```toml
# ~/.config/kirsch/config.toml
[policy]
patch_approval = "edits"          # edits to existing files apply; the rest ask
patch_auto_paths = ["src/**", "internal/**", "docs/**"]
patch_ask_paths = ["migrations/**", "**/*.sql"]   # added to the built-in list
patch_auto_max_lines = 100        # a bigger change asks
```

**In a project file.** `<workspace>/.kirsch/config.toml` may set these keys, by
direction. It may lower `patch_approval` toward `ask`, add to `patch_ask_paths`,
lower `patch_auto_max_lines` and narrow `patch_auto_paths` (a list whose every
entry equals a global entry or sits under a global `dir/**` entry) without
trust. It may raise the level, widen the auto paths or raise the line cap only
after `kirsch trust`; until then the value is ignored with a warning naming the
key, and the tightening values still apply.

**The old key.** `require_approval_for_patches = true` is the same as
`patch_approval = "ask"`. `false` is the same too, and warns: the key never
turned approval off in any earlier version (the code that applies a change did
not read it), so every change always asked, and mapping `false` to a higher
level would have loosened existing configs on upgrade. When both keys are set,
`patch_approval` wins. To approve changes automatically, set `patch_approval`.

### Allow entries and project trust

Allow entries add commands to the built-in allowlist. Global entries apply as
soon as Kirsch starts. A project file's entries apply only after you trust the
project's files, the whole set, exactly as they are. The same trust decides
whether the project's slash commands and agent profiles load.

**Entry form.** An entry is words separated by spaces, with no quoting. The
words are matched against the start of the command's argument list. So
`go test` matches `go test` and nothing longer. A trailing ` *` makes the
entry extendable: `go test *` matches `go test ./...` and
`go test -run Parse ./internal/config`.

**Wildcards.** Any word that holds `*`, `?` or `[` is a pattern, read the way
Go's `path.Match` reads it. A pattern word matches exactly one argument of the
command: `*` matches any run of characters, `?` one character, and `[ab]` or
`[a-z]` one character from the class. A pattern never matches a `/` and never
covers two arguments. So `cat *.md` matches `cat README.md`, and not
`cat docs/a.md` or `cat a.md b.md`. A last word of `*` still means any further
arguments. The first word must be a plain command name. A word with none of
those characters matches only itself.

A backslash in a word after the first is also part of the pattern language: it
escapes the next character, with no warning. `grep a\.b` now matches the
argument `a.b` and no longer matches `a\.b`, and `echo \*` matches a literal
`*`. A backslash in the first word is refused.

**Path check.** Wildcards are checked so they do not reach files you did not
mean. When a pattern word, or a trailing `*`, covers an argument, that argument
is read as a path. A relative path is read against the folder the command runs
in (the `cwd` that `run_command` passes, relative to the workspace root; the
workspace root when there is none). An absolute path is read against the
workspace root. It must resolve inside the workspace, after following symbolic
links, and it must not hold a `..` path component anywhere (so
`sub/../README.md` asks even though it is safe: the program follows a link
before it applies `..`, which a text check cannot see), and it must not be on
the [path denylist](usage.md) (`.env`, `.env.*`, `*.pem`, `*.key`, `.git`,
`.kirsch`, `.ssh`, SSH private keys). Otherwise the entry does not match, and
the command asks. A word that starts with `~`, and an absolute path outside the
workspace, never pass. A relative word under a `cwd` that is absolute or holds a
`..` component fails the check, so the command asks. Words you wrote in the
entry without a wildcard are not checked.
Every covered argument is checked against the denylist, even one that does not
look like a path, such as `id_rsa`. The check does not read an option written as
`--file=.env`. When the check cannot tell, it fails and the command asks.
Known limit: the check follows symbolic links but not hard links. A hard link
inside the workspace to a file outside it is not detected, so its word passes
and the program opens the outside file.

The check does not follow a program that changes folder from its own arguments.
`make -C sub`, `git -C sub` and `tar -C sub` change folder from their own
arguments, and the check does not follow that change. The words after the `-C`
flag are still read against the command's folder, not against `sub`. That is a
known limit: a symbolic link inside `sub` that points outside the workspace can
be reached through such a word.

**This changed in this version, and it can widen or narrow what you wrote.**

- An existing entry that holds `*`, `?` or `[` in a word before the end used to
  treat it as an ordinary character. It is now a pattern, so it matches more
  than it did. Check your `policy.allow` entries for these characters.
- An existing entry that holds a backslash in a later word used to treat it as
  an ordinary character. It now escapes the next character, with no warning, so
  `grep a\.b` matches `a.b` and no longer `a\.b`. A backslash in the first word
  is refused.
- An existing entry that ends in ` *` now asks when a word it covers is a path
  outside the workspace, or on the denylist, or starts with `~`. For example,
  `make *` no longer runs `make -C ../other` silently.
- The built-in entries and session grants are unchanged. A grant is always a
  literal command: a `*` in a granted command is an ordinary character.

**Matching is per part.** When a command is joined with `&&`, `||`, `;`, `|`
or a newline, each part must match an entry on its own. Exactness holds per
part, so an exact entry matches a part only when that part is exactly the
entry. A command that holds `$(`, a backtick or `eval` never matches, and it
asks. See [Command splitting](usage.md#command-splitting).

**Refused entries.** An entry is refused, with a warning, and is not used. The
other entries still apply. An entry is refused when:

- it is empty, or it is a bare `*`;
- its first word is a shell or runner, such as `sh` or `env`. Such a command
  always asks, so no entry can allow it;
- its first word holds a wildcard or a backslash (`*  build` is refused);
- a word holds a malformed pattern, such as an unclosed `[`;
- it could never match: it holds `&&`, `||`, `;`, `|` or a newline inside a
  word, or `$(`, a backtick or `eval`.

The warning goes to the [debug log](#debug-log) and to `kirsch doctor`.
`kirsch trust` also prints it on standard error.

**Trusting a project's entries.** Run `kirsch trust` in the workspace:

```bash
kirsch trust            # lists the project's files and asks
kirsch trust --yes      # records trust without asking
```

Trust covers the project's whole set of files, not only the entries. The set is
`.kirsch/config.toml`, the `.md` files in `.kirsch/commands`, and the `.md` files
in `.kirsch/agents`. `kirsch trust` prints the workspace, then each file under
`config:`, `commands:` and `profiles:` with its path relative to the workspace,
and each accepted `policy.allow` entry under the config. Then it asks
`trust these files? [y/N]`. Only `y` or `Y` records trust. Any other answer, and
the end of input, records nothing and prints `nothing trusted`. When the
workspace has no project config, commands or agent profiles, `kirsch trust` says
there is nothing to trust and asks nothing.

A project config that Kirsch ignored whole (see *A symlinked project config is
ignored*, below) is not "no project config". The line then names the config and says it was
ignored, and a warning on standard error says why.

Trust is kept in `trust.json` in the data root. The data root is the folder
above `sessions`, which is `~/.local/share/kirsch` by default. For each
workspace, the record holds the path and SHA-256 of every file in the set, as
it was when you trusted it. Kirsch writes it through a temporary file and a
rename, with mode `0600`. A record from an earlier version holds one hash for
the workspace. It trusts nothing: after an upgrade, the allow entries of a
project you had trusted stop applying until you run `kirsch trust` again.
`kirsch trust` says that the earlier record is in an old format and replaces it
when you answer `y`.

**Change means trust again.** Trust holds only while the files are exactly as
you trusted them: the same paths and the same bytes, with no file added and none
removed. Changing any file by one byte, including whitespace, adding a command
or an agent profile, or deleting one, stops the allow entries from applying and
stops the project's commands and agent profiles from loading. The next start
shows the not-trusted notice, until you run `kirsch trust` again.
When you do, it also prints a line that says what changed since you trusted it:
`changed since it was trusted: added <paths>; removed <paths>; changed <paths>`,
with only the parts that apply. Trust for one workspace does not carry to
another.

**What trust gates.** The trust decision covers four things together. The
project's `policy.allow` entries apply only when the set is trusted. The
project config's `[[hooks]]` run only when the set is trusted; `kirsch trust`
lists each hook's event, `on_error`, timeout and argv before it asks, and trust
does not cover the files a hook runs. The project's slash commands
(`.kirsch/commands`) and agent profiles (`.kirsch/agents`) load only when the
set is trusted. Until then none of them loads or runs, and the global commands,
the global profiles, the global hooks and the built-in `review` profile still
do. A project file named like a global command or a built-in
keeps the global or built-in meaning, because the project file is not read at
all. Tightening values in the project config need no trust.

**Read once.** Kirsch reads the project's files once at start, checks that
exact content against the record, and loads the commands and profiles from the
same bytes. A file you edit after Kirsch started is not loaded with its new
content, and a file you add is not loaded. Because of this, `/reload` re-reads
the global commands and profiles, but not the project's: restart Kirsch to pick
up an edit, after running `kirsch trust` again.

**The not-trusted notice.** When the project has files that are not trusted and
something was left out, the start shows one transcript notice (and writes it to
the debug log) that names the counts, leaving out any that are zero:

```text
project files not trusted: run kirsch trust to use 2 allow entries, 3 commands and 1 agent profile from .kirsch
```

A project whose only file is a config with no allow entries and no valid hooks
leaves nothing out, so it gets no notice; a config with valid hooks does, and the
notice counts them (`1 hook`, `2 hooks`). If the folder of the trust record
cannot be worked out, the record cannot be read, or the folder lies inside the
workspace, a notice about the record comes first. Naming a
project-only profile with `--agent` while it is not trusted stops the start with
`--agent: "<name>" is a project profile that is not trusted; run kirsch trust to
use it`.

**Where the state shows.** `/status` has a part for the project's files, after
`budget`: `project files trusted (3 files)` or `project files not trusted`. It is
left out when the project has no such files. `kirsch doctor` has a `trust` line,
last in its report. It says `nothing to trust`, `trusted` with the counts, or a
warning for each way the project is not trusted: no record, files changed since
you trusted them (with their paths), a record in an old format, a record that
cannot be read, a record folder that cannot be worked out, or a record folder
inside the workspace. It never prints file
contents, and it is a warning, not a failure, because an untrusted project does
not stop Kirsch starting. When any hook is configured, doctor also prints a
`hooks` line with the counts and one `hook` line for each hook, just before the
`trust` line. A project hook that is not trusted is listed too, as a warning that
says `ignored until kirsch trust`. See [`[[hooks]]`](#hooks).

**What trust covers.** Trust covers the bytes of those files and nothing else.
It does not cover what a trusted entry runs. A trusted `make *`, for
example, runs the repository's Makefile. Also, `kirsch trust --yes` can be
run by any process running as your account, so the record does not guard
against such a process.

**A symlinked project config is ignored.** Kirsch does not follow a link to the project config. When `.kirsch/config.toml`
is a symlink, or is not a regular file, or the `.kirsch` folder holding it is a
symlink, Kirsch ignores the whole file, and a link swapped in later cannot change
what you trusted. Every setting in it is lost. That includes the keys that only
tighten policy, such as `allow_session_scoped_grants = false`, so the effective
policy is looser than the file says. If you used a symlinked config to tighten
policy, this is a change when you upgrade.

Kirsch says so loudly. At start the transcript shows a notice, which is also in
the debug log:

```text
<path>/.kirsch/config.toml: project config ignored: it is a symlink or not a regular file; none of its settings apply, tightening keys included. Make it a regular file, not a link, to use it
```

When the `.kirsch` folder is the link, the reason and the remedy differ:

```text
<path>/.kirsch/config.toml: project config ignored: its folder is a symlink; none of its settings apply, tightening keys included. Replace the .kirsch folder link with a real folder to use it
```

`kirsch trust` prints the same text on standard error as a warning. The fix
depends on the reason. If the config file is the link, replace it with a regular
file that holds the settings. If the `.kirsch` folder is the link, replace that
folder link with a real folder; making the file regular inside a linked folder
changes nothing. The folder the workspace itself sits in is not checked.

**The record must lie outside the workspace.** If the data root is the
workspace, or lies inside it, a patch could rewrite the record. So Kirsch reads
no record and writes none there. The start-up notice says:

```text
project policy trust record is inside the workspace, nothing is trusted
```

`kirsch trust` then asks nothing, records nothing, and exits with an error
saying the trust record would be inside the workspace. Its remedy is to set
`[session] storage_dir` in the global config to a folder outside the
workspace. Kirsch decides whether a folder is inside by its file identity, not
by comparing path text, so another spelling of the same folder, or a symlink
to it, counts as inside.

Tightening values in a project file need no trust. `policy.allow`, the project's
slash commands and its agent profiles do. `policy.deny` is a tightening value.

### Deny entries

Deny entries refuse a command outright. Use them for commands you never want the
agent to run, even if you click `y` by mistake or have a broad allow entry.

```toml
# ~/.config/kirsch/config.toml, or <workspace>/.kirsch/config.toml
[policy]
deny = [
  "git push *",         # any push, with any arguments
  "git push --force* *", # a pattern word (--force, --force-with-lease), then any arguments
  "sudo *",             # a runner is a valid first word in a deny entry
  "rm -rf *",
]
```

**Form.** An entry is written like an allow entry: words separated by spaces, a
trailing ` *` for any further arguments, and the same patterns (`*`, `?`, `[...]`)
in the later words, each matching one argument. `git push *` matches `git push`
too, with nothing after it. Without the trailing `*` the entry matches only that
exact command.

**The first word** is the command name. It is matched by base name after case
folding, the way shells and runners are, so `Git push *` and `/usr/bin/git push *`
are one rule, and it matches `GIT` or `/opt/bin/git` in a command. The first word
may not hold a wildcard. A shell or runner is allowed there, which allow entries
do not permit, so `sudo *` and `env *` work.

**Order.** Deny is checked first, per part of the command (see
[Command splitting](usage.md#command-splitting)). A part that matches refuses the
whole command, with a `policy_denied` result that names the entry, and nothing
asks. It beats allow entries and session grants. It applies when
`policy.require_approval_for_commands` is `false` too, and under every agent
profile. No path check applies to deny entries: they match the words as written.

**Global and project.** Both lists apply. A project file's entries need no
trust, because a deny can only tighten.

**A command Kirsch cannot split.** A command with `$(`, a backtick, `eval`, an
operator inside an argument, or an empty part cannot be cut into parts reliably.
For those, deny is checked from every argument onward, up to the next separator,
so a denied command inside one is still found. The price is that a denied command
named in the arguments of such a command, as in `echo a|b git push`, is refused
too. A command like that which no deny entry matches is decided as before: it
asks, or runs when command approval is off.

**Refused entries.** An entry is refused, with a warning, when it is empty, a bare
`*`, has a wildcard in its first word, holds a malformed pattern (an unclosed
`[`), or could never match (see [Allow entries](#allow-entries-and-project-trust)).
A refused deny entry is dropped, so the command it was meant to block is no
longer blocked. Kirsch therefore shows the warning as a notice in the
transcript when it starts, and also writes it to the debug log and `kirsch
doctor`. A refused allow entry is not shown there: the command it would have
allowed asks instead.

**What deny is not.** Deny is a guard against the obvious forms of a command. It
is not a sandbox. It sees the words of the command as written. So `git -C . push`
and `git -c x=y push` are not caught by `git push *`, because the option words
sit where the entry expects `push`. The same holds for `env git push`, `git
push` inside a script, and any program that runs another. Those commands are not
refused: they ask like any other command when command approval is on, and a shell
or runner asks even when it is off. If you need certainty, keep
`policy.require_approval_for_commands` on and read each card.

### `[agent]`

| Key | Default | Valid values | Scope | What it does |
|---|---|---|---|---|
| `agent.max_tool_rounds` | `25` | A whole number from `1` to `200` | Global; a project file may lower it, and raise it only after trust | The most tool rounds one turn may run before it stops. |
| `agent.unknown_tool_retries` | `2` | A whole number from `0` to `5` | Global; a project file may lower it, and raise it only after trust | How many times the model is told it named a tool that does not exist, and asked again, before the turn fails. |
| `agent.loop_threshold` | `3` | A whole number from `2` to `10` | Global; a project file may lower it, and raise it only after trust | The length of a run of identical tool calls at which the call is put to you instead of being run. With the default `3`, the first two identical calls in a row run and the third waits for your approval. A lower value stops a loop sooner. |

### `[compaction]`

| Key | Default | Valid values | Scope | What it does |
|---|---|---|---|---|
| `compaction.trigger_percent` | `75` | A whole number from `50` to `90` | Global; a project file may change it only after trust, in either direction | The share of the model's context budget, in percent, at which compaction starts on its own. The budget is the context window less 4096 tokens kept for the reply. |
| `compaction.keep_recent_turns` | `4` | A whole number from `2` to `20`, and less than `compaction.min_turns` | Global; a project file may change it only after trust, in either direction | The number of the latest turns a compaction keeps word for word, besides the first message, which is always kept. |
| `compaction.min_turns` | `6` | A whole number from `4` to `50`, and more than `compaction.keep_recent_turns` | Global; a project file may change it only after trust, in either direction | The number of turns a session needs before it can be compacted. |

`compaction.keep_recent_turns` must be less than `compaction.min_turns`. The
rule is checked after the files are merged. When a file breaks it, that file's
values for both keys are ignored, with a warning that names both keys, and the
values from the layer below are kept. See [Tunable limits](#tunable-limits).

### `[tools]`

| Key | Default | Valid values | Scope | What it does |
|---|---|---|---|---|
| `tools.command_output_kib` | `200` | A whole number from `16` to `1024` | Global; a project file may lower it, and raise it only after trust | The most output, in KiB, that `run_command` returns. The `git_diff` tool keeps its own fixed cap. |
| `tools.max_command_timeout_seconds` | `300` | A whole number from `10` to `1800`, and not less than `policy.default_command_timeout_seconds` | Global; a project file may lower it, and raise it only after trust | The longest timeout `run_command` accepts. A longer one is refused. |
| `tools.read_file_default_lines` | `500` | A whole number from `50` to `5000` | Global; a project file may lower it, and raise it only after trust | The number of lines `read_file` returns when the call names no end line. |
| `tools.search_max_results` | `50` | A whole number from `10` to `500` | Global; a project file may lower it, and raise it only after trust | The number of matches `search_code` returns when the call names no `max_results`, and the most it returns when it does. |
| `tools.list_max_entries` | `1000` | A whole number from `100` to `10000` | Global; a project file may lower it, and raise it only after trust | The most entries `list_files` returns. |

`policy.default_command_timeout_seconds` must not be more than
`tools.max_command_timeout_seconds`, or every command that names no timeout of
its own would be refused. The rule is checked after the files are merged and
works as the `[compaction]` rule above does.

### `[context]`

| Key | Default | Valid values | Scope | What it does |
|---|---|---|---|---|
| `context.project_files` | `["AGENTS.md", "CLAUDE.md"]` | A list of paths relative to the workspace root | Global or project | The files Kirsch reads into the system prompt. Kirsch reads the first entry that is an ordinary file, and does not read the rest. A missing entry is skipped without a message. An entry is refused, with a warning, when it is an absolute path, when it leaves the workspace, or when it is a path Kirsch never reads, such as `.env` or `certs/server.key`, or anything inside a `.git` or `.kirsch` folder. An entry that is a folder or other special item is skipped with a warning. A list in a file replaces the default list; it does not add to it. |
| `context.max_project_context_bytes` | `32768` | A whole number of zero or more. Values above `32768` are treated as `32768`. | Global | The most bytes read from the chosen file. A longer file is cut at its last complete line within the limit, and a notice giving the limit is added. If no line break falls within the limit, only the notice is sent. At `0` that is always the case: Kirsch still picks the file, but sends only the notice. An empty file sends nothing. |

### `[session]`

| Key | Default | Valid values | Scope | What it does |
|---|---|---|---|---|
| `session.storage_dir` | `~/.local/share/kirsch/sessions` | A path. Only `~` and a path that starts with `~/` expand to your home folder. A relative path is taken from the folder you start Kirsch in. | Global | The folder for session data. Session logs go in `<folder>/sessions/<workspace-hash>`, one folder per workspace, and `index.json` and `usage.json` sit directly in `<folder>`. If the path ends in a folder named `sessions`, Kirsch treats that folder as the sessions folder and uses its parent as `<folder>`. |
| `session.auto_resume` | `true` | `true` or `false` | Global | When `true`, starting Kirsch resumes the most recent session for this workspace. If there is none, Kirsch starts a new session and shows the notice `no previous session — starting fresh`. If the resume fails for another reason, the notice says so and gives the reason. When `false`, or when another Kirsch is already running in this workspace, Kirsch starts a new session. The `--new` option on the command line also starts a new session. |
| `session.max_cost_usd` | `0` (no cap) | A number of dollars, zero or more. A negative number, `nan` or `inf` stops Kirsch at start. | Global | A cap on what the session may spend. Before a turn starts, Kirsch estimates that turn's first request: its estimated input tokens at the model's input rate, plus the model's maximum output at its output rate. It refuses the turn if the session's cost so far plus that estimate is over the cap. Later requests of a turn, and compaction, are not checked, so a turn that starts under the cap can finish above it. The cap applies only to models priced per token; a flat-rate or unknown model is never refused. `/status` shows the budget line. The `--budget-usd` option on the command line sets the cap for one run and overrides this key. A project config cannot set it. |

**Worked example, with the default.** Session logs go in
`~/.local/share/kirsch/sessions/<hash>`, one folder per workspace, where
`<hash>` is a 12-character hash of the workspace path. Each session is an
`<id>.jsonl` file in that folder. `index.json` and `usage.json` sit in
`~/.local/share/kirsch`, the folder above `sessions`. An empty
`session.storage_dir` falls back to that same folder, `~/.local/share/kirsch`.

### `[ui]`

| Key | Default | Valid values | Scope | What it does |
|---|---|---|---|---|
| `ui.render_markdown` | `true` | `true` or `false` | Global | When `true`, a finished assistant reply is drawn as formatted markdown. A reply that is still arriving is shown as plain text and is reformatted once it ends. When `false`, every reply is shown as the plain text the model sent. A project file cannot set it. |
| `ui.paste_warn_kib` | `8` | A whole number from `1` to `1024` | Global | The size of a paste, in KiB, above which Kirsch asks before putting it in the composer. A project file cannot set it. A value outside the range is ignored with a warning. |
| `ui.preview_lines` | `10` | A whole number from `3` to `100` | Global | The number of lines a tool card shows as its preview; when more lines are hidden, a marker gives the count. A project file cannot set it. A value outside the range is ignored with a warning. |

### `[telemetry]`

| Key | Default | Valid values | Scope | What it does |
|---|---|---|---|---|
| `telemetry.debug_log` | `false` | `true` or `false` | Global | Writes the debug log on every run. Off by default. The `KIRSCH_DEBUG` variable and the `--debug` option turn it on for one run. See [Debug log](#debug-log). |

### `[verify]`

| Key | Default | Valid values | Scope | What it does |
|---|---|---|---|---|
| `verify.test_command` | none | A list of 1 to 32 strings, each 1 to 256 bytes with no control, format or line-separator character, such as `["go", "test", "./..."]`. An empty list means none. | Global only; a project file's value is ignored with a warning | The test command Kirsch will name when it reminds you to verify patches that were applied with no command run since. Kirsch only shows it and never runs it. A value that is not a list of valid strings is ignored with a start-up notice that names `verify.test_command`, no test command is set, and Kirsch still starts. |

In `kirsch run --json` this command is the `command` of the `nudge` event; see
[`headless.md`](headless.md#the-verify-note-in-a-run).

An older Kirsch that reads a global file holding `[verify]` does not know the
table. It starts, and warns about two unknown keys: `verify` and
`verify.test_command`.

### `[[hooks]]`

A hook is an external command that Kirsch runs at one of four points of a
session. Each `[[hooks]]` table is one hook. The table is written with double
brackets, once per hook, and the hooks of one file keep the order of the file.
This section covers how hooks are configured and checked. What a hook receives,
what it may answer, what happens when it fails and how to use it safely are in
[`hooks.md`](hooks.md).

| Key | Default | Valid values | Scope | What it does |
|---|---|---|---|---|
| `hooks.name` | `hook-<n>`, where `<n>` is the hook's place in the list, counting from 1 | Text of at most 64 bytes with no control characters. Two hooks may share a name. | Global and project; a project file's hooks run only once you trust its files | A label for the hook in logs and messages. An empty name counts as not set. |
| `hooks.event` | none; required | `session_start`, `patch_applied`, `command_finished` or `session_end` | Global and project; a project file's hooks run only once you trust its files | The point of a session at which the hook runs. |
| `hooks.run` | none; required | A list of strings, one to 64 of them, each at most 4096 bytes and free of the NUL character; the first must not be empty | Global and project; a project file's hooks run only once you trust its files | The command as an argument list: the program, then its arguments. It is started directly. No shell reads it, so `;`, `$(...)` and quotes in it have no special meaning. |
| `hooks.timeout` | `"5s"` | A duration written with a unit, such as `"5s"` or `"1m"`, above zero and at most `"60s"`. A bare number is refused. | Global and project; a project file's hooks run only once you trust its files | How long the hook may run. |
| `hooks.on_error` | `"warn"` | `"warn"` or `"block"` | Global and project; a project file's hooks run only once you trust its files | What a failed hook does. `warn` shows one line and goes on. `block` keeps the session from starting, or puts it in a read-only state, depending on the event. A failed `block` hook on `session_end` at exit changes only the exit code; on the `session_end` that `/new` runs it makes the session read-only. At exit, in the terminal UI, it gives 1, unless something else has already set the exit code: a refused `/new`, a signal that arrived while the `session_end` hooks ran (its own code, 130, 143 or 129), or an error from the program itself (also 1). In `kirsch run`, at a normal end with no output failure, it turns an exit of 0 or 1 into 4 and every other code, a signal's included, is kept; an output failure (a write error on the event stream) gives 1 whatever the hook did. The exit codes are listed in [`hooks.md`](hooks.md#exit-codes-in-the-terminal-ui) for the terminal UI and in [`hooks.md`](hooks.md#exit-codes) for `kirsch run`. |

Kirsch checks the whole list when it loads the global file, and a hook is never
dropped silently. An unknown event, an empty or missing `run`, an unknown key,
a bad `timeout` or a bad `on_error` stops Kirsch at start with an error that
names the file, the hook's place in the file (counting from 0) and the key. A
file may hold at most 32 hooks. The old single table, `[hooks]`, is refused
with the same kind of error: write one `[[hooks]]` table per hook.

```toml
# ~/.config/kirsch/config.toml
[[hooks]]
name     = "record"
event    = "patch_applied"
run      = ["some-binary", "arg"]
timeout  = "5s"
on_error = "warn"
```

Hooks are read once, at start, and `/reload` does not read them again.

A project file's `[[hooks]]` run only once `kirsch trust` has recorded the
project's covered set exactly as it is: the config, the commands and the agent
profiles. `kirsch trust` lists each hook's event, `on_error`, timeout and argv
before it asks. Any change to the covered set untrusts the hooks again: editing
the config by one byte, and adding, removing or editing a command or an agent
profile. Trust covers that whole set, not the files a hook runs: a script a hook
calls can change without untrusting anything. If the list is not valid, the whole
list is ignored with a warning that names the problem, and Kirsch starts as
usual. The effective order is the global file's hooks, then the project file's,
each in file order.

`kirsch doctor` lists the hooks without running any of them. When at least one
hook is configured, it prints a `hooks` line with the counts and one `hook` line
for each, in the effective order, just before the `trust` line. With no hooks,
the report has no such lines. A `hook` line gives the hook's name, its event, the
file it came from, for a project hook whether it is trusted, how many arguments
follow the first word of `run` (never the arguments themselves), and whether that
first word is found: a bare name is looked up on `PATH`, and a word with a `/` is
checked as a file the current user can execute, a relative one against the
workspace root, where Kirsch starts the hook. A `..` in the word is read the way
the system reads it when it starts the hook, after any link before it, not as
text with the `..` cut out. A project hook that is not trusted is listed too.
The status is:

- `ok`: the program is found and the hook is taken.
- `fail`: the program is not found, or Kirsch could not start it, and the hook is
  taken with `on_error = "block"` on `session_start`, because the session would
  not start. Kirsch could not start it when a folder on the way to it is a file,
  cannot be searched or loops through links, or when a bare name is found on
  `PATH` only as a relative entry.
- `warn`: the program is not found, or could not be started, in any other case;
  or a project hook is not taken because the project is not trusted (`ignored
  until kirsch trust`); or a project hook is not taken because doctor could not
  check trust (`not taken: trust was not checked`); or a project hook runs a file
  inside the workspace,
  whether the path says so or a link leads there (`trust does not cover that
  file`); or a project's `[[hooks]]` list was refused whole, which is one line
  naming the file and the problem, and the `hooks` line adds `a project hooks list
  was refused whole`.
- `warn`: doctor could not tell whether the program is there, for example a
  relative path with no workspace to read it against, or a lookup or a check of
  the file that failed for a reason doctor cannot decide (a file name that is too
  long, say). The line says `run[0] could not be checked`. It is never a `fail`,
  and it never says the start would stop, because doctor cannot say the program is
  missing.

## The model catalog

Kirsch carries a built-in table of models: each model's context window, output
limit and pricing. Your `models.toml` file adds rows to that table, or replaces
a built-in row with the same `id`. A replacement replaces the whole row, the
`[model.compat]` table included, so write every field the row needs. Kirsch
reads the file when it starts. How the catalog is used to size requests is
explained in [Providers and models](providers.md#the-model-catalog).

Each row is a `[[model]]` table. Rates are USD per million tokens. Kirsch
checks each key as follows:

| Key | Type | Required | Valid values |
|---|---|---|---|
| `id` | string | Yes | Not empty. Unique within the file. |
| `context_window` | integer | Yes | Above 0. |
| `max_output` | integer | Yes | Above 0, and not above `context_window`. |
| `pricing` | string | Yes | `"per_token"`, `"flat"` or `"unknown"`. |
| `input_per_mtok` | number | Yes, for `per_token` | Above 0. Absent or 0 for `flat` and `unknown`. |
| `output_per_mtok` | number | Yes, for `per_token` | Above 0. Absent or 0 for `flat` and `unknown`. |
| `cache_read_per_mtok` | number | Yes, for `per_token` | 0 or above. Absent or 0 for `flat` and `unknown`. |
| `cache_write_per_mtok` | number | Yes, for `per_token` | 0 or above. Absent or 0 for `flat` and `unknown`. |
| `unverified` | boolean | No, default `false` | `true` marks the figures as not yet confirmed against a published source. |
| `source` | string | No | Where the figures came from. Kirsch accepts it and does not use it. |
| `compat` | table | No | Per-model compatibility flags, written as `[model.compat]`. See [Compat flags](#compat-flags). |

Every rate you set must be a finite number of no more than `1000000`, whatever
the pricing. A larger rate stops startup. The error gives the file path and the
model's row, then the field, for example
`<path>/models.toml: model #1 ("ceiling-test"): input_per_mtok must be <= 1000000, got 1000001`.
An unknown key is an error, not a warning
as in `config.toml`: a misspelt key stops startup and names the key.

- **A model not in the table.** Kirsch uses the smallest context window of any
  row in the table, your rows included, but never more than 128,000 tokens, and
  a 16384-token output limit. It
  shows the cost as unknown (`$?`).
- **A file that cannot be read, or has an error.** Kirsch does not start. It
  prints the error with the file path. `kirsch doctor` shows the `model` line
  as failed. A missing file is fine.
- **The built-in `minimax-m3` row.** Per token: input $0.30, output $1.20 and
  cache read $0.06 per million tokens, and no cache-write price ($0). Its output
  limit is 131072. Its context window is 512000, not the published 1,000,000.
  A request of more than 512,000 input tokens is billed at a second tier
  (input $0.60, output $2.40, cache read $0.12) for the whole request. A row
  holds one set of rates and cannot express that, so Kirsch caps the window at
  the point where the second tier starts. The cap is applied when you submit a
  prompt, from an estimate of its size. Later rounds of a running turn are not
  checked, so a turn can still pass 512,000 input tokens, and such a request is
  under-counted: it is billed at the second tier and costed at the first. To
  use the full window, replace the row in your `models.toml`; the cost shown
  for a request over 512,000 tokens is then too low.
- **The built-in `minimax-m3.1-flash` row.** MiniMax M3.1 Flash, per token:
  input $0.15, output $0.60 and cache read $0.015 per million tokens, cache
  write $0. Its context window is 1000000 and its output limit 131072 (the
  OpenCode list publishes 524288; Kirsch asks for less). The row is marked
  `unverified`. OpenCode serves this model on its chat-completions API, so you
  use it through an endpoint with `api = "openai-chat"`; see the
  [OpenCode Go chat recipe](providers.md#a-chat-format-gateway-opencode-go).
- **`minimax-m2.7`.** It is no longer built in. To use it, add a row to your
  `models.toml`.

The built-in rows are in `internal/model/models.toml`.

A complete row. This one replaces the built-in `minimax-m3` row and changes
only its context window, from 512000 to 256000:

```toml
[[model]]
id = "minimax-m3"
context_window = 256000
max_output = 131072
pricing = "per_token"
input_per_mtok = 0.30
output_per_mtok = 1.20
cache_read_per_mtok = 0.06
cache_write_per_mtok = 0
unverified = true
source = "https://opencode.ai/data/minimax/minimax-m3.md (read 2026-12-15)"
```

The `unverified` line is added, because the window is a figure you have not
checked. Leaving it out marks the row as verified.

### Compat flags

A row may hold a `[model.compat]` table of flags for a model's quirks. Each key
has a type, and Kirsch checks it when it reads the file:

| Key | Type | Valid values | What it does |
|---|---|---|---|
| `between_tools` | boolean | `true` or `false` | On an `anthropic-messages` endpoint with thinking set to off, sends `thinking.type = "between_tools"` with effort high. Without it, no thinking field is sent at off. An `openai-chat` endpoint ignores it. |
| `no_parallel_tools` | boolean | `true` or `false` | Stops the model calling several tools in one turn. Applies only when the request has tools; with none, the request is unchanged. On `openai-chat`, sends `parallel_tool_calls: false`. On `anthropic-messages`, sends `tool_choice: {"type": "auto", "disable_parallel_tool_use": true}`. Without a flag, Kirsch sends no `tool_choice`, and the API's default is `auto`, so only parallelism changes. Unverified on `anthropic-messages`: no recording confirms that `tool_choice` with `disable_parallel_tool_use` is accepted alongside thinking (adaptive or between_tools), or by gateway endpoints. Forced tool choices are documented as refused with extended thinking, and `auto` is not forced. |
| `strict_tools` | boolean | `true` or `false` | Applies only when the request has tools. On `openai-chat`, sets `strict: true` inside the `function` object of each tool. On `anthropic-messages`, it does nothing: Kirsch does not send it. The Messages API's strict tool use is newer than the checks recorded in ADR 0008, and which requests it needs has not been confirmed, so this is an assumption, not a known fact about that API. Warning for `openai-chat`: on a server that applies OpenAI's strict rules, every property must be listed in `required`, and Kirsch's built-in tools (for example `read_file`) have optional properties, so the flag can make such a server refuse requests that carry tools. Kirsch sends the schemas unchanged. Use the flag only with a server that accepts `strict` without that rule; how LM Studio, Ollama and OpenCode Go treat it is not recorded. |
| `max_tokens_field` | string | `"max_tokens"` or `"max_completion_tokens"` | On `openai-chat`, names the request field that carries the output limit. `"max_completion_tokens"` sends the limit as `max_completion_tokens` and not as `max_tokens`; Kirsch never sends both. `"max_tokens"`, or no key, sends `max_tokens`. The field is written only when the limit is above 0. On `anthropic-messages`, it does nothing: that API requires `max_tokens`, so Kirsch always sends `max_tokens`. |

A model with no `[model.compat]` table, or one Kirsch does not know, gets none of
these changes: its requests are the same as before the flags existed.

An unknown compat key, or a value of the wrong type, stops startup with an error
that names the file and the key. A `max_tokens_field` outside the valid values
stops startup with an error that names the file, the key and the value you wrote.

The built-in rows for `claude-sonnet-5-5`, `claude-opus-5-5` and
`claude-fable-5-1` set `between_tools = true`. Because a replacement row replaces
the whole built-in row, a row of yours for one of those ids must repeat the flag
under `[model.compat]`. Without it, thinking off sends no thinking field for that
model. For example:

```toml
[[model]]
id = "claude-sonnet-5-5"
context_window = 1000000
max_output = 128000
pricing = "per_token"
input_per_mtok = 2.0
output_per_mtok = 10.0
cache_read_per_mtok = 0.1
cache_write_per_mtok = 2.5

[model.compat]
between_tools = true
```

The figures are the built-in row's, and only the `[model.compat]` flag is the
point of the example.

## Environment variables

The variables below change how Kirsch behaves. Kirsch reads others too, such as
`HOME`, to find your home folder.

| Variable | Effect |
|---|---|
| `KIRSCH_DEBUG` | Set to `1` to write the debug log for this run. Any other value does nothing. |
| `XDG_CONFIG_HOME` | Changes the global config directory, as described above. |
| `XDG_STATE_HOME` | Changes the directory for the debug log. |
| `KIRSCH_<NAME>` and `<NAME>` | The API key variables named by `api_key_env`. See [Secrets](#secrets). |

## Debug log

Kirsch writes a debug log only when you ask for one. It is off by default.
Turn it on for a single run with `--debug` or `KIRSCH_DEBUG=1`, or for every run
with `telemetry.debug_log = true`.

The log goes to `$XDG_STATE_HOME/kirsch/debug.log`, or to
`~/.local/state/kirsch/debug.log` when `XDG_STATE_HOME` is unset or empty. It
never writes to the screen, so it cannot disturb the display.

Warnings about configuration and project context go only to this log. With the
log off, a warning such as an ignored key in a project file, or a context file
that was refused, is not shown anywhere. Turn the log on to see those warnings.
The one exception is the start-up notice that a project file's allow entries
are not in use. It is also shown in the transcript, as described in
[Allow entries and project trust](#allow-entries-and-project-trust).
[Using Kirsch](usage.md#starting-it) describes the same log.

## Startup checks

Kirsch checks the merged configuration before the interface opens. A failed
check stops startup and names the key at fault. The checks include, for
example:

- `provider.default` names an endpoint that exists.
- Each `[models]` key that is set names an endpoint that exists. Each
  `models.fallback` entry exists, is not repeated, and is not the main endpoint.
- Each endpoint has the fields the table marks as required, and its `auth` and
  `thinking` hold valid values.
- Each `base_url` passes the rules in the endpoint table.
- `policy.default_command_timeout_seconds` is above zero. A value above 300
  passes this check. See the policy section.
- `context.max_project_context_bytes` is zero or more.

The credential check in [Secrets](#secrets) runs while the files are read,
before these checks.

An unknown key is a warning, not an error, unless its name looks like a
credential. A config file written for a newer Kirsch still starts an older one.

## Worktrees

`--worktree <name>` has no key in either config file; it is a flag of `kirsch`,
`kirsch resume` and `kirsch run`. [Working in a worktree](usage.md#working-in-a-worktree)
says what it does, and [Worktree runs](headless.md#worktree-runs) says what it
means for `kirsch run`. The settings around it that you control are these.

**The ignore line.** Creating a worktree is refused until git ignores
`.kirsch/worktrees`. Add this line to the repository's `.gitignore`, or to its
`info/exclude`:

```text
/.kirsch/worktrees/
```

Kirsch writes neither file. Do not ignore `.kirsch` as a whole: the project's
`config.toml`, `commands` and `agents` live there and are committed.

**Project trust.** A worktree is a new workspace root, and trust is recorded for
one root. A worktree does not inherit the main checkout's trust, even when its
files are the same. Its project `policy.allow` entries, hooks, commands and agent
profiles are left out, and the not-trusted notice appears at start, until you
trust that root:

```bash
kirsch trust --workspace .kirsch/worktrees/t1
```

Trust is by the bytes of the files, so a worktree made again under the same name
with the same files is trusted again, and one whose files differ is not. A
project file that only tightens the policy needs no trust, here as elsewhere (see
[Allow entries and project trust](#allow-entries-and-project-trust)).

**Git settings that refuse a create.** Kirsch makes the worktree with git and
refuses to do it when git is set up to run a program during the checkout:

- a `filter.<name>.smudge` or `filter.<name>.process` entry, in any git config
  that applies. `git lfs install` writes both to your global git config, so with
  git-lfs installed the create is refused, whether or not the repository uses LFS;
- a `hook.<name>.command` entry;
- a partial clone (`extensions.partialclone`, or a `remote.<name>.promisor`
  entry), since filling the tree would fetch from the remote.

The refusal names the key. To use `--worktree` anyway, make the worktree by hand
with `git worktree add -b kirsch/<name> .kirsch/worktrees/<name>`, and then start
with `--worktree <name>`: reusing a worktree runs no checkout, so it does not
make these checks. Kirsch also runs every git call of the create with hooks
switched off, so a hook in the repository does not run.

## Common setups

Copy-ready examples, one group of keys at a time. Each block names the file it
belongs in on its first line. A test loads every block on this page's
`Common setups` section, and on the wiki pages under `doc/wiki/`, through the real
config loader, so none of them warns. A block marked `# needs trust` holds values
that a project file applies only after `kirsch trust`; until then Kirsch ignores
those values and says so. The rules behind each group are in the sections above.

### Project trust

A project file may tighten the policy at once. Its `allow` entries, and any value
that loosens something, apply only after you trust the project's files with
`kirsch trust`. This project file holds allow entries, so it needs trust:

```toml
# <workspace>/.kirsch/config.toml
# needs trust
[policy]
allow = ["go test ./...", "go vet ./...", "cat *.md"]
```

```bash
kirsch trust            # lists the project's files and asks
```

Trust holds only while the files stay exactly as you trusted them. Change one by
a byte, add a command or a profile, and Kirsch asks you to run `kirsch trust`
again. A project file that only tightens needs no trust; see
[Allow entries and project trust](#allow-entries-and-project-trust).

### Limit examples

A global file that sets limits on all five tables. Each value is inside its range;
a value outside it is ignored with a warning, never clamped:

```toml
# ~/.config/kirsch/config.toml
[agent]
max_tool_rounds = 40
loop_threshold = 4

[compaction]
trigger_percent = 70
keep_recent_turns = 4
min_turns = 8

[tools]
command_output_kib = 100
max_command_timeout_seconds = 600
search_max_results = 100

[provider]
retry_attempts = 4
request_timeout_seconds = 120

[ui]
paste_warn_kib = 16
preview_lines = 20
```

A project file that lowers two limits applies at once, with no trust:

```toml
# <workspace>/.kirsch/config.toml
[agent]
max_tool_rounds = 15

[tools]
command_output_kib = 64
```

A project file that raises a limit, or changes a `compaction` key, is ignored
until you trust it:

```toml
# <workspace>/.kirsch/config.toml
# needs trust
[agent]
max_tool_rounds = 60

[compaction]
trigger_percent = 65
```

### Deny examples

A global deny list for commands the agent should never run, even if you approve a
card by mistake or an allow entry is broad:

```toml
# ~/.config/kirsch/config.toml
[policy]
deny = ["git push *", "git push --force* *", "sudo *", "rm -rf *"]
```

A project file may add its own deny entries with no trust:

```toml
# <workspace>/.kirsch/config.toml
[policy]
deny = ["npm publish *", "terraform apply *"]
```

Deny is a guard against the obvious forms of a command, not a sandbox: `git -C .
push` and `git -c x=y push` are not caught by `git push *`. See
[Deny entries](#deny-entries).

### Wildcards in allow entries

A word that holds `*`, `?` or `[` matches exactly one argument and never a `/`.
`go test ./internal/*` matches `go test ./internal/config` and not
`go test ./internal/config/sub`; `cat *.md` matches `cat README.md` and not
`cat docs/a.md`:

```toml
# ~/.config/kirsch/config.toml
[policy]
allow = [
  "go test ./...",
  "go test ./internal/*",
  "cat *.md",
  "ls *",
]
```

An entry whose first word is a wildcard, a shell or runner, or a bare `*` is
refused with a warning. **An existing entry that holds `*`, `?` or `[` is now a
pattern, and matches more than it did.** See the list under
[Allow entries and project trust](#allow-entries-and-project-trust).

### Patch levels

A global file that approves edits to existing files without a card, only in the
folders you name, with test files and a few extra files held back:

```toml
# ~/.config/kirsch/config.toml
[policy]
patch_approval = "edits"
patch_auto_paths = ["cmd/**", "internal/**", "doc/**"]
patch_ask_paths = ["**/*_test.go", "**/testdata/**", "migrations/**", "**/Procfile"]
patch_auto_max_lines = 100
```

A project file may lower the level, with no trust:

```toml
# <workspace>/.kirsch/config.toml
[policy]
patch_approval = "ask"
```

**Security cost.** At `edits` or above, an auto-approved patch plus a command that
runs without a prompt runs code with no prompt at all: a `_test.go` edit, then
`go test`. Put every file that a command of yours runs on `patch_ask_paths`, as the
example above does for test files. See [Patch approval levels](#patch-approval-levels).

## Example

A global file that switches the default endpoint and turns on the debug log:

```toml
[provider]
default = "anthropic"

[telemetry]
debug_log = true
```

A project file that changes only the context files Kirsch reads:

```toml
[context]
project_files = ["AGENTS.md"]
```
