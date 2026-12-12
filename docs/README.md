# EasyIMS documentation

> **Project status: Phase 0 (research and architecture), awaiting owner review.** No application code exists yet. Phase 1 starts after the architecture below is reviewed and the open questions are answered.

## Start here

1. [Architecture overview](architecture/01-system-overview.md): what EasyIMS is, the components, the planes, the unit inventory, and a map of every Phase 0 deliverable.
2. [Risks and open questions](implementation/risks-and-open-questions.md): **the decisions needed from the owner (Q1–Q9)**.
3. [Roadmap](implementation/roadmap.md): phases 1–8 with exit criteria and rough sizing.

## Sections

| Folder | Contents |
|---|---|
| [`architecture/`](architecture/01-system-overview.md) | The proposed design: NF inventory, IMS core (Kamailio), HSS and Diameter, TAS/MMTel, media, PSTN, packet core integration (Open5GS first-class), network management, service bindings, subscriber provisioning, management plane, security, installation and upgrades |
| [`decisions/`](decisions/README.md) | Architecture Decision Records (ADR-0001 … ADR-0025) |
| [`research/`](research/README.md) | Phase 0 research notes with cited sources (the evidence for the ADRs) |
| [`implementation/`](implementation/roadmap.md) | Roadmap, test strategy, risk register, open questions, dependencies |

User-facing guides (installation, administration, Open5GS VoLTE/VoNR integration guide with example snippets, API reference, troubleshooting) are drafted under `docs/guides/` in Phase 7 and finalised in Phase 9, claiming only what Phase 8 has verified.
