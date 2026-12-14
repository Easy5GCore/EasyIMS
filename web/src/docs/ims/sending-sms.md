---
title: Sending SMS from EasyIMS
summary: Send a text to some numbers, a saved list or every subscriber from the SMS page or the API, with a part counter, a rate limit, per-recipient delivery results and cancel.
order: 17
routes: [/sms]
tags: [sms, send, bulk, broadcast, recipient list, flash, concatenated, gsm 7-bit, ucs-2, api token, smpp, rate limit, sender, short code]
---

The SMS page can send messages as well as show them. A send hands each message to the built-in
SMSC over SMPP, the way an application would, and then follows each recipient's delivery in the
SMSC's records. The SMSC delivers it over IMS to every phone that is registered for SMS and keeps
it for the others. Sending needs the built-in SMSC to be deployed (see [SMS over IMS](/docs/ims/sms-over-ims)).

## Send SMS

Open **SMS**, then **Send SMS**.

1. **To** picks the recipients:
   - **Numbers**: one per line or separated by commas. `+` and digits is international; plain digits go through the numbering plan like a number dialled on the phone.
   - **A saved list**: see [Recipient lists](#recipient-lists).
   - **Every subscriber**: every enabled subscriber with a number. The page shows the count, and you confirm it before the send starts.
2. **From** is the sender the phone shows: a number or a short code from the allowed senders.
3. **Text** shows the counter as you type.
4. **Preview** says how many recipients and messages the send takes, how long it will take at the rate limit, and why it would be refused, if it would be.
5. **Send…** asks for a last confirmation. Messages already delivered cannot be recalled.

### How long a text is

| Alphabet | One message | Longer texts, per part |
|---|---|---|
| GSM 7-bit (letters, digits and the usual punctuation of the GSM alphabet) | 160 characters | 153 |
| UCS-2 (any other character, including emoji and most non-Latin scripts) | 70 characters | 67 |

- A single character outside the GSM alphabet switches the whole text to UCS-2.
- `€ [ ] { } \ ^ ~ |` and the form feed take two GSM characters each and are never split between two parts.
- A text may take at most the number of parts in **Send limits** (up to 10). The counter turns red beyond it.
- A phone puts the parts back together; each recipient receives one message per part from the SMSC's point of view, so the rate limit counts parts.

### Flash messages

A flash message (message class 0) is meant to show on the screen without being stored. Whether a
phone honours it is up to the phone; some save it as an ordinary message. The switch is disabled
until **Allow flash messages** is on in **Send limits**.

## Following a send

A send is a job. The page shows a bar and counts while it runs:

| Result | Meaning |
|---|---|
| Not sent yet | Not handed to the SMSC yet. |
| Waiting | The SMSC accepted the message and has not delivered it. The detail says why, for example that the phone is not registered; the SMSC delivers it when the phone registers, or drops it when the queue lifetime ends. |
| Delivered | The phone acknowledged the message. |
| Failed | The SMSC refused it, failed it or let it expire. |
| Cancelled | Never sent, or withdrawn from the SMSC's queue by a cancel. |

**Cancel** stops handing over messages and withdraws the ones still waiting in the SMSC's queue.
Delivered messages stay delivered.

The job follows delivery for the time set in **Send limits**. A recipient still waiting after that
keeps being updated whenever you open the send in **Send history**.

## Send history

Every send, newest first, whether started from this page or with an API token (marked **API**).
Open one for its recipients and results. The text is hidden; users with `sms.content` can show it
(audited), until the retention in **Send limits** removes it.

## Recipient lists

A saved list is a name and a set of numbers, for a group you message again: a test group, an on-call team.
Create, edit and delete lists here. A list holds numbers only, so it never grows when subscribers are added.

## Send limits

| Setting | Meaning |
|---|---|
| Allowed senders | Numbers or short codes a send may show, besides the service centre address, which is always allowed. Empty by default. |
| Default sender | Used when a send names none; blank is the service centre address. |
| Rate limit | Messages handed to the SMSC per minute; each part counts. |
| Most recipients | The largest send. |
| Most parts per text | 1 to 10. |
| Follow delivery for | Minutes the job waits for delivery before it finishes. |
| Keep the text for | Days a finished send keeps its text; 0 keeps it. |
| Keep the history for | Days a finished send stays in the history; 0 keeps it. |
| Allow flash messages | Off by default. |

Changes apply to the next send.

## Automation with an API token

Create a token with the `sms.send` permission (and `sms.read` to follow progress) under **Users →
API tokens**. Then:

```
POST /api/v1/sms/send
Authorization: Bearer eims_…
{"source": "numbers", "numbers": ["+15551234567"], "text": "Maintenance tonight", "sender": ""}
```

The answer (202) is the send; `GET /api/v1/sms/sends/{id}` returns its counts and
`GET /api/v1/sms/sends/{id}/recipients` each recipient's result. `POST /api/v1/sms/send/preview`
takes the same body and answers what the send would do. The send to every subscriber needs
`confirm_recipients` with the count from the preview. The API reference lists every operation.

## Permissions and audit

- `sms.send` sends, cancels, manages lists and changes the limits. Only administrators have it until you grant it to a role or a token.
- Every send is audited: `sms.send.start` and `sms.send.finish` with the recipient count, sender, source and result. The audit log never holds the text or the recipients' numbers.
- Showing a send's text needs `sms.content` and writes `sms.content.reveal`.

## Troubleshooting

- **"the built-in SMSC is not deployed"**: turn SMS on with the built-in SMSC and deploy it.
- **"is not an allowed sender"**: add the number to **Allowed senders**, or leave **From** blank.
- **Everything stays Waiting**: the phones are not registered for SMS. See **Registered phones**.
- **A recipient failed immediately**: the detail shows the SMSC's answer, for example an invalid destination address.
- **Stopped after 5 failures in a row**: the SMSC refused five messages in a row, so the send stopped to avoid hammering it; the detail of the first failure says why.
