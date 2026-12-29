---
title: Routing
summary: Routing the packet core's UE pools to the IMS, static routes, the live routing table, and where dynamic routing fits.
order: 5
routes: [/network]
tags: [routing, UE pool, static route, default route, metric, on-link, routing table, route source, floating route]
---

The IMS must be able to reach the phones, and the phones must be able to reach the IMS. Phones get their addresses from the packet core, so the host needs a route to every UE address pool. This page covers that, ordinary static routes, and the live routing table; [Dynamic routing](/docs/network/dynamic-routing) covers OSPF and BGP.

![Routing: UE pool routes, and OSPF or BGP neighbours](img/network-routing.svg "Static UE pool routes on top; dynamic routing over a transit link below")

## Concepts

### UE pools live on the packet core

When a phone attaches and opens its IMS PDN connection (LTE) or PDU session (5G), the packet core's SMF assigns it an address from a **UE pool** for that APN or DNN, such as `10.45.0.0/16`. Packets to that address must be sent to the UPF (or PGW), which tunnels them over GTP to the phone. Nothing on the IMS side knows that unless a route says so.

So for every pool whose phones use IMS, the EasyIMS host needs a route: **the pool, via the packet core host that owns it**. And the packet core's network must route the P-CSCF and media addresses back to EasyIMS. If the UPF and EasyIMS share a subnet, that is automatic; otherwise the packet core host or the router between them needs a route.

Without the pool route, the first REGISTER may even arrive, but the reply goes out the default route and is lost. Typical symptoms are registrations that time out and calls with no audio.

### Static and dynamic routing

Static routes are simple and predictable, and enough for most installations: one packet core, one or two pools. Dynamic routing lets the host learn the UE pools and a default route from routers and announce its service addresses, with failover across two links. It is worth it when the network already runs OSPF or BGP, when there are two transit links, or when pools change often.

## How EasyIMS does it

Routes are part of the host network model, written as systemd-networkd files and applied through the [confirm-or-rollback transaction](/docs/network/changes-and-rollback). The **Routes** section on the Network page has three cards.

### UE pool routing

"Phones get their addresses from the packet core: each UE pool lives on the Open5GS host (its UPF/PGW). Route every pool to that host so the IMS can reach the phones."

| Setting | What it does |
|---|---|
| **UE pool** | The pool in CIDR form, such as `10.45.0.0/16`. In Open5GS it is the session subnet of the SMF and UPF |
| **Packet core host** | The address of the Open5GS host (UPF or PGW) that owns the pool, reachable from this host |
| **Interface** | Shown when no interface is on that host's subnet: pick the one to send through, and the route is marked on-link |
| **Route source** | **Static** (the default), **Learned (OSPF/BGP)**, or **Learned, static fallback** (a learned route wins; this static route, at distance 250, is used while none is learned). The learned choices need [dynamic routing](/docs/network/dynamic-routing) |
| **Description** | Free text |

The card shows each pool's **live next hop** and whether it is static or learned right now. Pool routes are marked as such, and the firewall's **UE pools** set can be filled from them in one click (see [Firewall](/docs/network/firewall)).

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

EasyIMS can also learn the UE pools and a default route over OSPF or BGP, and announce its own service addresses, with FRR. It stays a host: it never forwards traffic for others, never re-announces what it learns, and an always-on guard rejects any learned route toward the management network, the host's subnets or its own prefixes. Static routes stay primary unless you choose otherwise. Set it up on the **Dynamic routing** section; [Dynamic routing](/docs/network/dynamic-routing) explains every setting.

The host can reach each UE pool in one of three ways: a static route via the packet core (the default); a route learned over OSPF or BGP where your routers already carry the pools; or a direct BGP session in which the packet core announces only its pools to EasyIMS while OSPF keeps rejecting them, for when other cores use the same pool subnets (see [BGP from the packet core for the UE pools only](/docs/network/dynamic-routing#bgp-from-the-packet-core-for-the-ue-pools-only)). For the learned ways, set the pool's **Route source**; with **Learned, static fallback** the static route is used while nothing is learned.

## Best practices

- **Add a UE pool route for every pool whose phones use IMS**, including pools for every IMS APN or DNN and every packet core.
- **Make the return path work too.** Check that the packet core host, or the router in between, routes the P-CSCF and media addresses to EasyIMS.
- **Don't send the pools via the default gateway** unless the default gateway really routes them to the UPF; an explicit pool route is easier to read and to debug.
- **Use metrics, not duplicate routes**, when you have a primary and a backup path.
- **For dynamic routing, use authentication** (HMAC-SHA-256 for OSPF, a password for BGP) and a maximum-prefix limit, and keep the management link separate from the transit link.
- **Check the live routing table** after every change, and make a test registration.

## Common mistakes

| Symptom | Cause |
|---|---|
| Registration times out; the P-CSCF logs the REGISTER but the phone never gets a reply | No route to the UE pool, or a route via the wrong host |
| Registration works, but there is no audio | The media address isn't routed back from the UPF, or the UE pool is missing from the firewall's UE pools |
| Works for one APN/DNN, not another | Only one pool is routed |
| A gateway "not in any of its subnets" | Use **Gateway is on-link**, or add the right address to the interface |
| (Dynamic) a neighbor stays down | See [Dynamic routing: common mistakes](/docs/network/dynamic-routing#common-mistakes) |

## See also

- [Packet core integration](/docs/ims/packet-core-integration): pools, APNs and DNNs, P-CSCF discovery
- [Interfaces and addresses](/docs/network/interfaces-and-addresses)
- [Firewall](/docs/network/firewall): the UE pools set
- [Changes and rollback](/docs/network/changes-and-rollback)
- [Dynamic routing](/docs/network/dynamic-routing): OSPF, BGP and BFD with FRR
- [Troubleshooting](/docs/operations/troubleshooting#registration-fails)
