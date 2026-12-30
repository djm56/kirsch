# Troubleshooting

When Kirsch will not start, or starts and then cannot send a prompt, begin
with `kirsch doctor`. It prints a line for each result its checks give. It sends
no prompt to a model and makes no network calls, so you can run it at any
time.

This page explains each line doctor can print, the common failures behind
them, and what to do about each one. For installing Kirsch, see
[install.md](install.md). For the settings named here, see
[configuration.md](configuration.md).

> **What this page covers.** The `kirsch doctor` report line by line, and the
> messages you see in the program for the failures people meet most often.
> Placeholders in angle brackets, such as `<path>`, stand for values that
> depend on your machine. Each one is explained where it first appears in its
> section.

---

## Reading the report

Run doctor inside your project folder, or pass `--workspace <path>` to check
another folder:

```bash
cd /path/to/your/project
kirsch doctor
```

The report has this shape:

```text
kirsch <version>
<status>  <check>: <detail>
doctor: <ok> ok, <warn> warn, <fail> fail
```

- `kirsch <version>` is the opening line. The version is the release version,
  or the development version, such as `0.3.1-dev`, in a build that carries no release version. See
  [install.md](install.md) for how a build gets its version.
- `<status>` is `ok`, `warn`, or `fail`. Spaces follow it, as in the examples below.
- `<check>` is the name of the check, in lower case.
- `<detail>` is the message. Each one is quoted below.
- The last line counts the statuses.

The checks print in the order of the headings below. A `warn` line that
begins `skipped:` means the check did not run, because an earlier check left
it nothing to read. A config that did not load skips every check that reads
it, and a run with no workspace skips the checks that need a folder.

**Exit status.** Doctor exits `0` when no check fails, and `1` when at least
one check fails. A warning never causes a failure. Fix the `fail` lines first.

Example output from a repository with no key variables set. Your lines and
paths will differ:

```text
kirsch 0.3.1-dev
ok  git: found at /usr/bin/git
ok  rg: found at /usr/local/bin/rg
ok  repository: /home/you/project
ok  config: settings valid
ok  offline: off
warn  key: endpoint opencode: no key found (set KIRSCH_OPENCODE_API_KEY or OPENCODE_API_KEY); kirsch starts but cannot send a prompt
ok  backend: search_code uses ripgrep
ok  model: endpoint opencode, model minimax-m3: context window 512000 tokens
ok  context: AGENTS.md, 6854 bytes
ok  state: /home/you/.local/share/kirsch/sessions/3f9a1c07b2d4 exists and is writable
ok  lock: free
ok  trust: nothing to trust: no project config, commands or agent profiles
doctor: 11 ok, 1 warn, 0 fail
```

---

## git

```text
ok  git: found at <path>
```

`<path>` is the full path of the `git` program found on your `PATH`. Nothing
to do.

```text
fail  git: not found on PATH; kirsch needs git to find the repository
```

This appears when `git` is not on your `PATH` and you did not pass
`--workspace`. Kirsch will not start. Install Git, then open a new terminal so
the `PATH` change applies.

```text
warn  git: not found on PATH; kirsch starts with --workspace but the Git features are off, such as /diff, git_status, git_diff, the branch display and the dirty count
```

This appears when `git` is not on your `PATH` and you did pass
`--workspace`. Kirsch starts with its Git features off. Install Git to turn
them on.

---

## rg

```text
ok  rg: found at <path>
```

`<path>` is the full path of `rg`, which is ripgrep. Nothing to do.

```text
warn  rg: not found on PATH; search_code uses the pure-Go fallback
```

Kirsch's code search works without ripgrep. It uses its own built-in search
instead. This is a warning, not a failure. To use ripgrep, install it with
your system's package manager. See [install.md](install.md#ripgrep-optional).
The `search_code` part of the message is explained under
[Missing ripgrep](#missing-ripgrep) below.

---

## repository

```text
ok  repository: <root>
```

`<root>` is the folder Kirsch treats as the project root. That is the
enclosing Git repository, or the folder you named with `--workspace`.

```text
fail  repository: not in a Git repository
```

This appears when you run doctor outside a Git repository and did not pass
`--workspace`. Kirsch will not start. See
[Not in a repository](#not-in-a-repository) below.

```text
fail  repository: --workspace <path>: <error>
```

This appears when the folder named with `--workspace` cannot be used. The
detail is the error from the operating system, with the path shown in front
of it. For example, for a folder that does not exist:

```text
fail  repository: --workspace /nonexistent-kirsch-path: stat /nonexistent-kirsch-path: no such file or directory
```

If the path is a file and not a folder, the detail is
`--workspace <path> is not a directory`. Give Kirsch the path of a folder
that exists.

A rarer detail, `resolve workspace root <root>: <error>`, can also appear.

```text
warn  repository: <root> is not a Git repository; kirsch starts, but the Git features are off, such as /diff, git_status, git_diff, the branch display and the dirty count
```

This appears when `--workspace` names an existing folder that is not a Git
repository. Kirsch starts with its Git features off. `<root>` is that folder.

When `git` is missing, doctor leaves out the repository line, because the
`git` line already reports the cause.

---

## config

Kirsch reads a global settings file and a project settings file. The global file is
`$XDG_CONFIG_HOME/kirsch/config.toml`, or `~/.config/kirsch/config.toml` when
`XDG_CONFIG_HOME` is not set. The project file is `.kirsch/config.toml` in the
workspace. Each is described in [configuration.md](configuration.md).

The config check prints a `warn` line for each warning the loader raises.
It then prints either a `fail` line or an `ok` line.

```text
warn  config: <file>: unknown key "<key>" (ignored)
```

`<file>` is the config file the key is in. `<key>` is a setting Kirsch does not
know. It may be a typo, or a setting that a newer Kirsch understands. Kirsch
ignores it. Correct the spelling if the setting was meant to take effect.

```text
warn  config: <file>: key "<key>" ignored (a project config may set only [context].project_files, policy.allow and tightening [policy] values)
```

This appears when the project file sets a key that a project file may not
set. Kirsch ignores the key. A project file may set `context.project_files`,
`policy.allow` (once you trust the file, see
[Allow entries and project trust](configuration.md#allow-entries-and-project-trust)),
and the `[policy]` values that only tighten: `require_approval_for_patches` and
`require_approval_for_commands` when `true`, and `allow_session_scoped_grants`
when `false`. To change any other setting, put it in your global file. The
same text appears when the project file holds a table Kirsch does not
recognise. In that case `<key>` is the table's name.

A project value that would loosen the policy has its own line, with the text
after the key saying why, for example:

```text
warn  config: <file>: key "policy.require_approval_for_commands" = false would loosen the global policy; ignored
```

```text
warn  config: <file>: context.project_files must be a list of strings; ignored
```

This appears when `context.project_files` in the project file is not a list
of strings. Kirsch ignores the setting. Write it as a list, for example
`project_files = ["AGENTS.md"]`.

```text
fail  config: read <path>: <error>
fail  config: parse <path>: <error>
```

`read` appears when a settings file exists but cannot be read, usually
because of its permissions. `parse` appears when a file is not valid TOML.
`<path>` is the settings file's path. `<error>` is the operating system's message for `read`, and the parser's message for `parse`.
A type error also reaches you through
this line. For example, a `provider.default` that is not a string is reported
as `parse <path>: provider.default must be a string`. Fix the named file.

```text
fail  config: <file>: key "<key>" looks like a credential; Kirsch never reads secrets from config files, because config files get committed and shared. Set the value in an environment variable and name that variable with `api_key_env` instead.
```

This appears when a settings file holds a key whose name looks like a
credential, such as `api_key` or `token`. Kirsch refuses to start. Remove the
key from the file. Put the value in an environment variable, and name that
variable with `api_key_env`. The details are in [Secrets](configuration.md#secrets).

The message is longer than one line. Doctor joins its parts onto one line.

```text
fail  config: invalid settings (<consulted>): <error>
```

This appears when the settings parse, but the combined result is not valid.
`<consulted>` names the files that were checked: `global <path>` for the global
file, and `project <path>` for the project file when there is a workspace. It
reads `no config files` when no path is set. `<error>` is a message from the list below.

- `provider.default = "<name>"; endpoint does not exist`. Set
  `provider.default` to the name of an endpoint defined under `[provider]`.
- `provider.<name>.base_url is required`, and the same form for `auth` and
  `model`. Only an endpoint you define needs these, because the built-in
  endpoints supply them.
- `provider.<name>.api_key_env is required unless auth = "none"`. Set
  `api_key_env` to the name of the variable that holds the key, or set `auth` to
  `"none"` for a server that needs no key.
- `provider.<name>.auth = "<value>"; want x-api-key, bearer or none`.
- `provider.<name>.auth = "x-api-key"; api "openai-chat" sends the key as a bearer
  token, so auth must be "bearer" or "none"`. The `openai-chat` api cannot send
  `x-api-key`. Set `auth` to `bearer` or `none`.
- `provider.<name>.discover = true; api "<api>" does not support discovery, only
  "openai-chat" does`. Set `discover` to `false`, or use the `openai-chat` api.
- `provider.<name>.discover must be a bool`. Write `discover = true` or
  `discover = false`, without quotes.
- `provider.<name>.thinking = "<value>"; want one of off, low, medium, high`.
- `provider.<name>.base_url: <reason>`. The reason says which rule the
  address breaks, for example `base_url scheme must be https or http, got
  "ftp"` or `http is allowed only on localhost or loopback addresses`. The
  rules are in the Valid values column of `provider.<name>.base_url` in
  [configuration.md](configuration.md#provider).
- `policy.default_command_timeout_seconds = <n>; want a positive number`.
- `context.max_project_context_bytes = <n>; want zero or more`.

`<name>` in these messages is the endpoint's name, such as `opencode`.
`<value>` and `<n>` are the setting's value as you wrote it.

```text
ok  config: settings valid
ok  config: settings valid; project file not read (no workspace)
```

`settings valid` means the files parsed and the combined settings pass the
checks. Doctor cannot tell whether a given file was found, so the line does
not say. The `project file not read` form appears when no workspace was found, so the project
file was never read.

Config warnings appear in doctor's report. They do not appear in the program
unless you turn on the debug log. See [Debug log](configuration.md#debug-log).

---

## offline

```text
ok  offline: off
ok  offline: on; allowed: local; refused: anthropic, opencode
warn  offline: on; allowed: local; refused: anthropic, opencode; start needs --model naming an allowed endpoint: [provider].default names "opencode"
fail  offline: on; allowed: local; refused: anthropic, opencode; start refused: [models].compact names "anthropic"
```

Offline mode is on when `provider.offline` is `true` or you ran
`kirsch doctor --offline`. The line then lists every endpoint, built-in or yours,
as allowed (a loopback `base_url`) or refused, in name order, with `none` for an
empty list. It makes no network call.

It fails when `[models].compact`, `[models].quick` or a `[models].fallback` entry
names a refused endpoint, because Kirsch would not start whatever `--model` says;
the text after `start refused:` names the first such setting. Point that setting at
an allowed endpoint.

It is a warning when the only refused setting is the configured main
(`[models].main`, or `[provider].default` when that is not set). `kirsch doctor`
has no `--model` flag, so it cannot know how you will start. `kirsch --offline
--model <endpoint>` starts with an allowed `<endpoint>` whatever the configured main
is, so the warning says `start needs --model naming an allowed endpoint` and names the
setting. To start without `--model`, point that setting at an allowed endpoint. A
fail on a role wins over this warning.

With offline mode on, a request can also fail at connect with
`offline: refusing to connect to <address> (not a loopback address)`. It appears in
a turn error, in `kirsch models` as `discovery failed: ...` and in the `/model`
notice. It means the `base_url` passed the check on its text, but the name resolved
to an address that is not on this machine, so Kirsch refused to connect and sent
nothing. The usual cause is a `localhost` line in `/etc/hosts` or a resolver that
maps the name to another host. Fix the mapping, or write `127.0.0.1` or `[::1]` in
`base_url`. Offline mode never uses a proxy, so `HTTP_PROXY` and `HTTPS_PROXY` do
not apply to it.

See [Offline mode](configuration.md#offline-mode). With a config that did not load
the line reads `skipped: config did not load`.

---

## key

The key check reads the variable named by `api_key_env` for the default
endpoint, unless that endpoint has `auth = "none"`, which needs no key and reads
no variable. It prints the variable's name, and never the key itself.

```text
ok  key: endpoint <endpoint>: key found in <variable>
```

`<endpoint>` is the endpoint, `opencode` by default. `<variable>` is the
variable that supplied the key. It is `KIRSCH_<NAME>` when that variable is set,
and `<NAME>` otherwise. `<NAME>` is the endpoint's `api_key_env` value, which is
`OPENCODE_API_KEY` for the default endpoint.

```text
warn  key: endpoint <endpoint>: no key found (set KIRSCH_<NAME> or <NAME>); kirsch starts but cannot send a prompt
```

This is the line from the example report above, with `<endpoint>` as
`opencode` and `<NAME>` as `OPENCODE_API_KEY`. Kirsch starts, but it cannot send a prompt. The error you
see when you send one is described under [No API key](#no-api-key). Set the
variable as described there.

```text
ok  key: endpoint <endpoint>: no key needed (auth = none)
```

The default endpoint has `auth = "none"`, so Kirsch sends no key and doctor has
nothing to look for.

```text
warn  key: endpoint <endpoint>: api_key_env does not look like an environment variable name (value withheld); fix the setting
```

This appears when `api_key_env` holds something that is not a variable name.
A common cause is a key pasted into the setting by mistake. Doctor withholds
the value, so the line does not show it. Set `api_key_env` to a variable name
such as `OPENCODE_API_KEY`. If the value you pasted was a real key, treat that
key as exposed, and replace it at the provider. A settings file may have
been committed or shared.

```text
warn  key: skipped: config did not load
```

The config did not load, so there is no endpoint to check. Fix the `config`
line first.

---

## backend

```text
ok  backend: search_code uses ripgrep
```

Kirsch's `search_code` tool, which the model uses to search your code, is
using ripgrep. Nothing to do.

```text
warn  backend: search_code uses pure-go (rg is not on PATH)
```

`search_code` is using Kirsch's built-in search, because ripgrep is not on
your `PATH`. Search works. See [Missing ripgrep](#missing-ripgrep).

This line is never skipped. It does not read the config.

---

## model

```text
ok  model: endpoint <endpoint>, model <id>: context window <tokens> tokens
```

`<endpoint>` is the endpoint's name. `<id>` is the model's name as Kirsch's model table records it. That can
differ from the name in your config. `<tokens>` is the context window Kirsch
assumes for the model. Nothing to do.

```text
warn  model: endpoint <endpoint>, model <model>: not in the table; conservative fallback, context window <tokens> tokens
```

`<model>` is the model name from your config. Kirsch does not know this
model, so it uses a conservative context window. The program shows the same
situation as `Unknown model: cost display unavailable; conservative budget in use.`
The warning does not stop Kirsch. Check the model name in your config for a typo. If the name is correct, the warning remains.

```text
warn  model: skipped: config did not load
```

The config did not load, so there is no model to check. Fix the `config` line
first.

---

## context

The context check looks for the project files Kirsch reads into the model's
instructions. The default list is `AGENTS.md` and `CLAUDE.md`. See
[configuration.md](configuration.md#context).

```text
ok  context: <file>, <size> bytes
```

`<file>` is the first entry in `context.project_files` that is an ordinary
file in the workspace. `<size>` is its size on disk in bytes.

```text
ok  context: none; looked for <files>
```

None of the listed files is present. `<files>` is the list from
`context.project_files`, separated by commas. Kirsch runs without project
context. This is not a warning.

```text
ok  context: none; no project files configured
```

`context.project_files` is an empty list, so there is nothing to look for.

```text
warn  context: <file>, <size> bytes; <warning>
```

A file was chosen, but a candidate in the list was skipped. `<warning>` is one
from the list below. More than one can appear. Kirsch reads the
chosen file.

- `project context candidate "<name>" refused: <reason>`. Kirsch refuses a
  name that matches a secrets pattern such as `.env`, `*.pem` or `*.key`, a
  path inside `.git`, `.kirsch` or `.ssh`, a path that leads outside the workspace, an
  absolute path, and an empty path. `<reason>` says which.
- `project context candidate "<name>" is not a regular file`. The candidate
  is a folder or another special item.

```text
warn  context: a candidate could not be read: <error>
```

Kirsch could not read a candidate, so it chose none. `<error>` is one of
the forms below, and any warnings from above follow it:
`stat project context candidate "<name>": <error>` or
`read project context candidate "<name>": <error>`.

Fix a context problem by correcting the name in `context.project_files`, then
checking that the file exists, is an ordinary file, and sits inside the
workspace. A path in `context.project_files` must be relative to the
workspace root.

```text
warn  context: skipped: config did not load
warn  context: skipped: no workspace
```

The `skipped: config did not load` form means the config did not load. The `skipped: no workspace` form means no workspace
was found, so there is no folder to look in. Fix the `config` or `repository`
line first.

---

## state

The state check looks at the folder where Kirsch saves sessions. That folder
is `session.storage_dir` in your config, and the default is
`~/.local/share/kirsch/sessions`. Kirsch keeps one folder for each project
inside the `sessions` folder, and keeps `index.json` in the folder above it.
The check looks at the project's folder, then at the folder above `sessions`
and its `index.json` file. See [configuration.md](configuration.md#session).

The `ok` lines say the folder is usable:

```text
ok  state: <dir> exists and is writable
ok  state: <dir> does not exist yet; kirsch will create it (<ancestor> is writable)
```

`<dir>` is the project's session folder. `<ancestor>` is the nearest folder
above it that already exists. A first run usually prints this form,
because Kirsch has not created the folder for that project. That is
normal.

The `warn` lines say the check could not be made on this system, or that
the folder has not been made. Kirsch starts.

```text
warn  state: <dir> exists; writability not checked on this platform
warn  state: <dir> does not exist yet; writability of <ancestor> not checked on this platform
warn  state: <folder> exists; writability not checked on this platform
warn  state: <index> exists; readability not checked on this platform
```

`<folder>` is the folder above `sessions`. `<index>` is `index.json` inside it.

The state check can also print these lines, when an earlier check left it
nothing to read:

```text
warn  state: skipped: config did not load
warn  state: skipped: no workspace
```

Fix the `config` line, or the `repository` line, first.

The `fail` lines are the ones to fix. Each one ends with a reason Kirsch
cannot start, or cannot create a new session:

```text
fail  state: cannot work out the state folder: home directory unknown; kirsch cannot start until this is fixed
```

Kirsch cannot find your home folder, and the session folder is under it.
Check that the `HOME` variable is set in the shell you start Kirsch from.
The `lock` line repeats the first part of the message, as a warning.

```text
fail  state: <dir> is not a folder; kirsch cannot start until this is fixed
```

Something that is not a folder sits where the session folder should be.
Rename that file, so Kirsch can make the folder.

```text
fail  state: <dir> is not writable; kirsch cannot create a new session, so any start that needs one fails until this is fixed
```

You do not have write access to the session folder. Give yourself write access
to it, or change `session.storage_dir` to a folder you can write to.

```text
fail  state: cannot read <dir>: <error>; kirsch cannot start until this is fixed
```

Kirsch cannot read the session folder. `<error>` is the operating system's
message, with the path left out. Check the folder's permissions.

```text
fail  state: <dir> does not exist and <ancestor> is not a folder; kirsch cannot start until this is fixed
fail  state: <dir> does not exist and <ancestor> is not writable; kirsch cannot start until this is fixed
fail  state: <dir> does not exist and <ancestor> cannot be read: <error>; kirsch cannot start until this is fixed
```

The session folder does not exist, and Kirsch cannot create it, because the
nearest folder above it cannot take a new folder.
Fix that folder, or change `session.storage_dir`.

```text
fail  state: cannot read <folder>: <error>; kirsch cannot start until this is fixed
fail  state: <folder> is not a folder; kirsch cannot start until this is fixed
fail  state: <folder> is not writable, so index.json cannot be updated; kirsch cannot create a new session, so any start that needs one fails until this is fixed
fail  state: cannot read <index>: <error>; kirsch cannot start until this is fixed
fail  state: <index> is a folder, not a file; kirsch cannot start until this is fixed
fail  state: <index> is not readable; kirsch cannot start until this is fixed
```

These cover the storage root and its `index.json` file, which Kirsch reads
and writes when it starts a session. Fix the named folder or file: give it the
permissions it needs, or move the item that is in its way. Rename rather
than delete a file you are unsure of.

---

## lock

The lock check asks whether another Kirsch is running in the same project.
Kirsch guards each project with a lock, so a second copy starts
with fewer features. See [Lock held](#lock-held) below.

```text
ok  lock: free
ok  lock: free (no lock file yet)
```

No other Kirsch holds the lock for this project. The `(no lock file yet)` form
appears before the lock file has been created. Each is normal.

```text
warn  lock: held by another kirsch in this workspace; a new start would skip resume and session grants
```

Another Kirsch is running in this project. A new start would skip resume and
session grants. Doctor does not disturb the other copy. See
[Lock held](#lock-held).

```text
warn  lock: free, but <lockPath> is not writable; the single-instance guard will be off
```

`<lockPath>` is the `.lock` file in the project's session folder. Kirsch can
take the lock only if it can write to that file. Otherwise it runs without
the single-instance guard. Give yourself write access to the file.

```text
warn  lock: could not check the lock: <error>
warn  lock: not checked on this platform
warn  lock: skipped: config did not load
warn  lock: skipped: no workspace
```

These mean the lock could not be checked, so the state is unknown. The
`could not check` form gives the operating system's message. The `skipped` forms have the
same meaning as on the other checks above.

---

## hooks

These lines appear only when at least one `[[hooks]]` entry is configured, in
your global config or in the project's. With none, doctor prints nothing about
hooks. Doctor lists the hooks and never runs one: it looks up the program of
each hook and starts nothing. They come just before the `trust` line. See
[`[[hooks]]`](configuration.md#hooks) for the settings.

```text
ok  hooks: 2 hooks (1 global, 1 project); 2 taken
ok  hook: record on patch_applied: source global /home/you/.config/kirsch/config.toml; run[0] "some-binary" (+1 arg) found at /usr/local/bin/some-binary
ok  hook: lint on session_end: source project .kirsch/config.toml, trusted; run[0] "lint-bin" (+0 args) found at /usr/local/bin/lint-bin
```

The `hooks` line counts the hooks. A `hook` line gives the hook's name, its
event, the config file it came from, and for a project hook whether it is
trusted. It then gives the program it would run, which is the first word of `run`,
and how many arguments follow that word: `(+1 arg)`, `(+2 args)`. The arguments
themselves are never shown; `kirsch trust` lists a project hook's full argv. A
bare name is looked up on your `PATH`. A word with a `/` in it is checked as a
file; a relative one is read against the workspace root, because that is where
Kirsch starts a hook. A `..` in the word is read the way the system reads it
when it starts the hook, after any link before it, not as text with the `..` cut
out. The program has to be a file you can execute. Names and paths with an
unprintable character are shown in quotes.

```text
fail  hook: gate on session_start: source global /home/you/.config/kirsch/config.toml; run[0] "gate-bin" (+1 arg) not found on PATH; on_error block on session_start: the start would stop
```

The program is not found, and the hook is `on_error = "block"` on
`session_start`, so Kirsch would refuse to start. Install the program, fix the
name or path, or set `on_error` to `"warn"`. The same `fail` is given when the
program is there but Kirsch could not start it: a folder on the way to it is a
file (`not a directory`), cannot be searched (`permission denied`) or loops
through links (`too many levels of symbolic links`), or a bare name is found only
as a relative `PATH` entry, which Kirsch does not start. The line says `cannot
be started at` or `relative path` instead of `not found`.

```text
warn  hook: record on patch_applied: source global /home/you/.config/kirsch/config.toml; run[0] "some-binary" (+1 arg) not found on PATH
```

The program is not found, and a failure would only warn. The hook fails each time
its event comes, until the program is found.

```text
warn  hook: gate on patch_applied: source project .kirsch/config.toml, not trusted; run[0] "gate-bin" (+1 arg) found at /usr/local/bin/gate-bin; ignored until kirsch trust
```

A project hook does not run until the project is trusted, so it is listed and
not taken. Run `kirsch trust`, read the hooks it lists, and answer `y`. See
[My project allow entries are ignored](#my-project-allow-entries-are-ignored).

```text
warn  hook: lint on patch_applied: source project .kirsch/config.toml, trusted; run[0] "./tools/lint" (+1 arg) found at /home/you/project/tools/lint; trust does not cover that file
```

A project hook runs a file inside the workspace. This is also said when the path
points outside but a link leads into the workspace (even a link whose target does
not exist yet), or the path is inside and a link leads out. Trust covers the
whole set, the config, the commands and the agent profiles, and not the file the
hook runs, so an edit to that file after you trusted the project is not noticed.
Read the file before you rely on it.

```text
warn  hook: project hooks list in .kirsch/config.toml was refused whole, no hook of it runs: <problem>
```

The project's `[[hooks]]` list is not valid, so none of its hooks load. The
problem names the entry and the key to fix. The `hooks` line then ends with `; a
project hooks list was refused whole`.

```text
warn  hook: gate on patch_applied: source project .kirsch/config.toml, trust not checked; run[0] "gate-bin" (+1 arg) found at /usr/local/bin/gate-bin; not taken: trust was not checked
```

Doctor could not check trust, so it cannot say the project hook runs and lists it
as not taken. Fix whatever the `trust` line says stopped the check, then run
doctor again.

```text
warn  hook: gate on session_start: source global /home/you/.config/kirsch/config.toml; run[0] "./gate" (+1 arg) is a relative path and there is no workspace to read it against, not checked; run[0] could not be checked, so doctor cannot say whether the hook starts
```

Doctor could not tell whether the program is there: a relative path had no
workspace to be read against, or the check of the file, or the lookup on `PATH`,
failed for a reason doctor cannot decide, such as a file name that is too long.
The failures Kirsch's own start would meet too are not in this group: they are
`not found`, or `cannot be started` as described above. This is a warn even with
`on_error = "block"` on `session_start`, because doctor cannot say the start would
stop. Fix the cause the line gives, then run doctor again.

---

## trust

The trust check asks whether the project's files are trusted: its
`.kirsch/config.toml`, its commands in `.kirsch/commands` and its agent profiles
in `.kirsch/agents`. One `kirsch trust` records all of them together. Until the
set is trusted, the project's allow entries do not apply and its commands and
profiles do not load. The check reads what Kirsch reads at start. It prints
counts and paths, never the content of a file. Every state is `ok` or `warn`,
because an untrusted project never stops Kirsch starting.

```text
ok  trust: nothing to trust: no project config, commands or agent profiles
ok  trust: trusted: 1 config, 2 commands, 1 agent profile
```

There is nothing to trust, or the files are trusted exactly as they are. Each is
normal.

```text
warn  trust: not trusted: run kirsch trust; 1 config, 2 commands
warn  trust: not trusted: changed since it was trusted: added <path>; removed <path>; changed <path>; run kirsch trust
warn  trust: not trusted: the earlier trust record is in an old format and trusts nothing; run kirsch trust
```

The project has files and they are not trusted. The second form names what
differs from what you trusted, with only the parts that apply. Run
`kirsch trust` in the workspace, read what it lists, and answer `y`. See
[My project allow entries are ignored](#my-project-allow-entries-are-ignored).

```text
warn  trust: trust record unreadable, nothing is trusted: <reason>; run kirsch trust to replace it; <counts>
warn  trust: trust record unavailable, nothing is trusted: <reason>; <counts>
warn  trust: trust record would be inside the workspace, nothing is trusted; set [session] storage_dir in the global config to a folder outside the workspace; <counts>
warn  trust: not checked: the trust record's location was not checked against the workspace; <counts>
warn  trust: skipped: config did not load
warn  trust: skipped: no workspace
```

Nothing is trusted, for the reason given: the record cannot be read, its folder
cannot be worked out, or the folder lies inside the workspace, where a patch
could rewrite it. The `skipped` forms have the same meaning as on the other
checks above.

---

## Common failures

### No API key

**What you see.** Kirsch opens, but it cannot send a prompt. When you send
one, an error card titled `auth` reads:

```text
no API key for endpoint "opencode" (set KIRSCH_OPENCODE_API_KEY or OPENCODE_API_KEY)
```

On a fresh start, the onboarding screen also shows this, with the variable
names. It stays while the transcript holds only notices, such as `no previous
session — starting fresh`, and every notice fits beneath it. A resumed session
that already has messages in its transcript does not show the onboarding, so
check the key with `kirsch doctor`, below, instead.

**What to do.** Set the variable in the shell you start Kirsch from. Use the
bare name, or the prefixed one if you already use it for other tools:

```bash
export OPENCODE_API_KEY="<your-opencode-key>"
```

[install.md](install.md#set-up-your-api-key) has the details. Run
`kirsch doctor` to confirm: the `key` line should read `key found in`.

### Not in a repository

**What you see.** When you start Kirsch outside a Git repository, and without
`--workspace`, it stops before the screen opens. Kirsch prints its own message
after the program name:

```text
kirsch: Kirsch runs inside a Git repository.

Either cd into a repository, or point Kirsch at a directory explicitly:
    kirsch --workspace /path/to/project
```

This is the output of a run from an empty folder. Kirsch exits with status `1`.

`doctor` says the same thing in its own words:
`fail  repository: not in a Git repository` (see [repository](#repository)).

**What to do.** Either `cd` into the repository, or pass the folder with
`--workspace`:

```bash
kirsch --workspace /path/to/project
```

With `--workspace`, a folder that is not a Git repository works. Kirsch
starts with its Git features off. Doctor shows this as a `warn` line for the
`repository` check.

If you are sure you are inside a repository, check that
`git rev-parse --show-toplevel` works there. Kirsch treats any failure of that
command as 'not in a repository'.

### 401 or 403: rejected the API key

**What you see.** A prompt ends in an error that names the endpoint and the
status. Kirsch builds this text for a 401 and for a 403:

```text
provider "<endpoint>" rejected the API key (HTTP <status>); set KIRSCH_<NAME> or <NAME>
```

`<endpoint>` is the endpoint's name, `opencode` by default. `<status>` is
`401` or `403`. `<NAME>` is the endpoint's `api_key_env` value. The program
shows it in an error card titled `turn_error`, with extra text in
front of that message. For the default endpoint the card reads:

```text
agent: model stream: provider_error: auth: provider "opencode" rejected the API key (HTTP 401); set KIRSCH_OPENCODE_API_KEY or OPENCODE_API_KEY
```

**An endpoint with `auth = "none"`.** Such an endpoint sends no key and no auth
header, so Kirsch has no key to blame. For a 401 or a 403 from it, the text is
different:

```text
provider "<endpoint>" refused an unauthenticated request (HTTP <status>); the endpoint needs auth and api_key_env set
```

The server wants a key that Kirsch did not send. Set the endpoint's `auth` to
`bearer` (or `x-api-key` on an `anthropic-messages` endpoint) and set its
`api_key_env` to the variable that holds the key, then set that variable in the
shell you start Kirsch from. If the server should need no key, check the
`base_url` and that you are talking to the server you meant.

**Why it can mislead.** The same message appears for a 401 and for a 403, whatever
the cause. The key is not always the problem. The endpoint may be
wrong, or the account may not have permission to use the model. The message
gives no way to tell these apart. So check in this order:

1. **The key.** Run `kirsch doctor`, and check the `key` line. Then confirm
   the variable is set in the shell you start Kirsch from, and that the value
   is the key you meant.
2. **The endpoint.** Check `base_url` and `auth` for the endpoint in your
   config. See [configuration.md](configuration.md#key-reference).
3. **The model.** Check the `model` setting. Your account may not allow the
   model you named.

Doctor cannot show a `401` or `403`, because it makes no network calls and
never sends a prompt.

### When the provider is busy or rate-limited

**What happens.** This applies to an endpoint with
`api = "anthropic-messages"`, the default. An endpoint with `api = "openai-chat"`
makes one attempt and does not retry: a rate limit, a timeout, a server error or
a dropped connection ends the request at once, with no `provider retry` debug
line. For such an endpoint the card's text depends on the failure:

- A `429` reads `rate limited`, and a server error reads
  `service unavailable (HTTP <status>)`. Each is followed by the provider's own
  message where it sent one. Any other status without its own text, such as
  `408`, reads `HTTP <status>`, also followed by the provider's message where it
  sent one.
- A failure before any response headers arrive, such as a refused or dropped
  connection or a stall, reads `request failed:` followed by the transport's
  error or `no data from the provider for N s`.
- A stall after the headers arrive, including before the first event of a `2xx`
  event-stream reply, reads `provider stream read: no data from the provider for
  N s`. On a non-2xx reply, a stall while Kirsch reads the error body leaves the
  status text from the first bullet.
- A `2xx` reply whose content type is `application/json` or any `+json` type is
  not a stall: the server answered with one whole reply instead of a stream. The
  card reads `expected an event stream, got <type>`, where `<type>` is the media
  type the server sent. When the body holds a server message, the card ends
  with `: server said "<message>"`.
- A connection dropped partway through the body of a `2xx` reply shows the
  decoder's or transport's own error text.

See [The Chat Completions request](providers.md#the-chat-completions-request).

On an `anthropic-messages` endpoint, when the provider is busy, rate-limits you,
or does not answer in time, Kirsch sends the request again. It sends at most three requests
in all for one reply. It waits one second before the second request and four
seconds before the third. If the provider sends a `Retry-After` header, Kirsch
waits for the time that header gives instead. Kirsch honours a `Retry-After` of
up to 60 seconds, given as a number of seconds or as a date. A longer wait ends
the reply at once, with no further request. A `Retry-After` in any other form is
ignored, and the one-second and four-second waits apply.

**Which failures are retried.** Kirsch retries:

- a rate-limit response, unless Kirsch recognises it as a lockout;
- a request timeout;
- a server error, any status from 500 to 599;
- a dropped connection, such as a connection reset or a connection closed early.

In this version Kirsch recognises no lockout, so every rate-limit response is
retried.

**Which failures are not retried.** A bad request, an authentication failure
(`401` or `403`), a billing failure (`402`) and a rate-limit lockout are not
retried. Nor is any other status. A failure after the reply has started to
arrive is not retried either.

**What you see.** Retries are not shown on the screen in this version. The reply
waits, then either arrives or ends in an error card titled `turn_error`. When
every attempt fails, the card's text names `rate limited` for a `429`, and
`service unavailable` for any other failure, followed by the provider's own
message.

**Where to see the retries.** Turn on the debug log for one run with
`KIRSCH_DEBUG=1` or `kirsch --debug`. Each retry writes a line whose `msg` is
`provider retry`, with the fields `attempt` (the attempt that failed), `status`
(`0` for a dropped connection) and `wait` (for example `1s`). The log goes to
`$XDG_STATE_HOME/kirsch/debug.log`, or to `~/.local/state/kirsch/debug.log` when
`XDG_STATE_HOME` is unset. See [Debug log](configuration.md#debug-log). To list
the retries, run `grep 'provider retry'` on that file.

### When main fails and a fallback answers

**What happens.** A request to the main endpoint can fail after Kirsch has
retried it (on an `anthropic-messages` endpoint, as in the section above) or at
once, as with a refused key or on an `openai-chat` endpoint. When
`[models].fallback` names an endpoint whose API key is set (or that needs none),
Kirsch then sends the same request once to the first such endpoint. It does not
try a second one. This happens only when the failure comes before any reply text
or tool call has arrived, and never after you cancel. See
[Models](configuration.md#models).

**What you see.** One notice line appears before the reply. When the fallback
answers, it reads:

```text
· <main> failed (<reason>); <fallback> answered (<model>)
```

The fallback's reply follows the notice. When the fallback fails as well, the
notice reads:

```text
· <main> failed (<reason>); <fallback> failed too
```

The error card after it is the fallback's error, so its text names the fallback
endpoint. `<reason>` says what went wrong with main. It is the kind of failure,
such as `auth` for a refused key, or `error` when Kirsch has no kind for it.

The notice is shown in the live session only. Resuming the session does not show
it again. A reply from the fallback is priced at the fallback model's rates. After a
resume, the cost total is priced at main's model, so it can differ from the total
you saw.

**When `failed too` appears.** Both endpoints failed the request. Check the
fallback the same way you would check main, in this order:

1. **The key.** If the fallback needs a key (its `auth` is not `none`), its
   `api_key_env` names the variable that holds it. Confirm that variable is set
   in the shell you start Kirsch from. A fallback with `auth = "none"` sends no
   key, so skip to the next step.
2. **The endpoint.** Check the fallback's `base_url` and `auth` under
   `[provider.<name>]`. See [configuration.md](configuration.md#key-reference).
3. **The model.** Check the fallback's `model`. `kirsch models` lists each endpoint
   with its model. It shows `unknown (not in catalog)` for a model the catalog does
   not list.

**Where to see each attempt.** Every attempt writes one `fallback_used` line to the
session file, whether the fallback answered or failed. The line holds these fields:

- `from`, the main endpoint's name;
- `to`, the fallback endpoint's name;
- `model`, the fallback's model id;
- `reason`, as in the notice;
- `ok`, `true` when the fallback began to answer, and `false` when it failed.

The session files sit in the sessions folder that `session.storage_dir` names. By
default that is `~/.local/share/kirsch/sessions`, with one folder per workspace. To
list the attempts, run `grep -rn fallback_used` on that folder. With the debug log on,
each attempt also writes a `provider fallback` line with the same fields and no key.
See [Debug log](configuration.md#debug-log).

### Compaction went to main instead of my compact endpoint

**What happens.** When `[models].compact` names an endpoint, the summary request of a
compaction goes there. A compaction runs on main instead when that endpoint cannot be
used, or when the summary does not fit its model's window. Either way, the transcript
shows one notice before the summary request. See [Compaction](usage.md#compaction).

**What you see.** One of these two lines:

```text
compact endpoint <name> is not usable (<reason>); compacting on <main>
```

```text
compaction does not fit <compact endpoint>; compacting on <main>
```

**Before you compact.** `/status` shows the compact part of its line as
`compact <endpoint>/<model>` when the summary can go there, and as
`compact <name> not usable; main used` when it cannot. If you see the second form, the
first notice follows when you compact, once the conversation has enough turns to
compact. Below that, `/compact` shows `nothing to compact yet` and sends nothing.

**When the first notice appears.** `<reason>` says why the endpoint cannot be used.

1. `no API key`. The endpoint needs a key (its `auth` is not `none`), and the key
   is not set in the shell you start Kirsch from. Set the variable named by the
   endpoint's `api_key_env`, or `KIRSCH_` followed by that name. Kirsch checks
   both. An endpoint with `auth = "none"` never gives this reason. See
   [Models](configuration.md#models).
2. `unknown endpoint`. Kirsch refuses a `[models].compact` name that is not in
   `[provider]` when it starts, so this reason should not appear. If it does, check
   the spelling of the name in your config file.
3. A provider build error, shown on one line with the key text replaced by `[key]`.
   Check the endpoint's `base_url`, `auth` and `model` under `[provider.<name>]`.
   See [configuration.md](configuration.md#key-reference).

**When the second notice appears.** The summary request is larger than the compact
model's context window, less the output the summary may use. Check the compact
endpoint's `model`. `kirsch models` lists each endpoint's model with its window. A
model with a smaller window than main makes this notice likely. `/new` starts a session
with a shorter history.

**When the summary call itself fails.** A separate compact endpoint has no fallback. If
its summary call fails, the compaction fails with a `compaction failed:` notice, and
main is not tried, so the summary does not go to main in this case. Check the
endpoint's key (if it needs one), `base_url` and `model` as in steps 1 and 3
above.

### `kirsch models` shows no discovered rows

**What happens.** An endpoint has `discover = true`, but `kirsch models` lists only
its configured row. When discovery could not run, Kirsch prints one line to stderr
for that endpoint and still exits 0:

- `kirsch: models: endpoint "<name>": discovery failed: <reason>`. The reason is
  one of: `HTTP <status>` (the server answered something other than 200; `401`
  usually means the key is wrong or missing), `HTTP <status>: redirect refused`
  (Kirsch follows no redirect, so set `base_url` to the final address), a timeout
  (the server took longer than 2 seconds; start the server or load a model first),
  a connection error (nothing is listening at `base_url`),
  `response is not a model list` (the route is not an OpenAI-style `/models`), or
  `response is larger than 1048576 bytes`.
- `kirsch: models: endpoint "<name>": discovery skipped: no API key (set
  KIRSCH_<VAR> or <VAR>)`. The endpoint has `auth = "bearer"` and neither variable
  is set. Set one, or use `auth = "none"` for a server that needs no key.
- `kirsch: models: endpoint "<name>": skipped <N> model ids: too long or containing
  spaces or control characters`. The server answered, and <N> of its ids were left
  out because each is over 256 bytes or holds a space or a control character. The
  other ids are listed. Such an id cannot be used by name here; fix the id on the
  server if you need it.

The line never holds the key. With no line, the server answered and listed no
model other than the configured one. Discovery runs in `kirsch models` and in the
`/model` picker, and only for an `openai-chat` endpoint; see
[Listing your models](usage.md#listing-your-models).

In `/model` the same failures show as one transcript notice, `model discovery failed
for <endpoint>: <reason>`, with the same reasons, and the configured rows stay in the
list. An endpoint that needs a key and has none is left out of `/model` entirely, so
it gives no notice. A failure is not remembered: open `/model` again once the server
is up. A server that is slow to answer adds its rows up to 2 seconds after the list
opens; the list is usable meanwhile. Ids left out as above give one notice per
endpoint, `skipped <N> model ids from <endpoint>: too long or containing spaces or
control characters`.

### Missing ripgrep

**What happens.** Without ripgrep, `search_code` uses Kirsch's own search.
Search works. If ripgrep is on your `PATH` but fails during a search,
Kirsch also falls back to its own search, rather than failing the tool.

**What doctor shows.** Warnings, which do not fail doctor:

```text
warn  rg: not found on PATH; search_code uses the pure-Go fallback
warn  backend: search_code uses pure-go (rg is not on PATH)
```

These are the lines from the `rg` and `backend` checks.

**What to do.** Install ripgrep with your system's package manager. See
[install.md](install.md#ripgrep-optional).

### Lock held

**What you see.** A second Kirsch in the same project does not resume the
last session, and it turns off session grants. The program shows these
messages. Each line reads as follows:

- In the status bar, as a persistent warning: `another Kirsch is running here`
- When it would resume on launch: `auto-resume skipped — another Kirsch instance is running`
  (the notice that starts a new session in its place)
- When you run `kirsch resume`: `resume skipped — another Kirsch instance is running`

Session grants are switched off in this copy. The policy setting that
controls them is explained in
[configuration.md](configuration.md#policy).

If the lock cannot be taken for another reason, the status bar shows
`lock unavailable — single-instance guard off`.
In this case the guard is off, and Kirsch runs as normal.

**What to do.** If you want resume and grants in this project, close the
other Kirsch and start again. If you see the warning and expected no other
Kirsch to be running, look for one in another terminal. Running
`kirsch doctor` does not take the lock from a copy that is already running.

### My reply stopped mid-way

**What you see.** A dim line under the reply:

```text
· reply cut off — output limit reached (N tokens)
```

**What happens.** The model reached the output limit that Kirsch sent with that
reply, so it stopped there. The line is shown under the reply, after its text and
above any tool cards from the same reply. `N` is that limit as a plain number. The
reply is incomplete. Nothing else went wrong.

The line is shown again when you resume the session, for replies written by
v0.1.2 or later. Older sessions do not show it. A reply made only of thinking,
with no text, that is cut off shows the line as it stops but not after a resume.

**What to do.** Ask for less in one message, or split the work into two requests.
To give a reply more room, use a model with a larger output limit, by setting
`provider.<name>.model` (see [configuration.md](configuration.md)). A model that
Kirsch does not know gets 16384 tokens.

**What you see on a tool card.** A tool card in the same reply shows a failed
call, with this text in its head row:

```text
✗ not run: the reply was cut off at the output limit before this call was complete
```

**What happens.** This is the same cut-off, seen on a tool call. Kirsch did not run
the call, because its reply reached the output limit. Kirsch sends the reason to the
model in the next request, so the model knows the call was not run. The card and
the reason are described in [usage.md](usage.md#a-reply-that-stops-early).

**What to do.** Use the remedies under *What to do* above. Ask for less in one
message, or split the work into two requests. To give a reply more room, use a
model with a larger output limit.

### Copy did not reach my clipboard

**What you see.** You pressed `c`, or ran `/copy`, and the hint under the
composer says one of these:

```text
copy failed: no clipboard route
```

```text
sent 1204 characters (OSC 52)
```

The number is the length of your text, and it varies.

**What happens.** Kirsch tries two routes. The first is the clipboard tool on the
computer Kirsch runs on. The second is an escape sequence, OSC 52, written to the
terminal, which the terminal can use to set the clipboard.

- `copy failed: no clipboard route` means neither route worked. Kirsch found no
  working clipboard tool: the tool may be missing, or it may exist but fail or
  time out. Kirsch also did not write the sequence, because its output is not a
  terminal or `TERM` is `dumb`. That happens when the output is piped or
  redirected, or when `TERM` is set to `dumb`.
- `sent 1204 characters (OSC 52)` means the clipboard tool failed or took longer
  than 3 seconds, so the sequence went to the terminal. Kirsch cannot see whether
  the terminal used it. If nothing pastes, the terminal or a multiplexer dropped
  the sequence. Kirsch does not know which, so the notice says only that the
  sequence was sent.

**What to do.**

- **tmux.** Turn on clipboard passing. Add `set -g set-clipboard on` to your
  `~/.tmux.conf`, start tmux again or reload the file, then copy again.
- **macOS Terminal.app.** Terminal.app ignores OSC 52. A copy there works only
  through the clipboard tool on the Mac, so a `sent … (OSC 52)` notice means nothing
  will paste. Copy from a terminal that accepts OSC 52 instead.
- **SSH.** On the server, the clipboard tool may be missing, so a copy becomes
  `sent … (OSC 52)`. That sequence reaches your own computer only if the terminal
  on your side accepts OSC 52, and only if nothing between the two drops it, such
  as a multiplexer without the setting above. If you see `copied N characters` over
  SSH, the text reached a clipboard on the server, not on your computer.
- **Large copies.** Some terminals drop a very long OSC 52 sequence. Copy less at a
  time: `/copy code N` takes one code block, and `c` takes one reply.

### Kirsch asks before running a repeated tool call

**What you see.** A card titled `repeated tool call`. Its body names a tool, and its
only keys are `[y]` and `[n]`:

```text
┌─ approval required ──────────────────────────────────────────────────────┐
│ repeated tool call                                                       │
│                                                                          │
│ read_file requested 3 times in a row with the same input                 │
│                                                                          │
│ [y] run it again   [n] stop the turn                                     │
└──────────────────────────────────────────────────────────────────────────┘
```

**What happens.** During one turn, the model asked for the same tool call, with the
same input, in a row up to the threshold. Kirsch holds the next repeat instead of
running it. Nothing has failed. The card is a check on a model that may be stuck
repeating a call. The body names the tool and the length of the run.

**What to do.**

- Press `y` if the repeated call is what you want. It runs. Kirsch asks again only
  when the same call has repeated in a row up to the threshold once more.
- Press `n` if the model is going round in circles. The call does not run, the model
  is told that it was not run, and the turn stops with the notice
  `turn stopped — a repeated tool call was not run`. No error card appears. Send a
  new message to carry on; the count starts again.
- `Esc` also stops the turn.

A model that is stuck usually repeats a call because its last result did not answer
what it needed, or because the request was unclear. A clearer instruction usually
helps more than pressing `y` again: name the file or the value you want, say what the
output should show, or say what to do when a call gives the same result. For the
card's keys, see [usage.md](usage.md#the-approval-model).

### Kirsch says the budget cap is reached

**What it means.** The notice reads `budget cap reached — $<spent> spent of
$<cap>; this turn could cost up to $<estimate>`. Kirsch did not start the turn.
It estimated what the turn's first request could cost, and the session's
spending so far plus that estimate is over the cap. Nothing was sent to the
model, and the refused turn is not kept in the session. Your message stays in
the transcript. The notice never appears for a flat-rate model or one whose cost
is unknown, because the cap is not applied to those.

**What to do.**

- To allow more spending in this session, run `kirsch --budget-usd <amount>`
  for one run, or raise `max_cost_usd` in your global config file. A value of
  `0` removes the cap.
- To start the count again, start a new session with `/new`, or run
  `kirsch --new`. A new session starts with nothing spent.
- To see where the session stands, type `/status`. The budget segment shows the
  spending so far and the cap.

**Why a turn can end above the cap.** The check runs once, before a turn starts,
and it uses an estimate. The input figure is a rough count from the size of the
text, and the output figure is the model's maximum. Later requests in the same
turn, and compaction, are not checked. A turn that started under the cap can
therefore finish above it. The cap limits the start of a turn, not its end.

---

### /model shows no endpoints, or kirsch resume uses a different model

**What you see.** The notice depends on the situation:

When `/model` shows this notice, no list opens:

```text
no model to switch to: no endpoint has an API key set
```

`/model` lists the endpoints whose API key is set, and every endpoint with
`auth = "none"`, which needs no key. With none of either, there is nothing to
choose.

When `kirsch resume` uses a model other than the one you expected, a notice in the
transcript explains why:

```text
this session last used <endpoint>, which is unavailable (<reason>); using <main>
```

Kirsch then uses `<main>`, which is `[models].main` for the session. The reason is
`no such endpoint` when the endpoint is no longer in your config, or `no API key`
when the endpoint needs a key and its key variable is not set in the shell you
started Kirsch from. An endpoint with `auth = "none"` needs no key, so it never
gives `no API key`.

When `kirsch resume` runs a different model on the same endpoint, check two things.
A model you picked from the discovered rows is restored only while the endpoint
still has `discover = true`; without it the endpoint runs its configured `model`.
And a session you started before Kirsch recorded the choice as discovered (an
earlier version) always resumes on the configured `model`. If you edited the
endpoint's `model` since the session ran, the resumed session uses the edited one:
the config wins over the recorded line, and no notice is shown.

**What to do.**

- For the empty list, every endpoint needs a key and none has one set: an
  endpoint with `auth = "none"` needs no key and is always listed. Set the
  endpoint's key variable in the shell you start Kirsch from, then start Kirsch
  again. [No API key](#no-api-key) has the variable names. `kirsch doctor`
  checks the main endpoint's key: it shows a `key` line for that endpoint, and
  it says `no key found` where a key is missing.
- For the resume notice with `no API key`, set the key in that shell, then run
  `kirsch resume` again. Nothing is written when the notice shows, so the recorded
  choice still stands and the resume restores it.
- For `no such endpoint`, the name is no longer under `[provider]` in your config.
  Add it back, or pick another endpoint with `/model`.
- For a resumed session on the wrong model of a `discover = true` endpoint, pick the
  model again with `/model`, or set the endpoint's `model` in your config.
- To change the default for every start, edit `[models].main` in your global config
  file. `--model` on the command line picks the endpoint for that start and for the
  session it resumes, and a later `kirsch resume` keeps it.

### My project allow entries are ignored

A project's `[policy] allow` entries apply, and its slash commands and agent
profiles load, only after you trust the project's files exactly as they are.
`/status` shows the state. When the project has such files, it shows one of these
parts, after the budget part:

- `project files trusted (1 file)`, or `project files trusted (<N> files)`: the
  entries apply and the commands and profiles load.
- `project files not trusted`: the entries do not apply and no project command or
  profile loads. The global commands and profiles, and the built-in `review`
  profile, still do.

When the project has no such files, `/status` shows no project files part.
`kirsch doctor` has a `trust` line that says the same, and for a changed set it
names the files that changed. When the project's config has hooks, doctor also
lists each one, and a hook that is not trusted is a warning that says `ignored
until kirsch trust` (see [hooks](#hooks)). The start-up notices below are shown in the
transcript, and each one is also written to the debug log.

```text
project files not trusted: run kirsch trust to use <list> from .kirsch
```

The list names what was left out, with the counts that are not zero, for example
`2 allow entries, 3 commands and 1 agent profile`. Run `kirsch trust` in the
workspace, read the files and entries it lists, and answer `y`. The notice comes
back after any change to the project's config, commands or agent profiles, and
after one is added or removed, because trust covers the exact bytes of all of
them. `kirsch trust` says what changed. A trust record from an earlier version of
Kirsch trusts nothing, so the notice also appears once after an upgrade, until you
run `kirsch trust` again. See [Allow entries and project trust](configuration.md#allow-entries-and-project-trust).

Kirsch reads the project's files once, at start, so a project command or profile
you edit while it runs is not loaded with the new content, and `/reload` does not
read it again. Run `kirsch trust` again and restart.

If `--agent NAME` stops the start with the text below, the profile is a project
profile and the project's files are not trusted yet. Run `kirsch trust`, then
start again:

```text
--agent: "NAME" is a project profile that is not trusted; run kirsch trust to use it
```

```text
project policy trust record unreadable, nothing is trusted: <reason>
```

The trust record, `trust.json` in the data root, exists but cannot be read or
parsed, so nothing is trusted. Look at the file. If it is damaged, move it aside
and run `kirsch trust` again. For each workspace, the record holds the path and
hash of every trusted project file.

```text
project policy trust record unavailable, nothing is trusted: <reason>
```

Kirsch could not resolve or check the data root, so nothing is trusted. The
reason is the operating system's message, and it names the part of the path
that failed. Fix that part, or set `[session] storage_dir` in your global config
to a folder you can use.

```text
project policy trust record is inside the workspace, nothing is trusted
```

The data root is the workspace, or lies inside it. A patch could rewrite a
record there, so Kirsch reads no record and writes none. Set `[session]
storage_dir` in your global config to a folder outside the workspace. The
global file is the only place this can be set, because `[session]` is global
only. Then run `kirsch trust` again.

`kirsch trust` refuses in the same case. It lists nothing, asks nothing and
records nothing, though any warning on standard error (a refused entry, an
ignored config, a skipped file) has already been printed, because those come
first. Its error says the trust record would be inside the workspace, with the
same remedy:

```text
kirsch: the trust record would be inside the workspace (<path>), nothing was recorded: set [session] storage_dir in the global config to a folder outside the workspace
```

Other `kirsch trust` lines:

```text
kirsch: trust record unavailable, nothing was recorded: <reason>
nothing to trust: <path> has no project config, commands or agent profiles
nothing to trust: the project config at <path> was ignored (see the warning), and <path> has no commands or agent profiles
nothing trusted
```

`nothing trusted` follows any answer other than `y` or `Y`, and end of input.
`trust record unavailable` means the data root could not be resolved or
checked. Fix the part of the path the reason names.

```text
<path>/.kirsch/config.toml: project config ignored: it is a symlink or not a regular file; none of its settings apply, tightening keys included. Make it a regular file, not a link, to use it
```

The project config is a symlink, or is not a regular file, or its `.kirsch`
folder is a symlink (the text says "its folder is a symlink" then). Kirsch
ignores the whole file, so none of its settings apply. That includes keys that
only tighten policy, such as `allow_session_scoped_grants = false`. If you had
used a symlinked config to tighten policy, your policy is looser than the file
says until you fix this. The notice is shown at start in the transcript and in
the debug log, and `kirsch trust` prints it on standard error with
`nothing to trust` worded as above when nothing else is covered. The fix depends
on the reason. When the config file is the link, replace it with a regular file
holding the settings. When the `.kirsch` folder is the link, the notice ends
differently:

```text
<path>/.kirsch/config.toml: project config ignored: its folder is a symlink; none of its settings apply, tightening keys included. Replace the .kirsch folder link with a real folder to use it
```

Replace the `.kirsch` folder link with a real folder. Making the file a regular
file inside the linked folder changes nothing.

Kirsch refuses an allow entry, and does not use it, when the entry is empty, a
bare `*`, led by a shell or runner, has a wildcard in its first word, holds a
malformed pattern, or could never match. The warning reads, for the entry in
question:

```text
warning: <file>: policy.allow entry "<entry>" refused: <reason>
```

The reason is one of these:

- `entry is empty`
- `a bare "*" would allow every command`
- `a shell or runner cannot be allowlisted`
- `the first word must be a literal command name; a wildcard (*, ?, [ or a backslash) is not allowed there`
- `the word "<word>" is not a valid pattern (syntax error in pattern)`
- `the entry contains a separator, operator, "$(", a backtick or "eval" and could never match`

A `policy.deny` entry is refused for the same reasons, except that a shell or
runner is accepted, and the bare `*` reason reads `would deny every command`.
Its warning starts `policy.deny entry`.

`kirsch trust` prints the refusal on standard error. The debug log and
`kirsch doctor` show it too. A refused `policy.deny` entry is also shown as a
notice in the transcript when Kirsch starts, because a dropped deny entry leaves
its command unblocked. So is a project `policy.deny` that is not a list of
strings (a string, a table, or a list with a non-string element such as
`["git push *", 5]`): the notice says the whole deny list from that file was
ignored. The same mistake in the global file is a load error and Kirsch does not
start. A refused allow entry is not shown at start, because the command then
asks.

If an allow entry with a wildcard used to run a command silently and now asks,
the path check may be the cause: an argument it covers is a path outside the
workspace, a denylisted file, starts with `~`, or has a `..` component (so
`cat sub/../README.md` asks even though it stays inside the workspace). See
[Allow entries](configuration.md#allow-entries-and-project-trust).

If a command still asks after you added an entry, the entry may be refused, or
the command may not match it on its own. A command joined to another with
`&&`, `||`, `;`, `|` or a newline must match on every part. A command holding
`$(`, a backtick or `eval` never matches. A shell at the start of any part
always asks. [Command splitting](usage.md#command-splitting) has the rules.

---

### My project command is skipped

**What you see.** You added a file to `.kirsch/commands` in the project, but
`/name` says `unknown command`, or `/help` does not list it. The transcript shows
a notice that names the file and says why it was skipped.

Project files are read once, at start, and a project command loads only when the
project's files are trusted. If the transcript instead says `project files not
trusted: run kirsch trust to use ...`, run `kirsch trust`, then restart Kirsch.
After you fix a project file, run `kirsch trust` again and restart: `/reload`
re-reads only your global folders, not the project's.

The notices for a linked folder, a folder that is not a directory, a file that is
not a regular file, a bad file name, too many files, a file over 32768 bytes, a
file that is not valid UTF-8 and a folder or file that cannot be read show at
every start, whether or not the project is trusted, and even when it holds no
other covered file. `kirsch doctor` reports them on its `trust` line as a
warning. Trust does not fix these; the table says what does.

Find the notice's words in the table:

| The notice says | Why | What to do |
|---|---|---|
| `has a character outside printable ASCII (U+00E9); project commands must be ASCII` | A project file holds a character that is not plain ASCII, such as `é`, a curly quote, a dash, or a letter from another script | Take the character out of the project file, or move the file to your global commands folder |
| `has a carriage return (U+000D), which Windows (CRLF) line endings put at the end of every line` | The file was saved with Windows line endings | Save it with Unix (LF) line endings. Your editor's line-ending setting does this |
| `is a symlink` | The `.kirsch` or `commands` folder, or a folder on the way to it, is a symlink | Replace the link with the real folder |
| `"<path>" is not a directory` or `skipped: not a directory` | The `.kirsch` or `commands` folder, or a folder on the way to it, is a regular file or some other entry that is not a folder. The first form names the path that is not a folder | Delete or rename that file and make a real folder in its place |
| `not a regular file` | The `.md` file is a symlink, or some other kind of entry | Replace the link with a real copy of the file |
| `larger than 32768 bytes` | The `.md` file is bigger than `MaxFileBytes` (32768 bytes) | Shorten the file |
| `not valid UTF-8` | The `.md` file holds bytes that are not valid UTF-8 text | Save the file as UTF-8 |
| `cannot be read: ...` or `not read: ...` | The folder, a folder on the way to it, or the file could not be opened or listed, so the system's error follows | Fix the permission or the error the notice names |
| `has more than 64 .md files; the rest were not read` | More than `MaxCommandFiles` `.md` files are in the folder, and the rest are not read | Move the files you do not use out of the folder. A command you use often can go in the global folder |
| `the name must be ASCII letters, digits and hyphens` | The file name, before `.md`, has a space, an underscore, a dot, or a non-ASCII letter, or starts with a digit or hyphen, or is longer than `MaxNameLen` characters | Rename the file. A name is letters, digits and hyphens, starting with a letter, at most 32 characters |

A global command file is held to the Unicode rule in [Custom slash commands](usage.md#global-files-and-arguments-use-the-unicode-rule) instead, and its
notice names the character or the carriage return it found.

### My command's tabs turned into spaces

**What you see.** A tab-indented snippet, such as a Makefile recipe, reaches the
model with spaces where you had tabs. The transcript shows spaces too.

This is intended. Kirsch sends each tab as the spaces up to the next four-column
stop, and removes the spaces at the end of each line, so a tab and the spaces it
draws as look the same to the model. A command cannot carry a real tab.

To keep the tabs, put the snippet in a file in the workspace, and ask Kirsch to
read the file with `read_file`. The file's contents reach the model as they are.
See [Tabs become spaces](usage.md#tabs-become-spaces).

---

### My agent profile is skipped

**What you see.** You added a file to `.kirsch/agents`, or to your global agents
folder, but `/agent` does not list it. The transcript shows a notice at start, or
after `/reload` for a global file, that names the file and says why it was skipped.
After you fix a global file, run `/reload`. A project profile is read once, at start,
and loads only when the project's files are trusted: after you fix one, run `kirsch
trust` and restart, because `/reload` does not re-read the project folder. A project
profile that is not trusted shows the notice `project files not trusted: run kirsch
trust ...` instead, and `kirsch doctor` warns on its `trust` line.

Find the notice's words in the table:

| The notice says | Why | What to do |
|---|---|---|
| `a character outside printable ASCII (U+00E9); project agent profiles must be ASCII` | A project file holds a character that is not plain ASCII, such as `é`, a curly quote, a dash, or a letter from another script | Take the character out of the project file, or move the file to your global agents folder |
| `has a carriage return (U+000D), which Windows (CRLF) line endings put at the end of every line` | The file was saved with Windows line endings | Save it with Unix (LF) line endings. Your editor's line-ending setting does this |
| `frontmatter is not closed with ---` | The block that starts with a first line of `---` has no closing `---` line | Add the `---` line that ends the frontmatter |
| `line 2 (key "role"): the role must be main or quick` | A key's value is not one of the values the key takes | Correct the value. The keys and their values are in [What a file looks like](usage.md#agent-profiles) |
| `line 2 (key "tools"): the tools list names "…", which is not a tool` | A name in `tools` is not a tool Kirsch has | Correct the name, or remove the entry. A list with an empty name, or a name written twice, is refused too |
| `agent review is already taken by built-in agent review` | Another file uses a name an earlier source holds. The built-in `review` cannot be replaced | Rename your file |
| `the name "none" stands for no profile and is reserved` | The file is called `none.md` | Rename the file |
| `is a symlink` | The `.kirsch` or `agents` folder, or a folder on the way to it, is a symlink | Replace the link with the real folder |
| `"<path>" is not a directory` or `skipped: not a directory` | The `.kirsch` or `agents` folder, or a folder on the way to it, is a regular file or some other entry that is not a folder. The first form names the path that is not a folder | Delete or rename that file and make a real folder in its place |
| `not a regular file` | The `.md` file is a symlink, or some other kind of entry | Replace the link with a real copy of the file |
| `has more than 64 .md files; the rest were not read` | More than `MaxCommandFiles` `.md` files are in the folder, and the rest are not read | Move the files you do not use out of the folder |
| `larger than 32768 bytes` | The `.md` file is bigger than `MaxFileBytes` (32768 bytes) | Shorten the file |
| `not valid UTF-8` | The `.md` file holds bytes that are not valid UTF-8 text | Save the file as UTF-8 |
| `cannot be read: ...` or `not read: ...` | The folder, a folder on the way to it, or the file could not be opened or listed, so the system's error follows | Fix the permission or the error the notice names |
| `the name must be ASCII letters, digits and hyphens` | The name, before `.md`, breaks the name rule | Rename the file. A name is letters, digits and hyphens, starting with a letter, at most 32 characters |

A global profile is held to the Unicode rule for global commands instead, and its
notice names the character it found. See
[Global files and arguments use the Unicode rule](usage.md#global-files-and-arguments-use-the-unicode-rule).

### `--agent` says unknown agent

**What you see.** `kirsch --agent NAME` stops at once, before the screen opens. It
prints a line such as `kirsch: --agent: unknown agent "NAME"; the agents are: none, review`,
with the names Kirsch knows, and exits with status 1.

**Why.** The name is not one of those listed. The usual reasons are these:

- The name is misspelt. Copy a name from the list.
- The profile's file is in a folder Kirsch does not read. The folders are in
  [Agent profiles](usage.md#agent-profiles).
- The file was skipped. Start Kirsch without `--agent`, and read the notice at start
  that names the skipped file, as in
  [My agent profile is skipped](#my-agent-profile-is-skipped). A stopped start shows
  no notices, so this is the place to look.

### My profile fell back to none after resume or reload

**What you see.** A profile was in use. After `kirsch resume`, or after `/reload`, the
status bar shows no agent. The transcript shows one of these notices:

- `this session last used agent "NAME", which is unavailable (REASON); using none`
- `agent NAME no longer loads; using none`
- `agent NAME can no longer be used (REASON); using none`

**Why.** The reason in the notice says what changed:

| The reason says | Why | What to do |
|---|---|---|
| `no such agent` | The file was removed, renamed, or is now skipped. For a project profile, the project's files may also be no longer trusted, because a covered file changed, so the profile does not load | Put the file back, or run `kirsch trust` and restart if it is a project profile, or choose another profile with `/agent` |
| `it now loads from "global", not from "project"` | A file with the same name now comes from a folder that takes precedence | Rename one of the two files, so the one you want is the one that loads |
| `it uses endpoint "NAME", which has no API key (set … or …)` | The profile's `quick` role puts the main role on an endpoint that needs a key and has none. An endpoint with `auth = "none"` needs no key and never gives this reason | Set the key, then resume again, or choose another profile |

Nothing is written when the notice shows, so the recorded choice still stands. Fix
the cause and resume again, and the profile comes back.

### The model says a tool is not available

**What you see.** The model says a tool is not available, or a tool card shows an error
such as `apply_patch is not available in agent review (read-only)`. The file change or
command did not happen.

**Why.** This is by design. The profile in use does not offer that tool:

- `(read-only)` means the profile's policy is `read-only`, which removes the tools that
  change files or run commands.
- `(not in its tools list)` means the profile's `tools` list leaves that tool out.

The model is told why, so it may explain that it cannot make the change.

**What to do.** Run `/status` and read the `agent` part, or open `/agent`, to see which
profile is in use. Choose `none`, or a profile whose policy and tools list allow what
you need. To change a global profile, edit its file and run `/reload`; an edited profile
in use takes effect from the next turn. A project profile is read once, at start: edit
it, run `kirsch trust`, and restart. See [Agent profiles](usage.md#agent-profiles).

### Every command asks under careful

**What you see.** Under a profile whose policy is `careful`, every command asks for a
card. That includes commands that normally run without one, such as `go test`.

**Why.** This is what `careful` does. It turns off the built-in list, your
`[policy] allow` entries, and approvals for the session. Each command needs its own
yes.

**What to do.** Choose `none` in `/agent`, or a profile whose policy is `default`.
Switching to `none` restores the rules from your configuration. Commands that your
configuration asks about still ask. See
[The approval model](usage.md#the-approval-model) and
[Policy presets](usage.md#policy-presets).

### A patch still asks though I set a patch level

**What you see.** You set `policy.patch_approval` to `edits`, `files` or `all`, and a
patch still shows an approval card. Or `/patches` shows a level, and the status bar
shows none.

**Why.** A level above `ask` approves a patch only when nothing holds it back. Check
these in turn:

- The patch touches a file on the build and CI list, or on your
  `policy.patch_ask_paths`. Those ask at every level.
- The patch is a new file, a delete or a rename, and the level does not cover it
  (`edits` covers only changes to existing files; `files` adds new files).
- The patch changes a file's mode or creates an executable file. That asks at every
  level.
- The patch changes more than `policy.patch_auto_max_lines` lines (the cap is per
  patch, and a delete counts every line of the file), touches a path
  outside `policy.patch_auto_paths`, or names several files and one of them asks.
- Another Kirsch holds the workspace lock, or this one could not take it. Either
  way every patch asks. `/patches` says which.
- An agent profile with the `careful` or `read-only` preset is in use. Run `/status`
  and look for the `agent` part.
- The level came from a project file and you have not run `kirsch trust`. A project
  file may lower the level freely, but a raise is ignored until trusted, with a
  warning that names the key. Warnings about patch keys are shown as notices when
  Kirsch starts, and are also in the debug log.
- You used the old `require_approval_for_patches` key, which means `ask`.

The status bar shows `patches LEVEL` only above `ask`; `/patches` always shows the
session's level and the configured one.

**What to do.** Run `/patches` to see the level and, when it is held at `ask`, the
reason. See [Patches](usage.md#patches) and
[Patch approval levels](configuration.md#patch-approval-levels).

---

## If the report does not explain it

Run `kirsch doctor` and read the `fail` lines first. Fix each one, then run
doctor again. A `warn` line does not stop Kirsch, but it often explains
behaviour that looks wrong.

Config and project-context warnings do not show in the program, except the
project policy notices in
[My project allow entries are ignored](#my-project-allow-entries-are-ignored).
To see the other warnings,
turn on the debug log for one run with `kirsch --debug`, or with
`KIRSCH_DEBUG=1`. The log is written under `$XDG_STATE_HOME/kirsch/debug.log`,
or `~/.local/state/kirsch/debug.log`. See
[Debug log](configuration.md#debug-log).
