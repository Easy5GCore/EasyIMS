// Log lines printed by our I-CSCF routing script (module "<script>"):
// internal/ims/templates/kamailio_icscf/kamailio_icscf.cfg.tmpl. Each regex runs
// on the text after "<script>: ". The route name is the last field of the
// "{...}" log prefix.
//
// Several debug xlogs in this script have no trailing "\n". Kamailio runs
// with -E (stderr to journald), so the next log line of the same process is
// glued onto them; those regexes accept that tail and capture it as "next".
import type { Entry } from "../types.ts";

const scope = { module: "<script>", node: "icscf" } as const;
const CFG = "EasyIMS kamailio_icscf/kamailio_icscf.cfg";

export const icscfScriptEntries: Entry[] = [
  // ---- main route ---------------------------------------------------------
  {
    id: "log.icscf.main.debug-trace",
    kind: "log",
    scope,
    match:
      /^I-CSCF >+ (?<method>\S+) (?<ruri>\S+) \((?<from>\S+) => (?<to>\S+) \((?<src>[^)\s]+)\)(?: to \S+, (?<callid>[^)\s]+)\))?/,
    title: "I-CSCF request trace (debug build)",
    text: "Printed at the top of the I-CSCF main route for every request, only when the config is built with WITH_DEBUG (our template does not define it). Here: {method} for {ruri}, From {from} To {to}, sent by {src|who}. It is logged at ERROR only because xlog() without a level defaults to L_ERR; it is a trace line, not an error.",
    severity: "muted",
    source: `${CFG} request_route (#!ifdef WITH_DEBUG)`,
    where: "I-CSCF request_route (kamailio_icscf.cfg)",
    fields: {
      method: "Method",
      ruri: "Request-URI",
      from: "From",
      to: "To",
      src: "Sent by",
      callid: "Call-ID",
    },
  },

  // ---- route[REQINIT] -----------------------------------------------------
  {
    id: "log.icscf.reqinit.mem",
    kind: "log",
    scope,
    match:
      /^Mem: Total (?<total>\d+|<null>), Free (?<free>\d+|<null>) \[(?<used>-?\d+|<null>)% used\]/,
    title: "Shared memory check (percentage is wrong)",
    text: "Debug line at the start of every request: Kamailio's shared memory size ({total} bytes; the I-CSCF starts with -m 64) and free bytes ({free}). The percentage is not real: the script computes 1 - free/total in integer arithmetic, which is always 1 (0 only when nothing is used), so it reads '1% used' whatever the usage, and the 'used > 95' guard that should answer 503 Server overloaded can never fire. Logged at DEBUG, so hidden on the I-CSCF unless the log level is raised.",
    severity: "muted",
    action: "Judge memory from Total and Free, not from the percentage.",
    source: `${CFG} route[REQINIT]`,
    where: "I-CSCF route[REQINIT] (kamailio_icscf.cfg)",
    fields: {
      total: "Shared memory (bytes)",
      free: "Free (bytes)",
      used: "Printed % (always 1)",
    },
  },
  {
    id: "log.icscf.reqinit.malformed",
    kind: "log",
    scope,
    match: /^Malformed SIP message from (?<src>\S+)/,
    title: "Malformed SIP request dropped",
    text: 'A request from {src|who} failed the sanity module checks in route[REQINIT] (sanity_check("1511", "7"): Request-URI version and scheme, mandatory headers, CSeq, Content-Length, Expires, and parsing of the Request-URI, From and To). The sanity module has already sent the error reply; the I-CSCF stops processing the request. On the I-CSCF the sanity "autodrop" parameter is left at its default (1), which stops the script inside sanity_check(), so this line is normally never printed there.',
    severity: "error",
    action:
      "Look at the raw message from {src|who} in the SIP trace for a broken header, a wrong Content-Length or a URI that does not parse.",
    source: `${CFG} route[REQINIT]; kamailio 6.0.x sanity module docs (sanity_check, autodrop)`,
    where: "I-CSCF route[REQINIT] (kamailio_icscf.cfg)",
    fields: { src: "Sent by" },
  },

  // ---- REGISTER: route[REG_UAR_REPLY] -------------------------------------
  {
    id: "log.icscf.reg-uar-reply.failure",
    kind: "log",
    scope,
    match: /^UAR failure - error response sent from module/,
    title: "UAR rejected by the HSS",
    text: "The HSS answered the REGISTER's User-Authorization-Request (UAR, Cx) negatively, and ims_icscf has already answered the REGISTER towards the P-CSCF: 403 for user unknown, identities don't match, roaming not allowed, identity not registered, authorization rejected or an unknown result; 500 for unable to comply or an unknown experimental result; 480 when the answer carried no result code; 600 when no S-CSCF could be chosen. The script only logs it.",
    severity: "error",
    action:
      "Read the UAA in the trace (Result-Code / Experimental-Result-Code) and check the subscriber in pyHSS: the IMPI and IMPU must belong to the same subscriber and the user must be allowed to register.",
    source: `${CFG} route[REG_UAR_REPLY]; kamailio 6.0.5 ims_icscf/cxdx_uar.c; TS 24.229 §5.3.1.3`,
    where: "I-CSCF route[REG_UAR_REPLY] (kamailio_icscf.cfg)",
  },
  {
    id: "log.icscf.reg-uar-reply.error",
    kind: "log",
    scope,
    match: /^UAR error - sending error response now/,
    title: "UAR error, answering 500",
    text: "uaa_return_code was -2 (error), so the I-CSCF answers the REGISTER with 500 'UAR failed'. In ims_icscf 6.0.5 the UAA callback only ever sets 1 or -1 (or leaves it unset), so this branch is not expected to run.",
    severity: "error",
    action:
      "Check the Diameter link to the HSS (pyHSS, 127.0.1.3:3868) and the ims_icscf/cdp lines just before this one.",
    source: `${CFG} route[REG_UAR_REPLY]; kamailio 6.0.5 ims_icscf/cxdx_uar.c`,
    where: "I-CSCF route[REG_UAR_REPLY] (kamailio_icscf.cfg)",
  },
  {
    id: "log.icscf.reg-uar-reply.unknown",
    kind: "log",
    scope,
    match: /^Unknown return code from UAR, value is \[(?<code>[^\]]*)\]/,
    title: "No usable UAR result: {code}",
    text: "The async UAR finished but uaa_return_code was {code}, so the I-CSCF answers the REGISTER with 500 'Unknown response code from UAR'. '<null>' means ims_icscf never set it: the HSS did not answer in time, the UAR could not be sent, or the transaction was gone. This is the usual line for an HSS outage during registration.",
    severity: "error",
    action:
      "Check that pyHSS is running and the I-CSCF's Diameter peer to it (127.0.1.3:3868) is open; look for cdp timeout or peer-state lines just before.",
    source: `${CFG} route[REG_UAR_REPLY]; kamailio 6.0.5 ims_icscf/cxdx_uar.c`,
    where: "I-CSCF route[REG_UAR_REPLY] (kamailio_icscf.cfg)",
    fields: { code: "uaa_return_code" },
  },

  // ---- REGISTER replies and failures --------------------------------------
  {
    id: "log.icscf.register-reply.enter",
    kind: "log",
    scope,
    match:
      /^Enter register reply block(?:\s*\d+\(\d+\) (?<nextlevel>[A-Z]+): (?:\{[^}]*\} )?(?<next>.*))?$/,
    title: "REGISTER reply received (debug)",
    text: "Debug marker: a reply from the S-CSCF to a REGISTER the I-CSCF forwarded entered onreply_route[register_reply]. This xlog has no newline, so any text after it is the next log line of the same process glued on.",
    severity: "muted",
    source: `${CFG} onreply_route[register_reply]`,
    where: "I-CSCF onreply_route[register_reply] (kamailio_icscf.cfg)",
    fields: { next: "Glued next line" },
  },
  {
    id: "log.icscf.register.drop-list",
    kind: "log",
    scope,
    match:
      /^dropping scscf list on register failure(?:\s*\d+\(\d+\) (?<nextlevel>[A-Z]+): (?:\{[^}]*\} )?(?<next>.*))?$/,
    title: "S-CSCF list for this REGISTER dropped",
    text: "The I-CSCF deletes the S-CSCF list it keeps per Call-ID (built from the UAA), so the next REGISTER on this Call-ID does a fresh UAR. Despite the word 'failure', onreply_route[register_reply] logs it for every reply except 401, 408 and 480, including the 200 OK of a successful registration; failure_route[register_failure] logs it for a final negative reply that is not 401, 5xx/6xx or a timeout. No newline: trailing text is the next log line.",
    severity: "muted",
    source: `${CFG} onreply_route[register_reply], failure_route[register_failure]; kamailio 6.0.5 ims_icscf/scscf_list.c`,
    where:
      "I-CSCF onreply_route[register_reply] and failure_route[register_failure] (kamailio_icscf.cfg)",
    fields: { next: "Glued next line" },
  },
  {
    id: "log.icscf.register.keep-401",
    kind: "log",
    scope,
    match:
      /^This is a 401 - keep scscf list to do optimisation(?:\s*\d+\(\d+\) (?<nextlevel>[A-Z]+): (?:\{[^}]*\} )?(?<next>.*))?$/,
    title: "401 challenge: S-CSCF list kept",
    text: "The S-CSCF challenged the REGISTER with 401 Unauthorized (the normal first step of IMS AKA). The I-CSCF keeps the S-CSCF list for this Call-ID, so the UE's authenticated REGISTER (same Call-ID) is relayed straight to the same S-CSCF without a second UAR (route[register] tries I_scscf_select first). Printed twice per 401: by onreply_route[register_reply] and again by failure_route[register_failure].",
    severity: "muted",
    source: `${CFG} route[register], onreply_route[register_reply], failure_route[register_failure]`,
    where:
      "I-CSCF onreply_route[register_reply] and failure_route[register_failure] (kamailio_icscf.cfg)",
    fields: { next: "Glued next line" },
  },

  // ---- Initial requests: route[initial_request] / route[LIR_REPLY] ---------
  {
    id: "log.icscf.initial-request.ruri",
    kind: "log",
    scope,
    match: /^\$ru => (?<ruri>[a-zA-Z]+:(?<user>[^@;?\s]*)\S*|<null>)/,
    title: "LIR about to start for {ruri}",
    text: "Debug print of the Request-URI of an initial request (INVITE, MESSAGE, SUBSCRIBE, PUBLISH, INFO, CANCEL) entering route[initial_request]. In our calls it comes from the caller's S-CSCF, which hands every originating INVITE to the I-CSCF (S-CSCF route[FINAL_ORIG]). The I-CSCF now sends a Location-Info-Request (LIR) to the HSS to learn which S-CSCF serves {ruri}; route[LIR_REPLY] then relays the request there. Logged at ERROR only because xlog() without a level defaults to L_ERR: this is not an error.",
    severity: "muted",
    action:
      "Nothing to fix for this line. If the call then fails with '500 Server error on LIR select next S-CSCF', the LIR worked: that 500 replaces a 408 that came back from the terminating side (see 'Got a failure for initial request'). '500 Server error on LIR' (no 'select') means the LIA never arrived, usually an HSS timeout; a negative LIA is answered by ims_icscf itself (for example 480 when the user is not registered, 604 when unknown).",
    source: `${CFG} route[initial_request]; kamailio 6.0.5 ims_icscf/location.c; TS 24.229 §5.3.2.1`,
    where: "I-CSCF route[initial_request] (kamailio_icscf.cfg)",
    fields: { ruri: "Request-URI", user: "User part" },
  },
  {
    id: "log.icscf.lir-reply.ru-du",
    kind: "log",
    scope,
    match: /^ru = (?<ruri>\S+), du = (?<duri>\S+)/,
    title: "S-CSCF selected after LIR",
    text: "Debug line in route[LIR_REPLY]: the HSS answered the LIR successfully and I_scscf_select added a Route header and set the destination to the S-CSCF from the answer. The Request-URI {ruri} is unchanged; {duri} is the S-CSCF the request is relayed to next.",
    severity: "muted",
    source: `${CFG} route[LIR_REPLY]; kamailio 6.0.5 ims_icscf/scscf_list.c`,
    where: "I-CSCF route[LIR_REPLY] (kamailio_icscf.cfg)",
    fields: { ruri: "Request-URI", duri: "S-CSCF (destination)" },
  },
  {
    id: "log.icscf.lir-reply.drop-list",
    kind: "log",
    scope,
    match:
      /^dropping scscf list on initial request(?:\s*\d+\(\d+\) (?<nextlevel>[A-Z]+): (?:\{[^}]*\} )?(?<next>.*))?$/,
    title: "LIR succeeded but no S-CSCF to select",
    text: "In route[LIR_REPLY] the LIA was successful, but I_scscf_select found no S-CSCF list stored for this Call-ID, so the I-CSCF answers 500 'Server error on LIR select S-CSCF'. The list is stored by the LIA handler; another transaction on the same Call-ID may have dropped it in the meantime. No newline: trailing text is the next log line.",
    severity: "error",
    action:
      "Look for another request with the same Call-ID handled at the same moment, and at the ims_icscf lines around the LIA.",
    source: `${CFG} route[LIR_REPLY]; kamailio 6.0.5 ims_icscf/cxdx_lir.c, scscf_list.c`,
    where: "I-CSCF route[LIR_REPLY] (kamailio_icscf.cfg)",
    fields: { next: "Glued next line" },
  },

  // ---- Replies and failures of initial requests ----------------------------
  {
    id: "log.icscf.initial-request-reply.enter",
    kind: "log",
    scope,
    match:
      /^Enter initial request request block(?:\s*\d+\(\d+\) (?<nextlevel>[A-Z]+): (?:\{[^}]*\} )?(?<next>.*))?$/,
    title: "Reply to an initial request (debug)",
    text: "Debug marker: a reply from the S-CSCF to an initial request the I-CSCF relayed entered onreply_route[initial_request_reply]. It runs for every reply, provisional ones (100 Trying, 180 Ringing) included. 'request request' is a typo in the script. No newline: trailing text is the next log line.",
    severity: "muted",
    source: `${CFG} onreply_route[initial_request_reply]; kamailio 6.0.5 tm/t_reply.c`,
    where: "I-CSCF onreply_route[initial_request_reply] (kamailio_icscf.cfg)",
    fields: { next: "Glued next line" },
  },
  {
    id: "log.icscf.initial-request-reply.drop-list",
    kind: "log",
    scope,
    match:
      /^dropping scscf list on initial request reply(?:\s*\d+\(\d+\) (?<nextlevel>[A-Z]+): (?:\{[^}]*\} )?(?<next>.*))?$/,
    title: "S-CSCF list dropped on reply",
    text: "On any reply except 408, the I-CSCF deletes the S-CSCF list it stored for this Call-ID after the LIR. Because this already happens on the S-CSCF's 100 Trying, the list is gone for the rest of the transaction: a later 408 has nothing to fail over to and ends as '500 Server error on LIR select next S-CSCF'. No newline: trailing text is the next log line.",
    severity: "info",
    source: `${CFG} onreply_route[initial_request_reply]; kamailio 6.0.5 ims_icscf/scscf_list.c`,
    where: "I-CSCF onreply_route[initial_request_reply] (kamailio_icscf.cfg)",
    fields: { next: "Glued next line" },
  },
  {
    id: "log.icscf.initial-request-failure.enter",
    kind: "log",
    scope,
    match:
      /^Enter initial request failure block(?:\s*\d+\(\d+\) (?<nextlevel>[A-Z]+): (?:\{[^}]*\} )?(?<next>.*))?$/,
    title: "Initial request failed downstream",
    text: "The initial request the I-CSCF relayed to the S-CSCF got a final negative reply (3xx to 6xx) or timed out, and failure_route[initial_request_failure] runs. A 408 leads to an S-CSCF re-selection attempt; any other code drops the S-CSCF list and the reply goes back to the caller. No newline: trailing text is the next log line.",
    severity: "warn",
    source: `${CFG} failure_route[initial_request_failure]`,
    where: "I-CSCF failure_route[initial_request_failure] (kamailio_icscf.cfg)",
    fields: { next: "Glued next line" },
  },
  {
    id: "log.icscf.initial-request-failure.408",
    kind: "log",
    scope,
    match:
      /^Got a failure for initial request(?:\s*\d+\(\d+\) (?<nextlevel>[A-Z]+): (?:\{[^}]*\} )?(?<next>.*))?$/,
    title: "408 on initial request: S-CSCF failover attempt",
    text: "The failure was a 408. The script treats it as 'S-CSCF unreachable', whether the I-CSCF's own timer fired or a 408 came back through the S-CSCF (for example the P-CSCF giving up on the callee UE), and calls I_scscf_select(\"1\") to re-route. In ims_icscf 6.0.5 this cannot reach another S-CSCF: the list for this Call-ID was already dropped on the first non-408 reply (the S-CSCF's 100 Trying), and even with a list the selection returns the same first entry. So the I-CSCF answers '500 Server error on LIR select next S-CSCF', replacing the 408. No newline: trailing text is the next log line.",
    severity: "warn",
    action:
      "Treat that 500 as the 408 it replaced: find who timed out on the terminating leg (callee P-CSCF and UE logs, the UE's IPsec ports, whether the UE answered the INVITE at all). The HSS and the LIR are not the problem here.",
    source: `${CFG} failure_route[initial_request_failure], onreply_route[initial_request_reply]; kamailio 6.0.5 ims_icscf/scscf_list.c (I_scscf_select, take_scscf_entry); TS 24.229 §5.3.2.2`,
    where: "I-CSCF failure_route[initial_request_failure] (kamailio_icscf.cfg)",
    fields: { next: "Glued next line" },
  },
  {
    id: "log.icscf.initial-request-failure.drop-list",
    kind: "log",
    scope,
    match:
      /^dropping scscf list on +initial request failure(?:\s*\d+\(\d+\) (?<nextlevel>[A-Z]+): (?:\{[^}]*\} )?(?<next>.*))?$/,
    title: "Non-408 failure passed back",
    text: "The initial request failed with a code other than 408 (for example 404, 480, 486, 487 or a 5xx from the terminating side). The I-CSCF deletes the S-CSCF list for this Call-ID and lets the failure reply go back towards the caller unchanged. No newline: trailing text is the next log line.",
    severity: "info",
    source: `${CFG} failure_route[initial_request_failure]`,
    where: "I-CSCF failure_route[initial_request_failure] (kamailio_icscf.cfg)",
    fields: { next: "Glued next line" },
  },
];
