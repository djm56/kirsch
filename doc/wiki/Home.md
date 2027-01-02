# Kirsch

Kirsch is an open-source, **terminal-native coding agent written in Go**. It works inside a Git repository, investigates your code, proposes small reviewable patches, and runs commands under a policy you control. By default every patch waits for your approval and nothing is written without it; you can choose a patch approval level to change that, and the default stays `ask`.

**Current release:** v0.4.0 (2 January 2027) — adds `kirsch run` for headless runs, `--worktree`, hooks, the `git_commit` tool, a note that tells you when patches were applied and no command has run since, and session list and export. v0.3.0 (24 December 2026) was the previous release: it added a second wire format (`openai-chat` endpoints, such as LM Studio; Ollama is supported from its documentation and not yet checked against a live server), local endpoints with `auth = "none"` and model discovery, offline mode, cache hygiene with a cache-waste line in `/status`, and a quota gauge with `kirsch usage`. v0.2.1 (22 December 2026) was a patch release on v0.2.0: the path check reads a relative word against the folder the command runs in, `kirsch trust` warns about a project `policy.deny` that is not a list of strings, plus documentation. v0.2.0 (17 December 2026) added more than one model (a model catalog, roles for each job, and `/model`), retries with a fallback endpoint, patch approval levels, command deny rules and wildcards, and project trust. See the [changelog](https://github.com/djm56/kirsch/blob/main/CHANGELOG.md), the [v0.4.0 release page](https://github.com/djm56/kirsch/releases/tag/v0.4.0), the [v0.3.0 release page](https://github.com/djm56/kirsch/releases/tag/v0.3.0), the [v0.2.1 release page](https://github.com/djm56/kirsch/releases/tag/v0.2.1) and the [v0.2.0 release page](https://github.com/djm56/kirsch/releases/tag/v0.2.0).

## Links

- **User documentation:** [maidens.co.za/kirsch/docs/](https://maidens.co.za/kirsch/docs/)
- **Releases:** [github.com/djm56/kirsch/releases](https://github.com/djm56/kirsch/releases)
- **Issues:** [github.com/djm56/kirsch/issues](https://github.com/djm56/kirsch/issues)

## Quick start

Download a release archive from the [releases page](https://github.com/djm56/kirsch/releases). On Linux (Intel or AMD):

```bash
curl -fL https://github.com/djm56/kirsch/releases/download/v0.4.0/kirsch_0.4.0_linux_amd64.tar.gz | tar -xz kirsch
./kirsch doctor
```

The [install page](https://maidens.co.za/kirsch/docs/install/) has the other platforms and the checksum check. `go install` doesn't work for v0.2.1 or earlier; it works from v0.3.0, so name the version (`@v0.4.0`).

## What it does

- Investigates code: reads, lists, searches files, shows diffs
- Proposes small unified-diff patches — each waits for your approval by default, and the patch approval levels let you choose otherwise
- Runs commands under a policy: a built-in allowlist, your own allow entries (exact or with wildcards), deny entries, session grants, or explicit approval; shells always ask
- Keeps a durable, resumable local JSONL session log
- Compacts long conversations to stay within the model's context window
- Shows session token counts and cost in the status bar
- Checks the install with `kirsch doctor`
- Shows what each endpoint has used against its quota with `kirsch usage`: added in v0.3.0 (see [Checking your quota](https://maidens.co.za/kirsch/docs/usage/#checking-your-quota))
- Runs one task with no screen using `kirsch run`, with an approval file for what it may do: added in v0.4.0 (see [Running a task](https://maidens.co.za/kirsch/docs/headless/#running-a-task))
- Runs your hooks at the start and end of a session and after a patch or a command: added in v0.4.0 (see [the hooks page](https://maidens.co.za/kirsch/docs/hooks/))
- Lists sessions with `kirsch session list` and exports one as a Markdown document with `kirsch session export --md`: added in v0.4.0 (see [Exporting a session](https://maidens.co.za/kirsch/docs/usage/#exporting-a-session))

## This wiki

| Page | Contents |
|------|----------|
| [Configuration](Configuration) | Where the config files live, layers and precedence, project trust, the tunable limits, worked examples |
| [Command approvals](Command-approvals) | Allow entries and wildcards, deny entries, session grants, the path check, and what deny cannot do |
| [Patch approval](Patch-approval) | The four patch levels, what always asks and what is always refused, `/patches`, and a safe setup |
| [Hooks](Hooks) | Commands Kirsch runs at the start and end of a session and after a patch or a command: what a hook is, one example, and the three safety rules |
| [Development setup](Development-setup) | Requirements, build, test, run from source |
| [Architecture](Architecture) | Package layout, dependency rules, design principles |
| [Contributing](Contributing) | How to contribute, PR process, code standards |
| [Release process](Release-process) | How to tag and publish a release |

The three configuration pages describe v0.2.1: v0.2.0 plus the path-check change, which is marked "in v0.2.1". They do not cover the keys added in v0.3.0 (`api`, `auth = "none"`, `discover`, `[model.compat]`, `offline` and the quota tables), and they do not cover the keys added in v0.4.0 (`[verify]` and the worktree settings; `[[hooks]]` is on the [Hooks](Hooks) page); those are in the [user documentation](https://maidens.co.za/kirsch/docs/), under [`[verify]`](https://maidens.co.za/kirsch/docs/configuration/#verify), [Worktrees](https://maidens.co.za/kirsch/docs/configuration/#worktrees) and [`[[hooks]]`](https://maidens.co.za/kirsch/docs/configuration/#hooks). Each page carries a version note saying what a v0.1.5 build does with the newer keys.
