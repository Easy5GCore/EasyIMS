# ADR-0034: Scheduled, off-host backups: schedules in easyims-api, unattended encryption by stored passphrase or age public key, SFTP, S3 and path targets, verified uploads

- **Status:** Accepted (owner selection for phase 7, 2026-12-14); built
- **Date:** 2026-12-14
- **Deciders:** project owner, architect
- **Relates to:** ADR-0032 (backup and restore; its format, agent operations and restore are extended, not changed), ADR-0012 (privileged agent), ADR-0015 (secret store and KEK), ADR-0018 (backup-first upgrades), architecture [§6 Backups and restore](../architecture/14-installation-and-upgrades.md#6-backups-and-restore)

## Context

ADR-0032 made backups something an administrator does by hand: a passphrase typed at the time, a
file on the host, a download. The same ADR listed "off-box targets (SFTP, S3) and schedules" as not
built. A backup that depends on a person remembering, and that lives on the disk it protects, does
not survive the failures backups are for. The owner asked for backups on a schedule that are copied
off the host without anyone present.

Constraints carried over: a backup holds every secret and every subscriber's keys, so what is
sent away must be encrypted before it leaves the host and the credentials for the targets must
not be readable through the API or GUI; easyims-api is unprivileged and sandboxed (it can't read the
backup store or write outside its state directory); only one backup runs at a time; a restart must
neither lose nor repeat a scheduled run; and every setting is in the GUI.

## Options considered

1. **Unattended encryption.** (a) A passphrase kept in the secret store; (b) an age X25519 public
   key on the host (the identity stays with the administrator); (c) both offered.
2. **Where the scheduler lives.** (a) The agent (root, has the store); (b) easyims-api, starting the
   existing jobs; (c) a systemd timer calling `easyimsctl`.
3. **Who talks to the targets.** (a) The agent for all of them; (b) easyims-api for SFTP and S3, the
   agent for local paths.
4. **S3 client.** (a) A small SigV4 client of our own; (b) `minio-go`.
5. **Verification.** (a) Trust the upload's success; (b) size only; (c) size and SHA-256 read back
   from the target.

## Decision

1. **Both encryption modes** (1c). *Stored passphrase*: written once through the API, sealed in the
   secret store (ADR-0015), never returned; the GUI says the host can open its own backups and warns
   to keep a copy, since the stored one is lost with the host. *Age public key*: the host holds only
   `age1...`; backups are age files to that recipient, so the host can make them and can't open them;
   the identity file (the secret key) is generated in the GUI or by `easyimsctl backup keygen`,
   shown once and not kept. The container format is unchanged (still age, still readable with the
   `age` tool). Restores (GUI, API, `easyimsctl backup inspect|restore`) accept a passphrase **or**
   an age identity file; the safety copy of a restore is encrypted the same way (the passphrase, or
   the identity's public key). The manual flow with a typed passphrase is unchanged.
2. **The scheduler is a ticker in easyims-api** (2b). Each schedule (full and subscribers, daily or
   weekly, at a local time of the host) is JSON in `app_settings`. Every 30 seconds the ticker asks
   whether the latest slot is later than the last slot it started and, if so, records that slot and
   starts the same `backup.full` / `backup.subscribers` job the GUI starts, with trigger
   `schedule`. Recording the slot first means a crash or restart never repeats it; a slot missed
   while the host was down runs once at the next start (one catch-up, however many were missed); a
   schedule switched on never runs for a time already passed. A failed run waits for the next slot
   and shows on the status. "Run now" starts the same job with the stored settings.
3. **Targets** (3b). *SFTP* and *S3-compatible* (S3, MinIO, Ceph, B2...) are used from easyims-api;
   a *local or mounted path* is written by the agent, because easyims-api can't write outside its
   state directory (new agent operations: write, list, delete, test; only files named like EasyIMS
   backups are touched; system directories and the backup store are refused). SFTP uses
   `pkg/sftp` over `x/crypto/ssh` with a pinned host key (fetch, compare the fingerprint, accept;
   a changed key stops uploads, as for log shipping) and key login (a key pair EasyIMS generates,
   private half in the secret store, the `authorized_keys` line shown) or a password. S3 uses
   `minio-go` v7 (4b: multipart for large files and the provider quirks are not something to
   rewrite): endpoint, bucket, prefix, region, path-style, access key (the secret key is in the
   secret store). Each target has its own retention (full and subscriber counts) and a **Test
   connection** that logs in, writes, lists and deletes a small file.
4. **Verified uploads** (5c). The backup is streamed from the agent through easyims-api to the target
   (never staged on disk by easyims-api) while its SHA-256 is computed and compared with the one the
   agent recorded; SFTP and path uploads go to a hidden temporary name, are renamed into place and
   then read back from the target and hashed. S3 checks the size and the server's checksum, and by
   default downloads the object again to hash it (a per-target switch turns that off to save egress).
   A copy that doesn't match is deleted and the upload counts as failed. Retention runs after a
   verified upload and deletes only files of the same kind made on this host (other hosts', other
   kinds' and safety copies are never listed).
5. **Failures are recorded**, not retried silently: every run keeps its job id, each target's result
   (verification method, files pruned, error) in the run history (the last 30), and the audit log
   (`backup.run`, `backup.upload`, `backup.schedule`, `backup.target.*`; never a secret). Targets are
   attempted independently: one failing doesn't stop the others, and the run is marked failed.
6. **Status** is `GET /backup/status`: per schedule, the last run, last good, next run and problems.
   The Overview has a **Last good backup** card (the newest scheduled full backup, or the newest
   stored one when no schedule exists); the Health page shows a **Scheduled backups** function that
   warns when the last good backup is older than twice the interval (a never-succeeded schedule counts
   from when it was switched on) or the last upload failed.
7. **Permissions**: all of it needs `backup.full`; subscriber schedules and runs also need
   `backup.subscribers` (the file holds every subscriber's keys and leaves the host). Both are
   admin-only, unchanged.

## Consequences

- With the stored passphrase, root on the host can read the passphrase (through the KEK) and open
  its own backups; the age public key mode exists for sites where a compromised host must not expose
  its older backups. Either way the file is encrypted before it leaves the host.
- Losing the age identity file loses every backup made to it. The GUI says so and requires a
  confirmation when generating one.
- Uploads pass through easyims-api's memory in small chunks and cost the target's bandwidth twice
  when the S3 read-back is on. A backup of several GB takes minutes to upload; the job shows it.
- Restoring from a target is: download the file from the target, then use Upload and restore (or
  `easyimsctl backup restore FILE`). Restoring directly from a target is not built.
- A restore replaces the settings with the backup's, schedules and targets included; their secrets
  come with the secret store. After moving to a new host, review the targets (the SFTP host keys are
  pinned per server and travel with the settings).
- New dependency: `minio-go` v7 and its small dependencies (all Apache-2.0, MIT or BSD) in CREDITS.md
  and THIRD_PARTY_NOTICES.md.

## Live tests

See the amendment below once the dev-host run is recorded.
