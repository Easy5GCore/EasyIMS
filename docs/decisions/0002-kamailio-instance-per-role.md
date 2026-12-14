# ADR-0002: Kamailio 6.1.x, one instance per IMS role, native routing scripts

- **Amended by [ADR-0022](0022-align-with-reference-vm103.md)** (VM 103 baseline: archive packages, MariaDB, Rx+N5 script, DNS-less default).
- **Amended by [ADR-0024](0024-pcscf-modules-from-upstream-master.md)** (P-CSCF modules from upstream master) and **[ADR-0025](0025-pstn-asterisk-gateway.md)** (no SBC instance: PSTN goes through an Asterisk gateway).
- **Status:** Accepted as amended. Built for the P-, I- and S-CSCF: one instance each (`kamailio-pcscf`, `kamailio-icscf`, `kamailio-scscf` services) from Ubuntu's Kamailio 6.0.5 with the VM 103 scripts, and modules EasyIMS builds itself ([ADR-0024](0024-pcscf-modules-from-upstream-master.md)). The TAS instance is built as `kamailio-tas` ([ADR-0029](0029-mmtel-tas-ut-own-xcap.md)). Verified: registration with IPsec and VoLTE and 4G↔5G calls through the three CSCFs on real phones (2026-12-13, [working baseline](../../test/lab/vms/BASELINE-2026-12-13.md)), and the dev lab's regression suite with simulated phones
- **Date:** 2026-12-10
- **Research** (local notes, not published): `01-kamailio-ims.md`
- **Architecture:** [03-ims-core-kamailio.md](../architecture/03-ims-core-kamailio.md)

## Context

Kamailio is the only maintained open-source implementation of the P-, I- and S-CSCF. Two questions follow: should the roles share one process, and how should EasyIMS generate configuration without turning routing logic into a templating problem?

## Options considered

| Option | Pros | Cons |
|---|---|---|
| **A. Separate instance per role** (P, I, S, TAS, SBC) | Matches every reference deployment (docker_open5gs, upstream `misc/examples/ims`, the Open5GS tutorial). Module conflicts avoided (`ims_usrloc_pcscf` vs `_scscf`). Per-role privileges (only the P-CSCF needs `CAP_NET_ADMIN`). Restart isolation | More processes and units to manage |
| B. One instance hosting all roles | Fewer processes | Not supported by the module design. One restart takes everything down. All roles get P-CSCF privileges |
| C. KEMI (Python or Lua) routing | Familiar language | The IMS modules export almost nothing to KEMI, and their async Diameter calls resume only into native `route[]` blocks |

## Decision

- **Instances:** option A. Five instances of an EasyIMS-owned unit template `easyims-kamailio@<role>.service` (`Type=simple`, `-DD -E`). The Ubuntu `kamailio@.service` has a PIDFile mismatch, so we don't use it.
- **Packages:** Kamailio **6.1.x** from deb.kamailio.org (`kamailio61`), mirrored into the EasyIMS APT snapshot.
- **Routing logic:** native `kamailio.cfg` per role. These are versioned EasyIMS code derived from upstream `misc/examples/ims`. Deployment-specific values come from a generated include (`#!define`/`#!substdef`, `listen=`), cdp XML and DB tables.
- **Validation:** `kamailio -c`, then a canary start, then the real restart with RPC verification.

## Consequences

- Admin changes are data. Routing changes ship only with EasyIMS releases and are covered by the e2e suite.
- P-CSCF restarts clear IPsec SAs, so every UE re-registers. The UI must warn about this and support scheduling.
- I-CSCF changes to the S-CSCF table need a restart (there is no RPC reload).
- Plan to move to 6.2 once released: it brings the N5 module and IPsec fixes. Until then, critical fixes are carried as documented patches on an EasyIMS-built package.
