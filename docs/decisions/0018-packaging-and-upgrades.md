# ADR-0018: Packaging: a signed APT repository with release snapshots, `install.sh` bootstrap, backup-first upgrades

- **Status:** Proposed. Repository hosting is open (Q4)
- **Date:** 2026-12-10
- **Research:** [10-supporting-services.md](../research/10-supporting-services.md) §B6
- **Architecture:** [14-installation-and-upgrades.md](../architecture/14-installation-and-upgrades.md)

## Context

Installation should be one command. Component versions must be tested together. Upgrades need a backup, migrations, re-validation and rollback, on hosts without filesystem snapshots.

## Options considered

| Option | Pros | Cons |
|---|---|---|
| **Signed APT repo (aptly) with a release = snapshot, mirroring pinned upstream packages** | Native dependency handling. Exact version sets. Rollback through pinned versions | We operate a repository and must mirror the GPL sources |
| Tarball installer | No repository | Reinvents dependency handling; hard to upgrade |
| Install upstream repos directly | Less hosting | Version drift between Kamailio, rtpengine and pyHSS; untested combinations |

## Decision

- **Repository:** an aptly-built, signed deb822 repository. Each EasyIMS release is a **snapshot** containing EasyIMS packages plus pinned, mirrored Kamailio 6.1.x, rtpengine 26.0 and pyHSS 2.0.2, and patched OpenXCAP and conference packages when enabled. Matching source packages are mirrored too.
- **`install.sh`:** pre-flight checks, add the repository, install the `easyims` metapackage, print the URL and setup token. Everything else happens in the setup wizard.
- **Migrations:** run as an explicit goose oneshot, never inside `postinst`.
- **Upgrades:** backup → pre-flight → install the snapshot → migrate → re-render → verify. Rollback is a package downgrade plus DB restore, then re-verification.

## Consequences

- We must operate and sign the repository. GitHub Pages' size limit and terms may push us to object storage (Q4).
- An SBOM and checksums are published per release.
