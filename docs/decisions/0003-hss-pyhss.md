# ADR-0003: pyHSS 2.0.x as an IMS-only HSS behind an EasyIMS adapter

- **Amended by [ADR-0022](0022-align-with-reference-vm103.md)** (MariaDB instead of PostgreSQL, Redis instead of Valkey).
- **Status:** Accepted as amended. Built: pyHSS 2.0.2 with EasyIMS's patches 0001–0008 (`packaging/pyhss/patches`; among them 0005–0006 de-registration through an RTR, 0007 Digest-AKAv2-MD5, 0008 additional MSISDNs find their subscriber), IMS-only, `lock_provisioning` on, behind the EasyIMS HSS adapter (`internal/subscribers`). Verified: IMS-AKA registration of real phones, AKAv1-MD5 with IPsec and AKAv2-MD5 (2026-12-13/14, [working baseline](../../test/lab/vms/BASELINE-2026-12-13.md))
- **Date:** 2026-12-10
- **Research** (local notes, not published): `02-hss-pyhss.md`
- **Architecture:** [04-hss-and-diameter.md](../architecture/04-hss-and-diameter.md) §1

## Context

The brief prefers pyHSS and asks whether it is suitable. The HSS must support Cx (and Sh for the TAS), IMS-AKA and automated provisioning, and it must coexist with the core's HSS (Open5GS first-class), which serves S6a.

## Options considered

| Option | Pros | Cons |
|---|---|---|
| **pyHSS 2.0.2** | Maintained (sysmocom co-maintains; 2.0.2 released 2026-11-12). Cx UAR/SAR/LIR/MAR plus RTR, Sh UDR/PUR, Milenage with AUTS. REST API. systemd units and a 26.04 `.deb`. PostgreSQL support. Runs IMS-only | Plaintext K/OPc. Unauthenticated GETs. MD5 mode returns Ki as the password. SQN step of 100. Only the primary MSISDN is resolvable. Small maintainer base |
| Open5GS HSS (Cx) | Already present | No RTR and no Sh. It would put the IMS HSS inside the user's core, which EasyIMS doesn't control |
| FHoSS | Historic reference | Dormant |
| sparta-hss, VectorCore | New | Incomplete, or too young and single-author |

## Decision

Pin **pyHSS 2.0.2** (never anything older than 2.0.1) as an **IMS-only** HSS, with:
- PostgreSQL as its backend, falling back to MariaDB if PostgreSQL defects appear;
- Valkey on a Unix socket;
- every listener on loopback;
- `lock_provisioning` on and geored off;
- EasyIMS systemd drop-ins that run it as a non-root user.

Only the EasyIMS **HSS adapter** talks to it. The adapter compensates for its gaps:
- it forces AKAv1-MD5;
- it deregisters with RTR before a disable or delete;
- it creates an idempotent APN placeholder;
- it allows one MSISDN per subscriber;
- it validates IMPIs.

## Consequences

- K/OPc sit in plaintext in pyHSS's database. We mitigate with DB isolation, encrypted backups and a full-disk-encryption recommendation, and we propose at-rest encryption upstream.
- The HSS sits behind EasyIMS's adapter (`internal/subscribers`: it reads pyHSS's database, never the key columns, and writes through pyHSS's REST API), so a different HSS can replace it later.
- EasyIMS's fixes live as local patches in `packaging/pyhss/patches/` (0001–0008), each stating its reason; `install-pyhss.sh` applies them to the pinned release.
