# EasyIMS documentation

> **Project status (2026-12-14): built; the core voice and SMS paths verified on real phones.** The code has the IMS core (P-, I- and S-CSCF, pyHSS, rtpengine), packet-core integration with Rx and N5, PSTN breakout through Asterisk 22, SMS over IMS with the VectorCore SMSC, MMTel supplementary services with Ut/XCAP and conferences, the IMS side of Wi-Fi Calling, online charging (Ro, plus an Ro→Nchf gateway for a 5G CHF), dynamic routing (OSPF/BGP with FRR), and the management plane with its configuration engine and version history.
>
> On 2026-12-13 and 14 the dev lab (Open5GS 2.8 with a real eNodeB and gNodeB) verified on real phones: IMS registration with IPsec, and with Digest AKAv2-MD5 on a Samsung; voice calls 4G↔4G (VoLTE) and 4G↔5G (VoLTE to VoNR) with their QCI 1 and 5QI 1 dedicated bearers; SMS over IMS; and the spoken confirmations of MMTel feature codes ([lab baseline](../test/lab/vms/BASELINE-2026-12-13.md)). Not verified yet: 5G↔5G calls between two VoNR phones, and the [final acceptance test](testing/final-acceptance-test.md) on a separate host (roadmap Phase 8). Not built: the signed APT repository, upgrades and backups ([ADR-0018](decisions/0018-packaging-and-upgrades.md)), and bulk subscriber import. Out of scope by decision: emergency calling ([ADR-0020](decisions/0020-emergency-calls-unsupported.md); `999` is a local test number) and MMS ([ADR-0030](decisions/0030-mms.md), rejected).
>
> The architecture documents are the Phase 0 design. Where the build differs, the ADRs record it (among them [ADR-0022](decisions/0022-align-with-reference-vm103.md), [ADR-0024](decisions/0024-pcscf-modules-from-upstream-master.md), [ADR-0025](decisions/0025-pstn-asterisk-gateway.md), [ADR-0026](decisions/0026-confirm-or-rollback-and-version-history.md), [ADR-0029](decisions/0029-mmtel-tas-ut-own-xcap.md) and [ADR-0031](decisions/0031-charging-ocs.md)). Each document's status line says what is built.

## Start here

1. [Architecture overview](architecture/01-system-overview.md): what EasyIMS is, the components, the planes, the unit inventory, and a map of every Phase 0 deliverable.
2. [Risks and open questions](implementation/risks-and-open-questions.md): the risk register and the decisions asked of the owner (Q1–Q9).
3. [Roadmap](implementation/roadmap.md): phases 1–9 with exit criteria and rough sizing. Phase 6b (SMSC): [ADR-0027](decisions/0027-smsc-vectorcore.md) and its [plan](implementation/phase-6b-smsc.md).

## Sections

| Folder | Contents |
|---|---|
| [`architecture/`](architecture/01-system-overview.md) | The Phase 0 design, with as-built notes: NF inventory, IMS core (Kamailio), HSS and Diameter, TAS/MMTel, media, PSTN, packet core integration (Open5GS first-class), network management, service bindings, subscriber provisioning, management plane, security, installation and upgrades |
| [`decisions/`](decisions/README.md) | Architecture Decision Records (ADR-0001 … ADR-0031), with their current statuses |
| `research/` | Phase 0 research notes with cited sources (the evidence for the ADRs). Kept locally and not published; the documents cite them by file name |
| [`implementation/`](implementation/roadmap.md) | Roadmap, test strategy, risk register, open questions, dependencies, the SMSC plan and the dynamic-routing plan |
| [`testing/`](testing/final-acceptance-test.md) | The final acceptance test plan: target topology, install from zero, the numbered test checklist, exit criteria and the results template. The dev lab it builds on is in [`test/lab/`](../test/lab/README.md) |

The operator documentation lives in the web interface (the book icon, `/docs`; sources in `web/src/docs/`), and the install and integration guides are in [docs/guides](guides/README.md).
