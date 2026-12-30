# Upgrade by API: release push

An upgrade is an API call. EasyManager (or any administrator with a token) pushes a release tarball to the node's API, the node verifies it, and the node's root agent installs it. A pair is upgraded standby first, so the active node serves traffic the whole time. Nothing needs a shell on the node.

`install.sh` over SSH is still there as the [break-glass way](upgrading.md#break-glass-install-over-ssh) when the API itself is gone.

This page is also the contract EasyManager's upgrade orchestrator is built against: the endpoints, the job kinds, the error codes and the order of a pair upgrade.

## How it works

1. **Build** the release: `make dist` writes `easyims-<version>-linux-amd64.tar.gz` with a `release.json` (the manifest: product, version, commit, the sha256 of every file, `min_upgrade_from`, the database schema it brings, the pair order, what the host must provide) and, when a release key is given, `release.sig` (an ed25519 signature over `release.json`).
2. **Push** it: `POST /api/v1/system/releases` streams the tarball to the node under a size cap. The node checks the signature against the keys in `/etc/easyims/release-keys.d/`, or, for an unsigned build, the owner token's pinned sha256. The root agent (job `release.stage`) unpacks it into `/var/lib/easyims/releases/<version>/` only after every path and every file's sha256 matched the manifest. Nothing is installed yet.
3. **Install**: `POST /api/v1/system/upgrade` runs the job `release.install`: preflight, a local safety backup, then `install.sh --yes --upgrade --offline --job <id>` from the staged release, then a health gate. The job is **detached** (its own systemd unit), because the install restarts the API and the agent. A helper service whose binary the release replaces (`easyims-mmtel`, `easyims-chfgw`, `easyims-mm1`) is restarted where it runs, so it does not keep the old code; Kamailio, PyHSS and rtpengine are not restarted. `GET /api/v1/system/upgrade` keeps answering across that restart, because it reads the job file.
4. If the installer fails or the node does not come back healthy, the previous release is installed again and the job ends `failed`.

No internet is needed on the node: the release carries what the installer would download (see [Offline releases](#offline-releases)). Ubuntu's own package archive (or your mirror) is still used for OS packages the host lacks.

## The release key

A release is signed with an ed25519 key. The private key stays with whoever builds releases (a CI secret); the public key goes to every node.

```sh
make release-keygen                      # writes release-key.pem (private) and release-key.pub (public)
RELEASE_SIGNING_KEY_FILE=release-key.pem make dist VERSION=v0.9.1
# or in CI: RELEASE_SIGNING_KEY="$(cat key text)" make dist VERSION=v0.9.1
```

The private key is never committed: `make dist` reads it from `RELEASE_SIGNING_KEY_FILE` (a file) or `RELEASE_SIGNING_KEY` (the key's text, PEM, base64 or hex). Put the public key on each node:

```sh
sudo install -d -m 0755 /etc/easyims/release-keys.d
sudo install -m 0644 release-key.pub /etc/easyims/release-keys.d/org.pub
```

Every `*.pub` file in that directory is trusted; its name (without `.pub`) is what `signed_by` reports. The installer leaves the directory empty. A host built from an unattended answer file can place the key there with the first install, and EasyManager can place its own key later.

Unsigned builds (a local `make dist` with no key) are accepted only on the **owner token's** `X-Release-SHA256`: the owner says which sha256 it built, and the node refuses any other bytes. An administrator cannot push an unsigned release.

## Endpoints

All paths are under `/api/v1`. They need the **`system.power`** permission (the admin role, and EasyManager's owner token) except the two reads, which need `system.read`. Every state-changing call is audited. They are not "owned": a local administrator keeps them while EasyManager owns the node.

**On a standby** they are all served to the **owner token** (the standby node scope), so the standby is upgraded with no switchover. The standby writes no database: its audit entries go to the active node over the pair link.

| Method and path | Does |
|---|---|
| `GET /system/releases` | The releases on the node: staged, installed, previous, each with sha256, `signed_by`, `pinned`, `staged_at` and its manifest; the running version; the trusted key names. |
| `POST /system/releases` | Upload (body `application/gzip`, streamed). Headers: `X-Release-SHA256` (hex; the sha256 the tarball must have), `X-Release-Signature` (optional; a detached ed25519 signature over `release.json`, base64 or hex, used instead of `release.sig` in the tarball). `201` with `{version, sha256, signed_by, pinned, manifest}`. |
| `DELETE /system/releases/{version}` | Delete a staged release. The installed and the previous release are refused (`409 release.in_use`). `204`. |
| `POST /system/upgrade` | Install a staged release. Body below. `202 {job_id, kind, status}`. Optional `Idempotency-Key` header: a retry returns the first job. |
| `GET /system/upgrade` | `{running_version, last}`: the newest install or rollback job, from the job file. |
| `POST /system/upgrade/rollback` | Reinstall the previous release. Body `{to_version?, restore_backup?, force?}`. `202 {job_id, kind, status}`. |

`POST /system/upgrade` body:

```json
{
  "version": "v0.9.1",
  "expect_current": "v0.9.0",
  "safety_backup": true,
  "allow_downgrade": false,
  "force": false
}
```

- `version` must be staged. `expect_current` (optional): refuse unless this is the installed version; EasyManager sends what it saw.
- `safety_backup` (default `true`): a full backup before anything changes. Its name is in the result; its passphrase is a random value kept root-only in `/var/lib/easyims/release-safety/<backup>.passphrase`. The backup never leaves the host.
- `allow_downgrade`: allow a version older than the installed one.
- `force`: upgrade the **active node of a pair**. Without it that is refused with `409 upgrade.active_node`. A single node and a standby need no force. The same rule applies to the rollback.

`GET /system/upgrade` returns `last` as:

```json
{
  "job_id": "01JV...", "kind": "release.install",
  "state": "running", "step": "Installing pyHSS", "progress": 52,
  "log_tail": ["..."], "result": {"from": "v0.9.0", "to": "v0.9.1", "safety_backup": "easyims-....easyims-backup"},
  "error": "", "started": "...", "finished": null,
  "args": {"version": "v0.9.1", "safety_backup": true}, "actor": {"type": "manager", "id": "easymanager", "via": "api"}
}
```

`state` is `queued`, `running`, `succeeded`, `failed`, `reverted` or `canceled`. Poll until it is `succeeded` or `failed`; the API is down for a few seconds in the middle (connection refused or `503`), which is normal: keep polling. `progress` runs 0 to 100. After `succeeded`, `running_version` is the new version.

### Errors

Problem documents, matched on `code`:

| Status | `code` | When |
|---|---|---|
| 401, 403 | | No or not enough permission. |
| 409 | `upgrade.active_node` | The active node of a pair, without `force`. |
| 409 | `release.busy` | Another release job (stage, install, rollback, delete) is running on the node. |
| 409 | `release.exists` | That version is already staged. |
| 409 | `release.in_use` | Deleting the installed or the previous release. |
| 413 | `release.too_large` | The upload is over the cap (2 GiB). |
| 422 | `release.sha256_mismatch` | The tarball's sha256 is not the one pinned in `X-Release-SHA256`. |
| 422 | `release.bad_signature` | No trusted key verifies the signature. |
| 422 | `release.unsigned` | Unsigned, and not pinned by the owner token. |
| 422 | `release.bad_archive` | A path escapes, a link or special file, a file that is not in the manifest or whose sha256 differs (a tampered tarball), a bad manifest. |
| 422 | `release.not_installable` | Wrong product, older than the installed one (without `allow_downgrade`), below `min_upgrade_from`, or `expect_current` differs. |
| 422 | `release.restore_separate` | `restore_backup: true` on a rollback. |
| 404 | `release.not_found` | The version is not staged. |
| 404 | `release.no_previous` | Nothing to roll back to. |

A job that fails carries its code at the start of `error`: `release.backup_failed` (the safety backup failed; nothing was changed), `release.install_failed` (the installer failed), `release.health_failed` (the node did not come back healthy). After an automatic rollback the text ends with `rolled back to <version>`.

## Job kinds

The root agent runs typed jobs from a closed list. The API queues them as files under `/var/lib/easyims/hostjobs/`; the agent starts them at once (and sweeps every five seconds).

| Kind | Detached | What it does |
|---|---|---|
| `release.stage` | no | Takes the upload, hashes it, checks trust, unpacks and verifies it, records it. |
| `release.install` | yes | Preflight, safety backup, installer, health gate, automatic rollback on failure; records the installed version. |
| `release.rollback` | yes | Reinstalls the previous release, then the health gate. |
| `release.delete` | no | Removes a staged release. |

`release.install` and `release.rollback` lock out every other job. They run in their own unit (`easyims-job-<id>`), so they outlive the restart of the API and the agent that they cause. If the host reboots in the middle, the agent settles the job when it starts again: it compares the installed version with the one asked for and marks the job `succeeded` or `failed` (interrupted). The installed version is read from the installed binaries, not from the running process.

## The MMTel server alone

The MMTel server (`easyims-mmtel`) is built from the public module EasyCore-MMTel at the tag this release pins (`packaging/mmtel/source.env`; `go.mod` requires the same tag), so a patch of it needs no EasyIMS release. Each node serves, to the owner token also on a standby:

| Method and path | Does |
|---|---|
| `GET /system/mmtel` | The installed build and the previous one (tag, commit, schema), what the release pins, what the binary reports, the service state and the newest job. `system.read`. |
| `GET /system/mmtel/tags` | The `vX.Y.Z` tags of the repository, newest first; `compatible` means the tag reads the schema this release renders. 502 `mmtel.repo_unreachable` when the repository cannot be listed. `system.read`. |
| `POST /system/mmtel/upgrade` `{"ref","expected_commit","confirm":true}` | Builds and installs the tag as a root job (202 `job_id`). 409 `mmtel.schema` for another schema, 409 `mmtel.busy` while a job runs, 422 when `confirm` is not true or the commit is not 40 hex digits. The job fails when the tag names another commit. `system.power`. |
| `POST /system/mmtel/rollback` `{"confirm":true}` | Switches back to the previous build (202 `job_id`; 409 `mmtel.no_previous`). `system.power`. |

Follow the job on `GET /jobs/{id}` (and `/jobs/{id}/events`), which a standby serves for these jobs. The status values are the ones of every EasyIMS job: `pending`, `running`, `succeeded`, `failed`. The installer restarts the service only when the binary changed, switches back when the restart fails, and never goes below the pinned tag by itself. EasyManager upgrades the standby first and then the active node in place; no switchover is needed.

## Upgrading a pair

An HA pair is upgraded standby first:

1. Push the release to **both** nodes (`POST /system/releases`); stop if either refuses.
2. Turn the pair's maintenance mode on (`POST /ha/maintenance {"on": true}`); the installer keeps it on if it was already on.
3. Upgrade the **standby** (`POST /system/upgrade` to its API with the owner token; no `force`, no switchover). Wait for `succeeded`, the node healthy and `eligible`, and the replica caught up.
4. Choose a quiet moment (calls and registrations), then make the upgraded node active (`POST /ha/switchover`).
5. Upgrade the other node the same way (it is the standby now).
6. Turn maintenance off and verify.

A release whose manifest says `pair_order: active-first` (a database schema the old node cannot run next to) reverses steps 3 to 5 and means a short outage. On any failure stop, leave maintenance on and never switch back by yourself.

## Rollback

`POST /system/upgrade/rollback` reinstalls the release that was installed before the current one. The node keeps the installed and the previous release on disk (they cannot be deleted). A rollback does **not** restore the database: migrations only go forward. If the new release ran a migration, restore the safety backup named in the upgrade's `result` (System, Backup and restore, or `POST /backups/full/restore`) afterwards, at a quiet moment.

The first release pushed to a node has no previous release to go back to (the one installed with `install.sh` is not kept); the safety backup is the way back then.

## Offline releases

`make dist` is a plain release: the node installs it with Ubuntu's own package archive and, for two parts of EasyIMS, the internet: the P-CSCF and S-CSCF Kamailio modules are compiled on the node from the vendored sources (needs the Ubuntu source archive), and pyHSS is fetched from GitHub and its Python dependencies from PyPI. `make dist OFFLINE=1` carries both prebuilt, so the upgrade needs no internet at all:

```sh
# once per module / pyHSS change, on an Ubuntu 26.04 builder (root, internet) that has
# the same kamailio package version as the nodes:
make kamailio-prebuilt                   # compiles the modules into dist/kamailio-prebuilt/
make pyhss-offline                       # the pinned pyHSS source + every dependency as a wheel, into dist/pyhss-offline/
make dist VERSION=v0.9.1 OFFLINE=1
```

What the offline release adds:

| Part | In the release | How a node uses it |
|---|---|---|
| Kamailio modules | `kamailio/prebuilt/<build id>.tar.gz` (+ `.sha256`, `.pkgs`, `.kamailio`), named by the build id (the pinned upstream commit, the vendored sources, the patches and the build script). | `build-pcscf-modules.sh` unpacks them after checking the sha256, the checksums in `BUILD_INFO` and the **kamailio package version they were compiled against** (`kamailio_deb`, also recorded as `requires.kamailio` in `release.json`). Another kamailio package, or another build id, is refused: with `--offline` the install stops with the reason, without it the modules are built from source as before. The core's own version-string and compile-flag checks run on the prebuilt files too. |
| pyHSS | `packaging/pyhss/offline/<id>.tar.gz` (+ `.sha256`, `.python`, `.pkgs`): the pinned source (unpatched; the patches are applied on the node) and a wheelhouse. | `install-pyhss.sh` builds the virtualenv with `pip install --no-index --find-links`: no git, no PyPI. It refuses wheels for another Python minor version. |
| Everything else | Nothing to add: the SMSC, the MMSC and the Go binaries are built at `make dist` time; FRR, Kamailio's packages, rtpengine, Asterisk, BIND and MariaDB come from Ubuntu's archive; Prometheus and Grafana (the Grafana Labs repository) are **skipped when installed** under `--offline`. | |

`install.sh --upgrade --offline` never falls back to the network for these two parts, and `make dist OFFLINE=1` stops with a clear message when a bundle for the current build id is missing (a stale bundle is refused there and again by the installer). Ubuntu's archive is still used for an OS package the host lacks (the library list in the `.pkgs` files).

**Sizes.** A plain `make dist` is about 60 MB. The offline payload was **not measured**: the bundles need an Ubuntu 26.04 builder with root and internet, which the release was prepared without. Expect the Kamailio modules to be a few MB and the pyHSS bundle (source plus wheels) a few tens of MB; measure with `ls -lh dist/kamailio-prebuilt dist/pyhss-offline` on your builder. The `make kamailio-prebuilt` and `make pyhss-offline` paths have been checked for syntax and for the id and version logic, but **not run to completion**.

## Break-glass

When the node's API cannot be reached, see [Upgrade and roll back](upgrading.md#break-glass-install-over-ssh).
