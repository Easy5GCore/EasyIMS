---
title: Secret rotation and history masking
summary: How to give EasyIMS's generated passwords and keys new values from the Secrets page, what a rotation restarts, and how secrets are kept out of the configuration history and job logs.
order: 7.5
routes: [/secrets]
tags: [secrets, rotation, rotate, password, provisioning key, ARI, SMPP, database password, masking, placeholder, history, scrub, redaction]
---

EasyIMS generates the passwords and keys its components use to talk to each other: database accounts, pyHSS's provisioning API key, the conference focus's ARI password, the SMPP account EasyIMS sends test messages with. They live encrypted in the secret store (see [Security best practices](/docs/operations/security-best-practices)). Rotate one whenever it may have been exposed, and as routine hygiene.

## Rotating a generated secret

**Secrets → Generated secrets** lists every secret EasyIMS made for the deployed site, with the files, services and database account each one is used by. **Rotate** (needs `config.advanced` and `config.write`) shows exactly what will be touched, then:

1. stores a new random value (24 random bytes) in place of the old one, which is not kept;
2. deploys the site in force again, as a job you can follow: the new password is set on its MariaDB account, every file holding the secret, or a copy of it, is written again, and the restart planner restarts or reloads only the services whose files changed;
3. records `secret.rotate` in the audit log, and the job in **Jobs**, without any value.

Your saved but undeployed settings (IMS setup, PSTN, SMS, MMTel) are left as they are: a rotation deploys what is in force, not the draft.

| Secret | Also held by | Restarts |
|---|---|---|
| Conference focus ARI password | easyims-mmtel's copy | the conference focus (conferences in progress end) and easyims-mmtel |
| pyHSS provisioning API key | easyims-mmtel's copy (Ut) | pyHSS (Diameter peers reconnect) and easyims-mmtel |
| pyHSS, MMTel, P-, I- and S-CSCF database passwords | — | the one service using the account; restarting the P-CSCF drops IPsec associations, so UEs re-register |
| SMSC test-message SMPP password | — | nothing: the SMSC takes it over its API at once |

The TLS CA bundle and client certificate of a log-shipping destination are replaced from **Logs → Shipping** (edit the destination and paste the new PEM). Secrets EasyIMS found in sample files and carrier passwords are not generated: **Change** them (carrier passwords on the PSTN page) and apply the component that uses them.

If the deployment fails before any database account or file could use the new value, the old value is put back. After that point the new value stays, files restored by the rollback are filled with it too, and the next deployment writes it wherever it is still missing.

## How secrets stay out of the history

Every file is shown, diffed and stored with each secret replaced by a `«secret:name»` placeholder; only the file on disk holds the value. A value counts as a secret when:

- its key is one the component declares secret, or that the settings catalog marks secret; or
- its key's words name a secret: password, passwd, secret, token, credential, passphrase, psk, HA1, a word ending in *pass* (`requirepass`, `mysql-pass`), or *key* after a qualifier (`provisioning_key`, `hss_key`, `secret_key`), in any syntax: YAML (nested, quoted, list items), INI, environment files, systemd `Environment=`, Kamailio `#!define`, `#!substdef` and `modparam`, Asterisk sections (`password`, `secret`, `md5_cred`, pjsip auth), Redis, TOML, BIND; or
- it is the password in a URL (`mysql://user:password@host`).

Keys whose last word says the value is *about* a secret are not masked: `password_format`, `secret_file`, `token_expiry`, `max-password-errors`. Neither are switches (`yes`, `no`, `on`, `off`) or a path under a *key* name (`private_key = /etc/tls/key.pem`). Job logs also replace every known secret value wherever it appears, and log and audit details redact keys with these names.

### Re-masking what is already stored

When the rules improve, values stored under the older rules are re-masked. **History masking** on the Secrets page shows the last run. It runs by itself at startup once per rules version, and **Re-mask now** runs it on demand (**Check now** only counts). It covers configuration revisions, the file diffs of jobs, drafts, deployed-configuration versions, settings versions and job logs, in two passes:

- **by key**: stored configuration content is masked again with the current rules;
- **by value**: every value the secret store holds that is distinctive enough to search for (at least 10 characters, mixed) is replaced by its placeholder wherever it appears, also inside JSON.

A value found under a newly recognised key takes the name of the stored secret it belongs to, so restoring that revision writes today's value. If the store has no such secret, the value is kept there under the placeholder's name, so the restore still works.

The run is audited as `secret.history_scrub` with counts only: values masked, rows changed, values kept, and what is left (should be 0). The audit log is append-only and hash-chained, so it is searched but never changed. If **Audit records** is not 0, a secret value reached an audit record: rotate that secret.

## After a secret was exposed

1. Rotate it on the Secrets page and wait for the job to succeed.
2. Run **Re-mask now** and check that **Left in history** is 0.
3. Check the services the job restarted (calls, registration, conference, SMS) on **Overview** and **Health**.
4. Old database backups and copies of `/etc` still hold the previous value: treat them accordingly.
