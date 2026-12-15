# Host network management architecture

- **Amended by:** [ADR-0026](../decisions/0026-confirm-or-rollback-and-version-history.md). Only one change may wait for confirmation, across the host network and IMS service addresses. Each confirmed network model is a version in the network history, and rolling back to one is a new network transaction.
- **Status:** Phase 0 design, amended as above. Built: the agent's transaction engine with its rollback timer and boot guard, the netplan import, the networkd renderer, the nftables firewall and dynamic routing with FRR (`internal/agent/network.go`, `internal/network`). Dynamic routing passed its integration and lab runs on the dev VM ([ADR-0023](../decisions/0023-dynamic-routing-frr.md), [plan §15](../implementation/l3-routing-plan.md#15-build-status-and-deviations-2026-12-12)). The recovery tests are part of the [final acceptance test](../testing/final-acceptance-test.md)
- **Date:** 2026-12-10
- **Evidence:** research note 09-host-os-networking.md (local, not published: backend comparison, rollback design, host tests)
- **Decisions:** [ADR-0010](../decisions/0010-network-backend-networkd.md), [ADR-0016](../decisions/0016-firewall-nftables.md)

## 1. Backend choice

**Use native systemd-networkd files as the persisted artifact, with the EasyIMS database as the source of truth. EasyIMS runs its own transaction and rollback engine.**

| Option | Verdict | Why |
|---|---|---|
| **systemd-networkd files** + D-Bus `Reload`/`ReconfigureLink` | **Chosen** | Already the renderer running on Ubuntu Server. Supports dummy, VLAN, bridge, bond, IPv4/IPv6, multiple addresses, routes and policy rules. Stable control API. Carries over to Debian. |
| netplan (YAML → networkd) | Import source only | `netplan try` refuses to run whenever any bond or bridge has non-trivial parameters (checked in the netplan 1.2 source on this host), and `netplan apply` never removes virtual devices. That leaves no safe rollback primitive for exactly the topologies we need. |
| NetworkManager + Checkpoint API | Rejected | Not installed on Ubuntu Server. It would add a second network daemon. |
| nmstate | Rejected | Not packaged for Ubuntu or Debian. |
| Raw netlink only | Rejected as persistence | Not persistent. Used **only for reading** state and statistics (`vishvananda/netlink`). |

Tradeoffs we accept:
- EasyIMS builds its own rollback (§3).
- It must delete removed netdevs explicitly (`networkctl delete`), because networkd won't.
- It must follow networkd's "first matching file wins" rule.
- Admins lose `/etc/netplan` as the place to look. A generated `README-easyims` there points to the UI.

## 2. Model and rendered files

**Managed objects:** physical interfaces (matched by exact name or `PermanentMACAddress=`), dummy, VLAN, bridge, bond (all networkd modes and options), addresses (several per interface, v4 and v6, with labels for aliases), routes (static, default per family, per-table), routing policy rules (optional), MTU, link state, DHCPv4/v6 and RA client settings, and per-link DNS and routing domains.

**Rendered files:**
- `/etc/systemd/network/05-easyims-<name>.{netdev,network,link}`. The `05-` prefix sorts before netplan's `10-netplan-*`.
- `Name=` matches are exact. Wildcards are never used.
- Hard exclusions: `lo`, `docker*`, `br-*` (Docker), `veth*`, `virbr*`.
- `/etc/systemd/networkd.conf.d/50-easyims.conf`, with `ManageForeignRoutes=no`, `ManageForeignRoutingPolicyRules=no` and `ManageForeignNextHops=no`, so networkd never removes routes or nexthops belonging to other tools such as Docker or FRR's zebra.
- With dynamic routing on ([ADR-0023](../decisions/0023-dynamic-routing-frr.md)): `/etc/frr/frr.conf` (secrets substituted by the agent; the API and history only see placeholders), `/etc/frr/daemons` and `/etc/default/prometheus-frr-exporter`.
- `/etc/sysctl.d/60-easyims.conf` for EasyIMS keys only, such as forwarding on specific links.
- **Never set:** `route_localnet`, a global `ip_nonlocal_bind`. Kamailio gets `ip_free_bind` per socket instead.

**State reads** (for the UI, validation and statistics) come from netlink: links, addresses, routes, neighbours and counters. networkd D-Bus/Varlink adds per-link `AdministrativeState`/`OperationalState`. Live updates are netlink subscriptions pushed to the UI over WebSocket.

## 3. Transaction engine (network, firewall, sysctl and resolved together)

It runs in **`easyims-agent`** (privileged) and is driven by `easyims-api`.

```mermaid
sequenceDiagram
  participant UI as Browser
  participant API as easyims-api
  participant AG as easyims-agent
  participant SD as systemd / networkd / nft
  UI->>API: POST /network/transactions (desired changes)
  API->>API: semantic validation + lock-out check
  API->>AG: stage(tx) — render to /var/lib/easyims/net/tx/{id}/staged
  AG->>AG: nft -c, file lint, snapshot before/ + runtime state
  API-->>UI: {tx, nonce, deadline, candidate_urls}
  UI->>API: POST /network/transactions/{id}/apply
  AG->>SD: arm rollback timer (systemd-run --on-active=120s) + pending marker
  AG->>SD: atomic file swap, networkctl delete (removed netdevs), Reload, ReconfigureLink, nft -f, sysctl
  AG->>AG: wait for link states, scan networkd journal, health probes
  UI->>API: POST /network/transactions/{id}/confirm (fresh HTTPS connection, nonce) — via old or new mgmt URL
  API->>AG: commit(tx): cancel timer, clear pending, keep snapshot
  Note over AG,SD: No confirm before deadline → rollback(tx): restore before/, delete netdevs created by tx, reload, nft -f
```

1. **Validate.**
   - **Schema and semantics:** names are unique; parents exist; bond members carry no addresses; a child's MTU is at most its parent's; no address or prefix collisions; at most one default route per family per table; reserved addresses are untouched (127.0.0.53/54, Docker networks); every service binding still resolves (§4 of [10](10-service-bindings.md)).
   - **Lock-out check:** after the change, the admin's current source IP must still have a route **and** an nftables path to a management address. If not, the UI demands an explicit acknowledgement and forces the confirm flow.
2. **Snapshot** every file EasyIMS may touch, plus `ip -j addr/route/rule`, `networkctl --json` and `nft -j list table inet easyims`, into `tx/<id>/before/` for diff, audit and rollback.
3. **Arm the rollback first.** Write a pending marker with a deadline and start a transient timer unit: `systemd-run --on-active=<T> … net-txn rollback <id>`. T defaults to 120 s and can be extended from the UI.
   - A **boot guard**, `easyims-net-guard.service`, ordered before networkd and the firewall unit, restores `before/` if a pending transaction exists. A reboot or power cut inside the window therefore comes back on the old config.
4. **Apply.** Swap files atomically (rename), then:
   - `networkctl delete` the netdevs that were removed or have immutable changes (VLAN ID, bond mode);
   - networkd D-Bus `Reload` and `ReconfigureLink` for each affected link;
   - one atomic `nft -f`;
   - `sysctl` for EasyIMS keys only;
   - wait for link states with a timeout, then scan the networkd journal since the transaction started.
5. **Confirm** from the browser over a **new** HTTPS connection with the nonce, to the old or new management URL. The internal CA pre-issues a certificate whose SANs include any new management IP. The server accepts the confirm only if its automated checks pass: gateway neighbour resolves, DNS resolves, core peers (PCRF/PCF) answer, EasyIMS listeners are bound.
6. **Commit or roll back.** A commit cancels the timer and keeps the last *N* snapshots, as configuration history. A rollback runs the same apply routine with `before/` and deletes netdevs the transaction created. Both outcomes go to the audit log and are pushed to the UI.
7. **Persistence across reboot** comes for free: committed files live in `/etc` and networkd reads them at boot.

**FRR as the third backend** (ADR-0023, [implementation plan](../implementation/l3-routing-plan.md) §6). When the model has a `routing` section, the same transaction also carries FRR:
- **Validate** adds `vtysh -C` on the staged `frr.conf` and `frr-reload.py --test` for the delta. The API classifies each delta line (hitless, resets a BGP session, drops an OSPF adjacency) and adds routing risks to the review, such as the management link used as a transit or a learned default preferred over the static gateway.
- **Snapshot** adds `/etc/frr/{frr.conf,daemons}`, the exporter defaults, and whether `frr.service` is enabled and active.
- **Apply** writes the FRR files after networkd and nftables. Routing newly on: enable and start FRR. The daemon set changed: restart FRR (not `systemctl reload frr`, whose `frr-reload.py` run logs the file with its secrets). Otherwise `frr-reload.py --reload`. Routing off: stop and disable FRR and put the package files back.
- **Re-check:** `frr-reload.py --test` must be empty afterwards. A residual in EasyIMS's own lines rolls back at once; one in the Advanced snippet becomes a warning on the pending transaction.
- **Rollback** restores the FRR files and runs the reverse action; the boot guard is ordered before `frr.service` too.
- **Secrets** (OSPF keys, BGP passwords) entered in the change are held under pending names in the secret store, promoted on confirm and dropped on rollback.
- The transaction runs inside a `network.apply` job, whose log gets the FRR steps and the neighbor state changes while the change is pending.

**Non-disruptive changes,** such as adding an address to a dummy interface, still go through the engine. The UI can skip the confirm step when the lock-out check proves the management path is untouched. The rollback timer still runs during the apply, with a short window.

## 4. Taking ownership of an existing server

1. **Pre-flight.**
   - Refuse, unless explicitly overridden, if NetworkManager or ifupdown stanzas are active.
   - Detect cloud-init datasources, Docker, ufw and firewalld. Warn if Open5GS is installed on this host: co-location is not a supported deployment.
2. **Import.** Read `netplan get all`, `netplan status --diff -f json` and `ip -j` runtime state into the EasyIMS model. Unknown keys become "unmanaged passthrough" and are shown to the admin.
3. **First transaction = no-op takeover.** Render equivalent `05-easyims-*` files. They shadow netplan's `10-netplan-*` files without editing them. Apply this with the full confirm and rollback flow; a confirm proves the takeover lost nothing.
4. **Commit the takeover.**
   - Move `/etc/netplan/*.yaml` to `/var/lib/easyims/net/imported/`.
   - Write `/etc/cloud/cloud.cfg.d/99-easyims-disable-network.cfg`.
   - Run `netplan generate` to clear the runtime files.
   - Set `RequiredForOnline=` on EasyIMS links.
5. **Partial ownership mode** (optional): EasyIMS manages only the interfaces you select and leaves netplan YAML for the rest. The `05-` shadowing makes this safe.

## 5. UI surfaces (Infrastructure section)

| Page | Capabilities |
|---|---|
| Network Interfaces | List of all links, with type, state, MAC, MTU, addresses, live rx/tx rates, errors and drops. Create, edit and delete dummy, VLAN, bridge and bond interfaces. Edit physical interface settings. Managed or unmanaged badge |
| VLANs | Filtered view plus a VLAN wizard (parent, ID, name, MTU, addresses) |
| IP Addresses | Every address on the host, grouped by binding class (host-local, internal, private, external), with "used by" service bindings |
| Routing | Routes per table, default gateways per family, policy rules (advanced), UE IMS pool routes generated by the core-connection wizard. *As built: a UE pool route has a source (static, learned, or learned with a floating static fallback at distance 250) and shows its live next hop* |
| Dynamic routing | *Added by ADR-0023.* A setup wizard (transit link, OSPF/BGP, advertise, learn, review), live OSPF/BGP/BFD neighbors with per-neighbor route views, links and neighbors with Rotate for keys and passwords, advertised networks, the import policy (the host's, and a BGP neighbor's own where it has one), learned routes with why each is or isn't used, events, the FRR files with drift and running delta, the Advanced snippet, and Turn off |
| Service Bindings | See [10-service-bindings.md](10-service-bindings.md) |
| Firewall | Mode (appliance or scoped), generated rule view, named sets (management sources, UE pools, carriers, Diameter peers), custom allow rules |
| DNS | Host resolvers, the IMS zone records (generated, read-only), per-link routing domains, optional UE-facing DNS |
| Transactions | Pending, committed and rolled-back transactions with diffs, plus a "revert to this snapshot" action (itself a new transaction). *As built (ADR-0026): the network history lists every confirmed model, and a rollback to one is previewed, then applied as a confirm-or-rollback transaction.* |

## 6. Recovery procedures (documented, console-level)

These are for the rare case where the admin is locked out and the automatic rollback did not help (for example, the switch port changed). Shell access is allowed for advanced troubleshooting:
- `easyimsctl network rollback --last`, or `--to <snapshot>`, restores a committed snapshot through the same engine, with no confirm needed.
- `easyimsctl network safe-mode` brings up only the management interface from the last known-good snapshot and opens the firewall to management sources.

Both are tested in Phase 8 (network recovery testing).

*As built:* these two commands don't exist; recovery goes through the History tab (a previewed rollback transaction) and the boot guard. For dynamic routing there is `easyimsctl routing disable`: through the agent, under the network lock and refused while a change is pending, it stops and disables FRR, removes the routing firewall rules and restores FRR's package files, then turns routing off in the saved model (recorded in the history and the audit log).
