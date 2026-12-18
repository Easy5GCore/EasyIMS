# Upgrade and roll back

How to move an EasyIMS host to a new release, what the upgrade restarts, and how to go back. The full
table of what a rerun keeps and changes is in the [installation guide](installation.md#upgrading).

## Upgrade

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
   sudo ./install.sh
   ```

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

Database migrations only go forward, so rolling back to an older release means going back to the data
from before the upgrade too:

1. Install the old release's tarball (checked against its `SHA256SUMS`) with `sudo ./install.sh`.
2. Restore the backup from step 1 of the upgrade: `sudo easyimsctl backup restore FILE`.
3. Review and deploy the IMS configuration again from **IMS setup**.

If the new release only misbehaves and the data is fine, installing the old tarball without the
restore can work when the release notes list no database migration. When in doubt, restore.
