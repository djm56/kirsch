# ADR 0010 — Model catalog and roles

- **Status:** Accepted (2026-11-25)
- **Date:** 2026-10-30
- **Deciders:** Project owner (the operator), via the build plan (filed 2026-10-30); accepted by the operator on 2026-11-25 (mission-20261125-01)

## Context

v0.1 uses one provider configuration at a time. ADR 0003 fixed one provider for v0.1, and its "one provider" statement was already superseded in part by ADR 0008 (see ADR 0003's Status line). ADR 0008 made each endpoint configuration rather than code. It ships built-in endpoints, `opencode` and `anthropic`, and lets a user define more in the global config. Model facts such as context window, output limit and pricing sit in Go code today, in `internal/provider/models.go`.

The build plan (`plan/build-plan-v0.2-v0.6.md`) proposes a model catalog and per-role model choice for Milestone 6. Its amendment A5 is filed here as ADR 0010. The build plan proposed this number as 0009; it was renumbered because ADR 0009 (Planning layout from Milestone 6) already exists and ADR numbers are never reused.

The inputs are these sections of the build plan:

- **Plan amendments and new ADRs**, row A5: supersedes ADR 0003's "one provider" and ADR 0008's two fixed endpoints. That is the plan's wording, and ADR 0008 does not match it (see the first paragraph of this section). Model data moves to `models.toml`; the roles are `main`, `compact` and `quick`, with no fourth; and fallback is an ordered list.
- **Plan amendments and new ADRs**, row A2: new package `internal/model` (catalog and roles, M6). `internal/agent` imports `internal/model` interfaces only. `internal/tui` never imports `internal/model` and receives role and model names as strings.
- **Plan amendments and new ADRs**, row A3: a new `[models]` table with the keys `main`, `compact`, `quick` and `fallback`. Project config may set `[models]`, `[policy]` and `[hooks]`. Secrets stay env-only.
- **Decisions already taken**: three roles and no fourth. `main` drives turns, `compact` summarises, and `quick` does sub-second jobs. There is no automatic "best model for this prompt" routing.
- **Operator decisions**, O30: the default catalog format is TOML, embedded plus a user file.
- **Milestone 6**, rows m6-d1 and m6-d2: the catalog moves into data, and `Resolve(role)` returns an endpoint and its model information.

## Decision

Once this ADR is accepted, Kirsch adopts the following.

1. **One neutral `Request`.** Model-facing code builds one request type. Wire-specific detail stays in adapters (see ADR 0011, when accepted).
2. **Model data lives in data, not Go.** Model rows live in `models.toml`. Kirsch embeds a snapshot and reads a user file at `~/.config/kirsch/models.toml`. A user row overrides an embedded row with the same `id`. An unknown model ID still gets the conservative budget.
3. **Three roles and no fourth.** The roles are `main`, `compact` and `quick`. `compact` and `quick` default to `main`. A role that names an unknown endpoint fails at config load.
4. **Fallback is a list the user wrote.** `fallback` is an ordered list of endpoints the user sets. Kirsch never picks a fallback by heuristic.
5. **Package boundaries.** `internal/model` owns the catalog and roles. `internal/agent` depends on its interfaces only. `internal/tui` never imports it. `internal/arch/imports_test.go` is updated in the same mission as the package.

**Supersession.** When accepted, this ADR supersedes ADR 0003 in part, on its "one provider" statement, and ADR 0008 in part, on its statement that `[provider].default` names the endpoint in use (`plan/adr/0008-provider-endpoints.md:58`). How `[models].main` relates to `[provider].default` is not settled (see Consequences). The build plan's row A5 says "two fixed endpoints" for ADR 0008; ADR 0008 does not say that (see Context). ADR 0008 still governs the trust boundary for `[provider]`. The Status lines of ADR 0003 and ADR 0008 are deliberately **not** edited by this ADR. Updating them on acceptance is the operator's call. *Done 2026-11-25 (mission-20261125-01): the operator accepted this ADR, and the Status lines of ADR 0003 and ADR 0008 now name it.*

## Consequences

**Positive**

- Model figures change by editing a data file, without a code change.
- Role resolution happens in one package, so the agent and the front end see names and interfaces, not provider details.
- Fallback follows an order the user wrote, so a failure never moves work to a model the user did not choose.

**Negative / risks**

- **Project `[models]`.** A3 lets project config set `[models]`. ADR 0008 forbids a project file from choosing the endpoint, the credential, the model or the thinking level, and it names `[provider]` only. This ADR does not settle whether a project `[models]` entry may name an endpoint or a model. That question must be answered before m6-d2 is built, or the trust boundary has a gap. The same question applies to `[policy]` and `[hooks]`. A project-set `[hooks]` entry would run commands from an untrusted repository without an approval card (ADR 0007). Amendment 76 (spec §5, line 255) currently ignores every project-file key except `[context].project_files`. *Settled 2026-11-25 (mission-20261125-01, D6, amendment 104): a project `.kirsch/config.toml` may set `[policy]` but not `[models]`, which is global-only. Project `[policy]` allowlist entries apply only after the operator trusts that file, are asked again when its content changes, and never remove or weaken a global deny rule. `[hooks]` in project config (m8-d7) is not decided and stays open.*
- **Precedence between `[models]` and `[provider]`.** Precedence between `[models].main` and `[provider].default` (ADR 0008, global-only) is unspecified. Decide before m6-d2. *Settled 2026-11-25 (mission-20261125-01, D7, amendment 104): `[models].main` wins over `[provider].default`. When `[models]` is absent, `[provider].default` is read as `main`. When both are set and name different endpoints, `kirsch doctor` warns.*
- **Embedded figures can drift.** The embedded `models.toml` snapshot is a copy of published figures. Its currency depends on the refresh path. *Settled 2026-11-25 (O30, mission-20261125-01): `kirsch models refresh` is not in M6, so figures change only by editing `models.toml` or the user file.*
- **Fixed role count.** The role set may not fit a future need. The plan allows no fourth role.
- Re-read against the code before the milestone that builds it. The catalog and role types are reshaped by M6, and the milestones after M6 build on them.
- The Status lines of ADR 0003 and ADR 0008 now disagree with this ADR's supersession until the operator updates them. *Done 2026-11-25 (mission-20261125-01): both Status lines now name this ADR.*

## Addendum — 2026-12-19 (m6-d14, mission 2026-12-19-kirsch-m6-d14-docs-adr)

This addendum records how the code at m6-d14 differs from the Context and Decision text above. The original text is kept as written; where the two disagree, this addendum governs. There is no change record: no plan §11 amendment covers this addendum. The amendment log ends at amendment 119, and amendment 115 names m6-d14 only for its place in the Milestone 6 order (its items (1) and (10)).

**Where the catalog lives.** Context places the model facts in `internal/provider/models.go`. That file does not exist. The catalog is in `internal/model`: `catalog.go` (the rows, the embedded snapshot, `Load` and `Lookup`), `roles.go` (the roles and `Resolve`) and `models.toml` (the embedded snapshot). The package imports no other internal package.

**The user file.** Decision 2 gives the user file as `~/.config/kirsch/models.toml`. The path comes from `config.ModelsPath` (`internal/config/config.go:1346`), which names `models.toml` in the folder of the global config. That folder is `$XDG_CONFIG_HOME/kirsch` when `XDG_CONFIG_HOME` is set, and `~/.config/kirsch` when it is not. A missing file means the embedded catalog alone. A row in the file replaces the embedded row with the same `id` as a whole row, and a new `id` is added (`model.Load`, `catalog.go:197`).

**Unknown models.** An `id` the catalog does not hold gets the fallback row, as Decision 2 says, with these figures: a context window of at most 128,000 tokens (`ConservativeBudget`, `catalog.go:386`), an output limit of 16,384 (`UnknownModelMaxOutput`, `catalog.go:43`) and unknown pricing.

**Roles and fallback.** Decision 3 holds. `compact` and `quick` return `main` when unset (`Roles.Endpoint`, `internal/model/roles.go:41`), and a role that names an unknown endpoint is refused by `Config.Validate` (`internal/config/config.go:1249`). Decision 4 holds, with two rules it does not state: a `fallback` entry must not repeat an earlier entry, and must not be the main endpoint (`config.go:1262`). `App.resolveFallback` (`internal/app/app.go:3964`) takes the first entry whose endpoint exists, whose key resolves and whose provider builds.

**Precedence.** `[models].main` wins over `[provider].default` (`Config.MainEndpoint`, `config.go:1362`), as the Consequences note on precedence settles. That note holds as written, including its doctor warning. `config.Load` raises `WarnModelsMainOverridesDefault` (`internal/config/config.go:519`) when `[models].main` is set, `[provider].default` was set by the global file or a flag rather than left at its built-in value, and the two name different endpoints. Its message is `[models].main = "…" and [provider].default = "…" name different endpoints; [models].main is used`. `kirsch doctor` turns each `config.Load` warning into a warn line (`loadConfig`, `internal/doctor/probes.go:400`).

**Figures.** Figures change only by editing `models.toml` or the user file, as the Consequences note on embedded figures says. `kirsch models` lists the catalog and has no refresh subcommand (`cmd/kirsch/models.go`).

**User documentation.** The endpoints, the catalog, the roles, fallback and the data flow of each endpoint are explained for users in [`doc/providers.md`](../../doc/providers.md).
