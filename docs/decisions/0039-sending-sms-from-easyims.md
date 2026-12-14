# ADR-0039: Sending SMS from EasyIMS: durable send jobs over SMPP, recipient lists, limits, and the same API for tokens

- **Status:** Accepted (owner-selected batch, phase 7, 2026-12-14). Built; tested on the dev host with simulated phones (see the live tests below).
- **Date:** 2026-12-14
- **Deciders:** project owner, architect
- **Relates to:** ADR-0027 (the built-in SMSC and its SMPP server), ADR-0026 (history of settings), and the permission-limited API tokens of the auth service (`internal/auth`)
- **Plan:** [phase-7-plan.md](../implementation/phase-7-plan.md) track T7

## Context

ADR-0027 gave EasyIMS an SMSC and one way to send: the **test SMS** (one recipient, 670 characters,
`sms.manage`). Operators now want to message subscribers from EasyIMS (a maintenance notice, a test
group, everyone) and let other systems do it through the API.

Constraints: the SMSC's own REST API is unauthenticated and loopback only, so EasyIMS stays its only
client; nothing may reach many phones by accident; message text is private (ADR-0027, decision 3);
everything is a setting in the GUI.

## Decision

1. **Path.** A send hands each message to the built-in SMSC over SMPP, binding as EasyIMS's own
   ESME (`easyims`, the password in the secret store, made on first use) exactly as the test SMS
   does, then follows delivery in the SMSC's message records. Nothing new runs on the host.
2. **A send is a durable job** (`sms.send`, with two steps: *hand the messages to the SMSC* and
   *follow delivery*). Its recipients live in `sms_send_recipients` with one state each:
   `pending`, `submitted` (accepted by the SMSC, not yet confirmed), `delivered`, `failed`,
   `cancelled`. The job's input never contains the text.
3. **Recipients.** One of:
   - *numbers*: typed or sent through the API;
   - *a saved list*: `sms_recipient_lists`, a name and numbers, created, edited and deleted in the
     GUI or through the API;
   - *all*: every enabled subscriber with a primary MSISDN, read from the HSS. This source needs
     `confirm_recipients` equal to the count the preview showed, so a changed subscriber list can
     never widen a send unseen.
   Numbers are cleaned and de-duplicated by their digits; `+digits` is international and plain
   digits go through the SMSC's numbering plan (ADR-0025), as a subscriber's dialling would.
4. **Segmentation.** GSM 7-bit when every character has a GSM form (160 septets; concatenated
   parts of 153, packed after the 6-octet UDH with its fill bit); otherwise UCS-2 (70 units;
   parts of 67). An escaped character (euro sign, brackets) takes two septets and is never split
   across parts; a surrogate pair is never split. Up to 10 parts (setting). The GUI counter and
   the server share the rules (`internal/sms/segment.go`, `web/src/lib/sms.ts`; both tested).
5. **Flash SMS.** The data coding scheme carries class 0 (`0x10` GSM 7-bit, `0x18` UCS-2). The
   SMSC copies the DCS to the air interface unchanged, so it is supported; the phone decides
   whether to honour it. Off by default (setting).
6. **Sender.** A number or short code. The service centre address is always allowed; others must be
   in the *allowed senders* setting, which is empty by default. A send naming another sender is
   refused.
7. **Limits (setting `sms.send`, in the GUI under *Send limits*):** allowed and default sender;
   rate limit (default 60 messages a minute, each part counts); most recipients (1000); most parts
   (10); flash allowed (off); how long the job follows delivery (10 minutes; the history keeps
   following later); how long a finished send keeps its text (30 days) and stays in the history (90).
8. **Cancel.** A running send stops handing over messages, its pending recipients become
   `cancelled`, and messages still waiting in the SMSC's queue are withdrawn through the SMSC's
   queue API. Delivered messages stay delivered. A finished send with waiting messages can be
   cancelled the same way.
9. **Permissions and audit.**
   - `sms.send` sends, cancels, manages lists and changes the limits. Only administrators have it
     by default; operators do not. It is a normal permission, so a role or an API token can hold it.
   - `sms.read` reads the history, lists and limits without text; `sms.content` reveals a send's
     text, audited as `sms.content.reveal`.
   - Audit entries: `sms.send.start` (recipient count, sender, source, list name, parts, flash,
     whether a session or a token started it), `sms.send.finish` (counts), `sms.send.cancel`,
     `sms.send.settings`, `sms.list.create|update|delete`. The audit log never holds the text or
     the recipients' numbers.
10. **Automation.** The same operations serve API tokens: a token limited to `sms.send` (and
    `sms.read` to follow progress) can send. EasyIMS already issues permission-limited tokens
    (`POST /tokens`, `eims_…`, created from a session), so no new authentication was built.
    Sends started with a token show as "API" in the history.
11. **GUI.** On the SMS page: *Send SMS* (recipient picker, counter, preview on a phone bubble,
    confirmation, live progress with per-recipient results and cancel), *Send history*, *Recipient
    lists* and *Send limits*.
12. **Restart.** A send interrupted by a restart of `easyims-api` is marked *interrupted*; its
    unsent recipients become `cancelled`. Messages already in the SMSC's queue keep being
    delivered by the SMSC, and the history keeps following them when it is opened.

## Consequences

- Delivery is the SMSC's: `delivered` means the phone acknowledged the message over IMS (RP-ACK),
  not that a person read it. A phone that is not registered keeps its message waiting in the SMSC's
  queue, shown as `submitted`, until it registers or the queue lifetime ends.
- A send runs inside `easyims-api`; there is no cluster-wide rate limit across several EasyIMS
  hosts (there is one).
- Delivery tracking reads the newest SMSC records (up to 20,000). For a very large, very old send
  the SMSC's retention (ADR-0027) may have dropped a record; the recipient then stays `submitted`.
- Off-net destinations are not routed (ADR-0027, decision 5); a number the SMSC cannot place waits
  and expires like any other.
- The text of a send is stored in EasyIMS's database until the retention clears it, in addition to
  the SMSC's own copy.

## Not decided here

Scheduled sends, per-recipient templating (`{name}`), opt-out lists, inbound replies to the API,
and delivery reports pushed to a callback URL. Each can be added on the same job and tables.
