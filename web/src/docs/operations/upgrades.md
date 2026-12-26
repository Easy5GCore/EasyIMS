---
title: Upgrades
summary: How a new release reaches this EasyIMS. EasyManager (or an administrator with a token) pushes a signed release tarball to the API, the node verifies it and the root agent installs it, standby first on a pair. The endpoints, the safety backup, the automatic rollback, and install.sh over SSH as the break-glass way.
order: 7.9
routes: [/system]
tags: [upgrade, release, release push, install, rollback, release key, signature, sha256, ed25519, offline, standby first, safety backup, easymanager, install.sh, break-glass, job, release-keys.d]
---

An upgrade is an API call. The release is pushed to this node, the node checks it, and its root agent installs it. Nothing needs a shell on the node, and a pair is upgraded **standby first**, so the active node keeps serving.

## How it works

1. **Push**: `POST /api/v1/system/releases` uploads the release tarball (`make dist`). The node checks its signature against the keys in `/etc/easyims/release-keys.d/`, or the sha256 the owner (EasyManager) pinned for an unsigned build. The root agent unpacks it into `/var/lib/easyims/releases/<version>/` only after every file matched the sha256 in its manifest. Nothing is installed.
2. **Install**: `POST /api/v1/system/upgrade {"version": "..."}` takes a local safety backup, runs the staged release's installer (`install.sh --yes --upgrade --offline --job <id>`) and waits for the node to come back healthy.
3. **Watch**: `GET /api/v1/system/upgrade` answers across the restart of the API (it reads the job file): state, step, progress 0 to 100, the log tail, the result.
4. A release that fails to install, or that does not come up healthy, is replaced by the previous one by the node itself.

## What you need

| | |
|---|---|
| Permission | `system.power` (the admin role, and EasyManager's token) to push, install, roll back or delete a release; `system.read` to list and to read the status. |
| Release key | The public key of whoever signs releases, as `/etc/easyims/release-keys.d/<name>.pub`. A release is trusted when a key there verifies its signature. |
| Unsigned builds | Only the owner token may push one, with the sha256 it built in the `X-Release-SHA256` header. An administrator cannot. |
| Pair | The ACTIVE node of a pair refuses an upgrade (`409 upgrade.active_node`) unless `force` is true. The standby takes it from the owner token with no switchover. |

## Endpoints

| | |
|---|---|
| `GET /system/releases` | Staged, installed and previous releases, with who signed them and their manifest. |
| `POST /system/releases` | Upload a tarball (`application/gzip`, up to 2 GiB). Headers `X-Release-SHA256` and, optionally, `X-Release-Signature`. |
| `DELETE /system/releases/{version}` | Delete a staged release (not the installed or the previous one). |
| `POST /system/upgrade` | Install a staged release: `version`, `expect_current`, `safety_backup` (default true), `allow_downgrade`, `force`. |
| `GET /system/upgrade` | The current or last install or rollback. |
| `POST /system/upgrade/rollback` | Install the previous release again. It does not restore the database: restore the safety backup if the release ran a migration. |

The full contract, the error codes and the order of a pair upgrade are in the repository guide `docs/guides/upgrade.md`.

## The safety backup

Before it changes anything, the node makes a full backup (see [Backup and restore](/docs/operations/backup-and-restore)). Its name is in the upgrade's result. Its passphrase is a random value kept root-only in `/var/lib/easyims/release-safety/<backup>.passphrase`; the backup never leaves the host. If the backup cannot be made, nothing is installed (`release.backup_failed`).

## Offline releases

A plain release compiles the Kamailio modules and fetches pyHSS (GitHub, PyPI) on the node. A release built with `make dist OFFLINE=1` carries both prebuilt, so an upgrade needs no internet. The prebuilt Kamailio modules are tied to the kamailio package version they were compiled against: another version is refused (`--offline`) rather than loaded. Details in the repository guide `docs/guides/upgrade.md`.

## Break-glass: install.sh over SSH

If the API cannot be reached, extract the release on the node and run `sudo ./install.sh --yes --upgrade` (add `--offline` for a release built with `OFFLINE=1`: it carries the prebuilt Kamailio modules and the pyHSS bundle and needs no internet). It refuses a host with no EasyIMS on it. On a node of a pair upgrade the standby first.
