---
title: Emergency calls
summary: EasyIMS does not support emergency calling. How emergency numbers and urn:service:sos are refused with 380 Alternative Service, and how to test with 999.
order: 6
routes: [/pstn]
settings: ["pstn.emergency.*"]
tags: [emergency, 911, 933, 112, 999, sos, urn:service:sos, E-CSCF, PSAP, 380, alternative service, life safety]
---

> [!CAUTION]
> **EasyIMS does not support emergency calling.** Calls to the emergency numbers (911 and 933 by default) and to `urn:service:sos` are refused and never routed to a carrier. Do not deploy EasyIMS where emergency calling is a regulatory requirement, and make sure your users know they must use another phone or network to reach emergency services.

## Concepts

### What IMS emergency calling needs

Emergency calling in IMS (TS 23.167) is a separate chain of functions, not just a route to 911:

- the phone detects an emergency number and sets up an **emergency registration** and an emergency PDN or PDU session, with priority, even without a valid subscription;
- an **E-CSCF** handles the call, with an **LRF** (Location Retrieval Function) that finds the caller's location;
- the call reaches the right **PSAP** (Public Safety Answering Point) with the location attached;
- the packet core gives the emergency bearer priority.

None of that exists in the open-source stack EasyIMS builds on: Kamailio has no E-CSCF or LRF, the Open5GS AMF has no emergency support, and its MME supports only a narrow case. A partial implementation could make operators believe their network is safe for life-critical calls when it is not, so EasyIMS refuses emergency calls clearly instead.

### What the phone does with a refusal

TS 24.229 defines how an IMS network tells a phone "not here": the response `380 Alternative Service` with an XML body of type `application/3gpp-ims+xml` that says `<type>emergency</type>`. A phone that receives it knows to try the emergency call another way, for example over the circuit-switched network of any operator in range, which in most countries must carry emergency calls even for phones without a subscription.

What a given handset does next depends on the handset and the radio environment, so you must test it.

## How EasyIMS does it

![How emergency calls are refused](img/pstn-emergency.svg "The S-CSCF refuses the call with 380; the gateway is a second guard; 999 is answered locally")

1. **The S-CSCF refuses the call.** Before any PSTN handling, its `EMERGENCY` route checks the Request-URI. A `urn:service:sos` URI (any variant), or a number that is one of the emergency numbers after separators are removed (with or without `+`), gets the configured response. With `380`, the 3GPP alternative-service body of type `emergency` is added, with your reason text. The refusal is logged as a warning. The call is never routed anywhere.
2. **The gateway refuses it again.** If an emergency number ever reaches the PSTN gateway, it logs a warning and hangs up with Q.850 cause 21 (call rejected).
3. **Validation keeps it that way.** A route can never match an emergency number, and no short code or DID can be one. Saving is refused if any would. No setting sends an emergency number to a carrier.
4. **999 is a local test.** The default short code `999` stands in for 911 in tests. The gateway answers it, reads the number back and confirms, and it never reaches a carrier. See [Short codes](/docs/pstn/short-codes).

The PSTN Breakout page says this plainly in a notice on its Emergency section, naming the numbers, the response and the test code.

### The setup acknowledgement

The IMS setup wizard doesn't deploy until an administrator acknowledges that there is no emergency calling: the **No emergency calling** box on its Review step must be ticked. EasyIMS stores who acknowledged it and when (shown read-only afterwards in the wizard and in the PSTN Breakout page's emergency notice) and writes an `ims.emergency_ack` record to the [audit log](/audit). The first deployment of a site needs it too, whichever page starts it. It is asked once; if a later version of EasyIMS changes the statement, the wizard asks again.

## Emergency settings

Under **Emergency** on the [PSTN Breakout](/pstn) page, card **Emergency numbers and response**:

| Setting | What it does | Default | Notes |
|---|---|---|---|
| **Emergency numbers** | Numbers refused as emergency calls, besides `urn:service:sos` | `911`, `933` | Digits only. Some US carriers use 933 to test 911 address readback. Add your country's numbers, such as `112` |
| **SIP response** | The response sent to the phone | `380` | One of 380, 403, 404, 488, 500, 503. Only 380 carries the alternative-service body |
| **Reason phrase** | The reason text in the response line and in the body | `Emergency calls are not supported` | 1 to 64 characters, no quotes, `<`, `>`, `&` or `$` |

## Best practices

- **Keep 380.** It is the only response that tells a standards-compliant phone to try another domain. The other codes make the phone show a failure.
- **List every emergency number your users might dial.** Users from other countries dial their home number: add `112` (Europe and GSM phones everywhere), `999` (UK) and `000` (Australia) if they apply. If you add `999`, first change or remove the `999` test short code, because a code can't also be an emergency number.
- **Test on every handset model you deploy.** Dial `911` and watch what the phone does: some fall back to the circuit-switched network, some show an error, some try again over IMS. Record the result.
- **Tell your users.** In writing, on the device if you can, and in your acceptable-use terms.
- **Use 999 for routing tests**, never 911. On a live network a test call to 911 reaches a real PSAP if the phone falls back to another network.

## Common mistakes

| Mistake | Effect |
|---|---|
| Changing the response to 404 or 403 | The phone reports a failure instead of trying another domain |
| Removing 911 from the list | 911 becomes an ordinary number. With the usual routes it is refused as unallocated, without the 380 that sends the phone elsewhere, and validation no longer stops a route from covering it |
| Assuming the 999 test proves emergency calling works | It proves only that EasyIMS handles the number as configured. EasyIMS has no emergency calling |

## See also

- [Short codes](/docs/pstn/short-codes): the `999` test
- [Numbering and routes](/docs/pstn/numbering-and-routes#toll-fraud-prevention): routes can't cover emergency numbers
- [Packet core integration](/docs/ims/packet-core-integration): what the packet core provides
- [Call trace](/docs/operations/call-trace): the refused INVITE and the 380 are in the ladder
