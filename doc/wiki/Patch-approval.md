# Patch approval

How Kirsch decides whether a file change the agent proposes shows a card and waits, applies at once, or is refused. By default every change waits for you, and with no configuration that is still true. This page covers the setting that changes it, the paths and sizes that always ask, what is always refused, and a recommended safe setup. File locations and trust are on [Configuration](Configuration); commands are on [Command approvals](Command-approvals). The exact reference is in [`doc/configuration.md`](https://github.com/djm56/kirsch/blob/main/doc/configuration.md#patch-approval-levels).

> **Version note.** Patch approval levels, `/patches`, the build and CI ask list, the SSH entries on the path denylist (`.ssh/`, `id_rsa`, `id_dsa`, `id_ecdsa`, `id_ed25519`), matching of denylisted names with the dotless `ı`, and the refusal of a patch in which two changes touch one path shipped in v0.2.0 (released 2026-12-17; see the [changelog](https://github.com/djm56/kirsch/blob/main/CHANGELOG.md)). A v0.1.5 build ignores the keys and asks for every patch, and it has none of the denylist additions or the shared-path refusal. Project trust, which some examples below rely on, also shipped in v0.2.0; the [Configuration](Configuration) page has its note.

## The four levels

`policy.patch_approval` takes one of four values. It is your decision, made in your own config, or for one session with `/patches`. The model can never raise it, and a project file can raise it only after `kirsch trust`.

| Level | Applied without a card | Still asks |
|---|---|---|
| `ask` (the default) | Nothing | Every change |
| `edits` | A change that only edits existing files | A new file, a delete, a rename, a mode change |
| `files` | Edits and new files | A delete, a rename, a mode change, a new executable file |
| `all` | Every kind of change | Only what the rules below hold back, which includes a mode change and a new executable file |

A change the level applies shows no approval card. Its tool card says `(auto-approved by patch level edits)`, with the level's name, and the session log records the same words. Above `ask`, the status bar shows `patches LEVEL` and `/status` has a `patches` part.

## The three tuning keys

All three apply at every level above `ask`.

- **`policy.patch_auto_paths`.** Where automatic approval applies, as globs relative to the workspace. The default is the whole workspace (`["**"]`). A change that touches a path outside these globs asks. An empty list, or one with no usable entry, is ignored with a warning and the whole workspace is kept. To stop automatic approval, set `patch_approval = "ask"`.
- **`policy.patch_ask_paths`.** Globs that always ask, at every level. The default is `[]`, but a built-in list of build and CI files is always on it, and your entries are added. There is no key to remove a built-in entry.
- **`policy.patch_auto_max_lines`.** The most lines one patch may touch, in total over all its files, and still apply without asking, from `1` to `10000`, `200` by default. An edit counts lines added and removed, so a line you replace counts twice. A delete counts every line the file holds. The cap is a total for the whole patch, not a limit per file: ten files of 30 lines each is 300 and asks. It does not add up across separate patches.

### The built-in `patch_ask_paths` list

These files run code on their own: through a build tool, a test runner, a git hook, a shell that loads a folder's settings, an editor task or a CI run. Each entry matches in any folder and ignores upper and lower case:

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

The list is a guard against the common files, not a complete one. Add your own (a `Procfile`, a `docker-compose.yml`, a `lefthook.yml`, anything your project runs) to `policy.patch_ask_paths`.

### Glob syntax

A glob is relative to the workspace and uses `/` on every system. `*` matches any run of characters except `/`, `?` one character, `[a-z]` a class. A segment that is exactly `**` matches any number of whole folders: `**/Makefile` matches `Makefile` and `a/b/Makefile`, and `scripts/**` matches everything below `scripts`. A glob with no `/` matches only at the workspace root. A glob that is empty, starts with `/`, holds a `.` or `..` segment, a backslash, or more than three `**` segments, is refused with a warning and dropped. `patch_ask_paths` globs are matched as written and again after case folding and Unicode normalisation, so they hold back at least as much as they say. `patch_auto_paths` globs are matched exactly: a path spelled in another case asks.

## What always asks

Whatever the level, a change shows a card when:

- a path matches `policy.patch_ask_paths` or the built-in list;
- a path is outside `policy.patch_auto_paths`;
- it changes a file's mode (a patch with `old mode` and `new mode` lines), or creates a file with an execute bit, because an executable bit can make a file run that did not before;
- it touches more than `policy.patch_auto_max_lines` lines, counted as a total over all the files in the patch;
- it changes several files, unless every file in it would be applied without asking. The line total is checked as well, so a patch can ask even when each file alone would pass, because together they go over the cap;
- it is a rename: both the old and the new path are checked;
- it deletes, or renames onto, a file that cannot be counted: unreadable, binary, or over 4 MiB;
- this Kirsch does not hold the workspace lock: a second Kirsch in the same workspace, a lock check that failed, or a Kirsch that has not taken the lock yet. `/patches` and `/status` then say so;
- Kirsch has begun to quit: nothing is applied without asking once it has;
- a stricter [agent profile](https://github.com/djm56/kirsch/blob/main/doc/usage.md#agent-profiles) (`careful` or `read-only`) is in use.

A change whose turn is cancelled after you approved it is not written.

## What is always refused

These are refused at every level, `ask` included, before any card:

- **A path on the denylist.** `.env`, `.env.*`, `*.pem`, `*.key`, the private-key files `id_rsa`, `id_dsa`, `id_ecdsa` and `id_ed25519`, and anything under `.git`, `.kirsch` or `.ssh`. Names are compared after Unicode normalisation and case folding, so `.ENV` and the dotless `ı` spellings `.gıt`, `.kırsch` and `ıd_rsa` are refused too.
- **Anything under `.kirsch/`.** The project's own Kirsch settings, slash commands and agent profiles, which hold the trusted policy.
- **Two changes to one file in one patch.** Kirsch refuses a patch in which two changes name the same file: the same path, a different case, the composed and decomposed Unicode forms of a name (`café.go` written with `é` or with `e` and a combining accent, one file on macOS), the dotless `ı` for `i`, a symlink and its target, two hard links of one file, or a rename source used again. The model is told to send one change per file.

That last rule is deliberate, and it also refuses three shapes that a card could approve in earlier versions. Each needs one patch per file now:

| Shape | Send instead |
|---|---|
| A rename chain in order: rename `b` to `c`, then `a` to `b` | Two patches, in that order |
| A delete of `b`, then a rename of `a` onto `b` | Two patches |
| An edit of `b`, then a rename of `b` to `c` | Two patches |

Two hard links are refused although changing one would not harm the other, because the check cannot tell a hard link from a second spelling of one name.

## `/patches`

- `/patches` shows the session's level and the configured one.
- `/patches LEVEL` sets the level for this session only. Typing it is the approval, so `/patches all` works even when your configuration says `ask`.
- It is never saved: `/new`, a resumed session and the next start all begin at the configured level.
- It is refused while a turn or a compaction is running, and while a `careful` or `read-only` profile is in use.
- It cannot approve what is refused: the denylist and `.kirsch/` stay refused.
- The `a` key is never offered on a patch card, at any level. There is no "always approve patches".

## The `require_approval_for_patches` alias

The old key still works, as an alias of `patch_approval = "ask"`. `true` means `ask`, with no warning. `false` also means `ask`, with a warning that names `policy.patch_approval`, because that key has never turned patch approval off. When `policy.patch_approval` is set as well, it wins. To approve patches automatically, set `patch_approval`.

```toml
# ~/.config/kirsch/config.toml
[policy]
require_approval_for_patches = true
```

```toml
# ~/.config/kirsch/config.toml
# invalid example
[policy]
require_approval_for_patches = false
```

The second block loads, and warns; that warning is why a test treats it as deliberately invalid.

## Project direction

A project file is repository content, so it may move the four keys toward `ask` freely, and away from it only after you run `kirsch trust`:

| Key | Without trust | Only after trust |
|---|---|---|
| `patch_approval` | The same level or a lower one | A higher level |
| `patch_ask_paths` | Entries are always added, because they can only tighten | Not applicable: no trust is needed |
| `patch_auto_paths` | A narrower list: every entry equals a global entry or sits under a global `dir/**` entry | A wider list |
| `patch_auto_max_lines` | The same or a lower number | A higher number |

Until the project is trusted, a value that does not apply is ignored with a warning naming the key, and the tightening values still apply.

## The security cost

**At `edits` or above, an auto-approved patch plus a command that runs without a prompt runs code with no prompt at all.** Example: the agent edits a `_test.go` file, which `edits` applies silently, and then runs `go test`, which is on the built-in allowlist. The test file's code runs on your machine, and you see neither step as a prompt. The same holds for a Makefile, a package script or a CI file that an allowed command or a later CI run executes. That is why the build and CI files ask by default at every level.

The built-in list cannot know your project. **Use `patch_ask_paths` for every file that a command you allow will run**: test files, test fixtures, helper scripts, anything your allow entries execute. A project's trusted `make *` entry together with a level above `ask` is the sharpest case, because the Makefile is on the ask list but whatever it calls may not be.

You can still read each applied patch on its tool card and in `/diff` afterwards. That is review after the fact, not a prompt.

## A recommended safe setup

Start at `ask` and read patches for a while. When you want fewer cards:

1. Use `edits` or `files` before `all`.
2. Name the folders where automatic approval is fine with `patch_auto_paths`.
3. Put everything your allowed commands run on `patch_ask_paths`, test files first.
4. Lower `patch_auto_max_lines` below the default.
5. Keep your allow list narrow.

```toml
# ~/.config/kirsch/config.toml
[policy]
patch_approval = "edits"
patch_auto_paths = ["cmd/**", "internal/**", "doc/**"]
patch_ask_paths = [
  "**/*_test.go",
  "**/testdata/**",
  "**/Procfile",
  "**/docker-compose.yml",
  "**/lefthook.yml",
  "migrations/**",
]
patch_auto_max_lines = 100
```

With that file, an edit to `internal/config/config.go` of 40 lines applies with no card. An edit to `internal/config/config_test.go` asks, because of `**/*_test.go`. A new file asks, because `edits` does not cover it. An edit to `scripts/release.sh` asks, because `scripts/**` is built in. An edit to `README.md` asks, because it is outside `patch_auto_paths`.

## A project file that lowers to `ask`

A repository that wants every change reviewed can say so, and no trust is needed to tighten:

```toml
# <workspace>/.kirsch/config.toml
[policy]
patch_approval = "ask"
```

A repository can also hold back more paths and a smaller cap, again with no trust:

```toml
# <workspace>/.kirsch/config.toml
[policy]
patch_ask_paths = ["deploy/**", "**/Procfile"]
patch_auto_max_lines = 50
```

A project that asks for a higher level than your own needs trust, and you should read it before you give it:

```toml
# <workspace>/.kirsch/config.toml
# needs trust
[policy]
patch_approval = "files"
```

Until you run `kirsch trust`, Kirsch ignores that value with a warning that names `policy.patch_approval`, and your own level stands.
