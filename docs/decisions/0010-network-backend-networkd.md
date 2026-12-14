# ADR-0010: Network backend: systemd-networkd native files plus EasyIMS's own transaction and rollback engine

- **Amended by [ADR-0026](0026-confirm-or-rollback-and-version-history.md)** (only one change may wait for confirmation, across the host network and IMS service addresses; network models are versioned).
- **Status:** Accepted. Built: the agent's transaction engine (`internal/agent/network.go`, no unit tests of its own) with its rollback timer and boot guard (`easyims-net-guard.service`). Exercised on the EasyIMS VM in the dev lab, not in the network-lab matrix of the [test strategy](../implementation/test-strategy.md): the first change took the host over from netplan and cloud-init and was kept (2026-12-11); in the dynamic-routing runs of 2026-12-12 changes were applied and kept, an unconfirmed change reverted itself when its window ran out, an apply that failed its own check rolled back, and the boot guard, run as at boot, reverted a pending change ([routing plan §15](../implementation/l3-routing-plan.md#15-build-status-and-deviations-2026-12-12), I2 and I3); on 2026-12-13 the dev lab's network (management link, OSPF transit, a dummy interface per service address) was applied through it and kept, and the real-phone VoLTE and 4G↔5G calls that night (real eNodeB and gNodeB, Open5GS 2.8.0) ran on it. Only Ethernet and dummy interfaces have been through it. Not verified: VLAN, bridge and bond interfaces, a real reboot inside the confirm window, a real lock-out (the guard's warnings were checked by preview only), a foreign networkd restart mid-change (NET-02, NET-06 and NET-07 of the [final acceptance test](../testing/final-acceptance-test.md))
- **Date:** 2026-12-10
- **Research** (local notes, not published): `09-host-os-networking.md` §A2, R2–R4
- **Architecture:** [09-network-management.md](../architecture/09-network-management.md)

## Context

EasyIMS owns the host network: dummy, VLAN, bridge and bond interfaces, IPv4/IPv6, routes and DNS. Changes must persist across reboots and roll back safely, without fragile collections of shell commands.

## Options considered

| Option | Pros | Cons |
|---|---|---|
| **systemd-networkd files + D-Bus Reload/ReconfigureLink** | Already the renderer on Ubuntu Server. Every object type supported. Stable control API | No built-in rollback. Removed netdevs must be deleted explicitly. "First matching file wins" ordering |
| netplan (+ `netplan try`) | Ubuntu-native, has a rollback command | `netplan try` refuses whenever any bond or bridge has non-trivial parameters, and `apply` never removes virtual devices |
| NetworkManager + Checkpoint API | Native transactional rollback | Not installed on Ubuntu Server. Adds a second network daemon |
| nmstate | Declarative, with rollback | Not packaged for Ubuntu or Debian |

## Decision

EasyIMS renders `/etc/systemd/network/05-easyims-*` files. Matches are exact by name or permanent MAC; Docker interfaces and `lo` are never matched. It also sets `ManageForeignRoutes=no` and `ManageForeignRoutingPolicyRules=no`.

Changes go through EasyIMS's transaction engine in `easyims-agent`:
1. validate, including a lock-out check;
2. snapshot;
3. arm a rollback timer (`systemd-run --on-active`) and the boot guard;
4. apply;
5. confirm from the browser over a fresh connection;
6. commit or roll back automatically.

The same engine applies nftables, sysctl and resolved changes. netplan configuration is imported once, shadowed by a no-op takeover transaction, then moved aside.

## Consequences

- EasyIMS owns the rollback correctness. The Phase 8 test suite needs a VM lab: bonds and bridges with active members, stale routes, and reboots inside the rollback window.
- Admins see a pointer README in `/etc/netplan` instead of YAML.
- Recovery CLI commands exist for console-level lock-outs.
