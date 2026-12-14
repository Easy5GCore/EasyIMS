# Sending SMS from EasyIMS

How to message subscribers from the **SMS** page or the API: one number, a saved list or everyone,
with limits, per-recipient delivery results and an audit trail. The decision record is
[ADR-0039](../decisions/0039-sending-sms-from-easyims.md); the in-app page is **SMS → Send SMS**
and `/docs/ims/sending-sms`.

## Before you start

- The built-in SMSC is turned on and deployed (**SMS → Settings → Deploy**; see ADR-0027).
- Your user, role or API token holds `sms.send`. Administrators have it; give it to others on purpose.
- Test with a recipient list of simulated or test phones first. A send to **Every subscriber**
  reaches every enabled subscriber that has a number.

## From the GUI

1. **Recipient lists** (optional): *New list*, a name and numbers, one per line.
2. **Send limits**: add the senders you want to allow (a short code for notices, for example),
   check the rate limit and the largest send. Flash messages are off until you allow them.
3. **Send SMS**: choose the recipients and the sender, type the text. The counter shows the
   encoding and the parts; the preview shows what will happen and why a send would be refused.
   *Send…* asks for confirmation; for every subscriber you confirm the count.
4. Watch the bar and the table. *Cancel* stops the send and withdraws messages still waiting.
5. **Send history** keeps the results; opening a send updates recipients still waiting.

## From a script

Create a token limited to `sms.send` and `sms.read` (**Users → API tokens**, from a signed-in
session), then:

```sh
curl -sS -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"source":"numbers","numbers":["+15551234567"],"text":"Maintenance tonight at 22:00"}' \
  https://easyims.example/api/v1/sms/send
```

The 202 answer holds the send's `id`. Poll `GET /api/v1/sms/sends/{id}` until `state` is `done`
(or `cancelled` or `failed`); `counts` has `delivered`, `submitted` (waiting), `failed`, `pending`
and `cancelled`. `GET /api/v1/sms/sends/{id}/recipients?state=failed` lists the failures.

- A list: `{"source":"list","list_id":3,"text":"…"}`.
- Everyone: preview first with `POST /api/v1/sms/send/preview` and send
  `{"source":"all","confirm_recipients":<count>,"text":"…"}`.
- Flash: `"flash": true` once allowed in the limits.
- `sender` must be an allowed sender; omit it for the default.

## What is checked

A request is refused (422) when it has no recipients, an empty text, more recipients or parts than
the limits allow, a sender that is not allowed, flash while it is off, or entries that are not
numbers. Nothing is sent in that case. The preview reports the same problems.

## Audit

`sms.send.start`, `sms.send.finish`, `sms.send.cancel`, `sms.send.settings` and
`sms.list.create|update|delete`, with counts, sender and whether a session or a token acted. Never
the text or the recipients' numbers. Revealing a send's text needs `sms.content` (`sms.content.reveal`).

## Limits of the feature

- Delivery means the phone acknowledged the message over IMS, not that someone read it.
- A phone that is not registered keeps its message in the SMSC's queue; the send shows it as waiting.
- Numbers outside the IMS are not routed (ADR-0027, decision 5).
