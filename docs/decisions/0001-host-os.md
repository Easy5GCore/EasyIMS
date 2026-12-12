# ADR-0001: Host OS: Ubuntu 26.04 LTS primary, 24.04 LTS (HWE) secondary

- **Status:** Accepted for Ubuntu 26.04 LTS, which is built: `packaging/install.sh` refuses other releases unless `--force-os` is given. The 24.04 LTS (HWE) secondary target is not built or tested
- **Date:** 2026-12-10
- **Research:** [09-host-os-networking.md](../research/09-host-os-networking.md) §A1, [02-hss-pyhss.md](../research/02-hss-pyhss.md), [05-rtpengine.md](../research/05-rtpengine.md)

## Context

EasyIMS runs natively and needs current versions of Kamailio (6.1), rtpengine (26.0 LTS with `nft_rtpengine`), pyHSS 2.0.x (Python ≥3.11), PostgreSQL, Valkey and systemd. The brief prefers an Ubuntu Server LTS baseline.

## Options considered

| Option | Pros | Cons |
|---|---|---|
| Ubuntu 26.04 LTS | Support to 2031 (ESM 2036). Kernel 7.0, systemd 259, Python 3.14, PostgreSQL 18, Valkey 9 in main, chrony with NTS by default. pyHSS 2.0.2 `.deb` builds for it. deb.kamailio.org and dfx.at both publish for it | Newer, so fewer field reports. The rtpengine DKMS build on 7.0 is not yet proven |
| Ubuntu 24.04 LTS | Large installed base | Archive Kamailio 5.7.4 and rtpengine 11.5 are too old. The DKMS module broke twice on HWE kernels. No pyHSS `.deb` for it |
| Debian 13 | Stable 6.12 kernel; no netplan | Shorter regular support. No netplan/cloud-init import path. Not the brief's preference |

## Decision

Ubuntu **26.04 LTS on its GA kernel** is the primary target. Ubuntu **24.04 LTS on the HWE 7.0 kernel** is the secondary target, added in Phase 8. Both use the same pinned upstream component versions from the EasyIMS APT snapshot. Debian 13 stays design-compatible but is not tested at launch.

## Consequences

- One set of config templates serves both targets, because component versions are identical.
- CI must build the rtpengine DKMS module against every supported kernel. HWE kernels on 26.04 are unsupported until CI passes on them.
- pyHSS on Python 3.14 must be proven in Phase 8 (R-04); the fallback is an EasyIMS-built venv package.
