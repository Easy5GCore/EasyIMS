---
title: Firewall
summary: EasyIMS's nftables firewall, its appliance and scoped modes, the management, UE, core and carrier address sets, generated service rules and custom rules.
order: 3
routes: [/network]
tags: [firewall, nftables, nft, appliance mode, scoped mode, management sources, UE pools, core peers, carriers, allow-list, exposure, SSH, ping, drop log, ufw, firewalld]
---

EasyIMS generates the host firewall from what it runs. Every service it exposes gets an allow rule limited to the kind of peer that should reach it, and in the default mode everything else is dropped. You decide who belongs to each kind of peer.

## Concepts

An IMS core has several audiences with different trust. Phones should reach the P-CSCF and media ports but nothing else. The packet core should reach the Rx or N5 port. Carriers should reach the trunk's SIP port. Administrators should reach the web UI and SSH. And the internal components (the I-CSCF, S-CSCF, HSS) should be reachable by nobody outside the host.

The firewall expresses this with **address sets**, one per audience, and **service rules** that say "this port, from this set". When a service moves or a carrier is added, the rules follow automatically.

## How EasyIMS does it

- **Its own table.** The rules live in an nftables table of their own, `inet easyims`, loaded by `easyims-firewall.service` from `/etc/easyims/firewall.nft`. EasyIMS never flushes the whole ruleset, so rtpengine's own nftables rules and anything else on the host keep working.
- **Priority.** The input chain runs just before the standard filter priority. A drop in it is final. An accept is not final across tables, so rtpengine's kernel media forwarding still applies its own rules.
- **Base rules**, always: established and related traffic, loopback, invalid packets dropped, the ICMP and ICMPv6 messages IPv4 and IPv6 need to work (including IPv6 neighbour discovery), and DHCP client replies.
- **Service rules**, generated from the services' addresses and ports (see [Service addresses](/docs/network/service-addresses)) and shown read-only on the Firewall section with their service, protocol, ports, address and allowed sources. Loopback-only services get no rule; loopback traffic is always allowed and can't come from outside.
- **Applied like any network change.** Firewall edits go through the same review, apply and confirm-or-revert flow, so a rule that blocks your own browser is undone automatically (see [Changes and rollback](/docs/network/changes-and-rollback)). When an IMS deployment changes the services (for example DNS answering on a new address), EasyIMS refreshes the generated rules at once, keeping your management and SSH rules as confirmed.
- **Carrier addresses** come from the PSTN carriers: each enabled carrier's hosts (names resolved when the ruleset is built) and extra source addresses form the `@carriers` set. You don't edit it on the Firewall section.

![Network zones and firewall sets](img/network-zones.svg "Each kind of peer reaches only its own services, through its address set")

## Firewall settings

Network page, **Firewall** section.

### Mode

| Mode | What it does | When to use it |
|---|---|---|
| **Appliance** (default) | Everything is dropped unless a rule allows it | A dedicated IMS host. Recommended |
| **Scoped** | Only EasyIMS's own ports are restricted to their sources; other ports are left as they are | A host that also runs other services you firewall some other way |
| **Off** | EasyIMS loads no rules | Only behind a separate firewall that does the same job |

The card shows whether the ruleset is loaded. If ufw or firewalld is active, a warning says so: packets must pass both rule sets, so disable the other tool.

### General

| Setting | What it does | Default |
|---|---|---|
| **SSH port** | The SSH port allowed from the management sources | `22`. `0` blocks SSH |
| **Answer ping** | Answers ICMP echo, rate-limited to 20 per second | On |
| **Log dropped packets** | Logs dropped packets (5 per second at most) with the prefix `easyims-drop:`. Appliance mode only | Off |

Dropped-packet logs appear in the central logs under the **Firewall** function. See [Logs](/docs/operations/logs).

### Address sets

| Set | Who it is | Used for | Empty means |
|---|---|---|---|
| **Management sources** (`@mgmt`) | Administrators' networks, such as `192.0.2.0/24` | Web UI and SSH | Anywhere |
| **UE pools** (`@ue`) | Phones' address pools, such as `10.45.0.0/16` | P-CSCF SIP, IPsec and media; Ut (XCAP) when MMTel's Ut is on | Anywhere |
| **Core peers** (`@core`) | PCRF, SCP or PCF and other packet-core hosts | Rx and N5 | Anywhere. The Rx and N5 peers from IMS setup are added automatically (shown as "Added from IMS setup") |
| **Carriers** (`@carriers`) | Filled from the PSTN carriers | Each trunk's SIP port | **Nobody**. A trunk port is never open to everyone |

Under **UE pools**, **Use the UE pool routes** copies the pools you route to the packet core (see [Routing](/docs/network/routing)) into the set.

Entries are addresses or CIDRs, IPv4 or IPv6.

### Custom rules

Checked after the service rules, in the order listed.

| Setting | What it does |
|---|---|
| **Action** | Accept or drop |
| **Protocol** | TCP, UDP, TCP and UDP, SCTP, ICMP, or any |
| **Ports** | Such as `161`, `8000-8100`, `80,443`; empty for all |
| **Incoming interface** | Limit the rule to one interface; empty for any |
| **From** | Addresses or CIDRs, or `@mgmt`, `@ue`, `@core`; empty for anywhere |
| **Description** | Shown in the ruleset as the rule's comment |

### Exposure and ruleset

- **Exposure** lists every port a program on the host listens on, the service it belongs to, and whether it is reachable under the rules in force. Check it after every change.
- **Ruleset in force** shows the nftables ruleset as loaded.

## Best practices

- **Use appliance mode** on a dedicated host.
- **Always fill in Management sources.** Empty means the web UI and SSH are open to anyone who can route to the host. Never let carriers or the UE pools reach management.
- **Fill in UE pools and Core peers.** An empty UE pool set means anyone who can reach the P-CSCF address can send it SIP. Use **Use the UE pool routes** to keep them in step.
- **Keep carriers allow-listed.** List every carrier signalling address under the carrier's hosts or extra source addresses. A trunk port is closed to everyone else, which blocks most SIP scanning and toll-fraud attempts.
- **Avoid broad custom accepts.** A custom rule that accepts a port from anywhere bypasses the sets. Scope it with **From** and **Incoming interface**.
- **Turn on Log dropped packets** while you bring up a new peer, then off again.
- **Don't run ufw or firewalld alongside.** Two rule sets make failures hard to diagnose.

## Common mistakes

| Mistake | Effect |
|---|---|
| Management sources that don't include your own address | The review warns that the firewall will block the page; without a confirm the change is reverted |
| Changing the SSH port to 0 without another way in | SSH is blocked. The web UI still works from the management sources |
| A carrier sending from an unlisted address | Its calls are dropped silently. Add it to the carrier's **Extra source addresses** |
| A carrier host name that no longer resolves | It is left out of `@carriers` at the next rebuild; that carrier's calls are dropped |
| UE pools set, but missing a new DNN/APN pool | Phones on the new pool can't register |

## See also

- [Service addresses](/docs/network/service-addresses)
- [Changes and rollback](/docs/network/changes-and-rollback)
- [Carriers](/docs/pstn/carriers): carrier hosts and extra source addresses
- [Security best practices](/docs/operations/security-best-practices)
