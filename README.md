<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/logo/easyims-dark.png">
  <img src="docs/images/logo/easyims-light.png" alt="EasyIMS" width="440">
</picture>

**A complete IMS core for VoLTE, VoNR and Wi-Fi calling, installed on one Ubuntu server and run entirely from a web GUI.**

![Ubuntu 26.04](https://img.shields.io/badge/Ubuntu-26.04%20LTS-E95420?logo=ubuntu&logoColor=white)
![Kamailio 6.0](https://img.shields.io/badge/Kamailio-6.0-2D7FC1)
![Open5GS 2.8](https://img.shields.io/badge/Open5GS-2.8%20tested-0B7A75)
![VoLTE](https://img.shields.io/badge/VoLTE-real%20radios-2E8B57)
![VoNR](https://img.shields.io/badge/VoNR-4G%E2%86%945G%20calls-2E8B57)
![VoWiFi](https://img.shields.io/badge/VoWiFi-lab%20tested-6A5ACD)
![Status](https://img.shields.io/badge/status-active%20development-orange)

[Install](docs/guides/installation.md) ·
[Connect Open5GS](docs/guides/open5gs-integration.md) ·
[All guides](docs/guides/README.md) ·
[Built-in docs](web/src/docs/README.md)

![EasyIMS overview dashboard](docs/images/screenshots/overview.png)

</div>

## What EasyIMS is

EasyIMS turns a plain Ubuntu server into the voice and messaging half of a private LTE or 5G network.
You bring the packet core (Open5GS is the first-class, tested choice), point it at EasyIMS, and your
phones get native VoLTE, VoNR and Wi-Fi calling, SMS, supplementary services and PSTN calls.

It bundles and manages the open-source pieces an IMS needs: Kamailio for the P-, I- and S-CSCF,
pyHSS, rtpengine, Asterisk, an SMSC, BIND and a monitoring stack. It configures them as one system.
The web GUI works on the live system the way Cockpit does:

- **Every setting of every IMS component is in the GUI.** There are no config files to hand-edit.
  When you want the raw file, an Advanced mode opens it in a full code editor.
- **Every change is previewed, validated and versioned before it is applied.** Any version can be
  rolled back.
- **Every token is explained.** Every SIP header, Diameter AVP, config directive and log line in
  the GUI has a plain-English explanation one click away.

EasyIMS is only the IMS side. It never changes your packet core. It connects to it over the
standard interfaces (Gm, Rx, N5), and its **Packet core** page tells you exactly what to set on
the core.

> **Status (December 2026):** under active development and not yet released. The current build
> carries real VoLTE and 4G↔5G calls between real phones on a real eNodeB and gNodeB with
> Open5GS 2.8 (see [what's verified](#project-status)).

## Highlights

| | |
|---|---|
| **Voice over LTE, 5G and Wi-Fi** | IMS-AKA registration with IPsec (AKAv1-MD5, plus AKAv2-MD5 for phones that ask for it). Dedicated voice bearers through Rx to the PCRF on LTE (QCI 1) and N5 to the PCF on 5G (5QI 1). Wi-Fi calling through an external ePDG. |
| **Supplementary services (MMTel)** | Built-in telephony application server: call forwarding, barring, caller ID, Do Not Disturb and anonymous call rejection. Phones change them over Ut/XCAP, or by dialling star codes that answer with a spoken confirmation. Network conferencing too. A Test a Call card on each subscriber shows what the network would do with a call, and Fleet Services lists who forwards where. |
| **Voicemail** | Built-in mailboxes for busy, no answer and unreachable, with a pilot number, PINs, and the message-waiting indicator both by SIP NOTIFY and by SMS. Messages can be played in the GUI. |
| **Video calls** | ViLTE and ViNR through the same path as voice, with video QoS requested over Rx and N5. PSTN, conference and voicemail legs fall back to audio. |
| **SMS over IMS** | Built-in SMSC: SIP MESSAGE between phones, a queue and retries. Send messages to one number, a saved list or every subscriber from the GUI or the API. |
| **MMS** | Picture and group messages through a VectorCore MMSC behind EasyIMS's own MMS phone gateway (MM1), which identifies the sender. Phone settings per subscriber, with an iPhone profile and a QR code. |
| **PSTN** | Asterisk 22 gateway to your SIP carriers: DIDs mapped to subscribers, number plans, routing rules with least-cost routing and failover, PBX links with extension dialling, caller ID. AMR and AMR-WB on the phone side. |
| **Call records** | A record of every call (result, timings, access network, carrier, forwarding, voicemail, video), searchable and exportable, with usage reports. |
| **Online charging** | Ro to an external OCS, or EasyIMS's own Ro→Nchf gateway to a 5G CHF. |
| **Subscribers** | Full HSS management in the GUI: import from Open5GS, multiple numbers per subscriber, per-subscriber services, live registration state. |
| **Call trace** | One-click SIP (and Diameter) capture from every CSCF and the PSTN gateway, shown as a ladder diagram. Every message is explained, and you can export a pcap. |
| **Observability** | Central live logs with secret masking and shipping to your own servers over SSH. Prometheus and Grafana dashboards. A Health page. An interactive map of each Kamailio routing script. A built-in test phone that registers and places a test call every few minutes. |
| **Backups** | Encrypted full and subscriber-only backups, scheduled and copied off the host to SFTP, S3 or a mounted path. Import subscribers from an Open5GS MongoDB dump. |
| **Networking** | Interfaces, addresses, static routes, OSPF and BGP (FRR) with an import guard, an nftables firewall, and BIND DNS for the IMS names. Changes are reviewed, confirmed and rolled back if you don't confirm. |
| **Security** | Roles and permissions, two-factor sign-in, API tokens, an audit log of every change, an encrypted secret store, and secrets masked everywhere. |

## Reference architecture

EasyCore deploys as one HA cluster on one routed network: an active/standby pair each ([High availability](docs/guides/high-availability.md))
for EasyIMS, the [EasyOpen5GS](https://github.com/Easy5GCore/EasyOpen5GS) core, the ePDG for Wi-Fi
calling ([EasyCore-ePDG](https://github.com/Easy5GCore/EasyCore-ePDG)) and
[EasyDNS](https://github.com/Easy5GCore/EasyDNS) (the stack's DNS, ns1 and ns2, fed by the core), and
[EasyManager](https://github.com/Easy5GCore/EasyManager), which owns every pair by API: nine hosts, ten with an
EasyManager pair. EasyIMS is owned with its owner code ([Ownership by EasyManager](docs/guides/easymanager-ownership.md));
without EasyManager the core is the cluster's hub. Every EasyCore repository shows the same two HA diagrams, and
EasyManager's [deployment workflows](https://github.com/Easy5GCore/EasyManager/blob/main/docs/guides/deployment-workflows.md)
give the order to deploy them.

**HA, L3 logical.** Every service is a /32 on a dummy interface, announced over OSPF, and the /32s
float on the active node of each pair. A site only has to add the stack as an OSPF neighbor. The core
announces the UE pools to EasyIMS and EasyDNS alone, over eBGP from its loopbacks to theirs, and
accepts nothing back.

![HA L3 logical: four active/standby pairs, OSPF for every service /32, eBGP for the UE pools](docs/images/architecture/ha-l3-logical.png)

**HA, L3 physical.** Every host has a management NIC and a transit NIC.

![HA L3 physical: nine hosts, each with a management NIC and a transit NIC](docs/images/architecture/ha-l3-physical.png)

**Standalone.** A single EasyIMS host, in L3 (OSPF and BGP) or L2 (a shared subnet with the router as
gateway). The rest of the stack is drawn as external boxes. Select an image to see it at full size.

| L3 | L2 |
|---|---|
| ![EasyIMS standalone L3 logical](docs/images/architecture/standalone-l3-logical.png)<br>**L3 logical** | ![EasyIMS standalone L2 logical](docs/images/architecture/standalone-l2-logical.png)<br>**L2 logical** |
| ![EasyIMS standalone L3 physical](docs/images/architecture/standalone-l3-physical.png)<br>**L3 physical** | ![EasyIMS standalone L2 physical](docs/images/architecture/standalone-l2-physical.png)<br>**L2 physical** |

Read the [reference architecture guide](https://github.com/Easy5GCore/EasyOpen5GS/blob/main/docs/guides/reference-architecture.md)
for the full design. The diagrams are generated and checked in
[EasyOpen5GS](https://github.com/Easy5GCore/EasyOpen5GS/blob/main/docs/diagrams/README.md).

## Screenshots

| | |
|---|---|
| ![IMS setup](docs/images/screenshots/ims-setup.png)<br>**IMS setup:** every CSCF, HSS, media and policy setting, with explanations. | ![Packet core](docs/images/screenshots/packet-core.png)<br>**Packet core:** exactly what to configure on Open5GS for VoLTE, VoNR and Wi-Fi calling. |
| ![Call trace](docs/images/screenshots/trace.png)<br>**Call trace:** SIP ladder diagram with every message explained. | ![Subscribers](docs/images/screenshots/subscribers.png)<br>**Subscribers:** HSS management with live registration state. |
| ![Routing flow](docs/images/screenshots/routing-flow.png)<br>**Routing flow:** an interactive map of a CSCF's routing script. | ![Health](docs/images/screenshots/health.png)<br>**Health:** every service, peer and counter at a glance. |
| ![Logs](docs/images/screenshots/logs.png)<br>**Logs:** central live logs from every component, filtered and explained. | ![MMTel](docs/images/screenshots/mmtel.png)<br>**MMTel:** supplementary services, star codes and spoken confirmations. |
| ![PSTN](docs/images/screenshots/pstn.png)<br>**PSTN:** carriers, DIDs and number routing. | ![Wi-Fi calling](docs/images/screenshots/wifi.png)<br>**Wi-Fi calling:** the ePDG connection and calls over Wi-Fi. |
| ![Advanced editor](docs/images/screenshots/advanced-editor.png)<br>**Advanced mode:** any config file in a full editor, validated before it is applied. | ![Built-in docs](docs/images/screenshots/docs.png)<br>**Built-in documentation** with diagrams, linked from every page. |
| ![Dynamic routing](docs/images/screenshots/network.png)<br>**Network:** OSPF/BGP neighbours, links and the advertised service addresses. | ![Dashboards](docs/images/screenshots/dashboards.png)<br>**Dashboards:** built-in Grafana with service health and live counters. |
| ![Charging](docs/images/screenshots/charging.png)<br>**Charging:** Diameter Ro to an external OCS, or a 5G CHF through the gateway. | |

## Architecture

```mermaid
flowchart LR
  subgraph UE["Phones"]
    P1["VoLTE / VoNR phone"]
    P2["Wi-Fi calling phone"]
  end
  subgraph RAN["Radio"]
    ENB["eNodeB"]
    GNB["gNodeB"]
  end
  subgraph CORE["Your packet core (Open5GS)"]
    EPC["MME · SGW · PGW<br/>PCRF"]
    FGC["AMF · SMF · UPF<br/>PCF · SCP"]
    EPDG["ePDG / AAA<br/>(EasyCore-ePDG)"]
  end
  subgraph EIMS["EasyIMS server"]
    PCSCF["P-CSCF<br/>IPsec, Rx/N5"]
    ICSCF["I-CSCF"]
    SCSCF["S-CSCF"]
    HSS["HSS<br/>(pyHSS)"]
    TAS["MMTel TAS<br/>+ Ut/XCAP"]
    MEDIA["rtpengine"]
    SMSC["SMSC"]
    PSTN["PSTN gateway<br/>(Asterisk 22)"]
    CONF["Conference focus<br/>+ announcements"]
    DNS["BIND DNS"]
    GUI["Web GUI · API · agent<br/>Prometheus · Grafana"]
  end
  CARRIER["SIP carrier"]
  OCS["OCS / CHF"]

  P1 --- ENB & GNB
  P2 -. "SWu (IPsec)" .- EPDG
  ENB --- EPC
  GNB --- FGC
  EPC -- "Gm (SIP over the ims APN)" --> PCSCF
  FGC -- "Gm" --> PCSCF
  EPDG -- "Gm" --> PCSCF
  PCSCF -- "Rx (Diameter)" --> EPC
  PCSCF -- "N5 (HTTP/2)" --> FGC
  PCSCF --> ICSCF --> SCSCF
  ICSCF -- "Cx" --> HSS
  SCSCF -- "Cx" --> HSS
  SCSCF -- "ISC" --> TAS
  SCSCF --> SMSC
  SCSCF --> PSTN --> CARRIER
  TAS --> CONF
  PCSCF --- MEDIA
  SCSCF -- "Ro" --> OCS
```

EasyIMS runs one Kamailio instance per role, each with its own config, database and Diameter
identity. They bind to loopback addresses, and only the P-CSCF and the PSTN gateway face the
network. The privileged agent applies configuration. The API and GUI never touch the system directly.

## Quick start

On a fresh **Ubuntu 26.04 LTS (amd64)** server with at least **4 GB of memory** and **8 GB free on `/`**:

```sh
# On a build machine (Go 1.27+, Node.js 22+)
make dist
scp dist/easyims-*-linux-amd64.tar.gz admin@ims-server:

# On the server
tar -xzf easyims-*-linux-amd64.tar.gz && cd easyims-*-linux-amd64
sudo ./install.sh                 # --listen ADDRESS, --port PORT, --yes
```

The installer sets up everything:
- the IMS software: Kamailio 6.0, rtpengine, BIND and Asterisk. The P-CSCF's IMS modules and fixed
  `ims_auth`, `auth` and `cdp` modules are compiled from source with EasyIMS's patches;
- pyHSS from its pinned release with EasyIMS's patches;
- the SMSC;
- MariaDB, Redis, chrony, nftables and FRR;
- EasyIMS itself.

It then prints the web GUI's address and a one-time setup token. Everything else is done in the
browser: network, IMS identity, subscribers and the packet-core connection. Running the installer
again upgrades EasyIMS in place and keeps the configuration, the database and the deployed IMS.

Build from `main` (`make dist`) until the next release: the `v0.1.0` tarball on
[Releases](https://github.com/Easy5GCore/EasyIMS/releases) predates the HA pairs, EasyDNS and EasyManager. Full
walkthrough: **[Installation guide](docs/guides/installation.md)**. A whole cluster, EasyManager first:
**[Deployment workflows](https://github.com/Easy5GCore/EasyManager/blob/main/docs/guides/deployment-workflows.md)**.

## Guides

| Guide | What it covers |
|---|---|
| [Installation](docs/guides/installation.md) | Requirements, building, installing, the first-setup wizard, upgrades, ports, troubleshooting |
| [Upgrade and roll back](docs/guides/upgrading.md) | Updating to a new release, what restarts, rolling back |
| [Open5GS integration](docs/guides/open5gs-integration.md) | 4G VoLTE and 5G VoNR with Open5GS: ims APN, P-CSCF address, Rx/PCRF, N5/PCF, routing, verification |
| [PSTN integration](docs/guides/pstn-integration.md) | SIP carriers, DIDs, number routing, caller ID, emergency-number handling |
| [Wi-Fi calling](docs/guides/wifi-calling.md) | VoWiFi through the stack's ePDG, EasyCore-ePDG (the VectorCore fork), or another standards ePDG |
| [Online charging](docs/guides/charging.md) | Ro to an OCS, or the Ro→Nchf gateway to a CHF |
| [Backup and restore](docs/guides/backup-and-restore.md) | Encrypted full and subscriber backups, restore onto the same or a new host, Open5GS dump import |
| [Built-in documentation](web/src/docs/README.md) | The full manual shipped in the GUI: getting started, IMS, network, PSTN, operations |

## Project status

What has been verified, as of December 2026:

| Feature | Status |
|---|---|
| VoLTE calls, 4G ↔ 4G, with QCI 1 dedicated bearers (Rx) | ✅ Verified on real phones and radios (Open5GS 2.8) |
| 4G ↔ 5G calls, with 5QI 1 QoS flows (N5) | ✅ Verified on real phones and radios |
| 5G ↔ 5G (VoNR on both ends) | ⏳ Not yet verified: needs two VoNR-capable phones |
| IMS-AKA with IPsec; AKAv2-MD5 phones | ✅ Verified on real phones (iPhone, Samsung, Pixel) |
| SMS over IMS | ✅ Verified on real phones |
| Star codes with spoken confirmations | ✅ Verified on real phones |
| Wi-Fi calling (EasyCore-ePDG) | ✅ Verified in the lab with simulated phones and with a real iPhone through EasyCore-ePDG (registration and calls over Wi-Fi), and with simulated phones through osmo-epdg (historical). ⏳ Android phones (Pixel, Samsung) not working yet. Needs packet-core and ePDG fixes outside EasyIMS: see the [Wi-Fi calling guide](docs/guides/wifi-calling.md) |
| PSTN in and out, conference, online charging, Ut/XCAP | ✅ Verified in the lab with simulated phones |
| Emergency calling | ❌ Not supported by design: emergency numbers are refused with 380 Alternative Service; 999 is a local test number |
| Voicemail, video calls, MMS, sending SMS, PSTN routing rules and PBX links, call records, test phone, scheduled backups | ✅ Verified in the lab with simulated phones; real-phone tests in progress |

These results come from the project's own lab (Open5GS 2.8 with a real eNodeB and gNodeB, and simulated
phones); the lab itself is not part of this repository.

## Components

| Component | Role | Version |
|---|---|---|
| [Kamailio](https://www.kamailio.org/) | P-CSCF, I-CSCF, S-CSCF, TAS front end | 6.0, with EasyIMS patches ([packaging/kamailio](packaging/kamailio/README.md)) |
| [pyHSS](https://github.com/pyhss/pyhss) | HSS (Cx, Sh) | 2.0.2, with EasyIMS patches ([packaging/pyhss](packaging/pyhss/patches)) |
| [rtpengine](https://github.com/sipwise/rtpengine) | Media relay and anchoring | Ubuntu 26.04 package |
| [Asterisk](https://www.asterisk.org/) | PSTN gateway; conference focus and announcements; voicemail | 22 |
| [VectorCore SMSC](https://github.com/vectorcore-mobile/vectorcore-smsc) | SMS over IMS | built with EasyIMS patches ([packaging/vectorcore-smsc](packaging/vectorcore-smsc)) |
| [VectorCore MMSC](https://github.com/vectorcore-mobile/vectorcore-mmsc) | MMS | built with EasyIMS patches ([packaging/vectorcore-mmsc](packaging/vectorcore-mmsc)) |
| MariaDB, Redis, BIND, FRR, chrony, nftables | Databases, DNS, dynamic routing, time, firewall | Ubuntu 26.04 packages |
| Prometheus, Grafana | Metrics and dashboards | installed and set up by EasyIMS ([packaging/observability](packaging/observability)) |
| EasyIMS | Go API and privileged agent; React/TypeScript GUI | this repository |

The projects EasyIMS builds on are thanked in [CREDITS.md](CREDITS.md); third-party material used at run time
and its licences are listed in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).

## Repository layout

| Path | Contents |
|---|---|
| `cmd/` | Entry points: the API server (`easyims-api`), the privileged agent (`easyims-agent`), the Ro→Nchf gateway (`easyims-chfgw`) and the `easyimsctl` CLI |
| `internal/` | Go packages: IMS config rendering (`ims/` and its templates), subscribers/HSS, the MMTel TAS rules, SMS, charging gateway, network, observability, API |
| `web/` | The React GUI and the built-in documentation (`web/src/docs`) |
| `packaging/` | The installer and how each component is built, patched and installed. The MMTel server is not here: `packaging/mmtel/` pins its source, the public repository [EasyCore-MMTel](https://github.com/Easy5GCore/EasyCore-MMTel), and builds it on the host |
| `api/openapi.json` | The REST API description (also served at `/api/v1/openapi.json`, with a browser in the GUI) |
| `docs/` | Deployment guides (`docs/guides`) and images |

## Development

```sh
make build                       # Go binaries, web GUI and SMSC
go test ./...                    # Go tests (templates, rendering, API, services)
cd web && npm ci && npm test     # GUI, docs and explanation-coverage tests
```

Every feature is regression-tested in the project's lab (an Open5GS core, a simulated gNodeB and phones
with IPsec, a PSTN carrier simulator, ePDGs and an OCS) before it reaches real radios.

## Contributing

Work on feature branches and open pull requests into `main`. Use
[Conventional Commits](https://www.conventionalcommits.org/) for commit messages.
