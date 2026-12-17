# ADR-0040: Log forwarding over syslog (UDP, TCP, TLS) instead of SSH/SFTP

- **Status:** Accepted (owner item 13). Built; tested against local UDP, TCP and TLS listeners (see below).
- **Date:** 2026-12-17
- **Deciders:** project owner, architect
- **Relates to:** ADR-0026 (settings history, `logship` kind), ADR-0034 (SFTP backup targets keep the SSH helpers, now in `internal/sshkeys`)
- **Note on the number:** the file name is descriptive on purpose; if another branch took 0040, renumber this one.

## Context

Log shipping copied the central log to a server in batch files over SFTP, every minute to every day,
with a per-destination SSH key and a pinned host key. Log systems and SIEMs do not take files over
SFTP; they take syslog. The owner asked for shipping via syslog, in JSON or classic styles, with TLS.

How the current shipper works (kept): the API process (`internal/logs`, not the agent) asks the
privileged agent for the journal (`/v1/logs`, units allow-listed, secrets masked) after a stored
journald cursor, and saves the cursor in the database only after a batch is delivered.

## Decision

1. **Where it runs: the API process, as now; no new agent code.** The agent already reads the
   journal safely and masks secrets; the API already stores a journald cursor per destination in the
   database (the persisted position survives restarts of both) and holds the secret store. A second
   reader in the agent would need its own cursor store, its own secret access and a second way to
   mask lines. The cursor is the delivery guarantee: nothing is lost or skipped across restarts.
2. **Delivery is at least once.** A batch (up to 2,000 lines or 2 MiB) is read, encoded and written;
   the cursor is saved only afterwards. A crash between the two repeats that one batch. UDP, and a TCP
   peer that dies with data in flight, can lose messages: that is the transports' nature and the page
   says so. Before reusing a stream connection the sender probes it, so a connection the peer closed
   is replaced instead of losing the next batch to it.
3. **Transports (`internal/logs/syslog_send.go`), standard library only:** UDP (one datagram per
   message, RFC 5426), TCP with octet-counting framing (RFC 6587 section 3.4.1) and TLS (RFC 5425,
   same framing; TLS 1.2 or newer). TLS verifies the certificate against an uploaded CA bundle or the
   system roots, and the name against a *server name* (default: the host); verification can be turned
   off, with a warning. An optional client certificate and key give mutual TLS. No syslog library: the
   formats and framing are short, and a dependency would add nothing the tests could not check
   directly.
4. **Message styles (`internal/logs/syslog.go`):** RFC 5424 (with `[easyims@32473 component=".." unit=".."]`
   structured data; 32473 is the documentation enterprise number of RFC 5612, since EasyIMS has no
   registered one), RFC 3164 (UTC, newlines escaped) and JSON (one object per message: `timestamp`,
   `host`, `app`, `component`, `unit`, `severity`, `severity_code`, `facility`, `message`, `fields`).
   Facility is configurable (or each entry's own), as are app name and host name. Message text is cut
   on a character boundary to 1,200 bytes over UDP and 8,192 over streams.
5. **Never block the system.** Each destination is polled every 3 seconds in its own goroutine with
   dial, write and read timeouts and a pause that doubles from 3 to 60 seconds after a failure. The
   journal is the buffer: while a destination is down its cursor stays put and nothing accumulates in
   memory. **Bounded backlog:** the destination has a limit (default 200,000 entries). After a failure
   and on the first run, the entries waiting are counted; when more wait than the limit, the cursor
   moves to the newest `limit` entries and the difference is added to a persisted *dropped* counter,
   which the page shows beside the backlog.
6. **Filters:** components (functions), individual units, minimum severity (the existing priority
   ceiling). Status: last success, last error, sent-through time, backlog, dropped, total sent.
   *Send test message* sends one message through the real path and shows it.
7. **Secrets:** CA bundle, client certificate and client key are secrets `logship.<id>.tls_ca`,
   `.tls_cert`, `.tls_key` in the existing store, write-only in the API (the destination only reports
   `has_ca` and `has_client_cert`), and are not part of the settings history. PEM is validated
   (parsed, certificate and key matched) before anything is stored.
8. **SSH shipping is removed** (code, API operations for key rotation, host-key fetch and accept and
   *ship now*, UI, docs). The SSH key and host-key helpers that the SFTP *backup* targets also used
   moved to `internal/sshkeys` unchanged apart from names (their schemas are now `Ssh*`).
9. **Migration (`00017_log_syslog.sql`):** existing destinations keep their name, host and component
   filters and priority; they become *disabled* and flagged `needs_reconfig` (port 514, TCP; JSON
   lines became JSON, syslog text became RFC 5424), their `logship.<id>.ssh_key` secrets are deleted,
   the SSH columns are dropped. The page shows *Needs reconfiguration* and a *Reconfigure* button;
   saving the destination clears the flag. Nothing is sent to a migrated destination until then.

## Consequences

- Receivers see lines within a few seconds, not in batch files; intervals and gzip are gone.
- Polling costs one small journal read per destination every 3 seconds when idle.
- Rolling back a settings version cannot restore TLS material (it is not versioned); the rollback
  note says to upload it again.
- A journal that rotates entries away before a long outage ends loses them regardless of the limit.

## Tests

`internal/logs` runs local UDP, TCP (octet-counted) and TLS listeners (certificates generated in the
test; mutual TLS; wrong name, unknown CA and missing client certificate are refused): the three message
styles, filters, batching, the cursor and a crash between send and save (only the interrupted batch
repeats), a receiver that disappears and returns, a connection closed by the peer, and the backlog
limit with counted drops. No external service is used. Not tested without a live appliance: the SQL
migration against MariaDB, and behavior against a real rsyslog or SIEM.
