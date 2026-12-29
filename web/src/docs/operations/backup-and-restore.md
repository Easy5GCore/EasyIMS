---
title: Backup and restore
summary: Full and subscriber backups of EasyIMS, made by hand or on a schedule and copied to SFTP, S3 or a mounted folder, how a restore works (passphrase or age key), and easyimsctl backup for the command line.
order: 7.6
routes: [/system]
tags: [backup, schedule, scheduled, off-host, sftp, s3, minio, retention, restore, disaster recovery, migrate, move, safety copy, passphrase, age, encryption, kek, easyimsctl, subscribers, keys, download, upload]
---

EasyIMS makes two kinds of backup, both encrypted (with a passphrase you choose, or on a schedule to
a stored passphrase or an age public key):

| Kind | Holds | Where |
|---|---|---|
| **Full backup** (`.easyims-backup`) | Everything needed to rebuild this EasyIMS on the same or a new host. | System, **Backup & restore** |
| **Subscriber backup** (`.easyims-subscribers`) | Every subscriber with its keys and services, nothing else. | Subscribers, **Backups** |

Both need an admin: the permissions are `backup.full` and `backup.subscribers`, which only the
built-in `admin` role has (see [Users, roles and tokens](/docs/operations/users-roles-and-tokens)).
Restoring a subscriber backup also needs `subscribers.write`.

## What a full backup holds

- Every MariaDB database EasyIMS manages: `easyims` (users and roles, the self-recovery switches, the IMS
  configuration and its history, secrets, the audit log), `ims_hss_db` (pyHSS: subscribers with
  their keys), `pcscf`, `icscf`, `scscf` (Kamailio's tables) and `mmtel` (supplementary
  services). They are dumped with `mariadb-dump --single-transaction`, a consistent copy taken while
  the services keep running.
- `/etc/easyims` and EasyIMS's state directories (`/var/lib/easyims`, and the MMTel and charging
  gateway state): the web UI's certificate, the appliance CA, the Ut server's certificate.
- The SMSC's, Asterisk's and Grafana's SQLite databases, copied with SQLite's online backup.
- The key-encryption key (KEK) that protects the secrets in the `easyims` database. On the host it is
  sealed with `systemd-creds` and can only be opened there; the backup carries it in the clear,
  inside the encrypted archive, so the backup restores onto another host.

Never in a backup: Prometheus metrics, build files, the sealed copy of the key (it is made again for
the host restored to), and sign-in sessions.

> [!IMPORTANT]
> A full backup holds every secret EasyIMS has: subscriber keys, carrier passwords, the KEK, private
> keys. Anyone with the file and the passphrase has all of them. Keep the passphrase in a password
> manager, apart from the file, and keep downloaded backups as safe as the host itself.

### Options

| Option | Default | What it does |
|---|---|---|
| Include call traces and job history | Off | The SIP trace (messages and dialogs) and the jobs' detailed logs are often most of the database, and a restore rarely needs them. When off those tables are backed up empty. The audit log and the configuration history are always included. |
| Passphrase | none | At least 12 characters. **Generate** makes a random one (30 characters, about 148 bits) to copy into your password manager. The backup can't be made until you confirm you saved it: EasyIMS does not keep it, and nothing can open the backup without it. |

### Settings

| Setting | Default | What it does |
|---|---|---|
| Full backups to keep | 5 | When a new full backup is made, older ones beyond this many are deleted from the host. 0 keeps all. |
| Subscriber backups to keep | 10 | The same for subscriber backups. |
| Largest upload (MB) | 2048 | The largest backup file the web UI accepts for a restore. Open5GS dumps are also limited to 512 MB. |

Safety copies made before a restore don't count towards **Full backups to keep**: the last two are
kept.

## Where backups are kept

Backups are stored on the host in `/var/lib/easyims-backups`, readable by root only, and listed on
the page with their size, what they hold and the SHA-256 of the file (to check a downloaded copy
with `sha256sum`). **Download** a copy to keep it off the host: a backup on the host doesn't survive
losing the host.

Backups that only exist on an off-host target can be downloaded too: open **Files…** on the target
in **Scheduled backups**, and **Download** the file. EasyIMS reads it back from the target (SFTP,
S3-compatible or directory) and streams it to your browser as stored, still encrypted; nothing is
held in memory or on the host. Use **Upload and restore…** with that file to restore from it.
Downloads, uploads, previews and restores each leave an entry in the audit log (`backup.download`,
`backup.upload`, `backup.inspect`, `backup.restore`). Everything here needs the full-backup
permission (administrators); a subscriber backup also needs the subscriber-backup permission. The
largest file that can be uploaded is the **Largest upload** setting.

The file format is open: a gzip-compressed tar, encrypted with [age](https://age-encryption.org)
to your passphrase (scrypt), or for scheduled backups to an age public key. `age -d backup.easyims-backup | tar -tz`
lists it on any machine (`age -d -i identity.txt ...` for a key).
Inside, `manifest.json` comes first and describes the contents; `SHA256SUMS` comes last and every
file is checked against it when a backup is read. A backup from a newer EasyIMS format is refused.

## Scheduled and off-host backups

A backup on the host doesn't survive losing the host. Under **Backup & restore → Scheduled
backups**, EasyIMS makes full and subscriber backups on a schedule, with nobody present, and copies
them to places off the host. The settings are all on the page; the job of each run is on the
[Jobs page](/jobs).

### Schedules

Each kind (full, subscribers) has a switch, **Daily** or **Weekly** (and the weekday), and a time on
the host's clock (its time zone is shown on the page). Full backups can include call traces and job
history, as for a manual one. Choose which targets each kind is copied to; with none, the backups
stay on the host (and the **Full backups to keep** setting below applies as always).

A schedule that is switched on never runs for a time that has already passed. If EasyIMS was down at
the scheduled time, the backup is made once when it starts again; a restart never makes the same
backup twice. **Run now** makes one at once with the same settings. A failed run waits for the next
scheduled time: the page, the Overview and the Health page show it.

### Encryption without a person

| Mode | How it works | Choose it when |
|---|---|---|
| **Stored passphrase** | You enter a passphrase once. EasyIMS keeps it in its secret store (sealed with the host's key), shows only that one is stored, and uses it for every scheduled backup. It can't be read back from the web UI or the API. | You want the simplest set-up and the host can be trusted with its own backups. Anyone with root on the host can read the passphrase. |
| **Age public key** | You give EasyIMS a public key (`age1...`). Backups are encrypted to it, so the host can make them but **can't open them**. The identity file (the secret key) stays with you. **Generate a key pair** makes one (or use `easyimsctl backup keygen`, or `age-keygen`). | An attacker with the host must not be able to read older backups. |

> [!IMPORTANT]
> Keep a copy of the passphrase (or the identity file) away from this host. The stored passphrase
> is lost with the host, and a backup made to an age public key can't be opened by anyone without
> its identity file.

The backup file is the same age file as a manual one. To restore one made to a public key, give the
identity file where a passphrase is asked for (**Age identity file** in the restore dialog, or
`easyimsctl backup restore --identity-file FILE`).

### Targets

| Type | Fields | Notes |
|---|---|---|
| **SFTP** | Server, port, account, remote directory, login by an SSH key EasyIMS generates or by a password | Fetch the server's host key, compare its fingerprint with the server's own (`ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub`) and accept it: EasyIMS only connects to the pinned key and stops if it changes. For key login, add the shown public key to the account's `authorized_keys`; the account can be limited to SFTP. |
| **S3-compatible** | Endpoint, bucket, folder (prefix), region, path-style, access key, secret key | AWS S3, MinIO, Ceph, Backblaze B2 and others. MinIO and most self-hosted stores need **path-style**. The secret key is write-only. **Download each upload again** checks the SHA-256 of the object; turn it off to save traffic (size and the server's checksum are still checked). |
| **Local or mounted path** | Directory | A folder on this host, for example a mounted NFS share or USB disk. The agent writes there as root. System directories and the host's own backup directory are refused. |

Every target has **Full backups to keep** and **Subscriber backups to keep**: after each verified
upload, older backups of this host beyond that many are deleted from the target (files of other
hosts, other kinds and anything not named like an EasyIMS backup are never touched; 0 keeps all).
**Test connection** logs in, writes and deletes a small file and lists the backups there, and
reports what is wrong when it can't. **Backups on the target** lists what is there.

Passwords, SSH keys and secret keys are kept in the secret store and are write-only: leave a field
empty when editing to keep the stored value.

### Verified uploads, and failures

Each copy is checked before it counts: its size and its SHA-256 are compared with the backup's, read
back from the target (for S3, by default by downloading it again). A copy that doesn't match is
deleted and the upload fails. One target failing doesn't stop the others; the run is marked failed,
and the **Recent runs** table, the job and the audit log say which target and why.

### Status

| Where | Shows |
|---|---|
| Backup & restore, **Scheduled backups** | For each kind: last good backup, last run, next run, anything that needs attention |
| [Overview](/) | The **Last good backup** cell of the Host card (the newest scheduled full backup, or the newest stored one if there is no schedule); it warns when something needs attention |
| [Health](/health) | A **Scheduled backups** function that warns when the last good backup is older than twice the interval (14 days for a weekly schedule), or when a schedule has never succeeded, or when the last upload failed |

## Restoring a full backup

Open **Restore…** beside a stored backup, or **Upload and restore…** for a file, and enter the
passphrase (or choose **Age identity file** for a backup made to an age public key). The backup is decrypted and every checksum verified before anything changes; nothing on
the host is touched by this step. The preview then shows:

- when, where and by which EasyIMS version it was made, and whether it is this machine;
- what it holds, and for each item whether it is restored or this host's own is kept;
- warnings: another host, another version, missing addresses, history not included.

Type the host's name to confirm, and **Restore this backup**. Then:

1. **Safety copy.** The host is backed up as it is, encrypted with the same passphrase, or to the
   identity's public key (named
   `...-pre-restore.easyims-backup`). If that fails, nothing changes.
2. **Stop.** easyims-api, the CSCFs, pyHSS, the MMTel TAS, the SMSC, Asterisk and Grafana stop.
   Calls and registrations drop for a few minutes. MariaDB, DNS, the network and the firewall keep
   running.
3. **Restore.** The databases, files and SQLite databases are replaced with the backup's, and the
   KEK is sealed again with `systemd-creds` for this host.
4. **Start**, then **deploy**: when easyims-api starts on the restored database it deploys the
   restored IMS configuration through the usual render, validate and apply steps (a normal
   deployment job), which also recreates the database accounts and restarts the services.
5. **Sign in again.** Every session ends; the users are the backup's.

The page you started from follows the restore without a sign-in (easyims-api restarts during it)
and shows each step. The last restore stays on the **Backup & restore** section.

### What stays as this host has it

A restore never changes the host's network: a wrong address could cut it off. These are kept:

- the network settings (interfaces, addresses, routes, DNS, dynamic routing). If the backup's
  differ, the [Network page](/network) shows them with **Load into the editor**: review and apply
  them like any change, with the automatic rollback, or **Dismiss** them;
- the web UI's listen address (`/etc/easyims/easyims.yaml`) and the firewall rules
  (`/etc/easyims/firewall.nft`, regenerated by the deployment);
- the records of this host's own network changes (`/var/lib/easyims/net`).

On another host, the IMS configuration may use addresses this host lacks: the deployment then
fails its checks and nothing is applied. Add the addresses (Network page) or change the service
addresses, and deploy again. The web UI's certificate is the backup's too: if this host's name or
address differs, issue a new one under System, **Certificate**. If you edited configuration files by hand (Advanced mode), those edits
are kept: the deployment merges them as the backup's host had them.

### If something goes wrong

- The restore stops at the failing step and starts the services it stopped. Restore the safety copy
  to go back.
- **Restored; deployment failed**: the data is back but the IMS configuration didn't pass its checks
  on this host. Sign in, open the deployment job for the reason, fix it and deploy again.
- A different EasyIMS version: the restored database is brought up to this version when
  easyims-api starts. Restore onto the same or a newer version, not an older one.

## Subscriber backups

On the Subscribers page, **Backups** makes and restores subscriber-only backups: every subscriber
with its keys (K, OPc or OP, AMF, SQN), SIM secrets (PIN, PUK, ADM, ICCID), MSISDNs, packet-core and
IMS profile, and MMTel supplementary services with the phone's Ut password. Use them to move
subscribers between EasyIMS hosts, or to keep a copy before bulk changes. Keys never reach the
browser: the backup is made, opened and compared on the server.

Restoring one shows each subscriber compared with this host (**not on this host**, **identical**,
**different** with what differs, **only on this host**), then restores in one of three modes:

| Mode | What it does |
|---|---|
| Add missing (default) | Creates the subscribers this host lacks. Nothing on this host changes. |
| Add and update | Also makes the subscribers that differ match the backup. A key's SQN only moves forward, so a phone is never asked to accept an old one. |
| Replace all | Makes this host's subscribers exactly the backup's: deletes the ones that aren't in it. Type `REPLACE` to confirm. |

Each subscriber's result is listed (created, updated, unchanged, skipped, deleted, failed, with
warnings such as an APN that doesn't exist here). Supplementary services are restored only when
MMTel is in use on this host. The restore is audited (`backup.subscribers.restore`) with the IMSIs,
never the keys. To bring subscribers in from Open5GS instead, see
[Import from Open5GS](/docs/ims/subscribers-and-hss#import-from-open5gs).

## From the command line

`easyimsctl backup` does the same as root on the host, also on a fresh install before any
administrator exists:

```sh
# make a full backup (asks for the passphrase twice)
sudo easyimsctl backup create
sudo easyimsctl backup create --include-history --passphrase-file /root/backup.pass

# decrypt a backup and verify every checksum, and show what it holds
sudo easyimsctl backup inspect /var/lib/easyims-backups/easyims-ims1-20261214T120000Z.easyims-backup

# restore: a file, or a stored backup's name; asks for the host's name to confirm
sudo easyimsctl backup restore ./easyims-ims1-20261214T120000Z.easyims-backup

# a backup made on a schedule to an age public key: open it with the identity file
sudo easyimsctl backup inspect --identity-file ./easyims-backup.age-identity.txt FILE
sudo easyimsctl backup restore --identity-file ./easyims-backup.age-identity.txt FILE

# make an age key pair (the public key goes into the schedule), or encrypt a manual backup to one
easyimsctl backup keygen --output ./easyims-backup.age-identity.txt
sudo easyimsctl backup create --recipient age1...
```

`--passphrase-file` reads the passphrase from the first line of a file (mode 600), for scripts;
without it the passphrase is asked for on the terminal. `--identity-file` reads an age identity
file instead. `--confirm-hostname` confirms a restore without the question.

## Best practices

- **Back up before big changes** (an upgrade, a new IMS domain, a bulk import) and download the
  backup.
- **Keep copies off the host**, and check one now and then with `easyimsctl backup inspect`.
- **Store the passphrase apart from the backups.** A lost passphrase means a lost backup.
- **Schedule a backup and copy it off the host**, to a target in another place than this host's
  disk, and test a restore from one of those copies now and then.
- **Moving to a new host:** install EasyIMS there, give it the old host's addresses (or plan new
  ones), restore the full backup, then review the Network page.

## See also

- [Subscribers and the HSS](/docs/ims/subscribers-and-hss)
- [Configuration and deploy](/docs/operations/configuration-and-deploy)
- [Changes and rollback](/docs/network/changes-and-rollback)
- [Security best practices](/docs/operations/security-best-practices)
- [Audit log](/docs/operations/audit)
