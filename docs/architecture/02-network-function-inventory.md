# Network-function inventory

> **Amended (2026-12-12).** This is the Phase 0 inventory. Later ADRs change parts of it; where they disagree, the ADR wins:
> - [ADR-0022](../decisions/0022-align-with-reference-vm103.md): Ubuntu-archive Kamailio 6.0.x and rtpengine 13.5.x, MariaDB instead of PostgreSQL, Redis instead of Valkey, and N5 from the P-CSCF script;
> - [ADR-0025](../decisions/0025-pstn-asterisk-gateway.md): PSTN through the S-CSCF as BGCF plus one Asterisk 22 gateway; no SBC, no interconnect rtpengine, no ENUM;
> - [ADR-0020](../decisions/0020-emergency-calls-unsupported.md) as amended: no 911 routing, and `999` is a local test number.
>
> §2 and the ENUM, N5 and emergency rows are corrected in place.

- **Status:** Phase 0 inventory, amended as above. Built: the CSCFs with IPsec, pyHSS, rtpengine, BIND, Rx and N5 as script clients, the §2 interconnect, and the host and management services. Built per [ADR-0029](../decisions/0029-mmtel-tas-ut-own-xcap.md): the MMTel AS (`kamailio-tas`) and XCAP/Ut inside `easyims-mmtel` (no OpenXCAP, no separate Ut gateway). The conference focus is built too (`asterisk-conference`, a second Asterisk 22 driven over ARI by `easyims-mmtel`). Unverified until Phase 8
- **Date:** 2026-12-10

Classification used below:

1. **Baseline**: required for a working EasyIMS deployment (registration, UE↔UE calls, management).
2. **Scenario**: required for a specific deployment scenario, such as commercial handsets, PSTN or QoS.
3. **Optional**: advanced functionality. It is off by default or planned for later.
4. **External**: integrated with, but owned and operated by someone else.

"Exposure" uses the binding classes from [10-service-bindings.md](10-service-bindings.md):
- **host-local**: loopback;
- **internal**: an `ims0` dummy address that is not routed off the host;
- **private**: an RFC 1918 or ULA address on a real interface;
- **external**: a routable address.

## 1. IMS core

| Function | Standard role | Implementation | Class | Default exposure | Notes |
|---|---|---|---|---|---|
| P-CSCF | TS 23.228 P-CSCF | Kamailio 6.1 `kamailio@pcscf` (`ims_registrar_pcscf`, `ims_usrloc_pcscf`, `ims_ipsec_pcscf`, `ims_qos`) | 1 | Access leg: private or external, reachable from the UE IMS pool via the UPF. Core leg: host-local | The only UE-facing SIP element. It cannot bind loopback: UEs reach it over the network from the core's PGW/UPF. |
| IPsec sec-agree (Gm) | TS 33.203 | `ims_ipsec_pcscf` in the P-CSCF | 2 | Same address as the access leg, ports 5100–5131/6100–6131 | Most commercial UEs expect it. Needs `CAP_NET_ADMIN`/`CAP_NET_RAW`. There are open upstream crash bugs, and SAs are lost on a P-CSCF restart ([01 §6](../research/01-kamailio-ims.md)). |
| I-CSCF | I-CSCF | `kamailio@icscf` (`ims_icscf`) | 1 | Host-local | Reads its S-CSCF capability table from PostgreSQL at startup only, so it is restarted on change. |
| S-CSCF | S-CSCF | `kamailio@scscf` (`ims_registrar_scscf`, `ims_usrloc_scscf`, `ims_auth`, `ims_isc`) | 1 | Host-local | `db_mode=0`: registrations are kept in memory. Persistence would require MySQL-only SQL ([01 §3](../research/01-kamailio-ims.md)). |
| HSS (IMS part) | HSS: Cx, Sh | pyHSS 2.0.2 (`hssService`, `diameterService`, `apiService`, …) | 1 | Host-local | IMS-only. The core's HSS/UDM keeps S6a/N8/N13. |
| pyHSS message bus | — | Valkey 9 (Ubuntu main) | 1 | Unix socket | Required by pyHSS 2.x. |
| Diameter stack | RFC 6733 | Kamailio `cdp` (in each CSCF), pyHSS internal stack | 1 | Host-local, except Rx toward the core's PCRF | No DRA ([ADR-0004](../decisions/0004-diameter-direct-peering.md)). |
| MMTel application server | TS 24.173 AS on ISC | `kamailio@tas` (EasyIMS-owned routing script) | 1 | Host-local | Basic calls survive a TAS outage, because the iFC default handling is `SESSION_CONTINUED`. Provides CDIV, OIP/OIR, OCB/ICB, ACR and DND. |
| Conference focus | TS 24.147 focus / conference factory | SylkServer (provisional) behind a `ConferenceFocus` adapter; FreeSWITCH `mod_conference` as fallback, decided in Phase 8 | 3 | Host-local (SIP); media through `rtpengine@access` | Needed for 3-way calling and conference on IR.92 handsets. |
| XCAP server (Ut) | TS 24.623 XDMS | OpenXCAP 3.2.x plus the EasyIMS simservs patch set | 3 | Host-local | Holds a copy of the settings. The EasyIMS DB stays authoritative ([05](05-tas-mmtel.md)). |
| Ut authenticating gateway | TS 33.222 AP (digest or source-IP binding; no GBA) | `easyims-utgw` (Go, part of EasyIMS) | 3 | Private or external, reachable from the APN the UE uses for Ut | No open-source BSF/GBA exists. Android defaults to Ut off ([04 §F15](../research/04-tas-mmtel-xcap.md)). |
| Media relay (access) | IMS-ALG/IMS-AGW media anchoring (TS 23.228 Annex G) | RTPengine 26.0 `rtpengine@access` | 1 | Media: same reachability as the P-CSCF access leg. Control: host-local | In-kernel forwarding, with userspace fallback shown in the UI. |
| Internal DNS | RFC 3263 NAPTR/SRV for the IMS domain | BIND9 `easyims-named` (authoritative only) | 1 | Internal (`ims0` ULA) plus host-local | Host processes resolve through a systemd-resolved routing domain `~<ims-domain>`. |
| UE-facing DNS | DNS for UEs (XCAP FQDN, P-CSCF FQDN) | Same BIND instance (separate view) or Unbound | 3 | Private | Only needed when UEs must resolve IMS names, which in practice means Ut. Otherwise the SMF hands out the P-CSCF by IP in PCO. |
| ENUM | RFC 6116 | **Not used** ([ADR-0025](../decisions/0025-pstn-asterisk-gateway.md)): no ENUM zone exists, and the old S-CSCF query went to the public `e164.arpa` tree | — | — | Number translation is the HSS lookup (I-CSCF LIR). A number the HSS doesn't know goes to the PSTN gateway. *(Was: Kamailio `enum` in the S-CSCF/SBC with a local BIND zone.)* |

## 2. Interconnect

| Function | Standard role | Implementation | Class | Default exposure | Notes |
|---|---|---|---|---|---|
| BGCF | BGCF (TS 23.228) | The S-CSCF: `route[PSTN_handling]` plus the generated `pstn.cfg`, with dispatcher set 1 as the gateway | 2 | Host-local | Emergency numbers are refused first and never routed. Short codes go straight to the gateway, and so do numbers the HSS doesn't know (604 after the LIR). |
| PSTN gateway: IBCF/MGCF and TrGW B2BUA | IBCF, MGCF, TrGW | Asterisk 22 from the Ubuntu archive (`asterisk.service` with an EasyIMS drop-in; `res_pjsip`, `codec_amr`) | 2 | IMS side: host-local (`ibcf.<domain>`, `127.0.1.4:5060`). Trunks: a host address, port 5080 (5081 TLS), open only to the `@carriers` set. RTP 32000–35999 | Registration or IP-authenticated trunks, the DID → subscriber map, caller ID (the DID, else the MSISDN), routes with failover, toll-fraud rules, and the test short codes `*991`–`*999` and `999`. On by default with no carriers. |
| Transcoding | — | Asterisk `codec_amr` and `res_format_attr_amr` (AMR/AMR-WB ↔ G.711/G.722), from the Ubuntu archive | 2 | — | On by default, with a licence notice. Off means `codec_amr` is not loaded. EVS is not available. |

*Amended by [ADR-0025](../decisions/0025-pstn-asterisk-gateway.md). The Phase 0 rows are not built: the `kamailio@sbc` BGCF/IBCF-lite SBC, `rtpengine@interconnect` as the TrGW, the opt-in `libavcodec-extra` codec pack, and a per-carrier signalling-only Asterisk B2BUA. They are kept in [ADR-0007](../decisions/0007-pstn-kamailio-sbc.md) and [07](07-pstn-interconnect.md).*

## 3. Policy, charging, emergency

| Function | Standard role | Implementation | Class | Notes |
|---|---|---|---|---|
| Rx AF (VoLTE QoS) | P-CSCF as AF, TS 29.214 | `ims_qos` in the P-CSCF → the core's PCRF | 2 (recommended) | Creates the QCI 1 dedicated bearer. The core must accept the P-CSCF as a Diameter peer and allow QCI 1. For Open5GS that means a `pcrf.conf` `ConnectPeer` and a subscriber PCC template, both shown in the core requirements sheet ([ADR-0009](../decisions/0009-policy-rx-n5.md)). |
| N5 AF (VoNR QoS) | AF → PCF, TS 29.514 | The P-CSCF script's N5 client (`http_client` over h2c, through the SCP) plus an `nghttp2` listener for the PCF's notifications. It keeps a registration session per UE for its IMS signalling and a session per call ([ADR-0009](../decisions/0009-policy-rx-n5.md#amendment-2026-12-12-n5-as-built)) | 2 (recommended) | The Open5GS PCF has no Rx. Off by default. Experimental until tested on devices. *(Was: upstream `ims_qos_n5`, Kamailio PR #5068; ADR-0022.)* |
| Online charging (Ro) | CTF → OCS | `ims_charging` (Kamailio) | 3 | No open-source OCS worth shipping. Off. |
| Offline charging (Rf) / CDRs | CTF → CDF | Not available (no Rf module). EasyIMS writes call detail records from dialog events into PostgreSQL | 3 | Internal CDRs only: [12 §6](12-management-plane.md). |
| Emergency calls | E-CSCF, LRF, PSAP (TS 23.167) | **Not supported in v1.** The S-CSCF answers `urn:service:sos` and the emergency numbers (default 911 and 933) with 380 and an alternative-service body (configurable), and the gateway refuses them again. **No 911 routing**, not even a lab route. `999` is a test number the gateway answers locally | — | Open5GS has no 5G emergency support, and Kamailio has no E-CSCF/LRF ([ADR-0020](../decisions/0020-emergency-calls-unsupported.md) as amended by ADR-0025). |

## 4. Host and management services

| Function | Implementation | Class | Exposure | Notes |
|---|---|---|---|---|
| Management API, UI, config engine, diagnostics | `easyims-api` (Go) | 1 | Management binding (private or external, by admin choice) | HTTPS only. |
| Privileged operations | `easyims-agent` (Go) | 1 | Unix socket | Small allow-list. |
| Relational data | PostgreSQL 18 | 1 | Unix socket | One cluster, separate databases and roles per component ([ADR-0013](../decisions/0013-data-stores.md)). |
| Network configuration | systemd-networkd native files plus the EasyIMS transaction engine | 1 | — | [09](09-network-management.md). |
| Firewall | nftables `table inet easyims` | 1 | — | Appliance mode (default-deny) or scoped mode. |
| Time | chrony (with NTS) | 1 | — | IMS-AKA does not depend on the clock, but logs, TLS and CDRs do. |
| TLS certificates | Internal CA in EasyIMS; optional ACME; uploaded certificates | 1 | — | Management UI and Ut gateway. |
| Secrets | systemd-creds key-encryption key plus envelope encryption | 1 | — | [13](13-security.md). |
| Metrics | In-app collector (scrapes Kamailio `xhttp_prom`, rtpengine `/metrics`, pyHSS `:9191`) → PostgreSQL rollups | 1 | — | Optional export to Prometheus or VictoriaMetrics. |
| SIP tracing | Kamailio `siptrace` → in-app HEPv3 collector (host-local) | 1 | Host-local | Optional forwarding to Homer. |
| Diameter tracing | On-demand bounded pcap (pure Go) | 1 | — | — |
| Logs | journald, read through the agent | 1 | — | Secrets redacted at the source and in the UI. |

## 5. External integrations

| Function | Owner | What EasyIMS does with it |
|---|---|---|
| Packet core: MME/AMF, SGW/PGW or SMF/UPF, PCRF/PCF, HSS/UDM (**Open5GS first-class**, others generic) | User | Never installed, configured or written to by EasyIMS. EasyIMS generates the **core requirements sheet** (Open5GS snippets by default) and verifies its own side: routes to the UE pools, the Rx CER probe, N5 reachability, runtime evidence ([08](08-core-network-integration.md)) |
| Open5GS subscriber database | User | Optional **read-only** import connector: pulls subscribers and creates them in IMS ([08 §8](08-core-network-integration.md)) |
| eNB / gNB | Operator | Must support a QCI 1 / 5QI 1 bearer. Manual checklist item. |
| UEs and SIMs | Operator / users | VoLTE/VoNR carrier config, ISIM optional. Device compatibility matrix in [the test strategy](../implementation/test-strategy.md). |
| SIP carriers | Carrier | Registration trunks or IP-authenticated trunks. |
| PSAP | — | Not supported. |
| Upstream DNS, NTP, ACME | Internet / site | Ordinary dependencies. |

## 6. Explicitly out of scope for v1

These are listed so nobody assumes them:
- SMS over IMS (SMSC/IP-SM-GW). *(ADR-0022 adds S-CSCF MESSAGE routing to an external SMSC as a setting. Roadmap Phase 6b plans a full SMSC.)*
- voicemail and MWI
- presence/RLS
- VoWiFi (ePDG). *([ADR-0028](../decisions/0028-vowifi.md), proposed: the ePDG and 3GPP AAA stay in the packet core; EasyIMS makes its IMS side Wi-Fi-ready.)*
- SRVCC
- roaming and IBCF toward other IMS networks
- lawful interception
- DRA/multi-site
- IMS charging with a real OCS
- emergency services

The service-binding model and the per-role instances leave room to add them later.
