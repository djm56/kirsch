# Command approvals

How Kirsch decides whether a command the agent wants to run runs silently, asks you, or is refused. Setup for the files themselves is on [Configuration](Configuration); the same decision for file changes is on [Patch approval](Patch-approval). The exact reference is in [`doc/configuration.md`](https://github.com/djm56/kirsch/blob/main/doc/configuration.md#policy).

> **Version note.** `[policy] allow`, `[policy] deny`, wildcards in allow entries, the path check on wildcard-covered words, command splitting and project trust shipped in v0.2.0 (released 2026-12-17; see the [changelog](https://github.com/djm56/kirsch/blob/main/CHANGELOG.md)). One change to the path check is not in v0.2.0: reading a relative word against the folder the command runs in, and asking when that folder is absolute or holds `..`, is in the code after v0.2.0 and is listed under `[Unreleased]` in the changelog. The section below marks it. A v0.1.5 build ignores all of this: it has no `allow` or `deny` setting, so `deny` refuses nothing and only the built-in list runs silently.

## How a command is decided

Kirsch runs a command with no shell, so it works on the argument list, cut into parts at each element that is exactly `&&`, `||`, `;`, `|` or a newline. It decides in this order:

1. **Deny first.** A command with a part that matches a `[policy] deny` entry is refused, whatever else is set. It never asks.
2. **Shells and runners always ask.** `sh`, `bash`, `env`, `xargs`, `timeout`, `sudo`, `ssh` and the like ask even when `policy.require_approval_for_commands` is `false`. No allow entry can allow one.
3. **The allowlist runs silently.** The built-in list is exactly `go build`, `go test`, `git log` and `ls`, each with nothing after it. Your `[policy] allow` entries are added to it.
4. **Every part must qualify.** A command joined with `&&`, `||`, `;`, `|` or a newline runs silently only when each part matches on its own. A command holding `$(`, a backtick or `eval` never matches.
5. **Anything else asks**, unless a session grant covers it, or you set `require_approval_for_commands = false`, in which case it runs.

## Allow entries

An entry is words separated by spaces, with no quoting. It is matched against the start of the command's argument list.

- Without a trailing ` *` the entry matches only that exact command. `go test ./...` runs `go test ./...` and nothing longer.
- A trailing ` *` lets it match longer commands. `go test *` matches `go test ./...` and `go test -run Parse ./internal/config`.

### Wildcards

A word that holds `*`, `?` or `[` is a pattern, read the way Go's `path.Match` reads it. `*` matches any run of characters, `?` one character, `[a-z]` one character from the class. The rules:

- **One argument.** A pattern word matches exactly one argument of the command. It never covers two. `cat *.md` matches `cat README.md` and not `cat a.md b.md`. An argument that itself holds a space, such as a file called `my notes.md`, is still one argument, so `*` covers the space inside it.
- **Never a `/`.** `cat *.md` matches `cat README.md` and not `cat docs/a.md`. The word as a whole is matched, so `go test ./internal/*` matches `go test ./internal/config` and not `go test ./internal/config/sub`.
- **A trailing `*` still means any further arguments.**
- **A backslash** in a word after the first escapes the next character, with no warning: `grep a\.b` matches the argument `a.b`.

### The first word

The first word is the command name, and it must be plain. An entry is refused, with a warning, and the other entries still apply, when:

- it is empty, or a bare `*`;
- its first word holds a wildcard (`*  build`);
- its first word is a shell or runner (`sh *`, `env *`);
- a word holds a malformed pattern, such as an unclosed `[`;
- it could never match, because it holds `&&`, `||`, `;`, `|`, a newline, `$(`, a backtick or `eval`.

The warning goes to the debug log and to `kirsch doctor`. A refused allow entry is not shown at start: the command it would have allowed asks instead.

### The path check on wildcard-covered words

When a pattern word, or a trailing `*`, covers an argument, Kirsch reads that argument as a path. An absolute path, and in v0.2.0 a relative one too, is read against the workspace root. **After v0.2.0 (unreleased):** a relative path is read against the folder the command runs in. The entry matches only if the path resolves inside the workspace (symbolic links followed), holds no `..` component, and is not on the path denylist (`.env`, `.env.*`, `*.pem`, `*.key`, `.git`, `.kirsch`, `.ssh`, SSH private keys). Otherwise the command asks. A word starting with `~`, and an absolute path outside the workspace, never pass. After v0.2.0 (unreleased), a relative word run in a folder that is absolute or holds `..` also asks. Words you wrote without a wildcard are not checked.

So `cat *.md` runs `cat README.md` silently and asks for `cat .env.md`, because `.env.*` is on the denylist. And `make *` no longer runs `make -C ../other` silently.

After v0.2.0 (unreleased), the check reads a relative path against the folder the command runs in. In every build it does not read an option written as `--file=.env`. It does not follow a program that changes folder from its own arguments: in `make -C sub`, `git -C sub` or `tar -C sub`, the words after the `-C` flag are read against the command's folder, not against `sub`. A symbolic link inside `sub` that points outside the workspace can be reached through such a word. When it cannot tell, it fails and the command asks.

## Deny entries

`[policy] deny` lists commands Kirsch refuses outright. A refused command returns `command denied by policy: matches deny entry "git push *"` to the model, with no card.

- **Same form as allow.** Words, a trailing ` *` for any further arguments, and the same patterns in the later words. `git push *` matches `git push` with nothing after it too. Without the trailing `*` the entry matches only that exact command.
- **Checked first,** per part of the command, before the allowlist, session grants and the shell rule. It holds when command approval is off and under every agent profile.
- **The first word** matches by base name, case-folded: `git push *` also matches `/usr/bin/git push` and `GIT push`. It may not hold a wildcard, but a shell or runner is allowed there: `sudo *` works.
- **No path check.** Deny entries match the words as written.
- **Project deny entries apply with no trust.** A deny rule can only tighten, so a project file's entries add to the global ones at once.
- **A refused deny entry is shown at start,** as a notice and in the debug log, because a dropped deny rule leaves a command unblocked.

## Session grants

On a command card, `a` approves the command and stops asking about it for the rest of the session. The grant is the literal command prefix on the card, so a `*` in a granted command is an ordinary character. A compound command, or one Kirsch cannot split, offers only `y`. Grants are never offered for file changes. They are off while another Kirsch runs in the same workspace, and `policy.allow_session_scoped_grants = false` turns them off everywhere; a project file may set that to `false`. A deny entry beats a grant. There is no "always" key: a permanent approval is an allow entry you write by hand.

## Worked examples

Every block below is loaded by a test through the real config loader.

**A global allowlist.** Run the tests and read Markdown files without a card:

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

What that does:

| Command | Result |
|---|---|
| `go test ./...` | runs silently (exact entry) |
| `go test ./internal/config` | runs silently (`*` covers one argument, no `/` in it) |
| `go test -v ./...` | asks (the entry is exact; it has no trailing `*`) |
| `cat README.md` | runs silently |
| `cat docs/a.md` | asks (`*` never matches `/`) |
| `cat .env.md` | asks (on the denylist, so the path check fails) |
| `ls -la` | runs silently (`ls *` covers any arguments inside the workspace) |
| `ls ../other` | asks (outside the workspace) |

**A global deny list.** No pushes, no `sudo`, no recursive removal:

```toml
# ~/.config/kirsch/config.toml
[policy]
deny = ["git push *", "git push --force* *", "sudo *", "rm -rf *"]
```

`git push --force-with-lease origin main` is refused by the second entry as well as the first: the pattern word `--force*` matches one argument, then `*` takes the rest.

**A project file with deny entries.** These apply with no trust:

```toml
# <workspace>/.kirsch/config.toml
[policy]
deny = ["npm publish *", "terraform apply *"]
```

**A project file with allow entries.** These apply only after `kirsch trust`:

```toml
# <workspace>/.kirsch/config.toml
# needs trust
[policy]
allow = ["go test ./...", "cat *.md"]
```

**Entries Kirsch refuses.** Each of the four entries below gets a warning and is dropped, and the file's other entries still apply. Each is its own block, so that a test checks every one: the first has a wildcard in its first word, the second a shell as its first word, the third is a bare `*`, and the fourth has an unclosed bracket:

```toml
# ~/.config/kirsch/config.toml
# invalid example
[policy]
allow = ["*  build"]
```

```toml
# ~/.config/kirsch/config.toml
# invalid example
[policy]
allow = ["sh *"]
```

```toml
# ~/.config/kirsch/config.toml
# invalid example
[policy]
allow = ["*"]
```

```toml
# ~/.config/kirsch/config.toml
# invalid example
[policy]
allow = ["go test [a"]
```

## Warnings

**Existing allow entries may now match more.** An entry that holds `*`, `?` or `[` in a word before the end used to treat it as an ordinary character. It is now a pattern, so it matches more than it did. Check your `policy.allow` entries for these characters. An entry with a backslash in a later word now escapes the next character, and an entry ending in ` *` now asks when a word it covers is a path outside the workspace, on the denylist, or starting with `~`. Built-in entries and session grants are unchanged.

**Deny is a guard against obvious forms, not a sandbox.** Kirsch sees the words of the command as written. `git -C . push` and `git -c x=y push` are not caught by `git push *`, because the option words sit where the entry expects `push`. The same holds for `env git push`, for `git push` inside a script, and for any program that runs another. Those commands are not refused: they ask like any other command while command approval is on, and a shell or runner asks even when it is off. With command approval off, `git -C . push` runs without asking. If you need certainty, keep `policy.require_approval_for_commands` on and read each card.

**Trust does not cover what an entry runs.** A trusted project entry such as `make *` runs the repository's Makefile. Combined with a patch level that auto-approves edits, it can run code with no prompt: see [the security cost on the Patch approval page](Patch-approval#the-security-cost).

**Shells and interpreters.** A shell or runner always asks. A renamed copy of a shell, and an interpreter that can run code, such as `python` or `make`, is not caught: it is treated like any other command, so with approval off it runs without asking.
