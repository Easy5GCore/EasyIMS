---
title: Troubleshooting
summary: A symptom-first guide. For each common problem (registration failures, 401 and 403 loops, failing calls, one-way audio, PSTN, Diameter and N5) what to look for in the trace, the logs and the dashboards.
order: 8
routes: [/trace, /logs, /health]
tags: [troubleshooting, debug, registration fails, 401, 403, 404, 480, 500, 503, 504, 604, one-way audio, no audio, PSTN, carrier, Diameter, peer down, Cx, Rx, N5, PCF, IPsec, AKA, SQN, resync]
---

Start from what you see, find it below, and follow the checks in order. Most problems show up in three places, each answering a different question:

| Tool | Answers | Where |
|---|---|---|
| **Health** | Is everything running and connected right now? | [/health](/health) |
| **SIP trace** | What exactly happened to this registration or call, and who refused it? | [/trace](/trace), see [Call trace](/docs/operations/call-trace) |
| **Logs** | What did each component say about it? | [/logs](/logs), see [Logs](/docs/operations/logs) |
| **Dashboards** | Is it one subscriber or everyone, and since when? | [/dashboards](/dashboards), see [Observability](/docs/operations/observability) |

## Before you start

1. **Check Health.** A component that is Down or a Diameter peer that is closed explains most failures at once.
2. **Start a trace** narrowed to the subscriber (number, IMSI or IMPU), with **Packet capture** on if authentication or QoS is involved, and reproduce the problem.
3. **Open the failed dialog** and read the **Why?** panel. It names the element that refused and the usual causes.
4. **Switch to Path & logs** for the lines every component logged around that moment, or search the Live log for the Call-ID or IMSI.
5. **Compare with something that works**: another phone, or a call to `*998` (echo) when PSTN breakout is on.

Who sent a failure response tells you where to look:

![Where common SIP failures come from](img/operations-sip-failures.svg "The element that usually sends each failure; on the ladder, the column the response starts from")

> [!TIP]
> On the ladder, a response is drawn from the element that sent it. A `403` that starts at the I-CSCF is an HSS lookup problem; the same code from the carrier column is the carrier refusing the call.

## Registration fails

**No REGISTER in the trace at all.** The phone never reached the P-CSCF.

- The phone needs an IMS PDN or data network (APN/DNN `ims`) and the P-CSCF address from the packet core. In Open5GS the SMF hands out its `p-cscf` addresses; check they are the P-CSCF's UE-facing address. See [Packet core integration](/docs/ims/packet-core-integration).
- The phone must have VoLTE or VoNR enabled and provisioned for your PLMN; some phones only enable it for known operators.
- The host needs a route back to the UE pool through the packet core. Check **UE pool routing** on the Network page's [Routes](/network?tab=routes) section ([Routing](/docs/network/routing#ue-pool-routing)). Its live next hop shows the route in use; a pool learned over OSPF or BGP without a static fallback has no route while nothing announces it.
- The firewall must let the UE pool in: check the `@ue` set and the Live log with the **Firewall** function for drops from UE addresses.
- The UE's traffic must reach the P-CSCF from its own pool address, not through NAT.

**REGISTER arrives, then a failure.** Read the response and its sender:

| Response | From | Meaning and what to check |
|---|---|---|
| `401` then nothing | S-CSCF | The phone rejected the challenge, usually because the network's authentication failed on the SIM: K, OPc or AMF in the HSS don't match the SIM. Re-enter the keys, and check that an OPc was entered as OPc and an OP as OP. See [Subscribers and the HSS](/docs/ims/subscribers-and-hss) |
| `403 Forbidden - HSS…` | I-CSCF | The HSS doesn't know the identity (`HSS User Unknown`) or the private and public identities don't match. Check the subscriber's IMSI, MSISDN and the IMS domain the phone uses (`ims.mnc001.mcc001.3gppnetwork.org` for PLMN 001/01) |
| `403 Forbidden - Domain not served` | S-CSCF | The phone registers to a domain that isn't the IMS domain. Check the domain in IMS setup and the phone's ISIM or IMSI-derived domain |
| `403 Authentication scheme not supported` | S-CSCF | The phone asked for something other than IMS AKA (AKAv1-MD5 or AKAv2-MD5), such as digest. The S-CSCF logs `REGISTER from … with algorithm […] refused`. A phone asking for AKAv2-MD5 (some Samsung phones without IPsec) gets this only when **Accept AKAv2-MD5 phones** is off in IMS setup → Services |
| `500 MAR failed`, `500 … UAR …` | S-CSCF, I-CSCF | The HSS didn't answer or answered with an error. See [A Diameter peer is down](#a-diameter-peer-is-down) |
| `503 Service not available` | I-CSCF | No S-CSCF or no HSS connection available |
| `503 Service Unavailable` with `Retry-After` | P-CSCF (passed on from the I-CSCF and S-CSCF) | The S-CSCF is restarting (a deployment, or a default iFC change). The phone registers again after the `Retry-After` seconds (5 by default); nothing to fix unless it persists |
| `481 Call/Transaction Does Not Exist` to a de-REGISTER | S-CSCF | The network had already ended that registration (**De-register** on the subscriber page, an RTR from the HSS, or expiry) and the phone missed or ignored the NOTIFY. Harmless: the phone registers again when it wants service |
| `503 Service Unavailable (Create ipsec failed)` | P-CSCF | The P-CSCF couldn't set up IPsec for the phone. Check the P-CSCF logs; that the protected ports (5100–5109, 6100–6109) and ESP are open to `@ue`; and that the phone's address isn't NATed |
| `504 Server Time-Out` | P-CSCF | Nothing answered from the core in time: an IMS service is down or overloaded. Check Health |

**Dashboards**: **IMS overview** shows registered contacts. A sudden drop for everyone points at the P-CSCF, IPsec or the packet core; a single subscriber points at their keys or identity.

## Registration loops with 401 or 403

A phone that keeps registering, failing, and trying again.

- **`401`, `401`, `401`…** One `401` per registration is the normal IMS-AKA challenge (shown amber on the ladder). Repeated challenges with an AUTS in between are **SQN resynchronisation**: the SIM's sequence number was ahead of the HSS. One resync is normal after restoring an HSS or moving a SIM between networks; repeated resyncs mean the SIM and the HSS disagree on K or OPc, so every resync fails too.
- **`403 Authentication Failed`** from the S-CSCF: the phone's answer to the challenge was wrong. Same causes: wrong K or OPc, or a SIM profile that computes the response differently (OP vs OPc).
- **`403 Forbidden - You must register first with a S-CSCF`** from the P-CSCF on calls or SUBSCRIBEs: the P-CSCF has no registration for that phone. This is normal right after a P-CSCF restart, which loses registrations and IPsec associations; most phones re-register on their own, some need airplane mode on and off.
- **Phones re-register every few seconds without errors**: check the registration expiry in the S-CSCF and P-CSCF settings and the phone's own timers.

**Logs**: filter by the IMSI across P-CSCF, S-CSCF and HSS. **Dashboards**: the **IMS: HSS and Diameter** dashboard shows the rate of authentication (MAR) requests; a loop shows as a steady high rate.

## Calls fail with 480, 404, 500 or 503

Open the failed call in the trace and check where the response started.

| Response | From | Meaning | What to check |
|---|---|---|---|
| `480 Temporarily Unavailable` | S-CSCF | The callee is a subscriber but isn't registered | Is the callee's phone registered? Search the trace for the callee's number |
| `404 Not Found - destination user not found on this S-CSCF` | S-CSCF | No registration for that identity on this S-CSCF | The callee's IMPU, or a number format that doesn't match the subscriber's MSISDN |
| `604 Does not exist anywhere` | I-CSCF | The number isn't a subscriber (HSS User Unknown) | Normal for PSTN numbers: with PSTN breakout on, the S-CSCF then sends the call to the gateway |
| `404` | PSTN gateway or S-CSCF | Not a subscriber and no PSTN route (or PSTN breakout is off) | [PSTN calls fail](#pstn-calls-fail) |
| `486 Busy Here`, `603 Decline` | The callee's phone | The callee refused | Nothing wrong with the network |
| `488 Not Acceptable Here` | A phone, or the gateway | No codec in common | The codecs offered in the SDP. Carriers usually need G.711; transcoding happens on the gateway |
| `500 …` | I-CSCF or S-CSCF | An HSS query failed (LIR, MAR) or forwarding failed | Health, and [A Diameter peer is down](#a-diameter-peer-is-down) |
| `503 Service Unavailable (SBC failure)` | P-CSCF | The P-CSCF couldn't set up media with rtpengine | The **Media (rtpengine)** card on Health and the Media logs |
| `503` with `Retry-After: 30` | S-CSCF | The PSTN gateway is down | The PSTN gateway card on Health |
| `503 Service not available` | I-CSCF | No S-CSCF or HSS connection | Health |
| `BYE` after answer, "no QoS" | P-CSCF | Rx failed and QoS was required for the call | [A Diameter peer is down](#a-diameter-peer-is-down) |

**Dashboards**: on **IMS overview**, the INVITE answer ratio and the SIP final responses by class show whether this is one call or a trend.

## One-way or no audio

Signalling works but audio doesn't flow in one or both directions. Audio goes phone to rtpengine to the other phone (or to the PSTN gateway), on its own path, so look at the media addresses rather than the SIP routing.

1. **Check the SDP in the trace.** Click the INVITE and the `200 OK`: the `c=` address and `m=audio` port shown to each phone should be rtpengine's (the media address in IMS setup), not the other phone's. If a phone sees a loopback or management address, check the media address in IMS setup.
2. **Check the return route to the UE pool.** If the host has no route to the UE pool through the packet core, audio toward phones goes out the default route and is lost while audio from phones arrives fine: the classic one-way audio. See [Routing](/docs/network/routing#ue-pool-routing).
3. **Check the firewall.** The RTP range (20000–30000 by default) must be open to `@ue`. Look for drops in the Live log with the **Firewall** function.
4. **Check rtpengine.** Health's **Media (rtpengine)** card, and the **IMS: Media (rtpengine)** dashboard: sessions, packets in and out, packet loss. A session with packets in only one direction confirms which leg is broken.
5. **For PSTN calls**, see the gateway and carrier checks in [PSTN calls fail](#pstn-calls-fail): carriers often send media from different addresses than signalling, and NAT needs the trunk's **Public address**.
6. **Test with `*998`** (echo) and `*997` (parrot): echo tests both directions, parrot tests the phone's uplink on its own.

Poor rather than missing audio (choppy, robotic) shows on the media dashboard as low MOS, high jitter or packet loss; check the radio and the packet core's QoS (dedicated bearer), see [QoS and policy](/docs/ims/qos-and-policy).

## PSTN calls fail

Start a trace with **PSTN GW** selected so both of the gateway's legs and the carrier appear, then check the PSTN Breakout page's carrier status and the **IMS: PSTN breakout** dashboard.

**Outbound calls (to the PSTN)**

| What you see | Meaning | What to check |
|---|---|---|
| `404` from the gateway | No route matched the number | Routes and their prefixes and lengths; how the number was normalised. See [Numbering and routes](/docs/pstn/numbering-and-routes) |
| `503` from the gateway | A route matched but no carrier was available: all disabled, unregistered, unreachable or at their channel limit | Carrier status; the **Carrier trunks** row of the PSTN dashboard |
| `401` or `407` from the carrier, repeated | Wrong trunk credentials | The carrier's username, password and realm |
| `403` from the carrier | Not allowed: wrong source address (IP authentication), caller ID not owned by you, or destination not in your plan | Your trunk address on the carrier's allow-list; the caller ID (a DID you own); the carrier account |
| `404` or `484` from the carrier | Number format the carrier doesn't accept | The carrier's **number format** (E.164, national…) and tech prefix |
| `480`, `408`, `486` from the carrier | No answer, timeout, busy | Usually the far end; retry another number |
| `380` from the S-CSCF for 911 or 933 | Emergency calls are refused by design | See [Emergency calls](/docs/pstn/emergency) |

**Inbound calls (from the PSTN)**

- **Nothing in the trace**: the carrier's INVITE didn't arrive or was dropped. Check the carrier's addresses (the firewall's `@carriers` set allows only them; host names are resolved only when the firewall is rebuilt), firewall drops in the Live log, and that the carrier sends to your trunk address and port.
- **The IMS refuses the number** (`604` from the I-CSCF on the ladder; the carrier usually sees `404`): the dialled number isn't a DID and isn't a subscriber's MSISDN. Add a DID mapping. See [DIDs](/docs/pstn/dids).
- **`480` back to the carrier**: the subscriber isn't registered.

**Registration-auth carriers**: the carrier status shows whether the trunk is registered. Rejected registrations are retried every 5 minutes and other failures every minute, so a corrected password can take that long to show.

**Logs**: the **PSTN gateway** function, filtered by the Call-ID or number.

## A Diameter peer is down

Diameter connects the CSCFs to the HSS (Cx) and the P-CSCF to the PCRF (Rx, for 4G policy). A closed peer breaks registrations (Cx) or dedicated bearers (Rx).

1. **Health**, the **Diameter peers** section of the P-, I- and S-CSCF cards, shows each connection: who, where, and whether it is open. Under a peer that is down, EasyIMS prints the **cause** in one line, and **How this was found** opens the evidence: which resolver answered for the peer's name, the route this host uses to reach it (interface, gateway and where the route came from: connected, static, OSPF, BGP or a default route), and a TCP or SCTP connection test (refused, no answer, or connected). The same line appears in the problem list on Health and on the Overview.
   - **"leaves by the default route (the management link)"**: no route to the peer's network was learned, so its traffic goes out of the management interface. Look at **Network → Dynamic routing → Status**: an OSPF neighbor stuck in ExStart or Exchange is usually an MTU mismatch between the two ends of the transit link.
   - **"refused"**: the host is reachable but nothing listens on the port: the peer's service isn't running.
   - **"no answer"**: a firewall, the host is down, or there is no way back to this host.
   - **"connects, but the peer is not in an open state"**: the transport works, so the capabilities exchange fails: check identities and realms on both ends.
2. **Cx peers** (I-CSCF and S-CSCF to the HSS) are on loopback. If they are down, the HSS is usually not running: check its Health card and the **HSS** logs (database connection, configuration errors).
3. **Rx peer** (P-CSCF and PCRF): the PCRF connects to the P-CSCF's Rx port (3871) on its core-facing address (the UE-facing address unless you moved Rx, see [Service addresses](/docs/network/service-addresses)), or the P-CSCF to the PCRF, depending on the packet core. Check:
   - the PCRF's address and port in IMS setup;
   - that the PCRF is configured with the P-CSCF as a peer, with the same Diameter identity and realm on both sides;
   - that the PCRF's address is in the firewall's `@core` set (EasyIMS adds the configured peer automatically);
   - routing between the host and the PCRF.
4. **Logs**: the P-CSCF, I-CSCF or S-CSCF function; look for peer state changes, "connection refused" and "unknown peer" messages.
5. **Dashboard**: **IMS: HSS and Diameter** shows request rates, answers and errors per interface.

With Rx down, calls still connect but without a dedicated bearer, or are released if QoS is required. With packet capture on, the trace shows the Diameter exchanges with their result codes.

**Rx signalling lost** on the P-CSCF card counts phones whose signalling path the PCRF reported lost (a RAR saying the signalling bearer was lost or released) or ended (an ASR, when the phone's IMS PDN connection ended). The P-CSCF then drops that registration and the phone registers again. A few are normal (a phone detaching); many point at the packet core dropping the IMS bearer. Search the P-CSCF logs for `signalling bearer` and `aborted signalling`.

## N5 errors

On 5G (NR), the P-CSCF asks the PCF for QoS over N5 (HTTP/2) instead of Rx. N5 requests show in the trace as **N5** rows between the P-CSCF and the PCF, with their HTTP status.

| What you see | Meaning | What to check |
|---|---|---|
| No N5 rows for a 5G phone | The P-CSCF treats the phone as LTE (Rx) or N5 isn't configured | Policy settings in IMS setup; the phone's access type in the REGISTER (`P-Access-Network-Info`) |
| Connection refused or timeouts | The PCF isn't reachable | The PCF address and port in IMS setup; routing; the PCF is running |
| `400` or `403` | The PCF refused the request | The PCF's logs; that the IMS data network and the subscriber's policy exist on the packet core |
| `404` on create | The PCF has no PDU session for that UE address | The UE's address in the SDP and the IMS PDU session on the packet core |
| `404` on delete | The session was already gone | Harmless |
| `201`, but the 5G phone hangs up about 6 s after answering | The PCF accepted, but the voice QoS flow never reached the phone: the gNB refused it (the AMF logs `No PDUSessionResourceModifyListModRes`), or the phone rejected the PDU session modification (the SMF logs `Unknown message [205]`) | Whether the phone has voice over NR turned on: many phones (Pixels on test PLMNs such as 001/01) don't, and the gNB then refuses the 5QI 1 flow. Turn VoNR on in the phone, or have the RAN use EPS fallback to LTE for voice. |

An N5 failure doesn't drop the call: the P-CSCF logs "N5 QoS authorization failed for call … proceeding WITHOUT a dedicated bearer" and the call continues as best effort. Search the P-CSCF logs for `N5`. See [QoS and policy](/docs/ims/qos-and-policy).

## Still stuck

- Download the dialog as **pcap** from the trace and open it in Wireshark.
- Download the logs of the components involved around the time (Live log, **Download**).
- Check the [audit log](/docs/operations/audit) for changes made just before the problem started, and [roll back](/docs/operations/configuration-and-deploy#version-history-and-rollback) if one caused it.

## See also

- [Call trace](/docs/operations/call-trace)
- [Logs](/docs/operations/logs)
- [Observability](/docs/operations/observability)
- [Registration and security](/docs/ims/registration-and-security)
- [Calls and media](/docs/ims/calls-and-media)
