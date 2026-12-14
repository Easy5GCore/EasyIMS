# ADR-0035: PSTN routing rules, least-cost routing and PBX links

- **Status:** Accepted (phase 7 plan, 2026-12-14). Built and tested 2026-12-14 in the dev lab against simulated carriers and a simulated PBX (SIPp); results in [test-strategy](../implementation/test-strategy.md). Not tested with a real trunk or PBX
- **Date:** 2026-12-14
- **Deciders:** project owner, architect
- **Plan:** [phase-7-plan.md](../implementation/phase-7-plan.md) T3
- **Amends:** [ADR-0025](0025-pstn-asterisk-gateway.md) (carriers, routes and the dialplan); the gateway, the S-CSCF as BGCF, the emergency guard and the toll-fraud rules are unchanged

## Context

ADR-0025 gave the gateway prefix routes: a prefix and a length range pick an ordered list of carriers, and the next carrier is tried only when one is unavailable or congested. Operators asked for more: different handling by caller or time of day, number manipulation (strip, prepend, caller ID), blocking, cheapest-carrier ordering, failover on named SIP responses, and a way to connect a customer's PBX so that phones and PBX extensions can call each other.

Asterisk 22 stays the only trunk terminator, and the S-CSCF still sends numbers the HSS does not know, and short codes, to dispatcher set 1. Nothing here needs a change in the CSCFs.

## Decision

1. **Rules beside routes.** `pstn.rules` is an ordered list. The dialplan checks, in `easyims-routes`, PBX extension ranges, then the enabled rules in order, then the legacy prefix routes. The first match decides. **A site with no rules, PBX trunks, rates or subscriber extensions renders byte-identical gateway files**; a golden-file test enforces it, so an upgrade changes nothing for an existing site. Routes are never rewritten: the GUI's "convert routes to rules" button builds the equivalent rules (a unit test checks both give the same carriers) and is the owner's choice.
2. **Conditions.** A rule matches the normalised dialled number by prefix and length, or by an Asterisk-style pattern (`X`, `Z`, `N`, classes, trailing `.`) compiled to an anchored regular expression used by Go (the route test) and by `REGEX()` (the dialplan). The caller is matched by MSISDN or by a named **caller group** (members and MSISDN prefixes) defined in the same settings, so a rule never depends on data that changes without a render. A **time window** (days, from, to, time zone, over midnight allowed) renders as `GotoIfTime`.
3. **Actions.** *Route*: strip leading digits, prepend digits, set the caller ID, then the carrier list. *Block*: hang up with a Q.850 cause (21 by default). Strip and prepend apply to the normalised digits; the carrier's egress format and tech prefix come after. A rule never covers an emergency number or short code (validated), and a route rule without a prefix or pattern needs at least 7 digits.
4. **Least-cost order.** A carrier has a rate table (prefix, price per minute, price per call; longest prefix wins; blank prefix is the default). A rule with order `cost` sorts its carriers by the price of a one-minute call, unrated carriers last, ties in listed order. The order depends only on the longest rate prefix the number starts with, so the generator emits one bucket per distinct rate prefix (longest first, buckets whose order equals their parent's omitted) and the dialplan picks the bucket with `REGEX`. No rate lookup happens during a call. Rates order and estimate; they are not billing.
5. **Failover.** Per rule: carrier unreachable or congested (`CHANUNAVAIL` or `CONGESTION`, which is what no answer, a failed qualify and a 503 become), carrier at its channel limit (the carrier subroutine sets `LIMIT=1`), and a list of final SIP responses (default 408, 500, 502, 503, 504) read from the failed channel with `HANGUPCAUSE(<channel>,tech)`. Between carriers the rule calls `easyims-failover`, which returns 1 to try the next. Busy, no answer and normal clearing never fail over. A converted legacy route keeps exactly the legacy behaviour (unreachable, congestion, limit, no codes).
6. **PBX trunk.** A carrier has a `role`, `carrier` (default) or `pbx`. A PBX has extension ranges (`2xxx`). Calls from phones to a number in a range go to the PBX with the digits unchanged and the caller ID of the subscriber's **short extension** if one is set in `pstn.extensions`, else the MSISDN formatted for the trunk. Calls from the PBX use `from-carrier-<id>`, which maps a short extension or a DID to the subscriber, else normalises the number as for any carrier, and refuses numbers in the PBX's own ranges (loop guard). The caller ID the phone sees is the PBX extension when it lies in the PBX's ranges, else the normalised number with `+`. PBX contexts reach subscribers only, never a carrier or another PBX. Validation keeps ranges, short extensions, DIDs, short codes and emergency numbers apart.
7. **Route test.** `POST /pstn/test` also takes the caller, a time and a call length. It returns the matched rule (or PBX), the carriers in order with the number and caller ID each is sent, the rate that applied and an estimated price, and the number after strip and prepend. It works on the saved settings and shares the matching code with the validator.
8. **Operation.** Settings are in the existing `pstn` section of the site, GUI pages Rules and PBX beside Routes, and the carrier dialog's step 4. The gateway's `extensions.conf` changes only, so a deployment reloads Asterisk and leaves the IMS running. No new module is loaded (`func_hangupcause` is already). Permissions are the existing `config.read` and `config.write`.

## Consequences

- Existing sites, saved settings and API clients keep working; new JSON fields are optional.
- The dialplan grows with the number of rate prefixes in cost-ordered rules (one bucket each). Large rate decks (thousands of prefixes) would be better as a database table; that is not built.
- Failover on a SIP code depends on Asterisk reporting the carrier's response as the channel's technology cause. It is verified for 503, an unreachable carrier and a failed keepalive in the dev lab; other codes are the same mechanism. Asterisk gives the cause as text (`SIP 503 Service Unavailable`), so the dialplan matches `^SIP (codes)`. A carrier that refuses connections is only given up on after the 32 s INVITE timeout unless its keepalive (qualify) already marked it unavailable, so keepalives are advised on trunks used in a failover list.
- A PBX is identified by source address like a carrier, so two PBX or carrier trunks should not share an address.
- Time windows use the host's tz database; an unknown zone fails validation.

## Not in this decision

Inbound call routing rules by DID (the DID map stays), PBX registration to EasyIMS (the PBX trunk is IP-authenticated or EasyIMS registers to it, as for carriers), billing from rates, and rate-deck import.
