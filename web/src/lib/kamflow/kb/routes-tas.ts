// Route blocks of the MMTel TAS script
// (internal/ims/templates/kamailio_tas/kamailio_tas.cfg, ADR-0029).
// The TAS is a proxy-mode application server on ISC: the S-CSCF's iFCs send
// it registrations and initial INVITEs; easyims-mmtel decides what the
// subscriber's supplementary services do with each call, and this script
// carries the decision out and returns the request to the S-CSCF.
import type { RouteDoc } from "./types.ts";

export const tasRoutes: RouteDoc[] = [
  {
    component: "tas",
    kind: "request_route",
    name: "",
    title: "Main request route (every SIP request)",
    purpose:
      "Runs for every request the TAS receives. Requests come only from the S-CSCF: third-party REGISTERs (iFC priority 30), initial INVITEs of the caller's and the called party's legs (priorities 40 and 50, with the S-CSCF's ISC Route), and in-dialog requests of calls it Record-Routed.",
    steps:
      "1. Max-Forwards (483) and `sanity_check` (malformed requests are dropped).\n" +
      "2. **In-dialog** (`has_totag()`): route(WITHINDLG).\n" +
      "3. **CANCEL** and **ACK**: relayed when `t_check_trans()` finds the transaction.\n" +
      "4. **OPTIONS** to the TAS itself: 200 (keepalive).\n" +
      "5. **REGISTER**: route(THIRD_PARTY_REGISTER).\n" +
      "6. `loose_route()` must find the S-CSCF's ISC Route; a request without one did not come from the S-CSCF and gets 404 (a conference URI goes to route(CONF_OUT_OF_DIALOG) instead). The next hop it sets (the S-CSCF) is kept in `$avp(isc_du)` for forwarding later.\n" +
      "7. **INVITE**: `record_route()` (so the identity changes can be undone in-dialog), then route(MMTEL).\n" +
      "8. route(RELAY): back to the S-CSCF, which continues with the next iFC or routes the call.",
    ims: "Proxy-mode AS, TS 24.229 §5.7.4; third-party registration §5.4.1.7.",
    related: [
      "WITHINDLG",
      "THIRD_PARTY_REGISTER",
      "MMTEL",
      "RELAY",
      "CONF_OUT_OF_DIALOG",
    ],
  },
  {
    component: "tas",
    kind: "route",
    name: "RELAY",
    title: "Forward statefully",
    purpose:
      "`t_relay()` to the next hop (`$du`, or the Request-URI); a failure to send is answered with `sl_reply_error()`. Ends the script.",
  },
  {
    component: "tas",
    kind: "route",
    name: "WITHINDLG",
    title: "In-dialog requests",
    purpose:
      "BYE, re-INVITE, UPDATE, PRACK and ACK of calls the TAS Record-Routed. `loose_route()` follows the Route set; with conferences on, requests to a conference URI are cleaned (route CONF_CLEAN) and sent to the focus. Anything that does not match a dialog gets 404.",
    related: ["RELAY", "CONF_CLEAN"],
  },
  {
    component: "tas",
    kind: "route",
    name: "THIRD_PARTY_REGISTER",
    title: "Third-party registration (where the phone registered from)",
    purpose:
      "The S-CSCF copies every successful REGISTER to the TAS (iFC with `IncludeRegisterRequest`), with the phone's own REGISTER as a `message/sip` body. Its Contact holds the address the phone uses; easyims-mmtel keeps it so the phone may use Ut from that address without a password.",
    steps:
      "1. With a `message/sip` body: POST it to easyims-mmtel `/v1/register?impu=<To URI>&expires=<Expires>` (`http_connect`). Expires 0 removes the address.\n" +
      "2. A failure is only logged: the phone then needs a Ut password, or gets 403 for Ut.\n" +
      "3. 200 OK to the S-CSCF in every case (a failed third-party REGISTER would otherwise make the S-CSCF apply the iFC's default handling).",
    ims: "TS 24.229 §5.4.1.7 (third-party REGISTER, message/sip body per §7.4.2 of TS 29.228 IncludeRegisterRequest).",
  },
  {
    component: "tas",
    kind: "route",
    name: "MMTEL",
    title: "The subscriber's services for this call",
    purpose:
      "Asks easyims-mmtel what to do with an initial INVITE and applies the answer. `P-Served-User` says whose services apply and on which leg: `sescase=orig` (the caller's: outgoing barring, caller ID restriction, conference factory) or term (the called party's: forwarding, incoming barring, Do Not Disturb, caller ID presentation), and `regstate` (registered or not).",
    steps:
      "1. No P-Served-User: nothing applies, the call continues.\n" +
      "2. Collect the served user, leg, registration state, video in the SDP (`sdp_with_media`), History-Info, P-Asserted-Identity and Privacy, then GET `/v1/decide` (`http_connect`). No answer within DECISION_TIMEOUT_MS: the call continues without services.\n" +
      "3. **reject** (barring, anonymous call rejection, Do Not Disturb, too many forwards): the given code and reason (603, 486…) with a Reason header naming the service.\n" +
      "4. **conference**: route(CONF_FACTORY) when conferences are on, else 403.\n" +
      "5. Identity: a Privacy header (OIR), an anonymous From (`uac_replace_from`) and no P-Asserted-Identity when the caller is restricted or the called party does not see callers; TIR or no TIP arms onreply_route(MMTEL_REPLY).\n" +
      "6. **divert** (unconditional or not-logged-in forwarding): the new History-Info entry (cause 302 or 404), an optional Diversion header, an optional 181, and the target as the new Request-URI. Back at the S-CSCF the changed Request-URI is a retarget: it routes the call to the target as an originating call of the forwarding subscriber.\n" +
      "7. **continue** with forwarding armed: the busy, no-reply and not-reachable targets go into AVPs, the no-reply time shortens `fr_inv_timer` (`t_set_fr`), and failure_route(MMTEL_FAILURE) is armed.",
    ims: "CDIV TS 24.604, OIP/OIR TS 24.607, TIP/TIR TS 24.608, ICB/OCB/ACR TS 24.611; P-Served-User RFC 5502.",
    related: ["MMTEL_FAILURE", "MMTEL_REPLY", "CONF_FACTORY"],
  },
  {
    component: "tas",
    kind: "failure_route",
    name: "MMTEL_FAILURE",
    title: "Forwarding on busy, no reply and not reachable",
    purpose:
      "Runs when the called phone's branch fails and route(MMTEL) armed forwarding. It picks the rule by how the branch failed and sends the call to that rule's target through the S-CSCF.",
    steps:
      "1. Cancelled by the caller: nothing.\n" +
      "2. **486 or 600** with a busy target: CFB.\n" +
      "3. **Timeout after a provisional reply** (the phone rang for the no-reply time) with a no-reply target: CFNRy.\n" +
      "4. **Timeout without any reply**, or **408/480/500/503**, with a not-reachable target: CFNRc.\n" +
      "5. Otherwise the failure goes back to the caller unchanged.\n" +
      "6. Forwarding: the target becomes the Request-URI, `$du` the S-CSCF again (`$avp(isc_du)`), History-Info gets the entry easyims-mmtel prepared (causes 486, 408, 503), an optional Diversion header, the timers are reset (`t_reset_fr`) and the new branch is relayed.",
    ims: "TS 24.604 §4.5.2.6 (CFB, CFNR, CFNRc) and the History-Info cause values of RFC 4458.",
  },
  {
    component: "tas",
    kind: "onreply_route",
    name: "MMTEL_REPLY",
    title: "Hide the answering party (TIR / no TIP)",
    purpose:
      "For 180–299 replies: removes P-Asserted-Identity and adds `Privacy: id`, so the caller does not see who answered when the called party has TIR or the caller has no TIP.",
    ims: "TS 24.608 §4.5.2.",
  },
  {
    component: "tas",
    kind: "route",
    name: "CONF_FACTORY",
    title: "Create a conference (compiled in with WITH_CONFERENCE)",
    purpose:
      "An INVITE to a conference factory URI: easyims-mmtel returns a fresh conference URI; the INVITE goes to the conference focus (`$du` = CONF_FOCUS) with that URI, cleaned by route(CONF_CLEAN), and onreply_route(CONF_REPLY) puts the URI with `;isfocus` in the Contact of the replies.",
    ims: "TS 24.147 §5.3.1.3.3 (ad-hoc conference creation).",
    related: ["CONF_CLEAN", "CONF_REPLY"],
  },
  {
    component: "tas",
    kind: "route",
    name: "CONF_CLEAN",
    title: "Remove IMS headers the focus does not know",
    purpose:
      "Security-Client/Verify, Proxy-Require and Refer-Sub are removed, and Require keeps only `100rel`: the focus is a plain SIP user agent and would answer 420 Bad Extension (and Asterisk mishandles `Refer-Sub: false`).",
  },
  {
    component: "tas",
    kind: "onreply_route",
    name: "CONF_REPLY",
    title: "Mark the conference (isfocus)",
    purpose:
      "Replaces the Contact of 101–299 replies from the focus with `<conference URI>;isfocus`, so the phone shows a conference and sends its REFERs to that URI.",
    ims: "TS 24.147 §5.3.2.3.1.",
  },
  {
    component: "tas",
    kind: "route",
    name: "CONF_OUT_OF_DIALOG",
    title: "Requests to a conference URI outside a dialog",
    purpose:
      "REFER and SUBSCRIBE (conference event package) sent straight to a conference URI. Until the focus handles them they get 480, never 403: a 403 makes some phones give up on the conference.",
  },
  {
    component: "tas",
    kind: "route",
    name: "PROMETHEUS",
    title: "Prometheus metrics (WITH_PROMETHEUS)",
    purpose:
      "Answers `GET /metrics` on 127.0.0.1:PROM_PORT with the TAS's Kamailio statistics (xhttp_prom).",
  },
  {
    component: "tas",
    kind: "event_route",
    name: "xhttp:request",
    title: "HTTP requests (metrics only)",
    purpose:
      "route(PROMETHEUS) serves the metrics; every other HTTP request gets 404 and the connection is closed.",
    related: ["PROMETHEUS"],
  },
];
