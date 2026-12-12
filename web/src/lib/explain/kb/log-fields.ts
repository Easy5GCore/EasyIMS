// Anatomy of a log line on the trace page: the columns, the Kamailio
// "idx(pid) LEVEL: {mt cseq method call-id route} module [source.c:NN]: fn(): "
// prefix, and one line per module about what that module does.
// Values come from the tokenizer as template variables ({pid}, {route}, …).
import type { Entry } from "../types.ts";

const KPREFIX =
  "EasyIMS kamailio_*.cfg log_prefix, kamailio 6.0.5 core/dprint.h";

const level = (
  name: string | string[],
  title: string,
  text: string,
  severity: Entry["severity"],
): Entry => ({
  id: `field.level.${(Array.isArray(name) ? name[0] : name).toLowerCase()}`,
  kind: "log-field",
  match: (Array.isArray(name) ? name : [name]).map((n) => `level:${n}`),
  title,
  text,
  severity,
  source: "kamailio 6.0.5 core/dprint.c (log level names), core/dprint.h",
});

const mod = (name: string, text: string, source?: string): Entry => ({
  id: `field.module.${name.replace(/[<>]/g, "")}`,
  kind: "log-field",
  match: `module:${name}`,
  title: `Module ${name}`,
  text,
  source: source ?? `Kamailio 6.0.5 ${name} module documentation`,
});

const unit = (name: string, title: string, text: string): Entry => ({
  id: `field.unit.${name.replace(/\.service$/, "")}`,
  kind: "log-field",
  match: `unit:${name}`,
  title,
  text,
  source: "EasyIMS packaging/systemd, internal/tracing/topology.go",
});

export const logFieldEntries: Entry[] = [
  {
    id: "field.ts",
    kind: "log-field",
    match: "field:ts",
    title: "Timestamp",
    text: "When journald recorded the line ({ts}), shown in your browser's time zone with milliseconds. Lines from the three CSCFs, rtpengine and the HSS are merged in time order, so a step on one node is followed by its effect on the next.",
    source: "systemd journal (__REALTIME_TIMESTAMP)",
  },
  {
    id: "field.pid",
    kind: "log-field",
    match: "field:pid",
    title: "Process {idx}, PID {pid}",
    text: "Kamailio runs a fixed set of worker processes. {idx} is the process number inside Kamailio (its rank in the process table, listed by `kamcmd core.psx`), {pid} the operating system PID. One worker handles one SIP message from start to end, so consecutive lines with the same PID usually belong to the same message.",
    source:
      'kamailio 6.0.5 core/dprint.h ("%2d(%d) %s: " with process_no, my_pid())',
  },
  level(
    ["ERROR", "ERR"],
    "Level ERROR",
    "Kamailio logged this at ERROR (L_ERR). Modules use it for failures, but our scripts and some modules also print routine information at this level, so read the message itself before treating it as a fault.",
    "error",
  ),
  level(
    ["CRITICAL", "CRIT"],
    "Level CRITICAL",
    "Kamailio's CRITICAL level (L_CRIT2). Meant for serious faults, but a few IMS modules misuse it: ims_usrloc_pcscf logs a routine IPsec contact update at CRITICAL.",
    "error",
  ),
  level(
    ["ALERT"],
    "Level ALERT",
    "The most severe Kamailio level (L_ALERT): the process found itself in a state it cannot handle.",
    "error",
  ),
  level(
    ["BUG"],
    "Level BUG",
    "Kamailio's BUG level (L_BUG): an internal consistency check failed in the code. Worth reporting upstream with the surrounding lines.",
    "error",
  ),
  level(
    ["WARNING", "WARN"],
    "Level WARNING",
    "Kamailio logged this at WARNING (L_WARN): something unusual that it could work around.",
    "warn",
  ),
  level(
    ["NOTICE"],
    "Level NOTICE",
    "NOTICE (L_NOTICE): a normal but significant event. Most of our routing script's own lines (xnotice) use this level.",
    "info",
  ),
  level(
    ["INFO"],
    "Level INFO",
    "INFO (L_INFO): informational. Many module lines at this level are routine progress messages.",
    "info",
  ),
  level(
    ["DEBUG", "DBG"],
    "Level DEBUG",
    "DEBUG (L_DBG): developer detail, only printed when the instance runs with a high debug level. Useful to follow a step inside a module; not a problem by itself.",
    "muted",
  ),
  {
    id: "field.prefix",
    kind: "log-field",
    match: "prefix:*",
    title: "Message context {mt} {cseq} {method} {callid} {route}",
    text: 'The {…} part is our log_prefix "{$mt $hdr(CSeq) $ci $cfg(route)} ": the type of the SIP message being processed (1 request, 2 reply), its CSeq number and method, its Call-ID, and the routing script block running when the line was written. It ties every module line to the SIP message that caused it.',
    source: KPREFIX,
  },
  {
    id: "field.prefix.mt.1",
    kind: "log-field",
    match: "prefix:mt=1",
    title: "Processing a request",
    text: "$mt is 1: the line was written while Kamailio processed a SIP request.",
    source: "Kamailio pseudo-variable $mt (pv module), " + KPREFIX,
  },
  {
    id: "field.prefix.mt.2",
    kind: "log-field",
    match: "prefix:mt=2",
    title: "Processing a reply",
    text: "$mt is 2: the line was written while Kamailio processed a SIP reply (in an onreply_route or a reply callback).",
    source: "Kamailio pseudo-variable $mt (pv module), " + KPREFIX,
  },
  {
    id: "field.prefix.cseq",
    kind: "log-field",
    match: "prefix:cseq",
    title: "CSeq {cseq} {method}",
    text: "The CSeq header of the message being processed: sequence number {cseq} and method {method}. A reply carries the CSeq of the request it answers, so {method} also tells which transaction a reply belongs to.",
    source: "RFC 3261 §20.16, " + KPREFIX,
  },
  {
    id: "field.prefix.callid",
    kind: "log-field",
    match: "prefix:callid",
    title: "Call-ID {callid}",
    text: "The Call-ID of the SIP message the line is about. All messages of one dialog (and one registration's REGISTERs from the same UE) share it, which is how the trace page matches log lines to the dialog.",
    source: "RFC 3261 §20.8, " + KPREFIX,
  },
  {
    id: "field.prefix.route",
    kind: "log-field",
    match: "prefix:route",
    title: "Script route {route}",
    text: "$cfg(route): the routing script block that was running, here {route}. Names ending in _reply or _REPLY are usually onreply or Diameter reply routes, names with failure are failure routes; the I-CSCF, P-CSCF and S-CSCF scripts under internal/ims/templates define them.",
    source: "Kamailio $cfg(route) (cfgutils/core), " + KPREFIX,
  },
  {
    id: "field.prefix.route.null",
    kind: "log-field",
    match: "prefix:route-null",
    title: "No named route",
    text: "$cfg(route) is <null>: the line was written outside a named route block, for example in the main request_route, inside a module before the script runs, or in a timer.",
    source: KPREFIX,
  },
  {
    id: "field.prefix.faked",
    kind: "log-field",
    match: "prefix:faked",
    title: "Internal placeholder request",
    text: "{1 1 OPTIONS 123 …} is not real traffic: it is Kamailio's built-in faked message (OPTIONS sip:you@kamailio.org, Call-ID 123, CSeq 1 OPTIONS) that timers, Diameter callbacks and event routes run with when there is no SIP message.",
    severity: "muted",
    source: "kamailio 6.0.5 core/fmsg.c (FAKED_SIP_MSG)",
  },
  {
    id: "field.file",
    kind: "log-field",
    match: "field:file",
    title: "Source {file} line {line}",
    text: "Where in the {module} source code the line was written. With the Kamailio 6.0.5 source you can read the exact condition: src/modules/{module}/{file}, line {line} (core files are under src/).",
    source: "kamailio 6.0.5 core/dprint.h (LOG_FUNCNAME / file:line prefix)",
  },
  {
    id: "field.fn",
    kind: "log-field",
    match: "field:fn",
    title: "Function {fn}()",
    text: "The C function of {module} that wrote the line. It names the step: e.g. ipsec_forward() sends over the IPsec tunnel, create_uaa_return_code() stores the HSS answer for the script.",
    source: "kamailio 6.0.5 core/dprint.h",
  },
  unit(
    "kamailio-pcscf.service",
    "P-CSCF (Kamailio)",
    "The P-CSCF instance of Kamailio: the UE's first hop. It runs IPsec (ims_ipsec_pcscf), keeps its own registration cache (ims_usrloc_pcscf), anchors media with rtpengine and asks the PCRF (Rx) or PCF (N5) for QoS.",
  ),
  unit(
    "kamailio-icscf.service",
    "I-CSCF (Kamailio)",
    "The I-CSCF instance of Kamailio: the entry point of the home network. It asks the HSS which S-CSCF serves a user (UAR on REGISTER, LIR on calls) and forwards there.",
  ),
  unit(
    "kamailio-scscf.service",
    "S-CSCF (Kamailio)",
    "The S-CSCF instance of Kamailio: the registrar and session controller. It authenticates with AKA (MAR), registers with the HSS (SAR), applies the iFCs and routes calls to the callee's P-CSCF.",
  ),
  unit(
    "rtpengine-daemon.service",
    "rtpengine",
    "The media relay. The P-CSCF asks it (offer/answer/delete) to anchor the RTP of each call so media flows through the IMS host.",
  ),
  unit(
    "pyhss-diameter.service",
    "pyHSS Diameter",
    "pyHSS's Diameter service: answers the Cx (UAR, MAR, SAR, LIR) and Sh requests from the CSCFs.",
  ),
  unit(
    "pyhss-hss.service",
    "pyHSS",
    "pyHSS's HSS process: subscriber data, authentication vectors and the service profile the CSCFs ask for.",
  ),
  {
    id: "field.unit.other",
    kind: "log-field",
    match: "unit:*",
    title: "{unit}",
    text: "The systemd unit that wrote this line.",
    source: "systemd journal (_SYSTEMD_UNIT)",
  },
  mod(
    "<script>",
    "A line written by our own routing script (xlog, xnotice, xinfo, xwarn, xerr) rather than by a module. The text is chosen by the script author; the {…} prefix tells which route block printed it.",
    "EasyIMS internal/ims/templates/kamailio_*",
  ),
  mod(
    "<core>",
    "Kamailio's core: SIP parsing, transport (UDP/TCP/TLS connections), message building and process management.",
    "kamailio 6.0.5 src/core",
  ),
  mod(
    "ims_ipsec_pcscf",
    "P-CSCF IPsec: creates the security associations negotiated with Security-Client/Server/Verify (TS 33.203), forwards messages over the protected ports, and deletes SAs when a registration ends.",
  ),
  mod(
    "ims_registrar_pcscf",
    "P-CSCF registrar: saves the UE's registration (contact, Path, Service-Route, security parameters) from the 200 OK to REGISTER, and checks that requests come from registered contacts.",
  ),
  mod(
    "ims_usrloc_pcscf",
    "P-CSCF location cache: the table of registered UE contacts with their IPsec state, used by ims_registrar_pcscf and ims_ipsec_pcscf.",
  ),
  mod(
    "ims_qos",
    "Rx client of the P-CSCF: sends AAR/STR to the PCRF to authorise QoS for signalling and for each call's media (TS 29.214).",
  ),
  mod(
    "ims_icscf",
    "I-CSCF logic: sends UAR and LIR to the HSS over Cx, builds the list of candidate S-CSCFs, and fails over to the next one.",
  ),
  mod(
    "ims_registrar_scscf",
    "S-CSCF registrar: handles REGISTER after authentication, sends SAR to the HSS, stores contacts, answers with Path/Service-Route/P-Associated-URI, and sends reg-event NOTIFYs.",
  ),
  mod(
    "ims_usrloc_scscf",
    "S-CSCF location store: IMPU records, contacts and subscriptions, with their timers and database copy.",
  ),
  mod(
    "ims_auth",
    "S-CSCF authentication: fetches AKA vectors from the HSS (MAR), challenges the UE with 401, and checks its response.",
  ),
  mod(
    "ims_isc",
    "S-CSCF service control: evaluates the initial filter criteria (iFC) of the user's service profile and forwards to application servers.",
  ),
  mod(
    "ims_dialog",
    "IMS dialog tracking (a fork of the dialog module): follows INVITE dialogs through their states, used for QoS release and charging.",
  ),
  mod("ims_charging", "Online charging (Ro) client of the S-CSCF."),
  mod(
    "cdp",
    "C Diameter Peer: Kamailio's Diameter stack. It keeps the peer connections (CER/DWR), sends requests, matches answers and runs the session state machines for Cx, Rx and Ro.",
  ),
  mod(
    "cdp_avp",
    "Helpers to build and read Diameter AVPs for the IMS modules.",
  ),
  mod(
    "tm",
    "Transaction module: stateful forwarding, retransmissions and timers (fr_timer, fr_inv_timer). It sends 408 Request Timeout locally when the next hop does not answer.",
  ),
  mod("sl", "Stateless replies (sl_send_reply) without a transaction."),
  mod(
    "rr",
    "Record-Route and loose routing: adds Record-Route headers and follows Route headers of in-dialog requests.",
  ),
  mod(
    "siputils",
    "SIP helpers: number and URI checks, P-Charging-Vector generation and other header utilities.",
  ),
  mod(
    "dispatcher",
    "Load balancing and failover over a list of destinations, with OPTIONS keepalive probing.",
  ),
  mod(
    "rtpengine",
    "Control client for the rtpengine media relay: sends offer, answer and delete commands so media is anchored at the IMS host.",
  ),
  mod(
    "siptrace",
    "Mirrors every SIP message to the trace collector (HEP), which feeds this page.",
  ),
  mod(
    "htable",
    "In-memory hash tables used by the scripts for state (e.g. keepalive counters).",
  ),
  mod(
    "http_client",
    "HTTP client used by the P-CSCF script for N5 (Npcf_PolicyAuthorization) requests to the PCF through the SCP.",
  ),
  mod(
    "ipops",
    "IP address helpers. The P-CSCF loads it only when UE pools are declared, for is_in_subnet(): a REGISTER that says Wi-Fi must come from one of those pools (route WIFI_POOL_CHECK, Wi-Fi calling).",
  ),
  mod("acc", "Accounting: writes call records (CDRs) to the database."),
  mod("db_mysql", "MySQL/MariaDB database driver."),
  mod(
    "db_cluster",
    "Database connection clustering and failover over db_mysql.",
  ),
  mod(
    "nathelper",
    "NAT helpers: alias parameters on contacts, keepalive pings and received addresses.",
  ),
  mod("sanity", "Basic SIP sanity checks on incoming requests."),
  mod("pike", "Flood detection: counts requests per source address."),
  mod(
    "presence",
    "Presence server module, loaded in the S-CSCF configuration. The reg-event NOTIFYs themselves are built by ims_registrar_scscf.",
  ),
  mod(
    "pua",
    "Presence user agent, loaded on the P-CSCF: sends SUBSCRIBE/PUBLISH on behalf of Kamailio.",
  ),
  mod(
    "textops",
    "Text operations on SIP messages (search, replace, header edits).",
  ),
  mod(
    "textopsx",
    "Extra text operations, e.g. msg_apply_changes() to apply pending edits.",
  ),
  mod("sdpops", "SDP inspection and editing (codecs, attributes)."),
  mod(
    "uac",
    "UAC functions: send requests from the script (e.g. keepalive OPTIONS) and rewrite From/To.",
  ),
  mod("xlog", "Formatted logging from the script."),
  mod("pv", "Pseudo-variables ($ru, $si, $avp…) used by the script."),
  mod("kex", "Kamailio extensions: statistics and core helpers."),
  mod("tmx", "Extra transaction helpers for the script."),
  mod(
    "registrar",
    "Generic SIP registrar, loaded on the P-CSCF next to the IMS registrar.",
  ),
  mod("usrloc", "Generic location table used by the generic registrar module."),
  mod("path", "Adds Path headers on REGISTER (RFC 3327)."),
  mod("websocket", "SIP over WebSocket."),
  mod("tls", "TLS transport."),
  mod("xhttp", "Embedded HTTP server, used for metrics."),
  mod("xhttp_prom", "Prometheus metrics endpoint."),
  mod("jsonrpcs", "JSON-RPC control interface (kamcmd/kamctl)."),
  mod("debugger", "Script debugger and per-module log levels."),
  mod("rtimer", "Timer routes that run script code periodically."),
  mod("statistics", "Script-defined statistics counters."),
  mod("sqlops", "SQL queries from the script."),
  mod("enum", "ENUM (E.164 to URI) lookups in DNS."),
  {
    id: "field.module.other",
    kind: "log-field",
    match: "module:*",
    title: "Module {module}",
    text: "The Kamailio module {module} wrote this line.",
    source: "Kamailio module list",
  },
  {
    id: "cont:dump-end",
    kind: "log",
    match: /^\]$/,
    scope: { continuation: true },
    title: "End of a SIP message dump",
    text: 'Closes a whole SIP message that a module printed inside [ ... ] across several journal lines. At DEBUG, ims_dialog does this for every request it sends inside a dialog (dlg_onreply(): "Received Request out for request [...]"); the lines above are that message, not separate events.',
    severity: "muted",
    source: "Kamailio 6.0 ims_dialog dlg_handlers.c (LM_DBG in dlg_onreply)",
  },
  {
    id: "log.core.tcp-read-error",
    kind: "log",
    match:
      /^error reading: (?<err>.+?) \((?<errno>\d+)\) \(\[(?<src>[^\]]*)\]:(?<sport>\d+) -> \[(?<dst>[^\]]*)\]:(?<dport>\d+)\)$/,
    scope: { module: "<core>" },
    title: "TCP connection failed while reading: {err}",
    text: "The kernel reported {err} (errno {errno}) on a TCP connection Kamailio was reading from (peer port {sport}, local port {dport}). On the P-CSCF this usually means a UE's TCP connection died without a close: the UE moved, slept, lost coverage, or its IPsec SA was removed, so TCP gave up retransmitting. Kamailio closes the connection; the next message to that UE needs a new one. Logged at the core's corelog level, which is ERROR by default, so it looks worse than it usually is.",
    severity: "warn",
    action:
      "If it repeats for one UE, check whether the UE is still registered and reachable (keepalive OPTIONS, IPsec state). A burst for many UEs points at the network path or a P-CSCF restart.",
    source:
      "Kamailio 6.0 core/tcp_read.c tcp_read_data() (LOG with core.corelog, default L_ERR in core/cfg_core.c)",
  },
  {
    id: "log.core.tcp-read-req-error",
    kind: "log",
    match: /^error reading - c: (?<conn>\S+) r: (?<req>\S+) \((?<n>-?\d+)\)$/,
    scope: { module: "<core>" },
    title: "TCP read failed, connection dropped",
    text: "Follows a failed read on a TCP connection (the line above gives the reason): Kamailio marks the connection as broken and closes it. Logged at the corelog level (ERROR by default).",
    severity: "warn",
    source: "Kamailio 6.0 core/tcp_read.c tcp_read_req()",
  },
  {
    id: "log.ims_dialog.failed-negative",
    kind: "log",
    match: /^dialog (?<dlg>0x[0-9a-f]+) failed \(negative reply\)$/,
    scope: { module: "ims_dialog" },
    title: "Dialog ended by an error reply",
    text: "The INVITE got a final negative reply (3xx-6xx), so ims_dialog moves this dialog to the deleted state and drops it. Debug-level bookkeeping; the reply itself is in the ladder.",
    severity: "muted",
    source: "Kamailio 6.0 ims_dialog dlg_handlers.c dlg_onreply()",
  },
  {
    id: "cont:startup-listening",
    kind: "log",
    match: [
      /^Listening on\s*$/,
      /^Aliases:\s*$/,
      /^\s*(?<proto>udp|tcp|tls|sctp|ws|wss):\s+(?<addr>\S+)(?: \[[^\]]*\])?(?::(?<port>\d+))?/,
      /^\s*\*:\s*(?<alias>\S+):\*\s*$/,
    ],
    scope: { continuation: true },
    title: "Kamailio start-up: sockets and aliases",
    text: "Printed once when Kamailio starts: the sockets it listens on (protocol, address, port) and the host names it treats as its own (alias=... and the listen addresses). Requests for those names are handled locally instead of forwarded. Seeing it in a trace means the service (re)started during this time window.",
    severity: "info",
    source:
      'Kamailio 6.0 main.c ("Listening on", "Aliases:", print_all_socket_lists, print_aliases)',
  },
  {
    id: "cont:startup-modules",
    kind: "log",
    match: /^loading modules under config path: (?<path>.+)$/,
    scope: { continuation: true },
    title: "Kamailio start-up: module search path",
    text: "Printed while the config is parsed at start-up: the directories searched for loadmodule. The service (re)started in this time window.",
    severity: "info",
    source: "Kamailio 6.0 core/cfg.y (mpath)",
  },
];
