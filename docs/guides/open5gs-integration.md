# Open5GS integration guide: VoLTE and VoNR

This guide connects EasyIMS to an Open5GS packet core so that phones register with IMS and make
voice calls over 4G (VoLTE) and 5G standalone (VoNR), with dedicated voice bearers. It follows one
worked example from start to finish: what to change on Open5GS, what to set in EasyIMS, how to route
the UE pool, how to verify each step, and what usually goes wrong.

It assumes EasyIMS is installed ([installation guide](installation.md)) and that Open5GS already
attaches your phones with working internet data.

## Contents

- [Status](#status)
- [The boundary: EasyIMS never changes the core](#the-boundary-easyims-never-changes-the-core)
- [Architecture and interfaces](#architecture-and-interfaces)
- [The worked example](#the-worked-example)
- [Part 1: VoLTE (4G)](#part-1-volte-4g)
- [Part 2: VoNR (5G)](#part-2-vonr-5g)
- [Routing the UE pool](#routing-the-ue-pool)
- [DNS](#dns)
- [Ut over an `xcap` APN](#ut-over-an-xcap-apn)
- [Subscribers: import from Open5GS](#subscribers-import-from-open5gs)
- [Verify it end to end](#verify-it-end-to-end)
- [Common mistakes and troubleshooting](#common-mistakes-and-troubleshooting)
- [Reference: what EasyIMS needs from Open5GS](#reference-what-easyims-needs-from-open5gs)

## Status

As of December 2026, with Open5GS 2.8.0 on Ubuntu 26.04:

| What | Status |
|---|---|
| VoLTE calls 4G ↔ 4G, each leg with a QCI 1 dedicated bearer (Rx → PCRF) | Verified on real phones and radios |
| Calls 4G ↔ 5G: QCI 1 bearer on the LTE leg, 5QI 1 QoS flow on the NR leg (N5 → PCF) | Verified on real phones and radios |
| IMS registration with IMS-AKA and IPsec, on 4G and 5G; AKAv2-MD5 phones | Verified on real phones |
| SMS over IMS | Verified on real phones |
| MMTel star codes with spoken confirmations | Verified on real phones |
| 5G ↔ 5G calls (VoNR on both ends) | **Not yet verified**: it needs two VoNR-capable phones |
| Wi-Fi calling, PSTN breakout, conferences, online charging | Verified in the lab with simulated phones |

These results come from the project's own lab (Open5GS 2.8.0, a real eNodeB and gNodeB); every
core-side setting it needed is in the steps below.

## The boundary: EasyIMS never changes the core

EasyIMS provides only the IMS. It never installs, configures or writes to Open5GS. It touches the
core only in read-only or probing ways:

- one Diameter capabilities exchange with the PCRF, to check Rx;
- one NRF discovery request through the SCP, to check N5;
- reading the Open5GS MongoDB, only when you import subscribers;
- with Wi-Fi calling, an optional ePDG check (one IKEv2 `IKE_SA_INIT`, no tunnel).

Everything the core needs is listed on EasyIMS's **Packet core** page, under **Core requirements**:
numbered items with Open5GS snippets filled in with your installation's addresses and names. You
apply them on the core, then **Run checks**. **Copy as Markdown** and the download button hand the
whole list to whoever runs the core.

This guide explains those items. When this guide and the Packet core page disagree on a value, the
page wins: it is rendered from your actual settings and your Open5GS release (2.7.x or 2.8.x).

## Architecture and interfaces

```mermaid
flowchart LR
  UE["Phone<br/>internet + ims sessions"]
  subgraph RAN["Radio"]
    ENB["eNodeB"]
    GNB["gNodeB"]
  end
  subgraph O5["Open5GS host"]
    MME["MME"]
    SGW["SGW-C / SGW-U"]
    AMF["AMF"]
    SMF["SMF / PGW-C<br/>p-cscf list"]
    UPF["UPF / PGW-U<br/>ims pool on ogstun2"]
    PCRF["PCRF"]
    SCP["SCP"]
    PCF["PCF"]
    DB[("MongoDB<br/>subscribers")]
  end
  subgraph EIMS["EasyIMS host"]
    PCSCF["P-CSCF<br/>SIP, IPsec, Rx, N5"]
    RTP["rtpengine"]
    CSCF["I-CSCF, S-CSCF,<br/>HSS (pyHSS), DNS"]
  end
  UE --- ENB
  UE --- GNB
  ENB --- MME
  ENB --- SGW
  SGW --- UPF
  GNB --- AMF
  GNB --- UPF
  UPF ---|"Gm: SIP and IPsec, routed, no NAT"| PCSCF
  UPF ---|"RTP"| RTP
  PCSCF ---|"Rx: Diameter"| PCRF
  PCSCF -->|"N5: HTTP/2"| SCP
  SCP --> PCF
  PCF -.->|"N5 notifications"| PCSCF
  PCRF ---|"Gx"| SMF
  PCF ---|"N7"| SMF
  PCSCF --- CSCF
  DB -.->|"read-only import"| CSCF
```

| Interface | Between | Protocol and ports | What it carries |
|---|---|---|---|
| **Gm** | Phone ↔ P-CSCF, through the UPF | SIP on UDP/TCP 5060, then IPsec-protected ports 5100–5109 and 6100–6109 and ESP | Registration (IMS-AKA) and call signalling. Travels inside the phone's `ims` session. |
| Media | Phone ↔ rtpengine, through the UPF | RTP on UDP 20000–30000 | Voice and video. Every call is anchored at rtpengine. |
| **Rx** (4G) | P-CSCF ↔ PCRF | Diameter. P-CSCF identity `pcscf.<IMS domain>` on port 3871 (TCP, SCTP); PCRF on 3868 | AAR/AAA per call to get a QCI 1 bearer; at registration, a subscription to the signalling path; STR at call end; ASR/RAR from the PCRF. |
| **N5** (5G) | P-CSCF → SCP → PCF | HTTP/2 without TLS (h2c) to `scp.<5GC domain>`, port 7777 | `Npcf_PolicyAuthorization` app sessions to get a 5QI 1 flow per call, plus one signalling session per registered phone (only phones on NR when Rx is on too). |
| N5 notifications | PCF → P-CSCF | HTTP/2 without TLS to the P-CSCF's port 7777 | Session terminated, failed resource allocation. Sent directly, not through the SCP. |
| DNS | Optional | EasyIMS's BIND on port 53 | EasyIMS resolves the names it uses. The core may resolve the IMS zone through it. Phones don't need it. |
| Subscriber import | EasyIMS → MongoDB | MongoDB, read-only | Copies IMSI, MSISDN and SIM keys into EasyIMS's HSS. |

The SIM keys live on both sides. Open5GS's HSS/UDM authenticates the attach; EasyIMS's own HSS
(pyHSS) authenticates the IMS registration over Cx inside the EasyIMS host. A phone without an ISIM
runs IMS-AKA with its USIM, so both HSSs need the same K, OPc (or OP) and AMF. Each keeps its own
SQN.

### How a call gets its dedicated bearer

```mermaid
sequenceDiagram
  autonumber
  participant A as Phone A (LTE)
  participant P as P-CSCF
  participant S as S-CSCF / I-CSCF
  participant R as PCRF
  participant G as SMF (PGW-C) and MME
  participant B as Phone B
  A->>P: INVITE (SDP offer)
  P->>S: INVITE
  S->>B: INVITE (through B's P-CSCF)
  B-->>S: 183 or 180 with SDP answer
  S-->>P: 183 or 180 with SDP
  P->>R: Rx AAR (media from the SDP, phone's address)
  R-->>P: AAA 2001
  R->>G: Gx: install the QCI 1 rule
  G->>A: dedicated bearer, QCI 1
  P-->>A: 183 or 180
  B-->>A: 200 OK, call connected
  A->>P: BYE
  P->>R: Rx STR (bearer released)
```

The P-CSCF sends an AAR on both the calling and the called side, when the 180, 183 or 200 with SDP
passes. It never names a QCI: the PCRF picks it from the media type, using the **PCC rules of the
subscriber's `ims` APN**. That is why the core needs a QCI 1 PCC rule. On 5G the same happens over
N5: the P-CSCF creates an app session at the PCF, and the SMF adds a 5QI 1 QoS flow to the phone's
`ims` PDU session.

If the Rx request fails, the call is released ("Sorry no QoS available"), unless N5 is also on, in
which case the P-CSCF tries N5. If an N5 request fails, the call continues without a dedicated flow.
See [QoS and policy](../../web/src/docs/ims/qos-and-policy.md).

## The worked example

All addresses are documentation ranges. Replace them with yours.

| What | Value |
|---|---|
| PLMN | 001/01 (test PLMN) |
| IMS domain | `ims.mnc001.mcc001.3gppnetwork.org` |
| EPC realm | `epc.mnc001.mcc001.3gppnetwork.org` |
| 5GC domain | `5gc.mnc001.mcc001.3gppnetwork.org` |
| Management network | `192.0.2.0/24`: EasyIMS `192.0.2.30` (web GUI `https://192.0.2.30:8443/`), Open5GS `192.0.2.20` |
| Core network | `198.51.100.0/24`: Open5GS `198.51.100.20`, EasyIMS `198.51.100.30`, eNodeB `198.51.100.40`, gNodeB `198.51.100.41` |
| EasyIMS P-CSCF, media, Rx and N5 | `198.51.100.30` |
| P-CSCF Diameter identity | `pcscf.ims.mnc001.mcc001.3gppnetwork.org`, port 3871 |
| Open5GS PCRF | `198.51.100.20:3868`, identity `pcrf.localdomain`, realm `localdomain` (Open5GS's defaults) |
| Open5GS SCP | `198.51.100.20:7777` |
| UE IMS pool (`ims` APN/DNN) | `203.0.113.0/24`, gateway `203.0.113.1` on `ogstun2` |
| Open5GS release | 2.8.x, all network functions on one host |

```mermaid
flowchart LR
  subgraph MGMT["Management 192.0.2.0/24"]
    ADMIN["Admin browser"]
  end
  subgraph CORE["Core network 198.51.100.0/24"]
    O5["Open5GS<br/>198.51.100.20<br/>PCRF :3868, SCP :7777<br/>UE pool 203.0.113.0/24"]
    E["EasyIMS<br/>198.51.100.30<br/>P-CSCF, media, Rx, N5"]
    RADIO["eNodeB .40<br/>gNodeB .41"]
  end
  ADMIN -->|"https :8443 to 192.0.2.30"| E
  RADIO --- O5
  O5 ---|"UE pool routed, no NAT"| E
```

Both hosts share the core network, so the return path from Open5GS to `198.51.100.30` needs no
extra route. EasyIMS needs one static route: `203.0.113.0/24` via `198.51.100.20`.

## Part 1: VoLTE (4G)

Do the steps in order. After each group of changes, rerun **Packet core → Run checks**.

### Step 1. Configure EasyIMS

1. **IMS setup, step 1 (Network identity)**: keep MCC `001`, MNC `01`; the domains are derived.
2. **IMS setup, step 2 (Addresses)**: **P-CSCF address** `198.51.100.30`. Leave IPsec on.
3. **IMS setup, step 3 (Packet core)**, card **Rx to the PCRF (4G)**: switch on, press **Open5GS
   defaults** (identity `pcrf.localdomain`, realm `localdomain`, port `3868`), and set **PCRF
   address** `198.51.100.20`.
4. **Review**, tick **No emergency calling**, **Deploy**.
5. **Packet core** page, card **Core**: **Core type** Open5GS, **Open5GS release** 2.8.x, **VoLTE
   (EPC)** on.

The **This side of the connection** card on the Packet core page now shows the values the core
needs: P-CSCF address, media address, P-CSCF Diameter identity, Rx peer and realm.

| PCRF settings in EasyIMS | Must equal on Open5GS |
|---|---|
| PCRF Diameter identity | `Identity` in `/etc/freeDiameter/pcrf.conf` (the PCRF's Origin-Host) |
| PCRF realm | `Realm` in `pcrf.conf` |
| PCRF address, PCRF Diameter port | An address and port in `pcrf.conf`'s `ListenOn` / `Port` that EasyIMS can reach |

> [!NOTE]
> You can instead rename the PCRF to `pcrf.epc.mnc001.mcc001.3gppnetwork.org` in realm
> `epc.mnc001.mcc001.3gppnetwork.org` (EasyIMS's defaults without the preset). The reference lab
> does that, but it renames every Open5GS Diameter function so their peers still match. Keeping Open5GS's `localdomain` names and
> using the preset changes less.

### Step 2. Give subscribers the `ims` APN

In the Open5GS WebUI, for every voice subscriber, add a second session `ims` to the **first slice**,
after `internet`. The Packet core page renders it like this:

```text
Slice 1: SST 1, default S-NSSAI
  Session 1: internet (unchanged)
  Session 2: ims
    Type IPv4, QCI 5, ARP priority 1, capability Disabled, vulnerability Disabled
    AMBR downlink 3850 Kbps, uplink 1530 Kbps
    PCC rule 1 (voice): QCI 1, ARP priority 2, capability Enabled, vulnerability Enabled,
      MBR = GBR = 128 Kbps downlink and uplink, no flows
    PCC rule 2 (video): QCI 2, ARP priority 4, capability Enabled, vulnerability Enabled,
      MBR = GBR = 128 Kbps downlink and uplink, no flows
```

Why each detail matters:

- **`ims` in the first slice, not its first session.** Open5GS's HSS takes the APN list from slice 1,
  and the first session becomes the default APN.
- **QCI 5** is the default bearer that carries SIP.
- **The QCI 1 PCC rule** is what lets the PCRF grant the voice bearer. Without it the PCRF rejects
  the P-CSCF's request ("No PCC Rule in DB") and the call is released.
- **No flows in the PCC rules.** A rule with flows is installed at attach as an always-on dedicated
  bearer.
- **IPv4.** EasyIMS's P-CSCF is IPv4-only; keep the `ims` APN IPv4-only.
- **Limits.** Open5GS 2.8.0 and earlier abort the HSS, PCRF and PCF when a subscriber has more than 4
  sessions per slice or more than 8 PCC rules.

### Step 3. Hand out the P-CSCF and the `ims` pool (SMF and UPF)

Merge these into the existing `smf:` and `upf:` sections:

`/etc/open5gs/smf.yaml`

```yaml
smf:
  p-cscf:
    - 198.51.100.30
  session:
    - subnet: 203.0.113.0/24
      gateway: 203.0.113.1
      dnn: ims
```

`/etc/open5gs/upf.yaml`

```yaml
upf:
  session:
    - subnet: 203.0.113.0/24
      gateway: 203.0.113.1
      dnn: ims
      dev: ogstun2
```

- The SMF returns the `p-cscf` list in the PCO of the `ims` session: that is how the phone finds the
  P-CSCF. No DNS is involved. The list is global (every DNN gets it) and handed out round-robin when
  it has several addresses.
- Keep your existing internet pool. With per-DNN pools, keep a catch-all pool too: the SMF and UPF
  crash on a session for an unknown DNN.

The UPF needs the `ogstun2` device with the pool's gateway address. The reference lab creates it with
systemd-networkd:

`/etc/systemd/network/10-ogstun2.netdev`

```ini
[NetDev]
Name=ogstun2
Kind=tun
```

`/etc/systemd/network/10-ogstun2.network`

```ini
[Match]
Name=ogstun2

[Network]
Address=203.0.113.1/24
ConfigureWithoutCarrier=yes

[Link]
MTUBytes=1400
RequiredForOnline=false
```

```sh
sudo networkctl reload
sudo systemctl restart open5gs-smfd open5gs-upfd
```

### Step 4. Route the pool to EasyIMS without NAT (UPF host)

The P-CSCF must see each phone's real address: IPsec, the Rx `Framed-IP-Address` and media all break
under NAT. On the Open5GS host, forward the pool and exempt it from masquerading toward the P-CSCF
and media address (the Packet core page renders these for your addresses):

```sh
# On the UPF host: forward the ims pool, and exempt it from NAT towards EasyIMS
sysctl -w net.ipv4.ip_forward=1
iptables -t nat -I POSTROUTING -s 203.0.113.0/24 -d 198.51.100.30 -j ACCEPT
```

Make both persistent the way you manage the host. The reference lab uses `/etc/sysctl.d/` and
`iptables-persistent`. Its `/etc/iptables/rules.v4` exempts the pool with a `RETURN` rule ahead of
the pool's `MASQUERADE`, and, because its `FORWARD` policy is `DROP`, accepts traffic in and out of
the pool's device. With this example's addresses, the relevant lines of that file are:

```text
*nat
-A POSTROUTING -s 203.0.113.0/24 -d 198.51.100.0/24 -j RETURN
-A POSTROUTING -s 203.0.113.0/24 ! -o ogstun2 -j MASQUERADE
COMMIT
*filter
:FORWARD DROP [0:0]
-A FORWARD -i ogstun2 -j ACCEPT
-A FORWARD -o ogstun2 -j ACCEPT
COMMIT
```

The EasyIMS side of the route is in [Routing the UE pool](#routing-the-ue-pool).

### Step 5. Advertise IMS voice (MME)

The MME must tell phones "IMS voice over PS supported", or they never try VoLTE. Open5GS 2.8
advertises it unless `no_ims` is set to true in `mme.yaml`: make sure it isn't. Open5GS 2.7 always
advertises it.

### Step 6. Let the P-CSCF in to the PCRF (freeDiameter)

A stock Open5GS PCRF listens on `127.0.0.9` only, and freeDiameter refuses peers it has no
`ConnectPeer` for (`DIAMETER_UNKNOWN_PEER`, 3010). In `/etc/freeDiameter/pcrf.conf`:

```text
Identity = "pcrf.localdomain";
Realm = "localdomain";

# Keep the package's own ListenOn line (the SMF's Gx connection uses it) and add one
# that EasyIMS can reach:
ListenOn = "127.0.0.9";
ListenOn = "198.51.100.20";

# At the end, with the other peers:
ConnectPeer = "pcscf.ims.mnc001.mcc001.3gppnetwork.org" { ConnectTo = "198.51.100.30"; Port = 3871; No_TLS; };
```

- `Identity` and `Realm` must be what EasyIMS expects (**IMS setup → Packet core**). With the preset
  they are Open5GS's defaults and stay as they are.
- `ConnectTo` is the P-CSCF's core-facing address: the P-CSCF address, unless you moved Rx and N5 to
  another address on **Network → Service bindings**.
- A `policy:` section in `pcrf.yaml` whose `supi_range` matches a subscriber overrides the database,
  and that subscriber's PCC rules are ignored.

### Step 7. Turn off freeDiameter's message-dump extension

> [!IMPORTANT]
> Open5GS's packaged freeDiameter configurations load `dbg_msg_dumps.fdx`. It holds a lock while it
> writes each Diameter message to the log, with no cleanup if the thread is cancelled. freeDiameter
> cancels a connection's threads when a peer drops, so an EasyIMS restart (Rx) or an ePDG AAA restart
> (SWx, S6b) can leave the lock held. **The PCRF or HSS then keeps running but answers no Diameter at
> all until it is restarted.** This hung the PCRF and the HSS in the reference lab.

Comment out this line in `hss.conf`, `mme.conf`, `pcrf.conf` and `smf.conf` under
`/etc/freeDiameter/` (the path in your files is the full library path):

```text
# LoadExtension = "…/dbg_msg_dumps.fdx" : "0x8888";
```

Then restart those functions, together with the PCRF change from step 6:

```sh
sudo systemctl restart open5gs-hssd open5gs-mmed open5gs-pcrfd open5gs-smfd
```

freeDiameter's built-in logging takes over: connections, failures and a one-line summary of each
message are still logged. The symptom of the hang: the process runs, but new Diameter connections
hang and existing peers never reach the open state.

### Step 8. Route, import, check

1. On EasyIMS, add the UE pool route and the firewall's UE pools
   ([Routing the UE pool](#routing-the-ue-pool)).
2. Import the subscribers ([Subscribers](#subscribers-import-from-open5gs)).
3. **Packet core → Run checks.** Confirm the manual items once they are true.
4. [Verify end to end](#verify-it-end-to-end).

## Part 2: VoNR (5G)

VoNR uses the same subscriber `ims` session, the same `p-cscf` list, the same pool and the same route
as VoLTE. What changes is the policy interface: the Open5GS PCF has **N5 only, no Rx**, and EasyIMS
reaches it through the SCP.

### Step 1. Configure EasyIMS

1. **IMS setup, step 3 (Packet core)**, card **N5 to the PCF (5G)**: switch on and set:

   | Field | Value | Default |
   |---|---|---|
   | SCP address | `198.51.100.20` | none, required |
   | SCP port | `7777` | `7777` |
   | P-CSCF HTTP/2 port | `7777` | `7777`: where the PCF's notifications arrive |
   | PCF address | empty | Optional. Set it when the PCF's notifications don't come from the SCP's address. |
   | Audio QoS reference, Video QoS reference | empty | Optional. A name from the PCF's `qos_profiles`; an unknown name makes the PCF answer `403`. Empty maps audio to 5QI 1 and video to 5QI 2. |
   | Signalling session at registration | on | One N5 app session per registered NR phone, so the PCF can tell the P-CSCF when the PDU session ends. |

2. Keep **Rx** on if you also have LTE phones. With both on, phones on NR (from their
   `P-Access-Network-Info`) use N5, and the others try Rx first, then N5.
3. **Review** and **Deploy**.
4. **Packet core** page: turn **VoNR (5GC)** on.

EasyIMS publishes `scp.5gc.mnc001.mcc001.3gppnetwork.org` with the SCP address in its own DNS, and
the P-CSCF sends its N5 requests there. The firewall's **Core peers** set gets the SCP's address
(and the PCF's, when set) automatically.

### Step 2. Make the SCP reachable (Open5GS)

`/etc/open5gs/scp.yaml`

```yaml
scp:
  sbi:
    server:
      - address: 198.51.100.20
        port: 7777
```

The other Open5GS functions reach the SCP through their `sbi.client.scp` URI: point those at the
same address, or at a name that resolves to it. The reference lab gives the SCP an `advertise` name
and uses that name everywhere:

```yaml
# scp.yaml
scp:
  sbi:
    server:
      - address: 198.51.100.20
        port: 7777
        advertise: scp.5gc.mnc001.mcc001.3gppnetwork.org:7777

# every other function, for example pcf.yaml
pcf:
  sbi:
    client:
      scp:
        - uri: http://scp.5gc.mnc001.mcc001.3gppnetwork.org:7777
```

The SCP discovers the PCF through the NRF; the PCF registers its bindings in the BSF. EasyIMS itself
does not register with an NRF.

### Step 3. Slices

The subscriber's `ims` session lives in the subscriber's first slice (Part 1, step 2). That slice must
be served end to end, as it is for internet data:

- the AMF's `plmn_support` lists the slice's S-NSSAI;
- the NSSF has an `nsi` entry for it;
- if your SMF has an `info` section, list the `ims` DNN under that slice;
- the gNodeB supports the slice.

The reference lab uses SST 1 with SD `19cde1` for its voice subscribers, with `ims` listed under that
slice in the SMF's `info` and the slice in the AMF's `plmn_support`.

### Step 4. QoS profiles (optional)

Open5GS 2.8's PCF can map an application's `qosReference` to a 5QI with `pcf.qos_profiles`. EasyIMS
sends no reference unless you set one, so the subscriber's PCC rules from Part 1 apply, which is
what you want. If you do define profiles, use the same name in **Audio QoS reference**:

```yaml
pcf:
  qos_profiles:
    - reference: qosVoNR
      qos_index: "1"
```

### Things to know about Open5GS 5G

- **No N26, so no EPS fallback.** A VoNR phone that can't get a 5QI 1 flow stays on 5QI 5. Open5GS
  can't move the call to LTE.
- **The phone must have VoNR on.** If the gNodeB refuses the 5QI 1 flow, or the phone rejects the PDU
  session modification, the PCF has already answered `201` and the call connects, then the phone hangs
  up about 6 seconds after answering. Many phones (for example Pixels on test PLMNs such as 001/01)
  don't turn VoNR on for unknown networks. Turn VoNR on in the phone, or have the RAN use EPS fallback.
- **Open5GS's PCF sends terminations only** on N5 (when the PDU session ends), no event notifications.

## Routing the UE pool

Phones get their addresses from Open5GS, so EasyIMS needs a route back to every IMS pool, via the
host that owns it. Without it, the first REGISTER may arrive but the reply goes out the default route
and is lost.

### Static route (recommended)

1. **Network → Routes → UE pool routing → Add UE pool**:

   | Field | Value |
   |---|---|
   | UE pool | `203.0.113.0/24` |
   | Packet core host | `198.51.100.20` |
   | Interface | Only shown when no interface is on that host's subnet: pick one, and the route is marked on-link |
   | Route source | **Static** (default) |

2. **Review and apply**, then confirm the change before its deadline.
3. **Network → Firewall → UE pools**: **Use the UE pool routes**, so the phones may reach the P-CSCF,
   IPsec and media ports. Apply and confirm.
4. With Wi-Fi calling, deploy the IMS again: the P-CSCF's Wi-Fi pool check takes the pools at deploy
   time.

The card shows the pool's live next hop. The Packet core check **Route to 203.0.113.0/24** passes
when a specific route covers the pool (only the default route is a warning).

The return path matters too: the Open5GS host (or the router between them) must route the P-CSCF and
media addresses back to EasyIMS. In the worked example they share a subnet, so nothing is needed.

### Dynamic routing (OSPF or BGP)

EasyIMS can run OSPF or BGP (FRR) on **Network → Dynamic routing** to announce its own service
addresses (P-CSCF, media, Rx/N5, trunk) and learn routes. It behaves as a host: IP forwarding stays
off, and it never re-announces anything it learned, **the UE pools included**.

Keep the UE pools out of OSPF. That is the reference lab's design:

- the core and every other node advertise only their service addresses (`/32`s on dummy interfaces)
  into OSPF area 0 over a transit VLAN;
- the UE pools **never enter OSPF**, and every node rejects them on import (other cores in the
  network use the same pool subnets);
- the core announces its pools to EasyIMS alone, over a direct BGP session on the transit with
  BFD. EasyIMS gives that neighbor **its own import policy**, **UE pools only**, and keeps each UE
  pool route as **Learned, static fallback**, so a static route via the core's transit address
  takes over while the session is down.

The core side of that session in FRR, with this host at `192.0.2.2` in AS 64512 and the core in
AS 64513:

```
ip prefix-list UE_POOLS_TO_EASYIMS seq 5 permit 10.45.0.0/24
ip prefix-list UE_POOLS_TO_EASYIMS seq 10 permit 10.46.0.0/24
route-map BGP_EASYIMS_OUT permit 10
 match ip address prefix-list UE_POOLS_TO_EASYIMS
exit
route-map BGP_EASYIMS_OUT deny 100
exit
route-map BGP_EASYIMS_IN deny 100
exit
router bgp 64513
 no bgp default ipv4-unicast
 neighbor 192.0.2.2 remote-as 64512
 neighbor 192.0.2.2 bfd
 neighbor 192.0.2.2 timers 60 180
 address-family ipv4 unicast
  network 10.45.0.0/24
  network 10.46.0.0/24
  neighbor 192.0.2.2 activate
  neighbor 192.0.2.2 route-map BGP_EASYIMS_IN in
  neighbor 192.0.2.2 route-map BGP_EASYIMS_OUT out
 exit-address-family
exit
```

The `network` lines announce the pools from the connected routes of the core's tunnel interface
(`ogstun`). Turn on `bgpd` and `bfdd` in `/etc/frr/daemons` and restart FRR; don't reload it, since
`systemctl reload frr` with new daemons leaves systemd killing all of FRR two minutes later on
Ubuntu 26.04. Plain **static** UE pool routes via the core work too; the session adds
withdrawal when the pools go away and a quick switch to a second core. See
[Dynamic routing](../../web/src/docs/network/dynamic-routing.md).

### High-availability core (active/standby pair)

When the core is an active/standby pair, only the active node announces the UE pools, and the UPF has a floating address that moves with it.

- **Peer with both nodes.** Add one BGP neighbor per node, using each node's loopback address (for example `192.0.2.11` and `192.0.2.12`). The standby's session stays up and carries no pools until it takes over.
- **Fallback through the floating address.** For each pool, use **Learned, static fallback** with the UPF's floating address (for example `198.51.100.10`) as the gateway and turn on **Resolve the gateway through routing**. The address is not on a subnet of the EasyIMS host; FRR resolves it through the routing table (learned over OSPF), so the fallback follows it to whichever node is active.
- **What the review warns.** FRR holds this fallback, so while FRR is stopped or restarting the pool has no fallback route.
- **Linked EasyOpen5GS.** With a linked EasyOpen5GS core, **Packet core**, **Core UE pool routes** proposes both neighbors and the fallbacks. It stages them on the Network page, where you review and apply them.
- **The link follows the active node.** Only the active node serves the link API; the standby answers `503 ha.standby`. Each node has its own certificate authority, and the core's manifest lists both nodes with their API address and CA. EasyIMS reads that list over the connection it already trusts and tries the node that answered last first. When a node says it is the standby, or can't be reached, EasyIMS moves to the other node. A switchover needs no new pairing. **Packet core** shows both nodes on the link card and which one answers. The firewall must let EasyIMS reach the API port on both nodes' management addresses.

## DNS

- **Phones don't need EasyIMS's DNS.** They get the P-CSCF address in the PCO; the SMF hands them
  its own DNS servers.
- **EasyIMS resolves its own names** with its BIND server (the default **DNS server (BIND)** mode):
  the IMS zone, and the names it publishes for the core such as the PCRF identity and
  `scp.<5GC domain>`.
- **The core may resolve the IMS zone** so its settings can use names such as `pcscf.<IMS domain>`.
  The **DNS on the packet core** card of the Packet core page offers three ways: delegate the zone to
  EasyIMS, forward it (snippets for BIND, dnsmasq and Unbound), or copy the records. Delegating and
  forwarding need EasyIMS's DNS to answer on an address the core reaches: add it under **IMS setup →
  Network identity → Name resolution → Also answer on**. The reference lab forwards the IMS zone from
  the core's BIND to EasyIMS.

Don't publish the I-CSCF, S-CSCF or HSS to the core: they listen on loopback inside the EasyIMS host.
See [DNS and naming](../../web/src/docs/ims/dns-and-naming.md).

## Ut over an `xcap` APN

Only if MMTel's Ut is on and the phones send Ut over a separate `xcap` APN (iPhones do). Without it,
opening *Call forwarding* or *Call waiting* spins and fails, an iPhone may drop off the network for
a while, and the MME logs `Invalid APN[xcap]` (the AMF: `DNN "xcap" Not Supported OR Not
Subscribed`). Background: [MMTel: Ut over an xcap APN](../../web/src/docs/ims/mmtel.md#ut-over-an-xcap-apn).

1. **Subscribers:** in each voice subscriber's slice (the one with `ims`), add a session `xcap`:
   IPv4, QCI 9, ARP 8, like `internet`, no PCC rules.
2. **SMF and UPF:** a pool for the new DNN, for example `198.51.100.0/24`. In `smf.yaml`:

   ```yaml
   smf:
     session:
       - subnet: 198.51.100.0/24
         gateway: 198.51.100.1
         dnn: xcap
   ```

   In `upf.yaml`, the same pool with `dev:` set to a tun device that holds the gateway address (an
   extra `Address=198.51.100.1/24` on the existing device is enough). If `smf.yaml` lists DNNs per
   slice under `info`, add `xcap` next to `ims`.
3. **DNS:** the DNS servers the SMF hands out on that APN (the global `dns` list unless the session
   has its own) must resolve `xcap.ims.mnc<MNC>.mcc<MCC>.pub.3gppnetwork.org` to EasyIMS's Ut address.
   A BIND that answers only listed clients needs the new pool in its ACL.
4. **Routing:** route the pool to EasyIMS without NAT, as in [Routing the UE pool](#routing-the-ue-pool)
   (with BGP, announce it on the same session). On EasyIMS, add it as a UE pool route.
5. **Ut identity:** these addresses aren't the ones the phones register from, so EasyIMS's
   *Registered address* check can't match them. Use the per-subscriber Ut password for phones that
   answer Digest; in a lab, *Trusted UE pools* with this pool.
6. **Restart the MME and AMF** once (every phone re-attaches). They keep each attached phone's old
   profile, and a quick re-attach can reuse it, so the new APN stays refused until they restart.

## Subscribers: import from Open5GS

A subscriber needs the same IMSI and SIM keys in Open5GS and in EasyIMS, an MSISDN (IMS identities
are phone numbers), and the `ims` APN in Open5GS. Importing guarantees identical keys and checks the
APN for you.

1. Make Open5GS's MongoDB reachable from EasyIMS. A stock MongoDB listens on `127.0.0.1` only (as in
   the reference lab): bind it to an address EasyIMS can reach as well, and allow only EasyIMS's
   address to it.
2. In EasyIMS: **Subscribers → Import from Open5GS**.

   | Field | Value |
   |---|---|
   | MongoDB URI | As in Open5GS's `hss.yaml` `db_uri`, for example `mongodb://198.51.100.20/open5gs` |
   | Remember this connection | Stores the URI encrypted for the next import |

3. The scan lists each subscriber as **ready**, **already in HSS** (skipped), or with a problem that
   blocks it: the IMSI isn't 15 digits, there is no K/OPc, no MSISDN, or no `ims` APN/DNN.
4. Import. The first MSISDN becomes the main number, the others additional numbers. SQN and ICCID
   are not imported. Existing subscribers are never overwritten. Open5GS is only read.

If MongoDB should stay on loopback, or the core is elsewhere, import **from a dump file** instead
(the same dialog): make a dump on the Open5GS side, copy it over like a secret (it holds every
subscriber's keys), and upload it. EasyIMS reads it in memory only and forgets it after the import.

```sh
# on the Open5GS host (packages)
mongodump --db open5gs --collection subscribers --archive=open5gs-subscribers.archive.gz --gzip
# MongoDB in Docker
docker exec <mongo container> mongodump --db open5gs --collection subscribers --archive --gzip > open5gs-subscribers.archive.gz
# a remote MongoDB with a password (asked for, so it stays out of the shell history)
mongodump --uri "mongodb://USER@MONGO-HOST:27017/open5gs?authSource=admin" --collection subscribers --archive=open5gs-subscribers.archive.gz --gzip
# MongoDB in Kubernetes
kubectl exec -n <namespace> <mongodb pod> -- mongodump --db open5gs --collection subscribers --archive --gzip > open5gs-subscribers.archive.gz
```

A `--out` dump directory works too: upload `dump/open5gs/subscribers.bson`, or a tar or zip of the
directory.

Subscriber operations need the IMS deployed first. To add a subscriber by hand instead: **Subscribers
→ Add subscriber** (IMSI, MSISDN, K, OPc or OP, AMF `8000` by default), and add the same subscriber,
with the same keys and the `ims` APN, to Open5GS. See
[Subscribers and the HSS](../../web/src/docs/ims/subscribers-and-hss.md).

## Verify it end to end

### 1. The checks

**Packet core → Run checks** should end **Ready**. **Ready, QoS degraded** means Rx or N5 is off or
failing: calls connect but without a dedicated bearer.

| Check | Passes when |
|---|---|
| The IMS core is deployed | IMS setup has been deployed |
| UE IMS pools are declared | At least one UE pool is declared under **UE pool routing** |
| Route to `203.0.113.0/24` (one per pool) | A specific route covers the pool. Only the default route is a warning; no route fails. |
| P-CSCF address is reachable from UEs, Media address is reachable from UEs | The address is on an interface of this host that is up, and isn't loopback |
| Rx to the PCRF (`pcrf.localdomain`) | The P-CSCF's Diameter peer is connected, or a capabilities exchange with the PCRF is accepted |
| N5 to the PCF (through the SCP) | The SCP answers an NRF discovery for a PCF with at least one instance |
| The manual items | You confirmed them: the MME/AMF advertise IMS voice over PS; the RAN supports a QCI 1 / 5QI 1 voice bearer; SIM credentials match; UEs have VoLTE/VoNR enabled with the `ims` APN |

**Health → Diameter peers** shows the P-CSCF's Rx connection to the PCRF as open.

### 2. Registration

1. On the phone, turn VoLTE (or VoNR) on and restart its connection, for example with airplane mode.
2. **SIP trace → Start tracing**, narrowed to the subscriber's number or IMSI.
3. Expect a REGISTER answered with `401` (the normal IMS-AKA challenge, shown in amber), then a second
   REGISTER, over IPsec, answered with `200 OK`.
4. The subscriber's page shows the registration with an access badge: **LTE** or **NR**.

### 3. A call and its dedicated bearer

1. Start a trace with **Packet capture** on, so Diameter appears on the ladder.
2. Call a second registered phone by its MSISDN. The ladder shows the INVITE through the P-CSCF,
   S-CSCF and I-CSCF, then 183/180 and 200.
3. **On LTE:** the Rx AAR for the call and its answer appear next to the SIP messages. On the core,
   the PCRF installs the QCI 1 rule and the MME sets up a dedicated bearer for the call (a new EPS
   bearer ID; in the reference lab, `EBI=7`), released when the call ends.
4. **On NR:** **N5** rows appear between the P-CSCF and the PCF; the create is answered `201`. The SMF
   then adds a 5QI 1 QoS flow to the `ims` PDU session. The AMF must not log
   `No PDUSessionResourceModifyListModRes` (the gNodeB refused the flow) and the SMF must not log
   `Unknown message [205]` (the phone rejected the modification).
5. Talk for longer than 10 seconds in both directions. Some handsets drop calls after about 8 seconds
   when no voice bearer comes.

With the PSTN gateway running (on by default), `*998` is an echo test and `*997` records and plays
back, without a carrier: quick checks of two-way audio and of each direction. See
[Short codes](../../web/src/docs/pstn/short-codes.md).

## Common mistakes and troubleshooting

Start with **Health**, then a **SIP trace** of the failing registration or call: on the ladder, a
response is drawn from the element that sent it. The in-app
[Troubleshooting](../../web/src/docs/operations/troubleshooting.md) page has the full tables.

### Registration

| Symptom | Likely cause | Fix |
|---|---|---|
| Phones attach but never send REGISTER (trace empty) | No `ims` APN in the subscriber or the phone; VoLTE/VoNR off in the phone; the MME doesn't advertise IMS voice (`no_ims`); the phone doesn't allow VoLTE on your PLMN | Part 1, steps 2 and 5; check the phone's settings |
| REGISTER arrives from the UPF's address | The UPF masquerades the pool | Part 1, step 4 |
| REGISTER arrives, the reply never reaches the phone | No route for the pool on EasyIMS, or the UE pool missing from the firewall's **UE pools** | [Routing the UE pool](#routing-the-ue-pool) |
| `401`, then nothing | K, OPc/OP or AMF differ between the SIM, Open5GS and EasyIMS | Import from Open5GS; check OPc was entered as OPc, OP as OP |
| `403 Forbidden - HSS…` from the I-CSCF | EasyIMS's HSS doesn't know the identity | Add or import the subscriber |
| `403 Authentication scheme not supported` | The phone asked for AKAv2-MD5 while **Accept AKAv2-MD5 phones** is off | Turn it on in **IMS setup → Services** (it is on by default) |
| `503 Service Unavailable (Create ipsec failed)` | IPsec ports or ESP blocked, or the phone's address is NATed | Firewall **UE pools**; no NAT |
| The phone uses an IPv6 `ims` address | The `ims` APN offers IPv6; the P-CSCF is IPv4-only | Make the `ims` APN IPv4-only |

### Calls and QoS

| Symptom | Likely cause | Fix |
|---|---|---|
| Rx check: unknown peer (3010) | No `ConnectPeer` for `pcscf.<IMS domain>` in `pcrf.conf` | Part 1, step 6 |
| Rx check: refused or timeout | The PCRF listens on loopback only, or a firewall blocks 3868 | Add a `ListenOn` EasyIMS reaches |
| Rx check: identity or realm mismatch | EasyIMS's PCRF identity or realm differs from `pcrf.conf` | Use **Open5GS defaults**, or match the names |
| Calls released with "Sorry no QoS available" | The AAR failed: no QCI 1 PCC rule ("No PCC Rule in DB"), or the PCRF doesn't know the phone's `ims` session | Part 1, step 2 |
| Every subscriber has an always-on dedicated bearer | A PCC rule has flows | Remove the flows |
| A subscriber's PCC rules seem ignored | A `policy:` section in `pcrf.yaml` matches it | Remove or fix the policy section |
| Calls connect, then drop after about 8 seconds | No voice bearer (Rx or N5 off or failing) | Run checks; look for the AAR or N5 rows in the trace |
| Rx stops after an EasyIMS restart and never recovers; the PCRF process still runs | `dbg_msg_dumps` deadlocked the PCRF | Restart the PCRF; Part 1, step 7 |
| HSS, PCRF or PCF exits when a subscriber is saved | More than 4 sessions per slice or 8 PCC rules (Open5GS 2.8.0 and earlier) | Reduce them |
| The SMF or UPF crashes on a session | A DNN with no pool | Keep a catch-all pool |
| 5G: no N5 rows for an NR phone | N5 off, or the phone's `P-Access-Network-Info` doesn't say NR | Part 2, step 1 |
| 5G: N5 connection refused or timeout | The SCP isn't reachable at the address and port in IMS setup | Part 2, step 2 |
| 5G: `n5_auth_failed` grows, `400`/`403` from the PCF | The SCP finds no PCF, or a QoS reference the PCF doesn't know | Check NRF registration; clear the QoS references |
| 5G: `404` on create | The PCF has no PDU session for that UE address | Check the phone's `ims` PDU session |
| 5G: `201`, then the phone hangs up about 6 s after answering | The gNodeB refused the 5QI 1 flow, or the phone rejected the modification (VoNR off in the phone) | Turn VoNR on in the phone, or use EPS fallback in the RAN |
| One-way or no audio | No route back to the pool; RTP range blocked; media address wrong | [Troubleshooting: one-way audio](../../web/src/docs/operations/troubleshooting.md) |

### Handsets

Phones decide by themselves whether to use VoLTE or VoNR on a network they don't know. Some need
VoLTE switched on in their settings, some need the `ims` APN added by hand, and some only enable IMS
voice for PLMNs their maker recognises. Keep a note of which models work on your PLMN. See
[Building a test lab](../../web/src/docs/getting-started/lab.md).

## Reference: what EasyIMS needs from Open5GS

| # | Requirement | Needed for | Open5GS setting |
|---|---|---|---|
| 1 | An `ims` APN/DNN with a QCI/5QI 5 default bearer, and QCI 1 (and QCI 2) PCC rules without flows, in every voice subscriber | VoLTE, VoNR | WebUI: second session in the first slice |
| 2 | The SMF hands out the EasyIMS P-CSCF address, with a pool for `dnn: ims` | VoLTE, VoNR | `smf.yaml` `p-cscf` and `session`; `upf.yaml` `session` |
| 3 | Routing between the UE IMS pool and EasyIMS, without NAT | VoLTE, VoNR | Forwarding on; NAT exemption on the UPF host; a pool route on EasyIMS |
| 4 | The MME/AMF advertise "IMS voice over PS supported" | VoLTE, VoNR | 2.8: `no_ims` not true in `mme.yaml` |
| 5 | The RAN supports a QCI 1 / 5QI 1 voice bearer | Voice QoS | Radio configuration |
| 6 | A PCRF with Rx that accepts the P-CSCF as a Diameter peer | VoLTE QoS | `pcrf.conf`: `Identity`, `Realm`, `ListenOn`, `ConnectPeer` |
| 7 | freeDiameter's `dbg_msg_dumps` extension off | Reliability | `hss.conf`, `mme.conf`, `pcrf.conf`, `smf.conf` |
| 8 | A PCF with N5 reachable through the SCP | VoNR QoS | `scp.yaml` SBI server address and port |
| 9 | The same SIM credentials in the core and in EasyIMS | IMS-AKA | Import from Open5GS |

With Wi-Fi calling on, the Packet core page adds the ePDG requirements
([Wi-Fi calling guide](wifi-calling.md)); with online charging on, the OCS or CHF requirements and a
warning about Gy ([online charging guide](charging.md)).

## See also

- In-app guides: [Packet core integration](../../web/src/docs/ims/packet-core-integration.md),
  [QoS and policy](../../web/src/docs/ims/qos-and-policy.md),
  [Registration and security](../../web/src/docs/ims/registration-and-security.md),
  [Routing](../../web/src/docs/network/routing.md),
  [Call trace](../../web/src/docs/operations/call-trace.md)
