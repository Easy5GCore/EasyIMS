---
title: Dynamic routing
summary: Announce EasyIMS's service addresses and learn the UE pools and a default route with OSPF and BGP (FRR), behind an always-on import guard, with review, confirm and rollback.
order: 6
routes: [/network]
tags: [OSPF, OSPFv3, BGP, FRR, BFD, transit, advertise, import, guard, max-prefix, ASN, router ID, HMAC, MD5, drift, vtysh, frr.conf, easyimsctl]
---

Dynamic routing lets the EasyIMS host take part in your network's routing: it **announces** its own service addresses (the P-CSCF, media, trunk and Rx/N5 addresses) to your routers, and **learns** routes from them, typically the packet core's UE pools and a default route. It is set up on the **Dynamic routing** section of the [Network page](/network?tab=routing). For static routes and the UE pool card, see [Routing](/docs/network/routing).

## Concepts

### When to use it

Static routes are enough for most installations: one packet core, one or two UE pools, one gateway. Dynamic routing is worth it when:

- the network already runs OSPF or BGP, and the IMS addresses should appear in it without static routes on every router;
- the UE pools change, or there are several packet cores, and the routers already know the pools;
- there are two transit links or two routers, and traffic should fail over between them in under a second (with BFD);
- the packet core should announce its UE pools to EasyIMS alone, for example because other cores use the same pool subnets: a direct BGP session carries them while OSPF keeps rejecting them (see [BGP from the packet core for the UE pools only](#bgp-from-the-packet-core-for-the-ue-pools-only)).

### OSPF, BGP and BFD

- **OSPF** (OSPFv2 for IPv4, RFC 2328; OSPFv3 for IPv6, RFC 5340) is an interior protocol: routers on a shared link find each other with multicast hellos, form **adjacencies**, and flood their links to each other. It suits a router in your own network. Both ends of a link must agree on the **area**, the **link type**, the hello and dead **timers**, the **authentication** and the **MTU**.
- **BGP** (RFC 4271) runs sessions to configured **neighbors** over TCP port 179. Each side has an **AS number**; the same AS on both ends is iBGP, different ones eBGP. It suits a provider edge, a data-centre fabric or a core router that expects explicit sessions.
- **BFD** (RFC 5880) is a light hello between neighbors, every 300 ms by default. It tells OSPF and BGP that a neighbor is gone in under a second, instead of waiting for the dead interval (40 s) or the BGP hold time (180 s).

### A host, not a router

EasyIMS takes part in routing as a **host**: it announces only its own addresses and uses learned routes for its own traffic. It never forwards traffic for others (IP forwarding stays off), its OSPF router advertisements carry maximum metric so no neighbor computes a path through it, and it never re-announces anything it learned, the UE pools included.

## How EasyIMS does it

EasyIMS runs **FRRouting** (FRR 10.5 from the Ubuntu archive). The installer puts it on the host and leaves it stopped; it starts when you set up routing and stops when you turn routing off. EasyIMS writes all of FRR's configuration (`/etc/frr/frr.conf` and `/etc/frr/daemons`) from the settings on the section, and starts only the daemons it needs: `zebra` and `staticd`, plus `ospfd`, `ospf6d`, `bgpd` and `bfdd` as configured.

### One change, one review, one rollback

Routing settings are part of the host network model, like interfaces and the firewall. **Review and apply** works as for any network change (see [Changes and rollback](/docs/network/changes-and-rollback)):

1. EasyIMS validates the settings and renders `frr.conf`. FRR itself checks the file (`vtysh -C`), and `frr-reload.py --test` computes what would change in the running configuration.
2. The review shows the `frr.conf` diff with secrets masked, and the routing impact: each change is labelled **hitless**, **resets a BGP session** or **drops an OSPF adjacency until both ends match**. Starting or stopping a protocol daemon restarts FRR, which drops every session; the review says so.
3. The change applies with a confirmation deadline. The pending panel shows the neighbors coming up live. Press **Keep** once they are up; otherwise the whole change, `frr.conf` included, is reverted at the deadline. If the host reboots inside the window, the boot guard restores the previous files before FRR starts.
4. After applying, EasyIMS checks that FRR's running configuration now matches the file exactly. A leftover difference in EasyIMS's own lines reverts the change at once; one in the Advanced snippet is shown as a warning.

The change is recorded as a **network.apply** job with each step's output, and in the History section.

### What is announced

Only the prefixes you list under **Advertised networks** are announced, through a prefix list; nothing is redistributed unfiltered. Each prefix is announced over OSPF, BGP or both:

- **Service address**: an address on an interface, usually a `/32` on a dummy interface such as `ims0` that the P-CSCF or media are bound to (see [Service addresses](/docs/network/service-addresses));
- **Interface subnet**: a connected subnet;
- **Custom**: anything else, such as an aggregate. A custom prefix that no interface covers needs **Anchor**: a discard route that makes the prefix exist to announce. Traffic to the parts of it that no more specific route covers is dropped.

Loopback addresses, the management subnet and the UE pools can't be announced. A service address that becomes routed is reachable from beyond the neighbors; the review reminds you to check the firewall's sources for the services on it.

### What is learned: the guard

By default EasyIMS accepts **everything** the neighbors send, except what the always-on **import guard** rejects:

- routes to the management sources (Firewall section) and to your own browser's address at the time of the change, and every route that covers them, down to a `/1`;
- this host's connected subnets and its own announced prefixes, and every route that covers them;
- loopback, link-local, multicast, `0.0.0.0/8` and their IPv6 equivalents.

The guard comes first in the import policy, so neither the import setting nor the Advanced snippet can weaken it. After the guard, and before what you choose to learn, come two optional rejections of your own: **Never learn the UE pools** refuses any route equal to or inside a UE pool (for when the packet core also announces its pools over OSPF or BGP and the static routes to it should stay in use), and **Also never accept** lists further prefixes, written like the custom list (`192.0.2.0/24 le 32`). Validation refuses the UE pool switch with no UE pool declared or with a choice that accepts the pools, a pool set to be learned that no import policy accepts, and **Prefer a learned default** when the default route is rejected. A **max-prefix** limit per BGP neighbor (1,000 by default, counting filtered routes) stops a neighbor from flooding the host: the session drops and retries after 15 minutes.

### A neighbor's own import policy

A BGP neighbor can have **its own import policy** (neighbor dialog, **Its own import policy**). Routes from that neighbor then go through it instead of the host's, while OSPF and the other neighbors keep the host's. It offers the same choices, **Never learn the UE pools** and **Also never accept** included, and the guard applies either way. The neighbor list marks such a neighbor with what it accepts, and its **Received** view explains a filtered route with its own lists.

The usual case is a packet core that announces its UE pools to EasyIMS alone. When other cores in the network use the same pool subnets, the pools must stay out of OSPF, so the host's policy keeps **Never learn the UE pools** on. A direct BGP session with the core then carries the pools, and that neighbor's own policy is **UE pools only**. Nothing else in the network learns them. A pool set to be learned needs at least one way in: the host's policy (for OSPF) or a neighbor's own.

### Static routes stay primary

A static route beats a learned route for the same prefix. In particular, the static default gateway stays in use and a learned default route only takes over if that gateway's link goes down. To prefer a learned default, turn on **Prefer a learned default**: the static default becomes a floating route (distance 250) that applies only while no default is learned. The review warns that this changes the path to your browser if you reach the host through the default route.

UE pool routes have a **Route source** (Routes section, UE pool dialog):

| Source | Meaning |
|---|---|
| **Static** | The default: a static route to the packet core host |
| **Learned (OSPF/BGP)** | No static route; the pool must be learned. The import policy must accept it |
| **Learned, static fallback** | A learned route wins; the static route (distance 250) is used while none is learned |

The UE pool card shows each pool's live next hop and where it comes from.

### Firewall rules

The firewall opens exactly what routing needs, generated from the settings: OSPF (IP protocol 89) on the transit interfaces, BGP (TCP 179) from the configured neighbors only, and BFD (UDP 3784, 3785 and 4784) from the neighbors. Turning routing off removes them.

### Secrets

OSPF keys and BGP passwords are kept in the secret store, never in the network model. The GUI shows only whether one is **stored**; `frr.conf` as shown in the GUI, the history and the logs has a placeholder instead. A new key or password is held as pending until the change is kept, and discarded if it is reverted. **Rotate** on a link or neighbor (also linked from the [Secrets page](/secrets)) generates or takes a new value; change it on the router within the confirmation window.

### Drift: changes made outside EasyIMS

EasyIMS compares what is running with what it applied, and shows a banner when:

- `frr.conf` was edited, or someone ran `write` in `vtysh`;
- FRR's running configuration differs from the file (someone changed it in `vtysh` without saving).

It never fixes drift by itself. The banner shows the difference and offers two ways forward, both through the normal review: **Re-apply** EasyIMS's configuration (the review says what is discarded), or **Capture into Advanced**, which copies the extra lines into the Advanced snippet as a draft (lines with secrets and removals are left out and listed).

## The setup wizard

**Set up dynamic routing** opens a wizard with four steps and a review. Every value can be changed later on the section.

### 1. Transit link

The interface that faces the router: an ethernet, bond or VLAN interface with a static IPv4 address. Add a VLAN on the Interfaces section first if you need one; a dedicated transit VLAN with a `/30` or `/31` is the usual choice. The wizard shows the interface's address, whether it is a point-to-point or shared segment, and its MTU (OSPF needs the same MTU on both ends). On a `/30` or `/31` it suggests the neighbor's address and a point-to-point link.

> [!WARNING]
> If the interface carries your management session (it holds the default gateway or the address you are connected to), the wizard says so. It is allowed: learned routes can never replace the path to the management sources, and a mistake is reverted at the deadline. A separate transit link or VLAN is still recommended.

### 2. Routing

| Setting | What it does | Default |
|---|---|---|
| **Router ID** | An IPv4 address that names this router in OSPF and BGP | Empty: picked when routing is first applied (an announced /32 service address first, else the transit address) and kept from then on, because a new router ID resets every session |
| **OSPF** on, then per transit: **Area** | The area of the link, dotted quad or number | `0.0.0.0` (the backbone) |
| **Link type** | **Point-to-point** (one router on the link) or **Broadcast** (a shared segment with a DR election) | From the prefix length |
| **Authentication** | **HMAC-SHA-256** (recommended), HMAC-SHA-1/-384/-512 (key chains), **MD5** or none | HMAC-SHA-256 |
| **Key ID** and **key** | The same ID and key on both ends; **Generate** makes a random key | ID 1 |
| Advanced: **Cost**, **Hello interval**, **Dead interval**, **BFD**, **Ignore MTU** | Link cost (empty: from the link speed), hello 10 s, dead 40 s, BFD on the adjacency | BFD on |
| Advanced, broadcast links only: **Priority** | The router priority in the DR election, 0–255. 0 keeps EasyIMS from ever becoming the DR or BDR, so the segment's routers keep those roles when EasyIMS restarts. At least one router on the segment needs a priority above 0 | 0 |
| **BGP** on: **Local AS** | This host's AS number: a private one is 64512–65534 or 4200000000–4294967294 | |
| per neighbor: **Neighbor address**, **Remote AS**, **Description** | The router's address on the transit and its AS. The same AS as the local one makes it iBGP | |
| **Authentication**, **Password** | None or a TCP-MD5 password (RFC 2385), the same on both ends | None |
| Advanced: **Keepalive**, **Hold time** | Seconds | FRR's 60 and 180 |
| Advanced: **BFD**, **BFD strict** | Fast failure detection; strict keeps the session down until BFD is up | |
| Advanced: **eBGP multihop TTL**, **Update source** | For a neighbor that is not on a transit link: how many hops away, and the local address the session comes from | |
| Advanced: **Max prefixes**, **When exceeded**, **Retry after** | The limit, **restart** (drop and retry) or **warning only**, and the retry time | 1,000, restart, 15 min |
| Advanced: **Shut down** | Keep the configuration but bring the session down | Off |

### 3. Advertise

What to announce: the host's service addresses and subnets are listed with what uses them; tick each one and choose **Announce over** OSPF, BGP or both. Add a custom prefix (with **Anchor** when nothing covers it) under **Custom prefixes**.

### 4. Learn

**What to learn**:

| Choice | Accepts |
|---|---|
| **Everything** (default) | Everything the guard and max-prefix allow |
| **Default route and UE pools** | A default route and the UE pools configured on the Routes section |
| **Default route only** | |
| **UE pools only** | |
| **Nothing (only announce)** | |
| **Custom list** | Prefixes you list, each optionally with `le N` or `ge N` |

The step lists what the guard always rejects, in plain words, and has **Never learn the UE pools**, **Also never accept** (one prefix per line) and **Prefer a learned default**.

### Review and apply

A one-line summary of the setup and anything still missing. **Review and apply** opens the normal network review.

## After setup: the section

| Card | What it shows |
|---|---|
| Status strip | FRR running or not, the router ID, the local AS, the OSPF areas, neighbors up, and a link to the **IMS: Dynamic routing** dashboard in Grafana |
| **Neighbors** | Every OSPF adjacency, BGP session and BFD session, live: state, uptime, prefixes received / accepted / sent, BFD, and the last problem with a hint. Click a BGP neighbor for its routes |
| **Links and neighbors** | The transits and BGP neighbors with **Rotate**, **Edit** and **Remove**; **Settings** (router ID, OSPF and BGP on or off, graceful restart, BFD timers), **Transit**, **BGP neighbor** |
| **Advertised networks** | What is announced, over which protocols, and to how many neighbors |
| **What this host learns** | The import choice, what is never accepted, the default route behaviour and each UE pool's source |
| **Learned routes** | FRR's route table (all, BGP or OSPF) with whether each route is used and why not, for example "a BGP route wins (distance 20 against 110)" or "filtered by the import policy"; and the OSPF database view |
| **Events** | Neighbor state changes since the API started. FRR's own log lines are under Logs, **Dynamic routing** |
| **FRR configuration** | The files EasyIMS writes (secrets masked), the file as applied, the running delta and the exporter settings; the **Advanced snippet** editor |
| **Turn dynamic routing off** | A normal change: FRR stops, learned routes are withdrawn, the routing firewall rules go. Keys and passwords stay in the secret store |

### Hints on OSPF neighbors

The **Last problem** column explains a neighbor that is not **Full**. **ExStart** or **Exchange** is almost always an MTU mismatch: the hint names this host's interface MTU, and **Ping at <size>** (needs permission to change the network) sends three pings with the don't-fragment bit to the neighbor at that size, through the agent. "Answered" means the link carries that size; "don't fit" gives the smaller MTU the path reported; silence means ICMP is filtered or the router drops oversized packets quietly, so try 1500 as well. **Init** means hellos arrive only one way (area, timers, authentication, or a filter on OSPF). **2-Way** with another router that is not the DR is **normal** on a broadcast network: only the DR and BDR form full adjacencies with everyone.

### A BGP neighbor's routes

The neighbor dialog has three views: **Advertised** (what this host sends), **Received** (everything the neighbor sent, filtered routes marked with the reason, such as the guard or an AS-path loop) and **Accepted**. **Soft refresh in** asks the neighbor to send its routes again; **Soft refresh out** sends this host's routes again. Neither resets the session.

### The Advanced snippet

FRR lines EasyIMS has no setting for (for example a route-map or a BGP neighbor option) can be added in Advanced mode. They are appended after EasyIMS's lines and checked by FRR in the review. Lines that set addresses, link settings, forwarding, the hostname, passwords or keys, or that save the running configuration, are refused: passwords and keys belong in the link and neighbor settings, where they are kept in the secret store. Lines that could weaken the guard or make the host announce more are refused too: anything naming EasyIMS's own route-maps, prefix-lists, key chains or BFD profile (`EASYIMS-...`), a neighbor's `route-map`, `default-originate` or `maximum-prefix`, `ip protocol ... route-map`, `redistribute`, `default-information`, `aggregate-address`, BGP `network` statements and `max-metric`.

## Worked examples

### OSPF to a core router

A core router at `192.0.2.1` on VLAN 40, area `0.0.0.10`, with HMAC-SHA-256 key ID 1. The P-CSCF and media use `198.51.100.10/32` on the dummy interface `ims0`.

1. Interfaces section: add VLAN 40 with `192.0.2.2/30`; apply and keep.
2. Dynamic routing, **Set up dynamic routing**. Transit link: the VLAN. The wizard suggests point-to-point.
3. Routing: OSPF on, area `0.0.0.10`, HMAC-SHA-256, key ID 1, **Generate** a key and set the same on the router.
4. Advertise: tick `198.51.100.10/32` on `ims0`, over OSPF.
5. Learn: **Everything**.
6. Review and apply. In the pending panel, wait for the OSPF neighbor to reach **Full**, then **Keep**.

On the router (FRR or similar syntax):

```sh
interface vlan40
 ip ospf area 0.0.0.10
 ip ospf network point-to-point
 ip ospf authentication key-chain IMS
key chain IMS
 key 1
  key-string <the same key>
  cryptographic-algorithm hmac-sha-256
```

### BGP to a provider edge

A PE at `203.0.113.1` in AS 64500, this host `203.0.113.2/31` in AS 64512, with a TCP-MD5 password, announcing `198.51.100.10/32` and learning a default route and the UE pools.

1. Transit link: the interface with `203.0.113.2/31`.
2. Routing: BGP on, local AS `64512`; neighbor `203.0.113.1`, remote AS `64500`, authentication MD5 with the agreed password. Leave max prefixes at 1,000.
3. Advertise: `198.51.100.10/32` over BGP.
4. Learn: **Default route and UE pools** (or **Everything**). The static default gateway stays primary unless you tick **Prefer a learned default**.
5. Review and apply; **Keep** once the neighbor is **Established** and the received and accepted counts look right.

### BGP from the packet core for the UE pools only

The core at `192.0.2.1` in AS 64513 and this host at `192.0.2.2` share a transit, where both already run OSPF for their service addresses. Other cores announce the same pool subnets into OSPF.

1. On the core (FRR): a BGP session to `192.0.2.2`, AS 64512, with BFD. Announce only the pools, from the core's connected routes on its tunnel interface (`network 10.45.0.0/24` and `network 10.46.0.0/24`), with an outbound route-map that permits only them and an inbound one that denies everything. On FRR 10.5, also give the neighbor explicit timers (`timers 60 180`): without them a BFD Down starts the 180-second hold timer instead of dropping the session.
2. Routing (General settings): BGP on, local AS `64512`. Turning BGP on restarts FRR once, so OSPF re-forms (about 15 seconds).
3. Neighbor `192.0.2.1`, remote AS `64513`, BFD on, **Its own import policy** on with **UE pools only**. A max-prefix of 100 is plenty.
4. What this host learns: keep **Never learn the UE pools** on, so OSPF never brings the pools in.
5. Routes section: each UE pool's **Route source** **Learned, static fallback**, so the static route to the core takes over while the session is down.
6. Review and apply. Once the neighbor is **Established** with 2 routes accepted and the UE pool card shows them learned over BGP, click **Keep**.

### A high-availability core (active/standby pair)

A packet core run as an active/standby pair has two nodes, each with its own loopback address, and a floating UPF address that lives on whichever node is active. Only the active node announces the UE pools.

1. Peer with **both** nodes' loopbacks: one BGP neighbor per node (for example `192.0.2.11` and `192.0.2.12`, both AS 64513), with the same settings. The standby's session stays up but receives no pools until it takes over.
2. On each UE pool route, set **Route source** to **Learned, static fallback**, use the floating UPF address (for example `198.51.100.10`) as the gateway and turn on **Resolve the gateway through routing**. The address is not on a subnet of this host: FRR resolves it through the routing table (learned over OSPF as a /32), so the fallback follows it to whichever node is active. No on-link, metric or table applies.
3. Review and apply. The review warns that FRR holds this fallback: while FRR is stopped or restarting, the pool has no fallback route.

When an EasyOpen5GS core is linked, **Packet core**, **Core UE pool routes** proposes both neighbors and the fallbacks for you; review them on the Network page like any other change.

## Recovery

If a routing change locks you out, wait: an unconfirmed change reverts at its deadline. If routing that was already kept is the problem, turn it off from a console on the host:

```sh
sudo easyimsctl routing disable
```

It stops and disables FRR, removes the routing firewall rules, puts FRR's package files back, and turns routing off in the saved network settings (recorded in the History section and the audit log). Learned UE pools become static routes to their packet core host again at the next network change. It refuses while another network change waits for confirmation.

## Best practices

- **Use a dedicated transit VLAN** with a `/30` or `/31`, not the management link.
- **Always authenticate**: HMAC-SHA-256 for OSPF, a password for BGP. Rotate them like any other secret.
- **Keep a max-prefix limit.** A host needs a default route and a few pools; 1,000 is generous.
- **Announce `/32` service addresses on a dummy interface**, so the services stay reachable over any transit that is up.
- **Turn on BFD** when there are two paths, so failover takes under a second.
- **Watch the Received view** after the first apply: filtered routes show what the guard or the policy rejected, and why.
- **Don't edit `frr.conf` or use `vtysh` to configure.** Use the section or the Advanced snippet; drift is shown, never kept silently.

## Common mistakes

| Symptom | Cause |
|---|---|
| OSPF neighbor stuck in **Init** or never seen | Area, link type, hello/dead timers or authentication differ between the ends, or the key ID differs |
| On a broadcast link every neighbor stays in **2-Way** and none reaches **Full** | No router on the segment has a priority above 0, so there is no DR. Give the router a priority of 1 or more, or raise EasyIMS's **Priority** |
| OSPF stuck in **ExStart** or **Exchange** | The MTU differs between the two ends (for example 9000 here and 1500 on the router's VLAN interface); fix the MTU (or, as a last resort, **Ignore MTU**). The Neighbors card shows this host's MTU on that interface and offers **Ping at <size>**: three don't-fragment pings to the neighbor at this host's MTU and at 1500 tell you which size the link carries |
| BGP in **Active** or **Connect** | No TCP session to port 179: wrong neighbor address or password (a TCP-MD5 mismatch drops the connection silently, so FRR can't name it), the router isn't configured for this host, or a firewall in between |
| BGP drops with "Reached received prefix count" | The neighbor sent more routes than max prefixes; raise the limit or filter on the router. It retries after the retry time |
| BGP up but **0 accepted** | The import choice doesn't match what the neighbor sends, or the guard rejects it (see Received) |
| A learned default isn't used | Expected: the static default gateway stays primary unless **Prefer a learned default** is on |
| A UE pool, or part of it, is reached through a router instead of the packet core host | The packet core or a router announces the pool, and **Everything** learns it. Turn on **Never learn the UE pools** so only the static pool routes are used |
| The routers don't see an advertised prefix | It isn't ticked for that protocol, or a custom prefix has no covering route (tick **Anchor**) |
| A drift banner after someone used `vtysh` | Re-apply EasyIMS's configuration, or capture the lines into Advanced |

## See also

- [Routing](/docs/network/routing): UE pool routes, static routes and the live routing table
- [Service addresses](/docs/network/service-addresses): dummy interfaces and `/32` service addresses
- [Firewall](/docs/network/firewall): management sources and the generated rules
- [Changes and rollback](/docs/network/changes-and-rollback): the confirmation window and the boot guard
- [Logs](/docs/operations/logs) and [Observability](/docs/operations/observability): FRR's logs and the routing dashboard
