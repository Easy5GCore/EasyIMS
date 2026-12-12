# ADR-0005: TAS/MMTel assembled from maintained parts: Kamailio AS, patched OpenXCAP, conference focus (SylkServer provisional)

- **Status:** Superseded by [ADR-0029](0029-mmtel-tas-ut-own-xcap.md) (2026-12-12): own Go XCAP server instead of patched OpenXCAP, an Asterisk/ARI conference focus instead of SylkServer, a Go decision engine instead of an htable projection
- **Date:** 2026-12-10
- **Research:** [04-tas-mmtel-xcap.md](../research/04-tas-mmtel-xcap.md)
- **Architecture:** [05-tas-mmtel.md](../architecture/05-tas-mmtel.md)

## Context

The brief prefers integrating an existing TAS and maintaining changes as a documented patch set or fork. Research found that **no maintained, production-grade open-source MMTel TAS exists**:
- Project Clearwater was archived in 2020. It is tied to Ubuntu 14.04, Python 2 and Cassandra 2.1.
- RestComm has no MMTel and no code activity since 2018.
- `mod_mmtel` is a week old and LLM-generated.

Most MMTel services can run in a proxy-mode AS (TS 24.229 §5.7.4). Call waiting and hold are UE-based. Only conference needs a media focus.

## Options considered

| Option | Pros | Cons |
|---|---|---|
| **R1: Kamailio proxy-mode AS + OpenXCAP simservs patch set + conference focus (FreeSWITCH or SylkServer) + RTPengine announcements** | All parts maintained. Transparent to preconditions. Same stack as the CSCFs. The simservs app usage is a contained patch | The MMTel logic (about 3–5 weeks) is EasyIMS-owned code |
| R2: Fork docker_open5gs PR #576 (OpenSIPS MTAS + Asterisk) | Existing code (BSD-2) | Unmerged. Feature codes instead of Ut. Introduces OpenSIPS alongside Kamailio |
| R3: Revive Clearwater Sprout MMTel and Homer | Proven design | A port of a 2018 C++/Python 2/Cassandra stack: effectively a rewrite |
| B2BUA AS (Asterisk or FreeSWITCH) | Rich features | No precondition support. Rewrites IMS headers. No AMR on Ubuntu Asterisk |

## Decision

**R1.**
- **Signalling AS:** `kamailio@tas`, with an EasyIMS-owned, versioned routing script.
- **Settings:** authoritative in the EasyIMS database. A projection table read through `htable` serves the TAS.
- **Ut:** optional. OpenXCAP 3.2.x plus an EasyIMS **patch set** (simservs app usage, schemas, `tel:` XUIs, pre-commit hook), maintained in `packaging/openxcap/patches/` and offered upstream to AG Projects.
- **Ut authentication:** `easyims-utgw`, using source-IP binding or digest. GBA is out of scope (no open-source BSF).
- **Conference focus:** SylkServer provisionally, behind a `ConferenceFocus` adapter. It is compared with FreeSWITCH against explicit exit criteria in Phase 8, and swapped if it fails them.
- **Fallbacks:** R2 is the documented second choice. Clearwater is a design reference only.

## Consequences

- The TAS is **not** a proprietary replacement for a maintained project, because none exists. The decision and the evidence are recorded here and in the research note.
- **Supported in v1:** CFU, CFB, CFNR, CFNRc, CFNL, OCB, ICB, ACR, OIP/OIR and DND. CW and HOLD are pass-through. 3-way calling and conference depend on the Phase 8 focus comparison. Ut is best effort.
- About 9–14 engineer-weeks, including device interoperability.
