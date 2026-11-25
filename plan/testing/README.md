# Kirsch — Testing

Everything about verifying Kirsch: the commands, the manual walkthroughs, what
the automated suite actually covers, and how the security tooling is wired.

| Document | Use it when |
|---|---|
| [`manual/completed/milestone-0.md`](manual/completed/milestone-0.md) | Sitting down to check the TUI by hand |
| [`manual/completed/milestone-1.md`](manual/completed/milestone-1.md) | Checking the workspace engine and read-only tools by hand |
| [`manual/completed/milestone-2.md`](manual/completed/milestone-2.md) | Checking the approval flow and write tools by hand |
| [`manual/completed/milestone-3.md`](manual/completed/milestone-3.md) | Checking the provider interface, endpoints, and agent state machine by hand |
| [`manual/completed/milestone-4.md`](manual/completed/milestone-4.md) | Checking the task loop, sessions, and compaction by hand |
| [`manual/completed/milestone-5.md`](manual/completed/milestone-5.md) | Checking Milestone 5 (polish + release) by hand. Planning-time skeleton, expanded as each deliverable lands |
| [`manual/completed/ux-round-v0.1.md`](manual/completed/ux-round-v0.1.md) | Checking the UX round (v0.1.2–v0.1.5) by hand. Complete; operator tested in combined runbook (commit bbe70cf, 2026-11-23). Reference only. |
| [`manual/user-testing/milestone-5-donovan.md`](manual/user-testing/milestone-5-donovan.md) | The operator's plain step-by-step test checklist for M5. Setup: `source scripts/m5-test-env.sh`. Start at [`../milestones/completed/milestone-5-start-here.md`](../milestones/completed/milestone-5-start-here.md). |
| [`manual/milestone-6.md`](manual/milestone-6.md) | Living checklist for Milestone 6 (More than one model). Updated as deliverables land; create a dated results file from relevant sections before each test run |
| [`manual/user-testing/milestone-6-sprint-1-donovan-2026-11-25.md`](manual/user-testing/milestone-6-sprint-1-donovan-2026-11-25.md) | Your Sprint 1 test for Milestone 6 (m6-d1, m6-d2, m6-d3). Start with `source scripts/m6-test-env.sh`. |
| [`automated-tests.md`](automated-tests.md) | You want to know what the suite covers, and what it deliberately does not |
| [`security.md`](security.md) | Running the security tooling, or triaging what it reports |

## The commands

Kirsch is a Go project. `npm` is here only as a familiar front door — every
script is a thin wrapper around a `go` or `bash` command, and nothing in the
build depends on Node.

```bash
npm run tools        # install the security and lint tooling (one-off)

npm run check        # fmt + vet + lint + test + screens — the pre-commit gate
npm run ci           # check + security + race
npm run ci:local     # every CI job, run locally (scripts/ci.sh all) — what CI runs

npm test             # go test ./...
npm run test:race    # the same under the race detector
npm run test:cover   # coverage summary
npm run fuzz         # run every fuzz target for 30s each
npm run security     # vulnerabilities + static analysis + secret scan

npm start            # run Kirsch against the current repository
npm run start:debug  # ...with the debug log enabled
```

Without Node, read `package.json` — each script is one line and can be pasted
straight into a shell.

## Dividing the Test Burden — Two Developers

When two developers work on the same milestone, testing splits three ways:

### Automated Tests — With the Deliverable

Each deliverable owns its automated tests. The person who writes code is responsible for writing and maintaining the tests that go with it. `npm run check` before every commit is individual work, not shared.

The test suite is the specification: a test that passes means the code meets its specification. When a test fails, something in the code changed or something in the spec needs to be clarified first. Running tests locally is how you know the code is ready for review.

### CI — The Shared Arbiter

Pull requests run CI automatically. CI runs each job in `.github/workflows/ci.yml` as `bash scripts/ci.sh <job>`, and `npm run ci:local` runs the same jobs on your machine. The test job includes the race detector. CI must pass before merging. Neither developer's local green is authoritative over CI. If your code passes locally but fails CI, there is something about the shared environment that you missed. Read the CI logs and fix it.

Never merge a pull request with red CI.

### Manual Walkthroughs — Where a Second Person Is Most Valuable

A manual walkthrough exists to catch what automation cannot — whether it feels right, whether the colours are legible on your terminal, whether an error message tells you what to do next. The person who built a deliverable is the worst person to judge that, because they know what they meant.

**Recommend that the manual walkthrough for a milestone is run by whoever did not build the bulk of it.** The fresh eye catches inconsistencies and surprises that the builder steps over. Where both developers built parts of a milestone, run the walkthrough independently and compare your findings — two independent runs of the same checklist is the single highest-value thing two people can do here that one person cannot.

### Security Tooling and Fuzzing — Specific Responsibility

**Before merging anything that touches paths, ignore rules or tool input:** `npm run security` and `npm run fuzz`. Both have found real bugs in this codebase, and both found them in inputs nobody had thought to write a test for:

- Fuzzing found the path denylist was bypassable by changing case — `.ENV` read the real `.env` on macOS (plan §11 amendment 51).
- `gosec` found that a `.gitignore` which is itself a symlink escaped the workspace (amendment 53).
- `govulncheck` found two containment escapes in the standard library and set the toolchain floor in `go.mod` (amendment 52).

Assign one developer to run security and fuzz on every PR that could affect paths, tool input handling, or external resources. The other continues with the next deliverable. It is not both developers' job.

### Milestone-Level Verification — Once at the End

A deliverable's "done when" statement is checked by its owner at handover — that is individual verification. The milestone's final acceptance checklist (Task 9 in each instruction set) is run **once**, at the end of the milestone, by whoever closes the milestone. It is not checked per deliverable.

## From Milestone 6 — Living Checklists and Results

From Milestone 6 (ADR 0009, 2026-10-29), manual testing works in these parts:

- **One living checklist per feature area.** It holds no ticks. It replaces the per-milestone master and operator copy.
- **One dated results file per test run.** Before a run, the crew copies the checklist sections for that run into a new results file, with every box unticked. The results file keeps the operator's evidence apart from the checklist.
- **Only the operator ticks.** No agent ticks a box in a checklist or a results file.

The exact file names are settled when Milestone 6 is planned. The walkthrough convention below is the record for Milestones 0 to 5. The full layout is in [`../adr/0009-planning-layout-from-m6.md`](../adr/0009-planning-layout-from-m6.md).

## The Walkthrough Convention — How We Keep Records

The master walkthrough (`manual/milestone-N.md`) is always blank — it is the template. Completed runs are saved with the developer's name.

**To run a walkthrough:**

1. Copy the master to a named file: `cp manual/milestone-N.md manual/user-testing/milestone-N-<yourname>.md`
2. Tick your copy as you verify each item.
3. Commit both files: the blank master and your completed run in `user-testing/`.

**Why this matters:**

- Two people ticking the same file causes conflicts in git, and one person's run overwrites the other's record. Named copies prevent that.
- The master stays unticked. It is the template for the next run.
- Completed runs are kept, not deleted. They are the record of what was verified and by whom.
- Before you tick an item, you've actually checked it. A ticked box means "I tested this and it works".

## Outstanding Verification

Seven manual walkthrough checks remain unticked from Milestone 0 testing:

- `testing/manual/user-testing/milestone-0-donovan.md` — seven unticked items: all are the `Ctrl+G` / `g` / `G` re-pin checks. These were added by a later mission that built the re-pin feature, so they postdate the original walkthrough run rather than having been skipped.

The milestone-1 unticked item ("Outside a repository it refuses with a message naming `--workspace`") is the failure path for workspace detection. The operator has confirmed Milestones 0 and 1 are tested and is moving forward; close these unticked items as part of Milestone 2's acceptance work or afterward as a cleanup step.

**Milestone 4 walkthrough check, resolved (m5-d1):** the operator's walkthrough marked one check ❌ — the narrow-width status-bar fallback (`user-testing/milestone-4-donovan.md`, §9 step 11, line 1042). It recorded a wrong expectation, not a code defect. The spec says no token figure below 80 columns (`plan/spec/ui-spec-v0.1.md` §2.2), and the status bar drops the tokens there. The operator kept the spec (O1). m5-d1 (mission-20261027-03) extended the existing test `TestSessionUsageNarrowLayoutFallsBackToSessionTotal` (widths 79, 60, 59 and 30 columns, and a cost check). No product code changed; only the test file did. See [`../PROGRESS.md`](../PROGRESS.md) and [`../milestones/completed/milestone-5.md`](../milestones/completed/milestone-5.md).

## The One Rule Worth Repeating

**A test double must not be more forgiving than the thing it replaces.**

Milestone 1 lost an afternoon to a deadlock that existed only in the real
program, because the test double for `program.Send` was a buffered channel and
could not express blocking. Every test passed. Plan §11 amendment 46 has the
detail; [`automated-tests.md`](automated-tests.md) describes how the harness was changed so it would
catch it.

The same rule applies to tests themselves. When a test is meant to catch a
specific bug, break the fix and confirm the test fails. Two tests in this
repository were verified that way, and both would otherwise have been decorative.

## What to Run, and When

**Before every commit:** `npm run check`. Fast. It does not match CI exactly; `npm run ci:local` runs what CI runs.

**Before a pull request:** Run the full pre-merge gate:
```bash
npm run check      # fmt + vet + lint + test + screens
npm run security   # (if touching paths or tool input)
npm run fuzz       # (if touching paths or tool input)
```

**Before calling a milestone done:** The manual walkthrough for that milestone (run by the developer who did not build most of it, or independently by both if you both built parts), plus the milestone's acceptance checklist in the relevant `milestones/milestone-N.md` file.
