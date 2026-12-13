# Architecture Decision Records

Statuses were checked against the code on 2026-12-12. An ADR is **Accepted** when the owner approved it or it is built as decided (with its amendments). It stays **Proposed** while its decision is open or not built yet. "Built" is not "verified": nothing is verified until Phase 8. Template: [0000-adr-template.md](0000-adr-template.md).

| ADR | Decision | Status |
|---|---|---|
| [0001](0001-host-os.md) | Ubuntu 26.04 LTS primary; 24.04 LTS (HWE) secondary | Accepted for 26.04 (built); 24.04 not built |
| [0002](0002-kamailio-instance-per-role.md) | Kamailio 6.1.x, one instance per role, native routing scripts | Accepted as amended by 0022/0024/0025; P/I/S-CSCF built, TAS not yet |
| [0003](0003-hss-pyhss.md) | pyHSS 2.0.x as an IMS-only HSS behind an EasyIMS adapter | Accepted as amended by 0022; built |
| [0004](0004-diameter-direct-peering.md) | Direct Diameter peering, no DRA in v1 | Accepted; built |
| [0005](0005-tas-mmtel.md) | TAS assembled from maintained parts: Kamailio AS, patched OpenXCAP, conference focus (SylkServer provisional) | Superseded by [0029](0029-mmtel-tas-ut-own-xcap.md) |
| [0006](0006-media-rtpengine.md) | RTPengine 26.0 LTS, two instances, anchoring by default, opt-in codec pack | Accepted as amended by 0022 and 0025 (one archive instance, no codec pack); built |
| [0007](0007-pstn-kamailio-sbc.md) | PSTN through a dedicated Kamailio SBC/BGCF instance | Superseded by [0025](0025-pstn-asterisk-gateway.md) |
| [0008](0008-packet-core-boundary.md) | Packet core: Open5GS first-class, standard interfaces only, never controlled; optional read-only subscriber import | Accepted; built (import without auto-sync) |
| [0009](0009-policy-rx-n5.md) | Rx for VoLTE, N5 (upstream module) for VoNR, degraded mode; amended 2026-12-12 with the N5 registration session and PCF notifications | Accepted as amended by 0022 (script N5); built |
| [0010](0010-network-backend-networkd.md) | systemd-networkd files plus EasyIMS transaction and rollback engine | Accepted, amended by 0026; built |
| [0011](0011-loopback-first-bindings.md) | Loopback-first bindings with computed exposure classes | Accepted as amended by 0022/0025/0026; built in part (VM 103 loopback addresses, no `ims0`) |
| [0012](0012-management-stack.md) | Go backend with privileged agent; React/TypeScript UI | Accepted; built |
| [0013](0013-data-stores.md) | One PostgreSQL 18 cluster; Valkey for pyHSS; goose migrations | Accepted as amended by 0022 (MariaDB, Redis); built |
| [0014](0014-configuration-engine.md) | Cockpit-style config: live files are the truth, every setting in the GUI, Advanced raw-edit mode, one review/validate/apply/rollback pipeline | Accepted, amended by 0026; built |
| [0015](0015-secrets-and-encryption.md) | systemd-creds KEK, envelope encryption, redaction | Accepted; built |
| [0016](0016-firewall-nftables.md) | nftables `table inet easyims` | Accepted, amended by 0026; built |
| [0017](0017-host-services-dns-ntp.md) | BIND9 IMS zone through a resolved routing domain; chrony | Accepted; built, BIND the default |
| [0018](0018-packaging-and-upgrades.md) | Signed APT repo with release snapshots; backup-first upgrades | Proposed, hosting open (Q4) |
| [0019](0019-observability.md) | Prometheus and Grafana for metrics (revised from an in-app collector), a HEP collector, journald | Accepted; built |
| [0020](0020-emergency-calls-unsupported.md) | Emergency calling unsupported in v1; amended by 0025: no 911 routing, `999` is a locally answered test number | Accepted as amended; built |
| [0021](0021-license.md) | AGPL-3.0-only (MIT for reusable libraries) | Proposed, needs owner decision (Q2) |
| [0022](0022-align-with-reference-vm103.md) | Align v1 with the reference server VM 103: archive Kamailio/rtpengine, MariaDB, Rx+N5, DNS-less default, SMS routing | Accepted (PSTN row amended by 0025; DNS default not kept) |
| [0023](0023-dynamic-routing-frr.md) | Dynamic routing (OSPF, BGP) with FRR from the Ubuntu archive, rendered canonically and applied inside the network transaction | Proposed (not built) |
| [0024](0024-pcscf-modules-from-upstream-master.md) | Build the P-CSCF Kamailio modules (IPsec, usrloc, registrar, qos) from upstream master for Ubuntu's package; the same build makes patched `ims_auth`, `auth`, `cdp` and `nghttp2` | Accepted |
| [0025](0025-pstn-asterisk-gateway.md) | PSTN breakout through one Asterisk 22 gateway (IBCF/MGCF + TrGW), with the S-CSCF as BGCF; supersedes 0007, amends 0006, 0020 and 0022 | Accepted; built |
| [0026](0026-confirm-or-rollback-and-version-history.md) | Service-address changes are confirm-or-rollback transactions (snapshot, strict firewall, 180 s window, exact restore, one pending change); version history with rollback for files, components, the deployed IMS site and structured settings; secrets never versioned | Accepted; built |
| [0027](0027-smsc-vectorcore.md) | SMSC and SMS over IMS: VectorCore SMSC (Go, Apache-2.0) pinned at `55bb8b1`, vendored and patched, built with EasyIMS and managed from its GUI; S-CSCF relays MESSAGE by source address; SGs, off-net SMS and external SMPP later; amends 0022 | Proposed (owner decisions open; built to the recommended picks) |
| [0028](0028-vowifi.md) | VoWiFi (Wi-Fi Calling): the ePDG, 3GPP AAA, SWx and S2b stay in the packet core (ADR-0008 unchanged); EasyIMS makes its IMS side Wi-Fi-ready (access-aware P-CSCF, Wi-Fi QoS policy, requirements-sheet section, trace and UI); an owned ePDG is deferred behind explicit triggers; reference ePDGs vectorcore-ePDG + vectorcore-aaa and osmo-epdg with Open5GS | Accepted (IMS side being built) |
| [0029](0029-mmtel-tas-ut-own-xcap.md) | MMTel supplementary services: `kamailio-tas` (proxy-mode AS) asking a Go service engine (`easyims-mmtel`) per call; our own Ut/XCAP server (simservs) with registered-address and digest auth; documents in a `mmtel` database shared by phone and GUI; conference through a second Asterisk instance driven over ARI. Supersedes 0005 | Accepted (owner directive 2026-12-12); being built |
| [0030](0030-mms.md) | MMS: VectorCore MMSC (Go, Apache-2.0) pinned at `d3a9565` and patched, behind an EasyIMS MM1 front that sets the sender identity (token, static IP or trusted header); WAP Push through our VectorCore SMSC over IMS; optional module, off by default; the packet core only routes (ADR-0008 unchanged) | Rejected (owner left MMS out) |
| [0031](0031-charging-ocs.md) | Charging: the OCS is an external charging/BSS function shared by the packet core (Gy) and the IMS (Ro), ADR-0008 unchanged; EasyIMS builds the IMS half: a rebuilt, patched `ims_charging` S-CSCF Ro client (MSISDN identity, emergency/`999` exemptions, failure policy, forwarding and conference charge-to, out-of-credit announcement), an Ro IEC client in the vendored SMSC, GUI, health, metrics, trace and a requirements-sheet section; SigScale OCS is the reference OCS; no bundled OCS | Accepted (owner 2026-12-13); not built |
