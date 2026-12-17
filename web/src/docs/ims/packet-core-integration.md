---
title: Packet core integration
summary: What your Open5GS core needs for IMS voice, how phones find the P-CSCF, and how the Packet core page checks the connection.
order: 6
routes: [/packet-core]
settings: ["define:PCSCF_URL"]
tags: [open5gs, epc, 5gc, apn, dnn, ims apn, pco, p-cscf discovery, smf, pgw, upf, ue pool, qci 5, pcc rules, vops, requirements, checks]
---

EasyIMS and your packet core meet at four points: the `ims` session that carries the phone's
IMS traffic, the P-CSCF address the core hands to phones, the route between the UE pool and EasyIMS,
and the policy interface for voice bearers. EasyIMS never changes the core; this page explains what
to set there and how EasyIMS checks it.

## Concepts

### The ims APN or DNN

A VoLTE or VoNR phone opens a session to a dedicated access point name (4G) or data network name
(5G) called `ims`, next to its internet session. That session:

- gets its own address from a separate pool, the **UE IMS pool**;
- has a QCI 5 (or 5QI 5) default bearer for signalling;
- is where the dedicated voice bearers (QCI 1) are added during calls.

The subscriber's profile in the core must include the `ims` APN, and the core must advertise
"IMS voice over PS supported" when the phone attaches, or the phone won't even try.

### P-CSCF discovery

The phone learns the P-CSCF address while the `ims` session is set up: it asks for it in the
**protocol configuration options** (PCO, or ePCO in 5G), and the SMF or PGW answers with its
configured list. Phones can in principle also find a P-CSCF through DHCP or DNS, but VoLTE phones on
mobile access use the PCO.

![How a phone finds the P-CSCF](img/ims-pcscf-discovery.svg "The phone asks for P-CSCF addresses in the ims session; the SMF answers from its p-cscf list; the phone registers there.")

### Routing without NAT

The P-CSCF must see each phone's real address: it binds IPsec tunnels and media to it and reports
it to the policy function. The UPF (or PGW-U) must therefore **route** the UE IMS pool to EasyIMS,
not masquerade it, and EasyIMS needs a route back to the pool via the UPF's host. Routing must work both ways, and
there are two ways to give EasyIMS the route to the pool:

- **Static routes.** A route to each UE pool via the UPF's N6/SGi address on EasyIMS (**Network →
  Routes → UE pool routing**), and a route back to the P-CSCF and media addresses on the core or the
  router between, unless they share a subnet.
- **BGP.** The core announces its UE pools to EasyIMS over a BGP session (see **Network → Dynamic
  routing**); EasyIMS gives that neighbor its own import policy, UE pools only. A pool can be learned
  with a static fallback that takes over while the session is down.

The core requirements row for routing shows both, and says what is configured on this EasyIMS: each
pool's declared source, the BGP neighbor and its state (up or not), and which pool the routing
table holds now, learned or static.

## How EasyIMS handles the boundary

EasyIMS doesn't install, configure or write to the core. It touches the core only in read-only or
probing ways:

- one Diameter capabilities exchange with the PCRF, to check Rx;
- one NRF discovery request through the SCP, to check N5;
- reading the Open5GS MongoDB, only when you import subscribers;
- with Wi-Fi calling, the optional ePDG check: one IKEv2 `IKE_SA_INIT` to each ePDG address, with no
  tunnel set up (off by default; see [Wi-Fi Calling](/docs/ims/wifi-calling)).

Everything else is a list of changes for you to make, rendered for your core and release, with
checks for what can be verified from the EasyIMS side.

## The Packet core page

### Core

| Option | Default | What it does |
|---|---|---|
| Core type | Open5GS | Open5GS or a generic EPC/5GC. With Open5GS the requirements come with configuration snippets. |
| Open5GS release | 2.8.x | 2.8.x or 2.7.x; the snippets follow that release's syntax. |
| VoLTE (EPC) | on | Include the 4G requirements (Rx to the PCRF). |
| VoNR (5GC) | off | Include the 5G requirements (N5 to the PCF). |

At least one of VoLTE and VoNR must be on.

Wi-Fi calling (VoWiFi) and the ePDG it is written for are part of the same profile but are set on
the [Wi-Fi Calling](/wifi) page; the Core card shows them with a link there. With Wi-Fi calling on,
the requirements and checks include the Wi-Fi calling (ePDG) rows, which the Wi-Fi Calling page's
setup checklist also shows. See [Wi-Fi Calling](/docs/ims/wifi-calling#the-wi-fi-calling-page).

### Core status

A read-only card from the core's own Prometheus metrics: the radios connected (eNBs on the MME,
gNBs on the AMF), the phones attached or registered, and the data sessions at the SMF, UPF and PCF.
The same figures are on the Overview, with the signals worth a look, for example "a 4G radio is
connected to the MME, but no phone has been seen through it for 15 minutes", which usually means the
cell is off air rather than an IMS problem.

**Metrics endpoints** sets, per function (MME, AMF, SMF, UPF, PCF), the `host:port` of its `metrics:`
server in the core's yaml (Open5GS default port 9090). The address must be one EasyIMS can reach: the
packaged default `127.0.0.x` only listens on the core host. EasyIMS reads `/metrics` over HTTP every
30 seconds with a short timeout and never changes anything on the core. Open5GS's metrics are
totals, with no per-radio label, so the counts aren't split per radio, and the "no phone for N
minutes" signal comes from EasyIMS's own observations since it started or the endpoints changed.

### This side of the connection

A summary of EasyIMS's own values that the core needs: the P-CSCF address (for the SMF), the media
address, the P-CSCF Diameter identity (`pcscf.<IMS domain>:3871`), the Rx peer and realm, the N5
SCP, and the UE IMS pools. **Edit in IMS setup** leads to the wizard; the pools come from
**Network → Routes → UE pool routing**.

### Core requirements

The numbered list of what the core needs, collapsed at first: open one requirement, or use **Expand
all** and **Collapse all**. Each requirement about the network (routing with static routes or BGP,
P-CSCF discovery, Rx, N5, the Wi-Fi calling interfaces and DNS, charging and MMS routing) opens with
a diagram of what must happen on the network, drawn with this installation's addresses and pools. With Open5GS, each item has snippets to copy, and the
whole list can be copied as Markdown or downloaded.

| Requirement | What to do in Open5GS |
|---|---|
| An `ims` APN/DNN with a QCI/5QI 5 default bearer for every voice subscriber | In the WebUI, add a second session `ims` (IPv4, QCI 5, ARP 1) to the first slice, after `internet`. Add PCC rules: QCI 1 for voice and QCI 2 for video, MBR = GBR = 128 kbps, no flows. |
| The SMF/PGW hands out the EasyIMS P-CSCF address | `smf.yaml`: the P-CSCF address under `p-cscf`, and a session pool for `dnn: ims`. `upf.yaml`: the same pool. |
| IP routing between the UE IMS pool and EasyIMS, without NAT | Forwarding on, and no masquerading from the pool toward the P-CSCF and media addresses. |
| The MME/AMF advertise "IMS voice over PS supported" | On 2.8, `no_ims` must not be true in `mme.yaml`. |
| The RAN supports a QCI 1 / 5QI 1 voice bearer | Radio configuration. |
| A PCRF with Rx that accepts the P-CSCF (VoLTE) | `pcrf.conf`: `Identity` and `Realm` as in IMS setup, `ListenOn` an address EasyIMS reaches, and a `ConnectPeer` for `pcscf.<IMS domain>` at the P-CSCF address, port 3871. |
| Open5GS: freeDiameter's message-dump extension off (VoLTE or Wi-Fi calling) | Comment out `dbg_msg_dumps.fdx` in `hss.conf`, `mme.conf`, `pcrf.conf` and `smf.conf`, then restart those functions (see Best practices). |
| A PCF with N5 reachable from EasyIMS (VoNR) | `scp.yaml`: an SBI server address and port EasyIMS reaches. |
| The same SIM credentials in the core and in EasyIMS | Import from Open5GS. |

With Wi-Fi calling on, the list adds the ePDG rows. With online charging on, it adds what the OCS
or CHF needs for EasyIMS's calls and SMS, and a warning that data charging (Gy) in the packet core
must leave the `ims` APN alone (see [Charging](/docs/ims/charging)).

An example of the SMF part, for a P-CSCF at `192.0.2.10` and an IMS pool of `203.0.113.0/24`:

```yaml
smf:
  p-cscf:
    - 192.0.2.10
  session:
    - subnet: 203.0.113.0/24
      gateway: 203.0.113.1
      dnn: ims
```

> [!WARNING]
> In Open5GS, the `ims` session must be in the first slice and must not be its first session.
> Open5GS 2.8.0 and older stop with more than 4 sessions per slice or more than 8 PCC rules. The
> `p-cscf` list is global: every session gets it, handed out round-robin when it has several
> addresses.

### Checks

**Run checks** tests what can be seen from EasyIMS:

| Check | Passes when |
|---|---|
| Deployed | The IMS core has been deployed. |
| UE pools | At least one UE IMS pool is declared. |
| Route per pool | The routing table has a specific route for the pool (only the default route is a warning). |
| P-CSCF and media addresses | They are on an interface that is up, and not loopback. |
| Rx | The P-CSCF's Diameter peer is connected, or a capabilities exchange with the PCRF is accepted. |
| N5 | The SCP answers an NRF discovery for a PCF with at least one instance. |
| Confirmed by you | The core advertises IMS voice; the RAN has a QCI 1 profile; SIM keys match; phones have VoLTE or VoNR on. |
| Wi-Fi calling (with VoWiFi on) | The IMS APN is IPv4-only (a warning when an IPv6 UE pool is declared: the P-CSCF is IPv4-only); no Wi-Fi registration was refused for a wrong APN in the last day; the ePDG answers phones (the ePDG check, skipped while it is off). Two more items are confirmed by you: the Wi-Fi networks' DNS resolves the ePDG name, and the handsets have Wi-Fi calling enabled. |

The result is **Ready**, **Ready, QoS degraded** (Rx or N5 off or failing) or **Not ready**. Items
you confirm are recorded with your name and the time. The last result is kept until the API
restarts.

### DNS on the packet core

If the core runs its own DNS server, it can resolve the IMS zone so its settings can use names such
as `pcscf.<IMS domain>`. The card offers three ways: **delegate** the zone to EasyIMS, **forward**
it (snippets for BIND, dnsmasq and Unbound), or **copy the records**. Delegating and forwarding
need EasyIMS's DNS to answer on an address the core can reach. See
[DNS and naming](/docs/ims/dns-and-naming#dns-for-the-packet-core).

## In the IMS setup wizard

Step 3 of the wizard holds the Rx, N5 and OCS settings (see
[QoS and policy](/docs/ims/qos-and-policy)) and a short **What the packet core needs** card with the
`smf.yaml` and `pcrf.conf` snippets. The P-CSCF and media addresses are in step 2.

## UE pool routing

Add each UE IMS pool under **Network → Routes → UE pool routing**, with the address of the Open5GS
host (its UPF) that owns it. The route can't be a default route. The firewall uses the same pools to
let phones reach the P-CSCF, the IPsec ports and the media ports. See
[Routing](/docs/network/routing).

The route is static by default. It can also be learned over OSPF or BGP, for example from a direct
BGP session in which the core announces only its pools to EasyIMS; see
[Dynamic routing](/docs/network/dynamic-routing#bgp-from-the-packet-core-for-the-ue-pools-only).

## Best practices

- **Give the `ims` session its own pool** and declare exactly that pool in EasyIMS.
- **Point the SMF at the P-CSCF's IP address.** It needs no DNS and works on the first try.
- **Apply the requirements in order and rerun the checks** after each; the fix text of a failed
  check says what to change.
- **Import subscribers instead of typing them**, so keys and the `ims` APN are checked for you.
- **Keep the core's own DNS for the phones.** The SMF hands phones its DNS servers; they don't need
  EasyIMS's zones.
- **On Open5GS, turn off freeDiameter's message-dump extension.** Open5GS's packaged `hss.conf`,
  `mme.conf`, `pcrf.conf` and `smf.conf` load `dbg_msg_dumps.fdx`. It holds a lock while it writes each
  Diameter message to the log, and nothing releases that lock if freeDiameter cancels the thread, which
  it does when a peer drops. An EasyIMS restart (Rx) or an ePDG AAA restart (SWx, S6b) can then freeze the
  PCRF or HSS: the process keeps running but answers no Diameter until it's restarted. Comment out the
  `LoadExtension = "…dbg_msg_dumps.fdx" : "0x8888";` line in those four files and restart them.
  freeDiameter's built-in logging takes over and still logs connections, failures and a one-line summary
  of each message.

## Common mistakes

| Symptom | Likely cause |
|---|---|
| Phones attach but never send REGISTER | No `ims` APN in the subscriber or the phone, VoLTE off, or the core doesn't advertise IMS voice. |
| REGISTER arrives from the UPF's address | The UPF masquerades the pool. Exempt the pool toward EasyIMS from NAT. |
| REGISTER arrives, replies never reach the phone | No route for the pool on EasyIMS; replies follow the default gateway. |
| Route check warns "default route" | The pool is only reachable through the default route; add a specific route. |
| AAR refused with "No PCC Rule in DB" | The `ims` APN has no QCI 1 PCC rule. |
| Call forwarding or call waiting settings spin, show as unavailable, or fail to save; an iPhone drops off the network when they're opened | The phone sends Ut over a separate `xcap` APN that the core doesn't have (Open5GS MME: `Invalid APN[xcap]`). See [Ut over an xcap APN](/docs/ims/mmtel#ut-over-an-xcap-apn). |
| Rx (or Wi-Fi authentication) stops after an EasyIMS or AAA restart and never recovers; the Open5GS PCRF/HSS still runs | freeDiameter's `dbg_msg_dumps` extension deadlocked it. Restart the function and turn the extension off (Best practices). |

## See also

- [QoS and policy](/docs/ims/qos-and-policy)
- [Wi-Fi Calling](/docs/ims/wifi-calling)
- [Subscribers and the HSS](/docs/ims/subscribers-and-hss)
- [Routing](/docs/network/routing)
- [Building a test lab](/docs/getting-started/lab)
