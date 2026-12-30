# Hooks

A hook is a command you configure that Kirsch runs at four points of a session: when a session starts, after a patch is applied, after a command finishes, and when a session ends. The hook receives a JSON description of the event. It can keep a log, run a check, start a notifier, or, at the start of a session, add text to the model's instructions and refuse commands. This page is a short guide. The full reference is [`doc/hooks.md`](https://github.com/djm56/kirsch/blob/main/doc/hooks.md) in the repository, and the keys are in [`doc/configuration.md`](https://github.com/djm56/kirsch/blob/main/doc/configuration.md#key-reference).

> **Version note.** Hooks are new in the 0.4 line and are not in a released build yet. A v0.3.0 build has no hooks. The old single `[hooks]` table is refused: write one `[[hooks]]` table per hook.

## What a hook is

- **An ordinary program.** It runs as your account, with your privileges and no sandbox.
- **Started directly.** The `run` key is a list, the program and then its arguments. No shell reads it, so `;`, `$(...)` and quotes in it have no special meaning.
- **One at a time.** Kirsch waits for a hook to end, or for its `timeout`, before it goes on. Hooks of one event run in order: the global file's, then the project file's.
- **Optional.** With no hook configured, a session behaves as it did before hooks existed.

A hook is a `[[hooks]]` table in your global config file or in a project's `.kirsch/config.toml`. It has five keys: `name`, `event`, `run`, `timeout` (`"5s"` by default, at most `"60s"`) and `on_error` (`"warn"` by default, or `"block"`). A failed hook always shows one warning line. With `on_error = "block"`, a failed `session_start` hook stops the session from starting, and a failed `patch_applied` or `command_finished` hook puts the session in a read-only state in which the model can only read.

## An example

A hook that appends each applied patch to a log, one JSON object per line.

```sh
#!/bin/sh
# record-patch: append the patch_applied payload from stdin to a log file.
# The payload is data. This script only copies it; it never passes any part of
# it to a shell or evaluates it.
set -eu
log="${HOME}/.local/state/kirsch-patches.jsonl"
mkdir -p "$(dirname "$log")"
cat >> "$log"
printf '\n' >> "$log"   # the payload has no trailing newline
```

```toml
# ~/.config/kirsch/config.toml
[[hooks]]
name     = "record-patch"
event    = "patch_applied"
run      = ["record-patch"]
timeout  = "5s"
on_error = "warn"
```

`record-patch` must be an executable file on `PATH`, or `run` must give a path with a `/`. The log holds whole diffs, which the model wrote and which may contain secrets. Its permissions follow your `umask`; run `umask 077` first if it must stay private.

## Three safety rules

1. **Project hooks need trust.** A hook in a project's `.kirsch/config.toml` is ignored until you run `kirsch trust`. `kirsch trust` lists each hook's exact command first. Trust covers the text of the config, not the file a hook runs: if a project hook runs a script from the repository, a later edit to that script is not seen. A worktree is a separate root with its own trust: run `kirsch trust --workspace .kirsch/worktrees/<name>` for it, or its project hooks stay ignored.
2. **A hook can only tighten.** What a hook prints is read only for `session_start`, and only two fields count: `context` (text added to the model's instructions, in a labelled block that tells the model it overrides nothing) and `deny` (commands to refuse). Nothing a hook prints can allow a command, approve a patch or change a setting.
3. **Treat the payload as untrusted.** The diff, the file names and the command line were written by the model. Never pass them to a shell or `eval`, and never build a path from them without checking it.

A hook also receives your environment, minus the variables whose names look like secrets. That is a filter on names only. A secret in a variable with any other name still reaches every hook, so read a hook's credentials from a file.

## Seeing what hooks did

`/hooks` lists every configured hook and the context they added. `kirsch doctor` lists them without running them. Each run is recorded in the session file.

## Where to go next

- [Configuration](Configuration): where the config files live, and project trust.
- [The reference, `doc/hooks.md`](https://github.com/djm56/kirsch/blob/main/doc/hooks.md): the events, every payload and response field, failure behaviour, the exit codes in `kirsch run`, and the known limits.
