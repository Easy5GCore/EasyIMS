---
title: Self-recovery and host changes
summary: How EasyIMS restarts failed or stuck services on its own, with limits and a log, and how it guards against changes made to the host underneath it, such as a VM rename that makes cloud-init rewrite /etc/hosts.
order: 4.5
routes: [/health]
tags: [watchdog, self-recovery, restart, crash loop, systemd, start limit, cloud-init, hostname, etc/hosts, apt, upgrade, rename, proxmox, host guard]
---

Two parts of the **Health** page keep an eye on the host itself.

## Self-recovery

systemd already restarts a service that crashes: every service EasyIMS runs has `Restart=on-failure`, a wait between restarts and a **start limit** (5 starts in 10 minutes; 3 for the P-CSCF). Past the limit systemd gives up and the service stays *failed*. The EasyIMS agent, a small root service that starts at boot, takes over from there. It samples every service every 15 seconds and acts on:

- **A failed service.** It resets the failed state and starts the service.
- **A service that stopped and nobody asked it to.** It starts it again. A service you stop on the **Services** page, or that a deployment stops, is left alone (shown as *stopped on purpose*) until you start it.
- **A service that runs but does not answer.** Each CSCF (P-CSCF, I-CSCF, S-CSCF) is sent a SIP OPTIONS on its own listener; rtpengine is pinged on its control socket; the HSS API is asked over HTTP. If the check fails for several samples in a row, the service is restarted. A check that has never passed since the agent started is only shown, never acted on, so a wrong check cannot cause restarts.
- **A Diameter connection stuck closed.** For the I-CSCF and S-CSCF only: a peer that stays *Closed* for 15 minutes while its TCP port answers is a connection that will not come back by itself, and the CSCF is restarted. A peer whose port does not answer is the peer's or the network's problem: restarting this side would not help, so nothing is done and the Health card shows the peer as down.

### Limits

- Several failed samples in a row are needed first (3, or 8 for the P-CSCF), and nothing is done in the first 90 seconds after the agent starts.
- At most **3 attempts per hour** per service (2 for the CSCFs, including the P-CSCF) and a minimum gap between them (1 minute, 5 minutes for the S-CSCF and I-CSCF, 10 minutes for the P-CSCF). A P-CSCF restart drops every phone's registration and IPsec state, so it is restarted last and least, and never for a Diameter reason.
- When the attempts are used up the watchdog **gives up**: the service shows *gave up*, its Health card shows a warning, and nothing more is done until the service is healthy again for a while, or you start it yourself.
- It only touches the services EasyIMS runs. It never acts on the packet core, on FRR or on the EasyIMS API and agent themselves (systemd restarts those without limit).

### Settings

The **Self-recovery** card on the Health page has a global **Automatic recovery** switch and one **Recover automatically** switch per service. With recovery off the card still shows faults; it just does not act. The page lists everything the watchdog did, newest first: which service, why, which action, which attempt, and whether the service stayed up. Changing the switches is recorded in the audit log (`ims.watchdog_config`). The switches are stored in EasyIMS's database, so a [backup](/docs/operations/backup-and-restore) holds them and a restore brings them back: EasyIMS sends them to the agent a few seconds after it starts and whenever they differ (within about 30 seconds). The agent keeps a copy of the last values it was given, so recovery keeps working with the same switches while EasyIMS itself is down.

## Changes made to the host

EasyIMS builds and owns its software, its host name and a managed block of `/etc/hosts`. On Proxmox, renaming a VM makes **cloud-init** treat it as a **new instance** at the next boot. That sets a new host name, regenerates the SSH host keys, runs a package upgrade (Proxmox's cloud-init data asks for it) and rewrites `/etc/hosts` on every boot, which deletes EasyIMS's block, so the IMS names stop resolving.

### What EasyIMS does about it

- **Switches the two cloud-init modules off.** The agent writes `/etc/cloud/cloud.cfg.d/99-easyims-host.cfg`, which leaves `update_etc_hosts` and `package_update_upgrade_install` out of cloud-init's module lists. Cloud-init's user-data can override any setting in that directory, but not these lists, so setting `manage_etc_hosts: false` alone would not hold. The rest of cloud-init (users, SSH keys, host name) keeps working. The file is rewritten if `/etc/cloud/cloud.cfg` changes.
- **Puts the `/etc/hosts` block back.** The agent keeps a copy of the block EasyIMS last deployed. If the block is missing it is restored: at boot, after cloud-init finished (`easyims-host-guard.service`), and checked again every minute.
- **Reports what it cannot undo.** The **Changes made to the host** card lists: the host name changed, cloud-init ran again as a new instance, the SSH host keys changed, packages EasyIMS owns (Kamailio, rtpengine, BIND, Asterisk, MariaDB, Redis, chrony, nftables) changed version outside EasyIMS, and the hosts block was missing and was restored. These stay listed until you press **Accept the host as it is now**, which takes the host as the new reference (recorded in the audit log as `ims.host_guard_accept`).

If the host name changed, check that the TLS certificate and the IMS names still match it.

### Not to do

Do not run `apt dist-upgrade` or `apt upgrade` on the host: EasyIMS tests its components as a set. A service keeps running its old version until restarted, so an upgrade shows up on this card before it shows up as a fault.

## See also

- [Troubleshooting](/docs/operations/troubleshooting)
- [Logs](/docs/operations/logs)
