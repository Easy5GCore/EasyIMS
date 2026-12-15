# ADR-0028: VoWiFi (Wi-Fi Calling): the ePDG stays in the packet core; EasyIMS makes its IMS side Wi-Fi-ready

- **Status:** Accepted; the IMS side is built (the Wi-Fi Calling page, the access-aware P-CSCF, the Wi-Fi QoS policy, the requirements-sheet section). Owner's picks 2026-12-12: target core Open5GS; reference ePDGs vectorcore-ePDG + vectorcore-aaa and osmo-epdg + strongswan-epdg (the community `fix_vowifi_qos_provisioning` and `fix_dns_parse` branches), both first-class. Verified in the dev lab with the software SWu UE through both ePDGs (2026-12-13: attach, Wi-Fi REGISTER, a two-way call). Not verified yet: real phones on Wi-Fi and LTE↔Wi-Fi handover (final acceptance test).
- **Date:** 2026-12-12
- **Deciders:** project owner, architect
- **Research** (local notes, not published): `17-vowifi.md`, `07-open5gs-integration.md`, `08-policy-charging-emergency.md`, `02-hss-pyhss.md`
- **Relates to:** ADR-0003 (pyHSS is IMS-only), ADR-0008 (packet-core boundary), ADR-0009 (Rx/N5), ADR-0011 (exposure), ADR-0017 (DNS), ADR-0020 (emergency), ADR-0024 (components built from source at install time)

## Context

The owner asked four things:
- Can EasyIMS support VoWiFi?
- What would it need?
- Is it packet core or IMS?
- Is it a fit?

[Architecture 02 §6](../architecture/02-network-function-inventory.md#6-explicitly-out-of-scope-for-v1) lists "VoWiFi (ePDG)" as out of scope for v1.

**What VoWiFi needs** (untrusted Wi-Fi access, TS 23.402 / TS 24.302 / GSMA IR.51):

| Function | Domain | Notes |
|---|---|---|
| ePDG: SWu (IKEv2 + IPsec, EAP-AKA) towards the phone, S2b (GTPv2) towards the PGW-C/SMF | **Packet core** | Internet-facing (UDP 500/4500) |
| 3GPP AAA: SWm from the ePDG, SWx to the HSS, S6b from the PGW | **Packet core** | |
| SWx in the HSS that holds the SIM keys and the APN profile | **Packet core** | |
| S2b and S6b in the PGW-C/SMF; Wi-Fi↔LTE handover with IP preservation | **Packet core** | |
| P-CSCF discovery over Wi-Fi: IKEv2 configuration payload, filled from the PGW's APCO | Packet core | The same `smf.p-cscf` list EasyIMS already prescribes |
| The phone registers to IMS **inside the tunnel**. The ePDG asks for the IMS APN (the UE names it in IKEv2 `IDr`), so the PGW/SMF gives the phone an address from the **same IMS APN pool as on LTE** (kept on handover), through the UPF, with IMS-AKA and IPsec sec-agree as on LTE | **IMS** | It adds `P-Access-Network-Info: IEEE-802.11…` and a `Cellular-Network-Info` header |

**What exists (research note 17):**
- **Open5GS** has the core half:
  - S2b, S6b and SWx since v2.3.1;
  - APCO since v2.7.1;
  - VoWiFi→VoLTE handover fixes in v2.7.5;
  - since v2.7.7, the PCRF accepts the P-CSCF's registration-time Rx on Wi-Fi.

  It has **no ePDG, no AAA and no N3IWF**.
- **pyHSS** has no SWx, SWm, STa or S6b. EAP-AKA must come from the core's HSS.
- **osmo-epdg** (Osmocom, AGPL-3.0+, v0.1.2, an Erlang daemon with an embedded AAA plus a strongSwan 5.9.3 fork) is the long-standing open-source ePDG that works with Open5GS, and is a supported target (decision 7). Real phones need fixes that live in forks and issue attachments:
  - strongswan-epdg `master` hard-codes the P-CSCF and DNS address; osmo-epdg keeps the first APN each IMSI attached with until it restarts (the lab found no hard-coded `internet`; this stickiness explains #665), and its `master` mishandles Create/Delete Bearer;
  - it lacks SQN resync and Samsung's legacy P-CSCF attributes;
  - it has no handover indication, no separate voice bearer (one kernel `gtp` tunnel per phone) and no emergency support.

  Its strongSwan fork has no Ubuntu 26.04 package.
- **Newer ePDGs are very young.** vectorcore-ePDG (Go, Apache-2.0, with vectorcore-aaa in Erlang for SWm/S6b/SWx) was created in June 2026 and has one maintainer. It takes the APN from the phone's IDr, asks the PGW for the P-CSCF in APCO, and needs root, kernel ≥ 5.15 and an XDP-capable interface for its GTP-U path. It is a supported target (decision 7). carstenbock/epdg has no licence.
- **N3IWF is not used for Wi-Fi Calling** by phones. AOSP's Iwlan is ePDG-only, and GSMA reports that operators reach the 5GC through ePDGs.
- **Phones:**
  - iPhones do Wi-Fi Calling on the 001-01 test PLMN. Apple treats MCC 999 and US CBRS 315-010 as data-only, so there is no IMS voice there.
  - Pixels need carrier config, through CoIMS with an ARA-M rule on the SIM, or root.
  - Samsung works only on PLMNs it recognises.
  - On every phone, the Wi-Fi network's DNS must resolve `epdg.epc.mnc<MNC>.mcc<MCC>.pub.3gppnetwork.org`, or the phone needs a static ePDG address. Android ignores the SIM's EF_ePDGId.

**Constraints:**
- EasyIMS never installs or configures a packet-core function (ADR-0008).
- pyHSS is IMS-only (ADR-0003).
- Emergency calls are unsupported (ADR-0020).
- Every setting is in the GUI (ADR-0014).
- No Docker at runtime.

## Options considered

| Option | Pros | Cons |
|---|---|---|
| A. Skip VoWiFi | No cost | Operators who add an ePDG anyway hit IMS-side problems: Rx on Wi-Fi, iPhone TCP, no way to see which UEs are on Wi-Fi. Nothing in EasyIMS helps them |
| **B. Wi-Fi-ready IMS, external ePDG** | Small (≈ 2–3 engineer-weeks). Keeps ADR-0008 and ADR-0003. Works with any standards ePDG, open or commercial | The operator builds and runs the ePDG. EasyIMS can't fix ePDG bugs. Handset enablement stays the operator's problem |
| C. EasyIMS owns an optional ePDG + AAA module | One GUI for everything | Breaks ADR-0008. Still needs Open5GS changes (two Diameter peers, PCC rules). Carries patched forks (osmo-epdg) or a six-month-old single-maintainer project (vectorcore). An internet-facing IKE endpoint and kernel GTP/XFRM beside the P-CSCF's SAs. ≈ 7–10 wk build + 3–4 wk device testing, for few usable handsets |
| D. EasyIMS owns a "local breakout" Wi-Fi gateway (own address pool straight to the P-CSCF, local Milenage, no S2b) | No Open5GS change at all | Non-standard. A third copy of the SIM keys and a third SQN source. No handover. Stale LTE sessions and contacts when the phone also uses the core. It is a different product (Wi-Fi-only test lines) |
| E. 5G N3IWF (free5GC) | The 5GC-native standard | Phones don't use it for Wi-Fi Calling. Open5GS has no non-3GPP 5GC support |

## Decision

**Option B.** VoWiFi is a packet-core feature. EasyIMS does not install or configure an ePDG, 3GPP AAA, SWx, S2b or S6b, and ADR-0008 stands. EasyIMS makes its IMS side behave correctly for Wi-Fi Calling UEs and tells the operator exactly what the core and the Wi-Fi network must provide.

1. **P-CSCF access awareness.**
   - The per-UE access record (today NR or not, from `P-Access-Network-Info`) becomes **NR / LTE / Wi-Fi**. Wi-Fi is recognised from `IEEE-802.11*`, `3GPP-WLAN` or `untrusted-non-3GPP-VIRTUAL-EPC`.
   - It feeds policy, trace and the UI.
2. **QoS for Wi-Fi UEs**, a new policy setting:
   - **off** (default): no per-call Rx/N5 for Wi-Fi UEs, so calls use the default bearer;
   - **same as cellular**: Rx, then N5.

   osmo-epdg has no separate voice bearer (its `master` drops the call on the bearer request), and a failed bearer can end a call; vectorcore-ePDG accepted them in the lab (S2b Create/Delete Bearer, 2026-12-12). Registration-time Rx on Wi-Fi needs Open5GS ≥ 2.7.7.
3. **No Wi-Fi pool.** VoWiFi is not its own APN: the ePDG's tunnel carries the UE's IMS APN, so Wi-Fi UEs come from the IMS pool EasyIMS already routes and allows, with nothing new to declare. (Amended 2026-12-12 at the owner's review: an earlier draft added a "used by Wi-Fi calling" pool flag, which only worked around upstream osmo-epdg forcing every S2b session onto `internet`, issue #665.) Instead, when a REGISTER that says Wi-Fi comes from an undeclared address, the P-CSCF refuses it (403 with a `Warning: 399` that names the cause), records it for a day, and the GUI (Health, the subscriber page, the packet-core checks) explains the likely cause: the ePDG is not honouring the IMS APN. It is never silently accepted. The declared pools are rendered into the P-CSCF configuration at deployment, so a pool change takes effect at the next IMS deployment. Fix the ePDG; if that can't be done, the operator can declare the pool it really uses with the existing UE-pool card.
4. **Transport.** Re-test and fix the P-CSCF's TCP handling for iPhones (`tcp_reuse_port=yes` with `udp_mtu_try_proto=TCP` gives `EADDRINUSE` on the phone's TCP INVITE). The fix must not break other UEs. Wi-Fi makes the TCP switch more frequent, because the tunnel shrinks the path MTU.
5. **IPv6 warning.** Over Wi-Fi the UE prefers IPv6 (IR.51 §5.1), so the GUI warns when the IMS APN is dual-stack and the P-CSCF has no IPv6 access leg. EasyIMS can't see the APN's PDN type in the core: the packet-core checks warn when an IPv6 UE pool is declared and the P-CSCF is IPv4-only, and the requirements sheet asks for an IPv4-only IMS DNN.
6. **Requirements sheet: a "Wi-Fi calling (ePDG)" section**, Open5GS first:
   - Open5GS ≥ 2.7.7;
   - the SMF's S6b `ConnectPeer` and the HSS's SWx `ConnectPeer` for the AAA;
   - PCC rules under the APN the ePDG uses;
   - an IPv4-only IMS DNN and no SNAT;
   - the exact ePDG FQDN record the Wi-Fi LAN's resolver must serve;
   - a handset table.

   A generic, standards-level variant covers other cores and commercial ePDGs.
7. **Reference ePDGs for documentation and the lab** (owner's pick, 2026-12-12), both first-class with Open5GS ≥ 2.7.7, each with its own part of the requirements sheet (APN, P-CSCF through APCO or static, PGW address or discovery, AAA wiring):
    - **vectorcore-ePDG + vectorcore-aaa** (VectorCore Mobile), built from source;
    - **osmo-epdg + strongswan-epdg** in the community-maintained build (the `fix_vowifi_qos_provisioning` and `fix_dns_parse` branches). Docs name its known limits: no handover, no separate voice bearer, no emergency, and the APN kept per IMSI until a restart, which EasyIMS refuses as a wrong APN when it isn't `ims` (decision 3).

    Lab, 2026-12-12 (Open5GS 2.8.0, a software UE, the P-CSCF on VM 110): through both ePDGs the UE got an `ims`-pool address and the P-CSCF from APCO, registered, and called a cellular UE in both directions, ending cleanly. vectorcore-ePDG accepted each call's dedicated bearer.

    A generic, standards-level part covers other ePDGs.
8. **Visibility:**
   - access per registration (LTE, NR, Wi-Fi, with AP MAC and last cell);
   - the Overview's Registered card split by access;
   - SIP-trace explain entries for `Cellular-Network-Info`, the Wi-Fi access values, `RAT-Type WLAN` / `IP-CAN-Type NON_3GPP_EPS`, and re-registration on access change;
   - an optional read-only ePDG probe on Health, off by default and set in the GUI: DNS resolution of the ePDG FQDN (or a configured address) through a chosen resolver, plus one classified `IKE_SA_INIT` per address (answer and chosen proposal, `NO_PROPOSAL_CHOSEN`, `INVALID_KE_PAYLOAD`, no answer, unreachable), cached for a minute. It never authenticates.

   (Amended 2026-12-13 at the owner's request: everything above, with the Wi-Fi QoS setting, the probe's settings, Wi-Fi calling on/off with the ePDG choice and a setup checklist of the core, ePDG, Wi-Fi DNS and handset steps, is gathered on a **Wi-Fi Calling** page in the main navigation, beside SMS and MMTel. Its settings save and deploy like theirs (`GET`/`PUT /wifi`, `POST /wifi/deploy`); IMS setup only points to it. Health, the Overview and the subscriber page keep their views and link to it.)
9. **Emergency is unchanged** (ADR-0020). The Wi-Fi calling card states that emergency calls can't complete over Wi-Fi. For US operators with PSTN breakout, it also states the Registered Location duty for non-fixed VoIP (47 CFR 9.11).
10. **Not done:**
    - no N3IWF;
    - no EasyIMS-owned ePDG or local-breakout gateway;
    - no Wi-Fi DNS view in BIND: ADR-0017 keeps it authoritative-only, so the record is documented instead.
11. **An owned ePDG module (option C) is deferred.** It needs a new ADR that amends ADR-0008, and only when all of the following hold:
    - a maintainable ePDG exists: upstream osmo-epdg absorbs the fixes and gets a 26.04 strongSwan build, or vectorcore-ePDG has tagged releases and more than one maintainer, or Open5GS upstreams its own ePDG/AAA;
    - the Phase 8 lab passes with at least two handset families on a PLMN EasyIMS users actually have;
    - the owner wants it.

    If it goes ahead, the ePDG runs on its own host or network namespace, away from the P-CSCF's sec-agree SAs.
12. **Scheduling.** Brought forward by the owner on 2026-12-12 and built since, with a lab of Open5GS plus both reference ePDGs. Each part is labelled "built, unverified" until it has run in that lab:
    - SWu-IKEv2 as the UE, with sipp_ipsec inside its tunnel namespace;
    - then an iPhone and a CoIMS-prepared Pixel on 001-01;
    - LTE↔Wi-Fi handover only with an LTE RAN (UERANSIM is 5G-only).

### Questions for the owner

| # | Question | Options | Recommended |
|---|---|---|---|
| W1 | Scope | (a) skip; (b) Wi-Fi-ready IMS + external ePDG; (c) own an ePDG now | (b). **Owner, 2026-12-12: (b), target core Open5GS, reference ePDGs vectorcore-ePDG + vectorcore-aaa and osmo-epdg (community branches)** |
| W2 | QoS for Wi-Fi UEs | (a) off (default bearer); (b) same as cellular | (a) as default, (b) selectable |
| W3 | Registrations from a non-IMS pool used by the ePDG | Withdrawn: standard ePDGs use the IMS APN and its pool; a misbehaving ePDG gets a diagnostic, not a feature | n/a |
| W4 | When | (a) before Phase 8; (b) after PSTN, open bugs and SMSC | (b). **Owner, 2026-12-12: now** |
| W5 | Lab PLMN and handsets | (a) 001-01 with an iPhone and a CoIMS Pixel; (b) the owner's PLMN | (a) |
| W6 | ePDG FQDN DNS for Wi-Fi LANs | (a) documented record; (b) an EasyIMS Wi-Fi DNS view | (a) |

## Consequences

- **Easier:**
  - Operators who add an ePDG, open or commercial, to their core get an IMS that recognises Wi-Fi UEs, picks the right policy, and explains what it sees.
  - The packet-core boundary and pyHSS's IMS-only role stay as they are.
- **Harder or new:**
  - About 2–3 engineer-weeks of IMS-side work, plus 2–3 weeks of lab time in Phase 8.
  - EasyIMS tracks ePDG behaviour (osmo-epdg forks, vectorcore) in its documentation and requirements sheet, as it does for Open5GS.
  - Device support stays the operator's problem, and on 999-xx and CBRS 315-010 iPhones can't do IMS voice at all.
  - The docs must say this plainly.
- **Revisit when:**
  - the option C triggers in decision 11 are met;
  - Open5GS adds non-3GPP 5GC support or an ePDG;
  - phones start using N3IWF;
  - owners report a commercial core with an ePDG that needs something the sheet doesn't cover.

## Amendment (2026-12-13): how each phone's access is tracked

Owner: "the De-register thing is 100% an issue, we need to find a way to know what RAT type the phone
is on, and be able to expire it the second it leaves wifi."

**One lifecycle.** The P-CSCF's access record (htable `ue_acc`) is made at the registration's `200 OK`
and removed in the same step as the UE's last registered contact, on every path: de-registration,
expiry, a reg-event `NOTIFY` that terminates or rejects the contact (the GUI's De-register), the end of
the registration's Rx session (ASR, or STR after a lost signalling bearer), failed keepalives, an ended
N5 registration session, and a restart (reconciled with `pcscf_location`). Mechanism: patch 0029 adds
`event_route[pcscf:contact-removed]` (the module's `ims_usrloc_pcscf:contact-removed`: Kamailio's config parser
takes no `_` before the `:` of an event route name), run by ims_usrloc_pcscf whenever a contact leaves the
registered states (deleted, expired, or moved to a de-registered state). The script removes the access
unless another contact of the same address is still registered. Patch 0029 rather than usrloc callbacks:
the callbacks are C-only, and `PCSCF_CONTACT_DELETE` doesn't fire on the de-registered transitions
(Rx failure, `pcscf_unregister`), so one event route in the module covers every path. Both access tables
are saved every 15 s when they change, so a P-CSCF that was killed keeps them too.

Patch 0031 fixes two ims_qos faults the Wi-Fi lab showed. Both come from the registration Rx session,
which ims_qos finds its contact for by the UE's protected server port, and a UE keeps that port when it
registers again with new IPsec SAs. First, the STR ims_qos sends for the replaced contact de-registered
the new one, and its Wi-Fi access went with it. Now a session ims_qos ends because its contact went changes
no contact. Second, after such a re-registration the new contact has no Rx session of its own, and the
session the PCRF still holds for the UE matches no live contact. So the ASR at the end of the Wi-Fi tunnel
de-registered nothing, and the phone kept its Wi-Fi access until keepalives failed. Now, when the packet
core ends a registration session (ASR, or the signalling bearer lost), every live contact received from that
UE address is de-registered: the UE's IP-CAN session is gone.

**Policy-side reports.** Patch 0030 adds `event_route[qos:access-change]` (`ims_qos:access-change`): a PCRF `RAR` with
`IP-CAN_CHANGE` or `ACCESS_NETWORK_INFO_REPORT` (TS 29.214 §4.4.6.4, §4.4.6.7) hands IP-CAN-Type,
RAT-Type, AN-Trusted, AN-GW-Address and 3GPP-User-Location-Info to the script. The registration AAR
already subscribes to both (upstream ims_qos). On N5, `ACCESS_TYPE_CHANGE` now reads `accessType`,
`ratType` and `anGwAddr` (TS 29.514 §5.6.2.9). The newer fact wins: a report newer than the UE's last
`P-Access-Network-Info` replaces its access; a newer header replaces an older report. Each request's
header is dated when the request arrived. The record keeps the source and the times, and the last
report.

**What Open5GS sends (checked in its source, main and 2.8.0).** No Rx RAR (the PCRF ignores the AAR's
Specific-Action and hardcodes 3GPP-EPS / EUTRAN in its AAA), no Gx CCR-U from the SMF, no N5
EventsNotification, no non-3GPP 5G access. It does send an Rx ASR when a Gx session ends (S2b delete,
or the old session on a handover, which Open5GS models as two sessions) and N5 `/terminate` when an SM
policy is deleted. With Open5GS the access therefore comes from SIP, and a phone that leaves Wi-Fi drops
out on the ASR. The operator requirements sheet lists the Open5GS changes that would make Rx report
access changes, and a fault in its handover (EasyIMS never changes Open5GS).

**Calls on an access change.** Per-call QoS follows the access the UE names in each request; Wi-Fi to
cellular during a call gets its voice bearer on the UE's next re-INVITE or UPDATE (the P-CSCF can't build
an AAR without the call's SDP), which the P-CSCF logs. The TS 24.229 §5.2.14 in-call access report
(MESSAGE) is not implemented.

## Live tests with real phones (2026-12-15)

Run on the dev lab: vectorcore-ePDG and vectorcore-aaa in front of an Open5GS-based core, the 001-01
test PLMN, and phones on a Wi-Fi LAN routed to the ePDG.

**Works:** an iPhone with Wi-Fi calling on, in airplane mode with Wi-Fi on. IKEv2 with EAP-AKA, the
S2b session on the `ims` APN, IMS registration over Wi-Fi from the IMS pool, and two answered calls
over Wi-Fi (to a phone on LTE, and to the 999 test number). Call records show both as Wi-Fi calls.
Audio quality was not measured.

**Fixed outside EasyIMS on the way.** None of these is in EasyIMS, which keeps to its side of this
ADR; the Wi-Fi calling guide now lists them as requirements and troubleshooting entries.

1. **The ePDG name.** Phones on the test PLMN resolve `epdg.epc.mnc001.mcc001.pub.3gppnetwork.org`
   through the resolver they were given; that resolver had no record for it.
2. **The ePDG's IPsec local address.** vectorcore-ePDG takes it from the source address of the host's
   route back to the phone. On a host with several addresses it picked the wrong one and every ESP
   packet was discarded (`XfrmInNoStates`). Fixed with a `src` on the route to the Wi-Fi LAN.
3. **MTU.** vectorcore-ePDG sets *don't fragment* on S2b GTP-U, so a full-size packet needs more than
   1500 bytes between the ePDG and the UPF. The lab raised that path to 1600.
4. **Handover rule in the SMF.** Open5GS's SMF refuses to move a phone's only LTE PDN connection to
   Wi-Fi (GTPv2 cause 126). Phones that attach with the `ims` APN alone hit it every time. The lab
   core's SMF now logs a warning and allows it (TS 23.402 permits moving every PDN connection).
5. **Handover address in the ePDG.** vectorcore-ePDG (to commit 29ce207) sends `0.0.0.0` in the PAA
   of a handover Create Session Request. TS 29.274 §7.2.1 says the ePDG sets the address it received
   from the phone. The PGW then gave a new address and an Android phone dropped the tunnel within a
   second. The lab builds the ePDG with a local patch that sends the address.

**Not working: Android.** A Pixel, a Galaxy S22 and a Galaxy XCover Pro with Wi-Fi calling switched on.
Between fixes 4 and 5, one of them tried a handover (refused by the address mismatch), then built a
new tunnel, registered over Wi-Fi and returned to LTE by itself 18 seconds later. After the fixes, in airplane mode with Wi-Fi on, none looked up or contacted the ePDG; two
sent no lookups at all to the resolver they were given. Still open: which resolver the Android phones
use for the ePDG name, and whether their makers enable Wi-Fi calling on the test PLMN at all (Pixel:
off for unknown carriers without CoIMS; Samsung: only for operators it knows).

**Not yet seen:** a move between LTE and Wi-Fi that keeps the address (needs fixes 4 and 5, which no
phone has exercised yet).
