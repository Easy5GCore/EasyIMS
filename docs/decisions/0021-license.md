# ADR-0021: EasyIMS licence: AGPL-3.0-only

- **Status:** Proposed. **Needs owner decision** (Q2)
- **Date:** 2026-12-10
- **Research:** [11-technology-stack.md](../research/11-technology-stack.md) §6

## Context

| Component | Licence |
|---|---|
| Kamailio | GPL-2.0+ |
| rtpengine | GPL-3.0 |
| pyHSS | AGPL-3.0 |
| Open5GS | AGPL-3.0 |
| OpenXCAP | GPL |
| FreeSWITCH | MPL-1.1 |
| Asterisk | GPL-2.0 |
| `libavcodec-extra` | GPL-3.0 (*not used: [ADR-0025](0025-pstn-asterisk-gateway.md) transcodes in Asterisk, GPL-2.0, with the Apache-2.0 opencore-amr and vo-amrwbenc libraries*) |

EasyIMS orchestrates these as **separate processes**, which does not bind EasyIMS's own licence. Patched forks keep their upstream licences. Copying pyHSS code into EasyIMS would make it AGPL. The owner's other products use AGPL-3.0-only (EasyFTP) and MIT.

## Options considered

| Option | Pros | Cons |
|---|---|---|
| **AGPL-3.0-only** | Matches pyHSS, Open5GS and the owner's practice. Network use stays open | Some commercial adopters avoid AGPL |
| GPL-3.0 | Copyleft, without the network clause | SaaS forks could stay closed |
| Apache-2.0 | Most permissive; patent grant | Allows closed forks |

## Decision (proposed)

**AGPL-3.0-only** for the appliance. **MIT** for reusable libraries we might publish separately: the Digest-AKA extension for sipgo, and the go-diameter Cx/Sh/Rx dictionaries. Patches to upstream projects stay under those projects' licences.

## Consequences

- `THIRD-PARTY-NOTICES.md` lists every component and its licence. Mirrored packages come with their sources.
- The opt-in codec pack shows its own licence and patent notice.
