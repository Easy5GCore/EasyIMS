# Network-function inventory

- **Status:** Proposed (Phase 0)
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
| ENUM | RFC 6116 | Kamailio `enum` in the S-CSCF/SBC, with a local zone in BIND | 3 | Host-local | Default number translation is a local MSISDN lookup (I-CSCF LIR). |

## 2. Interconnect

| Function | Standard role | Implementation | Class | Default exposure | Notes |
|---|---|---|---|---|---|
| BGCF + IBCF-lite SBC | BGCF, IBCF (TS 23.228) | `kamailio@sbc` (`dispatcher`, `uac`, `permissions`, `dialplan`, `topoh`, `sst`, `pike`, `secfilter`) | 2 | Core leg: host-local. Carrier leg: external or private | A separate logical subsystem with its own instance, media relay and firewall sets. |
| Media relay (interconnect) | TrGW | RTPengine 26.0 `rtpengine@interconnect` | 2 | Carrier-side address | Only this instance transcodes. |
| Transcoding codec pack | — | `libavcodec-extra` (GPLv3: AMR-NB/WB encode). EVS needs a library the operator supplies | 2 | — | Opt-in, with a licence and patent notice ([06](06-media-rtpengine.md)). |
| B2BUA interop gateway | — | Asterisk 22 (Ubuntu archive), per carrier | 3 | Host-local | Only for carriers that need a B2BUA (e.g. PRACK origination). Never handles media. |

## 3. Policy, charging, emergency

| Function | Standard role | Implementation | Class | Notes |
|---|---|---|---|---|
| Rx AF (VoLTE QoS) | P-CSCF as AF, TS 29.214 | `ims_qos` in the P-CSCF → the core's PCRF | 2 (recommended) | Creates the QCI 1 dedicated bearer. The core must accept the P-CSCF as a Diameter peer and allow QCI 1. For Open5GS that means a `pcrf.conf` `ConnectPeer` and a subscriber PCC template, both shown in the core requirements sheet ([ADR-0009](../decisions/0009-policy-rx-n5.md)). |
| N5 AF (VoNR QoS) | AF → PCF, TS 29.514 | Upstream `ims_qos_n5` (Kamailio PR #5068) when released, carried as a patch before that | 2 (recommended) | The Open5GS PCF has no Rx. Experimental until tested on devices. |
| Online charging (Ro) | CTF → OCS | `ims_charging` (Kamailio) | 3 | No open-source OCS worth shipping. Off. |
| Offline charging (Rf) / CDRs | CTF → CDF | Not available (no Rf module). EasyIMS writes call detail records from dialog events into PostgreSQL | 3 | Internal CDRs only: [12 §6](12-management-plane.md). |
| Emergency calls | E-CSCF, LRF, PSAP (TS 23.167) | **Not supported in v1** | — | Open5GS has no 5G emergency support; Kamailio has no E-CSCF/LRF. Documented as unsupported ([ADR-0020](../decisions/0020-emergency-calls-unsupported.md)). |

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
- SMS over IMS (SMSC/IP-SM-GW)
- voicemail and MWI
- presence/RLS
- VoWiFi (ePDG)
- SRVCC
- roaming and IBCF toward other IMS networks
- lawful interception
- DRA/multi-site
- IMS charging with a real OCS
- emergency services

The service-binding model and the per-role instances leave room to add them later.
