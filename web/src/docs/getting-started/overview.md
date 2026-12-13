---
title: What EasyIMS is
summary: An IMS core for VoLTE and VoNR that sits beside your packet core, configured and run from this web interface.
order: 1
routes: [/]
tags: [introduction, ims, volte, vonr, overview, appliance]
---

EasyIMS is an IMS core packaged as an appliance. It gives a private LTE or 5G network the voice
service that phones expect: registration with SIM-based security, calls between subscribers with
guaranteed bit rate bearers, and calls to and from the public telephone network. You run it on one
Ubuntu host next to your packet core and configure everything from this web interface.

![EasyIMS between the phones, the packet core and the carriers](img/ims-architecture.svg "The phones reach EasyIMS through your packet core; EasyIMS reaches the PSTN through SIP carriers.")

## Why a packet core is not enough for voice

A packet core (EPC for 4G, 5GC for 5G) moves IP packets between phones and the outside world. It
does not know what a phone call is. VoLTE and VoNR put the call on top of IP, using SIP for
signalling and RTP for the voice itself, and the network functions that understand those protocols
form the **IP Multimedia Subsystem** (IMS, 3GPP TS 23.228).

A phone with VoLTE enabled will:

1. open a second data session on the `ims` APN (4G) or DNN (5G), next to its internet session;
2. learn the address of a **P-CSCF** from the packet core in that session;
3. register with the IMS using keys on its SIM, and protect the signalling with IPsec;
4. place and receive calls through the IMS, with the packet core granting a dedicated voice bearer
   for each call.

Without an IMS that answers on step 2 and 3, phones fall back to "LTE data only" or refuse to use
the network for voice at all.

## What EasyIMS contains

| Function | What it does | Built from |
|---|---|---|
| P-CSCF | The phone's first SIP hop: IPsec, identity assertion, media anchoring, QoS requests | Kamailio, with IMS modules built from upstream source |
| I-CSCF | Entry point of the home domain: asks the HSS which S-CSCF serves a user | Kamailio |
| S-CSCF | Registrar and call router: authenticates, applies service profiles, routes calls | Kamailio |
| HSS | Subscriber database: identities, SIM keys, service profiles | pyHSS |
| TAS (MMTel) | Supplementary services: call forwarding, barring, caller ID, Do Not Disturb; Ut for phones' settings | Kamailio and `easyims-mmtel`, when turned on |
| Media relay | Anchors RTP for every call | rtpengine |
| PSTN gateway | Calls to and from SIP carriers, short codes, transcoding | Asterisk |
| DNS | Authoritative names for the IMS, EPC and 5GC domains | BIND |
| Management | This web interface, the API, jobs, audit, metrics and logs | EasyIMS |

Each CSCF runs as its own systemd service (`kamailio-pcscf`, `kamailio-icscf`, `kamailio-scscf`).
State lives in MariaDB and Redis on the same host. The [architecture page](/docs/ims/architecture)
lists every service with its addresses and ports.

## What EasyIMS does not do

EasyIMS never configures or controls your packet core. The [Packet core page](/packet-core) tells you
what to set on the Open5GS side and checks what it can from here, but the changes are yours to
make. See [Packet core integration](/docs/ims/packet-core-integration).

These are outside the current scope:

- **Emergency calls.** Numbers such as 911 are refused, and a test code stands in for them. See
  [Emergency calls](/docs/pstn/emergency).
- **Network conference calls.** The MMTel TAS provides forwarding, barring and caller ID (see
  [MMTel supplementary services and Ut](/docs/ims/mmtel)), but there is no conference focus yet.
- **Online charging (Ro).** The S-CSCF has a name for an OCS, but charging stays off.
- **Running the ePDG.** Wi-Fi calling works through an ePDG and a 3GPP AAA in your packet core,
  which EasyIMS never installs or runs. EasyIMS makes its IMS side Wi-Fi-ready and the
  [Wi-Fi Calling page](/wifi) tells you what the core, the ePDG and the Wi-Fi network need. See
  [Wi-Fi Calling](/docs/ims/wifi-calling).

> [!NOTE]
> EasyIMS owns every component it installs. Kamailio, pyHSS, rtpengine and Asterisk are installed,
> configured, started and upgraded by EasyIMS; you do not manage them by hand.

## How the interface is organised

The left navigation follows the life of a deployment:

- **Overview, Health, Dashboards, Services, Logs and SIP trace** show what is happening now.
- **Network** owns the host's interfaces, routes and firewall.
- **IMS setup** is the wizard that configures and deploys the IMS core as one unit.
- **PSTN Breakout** connects carriers, numbers and short codes.
- **Packet core** lists what your packet core needs and runs connectivity checks.
- **Subscribers** manages the HSS.
- **Jobs, Audit log, Users & access, System and Secrets** cover administration.

Every value the wizard writes can later be changed one setting at a time under Configuration, where
each setting shows its documentation and, where a page explains it, a **Learn more** link to this
guide. The book icon beside a page title opens the guide for that page, and the book icon in the
top bar opens these documents.

## Who this guide is for

You know IP networking, and probably LTE or 5G radio and packet core. You may be new to IMS. Each
page starts with the concepts and the 3GPP terms, then explains how EasyIMS implements them, every
option the interface offers, and the practices and mistakes that matter in real deployments.

## See also

- [First setup](/docs/getting-started/first-setup): from installation to the first call.
- [Building a test lab](/docs/getting-started/lab): a small network to try EasyIMS on.
- [IMS architecture](/docs/ims/architecture): the functions, interfaces and services in detail.
- [API reference](/docs/api): every operation of the management API.
