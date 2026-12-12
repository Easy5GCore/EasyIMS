// The Kamailio script language itself: operators, keywords, core names,
// log levels, and the fixed-key pseudo-variables ($uac_req(ouri),
// $expires(min)...) the CSCF scripts read. Sources: Kamailio 6.0.5 core
// (cfg.y, rvalue.c, re.c) and module sources (pv, uac, htable, sdpops,
// nghttp2, jsonrpcs, ims_dialog, kex/selects).
import type { NameDoc } from "./types.ts";

export const operators: NameDoc[] = [
  { type: "op", name: "==", summary: "Equals. Compares as numbers when both sides are numbers, otherwise as text (case-sensitive). Compared with `$null`, it is true when the variable is not set." },
  { type: "op", name: "!=", summary: "Not equal (the opposite of ==). Compared with `$null`, it is true when the variable has a value." },
  { type: "op", name: "=~", summary: "Matches a regular expression: true when the text on the left contains a match for the pattern on the right. Kamailio uses POSIX extended regular expressions, case-insensitive; the pattern is not anchored unless it uses ^ and $." },
  { type: "op", name: "!~", summary: "Does not match the regular expression on the right (POSIX extended, case-insensitive)." },
  { type: "op", name: "<", summary: "Less than (numbers)." },
  { type: "op", name: ">", summary: "Greater than (numbers)." },
  { type: "op", name: "<=", summary: "Less than or equal (numbers)." },
  { type: "op", name: ">=", summary: "Greater than or equal (numbers)." },
  { type: "op", name: "&&", summary: "And: true only when both sides are true. The right side is not evaluated when the left side is false (so a function on the right is not called)." },
  { type: "op", name: "||", summary: "Or: true when either side is true. The right side is not evaluated when the left side is already true." },
  { type: "op", name: "!", summary: "Not: turns true into false and false into true. Before a function call it means \"the function failed or returned false\"." },
  { type: "op", name: "+", summary: "Adds two numbers, or joins two pieces of text when either side is text." },
  { type: "op", name: "-", summary: "Subtracts the right number from the left one (in front of a number: minus)." },
  { type: "op", name: "*", summary: "Multiplies two numbers." },
  { type: "op", name: "/", summary: "Divides the left number by the right one; integer division, the fraction is dropped." },
  { type: "op", name: "%", summary: "The remainder of an integer division." },
  { type: "op", name: "|", summary: "Bitwise OR: combines the bits of two numbers (used to add flag bits together)." },
  { type: "op", name: "&", summary: "Bitwise AND: keeps the bits set in both numbers." },
  { type: "op", name: "^", summary: "Bitwise XOR." },
  { type: "op", name: "~", summary: "Bitwise NOT." },
  { type: "op", name: "=", summary: "Assigns the value on the right to the variable on the left. Assigning `$null` deletes the variable (for an AVP, an htable item, a header-backed variable...)." },
  { type: "op", name: ":=", summary: "Assigns, replacing every existing value (for AVPs, which can otherwise hold a stack of values)." },
  { type: "op", name: "+=", summary: "Adds to the existing value." },
  { type: "op", name: "++", summary: "Increments the variable by one." },
  { type: "op", name: "--", summary: "Decrements the variable by one." },
];

export const keywords: NameDoc[] = [
  { type: "keyword", name: "if", summary: "Runs the block that follows only when the condition is true; `else` gives the block for false." },
  { type: "keyword", name: "else", summary: "The block run when the if-condition is false." },
  { type: "keyword", name: "while", summary: "Repeats the block as long as the condition stays true (Kamailio stops a loop after max_while_loops iterations)." },
  { type: "keyword", name: "switch", summary: "Picks the `case` whose value equals the expression; without a matching case it runs `default` (or nothing)." },
  { type: "keyword", name: "case", summary: "One value of a switch: the statements after it run when the switched expression equals this value, and continue into the next case unless a `break` stops them." },
  { type: "keyword", name: "default", summary: "The switch branch taken when no case value matches." },
  { type: "keyword", name: "break", summary: "Leaves the switch (or while loop) it is in. Outside a switch or loop it ends the current route, like return." },
  { type: "keyword", name: "exit", summary: "Stops processing this message completely: no further route runs. Whatever was already relayed or replied stays done; if nothing was, the request is silently dropped (stateless)." },
  { type: "keyword", name: "drop", summary: "Stops processing and discards the message: in a transaction reply route a provisional (1xx) reply is not passed on (tm ignores drop for final replies, built without TM_ONREPLY_FINAL_DROP_OK); in a branch route the branch is not sent." },
  { type: "keyword", name: "return", summary: "Leaves the current route and goes back to the route that called it, with an optional return value: positive means true, negative false, and 0 stops the whole script like exit." },
  { type: "keyword", name: "route", summary: "Runs another route block (a sub-routine) and then continues here, unless that route exits. Its return value can be tested: `if (route(X))`." },
  { type: "keyword", name: "defined", summary: "True when the variable has a value (is not $null)." },
];

export const coreNames: NameDoc[] = [
  { type: "core", name: "method", summary: "The method of the message being processed (for SIP: INVITE, REGISTER...; in an `event_route[xhttp:request]`, the HTTP method such as GET)." },
  { type: "core", name: "WS", summary: "The WebSocket transport (SIP over WebSocket, RFC 7118), as compared with `proto`." },
  { type: "core", name: "WSS", summary: "The secure WebSocket transport (SIP over WebSocket over TLS), as compared with `proto`." },
  { type: "core", name: "UDP", summary: "The UDP transport, as compared with `proto`." },
  { type: "core", name: "TCP", summary: "The TCP transport, as compared with `proto`." },
  { type: "core", name: "TLS", summary: "The TLS transport, as compared with `proto`." },
  { type: "core", name: "af", summary: "The address family of the received message: INET (IPv4) or INET6 (IPv6)." },
  { type: "core", name: "INET", summary: "IPv4, as compared with `af`." },
  { type: "core", name: "INET6", summary: "IPv6, as compared with `af`." },
  { type: "core", name: "dst_ip", summary: "The local IP address the message was received on (same as `$Ri`)." },
];

export const logLevels: NameDoc[] = [
  { type: "level", name: "L_ALERT", summary: "Alert level: the most severe; always logged." },
  { type: "level", name: "L_BUG", summary: "Bug level: an internal inconsistency; always logged." },
  { type: "level", name: "L_CRIT", summary: "Critical level; always logged." },
  { type: "level", name: "L_ERR", summary: "Error level: something failed; logged at EasyIMS's debug=2." },
  { type: "level", name: "L_WARN", summary: "Warning level: unusual but handled; logged at EasyIMS's debug=2." },
  { type: "level", name: "L_NOTICE", summary: "Notice level: a normal but significant event; logged at EasyIMS's debug=2." },
  { type: "level", name: "L_INFO", summary: "Informational level: the normal progress of a request; logged at EasyIMS's debug=2." },
  { type: "level", name: "L_DBG", summary: "Debug level: detail for troubleshooting; NOT logged at EasyIMS's debug=2, so these lines are normally silent." },
];

/** Fixed-key pseudo-variables: type "pvkey", name "class(key)". */
export const pvKeys: NameDoc[] = [
  // $TV: time (pv module).
  { type: "pvkey", name: "TV(s)", summary: "Seconds since 1970 (Unix time) when this message started being processed; cached, so it stays the same during the message." },
  { type: "pvkey", name: "TV(u)", summary: "The microseconds part (0 to 999999) of the time this message started being processed; together with $TV(s) it gives the exact time." },
  { type: "pvkey", name: "TV(Sn)", summary: "The current time as text \"seconds.microseconds\" (e.g. 1765534512.123456), read fresh at each use, not cached." },
  // $expires (pv module).
  { type: "pvkey", name: "expires(min)", summary: "The smallest expiry in the message: the lowest `expires` parameter among its Contact headers, or the Expires header for contacts without one. 0 means a de-registration (or an unsubscribe).", details: "Kamailio 6.0.5 pv_core.c pv_get_expires(): it walks every Contact; when no value is found at all the variable is $null." },
  { type: "pvkey", name: "expires(max)", summary: "The largest expiry in the message (the highest Contact `expires` parameter, or the Expires header for contacts without one): how long the longest-lived registered contact will last." },
  // $uac_req: the uac module's request builder.
  { type: "pvkey", name: "uac_req(method)", summary: "The method of the request the uac module will send with uac_req_send() (here OPTIONS, the NAT keepalive)." },
  { type: "pvkey", name: "uac_req(ruri)", summary: "The Request-URI of the request uac_req_send() builds (here the UE's registered contact being pinged); in event_route[uac:reply], the R-URI of the request that was sent." },
  { type: "pvkey", name: "uac_req(furi)", summary: "The From URI of the request uac_req_send() builds (here the P-CSCF's own URI)." },
  { type: "pvkey", name: "uac_req(turi)", summary: "The To URI of the request uac_req_send() builds (here the UE's contact again)." },
  { type: "pvkey", name: "uac_req(ouri)", summary: "The outbound proxy URI: where uac_req_send() actually sends the request (here the UE's received address, the natping key); in event_route[uac:reply] it identifies which UE answered or failed." },
  { type: "pvkey", name: "uac_req(sock)", summary: "The local socket (proto:ip:port) uac_req_send() sends from (here the P-CSCF socket the UE registered through, kept in natpingfrom)." },
  { type: "pvkey", name: "uac_req(evroute)", summary: "When set to 1, the outcome of the request is reported to event_route[uac:reply] (here: to count failed keepalives).", values: { "1": "run event_route[uac:reply] when the request completes or times out." } },
  { type: "pvkey", name: "uac_req(evcode)", summary: "In event_route[uac:reply]: the status code of the reply to the request sent by uac_req_send() (a local 408 when nothing answered).", valuesAs: "code" },
  { type: "pvkey", name: "uac_req(evtype)", summary: "In event_route[uac:reply]: 1 when a real reply arrived, 2 when there was no reply (the transaction timed out or failed locally).", values: { "1": "a reply was received from the network.", "2": "no reply was received (timeout or local failure)." } },
  // $sdp (sdpops).
  { type: "pvkey", name: "sdp(body)", summary: "The whole SDP body of the message (the media description)." },
  { type: "pvkey", name: "sdp(c:ip)", summary: "The IP address of the session-level connection line (`c=IN IP4 <address>`) in the SDP: where the sender wants to receive media." },
  // $nh: next hop (pv module).
  { type: "pvkey", name: "nh(d)", summary: "The host of the next hop: taken from the destination URI ($du) when one is set, otherwise from the Request-URI. Here: the UE's address, used to find its IPsec client entry." },
  // $shtrecord (htable expiry events).
  { type: "pvkey", name: "shtrecord(key)", summary: "In event_route[htable:expired:<table>]: the key of the item that has just expired." },
  { type: "pvkey", name: "shtrecord(value)", summary: "In event_route[htable:expired:<table>]: the value of the item that has just expired." },
  // $stat (pv/kex).
  { type: "pvkey", name: "stat(total_size)", summary: "Kamailio's total shared memory, in bytes." },
  { type: "pvkey", name: "stat(free_size)", summary: "Kamailio's free shared memory, in bytes." },
  // $sel (selects).
  { type: "pvkey", name: "sel(cfg_get.system.shutdownmode)", summary: "The custom config variable `system.shutdownmode` (declared at the top of the script, 0 by default). An operator sets it above 0 at run time (cfg.set_now_int) to make the CSCF refuse new requests with 503 before a restart." },
  // $dlg (ims_dialog).
  { type: "pvkey", name: "dlg(h_id)", summary: "The id of the current dialog inside its ims_dialog hash slot (the dialog found by dlg_get()); together with the slot number it identifies the dialog for the dlg2.end_dlg RPC." },
  // $jsonrpl (jsonrpcs).
  { type: "pvkey", name: "jsonrpl(code)", summary: "The result code of the last jsonrpc_exec(): 200 when the RPC succeeded, otherwise the error code.", valuesAs: "httpcode" },
  { type: "pvkey", name: "jsonrpl(text)", summary: "The result text of the last jsonrpc_exec() (the error message when it failed)." },
  // $nghttp2 (nghttp2 server).
  { type: "pvkey", name: "nghttp2(method)", summary: "In event_route[nghttp2:request]: the HTTP method of the request the PCF sent (POST for notifications)." },
  { type: "pvkey", name: "nghttp2(path)", summary: "In event_route[nghttp2:request]: the HTTP path the PCF posted to, which says what kind of notification it is and for which session." },
  { type: "pvkey", name: "nghttp2(srcip)", summary: "In event_route[nghttp2:request]: the IP address the HTTP/2 request came from." },
  { type: "pvkey", name: "nghttp2(data)", summary: "In event_route[nghttp2:request]: the body of the HTTP/2 request (the notification's JSON)." },
];
