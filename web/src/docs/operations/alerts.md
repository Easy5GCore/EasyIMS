---
title: Alerts
summary: Notifications by email, webhook, Slack, ntfy or Telegram when an IMS function, a Diameter peer, a backup, the test call or the registered phones go wrong, and when they recover, with hold-down, reminders and a history of what was sent.
order: 3.7
routes: [/alerts]
tags: [alerts, notifications, email, smtp, webhook, slack, ntfy, telegram, monitoring, hold-down, repeat, resolved, severity, channel, rule, history, on-call]
---

A failure nobody sees is a long outage. **Alerts** (Monitoring, **Alerts**) sends a message when something EasyIMS watches goes wrong, reminds you while it lasts, and tells you when it is fixed. It has three sections: **Channels** (where messages go), **Rules** (what raises one and how) and **History** (what was sent).

## Channels

| Type | Needs | Stored encrypted |
|---|---|---|
| **Email (SMTP)** | Server, port, security (**STARTTLS**, **TLS** or none), optional username, sender, recipients. | The SMTP password. |
| **Webhook (JSON)** | A URL. EasyIMS POSTs `{"source":"easyims","title","message","severity","state","rule","key","time"}`. `state` is `firing`, `reminder`, `resolved`, `event` or `test`. | The URL, because it often carries a token. |
| **Slack** | An incoming-webhook URL. | The URL. |
| **ntfy** | Server (your own, or `https://ntfy.sh`) and topic; an access token if the topic is protected. | The token. |
| **Telegram** | Chat ID and a bot token from @BotFather (message the bot once first). | The bot token. |

Secrets are write-only: after saving they are never shown again, in the page or the API. Leave the field empty when you edit a channel to keep the stored value. Press **Send test** on a channel to deliver a test message right away; the result (delivered, or the server's error) shows on the row and in the history. A channel that is **disabled** receives no alerts.

With **None** as the security of an email channel, mail and sign-in cross the network in clear text; EasyIMS refuses to send a password that way except to the host EasyIMS runs on. **Skip the server certificate check** is for self-signed mail servers.

## Rules

Each rule has a switch, a **severity** (info, warning, critical), and:

- **Hold-down:** the condition must last this many minutes before the first message. A one-minute blip never alerts. 0 sends at once.
- **Repeat every:** a reminder this often while the condition lasts. 0 sends none.
- **Resolved message:** a message when the condition clears (only sent if the alert had fired).
- **Send to:** the channels that receive this rule's alerts. Tick none to send to every enabled channel.

| Rule | Raises an alert when |
|---|---|
| **IMS function down** | A function on the Health page is down. One alert per function. |
| **IMS function degraded** | A function shows a warning. Scheduled backups and the test phone are left out: they have their own rules. |
| **Diameter or N5 peer down** | A Diameter connection is not up (a peer that is switched off is ignored). N5 problems show as a warning of the P-CSCF function. |
| **ePDG check failing** | The Wi-Fi calling ePDG check reports a failure. |
| **Backup failed** | A scheduled backup failed, an upload to a target failed (one alert per target), or there was no good backup for twice the interval. It clears when a later run succeeds. |
| **Test call failing** | The [test phone](/docs/operations/test-phone) call failed, or has not run for three intervals. |
| **Registered phones dropped** | The registered count fell by at least the **drop** percentage, or to zero, compared with the highest count in the last **window** minutes. |
| **Component crashing repeatedly** | At least **N** crashes nobody acknowledged on the Health page in the last **window** minutes. |
| **Job failed** | A job failed (deploy, restore, import, ...). One message per job, no hold-down, repeat or resolved message. Backup jobs are covered by the backup rule. |

Rules take effect when saved. There is nothing to deploy.

## How an alert behaves

EasyIMS reads its sources every 30 seconds. A condition that appears is **waiting** until the hold-down has passed, then **fires** once. While it lasts, a **reminder** goes out every repeat interval. When it clears, the **resolved** message is sent. If a source can't be read (for example the health checks time out), alerts that depend on it stay as they are: not being able to look is not a recovery. After EasyIMS starts it waits 45 seconds before the first look, so services that are still starting don't alert.

The state of what is firing survives a restart of EasyIMS: it won't send the same alert again.

## History

**History** lists **Active now** (what is firing, or waiting out its hold-down) and every message sent: when, what (firing, reminder, resolved, event, test), severity, the channel, and whether the channel accepted it or what it answered. An alert with no enabled channel is recorded too, with the reason, so a missing channel is visible. Records are kept for 90 days.

## Permissions

Reading needs `system.read`; changing channels and rules and sending tests needs `system.write`. Changes are audited (`alerts.*`) without secrets.

## If messages don't arrive

1. Use **Send test** on the channel and read the error in the row.
2. Email: check the port matches the security (587 with STARTTLS, 465 with TLS), and that the account may send as the sender address.
3. Webhooks and Slack: the receiving side's answer (status and text) is in the history.
4. Telegram: the bot must be allowed to write to the chat: send it a message first, or add it to the group.
