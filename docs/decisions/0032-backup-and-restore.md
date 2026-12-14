# ADR-0032: Backup and restore: passphrase-encrypted age archives made by the agent, subscriber backups with keys, and Open5GS dump import

- **Status:** Accepted (owner directive, 2026-12-14). Built, with unit tests; tested live on the dev VM, including a full restore (see the amendments).
- **Date:** 2026-12-14
- **Deciders:** project owner, architect
- **Relates to:** ADR-0012 (privileged agent), ADR-0014 (configuration engine), ADR-0015 (systemd-creds KEK; its "recovery key" is replaced, for backups, by the KEK travelling inside the passphrase-encrypted backup), ADR-0018 (backup-first upgrades), ADR-0026 (confirm-or-rollback network changes, version history), architecture [§6 Backups and restore](../architecture/14-installation-and-upgrades.md#6-backups-and-restore)

## Context

The owner asked for: a full backup and restore of EasyIMS; a separate subscriber-only backup with
the key material; and a subscriber import from a raw Open5GS MongoDB dump, with example commands to
make it. Until now the installation guide said "no built-in backup or restore yet", and a database
copied by hand could not be used on another host: the secrets in the `easyims` database are
encrypted with a key-encryption key (KEK) that `systemd-creds` seals to the host.

Constraints: backups hold every subscriber's K/OPc, carrier passwords and private keys; EasyIMS's
API runs unprivileged and can't read the other databases' files or the sealed KEK; a restore
replaces the database the API itself runs on; and nothing may apply unvalidated IMS configuration
or change the host's network without the confirm-or-rollback window.

## Options considered

1. **Encryption.** (a) Our own AES-GCM container; (b) age with a passphrase (scrypt);
   (c) OpenPGP; (d) a separate recovery key exported at install time (architecture §6).
2. **Who makes it.** (a) The API, with database grants for every schema; (b) the root agent,
   which can read everything and seal the KEK.
3. **Restore of IMS configuration.** (a) Restore the rendered files as they are; (b) restore the
   database, then deploy the restored site through render, validate and apply.
4. **Network.** (a) Restore it; (b) keep the host's, offer the backup's as a pending change.

## Decision

1. **Format: age, scrypt recipient, over a gzip tar** (1b). `manifest.json` first (format
   `easyims-backup` v1, kind, host, version, options, counts, every part and what a restore does
   with it), `SHA256SUMS` last; every file is verified before a restore uses it; a newer format
   version is refused. The passphrase is at least 12 characters and never stored; the GUI offers a
   generated one. age is a small, audited, standard format: an operator can open a backup with the
   `age` tool on any machine, which (a) and (c) do not give as simply, and (d), ADR-0015's recovery key
   (never built), would add a second secret to lose without removing the first. Names: `easyims-<host>-<UTC>.easyims-backup` and
   `.easyims-subscribers`.
2. **The agent makes and restores full backups** (2b), into `/var/lib/easyims-backups` (0700). It
   dumps the six databases with `mariadb-dump --single-transaction`, copies `/etc/easyims` (not
   `credentials/`), the EasyIMS, MMTel and charging-gateway state (not `build/`), the SMSC, Asterisk
   and Grafana SQLite databases with SQLite's online backup, and the KEK through
   `systemd-creds decrypt`. Never Prometheus. Call traces and job history are included only on
   request (default off: schema only); sessions are always schema only. While it works, parts are
   staged encrypted to an ephemeral key held in memory, and SQLite copies go through `/dev/shm`: no
   plaintext secret is written to disk. Old backups beyond a GUI-set count (full 5, subscribers 10)
   are pruned; the two newest pre-restore safety copies are kept apart.
3. **Restore** (3b): upload (size limit in the GUI) and passphrase; decrypt and verify into staging
   (encrypted); preview with warnings; type the host name; safety copy; stop the services; restore
   databases, files, SQLite and the KEK (re-sealed for this host); start; then easyims-api, on the
   restored database, redeploys the restored site through the normal deployment job before it
   starts watching files. Hand edits recorded in the restored history are merged as on the backup's
   host; live files that history doesn't know are replaced. Sessions are deleted (everyone signs in
   again). Progress is a status file the agent owns, so it survives the API restarting and its
   database being replaced; a token-gated public status route lets the GUI follow it without a
   session. `easyimsctl backup create|inspect|restore` does the same from the shell.
4. **Network** (4b): `easyims.yaml`, `firewall.nft` and the network change records stay as the host
   has them. A differing restored network model is stored as pending and shown on the Network page,
   to load into the editor and apply through the confirm-or-rollback window, or dismiss.
5. **Subscriber backups** are made by the API from pyHSS and the `mmtel` database (keys included,
   so the permission is admin-only), stored by the agent beside full backups, and restored after a
   per-subscriber comparison in one of three modes: add missing (default), add and update (SQN only
   moves forward), replace all (typed confirmation). Results per subscriber; the audit records IMSIs
   and counts, never keys.
6. **Open5GS dump import**: `mongodump --archive` (gzip or not), `subscribers.bson[.gz]`, and
   tar, tar.gz or zip of a dump directory, parsed in memory, held server-side for at most 30
   minutes and dropped after the import. The scan and import reuse the live-MongoDB path. The GUI
   and the guides show the commands to make the dump (package install, Docker, remote `--uri` with
   the password prompted, Kubernetes, `--out` directory).
7. **Permissions** `backup.full` and `backup.subscribers`, admin only; every create, download,
   delete and restore is audited without secrets.

## Consequences

- A full backup is the most sensitive file EasyIMS produces: it carries the KEK in the clear inside
  the age archive. The docs say so wherever a backup is made or downloaded.
- Moving EasyIMS to a new host is install, restore, then review the Network page. The IMS
  configuration fails validation (and nothing is applied) if the new host lacks the addresses.
- A restore drops calls for a few minutes; the safety copy gives a way back.
- Off-box targets (SFTP, S3) and schedules from architecture §6 were not built here; downloads were
  the off-box path (they are now built: [ADR-0034](0034-scheduled-off-host-backups.md)). ADR-0018's
  backup-first upgrade can call the same agent operation.
- `sqlite3` joins the host packages.

## Amendment (2026-12-14): as built

Deviations from the original brief, all to reduce risk:

- Staging during create and verify is encrypted to an in-memory key rather than plain files in a
  root-only directory.
- `easyimsctl backup inspect` verifies the whole archive (decrypt and every checksum) without
  extracting it.
- The subscriber restore is synchronous (results in the response); the full restore is a job in
  the agent.
- `easyimsctl backup` goes through the agent, so the CLI and the GUI share one implementation and
  one lock.
- A verified backup whose preview is closed is dropped at once (`DELETE /backups/full/inspect/{stage}`),
  and the agent sweeps expired stages and unused uploads every minute.

## Amendment (2026-12-14): live tests on the dev VM

On the dev VM (10 subscribers, real phones registered through the lab core):

- Subscriber backup made and downloaded (SHA-256 matches the listing); restored in add-missing
  mode: 10 identical, 10 skipped, no warnings.
- The lab's full Open5GS `mongodump --archive --gzip` (17 MB, every collection) was read as an
  archive: 11 subscribers in `open5gs` (the same 11 as a separate export), 6 already in the HSS, 5
  blocked (3 without an MSISDN, 2 without the `ims` APN). Not imported; the dump was dropped.
- Full backup with defaults: 33 MB in 14 s (the `easyims` dump is 245 MB, mostly configuration
  history); downloaded, verified with `easyimsctl backup inspect` (281 files, every checksum).
  Neither the passphrase nor a key appears in the job, its events, the audit log or the journals.
- Full restore of a same-host backup through the GUI: 50 s from confirmation to "Restore complete",
  including the safety copy and the redeploy (render, 8 checks, no file changes). Afterwards sign-in
  works, all 10 health cards are healthy, the subscriber count is unchanged and the site preview is
  ready. Restarting the P-CSCF dropped the phones' IPsec contacts after ten failed keepalives (as
  after any deploy that restarts it); three phones re-registered within 15 minutes and the P-CSCF
  was back to its 4 registered contacts 18 minutes after the restore.
