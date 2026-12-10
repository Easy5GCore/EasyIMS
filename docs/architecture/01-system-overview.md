# EasyIMS system architecture overview

- **Status:** Proposed (Phase 0). Implementation waits for the owner's review.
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
| Media relay | RTPengine 26.0 LTS, two instances: access and interconnect ([ADR-0006](../decisions/0006-media-rtpengine.md)) | In-kernel forwarding (`nft_rtpengine`), AMR/AMR-WB transcoding for PSTN, Prometheus stats. |
| TAS / MMTel | Kamailio "TAS" instance as a proxy-mode MMTel AS, OpenXCAP plus an EasyIMS patch set for Ut, and a conference focus (SylkServer provisional, FreeSWITCH fallback) ([ADR-0005](../decisions/0005-tas-mmtel.md)) | No maintained open-source MMTel TAS exists. Clearwater and RestComm are dead. |
| PSTN breakout | A dedicated Kamailio SBC/BGCF instance plus `rtpengine@interconnect` ([ADR-0007](../decisions/0007-pstn-kamailio-sbc.md)) | A proxy SBC is enough: UEs only *support* preconditions, and carriers ignore them. |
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
    subgraph IC["Interconnect-facing bindings"]
      SBC["SBC / BGCF<br/>kamailio@sbc"]
      RTPI["rtpengine@interconnect"]
    end
    subgraph MGMT["Management plane"]
      API["easyims-api<br/>REST · WS · config engine · diagnostics"]
      AGENT["easyims-agent<br/>(privileged, Unix socket)"]
      PG[("PostgreSQL 18")]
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
  SCSCF -- "BGCF route" --> SBC
  SBC -- "inbound DID" --> ICSCF
  SBC -- "SIP trunk" --> CARRIER
  RTPI -- "RTP" --> CARRIER
  PCSCF -. "ng control" .-> RTPA
  SBC -. "ng control" .-> RTPI
  ADMIN -- "HTTPS / WSS" --> API
  API --> AGENT
  API --> PG
  O5GS -. "read-only subscriber import (optional)" .-> API
```

## 3. Planes and principles

| Plane | Contents | Principle |
|---|---|---|
| **Control/signalling** | CSCFs, TAS, SBC, HSS, DNS | Internal NFs bind to loopback (`127.0.10.0/24`) or ULA addresses on the dummy `ims0` interface. Only the P-CSCF access leg, the SBC carrier leg and Rx/N5 toward the core get routable bindings ([ADR-0011](../decisions/0011-loopback-first-bindings.md)). |
| **Media** | `rtpengine@access` (UE side), `rtpengine@interconnect` (carrier side) | Anchored at the P-CSCF by default, for stats, NAT safety and one place to apply policy. Transcoding happens only at the interconnect, as an opt-in codec pack. |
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
| `easyims-api.service` | `easyims` | mgmt address `:443`; `127.0.10.80:8080` (internal API for hooks) | REST/OpenAPI, WebSockets, UI static files, config engine, provisioning saga, diagnostics, metrics collector |
| `easyims-agent.service` | root (capability-bounded) | Unix socket `/run/easyims/agent.sock` | Allow-listed privileged operations: write rendered files, apply network/nft transactions, unit control over D-Bus, journald streams |
| `easyims-kamailio@pcscf` | `kamailio-pcscf` (+`CAP_NET_ADMIN`, `CAP_NET_RAW` for IPsec) | access `:5060`, IPsec 5100–5131/6100–6131; core `127.0.10.13:5060`; Diameter `:3871` | P-CSCF, IPsec sec-agree, Rx/N5 AF |
| `easyims-kamailio@icscf` | `kamailio-icscf` | `127.0.10.11:4060`; Diameter `127.0.10.11:3869` | I-CSCF (S-CSCF selection, LIR) |
| `easyims-kamailio@scscf` | `kamailio-scscf` | `127.0.10.12:6060`; Diameter `127.0.10.12:3870` | S-CSCF (IMS-AKA, iFC/ISC, routing) |
| `easyims-kamailio@tas` | `kamailio-tas` | `127.0.10.31:5065` | MMTel AS (CDIV, OIP/OIR, barring, ACR, DND) |
| `easyims-kamailio@sbc` | `kamailio-sbc` | core `127.0.10.51:5080`; carrier address `:5060` | BGCF/IBCF-lite SBC for SIP trunks |
| `easyims-rtpengine@access` | `rtpengine` (+`CAP_NET_ADMIN`) | ng `127.0.10.41:2223`; media on the access address | UE-side media anchor |
| `easyims-rtpengine@interconnect` | `rtpengine` (+`CAP_NET_ADMIN`) | ng `127.0.10.42:2223`; media on the carrier address | Carrier-side media and transcoding |
| `pyhss-*` (upstream units plus EasyIMS drop-ins) | `pyhss` | Diameter `127.0.10.21:3868`; API `127.0.10.21:8080`; metrics `:9191` | IMS HSS |
| `valkey-server@pyhss` | `valkey` | Unix socket | pyHSS message bus |
| `postgresql@18-main` | `postgres` | Unix socket only | All relational data |
| `easyims-named.service` | `bind` | `ims0` ULA `::53`, `127.0.10.53:53` | Authoritative IMS zone |
| `easyims-openxcap.service` (optional) | `openxcap` | `127.0.10.33:8000` | Ut document store (simservs) |
| `easyims-utgw.service` (optional) | `easyims` | the Ut-facing address `:443` or `:80` | Ut authenticating gateway (part of the Go codebase) |
| Conference focus (SylkServer, provisional) | dedicated user | `127.0.10.32:5070` | Conference factory URI / focus |
| `easyims-firewall.service` | root (oneshot) | — | Loads `table inet easyims` atomically |
| `easyims-net-guard.service` | root (oneshot, early boot) | — | Restores the previous network config if a transaction was pending at reboot |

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

Details are in [12-management-plane.md](12-management-plane.md) §4 and [ADR-0014](../decisions/0014-configuration-engine.md).

## 6. Main flows (summary)

1. **Registration (VoLTE/VoNR):**
   - UE → UPF → P-CSCF access address, where IPsec is negotiated.
   - P-CSCF → I-CSCF, which uses UAR/UAA to pick the S-CSCF.
   - S-CSCF fetches vectors with MAR/MAA from pyHSS and challenges with AKAv1-MD5. The UE re-REGISTERs, and SAR/SAA downloads the profile and iFC.
   - S-CSCF sends a third-party REGISTER to the TAS.
2. **UE→UE call:** the originating P-CSCF (Rx/N5 AAR, plus `rtpengine@access` offer) → S-CSCF (originating iFC → TAS for OIR/OCB) → I-CSCF (LIR) → terminating S-CSCF (terminating iFC → TAS for CDIV/ICB/OIP/DND) → terminating P-CSCF (Rx/N5, rtpengine answer) → UE.
3. **UE→PSTN:**
   - The S-CSCF, after TAS processing, finds a tel URI that is not local (I-CSCF LIR says the user is unknown) and routes it to the SBC (the BGCF role).
   - The SBC normalises the number, picks a carrier (dialplan plus dispatcher), anchors media in `rtpengine@interconnect`, and transcodes if needed.
4. **PSTN→UE:** carrier → SBC (permissions/uac check, normalisation to E.164) → I-CSCF (LIR on the MSISDN) → S-CSCF → TAS → P-CSCF → UE.

Per-flow detail lives in [03-ims-core-kamailio.md](03-ims-core-kamailio.md), [05-tas-mmtel.md](05-tas-mmtel.md) and [07-pstn-interconnect.md](07-pstn-interconnect.md).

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
| 8 | PSTN breakout | [07-pstn-interconnect.md](07-pstn-interconnect.md) |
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
