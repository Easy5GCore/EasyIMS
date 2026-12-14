# TAS / MMTel architecture

- **Status:** Proposed (Phase 0); superseded for the build by [ADR-0029](../decisions/0029-mmtel-tas-ut-own-xcap.md). As built: `kamailio-tas` carries out per-call decisions from `easyims-mmtel` (Go), which also serves Ut/XCAP itself and keeps the simservs documents in MariaDB. No OpenXCAP, no TAS projection table, no `easyims-utgw`. The conference focus is a second Asterisk 22, `asterisk-conference`, driven over ARI by `easyims-mmtel`; it also speaks the confirmations of dialled feature codes. MMTel is off by default. Call forwarding to the PSTN and conferences passed the lab's simulated-phone tests (`test/lab`); the spoken confirmations were confirmed by the owner on real phones on 2026-12-14. This document is kept for its findings and the service analysis.
- **Date:** 2026-12-10
- **Evidence:** research note 04-tas-mmtel-xcap.md (local, not published: full comparison table, per-service spec analysis, 47 sources)
- **Decision:** [ADR-0005](../decisions/0005-tas-mmtel.md)

## 1. Findings that drive the decision

**There is no maintained, production-grade open-source MMTel TAS to integrate.** That is true of everything checked on 2026-12-10:

| Candidate | Status (verified) | Usable for EasyIMS? |
|---|---|---|
| **Project Clearwater** (Sprout MMTel AS plus Homer XDMS) | All repos archived 2020-02-26. Last Sprout code commit 2018-04-13 (`release-130`). Runs only on Ubuntu 14.04, with boost 1.54, a forked PJSIP, Python 2 (Homer), Cassandra 2.1 over Thrift, Chronos, Astaire and etcd. The apt repo no longer resolves. GPLv3 plus an OpenSSL exception. | **No.** Porting it would be a rewrite in all but name. Its MMTel logic was in fact modest: OIP/OIR, five forwarding variants, BAIC/BAOC/BOIC. We use it as a **design reference only**. |
| **RestComm** (Connect, SIP Servlets, JSLEE) | `RestComm/tas` holds only a README and a licence. SIP Servlets and JSLEE have had no code commits since 2018. Mobius took the products over commercially in 2023. | **No.** There is no MMTel, no XCAP and no maintenance. |
| `protocolhermit/mod_mmtel` (FreeSWITCH) | Created 2026-12-02 by a two-week-old account. Its docs are visibly LLM-generated. | **No.** It is unproven. |
| docker_open5gs PR #576 (OpenSIPS "MTAS" driven by feature codes, plus Asterisk voicemail; BSD-2) | Open and unmerged since 2025-12. Uses feature codes, not Ut. | **Second choice**, a fallback design ([ADR-0005](../decisions/0005-tas-mmtel.md)). |
| Asterisk / FreeSWITCH as the AS (B2BUA) | Maintained, but neither supports SIP preconditions. As a B2BUA they rewrite IMS headers (PAI, ICSI feature tags, P-Charging-Vector). Asterisk on Ubuntu has no AMR. | **Not for the signalling AS.** FreeSWITCH is only a candidate **conference focus**. |
| SEMS (Sipwise fork) | Maintained by Sipwise, but tied to their C5 platform (Debian 13 only; the installer wipes MySQL). | **No.** |
| **Kamailio as an ISC AS** | Maintained, the same stack as our CSCFs, transparent to preconditions. It supports orig/term/term-unreg iFC triggers, third-party REGISTER and P-Served-User, and its `tm` timers map onto CFNR. | **Yes**, as the signalling engine. |
| **OpenXCAP** 3.2.2 (AG Projects) | Maintained (Python 3, FastAPI, 2026-07). It has a full XCAP and node-selector implementation, but **no simservs application usage**. It trusts `X-Forwarded-For` for its IP bypass. Packaged for Ubuntu 24.04 but not 26.04. | **Yes, with a patch set** (simservs app usage plus schemas). |
| SylkServer (AG Projects) | Maintained, with conferencing and REFER, packaged for 24.04 and 26.04. | **Candidate conference focus.** |

The specs make most of the work cheap for the AS:
- Call waiting is terminal-based (IR.92), and hold is driven by the UE.
- CDIV, OIP/OIR, OCB/ICB and ACR can all run in an AS that behaves as a plain **SIP proxy** (TS 24.229 §5.7.4).
- Only conference needs a real media function (TS 24.147).

## 2. Decision: assemble the TAS from maintained parts

```mermaid
flowchart LR
  SCSCF["S-CSCF"] -- "ISC (iFC)" --> TAS["kamailio@tas<br/>proxy-mode MMTel AS"]
  TAS -- "lookups via htable cache" --> PG[("PostgreSQL<br/>easyims_tas projection")]
  TAS -. "announcements" .-> RTP["rtpengine@access<br/>(play media)"]
  SCSCF -- "conf-factory PSI" --> CONF["Conference focus<br/>(SylkServer provisional;<br/>FreeSWITCH fallback)"]
  UE(["UE"]) -. "Ut XCAP (optional)" .-> UTGW["easyims-utgw<br/>auth gateway"] --> XCAP["OpenXCAP + simservs patch"]
  XCAP -- "pre-commit hook" --> API["easyims-api<br/>(authoritative settings)"]
  UI(["Web UI"]) --> API
  API -- "render projection + htable.reload" --> PG
  API -- "push canonical simservs doc" --> XCAP
```

1. **Signalling AS:** a dedicated Kamailio instance, `kamailio@tas`, acting as a proxy-mode MMTel AS on ISC.
   - Its routing script is EasyIMS-owned code (`packaging/kamailio/tas/`), versioned and tested with each release. It is not generated per deployment.
   - It reads subscriber settings from an EasyIMS-rendered **projection** table through an `htable` cache. EasyIMS triggers `htable.reload` after each change.
2. **Settings authority:** the **EasyIMS database** is the single source of truth for supplementary-service settings, stored normalised.
   - This differs from the research note's option, which made OpenXCAP the single writer. We made the EasyIMS database authoritative so the "central source of truth" rule holds and Ut can be switched off completely.
3. **Ut (optional):** OpenXCAP plus an EasyIMS patch set:
   - the `simservs.ngn.etsi.org` app usage and TS 24.623 schemas;
   - `tel:` and SIP XUIs;
   - a synchronous **pre-commit hook** to `easyims-api`.

   When a UE PUTs a document node, OpenXCAP computes the new full document and the hook submits it to EasyIMS, which validates, normalises and commits it. Only then does OpenXCAP store it and answer 200; if EasyIMS rejects it, the UE gets 409.

   Changes made in the UI go the other way: EasyIMS renders the canonical XML and writes it into OpenXCAP over an internal, hook-bypassing call. OpenXCAP listens only on loopback.
4. **Ut authentication:** `easyims-utgw`, a Go component inside EasyIMS. nginx has no built-in HTTP Digest, and the binding logic is specific to IMS. It offers two modes:
   - **source-IP binding:** the UE's IP is checked against the P-CSCF registration state, and the matching IMPU becomes the XUI;
   - **HTTP Digest** with Ut-specific credentials.

   GBA is out of scope: there is no open-source BSF, and pyHSS has no Zh.
5. **Announcements:** planned as RTPengine's play-media feature, using prompt files the operator can replace. As built (ADR-0029 item 6), the spoken confirmations of dialled feature codes are played by the conference focus (Asterisk), which answers the call itself and already speaks AMR-WB and AMR; the prompts are Asterisk sound names the operator can replace.
6. **Conference focus (3-way and N-way):** built behind a `ConferenceFocus` adapter against the **provisional choice, SylkServer**. The comparison below runs in roadmap Phase 8 (build first, test after), and FreeSWITCH is the fallback adapter. The candidates:
   - **FreeSWITCH `mod_conference`:** strong mixer. It is not in the Ubuntu archive, so EasyIMS would build its own `.deb`, and AMR support needs patches or transcoding.
   - **SylkServer:** packaged for 26.04 and Python-based, with rtpengine transcoding in front of it.

   *As built (ADR-0029, owner question Q1): neither. Asterisk 22 is the focus, because in-dialog REFER with Replaces is native there (ARI ChannelTransfer) and the archive build has AMR. `kamailio-tas` rewrites the factory URI and marks the focus's Contact with `isfocus`; `easyims-mmtel` serves the conference event package and out-of-dialog REFER.*

   The provisional choice stays if, with two reference handsets:
   - the conference factory URI works;
   - in-dialog REFER with Replaces works;
   - the conference event package delivers NOTIFY within 5 s;
   - `Require: sec-agree` is stripped correctly;
   - AMR-WB audio is good.

## 3. Per-service support matrix

Legend:
- **Pass-through:** works out of the box, because the service is UE-based and the network only relays it.
- **EasyIMS:** logic written in the TAS script and settings model, on maintained components.
- **Provisional:** depends on the Phase 8 conference focus comparison.

Effort figures are estimates.

| Service | Spec | Where it runs | EasyIMS status | Effort |
|---|---|---|---|---|
| CFU | TS 24.604 | AS (terminating) | EasyIMS: History-Info (RFC 7044), cause=302, diversion limit, retarget via the S-CSCF | ~2 d |
| CFB | TS 24.604 | AS (terminating) | EasyIMS: `failure_route` on 486/600 → divert, cause=486 | ~1 d |
| CFNR | TS 24.604 | AS (terminating) | EasyIMS: no-reply timer (`t_set_fr`) from the first 180, CANCEL with Reason, divert, cause=408 | ~2 d |
| CFNRc | TS 24.604 | AS (terminating) | EasyIMS: 408/480/500/503 with no provisional response → divert, cause=503. Which error codes the P-/S-CSCF really returns needs testing | ~1 d |
| CFNL (not logged in) | TS 24.604 | AS (terminating-unregistered iFC) | EasyIMS. IR.92 handsets switch it on together with CFNRc | ~1 d |
| Call waiting | TS 24.615, IR.92 | **UE** | Pass-through. An optional network "CW off" (486 when the user is busy) needs dialog tracking: v1.1 | 0 d |
| Hold / resume | TS 24.610 | **UE** | Pass-through (re-INVITE with sendonly/inactive). RTPengine respects the direction attributes | 0 d |
| Outgoing barring (BAOC, BOIC, BOIC-exHC) | TS 24.611 | AS (originating) | EasyIMS: ruleset evaluation with a home country code and number analysis → 603 | ~2 d |
| Incoming barring (BAIC, rule lists) | TS 24.611 | AS (terminating) | EasyIMS → 603 | ~1 d |
| Anonymous call rejection (ACR) | TS 24.611 | AS (terminating) | EasyIMS → 433 | ~0.5 d |
| CLIP (OIP) | TS 24.607 | AS (terminating) + UE | EasyIMS: when OIP is off, remove PAI and From identity | ~0.5 d |
| CLIR (OIR) | TS 24.607 | AS (originating) + UE | EasyIMS: permanent or temporary default mode, `Privacy: id`. PAI is stripped at the trust boundary at the P-CSCF and SBC (*no SBC is built: towards carriers, the Asterisk gateway passes identity only where `trust_id_outbound` is set; ADR-0025*) | ~1 d |
| Do Not Disturb | none (operator service) | AS (terminating) | EasyIMS: reject with a configurable code (480/486/603), or forward to the CFU target | ~0.5 d |
| Three-way calling | TS 24.605, 24.147, IR.92 §2.3.3 | Network focus + UE | Provisional (the conference focus). *As built: `asterisk-conference`, off by default* | 2–4 wk incl. device tests |
| Conference (N-way) | TS 24.147 | Network focus | Provisional. *As built: as above, up to 6 participants by default* | (included above) |
| Supplementary-service provisioning | — | EasyIMS UI/API | EasyIMS: per-subscriber and per-profile defaults | ~1 wk |
| Subscriber self-care via Ut (XCAP) | TS 24.623 | UE ↔ XDMS | OpenXCAP patch set plus Ut gateway (*as built: EasyIMS's own XCAP server in `easyims-mmtel`*). **Best effort**: Android ships with Ut **off** (`carrier_supports_ss_over_ut_bool=false`), and vendor IMS stacks vary | 2–3 wk |
| Registration state for the AS | TS 24.229 §5.4.1.7 | S-CSCF → AS | Third-party REGISTER (works today). Reg-event SUBSCRIBE from ASs is on Kamailio master only (2026-12-03) | ~1 d |

**Total estimate:** about 9–14 engineer-weeks, including device interop work.

**Not in scope for v1:**
- TIP/TIR, ECT, CCBS (*as built: TIP/TIR are supported, ADR-0029*)
- voicemail and MWI
- USSI
- feature codes (star codes). These could be added later as a TAS script feature for handsets without Ut. (*As built: dialled feature codes, off by default, with North American vertical service codes such as `*72`/`*73` as the defaults, and spoken confirmations played by the conference focus with Asterisk's stock prompts, which the operator can replace; ADR-0029 item 6.*)

## 4. Data model (settings)

`subscriber_services` holds one row per subscriber, with a profile-default inheritance flag on each field:
- **cdiv:** a list of rules, each with a condition (unconditional, busy, no-answer, not-reachable or not-registered), a target in E.164 or SIP form, and a no-reply timer of 5–180 s.
- **oir:** permanent, temporary-restricted or temporary-allowed.
- **oip:** enabled.
- **ocb:** baoc, boic, boic-exhc, and custom prefix lists.
- **icb:** baic, ACR, and allow/deny lists.
- **dnd:** a mode and a response code.
- **cw:** an informational flag that is always synced to the UE when Ut is enabled.

The TAS projection table is rendered from this model. Nothing else writes to it.

*As built (ADR-0029): no projection table and no normalised rows. Each subscriber has one simservs XML document (keyed by IMSI) in the `mmtel` MariaDB database; the GUI form, Ut and the feature codes all edit that document, and each change is kept in its version history.*

## 5. Risks specific to the TAS

| ID | Risk | Mitigation |
|---|---|---|
| R-12 | Diverted calls re-enter as originating sessions (Kamailio has no "originating after diversion" case), which can cause double barring, CLIR on the wrong party, or loops | Diversion-loop guards (History-Info count, max 5). Dedicated e2e tests |
| R-13 | Handsets may never use Ut on private PLMNs | The UI is the primary path. Ut is labelled best effort. Results go in the device matrix |
| R-14 | Conference focus interop (REFER with Replaces, `sec-agree`) | Provisional SylkServer adapter, compared with FreeSWITCH against explicit exit criteria in Phase 8 |
| R-16 | AMR/AMR-WB/EVS patents, if the focus transcodes | Use rtpengine and the opt-in codec pack ([06](06-media-rtpengine.md)). *As built: the focus uses Asterisk's packaged `codec_amr`, like the PSTN gateway; EVS is not available* |
