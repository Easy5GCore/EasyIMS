---
title: Audit log
summary: What the tamper-evident audit log records, how to search it and verify its hash chain, and how to use it in reviews and investigations.
order: 6
routes: [/audit]
tags: [audit, audit log, hash chain, tamper-evident, accountability, compliance, actor, action, verify]
---

The audit log records every change and every sign-in: who did what, to what, from where, and whether it worked. It is hash-chained, so a deleted or altered record is detectable.

## Concepts

An audit log is different from the service logs. Service logs say what the software did; the audit log says what **people and systems asked it to do**. It answers questions such as "who changed the firewall on Tuesday?", "which token deleted that subscriber?" and "who downloaded logs last month?".

To be trusted, it must be complete and tamper-evident. EasyIMS chains each record to the previous one with a SHA-256 hash, and the database refuses updates and deletions of audit records.

## How EasyIMS does it

Each record holds the time, the **actor** (a user, an API token, the system or the agent, with name and source IP), the **action**, the **target** (type and ID), the **result** (success, failure or denied), an error if any, details, and the hash. Secret values in the details are replaced with `«redacted»`; secrets are never recorded. Phone numbers are masked the way the trace pages mask them: only the last four digits are kept (a test-phone call to `+15551234567` is recorded as `+…4567`).

Actions recorded include:

| Area | Actions |
|---|---|
| Sign-in and access | `auth.login`, `auth.logout`, `auth.password_change`, `auth.policy_set`, `auth.totp_enable`, `auth.totp_disable`, `auth.passkey_add`, `auth.passkey_remove`, `auth.mfa_reset`, `setup.admin` (the first admin) |
| Users, roles, tokens | `user.create`, `user.update`, `user.delete`, `user.password_reset`, `user.unlock`, `role.create`, `role.update`, `role.delete`, `token.create`, `token.revoke` |
| Configuration | `config.apply`, `config.rollback`, `config.external_change`, `secret.set`, `secret.rotate`, `secret.history_scrub`, `ims.deploy`, `ims.emergency_ack` (the no-emergency-calling acknowledgement), `ims.addresses.*`, `pstn.save`, `pstn.deploy`, `sms.save`, `sms.deploy`, `mmtel.save`, `mmtel.deploy`, `mmtel.provision`, `wifi.save`, `wifi.deploy`, `charging.save`, `charging.deploy`, `charging.probe`, `packetcore.profile`, and `<kind>.rollback` for a settings version put back from its history |
| Network | `network.apply`, `network.confirm`, `network.revert`, `network.firewall_refresh`, `network.firewall_restore`, `network.routing.disable` (`easyimsctl routing disable`), `network.routing.refresh` (a BGP soft refresh), `network.routing.neighbor` (a routing neighbour's state changed) |
| Subscribers | `subscriber.create`, `subscriber.update`, `subscriber.delete`, `subscriber.import` (also from a linked EasyOpen5GS core: counts and the IMSIs created), `subscriber.import.overwrite` (a force overwrite from the core: the IMSIs replaced), `corelink.pair`, `corelink.unpair`, `corelink.keys_read` (how many subscribers' keys were fetched from the core, never the keys), `subscriber.keys` and `subscriber.sim_secrets` (that keys changed, never their values), `subscriber.deregister`, `subscriber.services`, `subscriber.dnd`, `subscriber.services_rollback` (MMTel services), `subscriber.ut_password` |
| System, logs and traces | `system.start`, service actions, `host.settings`, `host.time`, `tls.issue`, `tls.upload`, `logs.export`, `logship.*` (a destination created, updated or deleted), `trace.start`, `trace.stop`, `trace.settings`, `trace.clear`, `ims.crash_ack` (a service's crashes acknowledged on the Health page, with the note), `ims.watchdog_config` (self-recovery switches), `ims.host_guard_accept` (host changes accepted), `sms.test.send`, `sms.content.reveal`, `sms.queue.retry`, `sms.queue.cancel`, `sms.send.start`, `sms.send.finish`, `sms.send.cancel`, `sms.send.settings`, `sms.list.create`, `sms.list.update`, `sms.list.delete`, `charging.records.export`, `charging.records.settings` |

Denied attempts are recorded too: a user trying an action their role doesn't allow appears with the result **denied**.

## The Audit log page

[/audit](/audit) (needs `audit.read`) shows the newest records first, 100 at a time, with **Load older**. Columns: time, actor (name and IP), action, target, result. Click a row for its error, details and hash.

| Filter | How it matches |
|---|---|
| **Action prefix** | Such as `config.` for all configuration actions, or `network.apply` |
| **Actor** | The exact actor name |
| **Result** | Any result, Success, Failure or Denied |

**Verify chain** checks every record's hash against the previous one and reports "Audit chain intact · N records" or "Audit chain broken at record X". The same check runs on the host with:

```sh
easyimsctl audit verify
```

## Retention and export

Audit records are kept indefinitely; nothing prunes them. There is no export in the GUI yet; the records are available through [the API](/docs/api).

## Best practices

- **Write a reason** when applying configuration; it is stored with the change.
- **Use personal accounts and named tokens**, so actors identify people and integrations.
- **Review regularly**: filter on `auth.` for failed and denied sign-ins, `network.` and `config.` for changes, `token.` for new tokens, `logs.export` for log downloads.
- **Investigate `config.external_change`** (someone edited a managed file outside EasyIMS).
- **Verify the chain** periodically and after any suspected incident.
- **Restrict `audit.read`** to admins and auditors; the built-in viewer role doesn't have it.

## See also

- [Users, roles and tokens](/docs/operations/users-roles-and-tokens)
- [Configuration and deploy](/docs/operations/configuration-and-deploy)
- [Changes and rollback](/docs/network/changes-and-rollback)
- [Security best practices](/docs/operations/security-best-practices)
