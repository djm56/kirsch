# m85-d10: hooks documentation, design note

Deliverable m85-d10 of Milestone 8.5 (`plan/milestones/milestone-8.5-hooks.md`, row at
line 40, section *Documentation* at lines 686-690). Written 2026-12-30 against the
integration tip `e470d0d`, before any doc or test is built. The code wins over plan
text: where this note and the code disagree, the code is what `doc/hooks.md` states and
the plan text gets a dated amendment.

The operator is not available. Every open question in section 9 takes the more
restrictive choice and is labelled; each is open for the operator to overturn.

## 1. What exists, and what is missing

Read on `e470d0d`:

- `doc/hooks.md` does not exist. `doc/README.md` does not list it.
- `doc/configuration.md` already has the `### [[hooks]]` section (m85-d1, m85-d7,
  m85-d8): the five key rows, the project-file rules, the `kirsch doctor` lines. Its
  one TOML example is already loaded through the real loader by
  `TestHooksDocExampleLoads` (`internal/config/hooks_test.go:659`). The five keys are
  already enforced by `internal/config/key_coverage_test.go` (section 4.3).
- `doc/troubleshooting.md` has a `## hooks` section (doctor lines). `doc/usage.md` has
  the `/undo` row that names hooks. `doc/usage.md` has **no `/hooks` row** and no word
  on the hook status segment or the read-only segment.
- `SECURITY.md` and `README.md` say nothing about hooks (a search for "hook" finds
  none). The README out-of-scope list (line 76) reads "Multiple wire formats
  (OpenAI-format adapters), `git commit`/`git push` tools, MCP, LSP, subagents,
  plugins, ..." and does not name hooks, so the Done-when clause "no longer names
  hooks" already holds. See 9, Q2.
- `CHANGELOG.md` has `## [Unreleased]` with one `### Changed` bullet (the `0.3.1-dev`
  version) and then `## [0.3.0]`. It has **no hooks line at all** (section 6).
- `doc/wiki/` holds `Configuration.md`, `Command-approvals.md`, `Patch-approval.md` and
  `Home.md`. No hooks page.
- The payload types are in `internal/hook/payload.go` (`Common`, `Models`,
  `SessionStart`, `PatchApplied`, `CommandFinished`, `SessionEnd`, all with `json`
  tags). The response wire type is the unexported `rawSessionStart`
  (`internal/hook/response.go:62`, tags `context` and `deny`); the exported
  `SessionStartResponse` has no tags and is not the wire shape.
- `TestPayloadFieldSet` (`internal/hook/payload_test.go:319`) pins the keys against a
  hand-written list in the test. It does not read any doc. Nothing checks a doc.

## 2. Mapping table

"Check" says how the claim is kept true. A "grep at build" is run by the builder and
its output is pasted in the step report; a test is a Go test that fails.

### 2.1 Row 40 of the deliverables table, clause by clause

| # | Done-when clause | File and section | Check |
| --- | --- | --- | --- |
| R1 | Payload and response fields checked against the Go types by a test | `doc/hooks.md` sections "Payload fields: common", "Payload fields: `<event>`" (four) and "Response fields: `session_start`"; test `internal/hook/doc_fields_test.go` | `TestPayloadFieldsAreDocumented`, `TestResponseFieldsAreDocumented`, `TestDocFieldChecker` (section 3) |
| R2 | One generic example | `doc/hooks.md` section "Example" (section 7 of this note); wiki page repeats it | `TestHooksDocHasOneExample` (exactly one `## Example` heading, no service name, no local path); the TOML block loads via `TestDocExamples_LoadWithoutWarnings` (section 4) |
| R3 | The threat model says hooks run with the user's privileges, receive diffs and command lines, and still receive environment secrets that the scrub does not name | `SECURITY.md`, "Threat model" (a hooks control bullet) and "Known limits" (three bullets, section 5); `doc/hooks.md` "Security notes" | grep at build for the three phrases; code-reviewer reads them against D11 and `internal/hook/env.go` |
| R4 | The payload text is model-written and a hook must treat it as untrusted | `doc/hooks.md` "Security notes" (first note) and the Meaning column of the `diff`, `files` and `argv` rows; `SECURITY.md` known limit | `TestPayloadFieldsAreDocumented` requires the word "untrusted" in the Meaning cell of `patch_applied.files`, `patch_applied.diff` and `command_finished.argv` |
| R5 | The README out-of-scope list no longer names hooks | `README.md` line 76 does not name hooks, so that clause holds. The *Documentation* section also says "hooks are in scope", and the README never mentions hooks (its section is titled "for v0.1"): that half is **not met**, and no edit is made by default. Recorded as an operator item (Q2) | grep at build: `hook` does not occur in the README's out-of-scope list; result pasted. The operator item is listed in the DEBRIEF |
| R6 | The CHANGELOG carries a breaking-change line for the old `[hooks]` table | `CHANGELOG.md`, `### Changed` under `## [Unreleased]` (section 6) | grep at build; the wording is checked against `TestHooksOldTableRefusedInProject` and v0.3.0's behaviour (section 6.3) |

### 2.2 The *Documentation* section, line 690, one row per clause

The line gives the contents of `doc/hooks.md`, then its security notes, then four other
files. Section names below are the headings `doc/hooks.md` will carry.

| # | Clause (line 690) | File and section | Check |
| --- | --- | --- | --- |
| D1 | concepts | `doc/hooks.md` "What a hook is" | review |
| D2 | config reference | `doc/hooks.md` "Configuring a hook" (short; the five keys are listed once, in `doc/configuration.md`, and linked) | `key_coverage_test.go` covers the keys of `configuration.md` (4.3); `hooks.md` carries no key table of its own, so there is no second copy to drift |
| D3 | payload schema per event | `doc/hooks.md` "Payload fields: ..." tables | R1 |
| D4 | response schema | `doc/hooks.md` "Response fields: `session_start`" and "How a hook can only tighten" | R1 |
| D5 | failure behaviour | `doc/hooks.md` "When a hook fails" | review against D7 of the milestone page |
| D6 | security notes | `doc/hooks.md` "Security notes" (rows S1 to S11) | review; grep at build |
| D7 | one generic example | `doc/hooks.md` "Example" | R2 |
| S1 | the `diff`, `argv` and file names are model-written and untrusted; never pass them to a shell or `eval` | "Security notes" note 1 | R4 |
| S2 | read-only covers the model's tools, not the user's `/undo` | "Security notes" note 2; "When a hook fails" (read-only) | review against D7 *Scope (S8)* and the 2026-12-29 `/undo` note |
| S3 | a SIGHUP while the TUI runs can leave a tool-side hook running; SIGINT and SIGTERM do not (H25) | "Security notes" note 3 | review against H25 |
| S4 | a quit kills a running tool-side hook, and a force quit always works | "Security notes" note 4 | review against D3, D6 |
| S5 | a refused `/new` ends the process with exit 1, and the kept session file of H21 and H24 | "Security notes" note 5; "Session record" | review |
| S6 | the `session_end` reasons `signal` and `interrupt` | "Events" (the reasons table, six rows) | review; table rows match the D3 table |
| S7 | `/new` during a command waits for that command's tool-side hooks, at most 66 s in all; a `block` one that fails or is cut makes the new session read-only, shown from its first screen (D3a, D7) | "Security notes" note 6 | review against `stragglerCap` (65 s) plus `cutGrace` (1 s) in `internal/app/hooks.go` |
| S8 | `/new` also runs the session hooks to their own timeouts, so many slow session hooks can take minutes | "Security notes" note 7 | review |
| S9 | the warnings and notices of the hooks `/new` runs appear in the new session when `/new` finishes, not while it runs (H45) | "Security notes" note 8 | review |
| S10 | a quit during `/new` exits as a quit | "Security notes" note 9 | review |
| S11 | in `kirsch run`, `session_end` runs on SIGINT with reason `cancel`, also when the turn does not stop in time, and a second SIGINT kills it | "Hooks in `kirsch run`" and "Security notes" note 10 | review against D13 and H41 as amended by 2.3 |
| C1 | `doc/configuration.md`: `[[hooks]]` keys and the project-file rules | already present (m85-d1, d7, d8); m85-d10 adds one sentence linking `doc/hooks.md` | `key_coverage_test.go`; `TestHooksDocExampleLoads`; both unchanged and run |
| C1b | `doc/configuration.md` line 925 (the `hooks.on_error` row) names one exit code for the terminal UI and another for `kirsch run` for a failed `block` `session_end` hook. In `kirsch run` the code is narrower: 4 replaces only an exit of 0 or 1 (`withEndBlock`, `run_driver.go:508-513`), and a signal's own code wins (`run_driver.go:419-428`). Review 3 W7 | the sentence is corrected in step 4b: a failed `block` `session_end` hook changes only the exit code; in `kirsch run`, at a normal end with no output failure (an output failure gives 1 first, `run_driver.go:423-424`), it turns a 0 or 1 into 4 and a signal's code is kept. **The terminal UI half, corrected 2026-12-30 (review 5a, W-4; the first reading of review 3-f S2 said a signal always gives its own code) and read from the code:** `endTUI` (`cmd/kirsch/main.go:647-719`), `endOnExit` (`main.go:759-777`), `startSessionHooks` (`main.go:1089-1112`) and `exitStatus` (`main.go:131-140`). A `*signalError`, which `exitStatus` maps to 130, 143 or 129, comes from only two places: a SIGINT, SIGTERM or SIGHUP that arrives while the `session_start` hooks run at start, and one that arrives while the exit tail's `session_end` hooks run (`endOnExit`). A SIGINT that ends the program itself reaches `p.Run` as `tea.ErrInterrupted`, which `endTUI` returns as `runErr`, and `exitStatus` maps it to 1. A SIGTERM ends `p.Run` with a nil error (reason `signal`), so the exit is 0, or 1 with a failed `block` `session_end` hook. The order in `endTUI`: a refused `/new` gives 1 (and no `session_end` runs); then a signal during the exit tail's hooks gives its own code; then, when `p.Run` itself failed, the hook failure is printed as its own line and the exit is 1 (the error `p.Run` returned); then a failed `block` `session_end` hook gives 1; otherwise 0. A failed `block` `session_start` hook at start gives 1 | review; grep at build: the old terminal UI wording of the row is gone from `doc/` and `plan/` (the sentence that named one code for the terminal UI and another for `kirsch run`), and `doc/configuration.md:925` is written from this row |
| SEC1 | `SECURITY.md`: hooks run with the user's privileges and receive diffs and command lines | Known limits, new bullet "Hooks run with your privileges and see your diffs and commands" | R3 |
| SEC2 | the scrub is a name filter; other environment secrets still reach hooks | Known limits, new bullet "The hook environment is filtered by name" (D11 in plain words) | R3 |
| SEC3 | the limit on the files a trusted project hook runs | Known limits, new bullet "Trust covers a project hook's text, not the file it runs" | R3 |
| CL1 | `CHANGELOG.md`: the breaking-change line | R6 | R6 |
| RM1 | `README.md`: hooks are in scope; MCP, LSP, subagents and a plugin loader remain out | out-of-scope list: already true. "Hooks are in scope": the README says nothing about hooks, so this is not met and is an operator item (Q2); the restrictive default is no edit | R5 |
| G1 | Guard: fields checked against the Go types by a test | R1 | R1 |
| G2 | Guard: `key_coverage_test.go` for the keys | 4.3 | `TestKeyCoverage_PageDocumentsEveryKey`, unchanged, run |
| G3 | Guard: every TOML example loads through the real loader | 4.1 and 4.2 | `TestDocExamples_LoadWithoutWarnings` with `doc/hooks.md` and the new wiki page added to its list |

Other clauses that live in the milestone page and are placed here so none is dropped:

| # | Source | File and section | Check |
| --- | --- | --- | --- |
| X1 | D11 and line 468: `SECURITY.md` says in plain words the scrub is a name filter | SEC2 | R3 |
| X2 | Q8, line 532: a hook's own stderr text is outside the canary guarantee; the hooks document says so; not tested | `doc/hooks.md` "Hooks in `kirsch run`" (one sentence: a hook that prints context on stderr and then fails can put that text, with unprintable characters quoted, into a `notice` line; the canary guarantee covers the `context` field only) | review; the milestone text says "Not tested" |
| X3 | Line 601: CHANGELOG carries a breaking-change line | R6 | R6 |
| X4 | The `/hooks` modal, the status segments, `kirsch doctor` lines | `doc/hooks.md` "What you see"; `doc/usage.md` slash-command row (Q1) | review |
| X5 | H16: stderr in the warning (120 bytes), the log's error text (200 bytes), the debug log (the capped text, logged for every hook run at debug level, not only a failed one) | `doc/hooks.md` "When a hook fails"; `SECURITY.md` debug-log bullet gets one clause (SEC4, section 5) | review against H16 |
| X6 | Spec line 544 "no mention of any specific service" | all new files | `TestHooksDocNamesNoService` (3.6) |
| X7 | Hook deny entries last for the process (U-m85d5-1) | `doc/hooks.md` "How a hook can only tighten" | review against D5 *Lifetime* |

### 2.3 Carried items

| # | Item | Where it lands | Check |
| --- | --- | --- | --- |
| K1 | m85-d9 review 5d-p W-1: the end exit rule, exactly | Five places (2.3.1): `milestone-8.5-hooks.md` lines 496, 509, 529 and 679 get dated amendments; `m85-d9-headless-design.md` section 2.8; `doc/hooks.md` "Hooks in `kirsch run`" (exit table) | grep at build for the old phrases; code-reviewer reads the rule against `endInterrupted`, `endNormally`, `withEndBlock` in `cmd/kirsch/run_driver.go` |
| K2 | 5d-p S-1 (`hooks.go:400`, long line) | Placed as deferred (2.3.2) | DEBRIEF "Deferred Review Items" |
| K3 | 5d-p S-2 (the 1.5 s reasoning) | Placed as deferred (2.3.2) | same |
| K4 | 5d-p S-3 (the whole-seconds guard) | Placed as deferred; located at `cmd/kirsch/run_hooks_signal_test.go:258-260` (2.3.2) | same |
| K5 | m85-d9 review 7-p W-1: `plan/PROGRESS.md` line 45 says the bound path "exits 4" unconditionally | `plan/PROGRESS.md` line 45, rewritten in step 4c (2.3.3) | grep at build: the old clause is gone, the new one is present |
| K6 | 7-p S-1 (a `session_start` hook's deny entries) | the same line (2.3.3) | grep at build |
| K7 | 7-p S-2 (an output failure during `session_start` cuts the start, exit 1) | the same line (2.3.3) | grep at build |
| K8 | 7-p S-3 (a missed barrier gives 1) | the same line (2.3.3) | grep at build |
| K9 | m85-d9 review 5b-p W-A: the write of the start error to standard error, in a plain `kirsch run`, has no time limit if the reader stops reading (`cmd/kirsch/run_driver.go:409-416`) | `doc/hooks.md` "Known limits" (2.3.4, K9 proper); also one clause in `SECURITY.md` Known limits (SEC5) | review; grep at build |
| K9b | A separate limit, not W-A: the TUI start writes hook status lines and warnings to standard error with no time limit (`cmd/kirsch/main.go:1042`, `1089-1112`; `internal/app/hooks.go:1226-1237`) | listed apart from K9 in `doc/hooks.md` "Known limits" (2.3.4) | review; grep at build |
| K10 | CHANGELOG `[Unreleased]` shared with m8-d5; the missing M8.5 lines | section 6 | grep at build |

I could not read the text of reviews 5d-p, 7-p and 5b-p: they are not on this branch,
and the brief quotes only some of their content. Where I name a line or a fix below, it
comes from the brief and from reading the code at the place the brief names. Section
2.3.2 and 2.3.3 say which of those I could and could not place; the orchestrator should
confirm them against the review text before step 4c.

#### 2.3.1 K1, the end exit rule

The rule, as the code has it (`cmd/kirsch/run_driver.go`, `endInterrupted` at line 530,
`withEndBlock` at line 508, and the precedence switch in `drive`):

> Two ends exist, chosen at `run_driver.go:402-406`. If a signal or an output failure
> (a write error on the event stream) has stopped the run before that branch, it takes
> `endInterrupted`; otherwise it takes `endNormally`. A signal or output failure that
> arrives later, while `endNormally` runs, does not change the branch: it stays on
> `endNormally` (its `EndSession` runs under `hurryCtx`, line 477), and only the
> precedence switch below applies to it.
>
> `endInterrupted` (`run_driver.go:530-563`): the turn is cancelled and `WaitTurns`
> waits for it under `WaitBound`. Only when that wait does not finish (the bound runs
> out, or a second signal cancels `hurryCtx`; only signals cancel it,
> `run_driver.go:316-318`) does the `CancelRoot` fallback run (lines 536-542); so an
> output failure reaches the fallback only when the `WaitTurns` bound runs out, and a
> second signal reaches it at once. `EndSession` then runs, except when the signal or
> output failure cut a `session_start` hook short (`startCut`, lines 548-550): that
> start has no `EndSession`, and `session_ended` still follows either way.
>
> The exit is fixed by the precedence switch in `drive` (`run_driver.go:419-428`) for
> both ends: a signal gives its own code (130 for SIGINT, 143 for SIGTERM, 129 for
> SIGHUP), whatever the hooks did; with no signal, an output failure gives 1.
> `CancelRoot` has one other call in this file, in the end-bound path of the
> `EndSession` seam (`run_driver.go:799-802`), which runs in the normal end too. When
> that bound runs out with no signal and no output failure, a configured `block`
> `session_end` hook turns the run's own 0 or 1 into 4 (the seam cannot tell whether
> it passed, so it fails closed; `withEndBlock`, lines 508-513), and with no such hook
> the lost `session_ended` makes the close report `ErrEventsDropped`, which turns 0
> into 1 (lines 425-428). 2, 3, 5 and a 4 that came from a denial or the read-only
> state are kept.

Edits, each a dated amendment by addition (the file's own convention; the original
text stays):

- `milestone-8.5-hooks.md:496` (D12, A4) and `:509` (D13, SIGINT item 4) say the lost
  lines are "reported as `ErrEventsDropped`, which the SIGINT path already maps to
  130". Amend: 130 is the signal's own code (143 and 129 for the other two signals),
  not a mapping of the close error. The close error maps to 1, when the code is still
  0, and to nothing on a signal.
- `:529` (Q5) ends "the exit is 130 whenever a signal came (the fallback is only ever
  reached on one)". The second half is wrong: an output failure whose `WaitTurns`
  bound runs out also reaches it, with exit 1, and the end-bound path of the seam
  calls `CancelRoot` with no signal at all. Amend with the rule above, in place of
  that parenthesis.
- `:679` (H41) "exit is 130 on a signal and otherwise follows the precedence of D13
  with Q2 applied" stays true; add "and 1 on an output failure".
- `:673` (H35) says "On the fallback ... the exit is 130". That sentence is about the
  SIGINT case and stays; no edit.
- `m85-d9-headless-design.md` section 2.8, the paragraph at lines 340-351: add the rule
  as a block quotation and correct "130 on any signal" to "the signal's own code".
- The `PROGRESS.md` line 45 clause that the bound path "exits 4" is K5.

#### 2.3.2 K2 to K4, the 5d-p suggestions

- **S-1, `hooks.go:400`.** `internal/doctor/hooks.go:400` is the last line of the
  `resolveExisting` docblock and is about 120 columns wide ("... When nothing can be
  resolved, it returns path."), far longer than the comment lines around it. It is
  the likeliest match. (`internal/app/hooks.go:400` is an ordinary comment line.)
- **S-2, the 1.5 s reasoning.** The nearest match is the comment at
  `cmd/kirsch/run_hooks_signal_test.go:280-288`, which argues "at most about 1.5 s after
  the second signal" (1 s `HookKillGrace` plus the 500 ms runner `WaitDelay`) and then
  sets a 10 s bound. Review 3 (S1) reads the two as overlapping, not adding, so "1.5 s"
  is a loose upper bound rather than "correct". I could not confirm that this is the
  comment the 5d-p review meant.
- **S-3, the whole-seconds guard.** Located (review 3, W2):
  `cmd/kirsch/run_hooks_signal_test.go:258-260`. The comment on `endHookMarkerDelay`
  says it "must be a whole number of seconds", and nothing enforces that: line 266
  builds the shell `sleep` with `int(endHookMarkerDelay/time.Second)`, which truncates.
  (The first draft of this note searched production code and missed it; the matches it
  did find, `internal/tui/hookstatus.go:309` and two provider files, are not it.)

Proposal: **take none of the three in m85-d10.** All three are comments or test
wording in Go files this deliverable does not own (the Owns column names docs only),
and taking them would add product files to a docs-only review. They go to the DEBRIEF's
Deferred Review Items with the locations above. Open question Q8 gives the alternative
(take S-1 as a one-line comment wrap) and why it is not the default.

#### 2.3.3 K5 to K8, `plan/PROGRESS.md` line 45

Line 45 (the m85-d9 entry, dated 2026-12-30) says, in one run-on sentence, that a
`block` hook failing at a normal end "turns the run's own 0 or 1 into 4 (an output
failure stays 1, and a signal gives its own code), and when the end bound runs out the
run exits 4 whenever a `block` `session_end` hook is configured, even if that hook may
have passed (a fail-closed choice, Q2)".

- **W-1 (K5).** The second clause says "exits 4" with no precedence. Replace with: "and
  when the end bound runs out with a `block` `session_end` hook configured, the run's own
  0 or 1 becomes 4, even if that hook may have passed (a fail-closed choice, Q2); 5, 3
  and 2 are kept, and a signal gives its own code".
- **S-1 (K6).** The line says "a hook's `deny` entries now reach `--approve` and count
  toward exit 4". Say whose: "a `session_start` hook's `deny` entries ... (the entries
  that parse apply even when that hook then fails, H46)".
- **S-2 (K7).** Add: "an output failure during `session_start` cuts the start and
  exits 1 (Q7)". Today the line says only that a root cancel gives 1.
- **S-3 (K8).** Add: "a normal end whose barrier never arrives exits 1 (4 with a
  failing `block` `session_end` hook)", which is the case `run_driver.go:222-223` and
  the design's test row at line 478 state.

The wording is mine, from the code and the design; the orchestrator confirms each
against the review text.

#### 2.3.4 K9, the stderr write that can block

Review 3 (C1) found that the first draft put this limit in the wrong place and said it
did not apply to `kirsch run`. Corrected after reading `run_driver.go:357-416`.

**K9 proper (W-A): `kirsch run`, plain mode.** The write W-A describes is in
`drive`, at `cmd/kirsch/run_driver.go:409-416`. In plain mode the progress writer
prints the error event to standard error (`kirsch: error (<kind>): <message>`;
`run_driver.go:357-368`, and `TestDriveEndsWithStderrNobodyReads`,
`run_driver_test.go:834-839`). The driver bounds the progress flush with
`stopProgress(progressFlushBound)`; when the flush did not finish (`!flushed`), it
writes the pending start error to `c.Stderr` with `fmt.Fprintf` and no time limit
(line 416). That is the case "plain run, start block failure, root alive". The text
`doc/hooks.md` will carry:

> In a plain `kirsch run` (no `--json`), Kirsch writes its progress and error lines to
> standard error. If a start error is still waiting when the short flush of those lines
> has run out of time, Kirsch writes it to standard error directly, and that write has
> no time limit. If the reader of standard error has stopped reading (a pipe nobody
> drains), the write blocks and the run does not end. Keep standard error drained.

**The limit is wider than the flush-timeout case (review 3-f, S5).** Every line Kirsch
writes to its own standard error in `kirsch run` is an untimed `fmt.Fprintf`:
`run_driver.go:365` (the start error, when no progress line covers it), 394 (the
barrier-timeout message), 416 (the pending start error), 431 (the close-error line) and
699 (the "event not sent" line). `doc/hooks.md` therefore says the general thing, that
Kirsch's own standard-error lines in `kirsch run` have no time limit and a reader that
stops reading can hold the run, and names the flush-timeout write as one case of it,
not as the only one.

Not claimed: that `--json` avoids it. With `--json` there is no progress writer, and the
driver's own line is written at once to `c.Stderr` (`run_driver.go:364-365`), also with
no time limit. The page says "keep standard error drained" for both modes.

**K9b, a separate limit: the TUI start.** The TUI start passes `os.Stderr` to
`startSessionHooks` (`cmd/kirsch/main.go:1042`). It prints `kirsch: running hook <label>`
for each `session_start` hook (`internal/app/hooks.go:1226-1237`) and, when the start
fails, each warning (`main.go:1106-1110`), all with `fmt.Fprintf` and no deadline. This
is not what review 5b-p W-A described; it is a limit of its own, with the same effect
(a stalled standard error holds the start) and its own evidence above. Default: list it
as its own bullet in "Known limits" under the K9 bullet. The first draft's "lines
printed after the screen closes" is not claimed: I read no such write.

## 3. The field test

### 3.1 Name and place

- Package `hook`, file `internal/hook/doc_fields_test.go` (an in-package test, so it
  can read the unexported `rawSessionStart` and reuse `moduleRoot` from
  `hook_test.go:20`).
- Tests: `TestPayloadFieldsAreDocumented`, `TestResponseFieldsAreDocumented`,
  `TestDocFieldChecker` (the controls), `TestDocFieldsCoverEveryEvent`,
  `TestHooksDocHasOneExample`, `TestHooksDocNamesNoService`.
- `TestPayloadFieldsAreDocumented` is the name the milestone's test plan already uses
  (line 610).

### 3.2 How the doc marks fields

Under `## Payload` and `## Response`, one heading and one table each, the heading text
exact:

```text
### Payload fields: common
### Payload fields: `session_start`
### Payload fields: `patch_applied`
### Payload fields: `command_finished`
### Payload fields: `session_end`
### Response fields: `session_start`
```

Each table has the header `| Field | Type | Present | Meaning |`. A data row starts with
`| ` and a backticked JSON name in the first cell. The type cell is one of `string`,
`integer`, `number`, `boolean`, `array of strings`, `object`. The present cell is
`always` or `sometimes`. A nested object lists its members as further rows with a dotted
name (`models.main`); the object's own row has type `object`.

The parser reads from a heading line to the next line that starts with `#`, and takes
every line that starts with ``| ` ``, skipping the header and separator rows. A prose
mention of a name in backticks is not a row (the same rule as
`key_coverage_test.go`, so a field cannot pass by being named in a paragraph).

### 3.3 What is compared, in both directions, per event

For each of the five tables (common, and the four events) the test builds two sets:

- **Go side (the payload tables).** `reflect` over the Go struct, reading each `json`
  tag: the name, and `omitempty` (present `sometimes`; otherwise `always`). The
  response table does not use this rule; it has its own, below. An embedded struct with no tag
  (`Common`) is flattened into the common set, not the event's own set. A tag of `-` is
  skipped. A struct-typed field (`Models`) gives its own row plus dotted rows for its
  members, recursively. The type word comes from the Go kind: string, bool,
  int and int64 (`integer`), float64 and `*float64` (`number`), `[]string`
  (`array of strings`), struct (`object`); any other kind fails the test with "unmapped
  kind", so a new kind cannot slip through unlabelled.
- **Doc side.** The rows of the table.

The test then fails, naming the event and the field, for each of (the response table
under its own rule, below):

1. a row in the doc with no Go field ("`patch_applied`: `bogus` is documented but the
   Go type has no such field");
2. a Go field with no row in the doc ("`command_finished`: `extra` is in the Go type
   but not documented");
3. a type cell that differs from the Go kind (a retyping, which D4 says is version 2);
4. a present cell that differs from `omitempty`;
5. a missing heading for any of the six tables;
6. a duplicate row.

**The response side has its own presence and type rule** (review 3, C2). The payload
rule above (presence from `omitempty`) cannot be used for the response: `rawSessionStart`
(`internal/hook/response.go:62-65`) is `Context *string` and `Deny []string`, with
tags `json:"context"` and `json:"deny"` and no `omitempty`, and `*string` is not in
the payload kind map. Run through the payload rule both fields would come out `always`,
and `context` would fail as an unmapped kind. The code says otherwise: a hook may print
nothing, which is a success with no response (`response.go:95-99`), and an absent or
null `context` is allowed (the pointer exists to tell absent from empty, line 61). So
the response table is the read side, and its rule is:

- every field of `rawSessionStart` is documented `sometimes` (a hook is never required
  to send any of them), whatever its tag;
- the type word comes from a response kind map of its own: `*string` is `string`,
  `[]string` is `array of strings`; any other kind fails with "unmapped response kind";
- the names still come from the `json` tags, compared in both directions as above, so a
  field added to the wire type must be documented. Documented: `context` as `string`,
  `sometimes`; `deny` as `array of strings`, `sometimes`.
- The page's prose about the read side says (review 3-f, S3) that `context` may be
  `null` or absent (the pointer tells them apart, `response.go:61`, and either reads as
  no context), and that field names match without regard to case (`Context` and `DENY`
  are read as the two fields; `response.go:84-87`), the last of a repeated name winning.

The code is a second function, `responseRows(reflect.Type) []goRow`, beside
`payloadRows`; `compareTable` is shared. The test reads `rawSessionStart`, not the
exported `SessionStartResponse` (no tags, not the wire shape), and says so in a comment.
`TestParseSessionStartCannotLoosen` (`response_test.go:319`) already pins the exported
type at two fields.

Controls that fail if the rule is broken (in `TestDocFieldChecker`, section 3.7):
`responseRows(rawSessionStart)` must equal exactly `{context, string, sometimes}` and
`{deny, array of strings, sometimes}`, so a change that applied the payload rule to it
(`always`, or an unmapped kind) fails here; a doc response table that marks `context`
`always` must give a presence mismatch; and `ParseSessionStart` on empty stdout and on
`{}` must return a nil error, which is the behaviour that makes `sometimes` true.

### 3.4 Events covered

`TestDocFieldsCoverEveryEvent` parses `internal/hook/payload.go` with `go/parser` (the
same technique as `key_coverage_test.go`) for the constants named `Event*`, and asserts
each has an entry in the test's `event -> payload type` table and a `Payload fields:`
heading in the doc. A fifth event constant added with no type or no doc fails it. It
also asserts the response has no table for any event but `session_start` and that the
doc says the other events' stdout is discarded (a fixed sentence the doc must carry,
matched on the phrase "stdout is read only for `session_start`").

### 3.5 Samples

Every fenced `json` block in `doc/hooks.md` must be valid JSON. A block that follows a
`Payload fields: <event>` heading is decoded with `DisallowUnknownFields` into that
event's Go type and must set every field marked `always`; a block under the response
heading decodes into `rawSessionStart`. That keeps the samples, which readers copy, from
drifting from the types. (Q5.)

Presence is checked on the raw keys, not on the decoded struct (review 3, W4): after
decoding into a struct, a key that is missing and a key set to a zero value look the
same, so a check on the struct cannot fail for a zero value. Each payload sample is
therefore also decoded into `map[string]json.RawMessage`, and every field the table
marks `always` must be a key of that map (dotted names, such as `models.main`, are
looked up in the nested map). A response sample is not held to presence: every
response field is `sometimes`. A control in `TestDocFieldChecker` feeds a sample with
a zero-valued `always` field (`"exit_code": 0`) and one with the key missing, and
requires the first to pass and the second to fail.

### 3.6 The other two checks in the file

- `TestHooksDocHasOneExample`: exactly one heading `## Example`, and one fenced `sh`
  block and one fenced `toml` block under it.
- `TestHooksDocNamesNoService`: `doc/hooks.md` and `doc/wiki/Hooks.md` contain none of
  the words `slack`, `github`, `discord`, `jira`, `pagerduty` and the phrase `microsoft
  teams`, each matched on word boundaries and without regard to case, so that an
  ordinary word that merely contains one (a "steams", say) does not fail and a service
  name in any case does (review 3, S5). The list is that of `TestHooksNoServiceNames`
  (`internal/config/hooks_test.go:798`; it was at 689 when this note was first written
  and moved with later commits) with one change (review 3-f, S4): `teams` is an
  ordinary English word ("teams that share a repository"), so the bare word is not
  matched and the service is matched by its two-word name. That test checks Go source,
  where the bare word is safe; this one checks prose. The page also carries no string
  `/Users/`, `/Volumes/` or `/home/`. The repository URL form that other
  docs use is not needed by the hooks page; where the wiki page must link the repository
  it uses a relative link or no link.

### 3.7 Proving each direction fails

The checker is a pure function, `compareTable(event string, doc []docRow, goRows
[]goRow) []string`, so it can be broken without touching the repository.
`TestDocFieldChecker` is the permanent control and runs on every `go test`:

- the doc table with one row removed gives one "in the Go type but not documented";
- the doc table with one extra row gives one "documented but not in the Go type";
- one type cell changed gives a type mismatch; one present cell changed gives a
  presence mismatch;
- the unmodified rows give nothing (so the controls cannot pass vacuously);
- the real doc text with a heading removed in memory gives "missing heading";
- the real doc text read through the real parser gives at least the field count of the
  Go types (a floor, so a parser that finds nothing cannot pass).

Then the builder breaks each direction **once, on the real files**, and pastes the
failing output and the green re-run in the step report:

1. Add the row `| `bogus` | string | always | x |` to the `patch_applied` table of
   `doc/hooks.md`. Expect `TestPayloadFieldsAreDocumented/patch_applied` to fail.
   Revert.
2. Add `Extra string `json:"extra"`` to `CommandFinished` in `payload.go`. Expect
   `command_finished` to fail. Revert.
3. Add a field to `rawSessionStart`. Expect `TestResponseFieldsAreDocumented` to fail.
   Revert.
4. Change `exit_code` from `integer` to `string` in the doc. Expect a type failure.
   Revert.

`git diff` after the four reverts shows only the intended files.

## 4. TOML examples and the keys

### 4.1 `doc/hooks.md`

`TestDocExamples_LoadWithoutWarnings` (`internal/config/doc_examples_test.go:250`) reads
a fixed list of pages. `doc/hooks.md` is not on it. It is added as
`{"doc/hooks.md", false, 2}`: the whole page, at least two blocks (the global example
and a project example). Every `toml` block in the page then needs a first line
`# ~/.config/kirsch/config.toml` or `# <workspace>/.kirsch/config.toml`, is loaded
through `Load` in that layer, and must load with no warning and no error. A block that
shows a wrong config on purpose carries `# invalid example` and holds one bad value.
Non-TOML blocks use `sh`, `json` or `text` fences, which the extractor ignores.

The project block sits in "Project hooks and trust" and is introduced as a
configuration snippet ("a project file holds the same table"), not as a second example
(review 3, S4); `TestHooksDocHasOneExample` counts only the `## Example` section, and
the page's prose never calls the snippet an example.

**The `# needs trust` check (review 3, W5).** The first draft said the loaded block,
untrusted, "gives only warnings that name `kirsch trust`". That check would pass on
nothing: `Load` drops `WarnHookNotTrusted` (`internal/config/config.go:736-740`),
`loadDocBlock` never calls `ResolveHooks` (`doc_examples_test.go:114-143`), and
`HookEntries(true)` lists untrusted hooks as well (`hooks.go:399-404`). The project
block carries `# needs trust` as its second line, and the new test
`TestHooksPageProjectBlockNeedsTrust` (in `internal/config/hooks_test.go`) does this for
every such block: load it in the project layer, then assert that `ResolveHooks(false)`
returns a `WarnHookNotTrusted` warning whose text names `kirsch trust` and leaves no
applied hook, and that `ResolveHooks(true)` returns no such warning and applies the
hook. The second half is the control: a block that is not subject to trust would fail
the first half.

**What "applies the hook" is read from (review 3-f, W3).** `HookEntries(true)` sets
`Taken` from its own `trusted` argument whatever `ResolveHooks` did
(`internal/config/hooks.go:432-438`), so an assertion on `HookEntries` cannot fail when
the gate breaks. The assertions are on `cfg.Hooks`, the list `ResolveHooks` sets
(`hooks.go:380-381`): after `ResolveHooks(false)` it holds none of the project block's
hooks, after `ResolveHooks(true)` it holds each of them.

### 4.2 The wiki page

`doc/wiki/Hooks.md` (section 8) is added as `{"doc/wiki/Hooks.md", false, 1}`.

### 4.3 `doc/configuration.md` and `key_coverage_test.go`

`documentedKeys` (`key_coverage_test.go:51`) already unwraps a slice section, so the
`### [[hooks]]` heading and the rows `hooks.name`, `hooks.event`, `hooks.run`,
`hooks.timeout` and `hooks.on_error` are required, and `hooks.source` and `hooks.file`
(tag `-`) are required absent (`TestKeyCoverage_DerivedListsAreSane`, lines 181-194).
Both tests pass today and need no change. `doc/configuration.md`'s own `[[hooks]]`
example is checked by `TestHooksDocExampleLoads`, not by `doc_examples_test.go` (which
reads only its "Common setups" section). So no existing test covers a new file, which
is why 4.1 adds `doc/hooks.md` explicitly.

One extra check, in `internal/config/hooks_test.go`:
`TestHooksPageExamplesYieldHooks` loads every `toml` block of `doc/hooks.md` and asserts
`HookEntries(true)` holds at least one hook for each, so a block that loads clean
because it is empty cannot pass. `TestHooksPageProjectBlockNeedsTrust` (4.1) sits beside
it.

## 5. SECURITY.md

Four additions, no existing sentence removed:

1. **Threat model**, list of controls: one bullet, "Hooks run only commands you
   configured." A global hook runs. A project hook runs only after `kirsch trust` has
   recorded the project's covered files exactly. A hook can only tighten policy (a deny
   entry, a block of context, a read-only state).
2. **Known limits**, bullet "Hooks run with your privileges and see your diffs and
   commands." A hook is an ordinary process of your account, started with no sandbox.
   `patch_applied` hooks receive the whole diff (up to 1 MiB) and the file names;
   `command_finished` hooks receive the command line; every hook receives your user
   name, host name and the repository path. A hook can write anywhere your account can
   and can send what it receives anywhere.
3. **Known limits**, bullet "The hook environment is filtered by name." The same
   plain-words statement as the existing "Environment filtering works on names" bullet,
   for hooks: a hook gets the whole environment minus the endpoints' key variables, the
   names ending `_TOKEN`, `_KEY`, `_SECRET`, `_APIKEY`, `_PASSWORD` or `_CREDENTIALS`,
   names containing `_API_KEY`, names starting `AWS_` and names starting `KIRSCH_`,
   compared without regard to case. A secret in a variable with any other name (a
   database URL with a password in it, say) still reaches every hook. Read your hook's
   credentials from a file, not from the environment. (The command filter is
   case-sensitive and narrower; the hook filter is its own, D11.)
4. **Known limits**, bullet "Trust covers a project hook's text, not the file it
   runs." A hook such as `["./tools/notify"]` runs a file in the repository. An edit to
   that file after `kirsch trust` is not an edit to the covered set. `kirsch doctor`
   warns (`trust does not cover that file`). The standing limit of amendment 116 (7)
   and 122 part 5.

Two clauses in existing text: SEC4, the debug-log bullet gains "At debug level the log
holds the standard error of every hook run, failed or not, up to 16 KiB"
(`internal/app/hooks.go:1553-1554` logs `"stderr", string(res.Stderr)` after every run;
the first draft wrongly said only a failing hook is logged); SEC5, the stderr-write
limit of K9 gets one bullet or a clause of bullet 2 (the orchestrator's choice; the
default is one short bullet, "Kirsch's own stderr write can block"). It names the plain
`kirsch run` start-error write (K9, `run_driver.go:409-416`) and, as its own clause,
the TUI start's status writes (K9b); it never says the limit does not apply to
`kirsch run`.

SEC6 (review 3, W8): the "Threat model" section must itself carry, or cross-refer by
name to the Known-limits bullets that carry, row 40's three statements: hooks run with
the user's privileges; they receive diffs and command lines; and they still get secrets
the scrub does not name. The controls bullet (1 above) says so in one sentence of its
own and points at bullets 2 and 3, so that a reader of the Threat model alone meets
all three. R3's grep at build covers the Threat model section as well as Known limits.

## 6. CHANGELOG

### 6.1 Where the entries go

On `e470d0d` the top is `## [Unreleased]` (one `### Changed` bullet, the `0.3.1-dev`
version) and then `## [0.3.0] — 2026-12-24`. There is no `0.4.0` section, and the file
follows Keep a Changelog, which has one `## [Unreleased]` section. The first draft of
this note planned a second unreleased section, `## [0.4.0] — unreleased`, on the
strength of an earlier m8-d5 commit; review 3 (W1) reports that the m8-d5 branch now
puts its entry under `[Unreleased]` → `### Added`. I did not re-read that branch; the
default follows the review.

**Default (Q3): the M8.5 entries go under the existing `## [Unreleased]`, in `### Added`,
`### Changed` and `### Security`, in Keep a Changelog order.** `[Unreleased]` already
holds a `### Changed` bullet (the `0.3.1-dev` version); the new `### Changed` bullets
are added to that subsection, after it, and `### Added` and `### Security` are added
as new subsections in that order (`Added`, `Changed`, `Security`, so `### Added` goes
above the existing `### Changed`). At merge the m8-d5 `### Added` entry and these
bullets share one subsection: the reconcile is to keep one heading and put both sets
of bullets under it. **`[0.3.0]` and everything below it is not touched.** No
`## [0.4.0]` heading is written.

**Open item: who renames `[Unreleased]` (review 3-f, W1).** An earlier line of this note
gave the rename to m85-d11. The plan gives it to no one: the m85-d11 row
(`plan/milestones/milestone-8.5-hooks.md:41`, "Acceptance and joint tag") and the m8-d12
row (`plan/milestones/milestone-8.md:44`, "Acceptance and tag") say nothing about the
CHANGELOG. The rename of `## [Unreleased]` to `## [0.4.0] — <date>` is therefore an
open item for whichever step makes the joint `v0.4.0` tag. This deliverable does not do
it, and the DEBRIEF lists it.

### 6.2 The M8.5 lines that are missing

The CHANGELOG has no hooks line at all (a search for "hook" finds only two uses of
"git hook"). Checked one by one:

| Deliverable | What a user can see | CHANGELOG line today | Planned bullet |
| --- | --- | --- | --- |
| m85-d1 | `[[hooks]]` config with five keys; strict validation at start; a project file's list recorded and not applied | none | Added: "Hooks: `[[hooks]]`" (the headline bullet; links `doc/hooks.md` and `doc/configuration.md`) |
| m85-d2 | the runner: argv with no shell, working directory `repo_root`, timeout and process-group kill, stdout capped at 64 KiB and stderr at 16 KiB, scrubbed environment plus `KIRSCH_EVENT` and `KIRSCH_SESSION_ID` | none | folded into the headline bullet; the scrub also gets a `### Security` bullet |
| m85-d3 | `hook_ran` and `read_only` lines in the session file; a file that holds only hook lines is kept, `index.json` is restored, and `kirsch resume` still opens the last session with turns | none | Added: "Session record" bullet; Changed: "a session file that holds only hook lines is kept" |
| m85-d4 | `patch_applied`, `command_finished` and `session_end` events with the payload; the six `session_end` reasons; a hook's running status; a quit kills a running hook | none | Added: "Hook events and payloads" |
| m85-d5 | `session_start` context (labelled block, 16 KiB cap, per-run nonce) and `deny` entries; `/hooks`; the context-added card | none | Added: "`session_start` context and deny" and "`/hooks`" |
| m85-d6 | `warn` and `block`; read-only state; `/new` fires `session_end` and `session_start`; a refused `/new` ends the process with exit 1; `QuitReason` `refused` | none | Added: "Failure: warn, block, read-only"; Changed: "`/new` runs hooks" |
| m85-d7 | project hooks ignored until `kirsch trust`; the not-trusted notice counts hooks; `kirsch trust` lists each hook's argv | none | Added: "Project hooks and trust" |
| m85-d8 | `kirsch doctor` lists hooks and runs none | none | Added: "Doctor lists hooks" |
| m85-d9 | in `kirsch run`: blocked start exits 4 with no model call; read-only run exits 4; a `block` `session_end` failure turns 0 or 1 into 4; `session_end` on SIGINT with reason `cancel`; the context notice carries no text | none | Added: "Hooks in `kirsch run`" (names the `kirsch run` bullet of m8-d2 without linking it; see Q7) |

Not M8.5 and not this branch's to write: the m8-d1 to m8-d6 lines (`kirsch run`,
`--json`, the policy file, shadow mode, `/undo`, `--worktree`). They belong to Lane A's
missions; m8-d5's is the only one on any branch I could read.

### 6.3 The breaking-change line

For `### Changed`. Wording that matches the code and v0.3.0:

> **Breaking: the old `[hooks]` table is refused; hooks are `[[hooks]]` tables.** No
> release ever ran the old table's keys (`post_patch`, `stop`): v0.3.0 ignored the
> `[hooks]` table with a warning. A global config that still has a
> `[hooks]` table now stops Kirsch at start with `hooks: want an array of tables
> ([[hooks]]), not a single table`; in a project file the same mistake ignores that
> file's hooks with a warning and the start goes on. Write one `[[hooks]]` table per
> hook; see [`doc/hooks.md`](doc/hooks.md). Milestone 8.5, m85-d1.

The first draft said v0.3.0 "reported `[hooks]` as an unknown key and ignored it" for
every file. Review 3 (W9) and `git show v0.3.0:internal/config/config.go` give two
cases: a global file's unknown key got `WarnUnknownKey` (line 796-797), and a project
file's unknown table got `WarnProjectIgnored` (lines 1038-1043). The sentence is
reworded to "v0.3.0 ignored it with a warning", which is true of both, and the
builder may name the two warnings if the line stays short.

Checked against: `internal/config/hooks.go:117` (the error text),
`TestHooksOldTableRefusedInProject` (the project case), and v0.3.0's
`internal/config/config.go` (global: `WarnUnknownKey`, lines 796-797; project:
`WarnProjectIgnored`, lines 1038-1043). The pre-release
build plan named a `[hooks]` table, so some operator may have written one; that is why
the line is a breaking change although the table never did anything.

### 6.4 The other Changed and Security bullets

- Changed: "`/new` now runs `session_end` and `session_start` hooks when hooks are
  configured" (no change with no hooks).
- Changed: "a session file that holds only hook lines is kept" (with hooks configured
  only).
- Security: "Hooks receive the environment minus the names the scrub filters, by name
  only" (the plain-words statement of D11; links `SECURITY.md`).

## 7. The one generic example

Nothing names a product or a service. It records each applied patch, which is what the
operator's own acceptance list uses. It never gives the payload to a shell.

````text
## Example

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
````

The page also says (review 3, S3) that the log holds whole diffs, which the model wrote
and which may contain secrets, and that the log file's permissions follow the user's
umask: the example does not set them, and a reader who needs a private log runs
`umask 077` first or creates the file with the mode they want.

The page explains that `run` is an argument list and not a shell line, that
`record-patch` must be an executable on `PATH` (or a path with a `/`), and what the
`warn` default does. The response shape of `session_start` (`context`, `deny`) is shown
once, under "Response fields", as a schema sample and not as a second example; Q6.

## 8. `doc/` and the wiki

- `doc/hooks.md` (new): the sections named in 2.2, in this order: What a hook is;
  Configuring a hook; Events (when each fires, the order, the six `session_end`
  reasons, `/new`); What a hook receives (working directory, argv, environment, the
  scrub in plain words); Payload fields (five tables, samples); Response fields (one
  table, the context block, the caps, `deny`); How a hook can only tighten; When a hook
  fails (`warn`, `block`, read-only, timeouts, caps, stderr text, exit codes); Project
  hooks and trust; What you see (`/hooks`, status segments, doctor, the session file);
  Hooks in `kirsch run` (exit table of 2.3.1, X2); Security notes (S1 to S11); Known
  limits (SIGHUP, the lost notice at quit, the untimed start-error write in a plain
  `kirsch run`, K9, and the untimed stderr writes of the TUI start, K9b, as a separate
  bullet); Example.
- `doc/README.md`: one row for `hooks.md` (Q1).
- `doc/configuration.md`: one sentence in the `[[hooks]]` section linking
  `hooks.md`.
- `doc/usage.md`: a `/hooks` row in the slash-command table, saying it exists only when
  a hook is configured (Q1).
- `doc/wiki/Hooks.md` (new): a short page. What a hook is, the example of section 7,
  the three safety rules in plain words (project hooks need trust; a hook can only
  tighten; treat the payload as untrusted), and a pointer to `doc/hooks.md`. Plus a row
  in `doc/wiki/Home.md`'s page table and a line in the Configuration page's "Where to go
  next". `Home.md`'s "Current release" paragraph is not touched: the release text is
  m85-d11's.
- **Publishing the wiki is the operator's, not this branch's.** The wiki is a separate
  repository that agents cannot push to (`plan/PROGRESS.md` line 50 records the same
  for earlier pages). This branch changes `doc/wiki/` and says in its report that the
  pages need re-publishing; it never touches the wiki repository.

## 9. Open questions, with the default taken

All defaults are the stricter or smaller choice and are the orchestrator's, not the
operator's.

| ID | Question | Default taken |
| --- | --- | --- |
| Q1 | (A scope extension already recorded in `plan/PROGRESS.md` as an accepted scope deviation; review 3 S2.) The Owns column of row 40 does not list `doc/README.md` or `doc/usage.md`, but `doc/hooks.md` would be unlisted in the doc index and `/hooks` undocumented in the slash-command table | Add one row to each, docs only. A doc nobody can find, and a command with no entry, are the failure "nothing ships undocumented" names. The orchestrator may strike either row. |
| Q2 | The README out-of-scope list does not name hooks (it never did), but the *Documentation* clause says "hooks are in scope" and the README never mentions hooks. Edit it? | No edit (the restrictive default). The row 40 Done-when clause holds as written; the "hooks are in scope" clause is not met and is an **operator item**, listed in the DEBRIEF, with a one-line README addition as the option. Not touched: the stale "Multiple wire formats" entry in that list (out of scope for hooks). |
| Q3 | Which CHANGELOG heading? | The existing `## [Unreleased]`, under `### Added` / `### Changed` / `### Security` (6.1, after review 3 W1); no `## [0.4.0]` heading; `[0.3.0]` untouched. |
| Q4 | Does the field test check types and presence as well as names? | Yes. A retyped field is version 2 (D4); a test that ignores it lets a retype through. |
| Q5 | Are the JSON samples in `doc/hooks.md` checked? | Yes (3.5). Readers copy them. |
| Q6 | One example, or one per event? | Exactly one (the row says so). The response shape is a schema sample under "Response fields". |
| Q7 | Does `doc/hooks.md` link a `kirsch run` page? | No link. `doc/usage.md` has no `kirsch run` section on this branch; the page describes the hook behaviour itself. A link is added at merge if a page lands. |
| Q8 | Take the 5d-p suggestions (K2 to K4)? | No; defer all three to the DEBRIEF (2.3.2). Taking S-1 would be a one-line comment wrap in `internal/doctor/hooks.go`, a product file this docs deliverable does not own; S-3 is a test-file comment (2.3.2). If the operator wants S-1, it is a two-minute polish step, with its review. |
| Q9 | The `PROGRESS.md` line 45 wording for K5 to K8 | As in 2.3.3, from the code and design; to be confirmed against the review text. |
| Q10 | What write does K9 mean? | The start-error write in a plain `kirsch run`, `run_driver.go:409-416` (2.3.4, after review 3 C1). The TUI start's stderr writes are a separate limit, K9b, listed on their own. |
| Q11 | Add `doc/wiki/Hooks.md` and wire it into the doc-example test? | Yes. It is under `doc/wiki/`, which the Owns column names. |
| Q12 | Does the field test read `rawSessionStart` (unexported)? | Yes, in-package. The alternative, exporting a tagged type for the test, would change a public surface. |
| Q13 | `kirsch-plan.md` amendment 122 part 7 lists the places m85-d1 to d9 amend but does not name docs, and its part 8 says "H1 to H45" where H46 exists. Edit? | No. The file is not in the Owns column and neither point affects the docs. Recorded for the DEBRIEF. |

## 10. Build steps for step 4

Three coding steps, each followed by its own review; each is a size one reviewer can
read. No step edits Go product code. The only Go files are tests.

**Step 4a: the field test and the reference half of `doc/hooks.md`.**
Files: `internal/hook/doc_fields_test.go` (new), `doc/hooks.md` (new: What a hook is,
Configuring, Events, What a hook receives, Payload fields, Response fields, How a hook
can only tighten, Example), `internal/config/doc_examples_test.go` (one list entry),
`internal/config/hooks_test.go` (`TestHooksPageExamplesYieldHooks`), `doc/README.md`
(one row). Gate: `go test ./internal/hook/ ./internal/config/`, the four break-once
proofs of 3.7 pasted, then `npm run check`.

**Step 4b: the failure, security and known-limits half of `doc/hooks.md`, SECURITY.md
and the cross-links.**
Files: `doc/hooks.md` (When a hook fails, the rest of Project hooks and trust, What you
see, Hooks in `kirsch run` with the K1 exit table and X2, Security notes S1 to S11, Known
limits with K9), `SECURITY.md` (section 5), `doc/configuration.md` (one sentence, and
line 925 per C1b), `doc/usage.md` (the `/hooks` row). Step 4a already wrote the first
part of "Project hooks and trust" (the trust rule and the project snippet that
`TestHooksPageProjectBlockNeedsTrust` loads), so step 4b only extends that section.
Gate: the field tests still pass (the page grows around the tables), greps for R3 and
the S-clauses, `npm run check`.

**Step 4c: CHANGELOG, wiki, plan text.**
Files: `CHANGELOG.md` (section 6), `doc/wiki/Hooks.md`, `doc/wiki/Home.md`,
`doc/wiki/Configuration.md`, `internal/config/doc_examples_test.go` (the list entry for the wiki page),
`plan/milestones/milestone-8.5-hooks.md` (the dated amendments of 2.3.1 at lines 496,
509, 529 and 679), `plan/milestones/m85-d9-headless-design.md` section 2.8,
`plan/PROGRESS.md` (line 45 per 2.3.3, and a new m85-d10 line in the repository's
format: done, folded into the integration branch, not yet on main, no master-checklist
tick). Gate: greps for K1, K5 to K8 and R5/R6, `npm run check`.

Order matters: 4a first, because the test needs the tables; 4c last, because the
amendments cite what 4a and 4b wrote. After 4c the DEBRIEF's Deferred Review Items
carry K2 to K4, Q13, and any warning the three reviews leave.

## 11. Risks

- The brief quotes the review items (5d-p, 7-p, 5b-p) but the reviews are not on this
  branch. K2 to K4 and K6 to K10 rest on my reading of the code at the places named;
  S-3 is located in a test file (2.3.2).
- A new `toml` block anywhere in `doc/hooks.md` or the wiki page without a layer
  comment fails `TestDocExamples_LoadWithoutWarnings` by design; the builder uses
  `sh`, `json` and `text` fences for everything else.
- The merge with m8-d5 can conflict in `CHANGELOG.md`, as both add bullets under
  `[Unreleased]` → `### Added` (6.1). The reconcile is mechanical (one heading, both
  sets of bullets) but is the operator's or the integration branch's to do.
- `doc/hooks.md` states exit codes and bounds (66 s, 2 s, 1 s, 16 KiB, 1 MiB, 64
  entries) that live in Go constants; only the field names are test-checked. Each such
  number is checked by the reviewer against its constant, and the builder lists the
  constant next to the number in the step report.

## 12. Revision 2026-12-30 (review 3)

Fix round 1 of 2, answering the `code-reviewer` review of commit 78969b8. Line numbers
are those of this file after Revision 2 below (review 3-f, S1: the first list gave the
numbers of an earlier state of the file, and they had drifted).

- C1 (K9 on the wrong path): 2.3.4 (lines 231-272) rewritten with the `kirsch run`
  write at `run_driver.go:409-416` as K9 and the TUI start as a separate K9b; table rows
  K9 and K9b (118-119); SEC5 clause (540-545); section 8 Known limits (691-695);
  Q10 (728).
- C2 (response field rule): the response table's own presence and type rule, its
  function and its controls, at 339-372; the payload rule is limited to payload tables
  in 3.3 (312-337).
- W1 (second unreleased section): 6.1 (556-583), R6 row (56), Q3 (721), risks.
- W2 (K4 location): 2.3.2 (194-200) and the K4 row (113).
- W3 (K1 exactly): 2.3.1 (128-181) and the `:529` amendment text.
- W4 (key presence): 3.5 (384-401).
- W5 (`# needs trust`): 4.1 (451-485) and the test in 4.3.
- W6 (debug log): section 5 SEC4 (537-540) and the X5 row (102).
- W7 (`doc/configuration.md:925`): row C1b (84) and step 4b.
- W8 (Threat model section): SEC6 (547-552).
- W9 (v0.3.0 behaviour): 6.3 (605-630) and the quoted line.
- W10 (README): R5 (55), RM1 (89), Q2 (720).
- S1 (K3): 2.3.2, the S-2 bullet (188-193). S2 (Q1): Q1 row (719). S3 (log holds
  diffs): section 7 (673-677). S4 (project block is a snippet): 4.1 (461-466). S5 (word
  boundaries): 3.6 (402-418).

## Revision 2 (review 3-f)

The review of the revision above, APPROVED with three warnings and five suggestions.
Not a fix round. Line numbers are those of this file as committed with this revision.

- W1 (who renames `[Unreleased]`): 6.1, "Open item" paragraph (576-583). The note no
  longer gives the rename to m85-d11; it is an open item for whichever step makes the
  joint `v0.4.0` tag, and says that neither plan row names it.
- W2 (K1, two missed branches): 2.3.1 (128-160). `startCut` leaves out `EndSession`
  (`run_driver.go:548-550`); a signal or output failure reaches `endInterrupted` only
  when it comes before the branch at `run_driver.go:402-406`, and one that arrives
  during `endNormally` stays on that path, where only the precedence switch applies.
  The exit codes are unchanged.
- W3 (`TestHooksPageProjectBlockNeedsTrust`, second half cannot fail): 4.1 (480-486).
  The assertions are on `cfg.Hooks`, not on `HookEntries`.
- S1 (section 12 line numbers): section 12 above, renumbered.
- S2 (TUI exit for row C1b): the C1b row (84).
- S3 (`context` null or absent; names match without case): 3.3 (356-359).
- S4 (`teams` is an English word): 3.6 (407-418). The match is on `microsoft teams`.
- S5 (K9 is wider than the flush timeout): 2.3.4 (252-260).
