# ADR-0004: Diameter by direct peering, with no DRA in v1

- **Status:** Accepted. Built: each CSCF peers directly with pyHSS, and the P-CSCF peers directly with the core's PCRF. The PCRF peer entry is in the core requirements sheet, and a CER probe checks it (`internal/packetcore`)
- **Date:** 2026-12-10
- **Research** (local notes, not published): `03-diameter.md`
- **Architecture:** [04-hss-and-diameter.md](../architecture/04-hss-and-diameter.md) §2

## Context

The Diameter links on one host are: I-CSCF↔HSS (Cx), S-CSCF↔HSS (Cx), optionally AS↔HSS (Sh), and P-CSCF↔the core's PCRF (Rx). Kamailio uses its own `cdp` stack, and pyHSS uses its own Python stack. Neither is freeDiameter.

## Options considered

| Option | Pros | Cons |
|---|---|---|
| **Direct peering** | Nothing extra to run. Each link is visible per NF (`cdp.list_peers`, pyHSS `/oam/diameter_peers`) | No central routing point. Peer identities are configured per NF |
| freeDiameterd as a DRA/relay | Central routing, and future multi-HSS support | Extra process, config surface and failure point. No benefit at four links. The core's PCRF still has to accept a configured peer either way |

## Decision

Direct peering in v1. Identities are `<role>.<ims-domain>` and the realm is `<ims-domain>`. Rx uses the PCRF's realm, entered in the core-connection wizard. The PCRF peer entry is a **core-side prerequisite**: EasyIMS puts it in the core requirements sheet (for Open5GS, the exact `pcrf.conf` line) and verifies it with a CER probe, but never touches the core. Revisit a DRA (freeDiameterd 2.x) when there are several HSS/PCRF instances, HA, multi-site or roaming.

## Consequences

- The Diameter UI aggregates state from several sources. Per-peer counters don't exist in cdp, and the UI says so.
- Peer FQDNs outside the IMS domain resolve through an EasyIMS-managed `/etc/hosts` block, because cdp has no IP attribute.
- EasyIMS ships Cx/Sh/Rx dictionaries for go-diameter to run its own diagnostic probes.
