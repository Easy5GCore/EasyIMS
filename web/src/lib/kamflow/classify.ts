// What a function call does in flow terms: plain step, logging, external
// I/O (Diameter, HTTP, rtpengine, IPsec...), a SIP reply, a relay, a
// reply/failure handler registration, or an async call that resumes in a route.

import type { CallStmt, Expr } from "./ast.ts";

export type CallKind = "plain" | "log" | "io" | "reply" | "relay" | "arm" | "async";

export interface CallInfo {
  kind: CallKind;
  /** For io/async: what it talks to, e.g. "Diameter Cx → HSS". */
  io?: string;
  /** For replies: the status code and reason as written. */
  code?: string;
  reason?: string;
  /** For arm/async: the route it hands to and that route's kind. */
  target?: string;
  targetKind?: "route" | "failure_route" | "onreply_route" | "branch_route";
  armLabel?: string;
}

const LOG = new Set(["xlog", "xnotice", "xinfo", "xdbg", "xerr", "xwarn", "xalert", "xcrit", "xbug", "log", "xlog_l", "xinfol", "xdbgl"]);
const REPLY = new Set(["sl_send_reply", "send_reply", "t_reply", "sl_reply", "t_send_reply"]);
const REPLY_ERR = new Set(["sl_reply_error", "send_reply_error", "t_reply_error"]);
const RELAY = new Set(["t_relay", "t_relay_to", "t_relay_to_udp", "t_relay_to_tcp", "t_relay_to_tls", "t_relay_to_sctp", "t_forward_nonack", "t_forward_nonack_udp", "t_forward_nonack_tcp", "t_relay_cancel", "forward", "forward_udp", "forward_tcp", "forward_tls", "send", "send_tcp", "ds_relay"]);
const ARM: Record<string, { kind: CallInfo["targetKind"]; label: string }> = {
  t_on_failure: { kind: "failure_route", label: "on failure" },
  t_on_reply: { kind: "onreply_route", label: "on reply" },
  t_on_branch: { kind: "branch_route", label: "on branch" },
  t_on_branch_failure: { kind: "failure_route", label: "on branch failure" },
};

/** Functions whose argument names a route that runs when an async operation completes. */
const ASYNC: Record<string, { arg: number; io: string }> = {
  Rx_AAR: { arg: 0, io: "Diameter Rx → PCRF" },
  Rx_AAR_Register: { arg: 0, io: "Diameter Rx → PCRF" },
  I_perform_user_authorization_request: { arg: 0, io: "Diameter Cx (UAR) → HSS" },
  I_perform_location_information_request: { arg: 0, io: "Diameter Cx (LIR) → HSS" },
  ims_www_challenge: { arg: 0, io: "Diameter Cx (MAR) → HSS" },
  ims_www_resync_auth: { arg: 0, io: "Diameter Cx (MAR resync) → HSS" },
  ims_proxy_challenge: { arg: 0, io: "Diameter Cx (MAR) → HSS" },
  assign_server_unreg: { arg: 0, io: "Diameter Cx (SAR) → HSS" },
  Ro_CCR: { arg: 0, io: "Diameter Ro → OCS" },
  http_async_query: { arg: 1, io: "HTTP" },
  async_route: { arg: 0, io: "async worker" },
  async_task_route: { arg: 0, io: "async worker" },
  t_continue: { arg: 2, io: "suspended transaction" },
};

const IO: [RegExp, string][] = [
  [/^Rx_/, "Diameter Rx → PCRF"],
  [/^Ro_/, "Diameter Ro → OCS"],
  [/^I_perform_/, "Diameter Cx → HSS"],
  [/^ims_www_|^ims_proxy_challenge$/, "Diameter Cx → HSS"],
  [/^(rtpengine|rtpproxy)_|^set_rtpengine_set$|^rtpengine$/, "rtpengine (media)"],
  [/^ipsec_/, "IPsec (Gm security)"],
  [/^http_|^nghttp2_/, "HTTP"],
  [/^isc_match_filter/, "ISC → application server"],
  [/^sql_(x)?query|^sql_pvquery/, "SQL database"],
  [/^uac_req_send$|^uac_auth$/, "SIP (sent by this CSCF)"],
  [/^jsonrpc_exec$/, "JSON-RPC"],
];

const strArg = (e?: Expr) => (e && (e.t === "str" || e.t === "num" || e.t === "id") ? e.v : undefined);

export function classifyCall(s: Pick<CallStmt, "name" | "args">, component?: string, routeExists?: (name: string) => boolean): CallInfo {
  const n = s.name;
  if (LOG.has(n)) return { kind: "log" };
  if (REPLY.has(n)) {
    const [a, b] = s.args;
    return { kind: "reply", code: strArg(a) ?? (a ? "?" : undefined), reason: strArg(b) };
  }
  if (REPLY_ERR.has(n)) return { kind: "reply", code: "5xx", reason: "error from last failed function" };
  if (RELAY.has(n)) return { kind: "relay" };
  const arm = ARM[n];
  if (arm) return { kind: "arm", target: strArg(s.args[0]), targetKind: arm.kind, armLabel: arm.label };
  const as = ASYNC[n];
  if (as) {
    const t = strArg(s.args[as.arg]);
    if (t && (!routeExists || routeExists(t))) return { kind: "async", target: t, targetKind: "route", io: as.io };
  }
  // save() in the S-CSCF is Diameter SAR with an async reply route; in the P-CSCF it's local.
  if (n === "save" && component === "scscf") {
    const t = strArg(s.args[0]);
    if (t && routeExists?.(t)) return { kind: "async", target: t, targetKind: "route", io: "Diameter Cx (SAR) → HSS" };
    return { kind: "io", io: "Diameter Cx (SAR) → HSS" };
  }
  for (const [re, io] of IO) if (re.test(n)) return { kind: "io", io };
  return { kind: "plain" };
}

/** replyTone: 2xx ok, 1xx info, everything else err. */
export function replyTone(code?: string): "ok" | "info" | "err" {
  if (!code) return "err";
  if (/^2/.test(code)) return "ok";
  if (/^1/.test(code)) return "info";
  return "err";
}
