# ADR-0016: Firewall: native nftables in a dedicated `table inet easyims`

- **Amended by [ADR-0026](0026-confirm-or-rollback-and-version-history.md)** (a service-address change updates the ruleset strictly and restores it exactly on rollback).
- **Status:** Accepted. Built: `table inet easyims` (`internal/network/firewall.go`), generated from the service-address slots
- **Date:** 2026-12-10
- **Research:** [09-host-os-networking.md](../research/09-host-os-networking.md) §A4/R6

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
