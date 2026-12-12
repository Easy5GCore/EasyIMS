# EasyIMS documentation

> **Project status (2026-12-12): built, unverified.** Most of Phases 1–4 and Phase 6 are in the code: the IMS core, packet-core integration, PSTN breakout, and the management plane with its configuration engine and version history. Nothing is called verified until Phase 8. Phase 5 (TAS/MMTel) waits for the conference-focus choice. VoWiFi (Wi-Fi Calling) is proposed in [ADR-0028](decisions/0028-vowifi.md): the ePDG stays in the packet core, and EasyIMS makes its IMS side Wi-Fi-ready.
>
> The architecture documents are the Phase 0 design. Where the build differs, the ADRs record it ([ADR-0022](decisions/0022-align-with-reference-vm103.md), [ADR-0025](decisions/0025-pstn-asterisk-gateway.md), [ADR-0026](decisions/0026-confirm-or-rollback-and-version-history.md), [ADR-0029](decisions/0029-mmtel-tas-ut-own-xcap.md)). Each document's status line says what is built.

## Start here

1. [Architecture overview](architecture/01-system-overview.md): what EasyIMS is, the components, the planes, the unit inventory, and a map of every Phase 0 deliverable.
2. [Risks and open questions](implementation/risks-and-open-questions.md): **the decisions needed from the owner (Q1–Q9)**.
3. [Roadmap](implementation/roadmap.md): phases 1–8 with exit criteria and rough sizing. Phase 6b (SMSC): [ADR-0027](decisions/0027-smsc-vectorcore.md) and its [plan](implementation/phase-6b-smsc.md).

## Sections

| Folder | Contents |
|---|---|
| [`architecture/`](architecture/01-system-overview.md) | The proposed design: NF inventory, IMS core (Kamailio), HSS and Diameter, TAS/MMTel, media, PSTN, packet core integration (Open5GS first-class), network management, service bindings, subscriber provisioning, management plane, security, installation and upgrades |
| [`decisions/`](decisions/README.md) | Architecture Decision Records (ADR-0001 … ADR-0029; 0027 reserved), with their current statuses |
| [`research/`](research/README.md) | Phase 0 research notes with cited sources (the evidence for the ADRs) |
| [`implementation/`](implementation/roadmap.md) | Roadmap, test strategy, risk register, open questions, dependencies |
| [`testing/`](testing/final-acceptance-test.md) | The final acceptance test plan: target topology, install from zero, the numbered test checklist, exit criteria and the results template. The dev lab it builds on is in [`test/lab/`](../test/lab/README.md) |

User-facing guides (installation, administration, Open5GS VoLTE/VoNR integration guide with example snippets, API reference, troubleshooting) are drafted under `docs/guides/` in Phase 7 and finalised in Phase 9, claiming only what Phase 8 has verified.
