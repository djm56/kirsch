# Security Policy

## Supported versions

Only the latest release of Kirsch receives security fixes. If you run an older
release, upgrade to the latest one before you report a problem with it.

## Reporting a vulnerability

Report security problems privately. Do not open a public issue or pull request
for them.

Use GitHub's private vulnerability reporting form:

https://github.com/djm56/kirsch/security/advisories/new

You can reach the form from the Security tab of the repository. Include the
version you ran, your operating system, and the steps that reproduce the
problem.

We aim to reply within 7 days.

## Threat model

Kirsch is a terminal coding assistant. It reads the repository you open, sends
your prompts and tool results to the model provider you configure, and can
change files and run commands in that repository. The things worth protecting
are:

- the files in your workspace, including `.env` files and private keys;
- your API keys and tokens;
- your user account, which any command Kirsch runs would have.

The controls below are the ones Kirsch relies on. Some of them have known
limits, which the next section lists.

- **Changes need your approval.** The file tools apply a patch only after you
  approve it.
- **Commands need a policy decision.** By default, a command runs only if it is
  on the built-in allowlist or in your `[policy] allow` entries, a session grant
  you gave covers it, or you approve it. A project file's allow entries count
  only after you trust that file. A command joined to another with `&&`, `||`,
  `;`, `|` or a newline runs without asking only when each part qualifies on its
  own. The approval prompt shows the full command. Kirsch runs the command
  directly, without a shell.
- **Paths stay inside the workspace.** Kirsch refuses paths outside the
  workspace root, including paths that reach outside through a symlink. It also
  refuses `.env` files, key files such as `*.pem`, SSH private keys (`id_rsa`,
  `id_dsa`, `id_ecdsa` and `id_ed25519`, but not their `.pub` files), and the
  `.git/`, `.kirsch/` and `.ssh/` directories, at any depth. The match uses full Unicode case folding, which is how APFS, the
  macOS filesystem, resolves names. That was probed on APFS on 2026-11-27. Other
  filesystems were not probed.
- **Commands do not receive secret-named variables.** Before a command runs,
  Kirsch removes environment variables whose names end in `_TOKEN`, `_KEY` or
  `_SECRET`, or start with `AWS_`. It removes them even when they are on the
  passthrough list.
- **Credentials stay out of config files.** Kirsch refuses to load a config file
  that holds a credential-shaped key. A project's config file can set the list
  of context files, its allow entries once you trust that file, and the policy
  values that only tighten. Its other settings, including the debug log and the
  providers, are ignored.
- **Remote endpoints are checked.** A base URL that uses plain `http` must point
  at a loopback address. A base URL that carries a user name or password is
  refused. Kirsch does not follow redirects from the provider.
- **Hooks run only commands you configured.** A hook in your global configuration
  runs. A hook in a project file runs only after `kirsch trust` has recorded the
  project's files exactly as they are. A hook can only tighten what Kirsch does,
  with a deny entry, added text in a block that says it overrides nothing, or a
  read-only state; it cannot allow a command or approve a patch. A hook is also a
  program of its own: it runs with your privileges, it receives your diffs and
  command lines, and it still receives environment secrets whose names the filter
  does not match. Two Known limits bullets say so, "Hooks run with your privileges
  and see your diffs and commands" and "The hook environment is filtered by name",
  and `doc/hooks.md` has the rest.

## Known limits

- **A command that runs can write files.** Your approval, or the allowlist, is
  the only check on what a command does. The allowlist is the built-in entries
  plus any allow entries in your configuration. The built-in entries run
  `go build`, `go test`, `git log` and `ls` without asking, each
  exactly as written with nothing after it, and `go test` runs the workspace's
  own test code. A command that runs can write anywhere your account can,
  including the `.kirsch/` directory and the global configuration directory. The
  file tools refuse those paths, but a shell command is not limited that way.
- **Commands run with your privileges.** Kirsch does not sandbox them. The
  allowlist and the approval prompt are the controls.
- **The path denylist does not cover command output.** The file tools refuse
  the denied paths, and so does `git_diff`: it lists the changed files, drops
  every one the denylist refuses and diffs the rest, with or without a path, in
  batches. It excludes any denied file under a kept name (a folder and a file
  that swapped places), checks each batch's selection again before it prints,
  and prints a submodule as its pointer change only, so no git setting can show
  a file inside it. It says how many files it withheld. Git runs with the
  workspace as its repository: inherited `GIT_DIR`, `GIT_WORK_TREE`,
  `GIT_INDEX_FILE` and the other variables that point git elsewhere are removed.
  Two limits remain. The guarantee holds for a repository that does not change
  during the call: the check and the diff are two git runs, so a denied file that
  another process (an editor, your own git command) stages between them can be
  printed. It also does not cover git configuration or attributes that make git
  run a program, such as `core.fsmonitor`, or a clean filter
  (`filter.<driver>.clean` or `.process`, which is run for a file named in a
  `.gitattributes` rule and whose output git shows as the file's content).
  Those drivers are the repository owner's git configuration, which the model
  cannot set without approval; a `.gitattributes` file is a tracked file the model
  could change through `apply_patch`, with patch approval as configured, but it
  needs a driver defined in git config to do harm. A command you approve is not filtered. A
  `git diff`, `git show` or `git log -p` that you approve can print a tracked
  `.env`, `*.key` or `.kirsch/` file, and the output goes to the model. `git diff`
  is not on the built-in allowlist, so it asks.
- **Command approval can be turned off.** Setting
  `policy.require_approval_for_commands` to `false` in your global configuration
  lets every command run without asking, except shells and runners, which always
  ask. Shells and runners form a named set: shells, and programs that run another
  command from their arguments, such as `env`, `xargs`, `timeout` and `ssh`. A
  program is matched by its base name after full Unicode case folding. A renamed
  copy of a shell, and an interpreter such as `python` or `make`, is not caught.
  A project's configuration cannot set this to `false`.
- **Environment filtering works on names.** A variable whose name does not match
  one of the patterns above is passed through when it is on the passthrough list,
  even if its value is a secret. The patterns are matched case-sensitively, so a
  lowercase name such as `my_token` is not removed.
- **Hooks run with your privileges and see your diffs and commands.** A hook is an
  ordinary process of your account, started with no sandbox. `patch_applied` hooks
  receive the whole diff, up to 1 MiB, and the file names. `command_finished` hooks
  receive the command line. Every hook receives your user name, your host name and
  the repository path. The diff, the file names and the command line were written
  by the model, so a hook must treat them as untrusted input and never pass them to
  a shell. A hook can write anywhere your account can and can send what it
  receives anywhere.
- **The hook environment is filtered by name.** A hook gets the whole environment
  minus the key variable of each endpoint, the names ending `_TOKEN`, `_KEY`,
  `_SECRET`, `_APIKEY`, `_PASSWORD` or `_CREDENTIALS`, the names containing
  `_API_KEY`, the names starting `AWS_` and the names starting `KIRSCH_`, compared
  without regard to case. A secret in a variable with any other name, such as a
  database URL with a password in it, still reaches every hook. Read a hook's
  credentials from a file, not from the environment. The filter for commands is a
  separate one, case-sensitive and narrower, as the "Environment filtering works on
  names" bullet says.
- **Trust covers a project hook's text, not the file it runs.** A hook such as
  `["./tools/notify"]` runs a file in the repository. An edit to that file after
  `kirsch trust` is not an edit to the covered set, so trust does not see it.
  `kirsch doctor` warns when a project hook runs a file inside the workspace
  (`trust does not cover that file`). This is the same limit as for a trusted allow
  entry: trust covers the bytes of the files, not what an entry runs.
- **Kirsch's own writes to standard error can block.** In `kirsch run`, Kirsch
  writes its error and progress lines to standard error with no time limit. If the
  reader of standard error stops reading, such as a pipe that nobody drains, a
  write blocks and the run does not end. In a plain run (no `--json`) this includes
  the write of a start error that comes after the flush of the progress lines ran
  out of time. The terminal UI does the same before its screen is drawn, when it
  writes a status line for each `session_start` hook and, if the start fails, the
  warning lines. Keep standard error drained.
- **The debug log can hold your messages, paths, commands and, on a 400, the
  whole conversation.** The debug log is off unless you turn it on with
  `--debug`, with `KIRSCH_DEBUG=1`, or with `telemetry.debug_log` in your global
  configuration. A project's configuration cannot turn it on. When it is on, the
  log writes the text of each message you send, in full. It also writes the
  workspace path at startup, and the paths and key names in a configuration
  warning. It writes the arguments of a command when you approve it for the
  session and the grant is refused, and the saved pattern of a grant that the
  policy refuses to restore. It writes the names of context files it refuses to
  load, and the name of a context file whose read or stat fails. It writes
  the base name of a usage file it moves aside after corruption. It writes
  the error text of a session, session index, usage or lock file that cannot be
  opened, read or written, and that text can name a file path. It writes the
  standard error of every hook run, failed or not, up to 16 KiB each. The log does not
  record each tool call or each slash command. Redaction replaces a value only
  when its attribute name contains one of `api_key`, `apikey`, `token`, `secret`,
  `password` or `env_value`, matched without regard to case, and it checks no
  other text. So a secret you type into a message, or that appears in a path
  or command, is logged.

  On a 400 response from the provider, the debug log records the
  full request body. This is a disclosed limit, and the body is not clipped. It
  is the request sent to the model: the system prompt, your messages, the tool
  definitions, the model's earlier `thinking` blocks, the tool calls in the
  conversation (for example commands and patches), and their results (for
  example file contents and command output). A 400 whose error type is
  `MissingSessionID` is the exception: Kirsch reports it as a configuration
  error and does not log the request body. A response body longer than 256
  bytes is cut to its first 256 bytes, followed by `…(truncated)`. Keep the
  debug log off when you work on material you cannot share.
- **Windows is not supported.** Process-group handling is POSIX-only.
- **Dependencies are pinned, not attested.** The module checksums in `go.sum`
  pin each dependency. Kirsch does not verify where a dependency came from, and
  its releases carry no supply-chain attestation.
