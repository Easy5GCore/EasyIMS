---
title: Routing
summary: Routing the packet core's UE pools to the IMS, static routes, and dynamic routing with OSPF and BGP (FRR), including the import guard and host-only design.
order: 5
routes: [/network]
tags: [routing, UE pool, static route, default route, metric, on-link, routing table, OSPF, BGP, FRR, BFD, transit, advertise, import, guard, max-prefix, ASN, router ID]
---

The IMS must be able to reach the phones, and the phones must be able to reach the IMS. Phones get their addresses from the packet core, so the host needs a route to every UE address pool. This page covers that, ordinary static routes, and dynamic routing with OSPF and BGP.

![Routing: UE pool routes, and OSPF or BGP neighbours](img/network-routing.svg "Static UE pool routes on top; dynamic routing over a transit link below")

## Concepts

### UE pools live on the packet core

When a phone attaches and opens its IMS PDN connection (LTE) or PDU session (5G), the packet core's SMF assigns it an address from a **UE pool** for that APN or DNN, such as `10.45.0.0/16`. Packets to that address must be sent to the UPF (or PGW), which tunnels them over GTP to the phone. Nothing on the IMS side knows that unless a route says so.

So for every pool whose phones use IMS, the EasyIMS host needs a route: **the pool, via the packet core host that owns it**. And the packet core's network must route the P-CSCF and media addresses back to EasyIMS. If the UPF and EasyIMS share a subnet, that is automatic; otherwise the packet core host or the router between them needs a route.

Without the pool route, the first REGISTER may even arrive, but the reply goes out the default route and is lost. Typical symptoms are registrations that time out and calls with no audio.

### Static and dynamic routing

Static routes are simple and predictable, and enough for most installations: one packet core, one or two pools. Dynamic routing lets the host learn the UE pools and a default route from routers and announce its service addresses, with failover across two links. It is worth it when the network already runs OSPF or BGP, when there are two transit links, or when pools change often.

## How EasyIMS does it

Routes are part of the host network model, written as systemd-networkd files and applied through the [confirm-or-rollback transaction](/docs/network/changes-and-rollback). The **Routes** tab on the Network page has three cards.

### UE pool routing

"Phones get their addresses from the packet core: each UE pool lives on the Open5GS host (its UPF/PGW). Route every pool to that host so the IMS can reach the phones."

| Setting | What it does |
|---|---|
| **UE pool** | The pool in CIDR form, such as `10.45.0.0/16`. In Open5GS it is the session subnet of the SMF and UPF |
| **Packet core host** | The address of the Open5GS host (UPF or PGW) that owns the pool, reachable from this host |
| **Interface** | Shown when no interface is on that host's subnet: pick the one to send through, and the route is marked on-link |
| **Description** | Free text |

Pool routes are marked as such, and the firewall's **UE pools** set can be filled from them in one click (see [Firewall](/docs/network/firewall)).

### Static routes

"Routes EasyIMS configures. Default gateways are set on each interface."

| Setting | What it does | Notes |
|---|---|---|
| **Destination** | The network, in CIDR form, such as `192.168.50.0/24` | UE pools have their own card. `0.0.0.0/0` or `::/0` is a default route |
| **Gateway** | The next hop | Empty for a directly connected route |
| **Interface** | The interface to send through | |
| **Metric** | Preference among routes to the same destination | Lower wins; empty for the default |
| **Routing table** | The table the route goes in | Empty for the main table. Other tables need policy rules |
| **Gateway is on-link** | The gateway is reachable without a matching subnet | For point-to-point and provider setups |

There can be at most one default route per address family per table.

### Routing table (live)

What the kernel is using now, from every source: connected subnets, static routes, DHCP and router advertisements, and routing protocols. Use it to check that a route you added is in place and has the next hop you expect.

## Dynamic routing: OSPF and BGP

> [!NOTE]
> Dynamic routing is being built. This section describes the agreed design; screen names may change. <!-- verify: Dynamic routing tab, wizard steps and field names once OSPF/BGP lands -->

EasyIMS uses **FRRouting** (FRR) from the Ubuntu archive for OSPFv2 and BGP (IPv4 first; IPv6 later), with BFD for fast failure detection. FRR is installed but stays off until you set up routing.

### The design

- **Part of the network model.** Routing settings apply in the same transaction as interfaces and the firewall, with the same review, confirm and rollback. The review also shows the exact FRR changes and labels disruptive ones (for example a change that resets a BGP session). The pending dialog shows live neighbour states before you confirm.
- **A host, not a router.** IP forwarding stays off. EasyIMS announces its own service addresses and uses learned routes for its own traffic. It never re-advertises the UE pools or anything else it learns.
- **Advertise only what you choose.** You tick the prefixes to announce, typically the P-CSCF, media, trunk and Rx/N5 service addresses (often /32s on a dummy interface). Export always goes through a prefix list; there is no unfiltered redistribution. Loopback addresses, the management subnet and the UE pools can't be advertised.
- **Import everything, behind a guard.** EasyIMS accepts every route its neighbours offer (UE pools, a default route, anything else), except what an always-on **guard** rejects:
  - the management sources and your own browser's address;
  - connected subnets and the host's own advertised prefixes;
  - loopback, link-local, multicast and `0.0.0.0/8`.

  A **maximum-prefix** limit stops a neighbour from flooding the host with routes.
- **Static wins.** A static route, including a UE pool route, beats a learned route for the same prefix. A "floating" static route that only applies when the learned one is gone is an explicit option.
- **Firewall rules are generated** for OSPF (protocol 89) on the transit interface, BGP (TCP 179) from the configured neighbours, and BFD.
- **Secrets** (OSPF keys, BGP passwords) are kept in the secret store and are write-only in the GUI.
- **No hand edits.** EasyIMS writes all of FRR's configuration. If someone changes it with `vtysh`, EasyIMS shows the drift and asks before overwriting it; it never saves FRR's running configuration itself.

### The setup wizard

The planned wizard has four steps and a review: <!-- verify: wizard steps and defaults -->

1. **Transit link**: an existing ethernet, bond or VLAN interface, or a new VLAN, with its address (a /30 or /31 is suggested) and MTU. OSPF needs the same MTU on both ends.
2. **Routing**: OSPF (area, point-to-point or broadcast link, authentication with HMAC-SHA-256 recommended) and/or BGP (local AS, neighbour address and AS, optional password, with keepalive and hold timers, BFD, multihop and maximum prefixes under Advanced). The router ID is pre-filled.
3. **Advertise**: the service addresses and subnets to announce.
4. **Learn**: what to accept, with the guard's "never accepted" list shown in plain words.

### The management link

The transit link may be the same link you manage the host through. The wizard allows it with a warning: a routing mistake on that link can cut off your session, and only the confirm window brings it back. Prefer a separate transit link or VLAN.

## Best practices

- **Add a UE pool route for every pool whose phones use IMS**, including pools for every IMS APN or DNN and every packet core.
- **Make the return path work too.** Check that the packet core host, or the router in between, routes the P-CSCF and media addresses to EasyIMS.
- **Don't send the pools via the default gateway** unless the default gateway really routes them to the UPF; an explicit pool route is easier to read and to debug.
- **Use metrics, not duplicate routes**, when you have a primary and a backup path.
- **For dynamic routing, use authentication** (HMAC-SHA for OSPF, a password for BGP) and a maximum-prefix limit, and keep the management link separate from the transit link.
- **Check the live routing table** after every change, and make a test registration.

## Common mistakes

| Symptom | Cause |
|---|---|
| Registration times out; the P-CSCF logs the REGISTER but the phone never gets a reply | No route to the UE pool, or a route via the wrong host |
| Registration works, but there is no audio | The media address isn't routed back from the UPF, or the UE pool is missing from the firewall's UE pools |
| Works for one APN/DNN, not another | Only one pool is routed |
| A gateway "not in any of its subnets" | Use **Gateway is on-link**, or add the right address to the interface |
| (Dynamic) a neighbour stays down | Area, authentication or MTU mismatch (OSPF); wrong AS or password (BGP); the firewall rules are generated, so check the neighbour's side |

## See also

- [Packet core integration](/docs/ims/packet-core-integration): pools, APNs and DNNs, P-CSCF discovery
- [Interfaces and addresses](/docs/network/interfaces-and-addresses)
- [Firewall](/docs/network/firewall): the UE pools set
- [Changes and rollback](/docs/network/changes-and-rollback)
- [Troubleshooting](/docs/operations/troubleshooting#registration-fails)
