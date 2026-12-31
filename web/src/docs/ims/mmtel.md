---
title: MMTel supplementary services and Ut
summary: Call forwarding, barring, caller ID and Do Not Disturb through the built-in telephony application server, and the Ut (XCAP) interface phones use to change them.
order: 8
routes: [/mmtel, /subscribers/$imsi]
settings: ["define:MMTEL_URL", "define:DECISION_TIMEOUT_MS", "define:WITH_CONFERENCE", "define:CONF_DOMAIN", "define:CONF_FOCUS", "define:CONF_IP", "define:CONF_EVENTS", "define:SCSCF_URI", "define:SCSCF_ORIG", "define:ANN_URI"]
tags: [mmtel, validity, time zone, unsupported conditions, tas, application server, isc, ifc, supplementary services, call forwarding, cdiv, cfu, cfb, cfnr, cfnrc, cfnl, barring, icb, ocb, baic, baoc, boic, acr, oip, oir, clir, clip, tip, tir, colr, call waiting, dnd, do not disturb, ut, xcap, simservs, easyims-mmtel, kamailio-tas, history-info, conference, three-way calling, conf, isfocus, refer, replaces, conference factory, asterisk-conference, ari, feature codes, star codes, vertical service codes, "*72", "*73", "*67", "*82", "*78", "*77", announcement, spoken confirmation, prompts, recordings, X-EasyIMS-Prompt]
---

VoLTE phones expect the network to provide the services a mobile network always had: call
forwarding, call barring, hiding or showing the caller's number, call waiting. In IMS they are the
**MMTel supplementary services**, carried out by a telephony application server (TAS) and changed
from the phone's settings menu over the **Ut** interface. EasyIMS has its own TAS and Ut server
(ADR-0029).

## Concepts

### The TAS and ISC

An application server sits beside the S-CSCF, not in front of it. The subscriber's **initial filter
criteria** (iFC, see [Subscribers and the HSS](/docs/ims/subscribers-and-hss#service-profile-and-filter-criteria))
tell the S-CSCF which requests to send to it over **ISC**, the S-CSCF's SIP interface to application
servers. The TAS works as a proxy: it may change the request (a new destination for a forwarded
call, an anonymous caller) or refuse it, and sends it back to the S-CSCF, which carries on.

The `P-Served-User` header tells the TAS whose services apply and on which leg:

- **originating** (`sescase=orig`): the caller's services: outgoing barring and caller ID
  restriction;
- **terminating** (`sescase=term`): the called party's: forwarding, incoming barring, Do Not
  Disturb, caller ID presentation. `regstate` says whether the called party is registered.

### The services

| Service | Spec | What it does |
|---|---|---|
| Communication diversion (CDIV) | TS 24.604 | Forwarding: always (CFU), when busy (CFB), no answer (CFNRy), not reachable (CFNRc), not registered (CFNL). |
| Incoming barring (ICB) | TS 24.611 | Refuses all incoming calls (BAIC), or only anonymous ones (anonymous call rejection, ACR, 433). |
| Outgoing barring (OCB) | TS 24.611 | Refuses all outgoing calls (BAOC), international calls (BOIC), or international calls except to the home country (BOIC-exHC). |
| OIP / OIR | TS 24.607 | Showing the caller's number to the called party, and the caller hiding it (CLIP/CLIR in GSM terms). |
| TIP / TIR | TS 24.608 | Showing the answering party's number to the caller, and the answering party hiding it (COLP/COLR). |
| Communication waiting | TS 24.615 | A second call while in a call. The phone does this itself; the network only stores the setting. |
| Do Not Disturb | EasyIMS | Refuses every incoming call. Not a 3GPP service, so phones cannot change it. |

### Ut and simservs

Each subscriber's settings are one XML document, **simservs** (TS 24.623), which the phone reads
and changes over HTTP with **XCAP** (RFC 4825). When the user opens *Call forwarding* in the phone's
settings, the phone fetches the part it needs (for example
`/simservs.ngn.etsi.org/users/sip:+15125550100@…/simservs.xml/~~/simservs/communication-diversion`)
and writes back the changed rule. The phone finds the server by name: `xcap.<IMS domain>` in the
3GPP default form `xcap.ims.mnc<MNC>.mcc<MCC>.pub.3gppnetwork.org` (TS 23.003), unless the operator
configured another name on the phone.

The phone's carrier settings also choose the APN it sends Ut over: the IMS APN, the internet APN,
or a separate **xcap** APN. iPhones and many carrier profiles use the separate xcap APN. If the packet
core doesn't have that APN, the phone can't reach Ut at all (see
[Ut over an xcap APN](#ut-over-an-xcap-apn)).

## How EasyIMS does it

![MMTel in EasyIMS](img/ims-mmtel.svg "The S-CSCF sends registrations and calls to the TAS over ISC; easyims-mmtel decides per call and serves Ut to phones; conferences and spoken confirmations go to the Asterisk conference focus, PSTN numbers to the PSTN gateway; settings are in the mmtel database.")

Two services run on the appliance when MMTel is on:

| Service | Does | Listens on (defaults) |
|---|---|---|
| `kamailio-tas` | The TAS: SIP from the S-CSCF, carries out each decision (forwarding, rejects, identity changes) | `127.0.1.6:5060` (`tas.<IMS domain>`), metrics on `127.0.0.1:9165` |
| `easyims-mmtel` | The service logic, the subscribers' simservs documents, and Ut for phones | Control API on `127.0.0.1:9166`; Ut on the P-CSCF address, port 80 |

The settings live in their own MariaDB database (`mmtel`). Every change, from the phone, the GUI or
provisioning, is kept as a version (the last 50 per subscriber).

**Filter criteria.** Turning MMTel on adds three iFCs to every subscriber's default service profile,
all to `sip:tas.<IMS domain>` (Conferences adds a fourth; SMS over IMS uses priorities 10 and 20, so
both run side by side):

| Priority | Matches | Why |
|---|---|---|
| 30 | REGISTER, with the phone's REGISTER included | Third-party registration: the TAS learns the address each phone registered from, which lets the phone use Ut from it. |
| 40 | INVITE, originating | The caller's services. |
| 45 | SUBSCRIBE and REFER to the conference factory or a conference URI (Conferences on) | The conference focus. |
| 50 | INVITE, terminating (registered or not) | The called party's services. |

All three use *session continued* default handling: if the TAS does not answer, calls continue
without supplementary services rather than fail. The S-CSCF keeps the iFCs it got with a
registration, so a deploy that changes them restarts it: it tells the registered phones their
registration was *deactivated*, and phones that follow TS 24.229 register again at once and get the
new iFCs (see [SMS over IMS](/docs/ims/sms-over-ims#settings)).

**A call through the TAS.** For each initial INVITE the TAS asks `easyims-mmtel` for a decision
(within 800 ms by default; without one the call continues untouched) and carries it out:

- **refused** (barring, anonymous rejection, Do Not Disturb): 603, 433 or the Do Not Disturb
  response, with a `Reason` header naming the service;
- **forwarded now** (always, not registered): the target becomes the new request URI, a
  `History-Info` entry records the diversion with its cause (RFC 7044, RFC 4458), and the S-CSCF
  routes the call there as a call from the forwarding subscriber;
- **forwarding armed** (busy, no answer, not reachable): the call rings normally; the TAS shortens
  the ringing time to the subscriber's no-reply time, and if the phone answers busy (486), does not
  answer in time or cannot be reached, it sends the call to that rule's target instead;
- **identity**: an anonymous `From` and no `P-Asserted-Identity` when the caller hides the number or
  the called party does not see numbers, `Privacy: id` on the answer for TIR.

A forwarded call is never barred again on its way out (the caller did not dial the new target), a
call is forwarded at most 5 times by default (then it stops at the last party), and emergency numbers pass
the TAS untouched.

**New subscribers** get a document when they are added in EasyIMS: every service, all off, with
the network's defaults for caller ID, call waiting and the no-reply time. Existing subscribers get
one on their phone's first Ut request, or with *Give every subscriber the default services* on the
MMTel page.

**Who may use Ut.** A Ut request names a subscriber (in the path and in
`X-3GPP-Intended-Identity`). `easyims-mmtel` lets it act for that subscriber when:

1. **Registered address** (on by default): the request comes from an address that subscriber's
   phone registered to IMS from. This is the usual case for phones that use Ut over the IMS APN.
2. **Ut password** (on by default): HTTP Digest with the password set on the subscriber's
   *Supplementary services* section. For phones that use Ut over the internet APN, whose address the
   IMS does not know. The user name is the IMSI or MSISDN, as the phone sends it. Phones that
   present themselves as GBA clients (user agent `3gpp-gba`, for example iPhones) don't answer a
   password challenge.
3. **Trusted UE pools** (off): any request from the listed prefixes. For labs only: anyone on those
   pools can change anyone's forwarding. In a lab, this is the only method that works for GBA-only
   phones on a separate xcap APN.

Otherwise it gets 403 (or a password challenge, when the subscriber has a password). 3GPP's own
method, GBA (TS 33.222), needs a BSF and the SIM's GBA keys and is not supported.

### Ut over an xcap APN

Phones that send Ut over a separate xcap APN ask the packet core for that APN when the user opens
*Call forwarding* or *Call waiting*. Without it in the core:

- the settings screen spins, then shows the settings as unavailable or fails to save;
- an iPhone may drop off the network for a while, because it goes looking for a 2G/3G network to
  change the setting there;
- the core logs a refused APN, for example `Invalid APN[xcap]` in Open5GS's MME, or
  `DNN "xcap" Not Supported OR Not Subscribed` in its AMF. No Ut request reaches EasyIMS.

What the core needs, beside the `ims` APN:

| Where | What |
|---|---|
| Each voice subscriber | An `xcap` session in the same slice as `ims` (IPv4, QCI/5QI 9, like `internet`). |
| SMF and UPF | Their own address pool for `dnn: xcap`. If the SMF lists DNNs per slice under `info`, add `xcap` beside `ims`. |
| DNS on that APN | The DNS servers the SMF hands out must resolve the XCAP name to the Ut address. If the IMS zone is delegated or forwarded to EasyIMS, it already does. |
| Routing | The xcap pool routed to EasyIMS without NAT, like the IMS pool. Add it on EasyIMS as a UE pool route too ([UE pool routing](/docs/ims/packet-core-integration#ue-pool-routing)), so the replies go back to the core. |

The xcap pool's addresses aren't the ones the phones register to IMS from, so the **Registered
address** check can't match them. Use **Ut password** for phones that answer Digest, or, in a lab,
**Trusted UE pools** with the xcap pool.

> [!NOTE]
> Open5GS's MME and AMF keep a copy of each subscriber's profile while the phone stays attached.
> If the phone re-attaches quickly (airplane mode on and off), the MME can reuse that copy, and the
> new `xcap` session stays refused. Restart the MME and AMF once after adding it, so every phone
> attaches with the new profile. Open5GS without a MongoDB replica set doesn't push profile changes
> to them.

## The MMTel page

<!-- verify: web/src/routes/mmtel.tsx sections and defaults (internal/ims/mmtel.go DefaultMMTel) -->

The page edits the MMTel part of the IMS site. Save keeps a draft; **Deploy** reviews and applies
it like the other site pages. A change to MMTel alone restarts only `kamailio-tas` and
`easyims-mmtel`; turning MMTel on or off also changes DNS and every subscriber's filter criteria.

### Overview

| Option | Default | What it does |
|---|---|---|
| MMTel application server | off | Runs the TAS and `easyims-mmtel` and adds the iFCs. Needs the IMS setup's external application server address to be empty. |

Once deployed, the overview shows live counts (subscribers with services, phones registered for Ut,
decisions, decision errors, Ut requests and refusals, active forwarding and Do Not Disturb) and the
**Give every subscriber the default services** button.

### Services

| Option | Default | What it does |
|---|---|---|
| Call forwarding, incoming barring, outgoing barring, caller ID restriction, caller ID presentation, connected number | all on | A service switched off is ignored for every subscriber; their settings are kept. |
| Most forwards per call | 5 (1 to 10) | Stops forwarding loops: a call already forwarded this often is not forwarded again. |
| Not registered counts as not reachable | on | A *not reachable* rule also forwards calls to a phone that is not registered, when the subscriber has no *not registered* rule. Many phones only offer *not reachable*. |
| Tell the caller (181) | on | Sends `181 Call Is Being Forwarded` when the rule asks for it. |
| Add a Diversion header | off | Adds an RFC 5806 `Diversion` header next to `History-Info`, for carriers and voicemail systems that only read that. |
| Numbers only | off | Forwarding targets must be telephone numbers, not SIP addresses. |
| Numbers calls may never be forwarded to | none | Besides the emergency numbers of PSTN → Numbers, which are always refused as targets. |
| Time zone | UTC | Reads the times of a rule's validity (`cp:validity`) that carry no zone of their own. An IANA name such as `Europe/Berlin`. A time with an offset or `Z` is exact whatever this says. |
| Treat unknown barring conditions as a match | off | See [Rule conditions](#rule-conditions-the-network-cannot-evaluate). |
| Do Not Disturb response | 486 Busy Here | What callers of a subscriber in Do Not Disturb get. With 486 the subscriber's busy forwarding applies; 480 or 603 refuse the call outright. |

### New subscribers

| Option | Default | What it does |
|---|---|---|
| No-reply time | 20 s (5 to 180) | How long the phone rings before forwarding on no answer. |
| Own number on outgoing calls | shown | Caller ID restriction's starting value. |
| Show callers' numbers (OIP), show the answering party's number (TIP), call waiting | on | The starting values. |

These apply only when a subscriber's document is created; existing subscribers keep theirs.

### Ut (phone settings)

| Option | Default | What it does |
|---|---|---|
| Ut (XCAP) for phones | off | Serves Ut. Off, the services still work and are managed in EasyIMS only. |
| Address | the P-CSCF's | Where Ut listens. Phones must reach it from the APN they use for Ut. Also on the [Service addresses](/docs/network/service-addresses) page. |
| HTTP port | 80 | Phones use 80 unless configured otherwise. Must differ from the P-CSCF's SIP port on a shared address. |
| Requests a minute per phone | 120 | Above this a phone gets 429 for a while. |
| Also serve HTTPS | off, port 443 | With a self-signed certificate created on first start for the XCAP names. |
| How phones prove who they are | registered address, Ut password | See above. At least one is needed; trusted pools need at least one prefix. |
| Accept phones' non-standard requests | on | Tolerates missing namespace prefixes, a missing `simservs` step and an `XCAP.3gpp.org` path prefix, which some phones send. |
| Create settings on first request | on | A subscriber the HSS knows gets the default document when its phone first asks, instead of 404, which some phones read as "not supported". |
| Store conditions this network cannot evaluate | off | A phone that saves a rule with a `cp:sphere`, `presence-status`, `ocp:external-list` or `ocp:other-identity` condition gets `409` (`constraint-failure`, "condition not supported by this network"). On, the rule is stored instead. See [Rule conditions](#rule-conditions-the-network-cannot-evaluate). |

With Ut on, DNS answers `xcap.<IMS domain>` and the 3GPP default name with the Ut address, and the
firewall opens the Ut ports to the UE pools.

### Rule conditions the network cannot evaluate

A forwarding or barring rule can carry conditions besides the call event. The TAS evaluates these:
busy, no answer, not reachable, not registered, anonymous caller, media (audio or video),
international, international except the home country, diverted call, rule deactivated, and, since
this release, **validity** (one or more `from`/`until` time ranges, the start included and the end
excluded; times without a zone are read in the site's *Time zone*) and **identity lists** of any
length (`cp:one` ids, and `cp:many` for a whole domain, subdomains included, or for everyone, with
`cp:except` entries for ids and domains).

Conditions that need presence, location or an external list server (`cp:sphere`,
`presence-status`, `ocp:external-list`, `ocp:other-identity`) cannot be evaluated. They are refused
when a phone or the GUI saves the rule: `409` with the `xcap-error` condition `constraint-failure`
and the phrase "condition not supported by this network", so the user is not told a rule is saved
that never fires. A rule that already has such a condition is not blocked from staying: other
changes to that subscriber's document go through, and only a new rule with the condition is
refused. The site can keep them anyway with **Store conditions this network cannot evaluate** (Ut
page). A stored rule with one never forwards. A stored *barring* rule is skipped by default, which
lets the call through; with **Treat unknown barring conditions as a match** (Services page) it
counts as matching and bars, the rule's other conditions still having to hold.

The Services page lists the subscribers that have such rules, so you can decide before turning the
barring option on (API: `GET /mmtel/services/unsupported`).

### Fleet Services

The **Fleet Services** section lists subscribers by what their services do, a page at a time, from
the compiled services view (below). Three tabs:

- **CFU On**: subscribers whose unconditional forwarding is on, so every call to them is forwarded.
- **Forwards To**: type a number or URI (`+15125550100`, `tel:` or `sip:`); every subscriber with
  an active forward of any kind (always, busy, no answer, not reachable, not registered) to it is
  listed with the forwards.
- **Unsupported Rules**: subscribers with rules the TAS cannot evaluate (see above), with the
  conditions each rule holds.

Each row links to the subscriber's supplementary services. The lists refresh every few seconds.
API: `GET /mmtel/services/fleet?view=cfu|forwarding|unsupported&target=&after=&limit=` (`after` is
the `next` cursor of the previous page, an IMSI; `limit` is 1 to 500). A store without the compiled
view answers `501` with the problem code `mmtel.no_fleet`.

### The compiled services view

Next to each subscriber's XML document the MMTel store keeps a compiled row, written in the same
transaction as every change to the document. Calls use it while it is current and read the document
directly while it is stale or missing, with the same answer either way. The fleet lists read it, so a
subscriber without a current row is missing from them until it is rebuilt. The daemon rebuilds the
missing and stale rows at every start and every two minutes.

When rows are stale or missing (after a restore, or after a document was changed by software that
does not know the view) a banner at the top of the MMTel page shows the counts of documents, current,
stale and missing rows, with **Rebuild** (only the rows that need it) and **Rebuild Every Row**.
The counts refresh every 5 seconds. API: `GET /mmtel/services/compiled` (counts) and
`POST /mmtel/services/compiled/rebuild` with `{"force": false}`; the rebuild needs the
configuration write permission and is written to the audit log (`mmtel.compiled_rebuild`).

### What the Ut server answers

Every success carries an `ETag` of the document; `GET` and `HEAD` answer `Cache-Control: no-store`
so a phone never shows a cached copy of a setting changed from the GUI or by a dialled code;
`OPTIONS` answers `200` with `Allow`. Some phone habits are accepted on purpose and covered by
tests: saving an empty rule (no conditions or actions) or a deactivated one succeeds, and a
deactivated forwarding rule keeps its target, which the phone reads back to show the number.
Requests are bounded: documents up to 1 MiB, nested at most 64 elements deep, selectors up to
4096 bytes; a request over a limit is refused (a phone's own body is capped at 64 KiB).

### Conferences

Three-way calling and conferences (CONF, TS 24.147 and TS 24.605), as VoLTE phones do them
(GSMA IR.92 §2.3.3): with two calls up, the user presses **Merge**; the phone calls the
**conference factory URI**, gets a conference, and asks it (REFER) to take over each call.

How it works:

1. The phone sends an INVITE to `sip:mmtel@conf-factory.<IMS domain>` (or the 3GPP default
   `…ims.mncXXX.mccYYY.3gppnetwork.org`, or an extra factory URI you add). The S-CSCF sends it to
   the TAS, which asks `easyims-mmtel` and gets a new conference URI,
   `sip:conf-<id>@conf.<IMS domain>`.
2. The TAS sends the call to the **conference focus**, a second Asterisk 22
   (`asterisk-conference.service`, its own settings in `/etc/asterisk-conference/`) that mixes
   the voices. `easyims-mmtel` runs every conference through the focus's ARI interface.
   The phone gets the conference URI with `;isfocus` as the Contact and shows a conference.
3. The phone sends REFER to the conference for each call to merge, naming the call with a
   Replaces header. The focus calls that person (through the TAS and the S-CSCF, as the
   conference's own call), and their phone swaps the call with the inviting phone for the one with
   the conference. The phone hears progress (NOTIFY with `100 Trying`, then `200 OK` or the
   failure).
4. Phones that subscribe to the **conference event package** get the participant list
   (`application/conference-info+xml`, RFC 4575) each time it changes. `easyims-mmtel` answers
   those subscriptions, and REFERs sent to the conference URI outside the call, on the events
   port.
5. A REFER with `method=BYE` removes a participant. When the person who started the conference
   hangs up, it ends for everyone, unless **Keep going after the person who started it hangs up**
   is on (it then lasts while two others remain).

People outside this IMS can be added: the focus's call goes through the S-CSCF like any call and
out through the [PSTN gateway](/docs/pstn/overview). A PSTN call already in progress is taken over
without dialling again (the gateway honours Replaces).

Voice is mixed in AMR-WB, AMR, G.722 or G.711, whichever each phone offers first; Asterisk's own
AMR codec module transcodes between them. Media goes through rtpengine as for any call.

| Option | Default | What it does |
|---|---|---|
| Conferences | off | Turns conferences on: renders and starts the focus, `asterisk-conference`, adds an iFC sending SUBSCRIBE and REFER for conference URIs to the TAS, and DNS for `conf.<IMS domain>`. Off, a call to the factory URI gets 403 and phones merge calls themselves if they can. The focus also runs for the spoken confirmations of dialled codes, conferences or not. |
| Most participants | 6 (3 to 32) | A conference that is full answers 486 to someone dialling in and refuses further REFERs. |
| Media ports | 31000–31999 | The focus's RTP ports. Must not overlap rtpengine's or the PSTN gateway's, and need four per participant. |
| Extra factory URIs | none | More URIs that create a conference, for phones configured with another one. |
| Keep going after the person who started it hangs up | off | See above. |
| Tone when someone joins or leaves | off | A short beep to everyone. |
| Focus SIP address and port | `127.0.1.7`, 5060 | Loopback; only the TAS talks to it. |
| Events port | 5062 | Where `easyims-mmtel` answers conference subscriptions and REFERs outside the call, on the focus address. |
| ARI port | 8089 | On `127.0.0.1`; `easyims-mmtel` drives the focus here, with a password the deployment generates. |

The MMTel page's **Live** card shows whether `easyims-mmtel` reaches the focus, and the
conferences and people in them now. Restarting `asterisk-conference` ends the conferences in
progress; ordinary calls are not affected. Restarting `easyims-mmtel` does not end them: it picks
the conferences up again from the focus.

### Dialled codes

Phones without Ut (or on a network whose Ut they will not use) can still change their services:
the subscriber dials a **feature code**, as on North American phone lines. The TAS sees the call
before the S-CSCF routes star codes to the PSTN gateway; `easyims-mmtel` makes the change exactly
as a phone's Ut request would (the same checks: not to the subscriber's own number, not to an
emergency number, only services the subscriber has) and records it in the subscriber's
**History** as *Dialled code*, with the code.

| Service | On | Off |
|---|---|---|
| Forward all calls (CFU) | `*72` and the number; `*72` alone forwards to the last number again | `*73` |
| Forward when busy (CFB) | `*90` and the number | `*91` |
| Forward calls not answered (CFNRy) | `*92` and the number | `*93` |
| Do Not Disturb | `*78` | `*79` |
| Reject calls from hidden numbers (ACR) | `*77` | `*87` |

Two codes go before the number of a call and affect only that call: **`*67`** hides the caller's
number (Privacy: id), **`*82`** shows it to a subscriber who hides it by default (Privacy: none,
which also overrides the phone's own setting). The TAS takes the code off and the call goes on to
the number dialled; outgoing barring applies to that number.

The number may follow the code directly or after a `*`, and may end in `#`
(`*72*5125550100#`).

#### Spoken confirmations

With **Spoken confirmation** on (the default for new sites), every change code is confirmed by
voice: the call is answered, the subscriber hears what changed, and the call ends. *72 and a number
says "Call-Forward Unconditional. Activated. Telephone number. 5 1 2 5 5 5 0 1 0 0."; `*79` says
"Do not disturb. De-activated.". A code that cannot be carried out says why: "That feature is not
available on this line." (the service is off or not provided), "I'm sorry, that number is not
valid." (an emergency or forbidden forwarding number), "Please check the number and dial again."
(the number is missing or is not a number). The two per-call codes (`*67`, `*82`) never play
anything: the call goes on to the number dialled.

How it works: `easyims-mmtel` makes the change and picks the recordings; the TAS sends the call
to the **conference focus** (the second Asterisk, described under Conferences), whose `announce`
extension answers, plays them and hangs up. The focus runs whenever spoken confirmations or
conferences are on, with the addresses and media ports set under Conferences. The call never goes
back to the S-CSCF, so it is not routed on and online charging does not charge it. Media goes
through rtpengine like any call; the focus speaks AMR-WB, AMR, G.722 or G.711, whichever the phone
offers first. A VoLTE phone that asked for preconditions gets an answer without them, which phones
accept, and sets up its voice bearer on the answer: the focus waits one second before it speaks so
the first word is not lost.

With **Spoken confirmation** off, the call ends at once with the response chosen under **After a
change** (603 by default; phones show a declined or ended call) and a reason phrase that says what
changed, such as `Call forwarding on`. A code that cannot be carried out ends with 484 (the number
is missing or is not a number), 404 (the subscriber has no service settings) or 403 (the service is
not provided, or the target is not allowed), with the reason.

| Option | Default | What it does |
|---|---|---|
| Feature codes | off | Turns dialled codes on. |
| The codes | as above | Each is `*` or `#` and 1–4 digits; blank turns that one off. No code may start another or one of the PSTN gateway's short codes (`*99` would clash with `*999`). |
| Spoken confirmation | on (new sites) | Answer the call, say what changed or why the code was refused, and hang up. Runs the conference focus even with conferences off. |
| Read the forwarding number back | on (new sites) | After a forwarding code, the "before the forwarding number" recording, then the number calls now go to, digit by digit (Asterisk's `digits/0` to `digits/9`, and `letters/plus` for `+`). |
| Response that ends the call | 603 | Without a spoken confirmation: 603, 487, 486, 480, 404 or 403. 603 is never retried on another route; pick another if your phones show it badly. |
| Recordings | Asterisk's English prompts | What each message plays, as below. |

The recordings, by message (Asterisk sound names; several joined with `&` play in order):

| Message | Stock recordings | What they say |
|---|---|---|
| Forward all calls on / off | `call-fwd-unconditional&activated` / `…&de-activated` | "Call-Forward Unconditional. Activated." / "… De-activated." |
| Forward when busy on / off | `call-fwd-on-busy&activated` / `…&de-activated` | "Call-Forward on Busy. Activated." / "… De-activated." |
| Forward calls not answered on / off | `call-fwd-no-ans&activated` / `…&de-activated` | "Call-Forward on No Answer. Activated." / "… De-activated." |
| Do Not Disturb on / off | `do-not-disturb&activated` / `…&de-activated` | "Do not disturb. Activated." / "… De-activated." |
| Reject hidden numbers on / off | `activated` / `de-activated` | "Activated." / "De-activated." Asterisk has no prompt about hidden or anonymous callers: record your own if you want one. |
| Before the forwarding number | `telephone-number` | "Telephone number." |
| Service not available | `feature-not-avail-line` | "That feature is not available on this line." |
| Forwarding number not allowed | `privacy-incorrect` | "I'm sorry, that number is not valid." |
| Not a telephone number | `privacy-incorrect&check-number-dial-again` | "I'm sorry, that number is not valid. Please check the number and dial again." |
| Number missing after the code | `check-number-dial-again` | "Please check the number and dial again." |
| Number after a code that takes none | `cannot-complete-as-dialed&check-number-dial-again` | "Your call cannot be completed as dialed. Please check the number and dial again." |
| Change failed | `im-sorry&please-try-call-later` | "I'm sorry. Please try your call again later." |

The stock recordings are Asterisk's own English prompts, from the
`asterisk-core-sounds-en-wav` package EasyIMS installs with Asterisk (licence CC BY-SA 3.0; see
`THIRD_PARTY_NOTICES.md`). EasyIMS ships no audio of its own.

#### Replacing the recordings

1. Record each message. WAV at 8 kHz, 16-bit, mono is safe; for wideband phones, 16 kHz raw
   signed linear (`.sln16`) sounds better (Asterisk picks the best format it finds).
2. Put them on the host under your own names, never over the stock files, for example
   `/usr/share/asterisk/sounds/en/custom/cfu-on.wav`, readable by Asterisk (`chmod 644`).
3. On the MMTel page, **Dialled codes** → **Recordings**, name them without the extension,
   relative to `/usr/share/asterisk/sounds/en`: `custom/cfu-on`. Join several with `&`
   (`custom/cfu-on&custom/goodbye`).
4. Save and deploy. Later, a new recording under the same name needs no deploy: it plays from
   the next call. Clearing a message's field puts the stock recordings back.

Only letters, digits, `_`, `-` and `/` are accepted in a name: the list travels to the focus in a
SIP header (`X-EasyIMS-Prompt`, which the TAS removes from any request a phone sends) and becomes
the argument of Asterisk's `Playback`.

#### On real phones

The confirmation is an ordinary answered call to the phone: its call log shows a call of a few
seconds to the code dialled. Over VoLTE and VoNR it uses the phone's IMS signalling (IPsec) and an
AMR or AMR-WB voice stream through rtpengine, like a call to another subscriber; over Wi-Fi it goes
through the ePDG the same way. The phone needs nothing set up. Spoken confirmations have been
tested on real phones in the EasyIMS lab (Open5GS 2.8). If a phone shows the call failing
before anything is heard, check that it reaches the focus (`asterisk-conference` running, the SIP
trace showing the INVITE to `sip:announce@…` and its 200 OK) and that its media flows (the call's
rtpengine session on the Overview's Media card).

### Where the MMTel server comes from

`easyims-mmtel` is not part of the EasyIMS release binaries. It is built on each node from the public
repository **EasyCore-MMTel** (github.com/Easy5GCore/EasyCore-MMTel) at the tag this EasyIMS release
pins, and installed next to the build it replaces (the previous build is kept). The tag names the
configuration it reads: `v0.N.x` reads schema `N`, a patch tag never changes it. A release also carries
the same tag as a prebuilt copy, which the installer uses when the repository cannot be reached.

EasyManager can upgrade the MMTel server alone to a newer tag of the same schema, or roll it back, one
node at a time, standby first. The service restarts once in about a second and calls in progress are not
touched, because the TAS asks the server at call setup. The service runs on the active node only; a standby has the build installed and the service stopped. Building a tag needs access to github.com, go.dev and proxy.golang.org on the node. A tag of another schema arrives with an EasyIMS
upgrade, which renders the matching configuration.

### Advanced

| Option | Default | What it does |
|---|---|---|
| TAS SIP address and port | `127.0.1.6`, 5060 | Loopback only; `tas.<IMS domain>` resolves to it. |
| `easyims-mmtel` control port | 9166 | On `127.0.0.1`: decisions, registrations and Prometheus metrics. |
| Decision timeout | 800 ms (100 to 5000) | How long the TAS waits for a decision before the call continues without services. |

## A subscriber's supplementary services

The **Supplementary services** section of a subscriber shows the same document the phone sees:

- **Settings**: forwarding (target and on/off per condition, the no-reply time), barring, caller ID
  and call waiting, and which services the subscriber has. A service removed here disappears from
  the phone's menu; phones can change settings but cannot add or remove services. Rules the
  phone added that the form does not cover are listed and kept.
- **Do Not Disturb**: applied at once.
- **Ut access**: the Ut password (stored as a hash only), the addresses the phone registered from,
  and its last Ut request.
- **XML**: the document itself, editable, checked by the same rules as a phone's change.
- **History**: every version with who made it (the phone over Ut, a dialled code, a user,
  provisioning, a restore); compare any version with the current one or restore it.
- **Test a Call** (below the settings): a dry run. Choose a call to or from the subscriber, the
  caller and called numbers (the subscriber's number when left empty), the called party's state
  (Idle, Busy, No Answer, Not Reachable, Not Registered) and whether the call is Anonymous or Video.
  The result shows the outcome (rings, refused with its code, forwarded with the target, voicemail),
  the target, and the rules that matched. It runs the decision the TAS runs for a real call, on the
  saved services and the deployed settings, and changes nothing; a dialled feature code is reported,
  not carried out. API: `POST /subscribers/{imsi}/services/simulate` with `caller`, `called`, `state`,
  and optionally `case` (`term` or `orig`), `anonymous`, `video`, `history` (a History-Info value, to
  try a call that was already diverted) and `at` (an RFC 3339 time, for validity conditions). The API
  answers it in process from the same database and the settings the daemon was rendered with, so it
  works whichever node serves it; the daemon's loopback `GET /v1/simulate` does the same from the
  host's shell.

A save checks that nobody (the phone included) changed the document in between; if so, reload and
redo the change. Deleting a subscriber deletes its document; changing its MSISDN updates it.

## Best practices

- **Deploy MMTel, then check that each phone registered again** (Overview or the call trace); one
  that did not gets the new iFCs with flight mode on and off. Test forwarding from the GUI before
  relying on phones' Ut.
- **Keep the decision timeout short.** Calls wait for the decision; a slow one delays every call.
- **Prefer the registered-address method over passwords** when phones use the IMS APN for Ut: it
  needs no setup on the phone.
- **Use History-Info-aware targets.** A forwarded call to a carrier carries `History-Info`; turn on
  the Diversion header only for carriers or voicemail systems that need it.

## Common mistakes

- **Expecting the phone's menu to work on a test PLMN.** Many phones disable Ut for 001/01 or for
  unknown operators, or need an operator profile that enables it. The settings still work from the
  GUI.
- **Ut not reachable from the phone's APN.** Phones often use the internet APN for Ut; that APN's
  pool must be routed to the Ut address, and the phone then needs a Ut password (its address there
  is not its IMS address).
- **Forgetting the phones' re-registration.** Until a phone registers again, its calls do not pass
  the TAS.
- **Setting an external application server in IMS setup** as well as turning MMTel on: deploy
  refuses it.
- **Dialling `*72` without a number** the first time: there is no number to forward to yet, so the
  call ends with 484. Dial the code and the number together.

## See also

- [Subscribers and the HSS](/docs/ims/subscribers-and-hss)
- [Calls and media](/docs/ims/calls-and-media)
- [DNS and naming](/docs/ims/dns-and-naming)
- [Call trace](/docs/operations/call-trace)
