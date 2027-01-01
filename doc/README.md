# Kirsch — Documentation

> The help overlay's footer points readers at the project page on GitHub, `github.com/djm56/kirsch`, where the terminal is wide enough to show the link. [`usage.md`](usage.md) is the usage guide.

`doc/` is for **people using Kirsch**. It contains:

| Document | Covers | State |
|---|---|---|
| [`install.md`](install.md) | Install (release binary, build from source; `go install` works from v0.3.0), first-run setup, API key | Written |
| [`configuration.md`](configuration.md) | Every key in `config.toml`, its default, and what it does — global vs project precedence | Written |
| [`providers.md`](providers.md) | Endpoints and both wire formats (Messages and Chat Completions), recipes for LM Studio, Ollama (not yet checked against a live server) and a Chat-format gateway, offline mode, the model catalog, the `main`, `compact` and `quick` roles, `/model` switching, and the data-flow notice | Written |
| [`usage.md`](usage.md) | Key bindings, slash commands, the approval model, sessions and resume | Written |
| [`how-it-works.md`](how-it-works.md) | A short architecture overview: the parts, providers, tools and the workspace boundary, patch-only editing, approvals, untrusted tool output and the session log | Written |
| [`hooks.md`](hooks.md) | Hooks: the commands Kirsch runs at the start of a session, after a patch, after a command and at the end; the payload each receives, the response a `session_start` hook may give, how a hook can only tighten, what happens when a hook fails (warn, block, the read-only state, exit codes), project hooks and trust, what you see, hooks in `kirsch run`, security notes, known limits, and a worked example | Written |
| [`headless.md`](headless.md) | `kirsch run`: the flags, the exit codes, the event stream and its schema, the approval file and its keys, shadow and worktree runs, and a driver example | Written |
| [`sessions.md`](sessions.md) | Checkpoints and `/undo`, and where each other session topic is documented | Written |
| [`troubleshooting.md`](troubleshooting.md) | `kirsch doctor` output explained, common failures and what they mean | Written |

**Everything about building Kirsch lives in [`plan/`](../plan/) instead.**
Build notes do not belong in this folder.
