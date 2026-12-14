# ADR-0009: Policy: Rx for VoLTE, N5 for VoNR (upstream module, patched in if needed), degraded mode without either

- **Amended by [ADR-0022](0022-align-with-reference-vm103.md)** (VM 103 baseline: archive packages, MariaDB, Rx+N5 script, DNS-less default).
- **Amended 2026-12-12:** the N5 registration session and the PCF's notifications, as built ([below](#amendment-2026-12-12-n5-as-built)).
- **Amended 2026-12-13:** the N5 flow directions fixed, lost signalling on a registration session acted on, and the real-phone results ([below](#amendment-2026-12-13-n5-flow-directions-and-lost-signalling)).
- **Status:** Accepted as amended by ADR-0022: Rx through `ims_qos` and N5 from the P-CSCF script are built, each a site toggle. Q1 answered: EasyIMS never registers with the core's NRF. Verified on real phones with Open5GS 2.8.0 (2026-12-13, [working baseline](../../test/lab/vms/BASELINE-2026-12-13.md)): Rx set up QCI 1 dedicated bearers for VoLTE calls, and N5 a 5QI 1 QoS flow for the NR leg of 4G↔5G calls once the N5 flow descriptions were corrected ([amendment of 2026-12-13](#amendment-2026-12-13-n5-flow-directions-and-lost-signalling)). Not verified yet: 5G↔5G between two VoNR phones
- **Date:** 2026-12-10
- **Research** (local notes, not published): `08-policy-charging-emergency.md`, `01-kamailio-ims.md` §7

## Context

- **Rx is optional for calls to connect.** VoLTE calls connect without it, on the QCI 5 bearer, but some handsets drop calls after about 8 s without a dedicated bearer.
- **The PCRF rejects unknown Diameter peers.** The Open5GS PCRF needs a `ConnectPeer` entry for the P-CSCF.
- **VoNR has no Rx path.** The Open5GS PCF has no Rx, only N5 (`Npcf_PolicyAuthorization`).
- **No released Kamailio supports N5.** Upstream PR #5068 (`ims_qos_n5`) went under maintainer review on 2026-12-08.
- **docker_open5gs works around it in script,** with blocking HTTP/2 calls and no plain-HTTP callback server.
- **EPS fallback is unavailable:** Open5GS has no N26.

## Options considered (VoNR)

| Option | Pros | Cons |
|---|---|---|
| **Upstream `ims_qos_n5`**: use the release when it ships; before that, carry the PR as a documented patch on an EasyIMS-built Kamailio package | Upstream code, and our patch disappears once it's released | We must build Kamailio packages until then. PR churn |
| Script-based N5 (docker_open5gs approach) | Already exists | Blocking calls on SIP workers, no callback handling, fragile |
| EasyIMS Go "AF shim" sidecar | Full control | New telecom code we'd own. Duplicates upstream work |
| No N5 in v1 | Simplest | VoNR calls run without 5QI 1, which risks drops on some UEs |

## Decision

- **VoLTE:** Rx through `ims_qos`, enabled once the operator has added the PCRF peer. Until then the UI shows "QoS degraded", with an optional "require QoS" policy (503 when unavailable).
- **VoNR:** ship **without N5** until `ims_qos_n5` is available. In Phase 4, evaluate the PR:
  - if it is still unreleased but sound, carry it as a patch, flagged **experimental**;
  - the Go AF shim is the documented fallback if the PR stalls.
- **AF registration with the NRF:** never (owner decision, Q1). PCF discovery happens through NRF/BSF lookups only, or a configured PCF address.

## Consequences

- A "QoS status" indicator per access type: VoLTE Rx up or degraded; VoNR N5 active, experimental or off.
- The device test matrix must cover behaviour with and without a dedicated bearer.
- EPS fallback is documented as unavailable with Open5GS.

## Amendment (2026-12-12): N5 as built

[ADR-0022](0022-align-with-reference-vm103.md) replaced "no N5 until `ims_qos_n5`" with the VM 103 script client. These are its N5 parts as EasyIMS builds them:
- the P-CSCF script sends N5 requests with `http_client_request_v2pk` to the configured SCP (`npcf-policyauthorization/v1/app-sessions`);
- N5 is off by default (`n5.enabled`);
- with Rx and N5 both on, a call tries Rx first and falls back to N5.

Code: `internal/ims/templates/kamailio_pcscf/route/register.cfg` (route `N5_REG_SIGNALLING`, `N5_REG_NOTIFY`) and `kamailio_pcscf.cfg` (`event_route[nghttp2:request]`, `N5_END_CALL`, `N5_REAPER`); `packaging/kamailio/patches/0006`–`0008`.

### A registration session for IMS signalling

With N5 on, `n5.registration_session` (on by default) makes the P-CSCF create an application session for each registered UE's IMS signalling, per TS 29.514 §4.2.6.7 (Annex B.4, B.12). It runs on the 200 OK of a REGISTER. There is one session per UE address, that is, per IMS PDU session.

- **Creation.** The first registration creates the session, and the session carries:
  - `afAppId` "IMS Services" and DNN `ims`;
  - media component 0 (`medType` CONTROL) with one `AF_SIGNALLING` sub-component, flow 0: the subscription to the signalling path status;
  - events `FAILED_RESOURCES_ALLOCATION` and `ACCESS_TYPE_CHANGE`;
  - `suppFeat` "10" (IMS_SBI, which §4.2.6.7 requires).

  It carries no media, so the PCF installs no PCC rule and the RAN sees no PDU session modification. Open5GS 2.8 maps CONTROL to the `ims` DNN's default 5QI 5 / ARP 1 and answers 403 if that default is different.
- **Life cycle.**
  - A re-registration keeps the session and moves its expiry.
  - The 200 OK of a de-registration deletes it.
  - When the network de-registers the UE, or the registration expires, the delete is queued for route `N5_REAPER` (an `rtimer` every 10 s), so no SIP worker, htable timer or HTTP/2 listener waits for the PCF.
- **Failures** are logged and never fail the registration.
- **With Rx on as well,** only UEs on NR get the session: `Rx_AAR_Register` covers LTE.
- **Persistence.** Sessions are kept in htable `n5_reg` (UE address → session id, REGISTER Call-ID, registered public identity). Each entry expires with the registration plus a minute. The table is saved to its own database table (`n5_reg`, created by the agent's database fix-ups) at shutdown and reloaded at start, so a restarted P-CSCF still deletes the sessions it made and still recognises their notifications.

### The PCF's notifications

- **A notifUri per session:** `http://<P-CSCF address>:<n5.bind_port>/n5/<use>/<key>`, where `<use>` is `reg`, `mo` or `mt` and `<key>` (hex-encoded) is the UE address or the call's Call-ID. The PCF posts straight to it, not through the SCP. The path identifies the session, because Open5GS 2.8 sends its termination without a body. With newer PCFs, a body's `resUri` or `evSubsUri` identifies it.
- **The listener** is Kamailio's `nghttp2` module, serving HTTP/2 without TLS (h2c) on the P-CSCF's SIP address and the N5 notify port (`n5.bind_port`, default 7777). The firewall opens that port to the `core` set (the SCP and PCF addresses).
  - Ubuntu doesn't package `nghttp2`. EasyIMS builds it with the P-CSCF modules ([ADR-0024](0024-pcscf-modules-from-upstream-master.md)), with three upstream master fixes:
    - patch 0006: serve h2c with prior knowledge;
    - patch 0007: no default 204 after the script replied;
    - patch 0008: reject a second or out-of-context reply instead of crashing.
  - Only a P-CSCF with N5 on loads it.
- **`{notifUri}/terminate`** (usually: the UE's PDU session ended):
  - **A call** is ended through `ims_dialog` (`dlg2.end_dlg`): BYE to both sides, or 488 and CANCEL while it is being set up. Both carry `Reason: SIP;cause=503;text="Service Unavailable"`, the reason TS 24.229 §5.2.8.1.2 gives when the network names no cause.
  - **A registration's** session is forgotten.
  - Both get the `Npcf_PolicyAuthorization_Delete` that §4.2.5.3 asks for, queued for `N5_REAPER`.
- **`{notifUri}/notify`:** each event is logged.
  - `FAILED_RESOURCES_ALLOCATION` on a call's session ends the call: its media can't get its QoS.
  - `ACCESS_TYPE_CHANGE` updates what the P-CSCF knows of the UE's access type.
- **Replies.** Every notification gets 204, also for a session the P-CSCF doesn't know (it is gone either way). Any other request gets 404. Notifications appear in the SIP trace like the P-CSCF's own N5 requests, in the call's or registration's dialog.

### Reg-event subscription

The P-CSCF always subscribes to each UE's registration state (TS 24.229 §5.2.3; `ims_registrar_pcscf` `subscribe_to_reginfo`):
- **Subscription.** On a REGISTER's 200 OK it SUBSCRIBEs through the Service-Route to the S-CSCF. The S-CSCF record-routes the P-CSCF's own subscription, so refreshes and un-SUBSCRIBEs come straight back to it instead of looping through the I-CSCF. No PUBLISH is sent.
- **NOTIFY.** The registrar removes terminated contacts. Route `N5_REG_NOTIFY` then deletes the registration session of each UE whose contacts the network de-registered, unless another of its contacts is still active. A NOTIFY that lists a terminated registration without its contacts finds the UE through the public identity stored in `n5_reg`.

### Consequences of the amendment

- **Lost signalling.** The P-CSCF learns of a lost PDU session or lost signalling resources from the PCF. Calls on it end promptly with a cause, instead of waiting for media or session timers.
- **More moving parts:**
  - the notify port must be reachable from the PCF;
  - the `n5_reg` table must exist;
  - EasyIMS carries the `nghttp2` build until a Kamailio release that Ubuntu ships contains the three fixes.
- **Phase 8 must verify:**
  - registration sessions against the Open5GS PCF on real VoNR handsets, including PDU session release;
  - network de-registration;
  - a P-CSCF restart while sessions exist.

## Amendment (2026-12-13): N5 flow directions and lost signalling

- **Flow directions.** Every N5 `fDescs` pair in the P-CSCF's `mo.cfg` and `mt.cfg` named the directions the wrong way round. TS 29.214 §5.3.8, which Npcf_PolicyAuthorization reuses, makes `permit out` the downlink rule (from the far end towards the UE) and `permit in` the uplink rule (from the UE). With the rules reversed, the 5QI 1 flow's packet filters named the UE's own address as the far end: an iPhone on NR rejected the PDU session modification, and a gNB refused a Pixel's flow. Fixed in `925ae1e`; `TestN5FlowDescriptionsPointAtTheUE` guards it. LTE was not affected: Rx flow descriptions come from `ims_qos`.
- **Lost signalling on a registration session.** A `FAILED_RESOURCES_ALLOCATION` notification for a UE's registration session is no longer only logged. As with Rx (TS 29.214 §4.4.6.3), the P-CSCF deletes that session and counts it (`n5_signalling_lost`, "N5 signalling lost" on Health); the UE's next REGISTER creates a new one.
- **Verified on real phones** with Open5GS 2.8.0, an eNodeB and a gNodeB (2026-12-13, [working baseline](../../test/lab/vms/BASELINE-2026-12-13.md)): VoLTE calls with QCI 1 dedicated bearers through Rx, and 4G↔5G calls in both directions, where the NR leg's N5 app session was created (`201`) and the gNB accepted the 5QI 1 flow. Not verified yet: a call between two VoNR phones, and the registration session's PDU-session-release and restart cases listed above.
