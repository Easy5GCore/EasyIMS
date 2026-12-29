---
title: Users, roles and API tokens
summary: Accounts, the built-in and custom roles and their permissions, two-factor sign-in, sessions, and API tokens for automation, with least-privilege advice.
order: 5
routes: [/users, /profile]
tags: [users, roles, permissions, RBAC, admin, operator, viewer, API token, eims_, bearer, two-factor, MFA, TOTP, passkey, WebAuthn, password, session, lockout, least privilege, easyimsctl]
---

Everyone who uses EasyIMS signs in with their own account, and what they may do is set by roles made of permissions. Scripts and monitoring systems use API tokens. All of it is managed on **Users & access**.

## Concepts

**Role-based access control.** A *permission* allows one kind of action ("change host networking", "read logs"). A *role* is a named set of permissions. A user has one or more roles and gets the union of their permissions. You manage roles, not individual grants.

**Least privilege.** Give each person and each script only what their job needs. A monitoring system needs to read, not to restart services; a help-desk operator needs subscribers, not the firewall. If an account or token leaks, least privilege limits the damage.

## Permissions

| Permission | Allows |
|---|---|
| `system.read` | View system status and settings |
| `system.write` | Change system settings (including TLS, trace retention, log shipping) |
| `users.manage` | Manage users, roles and API tokens |
| `audit.read` | Read the audit log |
| `services.read` | View service status, health and dashboards |
| `services.control` | Start, stop, restart and reload services; start and stop traces |
| `logs.read` | Read service logs and call traces |
| `config.read` | View component configuration |
| `config.write` | Change component settings through the GUI, review and apply |
| `config.advanced` | Edit configuration files directly (Advanced mode) and change secrets |
| `subscribers.read` | View subscribers |
| `subscribers.write` | Create, change and delete subscribers, including their keys |
| `subscribers.deregister` | De-register a subscriber's phones from the IMS (blocking one also needs `subscribers.write`) |
| `secrets.export` | Export secret material (reserved; nothing uses it yet) |
| `network.read` | View host networking |
| `network.write` | Change host networking and the firewall |
| `jobs.read` | View jobs and their progress |
| `sms.read` | View the SMS log, queue and status, without message text |
| `sms.manage` | Retry and delete waiting SMS, and send test messages |
| `sms.content` | Read the text of SMS messages; every reveal is audited |
| `sms.send` | Send SMS from EasyIMS to subscribers (numbers, a list or everyone), manage recipient lists and the sending limits; every send is audited; see [Sending SMS](/docs/ims/sending-sms) |
| `backup.full` | Create, download and restore full backups (they hold every secret, the encryption key included); see [Backup and restore](/docs/operations/backup-and-restore) |
| `backup.subscribers` | Create and download subscriber backups (they hold subscriber keys); restoring one also needs `subscribers.write` |
| `cdr.read` | View call records and usage reports (they name callers and the numbers they called); see [Call records](/docs/operations/call-records) |
| `cdr.export` | Download call records as CSV; every download is audited |
| `system.power` | Reboot the host from System, Host, Operating system updates; every reboot is audited as `os.reboot` |

## Roles

Three roles are built in; they are marked **built-in** and can't be changed or deleted.

| Role | For | Permissions |
|---|---|---|
| **admin** | Full control, including users and Advanced mode | All |
| **operator** | Day-to-day operation: services, settings, subscribers, network | Everything except `system.write`, `users.manage`, `config.advanced`, `secrets.export`, `sms.content`, `sms.send`, `backup.full`, `backup.subscribers` and `system.power` |
| **viewer** | Read-only access | `system.read`, `services.read`, `logs.read`, `config.read`, `subscribers.read`, `network.read`, `jobs.read`, `sms.read`, `cdr.read` |

Note that the **viewer** role can read logs and traces, which contain subscriber identities, but not the audit log.

**Custom roles**: on the **Roles** section, **New role** takes a name, a description and the permission check boxes. Typical examples:

| Custom role | Permissions |
|---|---|
| Help desk | `subscribers.read`, `subscribers.write`, `logs.read`, `services.read` |
| Network engineer | `network.read`, `network.write`, `services.read`, `logs.read`, `jobs.read` |
| Auditor | `audit.read`, `config.read`, `system.read` |
| Monitoring (for a token) | `services.read`, `system.read` |

## Users

The **Users** section (needs `users.manage`) lists each user with their roles, two-factor method (passkey, app or off), status (active, locked or disabled) and last sign-in. Each row's menu can edit roles and name, set a password, reset two-factor, unlock, enable or disable, and delete. You can't delete or disable yourself, and the last active admin is protected. Deleted users' audit records keep their username.

**The first admin** is created on the **Welcome to EasyIMS** page with a one-time setup token, written at installation to `/var/lib/easyims/setup-token` (readable by root only) and deleted once an admin exists.

### Sign-in security

- **Passwords**: at least 12 characters, stored as argon2id hashes. Changing your password on **Profile & security** signs out your other sessions.
- **Two-factor sign-in**: passkeys (recommended; up to 10 per user) or an authenticator app (TOTP, 6 digits, 30 seconds; a code can't be reused). The second step must follow the password within 5 minutes and 5 attempts.
- **Sign-in policy** on the Users section: **Require two-factor sign-in** (you need a second factor yourself to turn it on; users without one are taken to set one up) and **Allow signing in with a passkey alone**.
- **Sessions** last 12 hours, ending after 30 minutes idle. The session cookie is HTTP-only, secure and same-site strict.
- **Lockout**: 10 failed sign-ins lock the account for 15 minutes; sign-in attempts are also rate-limited per address and per username.

There are no recovery codes. For a lost device, an admin uses **Reset two-factor**, or on the host:

```sh
easyimsctl user disable-mfa USER     # remove two-factor sign-in
easyimsctl user reset-password USER  # set a new password (ends the user's sessions)
easyimsctl user unlock USER          # clear a lockout and re-enable the account
easyimsctl user create USER admin    # create a user (password prompted)
```

## API tokens

Scripts and other systems use API tokens instead of passwords.

- A token looks like `eims_<8 hex>_<secret>`. Only a hash is stored; the token is shown **once**, when created ("Copy this token now — it won't be shown again").
- Send it as `Authorization: Bearer eims_…` to `/api/v1`. See [the API reference](/docs/api).
- On the **API tokens** section, **Create token** asks for a name (for example "monitoring"). The table shows name, owner, prefix, last used, expiry and **Revoke**.
- A token created in the GUI carries **its owner's full permissions and never expires**. Through the API you can create a token with a subset of your permissions (`permissions`) and an expiry (`expires_at`).
- Tokens can only be created from an interactive session, not by another token. Users manage their own tokens; `users.manage` sees everyone's.

> [!TIP]
> For least privilege, create a dedicated user with a narrow custom role (for example "Monitoring") and create the token as that user, or create the token through the API with only the permissions it needs and an expiry.

## Best practices

- **One account per person.** Never share the admin account; the audit log is only useful if actors are people.
- **Give most people operator or a custom role.** Keep `admin` for the few who manage users and need Advanced mode.
- **Require two-factor sign-in**, and prefer passkeys.
- **Scope and expire tokens.** One token per integration, named after it, with only the permissions it needs, revoked when the integration is retired. Check **Last used** for tokens nobody uses.
- **Disable, don't delete,** people who leave, if you want their account to stay visible in user lists; their audit records are kept either way.
- **Review roles regularly**, especially who has `config.advanced`, `network.write` and `subscribers.write`.

## See also

- [Audit](/docs/operations/audit): every sign-in, role change and token creation is recorded
- [Security best practices](/docs/operations/security-best-practices)
- [Observability](/docs/operations/observability): how roles map to Grafana roles
