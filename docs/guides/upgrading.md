# Upgrade and roll back

How to move an EasyIMS host to a new release, what the upgrade restarts, and how to go back. The full
table of what a rerun keeps and changes is in the [installation guide](installation.md#upgrading).

## Upgrade

The way to upgrade is **by API**: push the release to the node and start the install
([Upgrade by API](upgrade.md)). EasyManager does it for you, standby first, and the node needs no
shell:

```sh
curl -sk -H "Authorization: Bearer $TOKEN" -H "X-Release-SHA256: $(sha256sum easyims-<version>-linux-amd64.tar.gz | cut -d' ' -f1)" \
  -H "Content-Type: application/gzip" --data-binary @easyims-<version>-linux-amd64.tar.gz https://NODE:8443/api/v1/system/releases
curl -sk -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"version": "<version>"}' https://NODE:8443/api/v1/system/upgrade        # 202 {job_id}
curl -sk -H "Authorization: Bearer $TOKEN" https://NODE:8443/api/v1/system/upgrade   # progress
```

The release is checked (signature, sha256, every file) before anything is unpacked, a local safety
backup is taken, and a release that does not come up healthy is rolled back by the node itself.

## Break-glass: install over SSH

Use this only when the node's API cannot be reached (it is down, or nothing can sign in):

1. Back up first: `sudo easyimsctl backup create` (see [Backup and restore](backup-and-restore.md)).
   Keep the file and its passphrase off the host.
2. Download the new `easyims-<version>-linux-amd64.tar.gz` and `SHA256SUMS` from
   [GitHub Releases](https://github.com/Easy5GCore/EasyIMS/releases) and check them:

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   ```

3. Extract and run the installer again:

   ```sh
   tar -xzf easyims-<version>-linux-amd64.tar.gz
   cd easyims-<version>-linux-amd64
   sudo ./install.sh --yes --upgrade
   ```

   `--upgrade` refuses a host with no EasyIMS on it. Add `--offline` to use only what the release
   carries (an `OFFLINE=1` release).

4. Open **IMS setup → Review**. If the new version renders different configuration, the differences
   show here; deploy to apply them. The installer does not redeploy by itself.

## What an upgrade restarts

| Restarted | Effect while it restarts |
|---|---|
| `easyims-api` and `easyims-agent` | The GUI and API are unavailable for a few seconds. Calls in progress are not touched. |
| The SMSC and the MMSC | SMS and MMS are briefly unavailable. |
| pyHSS services, only if its version or patch set changed | HSS queries (registrations) fail briefly. |
| Monitoring services | Metrics have a short gap. |

Kamailio (P-CSCF, I-CSCF, S-CSCF) is not restarted unless you deploy new configuration from the
wizard, and its modules are rebuilt only if the module sources or patches changed. Upgrade in a quiet
period. Database migrations run when the API starts.

## Roll back

By API: `POST /system/upgrade/rollback` reinstalls the previous release ([Upgrade by API](upgrade.md#rollback)).
By hand (break-glass): database migrations only go forward, so rolling back to an older release means going back to the data
from before the upgrade too:

1. Install the old release's tarball (checked against its `SHA256SUMS`) with `sudo ./install.sh`.
2. Restore the backup from step 1 of the upgrade: `sudo easyimsctl backup restore FILE`.
3. Review and deploy the IMS configuration again from **IMS setup**.

If the new release only misbehaves and the data is fine, installing the old tarball without the
restore can work when the release notes list no database migration. When in doubt, restore.

## OS updates

Ubuntu's own automatic updates (`unattended-upgrades`, run daily by `apt-daily-upgrade.timer`) stay on:
security fixes install by themselves. What EasyIMS changes is what happens after an update, because a
restart of Kamailio, rtpengine, Asterisk or the database ends calls and drops every registration.

- **No automatic restarts.** `install.sh` drops `/etc/needrestart/conf.d/50-easyims.conf`. It sets
  needrestart to list-only (`$nrconf{restart} = 'l'`), and also lists the units EasyIMS owns (`kamailio*`,
  `rtpengine*`, `asterisk`, `pyhss*`, `vectorcore-*`, MariaDB, Redis, BIND, chrony, FRR, the monitoring
  stack, `easyims-*`) in `override_rc`, so they are never restarted even if someone later switches
  needrestart to automatic mode.
- **No automatic reboots.** `/etc/apt/apt.conf.d/52easyims-os-updates` sets
  `Unattended-Upgrade::Automatic-Reboot "false"`. Ubuntu's own files are never edited.
- **Idempotent.** Re-running `install.sh` rewrites both files with the same content. The files are written
  before any package is installed, because apt runs needrestart after every install.

When an update leaves something waiting, **System > Host > Operating system updates** shows it, and the
**Overview** shows a notice. The page runs `needrestart -b -r l` (list only) and reads
`/var/run/reboot-required`, and shows the services running on outdated libraries and why, the kernel that is
installed versus running, and the packages that asked for a reboot. It also warns if the two policy files are
missing or were changed. The alert rule **OS update waiting for a restart or reboot** (Alerts, informational
by default, one reminder a day) sends the same news to your channels, for example Telegram, and also fires
while the policy files are damaged.

**Restart affected services now** restarts the listed services you manage, one by one, in dependency order
(MariaDB and Redis, DNS, pyHSS, the S-CSCF and I-CSCF, the P-CSCF and TAS, rtpengine, then Asterisk and the
SMSC/MMSC) and stops at the first failure. It needs `services.control`, asks for confirmation (active calls
end and phones must register again), runs as a job and is audited as `os.restart`. FRR, the host network and
firewall units and EasyIMS's own services are listed but left out: restart FRR yourself on Services when
dropping routes is acceptable; `install.sh` restarts the API and agent. Services EasyIMS does not manage
(dbus, logind) pick up their updates at the next reboot.

**Reboot host** (System > Host > Operating system updates) reboots the appliance when installed updates need it,
for example a new kernel or `/var/run/reboot-required`. It is always available, and the pending reason is shown
next to it when a reboot waits; the Overview notice links to it. It needs the `system.power` permission, which only
the built-in **admin** role has. The confirmation shows why a reboot is pending, the active calls and registered
users that will be lost, an optional reason, and stays disabled until you type `reboot`. The API
(`POST /system/reboot` with `acknowledge: true`) writes the audit entry `os.reboot` (reason, and whether a reboot
was pending) and answers; the root agent then starts a transient systemd unit
(`systemd-run --unit=easyims-reboot --on-active=5s /usr/bin/systemctl reboot`), so the host goes down five
seconds later, after the answer and the audit write. A second request while one is pending schedules nothing
extra. Every active call ends and every phone registers again once the host is back; the web UI is unavailable
meanwhile, usually one to two minutes. The page shows a "Rebooting the host" overlay that waits for `/healthz` to
fail and then answer again, and reloads. The host still never reboots by itself. A scheduled maintenance window
for the restart is not built yet.

Re-running `install.sh` for an upgrade restarts only the EasyIMS API and agent, never the IMS services.
