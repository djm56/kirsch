# Configuration

How to set Kirsch up: where the files live, how the layers combine, what project trust gates, and the limits you can tune. This page is a guide with worked examples. The complete list of keys is the [key reference in `doc/configuration.md`](https://github.com/djm56/kirsch/blob/main/doc/configuration.md#key-reference).

Two companion pages cover the policy keys in depth: [Command approvals](Command-approvals) and [Patch approval](Patch-approval).

> **Version note.** Project trust and `kirsch trust`, `[policy] allow`, `[policy] deny`, wildcards in allow entries, the tunable limits and the patch approval levels described here shipped in v0.2.0 (released 2026-12-17; see the [changelog](https://github.com/djm56/kirsch/blob/main/CHANGELOG.md)). A v0.1.5 build ignores these settings. That matters most for `deny`, which protects nothing on v0.1.5.

Kirsch runs with no configuration file at all. Every key has a default, and a missing file is not an error. Start with nothing and add only what you need.

## Where the files live

| Scope | Path | Notes |
|---|---|---|
| Global | `$XDG_CONFIG_HOME/kirsch/config.toml` | Used when `XDG_CONFIG_HOME` is set and not empty. |
| Global | `~/.config/kirsch/config.toml` | Used otherwise. |
| Project | `.kirsch/config.toml` at the workspace root | The workspace is the enclosing Git repository, or the directory named with `--workspace`. |

Beside the global `config.toml` there are optional `models.toml` (your own model rows), `commands/` (slash commands) and `agents/` (agent profiles) folders, and the project may hold `.kirsch/commands` and `.kirsch/agents`. They are covered in [`doc/configuration.md`](https://github.com/djm56/kirsch/blob/main/doc/configuration.md#where-the-config-files-live).

API keys are never read from a config file. A key whose name looks like a credential (`api_key`, `token`, `secret`, `password`) stops startup. Name the environment variable with `api_key_env` and export it in your shell.

## Layers and precedence

Kirsch applies four layers in this order. Each layer changes only the keys it sets:

1. **Built-in defaults.**
2. **Global file.** Your personal settings. It may set any key.
3. **Project file.** It lives in the repository, so Kirsch treats it as untrusted input. It may set only the keys listed below, and every other key in it is ignored with a warning that names the key.
4. **Command-line flag.** Only `--budget-usd`, which overrides `session.max_cost_usd` for one run.

A project file may set:

- `context.project_files`;
- `[policy]` `allow` (applies only after trust), `deny` (applies at once), the two `require_approval_*` keys (taken only when `true`), `allow_session_scoped_grants` (taken only when `false`), and the four patch keys (lower at once, raise only after trust);
- the tunable limits of `[agent]`, `[compaction]`, `[tools]` and `[provider]`.

Everything else is global only, among it `[models]`, `[session]`, `[ui]`, `policy.env_passthrough` and `policy.default_command_timeout_seconds`.

The rule behind the list: a project file may make Kirsch stricter without asking you, and may make it looser only after you have trusted it. A hostile repository could otherwise set anything a project file may set freely.

Warnings about ignored or out-of-range values go to the debug log. Warnings about the tunable limits, about the patch approval keys, and about a deny entry that was refused, are also shown in the transcript when Kirsch starts. To see every warning, turn the log on with `telemetry.debug_log = true`, `KIRSCH_DEBUG=1` or `--debug`; the log is at `~/.local/state/kirsch/debug.log`, or under `$XDG_STATE_HOME`.

A glob in the patch keys that is empty, starts with `/`, holds a `.` or `..` segment, an empty segment, a backslash, a control character or more than three `**` segments, or is longer than 256 bytes, is refused with a warning and dropped. An empty `patch_auto_paths` list, or one with no usable entry, is ignored with a warning and the whole workspace is kept.

## Project trust

`kirsch trust` records the project's files so that their looser settings can apply:

```bash
kirsch trust            # lists the files, then asks "trust these files? [y/N]"
kirsch trust --yes      # records trust without asking
```

**What it covers.** One decision covers the project's whole set of files: `.kirsch/config.toml`, the `.md` files in `.kirsch/commands`, and the `.md` files in `.kirsch/agents`.

**What it gates.**

- the project's `policy.allow` entries;
- the project's slash commands and agent profiles, which are not loaded until the set is trusted;
- every project value that loosens something: a limit raised above the layer below, a `compaction.*` or `provider.request_timeout_seconds` change in either direction, a higher `patch_approval`, wider `patch_auto_paths`, a higher `patch_auto_max_lines`.

**What it does not gate.** Anything that only tightens: `policy.deny`, `patch_ask_paths`, a lower limit, a lower patch level. These apply at once, with no trust.

**When it lapses.** Trust holds only while the files are exactly as you trusted them: the same paths and the same bytes, with none added and none removed. Change one by a byte and the next start shows `project files not trusted: run kirsch trust to use ...`, and the loosening values stop applying until you run `kirsch trust` again. Trust for one workspace does not carry to another.

**What it does not cover.** Trust covers the bytes of the files, not what a trusted entry runs. A trusted `make *` runs whatever the repository's Makefile says. Read a project's files before you trust them.

`/status` shows `project files trusted (N files)` or `project files not trusted`, and `kirsch doctor` has a `trust` line.

## The tunable limits

Fifteen limits are keys you can set. Each default equals the value Kirsch used before the key existed. A value outside its range is ignored with a warning that names the key and the range, and the value from the layer below is kept. Kirsch never clamps a value to the nearest end.

| Key | Default | Range | A project file may |
|---|---|---|---|
| `agent.max_tool_rounds` | 25 | 1 to 200 | lower it; raise it after trust |
| `agent.unknown_tool_retries` | 2 | 0 to 5 | lower it; raise it after trust |
| `agent.loop_threshold` | 3 | 2 to 10 | lower it; raise it after trust |
| `compaction.trigger_percent` | 75 | 50 to 90 | change it only after trust |
| `compaction.keep_recent_turns` | 4 | 2 to 20 | change it only after trust |
| `compaction.min_turns` | 6 | 4 to 50 | change it only after trust |
| `tools.command_output_kib` | 200 | 16 to 1024 | lower it; raise it after trust |
| `tools.max_command_timeout_seconds` | 300 | 10 to 1800 | lower it; raise it after trust |
| `tools.read_file_default_lines` | 500 | 50 to 5000 | lower it; raise it after trust |
| `tools.search_max_results` | 50 | 10 to 500 | lower it; raise it after trust |
| `tools.list_max_entries` | 1000 | 100 to 10000 | lower it; raise it after trust |
| `provider.retry_attempts` | 3 | 1 to 6 | lower it; raise it after trust |
| `provider.request_timeout_seconds` | 600 | 30 to 3600 | change it only after trust |
| `ui.paste_warn_kib` | 8 | 1 to 1024 | not at all (global only) |
| `ui.preview_lines` | 10 | 3 to 100 | not at all (global only) |

Two pairs are checked after the files merge. `compaction.keep_recent_turns` must be less than `compaction.min_turns`, and `policy.default_command_timeout_seconds` (60 by default) must not be more than `tools.max_command_timeout_seconds`. When a pair breaks, Kirsch drops the keys of that pair from the highest layer that set either one, warns with both key names, and keeps the values from the layer below.

`provider.request_timeout_seconds` is a stall timeout: a request fails when no bytes arrive for that long, and a reply that keeps arriving is never cut. `tools.search_max_results` is the default for `search_code` and also the cap on a `max_results` the model asks for.

## Worked examples

Every block below is loaded by a test through the real config loader. Each gives no warning, except the project file in [A project file that loosens, and so needs trust](#a-project-file-that-loosens-and-so-needs-trust), which warns until you run `kirsch trust`.

### A minimal global file

Switch the default endpoint to Anthropic and turn on the debug log, so that a warning has somewhere to go. Export `ANTHROPIC_API_KEY` in your shell.

```toml
# ~/.config/kirsch/config.toml
[provider]
default = "anthropic"

[telemetry]
debug_log = true
```

### A cautious global setup

Fewer tool rounds, shorter command output, a spending cap, grants off, and a deny list for the commands you never want run. Patches keep asking, which is the default, and is written out here so the file says what you mean.

```toml
# ~/.config/kirsch/config.toml
[telemetry]
debug_log = true

[agent]
max_tool_rounds = 15

[tools]
command_output_kib = 100

[session]
max_cost_usd = 5.00

[policy]
require_approval_for_commands = true
allow_session_scoped_grants = false
deny = ["git push *", "sudo *", "rm -rf *"]
patch_approval = "ask"
```

`deny` is a guard against the obvious forms of a command, not a sandbox. Read [Command approvals](Command-approvals) before you rely on it.

### A project file that tightens

A repository can make Kirsch stricter for everyone who works in it, with no trust step. Lower limits, more deny entries, more paths that always ask:

```toml
# <workspace>/.kirsch/config.toml
[agent]
max_tool_rounds = 15

[tools]
command_output_kib = 64
read_file_default_lines = 200

[policy]
deny = ["npm publish *", "git push *"]
patch_ask_paths = ["deploy/**"]
require_approval_for_commands = true
allow_session_scoped_grants = false
```

### A project file that loosens, and so needs trust

Allow entries, a higher limit and a higher patch level all loosen the policy, so each applies only after `kirsch trust`:

```toml
# <workspace>/.kirsch/config.toml
# needs trust
[agent]
max_tool_rounds = 50

[policy]
allow = ["go test ./...", "go vet ./...", "cat *.md"]
patch_approval = "edits"
```

Until you trust it, Kirsch ignores the limit and the patch level with a warning that says to run `kirsch trust`, and shows `project files not trusted: run kirsch trust to use 3 allow entries from .kirsch`. After `kirsch trust` all three apply. Edit the file and the prompt returns.

Before you trust a project that sets `patch_approval` above `ask`, read the security cost in [Patch approval](Patch-approval#the-security-cost).

## Where to go next

- [Command approvals](Command-approvals): allow entries, wildcards, deny, grants.
- [Patch approval](Patch-approval): the four levels and the paths that always ask.
- [Hooks](Hooks): commands that Kirsch runs at the four points of a session, and how project hooks need trust.
- [Every key, with ranges and scope](https://github.com/djm56/kirsch/blob/main/doc/configuration.md#key-reference).
