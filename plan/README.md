# Kirsch — Build Plan & Progress

This folder holds **everything needed to build Kirsch**: the locked v0.1 spec,
the architecture and UI specs, the ADRs, and the per-milestone instruction
sets. It is scaffolding for the builder.

[`doc/`](../doc/) is reserved for **documentation for people using Kirsch** —
install, configuration reference, keybindings, troubleshooting. Usage documentation
([`usage.md`](../doc/usage.md)) landed early because the help overlay inside the
program pointed readers at that file, so leaving it absent meant shipping a pointer
to nothing. The rest of `doc/` was added during Milestone 5, once there was a
working system to document. If you are wondering which folder something belongs in, ask:
*is this for someone building Kirsch, or someone using it?* Building → `plan/`.
Using → `doc/`.

## Contents

| Document | Purpose |
|---|---|
| [`START-HERE.md`](START-HERE.md) | Your entry point — read this first. Routes you through the documents in the right order. |
| [`PROGRESS.md`](PROGRESS.md) | Live status — who is working what, what is blocked, what is done. The single source of truth for "where are we". From Milestone 6, its tick counts come from [`scripts/plan-status.sh`](../scripts/plan-status.sh). |
| [`spec/`](spec/) | The locked v0.1 specification — contract, architecture, TUI spec, and screen reference. What Kirsch is and how it must behave. See [`spec/README.md`](spec/README.md) for the index and what each document answers. |
| [`process/`](process/) | Shared development practices — working agreements for divided work, and code standards for Go. See [`process/README.md`](process/README.md) for the index. |
| [`testing/`](testing/) | How to verify Kirsch — manual walkthroughs per milestone, what the automated suite covers, and the security tooling. See [`testing/README.md`](testing/README.md) for detail. |
| [`adr/`](adr/) | Architecture decision records, documenting why major design decisions were made. See [`adr/README.md`](adr/README.md) for the index and what an ADR is. |
| [`milestones/`](milestones/) | Per-milestone instruction sets. See [`milestones/README.md`](milestones/README.md) for the confidence levels and how milestones map to shipped code. |
| [`docs-site-plan.md`](docs-site-plan.md) | Planning only, nothing built: how the user documentation in `doc/` would be restructured, built as a website on release tags, and published, with the operator's open decisions. |

## Milestone Instruction Sets

Kirsch is built in eleven milestones, numbered 0 to 10, with a UX round (v0.1.2 to v0.1.5) between Milestones 5 and 6. Live status lives in [`PROGRESS.md`](PROGRESS.md). The milestone instruction sets, their confidence levels, and the links to each milestone's document live in [`milestones/README.md`](milestones/README.md).

The milestones after Milestone 5 are planned in [`build-plan-v0.2-v0.6.md`](build-plan-v0.2-v0.6.md), filed 2026-10-30 together with its amendments and ADRs, and drafted ahead at the operator's request, as earlier milestones were under amendment 50. Milestone 6 is complete (v0.2.0 released 2026-12-17; v0.2.1 released 2026-12-22), and Milestone 7 started on 2026-12-22, with m7-d1 done the same day: LM Studio and OpenCode Go chat are recorded, and Ollama is CONSTRUCTED from docs and PARTIAL (no reasoning, usage-at-end, finish_reason or [DONE]); the Done-when is met for Ollama only by the operator's decision D-m7-d1-ollama-partial of 2026-12-22; LM Studio returns 200 for an unknown model, so the only error recording is OpenCode Go's; m7-d2 took no usage, reasoning, finish_reason or stream-end rules from the Ollama files; m7-d1 is merged (PR #19); m7-d2 was done and merged on 2026-12-22 (PR #20; mission 2026-12-22-kirsch-m7-d2-openai-chat), m7-d3 was done and merged on 2026-12-22 (PR #21, `57283da`; mission 2026-12-22-kirsch-m7-d3-adapter-registry), m7-d4 was done and merged on 2026-12-22 (PR #25, `08e664e`), m7-d5 on 2026-12-23 (PR #26, `a2c044a`), m7-d6 on 2026-12-23 (PR #27, `546f609`; follow-up PR #28, `c9e7097`), m7-d7 on 2026-12-23 (PR #33, `911e6ff`), m7-d8 on 2026-12-23 (PR #35, `1ba850b`; follow-up PR #36, `097d904`), m7-d9 on 2026-12-24 (PR #37, `ba31e10`) and m7-d10 (docs and ADR) on 2026-12-24 (PR #38, `8c33bb8`; mission 2026-12-24-kirsch-m7-d10-docs), the m7-d11 prep (the acceptance checklist) on 2026-12-24 (PR #39, `449a26e`; mission 2026-12-24-kirsch-m7-d11-prep), the release prep was merged on 2026-12-24 (PR #40, `ec72d2f`; mission 2026-12-24-kirsch-v030-release-prep), and m7-d11 (acceptance and tag) is done: v0.3.0 was tagged on `ec72d2f` and released on 2026-12-24, and Milestone 7 is complete; Milestone 8 — Headless and Milestone 8.5 — Hooks started on 2026-12-24 and release together as v0.4.0; m8-d7 moved to Milestone 8.5, whose design note is [`milestones/milestone-8.5-hooks.md`](milestones/milestone-8.5-hooks.md) (Milestone 5 closed with `v0.1.0` tagged 2026-11-17; v0.1.5 released 2026-11-24). Live status is in [`PROGRESS.md`](PROGRESS.md).

Milestone instruction sets are normally written **one at a time**, each authored
after the previous milestone lands, because detail written three milestones
ahead is usually wrong by the time anyone reads it.

M2, M3 and M4 were drafted together on 2026-09-12 at the owner's request, so
that trade has been made deliberately and is recorded as plan §11 amendment 50.
**M0–M5 are complete** — with one exception: GitHub CI on the tagged commit was red on its security job (GO-2026-6859). v0.1.1 fixes it. (Tag `m4`, 2026-10-23; M5 ends with tag `v0.1.0`, 2026-11-17.) Each of the
drafted instruction sets carried a status banner saying how far it could be
trusted: **M2 was executable as written**, M3 was settled in shape but
provisional in detail, and M4 was a scope statement that was rewritten into a
detailed instruction set on 2026-10-13. The evidence for the caution is close to hand — Milestone 1 produced seven
amendments correcting instructions written just *one* milestone ahead.

Re-read the next milestone's document against the code before starting it, and
amend rather than work around a mismatch.

## Live Status

Live status — who is working what, what is blocked, what is done — lives in [`PROGRESS.md`](PROGRESS.md). It is the single place to look for "where are we", and it is edited one cell at a time as work actually changes rather than batch-updated at the end of a milestone.

**From Milestone 6** (ADR 0009, 2026-10-29), the tick counts and the "where are we" narrative are built by `bash scripts/plan-status.sh FILE...` (also `npm run plan:status -- FILE...`), not typed by hand. `PROGRESS.md` keeps its deliverables table, with the Owner and Status cells used for claiming work, and the claim procedure is unchanged. Milestones 0 to 5 keep their existing status text as the record. The layout is set out in [`adr/0009-planning-layout-from-m6.md`](adr/0009-planning-layout-from-m6.md).

A milestone is **Complete** only when every box in its instruction set's final
acceptance checklist is ticked, `go test ./...` is green, and CI is green. Not
before. A milestone that is "basically done except for tests" is in progress.

## Verifying

```bash
npm run check      # fmt + vet + lint + test + screens — the pre-commit gate
npm run security   # vulnerabilities, static analysis, secret scan
npm run fuzz       # property tests over the untrusted-input surfaces
```

[`testing/`](testing/) has the detail: a manual walkthrough per milestone, a
reference for what the automated suite does and does not cover, and how to
triage what the security tooling reports. Three real defects have come out of
that tooling so far — all recorded in §11 amendments 51–53, and none of them
found by reading the code.

## Rules for the builder

1. **One milestone at a time, in order.** Complete the acceptance checklist
   before starting the next one.
2. **Do not build features from later milestones early**, and do not build
   anything from the plan's out-of-scope list (§1).
3. **The plan is the spec; the UI spec is law for anything visual.** Where an
   instruction set and [`spec/ui-spec-v0.1.md`](spec/ui-spec-v0.1.md) appear
   to conflict, the spec wins — flag the conflict rather than guessing.
   [`spec/kirsch-ui-screens.md`](spec/kirsch-ui-screens.md) is the render target for
   that law: build the TUI to match those grids, and capture golden files
   against them. A screen that disagrees with the spec is the screen's bug —
   fix the screen, never the spec, and never split the difference in code.
4. **If a task seems to need a package from a later milestone, stop.** Check
   the package build order table in plan §2. Either the dependency is real
   (and the plan needs amending) or the task is out of scope.
5. **Amend, don't drift.** A decision that contradicts the plan gets written
   into the plan's Amendment Log (§11), not left in a commit message.
