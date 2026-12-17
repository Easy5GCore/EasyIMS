# Phase 7 plan: voicemail, scheduled backups, PSTN routing, call records, test phone, video, operator SMS, MMS

Status: built and verified in the dev lab with simulated phones (2026-12-14); real-phone tests by the owner follow. Owner-selected batch; each feature gets its own ADR.

## Goals and order of delivery

| Track | Feature | ADR | Depends on |
|---|---|---|---|
| T1 | Built-in voicemail with message waiting (MWI) | 0033 | MMTel (ADR-0029) |
| T2 | Scheduled, off-host backups | 0034 | Backup and restore (ADR-0032) |
| T3 | PSTN routing rules, least-cost routing, PBX links | 0035 | PSTN gateway (ADR-0025) |
| T4 | Call records and usage reports | 0036 | S-CSCF accounting, SIP trace |
| T5 | Built-in test phone (synthetic subscriber probe) | 0037 | HSS, P-CSCF |
| T6 | Video calls (ViLTE/ViNR) verified end to end | 0038 | P-CSCF, Rx/N5, rtpengine |
| T7 | Sending SMS from EasyIMS (GUI and API) | 0039 | VectorCore SMSC (ADR-0027) |
| T8 | MMS with the VectorCore MMSC | 0030 (now Accepted) | SMSC, UE-pool routing |

The tracks are independent enough to build in parallel. Each lands on the integration branch after rebasing; whichever lands later integrates with what landed before (for example, call records learn the test phone's synthetic flag and the voicemail flag once those exist).

Everything is tested on the dev host with simulated phones first, then pushed for CI; real-phone tests by the owner follow, and their fixes land as normal changes.

## Rules every track follows

- Every setting is in the GUI, with an Advanced (Monaco) view for any new rendered file, version history, validation before apply and confirm-or-rollback where the service is reachable from outside (ADR-0014, ADR-0026).
- New behaviour is off by default unless its ADR argues otherwise, and an upgrade never changes what an existing site does.
- Components are built or installed by the EasyIMS installer and owned by the appliance; nothing is installed by hand.
- No subscriber key, digest, xfrm key, passphrase or token is ever shown, logged or put in docs. Secrets go to the secret store.
- Every explanation covers every token (explain-KB coverage tests).
- Each track ships: ADR, a guide in `docs/guides/`, a built-in docs page, permissions in the RBAC catalogue, OpenAPI regenerated, unit tests, and a live test on the dev host.
- Migration and Kamailio patch numbers are taken at landing time (the next free number on the integration branch), so goose never sees an out-of-order migration.

## T1. Voicemail with MWI (ADR-0033)

- **Where:** a third Asterisk instance, `asterisk-voicemail.service` with `/etc/asterisk-voicemail`, rendered by Go like the conference focus. It is an IMS media/application server, separate from the trunk gateway. Config-engine component `voicemail`.
- **Deposit:** per-subscriber "voicemail on". When on, easyims-mmtel uses voicemail as the default busy, no-answer and unreachable target unless the subscriber set an explicit forward. kamailio-tas sends the call to `vm.<domain>`; the mailbox is taken from the original called party (History-Info or Diversion), never from anything the caller can set.
- **Retrieval:** a voicemail pilot number (setting, default a short code). Callers from their own phone are trusted by P-Asserted-Identity from the S-CSCF; from anywhere else a PIN is needed. PINs are stored hashed or in the secret store.
- **MWI:** phones SUBSCRIBE to `message-summary` on their own IMPU. A new iFC trigger sends that SUBSCRIBE to the TAS. The TAS answers with Kamailio's presence and presence_mwi modules. Mailbox state is published from Asterisk (externnotify into easyims-mmtel, which PUBLISHes to the TAS). If presence proves unsuitable, easyims-mmtel holds the subscriptions and sends the NOTIFYs; the ADR records which.
- **GUI:** Voicemail settings (greeting defaults, limits, pilot number, retention); a per-subscriber mailbox panel (counts, enable, reset PIN, play or download messages with a `voicemail.content` permission, audited, and delete); and the Subscribers list shows the MWI state.
- **Not this round:** voicemail to email.

## T2. Scheduled, off-host backups (ADR-0034)

- **Schedules:** full and subscriber backups, each daily or weekly at a set local time, with "Run now". A ticker in easyims-api starts a `backup.full` or `backup.subscribers` job with trigger `schedule`.
- **Encryption without a person present:** either a stored passphrase (secret store, write-only, the GUI reminds the user to keep a copy), or an age X25519 public key, so the host can encrypt but never decrypt. Restore then accepts a passphrase or an age identity file.
- **Targets:** SFTP (key or password auth, pinned host key), S3-compatible (endpoint, bucket, prefix, region, path style, access key) and a local or mounted path. Each has its own retention and a "Test connection" button. Every upload is verified by size and SHA-256.
- **Status:** the last run, last good backup and next run per schedule; an Overview card "Last good backup"; and a Health warning when the last good backup is older than twice the interval or the last upload failed.

## T3. PSTN routing rules, least-cost routing and PBX links (ADR-0035)

Today's carriers and prefix routes with failover stay as they are. Added:
- **Rules** (ordered) that match on dialled prefix or pattern, length, calling subscriber or group, and an optional time window. Their actions are strip and prepend digits, set the caller ID, block, or route to a carrier list.
- **Least-cost routing:** per-carrier rate tables by prefix; a route can order its carriers by cost. Failover happens on chosen SIP codes, on the channel limit and on qualify failure.
- **PBX links:** a trunk role "PBX" with an extension range, for example 2xxx. Phones dial extensions to the PBX; the PBX reaches phones by MSISDN or by a per-subscriber short extension, and the caller ID is shown as the extension when it has one.
- **Route test:** extended to show the matched rule, the carrier order with the estimated cost, and the final number sent.

## T4. Call records and usage reports (ADR-0036)

- **Source:** the S-CSCF's accounting (acc and missed_calls, already written but unread) correlated with the SIP trace (start time, access network, final reason) and the gateway's Asterisk CDR (carrier). Records land in a durable `call_records` table with its own retention (default 365 days).
- **Fields:** start, answer and end times, setup time, duration, from, to, direction (on-net, PSTN out, PSTN in, PBX), access network at both ends, result (answered, busy, no answer, cancelled, failed), SIP code and reason, forwarded-to, voicemail, video, carrier, and links to the trace and charging record.
- **GUI:** a "Call records" page with filters and CSV export; a record links to its SIP trace while that is retained. Usage reports give totals per subscriber and per day, the top callers, and PSTN minutes per carrier. Permissions are `cdr.read` and `cdr.export`.

## T5. Built-in test phone (ADR-0037)

- **Subscribers:** two synthetic IMS-only subscribers (test lines A and B) created by EasyIMS in the HSS with generated keys that are never shown. They are flagged synthetic, so they are excluded from subscriber counts, charging and usage reports. They are never created in the packet core.
- **Probe:** `easyims-probe` (Go) registers both lines through the P-CSCF with AKA (Milenage) from a dedicated host address, calls A to B, exchanges RTP both ways through rtpengine, and hangs up. It can also send an SMS from A to B over IMS. It runs every N minutes (default 5) and on "Run now".
- **Results:** stored with each step's timing. Health and Overview show "Test call OK 2 min ago", Prometheus metrics feed a dashboard panel, and a failure names the step that failed with a link to its SIP trace.
- **IPsec:** if the P-CSCF requires sec-agree, the probe either negotiates IPsec itself or uses a carve-out limited to the probe's address. The ADR records which one was used and why.

## T6. Video calls (ADR-0038)

- **Verify** in the dev lab with simulated phones sending audio and video SDP: SDP through the P-CSCF and rtpengine, Rx media components for video (QCI 2 bearer from the PCRF) and N5 `qos_reference_video`, forwarding (CDIV), and charging service IDs.
- **Graceful audio-only fallback** where video can't go: the PSTN gateway, the conference focus and voicemail decline the video stream while audio continues.
- **Fix** whatever fails. The GUI gets a site "Video calls" setting (allow, bandwidth cap), the requirements sheet gains the QCI 2 / 5QI 2 PCC rule, and call records and the trace show a video flag.

## T7. Sending SMS from EasyIMS (ADR-0039)

- **Send:** to one or more MSISDNs, all subscribers, or a saved recipient list. The sender is a number or short code (setting); the text may be up to 10 concatenated parts. It goes over SMPP through the SMSC as a job with progress and a rate limit, with each recipient's delivery report tracked.
- **Access:** a GUI "Send SMS" tab on the SMS page and a token-authenticated API for automation. Permission `sms.send`; every send is audited.

## T8. MMS (ADR-0030, Accepted 2026-12-14)

As ADR-0030's decision:
- VectorCore MMSC is vendored, pinned and patched (PNG token, group recipients, Content-Type parsing, metrics, logging, pure-Go SQLite, `-check`, SMPP alert_notification), and built static.
- `easyims-mm1` is the MMS phone gateway (MM1). It handles sender identity in token (default), static-IP or trusted-header mode, and applies rate and size limits.
- WAP Push notifications travel over SMPP through our SMSC.
- The rest of the decision: the MMS page, per-subscriber phone settings (MMSC URL, iPhone profile, Android APN values, QR), firewall and DNS, the requirements-sheet section, and the expiry and privacy rules.

## Test plan

1. **Per track, in the dev lab with simulated phones (SIPp with IPsec, UERANSIM):**
   - **T1:** deposit on busy, no answer and unreachable; retrieval with and without a PIN; an MWI NOTIFY after a deposit and after listening.
   - **T2:** SFTP, S3 and path targets, retention, a failed upload, restore from an age identity.
   - **T3:** rule matching, LCR order, failover on 503 and on an unreachable carrier, and a simulated PBX both ways.
   - **T4:** a record for each result type; CSV export; retention.
   - **T5:** probe green; failure injection (P-CSCF stopped) names the step.
   - **T6:** an audio-and-video call with a QCI 2 AAR; the PSTN leg falls back to audio only.
   - **T7:** single, list and all-subscribers sends; delivery reports.
   - **T8:** MM1 send from a UE's data session; WAP Push delivered over IMS; retrieval; group MMS.
2. **Real phones (owner):**
   - voicemail deposit, retrieval and the MWI icon;
   - a video call between two phones;
   - a picture message and a group message;
   - a scheduled backup arriving off-host.
3. **Full checks before pushing:** go build, vet and tests, gofmt, staticcheck and govulncheck; web lint, type check, tests and build; the docs link check; and a scan of the staged files for private details.
