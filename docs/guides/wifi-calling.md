# Wi-Fi calling guide: VoWiFi through an external ePDG

This guide adds Wi-Fi calling (VoWiFi) to a working VoLTE setup. Phones on any Wi-Fi network reach
your packet core through an **ePDG** and then register with EasyIMS exactly as they do on LTE.

The ePDG and its 3GPP AAA server belong to the packet core. EasyIMS never installs, configures or
runs them. Its part is the IMS side: it recognises phones on Wi-Fi, applies the Wi-Fi call QoS setting,
refuses phones that arrive on the wrong APN, and shows the access of each phone. Everything is on the
**Wi-Fi Calling** page of the GUI.

> [!CAUTION]
> **Emergency calls can't complete over Wi-Fi with EasyIMS**, as on any other access: EasyIMS does
> not support emergency calling. See the [PSTN guide](pstn-integration.md#emergency-numbers).

**Status (December 2026):** verified in the lab with simulated phones through both reference ePDGs
(vectorcore-ePDG with vectorcore-aaa, and osmo-epdg with strongswan-epdg) and Open5GS 2.8.0:
attach, registration over Wi-Fi and two-way calls with a cellular phone. Not yet verified with real
handsets.

Before you start, VoLTE must work: follow the [Open5GS integration guide](open5gs-integration.md)
first. Wi-Fi calling reuses all of it.

## Contents

- [How Wi-Fi calling works](#how-wi-fi-calling-works)
- [No Wi-Fi APN and no Wi-Fi pool](#no-wi-fi-apn-and-no-wi-fi-pool)
- [The worked example](#the-worked-example)
- [Step 1: Open5GS](#step-1-open5gs)
- [Step 2: the ePDG and its AAA](#step-2-the-epdg-and-its-aaa)
- [Step 3: the ePDG name on the Wi-Fi network's DNS](#step-3-the-epdg-name-on-the-wi-fi-networks-dns)
- [Step 4: EasyIMS](#step-4-easyims)
- [Step 5: handsets](#step-5-handsets)
- [Verify it](#verify-it)
- [How EasyIMS treats phones on Wi-Fi](#how-easyims-treats-phones-on-wi-fi)
- [Troubleshooting](#troubleshooting)

## How Wi-Fi calling works

```mermaid
flowchart LR
  UE["Phone on Wi-Fi"]
  WDNS["Wi-Fi network's<br/>DNS resolver"]
  subgraph CORE["Packet core"]
    EPDG["ePDG"]
    AAA["3GPP AAA"]
    HSS["Open5GS HSS"]
    SMF["SMF / PGW-C"]
    UPF["UPF / PGW-U"]
    PCRF["PCRF"]
  end
  subgraph EIMS["EasyIMS"]
    PCSCF["P-CSCF"]
  end
  UE -.->|"1. resolve the ePDG name"| WDNS
  UE ---|"2. SWu: IKEv2/IPsec, EAP-AKA<br/>UDP 500 and 4500"| EPDG
  EPDG ---|"SWm"| AAA
  AAA ---|"SWx: vectors"| HSS
  EPDG ---|"3. S2b: session for the ims APN"| SMF
  SMF ---|"S6b"| AAA
  SMF ---|"Gx"| PCRF
  EPDG ---|"S2b-U"| UPF
  UPF ---|"4. Gm: SIP, IPsec, RTP<br/>from the ims pool"| PCSCF
  PCSCF ---|"Rx"| PCRF
```

1. **The phone finds the ePDG.** It looks up `epdg.epc.mnc<MNC>.mcc<MCC>.pub.3gppnetwork.org`
   (three-digit MNC) through the **Wi-Fi network's** DNS resolver, or uses an ePDG address configured
   in the phone.
2. **It builds a tunnel with its SIM.** IKEv2/IPsec over the internet (UDP 500, then 4500),
   authenticated with **EAP-AKA** using the same SIM keys as on LTE. The ePDG asks the 3GPP AAA
   (SWm), which gets the vectors from the core's HSS (SWx).
3. **The tunnel names the IMS APN.** The phone names `ims` in IKEv2. The ePDG opens an S2b session
   for that APN at the PGW/SMF, so the phone gets an address **from the same IMS pool as on LTE**. The
   PGW returns the P-CSCF address in APCO, and the ePDG hands it to the phone in the tunnel's
   configuration reply.
4. **The phone registers with EasyIMS inside the tunnel.** From here it is ordinary IMS: REGISTER,
   IMS-AKA, IPsec, calls and SMS. The only differences EasyIMS sees are headers:
   `P-Access-Network-Info` says Wi-Fi (`IEEE-802.11` or a variant, with `i-wlan-node-id`, the access
   point's MAC), and `Cellular-Network-Info` may carry the last cell the phone saw.

| Function | Runs in | EasyIMS's part |
|---|---|---|
| ePDG: the phone's tunnel (SWu), sessions to the PGW (S2b) | Packet core | None. The requirements say what it needs. |
| 3GPP AAA: EAP-AKA for the ePDG (SWm), vectors from the HSS (SWx), authorisation for the PGW (S6b) | Packet core | None |
| HSS with SWx, holding the SIM keys | Packet core | None. EasyIMS's own HSS has no SWx: Wi-Fi authentication always comes from the core's HSS. |
| PGW/SMF with S2b and S6b, the `ims` APN and its pool | Packet core | The same requirements as for LTE |
| P-CSCF, I-CSCF, S-CSCF, media, IMS HSS | EasyIMS | Recognises Wi-Fi, applies the Wi-Fi QoS setting, refuses a wrong APN, shows the access |

## No Wi-Fi APN and no Wi-Fi pool

Wi-Fi calling is not a separate service. The tunnel carries the phone's **`ims` APN**, so the phone
gets its address from the IMS pool you already route to EasyIMS (**Network → Routes → UE pool
routing**), and passes the same firewall rules. There is no second APN, no second pool and nothing to
add in EasyIMS's routing.

A REGISTER that says Wi-Fi but comes from **outside every declared UE pool** means the ePDG put the
phone on another APN. EasyIMS refuses it with a `403` instead of accepting it silently (see
[Wrong APN](#wrong-apn-refused-wi-fi-registrations)).

## The worked example

This continues the worked example of the [Open5GS integration guide](open5gs-integration.md#the-worked-example):

| What | Value |
|---|---|
| PLMN | 001/01 |
| EPC realm | `epc.mnc001.mcc001.3gppnetwork.org` |
| Open5GS (HSS, SMF, PCRF, UPF) | `198.51.100.20`, Open5GS 2.8.x |
| EasyIMS P-CSCF | `198.51.100.30` |
| UE IMS pool | `203.0.113.0/24` |
| ePDG (IKE towards phones, S2b towards the SMF) | `198.51.100.50` |
| 3GPP AAA | `198.51.100.51`, Diameter identity `aaa.epc.mnc001.mcc001.3gppnetwork.org` |
| ePDG name | `epdg.epc.mnc001.mcc001.pub.3gppnetwork.org` |

In production the ePDG's IKE side faces the internet, since phones come from any Wi-Fi network.

## Step 1: Open5GS

**Version.** Use Open5GS **2.7.7 or later**. S2b, S6b and SWx exist since 2.3.1, the P-CSCF in APCO
since 2.7.1, Wi-Fi to LTE handover fixes came in 2.7.5, and from 2.7.7 the PCRF accepts the P-CSCF's
registration-time Rx for a Wi-Fi session. Open5GS has no ePDG and no AAA of its own.

**SWx and S6b.** Let the AAA reach the HSS, and the SMF reach the AAA, with a `ConnectPeer` line in
each freeDiameter file:

`/etc/freeDiameter/hss.conf`

```text
ConnectPeer = "aaa.epc.mnc001.mcc001.3gppnetwork.org" { ConnectTo = "198.51.100.51"; Port = 3868; No_TLS; };
```

`/etc/freeDiameter/smf.conf`

```text
ConnectPeer = "aaa.epc.mnc001.mcc001.3gppnetwork.org" { ConnectTo = "198.51.100.51"; Port = 3868; No_TLS; };
```

With vectorcore-aaa, the HSS and the SMF connect to the AAA. osmo-epdg's built-in AAA connects to
the HSS itself, so with it the HSS must listen (`ListenOn`) on an address the AAA reaches. Restart
the HSS and the SMF:

```sh
sudo systemctl restart open5gs-hssd open5gs-smfd
```

> [!IMPORTANT]
> Turn off freeDiameter's `dbg_msg_dumps` extension in `hss.conf` and `smf.conf` if you haven't yet
> ([Open5GS guide, step 7](open5gs-integration.md#step-7-turn-off-freediameters-message-dump-extension)).
> An AAA restart can otherwise leave the HSS running but answering no Diameter at all.

**S2b.** The ePDG must reach the SMF's GTP-C address (S2b-C) and the UPF's GTP-U address (S2b-U).
A stock Open5GS uses loopback addresses for both. The reference lab gives them routable addresses:

```yaml
# /etc/open5gs/smf.yaml
smf:
  gtpc:
    server:
      - address: 198.51.100.20

# /etc/open5gs/upf.yaml
upf:
  gtpu:
    server:
      - address: 198.51.100.20
```

When you move the SMF's GTP-C address, point the MME at it too (`mme.gtpc.client.smf` in
`mme.yaml`), since the MME tells the SGW-C where the PGW-C is. Then restart the functions you
changed (`open5gs-smfd`, `open5gs-upfd`, `open5gs-mmed`).

Open5GS 2.8.0 needs nothing else: S2b is always on at the SMF's GTP-C address, the UPF is the PGW-U
for S2b-U, and the SMF tells the PCRF over Gx that the session is Wi-Fi (`RAT-Type` WLAN).

**Authentication.** The Open5GS HSS answers SWx for **EAP-AKA only** (not EAP-AKA'). Configure the
AAA and the ePDG for EAP-AKA.

**The `ims` APN.** The `ims` session you set up for VoLTE serves Wi-Fi as well: the same QCI 5
default bearer and PCC rules, and no NAT between the pool and EasyIMS. Keep it **IPv4-only**: over
Wi-Fi a phone prefers IPv6 when the APN offers it, and EasyIMS's P-CSCF is IPv4-only.

## Step 2: the ePDG and its AAA

On the **Wi-Fi Calling** page, **Core and ePDG**, the **ePDG** you choose decides which requirements
EasyIMS writes for you. Neither reference ePDG is part of EasyIMS: you build and run it in your packet
core.

| Option | What it is | Call QoS on Wi-Fi |
|---|---|---|
| **vectorcore-ePDG + vectorcore-aaa** (default) | VectorCore Mobile's ePDG (Go) with its AAA for SWm, S6b and SWx | **Same as cellular** works: it accepts the voice bearer of each call |
| **osmo-epdg + strongswan-epdg** | Osmocom's ePDG (Erlang, AAA built in) with a strongSwan fork for IKEv2 | Keep **Off**: no separate voice bearer |
| **Another ePDG (standards)** | Any other ePDG, commercial or open | Depends on the ePDG |

### vectorcore-ePDG and vectorcore-aaa

The IMS-facing settings of `epdg.yaml`:

```yaml
apn:
  default: ims            # used only when the phone names no APN in IDr
pco:
  enabled: true
  request_pcscf_v4: true  # ask the PGW for the P-CSCF ...
  request_pcscf_v6: false
  include_apco: true      # ... in APCO, handed to the phone in CFG_REPLY
  request_dns_v4: true
gtp:
  pgw_gtpc: 198.51.100.20
pgw_discovery:
  dns_enabled: false      # true: S-NAPTR discovery of the PGW for the APN instead
swm:
  peer_addr: 198.51.100.51
  proto: tcp
  destination_realm: epc.mnc001.mcc001.3gppnetwork.org
  # leave destination_host unset: vectorcore-aaa answers an STR that names it with 5001
```

And of `vectorcore-aaa`'s `aaa.config`: its identity `aaa.epc.mnc001.mcc001.3gppnetwork.org` in realm
`epc.mnc001.mcc001.3gppnetwork.org`, the applications SWm, S6b and SWx, and three peers: the ePDG
(SWm), the SMF (S6b) and the HSS (SWx). It listens; the HSS and the SMF connect to it with the
`ConnectPeer` lines of step 1.

Things to know:

- It takes the APN from the phone's IKEv2 request (`IDr`), so phones land on `ims` without any
  setting, and it asks the PGW for the P-CSCF, so phones get EasyIMS's address from the SMF's
  `p-cscf` list. Nothing to set in EasyIMS.
- Its IKEv2 certificate must have the key usage `digitalSignature` (TS 33.402 §8.2.4.3), or it won't
  start. Phones authenticate the ePDG with it, so it should chain to a CA the phones trust, or the
  phones must be set to accept it.
- It needs root, Linux kernel 5.15 or later and an XDP-capable network interface for its GTP-U data
  path.
- It carries dedicated bearers: in the EasyIMS lab it accepted each call's voice bearer (an S2b Create
  Bearer Request) and released it at hang-up.
- It is young: first commit June 2026, one maintainer.

### osmo-epdg and strongswan-epdg

Use the community branches the EasyIMS lab ran, or a release with the same fixes:
`herlesupreeth/osmo-epdg` branch `fix_vowifi_qos_provisioning` (commit 73959fc) and
`herlesupreeth/strongswan-epdg` branch `fix_dns_parse` (commit 46c8c53).

- osmo-epdg takes the APN from the phone's `IDr`; its S2b peer is the SMF's GTP-C address. Its
  embedded AAA (identity `aaa-osmo.<EPC realm>`) connects to the HSS for SWx and listens on 3868 for
  the SMF's S6b: add it to the HSS's peers and a `ConnectPeer` to it in `smf.conf`. The host needs the
  `gtp` kernel module.
- Let both Diameter links come up before phones attach: without S6b the attach fails ("No S6b
  Diameter Peer").
- **It keeps the first APN each IMSI attached with** until it restarts. A phone that once attached
  for `internet` keeps landing in the internet pool, and EasyIMS refuses its Wi-Fi registrations as a
  wrong APN. Restart osmo-epdg to clear it.
- strongswan-epdg's `master` branch hands phones a fixed P-CSCF and DNS (`10.74.0.31`); the
  `fix_dns_parse` branch hands out the ones the PGW returned.
- osmo-epdg's `master` branch breaks calls when the PCRF asks for a voice bearer.
  `fix_vowifi_qos_provisioning` fixes that, but voice still shares the phone's single GTP tunnel:
  keep **Call QoS** off with it.
- These branches start with debug tracing that writes the SWx authentication vectors to the log:
  remove it before production.
- Limits: no Wi-Fi/LTE handover (each move is a new attach, and a call in progress drops), no separate
  voice bearer, no emergency support, no SQN resynchronisation.
- Samsung phones that ask only for the legacy P-CSCF attributes need strongSwan's `attr` plugin.

### Another ePDG

Any ePDG works with EasyIMS if it:

- puts the APN from the phone's `IDr` (normally `ims`) in its S2b Create Session Request;
- asks the PGW for the P-CSCF in APCO and returns it to the phone as `P_CSCF_IP4_ADDRESS`
  (RFC 7651);
- reaches the PGW-C (by configuration or S-NAPTR discovery) and the AAA over SWm (EAP-AKA);
- supports NAT traversal (UDP 4500) and the IKE proposals phones offer (AES-CBC or AES-GCM,
  SHA-1/SHA-2, MODP-1024/2048).

## Step 3: the ePDG name on the Wi-Fi network's DNS

Unless a phone has a static ePDG address, it builds the ePDG name from its home PLMN and asks the
**Wi-Fi network's** resolver. The record goes there (your Wi-Fi router, dnsmasq, Unbound), not in
EasyIMS, whose DNS serves only the IMS zones. For the example:

```text
epdg.epc.mnc001.mcc001.pub.3gppnetwork.org.  300  IN  A  198.51.100.50
```

dnsmasq on the Wi-Fi router:

```text
address=/epdg.epc.mnc001.mcc001.pub.3gppnetwork.org/198.51.100.50
```

Unbound:

```text
local-data: "epdg.epc.mnc001.mcc001.pub.3gppnetwork.org. 300 IN A 198.51.100.50"
```

- **For the test PLMN 001/01, public DNS answers `127.0.0.1`** (a sinkhole) for the ePDG name. The
  Wi-Fi network's resolver must override the name, or the phones need a static ePDG address.
- **Android ignores the SIM's ePDG files**: the DNS record (or a carrier setting) is what counts.
- Leave the emergency form, `sos.epdg.epc…`, unanswered: EasyIMS doesn't support emergency calls.

## Step 4: EasyIMS

Open **Wi-Fi Calling**. Its sections: **Overview**, **Core and ePDG**, **Call QoS**, **ePDG check**,
**Setup checklist**, **Review**, **Deploy**.

| Section | Setting | Default | What it does |
|---|---|---|---|
| Core and ePDG | **Wi-Fi calling (VoWiFi)** | Off | Adds the Wi-Fi calling (ePDG) requirements to the Packet core sheet and the setup checklist, and the Wi-Fi checks to **Run checks**. Saved at once; changes nothing on the host. |
| Core and ePDG | **ePDG** | vectorcore-ePDG + vectorcore-aaa | The ePDG the requirements are written for. |
| Call QoS | **QoS for phones on Wi-Fi** | Off | **Off**: no per-call Rx or N5 for phones on Wi-Fi; their calls use the default bearer of the ePDG's session. **Same as cellular**: Rx, then N5, as on LTE. Deploying a change restarts only the P-CSCF. |
| ePDG check | **Run the ePDG check** | Off | The read-only [ePDG check](#the-epdg-check). Restarts nothing. |
| ePDG check | **ePDG address** | Empty | The ePDG to check, as an address or a name. Empty checks the name phones build from your PLMN. |
| ePDG check | **DNS server** | Empty | The resolver to look the ePDG name up with, ideally the Wi-Fi network's. Empty uses this host's resolver. |

1. Turn on **Wi-Fi calling (VoWiFi)** and choose the **ePDG**.
2. Leave **QoS for phones on Wi-Fi** **Off** unless your ePDG carries dedicated bearers
   (vectorcore-ePDG does). With **Same as cellular**, the PCRF installs the voice rule and the SMF
   sends a Create Bearer Request over S2b, which the ePDG must accept.
3. Optionally turn on the ePDG check, with the Wi-Fi network's resolver as **DNS server**.
4. **Save**, then **Review** and **Deploy**. The P-CSCF's Wi-Fi pool check takes the UE pools from
   **Network → Routes → UE pool routing** at deploy time: after you add or remove a pool, deploy the
   IMS again.
5. Work through the **Setup checklist**: the core, the ePDG, the DNS and the handsets, each filled in
   with your values and with the live check results. Two items only you can confirm (the Wi-Fi
   networks' DNS resolves the ePDG name; handsets have Wi-Fi calling enabled on your PLMN): **Confirm**
   them there.

The **Packet core** page shows the same requirements in its **Wi-Fi calling (ePDG)** section, ready to
hand to whoever runs the core.

## Step 5: handsets

Whether a phone offers Wi-Fi calling at all is decided by its maker's settings for your PLMN:

| Phone | Wi-Fi calling on a private network |
|---|---|
| iPhone | Offered on the 001/01 test PLMN. Not on 999-xx or 315-010 (US CBRS): Apple treats those as data-only networks, with no IMS voice at all. |
| Pixel and other AOSP phones | Off for unknown carriers. Enable it with CoIMS through an ARA-M rule on the SIM, which can also set a static ePDG address. |
| Samsung | Only on PLMNs Samsung recognises as real operators. |

## Verify it

1. **Wi-Fi Calling → ePDG check** (if on): the ePDG answers, with the proposal it chose and **NAT-T:
   supported**. The check runs from the EasyIMS host: it doesn't prove that phones on a given Wi-Fi
   network can resolve and reach the ePDG, which is why the DNS server is a setting.
2. **Packet core → Run checks.** With Wi-Fi calling on, it adds: **The ims APN is IPv4-only (Wi-Fi
   calling)**, **Phones on Wi-Fi register from the IMS pool**, and **The ePDG answers phones**.
3. Put a phone on Wi-Fi with Wi-Fi calling on (airplane mode with Wi-Fi back on forces it). In **SIP
   trace**, the REGISTER's `P-Access-Network-Info` says `IEEE-802.11…`; the explain panel decodes it.
4. **Wi-Fi Calling → Overview** lists the phone under **Phones on Wi-Fi now** with its access point.
   The subscriber's page shows a **Wi-Fi** badge, the access point's MAC and the last cell it saw.
   The Overview's Registered card counts LTE, 5G NR and Wi-Fi.
5. Call a phone on LTE and back. With **Same as cellular**, the Rx AAR appears in a trace with
   **Packet capture**, and the ePDG reports the dedicated bearer.

## How EasyIMS treats phones on Wi-Fi

- **Recognising Wi-Fi.** The P-CSCF reads the first value of `P-Access-Network-Info`:
  `IEEE-802.11` (any variant), `3GPP-WLAN` or `untrusted-non-3GPP-VIRTUAL-EPC` means Wi-Fi,
  `3GPP-NR…` means NR, anything else LTE. The access is kept per phone address, across restarts.
- **Call QoS.** By default no per-call Rx or N5 for phones on Wi-Fi (see Step 4).
- **Registration-time Rx** is sent for Wi-Fi phones too. Open5GS's PCRF accepts it for a Wi-Fi
  session from 2.7.7; otherwise it is refused, the P-CSCF logs a warning, and the phone registers
  anyway.
- **What the core reports.** Open5GS reports **no access changes** to the IMS, on Rx or N5. So a
  phone's access comes from its own SIP headers. When a phone leaves Wi-Fi, the ePDG deletes the
  session, the PCRF aborts the Rx session (`ASR`) and the P-CSCF de-registers the phone within the
  same second. A move between LTE and Wi-Fi with Open5GS is two separate sessions: the phone registers
  again on the new access, and a call with Rx QoS ends.
- **Rx answers say EUTRAN.** Open5GS 2.8.0's PCRF always puts `RAT-Type` EUTRAN and `IP-CAN-Type`
  3GPP-EPS in its Rx answers, even for a Wi-Fi session. That doesn't mean the phone is on LTE: the Gx
  request from the SMF has the real values (`RAT-Type` WLAN, `IP-CAN-Type` Non-3GPP-EPS,
  `AN-Trusted` UNTRUSTED).

### Wrong APN: refused Wi-Fi registrations

When a REGISTER says Wi-Fi but comes from an address outside every declared UE pool, the P-CSCF
answers:

```text
SIP/2.0 403 Forbidden - Wi-Fi access outside the IMS UE pools
Warning: 399 pcscf.<IMS domain> "Wi-Fi access from outside the IMS UE pools: the ePDG is not using the IMS APN"
```

It saves no contact and keeps the refusal for a day; Health, the Wi-Fi Calling page, the subscriber
page and the Packet core checks explain it. Fix the ePDG so it asks the PGW for the APN the phone
names. If that can't be done, declare the pool it really uses under **UE pool routing**, give that
APN the `ims` PCC rules, and deploy the IMS again. With no pool declared there is no check.

### The ePDG check

An optional, read-only check run from the EasyIMS host. It resolves the ePDG name (or address)
through the chosen DNS server, sends **one IKEv2 `IKE_SA_INIT`** on UDP 500 with the proposals phones
commonly offer, and classifies the answer: answered (with the chosen proposal and NAT-T support),
`NO_PROPOSAL_CHOSEN`, `INVALID_KE_PAYLOAD`, another error, no answer, or unreachable. It never
authenticates or builds a tunnel. It runs with the deployed settings: after changing them, deploy.

## Troubleshooting

| Symptom | Likely cause | Fix |
|---|---|---|
| The phone never offers Wi-Fi calling | The handset's settings for your PLMN | [Step 5](#step-5-handsets) |
| Wi-Fi calling is on but the phone never connects | The ePDG name doesn't resolve on that Wi-Fi network (for 001/01 public DNS answers `127.0.0.1`), or UDP 500/4500 is blocked | Override the name on the Wi-Fi network's resolver or give phones a static ePDG address; run the ePDG check with that resolver |
| ePDG check: no answer | Nothing answers on UDP 500: a firewall, a wrong address, or the ePDG isn't running | Check the resolved address and the firewalls on the way |
| ePDG check: `NO_PROPOSAL_CHOSEN` | The ePDG accepts none of the proposals phones offer | Widen its IKE proposals (AES-CBC or AES-GCM, SHA-1/SHA-2, MODP-1024/2048) |
| ePDG check: `INVALID_KE_PAYLOAD` | The ePDG wants a Diffie-Hellman group phones don't commonly offer | Allow MODP-1024/2048 and ECP-256 |
| The tunnel fails at authentication | The AAA can't reach the HSS (SWx), or the ePDG/AAA uses EAP-AKA' | Step 1: `ConnectPeer` in `hss.conf`; use EAP-AKA |
| osmo-epdg: attach fails with "No S6b Diameter Peer" | The SMF's S6b link to the AAA isn't up | Add the `ConnectPeer` in `smf.conf`; wait for both links |
| `403 Forbidden - Wi-Fi access outside the IMS UE pools` | Wrong APN: the ePDG's session is on another APN (osmo-epdg keeps the first APN an IMSI used) | Make the ePDG use the phone's APN (osmo-epdg: restart it), or declare that pool and deploy |
| A phone on Wi-Fi never reaches the P-CSCF (nothing in the trace) | Its address is in a pool with no route to EasyIMS, often the wrong APN's | Check the phone's address; fix the APN |
| Log: "the registration Rx of Wi-Fi UE … was refused" | Open5GS older than 2.7.7, or a wrong APN | Upgrade Open5GS; check the APN. The phone registers anyway. |
| Phones on osmo-epdg get the wrong P-CSCF | strongswan-epdg `master` hands out a fixed address | Use `fix_dns_parse` |
| vectorcore-ePDG doesn't start | Its certificate lacks `digitalSignature` key usage | Reissue the certificate |
| `vectorcore-aaa` answers a session termination with 5001 | The ePDG's SWm `destination_host` is set | Leave it unset |
| Calls on Wi-Fi drop with **Same as cellular** | The ePDG refuses the dedicated bearer | Set **QoS for phones on Wi-Fi** to **Off** and deploy |
| Calls drop when the phone moves between LTE and Wi-Fi | The ePDG or the core doesn't hand the session over | Expected with Open5GS and osmo-epdg; the phone registers again |
| The HSS stops answering after the AAA restarts | freeDiameter's `dbg_msg_dumps` deadlock | Restart the HSS; turn the extension off |

## See also

- In-app guide: [Wi-Fi calling](../../web/src/docs/ims/wifi-calling.md) (every detail, including how
  EasyIMS tracks each phone's access)
- [Open5GS integration](open5gs-integration.md), [QoS and policy](../../web/src/docs/ims/qos-and-policy.md)
- Decision record: [ADR-0028 VoWiFi](../decisions/0028-vowifi.md)
- The lab that verified it: [test/lab/vowifi/README.md](../../test/lab/vowifi/README.md)
