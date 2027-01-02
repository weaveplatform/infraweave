# Documentation

| Path | What |
|---|---|
| [`../GLOSSARY.md`](../GLOSSARY.md) | infraweave's own language: the terms its docs and code use, and the words to avoid |
| [`data/`](data/README.md) | Reference data: the registers that documents, tests and tools look up by ID, each validated by its JSON Schema |
| [`research/README.md`](research/README.md) | The research set: purpose, baseline and the document map |
| [`research/reference/`](research/README.md#document-map) | Reports 01 to 36: Spacelift's features, API, provider and clients, with citations; the data model, open questions and the review log |
| [`research/decisions/`](research/decisions/README.md) | Decision records 0001 to 0024 and their index, with each record's status |
| [`research/decisions/TEMPLATE.md`](research/decisions/TEMPLATE.md) | The template every decision record follows |
| [`research/architecture-options/`](research/architecture-options/README.md) | Five repository architectures compared; decision 0004 adopts the modular monolith |
| [`testing/`](testing/README.md) | The test strategy: one file per test scenario, what selects it, where and when it runs, and its pass, skip and fail rules |
| [`testing/bootstrap-setup.md`](testing/bootstrap-setup.md) | The first-time setup of the one-time cloud roots, phase by phase and command by command: the state bucket, the landing zones, the test DNS zones, budgets, the CI, run-state and reaper identities, the object stores and keys, the test GitHub Apps and their GitHub environment secrets |
| [`implementation/plan.md`](implementation/plan.md) | The implementation plan: build status, milestones, sequence and the phases P0 to P28, with the organization level in P3 and P3b, Flows in P18c and P18d and the console in P24c |
| [`implementation/capability-roadmap.md`](implementation/capability-roadmap.md) | How to read the feature catalogue, the reference rows and the supersession register that `data/features.json`, `data/capabilities.json` and `data/supersessions.json` hold |
| [`implementation/tiers.md`](implementation/tiers.md) | Generated from the registers: every feature against the seeded tiers, the seeded limits and the reference rows each phase owns |
| [`implementation/configuration.md`](implementation/configuration.md) | Every setting of the `infraweave` process modes, with its flag, environment variable and default, and how to bootstrap an installation's first organization |
| [`implementation/monitoring.md`](implementation/monitoring.md) | Monitoring an installation: the shipped dashboard, alert rules and collector configuration, and what each alert means and asks for |
| [`implementation/slack.md`](implementation/slack.md) | Using infraweave from Slack: connecting a workspace, giving a channel or person access, the commands and the buttons |
| [`implementation/definition-of-done.md`](implementation/definition-of-done.md) | What every pull request and every phase must show before they count as done |
| [`implementation/deviations.md`](implementation/deviations.md) | What counts as a departure from Spacelift and how to record one; the records, `DV-001` onwards, are in [`data/deviations.json`](data/deviations.json) |
| [`implementation/repo-layout.md`](implementation/repo-layout.md) | The repository tree the plan builds, with the phase that creates each part |

## Status

Decisions 0001 to 0024 are Accepted, and the plan's phases build them; a
decision changes by amendment in place. The plan's
[build status](implementation/plan.md#build-status) records each phase's
state and the tickets that delivered it.
