---
title: QoS and policy (Rx and N5)
summary: How the P-CSCF asks the packet core for voice bearers over Rx on 4G and N5 on 5G, and how to set up both.
order: 4
routes: [/ims]
settings: ["define:WITH_RX", "define:RX_AF_SIGNALING_IP", "subst:PCRF_REALM", "modparam:ims_qos", "modparam:cdp", "define:WITH_N5", "define:WITH_N5_REG", "substdef:N5_*", "substdef:SCP_*", "define:RO_*"]
tags: [qos, qci, 5qi, bearer, pcrf, pcf, rx, n5, aar, str, rar, diameter, sbi, http2, scp, pcc, gbr, ocs]
---

Voice needs a guaranteed bit rate and low delay, which a best-effort data session can't promise.
In VoLTE and VoNR, the IMS asks the packet core for a dedicated voice bearer for each call. This
page explains how that works and how to set it up between EasyIMS and your core.

## Concepts

### Bearers and QoS classes

The packet core carries traffic in **bearers** (4G) or **QoS flows** (5G), each with a QoS class:

| Class | QCI (4G) / 5QI (5G) | Used for |
|---|---|---|
| IMS signalling | 5 | The default bearer of the `ims` session: SIP between the phone and the P-CSCF |
| Conversational voice | 1 | One guaranteed-bit-rate bearer per call, for the RTP |
| Conversational video | 2 | The same for video calls |

The `ims` session and its QCI 5 default bearer exist as soon as the phone attaches. The QCI 1
bearer exists only during a call, and something has to ask for it: that is the IMS's job.

### The application function and the policy function

In 3GPP terms the P-CSCF is an **application function** (AF): it knows about the call, from the
SDP. The packet core's **policy function** (PCRF in 4G, PCF in 5G) decides about bearers. The P-CSCF
describes each media stream (addresses, ports, bandwidth, media type); the policy function turns
that into a rule and tells the gateway (PGW or SMF) to set up the bearer.

The interface between them is:

- **Rx** (TS 29.214) in 4G: Diameter. `AAR`/`AAA` to authorise media, `STR`/`STA` to end it, and
  `RAR` or `ASR` from the PCRF to report bearer changes or loss.
- **N5** (TS 29.514) in 5G: the HTTP/2 service `Npcf_PolicyAuthorization`. The P-CSCF creates,
  updates and deletes an **app session** at the PCF, usually through a **Service Communication
  Proxy** (SCP) that finds the PCF.

![Rx and N5 policy paths](img/ims-policy.svg "On 4G the P-CSCF talks Diameter Rx to the PCRF; on 5G standalone it talks HTTP/2 N5 through the SCP to the PCF.")

## How EasyIMS does it

### Rx (VoLTE)

- The P-CSCF is a Diameter peer named `pcscf.<IMS domain>` in realm `<IMS domain>`, listening on the
  P-CSCF address, port 3871. It connects to the PCRF identity and port you configure and routes all
  Rx requests to it, with the configured PCRF realm as `Destination-Realm`.
- **At registration** it sends an AAR for the signalling path, which subscribes to the loss and
  release of the phone's bearers. If the PCRF later ends that session (the phone detached, for
  example), the P-CSCF removes the registration.
- **On each call** it sends an AAR when the 180, 183 or 200 with SDP passes (once per dialog and
  direction), on both the originating and terminating side. The media components come from the SDP
  offer and answer, including RTCP and, for video calls, the video stream.
- **When the call ends** the session is closed with STR.
- **If the PCRF reports a media bearer lost**, the P-CSCF waits up to 5 seconds
  (`bearer_release_wait`) for a SIP request that removes that media, then ends the Rx session and
  releases the call.

**If the AAR fails**, the call is released with the reason "Sorry no QoS available", unless N5 is
also on, in which case the P-CSCF tries N5 for that call.

The P-CSCF never names a QCI. The PCRF chooses it from the media type, using the PCC rules of the
subscriber's `ims` APN: that is why the core needs a QCI 1 rule.

### N5 (VoNR)

- The P-CSCF itself is the N5 client. Its routing script sends HTTP/2 requests in cleartext
  (h2c) to `scp.<5GC domain>` on the SCP port, which forwards them to a PCF.
- EasyIMS does not register with an NRF; the SCP does the discovery.
- **On each call** it creates an app session at the PCF when the 180, 183 or 200 with SDP passes:
  the phone's IPv4 address, the `ims` DNN, an audio component (and video if present) with RTP and
  RTCP flows, and the bandwidth from the SDP. It deletes it on `BYE`, `CANCEL` or an error answer.
- **Flow descriptions** follow TS 29.214: in each flow, `permit out` is the downlink, from the far
  end to the phone, and `permit in` the uplink, from the phone to the far end. The PCF and SMF turn
  them into the QoS flow's packet filters, which the phone and the gNodeB check.
- **Optional QoS references** name a QoS profile configured in the PCF; without them the PCF maps
  audio to 5QI 1 and video to 5QI 2.
- **If an N5 request fails**, the call goes on without a dedicated flow (best effort); it is never
  released for that.
- **Registration sessions.** When enabled, the P-CSCF also creates one app session per registered
  phone for its signalling (no media, no new QoS flow), kept across re-registrations. It is deleted
  when the phone de-registers, when the network de-registers it (the S-CSCF's reg-event `NOTIFY`) or
  when its registration expires. With Rx on too, only NR phones get one. It is on by default with N5;
  the switch is **Signalling session at registration** in the N5 card. The sessions are saved in the
  P-CSCF's database every 15 seconds when they changed and when it stops, and reloaded when it
  starts, so a P-CSCF that was killed loses at most the last 15 seconds. Right after a start it
  deletes the sessions whose registration expired while it was down.
  <!-- verify: WITH_N5_REG, n5.registration_session; htable n5_reg saved to the pcscf n5_reg table (dbmode=1, route N5_REG_SAVE every 15 s, route N5_REG_SWEEP once per start) -->

**Notifications from the PCF.** The P-CSCF listens for the PCF's notifications on its own address
and the N5 notification port (default 7777, HTTP/2 without TLS), the address every app session it
creates gives as `notifUri`. The PCF sends them directly, not through the SCP, so the firewall lets in
the SCP's address and, when set, the PCF's: set **PCF address** when the PCF is not on the SCP's
address.

- **Session ended** (`POST …/terminate`, usually because the phone's PDU session ended): the P-CSCF
  answers 204, ends the call of a call's session (`BYE` to both phones, or 488 and `CANCEL` while it
  is being set up, with `Reason: SIP;cause=503`) or forgets a registration session, then deletes the
  app session as the PCF asks.
- **Events** (`POST …/notify`): call sessions subscribe to `FAILED_RESOURCES_ALLOCATION`, which ends
  the call; registration sessions also to `ACCESS_TYPE_CHANGE`, which updates the phone's access
  (`ratType` NR, WLAN for Wi-Fi, or another RAT counted as LTE). Other events are logged. Open5GS's PCF sends terminations only.
- Notifications and the P-CSCF's answers appear in the SIP trace as arrows from the PCF column. That
  column shows the SCP's address: the P-CSCF's requests go there, and a PCF on the SCP's host
  behind NAT (Open5GS in containers) notifies from it. The message's **PCF address** field says so.

<!-- verify: nghttp2 module built by packaging/kamailio/build-pcscf-modules.sh; event_route[nghttp2:request] in kamailio_pcscf.cfg -->

### Choosing between Rx and N5

| Enabled | Behaviour |
|---|---|
| Rx only | Every phone uses Rx. A failed request releases the call. |
| N5 only | Every phone uses N5. A failed request leaves the call best effort. |
| Rx and N5 | Phones on NR use N5. Others try Rx first and fall back to N5. The P-CSCF knows each phone's access from its `P-Access-Network-Info`, or from a newer report from the packet core (an Rx `RAR`, an N5 `ACCESS_TYPE_CHANGE`). |

Phones on Wi-Fi calling get no per-call Rx or N5 by default, whichever is enabled: see
[Wi-Fi Calling](/docs/ims/wifi-calling#the-wi-fi-calling-page) (set on the [Wi-Fi Calling](/wifi) page).

Use Rx for VoLTE on an EPC (Open5GS's PCRF), N5 for VoNR on a 5G standalone core (Open5GS's PCF
has no Rx). Open5GS has no N26 interface, so there is no fallback from 5G to 4G during a call.

## Options in the interface

These are in **IMS setup, step 3 (Packet core)**.

### Rx to the PCRF (4G)

| Option | Default | What it does |
|---|---|---|
| Rx switch | on | Turns Rx on at the P-CSCF (`WITH_RX`). |
| Open5GS defaults | | Fills in the identity `pcrf.localdomain`, realm `localdomain` and port 3868, as a stock Open5GS PCRF uses. |
| PCRF address | none; required with Rx on | The IP address the P-CSCF connects to. It is published as the address of the PCRF identity in DNS (or `/etc/hosts`). |
| PCRF Diameter port | 3868 | The PCRF's Diameter port. |
| PCRF Diameter identity | `pcrf.<EPC realm>` | Must equal the PCRF's `Origin-Host` (its freeDiameter `Identity`). |
| PCRF realm | the EPC realm | The `Destination-Realm` of Rx requests; must equal the PCRF's realm. A single label such as `localdomain` is allowed. |

### N5 to the PCF (5G)

| Option | Default | What it does |
|---|---|---|
| N5 switch | off | Turns N5 on at the P-CSCF (`WITH_N5`). |
| SCP address | none; required with N5 on | Published as `scp.<5GC domain>`, the host the P-CSCF sends N5 requests to. |
| SCP port | 7777 | The SCP's SBI port. |
| P-CSCF HTTP/2 port | 7777 | The local port advertised for PCF notifications. |
| PCF address | empty | Optional; publishes the name `pcf.<5GC domain>` and lets the PCF's notifications through the firewall. Set it when the PCF is not on the SCP's address. |
| Audio QoS reference | empty | Optional; a QoS profile name from the PCF's `qos_profiles`. Letters, digits, `.`, `_` and `-`, up to 64. Empty means 5QI 1 by media type. |
| Video QoS reference | empty | The same for video; empty means 5QI 2. |
| Signalling session at registration | on | One app session per registered phone for its signalling (`WITH_N5_REG`), as described above. |

> [!WARNING]
> A QoS reference that the PCF doesn't know makes the PCF answer `403`, and the call runs without a
> dedicated flow. Leave the fields empty unless you configured the profiles in the PCF.

### Charging (OCS)

| Option | Default | What it does |
|---|---|---|
| OCS address | empty | Only publishes `ocs.<EPC realm>`, for nodes that look the OCS up by that name (such as the packet core's SMF). Online charging itself is set on the [Charging](/charging) page; see [Charging](/docs/ims/charging). |

## Best practices

- **Use the Open5GS defaults button** when your PCRF is a stock Open5GS one, then set the PCRF
  address. Identity and realm must match exactly what the PCRF calls itself.
- **Allow the P-CSCF on the PCRF.** A stock Open5GS PCRF listens on loopback and refuses unknown
  peers. Add the `ConnectPeer` entry the wizard and the Packet core page show, and make it listen on
  an address EasyIMS can reach.
- **Give the `ims` APN its PCC rules.** QCI 1 for voice and QCI 2 for video, without flows (rules
  with flows become always-on bearers). Without the QCI 1 rule the PCRF refuses the AAR.
- **Run the Packet core checks** after every change. The Rx check reads the P-CSCF's peer state or
  sends a capabilities exchange, and tells apart an unknown peer, a refused connection, a timeout
  and an identity or realm mismatch.
- **Turn on both Rx and N5** only when you really have both 4G and 5G standalone phones.

## Common mistakes

| Symptom | Likely cause |
|---|---|
| Rx check: unknown peer (3010) | The PCRF has no `ConnectPeer` for `pcscf.<IMS domain>`. |
| Rx check: refused or timeout | The PCRF listens on loopback only, or a firewall blocks port 3868. |
| Identity or realm mismatch | The PCRF Diameter identity or realm differs from the PCRF's own configuration. |
| Calls released with "Sorry no QoS available" | The AAR failed: no QCI 1 PCC rule, or the phone's `ims` session isn't known to the PCRF (common with test clients). |
| VoNR calls work but `n5_auth_failed` grows | The SCP can't find a PCF, or a QoS reference is unknown. |
| A VoNR call drops a few seconds after it is answered; N5 succeeded | The gNodeB refused the 5QI 1 flow: the phone has VoNR off (some phones don't turn it on for test PLMNs), or the RAN has no 5QI 1 profile. Turn VoNR on in the phone (the SIP trace shows N5 `201` and then the phone's `BYE`). |

## See also

- [Packet core integration](/docs/ims/packet-core-integration)
- [Wi-Fi Calling](/docs/ims/wifi-calling)
- [Calls and media](/docs/ims/calls-and-media)
- [Registration and security](/docs/ims/registration-and-security)
- [DNS and naming](/docs/ims/dns-and-naming)
