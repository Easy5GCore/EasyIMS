# ADR-0026: Confirm-or-rollback for service-address changes, and a version history with rollback for every setting

- **Status:** Accepted (owner, 2026-12-12: a 3-minute confirm-or-automatic-rollback for applied network and service-address changes, the firewall updated with binding changes, and version history with one-click rollback for everything). Built 2026-12-12, with unit tests of the address-change state machine (`internal/ims/addrtx_test.go`, API restart included) and of component rollback (`internal/configengine/rollback_test.go`). Exercised on the EasyIMS VM in the dev lab on 2026-12-12: service-address changes kept, rolled back by hand, and rolled back automatically when the window ran out, with the firewall restored each time; rollbacks from the version history of the deployed IMS site, a component's files, the network model, trace retention, log shipping, the sign-in policy and the packet-core profile. On 2026-12-13 the move of the dev lab's P-CSCF and media addresses to the new lab network was a service-address change and was kept; the real-phone VoLTE and 4G↔5G calls that night (real eNodeB and gNodeB, Open5GS 2.8.0) ran on it. Host-network confirm windows: [ADR-0010](0010-network-backend-networkd.md). Not verified live: an automatic rollback after an API restart or a host reboot inside the window, recovery from a real lock-out, one pending change across the network and the IMS (unit tests only), and the cases CFG-03 to CFG-05 and NET-12 of the [final acceptance test](../testing/final-acceptance-test.md)
- **Date:** 2026-12-12
- **Deciders:** project owner, architect
- **Amends:** [ADR-0010](0010-network-backend-networkd.md) (one pending change at a time, across the host network and the IMS), [ADR-0011](0011-loopback-first-bindings.md) (moving a service address is a transaction), [ADR-0014](0014-configuration-engine.md) (revisions grouped into component versions, recorded deletions, previewed rollbacks), [ADR-0016](0016-firewall-nftables.md) (the firewall follows an address change strictly and is restored exactly)
- **Code:** `internal/ims/addrtx.go`, `addrtx_backend.go`, `bindings.go`, `siterollback.go`, `versions.go`; `internal/network/services_plan.go`; `internal/configengine/rollback.go`; `internal/settingsver/`; `internal/api/history.go`, `history_handlers.go`, `bindings_handlers.go`; migrations `00009_site_versions.sql`, `00010_settings_versions.sql`

## Context

- **Moving a service address can lock things out.** The P-CSCF's SIP and IPsec addresses, rtpengine's media address, the Rx and N5 listeners, BIND, and the PSTN gateway's trunk, media and IMS addresses are all slots on the Service addresses card ([ADR-0011](0011-loopback-first-bindings.md)). Moving one rewrites CSCF, rtpengine and Asterisk files and the generated firewall rules ([ADR-0016](0016-firewall-nftables.md)). A deployment can pass its own checks (units up, sockets bound) and still cut off the UEs, the packet core, the carriers or the admin's browser. Host network changes already had a confirm window ([ADR-0010](0010-network-backend-networkd.md)); IMS deployments did not.
- **Per-file revisions are not enough to undo a change.** [ADR-0014](0014-configuration-engine.md) recorded a revision per file. A deployment writes many files across several components, and it also changes the services' state and the firewall, so rolling back one file does not undo it. A file that a change removed left no record.
- **Settings that aren't files had no history:** the network model, trace retention, log-shipping destinations, the sign-in policy and the packet-core profile.
- **Owner request (2026-12-12):** confirm-or-automatic-rollback (3 minutes) for applied network and service-address changes, with the firewall updated automatically on binding changes; version history with one-click rollback for everything (each component, each file, and structured settings such as the IMS site, PSTN and the network).

## Options considered

| Option | Pros | Cons |
|---|---|---|
| Rely on a deployment's own automatic rollback | Exists already | It undoes only what fails verification. A lock-out passes verification |
| **Wrap the deployment in a confirm-or-rollback transaction, with a server-side timer, persisted state and an exact restore from a recorded version** | The model admins already know from the Network page. Works when the browser loses the page or easyims-api restarts. Restores the firewall and the services' state, not only the files | One more state machine. A rollback restarts services |
| Put the timer in `easyims-agent` with a boot guard, as for networkd | Runs even when easyims-api is down | The restore needs the API's renderer, configuration engine and job runner. The pending change is persisted, so recovery at API start covers a restart |
| One generic snapshot (database plus files) per change | One mechanism | Heavy. Holds secrets. Rolls back unrelated settings together |
| **Three histories, one per kind of state:** file revisions grouped into component versions; deployed-site versions; settings versions | Each is restored the way it is applied, with that kind's own checks. Secrets stay out | Three retention rules and three rollback paths |

## Decision

**A service-address change is deployed as a confirm-or-rollback transaction, and every setting has a version history that can be rolled back to.** One change may wait for confirmation at a time, across the host network and the IMS.

### 1. Confirm-or-rollback for service-address changes

1. **Review** (`POST /api/v1/ims/bindings/review`, no side effects) lists:
   - the slots that move;
   - the firewall rules the change opens and closes (`DiffServiceRules`);
   - problems, which block the change: an address not on this host, a loopback address where something outside must reach it, a clash, an IMS core that was never deployed, nothing to apply;
   - warnings, which need an acknowledgement:
     - the browser's address is not in the management sources;
     - the rule for the address this page uses is removed;
     - a service takes the SSH port;
     - another firewall is active;
     - the page's own address is involved;
     - the packet core's P-CSCF list must change too;
     - a carrier must allow-list a new trunk address.
2. **Apply** (`POST /api/v1/ims/bindings/apply`, window 30–900 s, **180 s by default**):
   - **One pending change.** Refused while a network change waits for confirmation, or another address change is applying, pending or rolling back. While an address change is active, IMS deployments and network changes are refused too (`network.ErrOtherChangePending`; the network service's guard).
   - **Reservation.** The change reserves every IMS component in the configuration engine until it is kept or rolled back, so nothing else rewrites the files a rollback restores.
   - **Snapshot first.** The job's first step records the configuration in force as a version (`live_snapshot`):
     - the files the current and the new site render, as they are on disk, with their configuration-engine base revisions;
     - the active and enablement state of the managed units;
     - the EasyIMS firewall ruleset.

     If the snapshot can't be recorded, nothing is changed.
   - **Strict firewall.** An ordinary IMS deployment (recorded as `addresses_apply`) follows, except that the firewall step is strict: if the ruleset can't be read or brought in line with the new addresses, the deployment fails and puts everything back. An ordinary deployment would only report it.
   - A deployment that fails restores the previous configuration itself, and the change ends `failed`.
3. **Confirm window.** Once the change is in force it is `pending` with a deadline. The admin keeps it (`…/tx/{id}/confirm`) or reverts it at once (`…/tx/{id}/revert`). With no confirmation by the deadline, easyims-api rolls it back by itself (`auto_rollback`). A confirmation that arrives after the deadline is refused.
4. **Exact restore.** The rollback job puts back the recorded version:
   1. **Files.** Changed files are rewritten and files the version didn't have are deleted. Each write is guarded by the expected SHA-256. Base revisions are restored too, so the admin's own edits can still be told apart.
   2. `daemon-reload`.
   3. **Site and draft.** The site in force is put back. The IMS setup draft keeps the rejected settings, so they can be fixed and tried again.
   4. **Firewall.** The ruleset is restored and committed at once.
   5. **Services.** Each is brought back to its recorded state: stopped or started (restarted when files changed), and enabled or disabled as it was. Then easyims-api checks for 15 s that they stay up.
   6. **Record.** The result is recorded as a new version.

   If the firewall can't be restored, the services are restored anyway and the job fails with a pointer to Network → Firewall. A rollback that can't start is retried every 15 s.
5. **Persistence and restarts.** The change is stored in `app_settings` (`ims.address_tx`). When easyims-api starts:

   | State at start | What happens |
   |---|---|
   | Applying, before the snapshot was recorded | Failed; nothing was changed |
   | Applying, after the snapshot | Rolled back |
   | Rolling back | Resumed |
   | Pending, deadline passed | Rolled back |
   | Pending, deadline not reached | Its timer is armed again |

   The version a pending change would restore is never pruned.
6. **Rolling the deployed IMS back to any version** (History) is the same transaction.
   - **Preview:**
     - addresses that move;
     - file diffs, with secrets masked;
     - each component's native check of the restored files;
     - what happens to the services;
     - firewall restore;
     - secrets the files need.
   - **Blockers:** missing secrets, a failed native check, another pending network change, or a configuration change running.
   - **Choices:**
     - files changed outside EasyIMS since the history recorded them need an acknowledgement (they are recorded before being replaced);
     - when the draft holds undeployed settings, the admin chooses to keep or replace them;
     - a preview that no longer matches the state in force is refused.

### 2. Version history for everything

History is never rewritten: a rollback is recorded as a new version.

1. **Configuration files** (configuration engine, [ADR-0014](0014-configuration-engine.md)).
   - **Component versions.** Revisions stay per file, and the history groups them into **component versions**. The revisions of one change set form one version. Revisions recorded without one (older deployments, the first scan, external edits) are grouped while they share source and author and follow each other within 30 s.
   - **What each version shows:** its source (GUI apply, IMS deployment, PSTN deployment, service addresses, rollback, external edit, initial scan, upgrade) and the status of the job that wrote it.
   - **Recorded deletions.** A file a change removed is recorded as a `deleted` revision (migration 00010). The history shows the removal, and a rollback re-creates the file knowingly.
   - **Rollback** goes to one file's revision or to a whole component version.
     - **Preview:** the diff from the live files to the target, native validation of the target, and the restart impact.
     - **Blockers:** missing secrets, failed validation.
     - **Choices:** files holding external edits need a confirmation (the edits stay in the history), and draft edits to the same files are kept or discarded. Stale previews are refused.
     - **How it runs:** through the apply pipeline (validate, snapshot, write, reload or restart, verify, automatic restore on failure). IMS-setup base revisions are kept in step. There is no confirm window.
     - A rendering that was merged with the admin's edits and never live on its own can't be restored.
2. **Deployed IMS site** (`site_versions`, migration 00009).
   - **What makes a version:** an IMS or PSTN deployment, a service-address change, a snapshot before a change, or a rollback.
   - **What a version holds:**
     - the site;
     - the rendered files as deployed;
     - the services' state;
     - the firewall ruleset.
   - **Retention:** the **newest 100** are kept, plus the one a pending change would restore.
   - **Rollback** is the transaction in §1.
3. **Structured settings** (`settings_versions`, migration 00010).
   - **Kinds:** the network model, trace settings, the packet-core profile, the sign-in (auth) policy, and the log-shipping destinations (their settings, not their keys or state).
   - **Recording:** a version is recorded on every save that changes the value, and for the network when a change is confirmed. The first recorded change also records the value in force before it (`initial`), so it can be undone too.
   - **Retention:** the newest 200 per kind.
   - **Rollback:**
     - **Preview:** the JSON diff, today's validation (problems block) and warnings (acknowledged).
     - **The network** goes through [ADR-0010](0010-network-backend-networkd.md)'s confirm-or-rollback transaction.
     - **The others** are applied at once, after the checks saving them runs.
     - **Log shipping** is reconciled: removals first, then changes, then re-creations.
4. **API and permissions.**
   - `GET /api/v1/history/{kind}` (kinds: `site`, `network`, `tracing`, `logship`, `auth`, `packetcore`), `…/versions/{id}`, `…/versions/{id}/preview`, `…/versions/{id}/rollback`;
   - `/api/v1/config/components/{component}/versions`, `…/rollback/preview`, `…/rollback`.

   Reading a history needs the read permission of the page that shows those settings, and rolling it back needs the permission that saving them needs. Component rollbacks need `config.write`. Every rollback is audited.

### 3. Secrets are never versioned

- **Placeholders, not values.** Configuration revisions and site versions keep secrets as `«secret:…»` placeholders, filled from the secret store only when the agent writes a file. Carrier passwords are blanked before a site is recorded.
- **The rare exception.** A live file may carry a secret value that the secret store doesn't hold. That value is saved **encrypted in the secret store** under a per-version reference (`secret_ref`), never in the version row, and deleted when the version is pruned.
- **Missing secrets.** A version whose secrets no longer exist can't be rolled back. Its preview says which ones are missing.
- **Settings versions hold no secrets.** Keys and passwords live in the secret store. The history view also redacts secret-looking fields, as a second line of defence.

## Consequences

- **Bounded lock-out.** A service-address change that locks someone out costs at most the confirmation window, then the previous files, services and firewall come back exactly.
- **Rollbacks restart services.** They restart the services whose files change, which drops their calls in progress.
- **One change at a time.** While an address change or a network change waits, the other kind and IMS deployments are refused.
- **The timer lives in easyims-api.** If easyims-api is down at the deadline, the rollback runs when it starts again. Unlike the networkd engine, there is no agent-side timer or boot guard for IMS changes.
- **Storage.** Site versions carry full rendered files. Their limit (100) and the settings limit (200 per kind) bound them. Configuration-engine revisions are not covered by these limits.
- **A rollback is only as good as the restored files.** A configuration-engine or site rollback runs the components' native validators first. Asterisk has no offline validator ([ADR-0025](0025-pstn-asterisk-gateway.md)), so its files are checked only by loading them.
- **Phase 8 must verify:**
  - lock-out cases (P-CSCF, trunk and management address moves);
  - expiry during an easyims-api restart and a host reboot;
  - firewall restore failure;
  - rollback across a PSTN deployment.
- **Revisit if:**
  - IMS changes need to survive a host that stays down past the deadline (move the timer into the agent);
  - the histories need longer retention or export.
