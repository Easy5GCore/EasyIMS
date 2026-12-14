---
title: SMS over IMS
summary: How phones send and receive SMS as SIP MESSAGE through the built-in SMSC, and every part of the SMS page, from the queue to test messages.
order: 9
routes: [/sms]
settings: ["yaml:smsc.*", "yaml:smpp.*", "yaml:sip.isc.*", "yaml:numbering.*"]
tags: [sms, smsc, sms over ip, message, vnd.3gpp.sms, rp-data, rp-ack, rp-smma, tpdu, sms-submit, sms-deliver, status report, smpp, store and forward, queue, vectorcore, ts 24.341, ts 24.011, ts 23.040]
---

A VoLTE phone does not need the 2G/3G network for text messages. It sends and receives SMS inside
SIP, through the IMS. EasyIMS includes an SMSC that stores each message until the recipient can
take it, and an **SMS** page to follow messages, the queue and the phones that can receive SMS.

## Concepts

### SMS over IP

3GPP calls it SMS over IP (TS 24.341). The short message itself is unchanged from 2G: the same
binary layers as on a GSM radio, carried as the body of a SIP `MESSAGE` with the content type
`application/vnd.3gpp.sms`.

- **RP** (relay layer, TS 24.011): `RP-DATA` carries a message, `RP-ACK` and `RP-ERROR` answer it,
  `RP-SMMA` tells the network the phone has memory again. Each carries a reference (`RP-MR`) that
  pairs a report with its message.
- **TP** (transfer layer, TS 23.040): `SMS-SUBMIT` from the sender's phone, `SMS-DELIVER` to the
  recipient, `SMS-STATUS-REPORT` when the sender asked to know what became of a message, and the
  report types.
- **The text** (TP-UD): the GSM 7-bit alphabet fits 160 characters in a message; anything else goes
  as UCS-2, 70 characters per message. Longer texts are sent in parts that the phone puts together.

A phone that can receive SMS this way says so when it registers: its contact carries
`+g.3gpp.smsip`.

### Store and forward

The SMSC (short message service centre) takes every message, answers the sender at once, and
delivers the message when it can. A recipient that is switched off, out of coverage or has a full
memory does not lose the message: it waits in the SMSC's queue.

### Two transactions per message

A SIP `MESSAGE` is answered with a SIP response, but the SMS report travels separately:

1. The sender's phone sends `MESSAGE` (`RP-DATA`, `SMS-SUBMIT`). The SMSC answers `202 Accepted`,
   then sends the phone a new `MESSAGE` with the submit report (`RP-ACK`). Its `In-Reply-To` names
   the first `MESSAGE`'s Call-ID. The phone shows the message as sent.
2. The SMSC sends the recipient's phone a `MESSAGE` (`RP-DATA`, `SMS-DELIVER`) with
   `Accept-Contact: *;+g.3gpp.smsip` and `Request-Disposition: no-fork`. The phone answers
   `200 OK`, then sends its delivery report in a `MESSAGE` of its own (`RP-ACK`).

## How EasyIMS does it

### The built-in SMSC

EasyIMS builds and runs **VectorCore SMSC** (Apache-2.0), pinned to one version and patched by
EasyIMS, as the `vectorcore-smsc` service. It keeps messages in its own SQLite database under
`/var/lib/vectorcore-smsc`. Everything it listens on is local to the host:

| Listener | Default | Used by |
|---|---|---|
| SIP (ISC) | `127.0.1.5:5060` UDP | the S-CSCF: SMS both ways, third-party REGISTER |
| API and metrics | `127.0.0.1:8092` | EasyIMS and Prometheus |
| SMPP | `127.0.0.1:2775` | EasyIMS's test messages |
| Diameter | `127.0.1.5:3868` | nothing: no peers are configured |

The SMSC's API has no authentication of its own. EasyIMS is the only way to it, with EasyIMS's
users, roles and audit log. The firewall allows these listeners from the host only.

### Routing in the IMS

- **Every SMS from a phone goes to the SMSC.** The S-CSCF relays each `MESSAGE` whose content type is
  `application/vnd.3gpp.sms` to the SMSC before any other processing, so SMS never goes from phone
  to phone directly. Other `MESSAGE` requests (pager-mode chat) are routed normally.
- **The SMSC is recognised by its address.** A `MESSAGE` from the SMSC's address is a message for a
  phone and is routed like any terminating request. A phone cannot pretend to be the SMSC, because
  it cannot send from the SMSC's loopback address.
- **The SMSC learns who can receive SMS.** Each subscriber's iFC sends the SMSC a third-party
  `REGISTER` when the phone registers, refreshes or de-registers. The SMSC keeps the phone's number,
  its IMSI and the S-CSCF that serves it.

### Delivery and retries

When a phone registers, the SMSC delivers the messages waiting for it straight away. When a phone
that refused a message for lack of memory sends `RP-SMMA`, the SMSC answers `RP-ACK` and tries again
at once. Otherwise it retries with growing intervals until the **queue lifetime** ends; then the
message expires. A message counts as delivered when the phone answers its `MESSAGE` with `2xx`.

Numbers are stored as international digits. A national number, from a phone or in a test message,
becomes international with the country code and national number length of
[PSTN breakout](/docs/pstn/numbering-and-routes).

### Charging

With [online charging](/docs/ims/charging) on and SMS charged, the built-in SMSC asks the
charging system (one Ro event charge) for each message a subscriber sends, when it accepts it. A
refused message gets an `RP-ERROR`, and the phone shows it as not sent. Delivered messages are not
charged. EasyIMS charges no SMS that goes through an external SMSC.

### Privacy of message text

- The SMS page never shows text unless you ask for it, and asking needs the `sms.content` permission,
  which only administrators have. Each reveal is written to the audit log with the message's ID,
  sender and recipient, never its text.
- The [call trace](/docs/operations/call-trace) never stores message text. It masks the text bytes
  of every `application/vnd.3gpp.sms` body before storing a message, and shows the RP and TP layers
  with their own explanations. Downloaded pcaps are built from the masked messages.
- The SMSC deletes delivered, failed and expired messages after the retention period (30 days by
  default).

## The SMS page

### Overview

The SMSC's state, uptime, the number of messages waiting, delivered and failed, and the number of
phones registered for SMS. With monitoring on, a link opens the **IMS: SMS** dashboard in Grafana.

### Messages

The newest 200 messages, newest first, filtered by number or by state. Opening a message shows its
times, the interfaces it came in and left on (`IMS` for SIP, `SMPP` for test messages and
applications, `SMSC` for status reports the SMSC writes itself), the reason it waits or failed, its
delivery reports, and the **Show text** button for users with `sms.content`.

| State | Meaning |
|---|---|
| Queued, Sending | accepted; on its way to the phone |
| Waiting: phone | the recipient is not registered for SMS; delivered when it registers |
| Waiting: retry | delivery failed; the SMSC tries again at the next retry time |
| Waiting | waiting for the next retry or for the phone to register, whichever comes first |
| Delivered | the phone accepted the message |
| Failed | the SMSC gave up |
| Expired | it waited longer than the queue lifetime |

### Queue

Messages waiting for delivery, next retry first, with the number of tries and the reason. Users with
`sms.manage` can **retry now** or **delete** a waiting message; both are audited. A message for a
phone that is still not registered goes straight back to waiting.

### Registered phones

The phones the SMSC can deliver to now, with MSISDN, IMSI and when the registration ends. A phone
that is registered with the IMS but missing here did not get the SMSC's third-party `REGISTER`:
check that SMS is on and that the subscriber's iFC is the default one. A phone that stayed registered
through the deploy that turned SMS on appears after its next registration: see Settings.

### Send a test SMS

Sends a message to any number, as an application would: EasyIMS hands it to the SMSC over SMPP and
follows its delivery live. The text field counts characters and messages the way the message will be
sent (GSM 7-bit up to 160 characters, otherwise UCS-2). **From** is the sender number the phone
shows; blank uses the service centre address. Needs `sms.manage`; each test is audited without its
text.

### Settings

SMS settings are part of the IMS site. Save them, then **Deploy**: a change to the built-in SMSC
alone restarts only the SMSC and keeps its queue. Turning SMS on or off, or changing the SMSC's
address, also changes the S-CSCF and the iFC, and restarts the IMS services.

The S-CSCF keeps the iFC it got from the HSS with each registration, and keeps it when the phone
registers again. So when the iFC changes, the S-CSCF ends the registrations as it restarts: it tells
each registered phone that its registration was *deactivated* (a reg-event notification), and drops
the ones it stored. A phone that follows TS 24.229 registers again at once (or, if the S-CSCF is
still starting, after its retry delay) and gets the new iFC, and with it SMS. Until it does, the IMS
can't reach it for calls or SMS, and messages for it wait in the queue. A phone that does not
re-register on its own can be restarted or put in flight mode and back.

| Setting | Default | What it does |
|---|---|---|
| SMS over IMS | on | Relays SMS to the SMSC. Off: the S-CSCF does not relay SMS and no SMSC runs |
| Built-in or external SMSC | built-in | External: the S-CSCF relays SMS to an SMSC or IP-SM-GW at the address you give; EasyIMS does not see its messages |
| SIP address and port | `127.0.1.5`, `5060` | Where the S-CSCF reaches the SMSC; the built-in SMSC needs a loopback address |
| SIP transport | UDP | UDP or TCP towards the S-CSCF |
| Service centre address | `+<country code>5550000000` | The SMSC's number: the sender of status reports and the default sender of test messages |
| Queue lifetime | 168 hours | How long an undelivered message waits before it expires |
| Keep the log | 30 days | Finished messages are deleted after this; 0 keeps them forever |
| Log level | info | The SMSC's journal detail |
| Accept-Contact | `*;+g.3gpp.smsip;require;explicit` | Sent on every `MESSAGE` to a phone (TS 24.341); blank sends none |
| Request-Disposition | `no-fork` for messages, `fork` for submit reports | As TS 24.341 asks |
| API, SMPP and Diameter ports | `8092`, `2775`, `3868` | Local listeners; change them only if another service needs the port |
| SMPP sessions, keep-alive, response timeout | `50`, `30 s`, `10 s` | Limits of the SMPP server |

Every setting ends up in `/etc/vectorcore-smsc/smsc.yaml`. **Configuration → SMSC** shows the file
and lets you edit it directly in Advanced mode, with validation by the SMSC itself and version
history.

## Monitoring

The service card on **Health** shows the SMSC's state and its queue. Prometheus reads the SMSC's
metrics, and the **IMS: SMS** dashboard shows messages in and out per interface, the queue and
retries, and delivery reports. See [observability](/docs/operations/observability).

## Best practices

- **Watch the queue, not just the log.** A queue that only grows means phones never register for
  SMS, or delivery to them fails: open a waiting message for its reason.
- **Test both directions.** A test SMS checks delivery to a phone (MT). For a phone's own messages
  (MO), send one from the phone and find it in **Messages**; the [call trace](/docs/operations/call-trace)
  shows the `202` and the submit report.
- **Keep `sms.content` for the few who need it.** Operators can manage the queue and send tests
  without reading anyone's messages.
- **Set the numbering plan first.** National numbers become international with the PSTN numbering
  plan; a wrong country code sends messages to numbers nobody has.

## See also

- [Subscribers and the HSS](/docs/ims/subscribers-and-hss): MSISDNs and the iFC
- [Charging (Ro)](/docs/ims/charging)
- [Call trace](/docs/operations/call-trace)
- [Numbering and routes](/docs/pstn/numbering-and-routes)
- [Users, roles and tokens](/docs/operations/users-roles-and-tokens)
- [Audit](/docs/operations/audit)
