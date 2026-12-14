---
title: Backup and restore
summary: Full backups of EasyIMS (databases, configuration, the encryption key), subscriber-only backups with their keys, how a restore works, and easyimsctl backup for the command line.
order: 7.6
routes: [/system]
tags: [backup, restore, disaster recovery, migrate, move, safety copy, passphrase, age, encryption, kek, easyimsctl, subscribers, keys, download, upload]
---

EasyIMS makes two kinds of backup, both encrypted with a passphrase you choose:

| Kind | Holds | Where |
|---|---|---|
| **Full backup** (`.easyims-backup`) | Everything needed to rebuild this EasyIMS on the same or a new host. | System, **Backup & restore** |
| **Subscriber backup** (`.easyims-subscribers`) | Every subscriber with its keys and services, nothing else. | Subscribers, **Backups** |

Both need an admin: the permissions are `backup.full` and `backup.subscribers`, which only the
built-in `admin` role has (see [Users, roles and tokens](/docs/operations/users-roles-and-tokens)).
Restoring a subscriber backup also needs `subscribers.write`.

## What a full backup holds

- Every MariaDB database EasyIMS manages: `easyims` (users and roles, settings, the IMS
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

The file format is open: a gzip-compressed tar, encrypted with [age](https://age-encryption.org)
to your passphrase (scrypt). `age -d backup.easyims-backup | tar -tz` lists it on any machine.
Inside, `manifest.json` comes first and describes the contents; `SHA256SUMS` comes last and every
file is checked against it when a backup is read. A backup from a newer EasyIMS format is refused.

## Restoring a full backup

Open **Restore…** beside a stored backup, or **Upload and restore…** for a file, and enter the
passphrase. The backup is decrypted and every checksum verified before anything changes; nothing on
the host is touched by this step. The preview then shows:

- when, where and by which EasyIMS version it was made, and whether it is this machine;
- what it holds, and for each item whether it is restored or this host's own is kept;
- warnings: another host, another version, missing addresses, history not included.

Type the host's name to confirm, and **Restore this backup**. Then:

1. **Safety copy.** The host is backed up as it is, encrypted with the same passphrase (named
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
and shows each step. The last restore stays on the **Backup & restore** tab.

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
```

`--passphrase-file` reads the passphrase from the first line of a file (mode 600), for scripts;
without it the passphrase is asked for on the terminal. `--confirm-hostname` confirms a restore
without the question.

## Best practices

- **Back up before big changes** (an upgrade, a new IMS domain, a bulk import) and download the
  backup.
- **Keep copies off the host**, and check one now and then with `easyimsctl backup inspect`.
- **Store the passphrase apart from the backups.** A lost passphrase means a lost backup.
- **Moving to a new host:** install EasyIMS there, give it the old host's addresses (or plan new
  ones), restore the full backup, then review the Network page.

## See also

- [Subscribers and the HSS](/docs/ims/subscribers-and-hss)
- [Configuration and deploy](/docs/operations/configuration-and-deploy)
- [Changes and rollback](/docs/network/changes-and-rollback)
- [Security best practices](/docs/operations/security-best-practices)
- [Audit log](/docs/operations/audit)
