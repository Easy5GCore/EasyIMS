# ADR-0023: Dynamic routing (OSPF and BGP) with FRRouting, inside the network transaction engine

> **Owner decisions, 2026-12-11.**
> - **Import:** accept every learned route. The always-on guard still rejects routes that cover management sources, connected subnets or our own prefixes, and max-prefix still applies. This replaces the default-plus-UE-pools preset proposed below.
> - **Forwarding:** host-only routing with IP forwarding off. UE pools are learned and never advertised.
> - **Management link:** it may be the transit link, with a warning in the wizard.
> - **Lab:** reuse 172.16.0.0/24 (two reserved IPs, OSPF area 0.0.0.51, HMAC authentication).
> - **Defaults kept:** FRR from the Ubuntu 26.04 archive; IPv6 in phase R3.

- **Status:** Accepted (owner answers, 2026-12-11). Built 2026-12-12 (R0–R3 and the R4 tooling; see the plan's §15 for what was checked and the deviations). The integration and lab runs on the dev VM passed the same day, except the cases the plan's §15 lists as unverified
- **Date:** 2026-12-11
- **Deciders:** project owner, architect
- **Research** (local notes, not published): `15-l3-routing-ospf-bgp.md`, `09-host-os-networking.md` §A2/A4
- **Plan:** [l3-routing-plan.md](../implementation/l3-routing-plan.md)
- **Amends:** ADR-0010 (FRR joins the transaction engine; networkd drop-in gains `ManageForeignNextHops=no`), ADR-0016 (generated routing-protocol rules)

## Context

The owner wants a Networking module for full L3 routing with OSPF and BGP, and it must be "dead simple": create an L3 transit interface, set the OSPF/BGP parameters, and choose the networks to advertise. Typical uses:
- announce the IMS service addresses (P-CSCF access, media, SBC carrier, Rx/N5) over one or two transit links (*the SBC carrier leg is now the PSTN gateway's trunk address, ADR-0025*);
- learn the packet core's UE pools and a default route instead of hand-made static routes.

Constraints:
- Every setting is in the GUI, with an Advanced raw-edit mode (ADR-0014).
- Nothing unvalidated is applied, and nothing is overwritten silently.
- No hard-coded interface names or addresses.
- The packet core is never controlled (ADR-0008).
- The host network already goes through networkd files plus EasyIMS's confirm-or-rollback transaction engine (ADR-0010) and `table inet easyims` (ADR-0016).
- A routing change must never be able to lock out management.

The appliance is a **host**, not a transit router. It announces its own prefixes and uses learned routes for its own traffic.

## Options considered

| Option | Pros | Cons |
|---|---|---|
| **FRRouting 10.5 (Ubuntu archive)** | In **main** on 26.04 (security support). OSPFv2/v3, BGP, BFD and static routes in one suite. JSON for every status view. `vtysh -C` syntax check and `frr-reload.py` delta apply (hitless when the file is canonical, verified in the lab). Packaged Prometheus exporter. Official containers at the same version for the lab. Familiar CLI | Delta apply needs a renderer that emits FRR's canonical form. `vtysh -C` checks syntax only. Secrets sit in the clear in `frr.conf`. 24.04's archive version (8.4.4) is too old, so it needs FRR's 10.5 stream |
| BIRD 2.18 / 3.2 | Small. Built-in `configure timeout/confirm/undo` rollback | Universe only. Text-only CLI with no JSON. Its rollback duplicates EasyIMS's engine and doesn't cover networkd or nftables. Fewer operators know its filter language |
| GoBGP 3.36 | Go library with a gRPC API | BGP only, no OSPF. Needs FRR/Quagga zebra to install routes, so it adds a daemon rather than replacing one. Universe |
| Static routes only (status quo) | Nothing new | Doesn't meet the request. No failover across two transit links |

## Decision

**Use FRR from the Ubuntu 26.04 archive** (`frr`, `frr-pythontools`, `prometheus-frr-exporter`). On 24.04, use FRR's `frr-10.5` stream, mirrored into the EasyIMS repository. **Model routing as part of the network model** and apply it through the existing network transaction.

1. **Model.** `network.Model` gains an optional `Routing` block: router ID, transit links, OSPF, BGP neighbors, BFD profile, advertised networks, import preset and an Advanced snippet.
   - Absent means EasyIMS runs no routing daemon.
   - The transit interface is an ordinary model interface (ethernet, bond, or a VLAN created in the same change). Its address and MTU stay in networkd.
   - Secrets (BGP passwords, OSPF keys) live in the secret store and are versioned per transaction.
2. **Ownership.**
   - networkd owns links, addresses, connected and static routes (including UE-pool routes and the default gateway).
   - FRR owns learned routes and the discard routes that anchor advertised aggregates.
   - `frr.conf` never configures addresses. The networkd drop-in adds `ManageForeignNextHops=no`.
   - A static route beats a learned one for the same prefix; a "floating" static is an explicit option.
3. **Rendering.**
   - EasyIMS renders all of `/etc/frr/frr.conf` and `/etc/frr/daemons`, plus the exporter defaults bound to `127.0.0.1`.
   - The output is in FRR's canonical `show running-config` form, with `frr defaults traditional` pinned and only non-default values written.
   - Daemons are enabled only when used (bgpd, ospfd, bfdd; ospf6d later).
   - A CI golden test requires an empty `frr-reload.py --test` delta for every fixture.
4. **Safety rails, always rendered.**
   - Export only through prefix-lists: BGP `network` statements plus an outbound route-map with a final deny; OSPF `ip ospf area A ADDR` + `passive ADDR` per selected address. Never unfiltered redistribution.
   - An import preset: default route + configured UE pools by default.
   - A non-removable **guard** that rejects learned prefixes inside or covering:
     - management sources and the admin's address;
     - connected subnets and the host's own advertised prefixes;
     - loopback, link-local, multicast and 0/8.
   - Import is enforced by the BGP inbound route-map, and for OSPF by zebra's `ip protocol ospf route-map`.
   - `maximum-prefix … force restart` with `soft-reconfiguration inbound`.
   - `max-metric router-lsa administrative`.
   - IP forwarding stays off.
5. **Apply.** One network transaction covers networkd, nftables and FRR.
   - **Validation:** model rules, `nft -c`, `vtysh -C -f <staged>`, then `frr-reload.py --test` against the running config. The delta is shown in the review, with disruptive lines labelled ("resets the BGP session with X").
   - **Apply** with `frr-reload.py --reload`. Use `systemctl reload frr` when the daemon set changes, and `enable --now`/`disable --now` when routing is switched on or off.
   - **Re-check** that the delta is now empty.
   - **Confirm or roll back** as today. The boot guard is ordered before `frr.service`, and the pending dialog shows live neighbor states before the admin confirms.
6. **Firewall.**
   - Generated rules: OSPF (protocol 89) on the transit interface from its subnet; BGP TCP 179 from a `bgp_peers` set; BFD UDP 3784/3785, or 4784 for multihop, from neighbors.
   - In scoped mode, explicit drops for everyone else.
   - Advertised addresses are exempt from the internal anti-leak drop, because their exposure class becomes "private".
7. **State and observability.**
   - Allow-listed `vtysh -c 'show … json'` calls through the agent: neighbors, routes advertised, received and accepted, and the RIB.
   - Routing changes run as jobs, with their event logs.
   - FRR logs appear as a "Routing" function in the central logs.
   - `prometheus-frr-exporter` is scraped on loopback, with a Grafana dashboard.
8. **Drift.**
   - A changed `frr.conf` hash, or a non-empty `--test` delta against the file (someone used vtysh), is shown as drift with its diff.
   - Applying over drift requires acknowledgement, and the drift can instead be captured into the Advanced snippet.
   - EasyIMS never runs `write memory`.
9. **Scope.**
   - v1: IPv4 OSPFv2 and BGP (eBGP and iBGP, single-hop or multihop), BFD, MD5 and HMAC-SHA authentication, graceful restart.
   - Next phase: IPv6, with OSPFv3 and MP-BGP IPv6.
   - Not planned: VRFs, route reflection, communities and policy editing beyond the Advanced snippet, and the appliance acting as a transit router (for example re-advertising UE pools with next-hop-self).

## Consequences

- Operators get dynamic routing from a four-step wizard, with the same review, confirm and rollback as any network change. The neighbor, route and RIB views explain why a route is or isn't in use.
- EasyIMS must maintain a canonical FRR renderer and its golden tests for each FRR version it ships. An FRR upgrade that changes normalisation is caught in CI, not in the field.
- The network transaction engine grows a third backend (FRR), next to networkd and nftables, and the boot guard gains an ordering dependency.
- The installer always installs FRR but leaves it disabled until routing is configured.
- `vtysh -C` checks syntax only, so EasyIMS's own validator carries the semantic rules. Some FRR errors appear only at apply time, and those roll the transaction back.
- Secrets are in the clear in `frr.conf` and in running-config, which `frrvty` members can read. Access to that group is part of the hardening checklist.
- **Revisit if:**
  - a canonical-form change makes hitless reloads unreliable;
  - FRR in the archive falls too far behind security fixes;
  - the owner wants the appliance to forward traffic or use VRFs;
  - BIRD gains JSON output and the rollback engine is reworked.

## Update (2026-12-15)

A BGP neighbor can now have its own import policy, with the same presets, reject list and "Never learn the UE pools" switch as the host's. Such a neighbor gets its own prefix-lists and route-map (`EASYIMS-IN-<address>`) behind the shared guard; without one, the neighbor keeps the host's policy, as OSPF does. This adds a third way to reach the UE pools, next to static routes and learning them where the routers already carry them: a direct BGP session in which the packet core announces only its pools to EasyIMS (neighbor policy "UE pools only"), while the host's policy keeps "Never learn the UE pools" on so OSPF never brings them in, for example when other cores use the same pool subnets. The pool routes stay "Learned, static fallback". The decision is otherwise unchanged: EasyIMS never announces or re-announces the UE pools and never forwards traffic. See the worked example in [Dynamic routing](../../web/src/docs/network/dynamic-routing.md).
