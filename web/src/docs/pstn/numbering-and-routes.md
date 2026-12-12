---
title: Numbering and routes
summary: How dialled numbers are normalised to one form, how routes pick carriers, how numbers are formatted for each carrier, and the rules that guard against toll fraud.
order: 3
routes: [/pstn]
settings: ["pstn.numbering.*", "pstn.routes.*"]
tags: [E.164, NANP, normalisation, national, international, trunk prefix, international prefix, tech prefix, route, prefix, failover, toll fraud, catch-all, test a number]
---

Phones and carriers write the same number in many ways: `+1 512 555 0100`, `15125550100`, `5125550100`, `tel:5125550100;phone-context=…`. EasyIMS turns every one of them into a single form before it decides anything, then sends the number to the carrier in whatever form that carrier expects.

## Concepts

### E.164 and its forms

**E.164** is the ITU-T plan for international telephone numbers: a country calling code (1 to 3 digits) followed by the national significant number, at most 15 digits in all. Written with a leading `+`, as `+15125550100`, it is unambiguous anywhere in the world.

People and equipment also use:
- **national format**, the number as dialled inside the country, sometimes with a **trunk prefix** (`1` in the North American Numbering Plan, `0` in most of Europe): `5125550100`, `15125550100`, `02079460000`;
- **international dialling format**, with the country's **international prefix** in front of the E.164 digits (`011` in NANP, `00` in most other countries): `011442079460000`.

### Where IMS interprets numbers

In an IMS, a phone sends a dialled number either as a `tel:` URI or as `sip:<digits>@<domain>;user=phone`. A number not in `+` form carries a `phone-context` that says where it should be interpreted (TS 24.229). Number interpretation is normally an application-server job. EasyIMS has no telephony application server for this, so the S-CSCF and the PSTN gateway apply one site numbering plan, and both normalise in exactly the same way.

### Routes

A **route** says "numbers like this go to these carriers, in this order". Routes are how you decide what subscribers may call and through which trunk. Anything no route covers is refused.

## How EasyIMS does it

### Normalisation

EasyIMS's one form is **international digits without "+"**: `15125550100`. It is the form MSISDNs are stored in, so a subscriber's own number, a DID and a route prefix all compare directly.

Using the numbering plan, a number is normalised like this, in order:

1. A number starting with `*` or `#` is a short code and is left alone.
2. Spaces, dashes, dots and brackets are removed.
3. `+` followed by digits: the digits are already international. `+15125550100` → `15125550100`.
4. The international prefix followed by at least 7 more digits: the prefix is removed. `011442079460000` → `442079460000`.
5. Exactly the national number length: the country code is added. `5125550100` → `15125550100`.
6. The trunk prefix followed by a national number (only when the trunk prefix differs from the country code): the trunk prefix is replaced by the country code. With UK settings, `02079460000` → `442079460000`.
7. Anything else is kept as digits. In NANP, `15125550100` is already international and stays as it is; `911` stays `911`.

The S-CSCF rewrites the Request-URI to `sip:<normalised>@<domain>;user=phone` before it looks for the subscriber. The gateway runs the same steps on calls from the IMS and on calls from carriers.

### Route selection

![How a dialled number is checked and routed](img/pstn-number-routing.svg "Emergency numbers first, then short codes, then subscribers, then routes")

The gateway checks routes from the top of the list. The **first enabled route** whose **prefix** and **length range** match the normalised number takes the call. Then:

- Its carriers are tried in the order listed. The gateway moves to the next carrier **only** when a carrier can't take the call: it is unavailable (`CHANUNAVAIL`), congested (`CONGESTION`), or at its channel limit. A busy subscriber, an unanswered call or a rejection from the far end goes straight back to the caller. Retrying those on another carrier would ring the callee twice or bill twice.
- Disabled carriers are skipped. If none of the route's carriers is enabled, the call is refused (cause 34, no circuit available).
- If no route matches, the call is refused as unallocated (Q.850 cause 1; the phone sees `404`). There is never a catch-all to a carrier.

A route's prefix and lengths apply to the normalised number. Prefix `1` with lengths 11 to 11 covers every NANP number. An empty prefix matches by length alone.

### Number formats

Each carrier has a **Number format**, applied both to the number being called and to the caller ID sent with it:

| Format | Called number for `15125550100` | Caller ID for `15125550199` | Use when |
|---|---|---|---|
| **E.164** (default) | `+15125550100` | `+15125550199` | The carrier accepts `+` numbers. Most modern trunks do |
| **International** | `15125550100` | `15125550199` | The carrier wants digits only |
| **National** | `5125550100` | `5125550199` | The carrier wants 10-digit numbers. Numbers outside your country are sent with the international prefix: `011442079460000` |

The carrier's **Tech prefix**, if any, is then put in front of the called number only, exactly as typed: with tech prefix `7788` and the international format, the carrier receives `778815125550100`. With the E.164 format it would receive `7788+15125550100`, so carriers that use tech prefixes are usually set to the international or national format. Some wholesale carriers use tech prefixes to select a rate plan or route quality.

## Numbering plan settings

Under **Numbers** on the [PSTN Breakout](/pstn) page, card **Numbering plan**. The defaults are for the USA (NANP).

| Setting | What it does | Default | Valid values |
|---|---|---|---|
| **Country code** | Your country calling code | `1` | 1 to 3 digits, not starting with 0 |
| **National number length** | Digits in a national number, without the trunk prefix | `10` | 4 to 14 |
| **Trunk prefix** | Dialled before a national number | `1` | Up to 2 digits; may be blank |
| **International prefix** | Dialled before an international number | `011` | 1 to 4 digits |

For the UK, for example: country code `44`, national length `10`, trunk prefix `0`, international prefix `00`. Countries with variable-length national numbers normalise reliably only for `+` numbers and numbers of exactly the configured length. Ask subscribers to dial in `+` form there.

## Route settings

Under **Routes**. Each route has:

| Setting | What it does | Valid values |
|---|---|---|
| **Name** | Shown in logs, the call trace and the **Test a number** result | 1 to 64 characters, unique |
| **Enabled** | A disabled route is skipped | |
| **Prefix** | International digits the number starts with, such as `1` for NANP or `44` for the UK | Digits only, up to 15; may be empty |
| **Min digits**, **Max digits** | The length range of the whole normalised number, prefix included | 1 to 18; an empty prefix needs at least 7 |
| **Carriers** | The carriers to try, in order | At least one, each an existing carrier |

Use **Move up** and **Move down** to order routes; the first match wins, so put specific routes (a single area code, a premium block you want to refuse) above general ones.

The setup wizard's **Suggested routes** card offers two routes:

- **NANP: USA, Canada and the Caribbean** (recommended): prefix `1`, 11 digits. Some Caribbean NANP destinations are charged as international calls.
- **International**: no prefix, 7 to 15 digits. Add it only if your carrier plan includes international calls.

## Toll fraud prevention

Toll fraud is the main financial risk of a PSTN connection. An attacker who gets one SIP account, or finds an open trunk, calls premium-rate or far-away international numbers that pay out to them, often thousands of calls overnight. EasyIMS's design and validation close the common holes:

- **No catch-all.** Nothing routes "everything else" to a carrier. A route without a prefix must require at least 7 digits, so it can never catch short codes, service numbers or emergency numbers.
- **Routes can't cover emergency numbers or short codes.** Saving is refused if any route would match one of them, in raw or normalised form.
- **Carrier calls can't go back out.** Calls from a carrier reach subscribers only. A carrier, or someone spoofing one, can't use your gateway to call a third party.
- **Only the IMS can place outbound calls.** The gateway accepts calls on its IMS side only from the S-CSCF and I-CSCF addresses, and its IMS address is loopback. Every outbound call comes from an authenticated, registered subscriber.
- **The trunk port is firewalled** to each carrier's addresses (see [Firewall](/docs/network/firewall)).
- **International routes are off by default.** There are no routes at all until you add them, and the wizard recommends only the national route.

What you should add:

- **Only the routes you need.** If your users never call abroad, don't add the International route. If they call a few countries, add a route per country prefix (for example `44`, 12 digits) rather than the 7-to-15-digit catch-most.
- **Watch the NANP Caribbean.** Prefix `1` also covers Caribbean countries (area codes such as 876, 809 and 284) that are billed as international and are a classic fraud target. If you don't need them, put a narrower route list in place of the single `1` route.
- **Set channel limits** on every carrier, matched to what you bought.
- **Check the call records** (`/var/log/asterisk/cdr-csv`) and the **IMS: PSTN breakout** dashboard for unusual call rates, especially at night.
- **Protect subscriber credentials.** Every outbound call starts from a subscriber's SIM. See [Security best practices](/docs/operations/security-best-practices).

## Testing: Test a number

The **Test a number** box on the Overview and Routes sections shows what the **saved** settings would do with a number typed as a subscriber would dial it. Save first if you have unsaved changes. The result is one of:

| Result | Meaning |
|---|---|
| **Short code: answered by the gateway** | The code and what it does |
| **Emergency number: refused** | The response the S-CSCF sends; it is never routed |
| **Routed to a carrier** | The route that matched, and each carrier in the order tried, with the exact number that carrier would receive (format and tech prefix applied) |
| **Route matches, but no carrier is enabled** | The call would be refused |
| **Refused: no route** | No route matches: the call is refused as unallocated |

It also shows the normalised form. Use it after every routing change, and try each form your users might dial (`+1…`, 10 digits, 11 digits, `011…`).

## Common mistakes

| Mistake | Effect | Fix |
|---|---|---|
| Route lengths that exclude the prefix | A route with prefix `1` and lengths 10 to 10 never matches NANP numbers (they are 11 digits normalised) | Lengths count the whole normalised number |
| A general route above a specific one | The specific route is never used | Move the specific route up |
| An empty-prefix route with min digits below 7 | Saving is refused | Use a prefix, or at least 7 digits |
| Wrong number format for the carrier | The carrier answers `404` or `484` to every call | Try E.164, then international, then national, as the carrier documents |
| Tech prefix expected on the caller ID too | Caller ID is rejected by the carrier | The tech prefix is only added to the called number |

## See also

- [Carriers](/docs/pstn/carriers): number format, tech prefix and channel limit per carrier
- [DIDs](/docs/pstn/dids): inbound numbers and caller ID
- [Short codes](/docs/pstn/short-codes)
- [Emergency calls](/docs/pstn/emergency)
- [Subscribers and the HSS](/docs/ims/subscribers-and-hss): MSISDNs are stored as international digits
