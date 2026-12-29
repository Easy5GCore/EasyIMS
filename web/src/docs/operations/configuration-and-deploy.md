---
title: Configuration and deploy
summary: How component configuration is edited, reviewed, validated and applied, what drafts and conflicts are, Advanced mode, and version history with rollback.
order: 1
routes: [/config, /config/$component, /jobs]
tags: [configuration, draft, review, apply, deploy, validation, kamailio -c, named-checkconf, promtool, diff, conflict, drift, Advanced mode, Monaco, revision, history, rollback, secret placeholder, wizard]
---

Every file EasyIMS manages can be seen and changed in the GUI, either as individual settings with their documentation or as the file itself. Changes never go live directly: they collect in a draft, are reviewed and validated, and are applied by a job that rolls itself back if the service doesn't come up healthy.

![Configuration lifecycle](img/operations-config-lifecycle.svg "Draft, review and apply, the apply job, outside edits, and revision history")

## Concepts

**Two layers.** Most settings come from the **IMS setup** wizard and the feature pages (**PSTN Breakout**, **SMS**, **MMTel services**, **Wi-Fi Calling**, **Charging**), which describe the whole site (domain, addresses, Rx or N5, carriers…). Deploying the site *renders* the files of every component from it. The **Configuration** pages then give you every individual setting and file of each component, including those no wizard covers.

**Draft, then apply.** Nothing you type changes a running service. You build a draft, review exactly what will change, let the component's own checker validate it, then apply it. This is the same discipline as a change ticket, built into the tool.

**The appliance owns the files.** EasyIMS records every version of every file it manages. Edits made outside EasyIMS (with an editor over SSH, or by a package upgrade) are detected and recorded too, never silently overwritten or reverted.

## How EasyIMS does it

### Components

| Component | Applied by | Checked with |
|---|---|---|
| P-CSCF, I-CSCF, S-CSCF | Restart | `kamailio -c`, run in a private network namespace so the check can't disturb the P-CSCF's IPsec |
| HSS (pyHSS) | Restart | YAML validation of `config.yaml` |
| RTPengine | Restart | None |
| MariaDB, Redis | Restart | None |
| DNS (BIND) | Reload | `named-checkconf -z` |
| Hosts file (`/etc/hosts`) | Nothing to restart | None |
| Host time (chrony) | Restart | `chronyd -p` on the whole configuration (`chrony.conf`, `conf.d`, `sources.d`); the time settings page's `easyims.conf` and `easyims.sources` also keep to the directives that page writes |
| Monitoring (Prometheus) | Restart | `promtool check config` |
| PSTN gateway (Asterisk) | Reload (some files restart it) | None: Asterisk has no offline checker |
| SMSC (VectorCore SMSC) | Restart | The SMSC's own `-check` of `smsc.yaml` |
| MMTel TAS (Kamailio) | Restart | `kamailio -c` |
| MMTel services and Ut (`easyims-mmtel`) | Restart | `easyims-mmtel -check` |
| Conference focus (Asterisk) | Restart | None |
| Charging gateway (`easyims-chfgw`) | Restart | `easyims-chfgw -check` |
| Dashboards (Grafana) | Restart | None |

On the Configuration index (and under **Components** in the navigation) they are grouped as IMS core, Subscriber data, Media, PSTN Breakout, SMS, MMTel services, Charging, Databases, Host and Monitoring. Under **Components** in the navigation they are sorted into folding groups: **SIP core** (the CSCFs, the TAS and the MMTel services), **Subscriber data & Diameter** (HSS, charging gateway), **Media & voice** (RTPengine, the PSTN gateway, voicemail, conference), **Messaging** (SMSC, MMSC and the MMS phone gateway (MM1)), **Data stores** and **Platform** (DNS, host time, monitoring, dashboards). Two pages hold two components as sections: **DNS (BIND)** with the **Hosts file**, and **Redis & MariaDB**. Each section is still its own component with its own draft, review and history, and keeps its own address (for example `/config/hosts`), so older links work. Each card shows badges such as **unapplied draft**, **changed outside EasyIMS**, **applying** or **not provisioned**.

### The draft

Each component has **one draft, shared by all users**, stored in the EasyIMS database. Settings edits and Advanced edits change the same draft, so two administrators working on the same component see each other's changes. **Discard draft** throws it away.

### Review & apply

**Review & apply · N files** opens **Review changes**. It:

1. **runs the native validator** first. "Validation passed" shows the command and how long it took. "Validation failed — this change can't be applied" lists the problems as `file:line` links that open the line in Advanced mode. Components without a checker say "No native validator for this component";
2. **shows the impact**: which units restart or reload, with what that means for calls (for example "Restarting rtpengine drops media for calls in progress"), or "No service restart needed";
3. **shows a diff** of every file, live on the left and draft on the right, with badges for **new file**, **deleted** and **changed on disk**;
4. **asks for a reason** ("Reason for this change (recorded in the audit log)"), optional but recommended;
5. **applies** with a button that says what will happen: **Apply & restart**, **Apply & reload** or **Apply**.

### The apply job

Applying runs a job (kind `config.apply`) you can follow on the **Jobs** page:

1. Check that the live files are unchanged
2. Snapshot the current configuration
3. Write the new files
4. Reload systemd unit definitions (only if unit files changed)
5. Restart or reload the units
6. Verify the services are healthy: units active, no unexpected restarts, within 10 seconds
7. Record the new revision

If any step fails, the previous files are restored and the services restarted automatically. The job ends as succeeded, failed, rolled back or partially rolled back, with a link to the full log and file diffs. Only one apply per component runs at a time.

### Deploying the site

**IMS setup** and the feature pages (**PSTN Breakout**, **SMS**, **MMTel services**, **Wi-Fi Calling**, **Charging**) save to the IMS site draft. Their **Deploy** step renders every affected component's files and shows each file's status: new, changed, unchanged, delete, or conflict. If you had edited a file by hand, the deploy merges: your edits are kept, merged in, or replaced, and a real conflict is marked "conflicts with your edits", with **Replace my edits with the new version** to resolve it.

The **Services** table under the files is the restart plan: for each service, **restart**, **reload**, **start**, **stop** or **keeps running**, with why and which changed files cause it. Only the services whose files change restart (or reload, where that is enough: BIND, Prometheus, the PSTN gateway's dialplan and endpoints). A deployment that changes nothing restarts nothing; a PSTN-only change reloads the gateway and leaves the IMS running. A changed DNS zone or `/etc/hosts` also restarts the three CSCFs (Kamailio resolves names at start and caches them) and reloads the gateway, and a CSCF whose database got new tables restarts. MariaDB's connection limit is raised live and Grafana picks up dashboards by itself, so neither restarts. The confirmation says the same in words, including whether calls in progress survive: restarting the P-CSCF, S-CSCF, rtpengine or the gateway drops the calls through it.

A Kamailio CSCF is never stopped or restarted within 10 seconds of its last start (Kamailio stopped that early can hang in its shutdown): the deployment waits, and says so in its log. If a stop hangs anyway, systemd kills it after 20 seconds (`TimeoutStopSec`). If a deployment fails, it puts the previous files back and restarts the services it had restarted or reloaded; the rest were never touched.

### Conflicts and outside edits

Your draft follows the live file. If a file was changed outside EasyIMS after you started editing it (a hand edit over SSH, or a deployment that rendered it again), EasyIMS merges your draft onto the live file as soon as the draft is read, reviewed or applied, and records the new live file as the draft's starting point. Applying never writes back the old content of a hand edit. The file page and Review then say "This file was changed outside EasyIMS after you started editing; your edits were merged onto it." with a link to the history, where the change is recorded as a revision.

The merge works line by line. Changes to different lines never conflict, even when they sit next to each other (you changed `backend`, someone else changed the two lines below it: both stay). Only a line that you and the outside change both edited, differently, is a **conflict**. Two edits that set a line to the same thing agree, even when one of them adds a comment after it (`port: 5060   # moved by hand` against `port: 5060`): the commented line is kept, with no conflict. Review then shows each conflict with the live lines (the hand edit) and your lines side by side. **Keep the live lines (hand edit)** is the default; **Use my edit** is a choice you make for that place. Apply asks for an answer to every conflict, and an apply that arrives without them is refused.

The same rule holds for deployments from IMS setup and the feature pages: every file a deployment writes has a recorded starting point (what EasyIMS last wrote), so your hand edits are kept or merged, and only a real conflict stops the deploy. A file that EasyIMS has no record of yet is written as before, and the deployment records it, so the next one protects it.

EasyIMS checks managed files every 20 seconds. An outside change is recorded as a revision marked "outside EasyIMS", raises a notice, is written to the audit log (`config.external_change`), and the file shows "This file was changed outside EasyIMS. The change is being recorded as a revision; EasyIMS never reverts it automatically."

## The Settings view

The default view of a component file lists **every setting the software supports**, not only those in the file, from a catalogue generated from the upstream sources.

- **Search** settings and their documentation. Filter by **All settings**, **Set in this file**, **Not set** or **Changed in draft**. Kamailio files also have an **All modules** switch.
- Each row shows the value, or "not set" with the default. Badges mark **new**, **off**, **restart** (applying this draft restarts the service) and **wizard**.
- **wizard** marks a value projected from the IMS setup wizard. You can change it here, but running the wizard again writes the wizard's value back. Change site-wide values in IMS setup instead.
- The info button (**Show help**) opens a panel with the description, an example, type, default, allowed values, unit, the value EasyIMS ships, what happens on apply (**Service restarts**, **Service reloads** or **No restart**), other names for the setting, and its source. **Open the upstream documentation** links to the project's own docs, and **Show in Advanced mode** jumps to the line.
- Add settings, sections and keys with the **Add…** buttons.

Files without a parser open in Advanced mode.

## Advanced mode

**Advanced** opens the file itself in a full code editor (Monaco), with syntax highlighting for Kamailio, INI, YAML, hosts and DNS zone files. Every managed file can be edited, including the CSCF routing scripts and systemd unit files, up to 4 MiB.

- Editing needs the `config.advanced` permission; without it the editor is read-only.
- **Save to draft** (or Ctrl/Cmd+S) saves to the same draft. **Revert edits** drops unsaved changes. Switching back to Settings saves automatically.
- The same review, validation and apply apply. For components with a validator, a syntax error can't reach the running service. For the PSTN gateway there is no offline checker, so test right after applying.

### Secrets in configuration

Passwords and keys never appear in the files you see. They show as placeholders such as `«secret:component.file.key»`, both on screen and in every stored revision; the real value is substituted only when the file is written to disk. A secret field has a **secret** badge and a **Change** button (needs `config.advanced`). See [Security best practices](/docs/operations/security-best-practices).

## Version history and rollback

Every apply, outside edit and rollback is recorded, and the history is never rewritten. **History** on a component page has two tabs:

- **Component versions**: each version of the whole component (all its files together) with its author, reason and time, and which files changed. The live one is marked **current**.
- **The file tab**: the revisions of one file, each marked with its source (EasyIMS, outside EasyIMS, first seen, restored, upgrade, package default) and a diff against the live file.

### One-click rollback

**Roll back the component to this version** (or **Roll back to this version** on a file revision) opens a rollback dialog that:

1. compares the live files with that version, file by file, and says which already match it and which weren't recorded then (those are left as they are);
2. runs the native validator on the old version and shows what restarts or reloads;
3. if the draft has unapplied edits to the same files, asks whether to **Discard those edits** or **Keep them in the draft**; draft edits to other files are not affected;
4. if a live file was changed outside EasyIMS since, warns that the rollback would replace that change and asks you to confirm;
5. asks for a reason ("Reason for the rollback (recorded in the audit log)") and rolls back.

The rollback runs as a job with the same health check and automatic restore on failure as an apply. It is recorded as a **new version** and in the audit log (`config.rollback`). If something blocks it, the dialog says "This rollback can't run" and why.

To roll back only part of a change, or edit an old version first, use **Load this revision into the draft** instead, then review and apply as usual.

> [!TIP]
> A rollback restores files, not data or wizard settings. Subscribers and host networking are not part of component versions (the network has its own [confirm-or-revert](/docs/network/changes-and-rollback)), and the IMS setup and PSTN Breakout settings stay as they are, so the next deploy renders the newer values again. To undo a wizard change for good, change it back in the wizard too.

## Permissions

| Permission | Allows |
|---|---|
| `config.read` | Viewing configuration, drafts, history |
| `config.write` | Editing settings, review, apply, discard, loading a revision |
| `config.advanced` | Advanced mode and changing secrets |

See [Users, roles and tokens](/docs/operations/users-roles-and-tokens).

## Best practices

- **Make site-wide changes in IMS setup or PSTN Breakout**, and use the Configuration pages for what they don't cover. Otherwise the next wizard run puts the wizard's value back.
- **Always write a reason.** It is the first thing you will want when reading the audit log months later.
- **Read the impact line before applying.** A CSCF restart drops calls and makes phones re-register; do it in a quiet period.
- **Don't edit managed files over SSH.** It works, and EasyIMS records it and keeps it: drafts and deployments merge onto it, and only a change to the very same line asks you to choose. Advanced mode is still the better place, because the change is reviewed and validated before it goes live.
- **Keep drafts short-lived.** A shared draft left open collects other people's edits and conflicts with outside changes.
- **After every apply, test**: a registration, a call, and for the PSTN gateway a short code.

## Common mistakes

| Mistake | Effect |
|---|---|
| Editing a wizard value on a Configuration page | The next IMS setup deploy writes the wizard's value back |
| Applying over a conflict without reading the diff | The outside change is overwritten (it stays in history) |
| Two people editing the same component | They share one draft; review shows both sets of changes |
| An Advanced-mode edit to the gateway's dialplan with a typo | Not caught before apply; the gateway logs the error at reload. Check the logs and the PSTN status |

## See also

- [Audit](/docs/operations/audit): every apply and outside change is recorded
- [Logs](/docs/operations/logs): what a service said when it restarted
- [Changes and rollback](/docs/network/changes-and-rollback): the network has its own confirm-or-revert flow
- [Architecture](/docs/ims/architecture): what each component does
