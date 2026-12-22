# Milestone 6 — More than one model (v0.2.0)

> **Status: Executable — written 2026-10-30 (mission-20261030-05) from `plan/build-plan-v0.2-v0.6.md`.** Live status lives in `plan/PROGRESS.md`; this page carries no status except the acceptance-test ticks in *Acceptance (operator)*.

## Ground rules

- The build plan's **Ground rules** paragraph applies unchanged (`plan/build-plan-v0.2-v0.6.md`, "How to apply this document"). One milestone at a time, in order.
- **Mission filter** (`plan/build-plan-v0.2-v0.6.md`, "How to apply this document"). Every mission checks that Kirsch still is: one loop, one session, one pane; patch-only editing; approval-first; local-first; tool output as data.
- **Confidence:** Re-read each set against the code before starting it; M7–M10 against the M6 code in particular, because the catalog and role types they build on will have been reshaped by then.
- Every code step goes to `@hicks`, and `@apone` reviews it as the very next step. `@vasquez` arrives only by escalation.
- Operator decisions (O-numbers) are recorded in `plan/PROGRESS.md` before the deliverable that names them. The build plan's default applies if the operator has not answered when the mission starts.
- Layout: ADR 0009 item 4 says a milestone page holds only its goal, scope and deliverables table. This page was filed from the build plan as written and carries more than that. Trimming it, and settling the per-deliverable and checklist paths, is open (see `plan/PROGRESS.md`, *Carried from the build plan filing*).
- Acceptance boxes here are seed text until the operator runs them by hand. The operator's acceptance-test ticks live on this page; they are the only status a milestone page carries (decision (b), 2026-12-19).

## Goal

A session holds several configured endpoints, picks the model per role, switches models from the TUI, survives a transient provider failure, and refuses the three failure modes that waste quota overnight. Only the existing Messages-format adapter is used.

## Waits on

`v0.1.0`; A1–A5 and A7 recorded; ADR 0010 accepted; O30–O32 answered.

## Build order

`internal/model` → `internal/provider` (retry) → `internal/agent` → `internal/app` → `internal/tui` → `internal/config` → `cmd/kirsch` → `doc/`.

## Deliverables

| ID | Title | Waits on | Owns | Wave | Done when |
| --- | --- | --- | --- | --- | --- |
| m6-d1 | Model catalog in data | O30 | `internal/model/catalog.go` + tests, embedded `models.toml`, loader for `~/.config/kirsch/models.toml`; `internal/provider/models.go` removed | 1 | Every row of today's `models.go` exists in `models.toml` with identical figures; unknown IDs still get the conservative budget; a user row overrides an embedded row by `id`; each field incl. `compat` is pinned by a test; minimax rows carry per-token rates marked UNVERIFIED for the operator to confirm |
| m6-d2 | Roles and resolution | m6-d1 | `internal/model/roles.go` + tests; `[models]` keys in config | 1 | `Resolve(role)` returns endpoint + `ModelInfo`; `compact` and `quick` default to `main`; an unknown endpoint in a role fails at config load |
| m6-d3 | `kirsch models` | m6-d1, m6-d2 | `cmd/kirsch/models.go` + tests | 1 | Lists endpoint, model, window, max output, pricing kind, role(s); `--json`; works outside a repo |
| m6-d4 | Retry with backoff | O31 | `internal/provider/anthropic/retry.go` + tests | 2 | 429/529/408 and connection errors retry per O31 honouring `Retry-After`; 400/401/403 never; each retry is a non-terminal `retrying` event and `Stream` still ends with exactly one terminal `EventError` on failure; every 5xx retries, a lockout 429 and a 402 never do; cancel aborts a waiting retry at once |
| m6-d5 | Fallback endpoint | m6-d2, m6-d4 | `internal/app/provider_model.go` + tests; `fallback_used` event; §7 | 2 | After retries on `main` are exhausted the turn is re-sent once to the next `fallback` entry; thinking blocks from the failed attempt are discarded; a card names the endpoint that answered |
| m6-d6 | Truncation guard | — | `internal/agent/agent.go` + test | 2 | On stop reason `max_tokens` every tool call in the message is failed unexecuted with a fixed message; the next turn tells the model why |
| m6-d7 | Doom-loop approval card | m6-d6 | `internal/agent/loop_guard.go` + tests; new card kind in `internal/tui/cards.go` | 2 | SHA-256 of tool name + canonical args; the third identical consecutive call raises an approval card instead of running; reject ends the turn; window resets on user input |
| m6-d8 | Budget cap | — | `internal/app/budget.go`; `--budget-usd`; `[session] max_cost_usd` | 2 | A turn that would exceed the cap is not started and a card says so; flat-rate endpoints are exempt and `/status` says so |
| m6-d9 | `/model` picker and `--model` | m6-d2, m6-d3 | `internal/tui/modal.go`, `update.go`, goldens; `model_changed` event; `cmd/kirsch` | 3 | Picker shows only endpoints with a key present; changes `main` for this session; refused while a turn runs; `kirsch resume` restores it; status bar shows `endpoint/model` |
| m6-d10 | Compaction on `compact` | m6-d2 | `internal/session/compact.go` + tests | 3 | Summariser uses the `compact` role; the original task text is re-inserted verbatim after the summary; `/status` names the compact model |
| m6-d11 | Per-project policy, command splitting | O32 | `internal/config` (project `[policy]`), `internal/policy/split.go` + fuzz | 3 | `.kirsch/config.toml` may set `[policy]`; commands split on `&&`, `\|\|`, `;`, `\|` (+O32) and each segment matches independently; project allowlist entries apply only after the operator trusts the file (re-asked when its content changes) and never remove a global deny rule; `$(`, backticks and `eval` never match |
| m6-d12 | Markdown slash commands | — | `internal/command/` + tests; composer completion; `doc/usage.md` | 3 | `.kirsch/commands/*.md` and `~/.config/kirsch/commands/*.md` load at start and on `/reload`; `/name args` substitutes `$ARGUMENTS`; built-ins win; the five M1 debug commands are removed |
| m6-d13 | Agent profiles | m6-d2, m6-d11 | `internal/agent/profile.go` + tests; `.kirsch/agents/*.md` loader; `--agent`, `/agent`; `agent_changed` event | 4 | Frontmatter sets role, allowed tools, policy preset, prompt overlay; built-in `review` (read-only, `quick`, no `apply_patch`); import test proves `tui` sees only the name |
| m6-d16 | Project trust over the whole project config | m6-d11, m6-d12, m6-d13 | `internal/config` (trust scope), `internal/session/trust.go`, `cmd/kirsch` (`kirsch trust`), `internal/command` and `internal/agent` loaders (trust gate), transcript notices | 5a | One `kirsch trust` records the project's `.kirsch/config.toml`, project slash commands and project agent profiles together (D-trust-commands, D-trust-profiles, D-trust-single); the prompt returns when any of them changes; until trusted, project commands and profiles are not loaded and a transcript notice says so, and project `[policy]` loosening is ignored; tightening applies without trust; the keying is recorded in a further amendment; `/status` and `kirsch doctor` report the trust state |
| m6-d17 | Layered config loader and the tunable limits | m6-d16 | `internal/config` (layers, ranges, ceilings), the fifteen call sites of amendment 115 (3), `doc/configuration.md` | 5a | Defaults, global, project and flags apply in that order; a project value that tightens applies untrusted and one that loosens applies only when trusted; a value outside its range is ignored with a warning naming the key (an assumption the operator may overturn, amendment 115 (2) and open question 3; the test applies to the reading in force); each of the fifteen keys has a default equal to today's value, a range and a test at both ends and just outside them; the direction of each key follows amendment 115 (3) (an interpretation the operator may overturn; the test applies to the reading in force), so a project file lowers the lower-is-tighter keys untrusted, changes `compaction.*` and `provider.request_timeout_seconds` only when trusted, and cannot set `ui.paste_warn_kib` or `ui.preview_lines` at all (global-only); after the layers merge (the two pairs are an interpretation the operator may overturn; the test applies to the reading in force), a `compaction.keep_recent_turns` not less than `compaction.min_turns`, and a `policy.default_command_timeout_seconds` above `tools.max_command_timeout_seconds`, each have the offending layer's keys ignored with a warning naming both keys (a test for each pair, including the values that would make `compact.go:114-115` index out of range and fail every command without a timeout); `tools.search_max_results` sets the default and caps the model's `max_results` (the cap is an interpretation the operator may overturn; the test applies to the reading in force; the code change is at `searchcode.go:85-86`); `provider.request_timeout_seconds` fails a stalled request and never cuts a response that keeps arriving; unknown keys warn and credential-shaped keys error; `key_coverage_test.go` passes with every new key in `doc/configuration.md` |
| m6-d18 | Command deny rules, wildcards and the path check | m6-d17 | `internal/policy` (deny, glob matching, path check) + tests and fuzz; `internal/config` (`[policy] deny`); `doc/configuration.md` | 5a | A deny match refuses the command (refusing the whole command is an assumption the operator may overturn, amendment 115 (5) and open question 6; the test applies to the reading in force), per segment, ahead of allow entries, grants and patch levels; project deny entries apply untrusted; each wildcard word matches exactly one argv element and never `/`, and covers a space only inside that one element; a deny entry's first word matches by base name, case-folded (an interpretation the operator may overturn; the test applies to the reading in force), and its later words as allow entries do, with the option-form limit (`git -C . push`, `git -c x=y push` are not caught by `git push *`) in the docs; a wildcard in the first word, a shell or runner first word in an allow entry, and a bare `*` are refused; a wildcard, or a word consumed by a trailing `*` (the path check on those words is an interpretation the operator may overturn; the test applies to the reading in force), that matches a path-like word asks unless the path is inside the workspace and off the denylist; the docs warn that an existing entry holding `*`, `?` or `[` is now a glob and wider, and that deny is not a sandbox; `$(`, backticks and `eval` still always ask; the approval card gains no "always" key |
| m6-d19 | Patch approval levels and `/patches` | m6-d17, m6-d18 | `internal/policy`, `internal/app` (the missing reader), `internal/config` (`policy.patch_approval` and refinements, the alias), `internal/tui` (`/patches`, status bar, `/status`) + goldens; `doc/configuration.md`, `doc/usage.md` | 5a | `ask` behaves as today; `edits`, `files` and `all` auto-approve exactly what amendment 115 (6) says; denylisted paths and `.kirsch/` never auto-approve; `patch_ask_paths`, `patch_auto_paths` and `patch_auto_max_lines` hold; a project file lowers the level freely and raising it needs trust; `require_approval_for_patches` works as an alias: `true` maps to `ask` with no warning, and `false` maps to `ask` with a warning naming `policy.patch_approval` (the operator's decision of 2026-12-16, amendment 119 (1)); `doc/configuration.md` and `doc/usage.md` warn that at `edits` or above an auto-approved patch plus an allowlisted command (a `_test.go` edit then `go test*`, a Makefile, a package script, a CI file) runs code with no prompt, and recommend `patch_ask_paths` for build and CI files; `/patches <level>` changes the session only, shows in the status bar and `/status`, and cannot pass the deny rules or the denylist; `apply_patch` never offers `a`, at any level; a second instance (the lock held elsewhere) runs at `ask` and every patch is approved individually whatever the configured level or `/patches` (an interpretation the operator may overturn, amendment 115 (6); the test applies to the reading in force) |
| m6-d20 | Docs and wiki pages with examples | m6-d17, m6-d18, m6-d19 | `doc/configuration.md`, `doc/wiki/Configuration.md`, `doc/wiki/Command-approvals.md`, `doc/wiki/Patch-approval.md` | 5a | `doc/configuration.md` has a section for each new key group with a TOML example; each wiki page has worked examples that the config loader accepts (a test loads them); the pages warn about the patch-level security cost (an auto-approved patch plus an allowlisted command runs code with no prompt) and the recommended `patch_ask_paths`, about deny being a guard against obvious forms and not a sandbox (the `git -C . push` limit), and about existing entries holding `*`, `?` or `[` now being globs; S36 passes; the operator publishes the wiki pages (agents cannot push to the wiki's master branch) |
| m6-d14 | Docs and ADR | all | `doc/configuration.md`, `doc/usage.md`, `doc/providers.md` (new), `plan/adr/0010-*.md`, `README.md`, `CHANGELOG.md`, `doc/how-it-works.md` (new), and the slash-command coverage test | 5 | S36 passes; new slash-command coverage test passes; one CHANGELOG line per user-visible change |
| m6-d15 | Acceptance and tag | all | repository | gate | Checklist all-green; live smoke on two endpoints; CI green; tag `v0.2.1` (decision (d), 2026-12-19: `v0.2.0` already exists and `v0.3.0` stays with Milestone 7) |

Order: m6-d16 to m6-d20, in that order; then a path-check working-folder mission (decided 2026-12-16); then m6-d14; then m6-d15. m6-d16 to m6-d20 (wave 5a) record the operator's 2026-12-15 decisions D-trust-single and D-config-* / D-policy-* / D-patch-* (`plan/PROGRESS.md`, amendment 115 in `plan/spec/kirsch-plan.md` §11). They are built in two missions: m6-d16 and m6-d17, then m6-d18 to m6-d20. Each build deliverable adds its own keys to `doc/configuration.md`, because `internal/config/key_coverage_test.go` fails otherwise; m6-d20 adds the worked examples and the wiki pages.

## Acceptance (operator)

- [x] `anthropic` as `main`, `opencode` as `compact`; a task that compacts; `/status` shows both.
- [x] `/model` to `opencode/minimax-m3` mid-session; quit; `kirsch resume` shows it.
- [x] Invalid key on `main`, `fallback = ["opencode"]`; the turn completes on opencode and the card says so.
- [x] Fake-provider loop fixture; third call shows the doom-loop card.
- [x] Project policy allowlisting `go test ./...` runs silently; `go test ./... && rm -rf /tmp/x` prompts.
- [x] `/test` from `.kirsch/commands/test.md` sends the expanded template.
- [x] `kirsch --agent review` cannot propose a patch and says why.
- [x] m6-d16: a project with a `.kirsch/config.toml`, a command and a profile starts untrusted and says so; `kirsch trust` once, and all three load; edit any one of them and the prompt returns.
- [x] m6-d17: set `agent.max_tool_rounds = 2` in the global file and a task stops after two rounds; a project file that sets it to 100 is ignored until trusted, and one that sets it to 1 applies at once; `agent.max_tool_rounds = 500` is ignored with a warning naming the key and the range 1–200.
- [x] m6-d17: with `provider.request_timeout_seconds = 30`, a fake provider that stalls for 40 s fails the request, and one that streams for 90 s with bytes arriving does not.
  Note (decision (e), 2026-12-19): the operator ticked this box. The method of the hand run is not recorded. The behaviour is covered by `internal/provider/anthropic/stall_test.go` (`TestSlowSteadyStreamIsNotCut`, the stream that keeps arriving is not cut), `internal/app/limits_test.go` (the stall half; the value reaches the client) and `internal/config/limits_test.go` (loading the key).
- [x] m6-d18: `deny = ["git push *"]` in a project file refuses `git push origin main` without asking, untrusted, even when `allow` holds `git push *`; `allow = ["cat *.md"]` runs `cat README.md` silently and asks for `cat .env.md`, which is on the denylist.
- [x] m6-d18: an allow entry `*  build` is refused with a warning, and the approval card has no "always" key.
- [x] m6-d19: `patch_approval = "edits"` applies a patch to an existing file without asking and asks for a new file, a delete and a rename; a patch to `.kirsch/` or a denylisted path is refused at `all`; `/patches all` shows in the status bar and `/status` and is gone after restart.
- [x] m6-d19: a global file with `patch_approval = "all"` applies at start. A project file with `patch_approval = "all"` is ignored until trusted, with a warning naming the key; with `"ask"` it applies at once.
- [x] m6-d19: `require_approval_for_patches = true` maps to `ask` with no warning; `false` maps to `ask` with a warning naming `policy.patch_approval` (the operator's decision of 2026-12-16, amendment 119 (1)).
- [x] m6-d20: each page under `doc/wiki/` has examples that load without warnings; the operator publishes them to the wiki.

Note (2026-12-22): an agent ticked `:56-62`, `:71` and `:72` on the operator's report of 2026-12-22 that the rebuild and endpoint test, both hand tests and the wiki publish passed. The operator authorised this one-time exception to `plan/testing/README.md:89` in mission 2026-12-22-kirsch-m6-d15-close.

## Not in this milestone

OpenAI-format endpoints, discovery, offline mode, `kirsch run`, hooks, fork.

## Operator decisions

| ID | Needed by | Question | Default |
| --- | --- | --- | --- |
| O30 | m6-d1 | Catalog format | TOML embedded + user file; `kirsch models refresh` imports models.dev JSON |
| O31 | m6-d4 | Retry budget | 3 attempts, 1s / 4s / 16s, `Retry-After` wins, 60s ceiling |
| O32 | m6-d11 | Split on newlines and `$(...)` too? | Newlines yes; `$(`, backticks or `eval` never match the allowlist |

Answered 2026-11-25; see `plan/PROGRESS.md`, *Milestone 6 — decisions recorded*.

## Documentation

| Milestone | Page(s) | Guard |
| --- | --- | --- |
| M6 | `doc/providers.md` (Messages endpoints, roles), `doc/configuration.md`, `doc/usage.md`, `doc/how-it-works.md` (from `architecture.md` and the ADRs) | S36; slash-command coverage test |

## Notes for whoever executes this

- Retry with back-off already exists in `internal/provider/anthropic/client.go`: constants at :143–145 (`maxAttempts` 4, `baseBackoff` 500ms, `maxRetryAfter` 60s), the loop in `Stream` from :194, `isRetryable` at :303 and `retryWait` at :320. m6-d4 reshapes it to O31 and moves it to `retry.go`. Existing behaviour the m6-d4 row does not mention: every 5xx is retried today, not only 529; a 429 recognised as a lockout is not retried; a 402 (billing, ADR 0008) is not retried. And `Stream` promises exactly one terminal `EventError` (:162–167), so retry events sent as `EventError` change that contract. Settle these by amendment before m6-d4. *Settled 2026-11-25 by amendment 104.*
- A3 lets project config set `[models]`. Amendment 76 makes project config an allowlist (`plan/spec/kirsch-plan.md:255`), and ADR 0008 bars project files from `[provider]` keys, which choose the endpoint or model (`plan/adr/0008-provider-endpoints.md:100–108`). That conflict needs an operator decision before m6-d2 (and before m6-d11 for `[policy]`, m8-d7 for `[hooks]`). See ADR 0010 risks. *Settled 2026-11-25 by amendment 104.*
- O22 (recorded 2026-10-29; row O22 under *Milestone 5 — decisions recorded* in `plan/PROGRESS.md`) kept README's "Multiple providers" wording, while `plan/spec/kirsch-plan.md:34` lists "Multiple wire formats (OpenAI-format adapters)" as out of scope. Amendment 91 (A1) removes that phrase from §1 at M7. Before m6-d14, check that README's provider wording does not contradict the spec's §1 line.
- First missions, per `plan/build-plan-v0.2-v0.6.md`, *Order of first missions*: `m6-d1` and `m6-d2` start the day `v0.1.0` is tagged. `m6-d4`, `m6-d6`, `m6-d8` and `m6-d12` have no dependencies inside M6 and are good overnight-queue candidates while you test wave 1.
- m6-d12's "the five M1 debug commands are removed" is already satisfied: `TestDeletedDebugCommandsAreUnknown` (`internal/tui/view_smoke_test.go:1164`) asserts they are unknown. The test's list includes the M1 debug commands among other removed names. Re-derive Done-when against the code before briefing.
