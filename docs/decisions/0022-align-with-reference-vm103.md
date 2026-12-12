# ADR-0022: Align the v1 baseline with the reference server (VM 103)

- **Status:** Accepted (2026-12-10). The owner said that VM 103 "is exactly what I want to recreate with this project, with the GUI".
- **Date:** 2026-12-10
- **Research:** research note 12, "Reference VM 103" (local only)
- **Amends:** ADR-0002 (Kamailio version source), ADR-0006 (rtpengine version), ADR-0009 (N5 in v1), ADR-0013 (database engine), ADR-0017 (DNS default)
- **Amended by:** [ADR-0024](0024-pcscf-modules-from-upstream-master.md) (P-CSCF modules built from upstream master) and [ADR-0025](0025-pstn-asterisk-gateway.md) (the PSTN row: the hand-off goes to an Asterisk gateway, not `kamailio@sbc`), and [ADR-0027](0027-smsc-vectorcore.md) (the SMS row: EasyIMS includes an SMSC, VectorCore; the external SMSC stays as a mode). The DNS row did not hold either: the code defaults to BIND, with the `/etc/hosts` block as the alternative ([ADR-0017](0017-host-services-dns-ntp.md) status)

## Context

VM 103 is a working Kamailio P/I/S + pyHSS + rtpengine server on Ubuntu 26.04. Its configs came from the owner's open5gs-nms. It has carried real VoLTE/VoNR calls, and its scripts contain fixes debugged against live traffic. Because the owner wants testing to come only after the whole product is built, choosing what is already proven lowers the risk of building first.

## Decision

| Area | v1 baseline | Was |
|---|---|---|
| Kamailio | **Ubuntu 26.04 archive** (6.0.x, `kamailio-ims-modules` etc.). 6.1 is a later upgrade | 6.1.x from deb.kamailio.org |
| rtpengine | **Ubuntu 26.04 archive** (13.5.x); kernel forwarding when the module loads, userspace otherwise | mr26.0 from dfx.at |
| Database | **MariaDB 11.8, one engine** for Kamailio, pyHSS and the EasyIMS management DB | PostgreSQL 18 |
| pyHSS bus | **Redis from the archive**, loopback or Unix socket only | Valkey |
| Routing scripts | The **VM 103 / open5gs-nms script lineage**, including its live-debugged P-CSCF and S-CSCF fixes and its `#!define` vocabulary, shipped as EasyIMS's default scripts | Scripts derived from Kamailio `misc/examples/ims` |
| QoS | **Rx and N5 both available in v1.** N5 is the proven script-based client (`http_client_request_v2pk` over h2c to the PCF/SCP), with per-call Rx-then-N5 fallback. Each is a toggle | N5 deferred until `ims_qos_n5` |
| DNS | **DNS-less mode by default:** an `/etc/hosts` block plus IP next-hops, as on VM 103. BIND with NAPTR/SRV is optional. *(Not kept: the site's `dns.mode` defaults to `bind`, with the `/etc/hosts` block as the alternative mode.)* | BIND by default |
| SMS over IMS | **S-CSCF MESSAGE routing to an external SMSC / IP-SM-GW** as a setting. EasyIMS does not include an SMSC | Not in scope |
| PSTN | The S-CSCF PSTN hand-off fixes from VM 103 apply to the hand-off to `kamailio@sbc`. *(Amended by ADR-0025: they apply to the hand-off to the Asterisk 22 gateway, S-CSCF dispatcher set 1, the B2BUA they were debugged against.)* | — |
| pyHSS | 2.0.2 package. The VM 103 operating lessons are built in: always render `geored`, `send_dwr`, timers, `ifc_path` relative to `WorkingDirectory`. VM 103's local patches are carried only if 2.0.2 lacks them | — |

**Not copied from VM 103:**
- processes running as root, the missing firewall, and exposed rpcbind;
- Docker on the IMS host;
- address literals spread across files, `rc.local`, IPsec on the management address;
- `ims_auth` logging at DEBUG, which leaks HA1 and XRES;
- the Flask development server, pip into system Python, SIM-key dumps on disk.

EasyIMS keeps its own improvements: separate service users, loopback bindings on `ims0`, the firewall, secrets handling, and the transaction engine.

**New check:** a health check for **"a bound address disappeared"**. It explains in one line the failure that left VM 103 restarting endlessly after an IP change.

## Consequences

- One database engine, and it is the proven one. EasyIMS uses `go-sql-driver/mysql`, sqlc with the MySQL engine, and goose with the MySQL dialect.
- Packaging is simpler: Kamailio and rtpengine come from the Ubuntu archive, and EasyIMS's APT repo carries only EasyIMS and pyHSS.
- The ADRs listed above keep their structure. Where they conflict with this ADR, this ADR wins.
