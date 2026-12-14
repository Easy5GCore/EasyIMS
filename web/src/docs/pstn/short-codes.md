---
title: Short codes
summary: The test numbers the PSTN gateway answers itself (*991 to *999 and 999), what each one proves, and how to add your own.
order: 5
routes: [/pstn]
settings: ["pstn.short_codes.*"]
tags: [short code, feature code, echo test, parrot, DTMF, test tone, 1004 Hz, speaking clock, call back, ringback, early media, line quality, jitter, packet loss, ANI, readback, alias, reject]
---

Short codes are numbers the PSTN gateway answers itself. They test handsets and the voice path (registration, call setup, codecs, DTMF, early media, audio in both directions) without a carrier and without any billing. They are on by default and open to every subscriber.

## Concepts

A **short code** (also called a service code or feature code) is a number that means something inside your network rather than on the PSTN. In IMS, codes that start with `*` or `#` are "dial strings". TS 24.238 says a phone should send them as `sip:<digits>;phone-context=<home domain>@<domain>;user=dialstring`, though real handsets vary and some send them as `tel:` or `user=phone` URIs.

Normally a telephony application server would handle them. EasyIMS's MMTel TAS handles only the **feature codes** that change a subscriber's services (`*72`, `*78` and the like, when turned on; see [MMTel](/docs/ims/mmtel#dialled-codes)); it sees the call first and takes those. The gateway, which can answer a call and play media, handles the test codes here. The S-CSCF sends any other number starting with `*` or `#` straight to the gateway. Codes without `*` or `#`, such as `999`, take the normal path: the HSS doesn't know them, so the S-CSCF hands them to the gateway as it would a PSTN number. Either way the gateway checks its short codes before any route, so a short code never reaches a carrier.

## The default codes

| Code | Name | What it does | What it proves |
|---|---|---|---|
| `*999` | Read back my number | Reads out the caller's number as the IMS asserted it, then the caller ID carriers would see | Identity: the asserted MSISDN and your [DID](/docs/pstn/dids) caller-ID mapping |
| `*998` | Echo test | What you say comes straight back | Two-way audio, latency |
| `*997` | Parrot (record and play back) | Records 5 seconds after the beep, then plays them back | Uplink audio on its own. If you hear nothing back, the gateway received nothing: one-way audio toward the network |
| `*996` | DTMF test | Reads back the digits you press, repeatedly, until you stop for 10 seconds | DTMF (RFC 4733 telephone-event) from the handset |
| `*995` | 1004 Hz test tone | Plays a tone for 60 seconds (frequency in the parameter) | Downlink audio; a steady reference level for measurements |
| `*994` | Speaking clock | Announces the time | A quick audio check |
| `*993` | Call me back | Answers, hangs up, then calls you back after the delay in the parameter (30 s by default). At most once a minute per caller | Calls *to* the phone: terminating call setup, paging, ringing |
| `*992` | Ringback and early media | 15 seconds of ringback tone before answering | Early media: the phone plays network-provided ringback from the `183` |
| `*991` | Line quality | 15 seconds of echo, then reads out the received jitter (ms) and lost packets from RTCP | Media quality on the uplink |
| `999` | Emergency routing test (stands in for 911) | Answers locally, reads the number back and confirms; never reaches a carrier | What an emergency-like call does on your setup, without calling 911. See [Emergency calls](/docs/pstn/emergency) |

> [!CAUTION]
> `999` is the emergency number in the UK and several other countries. A handset that considers itself in one of those countries may treat `999` as an emergency call and start its own emergency procedure, which EasyIMS doesn't support. Test it on your handsets before relying on it, and change or disable it if your phones or users are from such a country.

## How to use them

Suggested order when bringing up a new handset or network:

1. **\*999**: the call connects at all, and the number read back is the subscriber you expect.
2. **\*998**: two-way audio.
3. **\*997**: if echo failed, this tells you which direction is broken.
4. **\*996**: DTMF works, which IVRs and voicemail need.
5. **\*992**: early media works, so callers will hear ringback from PSTN numbers.
6. **\*993**: incoming calls work, which tests the terminating path through the I-CSCF and S-CSCF.
7. **\*991**: jitter and loss are acceptable on the radio link.

Short codes also appear in the [call trace](/docs/operations/call-trace), with the PSTN gateway as the far end. That makes them a convenient way to produce a clean, known-good ladder to compare a failing call against.

## Short code settings

Under **Short codes** on the [PSTN Breakout](/pstn) page. Each code has:

| Setting | What it does | Valid values |
|---|---|---|
| **Code** | The digits dialled | Up to 8 digits, optionally starting with `*` or `#`; unique; not an emergency number |
| **Name** | Shown in the GUI, the logs and the **Test a number** result | 1 to 64 characters |
| **Enabled** | A disabled code is refused like any number with no route | |
| **Action** | What the gateway does (below) | |
| **Parameter** | Depends on the action | |

| Action | Parameter |
|---|---|
| `ani` (read back my number), `echo`, `parrot`, `dtmf`, `clock`, `ringback`, `quality`, `emergency_test` | None |
| `tone` | Frequency in Hz, 100 to 8000 (1004 when blank) |
| `callback` | Delay in seconds, 5 to 600 (30 when blank) |
| `alias` | The number to dial instead. It goes through the routes like any PSTN call, with the caller's caller ID |
| `reject` | The Q.850 cause to refuse with, 1 to 127 (21, call rejected, when blank) |

A route can never match a short code; saving is refused if one would. Changes take effect at the next deployment, which reloads the gateway without restarting the IMS.

## Best practices

- **Keep the `*9xx` pattern** for your own codes. Android sends `*` codes without a trailing `#` as normal calls.
- **Never end a code with `#`.** Phones treat `*…#` as a supplementary-service (MMI/USSD) code and don't place a call.
- **Avoid one- and two-digit codes.** Android treats them as USSD short codes.
- **Avoid three-digit numbers that are emergency numbers anywhere** (`112`, `911`, `999`, `000`, `110`, `119`…) for anything except the emergency test, because handsets may route them as emergency calls.
- **Codes starting with `#`** are allowed but travel as `%23` in the URI; check them per handset model. iPhones have not been verified with any code.
- **Use `alias`** for a short number to a frequently called outside number, such as a support line. It is still subject to your routes and channel limits.
- **Use `reject`** to block a code that handsets send for a service you don't offer, with a clear cause, rather than leaving it unrouted.

## See also

- [PSTN breakout overview](/docs/pstn/overview)
- [Emergency calls](/docs/pstn/emergency): the `999` test and why `911` is refused
- [Calls and media](/docs/ims/calls-and-media): codecs, early media and DTMF inside the IMS
- [Troubleshooting](/docs/operations/troubleshooting#one-way-or-no-audio)
