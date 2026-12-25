// Route blocks of the I-CSCF script
// (internal/ims/templates/kamailio_icscf/kamailio_icscf.cfg.tmpl).
// The I-CSCF is the entry point of the home network: it asks the HSS (pyHSS,
// Cx over Diameter) which S-CSCF serves a user and forwards the request there.
import type { RouteDoc } from "./types.ts";

export const icscfRoutes: RouteDoc[] = [
  {
    component: "icscf",
    kind: "request_route",
    name: "",
    title: "Main request route (every SIP request)",
    purpose:
      "Runs for every SIP request the I-CSCF receives. It sorts the request into a CANCEL, an in-dialog request, a REGISTER, a reg-event NOTIFY or an initial request, and hands it to the block for that case. " +
      "Requests reach the I-CSCF from three places: REGISTERs from the P-CSCF, initial requests from the S-CSCF (the originating side forwards every call here for the terminating HSS lookup), and calls into the IMS from the PSTN gateway (Asterisk uses the I-CSCF as its outbound proxy).",
    steps:
      "1. `route(REQINIT)`: overload, Max-Forwards, sanity, shutdown, OPTIONS and retransmission checks.\n" +
      "2. **CANCEL**: relayed with `t_relay()` when `t_check_trans()` finds its INVITE transaction, otherwise answered 481. EasyIMS change: an orphaned CANCEL routed as an initial request used to loop between the I- and S-CSCF until Max-Forwards ran out.\n" +
      "3. **In-dialog request** (`has_totag()`): `loose_route()` pops the I-CSCF's own Route entry and sets the next hop, then `t_relay()`; on failure `sl_reply_error()`. This happens for requests that carry a Route, in practice calls from the PSTN gateway (Asterisk's outbound proxy is the I-CSCF: PRACK, UPDATE, BYE). UE-to-UE calls never pass the I-CSCF in-dialog.\n" +
      "   EasyIMS change, the loop guard: an in-dialog request with no Route for the I-CSCF (`loose_route()` false) is not processed as an initial request. An ACK is relayed only when `t_check_trans()` finds its INVITE transaction (an ACK to a non-2xx), otherwise dropped; anything else gets **481 Call/Transaction Does Not Exist**. " +
      "Before, such a request (a reg-event re-SUBSCRIBE sent to the subscribed IMPU's domain, i.e. this I-CSCF) went through the LIR and, once the IMPU was de-registered, the I-CSCF relayed it to itself until Max-Forwards ran out (483 after 70 hops).\n" +
      "4. **REGISTER**: `route(register)` (UAR to the HSS, then forward to the S-CSCF).\n" +
      "5. **NOTIFY for the reg event** (`search()` finds `Event: reg`): relayed with `t_relay()`. A reg-event NOTIFY inside its subscription dialog has a To tag and already took step 3, so this only catches one without.\n" +
      "6. **INVITE, SUBSCRIBE, MESSAGE, INFO, PUBLISH**: `route(initial_request)` (LIR to the HSS, then forward to the serving S-CSCF).\n" +
      "7. Anything else: 406 \"Initial Request Method not allowed at the I-CSCF\" with an `Allow` header.",
    ims:
      "I-CSCF role per TS 24.229 §5.3: registration (UAR, §5.3.1) and initial requests (LIR, §5.3.2). Cx procedures in TS 29.228/29.229.",
    related: ["REQINIT", "register", "initial_request"],
  },
  {
    component: "icscf",
    kind: "route",
    name: "REQINIT",
    title: "Per-request sanity checks",
    purpose:
      "First block of every request. It refuses or drops requests that should not be processed and absorbs retransmissions, so the rest of the script only sees new, well-formed requests.",
    steps:
      "1. Shared-memory check: `$var(used) = 100 - free / (total / 100)`, the percentage of shared memory in use, and 503 \"Server overloaded\" above 95. EasyIMS change: the script used to compute `1 - free/total`, which integer division makes 1 (or 0), so the guard never fired.\n" +
      "2. Script-mode SIP capture (`setflag(FLT_CAPTURE)` + `sip_trace_mode(\"t\")`) is compiled out (`CAPTURE_SCRIPT_MODE` is not defined); siptrace `trace_mode` 1 already mirrors every message to the HEP collector.\n" +
      "3. `mf_process_maxfwd_header(\"10\")`: 483 \"Too Many Hops\" when Max-Forwards is exhausted (a missing header is set to 10).\n" +
      "4. `sanity_check(\"1511\", \"7\")`: RFC 3261 checks on the R-URI, required headers, CSeq, Content-Length and Expires, plus URI parsing of R-URI, From and To. Via and Proxy-Require checks are left out (IMS phones send `Proxy-Require: sec-agree`). Malformed requests are logged and dropped.\n" +
      "5. Shutdown mode (`system.shutdownmode` > 0): new requests get 503.\n" +
      "6. OPTIONS addressed to the I-CSCF itself: `options_reply()` (200 OK keepalive).\n" +
      "7. `t_lookup_request()`: a retransmission of a request already in a transaction is dropped here.\n" +
      "8. INVITE only: an immediate 100 Trying (RFC 4320 forbids it for non-INVITE over UDP).",
    related: [""],
  },
  {
    component: "icscf",
    kind: "route",
    name: "XMLRPC",
    title: "XML-RPC over HTTP (not used)",
    purpose:
      "Upstream block that answers XML-RPC management requests over HTTP with `dispatch_rpc()`, optionally limited to whitelisted source addresses, and refuses everything else with 403.\n\n" +
      "Compiled only with `WITH_XMLRPC`, which EasyIMS does not define, and nothing calls it. EasyIMS manages Kamailio over the `ctl`/`jsonrpcs` RPC socket instead.",
    related: ["xhttp:request"],
  },
  {
    component: "icscf",
    kind: "route",
    name: "register",
    title: "REGISTER: find the S-CSCF (UAR)",
    purpose:
      "Handles a REGISTER coming from the P-CSCF. The I-CSCF either reuses the S-CSCF list it already holds for this Call-ID or asks the HSS with a Cx User-Authorization-Request, then forwards the REGISTER to the chosen S-CSCF. The block always ends with `exit`.",
    steps:
      "1. `t_set_fr(5000, 5000)`: the S-CSCF must answer within 5 s, so a dead S-CSCF fails over quickly.\n" +
      "2. `I_scscf_select(\"0\")` succeeds when a list stored for this Call-ID already exists (kept after a 401, see `register_reply`). The R-URI is rewritten to the S-CSCF, `t_on_reply(register_reply)` and `t_on_failure(register_failure)` are armed and the REGISTER is relayed; a relay error gives 500.\n" +
      "3. No list: `I_scscf_drop()` frees the failed lookup, then `I_perform_user_authorization_request(\"REG_UAR_REPLY\", \"0\")` sends an asynchronous UAR to pyHSS (type 0 = registration/de-registration, no capabilities query). The transaction is suspended and resumes in `route[REG_UAR_REPLY]` when the UAA arrives. If the UAR cannot be sent, 500 \"Error in Request\".",
    ims:
      "TS 24.229 §5.3.1.2 and TS 29.228 §6.1.1 (User-Authorization-Request). The UAA's Server-Name or Server-Capabilities give the S-CSCF.",
    related: ["REG_UAR_REPLY", "register_reply", "register_failure", "uar_term_user_unknown"],
  },
  {
    component: "icscf",
    kind: "route",
    name: "REG_UAR_REPLY",
    title: "UAA received: forward the REGISTER",
    purpose:
      "Resumed by ims_icscf when the HSS answers the UAR. The result is in `$avp(s:uaa_return_code)`; the S-CSCF list from the UAA is stored under the Call-ID.",
    steps:
      "1. **1 (success)**: `I_scscf_select(\"0\")` takes the first S-CSCF, `register_failure` and `register_reply` are armed and the REGISTER is relayed. Select failure: drop the list and answer 500 \"Server error on SCSCF Select (UAR)\". Relay failure: 500.\n" +
      "2. **-1 (failure)**: the module has already answered (for example 403 \"Forbidden - HSS User Unknown\", 403 for identities that don't match or roaming not allowed, 500 \"Forbidden - HSS Unable to comply\"). Only logged.\n" +
      "3. **-2 (error)**: 500 \"UAR failed\".\n" +
      "4. Anything else: 500 \"Unknown response code from UAR\".",
    ims:
      "UAA results per TS 29.229 §6.2: 2001 DIAMETER_FIRST_REGISTRATION, 2002 SUBSEQUENT_REGISTRATION and 2003 SERVER_SELECTION are success; 5001 ERROR_USER_UNKNOWN, 5002 IDENTITIES_DONT_MATCH, 5004 ROAMING_NOT_ALLOWED are refusals.",
    related: ["register", "register_reply", "register_failure"],
  },
  {
    component: "icscf",
    kind: "onreply_route",
    name: "register_reply",
    title: "Replies to a forwarded REGISTER",
    purpose:
      "Runs for each reply the S-CSCF sends to a REGISTER. It decides whether to keep the S-CSCF list stored for this Call-ID.",
    steps:
      "1. Provisional replies are ignored. EasyIMS change: a 100 Trying used to drop the list that `register_failure` needs to try the next S-CSCF.\n" +
      "2. A final reply other than 408 or 480: the list is dropped with `I_scscf_drop()`, except for 401. On a 401 the list is kept, so the UE's second REGISTER (with the AKA response, same Call-ID) goes to the same S-CSCF without another UAR.\n" +
      "3. 408 and 480 keep the list for the failover in `register_failure`.",
    related: ["register", "REG_UAR_REPLY", "register_failure"],
  },
  {
    component: "icscf",
    kind: "failure_route",
    name: "register_failure",
    title: "REGISTER failed: try the next S-CSCF",
    purpose:
      "Runs when the forwarded REGISTER ends with a negative final reply or times out.",
    steps:
      "1. Timeout (`t_branch_timeout()`) or a 5xx/6xx: `I_scscf_select(\"1\")` appends a branch to the next S-CSCF in the list, re-arms `register_reply`/`register_failure` and relays. EasyIMS runs one S-CSCF, so there is normally no next entry and the UE gets 500 \"Server error on UAR select next S-CSCF\".\n" +
      "2. Any other failure (4xx): the list is dropped, except for 401, whose list is kept for the authenticated REGISTER. The S-CSCF's reply goes back to the P-CSCF.",
    ims: "S-CSCF re-selection on failure: TS 24.229 §5.3.1.3.",
    related: ["register", "register_reply"],
  },
  {
    component: "icscf",
    kind: "route",
    name: "initial_request",
    title: "Initial request: ask the HSS where the callee is (LIR)",
    purpose:
      "Entry for INVITE, SUBSCRIBE, MESSAGE, INFO and PUBLISH outside a dialog. It sends an asynchronous Cx Location-Info-Request for the R-URI's public identity to pyHSS and suspends the transaction; the answer resumes `route[LIR_REPLY]`.\n\n" +
      "In EasyIMS these requests come from the S-CSCF (originating side: every call and message is forwarded here for the terminating lookup) and from the PSTN gateway (inbound DIDs are sent to `sip:<msisdn>@<domain>` through the I-CSCF).",
    steps:
      "1. `I_perform_location_information_request(\"LIR_REPLY\", \"0\")`: LIR with the R-URI's public identity (the asserted identity only when the topmost Route carries an `orig` parameter, which does not happen here).\n" +
      "2. The module handles the LIA's errors itself and answers the request (see LIR_REPLY); on success it stores the S-CSCF list under the Call-ID.",
    ims: "TS 24.229 §5.3.2.1; TS 29.228 §6.1.4 (Location-Info-Request).",
    related: ["LIR_REPLY", "lir_term_user_unknown"],
  },
  {
    component: "icscf",
    kind: "route",
    name: "LIR_REPLY",
    title: "LIA received: forward to the serving S-CSCF",
    purpose:
      "Resumed by ims_icscf when the HSS answers the LIR; the result is in `$avp(lia_return_code)`. On success the request goes to the S-CSCF the HSS named (the same S-CSCF, which then runs its terminating logic).",
    steps:
      "1. **1 (success)**: `I_scscf_select(\"0\")` adds a Route to the S-CSCF and sets the destination; `initial_request_reply` and `initial_request_failure` are armed and the request is relayed. No S-CSCF to select: 500 \"Server error on LIR select S-CSCF\". Relay error: 500.\n" +
      "2. **0 or -1**: the module has already replied, so the script only logs. The replies it sends: **604 \"Does not exist anywhere - HSS User Unknown\"** for DIAMETER_ERROR_USER_UNKNOWN (5001), 480 for IDENTITY_NOT_REGISTERED (5003), 500 \"Forbidden - HSS Unable to comply\", 403 for an unknown result code, 600 for an empty S-CSCF list. The 604 is what the S-CSCF's `failure_route[ONNET_failure]` recognises to break out to the PSTN gateway.\n" +
      "3. Anything else: 500 \"Server error on LIR\".",
    ims:
      "LIA results per TS 29.229: 2001 with Server-Name, or 2003 DIAMETER_UNREGISTERED_SERVICE (the user has services while unregistered), are both treated as success. 5001 ERROR_USER_UNKNOWN means the identity is not provisioned in the HSS.",
    related: ["initial_request", "initial_request_reply", "initial_request_failure", "lir_term_user_unknown"],
  },
  {
    component: "icscf",
    kind: "onreply_route",
    name: "initial_request_reply",
    title: "Replies to a forwarded initial request",
    purpose:
      "Runs for each reply from the S-CSCF to an initial request the I-CSCF forwarded. A final reply other than 408 drops the stored S-CSCF list (`I_scscf_drop()`); provisional replies and 408 keep it.",
    steps:
      "EasyIMS change: only final replies drop the list. A 100 Trying used to drop it, so a later 408 found no next S-CSCF and became a 500.",
    related: ["LIR_REPLY", "initial_request_failure"],
  },
  {
    component: "icscf",
    kind: "failure_route",
    name: "initial_request_failure",
    title: "Initial request failed: retry only if the S-CSCF never answered",
    purpose:
      "Runs when the request forwarded to the S-CSCF ends with a negative final reply or times out. It retries another S-CSCF only when this one sent nothing at all.",
    steps:
      "1. `t_branch_timeout()` and not `t_branch_replied()`: the S-CSCF never answered. `I_scscf_select(\"1\")` picks the next S-CSCF and the request is relayed again (re-arming both handlers).\n" +
      "2. Otherwise, or when no next S-CSCF exists: drop the list and `exit`, so the failure reply (for example a 408 the S-CSCF sent because the callee's phone is gone, or a 480) goes back to the caller unchanged.\n\n" +
      "EasyIMS change: a 408 that the S-CSCF itself sent is the call's answer. Retrying it turned it into \"500 Error forwarding towards next S-CSCF\".",
    related: ["LIR_REPLY", "initial_request_reply"],
  },
  {
    component: "icscf",
    kind: "route",
    name: "lir_term_user_unknown",
    title: "HSS says user unknown: ENUM or peering (not used)",
    purpose:
      "Upstream peering logic that ims_icscf runs instead of answering 604 when the LIA says DIAMETER_ERROR_USER_UNKNOWN (modparam `route_lir_user_unknown`). A `tel:` URI is looked up in ENUM; a miss goes to `route[PSTN]`, a hit in another domain is relayed there, and a hit in our own domain gets 604. A non-tel URI in another domain is relayed there.\n\n" +
      "Compiled only with `PEERING`, which EasyIMS does not define. In EasyIMS the I-CSCF answers 604 \"Does not exist anywhere - HSS User Unknown\" and the S-CSCF (acting as BGCF) decides on PSTN breakout in `failure_route[ONNET_failure]`.",
    related: ["LIR_REPLY", "PSTN"],
  },
  {
    component: "icscf",
    kind: "route",
    name: "PSTN",
    title: "Send to a PSTN gateway from the I-CSCF (not used)",
    purpose:
      "Upstream block: picks a gateway from dispatcher set 1 (`ds_select_dst(\"1\", \"4\")`, round-robin), arms `PSTN_failure` and relays; no gateway or a relay error gives 503 \"Service not available\".\n\n" +
      "Compiled only with `PEERING` (not defined in EasyIMS; the I-CSCF has no dispatcher list). PSTN breakout is done by the S-CSCF's `route[PSTN]` (ADR-0025).",
    related: ["lir_term_user_unknown", "PSTN_failure"],
  },
  {
    component: "icscf",
    kind: "failure_route",
    name: "PSTN_failure",
    title: "PSTN gateway failover at the I-CSCF (not used)",
    purpose:
      "Upstream failover for `route[PSTN]`: on a timeout or a 5xx/6xx, `ds_next_dst()` tries the next gateway; with none left, 503 with `Retry-After: 30`.\n\n" +
      "Compiled only with `PEERING`, which EasyIMS does not define.",
    related: ["PSTN"],
  },
  {
    component: "icscf",
    kind: "route",
    name: "uar_term_user_unknown",
    title: "HSS says user unknown on UAR: register anyway (not used)",
    purpose:
      "Upstream fallback that ims_icscf runs instead of answering 403 when the UAA says DIAMETER_ERROR_USER_UNKNOWN (modparam `route_uar_user_unknown`): it sends the REGISTER to `scscf.<domain>` so that S-CSCF can try to authenticate it.\n\n" +
      "Compiled only with `FALLBACK_AUTH`, which EasyIMS does not define: an unknown user gets 403 \"Forbidden - HSS User Unknown\".",
    related: ["register", "REG_UAR_REPLY"],
  },
  {
    component: "icscf",
    kind: "route",
    name: "PROMETHEUS",
    title: "Prometheus metrics scrape",
    purpose:
      "Answers an HTTP scrape of the Kamailio statistics with `prom_dispatch()` (xhttp_prom), but only when it arrives on the loopback metrics listener (`$Ri` 127.0.0.1, `$Rp` = `PROM_PORT`) and `prom_check_uri()` accepts the path. Anything else falls through to the 404 in `event_route[xhttp:request]`.\n\n" +
      "Compiled with `WITH_PROMETHEUS`, which EasyIMS defines when Monitoring (`metrics.enabled`) is on; the port comes from the metrics ports setting (ADR-0019).",
    related: ["xhttp:request"],
  },
  {
    component: "icscf",
    kind: "event_route",
    name: "xhttp:request",
    title: "HTTP request received",
    purpose:
      "Runs for every HTTP request the xhttp module receives on a TCP listener. It tries `route(PROMETHEUS)` first; anything that was not a valid metrics scrape gets 404 \"Not Found\", and the connection is closed after the reply (`set_reply_close()`).\n\n" +
      "Present only with `WITH_PROMETHEUS` (Monitoring on).",
    related: ["PROMETHEUS"],
  },
];
