# ADR-0031: Charging: the OCS stays external; EasyIMS builds the IMS half (Ro), with SigScale as the reference OCS

- **Status:** Accepted (owner, 2026-12-13). Built, with unit tests and lab checks; tested live on the dev VM in both modes (see the amendments); the known issue of the first live tests is fixed (patch 0032). The owner decisions below are built as picked.
- **Date:** 2026-12-13
- **Deciders:** project owner, architect
- **Research:** [20-charging-ocs.md](../research/20-charging-ocs.md) (local), [08-policy-charging-emergency.md](../research/08-policy-charging-emergency.md) §B4
- **Relates to:** ADR-0008 (packet-core boundary), ADR-0011 (exposure), ADR-0014 (every setting in the GUI), ADR-0019 (observability), ADR-0020 (emergency), ADR-0024 (components built from source), ADR-0025 (PSTN gateway), ADR-0027 (SMSC), ADR-0028 (VoWiFi, the same external-function pattern), ADR-0029 (TAS, conference)

## Context

The owner asked: "Sigscale for charging, is that packet core? or should be on our side?"

**Where charging sits.** Online charging is its own domain, the operator's charging/BSS side. One OCS (a CHF in 5GC) serves several clients:

| Client | Interface | Domain | In our stack |
|---|---|---|---|
| SMF / PGW-C | Gy (EPC), Nchf (5GC) | Packet core | Open5GS: Gy since v2.4.7, EPC only; **no Nchf** at main 2026-12-12 |
| S-CSCF (with IMS-GWF), AS | Ro, session (SCUR) | IMS | Kamailio `ims_charging` 6.0.5: SCUR only; off today (`WITH_RO`) |
| SMS node (IP-SM-GW) | Ro, event (IEC/ECUR), TS 32.274 | IMS / SMS | VectorCore SMSC: Sh, SGd, S6c only, no Ro |
| MGCF, BGCF | Rf only (offline) | IMS | Asterisk CSV CDRs, EasyIMS `calls` table |

**What exists (research note 20):**
- **SigScale OCS** is a real prepaid OCS:
  - Apache-2.0, Erlang/OTP; v3.5.0 (2026-11-19), monthly releases;
  - company-backed, with one active developer;
  - packages for Ubuntu 26.04 and 24.04, and a Docker image `sigscale/ocs:3.5.0-1` (amd64);
  - Ro/Gy with SCUR, ECUR and IEC; TM Forum APIs (catalog, inventory, balance); its own web UI; CHF-format CDRs.
  
  It has no Rf, no Nchf (a separate SigScale CHF does Nchf), no IEC refund, no Ro ASR/RAR and no rating by APN. It accepts a Diameter peer only if the peer's address is in its client table, and by default it matches subscribers by MSISDN or IMSI.
- **Open5GS** can send Gy for data to the same OCS, in EPC mode only, with one global switch (`smf.ctf.enabled`). Gy covers the `ims` APN too, and a refused CCR-Initial rejects the session. So with an OCS that can't zero-rate by APN, a subscriber out of data credit can lose IMS.
- **`ims_charging` (6.0.5)**:
  - charges sessions (`Ro_CCR` on initial INVITEs, CCR-Update before the grant ends, CCR-Termination on BYE, BYE with `Reason: outofcredit` when credit runs out);
  - has **no event charging, no CCFH and no announcement hook**, and fails closed when the OCS doesn't answer;
  - upstream has fixed a crash and a lock bug in it since 6.0.5.
- **Our S-CSCF's `WITH_RO` path is not usable as it stands:**
  - no OCS peer in `scscf.xml`;
  - the CCR goes out before the emergency 380 and the `999` test number;
  - a SIP-URI identity that SigScale's default rejects;
  - swapped result-code labels;
  - conference dial-outs (PAI = the conference URI) would be refused, and forwarded legs charged to the caller twice.
- **Alternatives:** CGRateS (AGPL-3.0) works over Diameter, but with operator-written templates. free5GC's and SigScale's CHFs are Nchf-only. Kamailio `ims_ocs` is a toy. No other maintained open-source OCS exists.

**Constraints:**
- EasyIMS never installs or configures a packet-core function (ADR-0008).
- Every setting is in the GUI (ADR-0014).
- Emergency handling must not change (ADR-0020).
- Components are built from source with our patches (ADR-0024).
- No Docker at runtime.

## Options considered

| Option | Pros | Cons |
|---|---|---|
| A. No online charging (CDRs only, today) | No cost | No prepaid voice or SMS; `WITH_RO` stays a trap that breaks emergency and conference handling |
| **B. External OCS; EasyIMS builds the IMS half** | Keeps ADR-0008. Works with any RFC 4006 / TS 32.299 OCS. One balance across data, voice and SMS when the operator points the SMF at the same OCS. ≈ 4–5 engineer-weeks | The operator runs SigScale (its own UI and users). The data-charging coupling stays operator-side |
| C. Bundle SigScale as an optional module | One box for small operators | EasyIMS becomes the BSS (catalog, tariffs, top-ups, care) and a node the packet core peers with for Gy. Erlang/Mnesia runtime, second UI and user store, amd64-only image, a monthly release train. Still needs all of B |
| D. Own Go OCS | Full control | Rating and balance management is a product of its own; months of work |

## Decision

**Option B.** The OCS is an external charging/BSS function, shared by the packet core (Gy) and the IMS (Ro), and ADR-0008 stands. EasyIMS does not install, configure or upgrade an OCS. It builds the IMS half, and SigScale OCS is the reference OCS for the lab and the docs.

1. **Own `ims_charging` build.** Rebuild it from Ubuntu's 6.0.5 source in `packaging/kamailio` (ADR-0024 pattern), with:
   - the upstream fixes since 6.0.5 (6.0: `128af38513`, `b8da6efa25`; master: `632b54f3ad`, `f7bd4bce8a`, `610e5dec4d`, `d032c927bd`);
   - EasyIMS patches:
     - (a) a mid-call failure policy (`continue`/`terminate`) when a CCR-Update times out or can't be sent;
     - (b) the custom-identity AVP applied to terminating CCRs too;
     - (c) an `event_route` before the module ends a call for lack of credit;
     - (d) Role-Of-Node FORWARDING when the script asks for it.
2. **S-CSCF Ro client** (replaces today's `WITH_RO` blocks):
   - **Peers:** OCS peers and realm routes in `scscf.xml` with the core-facing source address; no `ro_forced_peer`, so cdp fails over by metric and keeps each session on the OCS that answered; `destination_realm` = the OCS realm; `origin_host`/`origin_realm` left unset.
   - **Identity:** the served user's MSISDN as E.164 digits (`custom_user_avp` = `tel:+…`, `strip_plus_from_e164 1`).
   - **Exemptions** checked **before** any CCR: `urn:service:sos*`, the emergency numbers, `999` and operator-listed short codes are never charged or blocked.
   - **Failure policy at setup:** on no answer or no peer, *continue uncharged* (with a dialog-timeout cap and an alarm) or *reject*. Same setting for mid-call through patch (a).
   - **Answers:** a corrected result-code map (4012 credit limit, 4010 service denied, 5030 unknown user, 5031 rating failed).
   - **Late offer:** an INVITE without SDP skips the CCR and follows the failure policy, logged.
3. **Forwarded and conference legs:**
   - on the retarget path the S-CSCF charges the **forwarding user** (from the TAS's History-Info/Diversion);
   - the TAS puts the **conference creator** on the focus's dial-outs, and the S-CSCF charges them to the creator.
4. **SMS:** the vendored VectorCore SMSC gets an Ro **IEC** client (TS 32.274: the SMS node charges):
   - MO only, debit on accept;
   - `32274@3gpp.org`, one unit per segment;
   - refusal → RP-ERROR;
   - the same failure policy.
   
   The S-CSCF does not charge MESSAGE.
5. **PSTN breakout** is charged by the originating CCR, rated by the OCS on the dialled number (passed as Application-Provided-Called-Party-Address). The Asterisk gateway stays offline-only (its CDRs).
6. **Out of credit:**
   - at setup, an announcement played as early media by the Asterisk gateway, then 402;
   - mid-call, a short warning tone through rtpengine from patch (c), then BYE with `Reason: outofcredit`.
7. **GUI: IMS setup → Charging**, off by default:
   - OCS peers (identity, address, port, metric), the OCS realm, a CER/CEA probe that shows the client entry the OCS needs;
   - reservation/update/early-update timers, and Tx (cdp `TransactionTimeout`, shared with Cx: warned);
   - the failure policy at setup and mid-call, with the uncharged-call cap;
   - scope: originating on; terminating off; forwarding and conference charge-to on; SMS;
   - the exemption list (emergency and `999` read-only);
   - the identity format; Service-Context-Id parts and voice/video Service-Identifier and Rating-Group;
   - the out-of-credit prompt and response code;
   - all `ims_charging` parameters in the catalog and Advanced mode.
8. **Visibility:**
   - **Health:** peer state, last CEA (an unknown-peer refusal is explained as "add this address to the OCS's client table"), CCR latency and timeouts, uncharged calls.
   - **Metrics:** the `ims_charging` counters and the SMSC IEC counts in Prometheus, and an Overview "Charging" card.
   - **Trace explain:** CCR/CCA fields, the result codes in plain words, FUI, `Reason: outofcredit`, and the failure-policy outcome.
   - **CDRs:** the Ro Session-Id, the charged identity and the final result in the `calls` table.
9. **Requirements sheet: a "Charging (OCS)" section:**
   - **generic:** Ro app 4, the S-CSCF and SMSC addresses to allow, the Service-Context-Ids, the identity format, the result codes;
   - **SigScale:** `sys.config` with explicit Origin-Host/Origin-Realm and `sub_id_type [msisdn, imsi]`, Diameter clients, voice and SMS offers, product/service/bucket, top-up;
   - **optional data with Open5GS:** `ctf.enabled`, the `ConnectPeer`, and the **IMS APN warning**: a second SMF with Gy off for `ims`, or an OCS that rates by APN.
   
   SigScale on the same host (its own Ubuntu package) is a documented layout, not managed by EasyIMS.
10. **Lab** (dev host, not product):
    - a Go fixed-grant Diameter responder in `test/lab` for CI and failure cases;
    - `sigscale/ocs:3.5.0-1` in Docker beside the Open5GS lab for voice, forwarding, conference, SMS and OCS-down tests.
    
    Gy needs an LTE RAN (UERANSIM is 5G-only) and is optional. Each part is "built, unverified" until it has run there.
11. **Not done:** no bundled or EasyIMS-written OCS; no Rf; no Nchf (Open5GS has no client); no IEC refund (SigScale has none).
12. **Option C is deferred.** It needs a new ADR, and only when owners repeatedly ask for one box, an OCS can be installed and configured non-interactively through a stable API, and its upstream has more than one maintainer.

### Questions for the owner

| # | Question | Options | Recommended |
|---|---|---|---|
| C1 | Where does the OCS live? | (a) none; (b) external, EasyIMS builds the IMS half; (c) bundle SigScale; (d) own OCS | (b). **Owner, 2026-12-13: (b)** |
| C2 | Reference OCS | (a) SigScale 3.5.x; (b) CGRateS; (c) both tested | (a), CGRateS documented only |
| C3 | Failure policy when the OCS doesn't answer | (a) fail closed; (b) fail open with cap and alarm; (c) a setting, default (b) | (c): continue, 60-minute cap, alarm |
| C4 | Which calls are charged | (a) originating; (b) originating + terminating | (a) default, (b) selectable |
| C5 | Identity sent | (a) MSISDN as E.164 digits; (b) SIP URI | (a) |
| C6 | SMS charging | (a) SMSC sends IEC; (b) S-CSCF charges MESSAGE; (c) none | (a) |
| C7 | Forwarded and conference legs | (a) forwarding user / conference creator pays; (b) exempt | (a) |
| C8 | Out of credit | (a) plain 402/BYE; (b) setup announcement; (c) (b) + mid-call tone | (c) |
| C9 | Data-charging guidance | (a) sheet section with the IMS APN warning; (b) none | (a) |
| C10 | Lab OCS | (a) Go stub in `test/lab` only; (b) also a test OCS in the product | (a) |

## Consequences

- **Easier:**
  - Operators who run an OCS (SigScale, CGRateS or commercial) get prepaid voice, video and SMS with failure handling they choose, emergency calls untouched, and the cause of every refusal visible.
  - Data and IMS can share one balance without EasyIMS touching the core.
- **Harder or new:**
  - About 4–5 engineer-weeks plus 1–2 weeks of lab time.
  - One more rebuilt Kamailio module with EasyIMS patches to carry, and an Ro client patch in the vendored SMSC.
  - EasyIMS tracks SigScale's behaviour (client table, identity types, versions) in its docs and requirements sheet, as it does for Open5GS.
  - The data-charging hazard for the IMS APN can only be warned about, not fixed, by EasyIMS.
- **Revisit when:**
  - Open5GS gains an Nchf client: then document SigScale CHF or free5GC CHF;
  - the option C triggers in decision 12 are met;
  - SigScale gains APN-aware rating or IEC refund;
  - `ims_charging` upstream gains event charging or CCFH, which would let us drop patches.

## Amendment (owner, 2026-12-13): CHF mode via an EasyIMS Ro→Nchf gateway

The owner added a second charging server type. Decision 11's "no Nchf" now means only that Kamailio and the SMSC don't speak Nchf themselves.

- **Charging server type** (Charging page): **OCS (Diameter Ro)**, as decided above, or **CHF (5G, Nchf)**. In both modes the charging system is the operator's and shared with the packet core; EasyIMS never installs one.
- **CHF mode** runs **easyims-chfgw**, an EasyIMS Go service, the same pattern as easyims-mmtel:
  - it listens for Diameter on a loopback address (default 127.0.1.8:3868, identity `chfgw.<IMS domain>`, realm `charging.<IMS domain>`) and accepts only the S-CSCF and the SMSC;
  - it maps session charging (CCR-I/U/T) to Nchf_ConvergedCharging v3 Create/Update/Release, and immediate event charging to a one-time event, and maps the CHF's answers back to Diameter result codes (QUOTA_LIMIT_REACHED → 4012, USER_UNKNOWN → 5030, no CHF answering → 3002, which the S-CSCF treats under the failure policy);
  - it finds the CHF from up to two static apiRoots or through NRF discovery, with TLS pinned to an operator CA, optional OAuth2 (the client secret in the secret store, masked, replaceable), per-request timeouts, failover to the second CHF within a budget that ends before the S-CSCF's Tx, and a status endpoint and Prometheus metrics on loopback.
- **The rest is unchanged:** the S-CSCF and the SMSC keep the same Ro client, scope, failure policy, exemptions and out-of-credit handling; only the peer they are configured with changes (the gateway instead of the OCS).
- **Restarts:** switching mode rewrites the S-CSCF's charging peer and the SMSC's Ro block and starts or stops the gateway; a change to the gateway's settings restarts only the gateway. The gateway's name records are marked so that they don't restart the other services that resolve names.
- **Lab:** SigScale CHF 1.0.9 in front of the SigScale OCS (test/lab/charging); free5GC's CHF is optional and not set up.
- **Found in the lab:** SigScale CHF needs `msisdn-<digits>` subscriber identifiers, node functionality `IMS_Node` for voice and `SMSF` for SMS, the singular unit names, the SMS units in `requestedUnit`, and used units without a `serviceId` (with one, the OCS debits them apart from the reservation and charges the reservation again at the release: a call that ran out of credit cost its last grant twice); it rates neither by destination nor by direction. The Charging page's "CHF dialect" setting covers these.

Code: `internal/chfgw`, `internal/diameter`, `cmd/easyims-chfgw`, `internal/ims/chfgw.go`; GUI on the Charging page.

## Amendment (2026-12-13): as built, and what the lab found

- **Kamailio:** `ims_charging` is built by EasyIMS with patches 0022–0028 (`packaging/kamailio/README.md`). The CCR as upstream builds it (no Auth-Application-Id, a Vendor-Specific-Application-Id, Accounting-Record-Type/Number) is refused by SigScale OCS with 5001; patch 0028 sends the RFC 4006 shape, and with it SigScale grants. The warning route is `event_route[charging:outofcredit]` (Kamailio's parser takes no `_` before the `:`).
- **SigScale OCS 3.5.0, measured:** it admits a Diameter client by the CER's Host-IP-Address; every grant is 60 s whatever is asked; less than 60 s of credit refuses the CCR-Initial with 4012 (no partial grant); running out mid-call refuses the CCR-Update with 4012 and never sends a Final-Unit-Indication, so the warning tone plays in the seconds left of the last grant; an IMSI-only subscriber is unknown (5030): services are keyed by MSISDN.
- **4011** (credit control not applicable) lets the call go on uncharged, without the cap.
- **Not built:** decision 8's CDR fields; EasyIMS has no `calls` table to carry them.

## Amendment (2026-12-13): live tests on the dev VM (OCS and CHF mode)

- **Passed in both modes** against SigScale OCS 3.5.0 / CHF 1.0.9: a call charged until the balance ran out (real CCR-Update refused with 4012, warning tone seen as RTP at the UE, BYE with `Reason: outofcredit`, CCR-Termination); the zero-balance announcement (183, the prompt as RTP at the UE, then 402); terminating charging (both parties debited); a forwarded call charged to the forwarder; conference dial-outs charged to the creator; an SMS charged once, then refused at zero; the charging system unreachable under both setup policies (continue: uncharged, capped, counted, alarmed; reject: refused) and both mid-call policies; 999 unaffected with charging down.
- **Fixed on the way:** the announcement extension used `LOCAL()` outside a Gosub and played nothing; 503 is no longer offered as a refusal code (the TAS turned it into 500 for the phone, RFC 3261 §16.7), the default is 500; the `sigscale` CHF dialect leaves `serviceId` out of used units (SigScale charged a run-out call its last grant twice with it).
- **The cap on a call let through uncharged at setup** ends it with a BYE carrying `Reason: dialog_timeout` (the bare word); the mid-call cap and every other cut-off carry `Reason: outofcredit`.
- **Known issue (fixed since, see the amendment below):** when the CCR-Initial gets an *answer* with an error (3xxx, such as 3002 from easyims-chfgw when no CHF answers) rather than no answer, ims_charging keeps the call's Ro session and arms its timer at the answer. About 25 s later it tries a CCR-Update, which fails, and the mid-call policy applies: under `continue` the call goes on to the same cap (it is also counted as "lost charging mid-call", and a CCR-Termination gets 5002); under `terminate` the call is cut about 30 s after the answer instead of lasting up to the cap. A fix belongs in ims_charging (drop the Ro session when the CCA-Initial fails) as a further patch; until then keep the mid-call policy at `continue` (the default) in CHF mode.

## Amendment (2026-12-13): a failed CCR-Initial ends the Ro session (patch 0032)

- **Fixed:** ims_charging patch 0032 ends the call's Ro session when the CCR-Initial gets an error, a refusal or no answer: no CCR-Update or CCR-Termination follows, "Charged calls now" is given back, and the S-CSCF logs it once (`Ro session [...] for Call-ID [...] ended: its CCR-Initial got Result-Code N; no further CCRs`). The setup failure policy decides the call once; the mid-call policy no longer applies to a call that was never charged. The advice to keep the mid-call policy at `continue` in CHF mode no longer applies.
- **Tested live on the dev VM:** CHF mode with SigScale's CHF stopped (3002 from easyims-chfgw): under `continue` with the mid-call policy at `terminate`, a 60 s call ran to its end (before, it was cut about 30 s after the answer), counted once as uncharged, one CCR in all; under `reject`, refused with 500, no CCR-Termination. OCS mode with the lab stub answering 3004: the same under both setup policies; answering 4011: a 60 s call uncharged, one CCR. OCS mode with SigScale refusing (zero balance, 4012): the announcement, 402, no CCR-Termination.

## Amendment (2026-12-13): gateway sessions survive a restart

A restart of easyims-chfgw (an upgrade, a settings change, a crash) used to forget every open charging session: the next CCR-Update or CCR-Termination of a call in progress got 5002 (unknown session), the call lost charging mid-call, and its resource on the CHF stayed open until the CHF timed it out, its reservation held.

- **Choice: one JSON file per open session in the gateway's own state directory** (`/var/lib/easyims-chfgw/sessions`, systemd `StateDirectory`, mode 0700, files 0600), written before the CCA is sent (temporary file, fsync, rename) and removed when the session ends. It holds what the next request needs: the Diameter Session-Id and peer, the subscriber, the CHF's apiRoot and where it came from (static or NRF), the resource URI, the failover state, the invocation sequence number, the window of request numbers seen, the last request number and its answer (so a retransmission after the restart is answered from the replay cache), the time of the last request, a reauthorization pending, and the record's counters. No OAuth2 token is kept; a new one is fetched.
- **Rejected:** the EasyIMS database (a network dependency in the charging path, and easyims-api is not a dependency of the gateway); Redis or a key-value store (a new component, and new dependency, for a few hundred small records); keeping the session on the CHF alone (Nchf has no way to look a session up by Diameter Session-Id).
- **On start** the gateway reads the files: a session that had a request within its idle limit (`sessions.max_idle`, or twice its last grant or validity time plus a minute when longer) is carried on; an older one, whose call has ended, is an **orphan**: the gateway sends it a Release (FINAL trigger, the usage it last knew) and removes it. Unreadable files are removed and logged. While running, a session that goes idle past the limit is now also released on the CHF (it used to be dropped silently).
- **Seen in Status:** sessions saved (yes/no), restored and released since the start, the last save error; a save failure younger than 15 minutes is a problem on the Charging page and Health. Metrics `easyims_chfgw_sessions_restored_total`, `_sessions_orphans_released_total`, `_state_errors_total`.
- Advanced (`chfgw.yaml`): `state.dir`, `state.records`. EasyIMS always sets both.

Code: `internal/chfgw/state.go`, `sessions.go`, `gateway.go`; tests in `state_test.go` (restart mid-call carries on to the right CHF resource; orphans are released; expiry releases).

## Amendment (2026-12-13): charging records

Decision 8's CDR fields were not built ("no `calls` table"). They are now, as **charging records**: one row per charged (or charge-attempted) call leg or SMS, kept by EasyIMS and listed on the Charging page (**Charged calls** tab). They are an operator's view and a troubleshooting aid; the charging system's own CDRs stay the billing record.

- **Fields:** kind (call, SMS), mode (OCS, CHF), direction (orig, term, fwd, mo), subscriber, other party, started / answered / ended, duration, units requested / granted / used (seconds or messages), result (charged, unanswered, out_of_credit, refused, uncharged, rejected, not_applicable, lost_midcall, unreachable, expired, released), the failure policy applied, the Result-Codes of the initial, last update and final request, the number of CCRs, the Diameter peer, in CHF mode the CHF's apiRoot and resource, a reason, the Ro Session-Id and the SIP Call-ID (the SMSC's message id for an SMS), and which components reported it.
- **Sources are the components that charge, never a trace:**
  - **The S-CSCF:** Kamailio patch 0040 adds a record writer to ims_charging. It writes one line when the CCR-Termination is answered (or fails), when a session is destroyed without one, and when a CCR-Initial can't be sent. Modparams `record_file`, `record_setup_policy`.
  - **The SMSC:** VectorCore patch 0017 writes one line per IEC (`ro.records_file`).
  - **easyims-chfgw** (CHF mode): writes one line per session or event, with the CHF side (apiRoot, resource, the CHF's view of the result), and for sessions it expired or released itself.
- **Transport:** each writes JSON lines (EasyIMS spool format 1, `internal/chargingrec/line.go`) to a file in its own state directory, one append per record, capped at 64 MiB if never collected. easyims-api collects every 15 s through the agent: the agent renames the spool aside, waits for writers that had it open, and pages it out. The API stores each line, merges the lines of one call by its Ro Session-Id (the S-CSCF's or SMSC's line wins; the gateway's fills in the CHF side), and only then acknowledges, so the agent deletes the file. Storing is idempotent: a page read twice changes nothing.
- **Stored** in the EasyIMS database (`charging_records`, migration 00012), indexed by start time, subscriber, result and mode.
- **Retention:** 90 days and at most 1,000,000 records by default (1–3650 days, 1,000–5,000,000 records), pruned hourly and on save; a settings history kind (`chargingrecords`) with rollback. Permissions: reading and the CSV export need `logs.read` (records name subscribers and whom they called, like the SIP trace), the retention `system.write`; exports are audited.
- **GUI:** filters (subscriber or other party, from/to, kind, mode, result), 50 a page, a row opens every field, a guide to each field and result, CSV export of the filtered records (up to 100,000; values that a spreadsheet would run as a formula are prefixed with `'`).

Code: `internal/chargingrec`, `internal/agent/chargingrec.go`, `internal/api/charging_records_handlers.go`, `migrations/00012_charging_records.sql`, `packaging/kamailio/patches/0040-*`, `packaging/vectorcore-smsc/patches/0017-*`, `web/src/components/charging/Records.tsx`.

## Amendment (2026-12-13): free5GC's CHF in the lab

free5GC v4.3.0's CHF (1.2.6) with its own NRF and MongoDB now runs on the lab's charging VM, at its own address (`test/lab/charging/free5gc-up.sh`). Read from its source and probed from the gateway's side, it differs from TS 32.291 in ways that stop every call and SMS through the gateway as built: it knows subscribers only as `imsi-`; it rates volume only (time and events get no grant); a Create never grants (the grant comes on the first Update); it refuses a usage report without a `requestedUnit`; it sends an empty Final-Unit-Indication on every grant; it never refuses for quota (the last grant carries FUI TERMINATE and the balance goes negative, later grants are empty); its NRF wants `requester-nf-type` AF and registers the CHF with an absolute `apiPrefix`; with OAuth2 on, only a registered NF instance gets a token. These become gateway settings (a dialect, like `sigscale`) after live tests; until then free5GC is a lab target, not a supported CHF.

## Amendment (2026-12-13): the free5gc CHF dialect

Charging → CHF dialect gains **free5gc**, next to standard and sigscale, so free5GC's CHF 1.2 (v4.3.0)
charges calls and SMS through `easyims-chfgw`. The dialect turns on gateway settings, each also usable
alone in `chfgw.yaml`:

- `subscriber_id: imsi` with `imsi_lookup` (pyHSS's local API, `GET /ims_subscriber/ims_subscriber_msisdn/{msisdn}`):
  the IMSI is sent, looked up from the MSISDN when the CCR has none (the SMSC sends only the MSISDN).
  Known numbers are cached for 10 minutes, unknown ones for 1 minute. An unknown number is 5030; an HSS
  that doesn't answer is 3002, so the failure policy decides.
- `units_as_volume`: seconds and messages go as `totalVolume`, one unit each; the grant is read back in the
  unit asked for.
- `grant_by_update`: a Create answered without a grant is followed at once by an Update asking for the same
  units. free5GC rates only usage blocks that carry an ONLINE_CHARGING `usedUnitContainer`, so that Update
  reports zero used.
- `requested_unit_always`: an empty `requestedUnit` next to usage-only containers.
- `empty_grant: refused`: an empty grant to a request for units is 4012 (free5GC never refuses for credit).
- `event_as_session`: an SMS is charged as Create, Update, Release reporting the units used, because free5GC
  rates no one-time event. With `event_extra_units: 1` it reserves one spare unit: free5GC leaves a
  subscriber's rating group "debit only" (empty grants) after a session whose last report uses all it
  reserved, until a recharge, so without the spare unit each subscriber could send one charged SMS per
  recharge. free5GC refunds the spare unit. The answer to the SMSC carries the units debited.
- NRF discovery asks as `requester-nf-type` AF.

For every dialect: a Final-Unit-Indication without `finalUnitAction` is ignored, an absolute NRF `apiPrefix`
is used as the API root, and the Release of a resource opened for a refused request carries the
subscriber (free5GC finds the session by it, and answered 400 without).

Live on the dev VM against free5GC (ue1 at 100 units): a call was granted, the gateway was restarted
mid-call and restored its session, the next Updates and the Release reached the same resource, and the call
ended on free5GC's last grant (FUI TERMINATE) as `out_of_credit`. Because free5GC grants the whole request
even when the balance can't pay, that call ran 129 s on 100 units (the balance went to -30). An SMS was
refused with 4012 while out of quota and charged one unit after a recharge; the next SMS was then refused
until the spare unit was added. With NRF discovery (no static root), free5GC's NRF gave the CHF's root
from its absolute `apiPrefix`. Limits that stay: free5GC rates
volume only, so a minute and a message cost the same per unit unless rated on separate rating groups; a call
whose last report uses all its remaining reservation leaves the subscriber "debit only" until a recharge
(rare: the S-CSCF reports before a grant runs out); a CHF restart loses its sessions (400, which the gateway maps to 5012, not 5002); with OAuth2 on, the gateway's
NF instance id must first be registered in free5GC's NRF as an AF.
