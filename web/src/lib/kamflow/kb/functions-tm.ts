// Routing-flow explanations: transaction (tm, tmx) and stateless reply (sl)
// functions as the EasyIMS CSCF scripts use them
// (internal/ims/templates/kamailio_{pcscf,icscf,scscf}/).
//
// Sources: Kamailio 6.0.x tm, tmx and sl module docs and source; the call
// sites and comments in the EasyIMS templates. All three CSCFs set
// fr_timer 10 s, fr_inv_timer 120 s and auto_inv_100 0 (the scripts send
// their own 100 Trying for INVITE only).
import type { FnDoc } from "./types.ts";

const TM = "https://www.kamailio.org/docs/modules/6.0.x/modules/tm.html";
const TMX = "https://www.kamailio.org/docs/modules/6.0.x/modules/tmx.html";
const SL = "https://www.kamailio.org/docs/modules/6.0.x/modules/sl.html";

export const tmFunctions: FnDoc[] = [
  /* ------------------------------------------------------------------ */
  /* tm: relaying                                                       */
  /* ------------------------------------------------------------------ */
  {
    name: "t_relay",
    module: "tm",
    summary:
      "Forwards the request statefully: creates the SIP transaction if there is none yet and sends the request to $du (if set) or else to the Request-URI.",
    details:
      "The workhorse of every CSCF. On the first call for a request tm creates the server transaction (absorbing later retransmissions of it), builds a client branch and sends it; replies then flow back through the armed `onreply_route` and, if no 2xx wins, the armed `failure_route`. In a `failure_route` the same call adds a new branch to the existing transaction (that is how the I-CSCF tries the next S-CSCF and how the S-CSCF falls back to the PSTN gateway).\n\n" +
      "The destination is `$du` when the script (or `loose_route()`, `lookup()`, `ds_select_dst()`, `ipsec_forward()`, `pcscf_force_service_routes()`) set one, otherwise the Request-URI, resolved via DNS. EasyIMS uses FQDNs served by its own BIND, so a resolution failure shows up as a relay error here, not as a SIP reply.\n\n" +
      "Typical sites: the P-CSCF `route[RELAY]` (`if (!t_relay()) sl_reply_error();`), CANCEL and stateful ACK forwarding in the P-CSCF main route, the I-CSCF towards the S-CSCF chosen by UAR/LIR, and the S-CSCF towards the TAS (ISC), the terminating P-CSCF, the I-CSCF and the PSTN gateway.",
    returns:
      "Positive on success (the request was handed to the network; a retransmission of a request whose transaction already exists is absorbed and also returns true). Negative on error (unresolvable destination, send failure, transaction could not be created).",
    pitfalls:
      "On a forwarding error tm normally sends a stateful error reply itself (unless `t_relay_to()` flag 0x02 disabled that) and still returns false, so the stock `if (!t_relay()) sl_reply_error();` is only a fallback. After a successful `t_relay()` the scripts `exit`: changes made to the request afterwards are not seen by the branch already sent.",
    docUrl: TM + "#tm.f.t_relay",
  },
  {
    name: "t_relay_to",
    module: "tm",
    summary:
      "Like t_relay(), but with an explicit target and/or behaviour flags; the S-CSCF calls it as t_relay_to(\"0x02\") when relaying an MO request towards a TRF/PSTN target.",
    details:
      "Prototypes: `t_relay_to()`, `t_relay_to(proxy)`, `t_relay_to(flags)`, `t_relay_to(proxy, flags)`. The flags are a bitmask: `0x01` do not generate the 100 Trying, `0x02` do not generate a reply on internal error, `0x04` disable DNS failover.\n\n" +
      "EasyIMS (S-CSCF `route[orig]`, the TRF branch) arms `failure_route[TRF_failure]`, stores the real PSTN target in `$dlg_var(pstn_target)` and calls `t_relay_to(\"0x02\")`: on an internal error tm stays silent so the script can log \"Relay to $du failed\", clear `$du` and carry on with its own handling instead of the caller getting an automatic 5xx.",
    params: [
      { name: "proxy", doc: "Optional `proto:host:port` target; not used by EasyIMS (the target comes from $du/$ru)." },
      { name: "flags", doc: "Bitmask: 0x01 no 100 Trying, 0x02 no reply on internal error, 0x04 no DNS failover.", values: {"0x02":"0x02: if forwarding fails inside tm, send no automatic error reply; the script handles the failure itself."} },
    ],
    returns: "Positive when the request was sent; negative on failure (with 0x02 no reply has been sent, the script must decide).",
    docUrl: TM + "#tm.f.t_relay_to",
  },
  {
    name: "t_newtran",
    module: "tm",
    summary:
      "Creates the server transaction for the current request without forwarding it, so the script can reply statefully (and retransmissions are absorbed) while it works on it.",
    details:
      "S-CSCF sites: `route[orig]` (right after `set_dlg_profile(\"orig\")`, before the ISC/TAS handling that may answer locally or suspend), `route[SUBSCRIBE]` and `route[PUBLISH]` (reg-event SUBSCRIBE/PUBLISH, answered locally). After `t_newtran()` replies are sent with `t_reply()`/`send_reply()`, and tm retransmits final replies over UDP until the transaction ends.",
    returns:
      "Positive: transaction created. 0: the request is a retransmission; tm re-sent the last reply and, because a function returning 0 ends the script, nothing after it runs. Negative: error, or the transaction already exists; EasyIMS then sends `sl_reply(\"500\", \"Could not create transaction\")` and exits.",
    pitfalls:
      "Flags set with `setflag()` after `t_newtran()` are not copied into the transaction (they stay on the message only), so failure/reply routes will not see them. Calling `t_relay()` later is fine: it reuses the transaction.",
    docUrl: TM + "#tm.f.t_newtran",
  },
  {
    name: "t_reply",
    module: "tm",
    summary:
      "Sends a stateful reply on the request's existing transaction (used mostly by the I-CSCF after its Cx lookups and inside failure routes).",
    details:
      "The transaction must already exist (created by `t_newtran()`, `t_relay()` or by an async Diameter function that suspended it). If none exists Kamailio logs \"cannot send a t_reply to a message for which no T-state has been established\" and returns false. In a `failure_route` it answers the original request with the given code instead of the losing branch's reply.\n\n" +
      "EasyIMS sites: the I-CSCF `REG_UAR_REPLY`/`LIR_REPLY` and failure routes (`500 Error forwarding to SCSCF`, `500 Server error on SCSCF Select (UAR)`, `403`, `404`, and `604 Does not exist anywhere - HSS User Unknown` for an unknown terminating IMPU, which the S-CSCF's `ONNET_failure` turns into PSTN breakout).",
    params: [
      { name: "code", doc: "SIP status code (100–699).", as: "code" },
      { name: "reason", doc: "Reason phrase; may contain pseudo-variables.", as: "reason" },
    ],
    returns: "1 reply sent; -1 no transaction or send error.",
    docUrl: TM + "#tm.f.t_reply",
  },
  {
    name: "t_set_fr",
    module: "tm",
    summary:
      "Overrides the final-response timers for this transaction's branches: fr_inv_timeout (INVITE, after a provisional reply) and fr_timeout (no reply at all), both in milliseconds.",
    details:
      "Module defaults on all three CSCFs are `fr_timer` 10 s and `fr_inv_timer` 120 s.\n\n" +
      "- P-CSCF: `t_set_fr(120000, 30000)` for requests from the UE (before `route(MO)`), so an unanswered next hop gets 30 s and a ringing INVITE 120 s before failover/408.\n" +
      "- I-CSCF `route[register]`: `t_set_fr(5000, 5000)` so a dead S-CSCF times out after 5 s and `register_failure` can try the next one before the UE's own REGISTER timer (64*T1) fires.",
    params: [
      { name: "fr_inv_timeout", doc: "ms to wait for a final reply to an INVITE after a provisional reply (0 = module default).", as: "ms" },
      { name: "fr_timeout", doc: "ms to wait for any reply (0 = module default).", as: "ms" },
    ],
    returns: "1 on success, -1 on error.",
    docUrl: TM + "#tm.f.t_set_fr",
  },

  /* ------------------------------------------------------------------ */
  /* tm: arming reply and failure routes                                */
  /* ------------------------------------------------------------------ */
  {
    name: "t_on_reply",
    module: "tm",
    summary:
      "Arms the onreply_route[] that tm runs for every reply received on this transaction's branches.",
    details:
      "Must be called before `t_relay()`. The armed route runs once per received reply (provisional and final) before tm decides what to forward; changes made there (SDP rewritten by rtpengine, headers removed) go into the forwarded reply. Only one onreply route is active per branch; a later call replaces the earlier one.\n\n" +
      "Armed routes in EasyIMS:\n" +
      "- P-CSCF: `REGISTER_reply` (IPsec SAs on 401, contact save on 200), `MO_reply`, `MO_indialog_reply`, `MT_reply`, `MT_indialog_reply` (SDP, rtpengine answer, Rx/N5 QoS), `NAT_REPLY` (only if no reply route was set yet), `SBC_GET_CPARAMS`.\n" +
      "- I-CSCF: `register_reply`, `initial_request_reply`.\n" +
      "- S-CSCF: `orig_reply`, `orig_subsequent_reply`, `pstn_reply`.",
    params: [{ name: "route", doc: "Name of the onreply_route block.", as: "route" }],
    returns: "1.",
    docUrl: TM + "#tm.f.t_on_reply",
  },
  {
    name: "t_on_failure",
    module: "tm",
    summary:
      "Arms the failure_route[] that tm runs when the transaction ends without a 2xx (all branches got >=300, timed out or were cancelled).",
    details:
      "In the failure route the script can add new branches (`t_relay()` again: serial forking/failover), reply with something else (`t_reply()`), or let the best negative reply go upstream. Must be called before `t_relay()`; a new branch added inside a failure route needs its own `t_on_failure()` if a further failover is wanted.\n\n" +
      "Armed routes in EasyIMS:\n" +
      "- P-CSCF: `REGISTER_failure`, `NATMANAGE` (rtpengine clean-up on failure, only if no failure route was set yet), `WITHINDLG_STALE_ROUTE`, `SBC_failure` (inactive: WITH_SBC is not set).\n" +
      "- I-CSCF: `register_failure` and `initial_request_failure` (try the next S-CSCF), `PSTN_failure`.\n" +
      "- S-CSCF: `isc_orig_failure`/`isc_term_failure` (TAS did not answer: default handling), `ONNET_failure` (604 HSS User Unknown from the I-CSCF: retry towards the PSTN gateway), `PSTN_failure` (next gateway in dispatcher set 1), `TRF_failure`.",
    params: [{ name: "route", doc: "Name of the failure_route block.", as: "route" }],
    returns: "1.",
    docUrl: TM + "#tm.f.t_on_failure",
  },
  {
    name: "t_is_set",
    module: "tm",
    summary:
      "Tests whether a route of the given type is already armed on the transaction (\"branch_route\", \"failure_route\" or \"onreply_route\").",
    details:
      "The P-CSCF `route[NATMANAGE]` runs from many places (MO, MT, in-dialog); it only arms its own fallbacks `t_on_reply(\"NAT_REPLY\")` and `t_on_failure(\"NATMANAGE\")` when `t_is_set()` says the caller has not armed `MO_reply`/`MT_reply` etc. already, so it never overrides them.",
    params: [{ name: "target", doc: "\"branch_route\", \"failure_route\" or \"onreply_route\".", values: {"onreply_route":"is an onreply_route armed for this transaction (t_on_reply)?","failure_route":"is a failure_route armed for this transaction (t_on_failure)?"} }],
    returns: "1 (true) if a route of that type is set, -1 (false) if not.",
    docUrl: TM + "#tm.f.t_is_set",
  },

  /* ------------------------------------------------------------------ */
  /* tm: transaction lookups                                            */
  /* ------------------------------------------------------------------ */
  {
    name: "t_check_trans",
    module: "tm",
    summary:
      "Checks whether the message belongs to an existing transaction; for retransmitted requests it re-sends the last reply and ends the script.",
    details:
      "Behaviour depends on the message:\n" +
      "- CANCEL: true if the INVITE transaction it cancels exists (then `t_relay()` sends the CANCEL hop-by-hop on every branch). The P-CSCF and I-CSCF main routes do exactly that, then `exit`.\n" +
      "- ACK to a negative reply or a local transaction: absorbed by tm and the script ends.\n" +
      "- end-to-end ACK (to a 2xx): true if the INVITE transaction is still known (a hint only). The P-CSCF `WITHINDLG` uses this for an ACK without loose-route: \"stateful ACK, e.g. after a 487 or 404 from upstream\" -> `t_relay()`; otherwise it discards the ACK.\n" +
      "- other requests: if it is a retransmission of a known transaction, tm re-sends the last reply and the script stops; else false.\n" +
      "- replies: true if the reply matches a transaction.",
    returns: "1 found; -1 not found; for absorbed retransmissions and ACKs the script is ended (return 0).",
    docUrl: TM + "#tm.f.t_check_trans",
  },
  {
    name: "t_lookup_request",
    module: "tm",
    summary:
      "Checks whether a transaction already exists for this request (used in REQINIT to silently ignore retransmissions).",
    details:
      "All three `route[REQINIT]` blocks do `if (t_lookup_request()) { exit; }` after the sanity checks. Unlike `t_check_trans()` it does not re-send the last reply; the retransmission is just dropped and tm's own timers re-send final replies over UDP until the ACK. It also does not create a transaction.",
    returns: "1 transaction found (a retransmission); -1 none.",
    docUrl: TM + "#tm.f.t_lookup_request",
  },
  {
    name: "t_is_retr_async_reply",
    module: "tm",
    summary:
      "True when a reply arrives on a transaction whose reply processing is currently suspended (an Rx AAR or N5 request is still in flight for an earlier reply).",
    details:
      "The P-CSCF suspends the transaction in `MO_reply`/`MT_reply` (and the in-dialog reply routes) while `Rx_AAR()` waits for the PCRF's AAA. A retransmitted 180/183/200 arriving meanwhile would run the same QoS and rtpengine logic a second time (double rtpengine offer/answer, second AAR), so the scripts check this first and `drop()` it. The check is per transaction, not per reply: any reply during the suspension is treated as a retransmission.",
    returns: "1 (true) if the transaction is reply-suspended, -1 otherwise.",
    pitfalls:
      "Only meaningful in onreply routes. The suspension must be resumed (by the Diameter answer or its timeout), otherwise every later reply on the transaction is dropped.",
    docUrl: TM + "#tm.f.t_is_retr_async_reply",
  },

  /* ------------------------------------------------------------------ */
  /* tm: reply and branch status checks                                 */
  /* ------------------------------------------------------------------ */
  {
    name: "t_check_status",
    module: "tm",
    summary:
      "Matches the reply's status code against a regular expression (in an onreply_route the received reply; in a failure_route the winning negative reply).",
    details:
      "The scripts' main switch on replies. Examples from EasyIMS:\n" +
      "- P-CSCF: `\"180|183|200\"` with an SDP body -> rtpengine answer and Rx/N5 QoS; `\"200\"` in `REGISTER_reply` -> `pcscf_save()` and `ipsec_forward()`; `\"401\"` -> `ipsec_create()` for the AKA challenge; `\"403|[5-6][0-9][0-9]\"` in `REGISTER_failure` -> count failed registrations per source IP (only with WITH_IPBLOCK, not set by EasyIMS); `\"408\"` -> `504 Server Time-Out`; `\"477\"` in `WITHINDLG_STALE_ROUTE` (local send failure on a stale route: retry straight to the R-URI).\n" +
      "- I-CSCF: `\"([5-6][0-9][0-9])\"`, `\"(408)|(480)\"`, `\"[5-6]..\"` to decide on S-CSCF failover.\n" +
      "- S-CSCF: `\"604\"` with `$T_reply_reason =~ \"HSS User Unknown\"` -> PSTN breakout; `\"(408)|(5..)\"`, `\"503\"`, `\"18[0-9]\"` (early media).",
    params: [{ name: "re", doc: "POSIX extended regular expression matched against the 3-digit code.", as: "codes" }],
    returns: "1 (true) if the code matches, -1 otherwise.",
    pitfalls:
      "The expression is not anchored, so a short pattern such as \"18\" matches every 18x reply; write full codes or explicit ranges. In a failure route the code is the selected best reply, which is a locally generated 408 when the branch timed out.",
    docUrl: TM + "#tm.f.t_check_status",
  },
  {
    name: "t_branch_timeout",
    module: "tm",
    summary:
      "In a failure_route: true if the failed branch ended because its timer (fr_timeout/fr_inv_timeout) expired.",
    details:
      "The I-CSCF uses it to tell a dead S-CSCF from a real answer: `if (t_branch_timeout() && !t_branch_replied())` -> try the next S-CSCF (`I_scscf_select(\"1\")`); a 408 that the S-CSCF itself sent is the call's answer and goes back to the caller. The S-CSCF's `PSTN_failure` tries the next gateway in dispatcher set 1 on timeout or 503 and answers `503` with `Retry-After: 30` when none is left.",
    returns: "1 (true) if the branch timed out, -1 otherwise.",
    docUrl: TM + "#tm.f.t_branch_timeout",
  },
  {
    name: "t_branch_replied",
    module: "tm",
    summary: "In a failure_route: true if the failed branch received at least one reply (even a provisional one).",
    details:
      "Paired with `t_branch_timeout()` in the I-CSCF `initial_request_failure`: timed out and never replied = the S-CSCF is unreachable, so failover makes sense; timed out after a 100/180 = the far end is slow, not the S-CSCF.",
    returns: "1 (true) if a reply was received on the branch, -1 otherwise.",
    docUrl: TM + "#tm.f.t_branch_replied",
  },
  {
    name: "t_is_canceled",
    module: "tm",
    summary: "True if the transaction was cancelled by the caller (CANCEL received).",
    details:
      "The S-CSCF failure routes (`ONNET_failure`, `PSTN_failure`) start with `if (t_is_canceled()) { exit; }`: the 487 must go back to the caller as it is, and no PSTN fallback or next gateway may be tried for a call the caller already abandoned.",
    returns: "1 (true) if cancelled, -1 otherwise.",
    docUrl: TM + "#tm.f.t_is_canceled",
  },

  /* ------------------------------------------------------------------ */
  /* tmx                                                                */
  /* ------------------------------------------------------------------ */
  {
    name: "t_precheck_trans",
    module: "tmx",
    summary:
      "Catches a retransmission that arrives while another Kamailio process is still handling the original request (before its transaction exists).",
    details:
      "The P-CSCF main route does `if (!is_method(\"ACK\")) { if (t_precheck_trans()) { t_check_trans(); exit; } }`. This matters at the P-CSCF because the first processing of a REGISTER or INVITE can take long (IPsec set-up, Diameter); a UDP retransmission picked up by a second worker would otherwise be processed in parallel. ACK and CANCEL are not tracked and always return false.",
    returns: "1 (true) if the same request is being processed by another process; -1 otherwise.",
    docUrl: TMX + "#tmx.f.t_precheck_trans",
  },
  {
    name: "t_is_failure_route",
    module: "tmx",
    summary: "True when the code is currently executing inside a failure_route.",
    details:
      "The P-CSCF `route[NATMANAGE]` is called both from request/reply processing and as `failure_route[NATMANAGE]`. `if (is_method(\"BYE\") || t_is_failure_route()) { rtpengine_manage(); return; }` makes a BYE or a failed call simply delete the rtpengine session instead of doing an offer/answer.",
    returns: "1 (true) in a failure route, -1 otherwise.",
    docUrl: TMX + "#tmx.f.t_is_failure_route",
  },

  /* ------------------------------------------------------------------ */
  /* sl: replies                                                        */
  /* ------------------------------------------------------------------ */
  {
    name: "send_reply",
    module: "sl",
    summary:
      "Sends a reply to the current request: statefully if a transaction exists, statelessly otherwise. The scripts' default way to answer.",
    details:
      "Used everywhere EasyIMS answers locally, e.g. `100 Trying` for INVITE in REQINIT (RFC 4320 forbids an immediate 100 to a non-INVITE over UDP), `403 No contact header` and `503 Service Unavailable (Create ipsec failed)` in the P-CSCF REGISTER path, `504 Server Time-Out`, `503 Server overloaded`, `406 Initial Request Method not allowed at the I-CSCF`, `402 Payment required` after a failed Ro CCR (WITH_RO only, which EasyIMS does not set), `403 Forbidden - Originating subsequent requests outside dialog not allowed`.\n\n" +
      "Headers queued with `append_to_reply()` and a body set with `set_reply_body()` are added to the reply.",
    params: [
      { name: "code", doc: "Status code.", as: "code" },
      { name: "reason", doc: "Reason phrase (pseudo-variables allowed).", as: "reason" },
    ],
    returns: "1 on success, -1 on error.",
    pitfalls:
      "Sending a reply does not stop the script: the scripts follow it with `exit` (or `break`/`return`).",
    docUrl: SL + "#sl.f.send_reply",
  },
  {
    name: "sl_send_reply",
    module: "sl",
    summary: "Sends a stateless reply: no transaction is created or used.",
    details:
      "Used for early rejections before any transaction exists: `483 Too Many Hops` after `mf_process_maxfwd_header()`, `481 Call/Transaction Does Not Exist`, `403 Forbidden - Domain not served` (S-CSCF), `403 SMS routed via SGs only` (S-CSCF when IMS SMS is blocked), `403 Forbidden - Websocket-request received on SIP/<port>`, `404 Not here` for an in-dialog request the P-CSCF cannot route. The sl module remembers nothing about the request: a retransmission runs the script again and gets the same reply; sl only recognises and absorbs the ACK to its own negative reply (by the to-tag it generated).",
    params: [
      { name: "code", doc: "Status code.", as: "code" },
      { name: "reason", doc: "Reason phrase.", as: "reason" },
    ],
    returns: "1 on success, -1 on error.",
    pitfalls:
      "If a transaction already exists for the request (after t_newtran/t_relay or an async suspend), use send_reply()/t_reply() instead, otherwise the stateless reply bypasses the transaction and tm keeps waiting.",
    docUrl: SL + "#sl.f.sl_send_reply",
  },
  {
    name: "sl_reply",
    module: "sl",
    summary: "Alias of sl_send_reply(): a stateless reply.",
    details:
      "Exported by the sl module under both names (same C function). The S-CSCF uses it as `sl_reply(\"500\", \"Could not create transaction\")` when `t_newtran()` fails in `route[PUBLISH]`, and in `route[SUBSCRIBE]` for the same case. (The `402 Payment required` rejections of the Ro charging path use `sl_send_reply`/`send_reply` and are compiled out: WITH_RO is not set.)",
    params: [
      { name: "code", doc: "Status code.", as: "code" },
      { name: "reason", doc: "Reason phrase.", as: "reason" },
    ],
    returns: "1 on success, -1 on error.",
    docUrl: SL,
  },
  {
    name: "sl_reply_error",
    module: "sl",
    summary:
      "Sends a stateless error reply that describes the last internal error (e.g. why t_relay() failed).",
    details:
      "Used right after a failed `t_relay()`: P-CSCF `route[RELAY]`, I-CSCF in-dialog relay and NOTIFY handling, S-CSCF in-dialog relay. The code and reason are derived from Kamailio's internal error (e.g. `500 I'm terribly sorry, server error occurred (...)`, `478 Unresolvable destination`, `477 Unfortunately error on sending to next hop occurred`).",
    returns: "1 on success, -1 on error.",
    docUrl: SL + "#sl.f.sl_reply_error",
  },
];
