# ADR-0033: Voicemail with message waiting: a third Asterisk instance running app_voicemail, mailboxes and PINs kept by easyims-mmtel, MWI by SIP NOTIFY and by SMS

- **Status:** Accepted (owner-selected phase 7 batch, 2026-12-14; owner additions the same day: per-subscriber conditions, both MWI methods on by default, a digits-only pilot). Built. Verified in the dev lab with simulated phones on 2026-12-14 (see Verification); not yet verified on real phones.
- **Date:** 2026-12-14
- **Deciders:** project owner, architect
- **Relates to:** [ADR-0029](0029-mmtel-tas-ut-own-xcap.md) (TAS, easyims-mmtel, the conference focus this copies), [ADR-0025](0025-pstn-asterisk-gateway.md) (Asterisk from the Ubuntu archive), [ADR-0027](0027-smsc-vectorcore.md) (the SMSC the SMS indication goes through), [ADR-0032](0032-backup-and-restore.md) (full backups)

## Context

ADR-0029 left voicemail and the message-waiting indication (MWI) out. The owner wants built-in
voicemail: calls a subscriber does not take are recorded, the phone shows that messages are waiting,
and the subscriber listens to them by calling a voicemail number. Operators manage mailboxes and
listen to messages in the GUI. Not this round: voicemail to e-mail, visual voicemail (OMTP/Apple
VVM, which is carrier-provisioned on the phone).

What phones do (TS 24.606, IR.92 §2.3.3, RFC 3842): an IMS phone that supports MWI subscribes to the
`message-summary` event package with the Request-URI set to its own public identity; the request
goes through the originating S-CSCF, whose iFC sends it to the MWI application server. Not every
phone subscribes (it is a carrier-config option on Android and iOS); the older mechanism, the
special SMS message indication of TS 23.040 §9.2.3.24.2 (and the message-waiting coding groups of
TS 23.038 §4), reaches every phone that receives SMS. Voicemail is reached by dialling the
voicemail number the phone has (Android dialer settings, the iPhone carrier bundle, or the SIM's
EF.MBDN/EF.MBI); star codes may be taken by the phone as MMI codes.

## Options considered

| Question | Options | Pick |
|---|---|---|
| Voicemail engine | **Asterisk app_voicemail** (in `asterisk-modules`, already installed; mature menus and stock prompts) · our own IVR over ARI in easyims-mmtel · FreeSWITCH (not packaged for 26.04) | app_voicemail in a third Asterisk instance |
| Mailbox configuration | static `voicemail.conf` rewritten and reloaded on every change · **realtime over HTTP (`res_config_curl`) served by easyims-mmtel** | realtime: the mmtel database is the only copy, nothing to reload |
| PINs | `voicemail.conf` passwords (plain text) · **argon2id hashes in the mmtel database, checked by easyims-mmtel; Asterisk never sees a PIN except while the caller types it** | hashes |
| MWI subscriptions | Kamailio `presence` + `presence_mwi` in the TAS (needs a database for the TAS and PUBLISH glue) · **easyims-mmtel holds the subscriptions and sends the NOTIFYs** (its conference events already do exactly this) | easyims-mmtel |
| MWI for phones that do not subscribe | none · unsolicited NOTIFY (not standard in IMS) · **SMS special message indication through the built-in SMSC over SMPP** | SMS, beside SIP; both on by default |
| Pilot number | `*86`-style star code · **digits (`1234` by default)**; star codes still allowed | digits; calling your own number also reaches voicemail (on by default) |

## Decision

1. **Where.** A third Asterisk 22 instance, `asterisk-voicemail.service`, configuration in
   `/etc/asterisk-voicemail/` rendered by Go (`internal/ims/voicemail.go`, config-engine component
   `voicemail`), state in `/var/lib/asterisk-voicemail/` (messages and greetings under
   `spool/voicemail/easyims/<mailbox>/`). Same layout and hardening as the conference focus:
   `autoload=no` with explicit `load` lines, its own SIP address on loopback (`127.0.1.9:5060`), one
   PJSIP endpoint (the TAS, identified by address), RTP on the media address (36000–36999 by
   default, checked against rtpengine's, the gateway's and the focus's ranges), `format=wav16`. It
   runs while MMTel and voicemail are on; nothing else changes on a site that leaves voicemail off.
2. **Mailboxes.** One per subscriber, keyed by IMSI in the `mmtel` database (table `voicemail_boxes`),
   numbered by the subscriber's MSISDN (what Asterisk reads out in its default greeting). Off until
   an operator turns it on (Subscribers → the subscriber → Voicemail). Each mailbox chooses which
   conditions go to voicemail: **busy, no answer, not reachable** (all three by default) with the
   preset "leave no-answer to the phone" (busy and not reachable only) for iPhones whose on-device
   Live Voicemail answers unanswered calls. Asterisk finds mailboxes through `res_config_curl`
   realtime (`extconfig.conf` → easyims-mmtel's control port on loopback; read-only and without PINs,
   so it needs no secret); `voicemail show users` and every call see the database's current state.
3. **Deposit.** easyims-mmtel's `/v1/decide` (terminating case) fills the CFB, CFNRy and CFNRc
   targets with the mailbox's voicemail URI `sip:<mailbox>@vm.<domain>` for each condition the
   mailbox has on, **unless the subscriber set an explicit forward for that condition** (an explicit
   CDIV rule always wins). An unregistered subscriber goes straight to voicemail (CFNL/CFNRc
   timing). kamailio-tas carries the call out as for any forward (History-Info, the no-reply timer,
   `failure_route`), but a target on `vm.<domain>` is sent **directly to the voicemail instance**
   (`route[VOICEMAIL]`), never back to the S-CSCF, with `X-EasyIMS-VM: deposit;box=<mailbox>;why=busy|unavail`.
   The mailbox therefore always comes from the TAS's decision for the served (called) user, from
   P-Served-User as the S-CSCF set it, never from anything the caller sends: the TAS removes any
   incoming `X-EasyIMS-VM` header, refuses requests to `vm.<domain>` that did not come from its own
   decision (the name is not in DNS), and Asterisk accepts SIP only from the TAS's address. A
   declined call (603) counts as busy when the busy target is voicemail (setting, on by default),
   because phones send 603 when the user rejects a call. A forward the subscriber sets to the
   voicemail number (or to a `vm.<domain>` URI) becomes their own mailbox, so a phone's "forward to
   voicemail" works; with no mailbox such a forward is dropped.
4. **Retrieval.** The pilot number (`1234` by default, digits only so no phone treats it as an MMI
   code; a star code is allowed) and, optionally, the subscriber's own number. The originating
   decision answers `action: voicemail`: from the subscriber's own phone (the S-CSCF's
   P-Served-User, i.e. the identity the P-CSCF asserted) with a mailbox, the call goes to
   `VoiceMailMain(<mailbox>,s)` without a PIN; from any other phone the caller enters a mailbox
   number and PIN, which the dialplan passes to easyims-mmtel (`easyims-mmtel -vm-hook … pin-check`,
   read with `SHELL()`: it prints `ok`, `wrong` or `locked`; no PIN in any file or log). Five wrong
   PINs lock the mailbox for 15 minutes. A mailbox without a PIN can be reached only from its own
   phone. PINs are stored as argon2id hashes; an operator sets or resets one (shown once); the
   subscriber changes it in the mailbox menu (app_voicemail's `externpasscheck`/`externpass` call the
   same hook, which validates the length and stores the hash: nothing is written to `voicemail.conf`).
5. **MWI.** app_voicemail's `externnotify` (after a deposit and after the subscriber's session)
   reports the counts to easyims-mmtel through the hook; the GUI's deletions and the retention sweep
   report theirs through easyims-api. easyims-mmtel keeps the counts in the mailbox row and:
   - **SIP** (TS 24.606, RFC 3842): a new iFC (priority 47, only while voicemail is on) sends
     originating `SUBSCRIBE` with `Event: message-summary` to the TAS, which record-routes it to
     easyims-mmtel's MWI listener (`127.0.1.9:5062`). easyims-mmtel accepts a subscription only to
     the served user's own identities (403 otherwise), answers 200 and NOTIFYs at once and on every
     change (`Messages-Waiting`, `Message-Account: sip:<pilot>@<domain>`, `Voice-Message: new/old
     (urgent/0)`). Subscriptions are kept in the database (`mwi_subscriptions`), so a restart of
     easyims-mmtel keeps them; NOTIFYs follow the dialog's route set back through the TAS.
   - **SMS** (TS 23.040 §9.2.3.24.2, TS 23.038 §4): when the number of new messages changes,
     easyims-mmtel submits a message over SMPP to the built-in SMSC (its own account `easyims-vm`,
     created through the SMSC's API like EasyIMS's test account) from the pilot number to the
     subscriber: TP-UDHI with IEI 0x01 (octet 1 `0x00`: voice, discard after updating the indication;
     octet 2: the count) and TP-DCS `0xC8` (set) or `0xC0` (clear) for phones that read only the
     coding group, no text. "Only to phones without a SIP subscription" is a setting (off). It
     takes effect only while the built-in SMSC runs; with an external SMSC it does nothing and the
     SIP method still works.
   Both methods are settings, both on by default.
6. **GUI and API.** MMTel services → Voicemail: on/off, pilot number, own-number access, decline
   as busy, MWI methods, message limits (length, count per mailbox), retention of heard messages
   (days; easyims-api asks the agent to sweep hourly), PIN length, the say-caller/envelope options,
   addresses and media ports; Advanced mode shows the rendered files. Subscriber →
   Voicemail: on/off, conditions with the preset, counts, MWI state (subscriptions, last SMS
   indication), set/reset PIN, resend MWI, messages (date, length, folder; caller and audio need the
   new `voicemail.content` permission; play, download and delete are audited). The Subscribers list
   shows the mailbox and waiting count. Message files are read and deleted by the agent (allow-listed
   to the voicemail spool), never by easyims-api directly.
7. **Backups.** The `mmtel` database (mailbox settings, PIN hashes, subscriptions) is already in full
   backups; `/var/lib/asterisk-voicemail` (messages and greetings) is added to them.

## Consequences

- One more Asterisk process (about 40 MB) while voicemail is on; one more UDP listener in
  easyims-mmtel; no new packages (`app_voicemail`, `res_config_curl`, `func_curl` are in
  `asterisk-modules`, the prompts in `asterisk-core-sounds-en-wav`).
- Turning voicemail on changes the default iFC, so the deployment restarts the S-CSCF and phones
  register again (the existing mechanism for iFC changes); the MWI subscription starts at that
  registration.
- Voicemail depends on easyims-mmtel (deposit decisions, mailbox lookups, PINs). If it is down,
  calls continue without services (ADR-0029's fail-open) and reach no voicemail.
- A PIN passes through `/bin/sh -c` as an argument of the hook for the moment of the check (that is
  how app_voicemail's hooks and `SHELL()` call programs); it is digits only and never written down.
- The stock prompts are Asterisk's: the login prompt says "Comedian Mail", and a mailbox without a
  recorded greeting reads out its number. Subscribers record their own greetings in the mailbox
  menu.
- Phones: the voicemail button needs the pilot number on the phone (Android: dialer settings →
  Voicemail → Advanced → Setup → Voicemail number; iPhone: the carrier bundle or the SIM's EF.MBDN
  with EF.MBI and UST service 47); otherwise subscribers dial the pilot or call their own number.
  Which phones honour which MWI method is recorded in the guide as it is tested.
- Revisit if: visual voicemail is wanted (an IMAP/OMTP server and carrier provisioning), voicemail to
  e-mail, or the TAS gets a database for presence.

## Verification

See [the test strategy](../implementation/test-strategy.md#voicemail-and-mwi-adr-0033).
