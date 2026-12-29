---
title: Logs and log shipping
summary: The central live log of every component, its filters and downloads, how secrets are masked, and shipping logs to your own servers over syslog (UDP, TCP or TLS).
order: 4
routes: [/logs]
tags: [logs, journal, journald, syslog, live log, filter, priority, Call-ID, IMSI, download, JSON lines, RFC 5424, RFC 3164, log shipping, syslog forwarding, UDP, TCP, TLS, CA bundle, mutual TLS, redaction, SIEM]
---

Every component of EasyIMS logs to the systemd journal. The **Logs** page shows all of them in one live view, filtered by function, priority, text and subscriber, and can forward them to your own syslog receivers.

## Concepts

On a classic IMS you would open a terminal per component and `tail` its log. Most real problems cross components: a registration failure shows up in the P-CSCF (IPsec), the I-CSCF (UAR), the S-CSCF (MAR) and the HSS at once. A central log merged by time, and filterable by Call-ID or IMSI, follows one event across all of them.

Logs leave the appliance for two reasons: to keep them longer than the host's disk allows, and to feed them to a central log system or SIEM. EasyIMS does this by forwarding them as syslog messages, which every log host and SIEM already understands, rather than with a logging agent.

## How EasyIMS does it

- **Source.** The privileged agent reads the journal, only for an allow-list of units: the IMS components and what they depend on.
- **Masking.** Before any line leaves the agent (to the page, a download or a shipment), secrets are masked: subscriber keys (K, OPc) in HSS output; nonces, responses, AUTS, CK and IK in Kamailio logs; passwords in database URLs; Authorization and provisioning-key headers; PEM private keys; and, as a safety net, any run of 32 or more hex digits that isn't a Call-ID.
- **Functions.** Lines are grouped by function rather than unit name: the CSCFs, **HSS**, **Media**, **Database**, **Cache**, **DNS**, **PSTN gateway**, the SMSC, the MMTel TAS, `easyims-mmtel`, the conference focus, the charging gateway, **Monitoring** and **Dashboards**, plus host functions **Time** (chrony), **Network** (systemd-networkd and systemd-resolved), **Dynamic routing** (FRR), **Firewall** (dropped packets from the kernel log; shown only when picked) and **EasyIMS** (the API, the agent, the network guard and the firewall service). They are grouped as IMS, Subscriber data, Media, PSTN Breakout, SMS, MMTel services, Charging, Data stores, Monitoring, Host and Management.
- **No separate retention.** EasyIMS reads the journal as it is; how long lines are kept depends on the host's journald settings and disk.

![Metrics and logs](img/operations-observability-stack.svg "Logs go from the journal through the agent, which masks secrets, to the live log, downloads and syslog shipping")

## The Live log section

| Control | What it does |
|---|---|
| **Functions** | Which components to show |
| **Priority** | All priorities, a level and worse (Emergency, Alert, Critical, Error, Warning, Notice, Info, Debug), or Emergency only |
| **Search** | Literal text, or a regular expression (RE2 syntax) |
| **Time range** | Live, Last 15 minutes, Last hour, Last 6 hours, Last 24 hours, Last 7 days, or a custom range |
| **Match** (Call-ID, subscriber, IP; the active filters show as chips below, each removable, with **Reset filters**) | A Call-ID; an IMSI, MSISDN or IMPU; an IP address |
| **Pause / Resume** | Freezes the live view without losing lines |
| **Download** | As JSON lines or syslog-style text; 100,000 entries by default, up to 1,000,000. Every download is recorded in the audit log (`logs.export`) |

The live view starts with the last 100 lines and streams new ones over a WebSocket.

## The Shipping section

Log shipping forwards the central log to syslog receivers (rsyslog, syslog-ng, a SIEM, a log collector) as the lines are logged, over UDP, TCP or TLS. Each destination has its own transport, message style and filters.

### Destination settings

| Setting | What it does | Default |
|---|---|---|
| **Name** | A label | |
| **Transport** | **UDP** (one datagram per message, RFC 5426), **TCP** (an octet-counted stream, RFC 6587) or **TLS** (the same stream inside TLS, RFC 5425) | TCP |
| **Host**, **Port** | The receiver | Port 514 (6514 for TLS) |
| **Message style** | **RFC 5424** (modern syslog with the time zone, and the component and unit as structured data), **RFC 3164** (classic BSD syslog; the time has no zone and is UTC) or **JSON** (one object per message: `timestamp`, `host`, `app`, `component`, `unit`, `severity`, `severity_code`, `facility`, `message` and `fields`) | RFC 5424 |
| **Facility** | The syslog facility the messages are filed under, or **As logged** to keep each entry's own | local0 |
| **Minimum severity** | Entries at this severity or worse are sent | Info |
| **App name** | A program name written into every message; empty keeps each entry's own | |
| **Host name** | A host name written into every message; empty uses the appliance's own | |
| **Components**, **Individual units** | Which components, and which systemd units besides, to send | None selected = everything, including the firewall log |
| **Backlog limit** | How many entries may wait while the receiver is unreachable (see below) | 200,000 |
| **Enabled** | | |

For **TLS**:

| Setting | What it does | Default |
|---|---|---|
| **Server name** | The name the receiver's certificate must carry | The host |
| **Verify the server certificate and name** | Turn off for testing only: the page warns | On |
| **CA bundle (PEM)** | The certificate authorities the receiver's certificate must chain to | The system's CAs |
| **Client certificate and private key (PEM)** | For receivers that require mutual TLS; give both | None |

The CA bundle, the client certificate and the key go into the secret store (as `logship.<id>.tls_ca`, `.tls_cert` and `.tls_key`) and are never shown again: the page only says that they are stored. Leave the fields empty when saving to keep what is stored, or tick **Remove** to delete it.

### Setting up a destination

1. **Add destination**, choose the transport and message style, and give the receiver's address.
2. For TLS, paste the CA bundle that signed the receiver's certificate (and the client certificate and key if it asks for one).
3. **Send test message**. It connects the way real shipping does, sends one message and shows it. Over UDP only the local send can be confirmed, so check the receiver.
4. Leave the destination **Enabled**. A new destination starts at the moment it is created; it doesn't send old history.

### How shipping behaves

- EasyIMS reads the journal for each destination every few seconds and sends what is new, in batches of up to 2,000 lines. Every destination has its own position in the journal, kept in the database, so a restart of EasyIMS continues where it stopped. The position moves only after a batch was handed to the network, so nothing is skipped; if EasyIMS stops between sending and saving, that one batch is sent again.
- **UDP gives no delivery guarantee**, and a TCP or TLS peer that crashes can lose what was in flight. Choose TCP or TLS when the logs matter.
- Messages are cut to 1,200 bytes of text over UDP and 8,192 over TCP and TLS. Secrets are masked before a line leaves the agent, as everywhere else.
- A destination that is down does not slow anything else: each destination runs on its own, with timeouts, and retries with a pause that grows from 3 seconds to a minute. The journal is the buffer, so nothing is held in memory.
- **Backlog limit.** While the receiver is unreachable the entries wait in the journal. If more than the limit wait, the oldest are skipped when shipping resumes, and the card counts them as **Dropped**. (The host's journald limits still apply: entries the journal has already discarded are gone.)
- Status: **Sending**, **Failing**, **Waiting for first message**, **Needs reconfiguration** or **Disabled**, with the last success, the time of the newest entry sent, backlog, dropped lines and total sent. The backlog is counted after a failure.

### Destinations from earlier versions

Earlier versions shipped files over SFTP with an SSH key. That is gone. Existing destinations were kept by name and component filters, **disabled** and marked **Needs reconfiguration**; their SSH keys were deleted from the secret store, and the file format became a message style (JSON lines → JSON, syslog text → RFC 5424). Open one with **Reconfigure**, choose the transport and port, and save. Files already delivered to the old servers stay there. Backups to SFTP are unaffected.

## Permissions

| Action | Permission |
|---|---|
| View the live log, download, list destinations | `logs.read` |
| Create, edit and delete destinations; send a test message | `system.write` |

## Best practices

- **Filter by Call-ID or IMSI** first, then widen. A copied Call-ID from the [call trace](/docs/operations/call-trace) gives every component's lines for that call; the trace's **Path & logs** view does this for you.
- **Start at Warning and worse** when looking for a fault; drop to Info or Debug only for the components involved.
- **Ship logs off the host** if you need more than a few days of history, for incident review or compliance.
- **Use TLS** when the receiver is not on a network you fully control, verify its certificate, and give the receiver a firewall rule that admits only the appliance.
- **Ship at Info** by default. Debug floods the receiver and the network. Prefer TCP or TLS over UDP when no line may be lost.
- **Treat shipped logs as sensitive.** Secrets are masked, but logs still hold subscriber identities, numbers and addresses.

## See also

- [Call trace](/docs/operations/call-trace)
- [Observability](/docs/operations/observability)
- [Audit](/docs/operations/audit): downloads and shipping changes are audited
- [Backup and restore](/docs/operations/backup-and-restore): backups can still go to SFTP
- [Security best practices](/docs/operations/security-best-practices)
