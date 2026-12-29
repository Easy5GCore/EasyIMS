---
title: Voicemail and message waiting
summary: Built-in voicemail for calls a subscriber does not take, the voicemail number, PINs, the message-waiting indication by SIP and by SMS, and listening to messages in the GUI.
order: 13
routes: [/mmtel, /subscribers/$imsi, /subscribers]
settings: ["define:WITH_VOICEMAIL", "define:VM_DOMAIN", "define:VM_URI", "define:WITH_VM_DECLINE_BUSY", "define:WITH_MWI", "define:MWI_EVENTS", "define:WITH_LOCAL_UA"]
tags: [voicemail, vm, mailbox, mwi, message waiting, message-summary, messages-waiting, voice-message, notify, subscribe, special sms, special message indication, udh, iei 0x01, dcs, asterisk-voicemail, app_voicemail, voicemailmain, pilot, voicemail number, pin, greeting, mbdn, mbi, ef.mbdn, ef.mbi, live voicemail, visual voicemail, voicemail.content, ts 24.606, rfc 3842, ts 23.040, X-EasyIMS-VM]
---

EasyIMS includes voicemail. A call the subscriber does not take (busy, not answered, phone off or out
of coverage) is recorded in their mailbox, the phone shows that messages are waiting, and the
subscriber listens to them by calling the voicemail number. Operators manage mailboxes, and with the
right permission listen to messages, in the GUI. Voicemail is part of MMTel: it needs the MMTel TAS
and is off until you turn it on.

## Concepts

### Mailbox

Each subscriber can have one mailbox, numbered by their MSISDN. A mailbox is off until an operator
turns it on, on the subscriber's **Voicemail** section. It keeps the subscriber's messages (new and
heard), their recorded greetings, and a PIN.

### Which calls go to voicemail

Each mailbox chooses the conditions it takes:

| Condition | When |
|---|---|
| Busy | The phone is busy, the user declines the call, or Do Not Disturb is on. |
| No answer | The phone rings for the subscriber's no-reply time and nobody answers. |
| Not reachable | The phone is off, out of coverage or not registered: the call goes to voicemail at once. |

All three are on for a new mailbox. **Leave no-answer to the phone** turns off *No answer*, for
iPhones with Live Voicemail (iOS 17 and later), which answer unanswered calls on the phone itself.

A forward the subscriber set for a condition (in their supplementary services, over Ut or with a
dialled code) always wins: voicemail takes only the conditions that have no forward. A forward to the
voicemail number is the subscriber's own mailbox.

### Message waiting (MWI)

Phones learn about waiting messages in one of two ways, and EasyIMS does both by default:

- **SIP**: the phone subscribes to the `message-summary` event package (TS 24.606, RFC 3842). Its
  `SUBSCRIBE` goes to the S-CSCF, whose iFC sends it to the TAS and on to easyims-mmtel, which
  answers and sends a `NOTIFY` with `Messages-Waiting: yes|no` and `Voice-Message: new/old` at once
  and after every change.
- **SMS**: the special message indication of TS 23.040 (a user data header with IEI `0x01`, voice,
  and the number of new messages) sent through the built-in SMSC whenever the number of new messages
  changes, including back to zero. Phones that do not read the header still see the
  message-waiting coding group of the data coding scheme (`0xC8` set, `0xC0` clear). The message
  has no text; phones do not show it in their inbox.

Not every phone subscribes, and not every phone reads the SMS indication: which one a phone uses is
set by its vendor and carrier configuration. Keeping both on reaches the most phones.

### The voicemail number

Subscribers listen to messages by calling the voicemail number (`1234` by default) or, if allowed,
their own number. From their own phone the mailbox opens without a PIN, because the network has
already authenticated the phone. From any other phone they enter the mailbox number and the PIN.

The number is digits only by default: phones may take star codes such as `*86` as their own codes
and never send them. The phone's voicemail button calls the number the phone has for voicemail; see
the voicemail guide in `docs/guides/voicemail.md` for setting it on Android, on iPhone and on the
SIM.

Visual voicemail (the list of messages in the iPhone or Android phone app) is provisioned by
carriers and is not offered.

## How EasyIMS does it

### The voicemail instance

Voicemail runs in its own Asterisk, `asterisk-voicemail.service`, with app_voicemail. It listens on a
loopback address (`127.0.1.9:5060` by default) and accepts SIP only from the TAS. Its configuration
is in `/etc/asterisk-voicemail/` (Configuration → voicemail); messages and greetings are in
`/var/lib/asterisk-voicemail/spool/voicemail/easyims/<mailbox>/`.

Asterisk reads mailboxes from easyims-mmtel (realtime over HTTP), so a mailbox change applies to
the next call without a reload. PINs are never in Asterisk's files: easyims-mmtel keeps them as
argon2id hashes and checks them; the subscriber can change their PIN in the mailbox menu.

### Deposit

When a call to a subscriber comes in, easyims-mmtel's decision fills the busy, no-reply and
not-reachable targets with the subscriber's mailbox (`sip:<mailbox>@vm.<domain>`) for each condition
the mailbox takes. The TAS rings the phone as usual; when the condition happens, `route[VOICEMAIL]`
sends the call straight to the voicemail instance with `X-EasyIMS-VM: deposit`, the mailbox in
`X-EasyIMS-VM-Box` and the greeting in `X-EasyIMS-VM-Why` (busy or unavail). The mailbox always
comes from the decision for the called subscriber, never from the caller: the TAS removes any
`X-EasyIMS-VM` headers a caller sends and refuses requests to `vm.<domain>` from outside (the name is
not in DNS).

| Define (TAS) | Meaning |
|---|---|
| `WITH_VOICEMAIL` | Voicemail is on. |
| `VM_DOMAIN` | `vm.<domain>`, the host part of mailbox targets. |
| `VM_URI` | Where deposits and retrievals go: the voicemail instance. |
| `WITH_VM_DECLINE_BUSY` | A declined call (603) counts as busy when the busy target is voicemail. |
| `WITH_MWI` | Message waiting by SIP is on. |
| `MWI_EVENTS` | easyims-mmtel's message-waiting listener (`127.0.1.9:5062` by default). |
| `WITH_LOCAL_UA` | The conference focus or voicemail runs, so the TAS removes the internal headers. |

### Retrieval

A call to the voicemail number gets `action: voicemail` from easyims-mmtel; `route[VOICEMAIL]` sends
it to the voicemail instance with `X-EasyIMS-VM: main` (the caller's own mailbox, no PIN) or `login`
(ask for the mailbox number and PIN). Five wrong PINs lock the mailbox for 15 minutes. A mailbox
without a PIN opens only from its own phone.

The prompts are Asterisk's standard English ones: the login prompt says "Comedian Mail", and a
mailbox without a recorded greeting reads out its number.

### Counts and indications

After every deposit and every listening session, app_voicemail reports the mailbox's counts to
easyims-mmtel, which stores them and sends the indications. Deleting a message in the GUI and the
retention sweep report theirs too.

## The Voicemail settings (MMTel services)

| Setting | Default | Meaning |
|---|---|---|
| Voicemail | off | Runs the voicemail instance and adds the message-waiting iFC. Turning it on or off restarts the S-CSCF; phones register again. |
| Voicemail number | `1234` | The number subscribers call. Digits, or a star code (`*` or `#` and digits). It must not clash with emergency numbers, dialled codes or PSTN short codes. |
| Longest message | 180 s | Recording stops after this. |
| Shortest message kept | 2 s | Shorter recordings are discarded. |
| Messages per mailbox | 100 | New and heard together; a full mailbox takes no more. |
| Delete heard messages after | 30 days | Checked hourly; 0 keeps them. New messages are never deleted. |
| Shortest PIN | 4 | Digits; one digit repeated (`1111`) and runs (`1234`) are refused. |
| Calling your own number opens your mailbox | on | From the subscriber's own phone only. |
| Declined calls go to voicemail | on | See `WITH_VM_DECLINE_BUSY`. |
| Say when each message was left | on | Before playing it. |
| Say the caller's number | off | Before each message. |
| By SIP | on | Message waiting by `message-summary` subscriptions. |
| By SMS | on | The special message indication. Works only while the built-in SMSC runs. |
| SMS only to phones without a SIP subscription | off | Off sends both; on sends the SMS only when no phone of the subscriber has subscribed. |
| Addresses and media ports | `127.0.1.9`, 5060, 5062, 36000–36999 | Loopback only; the media range must not overlap rtpengine's, the PSTN gateway's or the conference focus's. |

## A subscriber's Voicemail section

- **Mailbox**: on or off, and the conditions, with the *Leave no-answer to the phone* preset.
- **PIN and message waiting**: the counts, whether a PIN is set (and a lockout), the phones subscribed
  by SIP and the last SMS indication. **PIN** sets one, generates one (shown once) or removes it.
  **Send indication again** recounts the messages and sends a NOTIFY to every subscribed phone and
  an SMS indication.
- **Messages**: when each was left, its length and folder. Who left it, playing, downloading and
  deleting need the **voicemail.content** permission (administrators have it); every play, download
  and delete is in the audit log.

The **Subscribers** list shows a Voicemail column (mailbox off, or the number of new messages) once a
mailbox exists.

## Troubleshooting

| Symptom | Check |
|---|---|
| Calls are not recorded | Voicemail is on and deployed; the subscriber's mailbox is on and takes the condition; no forward is set for it (Supplementary services section). The TAS log shows `MMTel: voicemail deposit`. |
| The phone's voicemail button does nothing or calls another number | The voicemail number on the phone (see the voicemail guide). |
| No message-waiting icon | The Voicemail section shows whether the phone subscribed; press **Send indication again**. If the phone never subscribes, keep *By SMS* on and check the SMS page for the indication. |
| "Mailbox locked" | Five wrong PINs: wait 15 minutes, or set a new PIN on the Voicemail section. |
| A message is silent | The voicemail media ports must not be used by anything else; check `asterisk-voicemail` in the Logs page for RTP errors. |

## See also

- [MMTel supplementary services and Ut](/docs/ims/mmtel)
- [SMS over IMS](/docs/ims/sms-over-ims)
