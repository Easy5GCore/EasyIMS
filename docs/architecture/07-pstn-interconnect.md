# PSTN breakout and interconnect architecture

> **Superseded by [ADR-0025](../decisions/0025-pstn-asterisk-gateway.md)** (2026-12-12). This is the Phase 0 Kamailio SBC design, which was not built. PSTN breakout is the S-CSCF as BGCF plus one Asterisk 22 gateway (research note 14, roadmap Phase 6). Kept for the record.

- **Status:** Superseded by ADR-0025 (was Proposed, Phase 0)
- **Date:** 2026-12-10
- **Evidence:** [research/06-pstn-interconnect.md](../research/06-pstn-interconnect.md), [research/05-rtpengine.md](../research/05-rtpengine.md)
- **Decision:** [ADR-0007](../decisions/0007-pstn-kamailio-sbc.md)

## 1. Positioning

PSTN breakout is a **separate logical subsystem**, as the prompt requires. It gets:
- its own Kamailio instance, `kamailio@sbc`, which takes the BGCF role plus IBCF-lite;
- its own media relay, `rtpengine@interconnect`, which takes the TrGW role;
- its own bindings and firewall sets, and its own UI section (*Interconnect*).

The IMS core never talks to a carrier directly.

```mermaid
flowchart LR
  SCSCF["S-CSCF"] -- "non-local tel / user=phone<br/>(after TAS, LIR says unknown)" --> SBC
  SBC["kamailio@sbc<br/>BGCF · IBCF-lite"] -- "inbound DID (E.164)" --> ICSCF["I-CSCF<br/>(LIR → S-CSCF)"]
  SBC -- "dispatcher set per carrier<br/>(OPTIONS probing, failover)" --> C1(["Carrier A<br/>registration trunk"])
  SBC --> C2(["Carrier B<br/>IP-auth trunk"])
  SBC -. "ng" .-> RTPI["rtpengine@interconnect<br/>(+ transcoding pack)"]
  RTPI <--> C1
  RTPI <--> C2
```

## 2. Why a Kamailio proxy SBC is enough

The research checked the usual reasons people put a B2BUA at the edge:

- **Preconditions.** VoLTE UEs put `precondition` in `Supported`, never in `Require` (TS 24.229 §5.1.3.1). A carrier without precondition support simply ignores it. No interworking is needed.
- **100rel/PRACK and session timers.** A proxy passes them end to end. `sst` polices timer values. A proxy cannot **originate** PRACK or session refreshes; if a carrier needs that, the optional per-carrier Asterisk B2BUA (§6) covers it.
- **Codecs.** Transcoding is done by `rtpengine@interconnect`, not by a B2BUA. Asterisk on Ubuntu has no AMR anyway.
- **Topology hiding.** `topoh` hides internal addresses and Via/Record-Route. `topos` is the stronger option, at the cost of state; we pick `topoh` by default.
- **Header normalisation.** Done in the SBC script per carrier policy: PAI, RPID, From and Privacy, Diversion vs History-Info, and stripping IMS-only headers (P-Access-Network-Info, P-Charging-Vector, Security-Verify, feature tags).

## 3. Routing

**Outbound (UE → PSTN):**
1. **Classify at the S-CSCF.** After originating TAS processing, the S-CSCF sees a `tel:` URI or a `user=phone` SIP URI. It tries a local lookup through the I-CSCF LIR on the MSISDN.
   - "User unknown" (`DIAMETER_ERROR_USER_UNKNOWN`) means the number is not local, so the S-CSCF routes to the BGCF, which is `sip:sbc.<ims-domain>:5080`.
   - Optional ENUM (`enum` module, local zone) can replace or front this step later.
2. **Normalise at the SBC** to canonical E.164 using `dialplan` rules generated from the *Number Management* model (national prefix, international prefix, short codes).
3. **Select a route** with a generated `dialplan`-based prefix-to-route table. Each route is an ordered list of carriers with weights. Each carrier is a `dispatcher` set: gateways plus OPTIONS probing, with automatic failover on 408/5xx/timeout and configurable failover codes.
4. **Format for the egress carrier:** number format (E.164 with or without `+`, national, tech prefix), caller-ID presentation, trusted PAI or not per carrier, and `Privacy` handling for CLIR (strip PAI if the carrier is untrusted).
5. **Media:** an `rtpengine@interconnect` offer with the carrier's codec policy.

**Inbound (PSTN → UE):**
1. **Authenticate the carrier.** Registration trunks are matched on the registrar contact or the request URI user. IP-auth trunks are matched with `permissions` `allow_source_address` against the carrier address group.
2. **Normalise the called number** to E.164 with per-carrier ingress rules, and the calling number for display.
3. **Map the DID:** either straight to the subscriber's MSISDN, or through a *DID → MSISDN* translation table for operator numbering.
4. **Forward to the I-CSCF** as `tel:+<E.164>` or `sip:+<E.164>@<ims-domain>;user=phone`. The I-CSCF does the LIR and routes to the S-CSCF, then terminating TAS processing runs.
   - Unknown numbers get 404 at the I-CSCF. The SBC maps this to the carrier's preferred response.
   - **Number format detail:** MSISDNs are stored as E.164 digits **without `+`**, which is what pyHSS matches. The SBC strips `+` before handing the call into IMS, or the I-CSCF config normalises it. This is verified in Phase 6.

## 4. Carrier wizard: what the admin provides

| Step | Registration trunk | IP-authenticated trunk |
|---|---|---|
| Identity | Name, description | Name, description |
| Signalling | Registrar host/port, outbound proxy (optional), transport (UDP/TCP/TLS), realm | Carrier signalling IPs/FQDNs (one or more), port, transport |
| Credentials | Username, auth username, password (stored encrypted), expiry | — (optional tech prefix) |
| Our side | Carrier-facing binding (interface and address from the bindings list), public address if behind 1:1 NAT | Same, plus the IPs the carrier must allow (shown to the admin) |
| Numbers | DID ranges or list, number format to and from the carrier | Same |
| Caller ID | Default presentation, trusted PAI yes/no, CLIR behaviour | Same |
| Codecs | Allowed codecs (G.711 A/µ, G.722, AMR-WB), DTMF mode. Detects whether the codec pack is needed and offers to install it | Same |
| Routing | Prefixes or routes using this carrier, priority and weight, failover codes | Same |
| Limits | Max concurrent calls, CPS, allowed and blocked destinations (premium, international) | Same |
| Test | Registration status (`uac.reg_info`), OPTIONS ping, optional test call to an echo or test number | OPTIONS ping, test call |

Applying the wizard renders rows into the `kamailio_sbc` tables: `uacreg`, `address`, `dispatcher`, `dialplan`, plus an EasyIMS `carrier_policy` table read through `htable`. It then adds the firewall set entries and the rtpengine flags, and triggers RPC reloads. The SBC instance does **not** restart.

## 5. Health, failover and diagnostics

| What | Source |
|---|---|
| Registration state per trunk | `uac.reg_info`, `uac.reg_dump` (registered, failed, last error, expiry) |
| Gateway health | `dispatcher.list` (active, probing, inactive, with probe results) |
| Live calls per carrier | Dialog profiles (`dlg.profile_get_size`) per carrier |
| Carrier failover | Dispatcher next-destination on configured codes |
| ASR, ACD, failure causes | Collector: CDRs from SBC dialog events into PostgreSQL |
| Diagnostics | OPTIONS ping, DNS/SRV resolution of carrier FQDNs, TLS handshake check, codec-compatibility check (the UE codec set against the carrier's allowed list and whether the codec pack is present), and a test call with SIPp from the EasyIMS diagnostics engine |

## 6. Optional B2BUA for awkward carriers

Some carriers need a B2BUA: for originating PRACK, for strict session-timer refreshes, or to anchor re-INVITE storms. For those, EasyIMS can put an **Asterisk 22** instance (Ubuntu archive) in the path **for signalling only**. Media still goes through `rtpengine@interconnect`, using Asterisk `direct_media` or as configured.

It is off by default and enabled per carrier in Phase 6+ only if a real carrier needs it. It is documented as an interop aid, not part of the core path.

## 7. Restrictions and policy

- **Outbound restrictions** are applied first by TAS barring (per subscriber) and then by SBC destination policy (per carrier and globally: premium-rate, international, short codes).
- **Inbound restrictions:** source-IP and registration checks, `pike` flood control, `secfilter` user-agent and number blocklists, and per-carrier CPS limits.
- **Emergency numbers** are **not routed in v1** ([ADR-0020](../decisions/0020-emergency-calls-unsupported.md)). The S-CSCF answers dialled emergency URNs and numbers with a 380/explanatory response, as configured. A lab-only "emergency test route" can be enabled explicitly, with a warning.
