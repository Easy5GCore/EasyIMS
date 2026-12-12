# ADR-0007: PSTN breakout through a dedicated Kamailio SBC/BGCF instance

> **Superseded by [ADR-0025](0025-pstn-asterisk-gateway.md)** (2026-12-12). PSTN breakout uses the S-CSCF as BGCF and one Asterisk 22 gateway; `kamailio@sbc` and `rtpengine@interconnect` are not built. Option B's "Ubuntu Asterisk has no AMR" was wrong (research note 14). Kept for the record.

- **Status:** Superseded by ADR-0025 (was Proposed)
- **Date:** 2026-12-10
- **Research:** [06-pstn-interconnect.md](../research/06-pstn-interconnect.md)
- **Architecture:** [07-pstn-interconnect.md](../architecture/07-pstn-interconnect.md)

## Context

PSTN breakout must be a separate logical subsystem that supports:
- registration and IP-authenticated trunks;
- normalisation, routing, failover and caller-ID policy;
- media handling.

The usual reasons for a B2BUA at the edge turned out to be weak in practice:
- **Preconditions:** VoLTE UEs only list them as `Supported`, never `Require`, so carriers can ignore them.
- **Transcoding:** rtpengine does it.
- **Topology hiding:** Kamailio's `topoh`/`topos` modules do it.

## Options considered

| Option | Pros | Cons |
|---|---|---|
| **A. Kamailio SBC instance + `rtpengine@interconnect`** | Same stack as the core. All needed modules are in the base package (uac, permissions, dispatcher, dialplan, topoh, sst, pike, secfilter). Table-driven with RPC reloads | Cannot originate PRACK or session refreshes |
| B. Asterisk or FreeSWITCH B2BUA gateway | Full B2BUA features | No preconditions. Ubuntu Asterisk has no AMR. FreeSWITCH is not in the archive. Rewrites IMS headers |
| C. Kamailio edge + B2BUA always in path | Most flexible | Two signalling elements for every call. More to manage |

## Decision

**Option A.**
- **Routing:** one dispatcher set per carrier for health and failover; `dialplan` for normalisation and prefix→route.
- **Trunks:** `uac` for registration trunks; `permissions` for IP-auth trunks.
- **Edge policy:** `topoh` by default; per-carrier trust and privacy policy (RFC 3325).
- **Number handling:** E.164 inside IMS, MSISDNs stored without `+`. Inbound calls go via the I-CSCF (LIR), and the S-CSCF routes non-local numbers to the SBC.
- **Optional B2BUA:** an Asterisk 22 B2BUA can be enabled per carrier for carriers that need one. Signalling only.

## Consequences

- The carrier wizard writes rows into SBC tables and triggers RPC reloads. The SBC doesn't restart for carrier changes.
- Carrier quirks that need a B2BUA are handled per carrier rather than burdening every call.
- Inbound DIDs must match the HSS MSISDN format. This is verified in Phase 8.
