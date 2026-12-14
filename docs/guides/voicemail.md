# Voicemail guide: mailboxes, the voicemail number on phones and SIMs, message waiting

This guide turns on EasyIMS's built-in voicemail, sets up mailboxes, and makes phones find it: the
voicemail number on Android, on iPhone and on the SIM, and the two ways phones learn that messages
are waiting. The design is in [ADR-0033](../decisions/0033-voicemail-and-mwi.md); every setting is
also explained in the GUI (Docs → IMS → Voicemail and message waiting).

**Status (December 2026):** verified in the dev lab with simulated IMS phones (deposit, retrieval,
SIP NOTIFY and the SMS indication). Which real phones honour which message-waiting method is
recorded in [Phones and message waiting](#phones-and-message-waiting) as they are tested.

## Contents

- [What you get](#what-you-get)
- [Turn voicemail on](#turn-voicemail-on)
- [Set up a mailbox](#set-up-a-mailbox)
- [The voicemail number on phones](#the-voicemail-number-on-phones)
- [The voicemail number on the SIM (EF.MBDN and EF.MBI)](#the-voicemail-number-on-the-sim-efmbdn-and-efmbi)
- [Message waiting](#message-waiting)
- [Phones and message waiting](#phones-and-message-waiting)
- [Listening to messages in the GUI](#listening-to-messages-in-the-gui)
- [What is not offered](#what-is-not-offered)
- [Troubleshooting](#troubleshooting)

## What you get

- Calls a subscriber does not take go to their mailbox: when busy (or the call is declined, or Do
  Not Disturb is on), when not answered, and when the phone is off or out of coverage. Each mailbox
  chooses which of the three it takes; a forward the subscriber set for a condition always wins.
- Subscribers listen by calling the voicemail number (`1234` by default) or their own number. From
  their own phone no PIN is asked; from any other phone they enter the mailbox number (their phone
  number) and a PIN.
- Phones show a message-waiting indication, by SIP (`message-summary` NOTIFY) and by SMS (the
  TS 23.040 special message indication), both on by default.
- Operators see the mailboxes in the GUI; with the `voicemail.content` permission they play,
  download and delete messages, and each of those is audited.

Voicemail runs in its own Asterisk instance (`asterisk-voicemail.service`) on loopback, reached only
from the MMTel TAS. It needs MMTel on; the SMS indication needs the built-in SMSC.

## Turn voicemail on

1. **MMTel services → Voicemail**: turn on **Voicemail**.
2. Check the **Voicemail number**. Keep it digits only if you can: phones may treat star codes
   (`*86`) as their own codes and never send them to the network. It must not be an emergency
   number, a dialled code or a PSTN short code (the page refuses clashes).
3. Choose the limits (message length, messages per mailbox, how long heard messages are kept, the
   shortest PIN) and the message-waiting methods. The defaults suit most sites.
4. **Review**, then **Deploy**. Turning voicemail on adds an iFC for message-waiting subscriptions,
   so the deployment restarts the S-CSCF and phones register again. Plan it outside busy hours.

## Set up a mailbox

Mailboxes are off until you turn them on, one subscriber at a time:

1. **Subscribers** → the subscriber → **Voicemail**.
2. Turn on **Mailbox** and choose the calls that go to voicemail: **Busy**, **No answer**, **Not
   reachable** (all three by default).
3. For iPhones with Live Voicemail (iOS 17 and later), press **Leave no-answer to the phone**: busy
   and not-reachable calls still go to network voicemail, unanswered calls are left to the phone.
4. **Save mailbox**.
5. Optional: **PIN** → set one, or **Generate** (shown once). Without a PIN the mailbox opens only
   from the subscriber's own phone. Subscribers can change their PIN in the mailbox menu (option 0,
   then 5). Five wrong PINs lock the mailbox for 15 minutes.

The subscriber records their greetings in the mailbox menu (option 0). Until they do, callers hear
Asterisk's standard greeting, which reads out the mailbox number.

## The voicemail number on phones

The phone's voicemail button (and a long press on 1) calls the number the phone has for voicemail.
Set it to the site's voicemail number:

- **Android**: Phone app → **Settings** → **Voicemail** → **Advanced settings** → **Setup** →
  **Voicemail number**. The names vary a little by vendor. After that, a long press on **1** calls
  voicemail.
- **iPhone**: the number comes from the carrier bundle the phone has for the SIM, or from the SIM's
  mailbox dialling number (EF.MBDN, below). There is no setting on the phone; without either, the
  voicemail tab offers no number.
- **Any phone**: dial the voicemail number, or call your own number (if *Calling your own number
  opens your mailbox* is on), or save the number as a contact.

## The voicemail number on the SIM (EF.MBDN and EF.MBI)

Phones read the voicemail number from the USIM when the card has it (TS 31.102). Three things must be
set on the card:

| File | Identifier | What it holds |
|---|---|---|
| EF.UST | `6F38` | USIM service table: service **47** (mailbox dialling numbers) must be available. |
| EF.MBDN | `6FC7` | Mailbox dialling numbers, one per record (linear fixed, `X + 14` bytes). |
| EF.MBI | `6FC9` | Mailbox identifier: which EF.MBDN record is the voicemail number. |

**EF.MBDN record** (the same coding as EF.ADN, TS 31.102 §4.2.60 and §4.4.2.3):

| Bytes | Field | Coding |
|---|---|---|
| 1 to X | Alpha identifier | The label, GSM default alphabet one character per byte, padded with `FF` (X is the record length minus 14) |
| X+1 | Length | Bytes used of the next two fields: 1 (TON/NPI) plus the BCD bytes |
| X+2 | TON and NPI | `81` (unknown type, ISDN numbering) for a short number such as the pilot |
| X+3 to X+12 | Number | BCD, two digits per byte, low nibble first, padded with `F`; `*` is `A`, `#` is `B` |
| X+13 | Capability/Configuration2 record | `FF` |
| X+14 | Extension 6 record | `FF` |

For the default pilot `1234` the 14 bytes after the alpha identifier are:

```
03 81 21 43 FF FF FF FF FF FF FF FF FF FF
```

(`03`: TON/NPI and two BCD bytes; `21 43` is 1 2 3 4.) A star-code pilot `*86` would be
`03 81 8A F6 …`.

**EF.MBI record 1** (TS 31.102 §4.2.62): one byte per message type, each the EF.MBDN record number
or `00`: voicemail, fax, e-mail, other (and videomail on 5-byte records). Voicemail in EF.MBDN
record 1:

```
01 00 00 00      (or 01 00 00 00 00 on a 5-byte record)
```

**With pySim** (`pySim-shell`), on a programmable card whose ADM1 key you have from the card
supplier (never share it or put it in a ticket):

```
pySIM-shell (00:MF)> verify_adm                      # asks for the ADM1 key
pySIM-shell (00:MF)> select ADF.USIM
pySIM-shell (00:MF/ADF.USIM)> select EF.UST
pySIM-shell (00:MF/ADF.USIM/EF.UST)> ust_service_activate 47
pySIM-shell (00:MF/ADF.USIM/EF.UST)> select EF.MBDN
pySIM-shell (00:MF/ADF.USIM/EF.MBDN)> read_record 1  # shows the record length
pySIM-shell (00:MF/ADF.USIM/EF.MBDN)> update_record 1 <alpha, X bytes>03812143FFFFFFFFFFFFFFFFFFFF
pySIM-shell (00:MF/ADF.USIM/EF.MBDN)> select EF.MBI
pySIM-shell (00:MF/ADF.USIM/EF.MBI)> update_record 1 01000000
```

Pad each record to its full length (`read_record` shows it); an alpha identifier of all `FF` means
no label. If EF.MBDN or EF.MBI does not exist on the card, it cannot be added with these commands:
ask the card supplier for a profile with service 47. Some older phones read the CPHS mailbox file
(`6F17`) instead. Restart the phone after changing the card.

## Message waiting

| Method | How it works | Setting |
|---|---|---|
| SIP | The phone subscribes to `message-summary` (TS 24.606); its SUBSCRIBE goes through the S-CSCF and the TAS to easyims-mmtel, which NOTIFYs at once and after every change (`Messages-Waiting`, `Voice-Message: new/old`). | **By SIP** (on) |
| SMS | When the number of new messages changes (including back to zero), easyims-mmtel sends the TS 23.040 special message indication through the built-in SMSC: a user data header with IEI `0x01` (voice, the count) and the message-waiting coding group in the DCS (`0xC8` set, `0xC0` clear), no text. It comes from the voicemail number and shows on the SMS page. | **By SMS** (on); needs the built-in SMSC |

Both are on by default, because phones differ: whether a phone subscribes is part of its vendor and
carrier configuration, and some phones ignore one form of the SMS indication. **SMS only to phones
without a SIP subscription** avoids sending both to phones that subscribe.

The subscriber's Voicemail tab shows the SIP subscriptions (which phone, when it expires) and the
last SMS indication. **Send indication again** recounts the messages and sends both.

## Phones and message waiting

Filled in as phones are tested on real radio:

| Phone | SIP SUBSCRIBE/NOTIFY | SMS indication | Notes |
|---|---|---|---|
| Android (AOSP-based) | depends on the vendor's IMS stack and carrier config | expected: AOSP reads both the header and the DCS group | not yet tested on a real phone |
| iPhone | depends on the carrier bundle | not yet known | not yet tested on a real phone |

## Listening to messages in the GUI

Subscribers → the subscriber → **Voicemail** → **Messages** lists the messages (when, length,
folder). Who left a message, and **play**, **download** and **delete**, need the
`voicemail.content` permission; administrators have it, and every play, download and delete is in
the audit log. Deleting a message updates the phone's indication.

Heard messages older than **Delete heard messages after** (30 days by default) are deleted hourly;
new messages are never deleted automatically. Messages and greetings are in full backups.

## What is not offered

- **Visual voicemail** (the list of messages in the iPhone or Android phone app, OMTP or Apple VVM) is
  provisioned by carriers on the phone and is not offered. Subscribers call the voicemail number.
- Voicemail to e-mail.
- Prompts in languages other than Asterisk's standard English ("Comedian Mail" at the login prompt).

## Troubleshooting

| Symptom | Check |
|---|---|
| A call rings out or gets busy instead of voicemail | The site's voicemail is on and deployed; the subscriber's mailbox is on and takes that condition; no forward is set for it (Supplementary services tab). The TAS log shows `MMTel: voicemail deposit` when a call goes to voicemail. |
| The voicemail button calls nothing or the wrong number | The voicemail number on the phone or the SIM (above). Dial the number by hand to check the network side. |
| "Comedian Mail. Mailbox?" from the own phone | The call did not come as the subscriber's own (another identity, or the mailbox is off); enter the mailbox number and PIN, or turn the mailbox on. |
| No message-waiting icon | The Voicemail tab: has the phone subscribed? Press **Send indication again**. If it never subscribes, keep **By SMS** on and check that the indication appears on the SMS page. |
| Mailbox locked | Five wrong PINs: wait 15 minutes, or set a new PIN on the Voicemail tab. |
