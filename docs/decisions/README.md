# Architecture Decision Records

All ADRs are **Proposed** until the owner reviews Phase 0. Template: [0000-adr-template.md](0000-adr-template.md).

| ADR | Decision | Status |
|---|---|---|
| [0001](0001-host-os.md) | Ubuntu 26.04 LTS primary; 24.04 LTS (HWE) secondary | Proposed |
| [0002](0002-kamailio-instance-per-role.md) | Kamailio 6.1.x, one instance per role, native routing scripts | Proposed |
| [0003](0003-hss-pyhss.md) | pyHSS 2.0.x as an IMS-only HSS behind an EasyIMS adapter | Proposed |
| [0004](0004-diameter-direct-peering.md) | Direct Diameter peering, no DRA in v1 | Proposed |
| [0005](0005-tas-mmtel.md) | TAS assembled from maintained parts: Kamailio AS, patched OpenXCAP, conference focus (SylkServer provisional) | Proposed |
| [0006](0006-media-rtpengine.md) | RTPengine 26.0 LTS, two instances, anchoring by default, opt-in codec pack | Proposed |
| [0007](0007-pstn-kamailio-sbc.md) | PSTN through a dedicated Kamailio SBC/BGCF instance | Superseded by [0025](0025-pstn-asterisk-gateway.md) |
| [0008](0008-packet-core-boundary.md) | Packet core: Open5GS first-class, standard interfaces only, never controlled; optional read-only subscriber import | Proposed |
| [0009](0009-policy-rx-n5.md) | Rx for VoLTE, N5 (upstream module) for VoNR, degraded mode | Proposed |
| [0010](0010-network-backend-networkd.md) | systemd-networkd files plus EasyIMS transaction and rollback engine | Proposed |
| [0011](0011-loopback-first-bindings.md) | Loopback-first bindings with computed exposure classes | Proposed |
| [0012](0012-management-stack.md) | Go backend with privileged agent; React/TypeScript UI | Proposed |
| [0013](0013-data-stores.md) | One PostgreSQL 18 cluster; Valkey for pyHSS; goose migrations | Proposed |
| [0014](0014-configuration-engine.md) | Cockpit-style config: live files are the truth, every setting in the GUI, Advanced raw-edit mode, one review/validate/apply/rollback pipeline | Proposed |
| [0015](0015-secrets-and-encryption.md) | systemd-creds KEK, envelope encryption, redaction | Proposed |
| [0016](0016-firewall-nftables.md) | nftables `table inet easyims` | Proposed |
| [0017](0017-host-services-dns-ntp.md) | BIND9 IMS zone through a resolved routing domain; chrony | Proposed |
| [0018](0018-packaging-and-upgrades.md) | Signed APT repo with release snapshots; backup-first upgrades | Proposed, hosting open (Q4) |
| [0019](0019-observability.md) | In-app metrics collector, HEP collector, journald | Proposed |
| [0020](0020-emergency-calls-unsupported.md) | Emergency calling unsupported in v1 | Proposed |
| [0021](0021-license.md) | AGPL-3.0-only (MIT for reusable libraries) | Proposed, needs owner decision (Q2) |
| [0022](0022-align-with-reference-vm103.md) | Align v1 with the reference server VM 103: archive Kamailio/rtpengine, MariaDB, Rx+N5, DNS-less default, SMS routing | Accepted |
| [0023](0023-dynamic-routing-frr.md) | Dynamic routing (OSPF, BGP) with FRR from the Ubuntu archive, rendered canonically and applied inside the network transaction | Proposed |
| [0024](0024-pcscf-modules-from-upstream-master.md) | Build the P-CSCF Kamailio modules (IPsec, usrloc, registrar, qos) from upstream master for Ubuntu's package | Accepted |
| [0025](0025-pstn-asterisk-gateway.md) | PSTN breakout through one Asterisk 22 gateway (IBCF/MGCF + TrGW), with the S-CSCF as BGCF; supersedes 0007 | Accepted |
