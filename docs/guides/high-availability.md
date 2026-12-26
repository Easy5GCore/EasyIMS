# High availability

> A host without a node identity (`/etc/easyims/node.yaml`) is a single node and behaves exactly as
> before. A pair needs a routed (L3) service-address plan: the nodes decide from their OSPF
> database. No hypervisor takes part: there is no fencing through a hypervisor API, only the
> routers' view and the nodes' own watchdogs.

EasyIMS can run as a pair of two hosts: one **active**, one **standby**. The active node serves
every IMS service on the floating service addresses. The standby keeps a copy of the configuration
and the data and keeps the IMS services stopped. If the active node fails, or you switch over on
purpose, the standby takes over the same addresses, so phones and the packet core need no new
discovery.

## The EasyCore cluster

EasyCore is built to run as one cluster of pairs on the same routed network: the EasyOpen5GS core,
EasyIMS and the ePDG ([EasyCore-ePDG](https://github.com/Easy5GCore/EasyCore-ePDG) with its AAA), each an active/standby pair, each deciding
from the same OSPF view. The ePDG pair is run by `easycore-ha` from
[EasyCore-HA](https://github.com/Easy5GCore/EasyCore-HA) (`packaging/epdg`), the library both appliances use
for their own pairs: the ePDG and its AAA run only on the active node, on floating addresses. A single host
of any of the three still works.

## What a pair is

| | Active node | Standby node |
|---|---|---|
| Floating service /32s (P-CSCF, media, DNS, Ut, Rx/N5, PSTN media and any other /32 of the services plan) | Present on the node and announced over OSPF | Not present; an nftables egress guard drops them as a source address |
| IMS services (P-/I-/S-CSCF, TAS, MMTel, pyHSS, rtpengine, BIND in BIND mode, Asterisk instances, SMSC, MMSC, MM1, charging gateway) | Running | Stopped, never started by the pair |
| MariaDB | Writable primary | Read-only replica |
| Redis, FRR, chrony, the firewall and guards, the agent, Prometheus, Grafana and the exporters | Running | Running |
| EasyIMS API and web UI | Normal mode | Standby mode: the standby page only (see [How the API behaves on the standby](#how-the-api-behaves-on-the-standby)) |
| BGP sessions to the packet core | Up, from this node's own loopback | Up, from this node's own loopback |

Each node keeps its own management address, certificate and web UI. There is no shared
management address: sign in on the active node. The standby shows a **standby page** with the
pair's status, read-only, and a link to the active node. Any node answers `GET /api/v1/ha/role`
without a sign-in, so a script can find the active one.

The list of units that run only on the active node is fixed in the product (`internal/hanet`). Each
of them carries an HA drop-in (`20-easyims-ha.conf`) that makes it part of `easyims-ha-active.target`
and refuses to start unless the node is active. Nobody can start one on the standby by accident,
not an administrator, not the agent's watchdog, not a reboot.

## What moves at a failover

- **The floating /32s.** They exist on the active node only and are announced over **OSPF only**,
  at cost `60000 - term`. The term is a counter raised by every promotion, so the newest active
  node always has the lowest cost and the upstream router prefers it. The standby announces
  nothing for them.
- **The services.** On a promotion the node starts `easyims-ha-active.target` in the deployment's
  start order (rtpengine, pyHSS, S-CSCF, I-CSCF, P-CSCF, TAS and MMTel, then the rest). On a release
  the P-CSCF stops first, so phones stop getting answers from the old node at once, and pyHSS last.
- **What does not move: the BGP sessions to the packet core.** Both IMS nodes keep their sessions up
  in both roles. Each IMS node peers **from its own loopback with each core node**. With a core
  that is also a pair that makes four sessions, and the core needs **both IMS loopbacks as
  neighbours**. A core that has only the active IMS node's loopback learns no UE pool path after a
  failover. Because the sessions are already up, BGP convergence is not part of the failover.
- The UE pool fallback routes are the same on both nodes and resolve through the core's floating
  UPF address, so they need no change either.

## What replicates

### Databases

MariaDB replicates by GTID over the pair link. The whole server is in the binary log. These
databases are re-seeded and archived by the pair:

| Database | Holds |
|---|---|
| `easyims` | The application's data: settings, secrets, configuration history, call records, traces, users |
| `pcscf` | P-CSCF registrations (`pcscf_location`) |
| `icscf` | I-CSCF data |
| `scscf` | S-CSCF registrations and stored profiles |
| `ims_hss_db` | The HSS (pyHSS): subscribers |
| `mmtel` | Ut / XCAP data |
| `mms` | MMS data |

The components' database accounts were created on node a before the binary log existed. At a
**re-seed** the pair copies every account that has privileges on one of these databases to the
standby (not root and not the HA accounts). A later account change on the active node replicates
in the binary log. Their passwords are in the encrypted secret store; the pair bundle carries the
key-encryption key and node b seals it with its own host key.

### Files

The standby pulls these from the active node over the pair link every 30 seconds, so a file is at
most about 30 seconds behind.

| What | Paths (node a's active copy) |
|---|---|
| Voicemail spool (tree) | `/var/lib/asterisk-voicemail/spool` |
| Asterisk databases (SQLite, copied as a consistent snapshot) | `/var/lib/asterisk/astdb.sqlite3`, `/var/lib/asterisk-voicemail/astdb.sqlite3`, `/var/lib/asterisk-conference/astdb.sqlite3` |
| SMSC store (SQLite snapshot) | `/var/lib/vectorcore-smsc/smsc.db` |
| MMSC store (SQLite snapshot) and MMS content (tree) | `/var/lib/vectorcore-mmsc/mmsc.db`, `/var/lib/vectorcore-mmsc/store` |
| Ut server certificate and key (inside the MMTel state tree) | `/var/lib/private/easyims-mmtel` |
| Charging record spool | `/var/lib/private/easyims-chfgw/records.jsonl` |
| S-CSCF profile record | `/var/lib/easyims/scscf-default-ifc.sha256` |

Owners and groups travel by name, because user IDs differ between installs. The transfer is served
by the active node on the pair link only (TCP 7845), with a token derived from the pair key (the
key itself never travels), and only while the node is active.

**The S-CSCF profile record matters.** `scscf-profile-reset` runs before the S-CSCF starts and
drops every stored registration when this record is missing or differs from the HSS's default
profile. Without the record on node b, the first promotion would make every phone register again.

When a file vanishes from a tree on the active node, the standby moves its copy to a dated trash
(`/var/lib/easyims/ha/trash`, kept 30 days). A pass that would trash more than the larger of 10 files and 20 % of a
tree's files is **refused** and alerts: an unmounted or emptied spool on the
active node must not empty the standby.

### What does not replicate

Redis (a cache), the in-memory SIP dialog and IPsec state, calls in progress, rtpengine media
state, Prometheus and Grafana history. Each node keeps its own monitoring data.

## What a failover loses, and how phones recover

- **Calls in progress drop.** There is no dialog or media state on the standby. Plan a planned
  switchover for a quiet moment.
- **Registrations stay.** They are in the replicated `pcscf_location` and `scscf` tables, so the new
  active node's Kamailio loads them at start. The phones keep the same P-CSCF address.
- **IPsec.** The P-CSCF rebuilds a phone's IPsec security association state at that phone's next SIP
  request. Until a phone sends one, the first request after the failover may fail; the phone then
  registers again.
- **SMS and voicemail** are at most about 30 seconds behind (the file sync interval).
- **Rx and N5** sessions: the new P-CSCF opens new sessions from the same floating address; the
  core's old ones expire.
- **The typical gap** between the old node stopping and the first answered SIP request: see the test
  results in a later release.

## Requirements

- Two hosts with the **same interface names** (management and transit), the same EasyIMS version and
  a freshly installed node b.
- An **L3 (routed) service-address plan** with OSPF: one /32 per service on a dummy interface. An L2
  plan (services sharing an interface's subnet) cannot be paired, and neither can a plan that
  announces a floating /32 over BGP (see [Known limits](#known-limits)).
- An **upstream router** that both nodes attach to on the transit network, ideally as the
  network's OSPF DR. It accepts the service /32s from both nodes and prefers the lower cost.
- Each node needs four addresses of its own:

| Address | Use | Example node a | Example node b |
|---|---|---|---|
| Management | Web UI, pairing, second heartbeat path | `192.0.2.11` | `192.0.2.12` |
| Transit | OSPF to the upstream router; its OSPF router ID | `198.51.100.11` | `198.51.100.12` |
| Loopback /32 | BGP to the core; always announced | `203.0.113.11` | `203.0.113.12` |
| Pair link /32 | Inside the WireGuard pair link `ha0`; never announced | `203.0.113.21` | `203.0.113.22` |

The upstream router's OSPF router ID (for example `198.51.100.1`) is also needed.

- The nodes reach each other on transit (WireGuard, UDP 51844) and on management (heartbeat, UDP
  7843; also the web UI's port when pairing from the GUI). EasyIMS opens these in the firewall
  for the peer's addresses only. On the pair link `ha0` the firewall admits the peer's link
  address for the heartbeat (UDP 7843), MariaDB replication (TCP 3306) and the file sync (TCP
  7845), and drops everything else.
- On the packet core: a BGP neighbour for each IMS node's loopback.

## Pairing

### From the web UI

The High availability page (System > High availability, `/ha`) has the tabs Overview, Actions, Pairing, Settings and Events. On
a single node it shows what a pair is and two choices: make a pair from this node, or join a pair
as standby.

1. **On node b** (fresh install, signed in as an admin): Pairing, **Join a pair as standby**, **Make a
   join code**. The page shows node b's HTTPS certificate fingerprint, its WireGuard public key and a
   one-time join code.
2. **On node a**: Pairing, **Make a pair**. Enter node b's management address, read its certificate,
   confirm the fingerprint, enter the code and the addresses of both nodes and the upstream
   router ID.
3. **Check** runs the pre-checks and a dry run of adopt, and lists every step. Nothing has changed
   yet. **Start** converts node a (it keeps serving), sends the bundle to node b and follows its
   join. If a step fails, **Retry** goes on from that stage.

The bundle never crosses the network in the clear: it is sealed under keys derived from the join
code and node b's certificate fingerprint. Adopt refuses a network plan a pair cannot serve (L2, or
a floating /32 announced over BGP) with the reason in plain words.

### On the command line

As root, with `easyims-agent ha`. Every pairing command takes `--dry-run`, which changes nothing and
prints every step, and is safe to run again after a failure. No command prints a secret.

| # | Where | Command | What it does |
|---|---|---|---|
| 1 | node b | `easyims-agent ha keygen` | Makes node b's WireGuard key and prints its public key. |
| 2 | node a | `easyims-agent ha adopt --upstream-rid ROUTER-ID --management … --transit … --loopback … --link … --peer-management … --peer-transit … --peer-loopback … --peer-link … --peer-wireguard-key KEY` | Converts the live node into node a while it keeps serving. `--yes` skips the question. |
| 3 | node a | `easyims-agent ha bundle --out FILE` | Writes the pair bundle for node b (mode 0600). |
| 4 | | `scp FILE root@node-b:` | The bundle travels only over SSH. |
| 5 | node b | `easyims-agent ha join --bundle FILE` | Makes node b the standby. Delete every copy of the bundle afterwards. |
| 6 | both | `easyims-agent ha status` | Role, peer, health, replication position and alerts. |

Other commands:

| Command (root) | Does |
|---|---|
| `easyims-agent ha init` | Writes this node's identity and WireGuard key without converting it (the flags of adopt, or `--bundle FILE` on node b; `--replace` replaces a different identity). |
| `easyims-agent ha render` | (Standby) renders this node's files from the replicated data now. |
| `easyims-agent ha set-upstream --upstream-rid ROUTER-ID` | Changes this node's upstream router. Run it on both nodes, with maintenance mode on. |
| `easyims-agent ha transit-bfd --enable` or `--disable` | This node's OSPF BFD switch on the transit interface. |
| `easyims-agent ha reseed` | Re-seeds the standby (on either node). |
| `easyims-agent ha archives` | Lists the data archives and what a dissolve or leave set aside. |
| `easyims-agent ha replace --peer-wireguard-key KEY [--peer-hostname H]` | (Active node, peer gone) prepares for the replacement of the failed peer. |
| `easyims-agent ha rekey [--node both\|this\|peer] [--yes]` | Rotates the pair link's WireGuard keys on a running pair (either node): `ha0` is down for about 2 to 5 s, the management heartbeat keeps the pair up, the old keys are put back if the other node does not confirm the new link. |
| `easyims-agent ha dissolve [--yes]` | (Active node, peer gone) turns this node back into a single node. |
| `easyims-agent ha leave [--force] [--yes]` | (Node that is not active) takes this node out of its pair. |
| `easyims-agent ha release --force` | The active node gives up its role now. |
| `easyims-agent ha promote --force [--override-routing --confirm "override routing"]` | Promotes this node now. |

**`ha adopt`** converts a node that serves, in this order: it checks the host and the network plan,
writes the node identity, keys and softdog files, writes the floating addresses under `/run`
before it takes them out of the persistent files, brings up the pair link, configures MariaDB
(binary log, GTID; it restarts once for a few seconds), starts the controller (it resumes as
active) and redeploys the IMS and the network for a pair.

**`ha join`** makes a fresh node the standby: it writes the identity and secrets from the bundle,
brings up its transit address and the pair link, configures MariaDB as a replica, starts the
controller as standby, waits until the active node has seeded the databases, then renders its files
and waits for its OSPF to reach the upstream router. It refuses to start while a router outside
the pair announces one of the service addresses.

## Day-2 operations

### Switchover

Actions, **Switch over**: the active node releases and the standby takes over once it is eligible
(caught up, healthy, attached to the upstream router). Calls in progress drop. Use it on purpose
for maintenance on the active node.

### Maintenance mode

Actions, **Maintenance on**, with a reason (kept in the audit log). While it is on, the
controllers make no automatic failover decisions on either node. A planned switchover still works.
The installer turns it on for you during an upgrade. A stuck upgrade leaves the installer's marker (`/var/lib/easyims/ha-maintenance-by-install`)
behind. To lift a stuck maintenance mode and clear that marker, call the API (no shell):

```sh
curl -X POST -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"on": false, "force": true, "reason": "stuck upgrade"}' https://NODE/api/v1/ha/maintenance
```

`force` (with `on: false`, `ha.write`) also has the root agent remove the marker, so the next install
does not treat the mode as its own to lift. Without `force` the marker stays. From a shell the old
way still works: `curl --unix-socket /run/easyims/ha/control.sock -X POST -d '{"on": false}' http://ha/maintenance`.

### Re-seed

Actions, **Re-seed the standby**, or `easyims-agent ha reseed`. The standby archives its data (a dump
of the databases above; the newest three archives are kept under
`/var/lib/easyims/ha/archive/<UTC time>/` with the reason) and the active node rebuilds it, also
copying the components' database accounts. No failover is possible until it is done; the active
node keeps serving. `easyims-agent ha archives` lists the archives.

### Force

`easyims-agent ha release --force` makes the active node give up now, even with no successor (the
service stops). `easyims-agent ha promote --force` promotes this node past the eligibility checks
(old data, failed units) but never while another node holds the service addresses.
`--override-routing --confirm "override routing"` also goes past that check: use it only when the
upstream router keeps a dead node's router-LSA routed, and only after you have made sure the other
node is off. Only root on the node can run them; the controller logs each one.

### Leave, dissolve, replace

- **Rotate the pair link keys** (Settings, `POST /api/v1/ha/rekey` with `ha.write`, or `easyims-agent ha rekey`) replaces the WireGuard keys of `ha0` on both nodes (or one: `--node this` or `peer`), for example after a private key showed up in a log. The new public keys are exchanged over the management network, each message carrying a proof made with the pair key; both nodes stage their new key, switch within about a second of each other and confirm the link. Each node keeps its old keys until the other confirmed (and puts them back if it does not, or by itself after 90 s). `ha0` is down for about 2 to 5 s; the controller counts the peer lost only when neither heartbeat path hears it for 3 s, so there is no failover. Only the WireGuard keys change, not the pair key. Audited as `ha.rekey` and `ha.rekey.finished`.
- **Dissolve** runs on the node that stays, while the peer is powered off: `easyims-agent ha dissolve`.
  It turns the node into a single node that keeps serving, sets the pair's identity and keys aside
  (under `/var/lib/easyims/ha/dissolved/<UTC time>/`, nothing is deleted), removes the HA drop-ins and
  the pair link, frees MariaDB from replication and redeploys the plan for a single node.
- **Leave** runs on the node that goes: `easyims-agent ha leave`. It refuses on an active node. It
  asks the other node first: it runs if the other node dissolved the pair or replaced this one;
  `--force` is needed when the other node is silent or reports this node lost. Afterwards the node
  serves nothing and offers a join code again. Its identity and keys go to
  `/var/lib/easyims/ha/left/<UTC time>/`. On the node's standby API the leave also takes the
  **owner's API token** (EasyManager) as the bearer token: no password, one-time code or CSRF token
  (`POST /api/v1/ha/leave`, body `{}`; `force` and `confirm` as above). The token is checked against
  the replica without recording its use; on an owned node only the owner's token leaves.
- **Replace a failed node.** Power the failed node off. Install EasyIMS on the replacement with the
  same management and transit addresses and interface names, and run `ha keygen` there. On the
  active node run `ha replace --peer-wireguard-key KEY` and `ha bundle --out FILE`, copy the
  bundle over and run `ha join --bundle FILE` on the replacement. In the GUI: Pairing, replace
  mode. The replacement takes the failed node's identity and is seeded.

### Upgrades

Upgrade the **standby first**, then switch over, then upgrade the other node. Run `install.sh` on
each node as for any upgrade. On a pair node the installer puts the pair in maintenance mode
(roles frozen), waits for the API through `/api/v1/ha/role` (a standby answers 503 elsewhere, apart from the owner token's node scope),
restarts the HA controller only if its binary or unit changed, and lifts the maintenance mode at the
end. Do not switch over while the two nodes run different versions. The installer's database
setup is kept out of the binary log, so an upgrade never creates a transaction on the standby that
the active node does not have.

### Configuration changes and hand edits

- **A deployment on the active node reaches the standby within minutes.** The active node records
  every file it writes and every hand edit it finds (the file watcher runs every 20 seconds), and the
  standby's render timer (`easyims-ha-render.timer`, every 2 minutes) writes them to its own files,
  with the secrets from the replicated secret store. Nothing is started on the standby.
- **Hand edits on the standby are kept.** The standby remembers what its render last wrote and merges
  its hand edits onto the pair's content; where an edit and a change touch the same line, the
  standby's line stays and the render log names the file. Such an edit exists only on that node:
  make it on the active node too.
- Some files are always the node's own: `/etc/hosts` (the IMS block is spliced into the host's file),
  the monitoring stack and `/etc/easyims/easyims.yaml`. The web UI certificate and appliance CA are
  per node.
- The service addresses' OSPF cost lines in `frr.conf` belong to the controller: a hand edit of them
  is put back.

The render log is `journalctl -u easyims-ha-render`.

### Backups

Scheduled and manual backups work on the active node. A **full restore is refused on a pair node**
(the standby's replica would diverge, and the peer's identity would be restored onto this node).
Dissolve the pair (or leave it), restore, then pair again.

## How the API behaves on the standby

The standby's database is a read-only replica, so its API runs in **standby mode**: it runs no
migrations, seeds nothing, starts no background job and writes nothing to its database. It serves the
standby page, `GET /healthz`, `GET /api/v1/ha/role`, the read-only `GET /api/v1/ha/status` and the
end of a pairing from the web UI. Every other path answers 503 with the code `ha.standby`, except
the **standby node scope**.

### The standby node scope

EasyManager, the owner, manages a standby node without a switchover. The scope accepts **only the
owner's API token** as the bearer token (no session, no password, no other token however privileged;
the caller must come from one of the owner record's caller addresses; an unowned node answers 409
`standby.not_owned`, a token of another account 403 `standby.not_owner`). The operations are the active
node's own, run on this node's agent (`x-standby` marks them in the OpenAPI document):

| Area | Operations |
|---|---|
| Status | `GET /system` |
| Services and logs | `GET /services`, `GET /services/{unit}/logs`, `POST /services/{unit}/action` with `restart` only, and never for a unit that belongs to the active target |
| Time, host name, reboot | `GET`/`PUT /system/time`, `GET /system/timezones`, `PUT /system/host`, `POST /system/reboot`, `GET /system/os-updates` |
| TLS | `GET /system/tls`, `POST /system/tls/issue`, `PUT /system/tls`, `GET /system/tls/ca.pem` |
| Leave the pair | `POST /ha/leave` (see above) |

Later releases add the upgrade operations here. Nothing is written to the replica. Each change is
audited into `/var/lib/easyims/standby-audit.jsonl` and sent to the active node over the pair
(`POST /api/v1/ha/peer/audit`, a batch signed with a MAC under the pair's key), which writes it to
its audit log with `details.standby` and the time it happened. While the active node cannot be
reached the file only grows; the backlog is sent when it is back, and a node that is promoted first
imports it into its own log. Refused attempts are audited as `standby.auth_denied`. A time-source
change made on a standby does not add a configuration history version.

## Troubleshooting

| What | Where |
|---|---|
| The controller | `journalctl -u easyims-ha` (role changes, alerts, corrections) |
| The standby's file rendering | `journalctl -u easyims-ha-render` |
| The agent, the API | `journalctl -u easyims-agent`, `journalctl -u easyims-api` |
| The controller's status, every second | `easyims-agent ha status`, or `/run/easyims/ha/status.json` |
| The controller's own socket | `/run/easyims/ha/control.sock` |
| The file sync's last pass (standby) | `/run/easyims/ha/filesync.json` |

**File sync.** `filesync.json` has `ok`, `error`, `checked`, `written`, `trashed`, `last_ok` and
`refused`. A pass that fails raises an alert but never blocks the standby's eligibility: availability
comes before the 30 second file window. If `refused` lists a tree, the mass-delete guard stopped the
pass because the active node's tree lost more files than that limit allows. Look at the active node first
(an unmounted or emptied voicemail spool); the standby has kept its copy and the files that
vanished are in the trash. When the active node's tree is right again, the next pass clears it.

**Errant GTIDs.** A transaction written on the standby that the active node does not have is an
errant GTID: the standby can no longer follow and archives its data before it asks for a
re-seed. The installer's SQL (`bootstrap.sql`, the monitoring user) therefore runs with
`sql_log_bin=0`: it never makes one. A standby that stays idle should show no entry of its own
server in `gtid_binlog_state`. If one does, re-seed the standby (`ha reseed`); the archive keeps what
it had.

**The standby will not take over.** The Overview tab's "Can the standby take over?" lists every
reason: not heard, not healthy, not attached to the upstream router, pair settings differ, data
behind, maintenance on. Maintenance mode left on is the usual one.

**A router outside the pair announces a service address.** Neither node takes over while it does:
remove the address there.

## Known limits

- **Calls in progress drop** at a failover. Registrations and IPsec recover as described above.
- **No L2 plans.** The pair refuses a plan whose services share an interface's own subnet.
- **Floating addresses cannot be announced over BGP.** Announce them over OSPF only, then pair. Adopt
  refuses otherwise.
- **The charging gateway's open sessions are not carried over.** Its record spool is, so no record is
  lost, but a session open at the failover is not continued on the new node.
- The in-memory state (Redis, SIP dialogs, rtpengine) starts empty on the new active node.
- A full restore needs the pair dissolved first.
