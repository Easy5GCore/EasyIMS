# ADR-0029: MMTel supplementary services — Kamailio TAS with a Go service engine, our own Ut/XCAP server, an Asterisk conference focus driven over ARI

- **Status:** Accepted (owner directive 2026-12-12: "support MMTel supplementary services with a TAS and Ut/XCAP; if we have to create our own we will"). Owner questions on the defaults are listed below; the build follows the picks until answered. Unverified until Phase 8
- **Date:** 2026-12-12
- **Deciders:** project owner, architect
- **Research:** 18-mmtel-tas-ut-xcap.md (local), 04-tas-mmtel-xcap.md (local, superseded where they differ)
- **Supersedes:** [ADR-0005](0005-tas-mmtel.md)
- **Amends:** [ADR-0002](0002-kamailio-instance-per-role.md) (the TAS instance is built), [ADR-0025](0025-pstn-asterisk-gateway.md) (a second Asterisk instance, `easyims-conf`, for conferences)

## Context

The user docs said MMTel supplementary services are not supported. The owner wants them, with Ut so phones can change their own settings. ADR-0005 (Proposed) planned a Kamailio AS, a patched OpenXCAP and SylkServer as a provisional conference focus. Research note 18 re-checked every part against source and handsets:

- **No maintained open-source MMTel TAS** still exists (Clearwater archived, RestComm dead, mod_mmtel new and unproven, docker_open5gs PR #576 unmerged and Ut-less).
- **No open-source XCAP server has the simservs application usage** (OpenXCAP 3.2.2, Kamailio xcap_server). Real phones send forms a strict server rejects (an `XCAP.3gpp.org/` prefix, a document named `simservs`, selectors without the `simservs` step, `ss:`/`cp:` prefixes).
- **Ut on a private PLMN** is off on most phones (AOSP/Pixel carrier config default, Samsung CS domain); MediaTek phones use it on 001/01. Phones expect a 2xx without a challenge (IR.92 §2.2.2); GBA needs a BSF that does not exist in open source; plain digest has no credential source on retail phones. So the GUI is the primary way to set services, Ut a second one that must work where phones use it.
- **Conference focus**: none of SylkServer, FreeSWITCH or Asterisk does the IMS ad-hoc flow (factory URI → unique room, `isfocus`, REFER with Replaces in the dialog, conference event package) out of the box. Asterisk 22 is the only one where the hardest step — in-dialog REFER with Replaces — is native (ARI ChannelTransfer, `SIPREPLACESHDR` on originate), and the archive build already has AMR (`codec_amr`).

## Options considered

| Option | Pros | Cons |
|---|---|---|
| **Kamailio proxy-mode TAS + Go decision engine + own Go XCAP server + Asterisk/ARI focus** | Proxy mode keeps preconditions and IMS headers; all from the archive or our code; every setting in the GUI; one document shared by Ut and GUI | Service logic and XCAP are EasyIMS-owned code (tests and interop are on us); conference glue (factory rewrite, isfocus, event package) is ours |
| ADR-0005 as written (OpenXCAP patch set, SylkServer) | Reuse of XCAP storage code | OpenXCAP needs a simservs patch set in Python we would maintain; SylkServer needs five patches (rooms, Contact, in-dialog REFER, Replaces, answer delay) and a GPL fork; no in-dialog SUBSCRIBE |
| Kamailio script only (htable projection, no engine service) | One process fewer | First-match rule semantics, History-Info and number policy in Kamailio script are hard to test; the projection duplicates the document |
| B2BUA TAS (Asterisk/FreeSWITCH) | Rich features | Breaks preconditions and IMS headers |
| FreeSWITCH focus | AMR possible | Not packaged for 26.04 (four source builds); in-dialog REFER with Replaces fails |

## Decision

1. **`kamailio-tas`** — a fourth Kamailio instance (archive build, ADR-0002 layout, `/etc/kamailio_tas/`), a proxy-mode AS on ISC. For each initial INVITE it asks **`easyims-mmtel`** (loopback HTTP, `http_client` + `jansson`) for one flat decision and applies it: reject (OCB/ICB/ACR/DND), divert (CFU/CFNL/CFNRc-unregistered with History-Info cause, optional Diversion and 181), arm CFB/CFNRy/CFNRc in `failure_route` with `t_set_fr` for the no-reply timer, OIR (Privacy: id + anonymous From), TIR, OIP/TIP. **Fail-open**: no answer within 500 ms → the call continues untouched (and a metric counts it).
2. **`easyims-mmtel`** — one Go daemon (`cmd/easyims-mmtel`, systemd unit, hardened, own user):
   - **Ut/XCAP** for `simservs.ngn.etsi.org` and `xcap-caps`, on a UE-facing service-address slot (HTTP 80 by default; HTTPS optional with an EasyIMS-issued certificate). Tolerant of every request form in note 18; ETag/If-Match/412; xcap-error 409s; TS 24.623 §6.2 policy (the phone may change rules, not add or remove services); forwarding targets checked (not to self, not to emergency numbers, numbers only if set).
   - **Ut authentication**, in order, each switchable: `ims` (the source address is a contact the subscriber registered, learnt from third-party REGISTERs — GIBA-like, no challenge), `digest` (per-subscriber Ut password, HA1 stored), `subnet` (trusted UE pools, off by default, lab use). Unauthenticated → 403 only for "this identity may not use Ut".
   - **Decision API** on 127.0.0.1 (`/v1/decide`, `/v1/register`), `/metrics`, `/healthz`.
3. **Data** — one simservs document per subscriber (keyed by IMSI, MSISDN mirrored) in its own MariaDB database `mmtel` (account `mmtel`, password generated by the deployment, read by easyims-api from the secret store). The XML is authoritative; the GUI form and the phone edit the same document; every change is versioned (50 per subscriber) with its source (ut, gui, provision, rollback). Documents are pre-provisioned complete (all services, all standard rules deactivated, Samsung rule ids) when a subscriber is created, on first Ut access, or by "Provision all".
4. **iFCs** (pyHSS default iFC template, rendered only when MMTel is on): originating INVITE (SessionCase 0), terminating INVITE registered and unregistered (1, 2), and REGISTER with `IncludeRegisterRequest` → `sip:tas.<domain>:<port>`; DefaultHandling SESSION_CONTINUED so a TAS outage never blocks calls.
5. **Conference** — a second Asterisk 22 instance `easyims-conf` (own config dir, own SIP address on loopback, ARI on 127.0.0.1) is the mixer: one ConfBridge/mixing bridge per room, controlled by `easyims-mmtel` over ARI. kamailio-tas rewrites the factory URI (`sip:mmtel@conf-factory.<domain>` and `…ims.mncXXX.mccYYY.3gppnetwork.org`, plus operator-added URIs) to `sip:conf-<id>@conf.<domain>`, puts `;isfocus` on the Contact, strips `sec-agree`/`precondition`/Security-* and `Refer-Sub: false` towards the focus. In-dialog REFER with Replaces is handled through ARI ChannelTransfer; out-of-dialog REFER and the conference event package (RFC 4575, first NOTIFY immediately, never 403) are served by `easyims-mmtel`. Built after the TAS and Ut; off until verified.
   *As built:* the unit is `asterisk-conference.service` (`/etc/asterisk-conference/`, `autoload=no`, own run/lib/log directories, `[directories]` without `(!)` so `-C` works), one PJSIP endpoint `tas` whose outbound proxy is the TAS, a single dialplan line `Set(PJSIP_TRANSFER_HANDLING()=ari-only)` + `Stasis(easyims-conf,…)`; AMR/AMR-WB come from the packaged `codec_amr` (no transcoding path needed). A mixing bridge per conference (`bridge_softmix`), tones through `chan_bridge_media`. The TAS adds `X-EasyIMS-Conf: create` only on factory calls, so the focus never creates a conference for a made-up URI. The focus's dial-outs go to the TAS (outbound proxy), which sets PAI and Contact to the conference URI and sends them to the S-CSCF with `Route: <sip:orig@scscf;lr>`: an AS-originated request (TS 24.229 §5.7.3), routed on-net or to the PSTN gateway. The phone's Refer-To may be a bare contact (TS 24.605 §4.5.2.1.2), so `easyims-mmtel` keeps the last decisions' parties per Call-ID and resolves the Replaces call to the other party. A ChannelTransfer without Replaces for someone already in the conference is a removal (ARI does not pass `method=BYE` on). `conf.<domain>` is not an alias of the TAS (in-dialog requests to the focus need `loose_route()` to see a foreign R-URI); it resolves to the TAS by A and SRV records. An iFC (priority 45) sends SUBSCRIBE/REFER whose R-URI is a conference URI to the TAS. Verified standalone on VM 110 (factory INVITE, REFER with Replaces, out-of-dialog REFER, join by URI, removal, full, tones, AMR-WB negotiation, conference event NOTIFYs); handset tests come with the integrated deploy.
6. **Not in v1**: GBA/BSF (deferred, see Q2), Sh/`xcap_profile` mirroring to pyHSS, BIC-Roam (no roaming information), network-based CW, ECT in the network, MWI notifier (voicemail is out of scope).

## Owner questions (picks applied until answered)

| # | Question | Options | Pick |
|---|---|---|---|
| Q1 | Conference focus | A SylkServer (patched fork) · B FreeSWITCH (source build) · **C Asterisk 22 instance + Go ARI controller** | C |
| Q2 | GBA (Ub/Ua with our own BSF via pyHSS Cx MAR) | now · **later (after Ut is verified on a phone)** · never | later |
| Q3 | Ut authentication default | **registered address (`ims`) + digest** · digest only · trusted UE pools (any phone in the pool may change any subscriber) | ims + digest |
| Q4 | Ut endpoint | **HTTP 80 on `xcap.<domain>` and `xcap.ims.mncXXX.mccYYY.pub.3gppnetwork.org`, HTTPS optional** · HTTPS only | HTTP + optional HTTPS |
| Q5 | Dialled feature codes for phones without Ut (US-style `*72`/`*73` CFU on/off, `*67` per-call OIR) | **yes, in the TAS, later** · no | yes, later |

## Consequences

- MMTel services become supported: CFU, CFB, CFNRy, CFNRc, CFNL, BAOC, BOIC, BOIC-exHC, BAIC, ACR, OIP/OIR, TIP/TIR, DND, CW stored for Ut; conference (built; off by default until verified on handsets).
- The GUI gets a supplementary-services tab per subscriber (form plus raw XML, history and rollback), network settings with history, Ut status, and a conference page later; the in-app docs drop "not supported".
- We own and test the service logic (engine table tests), the XCAP server (selector/PUT/DELETE tests against RFC 4825 rules and the request forms phones send) and the Kamailio TAS script.
- Phones: Ut needs the operator's core to route the phone's XCAP traffic to the Ut address (IMS or internet APN, often an `xcap` APN/DNN that must exist in the Open5GS subscriber profile); EasyIMS documents it but never changes Open5GS.
- Revisit if: an open-source BSF appears (Q2), Asterisk ARI transfer bugs in 22.5.2 bite (build ≥22.11), or Kamailio's `http_client` latency is a problem (move the decision to a persistent `jsonrpc`/`evapi` channel).
