---
title: Wi-Fi Calling
summary: How phones call over Wi-Fi through an ePDG in your packet core, what the core, the ePDG and the Wi-Fi network need, the Wi-Fi Calling page, how EasyIMS treats phones on Wi-Fi, and how to troubleshoot it.
order: 10
routes: [/wifi, /packet-core, /health, /subscribers/$imsi]
settings: ["wifi.*", "define:WITH_WIFI_QOS", "define:WITH_WIFI_POOL_CHECK", "define:UE_POOLS", "modparam:ipops"]
tags: [vowifi, wi-fi calling, wifi, wlan, epdg, ikev2, ipsec, eap-aka, swu, s2b, s6b, swm, swx, 3gpp aaa, apco, ims apn, ue pool, p-access-network-info, cellular-network-info, i-wlan-node-id, ieee-802.11, rat-type, ip-can-type, an-trusted, non-3gpp, ratType, wlan, vectorcore, vectorcore-epdg, vectorcore-aaa, osmo-epdg, strongswan, iphone, pixel, coims, samsung, "403", warning 399, wrong apn, registered location, emergency]
---

Wi-Fi calling (VoWiFi) lets a phone make and take IMS calls over any Wi-Fi network: at home, in a
building without coverage, abroad. The phone reaches your packet core through an **ePDG** and then
registers with EasyIMS exactly as it does on LTE. The ePDG and everything around it belong to the
packet core: EasyIMS never installs or runs them. This page explains what each side does, what to
set up, and what EasyIMS shows about phones on Wi-Fi.

Everything about Wi-Fi calling in EasyIMS is on the [Wi-Fi Calling](/wifi) page in the main menu:
the phones on Wi-Fi now, refused registrations and the ePDG check, the settings, and a setup
checklist for what lives outside EasyIMS (see [The Wi-Fi Calling page](#the-wi-fi-calling-page)).

> [!CAUTION]
> **Emergency calls can't complete over Wi-Fi with EasyIMS**, as on any other access: EasyIMS
> doesn't support emergency calling (see [Emergency calls](#emergency-calls)).

## Concepts

### How Wi-Fi calling works

1. **The phone finds the ePDG.** On Wi-Fi, a phone with Wi-Fi calling turned on looks up the ePDG
   name of its home network, `epdg.epc.mnc<MNC>.mcc<MCC>.pub.3gppnetwork.org`, through the Wi-Fi
   network's DNS server (or uses an ePDG address configured in the phone).
2. **It builds a tunnel with its SIM.** The phone sets up an IKEv2/IPsec tunnel to the ePDG over the
   internet (UDP 500, then 4500). It authenticates with **EAP-AKA**, using the same SIM keys as on
   LTE: the ePDG asks a **3GPP AAA server**, which gets the authentication vectors from the core's
   HSS.
3. **The tunnel names the IMS APN.** In IKEv2 the phone names the access point it wants (`ims`).
   The ePDG opens a session for that APN at the PGW (or SMF), so the core gives the phone an
   address **from the same IMS pool as on LTE**. The PGW also returns the P-CSCF address, which the
   ePDG hands to the phone in the tunnel's configuration reply.
4. **The phone registers with EasyIMS inside the tunnel.** Everything that follows is ordinary IMS:
   a REGISTER to EasyIMS's P-CSCF, IMS AKA, IPsec sec-agree, calls and SMS. The only differences the
   IMS sees are in two headers: `P-Access-Network-Info` says Wi-Fi (`IEEE-802.11` or a variant,
   with `i-wlan-node-id`, the access point's MAC address), and `Cellular-Network-Info` may carry
   the last cell the phone saw on cellular.

### Who runs what

| Function | Lives in | EasyIMS's part |
|---|---|---|
| ePDG: the phone's IKEv2/IPsec tunnel (SWu), sessions to the PGW (S2b) | Packet core | None. The requirements sheet says what it needs. |
| 3GPP AAA: EAP-AKA for the ePDG (SWm), vectors from the HSS (SWx), authorisation for the PGW (S6b) | Packet core | None |
| HSS with SWx, holding the SIM keys | Packet core | None. EasyIMS's own HSS has no SWx; EAP-AKA always comes from the core's HSS. |
| PGW/SMF with S2b and S6b, the IMS APN and its pool | Packet core | The same requirements as for LTE. |
| P-CSCF, I-CSCF, S-CSCF, media, HSS for IMS | EasyIMS | Recognises phones on Wi-Fi, applies the Wi-Fi QoS setting, refuses a wrong APN, shows the access. |

EasyIMS never installs, configures or controls the ePDG or the AAA (ADR-0008, the packet-core
boundary), exactly as with the rest of the core.

### No Wi-Fi APN and no Wi-Fi pool

Wi-Fi calling is not a separate service with its own APN. The tunnel carries the phone's **IMS APN**,
so the phone comes from the IMS pool you already declared under
[UE pool routing](/docs/ims/packet-core-integration#ue-pool-routing), through the same route and the
same firewall rules. There is nothing to add in EasyIMS for it.

A REGISTER that says Wi-Fi but comes from **outside every declared UE pool** means the ePDG put the
phone on another APN. EasyIMS refuses it (see [Wrong APN](#wrong-apn-refused-wi-fi-registrations))
instead of accepting it silently.

### Moving between LTE and Wi-Fi

When a phone moves from LTE to Wi-Fi or back, it **re-registers** over its new access with a new
`P-Access-Network-Info`. It keeps the same IMS-pool address only when the ePDG and the PGW hand the
session over between the two accesses (with Open5GS this needs the two fixes under
[The packet core requirements](#the-packet-core-requirements) and
[EasyCore-ePDG](#easycore-epdg-and-vectorcore-aaa)); otherwise it gets a new address and registers again from it,
and a call in progress drops. The P-CSCF notes each change of access in its log, and the subscriber
page shows the access as the P-CSCF knows it now (see [How EasyIMS knows the access](#how-easyims-knows-the-access)).

## How EasyIMS treats phones on Wi-Fi

- **Recognising Wi-Fi.** The P-CSCF reads the first value of `P-Access-Network-Info`: `IEEE-802.11`
  (any variant: `IEEE-802.11a`, `b`, `g`, `n`, `ac`, `ax`), `3GPP-WLAN` or
  `untrusted-non-3GPP-VIRTUAL-EPC` means Wi-Fi; `3GPP-NR…` means NR; anything else LTE. A copy marked
  `network-provided` is the network's, not the phone's. The access is remembered per phone address,
  across restarts.
- **QoS for calls.** By default a phone on Wi-Fi gets **no per-call QoS request** (no Rx or N5 for
  its calls): its media stays on the default bearer of the ePDG's session. You can change that on
  [the Wi-Fi Calling page](#the-wi-fi-calling-page), under **Call QoS**.
- **Registration-time Rx.** The P-CSCF's Rx subscription to the signalling path is sent for phones
  on Wi-Fi too. Open5GS's PCRF accepts it for a Wi-Fi session only from **2.7.7**; with an older
  release, or a wrong APN, it is refused, the P-CSCF logs a warning that says so, and the phone
  registers anyway.
- **The pool check.** A Wi-Fi REGISTER from outside the declared UE pools is refused with `403`
  (below).
- **What the core reports.** For a session through an ePDG, the PGW's Gx request to the PCRF carries
  `RAT-Type` WLAN (0), `IP-CAN-Type` Non-3GPP-EPS (6) and `AN-Trusted` UNTRUSTED (1), as seen in the
  Gx `CCR-I` of a EasyCore-ePDG session. A PCRF that reports an access change to the P-CSCF (an Rx
  `RAR` with `IP-CAN_CHANGE`), or a PCF that reports `ACCESS_TYPE_CHANGE` on N5, moves the phone at
  once; Open5GS sends neither (below).

> [!NOTE]
> Open5GS 2.8.0's PCRF always puts `RAT-Type` EUTRAN (1004) and `IP-CAN-Type` 3GPP-EPS (5) in its
> Rx answers, even for a Wi-Fi session: they are hardcoded in `pcrf-rx-path.c`. An Rx answer that
> says EUTRAN doesn't mean the phone is on LTE; the Gx side has the real values.

## How EasyIMS knows the access

The P-CSCF keeps one **access record** per registered phone address: the access (LTE, NR or
Wi-Fi), where it came from, when it was last confirmed and last changed, and the packet core's last
report. The subscriber page, the Wi-Fi Calling page, the Overview and Health all read it.

**It follows the registration exactly.** The record is made when the registration's `200 OK` goes
back to the phone and removed in the same step as the phone's last registered contact at the
P-CSCF, whatever removed it:

| How the registration ends | What the P-CSCF sees |
|---|---|
| The phone de-registers (`Expires: 0`) | The contact is deleted |
| The registration expires | The contact expires |
| **De-register** on the subscriber page, or the S-CSCF ends it | The S-CSCF's reg-event `NOTIFY` says `deactivated` or `rejected`; the contact is deleted |
| The phone leaves (its PDN session ends) on Rx | The PCRF aborts the registration's Rx session (`ASR`); the contact is de-registered |
| The signalling bearer is lost on Rx | The PCRF's `RAR` says so, the P-CSCF ends the Rx session (`STR`); the contact is de-registered |
| The phone leaves on N5 | The PCF ends the registration's session (`/terminate`) or reports its signalling path lost; the P-CSCF de-registers the phone's contacts |
| The phone stops answering keepalives | After about five minutes of failed `OPTIONS` the contact is de-registered and its IPsec SAs are removed |
| The P-CSCF restarts | Records are saved and reloaded; about 15 s after the start, records of phones that are no longer registered are removed |

A phone that registered again from a new port keeps its record when the old contact goes. The
removal is logged ("IMS: UE … is no longer registered …: its access record is removed").

**Which fact wins.** Two sources can name the access:

- **The phone's SIP:** the `P-Access-Network-Info` of each request it sends (REGISTER, calls,
  replies), dated when the phone sent it.
- **The packet core:** an Rx `RAR` from the PCRF with `Specific-Action` `IP-CAN_CHANGE` (6), which
  the registration's Rx session subscribes to, carrying `IP-CAN-Type`, `RAT-Type`, `AN-Trusted`,
  `AN-GW-Address` and `3GPP-User-Location-Info` (TS 29.214 §4.4.6.4, §4.4.6.7); or an N5
  `ACCESS_TYPE_CHANGE` notification from the PCF with `accessType`, `ratType` and `anGwAddr` (TS
  29.514 §4.2.5.8). Dated when it arrives.

The newer fact wins: a packet core report newer than the phone's last request replaces its access;
a newer request replaces an older report. A request's header is dated when the request arrived, so a
report that came in while the request was in progress isn't undone by its reply. The record keeps
both: the access and its source (**phone (SIP)**, **PCRF (Rx)**, **PCF (N5)**, or **not said**
for a phone that sent no `P-Access-Network-Info`, counted as LTE), and the packet core's last
report with its access type, RAT type and access gateway (the ePDG on Wi-Fi). Each change is logged
with its source.

### What Open5GS sends

Open5GS (checked in its source, `main` and 2.8.0) **reports no access change** to the IMS, on
either interface:

- Its PCRF never sends an Rx `RAR`, ignores the `Specific-Action` subscriptions in the AAR, and
  answers every AAR with `IP-CAN-Type` 3GPP-EPS and `RAT-Type` EUTRAN. Its SMF never sends a Gx
  `CCR-U`, so the PCRF never learns of a change either.
- Its PCF never sends an N5 `EventsNotification`; it has no non-3GPP 5G access (no N3IWF), so
  `ACCESS_TYPE_CHANGE` can't happen.
- What it does send: when a PDN session ends (the phone leaves Wi-Fi and the ePDG deletes the S2b
  session, or a handover replaces the old session), the PCRF aborts the Rx sessions on it (`ASR`);
  when a 5G PDU session ends, the PCF sends `/terminate`.

So with Open5GS a phone's access comes **from its SIP only**, and a phone that **leaves Wi-Fi drops
out at once**: the ePDG deletes the session, the PCRF sends the `ASR`, the P-CSCF de-registers the
phone and removes its record within the same second. Health and the Wi-Fi Calling page show how many
phones have a packet core report and how many are known from SIP only. A handover between LTE and
Wi-Fi with Open5GS is two separate sessions: the old one's `ASR` de-registers the phone, and it is
back on the new access when it registers again (its calls with Rx QoS end).

What Open5GS would need to report access changes on Rx, and a fault in its handover, are in the
packet core requirements (**Wi-Fi calling: how EasyIMS learns a phone's access**).

### Calls when the access changes

A call keeps the QoS it was set up with until the phone updates it. When a phone moves from Wi-Fi
to LTE or NR during a call and Wi-Fi call QoS is off, the call has no voice bearer yet: the P-CSCF
can't ask for one by itself (an Rx or N5 request needs the call's media description, which only the
call's signalling carries). The phone's next `re-INVITE` or `UPDATE` of the call, which names its
new access, runs the Rx or N5 request in its answer, and the voice bearer follows; the P-CSCF logs a
note when a phone with that setting leaves Wi-Fi. The in-call access report of TS 24.229 §5.2.14
(a `MESSAGE` from the phone) is not used.

## Setting it up

### The packet core requirements

On the [Wi-Fi Calling](/wifi) page, under **Core and ePDG**, turn on **Wi-Fi calling (VoWiFi)** and
choose the ePDG you run. The requirements sheet on the [Packet core](/packet-core) page gains a
**Wi-Fi calling (ePDG)** section, written for that ePDG and your core, and the Wi-Fi Calling page's
**Setup checklist** shows the same requirements step by step, with the live checks:

- **A core with S2b, S6b and SWx.** With Open5GS, **2.7.7 or later**: S2b, S6b and SWx exist since
  2.3.1, the P-CSCF handed over in APCO since 2.7.1, Wi-Fi to LTE handover fixes came in 2.7.5, and
  from 2.7.7 the PCRF accepts the P-CSCF's registration-time Rx on Wi-Fi. Open5GS has no ePDG and no
  AAA of its own. The sheet gives the `ConnectPeer` lines that let the AAA reach the HSS (SWx) and
  the SMF reach the AAA (S6b).
- **Open5GS's SMF and a move from LTE.** A phone on LTE that moves to Wi-Fi asks to keep its `ims`
  connection and address (a handover). Open5GS's SMF refuses it with GTPv2 cause 126 (*Multiple
  accesses to a PDN connection not allowed*) when `ims` is the phone's only LTE connection, as it is
  for phones that attach with the `ims` APN alone. Give the phones a second APN on LTE (normally
  `internet`), or change the SMF's check (`src/smf/s5c-handler.c`) to allow it; TS 23.402 lets a
  phone move all its connections to Wi-Fi. A phone that starts on Wi-Fi with LTE off isn't affected.
- **MTU between the ePDG and the UPF.** GTP-U adds 36 bytes to each of the phone's packets, and
  EasyCore-ePDG sets *don't fragment*, so a full-size packet needs more than 1500 bytes on that path
  and is dropped on a 1500-byte link. Give the path an MTU of at least 1536 bytes.
- **The ePDG's sessions use the `ims` APN and its pool.** The same `ims` session, QCI 5 default
  bearer and PCC rules as for LTE serve Wi-Fi, with no NAT between the pool and EasyIMS.
- **The ePDG's APN, P-CSCF, PGW and AAA settings**, for the ePDG you chose (below).
- **The ePDG name on the Wi-Fi networks' DNS** (below).
- **Handsets** (below).

Two items can only be confirmed by you: the Wi-Fi networks' DNS resolves the ePDG name, and the
handsets have Wi-Fi calling enabled on your PLMN. Confirm them in the setup checklist, or with the
other manual items in the Packet core checks.

### Reference ePDGs

EasyIMS documents two open-source ePDGs, both with Open5GS 2.7.7 or later. Neither is part of
EasyIMS: you build and run it in your packet core.

#### EasyCore-ePDG and vectorcore-aaa

The EasyCore stack's ePDG: EasyCore's fork of VectorCore Mobile's ePDG in Go
([github.com/Easy5GCore/EasyCore-ePDG](https://github.com/Easy5GCore/EasyCore-ePDG)), with VectorCore's AAA
(`vectorcore-aaa`) for SWm, S6b and SWx. In the stack it runs as an active/standby pair, like the core and EasyIMS.

- It takes the APN from the phone's IKEv2 request (`IDr`), so phones land on `ims` without any
  setting; its `apn.default` is used only when a phone names none.
- It asks the PGW for the P-CSCF in APCO and hands it to the phone, so the phone gets the P-CSCF
  from the core's `p-cscf` list: nothing to set in EasyIMS.
- It is young: its first commit is from June 2026 and it has one maintainer.
- It needs root, Linux kernel 5.15 or later and an XDP-capable network interface for its GTP-U data
  path.
- Its IKEv2 certificate must have the key usage `digitalSignature` (TS 33.402 §8.2.4.3), or the
  ePDG won't start.
- It carries dedicated bearers. In the EasyIMS lab (Open5GS 2.8.0), each call's voice bearer
  reached it as an S2b Create Bearer Request, which it accepted, and was deleted at hang-up, so
  **same as cellular** QoS works with it.
- Leave its SWm `destination_host` unset: `vectorcore-aaa` answers a session-termination request
  that carries a `Destination-Host` with result code 5001.
- Up to commit 29ce207 it sends the PGW an empty address (`0.0.0.0`) on a handover from LTE, instead
  of the address the phone asked to keep (TS 29.274 §7.2.1 says the ePDG fills it in from the
  phone's request). The PGW then hands out a new address, the ePDG logs `handover PAA mismatch`, and
  Android phones drop the tunnel within a second. The EasyIMS lab runs it with a small patch that
  sends the phone's address.
- Its IPsec local address is the source address of the host's route back to the phone. On a host
  with several addresses, give the route to the Wi-Fi networks the ePDG's address as source
  (`ip route … src <ePDG address>`); otherwise the phone's packets are discarded (the kernel counter
  `XfrmInNoStates` rises) and nothing reaches EasyIMS.

#### osmo-epdg and strongswan-epdg

From Osmocom and sysmocom: `osmo-epdg` (Erlang, with an embedded AAA) and `strongswan-epdg` (a
strongSwan fork for the IKEv2 side). Use the community branches `osmo-epdg`
`fix_vowifi_qos_provisioning` and `strongswan-epdg` `fix_dns_parse`, or a release with the same
fixes. The EasyIMS lab ran commits 73959fc and 46c8c53 of those branches with Open5GS 2.8.0:
phones got `ims` addresses and the P-CSCF from the core, registered, and called in both directions.

- **It keeps the first APN each IMSI attached with** until osmo-epdg restarts. It sends the APN the
  phone asks for, but a phone that once attached for `internet` keeps landing in the internet pool
  (the cause behind docker_open5gs issue #665), and EasyIMS refuses its Wi-Fi registrations as a
  wrong APN. Restart osmo-epdg to clear it.
- **strongswan-epdg `master` hands phones a fixed P-CSCF and DNS** (`10.74.0.31`); the
  `fix_dns_parse` branch hands out the ones from the PGW's APCO.
- **osmo-epdg `master` breaks calls when the PCRF asks for a voice bearer**: it mishandles the
  Create Bearer Request, and a Delete Bearer tears the whole session down.
  `fix_vowifi_qos_provisioning` fixes both, but voice still shares the phone's single kernel GTP
  tunnel, so there is no separate voice bearer: keep Wi-Fi QoS off with it.
- Its AAA is built in: it connects to the core's HSS for SWx and listens for the SMF's S6b. Let
  both Diameter links come up before phones attach ("No S6b Diameter Peer" otherwise). The host
  needs the `gtp` kernel module.
- These branches start its state machines with debug tracing, which writes the SWx authentication
  vectors to its log: remove that before production.
- Limits: **no Wi-Fi/LTE handover** (each move is a fresh attach, and a call in progress drops),
  **no separate voice bearer**, **no emergency support**, and **no SQN resynchronisation** upstream.
- Samsung phones that ask only for the legacy P-CSCF attributes need strongSwan's `attr` plugin to
  serve them.

#### Other ePDGs

Choose **generic** for a commercial ePDG or another open one. The sheet then lists what any ePDG
must do for EasyIMS: put the APN from the phone's `IDr` (normally `ims`) in its session request to
the PGW, ask for the P-CSCF in APCO and return it to the phone (`P_CSCF_IP4_ADDRESS`, RFC 7651),
reach the PGW and the AAA, support NAT traversal (UDP 4500), and accept the IKE proposals phones
offer.

### The ePDG name on the Wi-Fi network

Unless a phone has a static ePDG address, it builds the ePDG name from its home PLMN, with a
three-digit MNC:

```text
epdg.epc.mnc<MNC>.mcc<MCC>.pub.3gppnetwork.org
```

For the test PLMN 001-01 that is `epdg.epc.mnc001.mcc001.pub.3gppnetwork.org`. The phone asks the
**Wi-Fi network's** DNS server, so the record goes there (your router, dnsmasq, Unbound…), pointing
at the address phones use to reach the ePDG. The requirements sheet gives the record and ready
snippets for dnsmasq and Unbound. EasyIMS's own DNS server serves only the IMS zones and is not the
Wi-Fi network's resolver.

- **Android ignores the SIM's ePDG files**: the DNS record (or a carrier setting) is what counts.
- **For 001-01, public DNS answers `127.0.0.1`** (a sinkhole) for the ePDG name. The Wi-Fi
  network's resolver must override the name, or the phones need a static ePDG address.
- The emergency form of the name, `sos.epdg.epc…`, should stay unanswered: EasyIMS doesn't support
  emergency calls.

### Keep the IMS APN IPv4-only

Over Wi-Fi a phone prefers IPv6 when the APN offers it, and would then look for an IPv6 P-CSCF.
Keep the `ims` APN/DNN IPv4-only in the core: EasyIMS doesn't support an IPv6 P-CSCF yet (see
[Registration and security](/docs/ims/registration-and-security)). EasyIMS can't see the APN's PDN
type, but the Packet core checks warn when an IPv6 UE pool is declared.

### The Wi-Fi Calling page

**Wi-Fi Calling** in the main menu gathers everything about Wi-Fi calling. Its sections:

| Section | What it shows |
|---|---|
| Overview | Phones on Wi-Fi now, Wi-Fi registrations refused in the last day (wrong APN) with the fix, the result of the ePDG check, the call QoS in force, and the registered phones split by access (LTE, 5G NR, Wi-Fi) with the Wi-Fi phones' access point and last cell. |
| Core and ePDG | Wi-Fi calling on or off and the ePDG you run (below). |
| Call QoS | QoS for phones on Wi-Fi (below). |
| ePDG check | The [ePDG check](#the-epdg-check)'s settings and its last result. |
| Setup checklist | What you set up outside EasyIMS, in four steps: the core (Open5GS's S2b, S6b and SWx, and the `ims` APN), the ePDG you chose, the ePDG name on the Wi-Fi network's DNS, and the handsets. Each step shows the requirements, filled in with your values, and the results of the checks that exist for it: **Run checks** runs the Packet core checks, the ePDG check's latest result is shown live, and the two manual items have a **Confirm** button. |
| Review, Deploy | Deploys the saved IMS site, as on the SMS and MMTel pages. |

Its settings:

| Option | Default | Where it is kept | What it does |
|---|---|---|---|
| Wi-Fi calling (VoWiFi) | Off | Packet core profile, saved at once | Includes the Wi-Fi calling (ePDG) requirements in the Packet core sheet and the setup checklist, and the Wi-Fi checks in the Packet core checks. Changes nothing on this host. |
| ePDG | EasyCore-ePDG | Packet core profile, saved at once | The ePDG the requirements and checks are written for: EasyCore-ePDG with vectorcore-aaa, osmo-epdg with strongswan-epdg, or another ePDG (standards). |
| QoS for phones on Wi-Fi | Off | IMS site, deployed | **Off**: no per-call Rx or N5 for phones on Wi-Fi; their calls use the default bearer of the ePDG's session. **Same as cellular**: Rx, then N5, as on LTE (`WITH_WIFI_QOS`). Deploying a change restarts only the P-CSCF. |
| ePDG check | Off | IMS site, deployed | Runs the read-only [ePDG check](#the-epdg-check), shown on the Wi-Fi Calling page and on Health. Changes no files and restarts nothing. |
| ePDG address | Empty | IMS site, deployed | The ePDG to check, as an IP address or a host name. Empty checks the name phones build from your PLMN. |
| DNS server | Empty | IMS site, deployed | The DNS server to resolve the ePDG name with, ideally the Wi-Fi network's. Empty uses this host's resolver. |

The IMS site settings are saved to the site draft with **Save**, and go live with **Deploy** on the
page (or a deployment from IMS setup or another page). IMS setup's Packet core step only points to
this page.

Keep QoS **off** unless your ePDG carries dedicated bearers. With **same as cellular**, the PCRF
installs the voice rule and the PGW sends a Create Bearer Request over S2b, which the ePDG must
accept. EasyCore-ePDG does: in the EasyIMS lab it accepted the voice bearer of each call and
released it at hang-up. osmo-epdg (`fix_vowifi_qos_provisioning`) accepts the request but has no
separate voice bearer to put it on, and its `master` branch drops the call. The
registration-time Rx is sent either way.

The P-CSCF also gets the UE pools from **Network → Routes → UE pool routing** and the firewall's UE
pools, for the pool check (`WITH_WIFI_POOL_CHECK`, `UE_POOLS`). They are written into its
configuration when the IMS is deployed: after adding or removing a pool, deploy the IMS again. With
no pool declared there is no check.

### Handsets

Whether a phone offers Wi-Fi calling at all is decided by its maker's settings for your PLMN, not by
the network:

| Phone | Wi-Fi calling on a private network | Seen in the EasyIMS lab (001-01, December 2026) |
|---|---|---|
| iPhone | Offered on the 001-01 test PLMN. Not on 999-xx or 315-010 (US CBRS): Apple treats those networks as data-only, so there is no IMS voice at all, over Wi-Fi or LTE. | Works: registration and calls over Wi-Fi |
| Pixel and other AOSP phones | Off for unknown carriers. Enable it with CoIMS through an ARA-M rule on the SIM (for example a sysmoISIM-SJA2 or SJA5), which can also set a static ePDG address. | Pixel 7 (Android 17): works, registration and calls over Wi-Fi, and a 5G to Wi-Fi handover that keeps its address |
| Samsung | Only on PLMNs Samsung recognises as real operators, or a carrier profile it already has. A phone on a carrier's profile looks up that carrier's ePDG name, not the 3GPP one: on a Verizon profile, `wo.vzwwo.com`. | Galaxy S22: works, registration and calls over Wi-Fi. XCover Pro on a Verizon profile: looks up `wo.vzwwo.com`, then starts no tunnel, even with the name pointing at the lab's ePDG |

A Wi-Fi calling switch in the phone's settings doesn't mean the phone uses it on your PLMN.

The phone must also send its ePDG lookup to a resolver that knows the name. A manual DNS server on an
iPhone's Wi-Fi network replaces every other resolver; an Android phone keeps the resolvers the
network hands out, IPv6 ones from the router included, and may ask one of those. Hand the right
resolver out from the Wi-Fi network itself (DHCP, and IPv6 if the network has it), or override the
name on the router.

## Seeing phones on Wi-Fi

- **Wi-Fi Calling page.** Its Overview has the phones on Wi-Fi now, the refused Wi-Fi registrations
  of the last day with the fix, the ePDG check's result, the call QoS in force, and the registered
  phones split by access.
- **Subscriber page.** Each registration shows an access badge, **LTE**, **NR** or **Wi-Fi**. For
  Wi-Fi it adds the access point's MAC (from `i-wlan-node-id`) and the last cell the phone saw on
  cellular, with how long ago (from `Cellular-Network-Info`). A Wi-Fi registration that was refused
  for a wrong APN is shown with its explanation. A **Wi-Fi** badge leads to the Wi-Fi Calling page.
- **Overview.** The Access card has a **VoWiFi** column beside 4G and 5G: the phones registered on
  Wi-Fi, their identities, the calls of the last 24 hours, and the Wi-Fi registrations refused in
  the last day (which lead to the Wi-Fi Calling page). The dot beside the name shows the ePDG
  check's result when it is on.
- **Health.** A Wi-Fi calling section with the registered phones by access, the refused Wi-Fi
  registrations of the last day and what they mean, and the result of the ePDG check when it is on.
- **Dashboards → IMS: VoWiFi.** Over time: the registered phones by access, access changes
  (handovers such as 5G → Wi-Fi), call legs answered on each access, refused Wi-Fi registrations,
  and the ePDG check with its IKE round trip. The P-CSCF counts the access changes and answered
  calls (`kamailio_pcscf_access_changes`, `kamailio_pcscf_answered_calls`); `easyims-api` serves
  the rest (`easyims_vowifi_*`).
- **Packet core checks.** With Wi-Fi calling on, **Run checks** adds: the IMS APN is IPv4-only;
  phones on Wi-Fi register from the IMS pool (it fails when a Wi-Fi registration was refused in the
  last day); the ePDG answers phones (the ePDG check).
- **SIP trace.** The explain panel covers the Wi-Fi values of `P-Access-Network-Info`,
  `Cellular-Network-Info`, the `403` and its `Warning: 399`, and the Diameter values `RAT-Type`,
  `IP-CAN-Type` and `AN-Trusted`. The P-CSCF's log lines about access changes, Wi-Fi QoS and
  refused registrations are explained too.

Each registration also shows **Access known from** (the phone's SIP, the PCRF on Rx, or the PCF on
N5, with when it was last confirmed) and the **Packet core report**, if any. The access is recorded
at each registration's `200 OK`, updated by every newer fact and removed with the registration
(see [How EasyIMS knows the access](#how-easyims-knows-the-access)); it is kept across P-CSCF
restarts.

### Wrong APN: refused Wi-Fi registrations

When a REGISTER says Wi-Fi but comes from an address outside every declared UE pool, the P-CSCF
answers:

```text
SIP/2.0 403 Forbidden - Wi-Fi access outside the IMS UE pools
Warning: 399 pcscf.<IMS domain> "Wi-Fi access from outside the IMS UE pools: the ePDG is not using the IMS APN"
```

It saves no contact, sends nothing on to the core, and keeps the refusal (address, identity, first
and last time, count) for a day. Health, the subscriber page and the Packet core checks explain it:
the ePDG's session is not on the IMS APN. Fix the ePDG so that it asks the PGW for the APN the phone
names. If that can't be done, declare the pool it really uses under
[UE pool routing](/docs/ims/packet-core-integration#ue-pool-routing), give that APN the `ims` PCC
rules, and deploy the IMS again.

## The ePDG check

An optional, read-only check of what a phone does first, run from the EasyIMS host. It is off by
default; turn it on on the Wi-Fi Calling page, under **ePDG check**, and deploy.

1. It resolves the ePDG name (or the configured address) through the chosen DNS server.
2. It sends **one IKEv2 `IKE_SA_INIT`** to each address on UDP 500, with the proposals phones
   commonly offer, and classifies the answer: answered (with the proposal the ePDG chose, and
   **NAT-T: supported / not offered**: phones behind home routers need NAT traversal),
   `NO_PROPOSAL_CHOSEN`, `INVALID_KE_PAYLOAD`, another error notify, **port closed**, **no route**
   or **no answer**. These three failures mean different things: *port closed* is an ICMP port
   unreachable (the ePDG's host is up but nothing listens on UDP 500: is the ePDG running, or
   crash-looping?), *no route* means this host has no route to the address (or a router said the
   network is unreachable), and *no answer* is silence with no ICMP error (the host is down, or a
   firewall drops UDP 500). When no address answers, the result also shows the cause with the
   route this host uses to the ePDG, and says so when that route is the default route out of the
   management interface instead of the service network.
3. It never authenticates and never builds a tunnel: the exchange is abandoned after the first
   answer. Results are cached for a minute.

The check runs with the deployed settings: after changing them, deploy the IMS.

The result shows on the Wi-Fi Calling page (its Overview, the ePDG check section and the setup
checklist's ePDG and DNS steps), on Health, and in the Packet core check "The ePDG answers phones".
It is seen from
the EasyIMS host: a pass here doesn't prove that phones on a given Wi-Fi network resolve and reach
the ePDG, which is why the DNS server is a setting.

## Emergency calls

**Emergency calls can't complete over Wi-Fi with EasyIMS.** EasyIMS doesn't support emergency
calling on any access (ADR-0020): the S-CSCF refuses emergency numbers and `urn:service:sos`, and
none is ever routed to a carrier. Make sure your users know they must reach emergency services
another way. See [Emergency calls](/docs/pstn/emergency).

In the US, an operator that offers Wi-Fi calling with PSTN service must also collect a
**Registered Location** for each user (47 CFR 9.11, for interconnected VoIP that is not fixed).

## Troubleshooting

| Symptom | Likely cause | What to do |
|---|---|---|
| The Wi-Fi REGISTER gets `403 Forbidden - Wi-Fi access outside the IMS UE pools` | Wrong APN: the ePDG put the phone's session on another APN (osmo-epdg keeps the first APN an IMSI used, such as `internet`), so its address is in no declared pool | Make the ePDG use the APN the phone names (osmo-epdg: restart it). Otherwise declare the pool it uses and deploy the IMS again. |
| Log: "the registration Rx of Wi-Fi UE … was refused" | Open5GS older than 2.7.7, or a wrong APN (no Gx session for that address on `ims`) | Upgrade Open5GS; check the ePDG's APN. The phone registers anyway. |
| An Rx answer says `RAT-Type` EUTRAN for a phone on Wi-Fi | Open5GS 2.8.0's PCRF hardcodes EUTRAN and 3GPP-EPS in Rx answers | Nothing is wrong; read the Gx request from the SMF for the real values. |
| The phone never offers Wi-Fi calling | The handset's settings for your PLMN (iPhone on 999-xx or 315-010, Pixel without CoIMS, Samsung on an unknown PLMN) | See [Handsets](#handsets). |
| Wi-Fi calling is on but the phone never connects | The ePDG name doesn't resolve on that Wi-Fi network (for 001-01 public DNS answers `127.0.0.1`), or UDP 500/4500 is blocked | Override the name on the Wi-Fi network's resolver, or give the phones a static ePDG address; turn on the ePDG check with that resolver. |
| The phone shows Wi-Fi calling, but its calls never reach EasyIMS | It is on another Wi-Fi network, or its tunnel has gone (the ePDG has no session for it) | Check which network the phone is on and the ePDG's sessions; turn Wi-Fi calling off and on. |
| ePDG log: `S2b Create Session rejected cause=126` | Open5GS's SMF refuses to move the phone's only LTE connection to Wi-Fi | A second LTE APN for the phones, or change the SMF (see [The packet core requirements](#the-packet-core-requirements)). |
| The tunnel comes up and the phone deletes it within a second; ePDG log: `handover PAA mismatch` | The ePDG didn't send the phone's address on the handover, so the PGW gave a new one | Fix the ePDG (see [EasyCore-ePDG and vectorcore-aaa](#easycore-epdg-and-vectorcore-aaa)). |
| The tunnel is up but nothing from the phone reaches the P-CSCF; `XfrmInNoStates` rises on the ePDG host | The IPsec local address isn't the address the phone sends to | Give the route to the Wi-Fi networks the ePDG's address as source. |
| Wi-Fi registration works but larger packets or calls fail | GTP-U packets over 1500 bytes are dropped between the ePDG and the UPF | Raise the MTU on that path to at least 1536 bytes. |
| ePDG check: no answer | Silence on UDP 500 and no ICMP error: the host is down, or a firewall drops the packets | Check the address the name resolves to and the firewalls between the host and the ePDG. |
| ePDG check: port closed | ICMP port unreachable: the ePDG's host is up, but nothing listens on UDP 500 | Start the ePDG; if it keeps restarting, read its logs (a crash-looping service looks exactly like this). |
| ePDG check: no route | This host has no route to the ePDG's address | Check the routing status (OSPF and BGP neighbors, MTU) and static routes. |
| ePDG check: `NO_PROPOSAL_CHOSEN` | The ePDG accepts none of the IKE proposals phones commonly offer | Widen its IKE proposals (AES-CBC or AES-GCM, SHA-1/SHA-2, MODP-1024/2048). |
| ePDG check: `INVALID_KE_PAYLOAD` | The ePDG wants a Diffie-Hellman group phones don't commonly offer | Allow the common groups (MODP-1024/2048, ECP-256). |
| EasyCore-ePDG doesn't start | Its certificate lacks the key usage `digitalSignature` | Reissue the certificate with it (TS 33.402 §8.2.4.3). |
| `vectorcore-aaa` answers a session termination with 5001 | The ePDG's SWm `destination_host` is set | Leave it unset. |
| Phones on osmo-epdg register to the wrong P-CSCF | strongswan-epdg `master` hands out a fixed P-CSCF (`10.74.0.31`) | Use the `fix_dns_parse` branch, which hands out the APCO's. |
| A phone on Wi-Fi never reaches the P-CSCF at all (nothing in the SIP trace) | Its address is in a pool with no route to EasyIMS, often the wrong APN's | Check the phone's address; fix the APN as above. The 403 refusal only shows when the packets arrive. |
| Calls on Wi-Fi drop with QoS set to same as cellular | The ePDG refuses the dedicated bearer | Set **Wi-Fi Calling → Call QoS** back to off and deploy. |
| Calls drop when the phone moves between LTE and Wi-Fi | The ePDG or the core doesn't hand the session over (osmo-epdg never does) | Expected with that ePDG; the phone re-registers on the new access. |
| A phone that left Wi-Fi is no longer listed, and shows again only after it registers | Open5GS ends the old session on a move: the PCRF's `ASR` de-registers the phone | Expected with Open5GS; see [What Open5GS sends](#what-open5gs-sends). |
| After a move with Open5GS, call QoS fails with `IP-CAN_SESSION_NOT_AVAILABLE` (5065) | Open5GS's PCRF loses the phone's address when the old session ends after the new one started | A fault in Open5GS (see the packet core requirements); the phone's next session clears it. |
| Access known from says **phone (SIP)** for every phone | The packet core sends no access reports (Open5GS never does) | Expected; the access is what each phone's last request said. |

## See also

- [Packet core integration](/docs/ims/packet-core-integration)
- [QoS and policy](/docs/ims/qos-and-policy)
- [Registration and security](/docs/ims/registration-and-security)
- [DNS and naming](/docs/ims/dns-and-naming)
- [Emergency calls](/docs/pstn/emergency)
- [Routing](/docs/network/routing)
- [Call trace](/docs/operations/call-trace)
