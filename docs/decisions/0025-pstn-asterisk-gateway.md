# ADR-0025: PSTN breakout through an Asterisk gateway, with the S-CSCF as BGCF

- **Status:** Accepted (owner, 2026-12-11: approved the design in research note 14 and answered its open questions). Built 2026-12-12. Tested in the dev lab against a simulated carrier (SIPp): outbound calls, an inbound call to a DID, and `999`. Not tested yet with a real SIP trunk
- **Date:** 2026-12-12
- **Deciders:** project owner, architect
- **Research** (local notes, not published): `14-pstn-breakout-and-short-codes.md` (it calls this decision "ADR-0023", a number since taken by dynamic routing), `06-pstn-interconnect.md` (partly corrected by note 14)
- **Plan:** [roadmap.md](../implementation/roadmap.md) Phase 6
- **Supersedes:** [ADR-0007](0007-pstn-kamailio-sbc.md) and [architecture 07](../architecture/07-pstn-interconnect.md)
- **Amends:** ADR-0006 (no `rtpengine@interconnect`: the gateway is the TrGW and transcodes), ADR-0020 (the emergency response and the test number), ADR-0022 (its PSTN row: the S-CSCF hand-off fixes apply to the Asterisk gateway)

## Context

Subscribers must reach PSTN numbers through SIP trunks, and DIDs must reach subscribers. ADR-0007 planned a Kamailio proxy SBC/BGCF (`kamailio@sbc`) plus `rtpengine@interconnect` for transcoding. Two of its premises did not hold up (research note 14):

- **AMR in Asterisk.** Ubuntu 26.04's `asterisk-modules` 1:22.5.2 ships `codec_amr.so` and `res_format_attr_amr.so`; Debian has bundled `traud/asterisk-amr` since 2021. ADR-0007 rejected Asterisk partly because "Ubuntu Asterisk has no AMR".
- **What the scripts were debugged against.** The VM 103 S-CSCF already sent every unregistered target to dispatcher set 1. Its fixes (self-relay recovery, the I-CSCF in-dialog relay, rtpengine handling of B2BUA dialogs, the Request-URI domain fix) were debugged live against an Asterisk B2BUA on 127.0.1.4 that calls back in through the I-CSCF. A proxy SBC would be a new, untested path under them.

Also:
- Test short codes need something that answers a call and plays media. rtpengine can echo and play media but cannot answer an INVITE, and Kamailio is a proxy.
- ADR-0007's transcoding needed `libavcodec-extra` (GPLv3), which replaces `libavcodec` system-wide.
- A proxy cannot originate PRACK or session refreshes, so it can't terminate 100rel or session timers per leg.

**Owner decisions (2026-12-11)**, from note 14's open questions:
- Asterisk 22 from the Ubuntu archive is the gateway. MMTel services stay in the Kamailio TAS.
- USA numbering. Any SIP trunk carrier, so both registration and IP-authenticated trunks.
- No 911 routing. `999` stands in for 911 in emergency-routing tests: answered locally, never sent to a carrier.
- AMR transcoding on by default, with a licence notice.
- MSISDNs are not DIDs: an inbound DID → subscriber map, and outbound caller ID = the subscriber's DID, else the MSISDN.
- The trunk may share the UE-facing NIC or use its own; both must work.
- Short codes `*991`–`*999`, open to all subscribers.

## Options considered

| Option | Pros | Cons |
|---|---|---|
| Kamailio SBC/BGCF + `rtpengine@interconnect` (ADR-0007, note 06) | Same stack as the core. Table-driven with RPC reloads. `topoh`, `pike`, `secfilter` at the edge | Its "no AMR in Asterisk" argument is wrong. Transcoding needs the system-wide `libavcodec-extra` (GPLv3) swap. Cannot answer short codes, so Asterisk is needed anyway. Cannot originate PRACK or refreshes. +1 Kamailio and +1 rtpengine, on a path the live-debugged scripts never saw |
| **S-CSCF as BGCF + one Asterisk 22 gateway (IBCF/MGCF + TrGW B2BUA)** | The design the CSCF fixes were debugged against, and the one the owner's open5gs-nms ran with real handsets, DIDs and a trunk. Archive packages, AMR included. 100rel, timers, DTMF and identity trust per leg. Short codes are native dialplan. A B2BUA hides topology by nature. One more process | No preconditions. No CPS limiter (nftables instead). No offline config validator. A second SIP stack to keep patched. Transcoding CPU |
| Kamailio SBC in front of Asterisk | Best edge security (pike, pipelimit, secfilter, TLS) plus Asterisk's B2BUA features | Two signalling elements on every call; more than a small appliance needs today |
| Kamailio + FreeSWITCH B2BUA | Strong B2BUA and media server (the jambonz pattern) | Not in the Ubuntu archive, and SignalWire's packages need a personal access token, so EasyIMS would build and pin its own `.deb` with `mod_amr`/`mod_amrwb`. Nothing in the scripts was debugged against it |
| Kamailio only, straight to the carrier's SBC | Fewest parts; no media element besides rtpengine | Leaves transcoding to the carrier, and SIP trunks typically offer G.711 (sometimes G.722), not AMR. No short codes. IMS headers and internal addresses reach the carrier unless scripted away. Registration trunks need `uac`. No per-leg PRACK or timers |

## Decision

**The S-CSCF is the BGCF, and one Asterisk 22 from the Ubuntu archive is the PSTN gateway** (IBCF/MGCF and TrGW B2BUA). It also answers the test short codes. A `kamailio@sbc` in front of the trunks (option 3) is an optional later hardening step, not part of the core path.

1. **Gateway.** Packages `asterisk`, `asterisk-modules`, `asterisk-core-sounds-en-wav`. EasyIMS renders every file the gateway reads (`modules.conf`, `pjsip.conf`, `pjsip_wizard.conf`, `extensions.conf`, `rtp.conf`, `logger.conf`, `cdr.conf`, `manager.conf`, `http.conf`, `prometheus.conf`, `hep.conf`) plus a systemd drop-in that starts it after BIND and the I- and S-CSCF.
   - On by default with no carriers: short codes work out of the box, and there is no billing risk.
   - **IMS side:** `ibcf.<domain>` on 127.0.1.4:5060 (must be loopback), which is S-CSCF dispatcher set 1. Calls into the IMS use the I-CSCF as `outbound_proxy`. Only the S-CSCF and I-CSCF addresses match the `ims` endpoint.
   - Media is advertised on the media address, never loopback. RTP uses 32000–35999, validated against rtpengine's range.
   - `modules.conf` has `autoload=no` and an explicit list. `bridge_native_rtp` is never loaded (it dropped media on one leg).
   - DNS gets `ibcf.<domain>` A and SRV records. There are no `bgcf.` or `mgcf.` names: the BGCF is inside the S-CSCF.
2. **S-CSCF as BGCF.** `route[PSTN_handling]` runs for every initial INVITE from `route[FINAL_ORIG]`; its site-specific parts are generated into `pstn.cfg`.
   1. `route[EMERGENCY]`: `urn:service:sos` and the emergency numbers (911 and 933 by default) get the configured response, by default **380 with an `application/3gpp-ims+xml` alternative-service body of type `emergency`**, so the UE tries another domain. They are never routed.
   2. `tel:` becomes `sip:`. The `phone-context` comes off the user part (now also for `user=dialstring`), and `route[NORMALISE_RURI]` turns the number into international digits without `+`, the form MSISDNs are stored in.
   3. Short codes (`*`, `#`, `%23`) go straight to the gateway.
   4. A callee registered on this S-CSCF is routed as usual. Anything else goes to the I-CSCF for an LIR. A subscriber the HSS knows but who is offline gets **480** from `route[FINAL_TERM]`. A number the HSS doesn't know comes back as 604 "HSS User Unknown", and `failure_route[ONNET_failure]` sends it to the gateway. There is no ENUM: no zone exists, and the old query went to the public `e164.arpa` tree.
   5. `route[PSTN]` selects dispatcher set 1, saves `$dlg_var(pstn_target)` for self-relay recovery, and adds `P-Early-Media: sendrecv` to 18x replies with SDP. `failure_route[PSTN_failure]` tries the next gateway only on a timeout or 503; any other answer goes back to the caller. Gateway down: 503 with `Retry-After: 30`. Gateway off: 404.
3. **Numbering.** One site plan, USA by default: country code 1, 10-digit national numbers, trunk prefix 1, international prefix 011. The S-CSCF and the gateway normalise the same way. Each carrier has an egress format (`+E.164`, international digits or national) and an optional tech prefix.
4. **Calls out** (`[from-ims]`): emergency guard (a second refusal, cause 21) → short codes → caller lookup → routes in order → one subroutine per carrier.
   - **Caller ID:** the MSISDN comes from the identity the IMS asserted. The CLI is the subscriber's DID marked for caller ID, else the MSISDN.
   - **Routes** match a prefix and a length range on the normalised number. Their carriers are tried in order, moving on only when one can't take the call (`CHANUNAVAIL`, `CONGESTION`), never after busy or no answer. No match: cause 1 (unallocated). **There is never a catch-all to a carrier.**
   - Each carrier subroutine enforces the channel limit (`GROUP_COUNT`) and writes the number and CLI in the carrier's egress format.
5. **Calls in** (`[from-carrier-<id>]`): normalise, map the DID to its subscriber (a number with no mapping is taken as an MSISDN), and dial `sip:<msisdn>@<domain>` through the I-CSCF. Carrier contexts reach subscribers only, never another carrier.
6. **Carriers.** One `pjsip_wizard.conf` block each.
   - Registration trunks (`sends_registrations`, `sends_line_with_registrations`) or IP-authenticated ones (`identify/match` from the hosts plus extra CIDRs). UDP, TCP or TLS (server certificate verified); SDES-SRTP only with TLS; a NAT public address with `local_net`.
   - Codecs ulaw, alaw, g722 (g729 and opus allowed). DTMF RFC 4733, in-band or INFO. 100rel `peer_supported`, session timers, OPTIONS keepalives.
   - `trust_id_outbound` per carrier: only a trusted carrier gets the caller's identity on a withheld call.
   - The trunk binds a host address, port 5080 by default (5081 for TLS). It may share the P-CSCF's address on another port, or use its own NIC.
   - Passwords are write-only in the API, encrypted in the secret store, and rendered through a `«secret:…»` placeholder into a file only `root:asterisk` can read.
7. **IMS leg media.** With transcoding on, the IMS side gets AMR-WB, AMR, G.722 and G.711. Answers carry one codec (`incoming_call_offer_pref=remote_first`, `asymmetric_rtp_codec=no`, the one-way-audio fix from the owner's NMS). Offers to UEs list every codec (`local_merge`), because many handsets do AMR only. With transcoding off, `codec_amr` is not loaded and the IMS side gets G.722 and G.711 only.
8. **Short codes**, answered by the gateway and open to all subscribers: `*999` read back my number (the asserted identity, then the CLI carriers would see), `*998` echo, `*997` parrot, `*996` DTMF readback, `*995` 1004 Hz tone, `*994` speaking clock, `*993` call me back (once a minute per caller), `*992` ringback and early media, `*991` line quality (RTCP jitter and loss), and `999`, the emergency routing test. Two more actions: alias and reject.
9. **Toll-fraud and safety rules**, in the site validator and unit-tested:
   - a route never matches an emergency number or a short code, and a route without a prefix needs at least 7 digits;
   - a short code or DID is never an emergency number; codes and DIDs are unique; a subscriber has at most one caller-ID DID;
   - every route names existing carriers.
10. **Firewall.** A `@carriers` set holds each enabled carrier's hosts (names resolved when the ruleset is built) and extra CIDRs. A trunk's SIP port is open only to `@carriers`, and **an empty set means nobody**, unlike the other sets. The gateway's RTP range is open on each trunk address, guarded by Asterisk's `strictrtp`. 127.0.1.4:5060 is local only.
11. **Operation.**
    - Settings are the IMS site's `pstn` section, served at `/api/v1/pstn` (read, save, deploy, live status, test a number). The config engine lists the gateway as a component; the dialplan is Advanced-only.
    - A deployment that changes only the gateway reloads it and leaves the IMS running. A change to `modules.conf`, `rtp.conf`, `http.conf` or the drop-in restarts it, which drops PSTN and short-code calls.
    - Status (registrations, endpoints, channels) comes from an allow-list of read-only `asterisk -rx` commands run by the agent, with secret-looking lines dropped. AMI stays off.
    - A health card, `res_prometheus` on 127.0.0.1 with a Grafana PSTN dashboard, syslog into the journal, CSV CDRs.
    - **Call trace:** `res_hep_pjsip` mirrors every SIP message on both sides to the loopback HEP collector (127.0.10.80:9060) with capture id 104. It has no runtime switch, so the collector keeps it only while a trace with the PSTN gateway selected is running.

## Consequences

- PSTN breakout and the short codes come from one process that the CSCF scripts were already built for. `kamailio@sbc`, `rtpengine@interconnect` and the `libavcodec-extra` swap are not built. The system overview and NF inventory still show them; this ADR wins where they conflict.
- PSTN calls cross two media relays (rtpengine at the P-CSCF, then Asterisk). Transcoding costs CPU: about 30 fully transcoded calls per core, estimated from the owner's measurement and to be measured in Phase 8.
- **AMR licensing.** Asterisk is GPL-2.0, the AMR glue is public domain, and the opencore-amr and vo-amrwbenc libraries are Apache-2.0. All of them come from the Ubuntu archive and EasyIMS only writes config, which is aggregation under ADR-0021. AMR/AMR-WB patents are a separate question: the setting carries a licence notice, and commercial use needs legal review. The libraries are hard dependencies of `asterisk-modules`, so "transcoding off" means `codec_amr` is not loaded, not that it is absent. EVS is not available.
- **No offline config validator.** Kamailio has `kamailio -c`, BIND `named-checkconf` and nftables `nft -c`; Asterisk has nothing comparable, so the config engine writes its files as reviewed. The site validator and the renderer tests carry the rules, and nothing checks Advanced-mode edits to `/etc/asterisk` before they load. A mistake shows up only at reload or restart, in the journal and in PSTN status and health.
- **Carrier FQDNs are resolved only when the firewall is rebuilt** (an IMS deployment, a network apply or a firewall refresh), not periodically as note 14 planned. If a carrier moves its servers, its calls are dropped until the next rebuild, and a name that doesn't resolve is left out of `@carriers`.
- **HEP self-address quirk.** `res_hep_pjsip` reports a guess for the gateway's own address: the interface the kernel would pick and the first UDP transport's port. Toward the I-CSCF that is 127.0.0.1:5060; toward a carrier it is the host address on port 5060, which is the P-CSCF's. The collector (`fixPSTN` in `internal/tracing`) rebuilds the gateway's side from the peer's, so the ladder puts the gateway and carrier legs in the right columns. A change in what Asterisk reports needs a matching change there.
- Asterisk has no CPS limiter. The firewall limits who reaches the trunk port, and each carrier has a channel limit. Gateway media ports on trunk addresses are open to any source, guarded by `strictrtp`.
- No preconditions on the gateway legs. UEs only list them as `Supported`, and the owner's NMS carried real calls both ways without them.
- CDRs are CSV files (`/var/log/asterisk/cdr-csv`) for now. A CDR view, and ASR/ACD from CDRs, need an importer.
- Everything here stays "built, unverified" until Phase 8: handset short-code dialling (`*`, `#`, `user=dialstring`), `P-Early-Media`, AMR-WB interop with `codec_amr`, failover and the toll-fraud cases in note 14's test plan.
- **Revisit if:**
  - trunks face the open internet with many peers, or need CPS/DoS policing beyond nftables: put `kamailio@sbc` in front (option 3);
  - carriers move servers often enough that periodic FQDN re-resolution by the agent is needed;
  - a carrier or handset needs EVS;
  - a real TAS takes over number interpretation (TS 24.229 §5.7.1.7), or short codes move to iFCs;
  - Asterisk 22 in the archive falls behind on security fixes.
