---
title: Service addresses
summary: Which component listens on which address and port, who it faces (phones, packet core, carriers, management), and how to change a service address safely.
order: 2
routes: [/network, /ims]
settings: ["pcscf.ip", "pcscf.port", "pcscf.ipsec_*", "pcscf.diameter_port", "media.*", "icscf.*", "scscf.ip", "scscf.port", "hss.ip", "hss.diameter_port", "dns.serve_ips", "pstn.carriers.*.bind_*"]
tags: [binding, listen address, loopback, P-CSCF address, media address, IPsec ports, Rx, N5, exposure, UE-facing, core-facing, carrier-facing]
---

Every IMS component listens on an address and port. Which address it uses decides who can reach it. EasyIMS keeps everything that only talks to other components on loopback, and gives a routable address only to what phones, the packet core, carriers or administrators must reach.

![Network zones and service addresses](img/network-zones.svg "Who faces whom: management, phones (through the UPF, or the ePDG on Wi-Fi), the packet core, carriers and the charging system, with the firewall set guarding each")

## Concepts

### Loopback first

Inside the IMS, the CSCFs, the HSS and the PSTN gateway talk to each other constantly (SIP, Diameter Cx). None of that needs to leave the host. Binding those services to `127.0.0.0/8` addresses has two benefits:

- **They can't be reached from outside at all.** Packets to 127/8 are dropped as martians if they arrive on a real interface. Even with no firewall, nobody else can send a REGISTER straight to the S-CSCF or a Diameter request to the HSS.
- **Any 127/8 address works without configuration**, so each component gets its own address and the standard ports, which keeps the configuration close to the reference designs.

Only a few services need routable addresses, and each faces exactly one kind of peer.

### Who faces whom

| Faces | Who connects | Why it must be reachable |
|---|---|---|
| **Phones** (through the UPF) | UEs, from the UE pool addresses | SIP registration and calls, IPsec, media |
| **Packet core** | The PCRF (Rx), the SCP or PCF (N5), DNS clients | QoS for voice bearers; name resolution |
| **Carriers** | SIP trunk carriers' SBCs and media servers | PSTN calls |
| **Management** | Administrators | Web UI, API, SSH |

Phones never reach EasyIMS directly: their traffic leaves the radio network inside GTP tunnels and comes out of the packet core's UPF (or PGW) with a UE pool address as its source. The P-CSCF address must therefore be routable **from the UPF**, and the UE pool must be routable back (see [Routing](/docs/network/routing)). A loopback address can't be the P-CSCF address: the kernel drops packets from the UPF to 127/8.

## How EasyIMS does it

These are the defaults. The firewall rules are generated from this list (see [Firewall](/docs/network/firewall)).

| Service | Address | Port(s) | Faces | Firewall set |
|---|---|---|---|---|
| Web UI and API | The management address | HTTPS | Management | `@mgmt` |
| SSH | Any host address | 22 (setting on the Firewall tab) | Management | `@mgmt` |
| P-CSCF SIP | UE-facing address | 5060 UDP and TCP | Phones | `@ue` |
| P-CSCF IPsec protected ports | UE-facing address | 5100–5109 and 6100–6109 (client and server port pairs) UDP and TCP, plus ESP | Phones | `@ue` |
| rtpengine media | Media address (the UE-facing address unless set) | 20000–30000 UDP | Phones | `@ue` |
| P-CSCF Rx (Diameter) | Core-facing address (the UE-facing address unless set) | 3871 TCP and SCTP, when Rx is on | Packet core | `@core` |
| P-CSCF N5 notifications | Core-facing address (the UE-facing address unless set) | 7777 TCP, when N5 is on | Packet core | `@core` |
| Ut (XCAP), when MMTel and Ut are on | The UE-facing address unless set | 80 TCP (443 too with HTTPS) | Phones | `@ue` |
| DNS (BIND) | `127.0.0.1` plus any addresses in **Also answer on** | 53 UDP and TCP | Anyone you list | none (any source) |
| PSTN trunk, per carrier | The carrier's **Local address** | 5080 (5081 for TLS) | Carriers | `@carriers` |
| PSTN gateway media | Each trunk's local address | 32000–35999 UDP | Carriers' media servers | none (any source; Asterisk's strict RTP) |
| I-CSCF | `127.0.1.1` | 4060 SIP, 3869 Diameter | Host only | |
| S-CSCF | `127.0.1.2` | 6060 SIP, 3870 Diameter | Host only | |
| HSS | `127.0.1.3` | 3868 Diameter | Host only | |
| PSTN gateway, IMS side | `127.0.1.4` | 5060 | Host only | |
| SMSC (when enabled) | `127.0.1.5` | 5060 | Host only | |
| TAS (when MMTel is on) | `127.0.1.6` | 5060 | Host only | |
| Conference focus (when conferences or spoken confirmations are on) | `127.0.1.7` | 5060 SIP, 5062 conference events (conferences on); media 31000–31999 UDP on the media address | Host only | |
| Charging gateway (when charging uses a CHF) | `127.0.1.8` | 3868 Diameter | Host only | |
| Voicemail (when voicemail is on) | `127.0.1.9` | 5060 SIP (the voicemail Asterisk), 5062 message-waiting subscriptions (easyims-mmtel); media 36000–36999 UDP on the media address | Host only | |
| Trace collector (HEP) | `127.0.10.80` | 9060 UDP | Host only | |
| Monitoring (Prometheus, exporters) | `127.0.0.1` | 9090 and others | Host only | |

Rx and N5 share one core-facing address: the P-CSCF's UE-facing address unless you give them another one in the **Service addresses** card (below). The P-CSCF connects to the PCRF or SCP from it, and the PCRF or PCF must be able to reach it; when the core network and the UE-facing network differ, move Rx to an address on the core network, or route accordingly.

### Where each address is set

| Address | Where |
|---|---|
| UE-facing (P-CSCF) address, SIP port, media address, RTP range, DSCP | **IMS setup**, card **UE-facing address**. The address must already be configured on the host |
| IPsec ports | **IMS setup**, card **IPsec (3GPP TS 33.203)**: **Protected client port**, **Protected server port**, **Port pairs** |
| Internal (loopback) addresses | **IMS setup**, card **Internal addresses**. Change them only to avoid a clash |
| DNS extra addresses | **IMS setup**, card **Name resolution**, **Also answer on** |
| Core-facing address (Rx and N5) | Network page, **Service bindings** tab, **Service addresses** card: move the Rx service to another address (N5 follows it), or N5 when Rx is off |
| Ut (XCAP) address and port | **MMTel services**, card **Ut (XCAP) for phones** |
| SMSC address | **SMS** page |
| Trunk addresses | **PSTN Breakout**, each carrier's **Local address** and **Local port** |
| Management address | Set at installation |

The **Service bindings** tab of the [Network](/network?tab=bindings) page shows all of these in one place, in the **Service addresses** card, and can change them, as described below.

The **Exposure** card on the Network page's Firewall tab lists every port a program listens on, which service it belongs to, and who can reach it under the rules in force. Use it to check that nothing unexpected is reachable.

## Changing a service address

Changing a service address is disruptive. The P-CSCF address is in the packet core's configuration (it hands it to phones at attach), in the phones' registrations and IPsec security associations, and in DNS. A trunk address is on the carrier's allow-list.

### The Service addresses card

The **Service addresses** card, on the Network page's [Service bindings](/network?tab=bindings) tab, lists each address of the host with the services that listen on it: the component, its purpose (for example "SIP from phones (Gm)" or "Diameter Rx towards the PCRF") and the port. Colours show who has to reach the address: **Phones (UE side)**, **Packet core**, **Carriers**, **Administration** or **This host only**.

- **Drag** a service to another address, or pick one from its menu. The menu can also stop a service answering on an address it doesn't need.
- **Public address** applies only when the far end reaches the service through NAT; leave it blank otherwise.
- Changes are checked as you go; problems appear before you can save.
- **Save** stores the change in the IMS site draft (**Saved, not applied yet**); **Discard** drops it.

**Review and apply** shows the files that change, the firewall rules that open and close ("No rule changes." when none do) and any warnings you must acknowledge. Choose **Roll back unless kept within** 1, 2, 3, 5 or 10 minutes (default **3 minutes**), then apply. EasyIMS deploys the IMS configuration with the new addresses, updates the firewall and restarts the services whose files change (the **Services** table in the review lists them, and the confirmation says whether calls in progress drop). A rollback restores those files and restarts the same services.

Then **Keep these service addresses?** asks you to confirm that phones register, calls work and the page still loads. **Keep changes** makes it permanent; **Revert now**, or letting the time run out, puts the previous configuration back ("The service addresses were reverted"). The draft still holds the new addresses so you can fix and try again. Each step is recorded in the audit log (actions starting `ims.addresses.`), and each applied change in the deployed-configuration history.

Before you change one:

1. **Add the new address to the interface first**, on the Network page's [Interfaces](/network) tab, and confirm that change.
2. **Update the packet core** if the P-CSCF address changes: the P-CSCF address it gives phones (in Open5GS, the SMF's `p-cscf` setting), and its PCRF or PCF peer address for Rx or N5. EasyIMS never changes the packet core for you.
3. **Tell the carrier** if a trunk's address changes, so it can update its allow-list.
4. Apply the change in a quiet period. Phones must re-register (re-attach, or toggle airplane mode) to learn a new P-CSCF address.

Removing an address that a service still uses is flagged in the network review: "… listens on …, which this change removes; it will stop working until its address is changed."

## Best practices

- **Don't put services on the management address.** Give the P-CSCF and media their own address on the UE-facing network.
- **Keep the internal addresses on loopback.** There is no reason to expose the I-CSCF, S-CSCF or HSS, and the CSCF scripts expect this layout.
- **Use a separate trunk address** (another interface or VLAN, or at least another port) for carriers, so carrier traffic can be firewalled and routed on its own. The trunk may share the P-CSCF's address on another port when you have only one public address.
- **Only answer DNS where needed.** Add an address to **Also answer on** only for the packet core's DNS clients; DNS is open to any source on those addresses.
- **Use static addresses** for every service address.

## See also

- [Interfaces and addresses](/docs/network/interfaces-and-addresses)
- [Firewall](/docs/network/firewall)
- [Routing](/docs/network/routing): UE pool routes
- [Packet core integration](/docs/ims/packet-core-integration): P-CSCF discovery and the Rx or N5 peers
- [Architecture](/docs/ims/architecture): what each component does
