// Routing-flow explanations: the IMS module functions the EasyIMS CSCF
// scripts call (ims_icscf, ims_auth, ims_registrar_scscf, ims_isc,
// ims_charging, ims_registrar_pcscf, ims_ipsec_pcscf, ims_qos, ims_dialog),
// plus the N5 helpers (http_client, jansson) and the IMS charging vector
// (siputils).
//
// Sources: Kamailio 6.0.5 module docs and source (src/modules/<mod>/doc and
// *.c); for ims_registrar_pcscf, ims_ipsec_pcscf, ims_qos and
// ims_usrloc_pcscf the upstream-master copies EasyIMS builds
// (packaging/kamailio/upstream, ADR 0024); the call sites in
// internal/ims/templates/kamailio_{pcscf,icscf,scscf}/. 3GPP references
// only where the module implements a named procedure.
//
// Return codes: Kamailio stops the whole script when a function returns 0.
// The asynchronous IMS functions (UAR, LIR, MAR, SAR, AAR, CCR) return 0
// once the Diameter request is out, so the route that called them ends
// there and the named reply route runs later, when the answer arrives.
// Used inside an expression (`if`, `==`, an assignment), a result is turned
// into 1 (it was > 0) or 0 (it was <= 0): the core's default return_mode,
// which EasyIMS does not change.
import type { FnDoc } from "./types.ts";

const DOC = "https://www.kamailio.org/docs/modules/6.0.x/modules/";

export const imsFunctions: FnDoc[] = [
  /* ---------------------------------------------------------------- */
  /* ims_icscf (I-CSCF): UAR, LIR and the per-Call-ID S-CSCF list      */
  /* ---------------------------------------------------------------- */
  {
    name: "I_perform_user_authorization_request",
    module: "ims_icscf",
    summary:
      "Sends a Cx User-Authorization-Request (UAR) to the HSS for a REGISTER and resumes in the named route when the answer (UAA) arrives.",
    details:
      "Called in the I-CSCF's `route[register]` when there is no S-CSCF list for the REGISTER's Call-ID yet. The module takes the private identity from the Authorization username, the public identity from To and the P-Visited-Network-ID; a missing one is answered 400 by the module itself. User-Authorization-Type is REGISTRATION, or DE_REGISTRATION when the REGISTER's expires is 0 (the second argument \"0\" selects this; \"1\" would ask REGISTRATION_AND_CAPABILITIES).\n\n" +
      "It creates the transaction if needed, suspends it and sends the UAR through cdp (to pyHSS, realm from `cxdx_dest_realm`; with additional home domains an identity in one of them carries that domain instead, `cxdx_home_realms`). The UAA callback builds the S-CSCF list (the Server-Name in the UAA, or the S-CSCFs in the I-CSCF database that match the Server-Capabilities), stores it under the Call-ID, sets `$avp(s:uaa_return_code)` and continues in `route[REG_UAR_REPLY]`, which calls `I_scscf_select(\"0\")` and relays.\n\n" +
      "Errors in the UAA are answered by the module: 403 for user unknown, identities that don't match, roaming not allowed or authorization rejected; 480 for a missing result code or a Diameter error; 500 for UNABLE_TO_COMPLY or an unknown experimental code.",
    params: [
      { name: "route", doc: "`REG_UAR_REPLY`: the route run when the UAA arrives (or the request times out).", as: "route" },
      { name: "capabilities", doc: "`\"0\"`: plain registration/de-registration query; `\"1\"` would also ask for S-CSCF capabilities.", values: {"0":"a plain registration/de-registration query (User-Authorization-Type REGISTRATION, TS 29.228 6.3.9); \"1\" would ask for the S-CSCF capabilities instead."} },
    ],
    returns:
      "0 when the UAR was sent (the script stops; the work continues in the reply route) and also after the module itself answered 400/480. -2 on an internal error, which `route[register]` turns into 500.\n\n" +
      "In the reply route `$avp(s:uaa_return_code)`: 1 success (list stored), -1 the module already sent the error reply, -2 error (the script sends 500).",
    ims: "User registration status query, TS 29.228 6.1.1 (UAR/UAA); I-CSCF handling of REGISTER, TS 24.229 5.3.1.2.",
    pitfalls:
      "The UAA error replies are sent by the module: in `REG_UAR_REPLY` case -1 must not reply again. `route_uar_user_unknown` is only set with FALLBACK_AUTH, which EasyIMS does not define.",
    docUrl: DOC + "ims_icscf.html",
  },
  {
    name: "I_perform_location_information_request",
    module: "ims_icscf",
    summary:
      "Sends a Cx Location-Info-Request (LIR) to the HSS for an initial request and resumes in the named route with the answer (LIA).",
    details:
      "Called in the I-CSCF's `route[initial_request]` for every initial non-REGISTER request that reached it (calls and MESSAGEs towards an IMS subscriber, including the S-CSCF's on-net lookups of numbers it does not serve itself). The public identity is the R-URI's, or the P-Asserted-Identity when the top Route carries the `orig` parameter.\n\n" +
      "The transaction is created if needed, suspended, and the LIR sent through cdp (Destination-Realm `cxdx_dest_realm`, or with additional home domains the Request-URI's domain when it is one of `cxdx_home_realms`). The LIA callback stores the S-CSCF list under the Call-ID (the Server-Name in the LIA, or else the S-CSCFs matching its Server-Capabilities), sets `$avp(lia_return_code)` and continues in `route[LIR_REPLY]`, which selects the S-CSCF and relays.\n\n" +
      "LIA errors are answered by the module: 604 Does not exist anywhere for DIAMETER_ERROR_USER_UNKNOWN (EasyIMS's S-CSCF turns that 604 into a PSTN breakout in `failure_route[ONNET_failure]`), 480 for IDENTITY_NOT_REGISTERED, 500 for UNABLE_TO_COMPLY or unknown experimental codes, 403 for other result codes, 600 when no S-CSCF could be chosen.",
    params: [
      { name: "route", doc: "`LIR_REPLY`: the route run when the LIA arrives.", as: "route" },
      { name: "unused", doc: "`\"0\"`: passed through but not used by the 6.0.5 code.", values: {"0":"not used by the module code in Kamailio 6.0.5; EasyIMS passes \"0\" as the stock configuration does."} },
    ],
    returns:
      "0 when the LIR was sent or the module already replied (the script stops). In `LIR_REPLY`, `$avp(lia_return_code)`: 1 success, 0 the module already replied (all LIA errors), -2 no answer was processed (e.g. the HSS timed out); the module sent nothing and EasyIMS answers 500.",
    ims: "User location query, TS 29.228 6.1.4 (LIR/LIA); I-CSCF initial requests, TS 24.229 5.3.2.1.",
    pitfalls:
      "`route_lir_user_unknown` (route `lir_term_user_unknown`, ENUM and PSTN at the I-CSCF) is set only with PEERING, which EasyIMS does not define; without it the user-unknown case is the module's 604. A second reply in `LIR_REPLY` after 0/-1 would fail, which is why EasyIMS only logs there.",
    docUrl: DOC + "ims_icscf.html",
  },
  {
    name: "I_scscf_select",
    module: "ims_icscf",
    summary:
      "Takes the next S-CSCF from the list stored for this Call-ID and points the request at it.",
    details:
      "The list was stored by the UAA or LIA callback. Each call removes the entry it returns. For a REGISTER with `\"0\"` it rewrites the R-URI to the S-CSCF; with `\"1\"` (in a failure route, trying the next S-CSCF) it appends a new branch to it. For other requests it inserts `Route: <S-CSCF>` at the top and sets the destination URI (`$du`) to it.\n\n" +
      "EasyIMS calls it with `\"0\"` before the first relay (`route[register]`, `REG_UAR_REPLY`, `LIR_REPLY`) and with `\"1\"` in `failure_route[register_failure]` and `failure_route[initial_request_failure]` when the S-CSCF timed out or answered 5xx/6xx (REGISTER) or never answered (initial requests).",
    params: [{ name: "mode", doc: "`\"0\"` first selection; `\"1\"` the next S-CSCF, as a new branch (REGISTER).", values: {"0":"the first selection: take the first S-CSCF from the list the UAA/LIA gave.","1":"the next S-CSCF after a failure, tried as a new branch."} }],
    returns: "1 an S-CSCF was selected; -1 no list for this Call-ID or the list is used up (or the Call-ID is missing); -2 out of memory.",
    pitfalls:
      "A failed select does not free the list: the script follows it with `I_scscf_drop()`. In `route[register]` a 1 means a list from an earlier REGISTER of the same Call-ID (the 401 optimisation), so no UAR is sent.",
    docUrl: DOC + "ims_icscf.html",
  },
  {
    name: "I_scscf_drop",
    module: "ims_icscf",
    summary: "Deletes the S-CSCF list stored for this Call-ID.",
    details:
      "The I-CSCF keeps the list from a UAA/LIA by Call-ID (until `scscf_entry_expiry`) so that a failure route can try the next S-CSCF. EasyIMS drops it on any final reply except 401 to a REGISTER (kept so the authenticated REGISTER with the same Call-ID skips the UAR) and except 408/480 (left for the failure route), after a failed select, and when no further S-CSCF is tried.",
    returns: "1 dropped (also when there was none); -1 the message has no Call-ID.",
    docUrl: DOC + "ims_icscf.html",
  },

  /* ---------------------------------------------------------------- */
  /* ims_auth (S-CSCF): IMS AKA                                        */
  /* ---------------------------------------------------------------- */
  {
    name: "ims_www_authenticate",
    module: "ims_auth",
    summary:
      "Checks the REGISTER's Authorization response against the authentication vector the S-CSCF sent in its 401 (IMS AKA).",
    details:
      "Only for REGISTER. The module finds the stored vector for the private identity (Authorization username) and public identity (To), by the nonce the UE echoes, and compares the response computed from the vector's XRES with the UE's. On success it may add Authentication-Info (not on a de-registration) and marks the vector used; nonce reuse is allowed up to `max_nonce_reuse` (20 in EasyIMS). On a mismatch the vector is discarded and, if the Authorization carries `auts`, the result is a resynchronisation request. No Diameter is sent by this function.\n\n" +
      "In EasyIMS's S-CSCF `route[REGISTER]`: -2 gets 403 Authentication Failed, -3 gets 400, -9 starts `ims_www_resync_auth()`, anything else (no credentials yet, unknown nonce, stale vector) gets a fresh challenge through `ims_www_challenge()`. On success the S-CSCF goes on to `save()` (SAR).",
    params: [{ name: "realm", doc: "`$td`: the To domain, used as the digest realm." }],
    returns:
      "1 authenticated. -1 error (also: no vector found for the nonce, or no usable credentials), -2 wrong response (invalid password), -5 no credentials, -6 nonce reused out of order, -9 resync requested (`auts` present). 0 (stops the script) only when no realm could be found.",
    ims: "IMS AKA, TS 33.203 6.1; S-CSCF authentication, TS 24.229 5.4.1.2.",
    pitfalls:
      "The script inspects `$?` right after the call; any statement in between overwrites it. The initial REGISTER (empty response) returns -1, not -5, and is challenged.",
    docUrl: DOC + "ims_auth.html",
  },
  {
    name: "ims_www_challenge",
    module: "ims_auth",
    summary:
      "Answers the REGISTER with 401 and a WWW-Authenticate challenge, fetching authentication vectors from the HSS with a Multimedia-Auth-Request (MAR) when none is cached.",
    details:
      "If an unused vector for the IMPI/IMPU is already cached (from an earlier MAA or a resync), the module sends the 401 at once. Otherwise it suspends the transaction and sends a MAR to pyHSS (Destination-Realm `cxdx_dest_realm`, or with additional home domains the identity's own domain when it is one of `cxdx_home_realms`) asking for `av_request_at_once` vectors (1 in EasyIMS) for the given algorithm. The MAA callback stores the vectors, sends the 401 (WWW-Authenticate with nonce = RAND||AUTN, algorithm, and `ck`/`ik` for the P-CSCF), sets `$avp(s:maa_return_code)` and continues in `route[REG_MAR_REPLY]`.\n\n" +
      "MAA errors are answered by the module (403 user unknown, identities don't match, auth scheme not supported, unable to comply, no auth data; 480 missing AVPs).",
    params: [
      { name: "route", doc: "`REG_MAR_REPLY`: run when the MAA arrives.", as: "route" },
      { name: "realm", doc: "`$td`: the REGISTER's To domain, the home domain the phone registers in (the IMS domain, or with additional home domains the one its SIM derives from its PLMN); the IMS-AKA digest realm." },
      { name: "algorithm", doc: "`$avp(alg)` = REG_AUTH_DEFAULT_ALG: `HSS-Selected` (MAR scheme `Unknown`, the HSS picks) or `AKAv1-MD5`. A REGISTER naming another algorithm is refused with 403 before this point." },
    ],
    returns:
      "0 (stops the script) when the 401 was sent from a cached vector or the MAR is out. -2 on an error before sending. In `REG_MAR_REPLY`, `$avp(s:maa_return_code)`: 1 the 401 was sent, -1 the module sent an error reply, -2 error (the script sends 500).",
    ims: "MAR/MAA, TS 29.228 6.3; challenge of an unprotected REGISTER, TS 24.229 5.4.1.2.1.",
    pitfalls:
      "The `ck`/`ik` in the 401 are session keys meant for the P-CSCF's IPsec set-up; EasyIMS's P-CSCF removes them before the 401 reaches the UE and never logs them.",
    docUrl: DOC + "ims_auth.html",
  },
  {
    name: "ims_www_resync_auth",
    module: "ims_auth",
    summary:
      "Handles an AKA synchronisation failure: sends a MAR with RAND and the UE's AUTS so the HSS resynchronises SQN and returns fresh vectors.",
    details:
      "Called when `ims_www_authenticate()` returned -9 (the UE's Authorization has `auts`). The module checks the nonce was one it sent, puts RAND+AUTS in the SIP-Authorization AVP, suspends the transaction and sends the MAR. The MAA's vectors are cached but no 401 is sent by the callback; it continues in `route[REG_RESYNC_REPLY]`, which calls `ims_www_challenge()` and so answers with a new challenge from the fresh vector.",
    params: [
      { name: "route", doc: "`REG_RESYNC_REPLY`.", as: "route" },
      { name: "realm", doc: "`$td`: the REGISTER's To domain, the home domain the phone registers in (the IMS domain, or with additional home domains the one its SIM derives from its PLMN); the IMS-AKA digest realm." },
    ],
    returns: "0 when the MAR was sent or the module replied; -2 on errors before sending (e.g. AUTS of the wrong length).",
    ims: "Authentication failures, TS 33.203 6.1.2; re-synchronisation, TS 33.102 6.3.5; MAR with SIP-Authorization, TS 29.228 6.3.",
    docUrl: DOC + "ims_auth.html",
  },

  /* ---------------------------------------------------------------- */
  /* ims_registrar_scscf (S-CSCF): SAR, usrloc, reg event              */
  /* ---------------------------------------------------------------- */
  {
    name: "save",
    module: "ims_registrar_scscf",
    summary:
      "S-CSCF: stores an authenticated REGISTER by sending a Server-Assignment-Request (SAR) to the HSS and answers the UE (200 OK or an error) when the SAA arrives.",
    details:
      "Server-Assignment-Type is REGISTRATION for an IMPU not yet registered here (user data requested), RE_REGISTRATION for one that is, and USER_DEREGISTRATION when expires is 0. A de-registration of some contacts while others stay is applied locally and answered 200 without a SAR.\n\n" +
      "The transaction is suspended and the SAR sent (Destination-Realm `cxdx_dest_realm`, or with additional home domains the IMPU's own domain when it is one of `cxdx_home_realms`). The SAA callback parses the User-Data (service profile with the iFCs), updates S-CSCF usrloc (`location`): contacts, Path, implicit set, charging addresses; then sends the reply itself: 200 OK with the Contact list, Path, Service-Route (the S-CSCF's `orig` URI) and P-Associated-URI, or an error. It sets `$avp(s:saa_return_code)` and continues in the named route.\n\n" +
      "EasyIMS calls `save(\"PRE_REG_SAR_REPLY\",\"location\")` for an initial registration (that route then sends third-party REGISTERs with `isc_match_filter_reg(\"0\")`) and `save(\"REG_SAR_REPLY\",\"location\")` for re-registrations, after `isc_match_filter_reg(\"1\")`.",
    params: [
      { name: "route", doc: "Async reply route: `PRE_REG_SAR_REPLY` or `REG_SAR_REPLY`.", as: "route" },
      { name: "domain", doc: "`location`: the S-CSCF usrloc table.", as: "usrloc" },
    ],
    returns:
      "0 in all normal cases (SAR sent, or the reply already sent): the script stops. -1 bad route name, -2 internal error. In the reply route, `$avp(s:saa_return_code)`: 1 success (200 sent), -1 failure, -2 error; the module has replied in every case.",
    ims: "S-CSCF registration/deregistration notification, TS 29.228 6.1.2 (SAR/SAA); S-CSCF REGISTER handling, TS 24.229 5.4.1.2.2.",
    overloads: {
      scscf: "The registrar save of the S-CSCF (SAR + 200 OK). The P-CSCF uses `pcscf_save()` instead; the I-CSCF stores nothing.",
    },
    docUrl: DOC + "ims_registrar_scscf.html",
  },
  {
    name: "lookup",
    module: "ims_registrar_scscf",
    summary:
      "S-CSCF: finds the registered contact of the R-URI's public identity and routes the request to it through the P-CSCF.",
    details:
      "The AoR is built from the R-URI (scheme, user and host; for a `tel:` URI no host). The first contact that is unexpired and allows the method is used: the R-URI becomes the contact, the Path saved at registration becomes the route set and `$du` is the first Path hop (the P-CSCF's `sip:term@...` URI), so the request reaches the UE over the P-CSCF. Further contacts are added as branches when the registrar's append_branches is on.\n\n" +
      "EasyIMS: in `route[FINAL_TERM]` and `failure_route[isc_term_failure]`. Found but the contact is the S-CSCF itself (`uri==myself`) gives 404; not found gives 480 Temporarily Unavailable in FINAL_TERM (the HSS assigned this user here, so it exists but is offline) and 404 in the ISC failure route.",
    params: [{ name: "domain", doc: "`location`.", as: "usrloc" }],
    returns: "1 found (R-URI, `$du` and path set); -1 no record or no valid contact; -3 the R-URI or destination could not be set.",
    ims: "S-CSCF terminating requests, TS 24.229 5.4.3.3.",
    overloads: {
      scscf: "Registrar lookup of the S-CSCF; used only there. The P-CSCF's equivalent checks are `pcscf_is_registered()` and `ipsec_forward()`.",
    },
    docUrl: DOC + "ims_registrar_scscf.html",
  },
  {
    name: "impu_registered",
    module: "ims_registrar_scscf",
    summary: "S-CSCF: is the REGISTER's public identity (To) already registered here?",
    details:
      "Looks up the To-header IMPU in S-CSCF usrloc and checks the record is in state REGISTERED. EasyIMS uses it after successful authentication to choose between the initial-registration path (`save(\"PRE_REG_SAR_REPLY\")`) and the re-registration path (`isc_match_filter_reg(\"1\")` then `save(\"REG_SAR_REPLY\")`). No Diameter.",
    params: [{ name: "domain", doc: "`location`.", as: "usrloc" }],
    returns: "1 registered; -1 not registered, unknown, or a lookup error.",
    docUrl: DOC + "ims_registrar_scscf.html",
  },
  {
    name: "term_impu_registered",
    module: "ims_registrar_scscf",
    summary: "S-CSCF: does this S-CSCF hold a record for the R-URI's identity (registered or assigned as unregistered)?",
    details:
      "Takes the R-URI without parameters and port and looks it up in S-CSCF usrloc. Unlike `impu_registered()` it does not check the registration state: a record created by an unregistered-user SAR also counts. No Diameter.\n\n" +
      "EasyIMS uses it three ways: in the request route for terminating requests (no record → `assign_server_unreg()` to fetch the profile first); in `route[SUBSCRIBE]` before a reg-event subscription; and in `route[PSTN_handling]` as an on-net existence check (record → a local subscriber; none → the call goes via the I-CSCF with `$avp(eims_onnet)` set, and a 604 from the HSS sends it to the PSTN gateway).",
    params: [{ name: "domain", doc: "`location`.", as: "usrloc" }],
    returns: "1 record found; -1 none.",
    docUrl: DOC + "ims_registrar_scscf.html",
  },
  {
    name: "assign_server_unreg",
    module: "ims_registrar_scscf",
    summary:
      "S-CSCF: sends a SAR with Server-Assignment-Type UNREGISTERED_USER so the HSS assigns this S-CSCF to an unregistered identity and returns its profile.",
    details:
      "Used for a terminating request (or reg-event SUBSCRIBE) to a subscriber who is not registered: the S-CSCF needs the service profile (iFCs) to run unregistered services or to answer correctly. The identity is the R-URI's for `\"term\"` (the P-Asserted-Identity for `\"orig\"`). The transaction is suspended; the SAA callback stores the profile in usrloc (state unregistered), sets `$avp(s:saa_return_code)` and continues in the named route. Unlike `save()`, the module sends no SIP reply for this assignment.",
    params: [
      { name: "route", doc: "`UNREG_SAR_REPLY` (requests) or `SUBSCRIBE_UNREG_SAR_REPLY`.", as: "route" },
      { name: "domain", doc: "`location`.", as: "usrloc" },
      { name: "direction", doc: "`\"term\"`: the identity is taken from the R-URI.", values: {"term":"take the user identity from the Request-URI (the called user), as for a terminating request."} },
    ],
    returns: "0 when the SAR was sent (the script stops). -1 bad route or direction, -2 error. In the reply route `$avp(s:saa_return_code)`: 1 success, -1 failure, -2 error; the script must reply on failure (EasyIMS: 480 for a request, 403 for a SUBSCRIBE).",
    ims: "Server assignment for an unregistered user, TS 29.228 6.1.2; TS 24.229 5.4.3.3.",
    docUrl: DOC + "ims_registrar_scscf.html",
  },
  {
    name: "can_subscribe_to_reg",
    module: "ims_registrar_scscf",
    summary: "S-CSCF: may the sender of this SUBSCRIBE (Event: reg) watch the presentity's registration state?",
    details:
      "Only `Event: reg` is accepted. The presentity is the R-URI identity for an initial SUBSCRIBE (from the stored subscription for a refresh). Allowed when the P-Asserted-Identity is the presentity, is another identity of the same subscriber's service profile, or appears in the Path of one of its contacts (the P-CSCF). EasyIMS answers 403 Forbidden to SUBSCRIBE otherwise.",
    params: [{ name: "domain", doc: "`location`.", as: "usrloc" }],
    returns: "1 allowed; -1 not allowed or not a reg-event SUBSCRIBE; -2 error.",
    ims: "Subscription to the reg event package, RFC 3680; S-CSCF, TS 24.229 5.4.2.1.1.",
    docUrl: DOC + "ims_registrar_scscf.html",
  },
  {
    name: "subscribe_to_reg",
    module: "ims_registrar_scscf",
    summary: "S-CSCF: stores (or refreshes/ends) a reg-event subscription, answers it and sends the NOTIFY with the registration state.",
    details:
      "Expires is clamped to the module's limits. The subscriber (watcher contact, dialog, Record-Route) is stored on the presentity's record, the SUBSCRIBE is answered 200 OK, and for a new or refreshed subscription a NOTIFY with the full reginfo+xml document follows; an Expires of 0 ends the subscription. The UEs subscribe after registering; EasyIMS's P-CSCF does not (no WITH_REGINFO).",
    params: [{ name: "domain", doc: "`location`.", as: "usrloc" }],
    returns: "1 success (200 OK sent); -1 failure (EasyIMS then replies 500); -2 the 200 OK went out but the NOTIFY could not be sent.",
    ims: "TS 24.229 5.4.2.1.1; reginfo document, RFC 3680.",
    docUrl: DOC + "ims_registrar_scscf.html",
  },
  {
    name: "can_publish_reg",
    module: "ims_registrar_scscf",
    summary: "S-CSCF: may the sender of this PUBLISH (Event: reg) update the presentity's registration state?",
    details:
      "Same identity check as `can_subscribe_to_reg()`: Event must be reg and the P-Asserted-Identity must be the presentity (R-URI), an identity of its service profile, or present in a contact's Path (a P-CSCF). EasyIMS answers 403 Forbidden to PUBLISH otherwise. A P-CSCF publishes registration state only with `publish_reginfo`, which EasyIMS leaves off.",
    params: [{ name: "domain", doc: "`location`.", as: "usrloc" }],
    returns: "1 allowed; -1 not allowed; -2 error.",
    docUrl: DOC + "ims_registrar_scscf.html",
  },
  {
    name: "publish_reg",
    module: "ims_registrar_scscf",
    summary: "S-CSCF: applies a reg-event PUBLISH (reginfo+xml) to its usrloc and answers 200 OK.",
    details:
      "Parses the reginfo body and updates the contacts it names (for example, a contact the P-CSCF reports as expired or deregistered). On success the module answers 200 OK; on anything else it sends nothing and EasyIMS's `route[PUBLISH]` replies 500 (reading the result from `$rc`).",
    params: [{ name: "domain", doc: "`location`.", as: "usrloc" }],
    returns: "1 processed (200 sent); -1 failure.",
    docUrl: DOC + "ims_registrar_scscf.html",
  },

  /* ---------------------------------------------------------------- */
  /* ims_isc (S-CSCF): iFC evaluation and AS routing                  */
  /* ---------------------------------------------------------------- */
  {
    name: "isc_match_filter",
    module: "ims_isc",
    summary:
      "S-CSCF: evaluates the subscriber's initial Filter Criteria and, on the next match, forwards the request to that Application Server.",
    details:
      "For `\"orig\"` the served user is the originating identity (it must be registered, otherwise -1); for `\"term\"` the R-URI identity, with session case terminating-registered or terminating-unregistered. Evaluation starts after the last trigger already used, taken from the ISC mark in the Route the AS sent back, so each AS is visited once.\n\n" +
      "On a match the module writes `Route: <AS>, <sip:iscmark@S-CSCF;lr;s=..;h=..;d=..;a=..>` (the mark remembers the trigger index, default handling, direction and served user), adds P-Served-User (`add_p_served_user` is on), sets `$du` to the AS, creates the transaction and relays it with the shorter `isc_fr_timeout`/`isc_fr_inv_timeout` timers. The script then only sets the ISC failure route and exits.\n\n" +
      "In a failure route (AS timed out or 5xx) it continues with the next trigger when the failed one's default handling is SESSION_CONTINUED; with SESSION_TERMINATED the module answers 555 AS Contacting Failed - iFC terminated dialog and returns 0.",
    params: [
      { name: "direction", doc: "`\"orig\"` (route `orig`, `isc_orig_failure`) or `\"term\"` (route `term`, `isc_term_failure`).", values: {"orig":"evaluate the originating iFCs of the calling user (session case 0, TS 29.228 Annex B).","term":"evaluate the terminating iFCs of the called user (registered or unregistered session case)."} },
      { name: "domain", doc: "`location`: where the user's profile (iFCs) is stored.", as: "usrloc" },
    ],
    returns: "1 forwarded to an AS (already relayed); -1 no (further) trigger matches or the originating user is not registered; 0 (stops the script) for an unknown direction or a SESSION_TERMINATED stop; -3 error.",
    ims: "S-CSCF requests initiated by / terminated at the served user, TS 24.229 5.4.3.2 / 5.4.3.3; iFC, TS 29.228 Annex B.",
    docUrl: DOC + "ims_isc.html",
  },
  {
    name: "isc_match_filter_reg",
    module: "ims_isc",
    summary:
      "S-CSCF: sends third-party REGISTERs to the Application Servers whose iFCs match the user's REGISTER.",
    details:
      "For each matching trigger the module builds a REGISTER from the S-CSCF to the AS (To/From the IMPU, Contact the S-CSCF, Expires from the UE's REGISTER plus a grace, P-Charging-Vector and, when the iFC asks for it, the UE's REGISTER or its 200 OK as a body) and sends it through tm; the UE's own registration is not held up. The argument tells the iFC check whether this is an initial registration or a re-registration.\n\n" +
      "EasyIMS calls `\"0\"` in `route[PRE_REG_SAR_REPLY]` after the initial registration's SAR succeeded, and `\"1\"` in `route[REGISTER]` for a re-registration (before `save()`).",
    params: [
      { name: "reg_type", doc: "`\"0\"` initial registration; `\"1\"` the user was registered before.", values: {"0":"the user was not registered before this REGISTER (initial registration).","1":"the user was already registered (re-registration)."} },
      { name: "domain", doc: "`location`.", as: "usrloc" },
    ],
    returns: "1 at least one third-party REGISTER sent; -1 none matched or the user could not be determined.",
    ims: "Notification of Application Servers about registration status, TS 24.229 5.4.1.7.",
    docUrl: DOC + "ims_isc.html",
  },
  {
    name: "isc_from_as",
    module: "ims_isc",
    summary: "S-CSCF: did this request come back from an Application Server (it carries this S-CSCF's ISC mark), and for which session case?",
    details:
      "Reads the ISC mark from the top Route. With `\"orig\"` it is true when the mark's direction is originating; with `\"term\"` when it is terminating (registered or unregistered). For `\"term\"`, if the R-URI no longer matches the served user recorded in the mark the AS retargeted the request and the result is -2.\n\n" +
      "EasyIMS: in the request route, `isc_from_as(\"orig\")` sends a returning originating request back into `route[orig]`; after `isc_from_as(\"term\")` a `$retcode` of -2 treats the retargeted request as originating. In `route[orig]` and the ISC failure route a request that did not come from an AS gets a P-Asserted-Identity from From only when it has none.",
    params: [{ name: "direction", doc: "`\"orig\"`, `\"term\"`; `\"origfail\"` is read as originating (first letter).", values: {"orig":"check for a request coming back from an AS during originating iFC processing.","term":"check for a request coming back from an AS during terminating iFC processing.","origfail":"the module only reads the first letter, so this is an originating check too; the name marks the call site in failure_route[isc_orig_failure]."} }],
    returns: "1 from an AS for this direction; -1 not from an AS (or other direction); -2 terminating request retargeted by the AS; 0 (stops the script) for an unknown direction.",
    ims: "Retargeting by an AS, TS 24.229 5.4.3.3.",
    docUrl: DOC + "ims_isc.html",
  },

  /* ---------------------------------------------------------------- */
  /* ims_charging (S-CSCF): Ro                                         */
  /* ---------------------------------------------------------------- */
  {
    name: "Ro_CCR",
    module: "ims_charging",
    summary:
      "S-CSCF: starts online charging for a call: sends a Credit-Control-Request (INITIAL) on Ro to the charging system and resumes the call in the named route with the answer.",
    details:
      "Only in a request route and only with a dialog (ims_dialog). If the dialog already has an Ro session nothing is sent. Otherwise the transaction is suspended and a CCR-Initial asking for `reservation_units` seconds goes to `RO_DEST_REALM`: cdp picks the first connected charging peer of that realm (the OCS, its backup, or EasyIMS's CHF gateway). The identity charged is `$avp(ro_charged)` (`custom_user_avp`), the called party `$avp(ro_called)` (`app_provided_party_avp`) and the Request-URI. The answer sets `$avp(s:cca_return_code)` and `$avp(s:cca_result_code)`, links the Ro session to the dialog (CCR-Updates before each grant runs out, a CCR-Termination when the call ends) and continues in the named route; no answer within Tx (cdp's transaction timeout) also continues there, with -2.\n\n" +
      "EasyIMS calls it in route RO_ORIG (originating, forwarded and conference legs) and route RO_TERM (terminating, WITH_RO_TERM). EasyIMS's build adds the `fwd` direction, the custom identity in both directions, IMSI identities, the mid-call failure policy and the out-of-credit warning (packaging/kamailio).",
    params: [
      {
        name: "route",
        doc: "The route the call resumes in with the answer.",
        as: "route",
      },
      {
        name: "direction",
        doc: "Whose call it is; ims_charging sends it as the Role-Of-Node.",
        values: {
          orig: "charge the calling side: the S-CSCF serves the caller (Role-Of-Node 0, ORIGINATING_ROLE).",
          term: "charge the called side: the S-CSCF serves the called subscriber (Role-Of-Node 1, TERMINATING_ROLE).",
          fwd: "charge a forwarded call's onward leg to the subscriber who forwarded it (Role-Of-Node 2, FORWARDING_ROLE; EasyIMS's build). The called party is the Request-URI.",
          "$avp(ro_dir)": "the direction route RO_ORIG chose: `orig` for the caller and for a conference dial-out (charged to its creator), `fwd` for a forwarded leg.",
        },
      },
      { name: "reservation_units", doc: "Seconds requested in the first reservation (RO_RESERVE).", as: "s" },
      { name: "incoming_trunk_id", doc: "`\"0\"`.", values: { "0": "no incoming trunk id is sent." } },
      { name: "outgoing_trunk_id", doc: "`\"0\"`.", values: { "0": "no outgoing trunk id is sent." } },
    ],
    returns:
      "0 when the CCR was sent (the script stops there). 1 when the dialog already has an Ro session (nothing sent). Negative on errors: no dialog, called from a reply, no charging peer connected, suspend failed. The script reads it from `$rc` into `$var(cc_ret)`. Then `$avp(s:cca_return_code)`: 1 credit granted, -1 refused (Result-Code not 2001, or no time granted), -2 no usable answer (timeout).",
    ims: "Online charging of IMS sessions on Ro: TS 32.299 §6.3 (CCR/CCA), TS 32.260 (IMS charging); credit control per RFC 4006.",
    pitfalls:
      "A function's result assigned to a variable (`$var(x) = Ro_CCR(...)`) is only 1 or 0 under the core's default `return_mode`, so `< 0` could never match: the script copies `$rc` instead. A call without an SDP offer can't be charged (ims_charging needs the offer to tell voice from video): route RO_ORIG sends it to the failure policy first.",
    docUrl: DOC + "ims_charging.html",
  },

  /* ---------------------------------------------------------------- */
  /* ims_registrar_pcscf (P-CSCF): registrations seen by the P-CSCF    */
  /* ---------------------------------------------------------------- */
  {
    name: "pcscf_save_pending",
    module: "ims_registrar_pcscf",
    summary:
      "P-CSCF: records a REGISTER that is on its way to the core as a pending contact, with the UE's Security-Client offer.",
    details:
      "Called first thing in the P-CSCF's `route[REGISTER]` (a REGISTER without Contact is answered 403 instead). The contact is keyed by the UE's Via host/port/transport and received address. A new one is inserted in state REG_PENDING with a short lifetime (`pending_reg_expires`, 30 s in EasyIMS); a REGISTER with expires 0 stores nothing. The Security-Client (and Security-Verify SPIs/ports) are kept as the contact's temporary security, which `ipsec_create()` uses when the 401 comes back. No SIP or Diameter is sent.\n\n" +
      "It must run before `Rx_AAR_Register()`, which needs the pending contact.",
    params: [{ name: "domain", doc: "`pcscf_location`: the P-CSCF usrloc table (ims_usrloc_pcscf).", as: "usrloc" }],
    returns: "1 stored or nothing to store; -1 error (no Contact); -2 (only with usrloc db_mode DB_ONLY, not EasyIMS's) the contact is being deregistered. The script ignores the result.",
    ims: "P-CSCF REGISTER handling, TS 24.229 5.2.2.1.",
    docUrl: DOC + "ims_registrar_pcscf.html",
  },
  {
    name: "pcscf_save",
    module: "ims_registrar_pcscf",
    summary:
      "P-CSCF: stores the registration from the 200 OK to a REGISTER: contacts, public identities (P-Associated-URI), Service-Route and expiry.",
    details:
      "Called in `onreply_route[REGISTER_reply]` on 200 OK, before `ipsec_forward()`. The contact becomes REGISTERED with the expiry the S-CSCF granted, the P-Associated-URI list (used by `pcscf_assert_identity()` and `$pcscf_asserted_identity`) and the Service-Route (used by `pcscf_follows_service_routes()`). A de-registration (expires 0) removes the contact after `delete_delay` (CONTACT_DELETE_DELAY, 120 s). Removing a contact also fires the usrloc callbacks ims_qos and ims_ipsec_pcscf registered (Rx session end, IPsec tunnel removal).\n\n" +
      "With `subscribe_to_reginfo` the P-CSCF would also SUBSCRIBE to the reg event here; EasyIMS leaves it off (WITH_REGINFO is not defined).",
    params: [{ name: "domain", doc: "`pcscf_location`.", as: "usrloc" }],
    returns: "1 saved; -1 error (no transaction, no Contact in the 200, update failed).",
    ims: "TS 24.229 5.2.2.1 (P-CSCF stores Service-Route and the registered identities).",
    overloads: {
      pcscf: "Only the P-CSCF calls it. The S-CSCF's registrar save is `save()`, which sends a SAR.",
    },
    docUrl: DOC + "ims_registrar_pcscf.html",
  },
  {
    name: "pcscf_is_registered",
    module: "ims_registrar_pcscf",
    summary: "P-CSCF: is the sender of this request a registered UE?",
    details:
      "Looks the UE up in P-CSCF usrloc by its Contact, Via and received address. EasyIMS's settings relax the match: `is_registered_fallback2ip=1` retries by source IP/port/transport when the Contact does not match, `ignore_reg_state=1` and `ignore_contact_rxport_check=1` skip the registration-state and received-port checks on the contact found. The contact found is remembered for this message, for `$pcscf_asserted_identity` and the identity checks.\n\n" +
      "`route[MO]` answers 403 Forbidden - You must register first with a S-CSCF when it fails. The usrloc is written through to MySQL and reloaded on start (db_mode 1), so a P-CSCF restart does not force every phone to re-register.",
    params: [{ name: "domain", doc: "`pcscf_location`.", as: "usrloc" }],
    returns: "1 registered; -1 not found.",
    ims: "TS 24.229 5.2.6.3.1.",
    docUrl: DOC + "ims_registrar_pcscf.html",
  },
  {
    name: "pcscf_assert_identity",
    module: "ims_registrar_pcscf",
    summary: "P-CSCF: is this identity one of the public identities the UE registered (P-Associated-URI)?",
    details:
      "Compares the given URI (angle brackets stripped) with the IMPUs stored for the sender's contact (registered or pending); if the contact is not found by Contact it tries by source IP/port/transport. `route[MO]` removes any P-Asserted-Identity and P-Preferred-Identity the UE sent, then inserts a P-Asserted-Identity in this order: the P-Preferred-Identity if it is asserted and a sip: URI; else the UE's P-Asserted-Identity under the same conditions; else the From URI if asserted (a `tel:` From is rewritten to `sip:<number>@<domain>` for some Samsung phones); else `$pcscf_asserted_identity`, the contact's first registered identity.",
    params: [
      { name: "domain", doc: "`pcscf_location`.", as: "usrloc" },
      { name: "identity", doc: "`$hdr(P-Preferred-Identity)`, `$hdr(P-Asserted-Identity)` or `$(fu{tobody.uri})`." },
    ],
    returns: "1 asserted; -1 not one of the UE's identities.",
    ims: "P-CSCF asserting the served user's identity, TS 24.229 5.2.6.3.1.",
    pitfalls: "The values come from `remove_hf()`-ed headers: removal is applied when the message is sent, so `$hdr()` still reads the UE's original header here.",
    docUrl: DOC + "ims_registrar_pcscf.html",
  },
  {
    name: "pcscf_follows_service_routes",
    module: "ims_registrar_pcscf",
    summary: "P-CSCF: does the request's Route set equal the Service-Route the UE learned at registration?",
    details:
      "After `loose_route()` has consumed the P-CSCF's own entry, the remaining Route URIs are compared with the contact's stored Service-Route (the S-CSCF's `orig` URI). A request with no Route left counts as following. EasyIMS uses enforcement variant 2: when it fails, `pcscf_force_service_routes()` replaces the route set rather than rejecting with 400.",
    params: [{ name: "domain", doc: "`pcscf_location`.", as: "usrloc" }],
    returns: "1 follows; -1 does not, or the contact was not found.",
    ims: "TS 24.229 5.2.6.3.1 (the P-CSCF builds the route set from the Service-Route).",
    docUrl: DOC + "ims_registrar_pcscf.html",
  },
  {
    name: "pcscf_force_service_routes",
    module: "ims_registrar_pcscf",
    summary: "P-CSCF: replaces the request's Route headers with the stored Service-Route and sends it to the first hop.",
    details:
      "Removes every Route header, clears any `$du`, inserts `Route: <...>` built from the contact's Service-Route at the top of the headers and sets the destination URI to the first Service-Route entry (the S-CSCF). Called in `route[MO]` when `pcscf_follows_service_routes()` fails.",
    params: [{ name: "domain", doc: "`pcscf_location`.", as: "usrloc" }],
    returns: "1 done (also when the contact has no Service-Route); -1 contact not found or header insertion failed.",
    docUrl: DOC + "ims_registrar_pcscf.html",
  },
  {
    name: "pcscf_unregister",
    module: "ims_registrar_pcscf",
    summary: "P-CSCF: marks a UE's contact as de-registering after it stopped answering keepalives.",
    details:
      "Called in `event_route[uac:reply]` when ten NAT keepalive OPTIONS in a row to the UE failed (WITH_NATPING). The contact is found by URI (with the `alias` parameter rebuilt from the keepalive's target), received host and port, and set to DEREG_PENDING_PUBLISH: it no longer counts as registered and usrloc removes it, firing the Rx and IPsec clean-up callbacks. EasyIMS first calls `ipsec_destroy_by_contact()` with the same arguments. Nothing is sent to the S-CSCF (no reg-event PUBLISH: `publish_reginfo` is off).",
    params: [
      { name: "domain", doc: "`pcscf_location`.", as: "usrloc" },
      { name: "uri", doc: "`$uac_req(ruri);alias=<host>~<port>~<proto>`." },
      { name: "received_host", doc: "`$(uac_req(ouri){uri.host})`." },
      { name: "received_port", doc: "`$(uac_req(ouri){uri.port})`." },
    ],
    returns: "1 contact updated; -1 not found or bad URI.",
    docUrl: DOC + "ims_registrar_pcscf.html",
  },
  {
    name: "reginfo_handle_notify",
    module: "ims_registrar_pcscf",
    summary: "P-CSCF: applies a reg-event NOTIFY from the S-CSCF (reginfo+xml) to its contacts.",
    details:
      "Parses the reginfo document and, for each registration/contact, updates or (state terminated) deletes the P-CSCF contact, after `delete_delay`. A NOTIFY without body is accepted as is. `route[NOTIFY]` answers 200 on success and 500 otherwise.\n\n" +
      "It only works when the P-CSCF subscribed: with `subscribe_to_reginfo` 0, as EasyIMS runs it (WITH_REGINFO undefined), the module logs that it never subscribed and returns -1, so a reg NOTIFY to the P-CSCF gets 500.",
    params: [{ name: "domain", doc: "`pcscf_location`.", as: "usrloc" }],
    returns: "1 processed; -1 not subscribed, bad body or error.",
    ims: "P-CSCF subscription to the reg event, TS 24.229 5.2.3.",
    docUrl: DOC + "ims_registrar_pcscf.html",
  },

  /* ---------------------------------------------------------------- */
  /* ims_ipsec_pcscf (P-CSCF): Gm IPsec security associations          */
  /* ---------------------------------------------------------------- */
  {
    name: "ipsec_create",
    module: "ims_ipsec_pcscf",
    summary:
      "P-CSCF: on the 401 to a REGISTER, installs the IPsec security associations with the UE and adds Security-Server to the 401.",
    details:
      "Called in `onreply_route[REGISTER_reply]` for a 401 when the REGISTER had a Security-Client header. The module takes the UE's offer (SPIs, ports, algorithms) from the REGISTER or from what `pcscf_save_pending()` stored, CK and IK from the 401's WWW-Authenticate (`ck=`/`ik=`), allocates the P-CSCF's SPI pair and protected ports (`IPSEC_CLIENT_PORT`/`IPSEC_SERVER_PORT`) and installs, through netlink, the xfrm SAs and policies for both directions: UE client port to P-CSCF server port, and P-CSCF client port to UE server port. It then adds `Supported: sec-agree` and `Security-Server` (the P-CSCF's SPIs, ports and chosen algorithms; EasyIMS prefers encryption `null`, integrity only) to the 401, and subscribes to the contact's expiry to remove the tunnel later.\n\n" +
      "EasyIMS's upstream-master build keeps the tunnel the UE is registered over until the UE has registered over the new one (re-authentication), reuses an offer the UE already registered over, and with flag 1 (IPSEC_DELETE_UNUSED_TUNNELS) first removes SAs and policies no stored contact owns.",
    params: [
      { name: "domain", doc: "`pcscf_location`.", as: "usrloc" },
      { name: "flags", doc: "`IPSEC_DELETE_UNUSED_TUNNELS` (1): delete unused tunnels before creating the new one." },
    ],
    returns: "1 created; -1 failed (no contact, no security parameters, no CK/IK, xfrm error, SPIs used up). EasyIMS then answers 503 Service Unavailable (Create ipsec failed).",
    ims: "Security association set-up, TS 33.203 7.1 and 7.2; sec-agree, RFC 3329; TS 24.229 5.2.2.2.",
    pitfalls:
      "It needs `ck`/`ik` in the 401, so the script strips them from WWW-Authenticate only after this call. The SAs live in the kernel: `ip xfrm state` shows them.",
    docUrl: DOC + "ims_ipsec_pcscf.html",
  },
  {
    name: "ipsec_forward",
    module: "ims_ipsec_pcscf",
    summary: "P-CSCF: sends this request or reply to the UE over its IPsec tunnel (protected ports and socket).",
    details:
      "Finds the UE's contact and picks the tunnel: a reply goes over the tunnel its request came in on, a request over the tunnel the UE is registered over (or is registering over). It then sets `$du` to the UE's protected port and forces the P-CSCF's matching protected socket as the send socket. For a 200 OK to REGISTER it also adds `Supported: sec-agree` and `Require: sec-agree`.\n\n" +
      "EasyIMS calls it only for IPsec clients (the `ipsec_clients` htable holds the UE's IP): in `onreply_route[REGISTER_reply]` on 200 OK, in the MO reply routes, and for MT requests (`route[MT]`, `route[MT_indialog]`).\n\n" +
      "IPSEC_FORWARD_FLAGS is 897 = 1 (force the send socket for requests) + 128 (set a full destination URI with `;transport=tcp/tls` for TCP/TLS) + 256 (use the Via for replies and the next hop's protocol for requests) + 512 (try TCP when no UDP protected socket exists). For UDP a reply goes from the P-CSCF client port to the UE's port in the Via (or its server port); a TCP reply goes back over the ports the request used; a request goes from the P-CSCF client port to the UE server port.",
    params: [
      { name: "domain", doc: "`pcscf_location`.", as: "usrloc" },
      { name: "flags", doc: "`IPSEC_FORWARD_FLAGS` (897) everywhere. Ubuntu's module read this parameter through a char pointer, so it got 0xffffff81; EasyIMS's build (patch 0009) passes the whole value, 0x381." },
    ],
    returns: "1 destination set; -1 contact or tunnel not found, no socket, or no usable Contact in the reply.",
    ims: "Protected messages over the Gm SAs, TS 33.203 7.1; TS 24.229 5.2.2.2.",
    pitfalls:
      "The module wrapper reads only the lowest byte of the flags value, sign-extended (`(int)(*char)`). 897's low byte 0x81 happens to yield every intended bit; a flags value with a zero low byte would reach the module as 0.\n\n" +
      "Bit 1024 is not defined by the ims_ipsec_pcscf EasyIMS builds (pcscf.cfg.tmpl: stock modules ignore it), and it is outside the byte the wrapper reads: the Security-Verify addition the mt.cfg comment describes does not happen in this build.\n\n" +
      "A reply with no Contact the module can use fails, and the reply would never reach the UE; `onreply_route[MO_reply]` replaces the Contact before calling it for that reason.",
    docUrl: DOC + "ims_ipsec_pcscf.html",
  },
  {
    name: "ipsec_destroy_by_contact",
    module: "ims_ipsec_pcscf",
    summary: "P-CSCF: removes the IPsec tunnels (SAs and policies) of the contact given by URI, host and port.",
    details:
      "Called in `event_route[uac:reply]` (WITH_IPSEC) when a UE failed ten keepalives in a row, just before `pcscf_unregister()`. Both the registered and any offered tunnel of the contact are deleted from the kernel and their SPIs released.",
    params: [
      { name: "domain", doc: "`pcscf_location`.", as: "usrloc" },
      { name: "uri", doc: "`$uac_req(ruri);alias=...`: the contact URI." },
      { name: "received_host", doc: "The UE's address from the keepalive's target URI." },
      { name: "received_port", doc: "The UE's port from the keepalive's target URI." },
    ],
    returns: "1 removed; -1 contact or security parameters not found.",
    docUrl: DOC + "ims_ipsec_pcscf.html",
  },

  /* ---------------------------------------------------------------- */
  /* ims_qos (P-CSCF): Rx towards the PCRF                             */
  /* ---------------------------------------------------------------- */
  {
    name: "Rx_AAR",
    module: "ims_qos",
    summary:
      "P-CSCF: on a 180/183/200 with SDP, sends an Rx AA-Request to the PCRF so it authorises the media of the call and sets up the dedicated bearer; resumes in the named route with the answer.",
    details:
      "Allowed only in reply routes, and only for replies to INVITE, UPDATE or PRACK with an SDP offer and answer (an UPDATE without SDP is a session refresh) on a transaction that has not sent a final reply. The first AAR for the dialog and direction creates a new Rx session (Media-Component-Descriptions from the SDP offer/answer, Subscription-Id from P-Asserted-Identity, P-Called-Party-ID or the dialog's request URI, Framed-IP-Address of the UE from its SDP) and stores its Session-Id in the dialog; later ones update it. A repeated 183 for an existing session is ignored (returns 1).\n\n" +
      "The reply's transaction is suspended and the AAR sent through cdp to the PCRF (`rx_dest_realm`/`rx_forced_peer`). The AAA callback sets `$avp(s:aar_return_code)` (1 for Result-Code 2xxx) and continues in the named route; on success it registers dialog callbacks that send the Rx STR when the call ends.\n\n" +
      "EasyIMS: `MO_reply` uses direction `orig`, `MT_reply` `term`, and the in-dialog reply routes do the same for re-INVITE/UPDATE. A per-dialog lock flag makes sure a retransmitted 183 does not send a second AAR. When the AAR cannot be sent or is refused and WITH_N5 is on, the leg falls back to N5 (`*_N5_CALL_PCF_POLICY_AUTH`), since a 5G/NR UE has no PCRF session; without N5 the call is ended with `dlg_terminate()`.",
    params: [
      { name: "route", doc: "`MO_aar_reply`, `MT_aar_reply`, `MO_indialog_aar_reply` or `MT_indialog_aar_reply`.", as: "route" },
      { name: "direction", doc: "`\"orig\"` (the UE is the caller) or `\"term\"` (the UE is called).", values: {"orig":"the UE behind this P-CSCF is the caller (mobile-originating call): the media described is the UE's own.","term":"the UE behind this P-CSCF is the called party (mobile-terminating call)."} },
      { name: "subscription_id", doc: "`\"\"`: use the default identity rules.", values: {"":"empty: no explicit subscription id; ims_qos derives the subscriber identity itself."} },
      { name: "subscription_id_type", doc: "`-1`: use the default (E.164 for `tel:`, SIP URI otherwise).", values: {"-1":"no explicit subscription-id type; ims_qos picks the default (E.164 for tel: URIs, SIP URI otherwise)."} },
    ],
    returns:
      "0 when the AAR is out (the script stops here and the reply continues in the AAR route). 1 nothing to do (repeated 183). -1/-2 not sent. The script writes `Rx_AAR(...) == 0`: in the comparison a negative result also reads as 0, so the body runs exactly when the AAR could not be sent.",
    ims: "Initial provisioning / modification of session information, TS 29.214 4.4.1 and 4.4.2; P-CSCF QoS for the UE-originating and terminating cases, TS 24.229 5.2.7.2 / 5.2.7.3.",
    pitfalls: "No dialog, no Rx: the module needs the ims_dialog dialog of the call. Only the first SDP session's address is used for the UE side.",
    docUrl: DOC + "ims_qos.html",
  },
  {
    name: "Rx_AAR_Register",
    module: "ims_qos",
    summary:
      "P-CSCF: on a REGISTER, sends an Rx AA-Request that asks the PCRF to report on the UE's IMS signalling bearer (AF signalling flow), asynchronously.",
    details:
      "Called in `route[REGISTER]` after `pcscf_save_pending()`, when WITH_RX is on, the REGISTER is not a de-registration (`$expires(min) != 0`) and, with WITH_N5 also on, the UE is not on NR. For each Contact the pending P-CSCF contact is looked up; a new Rx session is created per contact (or the existing one reused for a re-registration, its lifetime refreshed) and an AAR sent with an AF-signalling Media-Component (Flow-Usage AF_SIGNALLING, the UE's address from the received IP or Via, `af_signaling_ip` for the P-CSCF) and Specific-Actions such as INDICATION_OF_LOSS_OF_BEARER, INDICATION_OF_RELEASE_OF_BEARER and IP-CAN_CHANGE.\n\n" +
      "The callback stores the Rx Session-Id on the contact, sets it to REG_PENDING_AAR and registers usrloc callbacks so the Rx session is ended (STR) when the contact expires or is deleted. It sets `$avp(s:aar_return_code)` and continues in `route[REG_AAR_REPLY]`.\n\n" +
      "EasyIMS does not let Rx failures block registration: -1/-2 and a failed AAA (e.g. the PCRF's IP-CAN_SESSION_NOT_AVAILABLE for a client with no Gx session) all continue with `route[REGISTER_CONTINUE]`.",
    params: [
      { name: "route", doc: "`REG_AAR_REPLY`.", as: "route" },
      { name: "domain", doc: "`pcscf_location`.", as: "usrloc" },
    ],
    returns:
      "0 the AAR(s) are out (the script stops; `REG_AAR_REPLY` continues). 1 no AAR was needed (e.g. de-registration). -1/-2 not sent (no pending contact, no PCRF peer...). `$avp(s:aar_return_code)`: 1 success, -1 refused, -2 error.",
    ims: "Provisioning of AF signalling flow information, TS 29.214 4.4.5A.",
    docUrl: DOC + "ims_qos.html",
  },

  /* ---------------------------------------------------------------- */
  /* ims_dialog (P-CSCF and S-CSCF)                                    */
  /* ---------------------------------------------------------------- */
  {
    name: "set_dlg_profile",
    module: "ims_dialog",
    summary: "Adds the call's dialog to a named dialog profile (optionally with a value), so later messages can tell which side of the call they belong to.",
    details:
      "Before the dialog exists (initial INVITE in the request route) the profile is kept pending and attached when ims_dialog creates the dialog (`dlg_flag` FLT_DIALOG); afterwards it is linked directly. Profiles are declared by `profiles_no_value` / `profiles_with_value`.",
    params: [
      { name: "profile", doc: "The profile name.", as: "profile" },
      { name: "value", doc: "Optional value (P-CSCF `caller`/`callee`: the user part)." },
    ],
    returns: "1 added; -1 error (no dialog outside a request route, bad value).",
    overloads: {
      pcscf:
        "`orig` in `route[MO]` and `term` in `route[MT]` (no value). In `route/rtp.cfg` (NATMANAGE): `caller` with `$fU` on the initial request from the MO side and `callee` with `$tU` on the initial reply on the MT side; `as` with `$fU` when the PSTN gateway (an AS, no `g.3gpp` Contact) answers an MO call; `is_in_profile()` then tells in-dialog messages from the caller and the callee apart for the contact alias and the N5 flow directions.",
      scscf: "`orig` in `route[orig]` and `term` in `route[term]`; the request route uses `is_in_profile()` with them to send subsequent requests to `orig_subsequent` / `term_subsequent`.",
    },
    docUrl: DOC + "ims_dialog.html",
  },
  {
    name: "is_in_profile",
    module: "ims_dialog",
    summary: "Is the dialog this message belongs to in the given profile (with the given value)?",
    details: "Finds the message's dialog and checks its profile links. Read-only.",
    params: [
      { name: "profile", doc: "Profile name.", as: "profile" },
      { name: "value", doc: "Optional value to match (P-CSCF: `$fU` or `$tU`)." },
    ],
    returns: "1 in the profile; -1 not, or no dialog for this message.",
    overloads: {
      pcscf:
        "`caller`/`callee` with `$fU`/`$tU` in rtp.cfg (which side sent an in-dialog message) and in the MO/MT N5 routes (which way the media flow descriptions point).",
      scscf: "`orig` / `term` (no value) together with the `mo`/`mt` Route user to classify subsequent requests.",
    },
    pitfalls:
      "The P-CSCF's `as` profile is declared but never set, so `!is_in_profile(\"as\", \"$fU\")` in mo.cfg is always true.",
    docUrl: DOC + "ims_dialog.html",
  },
  {
    name: "dlg_get",
    module: "ims_dialog",
    summary: "Finds a dialog by Call-ID, From tag and To tag and makes it the current dialog for the rest of this route.",
    details:
      "Used where the message being handled is not part of the dialog: in the Rx AAR reply routes (with the IDs ims_qos saved in `$avp(CALLID_CUSTOM_AVP)`, `$avp(FTAG_CUSTOM_AVP)`, `$avp(TTAG_CUSTOM_AVP)`) before `dlg_terminate()`, and in `route[N5_END_CALL]` (a PCF termination notification) before reading `$dlg(h_entry)`/`$dlg(h_id)` for the `dlg2.end_dlg` RPC.",
    params: [
      { name: "callid", doc: "Call-ID." },
      { name: "ftag", doc: "From tag." },
      { name: "ttag", doc: "To tag." },
    ],
    returns: "1 found (current dialog set); -1 not found or an empty argument.",
    docUrl: DOC + "ims_dialog.html",
  },
  {
    name: "dlg_terminate",
    module: "ims_dialog",
    summary: "Ends the current dialog: BYE to both sides when it is confirmed, or 488 to the caller (and CANCEL to the callee) while it is being set up.",
    details:
      "With `\"all\"` on a confirmed dialog the module sends BYE to caller and callee. On an early dialog only `\"all\"` is allowed: it answers the INVITE transaction with 488 and the reason text, and tm cancels the pending branches.\n\n" +
      "EasyIMS calls it in the Rx AAR reply routes (`MO_aar_reply`, `MT_aar_reply` and the in-dialog ones) when the PCRF refused QoS and N5 is not compiled in: reason \"Sorry no QoS available\". With WITH_N5 those routes fall back to N5 instead, and an N5 failure lets the call proceed without a dedicated bearer.",
    params: [
      { name: "side", doc: "`\"all\"` (also `caller` or `callee` for a confirmed dialog).", values: {"all":"end the call towards both parties: the P-CSCF sends a BYE to the caller and to the callee."} },
      { name: "reason", doc: "Reason text, used as the 488 reason phrase." },
    ],
    returns: "1 done; -1 no current dialog, one side of an early dialog requested, or sending failed.",
    ims: "Release of a session by the P-CSCF when QoS is lost, TS 24.229 5.2.8.1.2.",
    docUrl: DOC + "ims_dialog.html",
  },
  {
    name: "dlg_set_timeout",
    module: "ims_dialog",
    summary: "S-CSCF: caps how long the current call may last: when the time is up, ims_dialog ends it with a BYE both ways.",
    details:
      "EasyIMS's addition to ims_dialog (packaging/kamailio, patch 0027). Route RO_FAILED calls it with RO_CAP_SECS when a call goes on uncharged because the charging system can't be reached (failure policy continue). In that route, which an INVITE resumes in after `Ro_CCR()`, the dialog exists but isn't confirmed yet: the time then counts from the 200 OK. On a confirmed call it counts from now.\n\n" +
      "It is a hard limit: ims_dialog normally restarts a dialog's timer on every in-dialog request (an inactivity timeout), so a session refresh would push the end out; a capped dialog's timer never goes past the cap. The BYEs carry `Reason: dialog_timeout`. A 200 OK that is never ACKed gets no BYE.",
    params: [{ name: "seconds", doc: "How long the call may last, in seconds (an integer or a variable).", as: "s" }],
    returns: "1 set; -1 no dialog for this message, or the value is not positive. The script logs an error and lets the call go on uncapped.",
    pitfalls:
      "It applies to the newest dialog with the message's Call-ID and tags when there is no current one: with `detect_spirals` 0 each pass of a call through the S-CSCF has its own dialog, and the pass being resumed is the newest.",
  },

  /* ---------------------------------------------------------------- */
  /* siputils: P-Charging-Vector                                       */
  /* ---------------------------------------------------------------- */
  {
    name: "sip_p_charging_vector",
    module: "siputils",
    summary: "P-CSCF: adds a P-Charging-Vector with a new ICID to a request from the UE that has none.",
    details:
      "Flag `g` generates a header only when the message does not already carry one: `icid-value` unique per request and `icid-generated-at` the address of the interface the request is sent from (filled in at send time). `r` would remove it and `f` force a new one. The ICID correlates charging records of all IMS nodes for the session.\n\n" +
      "EasyIMS calls it in `route[MO]` for every originating request except INVITE, and at the end of the request route for MO INVITEs, after their last `msg_apply_changes()` (an earlier call would leave `icid-generated-at` empty because no send socket was known yet).",
    params: [{ name: "flags", doc: "`\"g\"`: generate if absent.", values: {"g":"generate: add a P-Charging-Vector with a new icid-value when the request has none (an existing one is kept)."} }],
    returns: "3 generated; 1 nothing done (a vector was already present); 4 deleted, 5 replaced; negative on error.",
    ims: "P-Charging-Vector, RFC 7315; TS 24.229 7.2A.5; the P-CSCF generates the ICID for UE-originated requests.",
    docUrl: DOC + "siputils.html#siputils.f.sip_p_charging_vector",
  },

  /* ---------------------------------------------------------------- */
  /* N5 towards the PCF (http_client, jansson)                         */
  /* ---------------------------------------------------------------- */
  {
    name: "http_client_request_v2pk",
    module: "http_client",
    summary:
      "P-CSCF: sends one HTTP/2 request (prior knowledge, cleartext) and waits for the answer: EasyIMS's N5 Npcf_PolicyAuthorization calls to the PCF through the SCP.",
    details:
      "libcurl with CURL_HTTP_VERSION_2_PRIOR_KNOWLEDGE: HTTP/2 straight away on plain TCP, as SBI peers require (an HTTP/1.1 request is rejected by the SCP). The call blocks this SIP worker until the answer or a timeout (`connection_timeout` 2 s); the response body goes into the result variable and, because `response_headers` is 1, the response headers are readable as `$httprhdr(...)` (EasyIMS reads Location to learn the app-session ID).\n\n" +
      "EasyIMS uses it for: POST `.../npcf-policyauthorization/v1/app-sessions` (create, 201 + Location) for a call's media (`MO_/MT_N5_CALL_PCF_POLICY_AUTH`) and for a registered NR UE's signalling (`N5_REG_SIGNALLING`); PATCH `.../app-sessions/{id}` (update, 200) on renegotiation, falling back to POST when the PCF lost the session; POST `.../app-sessions/{id}/delete` (delete) at call end or de-registration. URLs go to the SCP (`SCP_BIND_IP:SCP_BIND_PORT`) with 3gpp-sbi-discovery-* headers naming the PCF; the body sets `notifUri` to the P-CSCF's own nghttp2 listener. Every request and answer is also copied to the SIP trace (`N5_TRACE_REQ`/`N5_TRACE_RSP`).",
    params: [
      { name: "method", doc: "`POST` or `PATCH` (`$var(n5_method)`)." },
      { name: "url", doc: "`$var(n5_url)`." },
      { name: "body", doc: "The JSON body, or `\"\"`." },
      { name: "headers", doc: "`$var(headers)`: CRLF-separated; must include Content-Type, which the function never adds." },
      { name: "result", doc: "`$var(result)`: receives the response body." },
    ],
    returns:
      "The HTTP status (`$rc`), e.g. 200, 201, 204, 404. On a transport failure the libcurl error number instead (7 could not connect, 28 timed out), -1 if nothing at all came back. EasyIMS copies `$rc` to `$var(n5_rc)` and switches on the exact status.",
    ims: "Npcf_PolicyAuthorization Create / Update / Delete, TS 29.514 4.2.2 / 4.2.3 / 4.2.4; indirect communication via the SCP, TS 29.500 6.10.",
    pitfalls:
      "libcurl errors are positive numbers too, so `if (http_client_request_v2pk(...))` is true even when the PCF was never reached: test the status. The worker is blocked for the whole HTTP exchange.",
    docUrl: DOC + "http_client.html#http_client.f.http_client_request_v2pk",
  },
  {
    name: "jansson_append",
    module: "jansson",
    summary: "P-CSCF: validates the hand-written N5 JSON body and stores it compacted in the result variable.",
    details:
      "With type `obj` and an empty path the value is parsed as a JSON object and merged into the object already in the result variable (an unset variable counts as `{}`); the result is written back as compact JSON. EasyIMS builds the AppSessionContext (`ascReqData` with afAppId, dnn, medComponents, notifUri, gpsi, ueIpv4...) as a multi-line string in `$var(ue_policy_authorization_body)` and uses this call to turn it into the single-line body sent by `http_client_request_v2pk()`.",
    params: [
      { name: "type", doc: "`\"obj\"`.", values: {"obj":"the value is a JSON object, merged into the target."} },
      { name: "path", doc: "`\"\"`: merge at the top level.", values: {"":"an empty path: merge at the top level of the document."} },
      { name: "value", doc: "`$var(ue_policy_authorization_body)`." },
      { name: "result", doc: "`$var(ue_policy_authorization_json_body)`.", as: "pvname" },
    ],
    returns: "1 done; -1 the value or the variable's old content is not valid JSON (the result is left unchanged).",
    pitfalls:
      "It merges rather than replaces. `$var` keeps its value between messages in the same worker; this works because the body has a single top-level key (`ascReqData`), which the merge overwrites.",
    docUrl: DOC + "jansson.html#jansson.f.jansson_append",
  },
  {
    name: "jansson_get",
    module: "jansson",
    summary: "P-CSCF: reads one field from a PCF notification's JSON body.",
    details:
      "Used in `event_route[nghttp2:request]`, the P-CSCF's listener for N5 notifications from the PCF: `resUri` (terminate) or `evSubsUri` (notify) to find the app-session ID, `termCause` for the log, `evNotifs[i].event` for each event, and `ratType` for ACCESS_TYPE_CHANGE. The path supports dots and `[n]` array indexes.",
    params: [
      { name: "path", doc: "Field or path, e.g. `evNotifs[$var(n5n_i)].event`.", as: "json" },
      { name: "src", doc: "`$var(n5n_body)`: the notification body." },
      { name: "dst", doc: "The variable that receives the value.", as: "pvname" },
    ],
    returns: "1 found (the value is stored); -1 the body is not JSON or the path does not exist (the variable is left unchanged, so EasyIMS resets it first).",
    ims: "Npcf_PolicyAuthorization_Notify (event and termination notifications), TS 29.514 4.2.5.2 / 4.2.5.3.",
    docUrl: DOC + "jansson.html#jansson.f.jansson_get",
  },
];
