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
| TAS (MMTel) | Supplementary services: call forwarding, barring, caller ID, Do Not Disturb, conferences; Ut for phones' settings | Kamailio, `easyims-mmtel` and a second Asterisk as the conference focus, when turned on |
| Media relay | Anchors RTP for every call | rtpengine |
| PSTN gateway | Calls to and from SIP carriers, short codes, transcoding | Asterisk |
| SMSC | SMS over IMS: stores each message and delivers it when the phone can take it | VectorCore SMSC, built with EasyIMS's patches |
| Charging gateway | Online charging (Ro) through a 5G CHF, when you charge through one | `easyims-chfgw` |
| DNS | Authoritative names for the IMS, EPC and 5GC domains | BIND |
| Dynamic routing | OSPF and BGP for the host's service addresses, when turned on | FRR |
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
- **Rating and balances.** Online charging (Ro) asks your own OCS, or a 5G CHF through
  EasyIMS's gateway, before and during each call and SMS. EasyIMS builds the IMS half only; the
  charging system that rates calls and keeps balances is yours. See [Charging](/docs/ims/charging).
- **Running the ePDG.** Wi-Fi calling works through an ePDG and a 3GPP AAA in your packet core,
  which EasyIMS never installs or runs. EasyIMS makes its IMS side Wi-Fi-ready and the
  [Wi-Fi Calling page](/wifi) tells you what the core, the ePDG and the Wi-Fi network need. See
  [Wi-Fi Calling](/docs/ims/wifi-calling).

> [!NOTE]
> EasyIMS owns every component it installs. Kamailio, pyHSS, rtpengine and Asterisk are installed,
> configured, started and upgraded by EasyIMS; you do not manage them by hand.

## The Overview page

The Overview is the page you land on. It is read-only and refreshes every few seconds. Every number
has a tooltip that says exactly what it counts.

- **Top row.** *Services running* (units that are stopped by design, such as an optional component
  that is switched off or the network guard that runs only while a network change waits, aren't
  counted), *IMS subscribers* (registered now out of those provisioned), *Problems* (what the Health
  page lists) and the *Test phone*.
- **Access.** One card with three columns: **4G · VoLTE**, **5G · VoNR** and **VoWiFi**. Each has a
  dot for its policy path (Rx to the PCRF, N5 to the PCF, the ePDG check) and the same cells: UEs
  registered and their public identities (from the access the P-CSCF saw in each UE's last
  REGISTER), and the calls of the last 24 hours, how many were answered and how many failed (from the
  [call records](/docs/ims/calls-and-media), by the access of either side; a call between two
  accesses counts under both). VoWiFi adds the Wi-Fi registrations refused. The **All access** row
  at the bottom has what can't be told apart per access: registered UEs and the S-CSCF's bindings,
  active calls, IPsec UEs and SAs, and media sessions. A cell shows a dash when its source isn't
  available (no call-records access, monitoring off).
- **Calls, Messaging, Media and Errors.** Calls now, setting up, placed and failed in 24 hours;
  SMS delivered, queued and failed at the built-in SMSC, MMS, and the SIP MESSAGE requests the
  P-CSCF saw in the last hour; rtpengine's sessions and packet rate (and online charging when it is
  on); and SIP, Diameter and N5 failures of the last hour, each with a one-hour trend where there is
  one.
- **IMS functions.** One tile per IMS function and other managed service, with its state, and the
  problems found under it. **Details** opens Health and **Manage** opens Services.
- **Host.** Load, memory, uptime and the last good backup, then the recent jobs and configuration
  changes.

## How the interface is organised

The left navigation follows the life of a deployment:

- **Overview, Health, Dashboards, Services, Logs and SIP trace** show what is happening now.
- **Network** owns the host's interfaces, routes and firewall.
- **IMS setup** is the wizard that configures and deploys the IMS core as one unit.
- **PSTN Breakout** connects carriers, numbers and short codes.
- **SMS**, **MMTel services**, **Wi-Fi Calling** and **Charging** set up those services and show
  their state.
- **Packet core** lists what your packet core needs and runs connectivity checks.
- **Subscribers** manages the HSS.
- **Jobs, Audit log, Users & access, System and Secrets** cover administration.
- **Components** lists the configuration of each component.

Every value the wizard writes can later be changed one setting at a time on the component pages, where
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
