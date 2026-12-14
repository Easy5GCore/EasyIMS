---
title: Logs and log shipping
summary: The central live log of every component, its filters and downloads, how secrets are masked, and shipping logs to your own servers over SSH.
order: 4
routes: [/logs]
tags: [logs, journal, journald, syslog, live log, filter, priority, Call-ID, IMSI, download, JSON lines, RFC 5424, log shipping, SFTP, SSH, authorized_keys, host key, redaction, SIEM]
---

Every component of EasyIMS logs to the systemd journal. The **Logs** page shows all of them in one live view, filtered by function, priority, text and subscriber, and can ship them to your own log servers over SSH.

## Concepts

On a classic IMS you would open a terminal per component and `tail` its log. Most real problems cross components: a registration failure shows up in the P-CSCF (IPsec), the I-CSCF (UAR), the S-CSCF (MAR) and the HSS at once. A central log merged by time, and filterable by Call-ID or IMSI, follows one event across all of them.

Logs leave the appliance for two reasons: to keep them longer than the host's disk allows, and to feed them to a central log system or SIEM. EasyIMS does this with plain SSH (SFTP), which every log host already supports, rather than a logging agent.

## How EasyIMS does it

- **Source.** The privileged agent reads the journal, only for an allow-list of units: the IMS components and what they depend on.
- **Masking.** Before any line leaves the agent (to the page, a download or a shipment), secrets are masked: subscriber keys (K, OPc) in HSS output; nonces, responses, AUTS, CK and IK in Kamailio logs; passwords in database URLs; Authorization and provisioning-key headers; PEM private keys; and, as a safety net, any run of 32 or more hex digits that isn't a Call-ID.
- **Functions.** Lines are grouped by function rather than unit name: the CSCFs, **HSS**, **Media**, **Database**, **Cache**, **DNS**, **PSTN gateway**, the SMSC, the MMTel TAS, `easyims-mmtel`, the conference focus, the charging gateway, **Monitoring** and **Dashboards**, plus host functions **Time** (chrony), **Network** (systemd-networkd and systemd-resolved), **Dynamic routing** (FRR), **Firewall** (dropped packets from the kernel log; shown only when picked) and **EasyIMS** (the API, the agent, the network guard and the firewall service). They are grouped as IMS, Subscriber data, Media, PSTN Breakout, SMS, MMTel services, Charging, Data stores, Monitoring, Host and Management.
- **No separate retention.** EasyIMS reads the journal as it is; how long lines are kept depends on the host's journald settings and disk.

![Metrics and logs](img/operations-observability-stack.svg "Logs go from the journal through the agent, which masks secrets, to the live log, downloads and SSH shipping")

## The Live log tab

| Control | What it does |
|---|---|
| **Functions** | Which components to show |
| **Priority** | All priorities, a level and worse (Emergency, Alert, Critical, Error, Warning, Notice, Info, Debug), or Emergency only |
| **Search** | Literal text, or a regular expression (RE2 syntax) |
| **Time range** | Live, Last 15 minutes, Last hour, Last 6 hours, Last 24 hours, Last 7 days, or a custom range |
| **Quick filters** | A Call-ID; an IMSI, MSISDN or IMPU; an IP address |
| **Pause / Resume** | Freezes the live view without losing lines |
| **Download** | As JSON lines or syslog-style text; 100,000 entries by default, up to 1,000,000. Every download is recorded in the audit log (`logs.export`) |

The live view starts with the last 100 lines and streams new ones over a WebSocket.

## The Shipping tab

Log shipping copies the central log to remote servers in batches over SFTP. Each destination has its own SSH key.

### Destination settings

| Setting | What it does | Default |
|---|---|---|
| **Name** | A label | |
| **Host**, **Port** | The SSH server | Port 22 |
| **User** | The account on that server | |
| **Remote directory** | Absolute, or relative to the user's home; created if missing | |
| **Lowest priority to ship** | Lines at this priority or more severe are shipped | Info |
| **Interval** | Every minute, 5 minutes, 15 minutes, hour, 6 hours or day | 5 minutes |
| **Format** | **JSON lines**, or **Syslog-style text** (RFC 5424) | JSON lines |
| **Compress files with gzip** | Gzips each file | |
| **Enabled** | | |
| **Functions** | Which functions to ship | None selected = everything, including the firewall log |

### Setting up a destination

1. Create the destination. EasyIMS generates an ed25519 key pair for it and shows an **authorized_keys line**.
2. On the log server, add that line to `~<user>/.ssh/authorized_keys`. Restrict the account to SFTP in a chroot if you can.
3. Fetch and **accept the server's host key**. EasyIMS pins it by fingerprint and refuses to ship until you do. A changed host key stops shipping and is written to the audit log.
4. **Test connection**, then **Ship now** for a first batch.

Use **Rotate key** to replace the key pair; add the new authorized_keys line to the server.

### How shipping behaves

- Batches hold at most 20,000 lines or 16 MiB, and a run sends at most 25 batches, so a long backlog catches up over several runs.
- Each file is uploaded under a temporary name (`.<name>.part`) and renamed when complete. The position in the journal is saved only after that, so nothing is lost or sent twice, even if the connection drops.
- Files are named `<host>_<timestamp of the first entry>` with `.jsonl` (or the syslog extension), plus `.gz` when compressed.
- A new destination starts from the time it was created; it doesn't ship old history.
- Status: **Shipping**, **Failing**, **Host key not accepted**, **Waiting for first run** or **Disabled**, with last success, shipped-through time, backlog, next run, total shipped and last file.
- When the server is down, each run fails and the **backlog** grows: it's counted after failed runs too. When the server is back, the next run catches up from where the last file ended.
- Turning a destination off (**Enabled**) stops its runs; nothing more is sent. **Delete** also removes its private key from the secret store; the files already on the server stay there.

The private key is kept in the secret store and never shown.

## Permissions

| Action | Permission |
|---|---|
| View the live log, download, list destinations | `logs.read` |
| Create, edit and delete destinations; rotate keys; accept host keys; test; ship now | `system.write` |

## Best practices

- **Filter by Call-ID or IMSI** first, then widen. A copied Call-ID from the [call trace](/docs/operations/call-trace) gives every component's lines for that call; the trace's **Path & logs** view does this for you.
- **Start at Warning and worse** when looking for a fault; drop to Info or Debug only for the components involved.
- **Ship logs off the host** if you need more than a few days of history, for incident review or compliance.
- **Use a dedicated, SFTP-only account** on the log server, one per appliance, and keep the host key pinned.
- **Ship at Info** by default. Debug floods the server and the network.
- **Treat log files as sensitive.** Secrets are masked, but logs still hold subscriber identities, numbers and addresses.

## See also

- [Call trace](/docs/operations/call-trace)
- [Observability](/docs/operations/observability)
- [Audit](/docs/operations/audit): downloads and shipping changes are audited
- [Security best practices](/docs/operations/security-best-practices)
