# PSTN integration guide: SIP carriers, DIDs and number routing

This guide connects EasyIMS to the public telephone network through a SIP trunk carrier: calls from
your subscribers to ordinary phone numbers, calls from the outside to your numbers (DIDs), the caller
ID people see, and how emergency numbers are handled.

> [!CAUTION]
> **EasyIMS does not support emergency calling.** Calls to the emergency numbers (911 and 933 by
> default) and to `urn:service:sos` are refused and never reach a carrier. `999` is a local test
> number that EasyIMS answers itself. Read [Emergency numbers](#emergency-numbers) before you put real
> users on the system.

**Status (December 2026):** PSTN calls in and out, the short codes and the `999` test are verified in
the lab with simulated phones and a simulated SIP carrier.

All settings are on the **PSTN Breakout** page of the GUI. The in-app guides under
[web/src/docs/pstn/](../../web/src/docs/pstn/overview.md) describe every field; this guide is the main
path.

## Contents

- [How PSTN breakout works](#how-pstn-breakout-works)
- [Before you start](#before-you-start)
- [Step 1: prove the voice path with short codes](#step-1-prove-the-voice-path-with-short-codes)
- [Step 2: the trunk address and NAT](#step-2-the-trunk-address-and-nat)
- [Step 3: add the carrier](#step-3-add-the-carrier)
- [Step 4: numbering plan and routes](#step-4-numbering-plan-and-routes)
- [Step 5: DIDs to subscribers, and caller ID](#step-5-dids-to-subscribers-and-caller-id)
- [Step 6: review, deploy and test](#step-6-review-deploy-and-test)
- [Emergency numbers](#emergency-numbers)
- [Toll-fraud protection](#toll-fraud-protection)
- [Ports and firewall](#ports-and-firewall)
- [Troubleshooting](#troubleshooting)

## How PSTN breakout works

```mermaid
flowchart LR
  PH["Phone"] --> PC["P-CSCF<br/>+ rtpengine"]
  PC --> SC["S-CSCF<br/>(BGCF role)"]
  SC -->|"not a subscriber,<br/>or a short code"| GW["PSTN gateway<br/>Asterisk 22<br/>127.0.1.4:5060"]
  GW -->|"SIP trunk<br/>port 5080"| CAR["Carrier SBC"]
  CAR -->|"DID call"| GW
  GW -->|"sip:MSISDN@domain"| IC["I-CSCF"]
  IC --> SC
```

| 3GPP function | In EasyIMS |
|---|---|
| BGCF (decides a call leaves the IMS) | The S-CSCF |
| MGCF and IBCF (signalling interworking, the border to the carrier) | The PSTN gateway: one Asterisk 22, working as a back-to-back user agent. It hides IMS headers and internal addresses. |
| Media gateway | The same Asterisk. It transcodes AMR-WB and AMR (phones) to and from G.711 or G.722 (carriers). |

**A call out.** The S-CSCF refuses emergency numbers first, then normalises the number to
international digits without `+` (the form MSISDNs are stored in). Short codes (`*` or `#`) go
straight to the gateway. A subscriber is called as usual. A number the HSS doesn't know comes back
from the I-CSCF as `604`, and only then does the S-CSCF hand the call to the gateway. The gateway
checks emergency numbers again, answers short codes itself, works out the caller ID, then tries the
routes in order: the first enabled route whose prefix and length match takes the call, and its
carriers are tried in order. **No route, no call**: the number is refused as unallocated (the phone
sees `404`). There is no catch-all and no ENUM lookup.

**A call in.** The gateway accepts calls only from the carrier's listed addresses, normalises the
dialled number, looks it up in the DID list, and calls the mapped MSISDN through the I-CSCF. A number
with no DID entry is taken as an MSISDN. Calls from a carrier can reach your subscribers only, never
another carrier.

**Media.** PSTN calls cross two media relays: rtpengine at the P-CSCF, then Asterisk. Toward the
phone the gateway answers with one codec (AMR-WB, AMR, G.722 or G.711, the first the phone offered);
toward the carrier it uses the codecs listed for that carrier. When both legs share a codec nothing is
transcoded.

The full description is in the in-app [PSTN overview](../../web/src/docs/pstn/overview.md).

## Before you start

You need:

- **EasyIMS deployed** and phones registering and calling each other
  ([Open5GS integration](open5gs-integration.md)).
- **From the carrier:**

  | Item | Registration trunk | IP-authenticated trunk |
  |---|---|---|
  | Carrier SIP servers (host names or addresses) | The registrar or proxy | The SBCs, and every address calls may come from |
  | Credentials | Username, password, sometimes an auth username or realm | None |
  | Your public address | Not needed (it may change, or be behind NAT) | A fixed public address, allow-listed by the carrier |
  | Codecs, DTMF, number format | Usually G.711, RFC 4733, E.164 | The same |
  | DIDs | The numbers routed to you | The same |
  | Channels | How many simultaneous calls you bought | The same |

- **A carrier-facing address on the host.** Each trunk binds one host address. It may share the
  P-CSCF's address on another port, or use its own interface or VLAN (recommended).

## Step 1: prove the voice path with short codes

The PSTN gateway runs by default with no carrier, and answers test short codes itself. Use them
before you add a trunk: there is no billing risk.

| Code | What it does | What it proves |
|---|---|---|
| `*999` | Reads back your number as the IMS asserted it, then the caller ID carriers would see | Identity and your DID mapping |
| `*998` | Echo | Two-way audio |
| `*997` | Records 5 seconds, plays them back | Uplink audio on its own |
| `*996` | Reads back the digits you press | DTMF (RFC 4733) |
| `*995` | 1004 Hz tone for 60 seconds | Downlink audio |
| `*994` | Speaking clock | A quick audio check |
| `*993` | Hangs up and calls you back after 30 s | Calls to the phone |
| `*992` | 15 s of ringback before answering | Early media |
| `*991` | 15 s of echo, then reads out jitter and loss | Uplink media quality |
| `999` | Emergency routing test: answered locally, reads the number back; never reaches a carrier | What an emergency-like number does, without calling 911 |

Codes are edited under **Short codes** on the PSTN Breakout page. See
[Short codes](../../web/src/docs/pstn/short-codes.md).

## Step 2: the trunk address and NAT

1. On **Network → Interfaces**, configure the address the trunk will use toward the carrier, if it
   isn't there yet, and confirm the change.
2. If that address is private and the carrier is on the internet, you will set the carrier's **Public
   address** and **Local networks** (step 3) and forward on your NAT device:
   - the trunk's SIP port (5080, or 5081 for TLS);
   - the gateway's RTP range, `32000`–`35999` by default.

Without a public address behind NAT, the gateway advertises its private address in SIP and SDP:
one-way audio, or calls that drop after about 30 seconds.

## Step 3: add the carrier

Open **PSTN Breakout**. With nothing set up yet it starts the **setup wizard** (Gateway, Carrier,
Numbering, Routes, Phone numbers, Short codes and emergency, Review and save); you can run it again
later with **Run setup wizard**. Or open **Carriers** and add one.

The settings that matter most:

| Setting | Default | Notes |
|---|---|---|
| **Display name**, **ID** | | The ID (`carrier-<id>` in the generated configuration) can't change once created. |
| **Registration (username and password)** or **IP authentication** | Registration | How the carrier recognises you. With IP authentication the editor shows the address and port to give the carrier. |
| **Transport** | UDP | TCP or TLS. TLS is required for SRTP. |
| **Local address**, **Local port** | First usable host address, `5080` (`5081` for TLS) | The carrier-facing address. Not loopback, not the P-CSCF's address and port. |
| **Public address**, **Local networks** | Blank | Set them when the local address is behind NAT. |
| **Carrier hosts** | | At least one, `host` or `host:port`. Calls are accepted from them; for registration the first is the registrar unless **Registrar** is set. |
| **Extra source addresses** | None | Every other address (CIDR) the carrier sends calls from. Unlisted sources are dropped by the firewall. |
| **Keepalive interval (s)** | `60` | SIP OPTIONS; `0` turns them off for carriers that don't answer OPTIONS. |
| **Username**, **Password**, **Registrar**, **Auth username**, **Realm**, **Contact user**, **Registration expiry (s)** | expiry `600` | Registration trunks only. The password is write-only and stored encrypted. |
| **Codecs, in preference order** | `ulaw`, `alaw` | Add `g722` for HD voice (AMR-WB to G.722 stays wideband). The gateway has no G.729 transcoder. |
| **DTMF** | RFC 4733 | Match the carrier. |
| **Number format** | E.164 | E.164 (`+15125550100`), international (`15125550100`) or national (`5125550100`), for called number and caller ID. |
| **Tech prefix** | Blank | Digits put in front of the called number only. |
| **Channel limit** | `0` (no limit) | Set it to the channels you bought; when reached, the route tries its next carrier. |
| **SRTP (encrypted media)** | Off | SDES-SRTP; needs TLS. |
| **Trusted identity** | Off | Sends the identity, marked private, on withheld calls. Only for carriers that honour privacy. |

A rejected registration is retried every 300 seconds, other failures every 60 seconds. Every setting
is described in [Carriers](../../web/src/docs/pstn/carriers.md).

### Example

A registration trunk to `sip.carrier.example`, from a private trunk address `198.51.100.31` behind a
NAT whose public address is `203.0.113.10`:

| Setting | Value |
|---|---|
| Display name, ID | `Example Carrier`, `examplecarrier` |
| Recognition | Registration (username and password) |
| Transport, Local address, Local port | UDP, `198.51.100.31`, `5080` |
| Public address, Local networks | `203.0.113.10`, `198.51.100.0/24` |
| Carrier hosts | `sip.carrier.example` |
| Extra source addresses | The carrier's other signalling addresses, from its documentation |
| Username, Password | From the carrier |
| Codecs | `ulaw`, `g722` |
| Number format | E.164 |
| Channel limit | `10` |

## Step 4: numbering plan and routes

### Numbering plan

Under **Numbers → Numbering plan**. The defaults are for the North American Numbering Plan:

| Setting | Default | UK example |
|---|---|---|
| **Country code** | `1` | `44` |
| **National number length** | `10` | `10` |
| **Trunk prefix** | `1` | `0` |
| **International prefix** | `011` | `00` |

EasyIMS normalises every number to international digits without `+` before it decides anything:
`+15125550100`, `15125550100` and `5125550100` all become `15125550100`. The S-CSCF and the gateway
apply the same rules. See [Numbering and routes](../../web/src/docs/pstn/numbering-and-routes.md).

### Routes

Under **Routes**, each route has a **Name**, **Enabled**, a **Prefix** (international digits),
**Min digits** and **Max digits** (the length of the whole normalised number, prefix included), and
the **Carriers** to try in order.

- The first enabled route that matches takes the call. Put specific routes above general ones
  (**Move up**, **Move down**).
- The next carrier is tried only when a carrier can't take the call (unavailable, congested, or at
  its channel limit). Busy, no answer or a rejection go straight back to the caller.
- The setup wizard suggests **NANP: USA, Canada and the Caribbean** (prefix `1`, 11 digits) and,
  only if your plan includes it, **International** (no prefix, 7 to 15 digits).

## Step 5: DIDs to subscribers, and caller ID

Every subscriber has an MSISDN, its identity inside the IMS. On a private network those are often
numbers you chose. The numbers the outside world can dial are the DIDs your carrier assigned, so
EasyIMS maps them:

- **Inbound:** a DID rings the subscriber with the mapped MSISDN.
- **Outbound:** the caller ID is the subscriber's DID marked **Use as the subscriber's caller ID**,
  or else the MSISDN.

If your MSISDNs are your carrier's DIDs, you need no mapping.

Under **Numbers → Phone numbers (DIDs)**:

| Setting | Notes |
|---|---|
| **DID** | International digits, 4 to 15; any dialled form can be typed |
| **Subscriber MSISDN** | **Pick a subscriber** searches your subscribers |
| **Use as the subscriber's caller ID** | At most one per subscriber |
| **Note** | For your records, such as the carrier and order number |

**Add several DIDs** takes a list (one per line, optionally `,MSISDN`) or a range (**First number**
and **How many**, up to 1000). A subscriber's page lists the DIDs that ring it under **PSTN
numbers**.

Example: DID `15125550100` → subscriber MSISDN `15550001001`, used as its caller ID. A call from the
PSTN to `+1 512 555 0100` rings that subscriber; a call from it shows `+15125550100` to the callee.

Don't present numbers you don't own: carriers in the USA sign caller IDs (STIR/SHAKEN) based on the
numbers you are entitled to use. See [DIDs](../../web/src/docs/pstn/dids.md).

## Step 6: review, deploy and test

PSTN settings are part of the IMS site: saved to the site draft, reviewed, then deployed. The page's
**Review** shows the files that change and the **Services** table; **Deploy** applies them.

- A change that touches only the gateway **reloads** it: calls in progress continue.
- A change to the gateway's modules, RTP ports or service files **restarts** it, which drops PSTN
  calls in progress.
- Asterisk has no offline configuration checker. EasyIMS validates every setting before it saves, but
  an edit to the gateway's files in Advanced mode is only checked when Asterisk loads it.

Then test, in this order:

1. **Test a number** (on the Overview and Routes sections) shows what the saved settings would do
   with any number: short code, emergency refused, the route and each carrier with the exact number it
   would receive, or refused with no route. Try every form your users dial.
2. **Overview** shows the carrier's **Registration** and **Reachability** (from the OPTIONS
   keepalives).
3. **A call out** to a mobile phone you have. Check the caller ID it shows, or dial `*999` first.
4. **A call in** to each DID from an outside phone.
5. Watch it in **SIP trace** with **PSTN GW** selected: both gateway legs and the carrier appear in
   the ladder.

The Grafana dashboard **IMS: PSTN breakout** shows calls, channels and trunk state over time.

## Emergency numbers

EasyIMS has no emergency calling: no E-CSCF, no location retrieval, no PSAP routing, and neither
Kamailio nor the Open5GS AMF provides them. Instead of a partial implementation it refuses emergency
calls clearly, so that a standards-compliant phone tries another way.

```mermaid
flowchart TD
  A["Phone dials"] --> B{"S-CSCF: urn:service:sos,<br/>or an emergency number?"}
  B -->|"yes"| C["Refused: 380 Alternative Service<br/>with the 3GPP emergency body.<br/>Never routed."]
  B -->|"no"| D{"Gateway: emergency number?"}
  D -->|"yes"| E["Hung up, Q.850 cause 21"]
  D -->|"no"| F{"Short code, for example 999?"}
  F -->|"yes"| G["Answered by the gateway.<br/>999: reads the number back, confirms.<br/>Never reaches a carrier."]
  F -->|"no"| H["Routes and carriers"]
```

1. **The S-CSCF refuses the call.** A `urn:service:sos` URI, or a number that is one of the emergency
   numbers (with or without `+`, separators removed), gets the configured response: by default
   `380 Alternative Service` with an `application/3gpp-ims+xml` body of type `emergency`, which tells
   the phone to try the call elsewhere (for example over another operator's circuit-switched network).
2. **The gateway refuses it again** if one ever reaches it (Q.850 cause 21).
3. **Validation keeps it that way.** No route can match an emergency number, and no short code or DID
   can be one; saving is refused if one would.
4. **`999` is a local test.** The default short code `999` stands in for 911: the gateway answers it,
   reads the number back and confirms. It never reaches a carrier.

What the handset does after a `380` depends on the handset and the radio environment: test every
model you deploy. Emergency calls can't complete over Wi-Fi calling either.

**The deploy acknowledgement.** The IMS setup wizard doesn't deploy until an administrator ticks
**No emergency calling** on its Review step. EasyIMS records who and when, shows it on the PSTN
Breakout page's emergency notice, and writes an `ims.emergency_ack` audit record. If a later
version changes the statement, it asks again.

**Settings** (PSTN Breakout → **Emergency** → **Emergency numbers and response**):

| Setting | Default | Notes |
|---|---|---|
| **Emergency numbers** | `911`, `933` | Add your country's numbers, such as `112`. To add `999`, first change or remove the `999` test short code. |
| **SIP response** | `380` | 380, 403, 404, 488, 500 or 503. Only 380 carries the alternative-service body; keep it. |
| **Reason phrase** | `Emergency calls are not supported` | |

> [!WARNING]
> `999` is the emergency number in the UK and several other countries. A handset that considers
> itself in one of them may treat `999` as an emergency call and start its own emergency procedure.
> Test it on your handsets, and change or disable the test code if your phones or users come from
> such a country. Never test with 911: a phone that falls back to another network reaches a real
> PSAP.

Details: [Emergency calls](../../web/src/docs/pstn/emergency.md),
[ADR-0020](../decisions/0020-emergency-calls-unsupported.md).

## Toll-fraud protection

Toll fraud (calls to premium-rate or far-away numbers through a stolen account or an open trunk) is
the main financial risk of a PSTN connection. EasyIMS closes the common holes by design:

- **No catch-all route.** A route without a prefix must require at least 7 digits.
- **Routes can't cover emergency numbers or short codes.**
- **Carrier calls can't go back out.** A carrier, or someone spoofing one, can't use the gateway to
  call a third party.
- **Only the IMS places outbound calls.** The gateway's IMS side listens on loopback and accepts calls
  only from the S-CSCF and I-CSCF: every outbound call comes from an authenticated subscriber.
- **The trunk port is firewalled** to the carrier's addresses.
- **No routes exist until you add them.**

What you should add: only the routes you need (a route per country rather than the international
catch-most), a **Channel limit** on every carrier, a watch on the NANP Caribbean area codes (billed as
international), and a regular look at `/var/log/asterisk/cdr-csv` and the PSTN dashboard.

## Ports and firewall

| Port | Protocol | Address | Open to |
|---|---|---|---|
| 5080 (5081 for TLS), per carrier | UDP, TCP or TLS | The carrier's **Local address** | That carrier's hosts and extra source addresses only (the `@carriers` set) |
| 32000–35999 | UDP | Each trunk's local address | Any source: carriers' media servers are rarely listed; Asterisk's strict RTP handling protects them |
| 5060 | SIP | `127.0.1.4` (the gateway's IMS side) | Loopback only |

Carrier host names are resolved when the firewall is rebuilt (an IMS deployment, a network change or
a firewall refresh); a name that doesn't resolve is left out. Prefer the carrier's static addresses.
See [Firewall](../../web/src/docs/network/firewall.md).

## Troubleshooting

Start a **SIP trace** with **PSTN GW** selected, and check the carrier's status on the PSTN Breakout
**Overview**.

| Symptom | Likely cause | Fix |
|---|---|---|
| Registration **Rejected** | Wrong username, password or auth username; a realm the carrier doesn't use; wrong registrar | Correct them; the retry comes within 5 minutes |
| Registered, but inbound calls never arrive | The carrier sends from an address not in **Carrier hosts** or **Extra source addresses** (the firewall drops it), or NAT doesn't forward the trunk port | Add the address; check the NAT; look for drops in **Logs** with the **Firewall** function |
| `404` from the gateway on a call out | No route matched the normalised number | **Test a number**; fix the route's prefix and lengths (they count the whole number) |
| `503` from the gateway | A route matched but no carrier could take the call (disabled, unregistered, unreachable, at its channel limit) | Carrier status on the Overview |
| `401` or `407` loops from the carrier | Wrong trunk credentials | Username, password, auth username |
| `403` from the carrier | IP trunk: your public address isn't allow-listed. Otherwise: the caller ID isn't one of your numbers, or the destination isn't in your plan | Allow-list; mark the right DID as caller ID |
| `404` or `484` from the carrier | Number format the carrier doesn't accept | Try E.164, then international, then national |
| One-way audio, or calls drop after about 30 seconds | No **Public address** behind NAT; RTP range not forwarded | Step 2 |
| A DID rings nobody (`604` from the I-CSCF on the ladder) | The DID isn't listed and isn't any subscriber's MSISDN | Add the DID mapping |
| The callee sees the MSISDN, not the DID | No DID marked as caller ID, or not deployed | Mark it; deploy |
| Calls fail during codec negotiation with AMR-only phones | **AMR transcoding** was turned off | Turn it back on (**Gateway** section) |
| `380` from the S-CSCF for 911 or 933 | Emergency calls are refused by design | See [Emergency numbers](#emergency-numbers) |

More in [Troubleshooting: PSTN calls fail](../../web/src/docs/operations/troubleshooting.md).

> [!CAUTION]
> AMR and AMR-WB are covered by patents. Check your position on them before commercial use.
> Turning **AMR transcoding** off stops the gateway loading the AMR codec.

## See also

- In-app guides: [PSTN overview](../../web/src/docs/pstn/overview.md),
  [Carriers](../../web/src/docs/pstn/carriers.md),
  [Numbering and routes](../../web/src/docs/pstn/numbering-and-routes.md),
  [DIDs](../../web/src/docs/pstn/dids.md), [Short codes](../../web/src/docs/pstn/short-codes.md),
  [Emergency calls](../../web/src/docs/pstn/emergency.md)
- Decisions: [ADR-0025 Asterisk gateway](../decisions/0025-pstn-asterisk-gateway.md),
  [ADR-0020 emergency calls](../decisions/0020-emergency-calls-unsupported.md)
