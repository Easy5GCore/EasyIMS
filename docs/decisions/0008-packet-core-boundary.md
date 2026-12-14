# ADR-0008: Packet core: Open5GS first-class, integrated only through standard interfaces, never controlled

- **Status:** Accepted (revised 2026-12-10 after owner clarification). Built: Gm, Rx and N5 only; the core requirements sheet; the CER probe; the read-only Open5GS MongoDB import (`internal/open5gs`). Auto-sync is not built. Verified against Open5GS 2.8.0 with real phones (2026-12-13, [working baseline](../../test/lab/vms/BASELINE-2026-12-13.md)): Gm, Rx and N5
- **Date:** 2026-12-10
- **Architecture:** [08-core-network-integration.md](../architecture/08-core-network-integration.md)
- **Research** (local notes, not published): `07-open5gs-integration.md` (Open5GS facts), `08-policy-charging-emergency.md`

## Context

The owner clarified the scope:
- EasyIMS is **only the IMS stack** for VoLTE and VoNR.
- The packet core runs on the user's own hosts, and EasyIMS does not control it.
- **Open5GS is the first-class core**; the product is not fully vendor-neutral.
- Subscribers in Open5GS must match the IMS subscribers, but keeping them matched is the user's job.

An earlier draft proposed reading Open5GS config files, writing subscriber records into its MongoDB, and handling a same-host Open5GS. That has been withdrawn.

## Decision

- **Interfaces:** EasyIMS interoperates with the core only through standard interfaces:
  - **Gm** (UE SIP and IPsec to the P-CSCF over the core's PGW/UPF);
  - **Rx** (P-CSCF to PCRF);
  - **N5** (P-CSCF as AF to PCF);
  - plain IP routing to the UE IMS pools, managed on the EasyIMS host only.
- **Hands off:** EasyIMS **never** installs or configures any core network function, never reads its config files, and never **writes** to its database.
- **Optional read-only import (door left open):** an Open5GS subscriber import connector. It connects to the Open5GS MongoDB with a read-only user, reads IMSI, MSISDN, K/OPc/AMF and the APN/DNN list (typed, version-aware), and creates the subscribers in IMS through the normal provisioning saga. This covers a one-shot import wizard first, then optional auto-sync. Auto-sync creates new subscribers and updates changed ones, but only flags deletions. It sits behind a `SubscriberSource` interface.
- **Open5GS first-class:**
  - The core-connection wizard defaults to Open5GS 2.7.x or 2.8.x and pre-fills its defaults.
  - The **core requirements sheet** comes out as exact Open5GS snippets and subscriber field values for the user to apply: `smf.p-cscf`, the `ims` session with QCI 5 and ARP 1, a QCI 1 PCC template, the `pcrf.conf` `ConnectPeer`, and UPF no-NAT guidance.
  - Diagnostics explain failures in Open5GS terms.
  - CI labs and device tests run against Open5GS.
  - Each new Open5GS release is validated and added to the supported list.
- **Other cores:** a **generic** mode with a standards-level sheet, marked untested until validated.
- **Verification** happens from the EasyIMS side only: routes, Diameter CER/CEA classification, N5 reachability, and runtime evidence.
- **Subscribers:** created through EasyIMS wizards across the IMS components (HSS, TAS, XCAP). Each subscriber page shows what the Open5GS record must match.
- **Co-location:** running the core on the EasyIMS host is not a supported deployment.

## Consequences

- EasyIMS tracks Open5GS behaviour as **documentation and snippet templates** (per supported release), plus a **read-only** schema for the import connector. It never has code that writes to Open5GS. Open5GS schema drift affects only the import, which skips and reports documents it can't parse.
- The admin enters SIM credentials in both Open5GS and EasyIMS. Bulk import and the core-match export reduce the effort.
- Some readiness items can't be checked from the IMS side: VoPS, the RAN's QCI 1 bearer, and core-side SIM keys. They are manual acknowledgements.
