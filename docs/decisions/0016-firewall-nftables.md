# ADR-0016: Firewall: native nftables in a dedicated `table inet easyims`

- **Amended by [ADR-0026](0026-confirm-or-rollback-and-version-history.md)** (a service-address change updates the ruleset strictly and restores it exactly on rollback).
- **Status:** Accepted. Built: `table inet easyims` (`internal/network/firewall.go`), generated from the service-address slots, with unit tests. In force on the EasyIMS VM in the dev lab since 2026-12-11, in appliance mode (default drop) at the working baseline of 2026-12-13: refreshed by IMS deployments, restored with rolled-back service-address changes, and its routing rules added and removed live with dynamic routing ([routing plan §15](../implementation/l3-routing-plan.md#15-build-status-and-deviations-2026-12-12)). The dev-lab regression with simulated phones and the real-phone VoLTE and 4G↔5G calls of 2026-12-13 (real eNodeB and gNodeB, Open5GS 2.8.0) passed through it, with Rx and N5 open to the core peers only (a test sender outside `@core` timed out until it was added). Not verified: the Exposure card against an outside scan, scoped and off modes, `@mgmt` and `@ue` with entries (both were empty, so open to any source), custom rules, drop logging, IPv6 rules, an unconfigured router refused (NET-08 to NET-11 of the [final acceptance test](../testing/final-acceptance-test.md); L11 of the routing plan)
- **Date:** 2026-12-10
- **Research** (local notes, not published): `09-host-os-networking.md` §A4/R6

## Context

EasyIMS must protect the host and its exposed bindings. It must coexist with:
- rtpengine's own nftables chains (table `filter`, priority 0);
- possibly Docker on lab hosts.

Ubuntu's `nftables.service` runs `flush ruleset`, which would wipe everyone else's rules.

## Options considered

| Option | Pros | Cons |
|---|---|---|
| **Own `table inet easyims`, loaded by `easyims-firewall.service`** | Atomic replace (`destroy table` + define in one `nft -f`). Never touches other tables | Must understand how accept and drop interact across tables |
| ufw | Familiar | Its own rule ordering; poor fit for generated named sets |
| firewalld | Zones | Not default on Ubuntu; another daemon |

## Decision

- **Table and chain:** `table inet easyims`, with an input chain at priority `filter - 10`, so EasyIMS's drops are authoritative. An accept is not final across tables, so rtpengine's kernel path still works.
- **Base rules:** established/related, loopback, essential ICMPv6, anti-leak drops for internal addresses.
- **Allow rules:** generated from the bindings, using named sets: `mgmt_src`, `ue_pools`, `carriers`, `diameter_peers`.
- **Modes:**
  - **appliance** (the default): policy drop; ufw and firewalld disabled;
  - **scoped:** policy accept, with explicit drops for EasyIMS ports only.
- **No forward or NAT chains** by default.
- **Transactions:** firewall changes go through the network transaction engine.

## Consequences

- Lock-out protection comes from the same confirm-or-rollback flow as network changes.
- rtpengine's chain health is checked with `rtpengine --nftables-status`.
