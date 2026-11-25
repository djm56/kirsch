# Milestone 6 — manual testing

Living checklist for Milestone 6: More than one model (v0.2.0).

This file follows ADR 0009. It holds no ticks. At the end of each sprint, @lambert copies
that sprint's sections byte for byte, with every box unticked, into
`user-testing/milestone-6-sprint-N-donovan-YYYY-MM-DD.md` (N is the sprint number; the date
is the day the copy is made); only the operator ticks.
Tick counts are built by `scripts/plan-status.sh`, never typed by hand.

Every test step names something that either appears on screen or doesn't. Steps are checked
against the code and the rendered screen before they reach the operator.

Deliverables covered: m6-d1 through m6-d15. See `../milestones/milestone-6.md` for the
full deliverables table, and `../../PROGRESS.md` for live status.

---

## Sprints

| Sprint | Deliverables | Sections copied into the results file |
|--------|--------------|---------------------------------------|
| 1 — Catalog and roles | m6-d1, m6-d2, m6-d3 (+ `scripts/m6-test-env.sh`) | Model catalog and roles (all steps) |
| 2 — Surviving provider failures | m6-d4, m6-d5 | Reliability (the m6-d4 and m6-d5 steps only) |
| 3 — Quota guards | m6-d6, m6-d7, m6-d8 | Reliability (the m6-d6 and m6-d7 steps only); Budget (all steps) |
| 4 — Choosing models in the TUI | m6-d9, m6-d10 | TUI model controls (the m6-d9 steps only); Sessions and routing (the m6-d10 steps only) |
| 5 — Project customisation | m6-d11, m6-d12, m6-d13 | Sessions and routing (the m6-d11 and m6-d13 steps only); TUI model controls (the m6-d12 steps only) |
| 6 — Docs, acceptance, tag | m6-d14, m6-d15 | Acceptance (all steps) |

Each section's steps are written in the mission that delivers the code, and each deliverable's
steps are labelled with its ID, so a partial copy is unambiguous.

---

## Model catalog and roles

Covers: m6-d1 (model catalog in data), m6-d2 (roles and resolution), m6-d3 (`kirsch models`).

*Test steps to be added when m6-d1 through m6-d3 land.*

---

## Reliability

Covers: m6-d4 (retry with backoff), m6-d5 (fallback endpoint), m6-d6 (truncation guard),
m6-d7 (doom-loop approval card).

*Test steps to be added when m6-d4 through m6-d7 land.*

---

## Budget

Covers: m6-d8 (budget cap).

*Test steps to be added when m6-d8 lands.*

---

## TUI model controls

Covers: m6-d9 (`/model` picker and `--model`), m6-d12 (Markdown slash commands).

*Test steps to be added when m6-d9 and m6-d12 land.*

---

## Sessions and routing

Covers: m6-d10 (compaction on `compact`), m6-d11 (per-project policy, command splitting),
m6-d13 (agent profiles).

*Test steps to be added when m6-d10, m6-d11 and m6-d13 land.*

---

## Acceptance

Covers: m6-d14 (docs and ADR), m6-d15 (acceptance and tag).

*Test steps to be added when m6-d14 and m6-d15 are prepared.*
