---
title: High availability
summary: An active/standby pair of EasyIMS nodes, how each node decides from its own OSPF database so two nodes never serve the same addresses (no fencing), the High availability page (overview with the linked packet core's BGP sessions, actions, pairing, settings, events), the standby's file sync, pairing from the web UI, replacing a node, dissolving and the alerts.
order: 7.8
routes: [/ha]
tags: [ha, high availability, file sync, packet core, bgp sessions, pair, active, standby, failover, switchover, split brain, fencing, ospf, upstream router, floating cost, term, data term, maintenance, watchdog, softdog, egress guard, nftables, alerts, pairing, join code, fingerprint, re-seed, dissolve, replace, leave, transit bfd]
---

A pair is two EasyIMS hosts: the **active** node runs the IMS and holds its service
addresses (the floating /32s of the IMS services); the **standby** keeps the replicated
configuration and data, with its services stopped. If the active node fails, or you switch over,
the standby takes over; calls in progress end and phones register again. A pair needs a routed
(L3) installation.

## Concepts

The floating /32 set comes from the replicated network model. Files the database replication
does not carry (the SMS and MMS stores, Asterisk's databases, voicemail and MMS content) are
copied by the standby from the active node every 30 seconds (the **file sync**); the Overview
shows its last pass on the standby's card.

| Term | Meaning |
|---|---|
| Active, standby | The node that serves; the node that waits with a copy of the data. |
| Promoting, demoting, fault | Taking the role; giving it up; a node that cannot serve and never promotes until it is healthy again. |
| Term | Raised by every promotion. |
| Floating cost | The OSPF cost the active node announces the service addresses with: `60000 − term`, so the newest active node always has the lowest cost. |
| Upstream router | The router both nodes attach to on the transit network (`upstream_rid` in `/etc/easyims/node.yaml`), ideally the transit network's DR. |
| Attached | The node's own OSPF database has a path from its router-LSA to the upstream router. |
| Exclusive | Attached, and no other router announces a service address. |
| Data term | The newest term whose data the node holds in full. |
| Maintenance | No automatic failover while you work on the pair; a planned switchover still works. `POST /ha/maintenance` with `on: false, force: true` also clears the marker a stuck upgrade left. Time in maintenance never counts towards a failover: the clocks start from zero when it is turned off. |

## How split brain is prevented

There is no fencing: no node powers the other one off. The upstream router is the referee, since
it forwards a service address to one node only, the one announcing it at the lowest cost.

1. Each node reads its own OSPF database every second and walks it from its router-LSA (through
   the DR's network-LSA, both directions, and over point-to-point links). A failed or stale reading
   is *unknown*, and nothing is decided from it.
2. A node takes over only while it is **exclusive**. While it still sees the old active node
   routed with the addresses, it waits, however long the heartbeats have been silent.
3. The trigger (the peer released, was lost on both heartbeat paths, or has not been a routed
   holder for 30 s; or no node is active after a start), eligibility and exclusivity must hold
   together for 6 s, and a fresh reading must still show exclusivity just before the addresses
   come up.
4. If two nodes ever announce the addresses at once, the router already prefers the newest term,
   and the older one stops at once.
5. A node that is not active cannot send from a service address: an nftables egress guard
   (`inet easyims-ha-guard`) drops such packets. Only the HA controller writes it; the
   firewall never touches it.
6. An active node not attached for 30 s (while the peer is attached) stops its services and
   removes the addresses. A node that is not active but still holds or announces an address does
   the same.
7. Every action has a deadline (promotion 90 s, release 45 s, kill 10 s; a kill past it reboots the
   host), and a watchdog (systemd, 10 s, and the kernel softdog, 45 s) restarts a hung controller
   or reboots the host.

## The High availability page

**High availability** (sidebar, System group) is on every node; a node that is not active shows
the standby page instead, with the same status and **Leave the pair** (below). History (top
right) lists the audit log's HA actions. The standby's BGP sessions and file sync reach the
active node over the pair link, as a report signed with a key derived from the pair key.

| Section | Shows or does |
|---|---|
| Overview | A picture of the upstream router, both IMS nodes and the node that announces the service addresses, and below them the linked packet core (one box, or two when the core is itself a pair, the serving one marked) with a BGP line from each IMS node to each core node, coloured by state (hover for the prefixes sent and received); the same sessions in a table; both nodes side by side (role, term and floating cost, data term, health and failing checks, watchdog, maintenance with its reason, the action in progress, and on the standby the file sync: last pass, ok or error, trees whose deletions were refused); whether the standby can take over now and every reason it cannot; the OSPF reading (attached, DR, who announces at what cost, exclusive, routers outside the pair); heartbeats per path with their age; each node's replication position and the lag; the last role change; the alerts with what they mean. Refreshed every 2 s. |
| Actions | Switch over; maintenance on/off with a reason; re-seed the standby; this node's data archives; force release (type `release node <id>`); replace a failed node; dissolve the pair (type `dissolve the pair`). Each confirmation says what it does to the service. |
| Pairing | On a single node: **Make a pair** (this node becomes node a) or **Join a pair as standby** (a fresh node becomes node b), with the join code. On the active node: replace the failed peer. |
| Settings | Both nodes' identity (read-only once paired); the upstream router (this node's, and the peer's from its heartbeats); transit BFD (this node's switch, the routing settings' BFD and whether it runs); heartbeat paths (UDP 7843) and the pair link (WireGuard, UDP 51844); alert delivery; the controller's fixed timers with why they are fixed; the files HA writes and copies, and whose they are. Changes wait in the bottom bar: **Review & apply** shows the dry run first. |
| Events | Role changes with their reasons and alerts raised and cleared (the controller's journal), and the HA actions of the audit log; filter by kind, text and period. |

**Make Active** is on every node card of the cluster diagram (Overview), between the node's rows
and its floating addresses, for every pair (the core, EasyIMS, the ePDG and EasyDNS) and on every
host. On a standby it switches that pair over to the node: it asks first (what the switchover does
to the pair's users), then follows the pair until the node reports active (it says so after 90 s
if the node has not). The button asks this node's own API (POST `/ha/cluster/switchover` with the
pair and the node, the admin role), which forwards it to the pair. On the active node it reads
**Active Now**; otherwise it is disabled with the reason beside it (hover for what it means): this
host cannot reach the pair now (the reason its API gives; **Not Known** from an older version),
the admin role missing, the node down or not a standby, its copy behind, or, on this product's own
pair, the standby not healthy, attached or eligible.

On a single node the Overview shows the node and the linked packet core with the sessions it
has; the Pairing section makes the pair.

`ha.read` (viewer and up) shows the page; every action needs `ha.write` (admin). A forced
promotion is never offered on the page: run `easyims-agent ha promote --force` as root on the
node to promote. An **isolated** active node (not attached to the upstream router) refuses API
writes, like a standby, until it is attached again.

## Pairing from the web UI

1. On the fresh node (node b): Pairing › Join a pair as standby › **Make a join code**. It shows its
   certificate fingerprint, its WireGuard public key and a code valid 15 minutes, once, burnt
   after five wrong attempts.
2. On node a: Pairing › Make a pair. Enter node b's management IPv4 address (no port: the web UI
   port is used), **Read its certificate**, paste the fingerprint node b shows (the page compares
   them), the code; then the upstream router ID and both nodes' management, transit, loopback and
   pair link addresses. Reading the certificate is a TLS handshake only, 5 seconds at most, 10 a
   minute per session and audited; loopback, link-local, multicast, broadcast and unspecified
   addresses, this node's own addresses and the IMS's service addresses are refused.
3. **Check the pairing**: node a proves the code to node b over HTTPS pinned to that fingerprint
   (the code never crosses the network), runs the pre-checks and the dry run of every step.
4. **Start**: adopt on node a (it keeps serving), the bundle sealed with a key derived from the
   code, node b's join. Both pages show the steps; a failure stops there and **Retry** resumes.

The same works on the command line (`ha keygen`, `ha adopt`, `ha bundle`, `ha join`). The
repository's guide (`docs/guides/high-availability.md`) has every step, replacing a failed node
and dissolving a pair.

## Leaving a pair

On a node that is not active, the standby page's **Leave the pair** (or `easyims-agent ha
leave` as root) takes the node out of its pair: after the other node dissolved the pair or
replaced it, or (forced, type `leave the pair`) when the other node is silent or reports this node
lost, before you Replace it. It asks the other node first and refuses while it still hears this
node. The node then serves nothing, starts no IMS service at boot and offers a join code again; its
identity and keys go to `/var/lib/easyims/ha/left/`, and its databases keep their contents
until a new pairing re-seeds them. The page has no sign-in: enter an administrator's username,
password and one-time code (checked with the sign-in's limits). Audited as `ha.leave`.
EasyManager, the owner, leaves a standby with its API token instead (no password, code or
CSRF token; on an owned node only the owner's token works).

## The standby node scope

A standby's database is a read-only replica, so its API answers 503 `ha.standby` to everything
signed in. The one exception is the **owner's API token** (EasyManager): with it the standby serves
status, services and their logs (restart only, never for a unit of the active target), the time
sources, host name and time zone, reboot, the OS update report and the TLS certificate, so the
node can be managed without a switchover. Nothing is written to the standby's database: every
change is queued, sent to the active node over the pair and written to its audit log (it keeps the
queue while the active node cannot be reached).

## Alerts

| Alert | What to do |
|---|---|
| A router outside the pair announces a service address | Remove the address on that router: no node takes over while it is there. |
| Isolated | Check the active node's transit link and OSPF adjacency. |
| Own cost | The `ip ospf cost` lines of the service-address interfaces in `frr.conf` belong to the controller (the one exception to "hand edits win"); it puts `60000 − term` back and logs it. |
| Pair degraded, waiting for the routers | The standby cannot take over: see why on the page. |
| DR is not the upstream router | Give the other routers on the transit network OSPF priority 0. |
| Identity differs | The nodes' pair settings differ (`node.yaml`). |
| Watchdog, reboot-loop guard | See `journalctl -u easyims-ha`. |
| One heartbeat path down | Fix the path named; failover still works on the other. |
| Replication broken | The standby falls behind; re-seed it from Actions if it does not recover. |
| File sync failing or refused | The standby could not copy the files of the active node, or the guard refused a pass that would have deleted a large part of a tree: see the standby's card on the Overview. |

## Best practices

- Keep OSPF BFD off on the nodes' transit link until you have measured your hosts' stalls; then
  turn transit BFD on in Settings on each node (or `easyims-agent ha transit-bfd --enable`).
- Upgrade a pair one node at a time with maintenance mode on; unattended-upgrades never touches
  FRR, MariaDB, Kamailio or Asterisk on a pair node.
- Use `easyims-agent ha promote --force` and `ha release --force` (root on the node) only in
  the exceptional case; both are logged, and `--override-routing` needs the typed confirmation
  `override routing`.

## See also

- [Backup and restore](/docs/operations/backup-and-restore)
- [Dynamic routing](/docs/network/dynamic-routing)
- [Troubleshooting](/docs/operations/troubleshooting)
- [Packet core integration](/docs/ims/packet-core-integration)
