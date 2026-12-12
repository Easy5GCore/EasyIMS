# EasyIMS system architecture overview

> **Amended (2026-12-12).** This is the Phase 0 overview. Three later ADRs change parts of it; where this text and an ADR disagree, the ADR wins:
> - [ADR-0022](../decisions/0022-align-with-reference-vm103.md), the VM 103 baseline:
>   - Ubuntu-archive Kamailio 6.0.x and rtpengine 13.5.x;
>   - MariaDB and Redis;
>   - the VM 103 unit names and loopback addresses (`kamailio-pcscf.service` etc., internal NFs on `127.0.1.x`).
> - [ADR-0025](../decisions/0025-pstn-asterisk-gateway.md), PSTN breakout:
>   - the S-CSCF is the BGCF and one Asterisk 22 gateway is the IBCF/MGCF and TrGW;
>   - `kamailio@sbc`, `rtpengine@interconnect` and the `libavcodec-extra` codec pack are not built;
>   - no 911 routing, and `999` is a test number.
> - [ADR-0026](../decisions/0026-confirm-or-rollback-and-version-history.md): service-address changes are confirm-or-rollback transactions, and every setting has a version history.
>
> The PSTN parts below are corrected in place. Each correction is marked with the text it replaces.

- **Status:** Phase 0 design, amended as above. Built: the P-, I- and S-CSCF, pyHSS, rtpengine, the PSTN gateway, DNS, the management plane, the network and firewall engine, and observability. The TAS/MMTel and Ut are built per [ADR-0029](../decisions/0029-mmtel-tas-ut-own-xcap.md) (`kamailio-tas` and `easyims-mmtel`; no OpenXCAP or separate Ut gateway), with the conference focus `asterisk-conference` (Asterisk 22, driven over ARI by `easyims-mmtel`). Unverified until Phase 8
- **Date:** 2026-12-10
- **Evidence:** the research notes in [`docs/research/`](../research/README.md)
- **Decisions:** the ADRs in [`docs/decisions/`](../decisions/README.md)

## 1. What EasyIMS is

EasyIMS is a bare-metal appliance. It turns one Ubuntu server into a complete IMS core for VoLTE and VoNR, attached to a packet core (EPC/5GC) that the user runs. Open5GS is the first-class core. It does not implement IMS protocols. It installs, configures, monitors and repairs existing open-source network functions, and it puts one web management plane in front of them:

| Role | Component (pinned) | Why this one |
|---|---|---|
| P-CSCF, I-CSCF, S-CSCF | Kamailio 6.1.x, one instance per role ([ADR-0002](../decisions/0002-kamailio-instance-per-role.md)) | The only maintained open-source CSCF set. It ships in `kamailio-ims-modules` on deb.kamailio.org for noble and resolute. |
| HSS (Cx/Sh) | pyHSS 2.0.2, IMS-only ([ADR-0003](../decisions/0003-hss-pyhss.md)) | Active again (sysmocom), packaged for Ubuntu 26.04, with a REST provisioning API. The core's HSS/UDM keeps S6a/N8. |
| Diameter | Direct peering: Kamailio `cdp` ↔ pyHSS, P-CSCF ↔ the core's PCRF ([ADR-0004](../decisions/0004-diameter-direct-peering.md)) | At most four links on one host, so a DRA adds a failure point and buys nothing. |
| Media relay | RTPengine, one instance anchoring UE media ([ADR-0006](../decisions/0006-media-rtpengine.md) as amended by ADR-0022 and ADR-0025) | In-kernel forwarding (`nft_rtpengine`), Prometheus stats. *(Was: two instances, access and interconnect, with AMR/AMR-WB transcoding for PSTN. The PSTN gateway transcodes instead.)* |
| TAS / MMTel | Kamailio "TAS" instance as a proxy-mode MMTel AS, OpenXCAP plus an EasyIMS patch set for Ut, and a conference focus (SylkServer provisional, FreeSWITCH fallback) ([ADR-0005](../decisions/0005-tas-mmtel.md)) | No maintained open-source MMTel TAS exists. Clearwater and RestComm are dead. |
| PSTN breakout | The S-CSCF as BGCF plus one Asterisk 22 gateway from the Ubuntu archive: IBCF/MGCF and TrGW B2BUA, AMR transcoding, test short codes ([ADR-0025](../decisions/0025-pstn-asterisk-gateway.md)) | The B2BUA the VM 103 CSCF fixes were debugged against, with AMR from the archive and per-leg PRACK, timers and DTMF. *(Was: a dedicated Kamailio SBC/BGCF instance plus `rtpengine@interconnect`, [ADR-0007](../decisions/0007-pstn-kamailio-sbc.md), superseded.)* |
| Policy (QoS) | VoLTE: Rx to the core's PCRF. VoNR: N5 to the core's PCF ([ADR-0009](../decisions/0009-policy-rx-n5.md)) | Both are optional for basic calling and recommended for real handsets. |
| Internal DNS | BIND9, authoritative only, in its own instance ([ADR-0017](../decisions/0017-host-services-dns-ntp.md)) | NAPTR/SRV for the IMS domain, reached through a systemd-resolved routing domain. |
| Management plane | Go backend (API, config engine, diagnostics), a privileged agent, React UI ([ADR-0012](../decisions/0012-management-stack.md)) | A single static binary, strong netlink/D-Bus/SIP/Diameter libraries. |
| Data | PostgreSQL 18 (one engine), Valkey (for pyHSS only), SQLite (OpenXCAP only) ([ADR-0013](../decisions/0013-data-stores.md)) | One engine to back up, secure and monitor. |

**EasyIMS is only the IMS stack.** The packet core (EPC/5GC) is the user's: it runs on its own hosts, and EasyIMS never installs, configures or writes to it ([ADR-0008](../decisions/0008-packet-core-boundary.md)).
- **Open5GS is first-class.** The core-connection wizard defaults to it, and EasyIMS turns what the core needs into exact Open5GS snippets for the user to apply.
- **Interfaces:** EasyIMS reaches the core only through standard ones: Gm via the core's PGW/UPF, Rx, and N5.
- **Optional import:** a read-only connector can pull subscribers from Open5GS and create them in IMS.
- **Everything is a wizard or workflow:** subscribers, carriers, bindings and network changes are all created this way in the UI.

## 2. Logical architecture

```mermaid
flowchart LR
  subgraph EXT["External (operator-owned)"]
    UE(["UE (VoLTE / VoNR)"])
    O5GS["User's packet core (Open5GS first-class)<br/>MME/AMF · SMF · UPF · PCRF · PCF · HSS/UDM"]
    CARRIER(["SIP carriers / PSTN"])
    ADMIN(["Administrator<br/>browser"])
  end

  subgraph HOST["EasyIMS host (bare metal, systemd)"]
    subgraph ACCESS["Access-facing bindings"]
      PCSCF["P-CSCF<br/>kamailio@pcscf"]
      RTPA["rtpengine@access"]
      UTGW["Ut gateway<br/>(optional)"]
    end
    subgraph CORE["Internal (loopback / ims0)"]
      ICSCF["I-CSCF<br/>kamailio@icscf"]
      SCSCF["S-CSCF<br/>kamailio@scscf"]
      TAS["MMTel AS<br/>kamailio@tas"]
      CONF["Conference focus"]
      HSS["pyHSS (Cx/Sh)"]
      XCAP["OpenXCAP (patched)"]
      DNS["BIND9 IMS zone"]
    end
    subgraph IC["PSTN gateway (ADR-0025)"]
      GW["Asterisk 22<br/>IBCF/MGCF + TrGW<br/>asterisk.service"]
    end
    subgraph MGMT["Management plane"]
      API["easyims-api<br/>REST · WS · config engine · diagnostics"]
      AGENT["easyims-agent<br/>(privileged, Unix socket)"]
      PG[("MariaDB (ADR-0022)")]
    end
  end

  UE -- "Gm SIP / IPsec (via UPF)" --> PCSCF
  UE -- "RTP (via UPF)" --> RTPA
  UE -. "Ut HTTP (optional)" .-> UTGW
  PCSCF -- "Rx (VoLTE)" --> O5GS
  PCSCF -. "N5 (VoNR)" .-> O5GS
  PCSCF --> ICSCF --> SCSCF
  ICSCF -- Cx --> HSS
  SCSCF -- Cx --> HSS
  SCSCF -- ISC --> TAS
  TAS --> CONF
  UTGW --> XCAP
  SCSCF -- "BGCF: dispatcher set 1" --> GW
  GW -- "inbound DID (outbound_proxy)" --> ICSCF
  GW -- "SIP trunk" --> CARRIER
  RTPA -- "RTP (PSTN calls)" --> GW
  GW -- "RTP (transcoded if needed)" --> CARRIER
  PCSCF -. "ng control" .-> RTPA
  ADMIN -- "HTTPS / WSS" --> API
  API --> AGENT
  API --> PG
  O5GS -. "read-only subscriber import (optional)" .-> API
```

## 3. Planes and principles

| Plane | Contents | Principle |
|---|---|---|
| **Control/signalling** | CSCFs, TAS, PSTN gateway, HSS, DNS | Internal NFs bind to loopback (`127.0.10.0/24`) or ULA addresses on the dummy `ims0` interface. Only the P-CSCF access leg, the PSTN gateway's trunk and Rx/N5 toward the core get routable bindings ([ADR-0011](../decisions/0011-loopback-first-bindings.md)). *(As built: `127.0.1.x` on `lo`, no `ims0` (ADR-0022). The gateway's IMS side is `127.0.1.4:5060`. Was: "the SBC carrier leg".)* |
| **Media** | rtpengine (UE side); the Asterisk gateway (carrier side) | Anchored at the P-CSCF by default, for stats, NAT safety and one place to apply policy. Transcoding happens only in the PSTN gateway (AMR on by default, with a licence notice). *(Was: `rtpengine@interconnect` on the carrier side, transcoding with an opt-in codec pack; ADR-0025.)* |
| **Management** | `easyims-api` (unprivileged), `easyims-agent` (root, narrow allow-list), PostgreSQL | The UI is the authoritative plane. Every change goes through the config engine ([§5](#5-configuration-engine)). The API is the same one external integrations use. |
| **Host** | systemd-networkd files, the nftables `table inet easyims`, chrony, systemd-resolved drop-ins | EasyIMS owns the host network through native files plus its own transaction and rollback engine ([ADR-0010](../decisions/0010-network-backend-networkd.md)). |

Cross-cutting rules, taken from the owner's master prompt and enforced in code review:
- No interface names or IP addresses are hard-coded. Everything comes from the bindings model.
- Every rendered artifact can be regenerated from the database.
- Nothing is applied unless both validation steps pass: native validators (`kamailio -c`, `named-checkzone`, `nft -c`, …) and EasyIMS's own semantic checks.
- Subscriber K/OPc never appear in logs, audit records or API responses.

## 4. Process and unit inventory

| systemd unit | Runs as | Binds (default) | Purpose |
|---|---|---|---|
| `easyims-api.service` | `easyims` | mgmt address `:8443` (HTTPS; `install.sh --listen/--port`, `http.listen` in the app config); `127.0.10.80:8080` (internal API for hooks) | REST/OpenAPI, WebSockets, UI static files, config engine, provisioning saga, diagnostics, metrics collector |
| `easyims-agent.service` | root (capability-bounded) | Unix socket `/run/easyims/agent.sock` | Allow-listed privileged operations: write rendered files, apply network/nft transactions, unit control over D-Bus, journald streams |
| `easyims-kamailio@pcscf` | `kamailio-pcscf` (+`CAP_NET_ADMIN`, `CAP_NET_RAW` for IPsec) | access `:5060`, IPsec 5100–5131/6100–6131; core `127.0.10.13:5060`; Diameter `:3871` | P-CSCF, IPsec sec-agree, Rx/N5 AF |
| `easyims-kamailio@icscf` | `kamailio-icscf` | `127.0.10.11:4060`; Diameter `127.0.10.11:3869` | I-CSCF (S-CSCF selection, LIR) |
| `easyims-kamailio@scscf` | `kamailio-scscf` | `127.0.10.12:6060`; Diameter `127.0.10.12:3870` | S-CSCF (IMS-AKA, iFC/ISC, routing) |
| `easyims-kamailio@tas` | `kamailio-tas` | `127.0.10.31:5065` | MMTel AS (CDIV, OIP/OIR, barring, ACR, DND) |
| `asterisk.service` (Ubuntu unit plus an EasyIMS drop-in) | `asterisk` | IMS side `127.0.1.4:5060` (loopback only); trunks on a host address, port 5080 (5081 TLS); RTP 32000–35999 | PSTN gateway: IBCF/MGCF and TrGW B2BUA, AMR transcoding, test short codes ([ADR-0025](../decisions/0025-pstn-asterisk-gateway.md)). *(Replaces `easyims-kamailio@sbc`.)* |
| `easyims-rtpengine@access` | `rtpengine` (+`CAP_NET_ADMIN`) | ng `127.0.10.41:2223`; media on the access address | UE-side media anchor |
| `pyhss-*` (upstream units plus EasyIMS drop-ins) | `pyhss` | Diameter `127.0.10.21:3868`; API `127.0.10.21:8080`; metrics `:9191` | IMS HSS |
| `valkey-server@pyhss` | `valkey` | Unix socket | pyHSS message bus |
| `postgresql@18-main` | `postgres` | Unix socket only | All relational data |
| `easyims-named.service` | `bind` | `ims0` ULA `::53`, `127.0.10.53:53` | Authoritative IMS zone |
| `easyims-openxcap.service` (optional) | `openxcap` | `127.0.10.33:8000` | Ut document store (simservs) |
| `easyims-utgw.service` (optional) | `easyims` | the Ut-facing address `:443` or `:80` | Ut authenticating gateway (part of the Go codebase) |
| Conference focus (SylkServer, provisional) | dedicated user | `127.0.10.32:5070` | Conference factory URI / focus |
| `easyims-firewall.service` | root (oneshot) | — | Loads `table inet easyims` atomically |
| `easyims-net-guard.service` | root (oneshot, early boot) | — | Restores the previous network config if a transaction was pending at reboot |

*As built (ADR-0022), the units are the VM 103 ones:*
- *`kamailio-pcscf`, `kamailio-icscf` and `kamailio-scscf`;*
- *`rtpengine-daemon`;*
- *`pyhss-hss`, `pyhss-diameter`, `pyhss-api` and `pyhss-metric`;*
- *MariaDB and Redis in place of PostgreSQL and Valkey;*
- *`named` in BIND mode;*
- *the Prometheus exporters, Prometheus and Grafana (ADR-0019).*

*The CSCFs and the HSS use `127.0.1.1`–`127.0.1.3`. As built ([ADR-0029](../decisions/0029-mmtel-tas-ut-own-xcap.md)): `kamailio-tas` on `127.0.1.6:5060` and `easyims-mmtel` (Ut on the P-CSCF address, control on `127.0.0.1:9166`); no OpenXCAP or Ut gateway. With conferences on, `asterisk-conference` listens on `127.0.1.7:5060` (SIP, from the TAS only), ARI on `127.0.0.1:8089`, RTP 31000–31999 on the media address, and `easyims-mmtel` answers conference subscriptions and REFERs on `127.0.1.7:5062`.*

Full binding rules are in [10-service-bindings.md](10-service-bindings.md). Every default above can be changed in the UI, and the wizard checks for conflicts. EasyIMS defaults to `127.0.10.0/24` to stay clear of common loopback users such as systemd-resolved (`127.0.0.53`).

## 5. Configuration engine (Cockpit model)

The **live config files are the source of truth**, kept in each component's normal location, and EasyIMS can sit beside the terminal the way Cockpit does. All changes take one path:

```
GUI settings (every parameter, from the settings catalog)  ─┐
Advanced mode (raw file editing in a Monaco editor)         ─┴─► shared draft
  → review (diff + reload/restart impact)
  → native validation (kamailio -c + canary, named-checkconf/-checkzone, nft -c, pyHSS schema, rtpengine parse)
  → snapshot → apply (agent: secret substitution, atomic write, reload or restart)
  → verify (unit active, sockets bound, RPC health, Diameter peers, probes)
  → commit revision  |  automatic rollback to the snapshot, then re-verify
  → audit record (who, what, diff, result)
```

- **GUI edits** are surgical and keep the file's format.
- **Edits made outside EasyIMS** (SSH) are recorded as external revisions and never reverted automatically.
- **Upgrades** three-way merge the admin's files with the new shipped defaults.
- **History and rollback** ([ADR-0026](../decisions/0026-confirm-or-rollback-and-version-history.md), as built):
  - file revisions are grouped into component versions;
  - the deployed IMS site and the structured settings have their own version histories, and any version can be rolled back to after a preview;
  - service-address changes wait for confirmation (180 s by default), and otherwise the recorded files, services and firewall are restored exactly.

Details are in [12-management-plane.md](12-management-plane.md) §4 and [ADR-0014](../decisions/0014-configuration-engine.md).

## 6. Main flows (summary)

1. **Registration (VoLTE/VoNR):**
   - UE → UPF → P-CSCF access address, where IPsec is negotiated.
   - P-CSCF → I-CSCF, which uses UAR/UAA to pick the S-CSCF.
   - S-CSCF fetches vectors with MAR/MAA from pyHSS and challenges with AKAv1-MD5. The UE re-REGISTERs, and SAR/SAA downloads the profile and iFC.
   - S-CSCF sends a third-party REGISTER to the TAS.
2. **UE→UE call:** the originating P-CSCF (Rx/N5 AAR, plus `rtpengine@access` offer) → S-CSCF (originating iFC → TAS for OIR/OCB) → I-CSCF (LIR) → terminating S-CSCF (terminating iFC → TAS for CDIV/ICB/OIP/DND) → terminating P-CSCF (Rx/N5, rtpengine answer) → UE.
3. **UE→PSTN** (ADR-0025):
   - The S-CSCF, as BGCF, refuses emergency numbers and `urn:service:sos` first (default 380 with an alternative-service body; never routed, [ADR-0020](../decisions/0020-emergency-calls-unsupported.md)).
   - It normalises the number to international digits and sends short codes straight to the gateway.
   - A callee it doesn't serve goes to the I-CSCF for an LIR. A number the HSS doesn't know (604) goes to the Asterisk gateway, S-CSCF dispatcher set 1.
   - The gateway refuses emergency numbers again, answers short codes (including `999`, the emergency-routing test number), picks a route and carrier, sets the caller ID (the subscriber's DID, else the MSISDN), and transcodes if needed.
   - *(Was: the S-CSCF routes to `kamailio@sbc`, which picks a carrier with dialplan plus dispatcher and transcodes in `rtpengine@interconnect`.)*
4. **PSTN→UE:**
   - Carrier → Asterisk gateway: the carrier is matched by registration or IP, and the DID is mapped to its subscriber's MSISDN.
   - Gateway → I-CSCF (LIR on the MSISDN) → S-CSCF → TAS → P-CSCF → UE.
   - *(Was: carrier → SBC with permissions/uac checks.)*

Per-flow detail lives in [03-ims-core-kamailio.md](03-ims-core-kamailio.md), [05-tas-mmtel.md](05-tas-mmtel.md) and [ADR-0025](../decisions/0025-pstn-asterisk-gateway.md). [07-pstn-interconnect.md](07-pstn-interconnect.md) is superseded.

## 7. Document map (the 17 Phase 0 deliverables)

| # | Deliverable | Document |
|---|---|---|
| 1 | Overall architecture | this document |
| 2 | Network-function inventory | [02-network-function-inventory.md](02-network-function-inventory.md) |
| 3 | Kamailio deployment | [03-ims-core-kamailio.md](03-ims-core-kamailio.md) |
| 4 | pyHSS suitability | [04-hss-and-diameter.md](04-hss-and-diameter.md) §1 |
| 5 | Diameter implementation | [04-hss-and-diameter.md](04-hss-and-diameter.md) §2 |
| 6 | TAS/MMTel (Clearwater, RestComm, others) | [05-tas-mmtel.md](05-tas-mmtel.md) |
| 7 | RTPengine | [06-media-rtpengine.md](06-media-rtpengine.md) |
| 8 | PSTN breakout | [07-pstn-interconnect.md](07-pstn-interconnect.md) (Phase 0, superseded by [ADR-0025](../decisions/0025-pstn-asterisk-gateway.md)) |
| 9 | Packet core integration (Open5GS first-class) | [08-core-network-integration.md](08-core-network-integration.md) |
| 10 | Linux distribution | [ADR-0001](../decisions/0001-host-os.md), [14-installation-and-upgrades.md](14-installation-and-upgrades.md) |
| 11 | Backend and frontend | [ADR-0012](../decisions/0012-management-stack.md), [12-management-plane.md](12-management-plane.md) |
| 12 | Network management | [09-network-management.md](09-network-management.md) |
| 13 | Loopback-first bindings | [10-service-bindings.md](10-service-bindings.md) |
| 14 | Subscriber provisioning | [11-subscriber-provisioning.md](11-subscriber-provisioning.md) |
| 15 | Installation and upgrades | [14-installation-and-upgrades.md](14-installation-and-upgrades.md) |
| 16 | Phased roadmap | [../implementation/roadmap.md](../implementation/roadmap.md) |
| 17 | Risks, open questions, dependencies | [../implementation/risks-and-open-questions.md](../implementation/risks-and-open-questions.md) |

Security architecture: [13-security.md](13-security.md).
