# Using Kirsch

Kirsch is a terminal-native coding agent. This page covers the interface: how
the screen is laid out, every key it responds to, every slash command, and the
approval model that stands between a tool and your files.

> **What this page covers.** Kirsch runs real model turns against your
> repository, keeps a durable session log, and resumes it on launch or with
> `kirsch resume`. The layout, the key bindings, the slash commands and the
> approval flow all work as described below. Sections that describe a limit
> say so in place.
>
> The help overlay inside the program (`?`, or `/help`) prints its own short
> table of keys. That table is text only: the key handlers do not read it, so a
> row that is wrong has to be corrected by hand. The table also leaves out some
> keys the program accepts, such as `Home` and `Esc` in Browsing. Where this page
> and the overlay disagree, the program decides what a key does, and this page
> describes that.

---

## Starting it

```bash
kirsch                       # run in the enclosing Git repository
kirsch resume                # resume the most recent session for this workspace
kirsch --new                 # start a fresh session even when a previous session exists
kirsch --workspace ~/code/x  # run against a directory you name
kirsch --debug               # also write a structured debug log
kirsch --budget-usd 5        # cap this run's session cost at $5; 0 means no cap
kirsch --model anthropic     # use one endpoint as main, recorded in the session (or anthropic/<its model>)
kirsch --agent review        # use one agent profile for this run; "none" means no profile
kirsch --offline             # call only endpoints on this machine (loopback); refuse the rest
kirsch --worktree t1         # work in the git worktree .kirsch/worktrees/t1, made if it is not there
kirsch --worktree auto       # the same, in a new worktree with a generated name
kirsch resume --worktree t1  # resume the last session of worktree t1; it never makes one
kirsch doctor --offline      # check the install as `--offline` would run it
kirsch trust                 # list this project's config, commands and agent profiles, ask, and record trust
kirsch trust --yes           # the same, without asking
```

`kirsch resume` picks up the most recent session for this workspace, including
its session grants. If another Kirsch is already running in the workspace, it
starts a fresh session instead and says so. `kirsch --new` starts a fresh
session even when a previous session exists.

`--model` takes an endpoint name, or `endpoint/model` where the model is the one
that endpoint is configured with. Anything else stops the start with an error
naming `--model`. It does not write the config file. The choice is recorded in the
session, so a later `kirsch resume` of that session restores it unless you have
switched since. When you resume a session with `--model`, the flag wins over the
model the session last used. [Switching model mid-session](#switching-model-mid-session)
covers the rest.

`--agent` takes the name of an agent profile, or `none` for no profile. A name
Kirsch does not know stops the start with an error that names `--agent` and lists
the names it does know. The profile applies to this run, and the choice is
recorded in the session. [Agent profiles](#agent-profiles) says what a profile
does and how it interacts with `--model`.

`--offline` makes Kirsch call only endpoints on this machine, the same as
`provider.offline = true` in the global config file. The flag can turn it on and
cannot turn it off. A start with a remote main, compact, quick or fallback endpoint,
or a remote `--model` or `--agent`, stops with an error that names the setting and
the endpoint, and `/model` leaves remote endpoints out. The built-in default
endpoint is remote, so offline mode needs a loopback endpoint set as main, or
`--model` naming one (`kirsch --offline --model local`); with `--model` given the
configured main is not checked and never comes into use. [Offline mode](configuration.md#offline-mode) has an
example and the limits. The status bar shows `offline` while it is on.

`kirsch trust` records that you trust this workspace's project files: its
`.kirsch/config.toml`, its `.kirsch/commands` and its `.kirsch/agents`. It lists
each file and each `policy.allow` entry, then asks. `--yes` skips the question.
Trust covers the exact bytes of every file in the set, so any change, addition
or removal needs trust again, and `kirsch trust` then says what changed. Trust
decides whether the project's `policy.allow` entries apply and whether its
commands and agent profiles load; until it is given, none of them does, and a
notice at start says how many were left out. A project
config that is a symlink is ignored whole, with a warning. `--yes` can be run by
any process of your account, so it does not stop a program you run. The rules are in
[Allow entries and project trust](configuration.md#allow-entries-and-project-trust).

Kirsch works inside one directory and never outside it — the **workspace**. With
no flag it is the enclosing Git repository; `--workspace` names one explicitly.
The project name in the header is that directory's base name.

The debug log goes to `$XDG_STATE_HOME/kirsch/debug.log`, or
`~/.local/state/kirsch/debug.log` when that variable is unset. It never writes
to stdout or stderr, so it cannot corrupt the display. `KIRSCH_DEBUG=1` turns it
on without the flag.

---

## Working in a worktree

`--worktree <name>` runs Kirsch in a separate git worktree of your repository, on
its own branch, so the work does not touch your main checkout. It works with
`kirsch`, `kirsch resume` and `kirsch run`, and it always takes a value: a name,
or `auto`.

```bash
kirsch --worktree t1
kirsch run --worktree t1 "add a test for X"
```

**What it makes.** The worktree is the folder `.kirsch/worktrees/<name>` in the
main checkout, on a new branch `kirsch/<name>`, started from the commit `HEAD`
has at that moment. From then on the worktree is the workspace: the project
config, the tools, `/diff`, the hooks and the session all use it. Uncommitted
changes, staged changes and untracked files in the main checkout are not carried;
when the main checkout has any, a notice says so. A name has 1 to 40 characters
from `a-z`, `0-9`, `-` and `_`, and starts with a letter or a digit. These names
are reserved: `auto`, `head`, `main`, `master`, `develop`, `development`,
`staging`, `true` and `false`. `auto` makes the name `wt-<date>-<time>-<4 hex>`
(UTC) and always creates; it never reuses a worktree.

**Create or reuse.** A start (`kirsch` or `kirsch run`) creates the worktree when
nothing is at the path, and reuses it when one is. A reused worktree is not reset
or cleaned, so it still holds the earlier session's changes. Kirsch reuses only a
worktree it can check: git lists it, it is on the branch `kirsch/<name>`, it is
not locked, detached or prunable, it belongs to this repository, and its files
were filled in. Otherwise it stops and says which check failed. `kirsch resume
--worktree <name>` only reuses: a name with no worktree is refused, so a typo
makes no branch and no folder. `kirsch resume --worktree auto` is refused, since a
generated name never has a session to resume. A one-word task after `--worktree`
is read as the name, so `kirsch run --worktree fix` makes a worktree called `fix`
and reads the task from standard input.

**Where it is refused.** The flag is refused, with exit 1, together with `--shadow`
(a shadow run promises to write nothing, and a create writes the repository;
`--shadow=false` is allowed), and with `kirsch doctor`, `models`, `usage` and
`trust`. For `kirsch trust` use `--workspace`, as below. A create is refused too
when:

- you are not at the top of the main checkout (`--workspace repo/sub`, or a folder
  inside a linked worktree);
- the repository has no commit;
- `.kirsch/worktrees` is not ignored by git yet; the message gives the line to add,
  `/.kirsch/worktrees/`, for `.gitignore` or `info/exclude`. Kirsch writes neither
  file;
- the branch `kirsch/<name>` already exists;
- git is set to run a program during a checkout, or the repository is a partial
  clone. [Worktrees](configuration.md#worktrees) lists them. The message names the
  setting, and you can make the worktree by hand and start with its name.

**Git version.** Kirsch needs git 2.36 or later, which is the first with
`git worktree list -z`. Kirsch does not read the version. On an older git the
call fails and the start stops with git's own error as the reason, in the form
`kirsch run: worktree: git worktree failed: <git's first line>`; for the missing
`-z` that line is git's "unknown switch" error. The message is documented from
git's option parser and was not run against an old git here.

**Trust.** A worktree is a new root with its own trust, so it does not inherit the
main checkout's. Until you run `kirsch trust --workspace .kirsch/worktrees/<name>`,
its project allow entries, hooks, commands and agent profiles are left out and the start
notice says how many. See
[Allow entries and project trust](configuration.md#allow-entries-and-project-trust).

**Lock, sessions and the record.** Each worktree has its own instance lock and its
own sessions, so two runs in different worktrees do not contend, and `kirsch resume`
in one never finds a session of the other. The session file holds one `worktree`
line (name, relative path, branch, base commit, and whether this start created it).
With `kirsch run --json`, `session_started` carries a `worktree` object with the
same keys and no absolute path; its `base` is the first 12 hex digits of the base
commit, where the session line holds the full commit id. Without the flag the line
has no `worktree` key.
The absolute path goes to standard error only. A removed worktree made again under
the same name has the same session key, so `kirsch resume --worktree <name>` finds
the earlier session; use a new name, or `kirsch --new`, to start clean.

**Exit codes and `--json`.** A refusal exits 1 before any model call, with
`kirsch run: worktree: <reason>` on standard error (`kirsch: worktree: <reason>`
for the interface), and no new exit code is added. With `kirsch run`, a signal
during the create ends git's call and exits with the signal's code (130 for Ctrl+C,
143 for SIGTERM, 129 for SIGHUP). The interface installs no handler before the
start: a signal sent to the kirsch process alone ends kirsch and leaves git to
finish its own call, while Ctrl+C in the terminal reaches git too. With `--json`, a stopped or failed create writes **no stream** to
standard output: no session has started, so there is no `session_ended` event, and
the exit code is the whole result. A consumer that waits for `session_ended` must
treat an exit with nothing on standard output as a start failure, as it already does
for every other failure before the session starts.

**A sparse checkout stays sparse.** When the main checkout uses `core.sparseCheckout`,
git gives the worktree the same patterns, so the worktree holds only the paths they
keep. The model sees only those paths, and a task that needs a file outside them
cannot find it. Kirsch does not turn sparse checkout off.

**Cleaning up.** Kirsch never removes a worktree, a branch or a registration, and
never prunes or unlocks one. When you are done:

```bash
git worktree remove .kirsch/worktrees/t1   # the folder and its registration
git branch -D kirsch/t1                    # the branch, merged or not
```

`git branch -D` deletes the branch even when its commits are merged nowhere, so
check first with `git log kirsch/t1` that nothing there is wanted. A create that
fails part way leaves what it made: a worktree that git registered but did not
fill is refused on the next start as incomplete, and a failed `git worktree add`
can leave empty `.kirsch` and `.kirsch/worktrees` folders. Remove an empty one with
`rmdir`; there is nothing in it. After an interrupted create, `git worktree list`
and `git branch --list 'kirsch/*'` show what is left.

---

## Listing your models

```bash
kirsch models          # the endpoints in your global config, with their models and roles
kirsch models --json   # the same rows as a JSON array
```

`kirsch models` prints one row for each endpoint in your global config: the
endpoint's name, the model it sends, that model's context window and output
limit, its pricing, and the roles that send requests to it. It reads
`config.toml` from the global config folder, and the model table from
`models.toml` in the same folder. That folder is `$XDG_CONFIG_HOME/kirsch`, or
`~/.config/kirsch` when `XDG_CONFIG_HOME` is unset. It never reads a project
file, and it does not look for a workspace, so it works outside a Git
repository. `--workspace` has no effect on it. The endpoints, the catalog and the
roles these rows show are explained in [Providers and models](providers.md).

This example was captured on 2026-12-15 from a folder outside any repository,
with no `config.toml` and no `models.toml`, so the built-in table is used:

```
ENDPOINT   MODEL              WINDOW   MAX OUTPUT  PRICING    ROLES
anthropic  claude-sonnet-5-5  1000000  128000      per_token  -
opencode   minimax-m3         512000   131072      per_token  main, compact, quick
```

The columns:

- **ENDPOINT** and **MODEL** are the endpoint's name from its `[provider.<name>]`
  table, and the model id it sends.
- **WINDOW** and **MAX OUTPUT** are the context window and the output limit, in
  tokens. For a model the table does not list, they are fallback figures.
- **PRICING** is `per_token` (billed per token), `flat` (a subscription, so no
  money is shown), or `unknown` (no price). `(unverified)` means the table marks
  that model's figures as not yet checked against the provider. `unknown (not in
  catalog)` means the table has no row for the model at all.
- **ROLES** lists the roles that send requests to the endpoint: `main`,
  `compact`, `quick`, and `fallback 1`, `fallback 2` and so on, counted from the
  first entry of `[models].fallback`. A role you do not set follows `main`, so
  `quick` appears on the main endpoint's row. `-` means no role. `main` chooses
  the endpoint for a request. `fallback` is used only when a request to `main`
  fails; see [When the main endpoint fails](#when-the-main-endpoint-fails).
  `compact` chooses the endpoint for a compaction's summary request, including
  `/compact`; see [Compaction](#compaction). `quick` sends no request of its own.
  A profile whose role is `quick` runs the main role on that endpoint; see
  [Agent profiles](#agent-profiles).

**Discovered models.** An endpoint with `discover = true` (an `openai-chat`
endpoint only; see [Configuration](configuration.md#key-reference)) is also asked
which models it serves. `kirsch models` sends `GET <base_url>/models` to it, for
example `http://127.0.0.1:1234/v1/models` for LM Studio, and adds one row for each
model id the server returns that is not the endpoint's configured `model`, right
after that endpoint's own row. The request waits at most 2 seconds, follows no
redirect, reads at most 1 MiB of reply and accepts only HTTP 200. It sends
`Authorization: Bearer <key>` when the endpoint has a key, and no header when
`auth = "none"`. Kirsch asks once per run; nothing is stored between runs. The
`/model` picker asks the same endpoints in the same way, and lists what they
return as models you can switch to; see
[Switching model mid-session](#switching-model-mid-session).

A discovered row has `(discovered)` in the ROLES column, because it has no role.
Its figures come from the model table when the table knows the id, and are the
fallback figures otherwise (`known` is then `false`). For an id the table does not
know, PRICING is `flat (not in catalog)` when `base_url` is a loopback address
(`localhost`, a `127.x.x.x` address or `[::1]`, so the server is on your own
machine) and `unknown (not in catalog)` for any other host. Your endpoint's own
row is not changed by discovery. A server may list models that cannot chat, such
as an embedding model; Kirsch lists whatever valid ids it returns.

An id is listed only if it is at most 256 bytes long and holds no space and no
control or other non-printing character. Kirsch leaves out any other id, and `/model`
applies the same rule, so the two list the same ids. An id like that is server
text that could mislead you on screen, and a very long one would be written whole
into the session file when you pick it.

Discovery never makes the command fail. When an endpoint cannot be asked, Kirsch
prints one line to stderr, keeps every configured row, and exits 0. The key is
never in the line:

```
kirsch: models: endpoint "lm": discovery failed: HTTP 500
kirsch: models: endpoint "lm": discovery skipped: no API key (set KIRSCH_LM_KEY or LM_KEY)
kirsch: models: endpoint "lm": skipped 2 model ids: too long or containing spaces or control characters
```

The first form ends with the reason: an HTTP status, `redirect refused`, a
timeout, a reply that is not a model list, or a reply over 1 MiB. The second is
for an endpoint with `auth = "bearer"` and no key in either variable; Kirsch does
not send the request. The third says how many ids the endpoint sent that were left
out under the rule above; the ids themselves are not printed. The other rows are
listed as usual.

`--json` prints the same rows as an indented JSON array. Each object has these
keys:

| Key | Type | Meaning |
|-----|------|---------|
| `endpoint` | string | The endpoint's name |
| `model` | string | The model id |
| `known` | boolean | `false` when the table has no row for the model |
| `context_window` | number | The context window, in tokens |
| `max_output` | number | The output limit, in tokens |
| `pricing` | string | `per_token`, `flat` or `unknown`, with no suffix |
| `unverified` | boolean | `true` when the table marks the model's figures as unverified |
| `roles` | array of strings | The roles on this endpoint, as in the table; `[]` when there are none |
| `discovered` | boolean | `true` for a row found by discovery, `false` for a configured row; a discovered row has `roles` `[]` |

The JSON `pricing` value has no suffix. The `(unverified)` and `(not in
catalog)` wording in the table comes from the `unverified` and `known` keys, and
the `(discovered)` wording from the `discovered` key. Discovery lines go to
stderr, so stdout stays valid JSON.

A problem in `config.toml` or `models.toml` stops the command with the same
message Kirsch prints when it starts, and the exit status is 1. `--json` is
refused with every other command.

---

## The screen

```
 Kirsch ───────────────────────────────────────   header row 1 — wordmark + rule
 my-project ─ main ●                              header row 2 — session line

                                                  transcript (fills)
 ── you ───────────────────────
 │ Fix the Divide validation, and
 ┆ add a test for b == 0

 ▸ read_file calc/divide.go · 4ms · ok            tool card (collapsed)

 I found the issue in... ▌                        streaming assistant

 ──────────────────────────────────────────────   separator rule
 anthropic/claude-sonnet-5-5 · ⠋ thinking · in 12.4k out 980 cache 8.9k/1.2k · $0.04   status bar
 ──────────────────────────────────────────────   separator rule
 > _                                              composer
```

The `cache` figures are tokens read from the cache, then tokens written to it.

**Header — two rows.** `Kirsch` stands alone on the first, with a rule running
off to the right. The second is the session: project name, branch, a `●` if the
worktree is dirty, and `(compacted)` once the session has been compacted. Below
60 columns the branch is dropped, and the dirty marker goes with it. Only the
first row carries a rule.

**Transcript.** Everything that has been said and done, oldest at the top. It
takes whatever rows the rest of the frame does not need.

**Your messages.** Every row of a message you sent starts with a marker and one
space, and the text follows. The marker says how the row joins the one above it.
`│` starts a line you wrote. `┆` continues the line after a space that the wrap
dropped. `┼` continues it with nothing dropped, which happens when the text has no
space to break at in the row, such as a long word. In ASCII mode the markers are
`|`, `:` and `+`. A blank line is drawn as the marker alone. Replies, notices and
error cards have no marker.

**Status bar.** Endpoint and model as `endpoint/model`, the agent profile in use as
`agent NAME` when one is in use, current state, session token totals and cost, and
any active session grants. In offline mode the word `offline` follows the model
(and the agent and patch level, when shown). On a narrow window the agent name is
dropped before the model name is; `offline` is never dropped. Persistent warnings, for
example a recovered session or another Kirsch running in the same workspace,
sit at the right. No narrowing step removes them, but on a very narrow terminal
a long one is cut at the right edge.

**Composer.** One row to start, growing as you add lines up to a fixed maximum
height. Past that maximum the composer scrolls up and down to keep the line you
are typing on in view. A line wider than the terminal is cut at the edge with a
`⋯` marker; the composer does not scroll sideways. While a turn is running it
dims, refuses ordinary typing, and shows `(input disabled, Esc cancels)` at the
right. Some keys still act during a turn, for example `Esc`, `Ctrl+J`, `Alt+Enter`,
`Tab`, `Ctrl+G` and `PgUp`/`PgDn`; the Composing table marks the ones it lists.

**The frame keeps one blank column at each side**, and none at the top or
bottom. A terminal's rows are scarcer than its columns: the layout already
spends every row it has, so a blank row would come out of the transcript, which
at the smallest supported terminal is four rows tall. The right-hand column is
reserved rather than painted, so no row ever ends in trailing whitespace. The
exception is the scrollbar, which is drawn in that column when a transcript runs past
its height and nothing is open over the transcript. Apart from it, both edges show
your own terminal background rather than Kirsch's.

**Sizes.** Kirsch runs from 40×10 upwards. As the window narrows it drops the
status bar's token figures (below 80 columns), then the branch (below 60), and
below 40 replaces the transcript with a `terminal too narrow` notice rather than
rendering something illegible. Below 80 columns the status bar also shortens its
left-hand text as the width shrinks, starting with the grant count, and keeps the
state for as long as it can. As the height shrinks it shrinks the composer, then
drops the two separator rules together, then the header — both of its rows at
once. Nothing panics at any size, and a zero-sized terminal draws nothing at all.

---

## Keys

Kirsch is modal. Which keys do what depends on where the focus is, and the mode
changes only by an explicit key.

### Composing — the default

| Key | Action |
|---|---|
| `Enter` | Send |
| `Shift+Enter` | Newline, where the terminal sends `ESC`+`CR` for it. Works while a turn is running |
| `Alt+Enter` | Newline, same decode path — **Option+Enter on a Mac keyboard produces nothing**. Works while a turn is running |
| `Ctrl+J` | Newline — the one form every terminal can produce. Works while a turn is running |
| `Tab` | While typing a slash-command name (no space yet), complete a unique prefix; an ambiguous or unknown prefix does nothing. In any other text, move to the cards (→ Browsing). Works while a turn is running |
| `Ctrl+G` | Scroll back to the bottom of the transcript and re-pin it. Works while a turn is running |
| `PgUp` / `PgDn` | Scroll the transcript one page. Your typed text, the mode and the selection stay as they are. Works while a turn is running |
| `↑` / `↓` on the first / last row | Previous / next entry from this session's history (up to 100); past the newest, back to your unsent draft. Ignored while a turn is running |
| `Shift+↑` | Move focus to the cards (→ Browsing). Works while a turn is running |
| `Esc` / `Ctrl+C` | Cancel the running turn; if nothing is running, clear the composer |
| `Ctrl+C` twice within 1s | Force quit |

`q` is an ordinary character here — there is no bare-key quit. `?` is an
ordinary character too: a help overlay that fired mid-sentence would make the
composer unusable. Quitting is `/quit`, `/exit`, or `Ctrl+C` twice.

**`Ctrl+G` is worth knowing.** It re-pins the transcript from the composer without
sending anything, so it is the key to reach for when you have scrolled up, decided
not to send, and want the bottom back. It works *during* a running turn, which is
when watching the bottom of a stream is worth the most, and `PgUp` and `PgDn` work
then too. While a turn runs, the composer refuses ordinary typing, but `Ctrl+J` and
`Alt+Enter` still add a newline, and `Esc` still cancels the turn.
`Ctrl+G` moves the viewport and nothing else: your half-typed message, the
selection and the mode are all left exactly as they were. `End` would have been
the obvious key and is not available: the text area already uses it for
end-of-line, as it uses `Ctrl+End` for end-of-input.

**The key-hint line.** On a terminal at least 24 rows tall, the bottom row lists the keys that act in the current focus — `↑↓ history · ⇧↑/Tab cards · /help` in the composer, for example. It goes blank while a modal or confirm prompt is open, and is dropped on shorter terminals.

### Browsing — after `Shift+↑` or `Tab`

| Key | Action |
|---|---|
| `↑` / `↓` | Move the selection between cards and assistant replies; your own messages are skipped |
| `c` | Copy the selected reply (see [Copying](#copying)) |
| `PgUp` / `PgDn` | Scroll without moving the selection |
| `j` / `k` | Scroll one line without moving the selection. Stops at the top and the bottom |
| `Home` / `End` | Top / bottom — `End` re-pins |
| `g` / `G` | Top / bottom, for terminals that swallow `Home` and `End` |
| `Enter` | Tool cards: switch between the 10-line preview and the head line only. On a reply: nothing |
| `d` | Open the full content or diff in a modal. On a reply: nothing |
| `?` | Help overlay |
| `Tab` / `Esc` | Back to the composer — does **not** move the view |
| `↓` past the last selectable item | Back to the composer |

Scrolling and selection are separate: `PgUp`/`PgDn` move the view and leave the
selection where it is, `↑`/`↓` move the selection and scroll only as far as they
must to keep it visible. `PgDn`, `j`, `End` and `G` re-pin the transcript and clear
the `↓ N new` indicator when they scroll it to the bottom. `↓` re-pins only if the
scroll it causes reaches the bottom, so a `↓` that stops one row short leaves the
transcript unpinned.

`g`/`G` exist because `Home` and `End` are not universally reachable — macOS
Terminal sends both as a sequence the toolkit does not decode. Kirsch normalises
that on the way in, so the pairs work; `g`/`G` are the belt to that braces.

### An approval is pending

| Key | Action |
|---|---|
| `y` | Approve, this once |
| `a` | Approve and grant for the rest of the session — `run_command` only, and not for a command with more than one part (see [Command splitting](#command-splitting)) |
| `n` | Reject |
| `d` | Open the detail or diff |
| `?` | Help overlay |
| `Esc` / `Ctrl+C` | Cancel the turn — recorded as cancelled, not rejected |
| `Tab` / `Shift+↑` | Re-arm a card that a stray key released |

Every other key is swallowed, and none reaches the composer. A key that is not one of the
above and not a navigation key also *releases* the card: the composer shows
`approval pending — Tab to return to the card`, and `y`, `a` and `n` do nothing until `Tab`
or `Shift+↑` re-arms it. That is deliberate: typing a command while a card waits — the `n`
in `/new` — must not be read as an answer. Navigation keys never release; pasted text is
dropped. `j` and `k` are not navigation keys here, so they release the card.
`PgUp` and `PgDn` are navigation keys: they neither release the card nor scroll
the transcript.

On a repeated tool call card, `a` and `d` do nothing, because that card offers no
session grant and has no detail view. `y` and `n` are the only answers. See
[the approval model](#the-approval-model).

### A modal is open

| Key | Action |
|---|---|
| `j` / `k` / `↑` / `↓` | Scroll one screen row |
| `PgUp` / `PgDn` | Scroll a page |
| `g` / `G` / `Home` / `End` | Top / bottom |
| `Esc` | Close, returning to whatever mode you were in |
| `?` | Also closes the help overlay |

Closing returns you to the *previous* mode, so `Esc` from a modal opened over a
pending approval puts you back at the approval, not at the composer.

Long lines wrap in a modal, and the modal scrolls by screen row, so a wrapped line
takes as many rows as it needs. In a `read_file` view the line number shows on the
first row only, and the rows below it leave the number columns blank. In a diff, the
marker (`+`, `-` or a space) shows on the first row of a code line, and the rows below
it start with a blank column. A `@@` line wraps flush to the left edge of the text.
The help overlay does not wrap: its lines are cut at the edge, as before.

### A confirm prompt is up

One-line questions — "Discard the running turn and start a new session?",
"Clear 2 session grants?", "Paste 12KB into the composer?" — appear
immediately above the composer, not over the status bar.

| Key | Action |
|---|---|
| `y` | Yes |
| `n` / `Esc` | No |

`Esc` is not spelt out on the prompt itself: it does the same thing as `n`, the
row already names a way out, and the cells it would cost come straight out of
the question — which at 40 columns is the part being truncated.

### Everywhere

`Ctrl+C` is context-dependent by design: it cancels a running turn, and
otherwise arms a force quit. Two presses inside a second always quit, from any
mode.

**Pasting** is literal — pasted text is never interpreted as keys, and newlines
in it are preserved. Pasted tabs become spaces in the composer, so tab-indented
text arrives with space indentation. A terminal that does not send a paste as
one block delivers each tab as a Tab key press instead: the first moves focus
to the cards, where the text that follows is read as card keys and not typed.
A paste over 8KB asks first. A paste that arrives while an overlay is open is
discarded rather than queued, so text cannot appear in a composer you could not
see it landing in.

---

## Scrolling and pinning

The transcript is **pinned to the bottom**. New content while pinned keeps it
pinned, so a running turn stays in view without you touching anything.

Scrolling up **unpins** it, and a `↓ 3 new` indicator appears at the bottom
right counting what has arrived since. The view then stays exactly where you put
it: typing does not drag it back, and neither does returning to the composer
with `Esc`. Reading scrollback is a deliberate act and Kirsch does not undo it
for you.

It re-pins when you:

- scroll back to the bottom yourself,
- press `Ctrl+G` in the composer,
- press `End` or `G` while browsing,
- send a message, or
- submit a slash command.

A slash command re-pins because it is a request and its answer belongs on
screen. The exception is an unknown command. It answers in the dim hint under
the composer and puts nothing in the transcript, so re-pinning would cost you
your place to report a typo.

**The scrollbar.** When the transcript is taller than its rows, a one-column bar sits
in the right-hand margin, beside the transcript. Its track is `│` and its thumb is `┃`.
The thumb shows where the view sits: at the top when you are at the start of the
transcript, and at the bottom when it is pinned. Where Unicode is not available (see
below), the track is `|` and the thumb is `#`. The bar is drawn only while the transcript
shows its own lines, and only while nothing is open over the transcript. It is not drawn
while the onboarding or empty-state screen shows, because that screen is not the
transcript's own lines. Kirsch takes no mouse input, so the bar cannot be clicked or dragged.

---

## A reply that stops early

A model stops a reply when it reaches the output limit Kirsch sent with that
request. When that happens Kirsch shows a dim line under the reply, after its
text and above any tool cards from the same reply:

```text
· reply cut off — output limit reached (N tokens)
```

On a terminal whose locale is not UTF-8, the line starts with `.` instead of `·`,
and `-` stands in for `—`.

`N` is the limit sent with that request, as a plain number. The line appears as
soon as the reply stops, and it appears again when you resume the session.
Sessions written before v0.1.2 do not record whether a reply was cut off, so they
show no line.

The line means the model had more to say and the limit stopped it. These help:

- Ask for less in one message, or split the work into two requests.
- Use a model with a larger output limit. Set the model with
  `provider.<name>.model` (see [configuration.md](configuration.md)). Each model
  in Kirsch's table has its own limit. A model that is not in the table gets
  16384 tokens.

A reply made only of thinking, with no text, that is cut off shows the line as
it stops but not after a resume.

**Tool calls in a cut-off reply.** Kirsch does not run any tool call in a reply
that is cut off, including a call that was complete before the cut-off. Each such
call gets a failed result with this text:

```text
not run: the reply was cut off at the output limit before this call was complete; send it again with smaller input, or split the work into smaller steps
```

When the card is drawn live, its head row shows `✗ not run: …`. The head row clips
the text at the frame width, so on a narrow window you see only the start of the
text. Kirsch then sends the next request. The model is told why, and it can ask
again with smaller input or in smaller steps. That round counts toward the turn's
tool-round limit, so a reply that keeps being cut off is stopped by that limit. The
session file keeps each failed result, so `kirsch resume` shows the card again.

---

## Verify before done

When a reply ends with text only, and patches were applied earlier with no command
run since, Kirsch adds a dim note under the reply:

| The note says | What it means |
|---|---|
| `N patches applied; no command has run since the last patch. Test command: go test ./...` | You set `[verify] test_command`; the note names it. `1 patch applied` when the count is one |
| `N patches applied; no command has run since the last patch. No test command is set ([verify] test_command).` | No test command is set |

The note only tells you what happened and names the command. It runs nothing, puts
nothing in the composer and has no key. To run the command, ask for it; the model's
`run_command` call then goes through the usual approval. The model is not told the
note was shown, so what Kirsch sends it is the same with or without the note.

**What triggers it.**

- A patch counts when it was applied. A patch you rejected, one that failed, and a
  patch proposed by a `--shadow` run do not count.
- A command counts when its process ran to an exit, zero or not. A command that you
  or the turn cancelled, that timed out, that a signal ended, or that was refused
  or never started does not count, so the note stays due.
- The note is shown once for each stretch of patches. A second reply with no new
  patch in between does not show it again; the next applied patch starts a new
  stretch.
- No note follows a reply that was cut off at the output limit, a reply made only
  of thinking, or a turn that ended in an error or a cancel.
- `/undo` (when it succeeds), `/new` and resuming a session clear the count. No
  note shows until a patch is applied in the running Kirsch.
- A hook is neither a patch nor a command and changes nothing here.

**The test command.** Set it in your global config file:

```toml
[verify]
test_command = ["go", "test", "./..."]
```

A project file cannot set it. See [`[verify]`](configuration.md#verify) for the
rules and for what a value that does not validate does. An element with a space,
a tab, a double quote or a backslash, or an empty element, is shown in double quotes, so
`["go", "test", "-run", "A B"]` reads `go test -run "A B"`. The note is a
description and not a line to paste into a shell.

**With `kirsch run --json`.** The note is a `nudge` line, `{"type":"nudge","seq":N,"data":{...}}`
(like every line of the stream, it carries a `seq`), whose `data` has `reason` (always `"unverified_patches"` today), `patches` (the
applied patches since the last command that ran, 1 or more) and `command` (the
configured test command as a list of strings, `[]` when none is set). It comes
after the reply's last `text` line and its `usage` and `session_usage` lines, and
before `turn_complete`. It changes no exit code, no `session_ended` field and no
number of turns, and it starts no turn. Without `--json`, `kirsch run` prints
nothing for it. The session file keeps a `nudge` line with the turn, the patch
count and the command.

---

## How replies look

A finished reply is drawn as markdown. Headings keep their `#`, inline code keeps
its backticks, and strikethrough keeps its `~~`. Bold and italic show without
their `**` and `*` markers, and in colour they are bold and italic. Lists,
tables, block quotes and links keep their structure, and a link shows its URL in
parentheses after its text. A code fence is indented, with its opening and closing
lines left out.

Code is highlighted by language in these places: the code fences in a reply, the
file view that `read_file` opens, and the diff views. The language comes from the
first word of a fence, from the file name or extension, and from the path of each
file in `/diff`. Highlighting adds colour only. The `+` and `-` markers on a diff
line keep their green and red. Each line is lexed on its own, with nothing carried
over from the line before. So an inline `<script>` on one line is highlighted as
JavaScript. A script that spans lines is not, because each of its lines is lexed
as HTML.

Some things stay plain, and each has a reason:

- A reply that is still arriving. It is drawn as it comes in, and rendered once it
  ends.
- A line wider than 512 columns. The cost of lexing grows with the line's length,
  so Kirsch caps it there and draws the line without syntax colours.
- A line that takes more than 50 ms to lex. Some lexer rules can run for a long
  time on a bad line. Kirsch stops waiting after 50 ms, draws that line without
  syntax colours, and stops using that language for the rest of the session.
- The excluded lexers, the keys of `hlUnsafeLexers` in `internal/tui/highlight.go`:
  Raku, the PostgreSQL and Materialize SQL dialects, and Svelte. Raku's lexer writes to a rule table that every lexing of Raku shares,
  and the PostgreSQL, Materialize and Svelte lexers can run Raku inside their own
  lexing, so Kirsch never lexes any of them. Every name, alias or file pattern that
  chroma maps to them is drawn without syntax colours, except the fence words that
  `hlInfoAlias` (in `internal/tui/highlight.go`) maps to `sql`, at present `postgresql`
  and `postgres`. Those are looked up as `sql` and so are highlighted as SQL. For example, the
  fence `raku` is plain, and so are the files `.svelte` and `.raku`. A `sql`
  fence is highlighted, and so is a `postgresql` fence. The test
  `TestHighlightPostgresInfoStringsMapToSQL` in `internal/tui/highlight_test.go`
  pins the `postgresql` and `postgres` fences.
- Any language Kirsch does not recognise.

On a diff line drawn without syntax colours, the `+` or `-` marker keeps its
colour.

With colour off, nothing is coloured. That covers `NO_COLOR`, `TERM=dumb`, and
output that is not a terminal. The layout stays the same.

To turn markdown off, set `render_markdown` to `false` in the `[ui]` table of the
global config (see [configuration.md](configuration.md)). Every reply then shows
as plain text, as it did in v0.1.3. `c` and `/copy` copy the source text whether
or not markdown is on. Modals and diffs still highlight when `render_markdown` is
off.

---

## When the main endpoint fails

If a request to `main` fails and `[models].fallback` names an endpoint that is
usable (it has its API key, or needs none), Kirsch sends the request once more to
that endpoint. The rules for the list are in
[Providers and models](providers.md#fallback). Before its reply, the transcript
shows one notice. When the fallback answers, the notice reads, for
example, `· fake failed (auth); fake2 answered (fake2-model)`, where `fake` is `main`
and `fake2` is the fallback. When the fallback fails too, it reads
`· fake failed (auth); fake2 failed too`, and the error card after it is the
fallback's error. The notice is shown in the live session only, not again when you
resume. [Troubleshooting](troubleshooting.md#when-main-fails-and-a-fallback-answers)
says what to check.

---

## Compaction

When a conversation outgrows the context window, Kirsch summarises its middle with
one model call. The first message and the last four turns are kept as they are, and
the turns between them are replaced by the summary. `/compact` does the same on
demand. Compaction needs at least six turns. With fewer, `/compact` shows
`nothing to compact yet`, and no request is sent.

**Where the summary goes.** The summary request goes to the endpoint the `compact`
role names, with that endpoint's model. When `[models].compact` is empty, that is
the main endpoint in effect, so a `/model` or `--model` choice applies to it. A
separate compact endpoint has no fallback: if its call fails, the compaction fails,
and `[models].fallback` is not tried. A compaction that runs on main keeps main's
fallback. Its usage is priced at the model that answered the summary request. The
settings are in [Models](configuration.md#models).

**What `/status` shows.** `/status` has a `compact` part, placed before the
compaction percentage. It takes one of two forms:

- `compact <endpoint>/<model>` names the endpoint and model the summary goes to.
- `compact <name> not usable; main used` means `[models].compact` names `<name>`,
  but that endpoint cannot be used now, so the summary goes to main.

**The notices.** When the compact endpoint cannot be used, the transcript shows this
notice before the summary request:

```text
compact endpoint <name> is not usable (<reason>); compacting on <main>
```

`<reason>` is `no API key` (the endpoint needs a key and has none; an endpoint
with `auth = "none"` never gives it), `unknown endpoint`, or the provider's build
error on one line, with the key text replaced by `[key]`. The compaction then runs
on main.

When the summary request would not fit the compact model's context window, the
transcript shows this notice before the summary request:

```text
compaction does not fit <compact endpoint>; compacting on <main>
```

Kirsch estimates the size of the summary request and compares it with the compact
model's context window less the summary's output limit. The compaction then runs on
main. Neither notice appears when no summary request is sent. If you see one, check
the steps in [Troubleshooting](troubleshooting.md#compaction-went-to-main-instead-of-my-compact-endpoint).

**The original task.** The summary ends with your first message again, so the task
stays in view after compaction. The end of the summary reads:

```text
<summary text>

Original task (verbatim):

<the text of your first message>
```

The label is `Original task (verbatim):`. When the first message is longer than
8000 characters, counted as Unicode characters, the line after the label reads
instead:

```text
too long to repeat here; it is the first message of this conversation, unchanged
```

Your first message itself is never changed. A later compaction does not repeat the
label. It leaves that ending out of its request, so the new summary carries the
first message once.

---

## Capping what a session spends

Set a cap in your global config file, or for one run on the command line:

```toml
[session]
max_cost_usd = 5
```

```bash
kirsch --budget-usd 5        # this run only; overrides max_cost_usd; 0 means no cap
```

With no cap set, nothing is refused. A project file cannot set the cap. Kirsch
ignores the key there and writes a warning to the debug log.

Before a turn starts, Kirsch estimates what the turn's first request could cost:
its input at the model's input rate, plus the model's maximum output at its
output rate. If the session's spending so far plus that estimate is over the cap,
the turn does not start. A total equal to the cap is allowed. The notice reads,
for example:

```
· budget cap reached — $4.90 spent of $5.00; this turn could cost up to $0.30
```

Nothing is sent to the model, and the refused turn is not recorded in the
session. Your message stays in the transcript, and the composer is empty again.

`/status` shows the budget line:

| Line | Meaning |
|---|---|
| `budget $1.20 of $5.00` | A cap applies: the session's spending so far, of the cap. |
| `budget $5.00 cap not applied — flat-rate endpoint` | The model is flat-rate, so the cap is never checked. |
| `budget $5.00 cap not applied — cost unknown` | The model has no known cost, so the cap is never checked. |
| `budget none` | No cap is set. |

A running turn is not stopped. The estimate is checked once, before the turn
starts. Later requests in the same turn, and compaction, are not checked, so a
turn that started under the cap can end above it.
[Troubleshooting](troubleshooting.md#kirsch-says-the-budget-cap-is-reached)
says what to do when the notice appears.

### Cache waste in `/status`

With prompt caching on, a model call after the session's first normally reads the
cached start of its request, not writes it again. When it writes it again, you pay
the write price where a read, at the (usually lower) read price, would have done,
if the cache had still held. `/status` shows what that has cost in this session,
after the token totals and before the budget part:

| Part | Meaning |
|---|---|
| `cache waste $1.80 (2 calls)` | Two calls wrote cache again, and the extra cost, at the model's cache write price minus its cache read price (never below $0.00), was $1.80. |
| `cache waste 400 tokens (1 call)` | The same figure for a flat-rate or unknown-cost model, which has no price, so it is shown as the tokens written again. |
| `cache waste $0.00 (0 calls)` | The cache is in use and nothing has been written again. |

How it is counted:

- The figure comes from the usage the API reports, with nothing estimated: a
  call's cache write tokens, after the session's first model call, are waste.
  The first call's write is the cache's first write, so it is never waste. An
  unchanged turn that only reads the cache adds nothing.
- Waste counts every rewrite after the first, whatever its cause. Kirsch cannot
  tell the causes apart, and not every one could have been avoided. The causes
  are:
  - a model change with `/model`, since the new model has its own cache;
  - a call answered by the fallback endpoint, whose first write is a write on a
    cache that endpoint never held;
  - an expired cache, after a pause longer than the cache lifetime or a
    `kirsch resume` after a gap;
  - a change to the dynamic part of the system prompt: `/agent`, a change to the
    project context, or to the environment facts it holds.
- The cost is never below $0.00. A model whose cache write price is at or below
  its read price, such as `minimax-m3`, adds $0.00 for each rewrite, never a
  negative figure. The rewrite still counts in the tokens and in `(n calls)`.
- `(n calls)` counts model calls, not messages you sent. A turn that uses tools
  makes several calls, and each call that wrote cache again counts. One call
  reads `(1 call)`.
- A compaction's summary request uses a different system prompt, so the cache it
  writes is not counted as waste. Kirsch marks that call in the session log
  (`"compaction": true` on the usage event). A log written by an earlier Kirsch
  has no mark, so a compaction in it counts as a call.
- Each call is priced at the model that answered it. After `kirsch resume`, the
  tokens written again are read back from the session log and priced once, at the
  model in use at resume, as the session's cost already is. The line shows tokens
  instead of dollars whenever the current model is flat-rate or its cost is
  unknown.
- `/new` starts the figure again.
- The part is not shown when your own turns (the main model's calls, not a
  compaction's summary request) have no cache tokens: before the first call, on
  an endpoint with no cache (`api = "openai-chat"`), with `prompt_caching` off,
  or when only a compaction cached. An old log's compaction calls cannot be told
  from turns, so on resume they count as turns.

---

## Checking your quota

Some plans cap use per 5 hours, per week or per month. Kirsch keeps a ledger of
every model call (`quota.jsonl` in the data folder, `~/.local/share/kirsch` by
default): the time, the endpoint that served the call, and its four token counts.
It records every call that completed and reported its usage, whether or not you
set a quota. A call that failed, was cancelled, or whose stream sent no usage is
not recorded. Old entries are cleared out about once a day, so the file holds a
little over 32 days at most.

`kirsch usage` prints, for each endpoint, what it used in the last 5 hours, the
last 7 days and the calendar month (from local midnight on the 1st), in tokens
(input, output, cache read and cache write) and in requests (model calls that
completed and reported usage; a compaction summary counts when it reported usage,
and one whose usage was all zeros is not counted). Where you set a quota with
`[[provider.<name>.quota]]` (see [Configuration](configuration.md#provider)), the
row also shows the limit and the percent used, and says `over quota` at 100% or
more. Below the table is the lifetime total from `usage.json`. The command is read
only: it starts no session and writes nothing.

Requests are counted as the calls complete, so a call that failed or was
cancelled adds nothing. Most providers bill completed calls, and the figure is
advisory.

### The quota gauge

While the main endpoint has a quota, the right of the status bar, after any
warnings, shows the fullest of its quotas: the one with the highest percent used.

| Gauge | Meaning |
|---|---|
| `quota 7d 82%` | The fullest quota is the 7-day one, 82% used. |
| `over quota month 112%` | A quota is at 100% or more. |

It is muted below 80%, in the warning colour from 80% and in the error colour
from 100%. With colour off the words `over quota` still tell you. It is never
drawn cut. On a narrow terminal the left parts give way to it: the token
count, the grants and the agent. The `context N% full` figure is not a warning and is
never drawn cut: when no left part fits beside the right side of the row, it is
dropped whole first, with or without a quota. When that is not enough, a warning comes before
the gauge: from 40 columns a warning is never removed, and the gauge gives way
instead. In this order, the first that fits is used: the full gauge and the whole
warning; the short gauge (`q 82%`, or `over 112%` from 100%) and the whole warning;
the short gauge and the warning shortened with the truncation mark (`⋯`, or `...`
in ASCII), which needs the mark and one more column; and last, no gauge, with the
warning taking all the room, shortened with the mark. The state and `offline` always
stay. With no quota on the main endpoint, nothing is shown.

The gauge follows the main endpoint: switching with `/model`, or with an agent that
moves the main endpoint, shows the new endpoint's gauge, or none when it has no
quota. It is worked out from the ledger when a session starts or resumes, after
each model call is recorded and after `/model`; it is not re-read on a timer. A
5-hour window that has run out reads the same until the next call, and a call that
moves it past 80% or 100% shows straight away. If the ledger cannot be read, the
gauge is hidden and the reason is logged.

Each of those reads goes through the whole ledger file, which holds about 32 days
of calls, so its cost grows with the file and not with the calls in the window
(lines older than the earliest window are skipped without being fully decoded). It
runs in one of three places:

- After a recorded call, on the goroutine that runs the turn, beside the write to
  the ledger.
- After `/model` or an agent switch, on a goroutine of its own, so the screen does
  not wait for it: the new endpoint's gauge appears when the read is done, just
  after the status bar clears the old one.
- For `/status`, in the screen's update loop, as the command runs. This one waits:
  `/status` can pause for as long as the read takes.

At start and on resume the read is made as Kirsch starts up, before any turn.

`/status` adds a `quota` part with one entry for each quota of the main endpoint:
the window, what has been used of the limit, the unit and the percent, with
`over quota` at 100% or more. For example:
`quota 5h 1200 of 1000 tokens (120%) over quota; 7d 12 of 40 requests (30%)`.

A quota is only shown. Kirsch never refuses a request because one is reached.

---

## Exporting a session

```bash
kirsch session list [--workspace <path>] [--all]
kirsch session export --md [--workspace <path>] [--out <file>] [--no-output] <id>
```

Every session is a file in the data folder, one folder for each workspace. The
two `session` commands read those files and change none of them. They start no
session, call no model and make no network request; the only process they start
is the `git rev-parse` that finds the workspace, as every other command does.
Flags come before the id.

**Listing.** `kirsch session list` prints this workspace's sessions, newest
first: the id, the time it started (UTC, from the id), the number of turns, the
status of the last turn (`success`, `cancelled`, `error`, `incomplete` when the
last turn has no end, `torn` when the file ends in a cut line, `unreadable` when
the export would refuse it or the file could not be read, `unrecognised` when the
last turn ended with a status other than the first three, `-` when no turn
started), the last model the session switched to, and the
first line of the first prompt, cleaned and checked for secrets like the export.
It shows the newest 20; `--all` shows up to 200. It opens at most twice that many
files and reads at most 16 MiB of each; a larger file is listed as `not scanned`.
A session with no turn in it is hidden, and lines at the end count what was
hidden, skipped or not opened. The list takes no lock, so any session in it may
still be open; the export is where that is checked.

**Choosing a session.** `kirsch session export --md` needs an id: the whole id
from the list, or a part from its start of at least 8 characters that fits one
session only; letters match in either case. It never picks a session for you, not even the newest. The id is
matched against the names in this workspace's session folder and is never used
as a path, so the export cannot be pointed at another file. `--md` is required;
Markdown is the only format. A session that ran in a worktree (`--worktree`) is
recorded under the worktree's own folder: give that folder with `--workspace`,
for example `--workspace .kirsch/worktrees/t1`.

**What the document holds.** A fixed note at the top, then, in this order: a
summary (the id, when it started, the Kirsch version that exported it, the turns
and their statuses, the number of prompts, the log state, the liveness check, the
worktree and the agent profile), the task (the first prompt, up to 8 KiB), the
models the log names, the files read (paths only), the searches (the query, never
the results), the patches (applied, rejected, failed, proposed, and those whose
outcome the log does not hold), the commands with their exit and trimmed output,
the commits `git_commit` made (only when the session made one), session events
such as hooks, undo and compaction, token counts and an estimated cost, the final
report (the last reply that called no tool, up to 32 KiB), and export notes that
count what was redacted, cut or left out.

**What it does not show.** File contents, search results, the model's thinking,
compaction summaries, and anything else the model said before its final report.
Later prompts are counted, not shown. A diff is shown only for a proposed patch
from a `kirsch run --shadow` run; an applied, rejected or failed patch is shown as
its description, paths and line counts. Cost is in dollars only when the log
names the model of every call (it names one only after `--model` or `/model`, an
override), the model catalog loaded, no fallback endpoint answered a call, and
every model named has a per-token price; it is then an estimate at today's
catalog rates. Otherwise only tokens are shown and the line says why.

**Limits.** A command's output is cut to its first 20 and last 20 lines, each
line to 240 characters and the whole to 8 KiB. The output of a command whose
program, the first argument, is `env`, `printenv`, `set`, `export`, `declare` or
`compgen` (compared by its base name), or that names a credential file (`.env`,
`.netrc`, `.npmrc`, `.git-credentials`, an SSH key, a `.pem` or `.key` file and
the like) is left out whole, and `--no-output` leaves out every command's output.
The rule reads the command line only: a shell or another program that prints the
environment, such as `sh -c env` or `cat /proc/self/environ`, is not caught, and
its output is shown, redacted like any other. A proposed patch's
diff is cut at 4000 lines or 256 KiB, and the diffs of one export share 6 MiB.
At most 100 commits are listed, with at most 200 file names each and 500 in all.
Every list has a cap and says when it is reached. A session file over 512 MiB is
refused, and so is a document that would pass 16 MiB.

**Read it before you share it.** Command output, patch text and every other
string from the log are checked for common secret patterns (private key blocks,
authorization headers, assignments to names such as `TOKEN` or `PASSWORD`, known
token shapes, passwords in URLs) and for your home folder and the workspace path,
which become `~` and `<workspace>`. That is not a guarantee: a secret in another
shape passes, and the document **may still contain names, email addresses,
repository and module names and paths** from the machine it came from, such as a
`git log` author line or a mounted volume's path. Where redaction changed a diff,
its digest is not printed. Everything from the log is shown inside a code span or
a code block, so a viewer does not render it as Markdown or fetch an image from
it.

**When an export is refused.** The session log has no end record, so Kirsch can
never prove a session is over. The export refuses:

- while any Kirsch holds this workspace's lock. The lock is per workspace and
  does not say which file is being written, so **while a Kirsch is open in a
  workspace, none of that workspace's sessions can be exported**, however old.
  End it and export again;
- when the lock cannot be read;
- for 2 minutes after the session file was last written;
- when the file changed while it was read.

These checks cannot show that a session has ended. A Kirsch that is idle and
holds no lock (a second instance whose first one has exited) is not detected. So
every export says `no end record` in its log state, and none says the session is
complete. The export also refuses a file that is not a regular file, a file with
a damaged line in the middle, a line of an unknown schema version, a record that
breaks the log's rules, and a file with no turn. A file that ends in a cut line
is exported up to the last whole line, and the summary says how many bytes were
ignored.

**Where it goes.** The document goes to standard output, and nothing is printed
there until it is built whole, so a refusal leaves standard output empty.
`--out <file>` writes it to a new file with mode 0600 instead. An existing file,
or a link at that name, is never replaced: the export refuses and writes
nothing. The folder must exist. The command behaves the same in a pipe as in a
terminal: it never prompts and never colours.

**Exit codes.** 0 for success, including a list with nothing in it and `-h`; 1
for everything else, with `kirsch: <reason>` on standard error. In those lines
the paths the command knows are replaced by labels: `<session folder>`, `<data
root>`, `<workspace>` and `~`, so an error you paste into a report does not name
them. A path the command was not told, such as an `--out` name outside your
home, is shown as given.

---

## Switching model mid-session

How endpoints and roles fit together is in [Providers and models](providers.md#switching-model-during-a-session).

`/model` opens a list of the endpoints that have an API key set, and of those that
need none (`auth = "none"`), one row each, shown as `endpoint/model`. An endpoint
with `discover = true` also gets `(discovered)` rows, described below. The
current endpoint is marked `(current)`. Up and Down move the selection, and so do
`k` and `j`. Enter switches to the selected endpoint. Esc and Ctrl+C close the
list with no change. When no endpoint is usable, `/model` shows a notice instead
of a list:

```text
no model to switch to: no endpoint has an API key set
```

**Discovered models.** The list opens at once with one row for each endpoint's
configured model. For each endpoint with `discover = true` whose key is set (or that
needs none), Kirsch also asks the server which models it serves, the same request
`kirsch models` makes (`GET <base_url>/models`, 2 second limit, no redirect), and
adds a row marked `(discovered)` for each id other than the configured `model`,
straight after that endpoint's row. The rows appear when the answers arrive, up to
2 seconds after the list opens; the list stays open and responds to keys meanwhile,
and the selection stays on the row it was on. Kirsch asks each endpoint once per run
when it answers; an endpoint that failed is asked again the next time you open
`/model`.

If an endpoint cannot be asked, `/model` adds one notice to the transcript and keeps
every configured row:

```text
model discovery failed for <endpoint>: <reason>
```

The reason is the one `kirsch models` prints (an HTTP status, a timeout, a reply that
is not a model list, and so on). Model ids and reasons come from the server, so
control characters in them are removed before they are shown.

Ids longer than 256 bytes, and ids with a space or a control or other non-printing
character, are not offered (the rule `kirsch models` applies too). An endpoint that
sent any gets one notice, with the number left out:

```text
skipped <N> model ids from <endpoint>: too long or containing spaces or control characters
```

On a narrow terminal a long id is cut, but `(discovered)` and `(current)` are never
cut: they stay whole at the end of the row.

Enter on a discovered row runs the main role on that endpoint with that model id
for the rest of the run. The id goes into requests as the server listed it. Its
context window and price come from the model table when the table knows the id; for
any other id they are the fallback figures, with pricing `flat` on a loopback
`base_url` and `unknown` on any other host. The row is marked `(current)` the
next time you open `/model`. Enter on a configured row goes back to that
endpoint's configured `model`, including the endpoint already in use. The
`compact` role follows the main endpoint, so when it is not set to another
endpoint a compaction summary uses the discovered model too. Fallback and the
other roles keep their own endpoints and configured models. Kirsch does not check
that the server still serves the id: one that has gone fails on the first
request, as any wrong model id does.

The status bar shows the endpoint and model in use after a switch. The switch
stays in effect for the rest of the run, including after `/new`. A start with
`--new` uses `[models].main` again.

**What is recorded.** Each switch, and each `--model` choice, is written to the
session file as a `model_changed` line, which holds the endpoint and the model id
in use, a discovered one included. A line for a discovered model also holds
`"discovered":true`; a line for a configured model does not. `/model` and
`--model` never write the config file. To change the default, edit `[models].main`.

**On resume.** `kirsch resume` restores the last recorded choice when that
endpoint still exists and has an API key (or needs none). A recorded model id is
restored as the session's model only when its line says `"discovered":true` and
the endpoint still has `discover = true`; in every other case the endpoint runs
its configured `model` as it is in your config now. So if you edit an endpoint's
`model` after a session, resuming that session uses the new one. A session file
written by an earlier Kirsch has no `discovered` key, so it resumes on the
configured model. Otherwise (the endpoint is gone, or it needs a key and has none)
Kirsch keeps `[models].main` and shows a notice in the transcript, for example:

```text
this session last used <endpoint>, which is unavailable (<reason>); using <main>
```

The reason says why the endpoint cannot be used. Nothing is written when the
notice shows, so the recorded choice still stands. When the reason is
`no API key`, set the key and resume again to restore it.
[Troubleshooting](troubleshooting.md#model-shows-no-endpoints-or-kirsch-resume-uses-a-different-model)
says what to check.

**A profile and the model.** A `/model` or `--model` choice wins over the endpoint
an agent profile would pick, and it stays in force when you change the profile with
`/agent`. A `/model` choice of the endpoint the profile would have picked is still a
choice, and it wins the same way. The order is set out in
[Agent profiles](#agent-profiles).

**A session that holds only a switch.** A session this run started, whose file
holds nothing but choice lines, `model_changed` or `agent_changed`, counts as empty. Kirsch removes its file
when you quit, as it does for any empty session. A resumed session is never
removed this way.

---

## Slash commands

Type `/` at the start of a single line. A command must be the whole line:
multi-line text beginning with `/` is an ordinary message, so a pasted diff or
stack trace is never mistaken for one. `Tab` completes a unique prefix. `/c` and
`/co` do not complete, because `/compact` and `/copy` share those prefixes. `/a` does
not complete either, because `/agent` and `/approvals` share it.

| Command | What it does |
|---|---|
| `/help` | The help overlay |
| `/status` | A notice summarising the session — for example the model, endpoint, the agent profile in use when there is one, branch, dirty count, token totals, [cache waste](#cache-waste-in-status), the [quota](#checking-your-quota) when the endpoint has one, the compact endpoint and model, and compaction level. When the project has files covered by `kirsch trust`, it also shows the [project files part](#project-trust-in-status) |
| `/diff` | The unstaged working-tree diff, in a modal |
| `/files` | A notice listing the files changed by approved patches this session. A resumed session starts this list empty and does not rebuild it from the earlier transcript |
| `/approvals` | Lists active session grants, and offers to clear them |
| `/new` | Start a new session — confirms first if a turn is running |
| `/model` | Open the model picker. It lists the endpoints that have an API key set or need none (`auth = "none"`), as `endpoint/model`, and adds the models an endpoint with `discover = true` serves, marked `(discovered)`, when the server answers. Up and Down (or `k` and `j`) choose, Enter switches, Esc or Ctrl+C cancels. While a turn or a compaction is running the composer is disabled, so `/model` cannot be typed. See [Switching model mid-session](#switching-model-mid-session) |
| `/agent` | Open the agent picker. Its first row is `none`; the others are the agent profiles Kirsch has loaded, each with its source and description. The profile in use is marked `(current)`. Up and Down (or `k` and `j`) choose, Enter switches, Esc or Ctrl+C cancels. While a turn or a compaction is running the composer is disabled, so `/agent` cannot be typed. See [Agent profiles](#agent-profiles) |
| `/compact` | Compact the conversation history. The summary goes to the `compact` endpoint; see [Compaction](#compaction) |
| `/quit` | Quit |
| `/exit` | Quit — the same thing, spelt the other way |
| `/copy` | Copy the last reply's text to the clipboard. See [Copying](#copying) |
| `/copy code` | Copy the last code block in the last reply |
| `/copy code N` | Copy code block N, counted from 1, in the last reply |
| `/reload` | Read the global custom command folder and the global agent profile folder again, and report what it found. The project's folders are not read again; a project edit needs `kirsch trust` and a restart. See [Custom slash commands](#custom-slash-commands) and [Agent profiles](#agent-profiles) |
| `/patches` | Show the session's patch approval level and the configured one |
| `/patches LEVEL` | Set the patch approval level for this session only: `ask`, `edits`, `files` or `all`. See [Patches](#patches) |
| `/undo` | Restore the files the last applied patch changed. It first checks that they are unchanged since the patch, then asks for a `y`. Refused while a turn is running, or while a tool call or its hook (`patch_applied`, `command_finished`) is still running (the text says `a tool call or its hook is still running`, also when the hook has not started yet). `/undo` fires no hook. A quit during the restore waits for it and says so on stderr; the wait can take a few minutes with hooks configured, a Ctrl+C does not shorten it, and a further Ctrl+C stops Kirsch at once, which may leave the undo half done |
| `/hooks` | Show the configured hooks in the order they run, each as `name  event  source  taken` or `not taken: <reason>` (a project hook that is not trusted reads `not taken: not trusted`), the read-only line when a failed `block` hook has put the session in the read-only state, and the context that `session_start` hooks added to the system prompt, exactly as the model reads it. The command exists only when at least one hook is configured; with none, `/hooks` is an unknown command, and a custom command may use the name. It runs no hook. See [`hooks.md`](hooks.md#what-you-see) |

An unknown command produces a dim hint under the composer, never an error card,
and is **never sent to the model**. A name that matches a custom command is run as
that command instead; see [Custom slash commands](#custom-slash-commands).

---

## Custom slash commands

You can add your own slash commands as Markdown files. Typing one sends its
expansion to the model as a message. The expansion is shown in the transcript as
the message you sent, and it goes through the same checks, budget, approvals and
session record as anything you type. A custom command adds no permission: a tool
call it leads to still goes through the approval model.

### Where the files go

| Folder | Commands it holds | Tag in `/help` |
|---|---|---|
| `$XDG_CONFIG_HOME/kirsch/commands`, or `~/.config/kirsch/commands` when `XDG_CONFIG_HOME` is unset or empty | Your own, for every project | none |
| `.kirsch/commands` at the top of the workspace | This repository's | `(project)` |

A folder that does not exist is not an error. A project folder is read only when it
sits inside the workspace and no folder on the way down to it is a symlink.

A command's name is its file name without `.md`, in lower case, so `Fix.md` is
`/fix`. A name is ASCII letters, digits and hyphens, starts with a letter, and is at
most `MaxNameLen` characters (see [the limits](#limits)). A file whose name breaks
this is skipped, with a warning that names it.

### The file

```markdown
---
description: Explain a Go error
---
Explain this error in plain words and suggest one fix: $ARGUMENTS
```

- The optional frontmatter is the block between a first line of `---` and the next
  `---` line. Only `description` is read, and `/help` shows it. Any other key is
  ignored, with a warning that names its line. The value may be wrapped in one pair
  of double or single quotes.
- A blank line, or a line starting with `#`, inside the frontmatter is skipped
  without a warning.
- A frontmatter block that is never closed is not frontmatter. The whole file is
  the body, and a warning says so.
- The body is the rest of the file, after the frontmatter.

### Arguments

`$ARGUMENTS` in the body is replaced by whatever you type after the name, with the
spaces at both ends removed. Every `$ARGUMENTS` in the body gets the same text. With
no `$ARGUMENTS` in the body, anything you typed goes after the body, after a blank
line. With nothing typed, `$ARGUMENTS` becomes empty.

For example, with a body of `Say hello to $ARGUMENTS.`, typing `/greet Ada` sends
`Say hello to Ada.`. An expansion that is only spaces is not sent, and a notice
says so.

### Precedence

A built-in command wins over everything. A custom file named like a built-in, such
as `/help` or `/reload`, is skipped with a warning. Global commands come next, so a
project file with the same name as a global one is skipped, and the warning names
both. Within one folder, files are read in name order, and a second file with the
same name in lower case (for example `Fix.md` and `fix.md` on a case-sensitive
disk) is skipped.

Composer completion takes a unique prefix over the built-in and custom names
together.

### `/reload`

`/reload` reads the global folder again. It replaces the custom commands with what it
finds, then shows `reloaded <N> custom commands`, and one line for each warning.
Use it after you add, change or remove a global file. Nothing is reloaded on its own.
The project's commands are not read again: Kirsch reads them once, at start, with
the trust check, and keeps those bytes. To pick up a changed project command, run
`kirsch trust` again and restart Kirsch.
The global agent profiles are read again too, and the project profiles are not, for
the same reason: they are the bytes read at start, and a changed project profile needs
`kirsch trust` and a restart. A profile in use that no longer loads is dropped, and
the session falls back to none with a notice; see
[Agent profiles](#agent-profiles).

### Project files are ASCII

Repository content is held to a stricter rule. A project command's body and
description may hold only printable ASCII (the characters from space to `~`), tabs
and line breaks. Any other character skips the file, and the warning names the line
and the character, for example `é` as `U+00E9`. It ends by telling you to put the
file in your global commands folder to use other characters. Move the file there,
or take the character out.

A file saved with Windows (CRLF) line endings has a carriage return at the end of
every line, so it is skipped with advice to save it with Unix (LF) line endings.
Global files are refused for a carriage return too, by the rule in the next
section.

Project command files load only after you trust the project's files with
`kirsch trust` (see [Project trust](configuration.md#allow-entries-and-project-trust)).
Until then none of them loads, and a notice at start says how many were left out.
A command runs only when you type its name, and it then sends its expansion as a
message, as described above.

### Global files and arguments use the Unicode rule

A global command, and the arguments you type, may hold most text in any script. The
check refuses these, and a file or argument that holds one is skipped, or not sent,
with a warning or notice that names the character:

- invisible characters, such as a zero-width joiner (U+200D), and other format
  characters;
- control characters, a carriage return included;
- spaces other than the ordinary space, such as a no-break space (U+00A0);
- private-use characters and unassigned code points;
- one displayed character built from more than `MaxClusterRunes` code points. Some
  text in Burmese, Tibetan and Quranic Arabic is built that way, so it is refused. Write
  it in a form with shorter clusters, or leave it out of the command.

### Tabs become spaces

Every tab in a command, global or project, is sent as spaces. Each tab becomes the
spaces up to the next four-column tab stop, and the spaces at the end of each line
are removed. A Makefile recipe, or any snippet that needs real tabs, reaches the
model with spaces instead. If the model must see the tabs, put the snippet in a file
in the workspace and ask Kirsch to read it.

### Symlinks

A command file that is a symlink is skipped, in either folder. A project `.kirsch`
folder or `commands` folder that is a symlink, or any folder on the way to them, is
refused with a warning that names the link. The global folder may be a symlink.

### Limits

| Limit | Value | What it bounds |
|---|---|---|
| `MaxFileBytes` | 32768 bytes | The size of one command file. A larger file is skipped |
| `MaxCommandFiles` | 64 | `.md` files read from one folder, skipped ones included. The rest are not read, and a warning says so |
| `MaxNameLen` | 32 characters | A command name |
| `MaxFileWarnings` | 3 | Frontmatter warnings shown for one file, then one line counts the rest |
| `MaxWarnings` | 20 | Warnings shown at load, in all, then one line counts the rest |
| `MaxLineWidth` | 2000 cells | The width of one line of a body or an expansion, with tabs expanded |
| `MaxBlankLines` | 2 | Blank lines in a row, in a body or an expansion |
| `MaxClusterRunes` | 4 code points | Code points in one displayed character, for global files and arguments |

The names are the Go constants in `internal/command`. The table gives their values
at this release.

---

## Agent profiles

An agent profile is a named preset for the agent. It can choose a model role, keep
only some of the tools, apply a policy preset, and add instructions for the model.
You choose a profile with `--agent` at start or with `/agent`. Kirsch never applies
one by itself. A profile can only make the agent more restricted: it never gives a
tool more permission than your configuration gives it.

### Where the files go

| Folder | Profiles it holds | Source shown in `/agent` |
|---|---|---|
| `$XDG_CONFIG_HOME/kirsch/agents`, or `~/.config/kirsch/agents` when `XDG_CONFIG_HOME` is unset or empty | Your own, for every project | `global` |
| `.kirsch/agents` at the top of the workspace | This repository's | `project` |

Kirsch also has one profile built in, shown with the source `built-in`. A folder
that does not exist is not an error. The rules for custom commands apply to these
folders as well: the symlink rule, the file-name rule and the size limits are in
[Custom slash commands](#custom-slash-commands).

A profile's name is its file name without `.md`, in lower case. The name `none` is
reserved. Kirsch reads the built-in profile first, then your global folder, then the
project folder. A later file that takes a name already held is skipped, with a
warning that names both. So a project file never replaces a global one or the
built-in profile.

### What a file looks like

```markdown
---
description: Careful review of this repository
role: main
tools: read_file, list_files, search_code, git_status, git_diff
policy: careful
---
Review the code in front of you. Report each problem with its file and line.
Do not suggest a change unless it is asked for.
```

The frontmatter is the block between a first line of `---` and the next `---` line.
Every key in it is optional:

- `description` is the text shown beside the name in `/agent`.
- `role` is `main` or `quick`. It chooses the endpoint for the main role; see
  [Profile and model choice](#profile-and-model-choice). Without it, the profile
  changes no endpoint.
- `tools` is a comma-separated list of tool names the profile keeps. Without it, the
  profile keeps every tool its policy allows. A name that is not a tool, an empty
  list, or a name written twice skips the file.
- `policy` is one of the presets below.

A line in the frontmatter that is not `key: value`, a key Kirsch does not read, a key
written twice, or a frontmatter block that is never closed skips the file, with a
warning that names the line. The text after the closing `---` line is the profile's
instructions. Kirsch adds them to the system prompt under the heading
`## Agent profile: NAME`.

### Policy presets

- `default` changes nothing. Approvals follow your configuration.
- `careful` makes every patch ask for approval, whatever the
  [patch approval level](#patches) is, and makes every command ask for approval.
  That includes the commands that
  normally run without asking: the built-in list, and any `[policy] allow` entries
  from your global config or your trusted project file. It also turns off approvals
  for the session, so a command approved earlier does not stay approved.
- `read-only` does what `careful` does, and also removes the tools that change files
  or run commands. The model cannot ask for a file change or a command at all.

### Choosing a profile

- `--agent NAME` at start uses that profile for the run. `--agent none` means no
  profile.
- `/agent` opens a picker. Up and Down move the selection, and so do `k` and `j`.
  Enter switches, and Esc or Ctrl+C closes the picker with no change. The profile in
  use is marked `(current)`.
- A switch applies from the next turn. A switch to `careful` or `read-only` clears
  the session's approvals first, and the clear is recorded in the session.
- Switching back to `none` restores the rules from your configuration.
- While a profile is in use, the status bar shows `agent NAME` after the model, and
  `/status` has an `agent` part.

### A profile only tightens

A profile's `tools` list can only take tools away. A name that is not a tool is
refused, and nothing is added. The presets only make the rules stricter. No profile
loosens your global or project configuration, whichever folder it comes from.

### When the model asks for a removed tool

The tool does not run. The model gets a tool error that says why, for example:

```text
apply_patch is not available in agent review (read-only)
```

The reason is `read-only` when the preset removed the tool, and `not in its tools
list` when the profile's `tools` list left it out. Any later call in the same reply
that Kirsch does not run is answered with the text
`not run: an earlier call in this message failed (policy_denied)`. So the model knows
the call was not run, and why.

### Profile and model choice

The endpoint for the main role is chosen in this order:

1. A `--model` flag, or a choice made with `/model`. This wins over the profile.
2. The profile's role. `quick` uses `[models].quick`, or the main endpoint when that
   is not set. `main`, or no role, uses the main endpoint.
3. `[models].main`.

A `/model` choice stays in force when you switch profiles with `/agent`. The built-in
`review` profile has the `quick` role, so with no `[models].quick` set it runs on the
main endpoint.

When the profile's `quick` endpoint needs an API key and has none, `--agent` stops
the start with an error that names the profile, the endpoint and the key
variables. An endpoint with `auth = "none"` needs no key and never stops it.
`/agent` shows the same error as a notice and keeps the profile in use as it was.

### What is recorded, and what resume restores

Each change of profile is written to the session file as an `agent_changed` line,
with the profile's name and the folder it came from. A session that holds only choice
lines counts as empty, as for model switches.

On `kirsch resume`, the last recorded profile is restored when it still loads from the
same folder and, for a `quick` profile, its endpoint has an API key or needs none.
Otherwise the session runs with no profile and shows a notice:

```text
this session last used agent "NAME", which is unavailable (REASON); using none
```

Nothing is written when the notice shows, so the recorded choice stands. Restore the
file or the key and resume again, and the profile comes back. `--agent` on resume
wins over the recorded profile, and its choice is recorded.

### Project profiles are ASCII

A project profile's frontmatter values and its instructions may hold only printable
ASCII, tabs and line breaks. This is the same rule as for project commands. A file
with any other character is skipped, and its notice ends with:

```text
project agent profiles must be ASCII; put it in your global agents folder to use other characters
```

To use other characters, move the file to your global folder. Global profiles use the
Unicode rule for global commands; see
[Global files and arguments use the Unicode rule](#global-files-and-arguments-use-the-unicode-rule).
A project profile loads only after you trust the project's files with
`kirsch trust`, as project commands do. Until then no project profile loads. Naming
one with `--agent` while it is not trusted stops the start with
`--agent: "NAME" is a project profile that is not trusted; run kirsch trust to use it`,
and not with the unknown-agent error. A project file named like a built-in or
global profile is not read, so the built-in or global one is used.

### Notices

| The notice says | What it means |
|---|---|
| `project agent file "PATH" skipped: …` | The file was refused. The text after the colon names the line and the reason |
| `agent NAME no longer loads; using none` | A reload dropped the profile in use |
| `agent NAME can no longer be used (REASON); using none` | A reload found the profile now loads from another folder, or its endpoint needs a key and has none |
| `this session last used agent "NAME", which is unavailable (REASON); using none` | A resume could not restore the recorded profile |

[My agent profile is skipped](troubleshooting.md#my-agent-profile-is-skipped) and
[My profile fell back to none](troubleshooting.md#my-profile-fell-back-to-none-after-resume-or-reload)
say what to check.

---

## Copying

You can copy a model reply to your clipboard in two ways: select the reply in
Browsing and press `c`, or type a `/copy` command in the composer.

- `c` copies the selected reply. Select a reply with `↑` or `↓` in Browsing first.
- `/copy` copies the last reply.
- `/copy code` copies the last code block in the last reply.
- `/copy code 2` copies code block 2 in the last reply. Blocks are counted from 1.

**What is copied.** The reply's text as the model sent it, so markdown is kept:
`**bold**` stays as `**bold**`, and the screen's line wrapping is not. Kirsch
cleans the text before it copies it, so it pastes safely. It removes terminal
escape sequences and control characters, and it turns Windows line ends into
plain ones. Tabs are kept, and long lines are not cut. A reply that is still
streaming, or whose turn was cancelled, copies the text received so far.

**Code blocks.** A code block starts with a line of three or more backticks
(` ``` `) or tildes (`~~~`). That line may be indented, as a fence inside a list
item often is. The block ends with a closing line of the same character, at least
as long as the opening run, with nothing after it but spaces or tabs. A block that
is never closed runs to the end of the reply. Count the opening lines from the top
of the reply to find a block's number; Kirsch does not number them on screen.
The copy holds only the text between the fence lines, without the fence lines or
the language name after the opening fence. An empty block copies
nothing. `/copy code` and `/copy code N` look only at the last reply. To copy a
code block from an older reply, select that reply and press `c`, which copies
the whole reply.

**`/copy` cannot be typed while a turn is running**, like every other slash
command, because the composer is disabled then. `c` works from Browsing.

**Two routes.** Kirsch sends the text two ways. It hands it to the clipboard tool
on the computer Kirsch runs on, and it waits up to 3 seconds for that tool. It
also writes an escape sequence, OSC 52, to the terminal, which a terminal can use
to set the clipboard. Kirsch sends the sequence only when it is writing to a real
terminal and `TERM` is not `dumb`.

**Notices.** The result appears as a hint under the composer:

| Notice | What it means |
|---|---|
| `copied N characters` | The clipboard tool took the text. `N` counts characters, not bytes |
| `sent N characters (OSC 52)` | The clipboard tool failed or took longer than 3 seconds, and the sequence went to the terminal. Kirsch cannot tell whether the terminal used it, so paste to check |
| `copy failed: no clipboard route` | Neither route worked |
| `nothing to copy` | There is no reply yet, `c` was pressed with nothing selected, or the text is empty once cleaned |
| `c copies replies only` | `c` was pressed on a selected card. Only replies can be copied |
| `no code block in the last reply` | `/copy code` or `/copy code N` was used, and the last reply has no code block |
| `the last reply has 1 code block`, or `the last reply has M code blocks` | The block number was 0, larger than the number of blocks, or too large to read. `M` counts every block, empty ones included |
| `code block K is empty` | Block `K` has no text between its fences |
| `usage: /copy [code [N]]` | The text after `/copy` is not one of the accepted forms |

**When a notice goes.** A copy notice is a hint under the composer, like the
unknown-command hint. Any key that reaches the composer's text area clears it:
typing, or moving the cursor. Sending a message, pressing `Esc` in the composer,
and an approval card arriving also clear it. A newer copy notice replaces the
one showing. If another hint is showing, such as the unknown-command hint or the
usage hint, a copy result that arrives later does not replace it. `Ctrl+G` and
`PgUp`/`PgDn` leave a copy notice alone.

**Known gaps that matter to you.**

- OSC 52 reaches the clipboard only when tmux allows it. Kirsch writes a bare
  OSC 52 sequence, so tmux needs `set-clipboard on`, and the terminal must accept
  the sequence.
- macOS Terminal.app ignores OSC 52. On that terminal only the clipboard tool
  on the computer can copy.
- Over SSH, `copied` can mean the text reached a clipboard tool on the remote
  machine, not on yours. The OSC 52 route is the one that reaches your own
  computer.
- Some terminals cap or drop large OSC 52 copies, so a very long copy can fail
  on that route. The notice still names the route Kirsch used, not what your
  screen shows. To copy less, use `/copy code N` for one block.
- On a very short terminal, the layout gives the composer no spare row for its
  hint, so a copy notice in the hint under the composer is not visible.
- A draft of five or more lines fills the composer, and then a copy notice is not
  shown under it. A draft of four lines or fewer shows the notice.
- When any notice is showing under the composer, the help overlay at 80 by 28 is
  one row short, and `G` shows its last rows.
- A very large copy can garble the screen once. The next redraw clears it.

See [Copy did not reach my clipboard](troubleshooting.md#copy-did-not-reach-my-clipboard)
for what to do when a copy fails.

---

## Tool cards

Every tool call appears in the transcript as a card, collapsed by default:

```
▸ read_file calc/divide.go · 4ms · ok
```

Glyph, tool name, what it acted on, the result, and how long it took. By default,
a tool card opens as a preview showing the first 10 lines (`ui.preview_lines`). When lines are hidden,
a marker reads `‹10 of 4,181 lines — d full output · Enter collapse›`. `Enter`
toggles between preview and collapsed (head only). `d` opens the whole thing in a
modal. The 10-line preview keeps the scrollback legible while tools are running.

Where a cap was hit further upstream — a 200KB read, a 4000-token result — the
card says so in the same shape: `‹truncated — 200KB cap›`.

Tool output is sanitised before it is rendered. Escape sequences are stripped
rather than passed through, because an unstripped sequence hands arbitrary
terminal control to whatever the tool printed. Carriage-return runs render as
their final segment, tabs become four spaces, and other control characters
become a dim `·`.

---

## The approval model

A patch appears as a card and waits, unless you have chosen a
[patch approval level](#patches) above `ask`; the default is `ask`, so with no
configuration every patch waits. A command
runs without a card when it matches the built-in allowlist exactly, with no
further arguments, or one of your `[policy] allow` entries, or when a session
grant covers it. A command joined to another with `&&`, `||`, `;`, `|` or a
newline needs each part to qualify; see [Command splitting](#command-splitting).
Every other command appears as a card and waits, unless
`policy.require_approval_for_commands` is `false` in your configuration; shells
and runners wait even then (see [`configuration.md`](configuration.md)). A
commit the model makes with `git_commit` always appears as a card and waits, at
every patch level and whatever your allow entries and grants say; see
[Committing](#committing). Check that setting when you expect a card and none
appears:

```
┌─ approval required ─────────────────────────────┐
│ apply_patch — add input validation              │
│                                                 │
│ files: 2 changed (calc/divide.go,               │
│        calc/divide_test.go)                     │
│                                                 │
│ [y] approve   [n] reject   [d] view diff        │
└─────────────────────────────────────────────────┘
```

`y` approves this one action. `n` rejects it. `d` shows you exactly what it
would do — the diff for a patch, the full command and its environment for a
command — before you answer.

**A repeated tool call asks too.** Within one turn, when the model asks for the same
tool call with the same input in a row up to the threshold, Kirsch holds the next
repeat and shows a card titled `repeated tool call`. The body names the tool and says
how many times in a row it was asked for with the same input. Its only keys are
`[y] run it again   [n] stop the turn`.

- `y` runs the call. The count starts again, so the next card waits until the same
  call has repeated the threshold number of times in a row.
- `n` does not run the call. Kirsch tells the model that the call was not run, shows
  the notice `turn stopped — a repeated tool call was not run`, and ends the turn as
  cancelled. No error card appears.
- `Esc` cancels the turn while the card is up.

A new message from you starts a new count, and so does a call with a different tool
name or different input. The card never offers a session grant: `a` does nothing on
it, and no session grant is recorded for it.

**`a` grants for the session, and only commands offer it.** A session grant
means "stop asking me about this command for the rest of this session"; it is
offered on `run_command` cards and never on `apply_patch` or `git_commit` ones,
because a patch or a commit is a different change every time and a blanket yes to
it would mean nothing. The
status bar shows a count of active grants, `/approvals` lists them, and it
offers to clear them.

Grants live and die with the session. The session log records each grant, so
`kirsch resume` (or auto-resume) restores them, unless another Kirsch is already
running in the workspace, in which case a fresh session starts. A grant you
clear with `/approvals` is recorded in the session log as cleared, so it stays
cleared after `kirsch resume`. A new session, including one started with
`/new`, starts with none.

### Patches

By default every patch, a change to your files, shows a card and waits for you.
You can decide ahead of time that some patches need no card. The setting is
`policy.patch_approval`, with four levels:

| Level | Applied without a card | Still asks |
|---|---|---|
| `ask` (the default) | Nothing | Every patch |
| `edits` | A patch that only edits existing files | A new file, a delete, a rename |
| `files` | Edits and new files | A delete, a rename |
| `all` | Every kind of patch | Only what is listed below |

At any level a patch still asks when it touches a file on the build and CI list
(a Makefile, `package.json`, `go.mod`, `scripts/`, `.github/` and others) or on
your `policy.patch_ask_paths`, a path outside `policy.patch_auto_paths`, when it
changes a file's mode or makes a new file executable, or when it changes more
than `policy.patch_auto_max_lines` lines (200 by default). The cap is for one
patch, not a total over several, and a delete counts every line of the file it
removes. A patch to several files asks unless each file qualifies. A path on the denylist and
anything under `.kirsch/` is refused outright, at every level; no level approves
it. The keys, the lists and the glob syntax are in
[`configuration.md`](configuration.md#patch-approval-levels).

**What you see.** A patch the level approves shows no approval card. Its tool
card says `(auto-approved by patch level edits)`, with the level's name, and the
session log records the same words. When the level is above `ask`, the status bar
shows `patches LEVEL` after the model, and `/status` has a `patches` part. At
`ask` the status bar shows nothing for patches.

**`/patches`.** With no argument it shows the session's level and the configured
one. `/patches LEVEL` changes the level for this session only:

- It is yours to raise: typing it is the approval, so `/patches all` works even
  when your configuration says `ask`.
- It is never saved. A new session (`/new`), a resumed session and the next start
  all begin at the configured level.
- It is refused while a turn or a compaction is running, and while an
  [agent profile](#agent-profiles) with the `careful` or `read-only` preset is in
  use: that profile makes every patch ask.
- It cannot approve what is refused. The denylist and `.kirsch/` stay refused.
- The `a` key is never offered on a patch card, at any level. There is no "always
  approve patches" grant.

**Another Kirsch in the same workspace.** When a second Kirsch runs in a workspace
where the lock is held, every patch in the second one asks, whatever its level.
`/patches` then shows the level you set and says that every patch asks.

**The risk, in plain terms.** At `edits` or above, a patch applied without a card
together with a command that runs without a card runs code with no prompt at all.
The agent can edit a `_test.go` file, which `edits` applies silently, and then run
`go test`, which is on the built-in allowlist: the test file's code runs on your
machine and you see neither step as a prompt. A Makefile, a package script or a CI
file works the same way. The build and CI list is on the ask list by default for
this reason. Add anything else of that kind in your project to
`policy.patch_ask_paths`, and use `edits` or `files` before `all`. You can still
read each applied patch on its tool card and in `/diff` afterwards.

An old `require_approval_for_patches` key still works as an alias of
`patch_approval = "ask"`; `false` gets a warning that names `policy.patch_approval`,
because that key has never turned patch approval off.

### Committing

The model can commit with one tool, `git_commit`. It commits the files that patches
you approved in this session changed, with a message the model writes, and nothing
else: the model cannot name, add or narrow a path, and the tool cannot stage other
files, amend, make an empty commit, create a branch or push.

**When the model calls it.** Only when you asked it to commit; the system prompt
tells it so. If you reject a commit, the model is told to ask what to change rather
than send the same message again.

**Every `git_commit` asks.** No patch level, allow entry or session grant approves
a commit, and the card has no `a` key. The card reads `Commit N files to <branch>`
and shows, in order:

```
message:
  | Add input validation to divide

  | Kirsch-Session: <session id>
  | Kirsch-Model: <endpoint>/<model>
files:
  M calc/divide.go
  A calc/divide_test.go
not committed:
  calc/notes.md: had uncommitted changes before the first patch
git hooks: not run
signing: not configured
```

The message is shown in full, each line after `  | ` and each blank line as an
empty row, with the two trailers Kirsch adds; it is the exact text git records.
`M`, `A` and `D` mark a modified, added or deleted file; a rename shows as a `D`
and an `A`. The card shows no diff, because you approved each diff when its patch
was applied. The keys are
`[y] approve   [n] reject   [d] detail`; `d` opens the message and the lists in a
modal you can scroll. You cannot edit the message on the card: reject it and tell
the model what to change.

**The trailers.** Kirsch adds `Kirsch-Session:` and `Kirsch-Model:` as the last
paragraph of the message. `Kirsch-Session` carries the id of the session file the
commit was made in (the session file's name without its extension). It is not
the `session_id` of the `--json` stream's `session_started` event, which is a
separate id. `Kirsch-Model`
names the session's main endpoint and model, not a fallback that may have answered
a turn. The model may not write either line itself: a message that holds one is
refused. A subject line is at most 100 characters, and a message at most 4096 bytes
and 100 lines.

**What is left out, and why.** A file is committed whole, so a file that holds
changes Kirsch did not make is left out, with its reason under `not committed:` and
in the result the model reads. A file is left out when it:

- had uncommitted changes before Kirsch's first patch to it, or Kirsch could not
  tell;
- was changed by someone else between two of Kirsch's patches, after the last one
  (an editor save or a `patch_applied` hook of yours, say), or while a rename was
  applied;
- is the new name of a rename whose old file had changes Kirsch did not make;
- has staged and unstaged changes that differ, or an intent-to-add entry of yours;
- shares its name, apart from upper and lower case, with another changed file, or
  git lists it under another spelling;
- lies under a symbolic link or inside a submodule;
- has no change left to commit (`no change to commit (unchanged or ignored)`), such
  as a file `.gitignore` covers.

A left-out file stays left out for the rest of the session, even after you undo
your edit or commit it yourself; `/new` starts afresh. A successful `/undo` takes the
files it restored out of the commit. A resumed session starts with nothing to commit,
since Kirsch does not rebuild the list. Files you staged yourself and Kirsch never
touched stay staged and are not part of the commit. A commit that leaves everything
out is refused as `nothing to commit`.

**Hooks, filters and signing.** No git hook runs for the commit: Kirsch switches the
hooks folder off, switches off each hook event, and passes `--no-verify`. A
`pre-commit` linter or `commit-msg` rule of your project therefore does not check a
commit made this way; reject the card and commit by hand when you need them. The
tool refuses, before showing a card, when git is set to run a program it cannot
switch off: a configured hook command (`hook.<name>.command`), a clean, smudge or
process filter (git-lfs sets these globally), any `include.path` or
`includeIf.<condition>.path` in any of your git config files, or a partial clone.
It refuses when commit signing is on (`commit.gpgsign`) or cannot be read, and does
not turn signing off for you. It also refuses outside a git repository, below the
top of one (`--workspace repo/sub`), on a detached or unborn `HEAD`, during a merge,
rebase, cherry-pick, revert or bisect, when git has no `user.name` and `user.email`
for the repository, and for more than 200 files. The author and committer are the
ones in your git config: `GIT_AUTHOR_*` and `GIT_COMMITTER_*` in the environment are
ignored. Each check runs again after you approve, and a change while the card was
open (a new commit, another branch, an edited file) refuses the commit; nothing is
committed.

**It never pushes.** The tool runs only a fixed set of local git commands, and
`push` is not one of them. The result the model reads ends with
`not pushed: git_commit never pushes`.

**Cancelling while a commit runs.** When you press `Esc` while `git_commit` is
running, the turn cannot end until the commit has settled, because git may already
have made it and Kirsch checks which. The screen stays busy, showing
`finishing git commit`, with the notice
`cancelling: waiting for git_commit to finish before the turn ends (up to about 35 seconds)`.
That is the worst case, for a git that hangs: normally it ends at once, and when the
check after the commit succeeds it takes at most about 20 seconds. Pressing `Esc`
again does not shorten it, and a prompt you send meanwhile is refused with a message
that says the previous turn is waiting for its `git_commit` call. The call shows as
cancelled; when git did make the commit, the session file still records it with a
`commit` line (below), so check `git log` after a cancel. Quitting while a commit
settles waits up to 20 seconds more for it, so its record is written.

**The session file.** Each commit writes one `commit` line, with the turn, the full
commit id, the subject and the files; no body, no trailers and no author. A failed or
rejected commit writes none. `git_commit` fires none of Kirsch's own hook events.

**`kirsch run`.** A headless run has no card, so its approval file decides. A commit
is approved only when the file given with `--approve <path>` has the top-level line
`commit = "allow"` (exactly that lower-case value; any other value refuses the
file), **and** the run was started with `--worktree` and created that worktree
itself, on its own `kirsch/<name>` branch. A run in the main checkout, on a branch
you checked out, or in a worktree it reused (one made by hand or by an earlier run)
is denied with `commit = "allow" applies only to a run that created its own
--worktree, on its own branch`, and the run exits 4. With no approval file, or a file
without the key, every commit is denied. A file whose only key is `commit` approves
nothing and is refused, as before. When the file has the key, the start notice reads
`approval file loaded: ... patches <level>, commit allow, sha256 <12 hex>`. It says
`commit allow` whenever the file has the key, also in a run without `--worktree`,
where every commit is still denied: the notice describes the file, not the run. The
`--json` stream carries a commit with the lines it already has
(`approval_requested` with `kind` `"commit"`, then `approval_granted` or
`approval_denied`, and the tool lines); there is no new event type.

### Command splitting

Kirsch runs a command with no shell, so it splits the command's argument list,
not its text. The list is cut into parts at each element that is exactly `&&`,
`||`, `;`, `|`, or a newline. Each part must match on its own: a built-in
entry, an allow entry, or a session grant. With command approval on, the command
runs without a card only when every part matches.

A shell or runner always asks, whatever the setting. The rest of the list below
asks while `policy.require_approval_for_commands` is `true`, its default. With
the setting `false`, these commands run without asking, as they did before
splitting was added:

- a command holding `$(`, a backtick or `eval`;
- a command with an operator or newline inside an argument, such as a grep
  pattern `a|b`. This is a deliberate tightening: the pattern cannot be told
  apart from a smuggled operator;
- a command with an empty part, such as one with a leading, trailing or doubled
  operator.

A shell or runner at the start of the command, or of any part after an operator,
always asks, so an allow entry never allows one. The rules are in
[`configuration.md`](configuration.md#policy).

**No session grant for a compound command.** The `a` option is not offered for a
command with more than one part, or with an element Kirsch cannot split. A grant
is one command prefix, so such a command can be approved only once, with `y`.

**There is no "always" key.** The card offers `y`, `a` for the session, `n` and
`d`. A permanent approval is an `allow` entry you write by hand in `config.toml`.

### Denied commands

A command with a part that matches a `[policy] deny` entry is refused with no
card, and the tool answers the model with `command denied by policy: matches
deny entry "git push *"`. The check comes first, before the allowlist, session
grants and the shell rule, and it holds when `policy.require_approval_for_commands`
is `false`. A project file's deny entries apply without `kirsch trust`. For
example:

```toml
[policy]
deny = ["git push *", "sudo *", "rm -rf *"]
```

Deny is a guard against the obvious forms of a command, not a sandbox. It
matches words as written, so `git -C . push` and `git -c x=y push` are not
caught by `git push *`, and neither is `env git push` or a script. They are not
refused. With command approval on they ask, as any other command does; with it
off, all but the runner form run without asking. Keep command approval on when
you need certainty. The
matching rules, and what a wildcard in an allow entry does now, are in
[`configuration.md`](configuration.md#deny-entries).

### Project trust in `/status`

When the project has files that one `kirsch trust` covers (its config, commands
or agent profiles), `/status` shows one part, placed after the budget part and
before the compact part. It has three forms:

- `project files trusted (1 file)` when one file is covered and trusted.
- `project files trusted (<N> files)` when more are. The form reads `(<N> files)`
  for every count other than one, and counts every covered file, the config
  included.
- `project files not trusted` when the project has files and they are not
  trusted, so its allow entries, commands and profiles are not applied.

When the project has no such files, the part is not shown. `kirsch doctor` has a
matching `trust` line. See
[My project allow entries are ignored](troubleshooting.md#my-project-allow-entries-are-ignored)
for what to do.

---

## When colour or Unicode is not available

Set `NO_COLOR` to a non-empty value, run under `TERM=dumb`, or pipe the output
somewhere that is not a terminal, and Kirsch emits **no colour codes and no
style sequences** — not merely no visible colour. An empty `NO_COLOR`
(`NO_COLOR=`) is treated as unset, as the no-color.org convention asks, so it
does not turn colour off by itself. The layout is identical: same rows, same
columns, same box positions. Every state is identified by its glyph rather
than by its colour, so nothing becomes ambiguous.

Where the locale is not UTF-8, every glyph falls back to an ASCII form of the
same width — `>` for `▸`, `[ok]` for `✓`, `...` for `⋯`, `+-|` for box drawing,
and the wordmark to `K I R S C H`. The layout does not move, because every
substitution preserves width.

Kirsch never paints a full-screen background. It sets foreground colours and
accents only, so it sits inside your terminal theme rather than replacing it.

---

## If something looks wrong

Run with the debug log on and read it afterwards:

```bash
kirsch --debug
cat ~/.local/state/kirsch/debug.log
```

Rendering problems are worth reporting with your terminal (`echo $TERM`) and its
size (`tput cols`, `tput lines`) — most of the ones found so far have been
specific to one terminal's encoding of one key, and the size is what makes a
layout defect reproducible.
