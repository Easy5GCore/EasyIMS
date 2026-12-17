# ADR (number to be assigned; next after 0039): Alerts and notifications

- **Status:** Built, with unit tests. Not exercised against the lab or real notification services.
- **Date:** 2026-12-17
- **Deciders:** project owner (owner item 6), architect
- **Relates to:** ADR-0014 (configuration engine), ADR-0015 (secrets), ADR-0034 (scheduled backups), ADR-0037 (test phone)

The filename is descriptive because another branch may take the next number.

## Context

EasyIMS had no notifications. In one day several failures went unnoticed: the Wi-Fi calling ePDG
check failed for about 17 hours, a Diameter peer (PCRF) was down, a backup upload target failed
for two days, and the scheduled test call failed. Every one of them was already visible on a page.

## Decision

**A notification subsystem inside `easyims-api`** (package `internal/alerts`, handlers and sources
in `internal/api/alerts_*.go`), with a new Alerts page (Channels, Rules, History).

- **Channels:** email (SMTP with STARTTLS, TLS or none, PLAIN or LOGIN sign-in), generic webhook (JSON
  POST), Slack incoming webhook, ntfy and Telegram (Bot API `sendMessage`). Each has a "Send test".
- **Secrets** (SMTP password, webhook and Slack URLs, ntfy token, Telegram bot token) are one write-only
  value per channel in the secret store (`alerts.channel.<id>.secret`, ADR-0015). The API returns only
  `secret_set`. Delivery errors are scrubbed of the secret, because Go's HTTP errors repeat the URL.
- **Rules** are a fixed catalog (IMS function down, function degraded, Diameter peer down, ePDG check,
  backup failed, test call failing, registered phones dropped, component crash loop, job failed). Each has
  enabled, severity, hold-down, repeat interval, resolved message, and the channels it sends to (none
  listed: every enabled channel). Two rules carry numbers (drop percent and window; crashes and window).
  Stored as JSON in `app_settings` (`alerts.rules`, `alerts.channels`).
- **Evaluator:** a loop every 30 s (first look 45 s after start) reads the same sources the pages read:
  `Provisioner.Health` (functions, Diameter peers, ePDG, crashes), the cached Overview (registered
  count), the backup state of ADR-0034 (per target), the test phone status, and failed jobs. A pure
  function (`alerts.Step`) turns an observation into messages: first sight starts the hold-down, a
  condition that lasted the hold-down fires once, a reminder follows every repeat interval, and a
  condition that clears sends "resolved" only if it had fired. A source that can't be read leaves
  its alerts as they are (an unreadable source is not a recovery). The state is saved in
  `app_settings` (`alerts.state`) so a restart does not repeat alerts.
- **History:** table `alert_history`, one row per delivery (and one row, with the reason, when no
  channel receives an alert). Kept 90 days or 5000 rows.
- **Permissions:** `system.read` to read, `system.write` to change and test. No new permission.
  Changes are audited without secrets.

### Choices

- **Rules are a catalog, not a query language.** Operators asked what to be told about, not for an
  expression editor; each rule maps to something a page already shows.
- **Registered-phone drop** compares with the highest count in a window kept in memory. After a restart
  the window refills; a drop that began before the restart is seen only from the new baseline.
- **Failed jobs** are events with a time cursor (a job that finishes late is still seen); backup
  jobs are excluded because the backup rule covers them with per-target detail.
- **N5 peers** have no separate state in the health data; N5 trouble reaches the "function degraded"
  rule through the P-CSCF's warnings.
- **Webhook destinations are not restricted** (an administrator configures them); EasyIMS follows no
  redirects to other schemes beyond Go's default policy.

## Not done

- Notification of an alert through a channel that failed is not retried; the next reminder or the history
  shows it.
- No per-channel severity filter, no maintenance windows or silences.
- Not verified here: delivery to real SMTP, Slack, ntfy or Telegram services, and the sources against a
  live deployment (tests use local fake servers and fixtures).
