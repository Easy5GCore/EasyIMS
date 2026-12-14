# Installation and upgrade architecture

- **Status:** Proposed (Phase 0). Distribution, upgrades and backups (§2, §5, §6) are open: the repository hosting question (Q4, [ADR-0018](../decisions/0018-packaging-and-upgrades.md)) is unanswered, and none of them is built. What is built is `packaging/install.sh`. It runs from an extracted release directory (`sudo ./install.sh [--listen ADDRESS] [--port PORT] [--no-observability] [--yes]`) on Ubuntu 26.04 amd64 only, installs from the Ubuntu archive per [ADR-0022](../decisions/0022-align-with-reference-vm103.md) (Kamailio, rtpengine, BIND, Asterisk 22, MariaDB, Redis, chrony, nftables, FRR, and Prometheus with Grafana unless `--no-observability`), builds the Kamailio modules on the host ([ADR-0024](../decisions/0024-pcscf-modules-from-upstream-master.md)), installs pyHSS 2.0.2 and the VectorCore SMSC with EasyIMS's patches, and upgrades in place when run again. It is how the dev lab's EasyIMS VM is installed
- **Date:** 2026-12-10
- **Evidence:** research notes 09-host-os-networking.md §A1 and 10-supporting-services.md §B6 (local, not published)
- **Decisions:** [ADR-0001](../decisions/0001-host-os.md), [ADR-0018](../decisions/0018-packaging-and-upgrades.md)

## 1. Supported platforms

| Target | Status | Notes |
|---|---|---|
| **Ubuntu 26.04 LTS** (kernel 7.0 GA, systemd 259, Python 3.14, PostgreSQL 18, Valkey 9) | **Primary** | Standard support to May 2031, ESM to 2036. pyHSS 2.0.2 `.deb` builds for it. deb.kamailio.org and dfx.at both publish for resolute. |
| Ubuntu 24.04 LTS on the HWE 7.0 kernel | Secondary (from Phase 8) | The archive's Kamailio 5.7.4 and rtpengine 11.5 are too old, so the same pinned upstream packages are used. The noble rtpengine DKMS broke twice on HWE kernels before; CI must cover it. |
| Debian 13 | Design-compatible, not a launch target | No netplan or cloud-init import path needed. |
| amd64 | Primary | arm64 is a stretch goal: Kamailio and pyHSS have arm64 builds; rtpengine arm64 is to be verified. |

**Minimum resources:** 4 vCPU, 8 GB RAM, 40 GB disk. Recommended: 8 vCPU, 16 GB. To be confirmed by Phase 8 performance testing.

*As built: `install.sh` refuses anything but Ubuntu 26.04 on amd64 (`--force-os` tries another release, unsupported), and a host with less than 4 GB of memory or 8 GB free on `/`. Ubuntu 24.04 is not built for.*

## 2. Distribution

- **One signed APT repository** (deb822 `.sources`, `Signed-By=`), built with **aptly**. It contains:
  - **EasyIMS packages:** `easyims-api`, `easyims-agent`, `easyims-ui`, `easyims-utgw`, `easyims-kamailio-scripts`, `easyims-archive-keyring`, and the metapackage `easyims`.
  - **Pinned, mirrored upstream packages:**
    - Kamailio 6.1.x from deb.kamailio.org;
    - rtpengine 26.0 from dfx.at;
    - pyHSS 2.0.2 from Osmocom OBS;
    - OpenXCAP plus the EasyIMS patch set, rebuilt by EasyIMS because there is no 26.04 build;
    - the chosen conference focus;
    - a patched Kamailio build only if needed (ADR-0009).

  Each EasyIMS release maps to an **aptly snapshot**, so every component version is tested together. The matching source packages are mirrored to meet GPL source obligations.
- **Hosting:** GitHub Releases plus Pages to start. GitHub Pages has a soft limit of about 1 GB and terms that may not fit a long-lived APT repo (Q4). The alternative is object storage, such as Cloudflare R2 or S3, behind a fixed hostname.
- Ubuntu archive packages are used for everything else: PostgreSQL 18, Valkey, BIND9, chrony, nftables, Python dependencies, and `libavcodec-extra` (only with the opt-in codec pack). *(Amended: MariaDB and Redis replace PostgreSQL and Valkey (ADR-0022). `libavcodec-extra` is not used. The PSTN gateway's `asterisk`, `asterisk-modules` and `asterisk-core-sounds-en-wav` come from the archive, with AMR (ADR-0025).)*

## 3. Installation flow

```bash
curl -fsSL https://<repo-host>/install.sh | sudo bash      # or: download, inspect, then sudo ./install.sh
```

`install.sh` is short and readable. It does no configuration of its own: everything beyond package installation happens in the setup wizard.

*As built: there is no APT repository or `easyims` package yet. `install.sh` runs from the extracted release (`make dist` builds one), installs the archive packages and EasyIMS's binaries and units directly, keeps the stock Kamailio, BIND and Asterisk services stopped until the IMS is deployed, and prints the web UI's address (port 8443 by default, on the address given or that of the default route's interface) and a one-time setup token. The API runs the database migrations when it starts. The steps below are the Phase 0 design.*

1. **Pre-flight**, printing a clear report and refusing on blockers:
   - OS and version, CPU architecture, RAM, disk, kernel version and headers available (for DKMS), Secure Boot state;
   - existing listeners on the default ports;
   - NetworkManager or ifupdown present;
   - Docker present (warning only);
   - Open5GS installed on this host (warning: co-location is not a supported deployment);
   - another Kamailio, rtpengine or pyHSS install.
2. Add the EasyIMS keyring and `.sources`, then `apt-get install easyims`.
3. The `easyims` package `postinst` does only idempotent, safe work:
   - creates service users and directories;
   - initialises the PostgreSQL databases and roles (Unix-socket peer auth);
   - generates the KEK with `systemd-creds` and the internal CA;
   - installs the EasyIMS-owned systemd units (all IMS NF units are **installed but disabled**);
   - loads a minimal firewall that allows SSH and the management port from anywhere, until setup narrows it;
   - starts `easyims-api` and `easyims-agent`.
4. **Secure Boot:** if it is on and the rtpengine DKMS module is unsigned, the installer walks the admin through MOK enrollment (needs console access once). If the admin skips it, media runs in userspace mode and the UI says so.
5. The script prints the management URL, the CA fingerprint, and a one-time setup token. The **setup wizard** in the browser needs that token to create the first admin.

Database migrations run as an explicit `easyims-migrate` step (a goose oneshot unit), not inside `postinst`, so a failed migration never leaves dpkg half-configured.

## 4. Setup wizard (first login)

*As built: the first page creates the administrator with the setup token. The IMS is then set up on the **IMS setup** page (network identity, addresses, packet core, services, review, deploy), the host network on **Network**, and the core's side from the **Packet core** page's requirements sheet. There is no built-in test call; see [12 §7](12-management-plane.md#7-diagnostics-engine-and-run-ims-health-check).*

1. **Admin account:** create it, with MFA enrolment recommended.
2. **Network discovery:** shows the interfaces and addresses found and the netplan import preview. **Takeover** runs as the no-op transaction with confirm ([09 §4](09-network-management.md)).
3. **Management binding:** address, certificate (internal CA, ACME or upload), and allowed management sources.
4. **IMS identity:** PLMN (MCC/MNC), IMS domain (derived, overridable), and an internal addressing preview (`127.0.10.0/24`, generated ULA /48).
5. **Core connection:** the wizard from [08 §3](08-core-network-integration.md), with the Open5GS preset by default. It ends with the core requirements sheet for the user to apply to their core.
6. **Access and media bindings:** the P-CSCF access address, rtpengine access media, and the IPsec on/off default.
7. **DNS and time:** upstream resolvers, the IMS zone preview, and chrony servers (NTS by default).
8. **Initialise components:** pyHSS (database, config, iFC templates), DNS, Kamailio instances, rtpengine, TAS. It shows per-component progress. Each step runs through the config engine, so it is validated, verified and rolled back on failure.
9. **Optional modules:** PSTN (opens the carrier wizard), Ut/XCAP, conference, codec pack.
10. **Validation:** runs the full **IMS Health Check**, including test registration and a test call between two auto-created diagnostic subscribers.
    - **"Ready"** means no failures, the test call passed, and the manual checklist items are acknowledged.
    - **"Degraded"** is shown with the list of failing items.
    - **"Not ready"** is shown when a baseline component is unhealthy.

## 5. Upgrades

| Step | Detail |
|---|---|
| 1. Check | *Administration → Software Updates* shows available EasyIMS releases, which are aptly snapshots, with release notes, component version changes, migration notes, and whether NF restarts are disruptive |
| 2. Pre-upgrade backup (always) | `pg_dump` of all EasyIMS-owned databases (EasyIMS, pyHSS, Kamailio tables), the `/etc/easyims` tree, the generated configs, the network snapshots and the installed package versions. Encrypted with the recovery key; local plus optional off-box copy |
| 3. Pre-flight | Disk space, kernel headers for DKMS, and no pending network transaction |
| 4. Install | `apt-get install` pinned to the new snapshot, run by the agent with the output streamed to the UI. Upstream conffiles are never edited, so there are no dpkg prompts |
| 5. Migrate | `easyims-migrate up` with goose, run transactionally. On failure, stop and restore the dump |
| 6. Re-render | The config engine re-renders every artifact for the new templates, validates, and applies in dependency order. Disruptive restarts can be scheduled |
| 7. Verify | Full health check, compared with the pre-upgrade report. A regression offers rollback |
| 8. Rollback | Downgrade the packages to the previous snapshot (`apt-get install pkg=version` from the retained snapshot), restore the DB dump (or run a goose `down` where it is safe), re-render the previous generation, verify |

- **Kernel and DKMS:** after a kernel update, the agent checks that `nft_rtpengine` is built for the running kernel. The UI shows "kernel module missing for <kernel>, media in userspace" until it is fixed.
- **No LVM or btrfs snapshots:** the host used for testing has no free volume-group space. Rollback relies on package pinning plus backups.

## 6. Backups and restore

> Built per [ADR-0032](../decisions/0032-backup-and-restore.md), which differs from this plan: a
> passphrase (age, scrypt) instead of a recovery key, manual backups with a keep count rather than
> schedules, downloads rather than SFTP/S3 targets, and the host's network kept on restore (the
> backup's offered as a pending change) rather than re-mapped interactively. The rest of this
> section is the original plan.

- **Scheduled backups:** databases, configuration and audit-chain head, encrypted with the recovery key. Retention is configurable, and off-box targets can be SFTP or S3-compatible.
- **Restore:** onto the same or a new host. A different host requires the recovery key. The restore re-renders and verifies, and the network model is re-mapped interactively if interface names differ.
- **Auditing:** every backup and restore is audited.
