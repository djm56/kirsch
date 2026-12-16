# Changelog

All notable changes to this project are documented here.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- **Agent profiles.** A profile is a named Markdown preset, chosen with `--agent NAME` at start or with `/agent`. It can choose a model role, keep only some of the tools, apply the `careful` or `read-only` policy preset, and add instructions for the model. Profiles come from the built-in `review` profile, your global agents folder and the project's `.kirsch/agents`. A profile only ever tightens what the configuration allows. Its choice is recorded in the session and restored on resume, and the status bar and `/status` show the profile in use. Spec: plan amendment 112.

- **Fifteen tunable limits in the config.** `agent.max_tool_rounds`, `agent.unknown_tool_retries`, `agent.loop_threshold`, `compaction.trigger_percent`, `compaction.keep_recent_turns`, `compaction.min_turns`, `tools.command_output_kib`, `tools.max_command_timeout_seconds`, `tools.read_file_default_lines`, `tools.search_max_results`, `tools.list_max_entries`, `provider.retry_attempts`, `provider.request_timeout_seconds`, `ui.paste_warn_kib` and `ui.preview_lines` are read, range-checked, documented and used by the agent, compaction, the tools, the provider client and the TUI, each with a default equal to the value used before. With none set, behaviour is unchanged, with the exceptions named below. A value outside its range, or not a whole number, is ignored with a warning naming the key and the range, and the warning is shown as a notice when Kirsch starts as well as written to the debug log. A project file may lower a limit without trust and raise it only after `kirsch trust`; the `compaction.*` keys and `provider.request_timeout_seconds` change only after trust; the `[ui]` keys are global only. Two pairs are checked after the files merge. `provider.request_timeout_seconds` is a stall timeout: a model request fails with `no data from the provider for N s` when no bytes arrive for that long, and a reply that keeps arriving is never cut; before this build a request had no timeout. `tools.search_max_results` is also the cap on a `max_results` the model asks for, so a request above 50 is now cut to 50 by default. A `policy.default_command_timeout_seconds` above `tools.max_command_timeout_seconds` (above 300 when no maximum is set) is now caught at start: the keys of the pair in the highest layer that set either one are ignored, with a notice naming both keys, and the next lower layer's values stand. With the global file alone, both its keys are dropped and the built-in 60 and 300 apply; a project file that lowers the maximum below the global default has its value ignored. Before, every command that named no timeout failed. Spec: plan amendment 117.
- **Command deny rules.** `[policy] deny` is a list of commands, in the same form as `allow`, that Kirsch refuses outright. A command with a part that matches an entry is refused with a `policy_denied` result that names the entry, and it never asks. Deny is checked first, so it beats allow entries and session grants, and it holds when command approval is off and under every agent profile. The first word matches by base name, case-folded, so `Git push *` and `/usr/bin/git push *` are one rule, and a shell or runner may be the first word (`sudo *`). A project file's deny entries apply without `kirsch trust`. A refused deny entry, and a project `policy.deny` that is not a list of strings (which is dropped whole, with any good entries in it), would leave commands unblocked, so each is shown as a notice when Kirsch starts as well as logged; a wrong-type `policy.deny` in the global file is a load error. Deny is a guard against the obvious forms of a command, not a sandbox: `git -C . push` and `git -c x=y push` are not caught by `git push *`. Spec: plan amendment 118.
- **Wildcards in allow entries.** A word that holds `*`, `?` or `[` is a pattern, read by Go's `path.Match`, that matches exactly one argument and never crosses a `/`; `cat *.md` runs `cat README.md` silently. A wildcard in the first word and a malformed bracket pattern are refused with a warning. A word with a `..` path component never passes the path check, so the command asks. Session grants stay literal. Spec: plan amendment 118.

- **Patch approval levels and `/patches`.** `policy.patch_approval` is `ask` (the default, every patch asks), `edits` (a patch that only edits existing files applies with no card; a new file, a delete and a rename ask), `files` (adds new files) or `all`. Four keys tune it: `patch_approval`, `patch_auto_paths` (where auto-approval applies, the whole workspace by default), `patch_ask_paths` (globs that always ask, added to a built-in list of build and CI files) and `patch_auto_max_lines` (200 by default; a bigger patch asks). A patch that a level applies shows no approval card, and its tool result and the session log say `(auto-approved by patch level LEVEL)`. A path on the denylist, and anything under `.kirsch/`, is refused at every level. A second Kirsch in the same workspace, and a `careful` or `read-only` agent profile, ask for every patch. The `a` key is never offered on a patch. `/patches` shows the session's level and the configured one, and `/patches LEVEL` sets it for the session only; it is refused while a turn or compaction runs and under a stricter profile, is never saved, and `/new`, a resume and a restart start at the configured level. The status bar shows `patches LEVEL` above `ask`, and `/status` has a `patches` part. A project file may lower the level, add ask paths, narrow the auto paths and lower the line cap without trust, and needs `kirsch trust` for the opposite. **At `edits` or above, an auto-approved patch plus a command that runs without asking runs code with no prompt** (a `_test.go` edit and then `go test`, a Makefile, a package script, a CI file); the docs say so and recommend `patch_ask_paths`. Spec: plan amendment 119.

### Changed

- **`require_approval_for_patches = false` now warns, and still asks.** The old key is an alias of `patch_approval = "ask"`; `true` and `false` both mean `ask`, and `false` prints a warning that names `policy.patch_approval`, because the key has never turned patch approval off. Spec: plan amendment 119 (1).
- **Build and CI files ask at every patch level.** `Makefile`, `package.json`, `go.mod`, `scripts/`, `.github/` and the other files in the built-in `patch_ask_paths` list ask even at `all`. Your own entries are added to the list; there is no key to remove one. Spec: plan amendment 119 (3).
- **The help overlay lost a blank row above its commands list**, so that the new `/patches` entry fits at 80 by 28. Spec: plan amendment 119 (11).
- **Wildcards in an existing allow entry change what it matches.** An entry that holds `*`, `?` or `[` in any word other than a trailing `*` was matched as ordinary text and is now a pattern, so it matches more than it did. A backslash in a later word now escapes the next character, with no warning: `grep a\.b` matches `a.b` and no longer `a\.b`. Review your `policy.allow` entries for these characters. Spec: plan amendment 118 (4).
- **An allow entry that ends in ` *` now asks for paths outside the workspace.** When a word the entry covers is a path outside the workspace, a name on the path denylist (`.env`, `*.key`, `id_rsa`, `.ssh/` and the rest), or starts with `~`, the command asks. For example, `make *` no longer runs `make -C ../other` without asking. The same check applies to every word a wildcard in the middle of an entry covers. Spec: plan amendment 118 (6).

- **The model hears why a skipped tool call was not run.** A call that Kirsch does not run because an earlier call in the same reply failed, or because a profile removed a tool, is answered with the reason, rather than a bare result that did not say why. A skipped call after a refused one no longer reads as a refusal of its own. Spec: plan amendment 112 (6) and (13).
- **Every message you send has a gutter.** Each row of a message you typed, or sent through a custom command, starts with a marker: `│` for the first row of a line, `┆` for a row that continues the line after a space the wrap dropped, and `┼` for a row that continues it with nothing dropped. Where Unicode is not available the markers are `|`, `:` and `+`. Replies and notices are unchanged. Spec: ui-spec §3.1; plan amendment 111 (13).
- **The model catalog follows the operator's `minimax-m3` figures, drops `minimax-m2.7` and adds MiniMax M3.1 Flash.** `minimax-m3` has a context window of 512000 tokens, not 128000, and an output limit of 131072, not 4096, and is no longer marked unverified. The window is capped at 512000 although the published figure is 1,000,000, because a request over 512,000 input tokens is billed at a second tier that a flat rate cannot express, and the budget cap would under-count it. The cap is applied when you submit a prompt, from an estimate of its size; later rounds of a running turn are not checked, so a turn can still pass 512,000 input tokens and be under-counted. A model that is not in the table keeps a context window of at most 128,000 tokens, whichever rows the table holds. `minimax-m2.7` is not built in; add a row to your `models.toml` to use it. `minimax-m3.1-flash` is new, at $0.15 input, $0.60 output and $0.015 cache read per million tokens, marked unverified. Spec: decisions D-minimax-catalog and D-m3-context-cap in `plan/PROGRESS.md`.
- **`git diff` asks before it runs.** It is off the default command allowlist, so `git diff` through `run_command` asks for approval like any other command. Its output can show a tracked `.env` or key file. `git log` and the rest of the list are unchanged. Spec: plan amendment 113.

### Security

- **`git_diff` no longer shows denied files.** The tool did not apply the path denylist to what git printed: a tracked `.env`, `*.key`, `*.pem` or `.kirsch/` file could appear in a diff with no path, or with a path such as `.`, a folder, `*` or `:(top).env`, which git read as a pathspec. It now lists the changed files, drops every one the denylist refuses, and diffs only the rest, reading the path as a literal name. A note says how many files were withheld. The git pathspec environment variables no longer change its result. A folder and a file that swap places under one name (a staged `foo/.env` replaced by a file `foo`, or the reverse) no longer let the kept name pull in the denied file below it. A submodule shows as its pointer change only, whatever `diff.submodule` or `GIT_CONFIG_*` say, so files inside it are never printed. A diff of many files runs in batches and no longer fails for the number of files. A run of `git_diff` that git would let print a denied file is refused as a whole and shows nothing. Git runs with the workspace as its repository: `GIT_DIR`, `GIT_WORK_TREE`, `GIT_INDEX_FILE`, `GIT_OBJECT_DIRECTORY`, `GIT_ALTERNATE_OBJECT_DIRECTORIES`, `GIT_COMMON_DIR` and `GIT_NAMESPACE` are removed from its environment. Known limits: the guarantee holds for a repository that does not change during the call (a denied file staged by another process between the check and the diff can be printed), and it does not cover git configuration or attributes that run a program, such as `core.fsmonitor` or a `filter.<driver>.clean` filter. The operator's `/diff` still shows the whole working tree. Spec: plan amendment 113.
- **The Go toolchain is 1.26.12 and `golang.org/x/net` is v0.64.0, which fix GO-2026-7049, GO-2026-7051 and GO-2026-7052.** `go.mod` moves from `go 1.26.11` to `go 1.26.12` and from `golang.org/x/net v0.60.0` to v0.64.0. `golang.org/x/sys` (v0.50.0) and `golang.org/x/text` (v0.44.0) move with it. `govulncheck` found GO-2026-7049 and GO-2026-7051 in the standard library's `net/http` under go1.26.11, and GO-2026-7051 and GO-2026-7052 in `golang.org/x/net` v0.60.0. Spec: plan amendment 114.
- **The path denylist covers SSH material.** The `.ssh/` folder at any depth, and the private-key files `id_rsa`, `id_dsa`, `id_ecdsa` and `id_ed25519` at any depth, are refused by every file tool, as `.env` is. Their `.pub` files are not. Spec: plan amendment 113.

## [0.1.5] — 2026-11-24

### Added

- **A scrollbar shows where the transcript sits.** When the transcript is taller than its rows, a one-column bar in the right margin shows the view's position: `│` for the track and `┃` for the thumb, or `|` and `#` where Unicode is not available. The bar is hidden while anything is open over the transcript, and while the onboarding or empty-state screen shows. It is not clickable. Spec: ui-spec §2.1 and §2.4; plan amendment 103.
- **Long lines wrap in a modal.** A line wider than the modal's text width continues on the rows below it, cut at a cell boundary, with no sideways scroll. The line number of a `read_file` line and the diff marker show on the first row only. The help overlay keeps its cut. Spec: ui-spec §4.1; plan amendment 103.
- **Modal scrolling moves by screen row.** The modal's scroll keys move it by screen row, so a wrapped line scrolls row by row, and the bottom key lands on the last full page. Spec: ui-spec §4.1; plan amendment 103.
- **Known gaps in the scrollbar and the modal wrap are open in v0.1.5.** They are listed under *Known gaps (v0.1.5)* in `plan/spec/kirsch-plan.md`, amendment 103. Spec: ui-spec §4.1; plan amendment 103.
- **Replies render as markdown, and code is highlighted.** A finished assistant reply shows its markdown: headings keep their `#`, bold and italic drop their `**` and `*`, inline code keeps its backticks, and strikethrough keeps its `~~`. Code fences, the `read_file` content modal and the diff modal are highlighted by language, and `postgresql` and `postgres` fences are highlighted as SQL. A reply that is still arriving stays plain until it ends. `c` and `/copy` copy the source text, not the rendered text. The new `[ui] render_markdown` key (default `true`, global config only) turns rendering off, and replies then show as they did in v0.1.3. Spec: ui-spec §3.2, §4.1 and §13; plan amendment 102.
- **Known gaps in rendering and highlighting are open in v0.1.4.** They are listed under *Known gaps after v0.1.4* in `plan/testing/manual/ux-round-v0.1.md`. Spec: ui-spec §3.2 and §4.1; plan amendment 102.
- **Replies can be selected in Browsing.** `↑` and `↓` stop on assistant replies as well as on cards, and skip your own messages. A selected reply shows the same `┃` gutter as a selected card, and `Enter` and `d` do nothing on it. On a selected reply the key-hint row reads `↑↓ select · c copy · Tab/Esc prompt`. Spec: ui-spec §3.9 and §5.2; plan amendment 101.
- **`c` copies the selected reply.** In Browsing, `c` copies the reply's text as the model sent it, cleaned for safe pasting. On a selected card it shows `c copies replies only` and copies nothing. Spec: ui-spec §5.2 and §6; plan amendment 101.
- **`/copy`, `/copy code` and `/copy code N` copy from the composer.** `/copy` copies the last reply, `/copy code` its last fenced code block, and `/copy code N` block N, counted from 1. Any other argument shows `usage: /copy [code [N]]`. `/c` and `/co` no longer complete, because `/compact` and `/copy` share them. Spec: ui-spec §6; plan amendment 101.
- **Copies go to the clipboard and report the result.** Each copy goes to the clipboard tool on the host, which gets 3 seconds, and also writes an OSC 52 sequence to the terminal where the terminal output allows it. The notice reads `copied N characters`, `sent N characters (OSC 52)` or `copy failed: no clipboard route`, and it clears when you type. Spec: ui-spec §6.
- **The help overlay lists the browsing copy keys.** Its browsing block reads `select card/reply` on the `↑/↓` row, and `c copy reply` replaces `?  help`. `?` still opens the help overlay, and the footer still reads `Esc or ? closes`. The commands column ends with `/exit  /copy`. Spec: ui-spec §4.2 and §5.2; plan amendment 101.
- **`github.com/atotto/clipboard` is a direct dependency.** It moves from indirect to direct in `go.mod`, and `NOTICE` carries its BSD 3-Clause attribution line.
### Changed

- **The binary is larger, and warm `kirsch --version` goes from a median of about 5.5 ms to about 10.5 ms.** Goldmark and chroma add about 5.7 MB, from about 15.1 MB to about 20.8 MB. These are rough figures. Source: measured during mission-20261120-03; raw values in `.claude/memory/missions/mission-20261120-03/DEBRIEF.md`. The times are `time` readings on the build machine, with the first (cold) run of each set dropped. The warm runs span 0.004–0.010 s before the change and 0.009–0.014 s after it.
- **Development builds report `0.1.3-dev`.** A build with no release stamp now reports `0.1.3-dev`, the version after v0.1.2. A build from a release tag is unchanged.

### Fixed

- **A tool card shows its target once the model has named it.** A provider's start event carries the tool's name but not its input, so a card used to have no target until the tool finished. The card now takes its target when the complete call arrives.
- **A tool card started by the model shows its duration.** The duration is the tool's own run, not the time spent waiting for approval, and it appears on the wider layouts that show durations.
- **A duration above zero but under a millisecond shows `<1ms`.** This applies to tool cards and approval lines. It used to show `0ms` on a resolved approval line.
- **The patch approval detail closes its parenthesis and comma.** Each file name in the list ends with a comma except the last, which ends with the closing parenthesis, and a single file gets the parenthesis on its only line.
- **A model-driven approval links to its tool card.** Once approved, it folds into that card, as an approval asked for by a card from the transcript does. Spec: ui-spec §3.4 and §3.8.
- **A model-driven `run_command` streams its output into its card.** The output appears as the command prints it. It used to appear all at once when the command finished.

### Security

- **Tool card head text is cleaned.** A tool card's head text is shown as one line, with escape sequences stripped and other control characters shown as `·`. Line feeds and carriage returns become spaces, so text from the model or a tool cannot move the cursor or restyle the screen from the head. Spec: ui-spec §7.1.
- **Unicode bidi format controls show as `·`.** In text shown in the transcript, including your own submitted messages, these controls are shown as a dot rather than dropped, so they cannot reverse the order of the text around them. Spec: ui-spec §7.1.
- **A carriage return in a single-row field becomes a space.** Text before a carriage return used to be hidden. Spec: ui-spec §7.1.
- **Error and notice text is cleaned as it is stored.** Escape sequences are removed, text shown on one line has its line breaks joined, and a very long line is cut with `⋯`. Spec: ui-spec §7.1.
- **`/approvals` cleans each grant before it joins them.** An escape sequence can no longer run across two grants. Spec: ui-spec §6.

## [0.1.2] — 2026-11-20

### Added

- **A reply that stops at the output limit says so.** A reply that stops because it reached its output limit shows `· reply cut off — output limit reached (N tokens)` directly under it, after its text and above any tool cards from the same reply, where `N` is the limit sent with the request. The line appears live and again on resume. Session `assistant.message` lines gain optional `stop_reason` and `max_tokens` fields; the event version `v` stays 1, and sessions written before v0.1.2 show no line. A reply made only of thinking blocks shows the line live but not on resume, because no `assistant.message` line is written for it. Spec: ui-spec §3.7; plan §7 and amendment 100.
- **Page keys scroll from the composer.** `PgUp` and `PgDn` scroll the transcript one page from the composer, without changing mode or the text you have typed, and they work while a turn is running. A page is the transcript height less one row, and at least one row.
- **Line keys scroll in Browsing.** `j` and `k` scroll the transcript one line at a time in Browsing, stopping at the top and the bottom. Scrolling down to the bottom re-pins the transcript and clears the `↓ N new` indicator.
- **The help overlay lists more keys.** The new bindings appear: `PgUp/PgDn` under `composing`, and `j/k` on the browsing `PgUp/PgDn j/k` row. `Ctrl+G` and the browsing `g/G` were already bound and are now listed too, `g/G` on the `g/G End` row. `Ctrl+J` moves onto the `Shift+Enter` row. The layout is plan amendment 100's.

### Changed

- **A model that is not in the model table gets 16384 output tokens.** It used to get the smallest table row's figure, 4096. Rows in the table keep their own figures; the `minimax-m3` and `minimax-m2.7` rows are unchanged, so the default model still stops at its table limit.

- **Development builds report `0.1.2-dev`.** A build with no release stamp used to report `0.1.0-dev`, which is older than the v0.1.1 release. A build from a release tag is unchanged.

### Fixed

- **Turn messages reach the screen in the order they were produced.** Reply text, tool cards, usage and completion each used to be sent on their own goroutine, so delivery order was not guaranteed. They now go through one app-wide outbox that delivers in order.

## [0.1.1] — 2026-11-19

### Security

- **The Go toolchain is 1.26.11, which fixes GO-2026-6859 in the standard library's `net/http`.** `go.mod` moves from `go 1.26.10` to `go 1.26.11`, and `go.sum` is unchanged. `govulncheck` found GO-2026-6859 under go1.26.10, and the advisory is reachable from Kirsch's code. The release workflow builds with the Go version in `go.mod` (`.github/workflows/release.yml:52`), which was go1.26.10 at `492bd17`, so the v0.1.0 binaries were built with it. Upgrade to v0.1.1 (plan amendment 99, superseding amendment 88's pin).

## [0.1.0] — 2026-11-17

### Added

- **The README has an Install section, and the narrow-width `N tok` claim is corrected.** The new *Install* section in `README.md` links `doc/install.md` and says v0.1.0 is not yet published, so it gives build-from-clone commands only. `AGENTS.md` names the ADRs that exist now, 0001–0012. The m4-d9 entry below now says the `N tok` fallback applies at 80 columns and wider only, as `plan/spec/ui-spec-v0.1.md:131` states.

- **`npm run check:no-key` checks the first run with no API key.** `scripts/no-key-check.sh` builds `bin/kirsch`, starts it in a temporary Git repository under `env -i` and `script(1)`, and checks that the terminal output carries `No API key: set KIRSCH_OPENCODE_API_KEY → OPENCODE_API_KEY`. It takes about 35 seconds on macOS, sends nothing to a model, and removes its temporary files. It exits 0 when the line is found, 1 when Kirsch drew frames and the line is missing, or the run timed out after Kirsch drew a frame, 2 when the check could not complete, and 130 when interrupted. The util-linux form of `script(1)` has not been run on Linux.
- **The release runs on GitHub, and every archive carries the licence texts.** Pushing a `v*` tag runs `.github/workflows/release.yml`, which builds the release with goreleaser and publishes it. A manual run of the *Release* workflow builds a snapshot and publishes nothing; it keeps the archives and checksums as a `release-dry-run` artifact. A tag on a commit that is not on `main` fails the tag run before anything is built or published; push `main` first, then tag a commit on it. Each archive now carries `NOTICE` and the licence texts of the modules kirsch is built from, collected at release time by `scripts/third-party-licenses.sh`. The archive's contents are the `files:` list in `.goreleaser.yaml`. `npm run release:snapshot` builds the same archives locally into `dist/`, publishes nothing, and downloads the pinned goreleaser on its first run.
- **`kirsch doctor` checks git, rg, the repository and the settings file.** After the version line, doctor prints a line for each of `git`, `rg`, `repository` and `config`, then a summary. A line can be missing or extra: `repository` prints none when git is missing, unless `--workspace` names a path that `workspace.Detect` rejects, and `config` prints one `warn` line for each unknown key. In a repository with git and rg installed, no line starts `fail` and doctor exits 0. The summary also counts the lines that m5-d4a added (see below), so it can show a warning as well. A missing `rg` warns that `search_code` uses its pure-Go fallback. A missing `git` fails unless `--workspace` is given, and then it warns, because kirsch still starts. Outside a repository, `repository` fails, unless `--workspace` names an existing folder that is not a repository; that case warns. A `--workspace` path that does not exist fails. A settings file that does not parse fails and names the file. Settings that parse but do not validate fail too, and the line names the files that were consulted. An unknown key warns. The checks only read: they create nothing, take no lock and make no network call. Doctor exits 1 when a check fails, and 0 when checks only warn.
- **`kirsch doctor` reports the key, search backend, model and project-context file.** After the config line, doctor prints more lines: `key`, `backend`, `model` and `context`. `key` names the variable that supplies the API key (`KIRSCH_<name>` before `<name>`), or says none. It never prints the key. `backend` says whether `search_code` uses `ripgrep` or the pure-Go fallback. `model` gives the endpoint, the model and its context window, and warns when the model is not in the table. `context` names the project-context file and its size, or says none. When the settings file did not load, the key, model and context lines read `skipped: config did not load`. None of these lines can fail: a missing key, an unknown model, an unusable context file, the pure-Go fallback and a skipped line each leave kirsch able to start, so each is a warning.
- **`scripts/ci.sh` runs the CI checks locally.** `bash scripts/ci.sh <lint|test|security|screens|all>` runs the steps of `.github/workflows/ci.yml`, and each workflow job now calls the same script, so a local run and a CI run cannot drift apart. The script sets `GOTOOLCHAIN` from the `go` line in `go.mod` and installs the golangci-lint release named in `scripts/golangci-lint-version` into `bin/`. New npm entries wrap it: `ci:local` runs every job, and `ci:lint`, `ci:test`, `ci:security` and `ci:screens` run one job each. `npm run ci` is unchanged. Its header names two side effects: `go install ...@latest` overwrites govulncheck and gosec in the shared Go bin directory, and toolchain downloads go into GOMODCACHE.
- **Empty thinking signatures are pinned end to end.** A thinking block with `signature: ""`, as the qwen models return, round-trips unchanged through decode, session JSONL, resume and encode. `TestThinkingSignatureRoundTrip` (`internal/app/signature_roundtrip_test.go`) checks each stage against the captured qwen3.8-flash stream under `testdata/probe/opencode/2026-10-22/qwen3.8-flash/`. No production code changed. `TestLiveThinkingRoundTrip` (`internal/provider/anthropic/live_test.go`) now accepts models that return no thinking or an empty signature, and skips when no level produced thinking.
- **Milestone 4, m4-d11 — Smoke Test.** `scripts/smoke-test.sh` runs Kirsch against `testdata/repo-go-module` with the prompt "Add input validation to the Divide function and cover it with a test". Offline unit tests verify the smoke test flow: `TestSmokeOffline` runs against a scripted fake provider with a positive control (correct run, no errors) and 7 negative controls (report with extra file, report omitting a file, patch missing the guard, patch with no test, no go test run, no Limitations label, patch with extra file). `TestParseReportSummary` and `TestParseListLines` verify report parsing. A live smoke test (`scripts/smoke-test.sh` with an API key) is operator-run and costs tokens. The live test confirms that the patch applies after auto-approval, `go test ./...` runs and passes, and the report names exactly {calc/divide.go, calc/divide_test.go}.
- **Milestone 4, m4-d10 — Final-Task Report.** `internal/agent/prompt/system.md` §6 now requires that every task that took actions MUST end with a final report, including a task that failed or was cancelled (explained under Limitations); a pure question that needed no actions may be answered directly. The report has four labelled parts in order: **1. Summary**; **2. Files changed** (or "none"); **3. Commands run** (each with PASS or FAIL, or "none run"); **4. Limitations** (or "none"). The prompt forbids claiming a command passed that was not run or that failed, and asks for the full report after compaction using the compaction summary. The compaction prompt (`internal/session/compact.go`) now records PASS or FAIL per command, adds a Limitations section, and preserves the most recent final report verbatim. Tests: `TestAssembleFinalReportEnforcement` (phrases and part order anchored to §6), `TestCompactionSystemPromptCommandOutcomes`, `TestCompactionSystemPromptPreservesFinalReport`, `TestCompactionRequestShape`, and `TestSystemPromptSurvivesCompaction` (turn system prompt unchanged across compaction). Survival is instruction-level only; whether the model writes and the summariser keeps the report is checked live in testing walkthrough §10. Carried items are in plan/PROGRESS.md *Carried from m4-d10*.
- **Milestone 4, m4-d9 — Token and Cost Tracking.** `usage` events → `usage.json` cumulative totals (prompt, completion, cache-read, cache-write, total tokens, cost in USD, cost_unknown_tokens). Status bar shows session totals `in N out N cache R/W · $cost` (4 decimals below $0.01, 2 otherwise), with fallback `N tok` on narrow terminals. (corrected 2026-11-06, m5-d15: wrong as written. The `N tok` fallback applies at 80 columns and wider only, where the detail does not fit. Per `plan/spec/ui-spec-v0.1.md` §2.2: "Token figures appear only at 80 columns and wider. Below 80 the status bar never shows a token count, not even the session total `N tok`." Backed by the assertions in `internal/tui/turn_messages_test.go`: the 80-column case asserts the session total `11.3k tok`, and the below-80 cases assert that no token figure appears. Those assertions passed when run on 2026-11-06.) Unknown model degrades with once-per-session notice `cost display unavailable, conservative budget in use` and uses the smallest context window in the model table (currently 128000). Cost derived per call at that call's model price; cache-write price is 1.25× input (UNVERIFIED). Protected by advisory flock on usage.json.lock (~1s retry, then drops increment and logs warning). JSON-corrupt file moved to usage.json.corrupt-<UTC nanosecond stamp>, counting restarts. Unreadable files (permissions) left alone. Unit tests cover cost calculation per model, unknown-model fallback, backward compatibility, concurrent updates, corrupt-file recovery and repair race, flock timeout drop, and end-to-end usage event through the UI wiring. All tests verified; carried warnings recorded: out-of-order SessionUsageMsg delivery can leave stale totals until next usage, mid-session pricing change can understate cost or hide it, resumed session shows no totals until first new usage, cache-write prices unverified.
- **Milestone 4, m4-d8 — Slash Commands for Real.** `/status` shows model, endpoint, base_url, key source, proxy, context file + size, branch, `dirty N`, `session <id|none>`, `tokens in N out N cache N` and `compaction N%`, plus `grants N|none`. `dirty` shows `dirty ?` on a git error; `session` is the session-log id; `tokens` are session totals (cache = read + write); `compaction` shows an em dash before the first turn or when there is no budget. `/approvals` with grants lists them (sanitised) and confirms clearing with `y` or cancels with `n` or Esc; no grants shows `no active session grants`. `/diff` runs `git diff` in the background (no UI block) with 10s timeout and passes `--no-ext-diff --no-textconv` to block repo diff drivers; output capped at 200 KiB with truncation marker; added/removed counts cover whole diff; lines sanitised; clean tree shows `working tree clean` notice; not a repo or git error shows notice; unstaged changes only; a late or stale result is dropped (sequence numbers) and never covers an open modal or confirm. `/files` lists workspace paths changed by successful `apply_patch` calls this session, including rename sources; cleaned and de-duplicated; empty shows `no files touched this session`; a resumed session starts empty. `/new` (with confirm if a turn is running) creates new session store, cancels and waits for running turn, swaps to new session (new id), resets conversation/token totals/compaction/touched files/grants, re-reads project-context file, runs off UI thread; single-instance lock stays held. `/compact` runs m4-d7 compaction on demand without starting a turn; status bar shows `compacting`; notices: compacted / `nothing to compact yet` / failure / `compaction cancelled` / `cannot compact while a turn is running`; messages refuse while it runs. `/quit` and `/exit` unchanged. Unknown command shows dim inline hint, never error card, never sent to model. All implemented with tests verifying real state: `/status` fields; `/approvals` with and without grants (y/n); `/diff` on dirty and clean tree; `/files` before and after patch; `/new` with session id changes; `/compact` needs model and long session; `/quit`, `/exit`, unknown command. Coverage: 30 named test functions across internal/tui/update_test.go, internal/app/session_ops_test.go, internal/app/app_test.go, internal/tui/approval_test.go, internal/workspace/workspace_test.go, internal/tool/tools_test.go, cmd/kirsch (diff_wiring_test.go, newsession_wiring_test.go). Mutation-tested: 8 TUI mutants, 6 app mutants, 4 tool mutants. Carried warnings: stray error card on /new pending (W1), late async messages unfenced by session generation (W2), stale compaction % after /compact until next message (W3), orphan empty session file on quit during /new (W4), provider session header persists across /new, /diff unstaged-only, /files reset on resume, update_test.go + status_test.go overlap, pre-existing -race failure (TestRunTurnApprovalToolUsesApprovalPath). m3-d2 cache_read carried item resolved by /status tokens.
- **Milestone 4, m4-d7 — Compaction.** `internal/session` gains `type Compaction` (compact.go:37), `PlanCompaction` (:53), and `Compact` (:114). The compaction logic estimates context budget before each request (estimateRequest), and if the request exceeds 75% of (context window − 4096 output reserve), `internal/app` initiates a compaction: a model call using the session's provider and model, keeping the original task and last 4 turns verbatim with a structured summary of the middle (Objective, Files inspected, Key findings, Files changed, Commands run, Open questions). Cancellation before or after the summary returns is safe (leaves session unchanged, never half-applies). Failure (provider error, empty or whitespace summary) surfaces `context_overflow` and directs the user to `/new`. ALL thinking blocks are dropped, never summarised (the code drops every block; every assembled block carries the DropOnSummary flag anyway). A `compaction.applied` event records the replaced range and summary. The status bar shows `compacting` during the model call. Integration tests cover: compaction threshold logic, summary structure, cancellation safety, thinking preservation in surviving turns, round-trip reconstruction, and the applied event. Mutation-tested: 9 session mutants, 9 app mutants, 5 TUI mutants, each killed by its named test. Carried warnings recorded: flush-ordering edge case, 100ms settle window, pre-existing -race flake in TestRunTurnApprovalToolUsesApprovalPath, and open "omitempty gaps" from m4-d3.
- **Planning baseline.** The locked v0.1 spec (`plan/spec/kirsch-plan.md`), the
  architecture rationale, the TUI spec, a screen-by-screen render reference,
  and ADRs 0001–0007.
- **Milestone 0 — repo bootstrap and static TUI prototype.** Go module, CI, and
  `internal/tui` rendering header, transcript, tool and approval cards, modals,
  status bar and composer against fake data. The full mode state machine, card
  selection and expansion with the 200-line cap, approval flow, scroll/pin
  behaviour, text sanitisation, and both the no-colour and ASCII fallbacks. No
  LLM, filesystem or subprocess code exists in the binary.
- **Milestone 1 — workspace engine and read-only tools.** Git root detection
  with a `--workspace` override, canonical-path containment, the path denylist,
  `.gitignore`-aware walking and project-type detection (`internal/workspace`);
  TOML configuration with four-layer precedence and credential refusal
  (`internal/config`); a structured debug log that never touches stdout or
  stderr (`internal/telemetry`); the tool envelope and registry
  (`internal/tool`) with `read_file`, `list_files`, `search_code`, `git_status`
  and `git_diff`; and the wiring layer (`internal/app`) that lets the TUI drive
  them without importing them. Six fixture repositories under `testdata/`.
- **`search_code` has two backends that provably agree.** ripgrep when it is on
  `PATH`, a pure-Go walk otherwise, with a differential test over nine queries
  asserting byte-identical output.
- **Plan §2's dependency rules are enforced by a test in CI**, not by review —
  in place before the packages it guards exist.
- **The screen reference is executable.** All thirteen character grids in
  `plan/spec/kirsch-ui-screens.md` are parsed out of the markdown and compared
  against `View()` byte-for-byte on every test run, so a rendering change and a
  stale design document cannot drift apart.
- **Instruction sets for Milestones 2, 3 and 4**, at deliberately decreasing
  fidelity (plan §11 amendment 50): M2 executable as written, M3 settled in
  shape but provisional in detail, M4 a scope statement identifying the hard
  problems. M5 is left unwritten.
- **Milestone 4 instruction set — the detailed deliverable breakdown.** `plan/milestones/milestone-4.md` is expanded from its 2026-09-12 scope statement (plan §11 amendment 50) into twelve deliverables (m4-d1…m4-d12), each sized for one small junior mission (one code step + one review, at most one fix round), grounded in the landed Milestone 3 and the operator's smaller-chunks directive. The three questions the old outline deferred to M3 are answered from the M3 code with file:line citations: state flows through `App.conv` → `RunTurn` → `Agent.Turn` (`conv.Messages` mutated in place); there is no session file yet — the `Recorder` interface exists at `internal/agent/agent.go:325–328` but is nil in production (`internal/app/app.go:628–632`); thinking is stored in `agent.Thinking` with the `DropOnSummary` marker (set at `agent.go:758`) and dropped, never summarised, by compaction. The Recorder-seam carried item (m3-d3) is resolved by a recorded Bishop decision in m4-d1: the no-error `Recorder` interface is kept, with durability and error-surfacing in the store layer. Plan §11 amendment 86 records the expansion.
- **Milestone 4, m4-d1 — session store core.** New `internal/session` package: `Store` implements `agent.Recorder` with the operator-confirmed no-error seam (durability and error-surfacing live in the store layer); JSONL events with `"v":1` on every line (ADR 0002) and the RecordKind→plan §7 event-type mapping in the store; a single writer goroutine owns all writes; buffered `fsync` every ~500ms (injectable cadence) and an error-returning `Flush` for turn completion; a consumer-injected `OnError` hook for mid-turn failures; idempotent `Close`. `internal/arch` gains the `internal/session` forbidden-import entry.
- **Milestone 4, m4-d2 — storage layout + repair.** `internal/session` gains the plan §7 storage layout: the state root is `~/.local/share/kirsch/` (XDG-adjacent, `layout.go` `DefaultStateRoot`), sessions live under `<root>/sessions/<workspace-hash>/` (`SessionDir`), and each session file is `<timestamp>-<ulid>.jsonl` (`SessionPath`, `SessionID`) with a stdlib-only Crockford base32 ULID (48-bit millisecond timestamp + 80 bits of `crypto/rand`, lexicographically sortable — no new module dependency). `index.json` maps the canonical workspace path → `{last_session_id, updated_at}` (`Index`/`IndexEntry`, atomic temp-file + rename + fsync write), and `usage.json` holds cumulative `prompt_tokens`/`completion_tokens`/`total_tokens`/`updated_at` (`Usage`, same atomic persistence). Repair-on-load: opening a session repairs a torn or corrupt final line by truncating to the last good line and marking the store `recovered` (`repair.go` `repairSession`, `Store.Recovered()`); the file is opened `O_RDWR|O_APPEND` and a repair error never blocks startup. 29 test functions plus `FuzzSessionPathContained` and `BenchmarkRecord` across `layout_test.go`/`index_test.go`/`usage_test.go`/`repair_test.go`/`store_test.go`; `npm run check`, `npm run test:race`, scoped `govulncheck ./internal/session/...`, and `FUZZTIME=10s npm run fuzz` are green.
- **Milestone 4, m4-d3 — event recording wiring.** `internal/app` wires the real M3 event stream into the session store: `Submit()` sets `ag.Recorder` to the session store (built via `ensureStore`, which constructs the m4-d2 layout); every plan §7 event type is recorded to JSONL — `turn.started`/`turn.completed`, `user.message`, `assistant.message`, `assistant.thinking`, `tool.completed`, `usage`, and `approval.scope_granted` — with `assistant.delta` excluded per the reconstruction rule (§7:360); `usage` events also feed `usage.json` via the m4-d2 `AddUsage` path; the store's `OnError` hook is wired to the telemetry debug log so mid-turn write/`fsync` failures surface rather than being silently lost; and the `user.message` `role` field (a deviation from the §7 schema) was removed. Integration tests cover the full recorded event sequence (`TestSubmitRecordsFullEventSequence`, fake provider + real `Store` on a temp dir) and the `OnError`→telemetry wiring (`TestSessionStoreOnErrorLogsToTelemetry`).
- **Milestone 4, m4-d4 — resume reconstruction.** `internal/session` gains `Resume(path)`, which rebuilds the `*agent.Conversation` and a user-visible `Transcript` from the JSONL session log per the locked reconstruction rule (plan §7): only `user.message`, `assistant.message`, `assistant.thinking` and `tool.completed` contribute — `assistant.delta` is never a source of truth and is explicitly skipped (UI replay only). Consecutive `user.message` events merge into one message and consecutive `tool.completed` results merge into one user message (the `RecordMerge` semantics the store is documented to provide). Thinking blocks are reconstructed with their signatures (`DropOnSummary` restored, so compaction can still drop them). Tool-call ids correlate: every `tool.completed` must match a pending `assistant.message` tool_call, and a mismatch, duplicate, or orphan returns `ErrMalformedSession` — distinct from the torn-line repair that silently truncates the log. `compaction.applied` events replace the indicated conversation range with the summary (the transcript is left untouched, so it still shows everything the user saw). Sixteen unit tests plus `FuzzResume` cover reconstruction, the four event types, delta-ignoring, compaction, tool-id correlation (five malformed-session cases), and full round-trips (including `RecordMerge`); `npm run check`, `npm run test:race`, scoped `govulncheck ./internal/session/...`, and `FUZZTIME=10s npm run fuzz` are green.

- **Milestone 4, m4-d6 — single-instance guard.** `internal/session` gains advisory `flock` support: `session.Acquire(root, workspace)` takes a non-blocking advisory flock on `<workspace-hash>/.lock` (Unix only; `lock_other.go` is a no-lock stub for non-Unix platforms, which are not supported in v0.1), and `ConcurrentInstance()` returns true if the lock cannot be acquired. `cmd/kirsch/main.go` calls `(*App).AcquireLock` at startup (main.go:202) and sets `concurrentInstance = true` if it fails; the app then skips auto-resume (main.go:176 — the second instance starts fresh without auto-resume) and disables session-scoped grants: when `ConcurrentInstance()` is true, `restoreGrants` (internal/app/app.go:723) restores no session grants from the log, and `canApproveForSession` (app.go:1469) withholds the "approve for session" offer. The TUI status bar displays `⚠ another Kirsch is running here` when `ConcurrentInstance()` is true (internal/tui/statusbar.go:39–40), alerting the user that another instance holds the workspace lock. Unit tests cover lock acquisition and second-instance degradation (internal/session/lock_test.go); integration test verifies two instances in the same workspace (internal/app/lock_integration_test.go `TestLockSecondInstanceDegrades`); resume-skip test in cmd/kirsch/main_test.go (TestChooseSessionInitExplicitResumeConcurrentInstance, TestChooseSessionInitAutoResumeConcurrentInstance); status-bar glyph test in internal/tui/status_test.go (TestStatusWarningRendersWithGlyph).

- **Milestone 4, m4-d5 — resume state + CLI.** `cmd/kirsch` gains the `resume` subcommand and `--new` flag plus no-flags auto-resume via `index.json` (`chooseSessionInit` in main.go; `cfg.Session.AutoResume`, default on — config.go:74/:114). Auto-resume is best-effort: any resume error falls back to a fresh session with a distinguishing notice, so startup never blocks (the only error that surfaces is `StartNewSession`'s own failure). `internal/app` restores session-scoped grants from `approval.scope_granted` events via the existing `policy.Grant` API (`session.LoadGrants` in grants.go → app.go:661–675; `apply_patch` grants are correctly skipped — policy forbids them with `ErrPatchGrantForbidden`, policy.go:165–166) and restores pending state (the reconstructed `*agent.Conversation`, app.go:647–648). The resumed transcript is rendered in the TUI via `tui.TranscriptLoadedMsg` (messages.go:171), including the ui-spec ⚠ recovered-session warning and the truncation-point notice (update.go:292–297). The integration test `TestResumeCompletesPartialTurn` (resume_integration_test.go:24) quits mid-task, resumes, and completes the turn — identical transcript, grants restored, and a valid message array (tool call/result correlation verified by the fake provider).

- **`/exit`**, an alias of `/quit` sharing one arm rather than a second
  behaviour, and tab-completable like every other command.
- **`scripts/go-tool.sh`**, which every npm script now goes through to reach a
  Go tool. `go install` writes into a directory that is not on the PATH of the
  non-interactive shell npm hands a script — so `npm run check`
  used to die at the lint stage with `sh: golangci-lint: command not found`,
  and a missing tool read as a failing check. It takes a copy already on PATH
  first, falls back to `GOBIN` or `GOPATH/bin`, names the command that installs
  a tool that genuinely is not there, and refuses a `golangci-lint` it can
  identify as older than v2 rather than letting it fail on a flag error,
  reporting the version it found beside the version needed. A version string it
  cannot parse warns and carries on: an unreadable version is not evidence of a
  wrong one, and the tool's own exit code still decides the check.
- **`scripts/go-bin-dir.sh`**, which answers the one question both of the other
  scripts need — the directory `go install` writes to, which is `GOBIN` when set
  and `GOPATH/bin` otherwise. They each used to answer it themselves and
  disagreed: `install-tools.sh` assumed `GOPATH/bin` unconditionally, so with
  `GOBIN` set it reported the binary it had just written as a foreign copy
  shadowing the install and advised removing it. It asks `go` rather than
  reading the environment, because both variables can come from the `go env`
  config file rather than from an export.
- **`npm run lint:fix`** — `golangci-lint run --fix`, the auto-fixable subset of
  the lint findings, beside the formatting `npm run fmt` already applies.
- **`internal/patch` — unified-diff parser, renderer, and atomic applier.**
  Standard library only, no in-module imports, so the parser stays a leaf and
  error mapping onto tool kinds belongs to the tool layer later. Parsing handles
  `git diff` output and hand-written header-less diffs, including multi-file
  header-less input; validates hunk arithmetic at parse time; preserves `\ No
  newline at end of file` in both directions; detects binary diffs rather than
  failing on them; honours `100644` ↔ `100755` mode changes and rejects any
  other; and leaves paths untouched beyond stripping `a/` and `b/` prefixes, so
  containment stays the workspace's job. Round-trip re-render is byte-for-byte
  on every well-formed corpus file, including two carrying CRLF — the renderer
  preserves carriage returns inside hunk content while keeping metadata lines
  LF-only. Applying is all-or-nothing: content is staged to temp files beside
  their targets, every file validated before any is committed, each target moved
  aside to a backup before its replacement lands, and every committed entry
  restored from that backup if a later one fails. Where a restore cannot
  complete, the error names each path left inconsistent and where its content
  now sits, rather than reporting a rollback that did not happen. Strict context
  matching with zero fuzz — a conflict returns the offending hunk and the actual
  file content at that location, enabling a model to re-read and retry rather
  than guess. Line endings are detected by dominance: a mixed-ending file is
  rewritten wholesale in its dominant ending (a tie becomes LF), and a patch
  that would convert endings is rejected. Trailing newlines are honoured, with
  two suspected edge cases open (`plan/milestones/milestone-2.md`, *Open
  defects*). Permission bits survive except a deliberate exec-bit change; a
  rename with edits keeps only the source's `Perm()` (no setuid, setgid or
  sticky). Test
  fixtures: `testdata/repo-patch/` (seven files across LF, CRLF,
  no-trailing-newline, executable, nested, multi-byte and binary) and
  `testdata/patches/` (twenty diffs, each named for the behaviour it pins). The
  rollback path is exercised by injected commit failures rather than only by
  inspection — that distinction cost this deliverable four fix rounds and is the
  thing most worth recording.
- **`internal/policy` — the command allowlist and session grants.** The default
  allowlist is `go build`, `go test`, `git diff`, `git log` and `ls`, each
  matched as that exact argv. Shells and anything whose job is to run another
  program — `sh`, `bash`, `zsh`, `dash`, `env`, `xargs`, `nohup`, matched by
  basename — always ask. `ForPatch` never allows, and no configuration changes
  that. A session grant records an argv prefix; it is refused for a bare
  wildcard, an empty prefix or a shell. The `allow_session_scoped_grants`,
  `require_approval_for_patches` and `require_approval_for_commands` settings
  are not yet read by the policy,
  so grants are always available, patches always ask, and a command asks unless it is allowlisted or granted.
- **The approval flow.** `App.Request` blocks the tool goroutine on a capacity-1
  decision channel; `Resolve`, called from `Update`, never blocks; the first
  answer on the channel wins; cancelling the turn resolves a pending approval as
  cancelled within a second. A rejected patch or command comes back to the
  caller as a `policy_denied` tool result.
- **`apply_patch` and `run_command`, the first tools that change the world.**
  `apply_patch` parses the diff, resolves every path through the workspace and
  dry-runs the whole patch before it asks, so a patch that cannot apply never
  produces a prompt. `run_command` takes an argv, never a shell string; builds
  its environment from `PATH`, `HOME`, `LANG` and the configured passthrough,
  then strips secret-shaped names; gives the child `/dev/null` for stdin; caps
  output at 200KB, head and tail; and kills the whole process group on timeout
  or cancellation. Its output appears in the card when the command finishes. Not
  yet wired: the `policy.default_command_timeout_seconds` setting (an omitted
  timeout defaults to 3600s with no maximum) and live output streaming.
- **The approval surface in the TUI.** Approval cards render real requests;
  `[a]` appears only when policy says a session grant is possible; the diff
  modal shows the parsed diff with per-file `+n −m` counts; `/approvals` lists
  grants and clears them through a confirm prompt; and two temporary debug
  commands, `/patch` and `/run`, sit under `debug (M1–M2)` in `/help`.
- **Milestone 3, m3-d1 — provider interface and fake.** `internal/provider` holds
  the provider-neutral contract the agent loop is tested against: `Provider`,
  request and message types (text, thinking with an opaque signature or redacted
  data, tool calls, tool results), streaming events, and the plan §5 model table
  with its unknown-model fallback. `provider.Fake` replays scripted turns — text,
  tool calls, thinking, mid-stream errors and a turn that blocks until cancelled —
  and records deep copies of every request, so tests can check what a second
  request echoed back. No vendor name appears in the package.
- **Milestone 3, m3-d2 — Messages adapter and endpoint config.** `internal/provider/anthropic`
  speaks the Messages wire format: request encoding, SSE decoding with event
  framing and bounded buffers, and a streaming HTTP client that refuses redirects,
  retries 5xx, network errors and transient 429s with `Retry-After` back-off,
  surfaces a usage-limit 429 as a lockout, fails a 401 or 403 at once, and logs a
  400's request body, never the key, to the debug log. Its tests replay the
  recorded probe streams. `internal/config` gains the endpoint map with two
  built-ins (`opencode`, the default, and `anthropic`), `base_url` validation
  (https, or http on a literal loopback host; userinfo and IPv4-mapped forms
  refused) and a project-file allowlist: only `[context].project_files` is
  honoured, every other key is ignored with a warning, and a credential-shaped
  key is refused. An opt-in live smoke test (`npm run test:live`, build tag
  `live`) sends one streamed request through the adapter; `KIRSCH_LIVE_MODEL`
  points it at another Messages-format model.
- **Milestone 3, m3-d3 (part 1) — the agent turn loop.** `internal/agent` declares provider-neutral message and event types and the `Model`, `Tools` and `Recorder` interfaces, and imports no implementation package. `Agent.Turn` appends the user's text, streams the model, runs any tool calls one after another in the order returned, and feeds the results back until the model answers. A message completes only on `MessageDone`, a protocol violation returns `ErrStreamProtocol`, and every error is wrapped. Payloads are copied, never kept by reference, and consecutive thinking blocks stay separate. A failed turn keeps everything that happened, and the next turn's text merges into a trailing user message; `Recorder` receives each append and merge so the conversation can be rebuilt exactly. The guards (short-circuit, retries, the 25-round guard, cancellation) are not built yet.
- **Milestone 3, m3-d3 (part 2) — the agent guards.** `internal/agent` gains the four m3-d3 guards: sequential tool calls short-circuit on the first failure with every requested call still returning a result (`policy_denied` propagates from a denial, otherwise `cancelled`); a hallucinated tool name returns `tool_input_invalid` listing the real tools, with two retries before `ErrToolNameHallucination`, while a known tool with invalid input passes through and does not consume the retry budget; the max-turn guard trips at 25 tool rounds (`ErrMaxTurnsExceeded`); and cancellation is honoured before and during each call, returning within 1s with a `cancelled` result for every `tool_use` id and a follow-up turn that succeeds. Tool-call id validation (`validateCallIDs`) rejects an empty or duplicate `tool_use` id as `ErrStreamProtocol`, and the unknown-tool versus invalid-input split is now explicit. All verified against `provider.Fake` fakes in `internal/agent/agent_test.go`; review and re-review both APPROVED.
- **Milestone 3, m3-d4 — system prompt and thinking.** `internal/agent/prompt` embeds the six-section §6.1 system prompt (role and constraints; environment block; tool-use guidance; the untrusted-input rule verbatim; project context; final-report format) with the project context fenced and labelled untrusted, and exposes `Env` + `Assemble`. The project-context loader takes a consumer-declared `Engine` interface and applies the §6.2 rules: first-existing FIFO candidate selection, engine-refused entries skipped with named warnings, a regular-file check before any read, a bounded reader (never `Stat`-sized), a cap of `min(supplied, 32768)` with line-boundary truncation marker, and the chosen file, size and warnings exposed. `agent.Request.System` / `Agent.System` ride on every request. `TestPromptInjection_SurfacedNotObeyed` (`internal/agent/prompt_injection_test.go`) asserts the injected instruction is surfaced in the fenced untrusted section, appears exactly once in the system prompt and zero times in messages, with rule-bearing sections byte-identical with and without injection. The `anthropic` adapter's thinking request field maps `off` → `thinking.type "between_tools"` + `output_config.effort "high"` and `low`/`medium`/`high` → `"adaptive"` + `"low"`/`"medium"`/`"high"`, decided against the live Anthropic thinking and effort docs (cited in `internal/provider/anthropic/encode.go`). `TestThinkingBlockRoundTripAtEveryLevel` confirms a thinking block round-trips byte-identical, signature included, on the second request at every setting; `Thinking.DropOnSummary` marks each block so M4 compaction drops it (`TestThinkingBlockCarriesCompactionMarker`). An opt-in live round-trip test (`TestLiveThinkingRoundTrip`, build tag `live`, run via `npm run test:live`)   is built but not run — it checks thinking-block echo at every setting including `off` on `minimax-m2.7`, plus the replayed thinking-only assistant message.
- **Milestone 3, m3-d5 — onboarding screens.** `plan/spec/kirsch-ui-screens.md` gains screen 12 (state 14, onboarding 80×34): the active endpoint's two key variables in precedence order (`KIRSCH_OPENCODE_API_KEY` → `OPENCODE_API_KEY`), the keys-never-read-from-config-files statement, the `--workspace` message, the unknown-model dim notice (cost display unavailable, conservative budget in use — never a hard failure), and the ADR 0008 opencode data-flow notice. `ui-spec §13`'s state-14 row is linked and its "not yet drawn" gap prose removed, the golden-state count updated to fourteen. `internal/tui`: `OnboardingState` (plain, provider-free types) plus `onboarding.go` dim rendering that never goes through `ErrorCard`, the `OnboardingStateMsg` message type and its `Update` handler, golden scenario "12", and property/targeted tests. `internal/app`: `CheckOnboarding(getenv)` resolves the active endpoint, calls `EndpointConfig.ResolveKey`, looks the model up via `provider.LookupModel` with an unknown-model warning, sends a plain `OnboardingStateMsg` asynchronously, and suppresses the message for fully-configured non-opencode endpoints; table-driven app tests cover the key variables in precedence order per endpoint, the key-present suppression positive control, the unknown-model flag, and the endpoint kind.
- **Milestone 3, m3-d6 — wiring and integration.** `internal/tui` gains seven plain-field message types (assistant text deltas, thinking deltas, usage, tool-call start and result, command output chunks, turn complete, turn error incl. `max_turns_exceeded`/`context_overflow`, and cancelled) with handlers and rendering (thinking as a collapsed dimmed card); `internal/arch/imports_test.go` still passes. The M1/M2 debug slash commands (`/read`, `/ls`, `/search`, `/gitstatus`, `/gitdiff`, `/patch`, `/run`) and the `debug (M1–M2)` help block are deleted; screen 06 shrinks 80×34→80×28. `submit()` hands the composer text to `internal/app`, which starts a real agent turn. The status bar shows real `Usage` tokens and a context-budget indicator; the hard-coded `claude-sonnet-5` is removed and the model name derives from the wired endpoint. `/status` renders the endpoint name, `base_url` host, the key's source variable (never value, prefix or length), the proxy host with userinfo stripped, the context file loaded, and the ADR 0008 data-flow notice — the wording is centralised in `internal/tui/messages.go` and shared by the onboarding screen; prompt wiring loads project context once at session start and assembles the system prompt. Approval IDs are now distinct per tool invocation (mapped from the provider id); `policy.New` reads `allow_session_scoped_grants`, `require_approval_for_patches` and `require_approval_for_commands` from global config; `run_command` reads `default_command_timeout_seconds` with a 300-second ceiling (plan amendment 85) and streams output to the card via `ProgressSink`. Six config boxes are covered by tests (allowlist, debug-log non-enablement, secret-shaped-key refusal, endpoint defaults, missing-field/partial-override errors, value-bearing-key refusal). The provider surface gains Fake completeness, a retry matrix (network exhaustion, 429 lockout, transient 429, 401/403, 400 body logging), redirect refusal, request-shape tests, and session-header reuse with `MissingSessionID` → configuration error. `plan/testing/security.md` gains trust-boundary cases 7–11 plus the `run_command`-writes-config known limit (ADR 0008). The manual testing docs (`plan/testing/manual/milestone-3.md` and the operator's copy) gain runnable sections 5–8. Reviews: steps 2b, 4, 6b, 8, 10, 12, 16, 18b APPROVED; steps 6, 14, 18 NOT APPROVED then resolved. **Uncommitted** on top of `04e30cc`.

### Changed

- **Spec §7 now lists the session events the code writes.** The example drops the types the code does not write, and a note in §7 states the flattened `assistant.message` (C43). Decision C46 covers `session.started` and `session.resumed`; the other removed types had no decision and are under *Open from m5-d21f* in `plan/PROGRESS.md` (m5-d21f). No code changed.
- **Long lines in the typing area now end in `⋯` where they are cut.** A composer row too wide for the window ends in the warning-coloured `⋯` (`...` in ASCII), so a cut line can be told from a short one. Rows that fit are unchanged and unmarked, except in the zero-width case at the end of this item. When the caret sits at the end of its line, its own cell can sit one cell past the edge; that cell is dropped with no marker, and every typed character stays visible. A caret over a zero-width character mid-text takes a cell of its own, so that row can be cut and marked even though its text fits. The cursor past the cut on a long line is still not visible, because kirsch does not scroll sideways in v0.1 (ui-spec §7.3). The change is in `(*Composer).rows`.
- **The unused paste-delay setting was removed, and the spec no longer describes a delay.** The spec used to name a 20 ms paste delay, and the constant behind it was not used by the code. Bracketed paste already sends a paste as one update, so the spec now says one update per paste (`plan/spec/ui-spec-v0.1.md` §7.2 and §11). Known limits, current behaviour pending the operator's decision (see `plan/PROGRESS.md`, *Open from m5-d8*): if a terminal does not send bracketed paste, a multi-line paste sends its first line to the model and drops the rest while the turn is busy. A test that feeds Enter key messages shows this; that a pasted newline arrives as Enter is read from Bubble Tea's source, not run. A tab in pasted text arrives as the Tab key, which completes a unique slash-command name or moves focus to the transcript (it does nothing when the typing area holds a slash name that matches several commands or none). When focus moves, the rest of the paste is read as browsing keys, not typed into the composer, and a later Tab in the same paste moves focus back to the typing area, so the pasted text is split between the two. That a tab arrives as `tea.KeyTab` is read from Bubble Tea's source and is not run; what kirsch does with it is read from `internal/tui/update.go` (`keyComposing`, `keyBrowsing`) and is not tested. A rare multi-byte character (such as `é`) on a terminal read boundary can be lost. This is read from Bubble Tea's source and is not tested.
- **The `kirsch doctor` usage line now reads `kirsch doctor [flags]`, and `--workspace` applies to doctor.** The help screen's usage line reads `kirsch doctor [flags]`. Of the flags, only `--workspace` applies to doctor; `--new` and `--debug` are accepted and ignored. Before this change, the report ignored `--workspace`; now the repository and settings checks use the folder it names.
- **Indentation and repeated spaces are now kept when text wraps in the transcript.** `wrap` (`internal/tui/view.go`) used to collapse runs of spaces, so a pasted stack trace lost its indentation and its double spaces. Leading indentation and runs of spaces inside a line are now kept. Lines break at spaces, and only a word wider than the frame is hard-broken. Tabs expand to 4-column stops, and other Unicode spaces (no-break space, ideographic space) become plain spaces. This applies to user and assistant messages, error-card messages and notices, when their text has indentation or repeated spaces. Onboarding text is unchanged, and no reference screen moved.
- **The `opencode` default model is `minimax-m3` again** (plan amendment 90, superseding amendment 83). The endpoint returned HTTP 200 for `minimax-m3` on every scenario of the 2026-10-29 probe (S0 to S6, `testdata/probe/opencode/2026-10-29T0538Z/`), and the 403 of 2026-10-05 no longer occurs. `minimax-m2.7` stays a known model. At thinking `off`, `minimax-m3` does no thinking. The operator's live re-run on `minimax-m3` is still owed.

- **The Go toolchain is pinned to go1.26.10, and the dependency bumps follow it** (plan amendment 88, superseding amendment 81's pin). `go.mod` moves from `go 1.25.13` to `go 1.26.10`. `golang.org/x/net` moves from v0.56.0 to v0.60.0, and `go mod tidy` moves `golang.org/x/sys` to v0.48.0 and `golang.org/x/text` to v0.42.0. The golangci-lint pin stays at v2.13.2, and it accepts go1.26.10.
- **CI jobs call `scripts/ci.sh` instead of their own steps.** Every job in `.github/workflows/ci.yml` runs `bash scripts/ci.sh <job>`, and the `golangci-lint-action` step is gone: the script installs the pinned golangci-lint release itself. The reason is one command path for local and CI runs, so the checks that pass on a laptop are the checks that run on the runner. CI's gosec step now also passes `-exclude-dir=.claude`, matching `npm run security:sast`.
- **The `opencode` defaults and thinking `off` follow OpenCode Go v2** (plan amendment 87; ADR 0008 addendum). The default `base_url` is `https://opencode.ai/inference/go/anthropic/v1` (`config.Defaults`), and `cmd/kirsch-probe` defaults to `https://opencode.ai/inference/go/v1` (`defaultBaseURL`), because its `/models` scenario returns 404 under the Anthropic path. At `off`, `encodeThinkingFields` sends `thinking.type="between_tools"` and `output_config.effort="high"` only for a model in `betweenToolsModels`, matched exactly; every other model gets neither field, so `minimax-m3` now does no thinking at `off`. `low`, `medium` and `high` are unchanged.
- **The `opencode` default model is `minimax-m2.7`** (plan amendment 83). The endpoint refused `minimax-m3` for the operator's account on 2026-10-05, and `minimax-m2.7` passed the live smoke test through the adapter. The model table gains a known, flat-rate `minimax-m2.7` row; the `minimax-m3` row stays. The live smoke test allows 256 output tokens, because `minimax-m2.7` thinks before every answer.
- **Tool card preview mode.** Tool cards now open as a preview showing the first
  10 lines by default, collapsible to the head with `Enter`. When lines are hidden,
  a marker reads `‹10 of N lines — d full output · Enter collapse›`. `d` opens the
  full output in a modal. The 200-line inline expansion is gone. Empty output shows
  no box; the trailing empty output row is trimmed. The preview keeps the transcript
  legible while tools are running.
- **Approved approval cards fold away.** Once you approve a command or patch, the
  approval card folds away and the tool card's head shows ` · approved` or ` · approved
  for session`, plus `session grant: <scope>` when applicable. `d` on the folded patch
  card opens the diff. Rejected and cancelled approvals keep their own card. A refused
  session grant now confirms as approved (allow-once) because the command runs.
- **Composer history navigation.** Up/Down arrow at the first/last line of the composer
  now recalls previous/next entries from session history (up to 100 entries; consecutive
  duplicates and blank entries are skipped), rather than moving to the transcript.
  History survives `/new`. Shift+↑ and Tab move to the cards instead.
- **Tab in slash-command completion.** While typing a command name with no whitespace
  yet, Tab completes a unique slash-command prefix; an ambiguous or unknown prefix does
  nothing. In any other text, including an empty prompt, Tab moves to the cards.
- **Approval card release.** Any non-navigation key except y/a/n/d/? releases the card
  and shows `approval pending — Tab to return to the card`. While released, those keys
  do nothing until Tab or Shift+↑ re-arms the card. Navigation keys never release.
  Bracketed paste is dropped and does not release. Esc/Ctrl+C cancel whether armed or
  released.
- **Modal clipping marker.** When a modal body is clipped, its rule row shows
  `↑ N above` / `↓ N more` (ASCII `^`/`v`).
- **Key-hint row.** At terminal height ≥ 24, the last row is a dim key-hint line
  for the current focus (e.g. "↑↓ history · ⇧↑/Tab cards · /help" in composing
  mode). It is blank under a modal or confirm, so the frame never reflows. The full-help
  overlay minimum is now 80×34.
- **`read_file` summary.** Now shows `lines N-M` instead of repeating the path.
- **The header is two rows.** `Kirsch` and its rule on the first, the project
  name, branch, dirty marker and compaction note on the second. The single-row
  form spent most of a 40-column terminal on text rather than rule, and a long
  project name, a long branch and the compaction note all competed for the same
  row. Chrome goes from 5 rows with a header to 6. The §2.2 height bands are
  unchanged — the full-layout band has to keep starting at the advertised 40×10
  minimum — so the one visible consequence is that shrinking from 10 rows to 9
  makes the transcript *one row taller*, as the header goes as a unit and only
  four rows of chrome remain.
- **The frame keeps one blank column at its left and right edges**, and none at
  the top or bottom. The operator asked for padding on all four sides; a
  terminal row is not a window pixel, and the chrome budget already spends every
  row there is, so a blank row would come straight out of a transcript that is
  four rows tall at the supported minimum. The minimum terminal is still 40×10
  and the width bands are still read from the terminal width, so a 40-column
  terminal stays a full-layout terminal — with 38 content columns. The right
  column is *reserved, not written*: nothing can reach it, and emitting a space
  there would put trailing whitespace on every row of every frame without
  changing a single rendered cell.
- Corrected the render targets before building against them: five geometry
  defects in the screen reference, two arithmetically impossible height bands,
  a conflated spinner glyph, and an escape-sequence assertion that could never
  hold. Recorded as plan amendments 25–32.
- Newline binding settled by testing on real terminals rather than by reading
  the toolkit's key table: `Shift+Enter` works wherever the terminal emits
  `ESC`+`CR`, Option+Enter on a Mac produces nothing, and `Ctrl+J` always
  works. The composer accepts the sequence rather than the key name.
- Palette retuned for legibility on dark backgrounds. The original `dim` (2.3:1)
  and `border` (1.7:1) were below the threshold at which anything is readable,
  so placeholders, onboarding suggestions and every separator rule appeared as
  washed-out grey. Every foreground token now clears 3:1 on black, `#1e1e1e`,
  One Dark and Nord; every token carrying words clears 4.5:1.
- **Key bindings corrected by the first operator walkthrough of
  `plan/testing/manual/milestone-0.md`.** `Esc` no longer re-pins the transcript,
  which had made "typing does not re-pin" unreachable — returning to the composer
  undid the scroll. Submitting a slash command now re-pins; the two hint-only
  paths do not. `Home`/`End` are decoded where terminals send them as SS3, and
  `g`/`G` are bound in the transcript pane beside them. Closing an overlay
  restores full colour on the same keypress instead of needing a second `Esc`.
  Recorded as plan amendments 55–59.
- The scripted Milestone 0 turn now holds its `run_command` card visibly in the
  running state and ends on two approvals — a patch, then a command — so the
  `◐` glyph and the `[a]` session-grant row are both reachable by a person and
  not only by the golden tests.
- Help overlay grew to 32 rows; screen 06 in `plan/spec/kirsch-ui-screens.md` is
  drawn at 80×32. Two causes: adding `/exit` took the body from 21 lines to 22,
  and the two-row header below cost one more.
- **`npm run fmt` has changed meaning, and every contributor's local formatting
  step changes with it.** It was `gofmt -w .`. It is now `golangci-lint fmt`,
  which applies gofmt, gofumpt and goimports from the one binary, sorting
  `github.com/djm56/kirsch` imports into their own group after the third-party
  block. `npm run fmt:check` reports the same set as a diff without writing,
  and `golangci-lint run` now fails on a gofumpt violation too — so a tree that
  satisfies `gofmt` alone is no longer formatted. `AGENTS.md` had been stating
  the old bar, which would have given a contributor a green local check and a
  red CI; it now states this one.
- **`apply_patch` relocates a hunk within ±10 lines, byte-exact.** This amends the milestone-2 Task 3 rule of no searching nearby. Matching is still byte-exact, with no whitespace tolerance and no fuzz; only the position may move. A hunk's old lines are tried at the expected position first, then at the nearest exact match within ±10 lines (`maxRelocation` in `internal/patch/apply.go`). Equally near matches give `patch_conflict` ("ambiguous"). A hunk never lands before the end of the previous applied hunk. A pure insertion (`-N,0`) is never relocated. No match in the window gives `patch_conflict` with the hunk index and old line, and names any match found outside it. A hunk applied away from its declared line is named in the result, for example `patch applied; calc/divide_test.go hunk 2 applied at old line 11 (declared 12, offset -1)`; otherwise the result is exactly `patch applied`. Fixed on the way: `-N,0` used to insert before line N rather than after it, and `-0,0` panicked. Known gap: the approval card still shows the model's declared hunk headers, not the applied placement.
- **In an 80-column terminal the help overlay's footer no longer shows a docs pointer. On terminals wide enough for the full footer it points at `github.com/djm56/kirsch`, not `doc/usage.md`,** which an installed Kirsch does not have. The link shows only on terminals wide enough for the full footer. (O16, X8, m5-d21b)

### Removed

- **The bare `q` quit binding.** A composer where `q` on an empty line quits is
  one where beginning a message with a word starting in `q` quits instantly.
  `q` is now an ordinary character; quitting is `/quit`, the new `/exit` alias,
  or `Ctrl+C` twice.

### Fixed

- **A resumed session shows its own totals straight away.** On resume, the status bar's session totals were zero until the first new usage. They are now summed from the session's own log, its `usage` events, and sent after the transcript. `usage.json`, which holds the totals of every session that uses the same data root, is not used for this. The summed tokens are priced once, at the configured default model, so a session that switched models before it was resumed is priced as if every call used that model. Resuming on a model that is not in Kirsch's model table now shows the unknown-model notice (`cost display unavailable, conservative budget in use`) at start-up. `/status` shows `compaction —` after a resume until the first turn or a compaction that is applied. (C5, m5-d18)
- **`/status` compaction % updates after `/compact`.** The percent full shown by `/status` was stale after a manual `/compact` until the next message. It now reflects the compacted conversation. (C50, m5-d18)
- **Enter during `/new` no longer shows a stray error card, or reaches the app, while a cancelled reply is still finishing.** Late messages from the cancelled turn (among them `TurnCompleteMsg`, `TurnErrorMsg` and `ErrorMsg`) cleared the busy state while `/new` was pending. Enter then reached `Submit`, and the app's busy refusal showed as an error card. While `/new` is pending, busy now stays held (`Model.Update`, `internal/tui/update.go`), and `NewSessionDoneMsg` ends the hold. (C48, m5-d17b)
- **Turn messages from a cancelled reply no longer appear in the new session after `/new`.** Turn messages from the old session's work could be delivered after `/new` had installed the new session. Each turn sender now checks the session generation before it delivers, and drops a message from an earlier generation (`sessionGen` and `deliverIfCurrent`, `internal/app/app.go`). An approval answer (`Resolve`) is still sent without this check. (C49, m5-d17b)
- **No empty session is left behind after launch-and-quit, or `/new`-and-quit.** A session that Kirsch made with nothing written in it was kept as an empty file, and a later start could resume it. Now that file is removed when the session is abandoned: on quit, when `/new` replaces it, or when the session store cannot be opened. If `index.json` still names the removed session, its entry goes back to the session it named before (skipping any earlier empty sessions that `/new` already removed), or is deleted if there was none or that session's file is gone. A session with any event in it, and a resumed session, are never removed. (C51, m5-d17a)
- **`/new` starts a new provider session id.** The provider session id was set once at start-up and kept across `/new`. `/new` now sets a fresh random id after the new session is installed. (C52, m5-d17a)
- **The no-key onboarding is no longer hidden by the start-up notice.** On a fresh start, the notice `no previous session — starting fresh` replaced the onboarding and the empty session. Now the onboarding (or the empty session) stays while the transcript holds only notices and every notice row fits below it; the notices are listed beneath it. If a notice would not fit, the normal transcript shows, with nothing cut off. The composer placeholder is no longer shown below 40 columns or with no transcript rows. The rule is decided for each frame, so `/new` or a larger window can bring the onboarding back. The change is in `internal/tui`.
- **Streamed replies are now cleaned on every chunk (escape sequences, control characters and new lines split across chunks).** Streamed assistant text after the first chunk was not sanitised, so escape sequences, control characters and new lines in later chunks reached the screen or were lost. Each chunk is now added to the block's raw text, and the displayed lines are recomputed from all of it. Thinking text is cleaned when it is read. The raw text of the assistant's streamed reply is released when the turn ends. A cancelled turn releases it too, unless `cancelTurn` (`internal/tui/update.go`) returns early because a new session is pending or a compaction is running. Thinking raw text is kept.
- **Soft-wrap no longer hangs on a character wider than the frame.** `wrap` (`internal/tui/view.go`) looped forever on a rune wider than the frame. Such a rune is now emitted alone on its own line; `TestWrapWideRunes` pins it.
- **Provider errors show the server's reason.** For a 400, 402, 429, exhausted 5xx or other unrecognised status, the error ends with the server's `error.message` labelled `server said "…"` (`handleNonRetryable`, `withServerMessage`, `serverMessage` in `internal/provider/anthropic/client.go`). The text has control and format characters removed, is clipped to `maxServerMessage`, and is dropped if it contains the API key. A 401, 403 or 3xx keeps its fixed text. HTTP 402 has its own `KindBilling` (`"billing"`) kind, which is never retried.
- **A `between_tools` 400 on models outside the verified set.** `claude-haiku-5-5` returned HTTP 400 `"thinking.type.between_tools" is not supported for this model` at `off`. Only `claude-sonnet-5-5` is the verified member of `betweenToolsModels`, so other models no longer receive the field.
- **TestRunTurnApprovalToolUsesApprovalPath under -race.** The test resolved the approval ID from a hard-coded constant instead of reading it from the observed `ApprovalRequestedMsg`, so it could race against allocation of the next approval ID. The test now reads the ID from the message, resolving the race condition.
- **Approving a command for the session froze Kirsch.** `app.Resolve` runs on
  the event loop and sent its follow-up messages with a blocking send that
  waited for that same loop. The whole sequence is now delivered from one
  goroutine, and `internal/app/deadlock_test.go` drives a real `tea.Program`
  through it.
- **A `git diff` of a CRLF file could not be applied.** The parser kept each
  hunk line's `\r` while the applier stripped it from the file, so every context
  line mismatched. Lines are now compared without the trailing `\r`, added lines
  are written in the file's own ending, and a patch that carries endings must
  add lines in the file's ending or is rejected.
- **A rename with edits left the new file at mode 0600.** The edited copy took
  its mode from a temp file; it now takes the source file's permission bits.
- **`/run` was hidden at the bottom of `/help`.** The Milestone 2 debug
  commands now lead their section, so `/run` shares a row with `/patch`, and a
  clipped help overlay's footer names the scroll keys.
- **Lint and format had been failing.** Thirteen `golangci-lint` findings and
  one formatting issue are fixed, none suppressed; one was a test whose
  condition repeated itself.
- **There was no way back to the bottom of the transcript from the composer.**
  Every re-pin reachable from Composing put something in the transcript first —
  sending a message, or submitting a slash command — so a reader who scrolled up
  and then decided not to send had no single key that returned the view; `↑` then
  `End` did it in two, by way of a mode they did not want. `Ctrl+G` is now bound
  in the composer and does exactly that: it moves the viewport and nothing else,
  leaving the composer's text, its hint, the card selection and the mode alone.
  It sits ahead of the busy guard, so it works **during a live turn**, which is
  when getting back to the bottom is worth the most. `End` and `Ctrl+End` were
  not candidates — bubbles binds both inside the text area — and bare `G` has to
  stay an ordinary character while typing. `End` and `G` still re-pin in Browsing
  mode, as they always did. The help overlay does not list `Ctrl+G` yet; its grid
  is a byte-for-byte test oracle, so that is a redraw, tracked in plan §11.
- **The onboarding tagline was cut with no truncation marker** between 40 and 42
  columns, reading as a word broken off mid-air. Its width is not a constant —
  the version is a build-time string, and `0.1.0-dev` already makes the row 41
  cells against the 38 a 40-column terminal leaves — so it was reaching `View()`'s
  final bound on the frame, which is a hard edge rather than an elision and
  carries no marker. It is truncated by its own renderer now, with the standard
  `⋯` (`...` in ASCII).
- **The CI lint job, which had been failing on every run on `main`.** The
  pairing of `golangci-lint-action@v6` with `golangci-lint v1.62.2` never
  reached `.golangci.yml`: a linter built with go1.23 refuses a module
  targeting go1.25, so the job died on the Go version gate before any rule was
  read — and a v1 binary could not have read a `version: "2"` config had it got
  that far. The action is now v9, the linter pin v2.13.2. Both are concrete
  versions rather than floating tags, so a linter release cannot turn a green
  branch red on its own.
- **`apply_patch` parser errors replace silent acceptance of malformed patches.** A whitespace-only final fragment with no trailing newline is now ignored rather than read as a blank context line; before, such a patch was rejected as running past end of file (`internal/patch/patch.go:94-99`). A hunk with no file header now returns `tool_input_invalid` ("malformed diff: … has no file header") and never reports "patch applied". That covers a hunk before any header (`patch.go:172-177`), a hunk in a `diff --git` block missing its `---` or `+++` line (`patch.go:234` and `:377`), and input with no file changes at all (`patch.go:107-112`). A line inside a hunk that starts with none of ` `, `+`, `-` or `\` is now an error that names the line, when hunk body lines follow it (`patch.go:578-588`, using `bodyFollowsAt` at `patch.go:723`). Before, the patch was silently truncated at that line and reported as applied. A stray line with no body after it still ends the hunk as trailing text. A `diff --git` block with a hunk but no `---`/`+++` pair used to apply and is now refused. The three live `TestSmokeLive` calls behind these are pinned as fixtures in `internal/patch/parse_live_test.go` and `internal/tool/apply_patch_headerless_test.go`.
- **The offline smoke checker rejected a correct live run on report format alone.** `TestSmokeLive` failed only on report checks: `missing report label: Summary`, `missing report label: Limitations`, and `files changed mismatch` on entries such as `calc/divide.go — added ErrDivideByZero`. The work itself was correct. The system prompt asks for paths plus the nature of each change, and the checker did not accept that shape. `parseReportSummary` now reads an inline label: a label followed by `:`, or by a spaced em dash, en dash or hyphen (`inlineDashSeparators`), once bullets, numbering, heading marks, bold and backticks are stripped. The text after the separator becomes the first line of that section. Matching is case-sensitive, and a label word mid-sentence still does not open a section. A bulleted or numbered inline label inside another section opens a new one. `parseFilePath` reduces each Files changed entry to its path: it strips bold, takes the first whitespace-delimited field and trims a trailing `:` or `,`. Paths containing whitespace are not supported. Commands run entries are kept whole. On a `TestSmokeLive` failure, the cleanup now also logs the final assistant text through `logFinalText`, or a line saying there was none. On the wait-timeout branch, neither the apply_patch calls nor the final text are logged. The inline-label cause is unconfirmed, because the live run's final text was never logged. Shapes still rejected include unspaced em dashes, comma-joined file lists, sub-bullet continuation lines and verb-first entries; each fails loudly rather than passing. Tests: new `TestParseReportSummary` rows, `TestParseFilePath`, `TestParseReportIntoKeepsCommandWithSpacedHyphen`, `TestLogFinalText`, and new positive subtests in `TestSmokeOffline`.
- **The live smoke test's zero-divisor check is behavioural, not a text match.** On 2026-10-22 a correct live run failed only on `no test exercises a zero divisor`. The agent's test used an unkeyed table row, `{"zero divisor", 1, 0, ErrDivideByZero}`, called through `Divide(tt.a, tt.b)`, which the old regexes (`reZeroDivisorCall`, `reZeroDivisorField`, now removed) did not match. `zeroDivisorTestExercised` now copies `go.mod`, `go.sum` and the whole `calc/` tree to scratch directories and runs the agent's tests unmodified as a control. It then renames `Divide` to `kirschOrigDivide`, adds a wrapper that returns `a / b, nil` only when `b == 0`, and reruns them. A failing run counts as exercised only when it is an `*exec.ExitError` with a `--- FAIL:` line, so a test that merely mentions `Divide(1, 0)` in a comment now fails the check. A failing control, a build or init failure, a timeout, or no package-level `func Divide` is inconclusive: it adds no failure and is logged as `zero-divisor check inconclusive: <reason>`. Each `go test` run is bounded by `-timeout` and a context deadline. The failure string is unchanged, the behaviour is covered by `TestZeroDivisorTestExercised`, and each check costs up to three `go test` processes.
- **Session cost for cache-heavy Claude Sonnet 5.5 sessions is no longer overstated.** Reading saved context with Sonnet 5.5 was priced at $0.20 per million tokens; it is now $0.10, matching Anthropic's pricing page as read on 2026-11-05. The other Claude prices were re-read and are unchanged. (X5, C9, m5-d21a)

### Security

- **`SECURITY.md` states the debug log's 400 behaviour as a disclosed limit.** When the debug log is on, a 400 response from the provider writes the full request body to it, and the body is not clipped. `SECURITY.md` now says so. It also names the exception: a 400 whose error type is `MissingSessionID` is reported as a configuration error and its request body is not logged. With the log on, it also says what else the log holds: the text of each message you send, the workspace path at startup, and the command arguments of a refused session approval. It says the log does not record each tool call.
- **Standard-library advisories fixed by go1.26.10.** CI's `govulncheck` failed under go1.25.13 on GO-2026-6603, GO-2026-6604, GO-2026-6605, GO-2026-6607, GO-2026-6608, GO-2026-6610, GO-2026-6611, GO-2026-6612, GO-2026-6613, GO-2026-6617 and GO-2026-6809. The fixes for the others are in go1.26.9, and GO-2026-6809 needs go1.26.10. `golang.org/x/net` v0.60.0 fixes the x/net finding in the same report, which Kirsch's code does not reach. Bishop's local run of `scripts/ci.sh security` on go1.26.10 reports no vulnerabilities. Before this change, the local `npm run security:vuln` ran with the operator's installed Go and reported only one of the advisories, so local and CI were scanning different toolchains.
- **`G304` findings in `internal/session` annotated with a reason.** `internal/session/usage.go:40`, `internal/session/lock.go:42` and `internal/session/persist.go:78` carry `#nosec G304` with a written reason. The reason rests on a control: the `storage_dir` key is not a project-config key, so a repository cannot redirect the state root (`internal/config/config.go:355`, `:391-424`). The annotations are unchanged in behaviour; they only make the gosec finding explicit.
- **Go toolchain pinned to 1.25.13.** `govulncheck` reported four standard-library
  advisories against go1.25.12, all fixed in go1.25.13: GO-2026-6218 (`net/url`),
  GO-2026-6090 (`crypto/tls`), GO-2026-5972 (`encoding/asn1`) and GO-2026-5026
  (`net/http`). Two were reachable from existing code (`internal/tool`,
  `internal/patch`) and two through `cmd/kirsch-probe`. `go.mod` now reads
  `go 1.25.13`; CI follows it through `go-version-file`.

[Unreleased]: https://github.com/djm56/kirsch/commits/main
[0.1.2]: https://github.com/djm56/kirsch/releases/tag/v0.1.2
[0.1.1]: https://github.com/djm56/kirsch/releases/tag/v0.1.1
[0.1.0]: https://github.com/djm56/kirsch/releases/tag/v0.1.0
