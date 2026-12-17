---
title: Registration and security
summary: How a phone registers with IMS AKA, how the P-CSCF protects its signalling with IPsec, and the options that control both.
order: 2
routes: [/ims]
settings: ["define:WITH_IPSEC", "define:IPSEC_*", "modparam:ims_ipsec_pcscf", "define:REG_AUTH_DEFAULT_ALG", "define:REG_AUTH_ALLOW_AKAV2", "modparam:ims_auth", "substdef:UE_REGISTRATION_EXPIRES", "define:WITH_NATPING", "modparam:ims_registrar_pcscf", "modparam:ims_registrar_scscf", "modparam:ims_usrloc_pcscf", "modparam:ims_usrloc_scscf"]
tags: [register, aka, akav1-md5, akav2-md5, milenage, ipsec, sec-agree, security-client, security-server, security-verify, 401, sqn, auts, natping, expires]
---

Before a phone can call, it registers: it proves who it is with the keys on its SIM, learns the
route into the network, and sets up IPsec with the P-CSCF so that every later SIP message is
integrity-protected. This page explains each part and how EasyIMS handles it.

## What registration achieves

A REGISTER binds the phone's contact (its IP address and port) to its **public identities** for a
limited time. The answer tells the phone:

- which identities are now registered together (`P-Associated-URI`; the first is the default);
- the route for its future requests (`Service-Route`, which points at its S-CSCF).

On the way in, the P-CSCF adds a `Path` header so that calls *to* the phone come back through the
same P-CSCF. The phone refreshes the registration before it expires, and ends it with a REGISTER
whose expiry is 0.

## IMS AKA: authentication with the SIM

IMS uses the same authentication and key agreement as the packet core (3GPP TS 33.203), run
again for the IMS:

1. The S-CSCF asks the HSS for an **authentication vector** (Diameter MAR). The HSS derives it from
   the subscriber's key K, OPc and a sequence number SQN with the Milenage algorithm: a random
   challenge RAND, a network token AUTN, the expected response XRES, and two session keys, CK and
   IK.
2. The S-CSCF answers the REGISTER with **401 Unauthorized**, carrying RAND and AUTN.
3. The phone's ISIM (or USIM) checks AUTN, which proves the network knows K and that the challenge
   is fresh, and computes RES and the same CK and IK.
4. The phone registers again with RES; the S-CSCF compares it with XRES.

Authentication is mutual: the phone rejects a network that doesn't know its key. If the SIM finds
the sequence number out of range, it answers with a resynchronisation token (AUTS) instead of RES,
and the S-CSCF asks the HSS to resynchronise.

The algorithm name in SIP is **AKAv1-MD5**.

**AKAv2-MD5.** Some phones ask for Digest AKAv2-MD5 (RFC 4169) instead, for example some Samsung
phones when they don't set up IPsec. It runs the same AKA with the same SIM keys. The difference is
the digest password: AKAv1 uses RES, while AKAv2 uses a value derived from RES, IK and CK, so the
answer also proves the phone holds the session keys. With **Accept AKAv2-MD5 phones** on (the
default), the S-CSCF challenges such a phone with AKAv2-MD5, and pyHSS works out the password from
the same vector.
<!-- verify: kamailio_scscf.cfg route[REGISTER] sets $avp(alg) = "AKAv2-MD5" under REG_AUTH_ALLOW_AKAV2; pyHSS patch 0007 akav2_vector -->

## IPsec and sec-agree

The keys from AKA are also used to protect the signalling between the phone and the P-CSCF.
The phone and the P-CSCF negotiate this with the security agreement headers of RFC 3329:

| Header | Sent by | Carries |
|---|---|---|
| `Security-Client` | Phone, first REGISTER | Its SPIs, its protected ports, the algorithms it supports |
| `Security-Server` | P-CSCF, in the 401 | The P-CSCF's SPIs, ports and chosen algorithms |
| `Security-Verify` | Phone, every later request | A copy of `Security-Server`, so a downgrade can be detected |

When the 401 passes through the P-CSCF, the P-CSCF takes CK and IK out of it, creates the
security associations, and sends the phone only RAND and AUTN. From then on the phone sends SIP from
its protected client port to the P-CSCF's protected server port, inside ESP in transport mode, and
receives on the reverse pair.

![Registration with AKA and IPsec](img/ims-registration.svg "The first REGISTER is challenged; the P-CSCF sets up IPsec on the 401; the second REGISTER arrives protected and is accepted.")

## How EasyIMS does it

**The path.** The P-CSCF adds `Path` and `P-Visited-Network-ID` and relays the REGISTER to the
I-CSCF, which picks the S-CSCF with the HSS (UAR). The S-CSCF challenges with a vector from the HSS
(MAR), and on success registers the user and downloads the profile (SAR).

**IMS AKA only.** The S-CSCF challenges every REGISTER with the **Authentication** setting:
HSS-Selected (the default) lets the HSS choose, and pyHSS chooses AKAv1-MD5; AKAv1-MD5 asks for it.
A REGISTER that asks for AKAv2-MD5 is challenged with AKAv2-MD5 while **Accept AKAv2-MD5 phones** is on.
A REGISTER that names any other algorithm is refused with `403 Authentication scheme not supported`.
Plain digest (MD5) clients therefore can't register. MD5 isn't offered: pyHSS answers an MD5
request with the subscriber's secret key K as the digest password, which would hand K to the
S-CSCF, and digest gives no keys for IPsec.

**IPsec at the P-CSCF.** With IPsec on, the P-CSCF:

- creates the security associations when the 401 passes, and answers `503` if it cannot;
- prefers **integrity protection without encryption** (`ipsec_preferred_ealg` is `null`), the usual
  choice in VoLTE networks because the radio is already encrypted; the integrity algorithm is taken
  from the phone's offer (HMAC-SHA-1-96, HMAC-MD5-96, or AES-GMAC with the EasyIMS build);
- forwards every later request and reply for that phone through its tunnel;
- removes `Security-Verify` and the `sec-agree` option tags before requests go deeper into the core.

CK and IK are removed from the 401 whether IPsec is on or off.

> [!NOTE]
> **IPv4 only.** EasyIMS doesn't support an IPv6 P-CSCF yet: its IPsec listener and its Rx and N5
> connections are IPv4 only, and the I-CSCF and S-CSCF listen on IPv4. IMS setup and Service
> addresses refuse an IPv6 address for the P-CSCF, its core-facing address, the I-CSCF and the
> S-CSCF. Keep the IMS APN/DNN IPv4-only in the packet core.

**Plain SIP still works.** A REGISTER without `Security-Client` is handled as plain SIP even when
IPsec is on, which keeps test clients usable. There is no switch that *requires* IPsec.

**QoS at registration.** With Rx on, the P-CSCF asks the PCRF to watch the phone's signalling bearer
once it is registered (an AAR for the signalling path). If that request fails, registration still
succeeds. If the PCRF later tears that session down, for example because the phone detached, the
P-CSCF deletes the registration. With N5 also on, phones on NR skip the Rx request. See
[QoS and policy](/docs/ims/qos-and-policy).

**Registration state (reg event).** After registering, the phone and the P-CSCF each subscribe to
the registration state at the S-CSCF. The S-CSCF answers with its own address as `Contact` (the
EasyIMS build of its registrar), so refreshes and the final un-subscribe go straight back to it.
The I-CSCF answers `481` to an in-dialog request that isn't routed through it, rather than
treating it as a new request.
<!-- verify: packaging/kamailio patch 0010 (ims_registrar_scscf subscribe_reply Contact = scscf_name); kamailio_icscf.cfg has_totag() guard -->

**Keep-alives.** With NAT pings on, the P-CSCF sends a SIP `OPTIONS` to every registered phone every
30 seconds, to its protected port when it uses IPsec, over the transport the phone registered with. After more than 10 failed pings in a row
(about five and a half minutes) it removes the registration and its IPsec tunnels.

**Restarts.** Registrations and IPsec tunnels survive a restart of the P-CSCF: they are stored in
the P-CSCF's database and restored on start, and the NAT pings resume for the registered phones
only (not for contacts that had already de-registered).

**De-registration.** When a phone de-registers, or its registration expires or is removed, the
P-CSCF deletes its tunnels, stops pinging it, and ends its policy sessions. When the network has
already ended a registration (**De-register** on the subscriber's page, an HSS request, expiry) and
the phone missed the notification, its own de-REGISTER later gets `481` from the S-CSCF: there is
no registration left to end (TS 24.229 5.4.1.4.1).

## Why EasyIMS builds its own P-CSCF modules

The Kamailio packages in Ubuntu ship IMS modules with IPsec defects that matter in practice: SAs
and SPIs leak when phones re-register from ports other than 5060, until every REGISTER fails with
503; re-authentication can re-use SPIs that are still in use; the only clean-up wipes every
tunnel.

The installer therefore compiles the P-CSCF's IPsec, registrar, location and QoS modules
(`ims_ipsec_pcscf`, `ims_registrar_pcscf`, `ims_usrloc_pcscf`, `ims_qos`) from a pinned upstream
Kamailio version that has the fixes. The same build recompiles some of the packaged modules with
EasyIMS's patches, which all three CSCFs load: no authentication secret in the logs (`ims_auth`,
`auth`), Diameter, registrar and dialog fixes (`cdp`, the S-CSCF's `ims_registrar_scscf` and
`ims_usrloc_scscf`, `ims_dialog`), online charging (`ims_charging`), and `nghttp2` for the PCF's
N5 notifications. They are installed in `/usr/lib/easyims/kamailio` and loaded in preference to the
packaged ones. You never build or upgrade them yourself.

## Options in the interface

### IPsec (step 2, Addresses)

| Option | Default | What it does | When to change |
|---|---|---|---|
| IPsec (3GPP TS 33.203) | on | Turns sec-agree and IPsec on at the P-CSCF (`WITH_IPSEC`). | Off only for test clients that can't do IPsec. VoLTE handsets expect it. |
| Protected client port | 5100 | First port of the P-CSCF's protected client range. | Only to avoid a clash. |
| Protected server port | 6100 | First port of the protected server range. | Only to avoid a clash. |
| Port pairs | 10 (1 to 1000) | How many ports each range spans, and so how many tunnel port pairs can be in use at once. | Raise it with the number of phones. |

The ranges are client port to client port + pairs - 1, and the same from the server port, on UDP
and TCP. The firewall opens them, and ESP, for the UE pools automatically.

### Registration (step 4, Services)

| Option | Default | What it does |
|---|---|---|
| Authentication | HSS-Selected | The algorithm the S-CSCF challenges every REGISTER with (`REG_AUTH_DEFAULT_ALG`). HSS-Selected asks the HSS to choose (pyHSS: AKAv1-MD5); AKAv1-MD5 asks for IMS AKA. A site saved with MD5 is moved to AKAv1-MD5. |
| Accept AKAv2-MD5 phones | on | A REGISTER that asks for Digest AKAv2-MD5 (RFC 4169) is challenged with it (`REG_AUTH_ALLOW_AKAV2`) instead of refused with 403. Off refuses those phones. Phones that ask for AKAv1-MD5, or name no algorithm, always get the Authentication setting. |
| Maximum registration time (s) | 7200 (60 to 604800) | The longest registration the CSCFs accept; phones asking for more get this. The same value sets related timers in all three CSCFs. |
| Keepalive pings | auto | The P-CSCF's `OPTIONS` ping to registered phones every 30 s (`WITH_NATPING`); a phone that stops answering is de-registered after ten missed pings. **Auto** pings only phones that registered without IPsec, typically softphones behind NAT, whose idle connection would otherwise go stale (`NATPING_SKIP_IPSEC`). Phones with IPsec don't need it: requests reach them through their protected ports, and the packet core ends a phone's registration when its data session goes (Rx or N5). **All phones** pings every phone; each ping wakes an idle phone's radio, which costs battery. **Off** sends none. |

> [!NOTE]
> Both choices give IMS AKA with pyHSS. HSS-Selected sends the HSS the scheme `Unknown`; pick
> AKAv1-MD5 if your HSS answers that with an error.
> <!-- verify: S-CSCF route[REGISTER] challenges with REG_AUTH_DEFAULT_ALG and refuses other algorithms with 403 (kamailio_scscf.cfg) -->

The TCP worker counts are on the same card; see [IMS architecture](/docs/ims/architecture#registration-workers-step-4).

## Best practices

- **Keep IPsec on** for real phones. Many VoLTE handsets won't register without it, and it protects
  the core against spoofed signalling from the UE pool.
- **Size the port pairs for your phones.** Each phone registered over IPsec holds a pair, and a
  re-registration briefly needs a second one. Set the value to at least twice the number of phones
  you expect at once. Too few pairs show up as `503` answers to REGISTER.
- **Keep the registration time moderate.** Shorter times find vanished phones sooner but cost
  signalling; the default of two hours, with NAT pings and Rx watching the bearer, is a good balance.
- **Keep the same keys on both sides.** Import subscribers from Open5GS rather than typing keys.
- **Read failures in the SIP trace first.** The ladder shows whether the 401 was sent, whether the
  second REGISTER arrived protected, and what the S-CSCF answered.

## Common mistakes

| Symptom | Likely cause |
|---|---|
| No REGISTER at all | The phone has VoLTE off, has no `ims` session, or got another P-CSCF address. See [Packet core integration](/docs/ims/packet-core-integration). |
| 401 sent, no second REGISTER | The phone rejected the challenge: K or OPc differ between the SIM and the HSS. |
| Second REGISTER never arrives | IPsec traffic doesn't reach the P-CSCF: ESP or the protected ports are blocked, or the UPF NATs the UE pool. |
| `503` to REGISTER | IPsec tunnels could not be created; often too few port pairs. |
| `403 Authentication scheme not supported` | The client named an algorithm other than AKAv1-MD5 or AKAv2-MD5, such as digest (MD5); only IMS AKA is accepted. A phone asking for AKAv2-MD5 gets this when **Accept AKAv2-MD5 phones** is off. |
| Phone registers, then drops after a few minutes | NAT pings fail (protected ports filtered), or the PCRF ended the signalling session. |
| Registration fails right after a SIM change | SQN out of sync. The S-CSCF resynchronises automatically; if it doesn't, set SQN on the subscriber's page. |

## See also

- [Subscribers and the HSS](/docs/ims/subscribers-and-hss)
- [QoS and policy](/docs/ims/qos-and-policy)
- [Firewall](/docs/network/firewall)
- [SIP trace](/docs/operations/call-trace)
