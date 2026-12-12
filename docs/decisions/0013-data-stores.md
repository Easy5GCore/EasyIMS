# ADR-0013: Data stores: one PostgreSQL 18 cluster, Valkey for pyHSS only, goose migrations

- **Amended by [ADR-0022](0022-align-with-reference-vm103.md)** (VM 103 baseline: archive packages, MariaDB, Rx+N5 script, DNS-less default).
- **Status:** Accepted as amended by ADR-0022. Built: one MariaDB for Kamailio, pyHSS and EasyIMS; Redis for pyHSS; goose migrations (`migrations/`)
- **Date:** 2026-12-10
- **Research:** [02-hss-pyhss.md](../research/02-hss-pyhss.md), [01-kamailio-ims.md](../research/01-kamailio-ims.md) §3, [11-technology-stack.md](../research/11-technology-stack.md)

## Context

These need storage:
- EasyIMS: config, subscribers, audit, metrics rollups, CDRs, traces;
- pyHSS (MySQL, PostgreSQL or SQLite);
- the Kamailio I-CSCF (generic DB API: MySQL, PostgreSQL, SQLite);
- the TAS projection and SBC tables (*no SBC is built, ADR-0025: the PSTN settings are the IMS site's `pstn` section*);
- OpenXCAP (MySQL or SQLite).

S-CSCF usrloc persistence needs MySQL-only SQL, but the references run it without a database.

## Options considered

| Option | Pros | Cons |
|---|---|---|
| **PostgreSQL only** (+ Valkey for pyHSS, SQLite for OpenXCAP) | One engine to secure, back up and monitor. EasyIMS gets proper constraints, partitions and JSONB | pyHSS on PostgreSQL is less field-tested than MySQL (its CI does test it). The S-CSCF can't persist registrations |
| PostgreSQL + MariaDB | Matches docker_open5gs (MariaDB for pyHSS and Kamailio) | Two engines, two backup paths |
| MariaDB only | One engine | Weaker fit for EasyIMS's own needs. The brief asks to evaluate PostgreSQL |

## Decision

- **PostgreSQL 18 (Ubuntu main):** one cluster on a Unix socket only, with separate databases and roles: `easyims`, `pyhss`, `kamailio_icscf`, `easyims_tas`, `kamailio_sbc`.
- **pyHSS:** on PostgreSQL, with **MariaDB as a fallback** if Phase 8 testing finds defects (R-05).
- **Kamailio:** P- and S-CSCF run with `db_mode=0`.
- **Valkey:** on a Unix socket for pyHSS.
- **OpenXCAP:** SQLite (low write volume, one process).
- **Migrations:** goose with SQL up/down files, run by `easyims-migrate` outside dpkg `postinst`. The Kamailio and pyHSS schemas are managed by their own tools, invoked by the respective adapters.

## Consequences

- An S-CSCF restart loses registrations, and UEs re-register (R-26). Revisit if 6.2 makes persistence DB-agnostic.
- One backup procedure covers every database.
- Metrics rollups use plain partitioned tables, not TimescaleDB, because of its licence.
