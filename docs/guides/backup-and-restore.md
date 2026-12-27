# Backup and restore

EasyIMS makes encrypted backups of itself and of its subscribers, and restores them onto the same
host or a new one. This guide covers what a backup holds, how to make and keep one, how a restore
works, the command line, and importing subscribers from an Open5GS dump. The same material is in the
GUI under **Docs → Operations → Backup and restore**.

## Contents

- [Two kinds of backup](#two-kinds-of-backup)
- [What a full backup holds](#what-a-full-backup-holds)
- [Making a backup](#making-a-backup)
- [Keeping backups](#keeping-backups)
- [Scheduled and off-host backups](#scheduled-and-off-host-backups)
- [Restoring a full backup](#restoring-a-full-backup)
- [Mock restore](#mock-restore)
- [Moving EasyIMS to a new host](#moving-easyims-to-a-new-host)
- [Subscriber backups](#subscriber-backups)
- [Importing subscribers from an Open5GS dump](#importing-subscribers-from-an-open5gs-dump)
- [The file format](#the-file-format)
- [Troubleshooting](#troubleshooting)

## Two kinds of backup

| Kind | File | Holds | In the GUI | Permission |
|---|---|---|---|---|
| Full | `easyims-<host>-<UTC time>.easyims-backup` | Everything needed to rebuild this EasyIMS | System → **Backup & restore** | `backup.full` |
| Subscribers | `easyims-<host>-<UTC time>.easyims-subscribers` | Every subscriber with its keys and services | Subscribers → **Backups** | `backup.subscribers` (restoring also `subscribers.write`) |

Only the built-in `admin` role has the two backup permissions. Both kinds are encrypted with a
passphrase of at least 12 characters, which EasyIMS never stores when you make a backup by hand
(scheduled backups use a stored passphrase or an age public key, see below).

## What a full backup holds

| Part | Source | On restore |
|---|---|---|
| EasyIMS's database `easyims` | MariaDB, `mariadb-dump --single-transaction` | Restored; sign-in sessions are emptied |
| The HSS's database `ims_hss_db` (subscribers, keys, APNs, IMS profiles) | MariaDB | Restored |
| `pcscf`, `icscf`, `scscf` (Kamailio), `mmtel` (supplementary services) | MariaDB | Restored |
| `/etc/easyims` (without `credentials/`) | Files | Restored, except `easyims.yaml` and `firewall.nft` |
| `/var/lib/easyims` (without `build/`) | Files: web UI certificate, appliance CA | Restored, except `net/` |
| `/var/lib/easyims-mmtel`, `/var/lib/easyims-chfgw` | Files | Restored |
| SMSC, Asterisk, Grafana databases | SQLite, online backup | Restored |
| The key-encryption key (KEK) | Read with `systemd-creds decrypt` | Sealed again with `systemd-creds encrypt` for this host |

Call traces and job history (`trace_messages`, `trace_dialogs`, `job_events`, `job_files`) are
included only with **Include call traces and job history**; otherwise those tables are backed up
empty. The audit log and the configuration history are always included. Prometheus data is never
included.

While a backup is made, the database dumps and the SQLite copies are staged on disk encrypted to a
key that exists only in the agent's memory, and the SQLite copies are taken in RAM: no plaintext
dump, SIM key or private key is written to disk.

> [!IMPORTANT]
> A full backup holds every secret EasyIMS has, the KEK included. Anyone with the file and the
> passphrase has all of them.

## Making a backup

**GUI:** System → **Backup & restore** → **Make a backup**. Choose whether to include call traces
and job history, then a passphrase: **Generate** gives a random one (30 characters, about 148 bits)
with a copy button, or type one twice. Tick that you saved it. The backup runs as a job (listed on
the Jobs page) while EasyIMS keeps working; no service stops.

**Command line**, as root on the host:

```sh
sudo easyimsctl backup create                       # asks for the passphrase twice
sudo easyimsctl backup create --include-history --passphrase-file /root/backup.pass
```

`--passphrase-file` reads the first line of the file; keep it mode 600. The backup is stored in
`/var/lib/easyims-backups/`, and the command prints its path and SHA-256.

## Keeping backups

Backups are kept in `/var/lib/easyims-backups/` (mode 700, root only) and listed in the GUI with
what they hold and the SHA-256 of the file. **Download** copies one to your computer; check it with
`sha256sum`. Keep copies off the host and the passphrase in a password manager, apart from them.

| Setting (Backup & restore → Settings) | Default | Meaning |
|---|---|---|
| Full backups to keep | 5 | Older full backups beyond this many are deleted when a new one is made; 0 keeps all. The two newest safety copies made before restores are kept apart. |
| Subscriber backups to keep | 10 | The same for subscriber backups. |
| Largest upload (MB) | 2048 | The largest file the GUI accepts for a restore (Open5GS dumps: at most 512 MB). |

## Scheduled and off-host backups

System → **Backup & restore → Scheduled backups** makes full and subscriber backups on a schedule
without anyone present, and copies them to targets off the host.
Everything needs `backup.full`; subscriber schedules and runs also need `backup.subscribers`.

**Schedules.** Each kind is off by default; switch it on, choose daily or weekly (and the weekday),
a time on the host's clock, and the targets to copy to (none keeps the backup on the host only; the
host's own retention, above, still applies). A schedule that is switched on never runs for a time
already passed; after downtime one catch-up backup is made; a restart never repeats a backup.
**Run now** makes one with the same settings. A failed run waits for the next time and is shown.

**Encryption without a person.** Choose how scheduled backups are encrypted:

| Mode | The host holds | Restore with |
|---|---|---|
| Stored passphrase | The passphrase, in the secret store (sealed by the KEK); never returned by the API or GUI | The passphrase |
| Age public key | Only the public key (`age1...`): it can make backups but not open them | The age identity file (the secret key) |

Make a key pair with **Generate a key pair** (the secret half is shown once and not kept),
`easyimsctl backup keygen --output FILE` or `age-keygen`. Keep the passphrase, or the identity
file, away from the host: the stored passphrase is lost with the host and a backup made to a public
key can't be opened without its identity. The file is the usual age file either way
(`age -d -i identity.txt FILE | tar -tz`). Restores accept either: the **Age identity file** choice
in the restore dialogs, `easyimsctl backup inspect|restore --identity-file FILE`, or the API's
`passphrase` field holding the identity file's text. The safety copy before a restore is encrypted to
the same passphrase or the identity's public key.

**Targets.** Each has a name, an on/off switch, **Full backups to keep** and **Subscriber backups to
keep** (0 keeps all) and **Test connection**, which logs in, writes and deletes a small file and
lists the backups there.

| Type | Settings | Notes |
|---|---|---|
| SFTP | Server, port, account, remote directory; SSH key (generated by EasyIMS) or password | **Fetch host key**, compare the fingerprint with the server's, accept it. Uploads only go to the pinned key and stop if it changes. Add the shown public key to the account's `authorized_keys` (it can be limited to SFTP). |
| S3-compatible | Endpoint (host or URL), bucket, prefix, region, path-style, access key, secret key | S3, MinIO, Ceph, B2... Path-style is needed by MinIO and most self-hosted stores. The secret key is write-only. |
| Local or mounted path | An absolute directory on the host | Written by the root agent (easyims-api is sandboxed). System directories and `/var/lib/easyims-backups` are refused. |

**Verification and retention.** The backup is streamed from the agent to the target while its
SHA-256 is computed; SFTP and path uploads are written under a hidden temporary name, renamed, and
read back from the target and hashed; S3 checks the size and, by default, downloads the object again
to hash it (switch **Download each upload again** off to save traffic). A copy that doesn't match is
deleted and the upload fails. After a verified upload the target's retention deletes the oldest
backups of this kind made on **this host** beyond the count; other hosts' files, other kinds and
anything not named like an EasyIMS backup are never touched.

**Status.** The tab shows each schedule's last good backup, last run, next run and problems, and the
last 30 runs with each target's result (the job has the full log). The Overview has a **Last good
backup** card, and the Health page a **Scheduled backups** function that warns when the last good
backup is older than twice the interval (14 days for weekly), when a schedule has never succeeded,
or when the last upload failed. Secrets (passphrase, SFTP passwords and keys, S3 secret keys) are in
the secret store and never appear in the API, the audit log or job logs.

**Restoring from a target.** Download the file from the target (the **Backups on the target** list
shows what is there), then **Upload and restore…** or `easyimsctl backup restore FILE`.

## Restoring a full backup

**GUI:** System → **Backup & restore** → **Restore…** beside a stored backup, or **Upload and
restore…** for a downloaded file. Enter the passphrase: the backup is decrypted and every checksum
verified before anything changes. The preview shows when and where it was made, by which version,
its contents and what happens to each part, and warnings (another machine, another version,
addresses this host lacks, history not included). Type the host's name to confirm.

**Command line:**

```sh
sudo easyimsctl backup inspect FILE      # decrypt, verify, show the contents; changes nothing
sudo easyimsctl backup restore FILE      # a path, or the name of a stored backup
sudo easyimsctl backup restore --passphrase-file /root/backup.pass --confirm-hostname ims1 FILE
sudo easyimsctl backup restore --identity-file ./easyims-backup.age-identity.txt FILE   # made to an age public key
easyimsctl backup keygen --output ./easyims-backup.age-identity.txt                      # a key pair for schedules
sudo easyimsctl backup create --recipient age1...                                        # a manual backup to a public key
```

The restore then:

1. backs up the host as it is (a **safety copy**, `...-pre-restore.easyims-backup`, encrypted with
   the same passphrase, or to the identity's public key); if that fails nothing changes;
2. stops easyims-api, the CSCFs, pyHSS, the MMTel TAS, the charging gateway, the SMSC, Asterisk and
   Grafana (calls and registrations drop for a few minutes; MariaDB, DNS, the network and the
   firewall keep running);
3. restores the databases, files and SQLite databases, and seals the KEK for this host;
4. starts the services; easyims-api, on the restored database, deploys the restored IMS
   configuration through the usual render, validate and apply job, which also recreates the
   database accounts the components use;
5. signs everyone out: sign in with the backup's users.

The GUI follows the restore on its own page, without a sign-in (easyims-api restarts during it).
The command line prints each step. The status is kept in
`/var/lib/easyims-backups/restore-status.json`, so it survives easyims-api restarting.

**Kept as this host has it:** the network (interfaces, addresses, routes, DNS, dynamic routing), the
web UI's listen address in `easyims.yaml`, the firewall rules (regenerated), and the host's network
change records. A restore never changes the network by itself, because a wrong address could cut
the host off. If the backup's network settings differ, the **Network** page shows them with **Load
into the editor** (then review and apply as usual, with the automatic rollback) or **Dismiss**.

If you edited configuration files by hand (Advanced mode), the restored history keeps those edits,
and the deployment merges them as on the backup's host. Live files the restored history doesn't
know (changed on this host after the backup, or a new host's defaults) are replaced.

## Mock restore

The preview of a full restore also lists, item by item, what the restore would change, before
anything is restored. **Items** shows every file, database table and secret in the backup with a
status: **Added** (in the backup, not on this host), **Removed** (on this host, not in the backup,
and the restore removes it), **Changed**, **Unchanged**, or **Kept** (the restore keeps this host's
own: the listen address, the firewall, network change records, files only this host has). Changed,
added and removed items show by default; **Show All** adds the rest. Click a row for a read-only
side-by-side diff: **Now** on the left, **Backup** on the right.

The items are the files restored against the live files, one item per database table (HSS and IMS
subscribers, the AUC, users, API tokens, settings, plan and settings versions, MMTel, the Kamailio
databases), the Kamailio, Asterisk, MMTel and SMSC configuration files the restored plan would
deploy, the SQLite databases (compared by size and sha256) and the key-encryption key. Database
rows are sorted by primary key, one line per row as `column=value`.

Nothing is restored and no dump is loaded into any database, not even a temporary one: the backup
side is read from the dump text inside the staged backup, and the current side from a fresh
read-only dump of the live database, parsed as it streams and never written to disk. Secrets (SIM
keys, passwords, password hashes, token hashes, PSKs, private keys, the KEK) are never shown: each
becomes `«secret 1a2b3c4d»`, the start of an HMAC under a random key that exists only in the agent's
memory for that preview. A changed secret shows as changed, an unchanged one as equal. A
certificate shows its subject, SANs, expiry and public-key pin; a key file only its type and
fingerprint. Each side is cut at 1 MiB (the diff says so), and binary files show their size and
sha256. The API is `GET /backups/full/inspect/{stage}/items` and `.../items/{id}` (the id is
URL-escaped), with the permission `backup.full`; closing the preview drops the stage.

## Moving EasyIMS to a new host

1. On the old host, make a full backup and download it.
2. Install EasyIMS on the new host ([Installation](installation.md)). Give it the old host's IMS
   service addresses if you can (P-CSCF, DNS, Diameter), so phones and the packet core keep working
   without changes.
3. Restore: `sudo easyimsctl backup restore FILE` right after the installation (no administrator
   needed), or create an administrator and restore in the GUI.
4. Review the Network page if the old host's network settings differ, and issue a new web UI
   certificate (System → **Certificate**) if the name or address changed.
5. Check the Health page, then that phones register again.

Restore onto the same or a newer EasyIMS version; the database is brought up to date when
easyims-api starts.

## Subscriber backups

Subscribers → **Backups** → **Back up**: every subscriber with K, OPc or OP, AMF and SQN, the SIM
secrets (PIN, PUK, ADM, ICCID and the rest pyHSS keeps), MSISDNs, packet-core and IMS profile, and
MMTel supplementary services with the phone's Ut password. Keys never reach the browser.

**Restore** opens a backup (stored or uploaded), compares it with this host, and lists each
subscriber as **not on this host**, **identical**, **different** (with what differs: keys, AMF,
numbers, APNs, services, ...) or **only on this host**. Then pick a mode:

| Mode | Effect |
|---|---|
| Add missing (default) | Creates the subscribers this host lacks; changes nothing else. |
| Add and update | Also makes the different ones match the backup. SQN only moves forward. |
| Replace all | Also deletes the subscribers that aren't in the backup. Type `REPLACE` to confirm. |

Each subscriber gets a result (created, updated, unchanged, skipped, deleted or failed, with
warnings such as an APN or template this host doesn't have). Supplementary services are restored
only when MMTel is in use. The restore is audited (`backup.subscribers.restore`) with the IMSIs and
counts, never keys.

## Importing subscribers from an Open5GS dump

When EasyIMS can't reach Open5GS's MongoDB (it listens on loopback, or the core is elsewhere),
import from a dump: Subscribers → **Import from Open5GS** → **From a dump file**. Make the dump on
the Open5GS side; every command below only reads:

```sh
# Open5GS installed from packages, on its host
mongodump --db open5gs --collection subscribers --archive=open5gs-subscribers.archive.gz --gzip

# MongoDB in Docker
docker exec <mongo container> mongodump --db open5gs --collection subscribers --archive --gzip > open5gs-subscribers.archive.gz

# a remote MongoDB with a password: mongodump asks for it, so it stays out of the shell history
mongodump --uri "mongodb://USER@MONGO-HOST:27017/open5gs?authSource=admin" --collection subscribers --archive=open5gs-subscribers.archive.gz --gzip

# MongoDB in Kubernetes
kubectl exec -n <namespace> <mongodb pod> -- mongodump --db open5gs --collection subscribers --archive --gzip > open5gs-subscribers.archive.gz

# a dump directory: upload dump/open5gs/subscribers.bson, or a tar or zip of ./dump
mongodump --db open5gs --collection subscribers --out ./dump
```

EasyIMS reads `mongodump --archive` files (gzip-compressed or not), `subscribers.bson` and
`subscribers.bson.gz`, and tar, tar.gz and zip files of a dump directory. A full-database dump
works too: only the `subscribers` collection is read, and if several databases have one, you pick
which. The file is read in memory on the server, never written to disk, and forgotten after the
import, when the dialog closes, or after 30 minutes. The scan and the import then work as with a
live connection (see [Open5GS integration](open5gs-integration.md#subscribers-import-from-open5gs)).

> [!WARNING]
> A dump holds every subscriber's keys. Copy it with `scp`, not by e-mail or chat, and delete it
> once imported.

## The file format

Both kinds are a gzip-compressed tar archive encrypted with [age](https://age-encryption.org) to
the passphrase (scrypt) or, for scheduled backups, to an age public key (X25519), so standard tools
open them (add `-i identity.txt` for a key):

```sh
age -d easyims-ims1-20261214T120000Z.easyims-backup | tar -tzv
```

The first entry, `manifest.json`, names the format (`easyims-backup`, version 1), the kind, when,
where and by which EasyIMS version it was made, the options, counts, and every part with its size
and what a restore does with it. The last entry, `SHA256SUMS`, holds every file's SHA-256; EasyIMS
verifies all of them before a restore and refuses a backup made in a newer format version. A full
backup holds `databases/*.sql`, `files/...`, `sqlite/...` and `kek/easyims-kek`; a subscriber backup
holds `subscribers.json`.

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| "wrong passphrase or age identity" | The passphrase or identity file doesn't open this file. Passphrases are case-sensitive; a backup made to an age public key opens only with its identity file, and one made with a passphrase only with the passphrase. |
| A scheduled backup says "no passphrase is stored" | Set the passphrase (or switch to an age public key) under Schedules and encryption. |
| An SFTP target says "no host key accepted yet" or "HOST KEY MISMATCH" | Use **Fetch host key** on the target and compare the fingerprint with the server's before accepting. A mismatch means the server's key changed (reinstalled, or intercepted). |
| An upload fails with "the server refused the login" or "access denied" | Wrong account, password, key or bucket policy; for S3 also the region. **Test connection** shows the reason. S3 retention needs permission to delete objects. |
| An upload fails with "doesn't match" | The copy on the target differs from the backup (a faulty disk or proxy); it was deleted and the run is marked failed. |
| "not an EasyIMS backup" | The file isn't an age file encrypted with a passphrase (or was changed in transit). |
| "the backup is damaged: a checksum doesn't match" | The file was truncated or altered; use another copy. |
| "made by a newer EasyIMS" | Upgrade EasyIMS on this host first. |
| "not enough free space" | A backup needs about 1.5 times the data size free while it is made; verifying one about 8 times the file. Free space in `/var/lib`, or delete old backups. |
| A backup note says a SQLite database "was copied file by file" | `sqlite3` is missing; the installer adds it. Rerun the installer. |
| **Restored; deployment failed** | The data is back; the IMS configuration failed its checks here (often addresses this host lacks). Sign in, open the job, fix it (Network page or service addresses) and deploy again. |
| **The restore failed** | It stopped at the failed step and started the services again. The safety copy named on the page restores the host as it was. |
| The restore page says EasyIMS is restarting for long | Check `systemctl status easyims-api easyims-agent` and `journalctl -u easyims-agent`. |

## See also

- [Installation](installation.md)
- [Open5GS integration](open5gs-integration.md)
