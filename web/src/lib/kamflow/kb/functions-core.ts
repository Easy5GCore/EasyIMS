// Routing-flow explanations: core statements and keywords, logging (xlog),
// kex, header/body text operations (textops, textopsx), siputils, record
// routing (rr), maxfwd and sanity, as the EasyIMS CSCF scripts use them
// (internal/ims/templates/kamailio_{pcscf,icscf,scscf}/).
//
// Sources: Kamailio 6.0.x core cookbook and core source (cfg.y, action.c),
// the 6.0.x module docs and source, and the call sites and comments in the
// EasyIMS templates.
import type { FnDoc } from "./types.ts";

const CORE = "https://www.kamailio.org/wikidocs/cookbooks/6.0.x/core/";
const MOD = "https://www.kamailio.org/docs/modules/6.0.x/modules/";

export const coreFunctions: FnDoc[] = [
  /* ------------------------------------------------------------------ */
  /* Core statements                                                    */
  /* ------------------------------------------------------------------ */
  {
    name: "if",
    module: "core",
    summary: "Conditional: runs the first block when the expression is true, otherwise the optional else block.",
    details:
      "Conditions combine function calls, pseudo-variable comparisons (`==`, `!=`, `=~` regex match, `<`, `>`), `!`, `&&` and `||`.\n\n" +
      "A function call is true when it returns a positive value and false when it returns a negative one. A function that returns **0** does not make the condition false: it ends the whole script on the spot (the same as `exit`). That is how, for example, `if (!t_newtran())` absorbs a retransmission without ever entering the block.",
    pitfalls:
      "Unset variables compare as `$null`; compare against `$null` explicitly instead of relying on an empty string. `=~` uses POSIX extended regex and is not anchored unless the pattern has `^`/`$`.",
    docUrl: CORE + "#if",
  },
  {
    name: "else",
    module: "core",
    summary: "The branch of an if statement that runs when the condition is false (also written `else if`).",
    docUrl: CORE + "#if",
  },
  {
    name: "switch",
    module: "core",
    summary:
      "Multi-way branch on an integer or string value; the scripts use it on the result codes of asynchronous Diameter/HTTP operations.",
    details:
      "Typical EasyIMS use: after a suspended Diameter request resumes in its reply route, the result is in an AVP and the script switches on it, e.g. `switch ($avp(s:uaa_return_code))` (I-CSCF, UAR), `$avp(s:maa_return_code)` and `$avp(s:saa_return_code)` (S-CSCF, MAR/SAR), `$avp(s:cca_return_code)`/`$avp(s:cca_result_code)` (S-CSCF, Ro CCR), `$avp(s:aar_return_code)` (P-CSCF, Rx AAR), `$var(n5_rc)` (P-CSCF, the HTTP status of an N5 request to the PCF), `$retcode` after a function.\n\n" +
      "`case` labels are constants; execution continues into the next case unless the case ends with `break`; `default` catches everything else.",
    pitfalls: "A missing `break` falls through into the next case, as in C.",
    docUrl: CORE + "#switch",
  },
  {
    name: "case",
    module: "core",
    summary: "One label of a switch statement; runs when the switched value equals the constant (then continues until break).",
    docUrl: CORE + "#switch",
  },
  {
    name: "default",
    module: "core",
    summary: "The switch label that runs when no case matched.",
    details:
      "In EasyIMS the default branch of a result-code switch is the error path, e.g. `default: t_reply(\"500\", \"Unknown response code from UAR\")` in the I-CSCF.",
    docUrl: CORE + "#switch",
  },
  {
    name: "while",
    module: "core",
    summary: "Loop that repeats its block while the condition is true.",
    details:
      "P-CSCF uses: walking the SDP line by line (`$var(req_sdp_line_num) < $var(req_sdp_lines_count)`) to build Rx/N5 flow descriptions, iterating SDP m-lines with `sdp_iterator_next()`, iterating the `natping` hash table with `sht_iterator_next()` for keepalives, walking SQL result rows (`$dbr(...=>rows)`), and paging N5 registration sessions. A `break` inside the loop leaves it.\n\n" +
      "Core parameter `max_while_loops` caps the iterations: the P-CSCF sets 5000, the I-/S-CSCF keep the default 100. Exceeding it logs `runaway while` and ends the loop with false.",
    docUrl: CORE + "#while",
  },
  {
    name: "break",
    module: "core",
    summary:
      "Leaves the current switch case or while loop; outside of those it ends the current route block and returns to the caller.",
    details:
      "Inside `switch`/`while` it behaves as in C. The P-CSCF main route also uses it on its own, e.g. after `send_reply(\"403\", \"Forbidden - Originating subsequent requests outside dialog not allowed\")`: there it stops processing of the current route block (in request_route, of the request), without forwarding anything.",
    docUrl: CORE + "#break",
  },
  {
    name: "exit",
    module: "core",
    summary: "Stops script execution for the current message immediately.",
    details:
      "Kamailio never forwards a request implicitly: after `exit` in a request route nothing is sent unless the script already relayed or replied. In an onreply route `exit` only stops the script; the reply is still forwarded by tm (use `drop` to suppress it).\n\n" +
      "The scripts end almost every branch with `exit` after `t_relay()`, a reply, or after starting an asynchronous Diameter/HTTP operation (the transaction is then suspended and the result is handled in the named reply route, not after the call).",
    docUrl: CORE + "#exit",
  },
  {
    name: "drop",
    module: "core",
    summary:
      "Stops the script and discards the current message; in an onreply_route the reply is not forwarded.",
    details:
      "EasyIMS uses it only in the P-CSCF reply routes (`MO_reply`, `MO_indialog_reply`, `MT_reply`, `MT_indialog_reply`): when `t_is_retr_async_reply()` says the transaction is still suspended on an Rx AAR or N5 request for an earlier reply, the retransmitted 18x/200 is dropped so rtpengine and the PCRF/PCF are not driven twice. The UE's retransmission timers or tm deliver the reply later.",
    docUrl: CORE + "#drop",
  },
  {
    name: "return",
    module: "core",
    summary: "Ends the current route block and returns to the caller, optionally with a value (bare `return` returns 1).",
    details:
      "The value becomes `$rc`/`$retcode` in the caller, and a `route(X)` call used in a condition is true for positive values. `return(0)` would end the whole script like `exit`. The P-CSCF uses bare `return;` to leave helper routes early, e.g. `route[NATMANAGE]` when there is no SDP or no media-relay marker, and the natping/N5 helpers.",
    docUrl: CORE + "#return",
  },
  {
    name: "route",
    module: "core",
    summary: "Runs a named route[] block as a subroutine and continues after it, unless that block ended the script.",
    details:
      "Route blocks take no arguments; data is passed in variables (`$var`, `$avp`, flags). The call returns the block's `return` value (default 1), available as `$rc`. If the block calls `exit`/`drop` or a function returns 0, the whole script stops.\n\n" +
      "This is the edge in the flowchart between blocks, e.g. P-CSCF request_route -> `route(REQINIT)` -> `route(REGISTER)` / `route(MO)` / `route(MT)` / `route(WITHINDLG)`; S-CSCF -> `route(orig)` / `route(term)` / `route(PSTN_handling)`; I-CSCF -> `route(register)` / `route(initial_request)`.",
    docUrl: CORE + "#route",
  },
  {
    name: "setflag",
    module: "core",
    summary:
      "Sets a message flag (0–31); flags set before the transaction is created are kept on the transaction and visible in its reply and failure routes.",
    details:
      "EasyIMS flag numbers come from defines. P-CSCF: `FLT_MOBILE_ORIG` 1 (the request came from the UE: MO side), `FLT_DIALOG` 2 (the ims_dialog module tracks this dialog: `dlg_flag`), `FLT_NAT` 3 (the UE is behind NAT/alias handling needed), `FLT_RTP` 4 (rtpengine is engaged for this transaction), `FLT_CAPTURE` 5 (HEP capture by siptrace). I-/S-CSCF: `FLT_CAPTURE` 1, `FLT_DIALOG` 2, `FLT_ACCT` 3.\n\n" +
      "The flags drive later decisions: `route[NATMANAGE]` checks `FLT_MOBILE_ORIG` to choose offer/answer direction and `FLT_RTP` on replies; the P-CSCF sets `FLT_DIALOG` for every request except REGISTER/SUBSCRIBE so calls are tracked.",
    params: [{ name: "flag", doc: "Flag number 0–31 (EasyIMS passes FLT_* defines).", as: "flag" }],
    returns: "1.",
    pitfalls:
      "Flags set after the transaction exists (after t_relay/t_newtran) are not copied into it, so reply/failure routes will not see them.",
    docUrl: CORE + "#setflag",
  },
  {
    name: "isflagset",
    module: "core",
    summary: "Tests a message flag (in reply/failure routes: the flag as stored on the transaction).",
    details:
      "Most uses are in the P-CSCF: `isflagset(FLT_MOBILE_ORIG)` in `route[NATMANAGE]` and the main route (MO vs MT direction for rtpengine and the P-Charging-Vector), `isflagset(FLT_RTP)` to know a reply belongs to a transaction where rtpengine was engaged, `isflagset(FLT_NAT)`.",
    params: [{ name: "flag", doc: "Flag number 0–31.", as: "flag" }],
    returns: "1 (true) if set, -1 (false) if not.",
    docUrl: CORE + "#isflagset",
  },
  {
    name: "force_rport",
    module: "core",
    summary:
      "Adds `rport` to the top Via of the received request so replies go back to the source IP and port the request really came from (RFC 3581), as if the UE had asked for it.",
    details:
      "The P-CSCF calls it for requests from the UE (main route, `route[MO_indialog]`, and the MT in-dialog path for requests coming from the callee UE). Without it, replies would go to the address in the Via, which for a UE behind NAT, or with IPsec where the protected client port differs, is not reachable.",
    returns: "1.",
    docUrl: CORE + "#force_rport",
  },
  {
    name: "strempty",
    module: "core",
    summary: "Expression operator: true when its argument evaluates to an empty string.",
    details:
      "P-CSCF: `if (!strempty($(ct{tobody.params})))` copies the Contact header's parameters (e.g. `+sip.instance`, `+g.3gpp.icsi-ref`) into a `C-Params` helper header so they can be restored after the Contact is rewritten. S-CSCF: `if (!strempty($(ou{uri.params})))` re-appends the original Request-URI parameters after the R-URI is rewritten towards a TRF.",
    params: [{ name: "value", doc: "The value tested, usually a variable with a transformation, e.g. the Contact header parameters `$(ct{tobody.params})`." }],
    docUrl: CORE,
  },
  {
    name: "set_reply_close",
    module: "core",
    summary: "Closes the TCP connection after the reply to the current request has been sent.",
    details:
      "Used in the `xhttp:request` and XMLRPC handlers (management/metrics HTTP on loopback). In the XMLRPC route it is only applied for `xmlrpclib` user agents, which wait for EOF before reading the response.",
    returns: "1.",
    docUrl: CORE + "#set_reply_close",
  },
  {
    name: "set_reply_no_connect",
    module: "core",
    summary: "Forbids opening a new TCP connection to send the reply: if the original connection is gone the reply is dropped.",
    details: "Set before `dispatch_rpc()` in the I-/S-CSCF XMLRPC route (inactive: WITH_XMLRPC is not defined by EasyIMS).",
    returns: "1.",
    docUrl: CORE + "#set_reply_no_connect",
  },

  /* ------------------------------------------------------------------ */
  /* Core expression keywords                                           */
  /* ------------------------------------------------------------------ */
  {
    name: "uri",
    module: "core",
    summary: "Core keyword for the current Request-URI in conditions (`uri == myself`, `uri =~ \"tel:.*\"`).",
    details:
      "`uri == myself` is true when the R-URI's host (and port) is one of this instance's listen addresses or `alias=` names. EasyIMS uses it for: OPTIONS keepalives addressed to the node itself (`options_reply()`), NOTIFY to the P-CSCF (reg-event, `route[NOTIFY]`), initial INVITE/REGISTER aimed at the P-CSCF, and in the S-CSCF to decide the terminating case (`uri == myself || $rd == NETWORKNAME || uri =~ \"tel:.*\"`) and, in `FINAL_TERM`, that a R-URI still pointing at itself after `lookup()` means the user is not reachable.",
    pitfalls:
      "The IMS domain itself is not an alias of the S-CSCF, which is why the S-CSCF also compares `$rd` with NETWORKNAME.",
    docUrl: CORE + "#uri",
  },
  {
    name: "myself",
    module: "core",
    summary: "Core keyword matching any local listen address or configured alias of this Kamailio instance.",
    details:
      "Aliases in EasyIMS: P-CSCF `pcscf.<domain>`, I-CSCF `<domain>` and `icscf.<domain>`, S-CSCF `scscf.<domain>`, plus each listen IP. Compared with `uri` (Request-URI) or `src_ip` (source address of the message).",
    docUrl: CORE + "#myself",
  },
  {
    name: "src_ip",
    module: "core",
    summary: "Core keyword for the source IP address of the received message (same value as `$si`).",
    details:
      "P-CSCF `WITH_ANTIFLOOD` block: `src_ip != myself` excludes looped-back local traffic from pike flood detection (inactive unless WITH_ANTIFLOOD is set). I-/S-CSCF `route[XMLRPC]`: only `XMLRPC_WHITELIST_*` sources may use XMLRPC (inactive: WITH_XMLRPC not set).",
    docUrl: CORE + "#src_ip",
  },
  {
    name: "status",
    module: "core",
    summary: "Core keyword for the status code of the reply being processed, used in onreply routes (`status =~ \"[12][0-9][0-9]\"`).",
    details:
      "P-CSCF `MO_reply`/`MO_indialog_reply` and rtp.cfg: `status =~ \"[456][0-9][0-9]\"` (call failed: release Rx/N5 and rtpengine), `status =~ \"[12][0-9][0-9]\"` (progress/success), and the list `^(404|408|410|416|481|482|483|484|485|502|604)$` of errors that end an in-dialog session.",
    pitfalls: "Not anchored unless the pattern contains ^ and $; prefer t_check_status() inside tm routes.",
    docUrl: CORE + "#status",
  },
  {
    name: "proto",
    module: "core",
    summary: "Core keyword for the transport of the received message (UDP, TCP, TLS, SCTP, WS, WSS).",
    details:
      "Only in the P-CSCF `WITH_WEBSOCKET` guard (`proto == WS || proto == WSS`): a request on the WebSocket port that did not arrive over WebSocket gets `403`. EasyIMS does not set WITH_WEBSOCKET, so the guard is inactive.",
    docUrl: CORE + "#proto",
  },

  /* ------------------------------------------------------------------ */
  /* xlog                                                               */
  /* ------------------------------------------------------------------ */
  {
    name: "xlog",
    module: "xlog",
    summary: "Writes a log line at the given level with pseudo-variables expanded.",
    details:
      "Form `xlog(\"L_LEVEL\", \"text $rm $ru ...\\n\")`; without a level it logs at L_ERR. EasyIMS runs with `debug=2`, so L_ALERT, L_ERR, L_WARN, L_NOTICE and L_INFO lines are written and L_DBG lines are not. Every line carries the log_prefix `{<message type> <CSeq> <Call-ID> <current route>}` and the `<script>:` module tag, goes to syslog/journald as `pcscf`, `icscf` or `scscf`, and appears in EasyIMS's live logs and SIP traces.",
    params: [
      { name: "level", doc: "L_ALERT, L_BUG, L_CRIT, L_ERR, L_WARN, L_NOTICE, L_INFO or L_DBG.", as: "level" },
      { name: "format", doc: "Text with pseudo-variables; needs its own \\n.", as: "format" },
    ],
    returns: "1.",
    pitfalls: "An L_DBG line never shows at debug=2. Printing large SDP or JSON bodies on every message is costly under load.",
    docUrl: MOD + "xlog.html#xlog.f.xlog",
  },
  {
    name: "xnotice",
    module: "xlog",
    summary: "Logs at L_NOTICE (always visible at EasyIMS's debug=2).",
    details:
      "The P-CSCF uses it for its readable trace of each message: method, R-URI, `$du`, source and received address, Route-URI, Contact, and in NATMANAGE the direction (mo/mt, upstream/downstream) and the rtpengine offer/answer flags.",
    params: [{ name: "format", doc: "The text to log, with variables expanded; it needs its own \\n.", as: "format" }],
    returns: "1.",
    docUrl: MOD + "xlog.html#xlog.f.xnotice",
  },
  {
    name: "xwarn",
    module: "xlog",
    summary: "Logs at L_WARN.",
    params: [{ name: "format", doc: "The text to log, with variables expanded; it needs its own \\n.", as: "format" }],
    returns: "1.",
    docUrl: MOD + "xlog.html#xlog.f.xwarn",
  },
  {
    name: "xdbg",
    module: "xlog",
    summary: "Logs at L_DBG; suppressed at EasyIMS's debug=2.",
    params: [{ name: "format", doc: "The text to log, with variables expanded; it needs its own \\n.", as: "format" }],
    returns: "1.",
    docUrl: MOD + "xlog.html#xlog.f.xdbg",
  },

  /* ------------------------------------------------------------------ */
  /* kex                                                                */
  /* ------------------------------------------------------------------ */
  {
    name: "setdebug",
    module: "kex",
    summary: "Changes the log level of the current Kamailio process only, until resetdebug().",
    details:
      "P-CSCF natping event: before `ipsec_destroy_by_contact()`/`pcscf_unregister()` of a UE that missed 10 keepalives it raises the level to 9. EasyIMS guards it with `WITH_DEBUG` (\"debug level 9 logs IMS security data\"), which is not defined, so the call is inactive.",
    params: [{ name: "level", doc: "Debug level (EasyIMS: \"9\").", values: {"9":"the highest debug level, so every log line of this message's processing is printed."} }],
    returns: "1.",
    docUrl: MOD + "kex.html#kex.f.setdebug",
  },
  {
    name: "resetdebug",
    module: "kex",
    summary: "Restores the process log level to the global `debug` value after setdebug().",
    details: "Paired with `setdebug(\"9\")` in the P-CSCF natping event; inactive without WITH_DEBUG.",
    returns: "1.",
    docUrl: MOD + "kex.html#kex.f.resetdebug",
  },
  {
    name: "isdsturiset",
    module: "kex",
    summary: "True when the destination URI ($du) is set.",
    details:
      "P-CSCF `route[WITHINDLG]`: after `loose_route()`, if there is no next Route hop (`$du` empty) the request goes to the R-URI, i.e. the UE's Contact, so `handle_ruri_alias()` restores the real source address/transport from the `alias` parameter.",
    returns: "1 (true) if $du is set, -1 otherwise.",
    docUrl: MOD + "kex.html#kex.f.isdsturiset",
  },

  /* ------------------------------------------------------------------ */
  /* textops / textopsx                                                 */
  /* ------------------------------------------------------------------ */
  {
    name: "is_method",
    module: "textops",
    summary: "Tests the SIP method; several methods can be given separated by `|` (for replies: the method in CSeq).",
    details:
      "The main dispatcher in every script: e.g. `is_method(\"REGISTER\")`, `is_method(\"INVITE|SUBSCRIBE|REFER\")` (dialog-forming: record-route), `is_method(\"BYE|PRACK\")`, `is_method(\"CANCEL\")`, `is_method(\"ACK\")`, `is_method(\"OPTIONS\")`, `is_method(\"NOTIFY\")`, `is_method(\"MESSAGE\")` (SMS over IMS).",
    params: [{ name: "method", doc: "Method name or `|`-separated list.", as: "methods" }],
    returns: "1 (true) on match, -1 otherwise.",
    docUrl: MOD + "textops.html#textops.f.is_method",
  },
  {
    name: "is_present_hf",
    module: "textops",
    summary: "True when the message has at least one header with the given name.",
    details:
      "Examples: P-CSCF `is_present_hf(\"Contact\")` (REGISTER without Contact gets 403), `P-Visited-Network-ID`, `Feature-Caps` (TRF), `P-Access-Network-Info` (the access type: decides Rx vs N5 for the UE), `Security-Client`; S-CSCF `P-Asserted-Identity` (add one if missing), `Privacy`, `P-Early-Media`.",
    params: [{ name: "name", doc: "Header name (compact forms are matched too).", as: "header" }],
    returns: "1 (true) if present, -1 otherwise.",
    pitfalls: "Headers added in the same pass with append_hf() are not visible to it until msg_apply_changes().",
    docUrl: MOD + "textops.html#textops.f.is_present_hf",
  },
  {
    name: "append_hf",
    module: "textops",
    summary: "Adds a header line after the last header of the message being forwarded.",
    details:
      "The text must end with `\\r\\n`; pseudo-variables are expanded. EasyIMS examples: P-CSCF REGISTER `Supported: path`/`Require: path` and `Path: <sip:term@...;lr>` (so MT requests come back through this P-CSCF), `P-Visited-Network-ID`, `Feature-Caps: ...;+g.3gpp.trf=...` towards the TRF, `C-Params` for Contact parameters; S-CSCF `P-Asserted-Identity: <sip:$fU@$fd>` when none was asserted.",
    params: [{ name: "txt", doc: "Full header line(s) ending in CRLF.", as: "hfline" }],
    returns: "1 on success, -1 on error.",
    pitfalls:
      "The change is a pending edit (a lump): `$hdr()`, `is_present_hf()` and other readers still see the original message until `msg_apply_changes()`. Removing and re-adding the same header in one pass therefore works, but reading it back does not.",
    docUrl: MOD + "textops.html#textops.f.append_hf",
  },
  {
    name: "insert_hf",
    module: "textops",
    summary: "Adds a header line before the first header of the message being forwarded.",
    details:
      "The text must end with `\\r\\n`; pseudo-variables are expanded. The TAS (route CONF_DIAL_OUT) puts `Route: <sip:orig@<S-CSCF>;lr>` first, so the S-CSCF sees the Route it must process before any other header.",
    params: [{ name: "txt", doc: "Full header line(s) ending in CRLF.", as: "hfline" }],
    returns: "1 on success, -1 on error.",
    pitfalls: "Like append_hf(), a pending edit: readers see it only after msg_apply_changes().",
    docUrl: MOD + "textops.html#textops.f.insert_hf",
  },
  {
    name: "remove_hf",
    module: "textops",
    summary: "Removes every header with the given name from the message being forwarded.",
    details:
      "The scripts often rebuild a header: read it, `remove_hf()` it, then `append_hf()` an edited copy. P-CSCF uses:\n" +
      "- MO requests from the UE: drop `P-Asserted-Identity`/`P-Preferred-Identity` (the P-CSCF asserts the identity itself); remove `Security-Verify` and strip the `sec-agree` option-tag from `Require`/`Proxy-Require` (Gm security is local to the UE–P-CSCF hop, TS 33.203 / RFC 3329), re-adding the headers only if other tags remain; replace `Feature-Caps` to add the TRF (`+g.3gpp.trf`); remove `Contact`/`C-Params` when the Contact is rebuilt.\n" +
      "- REGISTER: replace `Supported`/`Require` to add `path`; in the 401 towards the UE, rebuild `WWW-Authenticate` without the `ck`/`ik` parameters (the P-CSCF keeps the keys for the IPsec SAs and never forwards or logs them).\n" +
      "- MT: rewrite `Require`/`Supported` (precondition option-tags). `P-Route` and the SBC Contact rewrite only run with WITH_SBC (not set).\n" +
      "S-CSCF: `P-Asserted-Identity` when `Privacy: id` is requested.",
    params: [{ name: "name", doc: "Header name.", as: "header" }],
    returns: "Number of removed headers (true) or -1 if none was found.",
    pitfalls: "Like append_hf(), the removal is only visible to readers after msg_apply_changes().",
    docUrl: MOD + "textops.html#textops.f.remove_hf",
  },
  {
    name: "remove_hf_re",
    module: "textops",
    summary: "Removes every header whose name matches a regular expression.",
    details:
      "TAS: `remove_hf_re(\"^X-EasyIMS-VM\")` removes X-EasyIMS-VM, X-EasyIMS-VM-Box and X-EasyIMS-VM-Why from every incoming INVITE, so only the TAS's own voicemail routes say which mailbox a call reaches.",
    params: [{ name: "re", doc: "Regular expression matched against header names.", as: "regex" }],
    returns: "Number of removed headers (true) or -1 if none matched.",
    pitfalls: "Like remove_hf(), the removal is only visible to readers after msg_apply_changes().",
    docUrl: MOD + "textops.html#textops.f.remove_hf_re",
  },
  {
    name: "subst_hf",
    module: "textops",
    summary: "Applies a sed-style substitution to the value of a named header.",
    details:
      "P-CSCF rtp.cfg (precondition/timer clean-up for UEs that do not support them): `subst_hf(\"Require\", \"/,\\\\s*timer//\", \"g\")` and `subst_hf(\"Require\", \"/timer\\\\s*,\\\\s*//\", \"g\")` remove the `timer` option-tag from Require.",
    params: [
      { name: "hf", doc: "Header name.", as: "header" },
      { name: "subexp", doc: "`/regex/replacement/flags` expression.", as: "subst" },
      { name: "flags", doc: "Which header instances: `a` all, `f` first, `l` last.", values: {"g":"the module only recognises f (first header) and l (last header); any other letter, such as this g, means every header of that name."} },
    ],
    returns: "1 if a substitution was made, -1 otherwise.",
    pitfalls:
      "EasyIMS passes \"g\", which is not a documented value; the module treats anything other than `f` or `l` as all headers, so it works like `a`. The regex itself has no `g` flag, so only the first match inside each header value is replaced.",
    docUrl: MOD + "textops.html#textops.f.subst_hf",
  },
  {
    name: "has_body",
    module: "textops",
    summary: "True when the message has a non-empty body, optionally of a given content type.",
    details:
      "The scripts test `has_body(\"application/sdp\")` before media handling: rtpengine offer/answer in NATMANAGE, Rx AAR / N5 authorization on 180/183/200 with SDP, early-media checks in the S-CSCF (`18x` with SDP and no `P-Early-Media`).",
    params: [{ name: "mime", doc: "Optional content type, e.g. `application/sdp`.", as: "mime" }],
    returns: "1 (true) if a matching body exists, -1 otherwise.",
    pitfalls: "With a type it checks the top-level Content-Type: SDP inside a multipart body does not match `application/sdp`.",
    docUrl: MOD + "textops.html#textops.f.has_body",
  },
  {
    name: "search",
    module: "textops",
    summary: "Searches the whole message (headers and body) for a regular expression.",
    details:
      "EasyIMS uses it to recognise reg-event traffic: `search(\"^(Event|o)([ \\\\t]*):([ \\\\t]*)reg\")` matches an `Event: reg` header (or its compact form `o:`) in NOTIFY at the I-CSCF and in SUBSCRIBE/PUBLISH at the S-CSCF, which then go to the registrar's reg-event handling.",
    params: [{ name: "re", doc: "POSIX extended regex, case-insensitive, `^`/`$` match at line boundaries.", as: "regex" }],
    returns: "1 (true) on match, -1 otherwise.",
    docUrl: MOD + "textops.html#textops.f.search",
  },
  {
    name: "in_list",
    module: "textops",
    summary: "True when a value equals one of the items of a separator-delimited list.",
    details:
      "P-CSCF N5 registration sessions (`route[N5_REG_NOTIFY]`, WITH_N5_REG): when a reg-event NOTIFY arrives, the script collects the hosts of the UE's still-active contacts and of its terminated contacts; for each terminated host that is `!in_list(host, active_hosts, \",\")` it deletes the stored N5 registration session for that UE address (\"de-registered by the network\").",
    params: [
      { name: "subject", doc: "The value to look for (EasyIMS: `$var(n5x_host)`)." },
      { name: "list", doc: "The list (EasyIMS: `$var(n5x_active)`, hosts each followed by a comma)." },
      { name: "separator", doc: "One-character separator (\",\").", values: {",":"the list items are separated by commas."} },
    ],
    returns: "1 (true) if the subject is one of the items, -1 otherwise.",
    pitfalls: "Matching is exact per item (no prefix or case folding); an IPv6 host must be written the same way in both lists.",
    docUrl: MOD + "textops.html#textops.f.in_list",
  },
  {
    name: "append_to_reply",
    module: "textops",
    summary: "Queues a header to be added to the next reply this instance generates locally for the request.",
    details:
      "S-CSCF: `Retry-After: 30` on the 503 sent when every PSTN gateway failed, `Contact: <sip:$Ri:$Rp>` on local replies; I-CSCF: `Allow: INVITE,SUBSCRIBE,MESSAGE,INFO,PUBLISH,CANCEL` on the 406 for a method it does not accept.",
    params: [{ name: "txt", doc: "Header line(s) ending in CRLF.", as: "hfline" }],
    returns: "1 on success, -1 on error.",
    docUrl: MOD + "textops.html#textops.f.append_to_reply",
  },
  {
    name: "set_reply_body",
    module: "textops",
    summary: "Sets the body and Content-Type of the next locally generated reply.",
    details:
      "S-CSCF `route[EMERGENCY]` (pstn.cfg.tmpl): EasyIMS does not route emergency calls (ADR 0020). An emergency request is answered with `380 Alternative Service` whose body is the 3GPP `application/3gpp-ims+xml` document `<ims-3gpp><alternative-service><type>emergency</type>...`, telling the UE to retry as an emergency call over another domain.",
    params: [
      { name: "text", doc: "Body text.", as: "format" },
      { name: "content_type", doc: "Content-Type of the body.", as: "mime" },
    ],
    returns: "1 on success, -1 on error.",
    ims: "TS 24.229 §5.1.6.1 / Annex: 380 (Alternative Service) with an IM CN subsystem XML body of type \"emergency\".",
    docUrl: MOD + "textops.html#textops.f.set_reply_body",
  },
  {
    name: "msg_apply_changes",
    module: "textopsx",
    summary:
      "Applies all pending edits (added/removed headers, rewritten SDP) to the message buffer and re-parses it, so later reads see the new content.",
    details:
      "EasyIMS needs it where it reads back what it just wrote: after rebuilding `Path`/`Require` in REGISTER, after header changes in MO/MT before reading them again, and in the P-CSCF reply routes after `rtpengine_manage()` so `$sdp(...)` returns rtpengine's rewritten address/port when building the Rx or N5 flow description (otherwise the PCF/PCRF authorises the wrong port and the UE's uplink media is dropped by the user plane). INVITEs get their `P-Charging-Vector` only after the last `msg_apply_changes()`, because icid-generated-at is filled from the send socket.",
    returns: "1 on success; -1 if the new buffer could not be built (old content kept). If the rebuilt message fails to parse, script execution stops.",
    pitfalls:
      "Upstream documents it for request_route before the transaction exists and for the core reply route, not for tm onreply routes. EasyIMS deliberately calls it in tm onreply routes; its comments record that the reply path (generate_res_buf_from_sip_res) was checked in the source and is safe there.",
    docUrl: MOD + "textopsx.html#textopsx.f.msg_apply_changes",
  },

  /* ------------------------------------------------------------------ */
  /* siputils                                                           */
  /* ------------------------------------------------------------------ */
  {
    name: "has_totag",
    module: "siputils",
    summary: "True when the To header has a tag, i.e. the request is inside an established (or early) dialog.",
    details:
      "Splits in-dialog from initial requests: the P-CSCF and I-CSCF go to their in-dialog handling (`route[WITHINDLG]`, loose_route relay); REQINIT refuses new dialogs during shutdown (`!has_totag()` with `shutdownmode`); rtp.cfg NATMANAGE treats in-dialog requests differently from initial ones.",
    returns: "1 (true) if a To-tag is present, -1 otherwise.",
    docUrl: MOD + "siputils.html",
  },
  {
    name: "is_request",
    module: "siputils",
    summary: "True when the message being processed is a request.",
    details: "Used in route blocks shared by requests and replies, chiefly P-CSCF `route[NATMANAGE]` (offer vs answer, logging).",
    returns: "1 (true) for a request, -1 for a reply.",
    docUrl: MOD + "siputils.html#siputils.f.is_request",
  },
  {
    name: "is_reply",
    module: "siputils",
    summary: "True when the message being processed is a reply.",
    details: "Same use as is_request(): direction logic in the shared P-CSCF media routes.",
    returns: "1 (true) for a reply, -1 for a request.",
    docUrl: MOD + "siputils.html#siputils.f.is_reply",
  },
  {
    name: "options_reply",
    module: "siputils",
    summary: "Answers an OPTIONS request addressed to this server (no user part) statelessly with 200 OK and the configured capabilities.",
    details:
      "All three CSCFs: `if (is_method(\"OPTIONS\") && (uri==myself)) { options_reply(); exit; }` answers keepalive/health OPTIONS pings to the node itself.",
    returns: "1 on success; -1 if the request is not an OPTIONS to the server itself (it sends 500 on internal errors).",
    docUrl: MOD + "siputils.html#siputils.f.options_reply",
  },
  {
    name: "tel2sip2",
    module: "siputils",
    summary: "Converts a tel: URI to a sip: URI (`sip:<number>@<host>;user=phone`), following RFC 3966/3261 more strictly than tel2sip().",
    details:
      "S-CSCF: `if ($ru =~ \"^tel:\" && tel2sip2(\"$ru\", \"$fd\", \"$ru\") < 0)` rewrites a tel: R-URI to a SIP URI in the caller's domain before further routing (visual separators removed, phone-context handled); failure is only logged.",
    params: [
      { name: "uri", doc: "The tel: URI (EasyIMS: `$ru`)." },
      { name: "hostpart", doc: "Host for the SIP URI (EasyIMS: `$fd`, the From domain)." },
      { name: "result", doc: "Where to store the result (EasyIMS: `$ru`).", as: "pvname" },
    ],
    returns: "1 on success, and also when the URI is not a tel: URI (left unchanged); -1 on error.",
    docUrl: MOD + "siputils.html#siputils.f.tel2sip2",
  },

  /* ------------------------------------------------------------------ */
  /* rr                                                                 */
  /* ------------------------------------------------------------------ */
  {
    name: "loose_route",
    module: "rr",
    summary:
      "Processes the Route header set (RFC 3261 §16.12): removes this proxy's own Route entry and sets the next hop ($du) from the next Route, if any.",
    details:
      "Called early for requests that carry Route headers: in-dialog requests (P-CSCF `WITHINDLG`, I-CSCF and S-CSCF in-dialog paths) and initial requests with a pre-loaded route set (the UE's Service-Route/P-CSCF route). In the S-CSCF it also sets `$route_uri`, whose user part (`orig`, `mo`, `mt`, `term`...) tells the script which leg the request belongs to.\n\n" +
      "EasyIMS comments document two live issues around it: in-dialog requests for PSTN calls can arrive with the R-URI pointing at the S-CSCF's own Record-Route (loop protection right after the call), and the I-CSCF must call it before relaying in-dialog traffic or `$du` stays unset and the relay fails with 477.",
    returns:
      "1 the next hop comes from the route set; 2 from an outbound flow token; -1 no Route header, or an initial request whose only Route was this proxy (removed, normal routing applies); -2 broken flow token; -3 pre-loaded route set handled.",
    pitfalls: "Several scripts call it without testing the result, as a normalisation step; the decision is then taken from $du/$route_uri.",
    docUrl: MOD + "rr.html#rr.f.loose_route",
  },
  {
    name: "record_route",
    module: "rr",
    summary: "Inserts a Record-Route header for this proxy so the rest of the dialog passes through it.",
    details:
      "Called for dialog-forming requests (`is_method(\"INVITE|SUBSCRIBE|REFER\")`) at the P-CSCF and S-CSCF. With the rr settings EasyIMS uses (`add_username` 1, `custom_user_avp` `$avp(RR_CUSTOM_USER_AVP)`, `append_fromtag` 1, `enable_full_lr` 1) the entry looks like `<sip:mo@<ip>:<port>;lr=on;ftag=...>`: the user part is `mo` or `mt` (set just before the call), so later in-dialog requests reveal which leg they belong to via `$route_uri`, and the ftag lets `is_direction()` tell caller from callee.",
    returns: "1 on success, -1 on error.",
    ims: "The P-CSCF and S-CSCF must remain in the path of every request of an IMS dialog (TS 24.229 §5.2.6.3, §5.4.3.2).",
    docUrl: MOD + "rr.html#rr.f.record_route",
  },
  {
    name: "add_rr_param",
    module: "rr",
    summary: "Adds a URI parameter to the Record-Route entry this proxy inserts for the request.",
    details:
      "P-CSCF rtp.cfg: the `ENC_*`/`DEC_*` media-mode routes add `;rm=1`…`;rm=8` (SRTP, WebSocket RTP, plain RTP encode/decode variants) alongside the rtpengine offer/answer flags, so in-dialog requests still know how media must be relayed. Can be called before or after `record_route()`.",
    params: [{ name: "param", doc: "Parameter in `;name=value` form." }],
    returns: "1 on success, -1 on error.",
    docUrl: MOD + "rr.html#rr.f.add_rr_param",
  },
  {
    name: "check_route_param",
    module: "rr",
    summary: "Tests the parameters of this proxy's own Route entry (after loose_route) against a regex.",
    details:
      "P-CSCF `route[NATMANAGE]`: `check_route_param(\"rm=\")` is true for in-dialog requests of a dialog whose Record-Route carried a media-mode marker; together with `FLT_RTP` it decides whether rtpengine has to handle the request/reply at all (`if (!check_route_param(\"rm=\") && !isflagset(FLT_RTP)) return;`).",
    params: [{ name: "re", doc: "Regular expression matched against the Route URI parameters.", as: "regex" }],
    returns: "1 (true) on match, -1 otherwise.",
    pitfalls:
      "Documented for request routes and only meaningful after loose_route() on the same request; for a reply there is no local Route to check, which is why NATMANAGE also tests the transaction flag FLT_RTP.",
    docUrl: MOD + "rr.html#rr.f.check_route_param",
  },
  {
    name: "is_direction",
    module: "rr",
    summary: "Tells whether an in-dialog request flows from caller to callee (\"downstream\") or back (\"upstream\"), using the ftag in the Route.",
    details:
      "P-CSCF `route[NATMANAGE]` logs the direction for each in-dialog message. Relies on `append_fromtag` 1 (set) and on `loose_route()` having run for the request.",
    params: [{ name: "dir", doc: "\"downstream\" or \"upstream\".", values: {"downstream":"the request travels in the same direction as the dialog's initial request (from the caller towards the callee); upstream would be the other way."} }],
    returns: "1 (true) if the direction matches, -1 otherwise.",
    docUrl: MOD + "rr.html#rr.f.is_direction",
  },

  /* ------------------------------------------------------------------ */
  /* maxfwd, sanity                                                     */
  /* ------------------------------------------------------------------ */
  {
    name: "mf_process_maxfwd_header",
    module: "maxfwd",
    summary: "Decrements Max-Forwards (or adds it with the given value if missing) and fails when it has reached 0.",
    details:
      "First check in every `route[REQINIT]`: `if (!mf_process_maxfwd_header(\"10\")) { sl_send_reply(\"483\", \"Too Many Hops\"); exit; }`. Stops routing loops between the CSCFs, the TAS and the PSTN gateway (EasyIMS hit such a loop on in-dialog ACKs to a PSTN call before the S-CSCF self-route fix).",
    params: [{ name: "max_value", doc: "Value for a missing header (EasyIMS: 10).", values: {"10":"a request without Max-Forwards gets Max-Forwards: 10; one that has the header is decremented instead, and at 0 the function fails (the script answers 483 Too Many Hops)."} }],
    returns: "2 header added, 1 decremented; -1 the value was already 0 (reply 483); -2 error.",
    docUrl: MOD + "maxfwd.html#maxfwd.f.mf_process_maxfwd_header",
  },
  {
    name: "sanity_check",
    module: "sanity",
    summary: "Runs structural checks on the request and rejects malformed messages.",
    details:
      "All CSCFs call `sanity_check(\"1511\", \"7\")`. 1511 = 1 R-URI SIP version + 2 R-URI scheme + 4 required headers + 32 CSeq method + 64 CSeq value + 128 Content-Length + 256 Expires value + 1024 parse URIs; the URI mask 7 = Request-URI + From + To. Proxy-Require (512) and digest credential (2048) checks are left out: IMS UEs send `Proxy-Require: sec-agree`, which this proxy would otherwise reject.\n\n" +
      "With the module's default `autodrop` 1 (P-CSCF, I-CSCF) a failed check makes the module answer (e.g. 400) and return 0, which ends the script before the `if` body runs. The S-CSCF sets `autodrop` 0: the function returns -1 and the script logs \"Malformed SIP message\" and exits.",
    params: [
      { name: "msg_checks", doc: "Bitmask of message checks (EasyIMS: 1511).", values: {"1511":"1 + 2 + 4 + 32 + 64 + 128 + 256 + 1024: the R-URI SIP version (1), the R-URI scheme (2), the required headers are present (4), the CSeq method matches (32), the CSeq number is valid (64), Content-Length matches the body (128), Expires values are valid (256) and every URI parses (1024). Not checked: Via SIP version (8), Via protocol (16), Proxy-Require (512) and the rest."} },
      { name: "uri_checks", doc: "Bitmask of URIs to parse (EasyIMS: 7).", values: {"7":"1 + 2 + 4: parse the Request-URI (1), the From URI (2) and the To URI (4); the Contact URI (8) is not checked here."} },
    ],
    returns: "1 all checks passed; -1 failed (autodrop 0); 0 failed and already rejected (autodrop 1: script ends).",
    docUrl: MOD + "sanity.html#sanity.f.sanity_check",
  },
];
