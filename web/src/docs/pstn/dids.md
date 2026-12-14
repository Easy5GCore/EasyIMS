---
title: DIDs and caller ID
summary: Mapping the numbers your carriers route to you onto subscribers, and choosing the caller ID each subscriber presents on PSTN calls.
order: 4
routes: [/pstn]
settings: ["pstn.dids.*"]
tags: [DID, DDI, inbound, caller ID, CLI, MSISDN, P-Asserted-Identity, privacy, CLIR, number mapping]
---

A **DID** (direct inward dialling number, called DDI in some countries) is a public phone number a carrier routes to you. EasyIMS maps each DID to the subscriber it rings, and uses the same map to choose the caller ID that subscriber shows when calling out.

## Concepts

### MSISDNs are not DIDs

Every subscriber has an **MSISDN**, the phone number stored with the SIM's identity in the HSS. Inside the IMS the MSISDN is the subscriber's identity: their public identity is `sip:<msisdn>@<domain>` (with `tel:` and `+` forms of the same number beside it), and other subscribers reach them by dialling it.

On a private LTE or 5G network the MSISDNs are often numbers you chose yourself (for example from a test range), not numbers any carrier knows. The numbers the outside world can dial are the DIDs your carrier assigned. So EasyIMS keeps them separate:

- **Inbound:** a DID maps to an MSISDN.
- **Outbound:** the caller ID is the subscriber's DID, so a PSTN callee can call back.

If your MSISDNs *are* your carrier's DIDs, you don't need any mapping. A subscriber whose MSISDN isn't mapped uses the MSISDN itself as their DID.

### Caller identity on SIP trunks

The calling number travels in the `From` header and, between trusted networks, in `P-Asserted-Identity` (PAI, RFC 3325). A caller who withholds their number (CLIR) sends `Privacy: id`. A carrier you trust can be given the real identity marked private (it needs it for lawful intercept, billing and emergency services); an untrusted one must not see it at all.

## How EasyIMS does it

**Calls in.** The gateway normalises the number the carrier sends, then:

1. if it is in the DID list, rings the mapped MSISDN;
2. otherwise treats the number itself as an MSISDN.

It dials `sip:<msisdn>@<domain>` through the I-CSCF, so the HSS finds the subscriber exactly as for an on-net call. The caller's number is passed on as `+<international digits>`. If no subscriber has that MSISDN, the call fails at the HSS lookup. Calls from carriers can only ever reach subscribers.

**Calls out.** The gateway reads the caller's MSISDN from the identity the IMS asserted (which the P-CSCF and S-CSCF took from the authenticated registration, not from anything the phone typed). The caller ID sent to the carrier is then:

1. the subscriber's DID marked **Use as the subscriber's caller ID**, if there is one;
2. otherwise the MSISDN.

It is written in the carrier's number format, and is also sent as `P-Asserted-Identity`. For withheld calls, only carriers marked **Trusted identity** receive the identity, marked private; others get it removed.

The **\*999** short code reads back both: the identity the IMS asserted, then the caller ID carriers would see. Use it to check your mapping.

## DID settings

Under **Numbers** on the [PSTN Breakout](/pstn) page, card **Phone numbers (DIDs)**:

| Setting | What it does | Valid values |
|---|---|---|
| **DID** | The number, in international digits such as `15125550100` | 4 to 15 digits, unique. Any dialled form can be typed; it is stored as digits only |
| **Subscriber MSISDN** | The subscriber it rings | The subscriber's MSISDN. Pick one with **Pick a subscriber**, which searches your subscribers |
| **Use as the subscriber's caller ID** | Makes this DID the subscriber's caller ID on PSTN calls | At most one per subscriber |
| **Note** | Free text for your records (the carrier, the order number) | One line |

Several DIDs may ring one subscriber, for example a local number and a toll-free number. Only one of them can be the caller ID.

A DID can't be an emergency number or a short code.

### Adding many DIDs

**Add several DIDs** takes either:
- **a list:** one number per line, in any dialled form (`+1 512 555 0100`, `5125550100`). Add a comma and an MSISDN to assign a subscriber on the same line;
- **a range:** **First number** and **How many** (up to 1000) consecutive numbers.

**Assign to subscriber (optional)** gives every new DID the same subscriber; lines with their own MSISDN keep it. Unassigned rows can be filled in afterwards.

The subscriber's own page also lists the DIDs that ring them, under **PSTN numbers**, with the one used as caller ID marked and a link to the PSTN Breakout page.

## Best practices

- **Mark one caller-ID DID per subscriber who calls out.** Without one, carriers see the MSISDN. Many carriers reject or rewrite a caller ID that isn't one of your numbers, and some callees block unknown numbers.
- **Don't present numbers you don't own.** Carriers in the USA sign caller IDs (STIR/SHAKEN) based on what you are entitled to use. A caller ID from outside your assigned DIDs gets a low attestation or is blocked.
- **Keep the DID list complete.** A DID the carrier routes to you but that isn't listed is treated as an MSISDN; if no subscriber has it, the caller hears a failure.
- **Use the Note** to record which carrier and order each DID came from. When you port or cancel numbers, you'll know which rows to remove.
- **Mark Trusted identity only for carriers that honour privacy.** Otherwise subscribers who withhold their number would have it shown.
- **Test both directions** after every change: call out and check the callee's display (or dial **\*999**), then call each DID from an outside phone.

## Common mistakes

| Symptom | Cause |
|---|---|
| The callee sees the MSISDN, not the DID | No DID marked as caller ID for that subscriber, or the settings weren't deployed |
| A DID rings nobody | The DID isn't listed and isn't an MSISDN, or it is mapped to an MSISDN with no subscriber |
| The carrier rejects outbound calls with `403` | The caller ID isn't a number the carrier assigned to you; mark the right DID as caller ID |
| "Subscriber … has more than one DID marked as caller ID" when saving | Two rows for the same MSISDN have the caller ID switch on |

## See also

- [Carriers](/docs/pstn/carriers): number format and trusted identity per carrier
- [Numbering and routes](/docs/pstn/numbering-and-routes): how DIDs are normalised
- [Subscribers and the HSS](/docs/ims/subscribers-and-hss): MSISDNs and public identities
- [Short codes](/docs/pstn/short-codes): \*999 reads back your number
