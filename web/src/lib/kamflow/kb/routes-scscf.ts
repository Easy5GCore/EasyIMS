// Route blocks of the S-CSCF script
// (internal/ims/templates/kamailio_scscf/kamailio_scscf.cfg.tmpl and the generated
// pstn.cfg from pstn.cfg.tmpl). The S-CSCF is the registrar (IMS-AKA with the
// HSS over Cx), runs the iFCs (ISC to application servers), and is also the
// BGCF: it decides on PSTN breakout to the Asterisk gateway (ADR-0025).
import type { RouteDoc } from "./types.ts";

export const scscfRoutes: RouteDoc[] = [
  {
    component: "scscf",
    kind: "request_route",
    name: "",
    title: "Main request route (every SIP request)",
    purpose:
      "Runs for every SIP request the S-CSCF receives and decides which case it is: SMS hand-off, registration, reg-event subscription, an in-dialog request, an originating request (from our own subscriber) or a terminating one (to our subscriber).\n\n" +
      "The same S-CSCF serves both ends of a call between two EasyIMS subscribers: the INVITE arrives once as originating (Route `sip:orig@scscf…`, from the P-CSCF), is sent to the I-CSCF, and comes back from it as terminating.",
    steps:
      "1. Every request is logged at NOTICE (`SCSCF: <method> <R-URI> …`), then `route(REQINIT)`.\n" +
      "2. `BLOCK_IMS_SMS` (not defined in EasyIMS): would refuse MESSAGE with 403 and a Contact header.\n" +
      "3. `ROUTE_SMS_TO_VECTORCORE` (defined when SMS over IMS is on, setting `smsc.enabled`): a MESSAGE whose From user is not `smsc` is relayed to the external SMSC (`smsc.<domain>`, port `smsc.port`). A MESSAGE from the SMSC itself (MT SMS) falls through to normal terminating routing.\n" +
      "4. REGISTER: `route(REGISTER)`. SUBSCRIBE or PUBLISH for the `reg` event: `route(SUBSCRIBE)` / `route(PUBLISH)`.\n" +
      "5. `loose_route()` consumes the S-CSCF's own Route entry; `$route_uri` keeps it for the checks below.\n" +
      "6. **Self-relay recovery**: R-URI user `mo`/`mt` (our own Record-Route entry) and a saved `$dlg_var(pstn_target)`: the R-URI is restored to the PSTN gateway's target and relayed. Some phones send ACK/BYE of a gateway call to the S-CSCF's own Record-Route URI; relayed as is, they looped to the S-CSCF itself.\n" +
      "6a. **Gateway Contact recovery** (PSTN gateway on): R-URI user `gw` addressed to this S-CSCF with a saved `$dlg_var(gw_contact)`: the R-URI becomes the gateway's real Contact and the request is relayed. A re-INVITE/UPDATE from the gateway with the loopback Contact gets `route(GW_CONTACT)` first.\n" +
      "7. CANCEL: relayed if `t_check_trans()` finds the INVITE, else 481. ACK: relayed.\n" +
      "8. Every method except REGISTER/SUBSCRIBE: `setflag(FLT_DIALOG)` so ims_dialog tracks the dialog; with `WITH_CDR` (always defined) also `setflag(FLT_ACCT)` and `$avp(s:cdr_dst_user) = $rU`, so acc writes a CDR (and a missed-call record) with the dialled user captured before any PSTN rewriting.\n" +
      "8a. INVITE with X-EasyIMS-Charge-To (the TAS's word on who pays for a forwarded leg or a conference dial-out): with `WITH_RO`, believed only from the TAS (`$si == RO_TAS_IP`) and kept in `$avp(ro_charge_to)` and `$avp(ro_role)`; from anywhere else a warning is logged. The header is removed either way and never leaves the S-CSCF.\n" +
      "9. **Originating** (Route user `orig`, or `isc_from_as(\"orig\")`: back from an AS on the originating side): a `;phone-context=` is removed from the R-URI user part (`msg_apply_changes()`), then `route(orig)`.\n" +
      "10. Otherwise `isc_from_as(\"term\")`: `-2` means a terminating AS retargeted the request (call diversion), so it continues as originating (`route(orig)`); with `WITH_RO`, `$avp(ro_retarget) = 1` marks it a forwarded leg for charging.\n" +
      "11. In-dialog: `is_in_profile(\"orig\")` or a To tag with Route user `mo` goes to `route(orig_subsequent)`; with `mt`, `route(term_subsequent)`.\n" +
      "12. **Terminating**: for our own domain (`myself`, the IMS domain or a `tel:` URI; with additional home domains also those, HOME_DOMAINS_RE, after `route(HOME_DOMAIN)` has moved the Request-URI to the home domain the callee is registered in) an IMPU that has no record here gets `assign_server_unreg()` (Cx SAR for an unregistered user, resumes in `UNREG_SAR_REPLY`); otherwise `route(term)`. Any other domain: 403 \"Forbidden - Domain not served\".",
    ims:
      "S-CSCF procedures in TS 24.229 §5.4: registration §5.4.1, originating requests §5.4.3.2, terminating requests §5.4.3.3. ISC per TS 23.218.",
    related: ["REQINIT", "REGISTER", "SUBSCRIBE", "PUBLISH", "orig", "term", "orig_subsequent", "term_subsequent", "UNREG_SAR_REPLY", "PSTN"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "UNREG_SAR_REPLY",
    title: "SAA for an unregistered callee: continue terminating",
    purpose:
      "Resumed by ims_registrar_scscf when the HSS answers the Server-Assignment-Request that `assign_server_unreg()` sent for a callee with no record on this S-CSCF. A successful SAA downloads the callee's service profile (iFCs) and creates an unregistered IMPU record, so terminating services can run.",
    steps:
      "1. `$avp(s:saa_return_code)` **1**: `route(term)`. The callee has no contacts, so `route[FINAL_TERM]` answers 480 unless an iFC sends the call to an AS first.\n" +
      "2. **-1** (no user data), **-2** (the HSS refused the assignment or did not answer) or anything else: 480 \"Temporarily Unavailable\". The module sends no reply for an unregistered-user assignment (it does only for `save()`), so the script must; it used to only log, leaving the caller without an answer.\n" +
      "3. The block always ends with `exit`.",
    ims: "Server-Assignment-Type UNREGISTERED_USER: TS 29.228 §6.1.2, TS 24.229 §5.4.3.3.",
    related: ["", "term", "FINAL_TERM"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "REQINIT",
    title: "Per-request sanity checks",
    purpose:
      "First block of every request: refuses or drops requests that should not be processed and absorbs retransmissions.",
    steps:
      "1. Shared-memory check: `100 - free / (total / 100)` (percent in use) above 95 gives 503 \"Server overloaded\". EasyIMS change: it used to be `1 - free/total`, which integer division makes 1 (or 0), so it never fired.\n" +
      "2. Script-mode SIP capture is compiled out (`CAPTURE_SCRIPT_MODE` not defined); siptrace `trace_mode` 1 mirrors every message to the HEP collector anyway.\n" +
      "3. `mf_process_maxfwd_header(\"10\")`: 483 \"Too Many Hops\".\n" +
      "4. `sanity_check(\"1511\", \"7\")`: malformed requests are logged and dropped (Via and Proxy-Require checks are left out).\n" +
      "5. Shutdown mode: new requests get 503.\n" +
      "6. OPTIONS to the S-CSCF itself: `options_reply()`.\n" +
      "7. `t_lookup_request()`: retransmissions are dropped.\n" +
      "8. INVITE: an immediate 100 Trying.",
    related: [""],
  },
  {
    component: "scscf",
    kind: "route",
    name: "PUBLISH",
    title: "PUBLISH for the reg event",
    purpose:
      "Handles a PUBLISH for the `reg` event package addressed to a registered identity. ims_registrar_scscf updates the registration state and notifies the reg-event subscribers.",
    steps:
      "1. `t_newtran()`; failure: stateless 500.\n" +
      "2. `can_publish_reg(\"location\")` decides whether the sender may publish for this identity. No: 403 \"Forbidden to PUBLISH\".\n" +
      "3. `publish_reg(\"location\")`, its result read from `$rc`: **1** success (the module answers); **-1** or anything else gives 500 \"Server Error publishing subscription\".",
    ims: "reg event package: RFC 3680; its use in IMS: TS 24.229 §5.4.2.",
    related: ["", "SUBSCRIBE"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "SUBSCRIBE",
    title: "SUBSCRIBE to the reg event",
    purpose:
      "Handles a subscription to the registration state of an identity (usually the UE right after it registers). The module stores the subscription, answers 200 OK and sends a NOTIFY with the full reginfo document; later registration changes (expiry, network-initiated de-registration) are notified to it.",
    steps:
      "1. `t_newtran()`; failure: stateless 500.\n" +
      "2. Initial SUBSCRIBE (no To tag): an identity with no record here gets `assign_server_unreg(\"SUBSCRIBE_UNREG_SAR_REPLY\", …)` first. `can_subscribe_to_reg()` refuses a subscriber that may not watch this identity with 403 \"Forbidden to SUBSCRIBE\".\n" +
      "3. Refresh (To tag present): no checks.\n" +
      "4. Initial SUBSCRIBE with no Record-Route: the 200 OK gets `Record-Route: <URI;lr>` (`append_to_reply()`), the fallback for Ubuntu's stock module (below).\n" +
      "5. `subscribe_to_reg(\"location\")`, its result read from `$rc`: **1** success; **-1** gives 500 \"Server Error saving subscription\"; **-2** means the 200 OK went out but the NOTIFY failed (logged only).\n\n" +
      "The 200 OK's Contact: Ubuntu's ims_registrar_scscf puts the subscribed IMPU there, so the subscriber's in-dialog SUBSCRIBEs (refresh, un-SUBSCRIBE) went to the home domain, the I-CSCF, which relayed them to itself once the IMPU was de-registered (483 after 70 hops). " +
      "EasyIMS builds the module with patch 0010, which puts this S-CSCF's own URI (`scscf_name`) there, the address its NOTIFYs already came from; refreshes then come straight back here. " +
      "The appended Record-Route only helps a subscriber with no proxy in between (the P-CSCF's own subscription) on the stock module: a UAS-appended entry goes after a proxy's, the wrong place for a UE's dialog. " +
      "The S-CSCF never adds itself to the SUBSCRIBE's own Record-Route: the module stores the request's route set for its NOTIFYs and would send them to itself.",
    ims: "TS 24.229 §5.4.2.1 (subscription to the reg event at the S-CSCF); RFC 3680.",
    related: ["", "SUBSCRIBE_UNREG_SAR_REPLY", "PUBLISH"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "SUBSCRIBE_UNREG_SAR_REPLY",
    title: "SAA for a reg-event SUBSCRIBE to an unregistered identity",
    purpose:
      "Resumed when the HSS answers the unregistered-user SAR sent from `route[SUBSCRIBE]`. On success the subscription is processed as in `route[SUBSCRIBE]`; on any failure the subscriber gets 403 \"Forbidden to SUBSCRIBE\".",
    steps:
      "1. `$avp(s:saa_return_code)` **1**: `can_subscribe_to_reg()` then `subscribe_to_reg()` with the same result handling as `route[SUBSCRIBE]` (403 if not allowed, 500 on -1).\n" +
      "2. **-1**, **-2** or anything else: 403 \"Forbidden to SUBSCRIBE\".\n" +
      "3. Ends with `exit`.",
    related: ["SUBSCRIBE"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "XMLRPC",
    title: "XML-RPC over HTTP (not used)",
    purpose:
      "Upstream block that answers XML-RPC management requests with `dispatch_rpc()`, optionally limited to whitelisted addresses, else 403.\n\n" +
      "Compiled only with `WITH_XMLRPC`, which EasyIMS does not define, and nothing calls it. EasyIMS talks to Kamailio over the `ctl`/`jsonrpcs` RPC socket.",
    related: ["xhttp:request"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "REGISTER",
    title: "REGISTER: IMS-AKA authentication and registration (MAR/SAR)",
    purpose:
      "Authenticates a REGISTER with IMS-AKA and, once the UE has answered the challenge, registers it with the HSS and in usrloc. Every branch ends with `exit`; the replies (401, 200 OK) are sent by the modules after their Diameter answers arrive.",
    steps:
      "1. `$avp(alg) = REG_AUTH_DEFAULT_ALG`, the site's authentication algorithm (HSS-Selected or AKAv1-MD5). A REGISTER naming any algorithm other than AKAv1-MD5 in its Authorization header (`$aa`) gets 403 \"Authentication scheme not supported\". EasyIMS change: a REGISTER with no algorithm used to be challenged with MD5, which made pyHSS hand out the subscriber's K, and the setting had no effect.\n" +
      "2. `ims_www_authenticate(\"$td\")` checks the response against the stored vector:\n" +
      "   - **-2** (wrong RES): 403 \"Authentication Failed\".\n" +
      "   - **-3** (user unknown): 400 \"Bad Request\".\n" +
      "   - **-9** (the UE sent AUTS, its sequence number is out of sync): `ims_www_resync_auth(\"REG_RESYNC_REPLY\", …)` sends a MAR with the resync data.\n" +
      "   - anything else (no credentials yet, stale nonce): `ims_www_challenge(\"REG_MAR_REPLY\", \"$td\", \"$avp(alg)\")` sends a MAR to fetch an authentication vector (scheme `Unknown` for HSS-Selected, so the HSS picks); the 401 follows in `REG_MAR_REPLY` with the scheme the HSS answered.\n" +
      "3. Authenticated, first registration (`impu_registered()` false): `save(\"PRE_REG_SAR_REPLY\", \"location\")` sends a SAR (REGISTRATION) and downloads the service profile. EasyIMS change: a de-registration (`route(DEREGISTRATION)`: expires 0) for an identity with no registration here gets **481** \"Call/Transaction Does Not Exist\" (TS 24.229 §5.4.1.4.1 step 1) and an INFO log line. That is a phone de-registering after the network already ended its registration (De-register in the GUI, an RTR) or after an S-CSCF restart; `save()` had nothing to de-register and the phone got \"500 Server error on UAR select next S-CSCF\" from the I-CSCF.\n" +
      "4. Authenticated re-registration or de-registration: `isc_match_filter_reg(\"1\", …)` sends third-party REGISTERs to ASs whose iFCs match a re-registration, then `save(\"REG_SAR_REPLY\", \"location\")`.",
    ims:
      "IMS-AKA per TS 33.203 §6.1; S-CSCF registration procedures TS 24.229 §5.4.1.2; Cx MAR/SAR per TS 29.228 §6.3 and §6.1.2.",
    related: ["REG_MAR_REPLY", "REG_RESYNC_REPLY", "PRE_REG_SAR_REPLY", "REG_SAR_REPLY", "DEREGISTRATION"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "DEREGISTRATION",
    title: "Is this REGISTER a de-registration? (EasyIMS)",
    purpose:
      "Returns 1 (true) when the REGISTER asks to remove its binding, the way `ims_registrar_scscf`'s `save()` decides it, and -1 otherwise. `route(REGISTER)` uses it to answer a de-registration for an identity that has no registration here with 481 instead of a failing `save()`.",
    steps:
      "1. No `Contact` header: -1 (a query, not a de-registration).\n" +
      "2. `Contact: *` (`$hdr(Contact)` is only `*`): 1 when the `Expires` header is 0 (`$(hdr(Expires){s.int})`), else -1.\n" +
      "3. The first contact (`$ct`) has an `expires` header parameter after its `>`: 1 when it is 0, else -1. The parameter wins over the `Expires` header (RFC 3261 §10.2.1.1).\n" +
      "4. Otherwise the `Expires` header decides: 1 when it is present and 0.\n" +
      "Phones de-register one contact at a time, so only the first `Contact` header is read.",
    ims: "TS 24.229 §5.4.1.4.1 (user-initiated de-registration at the S-CSCF; 481 when no binding exists); RFC 3261 §10.2.2.",
    related: ["REGISTER"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "REG_MAR_REPLY",
    title: "MAA received: the 401 challenge",
    purpose:
      "Resumed when pyHSS answers the Multimedia-Auth-Request. On success ims_auth has already sent the 401 Unauthorized with `WWW-Authenticate` (nonce = RAND‖AUTN, algorithm AKAv1-MD5, and the IK/CK that the P-CSCF strips and uses for IPsec).",
    steps:
      "1. `$avp(s:maa_return_code)` **1**: the 401 is out; logged only.\n" +
      "2. **-1**: the module sent an error reply (for example 403 for an unknown user).\n" +
      "3. **-2**: 500 \"MAR failed\". Anything else: 500 \"Unknown response code from MAR\".\n" +
      "4. Ends with `exit`.",
    ims: "TS 29.228 §6.3 (Multimedia-Auth-Request); TS 33.203 §6.1.",
    related: ["REGISTER", "REG_RESYNC_REPLY"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "PRE_REG_SAR_REPLY",
    title: "SAA for an initial registration",
    purpose:
      "Resumed when the HSS answers the SAR sent by `save()` for a first registration. On success ims_registrar_scscf has stored the contact, Path and service profile and sent 200 OK (with Service-Route `sip:orig@scscf…` and P-Associated-URI).",
    steps:
      "1. `$avp(s:saa_return_code)` **1**: `isc_match_filter_reg(\"0\", \"location\")` sends a third-party REGISTER to every AS whose iFC matches an initial registration (for example the TAS), then `exit`.\n" +
      "2. **-1 / -2**: the module has already sent the error reply; logged only.",
    ims: "Third-party registration: TS 24.229 §5.4.1.7. SAR type REGISTRATION: TS 29.228 §6.1.2.",
    related: ["REGISTER", "REG_SAR_REPLY"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "REG_SAR_REPLY",
    title: "SAA for a re-registration or de-registration",
    purpose:
      "Resumed when the HSS answers the SAR that `save()` sent for a REGISTER from an already registered UE (re-registration, or de-registration with Expires 0). The module has already sent the 200 OK or the error reply; the script only logs `$avp(s:saa_return_code)` and exits. Third-party REGISTERs for this case were sent before `save()` in `route[REGISTER]`.",
    related: ["REGISTER", "PRE_REG_SAR_REPLY"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "REG_RESYNC_REPLY",
    title: "Resync done: challenge again",
    purpose:
      "Resumed after the MAR that carried the UE's resynchronisation data (RAND and AUTS). The HSS has corrected the sequence number, and `ims_www_challenge(\"REG_MAR_REPLY\", \"$td\", \"$avp(alg)\")` sends a fresh 401 challenge with a new vector.",
    ims: "AKA re-synchronisation: TS 33.102 §6.3.5; TS 29.228 §6.3.",
    related: ["REGISTER", "REG_MAR_REPLY"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "apply_privacy",
    title: "Withhold the identity when Privacy: id is requested",
    purpose:
      "Removes `P-Asserted-Identity` when the message carries a `Privacy` header with the `id` priv-value. Called on requests towards the callee (`FINAL_TERM`, `term_subsequent`) and on replies towards the caller (`orig_reply`, `orig_subsequent_reply`, `pstn_reply`), so it implements both OIR (caller hidden) and TIR (answering party hidden).\n\n" +
      "EasyIMS change: `id` is matched as one priv-value among others (RFC 3323), so `Privacy: id;critical` also hides the identity; the old exact match let it through.",
    ims: "TS 24.229 §5.4.3.3 (S-CSCF removes P-Asserted-Identity towards the callee when privacy is requested); RFC 3323, RFC 3325.",
    related: ["FINAL_TERM", "term_subsequent", "orig_reply", "orig_subsequent_reply", "pstn_reply"],
  },
  {
    component: "scscf",
    kind: "onreply_route",
    name: "term_reply",
    title: "Replies to the terminating INVITE",
    purpose:
      "Armed in `FINAL_TERM` for an INVITE (under `WITH_CDR`). For a 2xx answer it saves the answering side's `P-Access-Network-Info` (`$avp(s:cdr_pani_b)`) and whether the answer accepts video (`cdr_video_a`), for acc's `db_extra` to write into the call's acc row. `orig_reply` and `pstn_reply` do the same, so the originating pass also has them (ADR-0036).",
    related: ["FINAL_TERM", "orig_reply", "pstn_reply"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "orig",
    title: "Calls and requests from our subscriber (originating)",
    purpose:
      "Originating processing for an initial request from a registered UE (via the P-CSCF) or returning from an AS on the originating side: dialog tracking, Record-Route, originating iFCs, the caller's asserted identity, optional online charging, then `route(FINAL_ORIG)`.",
    steps:
      "1. `set_dlg_profile(\"orig\")` marks the dialog as originating.\n" +
      "2. INVITE/SUBSCRIBE/REFER: `record_route()` with user `mo` (`$avp(RR_CUSTOM_USER_AVP)`), so later in-dialog requests are recognised as originating (`sip:mo@…`).\n" +
      "3. `t_newtran()`.\n" +
      "4. `isc_match_filter(\"orig\", \"location\")`: if an originating iFC matches, the module forwards the request to that AS (with a Route back to the S-CSCF carrying the ISC mark), `isc_orig_failure` is armed and the block exits. The request returns from the AS later and is evaluated against the next iFC.\n" +
      "5. Not from an AS: a `P-Asserted-Identity` is added from From only if none is present. EasyIMS change: the P-CSCF's asserted identity (checked against the registration) is kept; replacing it with From let a phone choose its caller ID.\n" +
      "6. `route(FINAL_ORIG)`. Online charging (`WITH_RO`) happens later, in `route[PSTN_handling]`, once the originating services are done and after the emergency check.",
    ims: "TS 24.229 §5.4.3.2 (originating requests at the S-CSCF); iFC evaluation per TS 29.228 Annex B / TS 23.218.",
    related: ["FINAL_ORIG", "isc_orig_failure", ""],
  },
  {
    component: "scscf",
    kind: "route",
    name: "FINAL_ORIG",
    title: "Originating exit: BGCF decisions, then the I-CSCF",
    purpose:
      "Last originating step for a request that has passed all originating ASs. For INVITE it runs the BGCF logic; everything that is not handled there is sent to the I-CSCF, which finds the callee's S-CSCF with an LIR.",
    steps:
      "1. INVITE: `route(PSTN_handling)`. Emergency calls are refused and short codes go to the PSTN gateway there (both end the script); with online charging the CCR-Initial is sent there (the script stops and `route[RO_ORIG_REPLY]` comes back here with the answer); otherwise it may set `$avp(eims_onnet)`.\n" +
      "2. `t_on_reply(\"orig_reply\")`. With `RINGBACK_NETWORK` an INVITE is marked `$avp(s:eims_rb)` here, after the PSTN handling: only a call that goes to a subscriber of ours may be given the network's ringback.\n" +
      "3. `$avp(eims_onnet) == 1` (callee not registered on this S-CSCF): `t_on_failure(\"ONNET_failure\")`, so a 604 \"HSS User Unknown\" from the I-CSCF can become a PSTN call.\n" +
      "4. `$du = ICSCF_URI` and `t_relay()`. The R-URI is unchanged (the callee), only the next hop is the I-CSCF.",
    ims: "S-CSCF forwarding towards the terminating network via the I-CSCF (TS 24.229 §5.4.3.2); BGCF role per TS 24.229 §5.6.",
    related: ["orig", "PSTN_handling", "orig_reply", "ONNET_failure", "RO_ORIG_REPLY"],
  },
  {
    component: "scscf",
    kind: "onreply_route",
    name: "orig_reply",
    title: "Replies to the caller's initial request",
    purpose:
      "Runs for each reply to an originating initial request (from the I-CSCF side). For an answer it saves the called side's access and video answer for the call record, with `RINGBACK_NETWORK` it runs `route(RINGBACK_REPLY)` (the ringback played by the network), and it calls `route(apply_privacy)`, which removes the answering party's `P-Asserted-Identity` when the reply asks for privacy.",
    related: ["FINAL_ORIG", "isc_orig_failure", "apply_privacy", "RINGBACK_REPLY"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "RINGBACK_REPLY",
    title: "Ringback between our phones, played by the network",
    purpose:
      "With `RINGBACK_NETWORK` (PSTN > Gateway > Ringback): on a call between two of our phones the called phone's `180 Ringing` makes rtpengine play the tone set of the tone zone to the caller, and the caller's phone is told to play it with `P-Early-Media: sendonly`. A phone makes its own ringing tone from the country of its network, and the test network code 001/01 belongs to none, so it would use the European tone.",
    steps:
      "1. Only an INVITE marked `$avp(s:eims_rb)` in `route[FINAL_ORIG]` (it goes to a subscriber of ours, not the PSTN gateway) is handled.\n" +
      "2. A final reply (answer, refusal, a cancelled call's 487, a timeout): if the ringback plays (`$avp(s:eims_rb_on)`), `route(RINGBACK_STOP)`.\n" +
      "3. A reply with SDP is the early media session (the called phone's 183): remembered in `$avp(s:eims_rb_early)`; if the ringback plays, a service's or the voicemail's own early media replaces it, `route(RINGBACK_STOP)`.\n" +
      "4. A `180` without SDP, after such a session, once, and not from the voicemail: `play_media(\"call-id=… from-tag=… file=RINGBACK_FILE\")` toward the caller (the reply's From tag). A refusal by rtpengine is logged and not tried again: the caller's phone keeps its own tone.\n" +
      "5. Only when rtpengine accepted the file: `P-Early-Media: sendonly` is put on the 180. A phone told to expect network audio that never comes would ring silently.\n" +
      "A `180` with no early session before it (the called phone did not send a 183 with SDP) gets nothing: there is no media session to send the tone into without answering the caller's SDP in the network's name.",
    ims: "Network-provided early media: P-Early-Media (RFC 5009) as TS 24.229 §5.4.5 and §7.2A.19 use it; the tone is the network's ringback tone (TS 22.173, 24.628).",
    related: ["orig_reply", "RINGBACK_STOP", "FINAL_ORIG"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "RINGBACK_STOP",
    title: "Stop the network's ringback",
    purpose:
      "Asks rtpengine to stop the file it plays to the caller (`stop_media()`), when the call is answered or ends, or when the called side's own early media takes over. A call rtpengine no longer holds is only logged at debug level.",
    related: ["RINGBACK_REPLY"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "orig_subsequent",
    title: "In-dialog requests from the caller's side",
    purpose:
      "Relays an in-dialog request whose Route carried the S-CSCF's `mo` Record-Route entry (the dialog was created as originating). `loose_route()` in the main route has already set the next hop. Except for ACK, `orig_subsequent_reply` is armed, then `t_relay()`.",
    ims: "TS 24.229 §5.4.3.2 (subsequent requests).",
    related: ["", "orig_subsequent_reply"],
  },
  {
    component: "scscf",
    kind: "onreply_route",
    name: "orig_subsequent_reply",
    title: "Replies to in-dialog requests from the caller's side",
    purpose: "Runs `route(apply_privacy)` on each reply, as `orig_reply` does for initial requests.",
    related: ["orig_subsequent", "apply_privacy"],
  },
  {
    component: "scscf",
    kind: "failure_route",
    name: "isc_orig_failure",
    title: "Originating AS did not answer",
    purpose:
      "Runs when a request forwarded to an originating AS ends with 408 or a 5xx. Other failures (an AS rejecting the call on purpose) go back to the caller unchanged.",
    steps:
      "1. 408 or 5xx only; the handler re-arms itself.\n" +
      "2. `isc_match_filter(\"orig\", \"location\")`: another matching iFC forwards the request to the next AS; exit.\n" +
      "3. No more ASs: `isc_from_as(\"origfail\")` checks the ISC mark; a missing `P-Asserted-Identity` is added from From.\n" +
      "4. `orig_reply` is armed and the request is relayed by its R-URI. This path skips `route[FINAL_ORIG]`, so no PSTN handling and no explicit I-CSCF next hop.",
    ims: "Default handling of an unreachable AS (SESSION_CONTINUED): TS 24.229 §5.4.3.2, TS 29.228 Annex B.",
    related: ["orig", "orig_reply"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "term",
    title: "Calls and requests to our subscriber (terminating)",
    purpose:
      "Terminating processing for an initial request to an identity this S-CSCF serves (it arrives from the I-CSCF after the LIR, or after `UNREG_SAR_REPLY`): domain normalisation, dialog tracking, Record-Route, terminating iFCs, then `route(FINAL_TERM)`.",
    steps:
      "1. The R-URI domain is set to the IMS domain when it differs. The PSTN gateway dials into the core with an R-URI host such as the I-CSCF's address, and the iFC lookup needs the exact registered IMPU. With additional home domains a domain matched by HOME_DOMAINS_RE is kept too, and `route(HOME_DOMAIN)` then moves the R-URI to the home domain the callee is registered in.\n" +
      "2. `set_dlg_profile(\"term\")`.\n" +
      "3. INVITE/SUBSCRIBE/REFER: `record_route()` with user `mt`, so later in-dialog requests are recognised as terminating.\n" +
      "4. `isc_match_filter(\"term\", \"location\")`: a matching terminating iFC sends the request to that AS (for example the TAS for call forwarding), `isc_term_failure` is armed; exit.\n" +
      "5. `WITH_RO_TERM` (terminating charging, off by default): an INVITE goes through `route(RO_TERM)`; when the CCR goes out the script stops and `route[RO_TERM_REPLY]` continues with `route(FINAL_TERM)`.\n" +
      "6. `route(FINAL_TERM)`.",
    ims: "TS 24.229 §5.4.3.3 (terminating requests at the S-CSCF).",
    related: ["", "UNREG_SAR_REPLY", "FINAL_TERM", "isc_term_failure", "RO_TERM", "HOME_DOMAIN"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "FINAL_TERM",
    title: "Terminating exit: deliver to the phone, or 480/404",
    purpose:
      "Looks up the callee's registered contacts and relays the request to them through the P-CSCF (the Path stored at registration). Ends the call with a clear reply when there is nothing to deliver to.",
    steps:
      "1. `lookup(\"location\")` found contacts: the R-URI becomes the contact and the destination the P-CSCF from Path; with `append_branches` every contact gets a branch. If the R-URI is still this S-CSCF after the lookup: 404 \"Not Found - destination user not found on this S-CSCF\".\n" +
      "2. No contact: **480 \"Temporarily Unavailable\"**. EasyIMS change: the HSS assigned this S-CSCF, so the subscriber exists but is offline; 480, not 404.\n" +
      "3. `route(apply_privacy)` (hide the caller if `Privacy: id`), then `t_relay()`.\n\n" +
      "EasyIMS uses `send_reply()` here: the request already has a transaction, and the old `t_newtran()` + `t_reply()` turned these answers into 500.",
    ims: "TS 24.229 §5.4.3.3; 480 for a known but unregistered user.",
    related: ["term", "RO_TERM_REPLY", "apply_privacy"],
  },
  {
    component: "scscf",
    kind: "failure_route",
    name: "isc_term_failure",
    title: "Terminating AS did not answer",
    purpose:
      "Runs when a request forwarded to a terminating AS ends with 408 or a 5xx. The next matching iFC is tried; with none left the request is delivered to the callee directly.",
    steps:
      "1. 408 or 5xx only; the handler re-arms itself.\n" +
      "2. `isc_match_filter(\"term\", \"location\")`: next AS; exit.\n" +
      "3. `lookup(\"location\")`: no contact, or the R-URI still points at this S-CSCF, gives 404 \"Not Found - destination user not found on this S-CSCF\" (`t_reply`; unlike `FINAL_TERM` this path still answers 404, not 480).\n" +
      "4. Otherwise `t_relay()` to the contact.",
    related: ["term", "FINAL_TERM"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "term_subsequent",
    title: "In-dialog requests towards our subscriber",
    purpose:
      "Relays an in-dialog request whose Route carried the S-CSCF's `mt` Record-Route entry: `route(apply_privacy)`, then `t_relay()` to the next hop that `loose_route()` set.",
    related: ["", "apply_privacy"],
  },
  /* ---------------------------------------------------------------- */
  /* Online charging (ADR-0031): Diameter Ro, only with WITH_RO        */
  /* ---------------------------------------------------------------- */
  {
    component: "scscf",
    kind: "route",
    name: "RO_ORIG",
    title: "Online charging: the CCR-Initial for an outgoing call",
    purpose:
      "Starts online charging for an initial INVITE (ADR-0031). Called from `route[PSTN_handling]` after the emergency check and number normalisation, so emergency calls are never charged and the charging system sees the number in international form. It decides who pays (the caller; for a forwarded leg the subscriber who forwarded it; for a conference dial-out the conference's creator), sends the CCR-Initial with `Ro_CCR()` and stops the script while the charging system answers; the call resumes in `route[RO_ORIG_REPLY]`.\n\n" +
      "Compiled only with `WITH_RO` (Charging → Settings → Online charging on). CCRs go to `RO_DEST_REALM`: the operator's OCS, or EasyIMS's Ro→Nchf gateway easyims-chfgw in CHF mode.",
    steps:
      "1. `$avp(ro_done) == 1`: the second pass through `route[PSTN_handling]`, after the answer: return (charging is done). Otherwise set it.\n" +
      "2. Without `RO_CHARGE_ORIG` (originating calls not charged): return.\n" +
      "3. Never charged: a `urn:service:sos` Request-URI, and with `RO_EXEMPT` a number in the exempt list (matched on `$avp(ro_dialled)`, the number as dialled, and on `$rU`, the normalised one): counted in `charging_exempt`, logged, return.\n" +
      "4. `$avp(ro_dir) = \"orig\"`. A forwarded leg (`$avp(ro_retarget)` set by the main route, or `$avp(ro_role)` `fwd` from the TAS): without `RO_CHARGE_FORWARDED` it is logged and not charged; otherwise `$avp(ro_dir) = \"fwd\"` and the subscriber in X-EasyIMS-Charge-To pays. A forwarded leg without that subscriber is counted in `charging_unattributed` and goes to `route[RO_FAILED]`.\n" +
      "5. With `RO_CONF_DOMAIN`: an INVITE asserting a conference URI (`$ai` at `conf.<domain>`) without a creator from the TAS is marked a conference dial-out with nobody to pay.\n" +
      "6. A conference dial-out (`$avp(ro_role)` `conf`): without `RO_CHARGE_CONFERENCE` logged and not charged; with it the creator pays, and a dial-out without a creator is counted in `charging_unattributed` and goes to `route[RO_FAILED]`.\n" +
      "7. Otherwise the caller pays: the identity the P-CSCF asserted (`$ai`), or From when there is none.\n" +
      "8. No SDP offer (no body, or a Content-Type that is neither `application/sdp` nor multipart): ims_charging needs the offer to tell voice from video, so it is counted in `charging_late_offer` and goes to `route[RO_FAILED]`.\n" +
      "9. `route(RO_IDENTITY)` turns the payer into `$avp(ro_charged)`.\n" +
      "10. The called party, `$avp(ro_called)`: `tel:+<digits>` for a number, else the Request-URI. The Request-URI is set to it while the CCR is built (ims_charging reads the called party from it) and put back afterwards.\n" +
      "11. Logs `Charging: CCR-Initial (<dir>) for <Call-ID>: <payer> calls <called>` and calls `Ro_CCR(\"RO_ORIG_REPLY\", \"$avp(ro_dir)\", RO_RESERVE, \"0\", \"0\")`. When the CCR goes out the script stops here.\n" +
      "12. Reached only when no CCR is on its way: `$rc` below 0 (no charging peer connected, no dialog) is counted in `charging_unreachable` and goes to `route[RO_FAILED]`; 1 (the dialog already has an Ro session) lets the call go on.",
    ims: "Online charging of an IMS session at the S-CSCF over Ro (TS 32.260 §5.2, TS 32.299 §6.3; credit control per RFC 4006). Role-Of-Node: 0 originating, 2 forwarding.",
    related: ["PSTN_handling", "RO_ORIG_REPLY", "RO_IDENTITY", "RO_FAILED", ""],
  },
  {
    component: "scscf",
    kind: "route",
    name: "RO_ORIG_REPLY",
    title: "Online charging: the answer for an outgoing call",
    purpose:
      "ims_charging resumes the suspended INVITE here when the charging system answers the originating CCR-Initial, or when it doesn't answer in time. `route(RO_ANSWER)` reads the answer; when the call may go on (`$var(ro_ok)` 1, charged or under the failure policy) it continues with `route(FINAL_ORIG)`, which runs `route[PSTN_handling]` again (the second pass skips charging) and sends the call on. Otherwise a reply has already gone out. Always ends with `exit`.",
    related: ["RO_ORIG", "RO_ANSWER", "FINAL_ORIG"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "RO_TERM",
    title: "Online charging: the CCR-Initial for an incoming call",
    purpose:
      "Terminating charging (`WITH_RO_TERM`, Charging → What is charged → Calls subscribers receive; off by default): the called subscriber pays for receiving the call. Called from `route[term]` for an INVITE once the terminating iFCs are done.",
    steps:
      "1. `$avp(ro_done) == 1`: return (already charged on this pass). Otherwise set it, and `$avp(ro_dir) = \"term\"`.\n" +
      "2. No SDP offer: counted in `charging_late_offer`, `route[RO_FAILED]`.\n" +
      "3. The payer is the Request-URI (the called subscriber); `route(RO_IDENTITY)`.\n" +
      "4. `t_newtran()` when there is no transaction yet: ims_charging suspends the transaction while it waits for the answer.\n" +
      "5. Logs `Charging: CCR-Initial (term) for <Call-ID>: <payer> is called` and calls `Ro_CCR(\"RO_TERM_REPLY\", \"term\", RO_RESERVE, \"0\", \"0\")`; the script stops when the CCR goes out.\n" +
      "6. `$rc` below 0: counted in `charging_unreachable`, `route[RO_FAILED]`.",
    ims: "Terminating IMS charging (TS 32.260; Role-Of-Node 1, TERMINATING_ROLE, TS 32.299).",
    related: ["term", "RO_TERM_REPLY", "RO_IDENTITY", "RO_FAILED"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "RO_TERM_REPLY",
    title: "Online charging: the answer for an incoming call",
    purpose:
      "Where ims_charging resumes an incoming call's INVITE with the answer to its CCR-Initial. `route(RO_ANSWER)`; when the call may go on, the Request-URI's domain is set back to the IMS domain (a change made before the wait isn't kept in the suspended transaction; with additional home domains, one of those is kept and `route(HOME_DOMAIN)` picks the callee's again) and `route(FINAL_TERM)` delivers the call. Always ends with `exit`.",
    related: ["RO_TERM", "RO_ANSWER", "FINAL_TERM"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "RO_IDENTITY",
    title: "Online charging: the identity charged",
    purpose:
      "Turns the payer's URI (`$var(ro_uri)`) into the Subscription-Id the charging system sees, `$avp(ro_charged)` (ims_charging's `custom_user_avp`, used for originating, forwarding and terminating CCRs in EasyIMS's build).",
    steps:
      "With `RO_IDENTITY_SIP` (Charging → Identity and service identifiers → Subscriber identity: SIP URI) the URI is sent as it is (END_USER_SIP_URI). Otherwise (msisdn, the default):\n\n" +
      "1. The URI's user part, unescaped, without the separators `-`, `.`, `(`, `)` and spaces, and without a leading `+`.\n" +
      "2. It matches `RO_IMSI_RE` (an IMSI of this network, or of an additional home domain's PLMN): `imsi:<digits>`, sent as END_USER_IMSI.\n" +
      "3. 3 to 20 digits (an MSISDN): `tel:+<digits>`, sent as END_USER_E164 digits with the `+` stripped (`strip_plus_from_e164`), the form the packet core's Gy uses, so one account serves data, voice and SMS.\n" +
      "4. Anything else: the URI as it is (END_USER_SIP_URI).",
    ims: "Subscription-Id (RFC 4006 §8.46) with Subscription-Id-Type 0 END_USER_E164, 1 END_USER_IMSI, 2 END_USER_SIP_URI.",
    related: ["RO_ORIG", "RO_TERM"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "RO_ANSWER",
    title: "Online charging: what the answer means",
    purpose:
      "Reads ims_charging's result of the CCR-Initial and sets `$var(ro_ok)`: 1 when the call goes on (charged, or under the failure policy), 0 when a reply has gone out.",
    steps:
      "1. `$var(ro_ret)` from `$avp(s:cca_return_code)`, `$var(ro_rc)` from `$avp(s:cca_result_code)` (the Diameter Result-Code).\n" +
      "2. `ro_ret` 1: credit granted, the call goes on charged.\n" +
      "3. No answer in time (`ro_ret` not -1), or a protocol error (Result-Code 3000–3999, such as 3002 from EasyIMS's CHF gateway when no CHF answers): the charging system can't be reached. Counted in `charging_unreachable`, `$avp(ro_why)` says why, `route[RO_FAILED]` applies the failure policy; with policy continue the call goes on.\n" +
      "4. 4011 CREDIT_CONTROL_NOT_APPLICABLE: the charging system doesn't credit-control this call. It goes on uncharged, without the cap; counted in `charging_not_applicable` and logged `Charging: call <Call-ID> is not credit-controlled (4011): it goes on uncharged`.\n" +
      "5. Anything else is a refusal: `route[RO_REFUSED]`.",
    ims: "Result-Code classes of RFC 6733 §7.1 (3xxx protocol errors, 4xxx transient failures, 5xxx permanent failures) and the credit-control codes of RFC 4006 §9.1.",
    related: ["RO_ORIG_REPLY", "RO_TERM_REPLY", "RO_FAILED", "RO_REFUSED"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "RO_FAILED",
    title: "Online charging: the failure policy at setup",
    purpose:
      "The charging system can't be reached (no charging peer connected, no answer, a 3xxx error), or the call can't be charged (no SDP offer, nobody to charge a forwarded or conference leg to). The failure policy at setup decides (Charging → Failure policy).",
    steps:
      "- **continue** (`RO_SETUP_CONTINUE`, the default): counted in `charging_uncharged`, logged as a warning with `$avp(ro_why)`, and the dialog's lifetime is capped at `RO_CAP_SECS` with `dlg_set_timeout()` (EasyIMS's ims_dialog), so the uncharged call is ended by a BYE both ways when the cap is reached. Returns: the call goes on.\n" +
      "- **reject**: counted in `charging_rejected`, logged, answered `RO_REJECT_CODE` `RO_REJECT_REASON` (default 503 \"Service Unavailable - Charging system unreachable\"), `exit`.",
    ims: "The operator's choice for Credit-Control-Failure-Handling at setup (RFC 4006 §5.7: CONTINUE or TERMINATE).",
    related: ["RO_ORIG", "RO_TERM", "RO_ANSWER"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "RO_REFUSED",
    title: "Online charging: the charging system said no",
    purpose:
      "Turns a refusal into a SIP reply and counts it. A terminating refusal always answers the caller 480 Temporarily Unavailable, so the caller learns nothing about the called subscriber's account. Always ends with `exit`.",
    steps:
      "1. **4012** CREDIT_LIMIT_REACHED, or **2001** whose Multiple-Services-Credit-Control refused or granted no time: out of credit. Counted in `charging_refused_4012` and logged. Originating: with `RO_ANNOUNCE` `route(RO_ANNOUNCEMENT)` first (the caller hears why), then `RO_NOCREDIT_CODE` `RO_NOCREDIT_REASON` (default 402 \"Payment Required - Credit limit reached\").\n" +
      "2. **4010** END_USER_SERVICE_DENIED (`charging_refused_4010`), **5030** USER_UNKNOWN, the charging system doesn't know the subscriber (`charging_refused_5030`), **5031** RATING_FAILED, it can't rate the call (`charging_refused_5031`), anything else (`charging_refused_other`): 403 with a reason phrase saying which (`$var(reason)`), after a log line with the Result-Code.",
    ims: "Result-Codes of RFC 4006 §9.1 (4010, 4012, 5030, 5031).",
    related: ["RO_ANSWER", "RO_ANNOUNCEMENT"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "RO_ANNOUNCEMENT",
    title: "Online charging: the out-of-credit announcement",
    purpose:
      "Out of credit at setup (`RO_ANNOUNCE`, only with the PSTN gateway on): the call is sent to the PSTN gateway's `easyims-outofcredit` extension, which plays the prompt named in X-EasyIMS-Prompt as early media; when the gateway ends it, `failure_route[RO_NOCREDIT]` refuses the call.",
    steps:
      "1. Request-URI `sip:easyims-outofcredit@<IMS domain>`, no `$du`.\n" +
      "2. `ds_select_domain(\"1\", \"4\")` picks the PSTN gateway (dispatcher set 1). None up: logged, return (the caller gets the refusal without the announcement).\n" +
      "3. Counted in `charging_announced`; any X-EasyIMS-Prompt the request carried is removed and `RO_PROMPT_HDR` added.\n" +
      "4. `t_on_reply(\"pstn_reply\")`, `t_on_failure(\"RO_NOCREDIT\")`, `t_relay()`, `exit`.",
    related: ["RO_REFUSED", "RO_NOCREDIT", "pstn_reply", "PSTN"],
  },
  {
    component: "scscf",
    kind: "failure_route",
    name: "RO_NOCREDIT",
    title: "Online charging: refuse after the announcement",
    purpose:
      "Runs when the PSTN gateway ends the out-of-credit announcement with a failure reply. A call the caller cancelled is left alone; otherwise the caller gets `RO_NOCREDIT_CODE` `RO_NOCREDIT_REASON` (default 402 \"Payment Required - Credit limit reached\") instead of the gateway's own reply.",
    related: ["RO_ANNOUNCEMENT"],
  },
  {
    component: "scscf",
    kind: "event_route",
    name: "charging:outofcredit",
    title: "Online charging: warning tone before the cut-off",
    purpose:
      "Run by EasyIMS's build of ims_charging `RO_WARNING_SECS` before it ends a call whose credit is final, one whose CCR-Update failed under the mid-call policy terminate, or one that went on uncharged after a failed CCR-Update and reaches the cap (`RO_WARNING_TONE`, Charging → Out of credit → Play a warning tone). rtpengine, the P-CSCF's media relay, plays the tone into the call for the subscriber who pays.",
    steps:
      "1. Counted in `charging_warned`.\n" +
      "2. The module sets `$avp(s:ro_callid)`, `$avp(s:ro_from_tag)`, `$avp(s:ro_to_tag)`, `$avp(s:ro_remaining)` and `$avp(s:ro_direction)`. The tone goes to the caller's side (From tag), or to the called subscriber's side (To tag) when they pay (terminating charging).\n" +
      "3. Logs `Charging: call <Call-ID> ends in <n> s (its granted or uncharged time is up): warning tone`.\n" +
      "4. `play_media(\"call-id=… from-tag=… file=RO_TONE_FILE\")`; a failure is only logged (rtpengine answers `Unknown call-ID` once it has dropped a call that carried no media for its timeout). When the time is up the module ends the call with a BYE both ways (`Reason: outofcredit`).",
    ims: "The end of a call whose Final-Unit-Indication says TERMINATE (RFC 4006 §5.6.1); the warning is EasyIMS's.",
    related: ["RO_ORIG", "RO_TERM"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "HOME_DOMAIN",
    title: "The callee's home domain (additional home domains)",
    purpose:
      "Only on a site with additional home domains (IMS setup → Network identity). A subscriber registers under the home domain of its SIM's PLMN, but its number names it in every home domain: the HSS finds it by number whatever the domain, and a phone of one PLMN calls a phone of another as `sip:<number>@<its own home domain>`. This route moves the Request-URI to the home domain the callee is registered in, so that `term_impu_registered()`, `lookup()` and the terminating iFCs find the registration. Called by the main route's terminating check, route[term] and route[RO_TERM_REPLY]. The originating side needs no move: a callee who isn't registered under the dialled domain goes to the I-CSCF as usual, whose LIR finds it by number.",
    steps:
      "1. A Request-URI domain that is neither NETWORKNAME nor matched by HOME_DOMAINS_RE: left as it is (not a domain this S-CSCF serves); return.\n" +
      "2. `term_impu_registered(\"location\")` true: the callee is registered under the domain the request names; return.\n" +
      "3. Keep the domain in `$var(hd_rd)`; set `$rd` to NETWORKNAME, then to each `EXTRA_DOMAIN_<n>`, and return at the first where `term_impu_registered(\"location\")` is true (logged at INFO).\n" +
      "4. Registered nowhere: `$rd` goes back to `$var(hd_rd)`. The HSS answers for the callee whatever the domain (unregistered services, or 480).",
    ims: "TS 23.003 13.2 (home domain derived from the IMSI); TS 24.229 §5.4.3.3.",
    related: ["", "term", "RO_TERM_REPLY"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "PSTN_handling",
    title: "BGCF: emergency, number normalisation, short codes",
    purpose:
      "The S-CSCF acts as the BGCF (ADR-0025). For every initial INVITE from `route[FINAL_ORIG]` it refuses emergency calls, turns the dialled number into international digits, sends short codes to the PSTN gateway and marks callees that are not registered here so a later 604 can break out to the PSTN.",
    steps:
      "1. `route(EMERGENCY)`: `urn:service:sos` and the emergency numbers get the configured reply (default 380) and the script ends, before any charging.\n" +
      "1a. With `WITH_RO`: `$avp(ro_dialled)`, the number as dialled (unescaped, separators removed), for the charging exemptions.\n" +
      "2. `tel:` R-URI: `tel2sip2()` makes it `sip:<number>@<caller's domain>;user=phone` (visual separators removed). A failure is only logged.\n" +
      "3. `route(NORMALISE_RURI)`: numbers become international digits without `+` (the form MSISDNs are stored in) at the IMS domain.\n" +
      "3a. With `WITH_RO`: `route(RO_ORIG)`, the CCR-Initial for the caller, the forwarding subscriber or the conference's creator. When the CCR goes out the script stops here; `route[RO_ORIG_REPLY]` comes back through this route with the answer, and the second pass skips charging.\n" +
      "4. Short codes (user starting with `*`, `#` or `%23`): `route(PSTN)`; the gateway answers them (`*991`–`*999`). Exit.\n" +
      "5. `term_impu_registered(\"location\")` true (this S-CSCF has a record for the callee): return; the call goes to the I-CSCF as usual.\n" +
      "6. Otherwise save the R-URI in `$avp(eims_ruri)` and set `$avp(eims_onnet) = 1`. The I-CSCF then asks the HSS: a subscriber who is offline gets 480, a number the HSS does not know comes back as 604 and `failure_route[ONNET_failure]` sends it to the gateway. There is no ENUM query (no ENUM zone exists). With additional home domains, a callee registered in another home domain than the dialled one also goes this way; the terminating side moves the R-URI (route HOME_DOMAIN).",
    ims: "BGCF procedures (TS 24.229 §5.6) collapsed into the S-CSCF; number handling at the originating S-CSCF per TS 24.229 §5.4.3.2.",
    related: ["FINAL_ORIG", "EMERGENCY", "NORMALISE_RURI", "RO_ORIG", "PSTN", "ONNET_failure"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "PSTN",
    title: "PSTN breakout to the Asterisk gateway",
    purpose:
      "Sends the call to the PSTN gateway (Asterisk, `ibcf.<domain>`, S-CSCF dispatcher set 1) and arms its reply and failover handlers. Reached from `route[PSTN_handling]` (short codes) and `failure_route[ONNET_failure]` (numbers the HSS does not know). Always ends with `exit`.\n\n" +
      "Compiled with the gateway when `WITH_PSTN_GW` is defined (PSTN gateway on, setting `pstn.enabled`). Without it the block answers 404 \"Not Found\": a number the HSS does not know does not exist here.",
    steps:
      "1. TRF branch: a `Feature-Caps` header with `+g.3gpp.trf` sends the call to that transit function (`t_relay_to(\"0x02\")`, `TRF_failure` armed). EasyIMS does not define `TRF_FUNCTION`, so the P-CSCF never adds it and this branch is dormant.\n" +
      "2. `ds_select_domain(\"1\", \"4\")`: round-robin over set 1; the R-URI host and port become the gateway's. No active gateway (dispatcher OPTIONS probing every 15 s marks it down): 503 \"Service Unavailable - PSTN gateway down\" with `Retry-After: 30`.\n" +
      "3. `$dlg_var(pstn_target) = $ru` for the main route's self-relay recovery of ACK/BYE.\n" +
      "4. `t_on_reply(\"pstn_reply\")`, `t_on_failure(\"PSTN_failure\")`, `t_relay()`.",
    ims: "Breakout from the BGCF to the MGCF/IBCF (here one Asterisk B2BUA): TS 24.229 §5.6.",
    related: ["PSTN_handling", "ONNET_failure", "pstn_reply", "PSTN_failure", "TRF_failure"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "GW_CONTACT",
    title: "Hide the gateway's loopback Contact from the phone",
    purpose:
      "Asterisk answers on a loopback address (`GW_IP`), and its 200 OK (or an in-dialog re-INVITE/UPDATE) carries `Contact: <sip:127.0.1.4:5060>`. A phone must not get that: some drop the call, and ICE or media can follow it. When the Contact host is `GW_IP`, the real Contact URI is saved in `$dlg_var(gw_contact)` and the header is replaced by `sip:gw@<SCSCF_CONTACT>` (this S-CSCF). It does nothing when there is no dialog to keep the original on, so the call stays as it was.\n\nThe S-CSCF record-routes, so the phone's ACK, BYE, re-INVITE and UPDATE (Route set: P-CSCF, S-CSCF) arrive here with `sip:gw@<S-CSCF>` as Request-URI; the main route restores `$dlg_var(gw_contact)` and relays to the gateway. Requests from Asterisk to the phone keep their own Route set and are untouched.",
    ims: "Remote target: RFC 3261 12.1.2; the proxy that record-routes stays in the path (TS 24.229 5.4.3).",
    related: ["pstn_reply", "request_route", "PSTN"],
  },
  {
    component: "scscf",
    kind: "onreply_route",
    name: "pstn_reply",
    title: "Replies from the PSTN gateway",
    purpose:
      "Runs for each reply from the gateway. A 18x with SDP and no `P-Early-Media` header gets `P-Early-Media: sendrecv`, which tells the phone to play the network's early media (ringback, carrier announcements) instead of its local ringback. A 101-299 reply first goes through `route(GW_CONTACT)`, which swaps a loopback gateway Contact for the S-CSCF. Then `route(apply_privacy)`.",
    ims: "P-Early-Media: RFC 5009; its use in IMS per TS 24.229.",
    related: ["PSTN", "PSTN_failure", "apply_privacy"],
  },
  {
    component: "scscf",
    kind: "failure_route",
    name: "ONNET_failure",
    title: "Not one of ours: 604 falls back to the PSTN gateway",
    purpose:
      "Armed by `route[FINAL_ORIG]` for an INVITE whose callee has no record on this S-CSCF. When the I-CSCF's LIR comes back with 604 \"Does not exist anywhere - HSS User Unknown\", the number is not an IMS subscriber, so the call breaks out to the PSTN.",
    steps:
      "1. Cancelled by the caller (`t_is_canceled()`): exit.\n" +
      "2. Final reply 604 whose reason (`$T_reply_reason`) contains \"HSS User Unknown\": restore the normalised R-URI from `$avp(eims_ruri)` and `route(PSTN)`.\n" +
      "3. Any other failure (480 for an offline subscriber, 486, 408 …) goes back to the caller unchanged.",
    ims: "The LIA's DIAMETER_ERROR_USER_UNKNOWN (5001) becomes 604 at the I-CSCF; the BGCF decision follows TS 24.229 §5.6.",
    related: ["FINAL_ORIG", "PSTN_handling", "PSTN"],
  },
  {
    component: "scscf",
    kind: "failure_route",
    name: "TRF_failure",
    title: "Transit function failed: use the PSTN gateway (dormant)",
    purpose:
      "Failover for the TRF branch of `route[PSTN]`: on a timeout or a 5xx/6xx the call goes to dispatcher set 1 instead (`ds_select_domain(\"1\", \"4\")`, URI parameters of the original R-URI kept, `PSTN_failure` armed); no gateway gives 503 \"Service not available\".\n\n" +
      "Dormant in EasyIMS: the TRF branch needs a `+g.3gpp.trf` Feature-Caps, which only a P-CSCF with `TRF_FUNCTION` adds.",
    ims: "Transit and Roaming Function: the `g.3gpp.trf` feature-capability indicator is defined in TS 24.229 §7.9A.3.",
    related: ["PSTN", "PSTN_failure"],
  },
  {
    component: "scscf",
    kind: "failure_route",
    name: "PSTN_failure",
    title: "PSTN gateway failed: next gateway or 503",
    purpose:
      "Runs when the call sent to the PSTN gateway fails. Only a gateway problem (no answer, or 503) triggers failover; any other final answer from the gateway (busy, unallocated number, declined) is the call's result and goes back to the caller.",
    steps:
      "1. Cancelled: exit.\n" +
      "2. Timeout or 503: `ds_next_domain()` takes the next gateway in set 1 and relays again with both handlers re-armed. EasyIMS has one gateway, so there is normally no next one.\n" +
      "3. No next gateway after a timeout: 503 \"Service Unavailable - PSTN gateway not answering\" with `Retry-After: 30`. After a 503 the gateway's own 503 goes back.",
    related: ["PSTN", "pstn_reply", "TRF_failure"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "PROMETHEUS",
    title: "Prometheus metrics scrape",
    purpose:
      "Answers an HTTP scrape of the Kamailio statistics with `prom_dispatch()` when it arrives on the loopback metrics listener (`$Ri` 127.0.0.1, `$Rp` = `PROM_PORT`) and `prom_check_uri()` accepts the path; anything else falls through to the 404 in `event_route[xhttp:request]`.\n\n" +
      "Compiled with `WITH_PROMETHEUS`, defined when Monitoring (`metrics.enabled`) is on (ADR-0019).",
    related: ["xhttp:request"],
  },
  {
    component: "scscf",
    kind: "event_route",
    name: "xhttp:request",
    title: "HTTP request received",
    purpose:
      "Runs for every HTTP request xhttp receives. It tries `route(PROMETHEUS)`; anything that was not a metrics scrape gets 404 \"Not Found\" and the connection is closed (`set_reply_close()`). Present only with `WITH_PROMETHEUS`.",
    related: ["PROMETHEUS"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "EMERGENCY",
    title: "Refuse emergency calls (no 911)",
    purpose:
      "Generated into pstn.cfg from PSTN → Numbers. EasyIMS does not support emergency calls (ADR-0020): `urn:service:sos` and the configured emergency numbers are answered here and never routed anywhere. Called first in `route[PSTN_handling]`, so it covers initial INVITEs.",
    steps:
      "1. The R-URI user is stripped of `-`, `.`, `(`, `)` and spaces.\n" +
      "2. It matches when the R-URI starts with `urn:service:sos`, or the number equals one of the emergency numbers (setting `pstn.emergency.numbers`, default 911 and 933), with or without `+`.\n" +
      "3. A warning is logged and the configured reply sent (`pstn.emergency.response_code` and `response_reason`). With the default **380 Alternative Service** the reply carries an `application/3gpp-ims+xml` body with `<alternative-service><type>emergency</type>`, which tells the phone to place the call another way (for example over the CS domain). Then `exit`.\n\n" +
      "`999` is not an emergency number here: it is the gateway's emergency-routing test number (ADR-0025).",
    ims: "TS 24.229 §5.4.3.2 and the 380 alternative-service body (`application/3gpp-ims+xml`, TS 24.229 §7.6); emergency architecture TS 23.167, not implemented.",
    related: ["PSTN_handling"],
  },
  {
    component: "scscf",
    kind: "route",
    name: "NORMALISE_RURI",
    title: "Dialled number to international digits",
    purpose:
      "Generated into pstn.cfg from the site numbering plan (PSTN → Numbers, `pstn.numbering.*`; USA by default). It rewrites the R-URI so every way of dialling a number reaches the same subscriber or PSTN route: `sip:<country code + national number>@<IMS domain>;user=phone`, the form MSISDNs are stored in. Short codes (`*`, `#`) and names are left alone.",
    steps:
      "1. Visual separators (`-`, `.`, `(`, `)`, spaces) are removed from the R-URI user.\n" +
      "2. `+<digits>`: the `+` is dropped.\n" +
      "3. International prefix (`intl_prefix`, 011 in the USA) followed by 7 or more digits: the prefix is dropped.\n" +
      "4. A national number of `national_length` digits: the country code is put in front.\n" +
      "5. Trunk prefix + national number: only generated when a trunk prefix is set and differs from the country code (in the USA both are 1, so `1` + 10 digits is already international form).\n" +
      "6. Any other all-digit string is taken as it is.\n" +
      "7. The R-URI is rewritten (and logged) only when the number changed or the URI is still `tel:`.",
    related: ["PSTN_handling"],
  },
];
