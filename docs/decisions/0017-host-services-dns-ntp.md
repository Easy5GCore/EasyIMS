# ADR-0017: Host services: BIND9 authoritative IMS zone through a resolved routing domain, and chrony

- **Amended by [ADR-0022](0022-align-with-reference-vm103.md)** (VM 103 baseline: archive packages, MariaDB, Rx+N5 script, DNS-less default).
- **Status:** Accepted, with BIND as the default after all. The site's `dns.mode` defaults to `bind` (owner, 2026-12-10: 3gppnetwork.org names the correct way), and the `/etc/hosts` block is the alternative mode. This reverses ADR-0022's DNS-less default. BIND runs as the distribution's `named` service, not an `easyims-named` instance. chrony is managed by the agent
- **Date:** 2026-12-10
- **Research:** [10-supporting-services.md](../research/10-supporting-services.md) §B1–B2

## Context

The CSCFs resolve the IMS domain, including NAPTR/SRV records, and peer FQDNs. Normal host DNS must stay untouched. Time sync matters for logs, TLS and CDRs.

## Options considered (DNS)

| Option | Pros | Cons |
|---|---|---|
| **BIND9 authoritative-only (own instance) + a systemd-resolved per-link routing domain on `ims0`** | Full NAPTR/SRV support. `named-checkzone` validation. Routes only `~<ims-domain>` | Must avoid the stock `named.conf`, so it runs as its own unit |
| Unbound local-data | Light | Weaker zone tooling. Best kept for serving UE DNS |
| dnsmasq | Simple | Limited NAPTR support; DHCP baggage |
| `/etc/hosts` only | Trivial | No NAPTR/SRV |

## Decision

- **IMS zone:** `easyims-named.service` (BIND9 from Ubuntu main) with its own config under `/etc/easyims/generated/dns/`. It listens on the `ims0` ULA and `127.0.10.53`, and serves the IMS zone rendered from the database.
- **Host routing:** the `ims0` networkd file sets `DNS=` to that address and `Domains=~<ims-domain>`. 3gppnetwork.org is unsigned, so a negative trust anchor is added where needed.
- **UE-facing DNS** (optional): a separate view, or Unbound, on an access address.
- **Time:** **chrony** with NTS, configured through `/etc/chrony/conf.d/easyims.conf`.

## Consequences

- Kamailio uses the system resolver unchanged.
- Peer FQDNs outside the IMS domain, such as the PCRF's `localdomain`, go through the managed `/etc/hosts` block.
- Phase 8 must verify resolved's per-link DNS on a ULA-only dummy link (R-17).
