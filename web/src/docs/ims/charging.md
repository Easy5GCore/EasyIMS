---
title: Charging (Ro)
summary: Online charging of calls and SMS by the operator's OCS over Diameter Ro, or by a 5G CHF through EasyIMS's gateway; what is charged, what happens when credit runs out or the charging system is down, and how to troubleshoot it.
order: 11
routes: [/charging]
settings: ["define:WITH_RO", "define:WITH_RO_TERM", "define:RO_*", "modparam:ims_charging"]
tags: [charging, online charging, prepaid, ocs, chf, ro, gy, nchf, nchf_convergedcharging, easyims-chfgw, free5gc, dialect, ccr, cca, credit-control, iec, sigscale, cgrates, cdr, charging records, charged calls, csv, retention, "4010", "4011", "4012", "5030", "5031", "402", outofcredit, rating group, service-context-id, msisdn, out of credit, announcement, warning tone]
---

Online charging asks the operator's charging system for permission before a call or an SMS goes
through, and keeps asking while a call lasts. A prepaid subscriber with no credit left can't call;
one whose credit runs out during a call is cut off when it ends. EasyIMS builds the IMS half of this
(ADR-0031): the S-CSCF charges calls and the built-in SMSC charges SMS. The charging system itself
is yours.

## Concepts

### The OCS is the operator's

The **online charging system** (OCS, or in 5G the **CHF**, charging function) holds the subscribers'
accounts, balances and tariffs. The packet core charges data to it over **Gy**; the IMS charges
voice, video and SMS to it over **Ro**. Both are the same Diameter credit-control application
(RFC 4006, application 4), so one account can serve data, voice and SMS.

EasyIMS never installs, configures or provisions a charging system. You run one (SigScale OCS is
the reference; CGRateS and commercial OCSs speak the same Ro) and EasyIMS connects to it. EasyIMS
only reads from it, and only if you give it SigScale's API for the requirements checklist.

### Diameter Ro: CCR and CCA

The S-CSCF and the SMSC are the OCS's Diameter clients. Each request is a **Credit-Control-Request**
(CCR, command 272) and the answer a **Credit-Control-Answer** (CCA):

| Request | When | What it asks |
|---|---|---|
| CCR-Initial (`CC-Request-Type` 1) | A call is set up | Reserve some seconds (`Requested-Service-Unit`) for this caller and this destination. |
| CCR-Update (2) | Shortly before the granted time ends | Report the seconds used (`Used-Service-Unit`) and reserve more. |
| CCR-Termination (3) | The call ends | Report the last seconds used; the OCS debits and releases the reservation. |
| CCR-Event (4) | An SMS is accepted | Debit one message straight away (immediate event charging, IEC). |

The CCA carries a `Result-Code` (2001 is success) and the `Granted-Service-Unit`. When the
grant is the last one, it carries a `Final-Unit-Indication`: the call must end when that time is
used up. Each CCR also says what is being charged: the `Subscription-Id` (who pays), the
`Service-Context-Id` (`…32260@3gpp.org` for IMS voice, `32274@3gpp.org` for SMS), the
`Service-Identifier` and `Rating-Group` (voice or video), and in `IMS-Information` the role of the
node (originating, terminating or forwarding) and the called number the OCS rates on. The call
trace explains every one of these fields.

### OCS or CHF

- **OCS (Diameter Ro).** The S-CSCF and the SMSC send Ro straight to the OCS.
- **CHF (5G, Nchf).** A 5G CHF speaks only HTTP (`Nchf_ConvergedCharging`, TS 32.291), not
  Diameter. EasyIMS then runs its own gateway, **easyims-chfgw**, on a loopback address. The
  S-CSCF and the SMSC send Ro to it, and the gateway turns each CCR into an Nchf request to the CHF
  (create, update, release a charging session) and the CHF's answer back into a CCA. It can find
  the CHF through an NRF and get OAuth2 tokens. Nothing changes for the S-CSCF and the SMSC.

## How EasyIMS does it

### What is charged

| Traffic | Charged to | Default |
|---|---|---|
| Calls subscribers make | The caller | On |
| Calls subscribers receive | The called subscriber | Off |
| A forwarded call's onward leg (B forwards A's call to C) | B, the subscriber who forwarded (Role-Of-Node forwarding) | On, when MMTel services are on |
| A conference's dial-outs | The conference's creator | On, when MMTel conferences are on |
| SMS subscribers send | The sender, once the SMSC accepts the message | On, when the built-in SMSC is on |

Never charged, whatever the settings say: emergency calls (`urn:service:sos` and the emergency
numbers, which are refused before charging, see [Emergency](/docs/pstn/emergency)), the emergency
routing test number (999), and with **Never charge short codes** on, `*` and `#` codes and the PSTN
gateway's short codes. You can add more numbers (voicemail, service numbers). Calls to the PSTN are
charged like any other call: the OCS rates them on the dialled number.

A forwarded leg or a conference dial-out with nobody to charge it to (a call that didn't pass the
TAS) follows the failure policy and is counted under *Forwarded/conference legs with nobody to
charge*.

### Who is charged: the identity

With **MSISDN** (the default), the S-CSCF sends the subscriber's number as E.164 digits without
`+` (`Subscription-Id-Type` END_USER_E164), the same identity the packet core's Gy sends, so one
OCS account serves data, voice and SMS. A subscriber known only by an IMSI-based identity is sent as
END_USER_IMSI. With **SIP URI**, the S-CSCF sends the SIP URI the call carries (END_USER_SIP_URI).
The OCS must know each subscriber by that identity.

### When the charging system can't be reached

No answer within Tx, no connected peer, or a Diameter protocol error (3xxx) means the charging
system can't be reached. Refusals (out of credit, unknown subscriber) are not failures: they always
stop the call.

- **At call setup, continue** (default): the call goes through uncharged, is counted (*Calls let
  through uncharged*, a warning on Health) and is ended after the cap (60 minutes by default).
- **At call setup, reject**: the call is refused with the rejection code (500 by default). 503 is not offered:
  every proxy on the way to the phone turns a 503 into a 500 (RFC 3261 §16.7).
- **During a call, continue** (default): a CCR-Update that gets no answer lets the call go on
  uncharged up to the cap. **Terminate** ends it when its reservation runs out.

The setup policy decides a call once. When the first CCR gets an error (3xxx; in CHF mode the gateway
answers 3002 when no CHF answers), a refusal or no answer, the call's charging session ends there
(EasyIMS's ims_charging patch 0032): no CCR-Update or CCR-Termination follows, and the mid-call policy
never applies to a call that was not charged from the start. The S-CSCF logs it once: `Ro session [...]
for Call-ID [...] ended: its CCR-Initial got Result-Code 3002; no further CCRs`.
- **SMS**: the setup policy applies. Continue accepts the message uncharged; reject refuses it.

An INVITE without an SDP offer can't be charged (nothing tells voice from video) and also follows
the failure policy. A charging system that answers **4011** (credit control not applicable) has
decided not to charge this call: it goes on uncharged, without the cap, and is counted separately.

### Out of credit

- **At call setup**: the OCS answers 4012 (credit limit reached), or 2001 without granting any
  time. If the PSTN gateway is on and the announcement is enabled, the S-CSCF sends the call to the
  gateway, which plays the announcement as early media (the call is never answered, so it costs the
  caller nothing); then the S-CSCF refuses the call with the out-of-credit response, **402 Payment
  Required** by default. Without the gateway the call is refused straight away.
- **During a call**: the OCS sends a `Final-Unit-Indication` with the last grant. With the warning
  tone on, rtpengine plays a tone to the subscriber who pays, 15 seconds (by default) before the
  end; when the time is used up the S-CSCF ends the call with a BYE to both sides carrying
  `Reason: outofcredit`.
- **A called subscriber out of credit** (terminating charging): the caller gets 480 Temporarily
  Unavailable, and no announcement.
- **SMS**: a refused message gets an RP-ERROR; the phone shows it as not sent.

### Replacing the audio

The stock announcement is Asterisk's "I'm sorry. Your call cannot be completed as dialed."
(`im-sorry&cannot-complete-as-dialed`): Asterisk has no stock prompt about credit. The stock
warning tone is Asterisk's beep (`/usr/share/asterisk/sounds/en/beep.wav`). To use your own:

1. Record the files. For the announcement, WAV at 8 kHz, 16-bit, mono is safe; for the tone, any
   short WAV file.
2. Put them on the host under your own names, never over the stock files. For example:
   - `/usr/share/asterisk/sounds/en/easyims/no-credit.wav` for the announcement;
   - `/usr/share/asterisk/sounds/en/easyims/credit-ending.wav` for the tone.

   Both must be readable by the services that play them (Asterisk for the announcement, the media
   relay for the tone): `chmod 644`.
3. On the Charging page, under **Out of credit**, name them:
   - **Announcement**: the Asterisk sound name, without the extension, relative to the sounds
     directory: `easyims/no-credit`. Several files play in order when joined with `&`
     (`easyims/no-credit&easyims/top-up-at`).
   - **Tone file**: the absolute path, `/usr/share/asterisk/sounds/en/easyims/credit-ending.wav`.
4. Save and deploy. Later, a new recording under the same name needs no deploy: it plays from the
   next call.

### SMS

The built-in SMSC sends one CCR-Event for each message a subscriber sends, when it accepts the
message (debit on accept, one unit per message part, `Service-Context-Id` `32274@3gpp.org`). The
S-CSCF does not charge SIP MESSAGE requests. Delivered and received messages are not charged.
The SMSC always connects to the charging system over TCP.

## The Charging page

`/charging` has four sections, **Settings**, **Status**, **Charged calls** and **Requirements**, then
the **Review** and **Deploy** steps. Settings are saved to the IMS site draft and deployed with
**Review & deploy**, like the PSTN and MMTel settings.

### Settings

**Online charging** turns charging on (off by default). **Charging server type** chooses OCS or
CHF; only that type's settings are shown, the other's are kept.

**OCS** (OCS mode):

- **OCS peers**: up to two, the first preferred. Each has its **Diameter identity** (the OCS's
  Origin-Host; the S-CSCF refuses a peer that calls itself something else), **address**, **port**
  (3868), **transport** (TCP, or SCTP for the S-CSCF only) and **metric** (the connected peer with
  the lowest metric gets new calls; a call stays on the OCS that holds its reservation).
- **OCS realm**: the Destination-Realm of every CCR. Default: the EPC realm. It can't be the IMS
  domain, which is the HSS's realm.
- **Source address**: the address the S-CSCF and the SMSC connect from. OCSs such as SigScale admit
  a client by its address, so pick one of the host's addresses; *Automatic* lets the host's routing
  choose.
- **Test connection** saves, then connects to each OCS from the source address and exchanges
  capabilities (CER/CEA). It changes nothing, and works while charging is still off, so you can
  check the OCS accepts this host before turning charging on. It shows the answer and the source
  address the OCS must list. A refusal with 3010 (unknown peer) means that address isn't in the OCS's client table
  yet.

**CHF** (CHF mode):

- **CHF apiRoot**: up to two (`https://chf.5gc.mnc001.mcc001.3gppnetwork.org`), the first
  preferred, and/or **NRF discovery** with the NRF's apiRoot (the list is then the fallback).
- **HTTP version**: auto (HTTP/2; over TLS for `https`, without TLS for `http`), h2, h2c or http1.
- **Request timeout**: how long one Nchf request may take before the backup is tried (1500 ms).
  Two attempts must fit in Tx.
- **CHF dialect**: standard (TS 32.291), sigscale or free5gc.
  - **sigscale** (SigScale CHF 1.0) uses the singular unit names, wants SMS units as requested, not
    used, and must get used units without a serviceId (with one, it charged a call that ran out of
    credit its last grant twice).
  - **free5gc** (free5GC's CHF 1.2, free5GC v4.3) differs from TS 32.291 in several ways, and the
    gateway adapts to each: it knows subscribers only by IMSI, so the gateway looks the IMSI up in
    EasyIMS's HSS from the MSISDN the S-CSCF and the SMSC send (a number the HSS doesn't know is
    5030); it rates volume only, so seconds and messages are sent as volume units, one each, and the
    grant is read back as seconds; its Create never grants, so the gateway follows it at once with
    an Update asking for the same units (and reporting none used: free5GC rates only requests that
    report usage); it refuses usage without a `requestedUnit`, so an empty one
    is added; it sends an empty Final-Unit-Indication with every grant, which is ignored; it never
    refuses for credit (the balance goes negative, then every grant is empty), so an empty grant is
    taken as out of credit (4012); it rates no one-time events, so an SMS is charged as a short
    session (Create, Update, Release reporting one unit used); and it stops granting to a subscriber
    after a session that used everything it reserved, until the quota is recharged, so that short
    session reserves one spare unit, which free5GC refunds; and its NRF answers discovery only
    for requester types it knows, so the gateway asks as an AF. Rate voice and SMS in free5GC as
    volume on the rating groups set under *Identity and service identifiers*, and give every
    subscriber a quota there: one with none makes the CHF hang for 5 s (the gateway then answers
    3002). With OAuth2 on, free5GC's NRF grants tokens only to a registered NF instance of type AF:
    register the gateway's NF instance id there first.
- **TLS server name** and **CA certificate**: when the CHF's certificate names another host, and
  to trust only your own CA.
- **OAuth2**: the token endpoint, client id, client secret and scope
  (`nchf-convergedcharging`). The secret is write-only: the page shows *stored* and a **Rotate**
  button to replace it.
- **Gateway**: the NF instance id (generated once from the IMS domain when left blank), the
  loopback Diameter address and port the S-CSCF and the SMSC connect to (`127.0.1.8:3868`), the
  status port (`9167` on 127.0.0.1) and the log level. The defaults are fine. Where the gateway
  saves its open sessions and writes its charging records (`state.dir`, `state.records` in
  `chfgw.yaml`) is fixed: `/var/lib/easyims-chfgw`, shown in Advanced.

**What is charged**: see [What is charged](#what-is-charged). A switch whose feature is off
(forwarding without MMTel, conferences, SMS without the built-in SMSC) is greyed out and says what
to turn on. The always-exempt numbers and the exempt short codes are shown as they are.

**Failure policy**: what happens when the charging system can't be reached; the setup and mid-call policies, the longest
uncharged call (60 minutes) and the rejection code (500, 480 or 403).

**Out of credit**: the announcement (on; needs the PSTN gateway), its sound names, the response
code (402, 403, 480 or 486), the warning tone (on), how long before the end it plays
(15 seconds) and the tone file.

**Timers** (folded):

| Setting | Default | Meaning |
|---|---|---|
| Initial reservation | 30 s | Seconds asked for at setup. The OCS may grant more (SigScale grants at least 60). |
| Update reservation | 30 s | Seconds asked for in each CCR-Update. |
| Update early by | 5 s | How long before the grant ends the CCR-Update goes. |
| Ro session lifetime | 7200 s | Lifetime of the Ro session in the S-CSCF's Diameter stack; longer calls are still charged. |
| Wait for an answer (Tx) | 5 s | How long the S-CSCF waits for a CCA. |

> [!WARNING]
> Tx is one setting for every Diameter request of the S-CSCF: its Cx requests to the HSS wait this
> long too. Raising it slows registrations and calls when the HSS doesn't answer.

**Identity and service identifiers** (folded): MSISDN or SIP URI; the voice Service-Context-Id
parts (`ext.<MNC>.<MCC>.8.32260@3gpp.org`), the voice and video Service-Identifier (1000, 1001) and
Rating-Group (100, 200), and the SMS Service-Context-Id (`32274@3gpp.org`). Match them to the
OCS's offers.

**SigScale OCS API** (optional): the address, user name and password of a SigScale OCS's REST
API. EasyIMS only reads it, to tick off the requirements checklist. The password is write-only.

### Status

The S-CSCF's (and in CHF mode the gateway's, with SMS the SMSC's) connections to the charging
peers, with their state and the Diameter applications agreed, and their counters since they
started. Counters in amber mean calls or messages went uncharged or were refused for a reason worth
a look. Links go to Health and, with monitoring on, to the *IMS: Charging* Grafana dashboard.

| Counter | What it counts |
|---|---|
| Charged calls now | Calls with an Ro session open. Also the Overview's Media card, which shows it while online charging is on. |
| CCR-Initial sent / granted / failed | Call setups asked, granted, and failed (no answer or an error). |
| CCR-Update sent / failed, CCR-Termination sent | The rest of each call's charging. |
| CCR timeouts, Average CCA time | Answers that never came, and how long answers take. |
| Seconds charged, Calls ended for lack of credit | What was billed, and calls cut off at their final grant. |
| Calls continued uncharged mid-call | CCR-Updates that got no answer while the mid-call policy is continue. |
| Exempt calls | Emergency calls, the test number, short codes and your exempt numbers. |
| Calls let through uncharged | The setup policy continued a call (charging system unreachable, late offer, nobody to charge). |
| Charging system unreachable at setup | No peer connected, no answer, or a 3xxx answer. |
| Calls without an SDP offer | Late-offer INVITEs, handled by the failure policy. |
| Forwarded/conference legs with nobody to charge | Legs that didn't come through the TAS. |
| Not credit-controlled (4011): uncharged | Calls the charging system chose not to charge. |
| Calls refused by the failure policy | Setup policy reject. |
| Refused: out of credit (4012), service denied (4010), user unknown (5030), rating failed (5031), other | Refusals by the charging system, by result code. |
| Out-of-credit announcements, warning tones | Announcements played at setup, tones played before a cut-off. |
| SMS charged / refused / refused: unreachable / accepted uncharged | The SMSC's CCR-Events. |
| Gateway: CCR-Initial … CCR-Event, granted, refused, CHF unreachable | What easyims-chfgw passed to the CHF and what came back. |

In CHF mode the gateway's card also shows **Sessions across restarts**: the gateway saves each open
charging session to disk (`/var/lib/easyims-chfgw/sessions`) before it answers, so a restart (an
upgrade, a settings change, a crash) doesn't cut charging off for calls in progress. *Restored*
counts the sessions it carried on after its last start; *released* those it found idle too long
(their call had ended while it was down) or that went idle while it ran, which it closed on the CHF
with their last known usage. A failure to save is shown here and, for 15 minutes, as a problem.

### Charged calls

Every call leg the S-CSCF charged or tried to charge, and every SMS the built-in SMSC charged, in
both modes, newest first. The S-CSCF, the SMSC and (in CHF mode) the gateway each write a record
when the charging of a call or SMS ends; EasyIMS collects them every 15 seconds (**Collect now** to
not wait) and merges the parts of one call by its Ro Session-Id. Nothing is shown that a component
didn't report: there are no estimates. These records are for operating and troubleshooting; the
charging system's own records remain the bill.

- **Filters**: part of the subscriber's or the other party's number, IMSI or URI; from and to
  (whole days, in your browser's time zone); calls or SMS; OCS or CHF; the result. **Apply filter**
  runs it.
- **The list** shows the start, the subscriber, the other party, what was used (m:ss, or SMS), the
  result and the mode, 50 at a time. Click a row for every field. **What the fields and results
  mean** below the list explains each one.
- **Export CSV** downloads the records matching the filter (up to 100,000, newest first), one
  column per field, times in UTC (RFC 3339). A text value a spreadsheet would run as a formula
  (starting with `=` or `@`, or `+` or `-` not followed by only digits) gets a leading `'`.
- **Retention**: records older than *Keep records for* (90 days) or beyond the newest *Keep at
  most* (1,000,000) are removed, every hour and when you save. **Retention history** rolls the
  setting back. Changing it needs `system.write`; reading and exporting records needs `logs.read`
  (they name subscribers and whom they called), and each export is in the audit log.

| Result | Meaning |
|---|---|
| charged | Credit granted, charged to the end. |
| unanswered | Credit reserved, the call never answered; nothing used. |
| out_of_credit | The credit ran out during the call; it was ended (or the caller warned). |
| refused | Refused at setup (4xxx, 5xxx or a grant of nothing); the call or SMS didn't go through. |
| uncharged | The charging system couldn't be reached at setup; the setup policy *continue* let it through. |
| rejected | As uncharged, but the setup policy *reject* refused it. |
| not_applicable | The charging system answered 4011; it went through uncharged. |
| lost_midcall | A CCR-Update got no usable answer; the mid-call policy decided the rest. |
| unreachable | CHF mode, the gateway's part: no CHF answered the setup. |
| expired | CHF mode: the gateway heard nothing for too long and released the session on the CHF. |
| released | CHF mode: found past its idle limit when the gateway started again, and released. |

The Result-Code columns are the CCR-Initial's (or the SMS's), the last CCR-Update's and the
CCR-Termination's: empty when none was sent, *no answer* (`-1` in the CSV) when one got none.

### Requirements

What the charging system and the packet core need for the saved settings, item by item, with the
steps to take. EasyIMS can't see inside most charging systems, so most items say *check by hand*.
With SigScale's API set, the client entry, the subscribers and their credit are checked
automatically (read-only).

- **The OCS lists EasyIMS as a Diameter client**: the S-CSCF (`scscf.<IMS domain>`) and the SMSC
  (`smsc.<IMS domain>`) connect from the source address. In SigScale: Clients → Add, the source
  address, protocol DIAMETER.
- **The charging system knows each subscriber**: a service per subscriber whose id is the MSISDN
  in digits (in SigScale, `sub_id_type` set to `[msisdn, imsi]`), linked to a product.
- **Subscribers have a product with credit**: a voice offer in seconds (and a message offer for
  SMS) and a balance. A subscriber with none hears the out-of-credit announcement.
- **The charging system rates the numbers subscribers dial**: the CCR carries the dialled number
  normalised to E.164 as Called-Party-Address and Application-Provided-Called-Party-Address.
- **Data charging in Open5GS (Gy) leaves the IMS APN alone**: see the warning below.

> [!CAUTION]
> If Open5GS's SMF charges data over Gy, it charges the IMS APN too, and a subscriber out of data
> credit loses IMS: registration, calls and even emergency calls. Leave Gy off when only voice and
> SMS are charged, or run a second SMF with Gy off for the `ims` APN, or use an OCS that rates by
> APN and never refuses the `ims` APN. EasyIMS doesn't read or change Open5GS.

### Review and deploy

A charging change restarts the S-CSCF (and the SMSC when SMS is charged); calls in progress through
the S-CSCF are dropped. The CHF gateway starts, restarts or stops with CHF mode. The review shows the
files and the restart plan before anything changes.

## Troubleshooting by result code

The call trace shows each CCR and CCA with its result code; the S-CSCF logs a `Charging:` line for
every decision.

| Result | What the caller gets | What to check |
|---|---|---|
| 2001 success | The call goes through. | 2001 with no time granted is treated as out of credit. |
| 4010 END_USER_SERVICE_DENIED | 403 Forbidden | The subscriber's service or product is disabled, or doesn't allow this service. |
| 4011 CREDIT_CONTROL_NOT_APPLICABLE | The call goes through, uncharged. | The OCS doesn't charge this service: check the Service-Context-Id and Rating-Group against its offers. |
| 4012 CREDIT_LIMIT_REACHED | Announcement, then 402 | The subscriber's balance. Top it up. |
| 5030 USER_UNKNOWN | 403 Forbidden | The OCS has no service for this identity: check it is keyed by the MSISDN in digits (or the SIP URI with that identity setting). |
| 5031 RATING_FAILED | 403 Forbidden | No offer or price for this destination or service. |
| 5012 UNABLE_TO_COMPLY | 403 Forbidden | The OCS's log; in CHF mode the gateway answers this when the CHF refuses a request. |
| 3002 UNABLE_TO_DELIVER, 3004 TOO_BUSY | The failure policy | The OCS realm (a wrong realm can't be routed); in CHF mode, no CHF answered: see the gateway on the Status section. |
| No answer (timeout) | The failure policy | The peer's state on the Status section, CCR timeouts, Tx. |
| 3010 UNKNOWN_PEER (Test connection) | — | Add the source address to the OCS's client table. |

For a called subscriber (terminating charging), every refusal gives the caller 480 Temporarily
Unavailable.

## Best practices

- **Set the source address** in OCS mode, so the OCS sees one known client address, and run
  **Test connection** before deploying.
- **Keep the default failure policy** (continue, 60-minute cap) unless revenue matters more than
  calls: with reject, an OCS outage stops every call. Watch *Calls let through uncharged* on Health
  and in Grafana.
- **Key the OCS by MSISDN**, as Gy does, so data, voice and SMS share one balance.
- **Leave Tx at a few seconds.** It also delays Cx; the OCS should answer in well under a second.
- **Record your own announcement** about credit and name it in the settings (see
  [Replacing the audio](#replacing-the-audio)); the stock prompt doesn't mention credit.

## Common mistakes

- **The source address isn't in the OCS's client table**: the S-CSCF never connects, and every
  call follows the failure policy. Test connection shows the address to add.
- **A Diameter identity that doesn't match** what the OCS announces: the S-CSCF drops the
  connection after the capabilities exchange. Use the Origin-Host Test connection reports.
- **Subscribers without an MSISDN**, or an OCS keyed by IMSI or SIP URI while the identity setting
  is MSISDN: every call gets 5030.
- **Gy on in Open5GS without an IMS exception**: subscribers out of data credit lose voice.
- **Raising Tx a lot** to cure timeouts: registrations then hang as long when the HSS is slow. Fix
  the OCS's latency instead.
- **free5GC without the free5gc dialect**: every call is refused (the CHF answers 400 to an
  MSISDN and grants no time) and every SMS fails.
- **Reading Charged calls as the bill**: it is what the IMS asked for and was granted. Rating,
  tariffs and the balance are the charging system's; reconcile against its CDRs.

## See also

- [Packet core integration](/docs/ims/packet-core-integration)
- [SMS over IMS](/docs/ims/sms-over-ims)
- [MMTel supplementary services and Ut](/docs/ims/mmtel)
- [Call trace](/docs/operations/call-trace)
- [Observability](/docs/operations/observability)
