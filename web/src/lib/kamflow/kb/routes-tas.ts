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
      "6. With conferences on, an **INVITE from the conference focus** (`$si == CONF_IP`) is the focus calling a participant: route(CONF_DIAL_OUT).\n" +
      "7. `loose_route()` must find the S-CSCF's ISC Route; a request without one did not come from the S-CSCF and gets 404 (a conference URI goes to route(CONF_OUT_OF_DIALOG) instead). The next hop it sets (the S-CSCF) is kept in `$avp(isc_du)` for forwarding later.\n" +
      "8. A request to a **conference URI** (`$rd == CONF_DOMAIN`: joining, subscribing, REFER): route(CONF_OUT_OF_DIALOG); it never goes back to the S-CSCF.\n" +
      "9. **INVITE**: `record_route()` (so the identity changes can be undone in-dialog), then route(MMTEL).\n" +
      "10. route(RELAY): back to the S-CSCF, which continues with the next iFC or routes the call.",
    ims: "Proxy-mode AS, TS 24.229 §5.7.4; third-party registration §5.4.1.7.",
    related: [
      "WITHINDLG",
      "THIRD_PARTY_REGISTER",
      "MMTEL",
      "RELAY",
      "CONF_OUT_OF_DIALOG",
      "CONF_DIAL_OUT",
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
      "BYE, re-INVITE, UPDATE, PRACK and ACK of calls the TAS Record-Routed. `loose_route()` follows the Route set; with conferences on, route(CONF_WITHINDLG) sends requests to a conference URI to the focus (or a subscription's to easyims-mmtel) and puts the conference URI in the Contact of what the focus sends. Anything that does not match a dialog gets 404; an ACK without a transaction is dropped.",
    related: ["RELAY", "CONF_WITHINDLG"],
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
    name: "VIDEO_POLICY",
    title: "Refuse video streams (when video is blocked)",
    purpose:
      "With `VIDEO_BLOCK` (IMS setup, Services, Video calls, Allow video calls off) this sets the port of every video m-line in the SDP of an INVITE or UPDATE to 0, the way a phone refuses a stream, so the call (or the re-INVITE) goes on as audio only. Nothing is removed, so the answer keeps the offer's stream count (RFC 3264). Without `VIDEO_BLOCK` it does nothing.",
    steps:
      "1. No SDP, or no video stream in it: nothing to do.\n" +
      "2. Walk the SDP lines; each `m=video <port> ...` line is replaced by the same line with port 0.\n" +
      "3. `msg_apply_changes()` makes the changed SDP the one that is sent on.",
    ims: "RFC 3264 §8.2 (a stream is refused with port zero); the P-CSCFs, which see the refusal, ask the packet core for no video bearer.",
    related: ["MMTEL", "WITHINDLG"],
  },
  {
    component: "tas",
    kind: "route",
    name: "MMTEL",
    title: "The subscriber's services for this call",
    purpose:
      "Asks easyims-mmtel what to do with an initial INVITE and applies the answer. `P-Served-User` says whose services apply and on which leg: `sescase=orig` (the caller's: outgoing barring, caller ID restriction, conference factory, dialled feature codes) or term (the called party's: forwarding, incoming barring, Do Not Disturb, caller ID presentation), and `regstate` (registered or not).",
    steps:
      "1. No P-Served-User, or a **Replaces** header (the call takes over one already set up: a transfer, or the conference focus taking a call into a conference): nothing applies, the call continues.\n" +
      "2. Collect the served user, leg, registration state, video in the SDP (`sdp_with_media`), History-Info, P-Asserted-Identity and Privacy, then GET `/v1/decide` (`http_connect`). No answer within DECISION_TIMEOUT_MS: the call continues without services.\n" +
      "3. **reject** (barring, anonymous call rejection, Do Not Disturb, too many forwards): the given code and reason (603, 486…) with a Reason header naming the service.\n" +
      "4. **feature** (the caller dialled a change code such as *72 and a number, or *78): easyims-mmtel has already changed the caller's services (or refused); the call ends with the code and reason it gives, which say what changed. There is no announcement.\n" +
      "5. **conference**: route(CONF_FACTORY) when conferences are on, else 403.\n" +
      "6. A per-call code (*67 hide my number, *82 show it, before the number): the Request-URI without the code (`ruri`) replaces `$ru`, so the S-CSCF routes the number actually called.\n" +
      "7. Identity: a Privacy header (OIR, or `id`/`none` for a per-call code), an anonymous From (`uac_replace_from`) and no P-Asserted-Identity when the caller is restricted or the called party does not see callers; TIR or no TIP arms onreply_route(MMTEL_REPLY).\n" +
      "8. **divert** (unconditional or not-logged-in forwarding): the new History-Info entry (cause 302 or 404), an optional Diversion header, an optional 181, and the target as the new Request-URI. Back at the S-CSCF the changed Request-URI is a retarget: it routes the call to the target as an originating call of the forwarding subscriber.\n" +
      "9. **continue** with forwarding armed: the busy, no-reply and not-reachable targets go into AVPs, the no-reply time shortens `fr_inv_timer` (`t_set_fr`), and failure_route(MMTEL_FAILURE) is armed.",
    ims: "CDIV TS 24.604, OIP/OIR TS 24.607, TIP/TIR TS 24.608, ICB/OCB/ACR TS 24.611; P-Served-User RFC 5502. Feature codes are operator-defined (North American vertical service codes by default); the S-CSCF matches iFCs before it routes star codes to the PSTN gateway.",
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
      "6. Forwarding: `181 Call Is Being Forwarded` to the caller when the rule asks for it (`$avp(cf_notify)`), then the target becomes the Request-URI, `$du` the S-CSCF again (`$avp(isc_du)`), History-Info gets the entry easyims-mmtel prepared (causes 486, 408, 503), an optional Diversion header, the timers are reset (`t_reset_fr`) and the new branch is relayed.",
    ims: "TS 24.604 §4.5.2.6 (CFB, CFNR, CFNRc, and the 181 to the caller) and the History-Info cause values of RFC 4458.",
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
      "An INVITE to a conference factory URI: easyims-mmtel returns a fresh conference URI; the INVITE goes to the conference focus (`$du` = CONF_FOCUS) with that URI as the Request-URI, cleaned by route(CONF_CLEAN), with `X-EasyIMS-Conf: create` (only this route creates conferences; the focus refuses an INVITE to a conference that does not exist). The call's Call-ID is remembered in htable `conf` and onreply_route(CONF_REPLY) puts the URI with `;isfocus` in the Contact of the replies.",
    ims: "TS 24.147 §5.3.1.3.3 (ad-hoc conference creation).",
    related: ["CONF_CLEAN", "CONF_REPLY"],
  },
  {
    component: "tas",
    kind: "route",
    name: "CONF_CLEAN",
    title: "Remove IMS headers the focus does not know",
    purpose:
      "Security-Client/Verify, Proxy-Require and Refer-Sub are removed, and Require keeps only `100rel`: the focus is a plain SIP user agent and would answer 420 Bad Extension (and Asterisk mishandles `Refer-Sub: false`). A phone's own `X-EasyIMS-Conf` is removed too, so only route(CONF_FACTORY) can create a conference.",
  },
  {
    component: "tas",
    kind: "route",
    name: "ANNOUNCE",
    title: "Speak a feature code's confirmation (compiled in with WITH_ANNOUNCE)",
    purpose:
      "A dialled change code (`*72` and a number, `*78`...) whose decision carries `prompt`: easyims-mmtel made the change, or refused it, and chose what the caller hears. The request is cleaned (route CONF_CLEAN), `X-EasyIMS-Prompt` added with the recordings, and sent to the conference focus's announce extension (`$ru` and `$du` = ANN_URI). The focus answers, plays them and hangs up; the replies and the BYE follow this TAS's Record-Route. The call never goes back to the S-CSCF: nothing routes it on or charges it.",
    ims: "TS 24.229 §5.7.3: the AS answers the request itself, as a terminating UA. A phone that asked for preconditions gets an answer without them (RFC 3312 §11) and sets up its voice bearer on the answer.",
    related: ["CONF_CLEAN", "MMTEL"],
  },
  {
    component: "tas",
    kind: "route",
    name: "VOICEMAIL",
    title: "Send a call to voicemail (compiled in with WITH_VOICEMAIL)",
    purpose:
      "Every call to voicemail goes straight to the voicemail instance (`$ru` and `$du` = VM_URI), never back to the S-CSCF, cleaned (route CONF_CLEAN) and without the charging header (voicemail is not charged). `$var(vmop)` says which: deposit, a forwarding target on the voicemail domain (`sip:<mailbox>@vm.<domain>`, chosen by easyims-mmtel for the called subscriber: busy, no answer, not reachable, not registered, Do Not Disturb, or a forward to the voicemail number), sent with `X-EasyIMS-VM: deposit`, `X-EasyIMS-VM-Box: <mailbox>` (the user part of `$var(vmt)`, so it always comes from the decision for the served user, never from the caller) and `X-EasyIMS-VM-Why: busy|unavail` (which greeting plays); or access, a call to the voicemail number (or, when allowed, the caller's own number), for which easyims-mmtel answered `action: voicemail`: with `vm_mode` main (the caller's own phone, by the P-Served-User the S-CSCF set) the caller's mailbox (`vm_box`) opens without a PIN; otherwise (login) the caller types a mailbox number and PIN, which easyims-mmtel checks.",
    ims: "TS 24.604 (call forwarding) with a network voicemail server as the target.",
    related: ["CONF_CLEAN", "MMTEL", "MMTEL_FAILURE"],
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
      "Requests sent straight to a conference URI, outside any call (they reach the TAS over ISC, iFC priority 45, or by DNS: conf.<domain> resolves to the TAS).",
    steps:
      "1. **SUBSCRIBE** (the conference event package: who is in the call) and **REFER** (invite someone, or remove them with `method=BYE`): `record_route()`, then to easyims-mmtel's conference listener (`$du` = CONF_EVENTS), which answers and sends the NOTIFYs back through the TAS.\n" +
      "2. **INVITE**: someone joins by dialling the conference URI. The Call-ID is remembered in htable `conf`, the request cleaned (route CONF_CLEAN) and sent to the focus; the focus answers 404 for a conference that has ended and 486 for a full one.\n" +
      "3. **OPTIONS**: 200.\n" +
      "4. Anything else: 405 with an Allow header.",
    ims: "TS 24.147 §5.3.1.2 (subscription to the conference event package), §5.3.1.5.3 (REFER to the focus), §5.3.1.4 (joining).",
    related: ["CONF_CLEAN", "CONF_REPLY", "RELAY"],
  },
  {
    component: "tas",
    kind: "route",
    name: "CONF_DIAL_OUT",
    title: "The focus calls a participant",
    purpose:
      "An INVITE from the conference focus: a phone in the conference asked (REFER) for someone to be added. The request leaves as the conference's own originating call, through the S-CSCF, so it reaches a phone on this IMS or goes out to the PSTN gateway like any call.",
    steps:
      "1. `loose_route()` takes this TAS's Route (the focus's outbound proxy) off; any other Route is removed.\n" +
      "2. The conference URI (`$var(conf)`, from the From user the focus set) is remembered for the Call-ID in htable `conf`.\n" +
      "3. P-Asserted-Identity becomes the conference URI and the Contact `<conference URI>;isfocus` (TS 24.147 §5.3.2.5.4).\n" +
      "4. `Route: <SCSCF_ORIG>` is put first (`insert_hf`): the `orig` user tells the S-CSCF this is an originating request from an application server. `record_route()`, `$du` = SCSCF_URI, route(RELAY).\n" +
      "A Replaces header from the focus (the phone's REFER named the call to take over) stays: the participant's phone, or the PSTN gateway for a PSTN call, swaps its call with the inviting phone for the one with the focus.",
    ims: "TS 24.147 §5.3.2.5.4; TS 24.605 §4.5.2.1.2; an AS originating requests, TS 24.229 §5.7.3.",
    related: ["RELAY", "CONF_WITHINDLG"],
  },
  {
    component: "tas",
    kind: "route",
    name: "CONF_WITHINDLG",
    title: "In-dialog requests of conference calls",
    purpose:
      "Called by route(WITHINDLG) after `loose_route()` for every in-dialog request.",
    steps:
      "1. **From the focus** (`$si == CONF_IP`): when the Call-ID is in htable `conf`, the Contact becomes `<conference URI>;isfocus`; a BYE forgets the entry.\n" +
      "2. **To a conference URI** (`$rd == CONF_DOMAIN`): SUBSCRIBE and NOTIFY of a subscription go to easyims-mmtel (`$du` = CONF_EVENTS); everything else (REFER, re-INVITE, BYE, ACK…) is cleaned (route CONF_CLEAN) and goes to the focus (`$du` = CONF_FOCUS), with onreply_route(CONF_REPLY) armed so replies keep the conference Contact. A BYE forgets the htable entry.\n" +
      "3. Other requests: unchanged.",
    related: ["WITHINDLG", "CONF_CLEAN", "CONF_REPLY"],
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
