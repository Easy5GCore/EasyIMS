---
title: PSTN breakout overview
summary: How calls leave the IMS for the telephone network and come back in, through the S-CSCF acting as BGCF and the Asterisk PSTN gateway.
order: 1
routes: [/pstn]
settings: ["pstn.enabled", "pstn.ip", "pstn.port", "pstn.media_ip", "pstn.rtp_port_*", "pstn.transcoding", "pstn.tone_zone", "pstn.ringback", "pstn.ringback_tone", "pstn.language", "pstn.cdr"]
tags: [BGCF, MGCF, IBCF, TrGW, Asterisk, SIP trunk, breakout, gateway, transcoding, AMR, CDR]
---

PSTN breakout connects your subscribers to ordinary phone numbers. Calls go out through SIP trunks from one or more carriers, and calls to your numbers (DIDs) come back in. This page explains the concepts, how EasyIMS places the pieces, and the gateway settings. The pages after it cover [carriers](/docs/pstn/carriers), [numbering and routes](/docs/pstn/numbering-and-routes), [DIDs](/docs/pstn/dids), [short codes](/docs/pstn/short-codes) and [emergency calls](/docs/pstn/emergency).

> [!IMPORTANT]
> EasyIMS does not support emergency calling. Calls to 911, 933 and `urn:service:sos` are refused and never reach a carrier. Read [Emergency calls](/docs/pstn/emergency) before you put real users on the system.

## Concepts

In 3GPP terms, interworking with the PSTN involves four functions (TS 23.228):

| Function | What it does | In EasyIMS |
|---|---|---|
| **BGCF** (Breakout Gateway Control Function) | Decides that a call must leave the IMS, and where it goes | The S-CSCF. It has no separate process or DNS name |
| **MGCF** (Media Gateway Control Function) | Converts IMS SIP to the signalling the other network uses | The Asterisk PSTN gateway. Toward SIP trunks this is SIP-to-SIP, so it works as a back-to-back user agent (B2BUA) |
| **IBCF** (Interconnection Border Control Function) | The signalling border toward another operator: topology hiding, policy | The same Asterisk. A B2BUA hides internal addresses and IMS headers by nature |
| **TrGW / MGW** (transition or media gateway) | Carries and, if needed, transcodes the media | The same Asterisk, which transcodes AMR and AMR-WB to G.711 or G.722 |

The phone network on the far side is the carrier's problem. A SIP trunk carrier gives you a SIP server (often a session border controller), and you exchange SIP and RTP with it. Behind it the carrier reaches every other network.

Why a gateway and not a direct trunk from the CSCFs? Handsets speak AMR-WB and AMR, and SIP trunks typically offer G.711 and sometimes G.722. Someone has to transcode. VoLTE signalling also carries IMS headers and private addresses that a carrier must not see. A carrier may also need things a proxy cannot do, such as registering, sending PRACK or refreshing session timers on its own leg.

## How EasyIMS does it

![PSTN call paths: outbound, inbound and media](img/pstn-call-paths.svg "Outbound and inbound PSTN calls, and the media path through rtpengine and Asterisk")

### The S-CSCF is the BGCF

Every initial INVITE goes through the S-CSCF's PSTN handling, in this order:

1. **Emergency check.** Calls to `urn:service:sos` and to the emergency numbers are refused, by default with `380 Alternative Service`. They are never routed. See [Emergency calls](/docs/pstn/emergency).
2. **Normalisation.** A `tel:` URI becomes `sip:`, the `phone-context` comes off, and the number becomes international digits without "+", which is the form MSISDNs are stored in. So `+15125550100`, `15125550100` and `5125550100` all reach the same subscriber or route. See [Numbering and routes](/docs/pstn/numbering-and-routes).
3. **Short codes** (numbers starting with `*` or `#`) go straight to the gateway, which answers them itself. See [Short codes](/docs/pstn/short-codes). (With MMTel feature codes on, the TAS has already taken its own codes, such as `*72`, before this point.)
4. **On-net first.** A callee registered on this S-CSCF is called as usual. Anything else goes to the I-CSCF, which asks the HSS where the user is (a Location-Info-Request, LIR).
   - A subscriber the HSS knows but who is not registered gets `480 Temporarily Unavailable`.
   - A number the HSS doesn't know comes back as `604` "HSS User Unknown", and only then does the S-CSCF hand the call to the gateway.
5. **Hand-off.** The S-CSCF sends the call to the gateway, which is dispatcher set 1. If the gateway doesn't answer, the caller gets `503` with `Retry-After: 30`. If the gateway is turned off, the caller gets `404`.

There is no ENUM lookup. A number never leaves the IMS because of a DNS answer, only because it isn't one of your subscribers and a route you configured matches it.

### The gateway: one Asterisk 22

The PSTN gateway is Asterisk 22 from the Ubuntu archive. EasyIMS writes every file it reads, and it loads only the modules EasyIMS lists. On the IMS side it listens on a loopback address beside the CSCFs, `ibcf.<domain>` on `127.0.1.4:5060` by default, and only the S-CSCF and I-CSCF may send it calls. Calls from the gateway into the IMS go through the I-CSCF.

For a call **out**, the gateway:

1. refuses emergency numbers a second time (cause 21), in case anything got past the S-CSCF;
2. answers short codes itself;
3. works out the caller: the MSISDN from the identity the IMS asserted, and the caller ID carriers see, which is the subscriber's DID marked for caller ID, or else the MSISDN;
4. tries the routes in order. The first enabled route whose prefix and length match takes the call, and its carriers are tried in order;
5. refuses the call as unallocated (Q.850 cause 1, which reaches the phone as `404`) if no route matches. There is never a catch-all to a carrier.

For a call **in**, the gateway normalises the dialled number, looks it up in the DID map, and dials `sip:<msisdn>@<domain>` through the I-CSCF. A number with no DID mapping is taken as an MSISDN. Calls from a carrier can reach your subscribers only, never another carrier.

![How a dialled number is checked and routed](img/pstn-number-routing.svg "The checks at the S-CSCF and at the gateway, in order")

### Media and transcoding

PSTN calls cross two media relays: rtpengine at the P-CSCF, then Asterisk. The CSCFs never touch media.

- **Toward the IMS**, with transcoding on, the gateway offers and accepts AMR-WB, AMR, G.722 and G.711. When it answers a phone's offer it picks **one** codec, the first one in the phone's list that it also supports. Answering with two codecs caused one-way audio on real handsets, so EasyIMS prevents it. When the gateway calls a phone, it offers every codec it has, AMR-WB first, because many handsets do AMR only.
- **Toward the carrier**, it uses the codecs you list for that carrier, usually G.711 and optionally G.722.
- When the two legs share a codec, nothing is transcoded. When they don't, Asterisk transcodes. AMR-WB to G.722 keeps a call wideband end to end.
- The gateway advertises its media on the media address (rtpengine's), never on loopback. A loopback address in the SDP means the phone hears nothing.

Transcoding costs CPU: roughly 30 fully transcoded calls per core, an estimate still to be measured.

### Deploying changes

PSTN settings are part of the IMS site. You edit them on the **PSTN Breakout** page, save them to the IMS site draft, review the files that change, and deploy. Nothing is live until it is deployed.

- A deployment that changes only the gateway **reloads** it and leaves the IMS running. Calls in progress continue.
- A change to the gateway's modules, RTP ports, HTTP or service files **restarts** it, which drops PSTN calls and short-code calls in progress.
- A change to other IMS settings restarts only the services whose files change (the review step lists them under **Services**); restarting the P-CSCF, S-CSCF or rtpengine drops the calls through it.

Asterisk has no offline configuration checker like `kamailio -c`. EasyIMS's own validation checks every setting before it saves anything, but an edit you make to the gateway's files in Advanced mode is only checked when Asterisk loads it. A mistake shows up in the logs and in the PSTN status, not before the deployment. See [Configuration and deploy](/docs/operations/configuration-and-deploy).

## The PSTN Breakout page

The page at [/pstn](/pstn) has these sections, in the second navbar next to the main menu (the **Review & deploy** button in the bar at the bottom of the page opens Review): **Overview**, **Carriers**, **Routes**, **Numbers**, **Short codes**, **Emergency**, **Gateway**, **Review** and **Deploy**. With nothing set up yet it starts the **setup wizard**, which walks through Gateway, Carrier, Numbering, Routes, Phone numbers, Short codes and emergency, and Review and save. You can run it again later with **Run setup wizard**.

**Overview** shows the gateway's live state, refreshed every 10 seconds: whether it is running, uptime, calls and channels now. It also has a carrier table with each trunk's registration, reachability (the OPTIONS keepalive result), channels and state. A **Test a number** box shows what the saved settings would do with any number; it also appears under **Routes**.

## Gateway settings

These are under **Gateway** on the PSTN Breakout page.

| Setting | What it does | Default | When to change it |
|---|---|---|---|
| **Run the PSTN gateway** | Runs Asterisk. It also answers the test short codes, so it is useful without any carrier | On | Turn off only if you never want short codes or PSTN calls. With it off, PSTN numbers get `404` from the S-CSCF |
| **IMS-side address** | The gateway's SIP address toward the CSCFs. It must be a loopback address | `127.0.1.4` | Only if it collides with something else on the host |
| **IMS-side port** | Its SIP port on that address | `5060` | Rarely |
| **Media address** | The address the gateway puts in its SDP toward the IMS | Blank: the media (rtpengine) address | Only for unusual layouts. Never a loopback address |
| **RTP ports** (first and last) | The gateway's media ports, on both legs | `32000`–`35999` | If they collide with something. They must not overlap rtpengine's range (`20000`–`30000` by default) |
| **Tone zone** | Country tone set for ringback and busy tones, as in Asterisk's `indications.conf`. It is also the tone the network plays on calls between your phones (see **Ringback**) | `us` | Your country's two-letter code (`uk`, `de`…) |
| **Ringback** | Who plays the ringing tone on calls between two of your phones: **the network** (the tone zone's tone set, played by rtpengine) or **each phone** (its own tone, which on the test network code `001/01` is the European one). Shown with the gateway on or off. Calls to the PSTN use the carrier's ringback either way | The network plays it | Choose each phone's own tone to leave the phones' behaviour alone. See [Calls and media](/docs/ims/calls-and-media) for how it works and what it does not cover |
| **Ringback tone** | The tone the network plays when it plays the ringback: United States / Canada, United Kingdom, Europe (CEPT 425 Hz), Australia, New Zealand, Japan, India, China, Brazil, Mexico and other countries whose cadence differs, each listed with its cadence (for example "440+480 Hz, 2 s on / 4 s off"). **Listen** plays a few seconds of the chosen one in your browser. Shown when the network plays the ringback | Same as the PSTN tone zone | Pick the country your users expect. It may differ from the **Tone zone**. Changing only this writes a new audio file when you deploy and restarts nothing: rtpengine reads the file when it plays it |
| **Prompt language** | Language of the spoken prompts | `en` | English is the only language installed |
| **AMR transcoding** | Offers AMR-WB and AMR to phones and transcodes them to and from the carrier's G.711 or G.722 | On | See the caution below |
| **Call detail records** | Writes one CSV record per call to `/var/log/asterisk/cdr-csv` | On | Off if you don't want records kept on the host |

> [!CAUTION]
> AMR and AMR-WB are covered by patents. The software that implements them comes from the Ubuntu archive under open-source licences, but a licence to the codec patents is a separate matter. Check licensing before commercial use. Turning **AMR transcoding** off stops the gateway loading the AMR codec; the IMS side then gets G.722 and G.711 only, and calls work only with phones that offer one of those.

Each carrier's own settings (address, authentication, codecs and so on) are described in [Carriers](/docs/pstn/carriers).

## Best practices

- **Start with no carrier.** The gateway is on by default with no carriers. Use the [short codes](/docs/pstn/short-codes) to prove the voice path, DTMF and early media between your handsets and the gateway before you add a trunk. There is no billing risk.
- **Add one carrier, one route, one DID.** Prove a call out and a call in, then add the rest.
- **Keep transcoding on** unless your handsets and carrier share a codec and you have measured it. Most handsets offer AMR-WB and AMR only.
- **Offer G.722 to carriers that support it.** AMR-WB to G.722 keeps calls wideband.
- **Leave the IMS side alone.** The loopback address, port and media address defaults are the layout the CSCF scripts were debugged against.
- **Watch the PSTN dashboard.** The Grafana dashboard **IMS: PSTN breakout** shows calls, channels, trunk state and registration over time. See [Observability](/docs/operations/observability).

## Common mistakes

| Mistake | Effect | Fix |
|---|---|---|
| A loopback address as the media address | The phone hears nothing (one-way or no audio) | Leave **Media address** blank |
| Gateway RTP ports overlapping rtpengine's | Saving is refused | Keep the ranges apart |
| Turning off transcoding with AMR-only phones | Calls to carriers fail during codec negotiation | Turn **AMR transcoding** back on |
| Expecting a call to an unknown number to "just go out" | Refused as unallocated | Add a [route](/docs/pstn/numbering-and-routes) that covers it |
| Editing the dialplan in Advanced mode without testing | A mistake is only seen when the gateway reloads | Test with the short codes and a test call right after deploying |

## See also

- [Carriers](/docs/pstn/carriers): SIP trunks, authentication, codecs, NAT
- [Numbering and routes](/docs/pstn/numbering-and-routes): normalisation, route selection, toll fraud
- [Calls and media](/docs/ims/calls-and-media): SDP, codecs and rtpengine inside the IMS
- [Call trace](/docs/operations/call-trace): the gateway's SIP messages appear in the ladder, with the carrier in its own column
- [Troubleshooting](/docs/operations/troubleshooting#pstn-calls-fail)
