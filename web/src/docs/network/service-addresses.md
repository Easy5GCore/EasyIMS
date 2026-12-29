---
title: Service addresses
summary: Which component listens on which address and port, who it faces (phones, packet core, carriers, management), and how to change a service address safely.
order: 2
routes: [/network, /ims]
settings: ["pcscf.ip", "pcscf.port", "pcscf.ipsec_*", "pcscf.diameter_port", "media.*", "icscf.*", "scscf.ip", "scscf.port", "hss.ip", "hss.diameter_port", "dns.serve_ips", "pstn.carriers.*.bind_*"]
tags: [addressing, subnet planning, L3, L2, /32, dummy interface, diagram, binding, listen address, loopback, P-CSCF address, media address, IPsec ports, Rx, N5, exposure, UE-facing, core-facing, carrier-facing]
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
| SSH | Any host address | 22 (setting on the Firewall section) | Management | `@mgmt` |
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
| Core-facing address (Rx and N5) | Network page, **Service bindings** section, **Service addresses** card: move the Rx service to another address (N5 follows it), or N5 when Rx is off |
| Ut (XCAP) address and port | **MMTel services**, card **Ut (XCAP) for phones** |
| SMSC address | **SMS** page |
| Trunk addresses | **PSTN Breakout**, each carrier's **Local address** and **Local port** |
| Management address | Set at installation |

The **Service bindings** section of the [Network](/network?tab=bindings) page shows all of these in one place, in the **Service addresses** card, and can change them, as described below.

The **Exposure** card on the Network page's Firewall section lists every port a program listens on, which service it belongs to, and who can reach it under the rules in force. Use it to check that nothing unexpected is reachable.

## Planning the addresses

The **Addressing** card, at the top of step 2 (**Addresses**) of the IMS setup wizard, fills in the service addresses for you. It changes only the wizard's values: nothing is saved or configured on the host until you deploy, and every address stays editable in the cards below. Choose how the services are reached:

- **Routed (L3)**: each service gets its own `/32`, taken in order from one subnet you reserve (for example `10.100.0.0/24`). The `/32`s go on a dummy interface and OSPF or BGP announces them (see [Routing](/docs/network/routing)); the card works out those host changes for you (below). The plan skips the subnet's network and broadcast addresses, the host's own addresses and the addresses of the packet core peers and OCS named in the site. Services that already have an address in the subnet keep it, so running the plan again changes nothing. A subnet that overlaps a UE pool or a directly connected network is refused: a routed `/32` inside a connected network is never routed.
- **Shared subnet (L2)**: the services share the subnet of an interface this host already has. The plan suggests free addresses of that subnet, leaving out the host's addresses and the interface's default gateway. **Check which addresses answer** also sends one empty UDP packet to each candidate so the host resolves it with ARP, then skips the ones a machine answered for. It is read-only and needs the config.write permission.

The services it places are the P-CSCF, media, Rx and N5 (core-facing), Ut (XCAP) and MMS (MM1) when on, the PSTN media address and each SIP trunk when PSTN is on. The loopback services (CSCFs, HSS, SMSC, MMSC) stay on loopback, and DNS answers where you list it in **Also answer on**.

The card checks the addresses as you edit them and reports, as problems (red) or warnings (amber): an address outside the subnet, the subnet's network or broadcast address, the gateway, an address inside a UE pool, a subnet overlapping a UE pool or a connected network, an address another machine answers for, and, in the routed layout, two services sharing one `/32`. In the shared-subnet layout it lists the addresses that are not on this host yet: add them to the interface on the [Network](/network) page before you deploy.

### Routed plans: the host changes

For a routed plan the card also shows exactly what the host's network needs so the `/32`s exist and are reachable, and stages it for you:

- **The dummy interface.** One shared dummy, `ims0`, holds every service `/32`. If the network model already has an `ims0` dummy, the addresses are added to it; if the name is taken by another kind of link, the next free `imsN` is used. An address that is already in the network model (on any interface) is never added a second time.
- **The announcements.** Each `/32` that is not yet announced is added to **Advertised networks** as a service address, over the same protocols as the service addresses already announced there. With none announced yet it uses OSPF when OSPF is set up, otherwise BGP (when it has an IPv4 neighbor); if both are set up the card notes that BGP can be added on the Routing section. An announcement that already exists is left exactly as it is, whatever its protocols. The announcement mechanism is the same as on the Routing section, not hand-written routing text.
- **No dynamic routing set up.** The dummy interface and its addresses are still created, and the card says in red that nothing announces them: the router upstream then needs static routes to each `/32` (via this host's address on the shared link), or you set up OSPF or BGP on the Routing section first.
- **Review and apply.** **Review and apply on the Network page** opens the Network page with the change already in its editor and the usual review open: the change is validated, shown as file changes, applied, and reverted automatically unless you confirm it still works. Nothing is applied from the wizard itself. It needs the network.write permission.

Running the plan again changes nothing: the card then says the host's network already has everything. An address that is already on the host but outside the network model (an interface EasyIMS does not manage) is not added; the card tells you so.

## The Service bindings diagram

The [Service bindings](/network?tab=bindings) section draws the real bindings as a network diagram. Each interface that carries a service address is a card with the services as bubbles: the address, then the service. The colour of a bubble says who must reach it, as in the legend under the diagram.

- In the **routed** layout the card is a dummy interface of `/32`s and says which protocol announces them (OSPF, BGP, or none yet, which is a problem: the router never learns them). The router box shows the transit link and the protocols; the UE pools sit beside it, with how they are learned (BGP from the core, or static routes), since they never go into OSPF.
- In the **flat** layout the card is an interface's subnet with its gateway; services are found by ARP.
- A card named **Not on this host** holds services whose address is on no interface.

**Click a bubble** (or focus it and press Enter) to change the service's address, port or public address. A dashed outline is a change not saved yet and a red outline a problem. Use **Save**, then **Review and apply**, exactly as described below. **By address** shows the same bindings as a list where you can also drag a service to another address. The diagram scrolls sideways on a narrow screen, adapts to the light and dark themes, and a text description of every card is available to screen readers.

## Changing a service address

Changing a service address is disruptive. The P-CSCF address is in the packet core's configuration (it hands it to phones at attach), in the phones' registrations and IPsec security associations, and in DNS. A trunk address is on the carrier's allow-list.

### The Service addresses card

The **Service addresses** card, on the Network page's [Service bindings](/network?tab=bindings) section, lists each address of the host with the services that listen on it: the component, its purpose (for example "SIP from phones (Gm)" or "Diameter Rx towards the PCRF") and the port. Colours show who has to reach the address: **Phones (UE side)**, **Packet core**, **Carriers**, **Administration** or **This host only**.

- **Click** a service in the diagram, or **drag** it to another address in the **By address** view, or pick one from its menu. The menu can also stop a service answering on an address it doesn't need.
- **Public address** applies only when the far end reaches the service through NAT; leave it blank otherwise.
- Changes are checked as you go; problems appear before you can save.
- **Save** stores the change in the IMS site draft (**Saved, not applied yet**); **Discard** drops it.

**Review and apply** shows the files that change, the firewall rules that open and close ("No rule changes." when none do) and any warnings you must acknowledge. Choose **Roll back unless kept within** 1, 2, 3, 5 or 10 minutes (default **3 minutes**), then apply. EasyIMS deploys the IMS configuration with the new addresses, updates the firewall and restarts the services whose files change (the **Services** table in the review lists them, and the confirmation says whether calls in progress drop). A rollback restores those files and restarts the same services.

Then **Keep these service addresses?** asks you to confirm that phones register, calls work and the page still loads. **Keep changes** makes it permanent; **Revert now**, or letting the time run out, puts the previous configuration back ("The service addresses were reverted"). The draft still holds the new addresses so you can fix and try again. Each step is recorded in the audit log (actions starting `ims.addresses.`), and each applied change in the deployed-configuration history.

Before you change one:

1. **Add the new address to the interface first**, on the Network page's [Interfaces](/network) section, and confirm that change.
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
