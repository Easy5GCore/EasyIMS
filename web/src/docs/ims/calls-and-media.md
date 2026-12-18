---
title: Calls and media
summary: How a VoLTE call is set up through the CSCFs, what happens to its SDP, codecs and preconditions, and how rtpengine carries the media.
order: 3
routes: [/ims]
settings: ["ini:rtpengine.*", "modparam:rtpengine", "define:RTPENGINE_SOCK", "define:FORCE_RTPRELAY", "define:REMOVE_BITALIGNED_AMR", "define:RINGBACK_NETWORK", "define:RINGBACK_FILE", "define:WITH_PLAY_MEDIA"]
tags: [ringback, p-early-media, tone zone, play_media, invite, sdp, codecs, amr, amr-wb, evs, dtmf, telephone-event, preconditions, prack, update, rtpengine, rtp, media, dscp, tos, one-way audio]
---

A call has two halves: SIP signalling, which travels through the CSCFs, and RTP media, which
travels through the media relay. This page follows both through EasyIMS.

## Concepts

### The call ladder

A call from A to B is a SIP dialog: `INVITE`, provisional answers (`180 Ringing`, `183 Session
Progress`), `200 OK`, `ACK`, and finally `BYE`. In IMS the INVITE crosses the caller's P-CSCF and
S-CSCF (the **originating** side), then the I-CSCF of the callee's home network, then the callee's
S-CSCF and P-CSCF (the **terminating** side). Each CSCF that needs to see later requests in the
dialog adds itself to the route with `Record-Route`.

![A VoLTE call from UE A to UE B](img/ims-call.svg "The INVITE and its SDP through both sides of the core, the QoS requests on 18x and 200, the media through rtpengine, and the release.")

### SDP and codecs

The INVITE carries an **SDP offer** (RFC 3264): the address and port where the caller wants to
receive media (`c=` and `m=` lines) and the codecs it can use. The callee's **SDP answer**, in a
183, 180 or 200, picks from them. The codecs you meet in VoLTE:

| Codec | Audio band | Notes |
|---|---|---|
| AMR | Narrowband, 8 kHz | Mandatory for VoLTE phones. |
| AMR-WB | Wideband, 16 kHz | "HD voice"; most phones prefer it. |
| EVS | Up to full band | Newer phones; falls back to AMR-WB interoperably. |
| telephone-event | | DTMF digits as RTP events (RFC 4733). |

### Preconditions

A VoLTE phone may want its voice bearer in place before the other phone rings. The **precondition**
mechanism (RFC 3312, used by TS 24.229) adds `a=curr`, `a=des` and `a=conf` attributes to the SDP
and `Require: precondition`. The parties then exchange reliable provisional responses (`100rel`,
acknowledged with `PRACK`) and `UPDATE` requests until both report their QoS as ready, and only
then does the callee ring.

### Why media is anchored

The P-CSCF steers the media through a relay instead of letting the phones send RTP straight to each
other. The relay hides the phones' addresses from each other, gives the firewall one known media
address and port range, keeps calls to the PSTN gateway on the same path, and lets EasyIMS see
and measure every stream.

## How EasyIMS routes a call

**Originating side.**

- The P-CSCF accepts a call only from a registered phone (otherwise `403 Forbidden - You must
  register first`).
- It replaces any identity the phone claims with the asserted one (`P-Asserted-Identity`), so a
  phone can't present another subscriber's number.
- It sends the INVITE along the phone's `Service-Route` to the S-CSCF.
- The S-CSCF applies the caller's originating filter criteria. By default none of them match a
  call; with [MMTel](/docs/ims/mmtel) on, the INVITE goes through the TAS first.
- A number the HSS knows goes to the I-CSCF, which asks the HSS which S-CSCF serves the callee
  (LIR).

**Terminating side.**

- The S-CSCF applies the callee's terminating filter criteria (with MMTel on, the TAS applies the
  callee's forwarding, barring and Do Not Disturb) and looks up where the callee is registered.
- If the callee isn't registered, the caller gets `480 Temporarily Unavailable`.
- Otherwise the INVITE goes, along the stored `Path`, to the P-CSCF and through the callee's
  IPsec tunnel.

**Off-net calls.**

- A number the HSS doesn't know, and short codes starting with `*` or `#`, go to the PSTN gateway
  when it is enabled; otherwise the call fails with `404`.
- Provisional answers with SDP from the gateway carry `P-Early-Media`, so phones play the network's
  ringback and announcements.
- Emergency numbers are refused.

See the [PSTN overview](/docs/pstn/overview).

### Ringback between two phones

On a call between two phones of the network, the caller hears a ringing tone while the called phone
rings. A phone makes that tone itself unless the network sends audio, and it picks the tone set from
the country of the network it is registered on. The test network code (MCC/MNC `001/01`) belongs to
no country, so phones fall back to the European 425 Hz tone. So the network plays the tone instead,
unless you choose otherwise in **PSTN → Gateway → Ringback**:

- **The network plays the country tone set** (the default). The tone set is the **Ringback tone**
  you pick, or by default the **Tone zone**'s: for `us`, 440 + 480 Hz, two seconds on and four off,
  as Asterisk's `indications.conf` defines it for that country. The list covers the United States /
  Canada, the United Kingdom, Europe (CEPT 425 Hz), Australia, New Zealand, Japan, India, China,
  Brazil, Mexico and the other countries whose cadence differs, each with its cadence, and
  **Listen** plays a few seconds of the one you chose. EasyIMS writes it as
  `/usr/share/easyims/ringback.wav` when you deploy. A deploy that only changes the tone rewrites
  that file and restarts nothing, because rtpengine reads the file each time it plays it.
- **Each phone plays its own tone.** The network adds nothing.

How it works. The called phone answers the INVITE with a `183 Session Progress` that carries its
SDP, then `180 Ringing`. The S-CSCF waits for the `180` with no SDP of its own, and only if the `183`
came first (the early media session exists). Then it asks rtpengine to play the tone file to the
caller (the call's From tag), and adds `P-Early-Media: sendonly` to the `180` so the caller's phone
plays what arrives before the answer (RFC 5009, TS 24.229). The header is added only when rtpengine
accepted the file, so a phone is never told to expect audio that doesn't come. The tone stops at the
`200 OK`, on any final answer (busy, declined, a cancelled call's `487`, a timeout) and when a reply
with SDP of its own arrives (a service's or the voicemail's early media).

What it does not cover:

- A called phone that sends `180 Ringing` with no SDP and no earlier `183` has no early session, so
  there is nothing to send the tone into. Playing it anyway would need the network to answer the
  caller's SDP itself (a back-to-back user agent, which EasyIMS is not). That caller's phone keeps its
  own tone, as with the setting off.
- Calls to the PSTN: the carrier's own ringback arrives as early media, and the `P-Early-Media` of the
  gateway's provisional answers tells the phone to play it. The network adds none.
- Voicemail and the gateway's test services play their own early media and are left alone.
- rtpengine encodes the tone into the call's codec. Ubuntu's own libavcodec only decodes AMR and
  AMR-WB, so the installer adds `libavcodec-extra` (the same library with the AMR encoders), and the
  deployment warns when the host lacks it or rtpengine still runs the old library (restart
  `rtpengine-daemon`; calls in progress lose their media). Without the encoders the file is refused,
  the caller's phone keeps its own tone, and the log says so. EVS has no encoder in rtpengine: it needs
  3GPP's reference EVS library, which no package provides.
- Forwarded calls, and calls diverted to voicemail, follow the same rules: the tone is the caller's
  while the first phone rings and stops when the answer or the voicemail's early media arrives.

### Preconditions are removed

EasyIMS takes preconditions out of calls:

- terminating INVITEs lose their `a=curr`, `a=des` and `a=conf` lines, and `precondition` is removed
  from `Require` and `Supported`;
- the caller's offer loses its `a=curr` and `a=des` lines;
- the callee's 18x and 200 lose theirs too, and `timer` is taken out of `Require`.

The reason is practical: between two real phones, precondition negotiation can deadlock, and some
phones handle `PRACK` badly. With preconditions gone, the phone rings at once while the P-CSCF asks
the packet core for the voice bearer on the 18x and 200 answers (see
[QoS and policy](/docs/ims/qos-and-policy)). `PRACK` and in-dialog `UPDATE` are still relayed
normally.

Holding a call works as usual: `a=inactive` or `a=sendonly` in a re-INVITE is passed on as a real
hold.

## How EasyIMS carries the media

![The media path](img/ims-media-path.svg "Each phone sends RTP over its voice bearer to rtpengine on the media address; the PSTN gateway joins the same path.")

One rtpengine instance anchors every call. On the INVITE, the P-CSCF sends the SDP offer to
rtpengine over its control interface (`127.0.0.1:2223`); rtpengine allocates ports and the P-CSCF
replaces the addresses in the SDP with the media address. The answer is handled the same way. Both
phones therefore send RTP to rtpengine, which relays it. On `BYE`, or a failure, the session is
deleted.

What rtpengine does to the streams:

- **Relays** RTP and RTCP between the parties on the media address.
- **Leaves codecs alone.** It never transcodes; AMR, AMR-WB, EVS and telephone-event pass through as
  the phones negotiated them.
- **Removes ICE** between two phones, which simplifies the path.
- **Marks** outgoing media with the configured DSCP (EF by default).

Calls to the PSTN are different only after rtpengine: the gateway (Asterisk) receives the media,
transcodes between the phone's AMR or AMR-WB and the carrier's codec when transcoding is on, and
sends DTMF as RFC 4733 events. See [Carriers](/docs/pstn/carriers).

## Options in the interface

These are in **IMS setup, step 2 (Addresses)**.

| Option | Default | What it does | When to change |
|---|---|---|---|
| Media address | empty (the P-CSCF address) | The address rtpengine receives and sends media on (`interface` in `rtpengine.conf`). | To put media on a separate interface or address from signalling. |
| RTP port range | 20000 to 30000 | The UDP ports rtpengine allocates from. Min at least 1024, max at most 65535. | To fit a firewall policy, or for very many simultaneous calls. |
| Media DSCP/TOS | 184 (0 to 255) | The TOS byte on media packets. 184 is DSCP 46 (EF), the usual marking for voice. | If your network uses another class for voice. |

There is no codec setting for calls between phones: the phones negotiate codecs end to end. Codecs
for the PSTN side are set per carrier.

## Best practices

- **Put the media address on the path from the UPF**, normally the same address as the P-CSCF. It
  must be reachable from the UE pool without NAT.
- **Size the port range for your busy hour.** Each audio call uses two ports for each side (RTP and
  RTCP), so about four per call; video doubles that. The default 10,000 ports carry roughly 2,500
  simultaneous audio calls.
- **Keep the EF marking** and make sure your switches and the packet core honour it, so that voice
  wins over bulk data on congested links.
- **Read the SDP in the SIP trace** when audio misbehaves: the `c=` and `m=` lines show which
  address and port each side was told to use.

## Common mistakes

| Symptom | Likely cause |
|---|---|
| `403 Forbidden - You must register first` | The caller isn't registered at this P-CSCF, or its registration expired. |
| `480 Temporarily Unavailable` | The callee isn't registered. |
| `404` on a number outside your subscribers | The PSTN gateway is disabled, or no route matches. |
| Call released right after ringing or answer | The QoS request failed (Rx without N5 fallback). See [QoS and policy](/docs/ims/qos-and-policy). |
| One-way or no audio | The UPF NATs the UE pool, the UE pool route is missing, or the media port range is filtered. See [Troubleshooting](/docs/operations/troubleshooting). |
| Audio fine between phones, broken to the PSTN | Codec or transcoding settings of the carrier. See [Carriers](/docs/pstn/carriers). |

## See also

- [QoS and policy](/docs/ims/qos-and-policy)
- [Registration and security](/docs/ims/registration-and-security)
- [PSTN overview](/docs/pstn/overview)
- [SIP trace](/docs/operations/call-trace)
