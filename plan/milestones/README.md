# Milestone Instruction Sets

This folder holds the per-milestone instruction sets for building Kirsch — one file per milestone, each containing the deliverables and the detailed tasks.

## Milestones At A Glance

| Milestone | Title | Confidence | Notes |
|-----------|-------|-----------|-------|
| 0 | Repo skeleton + static TUI prototype | Executed | Instructions tested in the field. All acceptance checklist items verified. |
| 1 | Workspace engine + read-only tools | Executed | Instructions tested in the field. Eight unticked walkthrough items noted in [`../testing/README.md`](../testing/README.md#outstanding-verification); see that section for detail. |
| 2 | Patches, commands, approvals | Executed | Complete. See [`../PROGRESS.md`](../PROGRESS.md) for deliverable status and task breakdown. |
| 3 | Provider + agent loop | Executed | Complete. Written before Milestone 2 landed; see [`../PROGRESS.md`](../PROGRESS.md) for deliverable status. |
| 4 | Real task loop + sessions | Executed | Complete and operator-accepted 2026-10-23 (tag `m4`). The narrow-width status-bar fallback, carried to Milestone 5 as m5-d1, was resolved on 2026-10-27 as a wrong expectation, not a code defect (see [`../PROGRESS.md`](../PROGRESS.md)). |
| 5 | Polish + release (v0.1.0) | Executed | Complete — with one exception: GitHub CI on the tagged commit was red on its security job (GO-2026-6859). v0.1.1 fixes it. v0.1.0 tagged on commit `492bd17` and published 2026-11-17. v0.1.1 (Go 1.26.11) fixed it, tagged and published 2026-11-19. Instruction set and testing skeletons written 2026-10-23–24 (mission-20261023-06). Which deliverables are done, and what is still open, is in [`../PROGRESS.md`](../PROGRESS.md), the live status file. Complete definition is in `milestone-5.md`. (See section below.) |
| — | UX round (v0.1.2–v0.1.5) | Executed | Complete. v0.1.5 released 2026-11-24. Written 2026-11-19 (mission-20261119-03) from [`../pre-m6-ux-notes.md`](../pre-m6-ux-notes.md). Definition: [`completed/ux-round-v0.1.md`](completed/ux-round-v0.1.md). |
| 6 | More than one model (v0.2.0) | Executed | Complete: v0.2.0 released 2026-12-17 and v0.2.1 released 2026-12-22; operator acceptance complete 2026-12-22. Written 2026-10-30 (mission-20261030-05) from [`../build-plan-v0.2-v0.6.md`](../build-plan-v0.2-v0.6.md). Definition: [`milestone-6.md`](milestone-6.md). Start: [`milestone-6-start-here.md`](milestone-6-start-here.md). |
| 7 | More than one wire (v0.3.0) | Executed | Complete: v0.3.0 released 2026-12-24. Written 2026-10-30 (mission-20261030-05) from [`../build-plan-v0.2-v0.6.md`](../build-plan-v0.2-v0.6.md). Started 2026-12-22: Sprint 0 is recorded (mission 2026-12-22-kirsch-m7-sprint-0: ADR 0011 accepted, O33–O35). m7-d1 is done (mission 2026-12-22-kirsch-m7-d1-chat-probe): LM Studio and OpenCode Go chat (minimax-m3.1-flash) are recorded; its Done-when is met for LM Studio and the gateway, and for Ollama only by the operator's decision D-m7-d1-ollama-partial in [`../PROGRESS.md`](../PROGRESS.md); Ollama is CONSTRUCTED from docs and PARTIAL, with no reasoning, usage-at-end, finish_reason or [DONE] (operator decision 2026-12-22); LM Studio returns 200 for an unknown model, so the only error recording is OpenCode Go's, an error response (HTTP 400, JSON body, before any stream), and no recording shows a mid-stream SSE error event; m7-d2 took no usage, reasoning, finish_reason or stream-end rules from the Ollama files. m7-d1 is merged (PR #19). m7-d2 is done and merged on 2026-12-22 (PR #20; mission 2026-12-22-kirsch-m7-d2-openai-chat); m7-d3 is done and merged on 2026-12-22 (PR #21, `57283da`; mission 2026-12-22-kirsch-m7-d3-adapter-registry); m7-d4 is done and merged on 2026-12-22 (PR #25, `08e664e`); m7-d5 on 2026-12-23 (PR #26, `a2c044a`); m7-d6 on 2026-12-23 (PR #27, `546f609`; follow-up PR #28, `c9e7097`); m7-d7 on 2026-12-23 (PR #33, `911e6ff`); m7-d8 on 2026-12-23 (PR #35, `1ba850b`; follow-up PR #36, `097d904`); m7-d9 on 2026-12-24 (PR #37, `ba31e10`); m7-d10 (docs and ADR) on 2026-12-24 (PR #38, `8c33bb8`; mission 2026-12-24-kirsch-m7-d10-docs); the m7-d11 prep (the acceptance checklist) on 2026-12-24 (PR #39, `449a26e`; mission 2026-12-24-kirsch-m7-d11-prep); the release prep was merged on 2026-12-24 (PR #40, `ec72d2f`; mission 2026-12-24-kirsch-v030-release-prep); m7-d11 (acceptance and tag) is done: v0.3.0 was tagged on `ec72d2f` and released on 2026-12-24, and Milestone 7 is complete. Live status is in [`../PROGRESS.md`](../PROGRESS.md). Definition: [`milestone-7.md`](milestone-7.md). |
| 8 | Headless (v0.4.0) | Executable | Written 2026-10-30 (mission-20261030-05) from [`../build-plan-v0.2-v0.6.md`](../build-plan-v0.2-v0.6.md). Started 2026-12-24; releases together with Milestone 8.5 as v0.4.0. m8-d7 (hooks) moved to Milestone 8.5. Definition: [`milestone-8.md`](milestone-8.md). |
| 8.5 | Hooks (v0.4.0, with Milestone 8) | Executable | Design note written 2026-12-24 (mission 2026-12-24-kirsch-m8-5-hooks-design) from the operator's hooks spec; replaces m8-d7 and answers O36. Definition: [`milestone-8.5-hooks.md`](milestone-8.5-hooks.md). |
| 9 | Front ends and machines (v0.5.0) | Executable | Written 2026-10-30 (mission-20261030-05) from [`../build-plan-v0.2-v0.6.md`](../build-plan-v0.2-v0.6.md). Not started. Definition: [`milestone-9.md`](milestone-9.md). |
| 10 | Review and memory (v0.6.0) | Executable | Written 2026-10-30 (mission-20261030-05) from [`../build-plan-v0.2-v0.6.md`](../build-plan-v0.2-v0.6.md). Not started. Definition: [`milestone-10.md`](milestone-10.md). |

Live status for each milestone lives in [`../PROGRESS.md`](../PROGRESS.md).

## How Confidence Levels Work

**Executed** (M0–M6) — These milestones have shipped. The instructions reflect what was actually built. Future reference purposes only.

**Executable** — Written once before building, with amendment expected as the builder's constraints meet the plan's shape. Unlike Executed, these instructions describe the planned approach before implementation reshapes the design. M2 and M3 were at this level before they shipped.

**Outline** — A scope statement rather than a detailed instruction set. Expect to do real architectural work to break it down further. No amendments needed — the whole thing may be substantially rewritten as understanding grows. M4 was at this level until its detailed rewrite on 2026-10-13.

## Milestone 5 (complete)

The instruction set is written (mission-20261023-06). [`completed/milestone-5.md`](completed/milestone-5.md) carries the deliverables, the decisions table and the waves. Each deliverable is a seed for one mission, and the file's Deliverables table names them. Live status is in [`../PROGRESS.md`](../PROGRESS.md). Start with [`completed/milestone-5-start-here.md`](completed/milestone-5-start-here.md) — the plain-language front door: where Milestone 5 is, what to do next, the prompt to paste, and which piece can start.

## Milestone 6 (complete)

The instruction set is written (mission-20261030-05). [`milestone-6.md`](milestone-6.md) carries the goal, the scope, the operator decisions table, and the deliverables. Live status is in [`../PROGRESS.md`](../PROGRESS.md). [`milestone-6-start-here.md`](milestone-6-start-here.md) is the front door: the Sprint 0 record and the deliverables table. The Sprint 0 decisions were recorded on 2026-11-25 (mission-20261125-01): O30–O32 (see the milestone document), ADR 0010 accepted, and A1–A5 and A7 recorded as amendments 91–95 and 97 in `plan/spec/kirsch-plan.md` §11. m6-d1 to m6-d13 were operator-tested on 2026-12-02 (Sprints 1–5, all steps passed). The catalog-and-secrets mission was merged as PR #1, and m6-d16 to m6-d20 and m6-d14 followed. m6-d15 closed the milestone: v0.2.0 was released on 2026-12-17 and v0.2.1 on 2026-12-22, and operator acceptance is complete (2026-12-22).

## Deliverables

Each milestone carries a **Deliverables section** listing the discrete pieces of work, what each owns, and their dependencies. That section is *static definition* — it describes the structure and does not carry status or owner information.

Live status — who is working what, what is done, what is blocked — lives in [`../PROGRESS.md`](../PROGRESS.md), the single source of truth for current state. From Milestone 6, its tick counts come from [`scripts/plan-status.sh`](../../scripts/plan-status.sh).

When you claim a deliverable:

1. Check `PROGRESS.md`'s `Waits on` column — if it names deliverables, all of them must be marked `done` before you start.
2. Edit `PROGRESS.md`: set `Owner` to your name and change `Status` to `in progress`.
3. Read the Ground Rules and your deliverable's tasks in this milestone's file.
4. When your deliverable's "done when" statement is fully satisfied, edit `PROGRESS.md`: change `Status` to `done`.

The Deliverables table carries no status or owner and is not edited to record progress. Changing the split itself is a plan change, agreed between both developers, not an individual edit.

**From Milestone 6** (ADR 0009, 2026-10-29), a milestone page holds only its goal, its scope and a deliverables table. The tasks for each deliverable sit in a small file per deliverable. The exact file names are settled when Milestone 6 is planned. Milestones 0 to 5 keep their current layout. The claim procedure above still applies, and the Owner and Status cells in `PROGRESS.md` stay hand-kept. Details are in [`../adr/0009-planning-layout-from-m6.md`](../adr/0009-planning-layout-from-m6.md).
