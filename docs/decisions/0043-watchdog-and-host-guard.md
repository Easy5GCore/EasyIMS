# ADR-0043: Watchdog (self-recovery) and host guard (changes made underneath EasyIMS)

(File name is descriptive in case another branch also takes number 0040.)

- **Status:** Accepted (owner items 8 and 23). Built; unit-tested; not yet run on the lab (see Verification).
- **Date:** 2026-12-17
- **Deciders:** project owner, architect
- **Relates to:** ADR-0012 (the agent), the crash acknowledgements (`internal/ims/crashack.go`), the network engine's cloud-init handling (`internal/agent/network.go`)

## Context

**Incident.** On Proxmox, renaming VMs made cloud-init treat them as new instances at the next boot: a
new host name, regenerated SSH host keys, an `apt dist-upgrade` (Proxmox's user-data sets
`package_upgrade: true` unless the VM has `ciupgrade 0`) and a rewrite of `/etc/hosts` (user-data sets
`manage_etc_hosts: true`; `update_etc_hosts` runs every boot) that deleted EasyIMS's managed hosts
block.

**Self-recovery.** systemd restarts a service that exits, but nothing set start limits on the units
EasyIMS manages, nothing handled a unit systemd gave up on, and nothing noticed a service that runs but
does not answer.

## Facts checked in cloud-init's source (26.2, Ubuntu 26.04)

- `Init._read_cfg` merges, in order of priority: the instance's cloud-config (user-data, vendor-data),
  datasource config, then the base configuration, which is `cloud.cfg.d/*.cfg` over `cloud.cfg`
  (`read_conf_with_confd`; later file names win). The default merge never replaces a key a higher
  source already has. So **user-data overrides `/etc/cloud/cloud.cfg.d`**: `manage_etc_hosts: false`
  written there cannot hold against Proxmox's user-data.
- The module lists (`cloud_init_modules`, `cloud_config_modules`, `cloud_final_modules`) are ordinary
  keys that Proxmox's user-data does not set; a list in `cloud.cfg.d` replaces `cloud.cfg`'s whole list
  (no index merge). A module not in its list never runs.
- `cc_update_etc_hosts` has frequency `PER_ALWAYS`; `cc_package_update_upgrade_install` is
  `PER_INSTANCE`, which is why a rename (a new instance id) triggers the upgrade.

## Decision

### Host guard (agent)

1. **Neutralise cloud-init where possible.** The agent writes `/etc/cloud/cloud.cfg.d/99-easyims-host.cfg`
   containing the effective module lists without `update_etc_hosts` and `package_update_upgrade_install`
   (plus `manage_etc_hosts`, `package_update` and `package_upgrade` set false, for configurations
   without a user-data override). Users, SSH keys and host name modules keep working. It is rewritten
   when `cloud.cfg` or another drop-in changes, at agent start and every minute. Same pattern as the
   network engine's `network: {config: disabled}`.
2. **Restore the hosts block.** The agent stores the managed block after every `/etc/hosts` write it
   does for the API (deploys, rollbacks) and puts it back whenever it is missing: at boot from
   `easyims-host-guard.service` (`After=cloud-init.service cloud-config.service cloud-final.service`,
   `Before=easyims-api.service`) and every minute from the running agent. A deployment that removes the
   block is not undone. A block that is present but edited is left alone (the configuration engine's
   drift handling covers it).
3. **Detect and show** (Health, "Changes made to the host"): host name changed, cloud-init instance id
   changed, SSH host keys changed (a hash of the public keys; the keys are never read), versions of the
   packages EasyIMS installs and owns changed (dpkg), and the hosts block restored. Findings stay until
   an operator accepts the host as it is (`POST /ims/host-guard/accept`, audited). The reference state
   is taken at the agent's first run (install), not at each deploy.

### Watchdog (agent)

1. **Restart policy.** The agent writes a drop-in `10-easyims-restart.conf` for every installed watched
   unit: `Restart=on-failure`, `RestartSec=5` (10 for the P-CSCF), `StartLimitBurst=5` (3) in 600 s.
   One mechanism covers rendered units and packaged units (MariaDB, Redis, BIND, rtpengine, Asterisk,
   monitoring) and does not change any rendered file, so no deployment restarts anything because of it.
   `easyims-agent` and `easyims-api` get `StartLimitIntervalSec=0`.
2. **Watchdog loop**, every 15 s, over `ims.WatchedUnits()` (everything EasyIMS runs, except its own API
   and agent, and never FRR or the packet core: the agent's allow-list does not contain the core, and a
   test asserts every watched unit is on it). It acts on: a `failed` unit (reset-failed and start); an
   `inactive` unit it had seen active that no operator stopped (restart); a persistently failing
   liveness check (restart): SIP OPTIONS to the CSCF's own UDP listener, rtpengine ng ping, pyHSS API
   HTTP; and, for the I-CSCF and S-CSCF only, a Diameter peer `Closed` for 15 minutes while its TCP
   port answers (restart). systemd's own crash loop is shown, not acted on, until systemd gives up.
3. **Bounds.** Several consecutive bad samples first (3; 8 for the P-CSCF), 90 s of grace after the
   agent starts, 3 attempts per hour (2 for the CSCFs) with a minimum gap (1 min; 5 min for the I-/S-CSCF;
   10 min for the P-CSCF). Then it **gives up**: an event, a Health warning on the function, no more
   action until the service has been healthy for a while or an operator starts it. A liveness check that
   never passed since the agent started is displayed but never acted on, so a wrong check cannot cause
   restarts. The P-CSCF is never restarted for Diameter. Actions the operator takes through the agent
   (a deployment, the Services page) pause the watchdog for that unit for 3 minutes; a stop holds the
   unit down until it is started.
4. **Settings and log.** A global switch and one switch per service (`PUT /ims/watchdog`, `config.write`,
   audited `ims.watchdog_config`). The database is the source of truth (table `watchdog_settings`, migration
   00021, one row), so a backup and restore brings the switches back. The API pushes them to the agent when
   they change and whenever the agent's values differ from the stored ones (`internal/watchdogcfg`: a check
   at API start, retried every 5 s until the agent answers, then every 30 s; it covers an agent that
   restarted with an older file and a restore). The agent keeps `watchdog.json` only as the last known
   values, so the watchdog still works while the API is down. Merge rules: nothing stored yet (first start
   after an upgrade) means the agent's values are adopted into the database; otherwise the stored values
   win; units the agent does not watch (a restore from another host) stay in the database but are left out
   of the push, because the agent refuses them. If the agent is down when a change is saved, the values are
   stored, the request reports the agent as unreachable and the next check pushes them.
   Every action is logged to the journal and to the persisted event list shown on Health ("recovered X,
   reason, attempt").

## Consequences

- The agent now imports `internal/ims` (for the hosts block, the unit list and the Diameter parser).
- The watchdog switches are in the database (and so in backups); `/var/lib/easyims/agent/watchdog.json`
  holds a copy of the last values pushed. After a restore the restored values reach the agent within 30 s
  of the API running.
- A service stopped from an SSH shell (not through EasyIMS) looks like an unexpected stop and is started
  again; stop it from the Services page, or turn its recovery off, to keep it down.
- The SIP OPTIONS probe appears in SIP traces as `User-Agent: EasyIMS-watchdog`.

## Verification

Unit tests cover the decision engine (confirmation, bounds, give-up, switches, operator stop, check
proving, P-CSCF limits, Diameter timing, persistence), the SIP probe against a UDP responder, the hosts
block restore and deployment tracking, the switch store and the push/adopt/merge logic (a fake database/sql driver and a fake agent: adoption, push after a change, an agent restarted with older values, a restore, an agent that is down, units unknown to the agent), the cloud-init file generation and idempotence, and the restart
drop-ins. Not verified without the lab: migration 00021 on MariaDB and a real backup, restore and push round trip, the OPTIONS reply of each CSCF on its real listeners (including
the P-CSCF's), the boot ordering of `easyims-host-guard.service` against a real cloud-init run, and a
rename of a Proxmox VM end to end.
