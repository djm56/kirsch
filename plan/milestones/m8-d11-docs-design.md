# m8-d11: Docs, design

Status: draft for review. No Go code and no user doc is written by this document. The build implements it as three coding steps, build A (the schema generator and its test), build B (`doc/headless.md` and its tests) and build C (`doc/sessions.md`, the edits to other pages, the CHANGELOG and the plan text), section 9, each followed by its own review. Revised after review 3 and review 3-r (section 12 lists what each finding changed).

Done-when, from `milestone-8.md:43` (m8-d11):

> Event schema section generated from the Go types by a `scripts/` script and checked by a test; a 30-line Bishop driver example

The row's "Owns" column is `doc/headless.md` (new), `doc/configuration.md`, `doc/usage.md` and `CHANGELOG.md`. The row also carries two notes that bind this deliverable: m8-d8 (`jsonfe.Types` holds a `nudge` type with three fields; the generated schema must list it; `doc/usage.md` "Verify before done" states it in a short paragraph to fold in) and m8-d9 (`git_commit` adds no event type, a commit travels as `approval_requested` with `kind` `"commit"`; the approval file's `commit` key, with its `--worktree` condition, belongs in `doc/headless.md`, since no page documents the approval file yet; `doc/usage.md` "Committing" states it in a short paragraph to fold in).

Decisions already made that bind this note:

- **Operator instruction of 2026-12-29** (mission brief): each open question takes the restrictive choice and is listed (section 10), one integration PR, build only after this note is reviewed.
- **The code wins** over plan text, ADRs and earlier docs. Every claim below was read in the code of this branch (head `0eb7dfc`); where the code and the plan text differ, section 0 says so.
- **No product, harness or service is named** in code, text or tests (the rule of `m8-d8-verify-nudge-design.md` section 6, last-but-one bullet, and of `internal/hook/doc_fields_test.go:1059-1072` for the hooks page). The milestone row says "Bishop driver"; the page says "a driver" (Q6).
- **Agents in this harness run `go test`, `go vet`, and one shell entry point, `bash scripts/ci.sh security|lint`; they run no other script and no interpreter, and not `npm run check`** (`package.json:7`, `:33-35`: it runs `fmt:check`, `lint`, `screens` through `scripts/go-tool.sh` and `python3`). The generator is therefore a Go program whose work is done by a function a `go test` can call (section 2). The operator runs `npm run check` (section 9).
- **The deferred m8-d11 doc work is delivered here** (orchestrator's direction, review 3, W1): `doc/sessions.md`, the `/undo` prose, the shadow-mode page section and the denial-count note (section 5.1). Each was named for m8-d11 by an earlier design and no other deliverable writes it.

Citations name the file and line at the head of the mission worktree (`0eb7dfc`). A merge may move a line. Nothing was run to write this note.

**Mission filter** (`milestone-8.md:8`):

- *Approval-first.* The docs change no approval rule. The approval file's behaviour is written down as the code has it (section 4), not widened.
- *Patch-only editing.* The model gains no tool and is told nothing. The deliverable is documents, a generator and tests.
- *Local-first.* No network, no new dependency (`go.mod` unchanged: the generator uses `go/parser`, `go/ast`, `reflect` and `encoding/json` only).
- *Tool output as data.* The schema page says which fields hold text a model, a tool or a repository wrote (from the doc comments, section 1.3), and the driver example treats every field as data.

## 0. What the code does today

- **What `kirsch run --json` writes to standard output.** With `--json` the sink is standard output itself and the observer reads the same events (`cmd/kirsch/run.go:474-484`), so standard output carries only the event stream, one JSON object per line (`run.go:12-19`). Every line is `{"type":...,"seq":...,"data":{...}}` (`internal/jsonfe/jsonfe.go:1-26`, built by `frame`, `:251-261`). There is **no other kind of line on standard output**: the final report of the plain form goes to a separate sink and is written only without `--json` (`run.go:523-535`, `emitReportWith` `:585-609`), and every failure before the session starts goes to standard error (`failRun`, `run.go:613-616`; `interruptedStart` with `--json` returns a code and writes nothing, `cmd/kirsch/worktree.go:279-285`; `usage.md:177-181` says the same for a stopped create). So "the other stdout lines outside `Types`" is the empty set, and the page says so: a run that fails before `session_started` leaves standard output empty and the exit code is the whole result.
- **What is outside `Types`.** Three event types are never written (`NotEmitted`: `ThinkingDelta`, `Budget`, `AgentChanged`, `jsonfe.go:127-131`), and one is input only (`Consumed`: `AssistantTextDelta`, feeding the `text` coalescer, `:136-138`). `TestEveryEventIsInTypes` (`jsonfe_test.go:879-953`) fails when an exported struct of `internal/event` is in none of the three lists or in two. `TypeEntry.Omit` lists Go fields the line never carries; only one entry uses it, `context_added` without `Lines` (`jsonfe.go:115`).
- **`Types` holds 26 entries** (`jsonfe.go:90-122`), in this order: `session_started`, `session_ended`, `text`, `tool_started`, `tool_target`, `tool_output`, `tool_completed`, `approval_requested`, `approval_denied`, `approval_granted`, `notice`, `warning`, `error`, `turn_error`, `turn_complete`, `turn_cancelled`, `usage`, `session_usage`, `model_changed`, `compacting`, `compacted`, `activity`, `context_added`, `read_only`, `patch_proposed`, `nudge`. The count is taken from `Types` by the test, not from this note, so a twenty-seventh added later is listed without anyone editing a number (section 8, test 3). The wire name is not the snake_case of the Go name in four cases (`text` is `AssistantText`, `tool_output` is `CommandOutputChunk`, `warning` is `StatusWarning`, `compacted` is `SessionCompacted`), so the page shows both.
- **Each line's `data` is the event struct encoded by `encoding/json`**, with every string cleaned by `textsafe.Scrub`, nil slices written `[]` and not `null`, HTML escaping off (`encodeEvent`, `:231-248`; `scrubValue`, `:185-216`). The JSON names are the struct tags of `internal/event` (`event.go:1-14`: "The tags are snake_case and are the contract: adding a field is not breaking"). The field kinds in the structs are `string`, `int`, `int64`, `float64` (`SessionUsage.CostUSD`, `event.go:184`), `bool`, `[]string`, one `*WorktreeInfo` (`event.go:316`) and one `time.Duration` (`ToolCompleted.Elapsed`, tag `elapsed_ns`, `event.go:59`), which `encoding/json` writes as an integer of nanoseconds. `omitempty` is used once: `SessionStarted.Worktree` (`event.go:316`). Four types have no fields (`TurnComplete`, `TurnCancelled`, `Compacting`, `SessionCompacted`, `event.go:219`, `:248`, `:253`, `:257`) and write `"data":{}`.
- **Where the words are.** Every event type has a doc comment that starts with its Go name and says what the event means and when it is sent (`event.go`, `status.go`; pinned by `TestDocBlocksStartWithTheName`, `event_test.go:272-310`). **Field-level comments exist on two fields only**, `SessionStarted.Shadow` and `SessionStarted.Worktree` (`event.go:309-316`); `status.go` has none. The prose describes fields by their Go names (`ID`, `ErrorKind`, `Elapsed`), not their JSON names. `TypeEntry` carries no text (`jsonfe.go:78-85`). So the descriptions live in the type doc comments and nowhere else.
- **A consumer's job is read-only.** `jsonfe` "reads nothing" (`jsonfe.go:1-9`, enforced by `TestNoOSOrBufioImport`, `jsonfe_test.go:957`): a driver has no channel to answer an approval; the approval file is the only answer (section 4).
- **Exit codes and `session_ended.status`.** `exitDone 0`, `exitFailure 1`, `exitMaxTurns 2`, `exitBudget 3`, `exitDenied 4`, `exitProvider 5`, `exitSIGHUP 129`, `exitInterrupted 130`, `exitSIGTERM 143` (`cmd/kirsch/run_observe.go:23-33`), and the status words `done`, `max_turns`, `budget`, `denied`, `provider_error`, `error`, `interrupted` (`:36-44`), mapped by `statusFor` (`:401-418`; every unlisted code is `error`). The precedence is `exitCodeFor` (`:383-398`) and, ahead of it, a signal and an output failure (`run_driver.go:440-450`, `:495-531`). The help text lists the same codes (`run.go:112-122`).
- **What the driver writes, in order.** `session_started` first (`run_driver.go:356`), then the start notices (`Announce`, `:156-158`, `:705-706`), then the turn, then `session_ended` last (`:508`, `:576`; nothing is written after it, `jsonfe.go:24-25`). A stream can also end with no `session_ended` (an output failure: the frontend latches and the run exits 1, `jsonfe.go:14-18`, `run.go:21-24`).
- **Standard error is not a contract.** The plain form is "not a stable format" (`run.go:17-19`); with `--json` standard error holds `kirsch: approval file <path>` (`run.go:406`), `kirsch run: <error>` for a failed start (`:613-616`) and the worktree's absolute path (`usage.md:167`). The page lists these as examples and calls the format unstable.
- **No page documents `kirsch run`.** `doc/usage.md` says of `run` only what bears on `--worktree` (`:94-181`), the verify note (`:624-676`) and the commit approval (`:1929-1944`); `doc/hooks.md:588-640` covers `kirsch run` for hooks. A search of `doc/usage.md`, `doc/configuration.md`, `doc/how-it-works.md` and both READMEs for `--approve`, `--shadow`, `headless` and `approval file` finds only those lines. `README.md:66` still reads "non-interactive `kirsch run` later".
- **No config key is specific to a run.** `internal/config` has no `headless` key (a search of `internal/config` finds none). A run reads the ordinary keys `session.max_cost_usd` (`--budget-usd` overrides it, `config.go:377-381`, `:1481-1494`), `agent.max_tool_rounds` (`--max-turns` replaces it, `run.go:76-79`, `:554-556`), `provider.offline` (`--offline`, `config.go:106-111`, `:1457-1458`), `[[hooks]]` and `[verify] test_command`.

## 1. The schema section: what it lists, and from where

### 1.1 The source of truth

The schema is generated from `jsonfe.Types` and the structs it names, by reflection, so that the page cannot list a type that is not written or omit one that is. `Types` is the generator's input by its own docblock (`jsonfe.go:87-89`, "It is also the schema generator's input (m8-d11)").

### 1.2 What is listed, per type

For each `Types` entry, in `Types` order (Q18):

- the `type` name and the Go type (`event.SessionStarted`), as a heading;
- the description: the type's doc comment (1.3);
- a table with one row per field that the line carries, **in struct order**, with these columns (Q2):

| Column | Value | Source |
| --- | --- | --- |
| Field | the JSON name, in a code span | the `json` tag's name; a field with no tag name, or with `-`, makes the generator fail (as `jsonField` does, `internal/hook/doc_fields_test.go:92-115`) |
| Go field | the Go name, in a code span | the struct field, because the doc comment speaks of `ErrorKind` and the wire says `error_kind` |
| Type | `string`, `integer`, `number`, `boolean`, `array of strings`, `object` | the Go kind: string; int, int64 and `time.Duration` (an integer of nanoseconds, the name `elapsed_ns` says so); float64 (`number`); bool; `[]string`; a struct or a pointer to one. **Any other kind is an error** ("unmapped kind"), so a new kind cannot be listed unlabelled (the rule of `payloadKind`, `doc_fields_test.go:155-173`; `scrubValue` has the same closed set, `jsonfe.go:185-191`) |
| Present | `always` or `sometimes` | `omitempty` in the tag is `sometimes`; anything else `always` (the rule of `payloadRows`, `doc_fields_test.go:194-197`). Every field is `always` but `worktree` |
| Notes | the field's doc comment, if it has one | `ast.Field.Doc` (1.3); empty otherwise |

- a nested struct gets its own row and dotted member rows (`worktree`, `worktree.name`, ... `worktree.created`), members `always` within the object;
- the fields in `TypeEntry.Omit` are **not** rows; a line under the table says `Not written: <JSON names>` so the reader sees they are left out on purpose (today `lines` of `context_added`);
- a type with no fields says `No fields; data is {}`.

### 1.3 Where the descriptions come from

**The Go doc comments, read from source, not the struct tags and not `TypeEntry`.** The generator parses the non-test files of `internal/event` with `go/parser` (mode `ParseComments`, the technique of `event_test.go:71` and `doc_fields_test.go:924-957`) and takes `GenDecl.Doc.Text()` of each struct named in `Types`, and `Field.Doc.Text()` of each field that has one. A `Types` entry whose struct has no doc comment fails the generator (so a new event cannot be listed with an empty description). Two consequences, stated on the page and decided (Q1):

1. The description is the doc comment as written (after the escaping rule below), whole, paragraphs kept, each paragraph one line of a blockquote, with a blank `>` line between two paragraphs so that Markdown keeps them apart (S1). It speaks of Go names and of `ToolStarted` and `ApprovalRequested` as if the reader knew the Go package. The Go field column is what makes that readable. **I considered adding a hand-written `Summary` string to `TypeEntry` for each type** (one line, JSON names only); that adds 26 strings to a file whose docblock is a contract and moves the source of truth from the event package to the frontend. The restrictive choice is to add nothing to `jsonfe.go` and to take the words where the event's author wrote them. If the operator wants plainer text, the doc comments are the place to improve, and the page follows.
2. **Only the two `SessionStarted` fields have notes.** Every other field's meaning is in its type's paragraph. The page does not pretend otherwise; an empty Notes cell is an empty cell.

A cell is one line and holds no `|`: the generator joins a comment's lines with a space and **fails** on a `|` (a table cell cannot hold one, and escaping would hide a change), rather than writing a broken table (Q19).

**Markdown and HTML in a comment are escaped, not passed through** (review 3, W3; Q21). A doc comment is Go text, and GitHub renders the page as Markdown: `event.go:108-109` reads `"Commit N files to <branch>"` and `"N files to <branch>"`, and GitHub drops `<branch>` as an unknown HTML tag, so the reader would see "Commit N files to ". `render` therefore passes each description, and each Notes cell, through one pure function `escapeMarkdown` before it is written: `&` becomes `&amp;`, `<` becomes `&lt;`, `>` becomes `&gt;`, and a backslash is put before each of `\`, `` ` ``, `*`, `_`, `[` and `]`. It runs after the lines are joined and before the blockquote or cell prefix is added, so the prefix (`> `) is the generator's own. Every other character is written as it is. The generator writes no HTML and no Markdown of its own inside a description, so the rule has no exception. Tests: `TestRenderEscapes` (section 8, test 6a) gives `render` a comment holding `<branch>`, `*x*`, `_y_`, `[z](u)`, a backtick, a backslash and an ampersand and requires each to come out escaped and none raw; and the real page's region, **except its first line**, holds no raw `<` (review 3-r, C1). The exception is explicit and by position: line 1 of the region is the generator's own header comment (section 2.2), which is an HTML comment and so starts with `<!--`; it is written by `render` directly, not through `escapeMarkdown`, and the test requires that line to equal the fixed header text exactly and then scans lines 2 onward (headings, blockquotes, table rows, the `Not written:` and `No fields` lines), where the generator emits no tag, so every `<` there came from a comment and must have been escaped. `TestRenderEscapes` reads both. The control is the same comment with `escapeMarkdown` replaced by the identity in memory: the raw form is found; a second control puts a raw `<` on line 3 of an otherwise good region and it is flagged; a third has a changed header line and it is flagged.

### 1.4 What is not generated

The frame (`type`, `seq`, `data`), the guarantees of `jsonfe.go:10-25` (order and `seq`, text coalescing, cleaning, `[]` for nil, `session_ended` last, lost lines read as `seq` gaps), the ordering of a run, and everything in sections 2 to 8 of the page are hand-written, and section 8 says which test keeps which claim. The generator's output is one region, between two markers (section 2).

### 1.5 What the page says about string fields, and the exceptions (W2)

The hand-written text states the cleaning rule of `jsonfe.go` (every string is passed through `textsafe.Scrub`: terminal escape sequences removed, other control characters replaced by `·`, tabs and newlines kept; `jsonfe.go:185-216`) and the widths, and **it does not say "no width limit" without the exceptions**, because that sentence is false for these fields (the contract is `m8-d1-headless-driver-design.md:1296-1300`, the list `:1396-1419`):

- **The three tool targets** `tool_started.target`, `tool_target.target` and `tool_completed.target` are built by `describeInput` (`internal/app/app.go:5876-5914`) and pass through `tui.SanitizeSingleLine` (`app.go:5881`, `:5896`, `:5909`; `internal/textsafe/textsafe.go:81-90`): each is **one line** (a `\r` and every newline become a space), tabs are expanded, and **each line of the original input is cut at `MaxRenderedLineWidth` columns with `⋯`** (`textsafe.Sanitize`, `textsafe.go:60-66`). The field as a whole has no cap. The page gives the constant's value by name, and the builder reads it from `textsafe` rather than from this note.
- **Commit `description`, `subject` and `detail`** (`approval_requested`, kind `commit`; review 3-r, W4): built by the commit card's formatter (`app.go:124-160`), each piece through `textsafe.SanitizeSingleLine`: `subject` is one line whose branch part is single-line sanitised (`app.go:132`), `description` is `"Commit " + subject` and so one line too (`app.go:133`; `internal/event/event.go:107-109`), and every `detail` element is one single-line-sanitised line (a message line carries the prefix `  | `, a file row `  <status> <path>`), so a long line is cut at the same width and a multi-line message is several elements, not one string with newlines.
- **Everything else** is the rule as written: text as given, cleaned, with no width limit.

`TestHeadlessDocHygiene` (test 11) reads the page and requires the sentence about widths to name all three target fields and `description`, `subject` and `detail` (the builder's list comes from this section; the test holds the field names as fixed strings). The page points the reader at this paragraph from the schema region's introduction.

## 2. The generator and its check

### 2.1 Form

**A `package main` under `scripts/headless-schema/`, with its test in the same package** (`main_test.go`, in-package, so the test calls the same `render` function). The directory holds `main.go` (the parser, `render`, `spliceRegion`, `writeRegion` and a small `main`) and the tests. Why this shape and not an `internal/` package: the row says "a `scripts/` script"; the code that builds the page is a development tool and not part of the binary (`.goreleaser.yaml` builds `./cmd/kirsch` only, `scripts/ci.sh:278-282`); a `main` package is not importable, so the test lives beside it; and `internal/arch`'s import rules guard only named packages (`internal/arch/imports_test.go:173-229` skips an unguarded one), so a new package needs no rule. The directory is inside the module, so `go vet ./...` (`scripts/ci.sh:163`), golangci-lint (`:168`), gosec (`:210`) and `go test -race ./...` (`:174`) all reach it with no change to how `ci.sh` runs them (the one line of `ci.sh` that changes is the golden-move check, section 2.3).

- **Input.** `jsonfe.Types` (imported; `internal/jsonfe` is importable from `scripts/`, which is under the module root that holds `internal/`) and the source of `internal/event` (read through the module root, found by walking up to `go.mod` as `moduleRoot` does, `internal/hook/hook_test.go:20-36`).
- **`render(types []jsonfe.TypeEntry, docs eventDocs) (string, error)`** is pure: no file, no clock, no map ranged into the output (ordering from the slice). `eventDocs` is the parsed doc comments, keyed by Go type name. It returns the text of the region and an error for an unmapped kind, a missing doc comment, a `|` in a cell, or a tag the generator cannot read.
- **`main`** has two modes: no flag prints the region to standard output; `-write` rewrites the region of `doc/headless.md` in place (`writeRegion`: read the page, require the markers, replace the lines between them, write it back keeping the mode). `main` changes no other file. `main` reads its `-write` flag from its own `flag.NewFlagSet`, not the package-level set, because the test binary registers its own flags on that one and `-regen` is one of them (S6). `writeRegion` rewrites a page that is world-readable (mode 0644), which gosec flags as G306 (a `WriteFile` mode above 0600): the write passes the page's existing mode as a variable, and if `bash scripts/ci.sh security` still reports G306 the line carries `#nosec G306` with the reason "a tracked documentation file, mode kept as found" (S7).
- **The operator's command:** `go generate ./scripts/headless-schema`, from a `//go:generate go run . -write` line in `main.go` (the command runs in the package's folder; the module root is found by walking up). Nothing in `scripts/ci.sh` or `package.json` runs it.
- **The test's own regeneration, for agents.** A test `TestRegenerate` calls `writeRegion` when it is asked to, and is skipped otherwise. Asking is `-regen` (`go test -C <module> ./scripts/headless-schema -run TestRegenerate -args -regen`) **or** `KIRSCH_REGEN` set, which is the repository's convention for regenerating a golden (`CONTRIBUTING.md:47-62`; the guard is `internal/tui/regen_test.go:13-14`). The flag exists because an agent cannot set an environment variable on a command line of its own. CI sets neither, so CI never writes (Q4).

### 2.2 The markers

Exactly these two lines, each alone on its line, at column 0, outside any code fence:

```
<!-- BEGIN GENERATED: event-schema -->
<!-- END GENERATED: event-schema -->
```

The region is the lines **between** them. The first line of the region is a comment that names the generator and the command (`<!-- Generated by scripts/headless-schema from the event types; do not edit by hand. Regenerate with: go generate ./scripts/headless-schema -->`), so a reader who opens the raw file is told before editing. The header is the one line of the region that holds a raw `<`: `render` writes it as a fixed constant, not through `escapeMarkdown`, and test 6a names it as the exception to its no-raw-`<` rule. It is not a marker: the markers are matched as the whole line, and the header line contains neither `BEGIN GENERATED` nor `END GENERATED`. Other checks read the region as text and skip it by what it is (a line that is neither a heading, a table row nor a blockquote). `spliceRegion` (pure) and its reader `extractRegion` refuse: no BEGIN; no END; either twice; END before BEGIN; a marker inside a code fence (read with the fence tracking of `scanDoc`, `doc_fields_test.go:264-291`). Everything outside the markers is the page's own text and the generator never touches it.

### 2.3 How CI runs the check

Through the ordinary test job: `go test -race -timeout 5m ./...` (`scripts/ci.sh:174`, called by the workflow's `test` job, `ci.sh:13-14`). `TestHeadlessSchemaIsCurrent` (section 8, test 1) reads `doc/headless.md`, extracts the region and compares it byte for byte with `render`. On a difference it prints the first differing line, the type it belongs to and the regenerate command; it never writes. **`scripts/ci.sh` changes by one word (Q12, review 3, W4).** The existing line `git diff --exit-code -- internal/tui/testdata testdata/session-export` (`ci.sh:185`) guards files that a test *can* write: `TestExportRegen` writes `testdata/session-export` when `KIRSCH_REGEN` is set (`internal/session/export_fixtures_test.go:505-510`), and the comment above the line says why (`ci.sh:180-184`). `TestRegenerate` is the same case: it writes `doc/headless.md` when `-regen` or `KIRSCH_REGEN` is given. My first reasoning, that CI sets neither and so the line would guard nothing, is the reasoning for `testdata/session-export` too, and the repository guards that file anyway; so the page joins the line: `git diff --exit-code -- internal/tui/testdata testdata/session-export doc/headless.md`. The cost is one changed line in a shell script, in build A, listed in its files (section 9); the untracked-file check that follows (`ci.sh:187`) needs nothing, because the page is tracked from build A on. `.github/` is not touched.

### 2.4 The pattern reused, and the two directions

`internal/hook/doc_fields_test.go` keeps a page true to the Go types in both directions, by name, type word and presence word, with a pure `compareTable` and a `TestDocFieldChecker` that breaks each direction in memory on every run (`:351-380`, `:605-654`), and the builder then breaks each direction once on the real files and pastes the failing output (`m85-d10-hooks-docs-design.md:420-448`). This deliverable reuses all of it, with one difference in kind: **the page's region is generated, so "the doc has a row the Go type lacks" cannot be written by hand without also failing the byte comparison.** Two checks therefore stand on their own, so that a fault in the generator cannot agree with itself:

1. **The byte check** (`TestHeadlessSchemaIsCurrent`): the region equals `render`. It catches a hand edit of the region and any change to a type, a tag, a doc comment or `Types` that was not regenerated.
2. **The wire check** (`TestSchemaMatchesTheWire`): an independent oracle, the real frontend. For each `Types` entry the test builds a `jsonfe.Frontend` over a buffer, sends a zero value of the event, closes it and parses the one line it wrote (a `New` per type, because nothing may follow `session_ended`). The keys of `data`, dotted for a nested object, are the set of names the line really carries; a key absent from the zero value is `sometimes` (`worktree`; a second line with a worktree set supplies its members); the JSON kind of each value gives the type word (`number` matches `integer` and `number`, because a zero float and a zero int both encode as `0`; a string, a boolean, an array and an object each match their own word). The test compares these with the rows **parsed back out of the page** (by a row parser like `docSection.rows`, `doc_fields_test.go:306-333`) with a pure `compareRows`, in both directions: a page row with no key on the wire, a wire key with no row, a type word that differs, a presence word that differs, a row twice, a heading with no `Types` entry and a `Types` entry with no heading. Two exceptions are stated in the test: `tool_output` is sent with `ID: 1, Chunk: "x"`, because an empty chunk writes no line (`jsonfe.go:551-559`), and `Close` returns `ErrLinesLost` for a zero `approval_requested` that no `Decide` answered (`jsonfe.go:871`), which the test expects and ignores. The test also asserts the line is exactly `{"type","seq","data"}` with `seq` 1, which is the frame the page states.
3. **`TestSchemaChecker`** is the permanent control, in memory on every run: the unmodified rows agree; one row removed, one row added, one type word changed, one presence word changed and one row twice each give exactly one message; the real page with one type's heading cut in memory has a missing heading; the parser reads at least as many rows as the wire has (a floor, so a parser that finds nothing cannot pass); a map field is an "unmapped kind" error; a doc comment with a `|` is refused; a type with no doc comment is refused.
4. **The builder then breaks each direction once on the real files** and pastes the failing output and the green re-run in the step report (as `m85-d10` section 3.7 does): (a) add a row `| `bogus` | ... |` to one table in the region: byte check and wire check fail; (b) add `Extra string `json:"extra"`` to `event.Nudge`: byte check and wire check fail, and the wire check names `nudge.extra`; (c) change a type word in the page; (d) add a `Types` entry for a struct: heading missing. Each is reverted and `git diff` is shown to hold only the intended files.

## 3. The driver example

**Language: shell, with `jq`** (Q5). It is the shortest program a harness author can read, it shows the one thing a driver must do (read a stream line by line and take the exit code), and a Go example would be three times as long for a reader who may not write Go. Its cost is a dependency on `jq`, stated in its first comment. It is **not** run in CI: that would need `jq` on every runner (and macOS has none by default), and a test that silently skipped without it would prove nothing. The test keeps it honest by reading it (below).

What it shows, in about 30 lines: start the run with `--json`, an approval file and a worktree; pass the stream through `tee` to a file and into `jq`, which prints one line for `session_started`, each `approval_requested`, each `approval_denied`, `nudge` and `session_ended`; take the exit code from `PIPESTATUS`, not from the last command; check the stream for a `seq` gap and for a missing `session_ended`; print the final report, which is the last `text` line; and choose what to do from the exit code (`0`, `4`, and the rest). It names no product and no path of the writer's machine; the approval file path is a variable (`"$policy"`), described in the page as a file outside the repository (`run_approve.go:9-15`).

Sketch (the page's text is the builder's; this fixes the shape and the names a test reads):

```sh
#!/usr/bin/env bash
# Run one task and watch its events. Needs kirsch and jq.
set -u
task="$1"; policy="$2"; name="$3"; stream="$(mktemp)"
trap 'rm -f "$stream"' EXIT   # the stream file is the driver's own copy; remove it on any exit

kirsch run --json --approve "$policy" --worktree "$name" "$task" | tee "$stream" | jq -r '
  if   .type == "session_started"    then "session \(.data.session_id)"
  elif .type == "approval_requested" then "asked: \(.data.kind) \(.data.subject)"
  elif .type == "approval_denied"    then "denied: \(.data.reason)"
  elif .type == "nudge"              then "\(.data.patches) patches, no command since"
  elif .type == "session_ended"      then "ended: \(.data.status) after \(.data.turns) turns"
  else empty end'
code=${PIPESTATUS[0]}

# A gap in seq means a lost line; no session_ended means the run did not finish cleanly.
jq -s -e 'map(.seq) == [range(1; length + 1)]' "$stream" >/dev/null || echo "lost lines" >&2
jq -s -e 'last | .type == "session_ended"' "$stream" >/dev/null || echo "no session_ended" >&2

# The report is the last text line.
jq -rs '[.[] | select(.type == "text")] | last | .data.text // empty' "$stream"

case $code in
  0) echo "done" ;;
  4) echo "refused: a request was denied, a block hook failed, or the run went read-only" >&2 ;;
  *) echo "exit $code" >&2 ;;
esac
exit "$code"
```

Exit 4 is not only a denial: it is also a failed `block` hook and a read-only state (`cmd/kirsch/run.go:21-28` and the usage text `:117-118`; `exitCodeFor` returns `exitDenied` for `o.Denied > 0 || o.ReadOnly`, `run_observe.go:391`, and `ReadOnly` is set by a `read_only` event with `Active` true, `:317-323`). The example's `4)` label says so and the page's exit-code table (section 7) lists every cause of 4 in its row, which test 10 pins (`denied`, `block`, `read-only`). The sketch's `4)` line names the three causes itself (S4, review 3-r: one choice, the sketch's text), and the page's text around the example points the reader at that row for the full list.

**How a test keeps it honest** (build B, `TestDriverExampleNamesRealThings`, in `scripts/headless-schema`, so it sees `Types`): it extracts the one fenced `sh` block under the heading `### A driver` and checks that (a) the block is at most 36 lines, so "about 30" stays true; (b) every event type it names, taken from `.type == "<name>"`, is a `Types` entry, and the block names at least `session_started`, `approval_requested`, `nudge` and `session_ended`; (c) every `.data.<name>` is a JSON name of the type of the branch it is in (the test reads the `if`/`elif` branches in order; a `.data` name in none of the named types' fields fails); (d) every label of the final `case` is an exit code in the page's exit-code table (the catch-all `*)` is skipped: it is not a code). The constants are unexported in `package main` of `cmd/kirsch` (`run_observe.go:23-33`) and `scripts/headless-schema` cannot import them, so the test takes the codes **from the page's own exit table**, which test 10 (in `cmd/kirsch`, where `exitDone` and the others are in scope) already verifies against the constants in both directions; a label that is in the table is therefore a real code. The two lists come from one place (the table) and one test pins the table to the code. (Mechanism chosen in review 3, W6; the alternative, parsing `run_observe.go:23-33` with `go/parser` from the scripts package, duplicates test 10's own reader.) Controls: a copy of the block with `.type == "nudg"` fails (b); with `.data.subjects` fails (c); with a label `7)` fails (d). **Not done and stated:** the block is not executed, and `bash -n` is not run. That is the residual risk, listed in section 10 (open item).

## 4. The approval file

No page documents it (`milestone-8.md:43`, the m8-d9 note). The page gets a section, `## The approval file`, with a keys table, the limits, the location rule, the conditions of `commit`, and one example. Everything is from `internal/policy/file.go` and `cmd/kirsch/run_approve.go` read on this branch.

**What a run does without a file.** Every approval request is denied, with source `decider` and the reason `no approval policy (headless default)` (`jsonfe.go:63-66`, `Decide` `:727-821`), and a run in which any approval was refused exits 4 (`run.go:30-34`, `exitCodeFor` `run_observe.go:391`). With `--approve <path>` the file answers; anything it does not answer is denied with source `policy-file` and the reason `not approved by the approval file` (`jsonfe.go:67-69`, `:712-725`). A file never grants a session verdict: `Decide` keeps only `ApprovalOnce` (`jsonfe.go:727-731`).

**The stream lines of an approval.** `approval_requested`, then exactly one of `approval_granted` or `approval_denied` with the same `id`, `source` and `reason` (`event.go:278-299`, `jsonfe.go:796-799`). A request the frontend could not record is denied with reason `approval not recorded: <cause>` (`jsonfe.go:71-72`, `:742-748`). The `kind` of the request is `command`, `patch`, `commit` or `loop` (`event.go:94-107`); a commit is a request of kind `commit` and adds no event type (m8-d9 note; `event.go:98-101`).

**Top-level keys** (`fileTopKeys = commands, commit, patches, paths_deny`, `file.go:47-54`; any other key, or one in another case, refuses the file, `:153-155`, `:208-218`):

| Key | Meaning | Conditions and limits | Source |
| --- | --- | --- | --- |
| `commands.allow` | command patterns approved | each entry parsed by `ParseAllow`; a refused entry refuses the file, naming its position, never its text | `file.go:276-298` |
| `commands.deny` | command patterns refused, applied before the allow list | each entry parsed by `ParseDeny`; the config's own deny entries also apply | `file.go:299-311`, `:569-570` |
| `patches.level` | the patch level the file approves up to: `ask`, `edits`, `files` or `all`, exactly as written | required when `[patches]` is present; above `ask` it needs `patches.paths` | `file.go:233-259` |
| `patches.paths` | globs a patch may touch | required and not empty above `ask` (`["**"]` is the whole workspace) | `file.go:248-259` |
| `patches.max_lines` | the most changed lines of one patch | an integer from 1 to 10000; default `DefaultPatchAutoMaxLines` | `file.go:41-44`, `:261-270` |
| `paths_deny` | globs no command or patch may touch | applied to every argv element and the working folder, and to each file of a commit | `file.go:158-164`, `:1026-1040` |
| `commit` | approves a `git_commit` request | the string `"allow"` exactly, lower case; any other value or type refuses the file; **applies only to a run that created its own `--worktree`, on its own `kirsch/<name>` branch**; never a protected branch; at least one file, none matching `paths_deny` | `file.go:175-182`, `:1831-1889`; `internal/app/approval_file.go:258-285` |

**Limits** (`file.go:34-45`): a file of at most 64 KiB, at most 256 entries in a list, an entry of at most 512 bytes with no control character, a `max_lines` of 1 to 10000; a NUL byte, invalid UTF-8, a TOML syntax error (a duplicate key included) or a value of the wrong type refuses the file, and an error names a position and a fixed reason, never a value (`:106-190`).

**A file that approves nothing is refused**: it needs a `commands.allow` entry or a `patches.level` above `ask`; a file whose only key is `commit` is refused (`file.go:183-188`, `errFileApprovesNothing` `:59`).

**Warnings (`### Warnings`, directly after the keys table, before `commit` in full, the location rule and the first example; review 3, C1).** `m8-d3-policy-file-design.md` assigned these to this page: `:139` ("The docs of m8-d11 carry the warnings below"), `:142` ("m8-d11's page says so next to the format"), `:164`, `:261` ("so that m8-d11's page can carry each"), `:345`, `:361` and `:502`. Each was re-read on this branch; the code backs them as cited. The page carries every one, as a bulleted list under its own heading, ahead of the examples, so a reader who copies an example has read them. The builder writes the words; the **required phrase** of each is a fixed string the test looks for (test 12), and the page may say more around it:

| # | Warning | What the code does (read on this branch) | Required phrase | From |
| --- | --- | --- | --- | --- |
| 1 | **The file is not a sandbox.** An allowed command runs whatever code it runs; `go test ./...` runs the tests the agent has just written. The same holds of a `deny` entry in config. | the policy's own comment: "No list is complete and this one is not a sandbox" (`internal/policy/file.go:1546`) | `not a sandbox` | m8-d3 `:139` |
| 2 | **An approved patch plus an allowed command that runs repository code lets the agent run code it wrote, with no person present.** The built-in ask list for build and CI files narrows it and does not remove it. | patch level `edits` and above in `patches.level` with a `commands.allow` entry (`file.go:233-259`, `:276-298`) | `no person present` | `:141` |
| 3 | **An entry that ends in `*` lets the agent choose the flags, and the flags that name a program to run are refused.** `go test -exec <program>` and `go vet -vettool=<program>`, which run a program of the agent's choice, are **refused for every command**: the flag names `exec`, `vettool` and the others of the table are matched on every argument after the command word, whatever the command is (review 3-r, W1). The design's first wording (`m8-d3:142`, that `go test *` approves "run anything") predates that rule (`m8-d3:143-163`, `:651`, U16) and is not repeated. The remaining risk is a flag the table does not list, and what rows 2, 4 and 5 say: an entry for a program that runs what it is told. The page says the list was "documented from the `go` command's help, not run by Kirsch's authors", as the design does. | `codeRunningForms.prefixes` holds `exec` and `vettool` (`file.go:1563`); `segmentRunsProgram` applies them to every argument of every command (`:1600-1608`); the builder re-reads both | `refused for every command`, `go test *` | `:142`, as corrected by `:143-163`, `:651` |
| 4 | **The list of refused code-running forms is a guard against known spellings and is not complete.** It covers forms for `go`, `find`, `git`, `tar` and `rsync` only; not `sed`'s `e`, `awk`'s `system()`, a `perl` or `python` one-liner, `make`, a package manager's scripts, or a program armed by a file it reads. An entry for such a program is as open as one for a shell. A false denial (an argument that only looks like a listed form, such as `prettier --check` through the abbreviation rule) is the cost. | `codeRunningForms` (`file.go:1513-1556`), applied by `segmentRunsProgram` (`:1599`) | `is not a complete list` | `:143`, `:163`, `:651` |
| 5 | **The file's author owns every entry.** An entry for any program that runs what it is told (an interpreter, a build or task runner, a package manager, `find`, `git` with a trailing `*`, `tar`, `rsync`, `sed`, `awk`) approves running whatever the agent supplies. | as 4 (and 2) | `owns every entry` | `:164` |
| 6 | **`paths_deny` guards the paths named on the command line, not what a program reads by itself.** Repository-wide readers (`git log -p`, `git show HEAD`, `git diff HEAD~5`, `git grep x`, `git archive HEAD`, `git stash show -p`) approved by an allow entry print the contents and history of a denied folder, from any working folder. | `paths_deny` is applied to argv elements and the working folder (`file.go:1026-1040`) | `git log -p` | `:164`, `:266` |
| 7 | **A search of the working folder with no path word** (`rg x`, `grep -r x`, `find -name k`, `du -a`, `ls -R`) is approved from a working folder that is the root even when a glob has a folder root; from another folder that holds a denied folder it is denied for a glob with a folder root, and for a glob without one only a working folder that is the denied folder or inside it is denied. | the working-folder test, with the root as the one exception (design `:257`, `:265`) | `grep -r` | `:257`, `:265` |
| 8 | **The other named limits of `paths_deny` for commands**, one bullet each: a program that opens paths on its own (`go test ./...` reads any file; a build tool follows a link the workspace holds; a program reads its own configuration or an include file); a path inside a word in another form (only the parts after `=`, `:`, `@` and `,`, after a two-character `-X` prefix, and, for a single-dash word, from its first `/` are read, so `tar -cCsecrets -f o.tgz k` is not read as `secrets`); a word read from the folder another word names (`tar -C dir`, `git -C dir`, `make -C dir`); and a glob with no folder root (`**/*.pem`, `**/secrets/**`), which test 3 does not catch: write a folder root where one exists. | design `:263`, `:267-269`; the code that applies them is `file.go:1026-1040` and what it calls | `opens paths on its own`, `no folder root` | `:261-269` |
| 9 | **A patch's paths are bounded by the App, not by the decider:** more than 256 files, or a path of more than 4096 bytes, is a denial with a fixed reason. A false denial for a generated patch of more than 256 files. | `filePatchMaxFiles` (`internal/app/approval_file.go:39`), checked at `:233-238` | `256 files` | `:271` |
| 10 | **The location rule recognises a checkout by its marker, and a working tree can lack one:** a `core.worktree` or `--work-tree` layout (a bare-repository dotfiles setup), a project unpacked from an archive with no version control, and a version-control system not on the marker list. With `--workspace <top>/sub` in any of them, a file elsewhere under `<top>` but outside `.kirsch` is accepted. **Two more limits of the same walk (review 3-r, W6):** a bind mount or similar alias of a repository subfolder (the same folder reached by a second path, with no marker in the aliased folder itself) is not seen, and folders renamed between the identity check of the open handle and the walk of the names above it are not seen. Both are stated limits, not closed cases. | `run_approve.go:101-125` and the marker list it reads | `repository marker`, `bind mount`, `renamed between` | `:345`, `:350`, `:359` |
| 11 | **Keep the file read-only, in a folder no run writes.** An approved command can write anywhere its user can, so it can edit the file and the next run reads the edit; the start notice carries the file's SHA-256 so a harness log records what governed the run (`run_approve.go:54-69`, notice `approval file loaded: ..., sha256 <12 hex>`). | `run_approve.go:69` | `read-only`, `no run writes` | `:345`, `:361` |
| 12 | **A denial counts toward exit 4 only for some refusals when there is no file.** See "The denial count" below. | `approval_file.go:72-91` | `exit 4` | `:649` (U14) |

The builder re-reads `internal/policy/file.go` for each row before writing it, and writes nothing that differs from the code: where the code and a design line differ, the code wins and the row is corrected in the build report.

**The denial count.** With `--approve`, or with `--shadow`, **every refusal counts** toward exit 4: a command a config deny entry matches, a working folder or a patch path the workspace refuses, and every command in a shadow run are counted whatever source refused them, through `App.RefusedApproval` (`internal/app/approval_file.go:72-91`), and no `approval_denied` line is written for them (they have no request id; `approval_file.go:81-82`). **Without a file and not in shadow mode, a refusal of that kind writes no `approval_denied` line and does not make exit 4** (`approval_file.go:84-86`: the function returns at once), which is m8-d2's behaviour kept exactly; a denial that reaches `Decide` (every request, with no file) does count (`jsonfe.go:63-66`). So two runs that refuse the same thing can exit differently. The page says so in its exit-code row for 4 and next to the approval file's stream lines (m8-d3 U14, `:649`, whose alternative was to document the difference).

**`commit` in full.** It approves a commit only when all of these hold; the first failure is the denial, with the fixed reason (`file.go:1831-1889`): the file has `commit = "allow"`; the run created its own worktree (`WorktreeInfo.Created`), the commit's branch is the record's branch and starts `kirsch/` (`approval_file.go:282-284`: the main checkout, a branch you made, a worktree you made by hand and a worktree the run reused are all denied); the branch is not `main`, `master`, `staging`, `development` or `develop` in any case; the commit lists at least one file and none matches `paths_deny`; and at most 256 files with paths of at most 4096 bytes (`approval_file.go:272-281`). A denied commit exits 4. The start notice says `commit allow` whenever the file has the key, also in a run that cannot use it (`run_approve.go:63-70`). The card-side rules of the tool (what is left out, hooks, signing) stay in `doc/usage.md` "Committing".

**Where the file may live.** The loader refuses a file inside the workspace, inside any folder holding a repository marker (the main checkout of a linked worktree included), inside any folder named `.kirsch`, a symlink, a folder or a device, a file with a second hard link, and every file on a platform that cannot do all of these checks; the path is read once, relative to the current folder, and given once (`run_approve.go:1-15`, `:101-125`; `run.go:253-258`). The page says so in three sentences and points at the error the loader prints. The limits of the rule (a working tree with no marker, a bind mount or similar alias, folders renamed during the walk) and the advice to keep the file read-only are warnings 10 and 11 above, not repeated here; the location paragraph of the page links to them. **Not done here, for m8-d12:** `milestone-8.md:48` names `--approve .kirsch/policy.toml`, which this loader refuses (m8-d3 U18, `:653`); the page uses a path outside the repository in every example, and the design flags that line for m8-d12 to change. `README.md:66` ("non-interactive `kirsch run` later") is stale once `doc/headless.md` exists: build C leaves it to m8-d12's release notes and README pass (Q26), and says so in its report.

**The example.** One TOML block that allows one command and patches at `edits` in `src/**`, denies `secrets/**`, and a second, shorter block for `commit = "allow"` **that also carries one exact `commands.allow` entry** (review 3-r, W3: a file whose only key is `commit` is refused by `errFileApprovesNothing`, `file.go:59`, `:183-188`, as the paragraph above says, so that file cannot be the example of a good one). The test parses `toml` blocks with `policy.ParseFile` (section 8, test 9) in two classes, told apart by a named mechanism: **the block under the heading `#### A file the code refuses` is the refused class and must fail `ParseFile` with the approves-nothing error** (the block is `commit = "allow"` alone); **every other `toml` block under `## The approval file` is the accepted class and must pass.** The refused block is thus the control, and an example cannot be one the code refuses. The example's `commands.allow` entries are **exact**, as m8-d3's own example is (`:142`: "This is why the example in section 2.1 uses exact entries"), and a comment in the block says an entry ending in `*` would approve more (warnings 4 and 5).

**The `|` rule's scope (S5).** The generator's refusal of a `|` in a cell applies to the doc comments and to the Notes cell, not to any text outside the region; a hand-written table elsewhere on the page may hold a `|` in a code span only if escaped as `\|`, and `TestHeadlessDocHygiene` checks whole tables (section 7).

## 5. What moves from `doc/usage.md`, and what changes elsewhere

**From `doc/usage.md`, into `doc/headless.md`** (the moved text lives in one place only, Q8):

| Block | Lines | Goes to | What `usage.md` keeps |
| --- | --- | --- | --- |
| "With `kirsch run --json`" paragraph of "Verify before done" | `usage.md:668-676` | `headless.md`, a section "The verify note in a run", with the generated `nudge` row as its schema; the prose of 672-676 (after the last `text` line, before `turn_complete`, no exit-code change, no plain-mode line, the session line) moves whole | one sentence: "In `kirsch run --json` the note is a `nudge` event; see [`headless.md`](headless.md#the-verify-note-in-a-run)." The card, the triggers, the test command and the `[verify]` example (`:624-666`) stay: they describe the interface |
| "`kirsch run`" paragraph of "Committing" | `usage.md:1929-1944` | `headless.md` section "The approval file", "`commit` in full" (section 4 above); the text is rewritten as the rows and conditions, not copied | two sentences: `kirsch run` approves a commit only through the approval file, with a link to the `commit` row. The tool's own rules (`:1819-1928`) stay |
| The `worktree` object of `session_started` | `usage.md:163-166` | nothing: the generated schema now lists `worktree.*`. | the paragraph stays (it explains `base` against the session line), with a link added to the schema |

**`doc/headless.md`, new.** Sections, in order: what it is and who it is for; running a task (invocation, where the task comes from, a flags table, the streams, an exit codes table); the stream (the frame, the guarantees, one sample); the event schema (the generated region); approvals; the approval file (section 4, its `### Warnings` subsection ahead of the examples); shadow runs (section 5.1, a full section); worktree runs (three sentences with links to `usage.md#working-in-a-worktree` and `hooks.md#hooks-in-kirsch-run`); the verify note in a run; a driver (section 3); after the run (`kirsch session export --md`, a link). It names no product and no local path (test 11).

### 5.1 Doc work that earlier designs deferred to m8-d11 (review 3, W1)

Each of these named m8-d11 as the place it is documented. The orchestrator's direction is to deliver them here unless the code shows a reason not to; I found none. Each is in a build (section 9) and in the coverage table (section 8).

| Deferred item | Said by | Decision | Page and section | Build |
| --- | --- | --- | --- | --- |
| Full `/undo` prose: which checkpoint, what "restores" means, what is refused, repeated `/undo`, the model is not told, a custom `undo.md` is hidden by the built-in, no redo, headless refuses | `m8-d6-checkpoint-design.md:482` (and the custom-command note `:484`), `:575` | **Deliver** | `doc/sessions.md`, section "Undoing a patch"; `usage.md`'s one-row `/undo` entry (`usage.md:1252`) stays and gains a link | C |
| `doc/sessions.md` | `m8-d6:482`, `:575`; `milestone-8.md:71` (the M8 Documentation row: `doc/headless.md`, `doc/sessions.md`) | **Deliver** | a new page. Its scope is narrow and stated in its first paragraph: the checkpoint and `/undo` reference plus a map of where each other session topic is documented (`usage.md` "Exporting a session", resume and the session list); it **moves no text** from `usage.md` (Q24) | C |
| The `--shadow` flag, the refused commands, the `patch_proposed` schema and the section 2 limits of the shadow design | `m8-d4-shadow-design.md:476`; no page documents shadow mode today (a search of `doc/` for `shadow` finds only passing mentions: `usage.md:129-131` and `:642` and `:1051`, `hooks.md:69` and `:597`; the build re-checks and links each to the new section) | **Deliver** | `doc/headless.md`, section "Shadow runs" (below); the `patch_proposed` rows are in the generated schema | B |
| The denial-count difference (with and without `--approve`) | `m8-d3-policy-file-design.md:649` (U14) | **Deliver** | `doc/headless.md`, the approval file's "The denial count" paragraph (section 4) and the exit-code row for 4 | B |

**The shadow section** is written from `run.go:36-44` (the flag; every command refused; no hook runs; `git_diff` refused; the report lists the proposals; without `--approve` every patch is denied and the run exits 4; the run does not start when the data root or the debug log lies inside the workspace or the git directory) and `run.go:98-103` (help text; `--shadow` is not allowed with `--worktree`). A command is refused with `tool.ShadowRunCommandMessage` (`internal/tool/shadow_tools.go:85`), prefix `shadow mode:`, as a `tool_completed` with `ok` false and `error_kind` `policy_denied` (m8-d4 `:259`; the builder re-reads `shadow_tools.go` before quoting it), and a refusal is **counted toward exit 4 whether or not there is a file** (`approval_file.go:77-80`, `:84`). The page states the **guarantee of m8-d4 section 2** as the design states it and lists its four exclusions as limits, each on its own line: access times; Kirsch's own files (which go outside the workspace; a run that would write them inside does not start); programs the operator's own configuration names (a clean filter configured for the repository can run when git hashes a file, and can write under `.git`); and another process writing the workspace. Test 12 pins the four phrases (section 8). The builder re-reads `m8-d4-shadow-design.md` section 2 and the code of `shadowStartCheck` before writing; a claim the code does not back is left out and named in the report.

**The sessions page** is written from `internal/app/checkpoint.go` (`UndoPlan` `:1137`, `Undo` `:1165`, `ErrHeadlessUndo` `:82-85`, its use `:1080`) and `m8-d6-checkpoint-design.md` sections 2, 4, 5 and 7, each claim re-read in the code by the builder. It documents what `/undo` does and refuses, and it says plainly what it does not do (m8-d6 section 13: no redo, no `/undo <n>`, no directories, no undo in `kirsch run`). It names no event line of the session file beyond what `usage.md` "Exporting a session" already states (Q15).

### 5.2 The other pages

**`doc/README.md`**: one row for `headless.md` and one for `sessions.md` in the table of pages (`doc/README.md:14` is the hooks row, to be matched in form). No test reads that table (a search of the tests for `doc/README` finds none that reads it as a list).

**`doc/configuration.md`** (no new key, no new row, so `TestKeyCoverage_PageDocumentsEveryKey`, `key_coverage_test.go:215`, is unaffected, Q9):

- `### [verify]` (`:915-923`): one sentence, "In `kirsch run --json` this command is the `command` of the `nudge` event; see [`headless.md`](headless.md#the-verify-note-in-a-run)." `[verify]` is already described as global only and as shown, never run (`:102-104`, `:919`); that stays.
- "Worktrees" (`:1186-1190`): `kirsch run` is already named; a link to `headless.md` is added beside the link to `usage.md`.
- The settings a run reads (`session.max_cost_usd`, `agent.max_tool_rounds`, `provider.offline`) are already documented with their flags (`:10`, `:50-59`, `:847`, `:892`); `headless.md` links to them and repeats none of their text. A search of `internal/config` finds no key that is specific to a headless run, so nothing is invented for the page to document.

**`doc/wiki/`** is not changed, as in m8-d8 (`m8-d8-verify-nudge-design.md` section 7): wiki pages are written for a released version and re-published at a release. A line is added to the release-prep notes, not to the wiki (Q16).

**`plan/`**: `milestone-8.md:43` gets an "amended" note (the page, the generator's place, what moved) and `plan/PROGRESS.md` one dated line at merge, in the style of the neighbouring lines, as earlier deliverables did. No master-checklist tick (ADR 0009).

## 6. CHANGELOG

`CHANGELOG.md` has exactly one `## [Unreleased]` heading (line 8; a search of `CHANGELOG.md` for `^## ` finds it once, then `[0.3.0]` at `:46`). Its `### Added` runs `:10-31`, `### Changed` `:33`, `### Security` `:41`. The build adds, under `### Added` and after the m8-d10 bullets (line 31):

1. **Docs: `kirsch run`.** "[`doc/headless.md`](doc/headless.md) is the reference for `kirsch run`: the flags, the exit codes, the event stream with its guarantees, the approval file and its keys (including `commit = "allow"`) with the warnings that go with them, shadow and worktree runs, and a driver example. [`doc/sessions.md`](doc/sessions.md) documents checkpoints and `/undo`. Milestone 8, m8-d11."
2. **The event schema is generated and tested.** "The event schema of `doc/headless.md` is generated from the event types by `scripts/headless-schema` and a test fails when the page differs from the types or from what the stream really writes; regenerate with `go generate ./scripts/headless-schema`. Milestone 8, m8-d11."

`### Changed` and `### Security` get no bullet (no behaviour changed and the generator holds no secret). The build checks the heading count again before and after the edit and fails if it is not one.

## 7. Other doc checks the page needs

The page states things that are not event fields and that code can check; each gets a small test so the page cannot drift from `run` (Q11):

- **Flags.** The flags table, one row per `--flag`, is compared with `runUsageText` (`run.go:82-123`) in both directions.
- **Exit codes.** The exit codes table, rows of code, status word and meaning, is compared with `statusFor` over the code constants of `run_observe.go:23-33` (the constants read with `go/parser`, as `eventConstants` does, `doc_fields_test.go:926-957`, so a new code fails until it is documented), in both directions. The test is in package `main` of `cmd/kirsch`, so it reads the constants by name; it also reads `run_observe.go:23-33` with `go/parser` so that a constant added later has no row until it is documented. **Row 4 lists every cause** (W7): a request denied by policy (including the refusals counted without a file, see "The denial count"), a failed `block` hook (`session_start`, `session_end`) and a read-only state that a failed `patch_applied` or `command_finished` `block` hook caused (`run.go:21-28`, `:117-118`; `run_observe.go:391`). The test requires the row to contain the words `denied`, `block` and `read-only`, and the page's driver example points at that row (section 3).
- **Keys of the approval file.** The keys table of section 4 against `fileTopKeys`, `filePatchKeys` and `fileCommandKeys` (`file.go:50-54`), dotted names, in both directions.
- **Samples.** Every `json` block of the page is valid JSON; a block that is a stream line must have a `type` in `Types` and a `data` whose keys are those the wire check found for that type (the `always` ones present, none unknown), the rule of `checkSample` (`doc_fields_test.go:436-456`).
- **No product name, no local path, whole tables, valid links.** The rules of `TestHooksDocNamesNoService` and `tableLineProblems` (`doc_fields_test.go:1059-1117`, `:1145-1169`), and a link check: every relative link in `headless.md`, and every link from `usage.md` or `configuration.md` to `headless.md`, names a file that exists and, when it has a `#anchor`, a heading whose GitHub slug is that anchor.

## 8. Tests

Tests of the generator are in `scripts/headless-schema/main_test.go` and `example_test.go`; the page-versus-code tests of section 7 are named with their package. Each test names what it pins and its control.

**Build A**

1. `TestHeadlessSchemaIsCurrent`: the region of `doc/headless.md` equals `render`. Control: the same text with one cell changed in memory differs and the message names the type and the command.
2. `TestRegionMarkers`: `extractRegion` and `spliceRegion` refuse each of: no BEGIN, no END, a marker twice, END before BEGIN, a marker inside a fence; and splicing twice is idempotent. Control: a well-formed page splices.
3. `TestRenderListsEveryType`: the headings of `render` equal `Types` in order, with the Go type of each; a type with no fields says `No fields`; `context_added` has no `lines` row and says `Not written: lines`. Control: a `Types` slice with an entry dropped gives a different heading list.
4. `TestSchemaMatchesTheWire`: section 2.4 item 2, including the frame and the two stated exceptions. Control: in-memory page with a row removed, added, retyped and re-presenced each fail (test 5).
5. `TestSchemaChecker`: section 2.4 item 3, the in-memory controls.
6. `TestRenderRefusals`: unmapped kind, missing doc comment, `|` in a comment, a tag with no name; each an error, not a partial page.
6a. `TestRenderEscapes`: section 1.3, the escaping rule. A comment holding `<branch>`, `*x*`, `_y_`, `[z](u)`, a backtick, a backslash and `&` comes out escaped and none raw; line 1 of the real page's region equals the fixed header comment (the one line allowed to hold `<`, section 2.2) and lines 2 onward hold no raw `<`. Controls: the same input through the identity function shows each raw form (so the test can fail); a raw `<` on line 3 of a good region is flagged; a changed header line is flagged; the header alone is not flagged.
7. `TestRegenerate`: skipped unless `-regen` or `KIRSCH_REGEN`; rewrites only the region, keeps every byte outside it, and a second run changes nothing. (It is the one test that writes.)

**Build B**

8. `TestDriverExampleNamesRealThings`: section 3, with its three controls.
9. `TestApprovalFileDocKeys` and `TestApprovalFileDocExamples` (package `internal/policy`, in-package, so it reads `fileTopKeys` and the others): the keys table of the page against the three key lists in both directions; the limits the page states (`64 KiB`, `256`, `512 bytes`, `1 to 10000`) are built from `FileMaxBytes`, `FileMaxEntries`, `FileMaxEntryBytes`, `FileMaxLinesMin`, `FileMaxLinesMax` and must appear in the page; every `toml` block under `## The approval file` passes `ParseFile`, **except** the block under the heading `#### A file the code refuses`, which is excluded from that rule by its heading and must instead fail with the approves-nothing error (section 4, the example paragraph). Controls: a row removed, added and retyped in memory each give one message.
10. `TestHeadlessDocFlags` and `TestHeadlessDocExitCodes` (package `cmd/kirsch`, in-package, for `runUsageText`, `statusFor` and the constants): section 7. Controls: a flag row removed, a code row added that no constant has, a status word changed.
11. `TestHeadlessDocHygiene` (package `scripts/headless-schema`, in `example_test.go`, so it sees `Types`; a table of pages, so build C adds `sessions.md` to it): no service or product name (the hooks test's list, **unchanged; no product name is added to it, `Bishop` included**, because the binding rule of this note forbids naming one in a test as much as in a page; Q6, review 3-r, W5), no local path (an absolute or home-relative path; the repository-relative `scripts/headless-schema` of the region's header comment is not one), whole tables, every `json` block valid, samples as in section 7, links resolve, and, for `headless.md`, the width sentence of section 1.5 names `tool_started.target`, `tool_target.target`, `tool_completed.target`, `description`, `subject` and `detail`. Control: each rule has an in-memory bad page that is flagged and a good one that is not.
12. `TestApprovalFileDocWarnings` (package `internal/policy`, with test 9): the page has `### Warnings` under `## The approval file`; it sits **after the keys table and before the first `toml` block and before the `commit` and location paragraphs**; and it contains every **required phrase** of the warnings table in section 4 (12 rows; a row with several phrases needs all of them), each found by fixed-string search, case-sensitive, **inside** the `### Warnings` section. The check is **scope, not exclusivity** (review 3-r, W2): a phrase must appear within the section, and the test does not require that it appear nowhere else, so the exit-4 row's `read-only` (test 10) and the `exit 4` text of the shadow and denial-count sections are not breaches; a phrase present only outside the section fails. The shadow section is pinned the same way: its required phrases are `access times`, `Kirsch's own files`, `clean filter` and `another process`, inside the `## Shadow runs` section. Controls, in memory on the real page: the Warnings section removed; the section moved after the first `toml` block; each required phrase removed in turn (one failure message naming the row each); a phrase present only outside the section. Mutation by the builder once on the real file: delete warning row 3 (phrase `refused for every command`) and paste the failing output and the green re-run. This is the test the design's C1 asked for: the warnings cannot leave the format's page without a test failing.

**Build C**

13. `TestSessionsDocUndo` (package `internal/app`, with the checkpoint tests, in-package so it reads `ErrHeadlessUndo`): `doc/sessions.md` holds a `## Undoing a patch` section, states the headless refusal with the text of `ErrHeadlessUndo`, and states the four things `/undo` does not do (`redo`, `/undo <n>`, `directories`, `kirsch run`) by fixed phrase; the page passes test 11. Controls: the section removed; a required phrase removed.

**The existing tests that iterate `Types` or check docs, and what each needs from this deliverable**

| Test | Where | What it reads | Effect of m8-d11 |
| --- | --- | --- | --- |
| `TestNilSlicesEncodeAsEmptyArrays` | `jsonfe_test.go:213` (loop `:232`) | `Types` | none: no entry is added or changed |
| `TestPatchProposedIsAListedLine`, `TestNudgeIsAListedLine` | `:322` (`:324`), `:425` (`:427`) | `Types` | none |
| `TestEveryStringFieldIsScrubbed` | `:742` (`:744`) | `Types` | none |
| `TestEveryEventIsInTypes` | `:879` (`:892`, `:912`, `:920`) | `Types`, `NotEmitted`, `Consumed` | none; the generator is a second reader of `Types` and relies on its docblock (`jsonfe.go:87-89`) |
| the commit e2e test's known-types check | `cmd/kirsch/run_commit_e2e_test.go:303-312` | `Types` | none |
| `TestDocBlocksStartWithTheName` | `internal/event/event_test.go:272` | doc comments of `internal/event` | none; the generator now also fails on a missing comment, so the two agree |
| `TestEventsArePlain`, `TestAllIsComplete` | `event_test.go:151`, `:113` | field kinds, the type list | none; the generator's closed kind set is the same set (`event.go:1-14`) |
| `TestKeyCoverage_PageDocumentsEveryKey` | `internal/config/key_coverage_test.go:215` | `doc/configuration.md` headings and rows | none: no key, heading or row is added |
| the config doc-example tests | `internal/config/doc_examples_test.go:200`, `:251` | the TOML blocks of `doc/configuration.md` | none: no TOML block is added or changed there |
| `TestSlashCoverage` and the two other tests that read `doc/usage.md` | `internal/tui/slash_coverage_test.go:145`, `header_test.go:1798-1810`, `highlight_test.go:2424` | the "Slash commands" section, a footer string, a fixed sentence | none: the moved blocks (`usage.md:668-676`, `:1929-1944`) are outside those |
| `TestImportRules` | `internal/arch/imports_test.go:173` | `go list ../...` | none: the new package is unguarded and imports only allowed edges |

Per-build coverage, the form of `m8-d8-verify-nudge-design.md` section 9:

| New thing | Build | Test, linter or check that iterates over it | Satisfied in |
| --- | --- | --- | --- |
| `scripts/headless-schema` package | A | `go vet ./...`, golangci-lint (`unused` is on, `.golangci.yml:9`: every helper must be used by `main` or a test), gosec (a file read through a variable is G304: the read of the page and of the event source carries a `#nosec` with its reason, or reads a path built from the module root and a constant, and the build says which) | A |
| `escapeMarkdown` | A | test 6a; `unused` (it must be called by `render`) | A |
| `scripts/ci.sh` line 185 gains `doc/headless.md` | A | `bash scripts/ci.sh lint` (whether it runs `shellcheck` is not known from this note, and an agent's run does not include it; the builder states which) and the line's own effect, which **no test runs and is checked by reading** (S2) | A |
| `doc/headless.md` with the region and a stub around it | A | tests 1, 2, 4 | A (a stub page holding the H1, a one-line status and the two markers, so test 1 has a page; build B replaces the stub's text outside the markers) |
| The page's hand-written text (flags, exit codes, stream, schema intro with the width exceptions, driver) | B | tests 8, 10, 11 | B |
| `### Warnings` (12 rows) and the approval file section | B | tests 9, 12 | B |
| Shadow section (flag, refused commands, exit 4 count, the four limits; the `patch_proposed` rows are generated) | B | tests 10 (flag row), 11, 12 (shadow phrases) | B |
| The denial-count difference | B | test 12 (row 12 phrase `exit 4`); test 10 (row 4 words) | B |
| `doc/sessions.md`: checkpoints and `/undo` | C | tests 11, 13 | C |
| `doc/README.md` rows, `usage.md` and `configuration.md` edits, `CHANGELOG.md`, `milestone-8.md:43` | C | test 11 (links), the `## [Unreleased]` count check | C |

## 9. Build split

Each step is reviewed on its own before the next starts.

**The checks, and who runs them (review 3, W5).** `npm run check` is `fmt:check`, `vet`, `lint`, `test` and `screens` (`package.json:7`), and `fmt:check`, `lint` and `screens` go through `scripts/go-tool.sh` and `python3` (`:31`, `:33-35`), which an agent cannot run. **The builder runs, and pastes the tail of, each of:** `go test` on every package it touched (build A also `go test ./scripts/headless-schema`; build B also `./scripts/headless-schema` (tests 8 and 11), `./internal/policy` and `./cmd/kirsch`; build C also `./internal/app` and every package whose test reads a page it edited: `./internal/config`, `./internal/tui`, `./internal/hook`), `go vet ./...`, `bash scripts/ci.sh lint` and `bash scripts/ci.sh security`. **The operator runs `npm run check`** before the PR is marked ready; it adds the gofumpt and goimports check (`fmt:check`, which the builder cannot run), so the builder formats by hand to gofumpt's rules (imports grouped, no blank line at the start or end of a block) and the report says it could not run the formatter. A green builder run is evidence that the tests, vet, lint and gosec are green, and is not a claim that `npm run check` is.

- **Build A. Generator and test.** `scripts/headless-schema/main.go` (`render`, `escapeMarkdown`, the comment reader, `extractRegion`, `spliceRegion`, `writeRegion`, `main`, the `go:generate` line), `main_test.go` (tests 1 to 7, 6a), `doc/headless.md` as a stub, and `scripts/ci.sh` (one word on line 185, section 2.3). **Stub order (S2):** the builder first writes the stub by hand with the two markers and nothing between them, **then** runs `TestRegenerate -regen`, which fills the region; `spliceRegion` refuses a page with no markers, so `-regen` cannot make the page from nothing. The builder runs the break-each-direction procedure of section 2.4 item 4 and pastes it. It touches no other file. After A, `go test ./scripts/headless-schema` is green and the page has a correct schema and nothing else. No doc check of B exists yet, so none can fail.
- **Build B. `doc/headless.md` and its tests.** The rest of `doc/headless.md` (sections 3, 4 and 5.1 of this note: stream, flags and exit table, the schema introduction with the width exceptions, the approval file with its `### Warnings` and the denial count, the shadow section, worktree runs, the verify note in a run, the driver), tests 8 to 12. Every number the page states is taken from a constant or a test, not from this note. The builder re-reads each cited line before relying on it, and writes no text that the code does not say; where a design line and the code differ, the code wins and the report names the row. `doc/wiki/` is not touched. It does not touch `usage.md`, `configuration.md` or `CHANGELOG.md` (build C), so the pages that link to the moved text are unchanged until C.
- **Build C. Sessions page, the other pages, CHANGELOG, plan text.** `doc/sessions.md` (section 5.1) and test 13, the edits to `doc/usage.md` and `doc/configuration.md` (section 5), the `doc/README.md` rows, `CHANGELOG.md` (section 6), `plan/milestones/milestone-8.md:43` and `plan/PROGRESS.md`, and test 11 extended to `sessions.md` and to the links from the edited pages. `README.md:66` is not edited (Q26).

## 10. Open questions, restrictive defaults

**The reading of "restrictive" used throughout**: add no code to a shipped package, state nothing the code does not, duplicate no text that can drift, and test what the page claims. Where the two pull apart, the one that adds less to `internal/` wins.

| ID | Question | Default taken | Other way |
| --- | --- | --- | --- |
| Q1 | Where do the schema's descriptions come from? | The Go doc comments of `internal/event`, read from source: the type's comment whole, and a field's comment where it has one (two fields). Nothing is added to `jsonfe.go` or `internal/event`. | A hand-written `Summary` on each `TypeEntry` (plainer text, but 26 new strings and a second source of truth); or struct tags. |
| Q2 | What columns does a field table have? | Field (JSON name), Go field, Type, Present, Notes. The Go field column is there because the prose uses Go names. | JSON names only, with the prose rewritten. |
| Q3 | Where does the generator live? | A `package main` under `scripts/headless-schema/` with its test in the same package; no `internal/` package. | An `internal/headlessdoc` package the script and the test both import (testable as a library, but a new shipped-tree package and a new arch entry). |
| Q4 | How is the page regenerated, and can CI write it? | The operator runs `go generate ./scripts/headless-schema`; a test can rewrite the region only when given `-regen` or `KIRSCH_REGEN`. CI sets neither, so CI only compares; `ci.sh` also fails if the page moved (Q12). | A `scripts/` shell wrapper (an agent cannot run it). |
| Q5 | The driver example's language, and is it run? | Shell with `jq`, at most 36 lines, read by a test and never executed. | Go (longer); run it in CI with `jq` (a dependency of every runner, skipped silently where missing). |
| Q6 | Does the page name "Bishop"? Does the hygiene test's denylist? | No to both (review 3-r, W5; the orchestrator's restrictive choice). The page says "a driver". No product, harness or service is named in the repository's docs, code or tests, and the test's list is the hooks test's list with nothing added. The operator may revisit. | Name it on the page, against the rule of the m8-d8 note; or add it to the test's denylist (which itself names it). |
| Q7 | Where is the approval file documented? | In `doc/headless.md`, as a section of the run page, with a keys table tested against `fileTopKeys`, `filePatchKeys` and `fileCommandKeys` and examples parsed by `ParseFile`. | A page of its own. |
| Q8 | What does `usage.md` keep of the two paragraphs it hands over? | One or two sentences and a link each; the moved text lives only in `headless.md`. The card, triggers and tool rules stay. | Keep both, duplicated (drifts). |
| Q9 | Does `configuration.md` gain a key, a row or a section? | No. One sentence in `[verify]` and a link in "Worktrees". No headless key exists. | A "Headless runs" section that re-lists the keys a run reads. |
| Q10 | How many CHANGELOG bullets, and where? | Two, under `### Added` of the single `## [Unreleased]`; none under `### Changed` or `### Security`. | One bullet; or a bullet under Changed for the `usage.md` move. |
| Q11 | Does the page's non-schema text get tests? | Yes: flags, exit codes, approval keys, samples, hygiene, links, the approval-file warnings and the shadow limits (tests 9 to 13). | Only the schema, as the row says. |
| Q12 | Does `scripts/ci.sh` change? | Yes, one word: `doc/headless.md` joins the `git diff --exit-code` line (`ci.sh:185`), as `testdata/session-export` does for the same `KIRSCH_REGEN` case. The check itself is `go test ./...` in the existing `test` job. (Review 3, W4 reversed the first default.) | Leave `ci.sh` alone and rely on CI setting neither `-regen` nor `KIRSCH_REGEN`. |
| Q13 | How does the wire check get a line for each type? | By sending a zero value through the real frontend, with `tool_output` sent non-empty and the `ErrLinesLost` of an unanswered request ignored. | Call the unexported `encodeEvent` through an `export_test.go` (adds a test-only export to `jsonfe`). |
| Q14 | Is standard error documented as a format? | No: named as unstable (`run.go:17-19`), with three example lines. | Specify it. |
| Q15 | Is the session file's `nudge` or `commit` line documented in `headless.md`? | No: that is the session file's page (`usage.md` "Exporting a session" and the spec). `headless.md` covers the stream and the approval file. | Document the session lines. |
| Q16 | Do the wiki pages change? | No; a release-prep item, as in m8-d8. | Update the wiki in this deliverable. |
| Q17 | Does the page say a driver can answer approvals? | No: the stream is output only; the approval file is the only answer (`jsonfe.go:1-9`). | n/a |
| Q18 | In what order are the types listed? | `Types` order, which is the order of `jsonfe.go:91-121`. | Alphabetical; stream order. |
| Q19 | What happens to a doc comment that a table cell cannot hold? | The generator fails (a `|`); a comment's line breaks become spaces. | Escape the pipe. |
| Q20 | Does build A leave a page behind? | Yes: a stub with the markers, written by hand first and filled by `-regen` (S2), so test 1 has a page and A is green on its own; B replaces the text outside the markers. | Build A creates no page and test 1 is skipped until B (a test that can skip cannot fail). |
| Q21 | Are Markdown and HTML in a doc comment passed through or escaped? | Escaped by `escapeMarkdown` (`&`, `<`, `>`, and a backslash before `\`, `` ` ``, `*`, `_`, `[`, `]`), tested by `TestRenderEscapes` (review 3, W3). A comment that needs real Markdown is edited in the Go source. | Pass through (drops `<branch>`); render descriptions in a code span (a paragraph of code). |
| Q22 | Where do the approval file's security warnings go, and what pins them? | A `### Warnings` subsection of `## The approval file`, directly after the keys table, ahead of every example, carrying all 12 rows of section 4; test 12 requires the section's place and each row's phrase (review 3, C1). | A separate Security section at the end of the page (far from the format); no test (drifts). |
| Q23 | Are the deferred doc items of m8-d3, m8-d4 and m8-d6 delivered here or deferred again? | Delivered (operator's direction, review 3, W1): shadow and denial count in `headless.md` (build B), `sessions.md` and `/undo` prose in build C (section 5.1). | Defer each to m8-d12 or to a later milestone, listed in the DEBRIEF. |
| Q24 | Does `doc/sessions.md` move text from `usage.md`? | No. It holds the checkpoint and `/undo` reference and a map of where the other session topics are documented; `usage.md` keeps its text and the one-row `/undo` entry gains a link. | Move the session sections of `usage.md` into it (a large diff against `TestSlashCoverage` and other tests that read `usage.md`). |
| Q25 | Is the "no width limit" sentence kept? | Only with its exceptions: the three tool `target` fields (single line, tabs expanded, each line cut at the render width) and commit `subject` and `detail`; a test requires the page to name all five (review 3, W2). | Drop the width sentence. |
| Q26 | Does build C edit `README.md:66` ("non-interactive `kirsch run` later") and `milestone-8.md:48` (`--approve .kirsch/policy.toml`)? | No. Both go to m8-d12 (release notes and README pass), as the design of m8-d3 U18 (`:653`) already routes the second. The build report names them. Restrictive: a page owned by another deliverable is not edited here. | Edit `README.md:66` in build C (one line, safe) and `milestone-8.md:48`. |
| Q27 | Which checks does a builder run, and who runs `npm run check`? | The builder runs `go test` on the touched packages, `go vet ./...`, `bash scripts/ci.sh lint` and `bash scripts/ci.sh security`; the operator runs `npm run check` (includes `fmt:check`, `screens`), which agents cannot (review 3, W5). | Gate each build on `npm run check` (agents cannot satisfy it). |
| Q28 | Does the exit-code table list every cause of exit 4? | Yes: a denial (counted with a file, in shadow, or reaching `Decide`), a failed `block` hook and a read-only state; test 10 requires `denied`, `block`, `read-only` in the row (review 3, W7). | One cause ("denied by policy"), as the first draft of the driver example said. |
| Q29 | How does the driver example's test know the exit codes without importing `package main`? | From the page's own exit table, which test 10 (in `cmd/kirsch`) checks against the constants (W6). | `go/parser` on `run_observe.go` from the scripts package (a second reader of the same file). |

**Open items I could not settle from the code**, for the reviewer:

- **The driver block is not run.** Shell and `jq` syntax errors would pass every test here. A one-off check by the builder on a machine with `jq` is not a gate; it is the residual risk of Q5.
- **I read only the width contract of the m8-d1 design** (`:1294-1300`, `:1394-1419`) and not the rest of it or `m85-d9-headless-design.md`, which hold the stream contract in full. Every hand-written claim above is from the code; the builder must re-read the same code for any further claim (for example the order of notices after `session_started`) and must not take one from a design note.
- **The exact wording of an error that the loader prints** for a refused location (`run_approve.go:140` onward) was not read; the page says only that a refused file is named with a fixed reason. The builder reads the code before quoting one.
- **Whether the descriptions read well enough from doc comments** (Q1) is a judgement for the operator once the generated page exists; the fallback is an edit of the doc comments, which is a one-file change and regenerates cleanly.

## 11. What is not in this deliverable

- No change to `internal/jsonfe`, `internal/event`, `internal/policy`, `internal/app` or `cmd/kirsch` production code; the builds add a `scripts/` package, tests, documents and one word of `scripts/ci.sh`.
- No new event type, session line, flag, config key or exit code.
- No documentation of the session file's line types.
- No wiki change, no release notes, no tag, no `README.md` or `milestone-8.md:48` edit (m8-d12, Q26).
- No run of the driver example, and no `jq` dependency in CI.

## 12. What review 3 changed

| Finding | Where answered |
| --- | --- |
| C1 (security warnings) | section 4, "Warnings" table (12 rows) and "The denial count"; test 12 (section 8); Q22 |
| W1 (deferred doc work) | section 5.1; builds B and C (section 9); coverage table; Q23, Q24, Q26 |
| W2 (width exceptions) | section 1.5; test 11; Q25 |
| W3 (Markdown/HTML escaping) | section 1.3, last paragraph; test 6a; Q21 |
| W4 (`ci.sh` golden line) | section 2.3; Q12; build A's file list |
| W5 (checks a builder runs) | section 9 and the second bullet of the opening list; Q27 |
| W6 (exit constants from `package main`) | section 3, test 8 (d); Q29 |
| W7 (exit 4 causes) | section 3 after the sketch; section 7, exit codes; Q28 |
| Suggestions taken | S2 (section 9, build A), S5 (section 4, end), S6 and S7 (section 2.1), S8 (section 3 sketch), S9 (section 4 location paragraph, Q26) |
| Suggestions not taken | S1, S3, S4, S10, S11: recorded by the review, not required |

### Review 3-r (fix round 2 of 2)

| Finding | Where answered |
| --- | --- |
| C1 (header comment vs no raw `<`) | section 1.3 last paragraph, section 2.2, test 6a: line 1 of the region is the fixed header, exempt by position; lines 2 onward hold no raw `<` |
| W1 (warning 3 contradicted the code) | section 4, warnings row 3 rewritten; phrase `refused for every command`; test 12 mutation |
| W2 (test 12 scope) | test 12: scope, not exclusivity |
| W3 (`commit`-only example refused) | section 4, the example paragraph; test 9: `#### A file the code refuses` heading is the mechanism |
| W4 (commit `description`) | section 1.5, third bullet; test 11 |
| W5 (`Bishop` in a test) | test 11 (no name added); Q6 |
| W6 (location-rule limits) | section 4, warnings row 10 (phrases `bind mount`, `renamed between`); location paragraph |
| Suggestions taken | S1 (section 1.3), S2 (coverage table), S3 (test 11 package; test 8(d) skips `*)`), S4 (section 3, after the sketch) |
| Suggestion not taken | S5 (citation drift; not re-read in this round) |
