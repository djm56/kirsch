# Milestone 6 — manual testing

Living checklist for Milestone 6: More than one model (v0.2.0).

This file follows ADR 0009. It holds no ticks. Before a test run, Bishop copies the
relevant sections into a dated results file in `user-testing/`; only the operator ticks.
Tick counts are built by `scripts/plan-status.sh`, never typed by hand.

Deliverables covered: m6-d1 through m6-d15. See `../milestones/milestone-6.md` for the
full deliverables table, and `../../PROGRESS.md` for live status.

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
