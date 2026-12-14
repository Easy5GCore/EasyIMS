---
title: Rules, least-cost routing and PBX links
summary: Ordered routing rules (caller, time, pattern, strip and prepend, caller ID, block), carrier rate tables with cheapest-first order, failover on chosen SIP codes, and a PBX trunk with an extension range both ways.
order: 7
routes: [/pstn]
settings: ["pstn.rules.*", "pstn.caller_groups.*", "pstn.extensions.*", "pstn.carriers.*.rates", "pstn.carriers.*.role", "pstn.carriers.*.extensions"]
tags: [rules, least-cost routing, LCR, rate table, failover, SIP code, PBX, extension, time window, caller group, strip, prepend, caller ID, block, route test]
---

The prefix routes on the Routes page cover most sites. Rules go further: they can depend on who calls and when, change the number or caller ID on its way out, block numbers, pick the cheapest carrier, and connect a customer's PBX.

Nothing here changes a site that does not use it. Rules are checked first, then the prefix routes, so every existing route keeps working as it did.

## Concepts

### Rules

A rule has conditions and an action. The first enabled rule whose conditions **all** hold decides the call; later rules and the prefix routes are not looked at.

- **Number:** a prefix with a length range (such as `44`, 8–14 digits), or a pattern. Patterns are written like Asterisk's: digits, `X` (0–9), `Z` (1–9), `N` (2–9), classes such as `[2-4]`, and a trailing `.` for more digits. `1NXXNXXXXXX` is a ten-digit NANP number with a valid area code. The number is the normalised one (international digits, no `+`).
- **Caller:** subscribers by MSISDN, or a **caller group** (named members and MSISDN prefixes). Blank means everyone.
- **Time:** days of the week, a start and an end time, and a time zone. The day is the day the call is made. A start later than the end runs over midnight. A blank zone is the host's.
- **Action route:** the carriers to try, an optional **strip** (leading digits removed) and **prepend** (digits added), and an optional caller ID to send. The carrier's own number format and tech prefix come after strip and prepend.
- **Action block:** the call is refused with a Q.850 cause (21, call rejected, by default).

A rule can never cover an emergency number or a short code, and a rule without a prefix or pattern must require at least 7 digits. The emergency guard and the short codes run before rules anyway.

### Least-cost routing

Each carrier can hold a **rate table**: a price per minute and per call for numbers starting with a prefix. The longest matching prefix applies, and a blank prefix is the carrier's default rate. A rule set to **Cheapest first** orders its carriers by the price of a one-minute call. Carriers with no rate for the number are tried last, and equal prices keep the order you listed. The order is worked out for you when the configuration is deployed; nothing is looked up during a call.

Rates only order carriers and estimate a call's cost. They are not a billing record.

### Failover

A rule tries its next carrier when:

- the carrier **is unreachable or congested**: it did not answer, its keepalive (qualify) failed, or it answered congestion;
- the carrier **is at its channel limit**;
- the carrier answered one of the **SIP codes** you list. The default list is 408, 500, 502, 503 and 504.

A carrier that refuses connections is given up on after the 32-second INVITE timeout, unless its keepalive (qualify) has already marked it unavailable, so turn keepalives on for trunks that sit in a failover list.

A rule never moves on after busy, no answer or a normal clearing, unless you list that code. Converted prefix routes keep exactly what routes always did: unreachable, congested and channel limit, with no extra codes.

### PBX links

A carrier with the role **PBX** is a customer phone system.

- **Phones to the PBX.** The PBX has one or more extension ranges, such as `2xxx` (`x` is any digit). A subscriber who dials a number in a range is sent to the PBX with the digits as dialled. The caller ID the PBX sees is the subscriber's short extension if they have one (Subscriber extensions), otherwise their number.
- **PBX to phones.** The PBX calls a subscriber by MSISDN, by DID, or by the subscriber's short extension. The caller ID the phone shows is the PBX extension (for example `2001`) when the PBX sent one in its range, otherwise the number in the usual international form.
- A PBX reaches subscribers only. It cannot reach a carrier or its own extensions through the gateway.

Ranges must not overlap each other, a short code, an emergency number or a DID, and a subscriber extension must lie outside every range.

## Using the page

1. **Carriers.** In a carrier's dialog, step 4 sets the role and, for a PBX, its ranges. Add rates for any carrier you want ordered by cost.
2. **Rules.** Add a rule, set its conditions and action, and order the rules: the first match wins. **Convert routes to rules** turns the prefix routes into the same rules, placed after your existing rules.
3. **PBX.** Add short extensions for subscribers if the PBX should dial them by a short number.
4. **Test a number** on the Routes, Rules and PBX pages. Give a calling subscriber and a time to try rules that depend on them. The result shows the rule or PBX that matched, the carriers in the order they are tried with an estimated price, the number and caller ID each is sent, and why a call is refused.
5. **Review and deploy.** A change to rules reloads the gateway and leaves the IMS running.

## Problems

- *No rule matches and the call is refused:* nothing matched, and there is never a catch-all. Test the number.
- *A rule never matches:* a rule above it matched first, the caller or time condition does not hold, or the number is not normalised the way you expect. The test shows what was normalised.
- *The cheapest carrier is not tried first:* it has no rate for that prefix, so it sorts last. Add a default rate.
- *A PBX call is refused:* the number is outside every range, or the PBX trunk is disabled.
