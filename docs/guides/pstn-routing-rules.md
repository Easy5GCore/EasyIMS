# PSTN routing rules, least-cost routing and PBX links

This guide extends the [PSTN integration guide](pstn-integration.md). It assumes a carrier already
works and the prefix routes carry your calls. Everything here is optional and off until you add it:
a site that uses none of it behaves exactly as before. The design is
[ADR-0035](../decisions/0035-pstn-routing-rules-lcr-pbx.md); the in-app page is
[web/src/docs/pstn/rules-and-pbx.md](../../web/src/docs/pstn/rules-and-pbx.md).

## Contents

- [How a call is routed](#how-a-call-is-routed)
- [Add a rule](#add-a-rule)
- [Order carriers by cost](#order-carriers-by-cost)
- [Choose when to fail over](#choose-when-to-fail-over)
- [Connect a PBX](#connect-a-pbx)
- [Test before you deploy](#test-before-you-deploy)
- [Moving prefix routes to rules](#moving-prefix-routes-to-rules)

## How a call is routed

A subscriber dials a number. The S-CSCF hands anything it cannot place to the PSTN gateway, which
checks, in this order, and stops at the first that applies:

1. the emergency guard (never routed);
2. short codes (`*998`, `999`, ...);
3. PBX extension ranges;
4. your rules, top to bottom;
5. the prefix routes;
6. nothing matched: the call is refused as unallocated. There is no catch-all.

## Add a rule

PSTN, **Rules**, **Add rule**.

- **Match** by prefix and length, or by a pattern such as `1NXXNXXXXXX`. Limit it to some callers
  (MSISDNs or a caller group) and to a time window (days, hours, a time zone).
- **Route** to carriers, optionally stripping leading digits, prepending digits and sending a
  different caller ID. Or **block** the call with a cause.

Examples:

| Goal | Rule |
|---|---|
| Block premium numbers | prefix `1900`, 11 digits, action block |
| Sales team calls out through one carrier with the office number as caller ID | caller group Sales, prefix `1`, carrier A, caller ID the office number |
| Business hours via carrier A, nights via carrier B | two rules on the same prefix: the first with Mon-Fri 08:00-17:59, the second without a window |
| A carrier that wants a leading `0` on UK numbers | prefix `44`, carrier A, prepend `0` after strip 2 (strip and prepend work on the international digits, before the carrier's own format) |

## Order carriers by cost

On each carrier, dialog step 4, add **rates**: a prefix, a price per minute and a price per call. The
longest matching prefix wins; a blank prefix is the default for that carrier. On a rule, set the
carrier order to **Cheapest first**. A carrier with no rate for the number goes last. The estimate in
the route test uses the same tables; they are not a billing record.

## Choose when to fail over

In a rule, **Try the next carrier when** lists the conditions: the carrier is unreachable or
congested, it is at its channel limit, or it answered one of the SIP codes you list (default 408, 500,
502, 503, 504). Busy, no answer and normal clearing never move on.

## Connect a PBX

1. Carriers, add a carrier for the PBX: its address, port and authentication, as for a carrier. Most
   PBXs identify by source address, so use IP authentication.
2. In step 4 set the role to **PBX** and list its extension ranges, such as `2xxx` (2000-2999).
3. On the PBX, point a SIP trunk at the gateway's trunk address and port (the same one carriers
   use) and let it send calls for subscribers there: by MSISDN, by DID, or by a short extension.
4. PBX page: give subscribers short extensions if the PBX should dial them by a short number.
5. Deploy.

Phones then dial the extension and reach the PBX. The PBX sees the subscriber's short extension, or
their number, as caller ID. Calls from the PBX reach the phone with the PBX extension as caller ID.
A PBX can reach subscribers only: not carriers, and not its own range.

Keep extension ranges clear of short codes, emergency numbers, DIDs and subscribers' MSISDNs.
Settings that overlap are refused when you save.

## Test before you deploy

On the Routes, Rules or PBX page, **Test a number**. Enter the number, optionally the calling
subscriber, a time and a length. The result names the rule, lists the carriers in order with the
number and caller ID each is sent and an estimated price, and shows the number after strip and
prepend. It tests the **saved** settings.

## Moving prefix routes to rules

Not required. If you want one list, **Convert routes to rules** on the Rules page adds a rule for each
prefix route after your existing rules and empties the route list; the carriers, order and failover
behaviour are the same. You can save without deploying and review the change first.
