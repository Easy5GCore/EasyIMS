// Readable labels for conditions and pseudo-variables: "method is INVITE and
// no To-tag" instead of is_method("INVITE") && !has_totag().

import type { Expr, Stmt } from "./ast.ts";
import { exprText } from "./parser.ts";

const PV_NAMES: Record<string, string> = {
  $rm: "method",
  $ru: "Request-URI",
  $rU: "Request-URI user",
  $rd: "Request-URI domain",
  $rp: "Request-URI port",
  $rz: "Request-URI scheme",
  $ou: "original Request-URI",
  $oU: "original R-URI user",
  $du: "destination URI",
  $dd: "destination host",
  $dp: "destination port",
  $dP: "destination transport",
  $fu: "From URI",
  $fU: "From user",
  $fd: "From domain",
  $fn: "From display name",
  $ft: "From tag",
  $tu: "To URI",
  $tU: "To user",
  $td: "To domain",
  $tt: "To tag",
  $ci: "Call-ID",
  $cs: "CSeq number",
  $ct: "Contact",
  $ua: "User-Agent",
  $si: "source IP",
  $sp: "source port",
  $Ri: "local IP it arrived on",
  $Rp: "local port it arrived on",
  $pr: "transport",
  $proto: "transport",
  $rs: "reply status",
  $rr: "reply reason",
  $T_reply_code: "reply code",
  $T_rpl: "reply",
  $rc: "last return code",
  $retcode: "last return code",
  "$?": "last return code",
  $null: "empty",
  $route_uri: "first Route URI",
  $rb: "message body",
  $bs: "body size",
  $ml: "message length",
  $mb: "whole message",
  $au: "auth username",
  $ar: "auth realm",
  $ai: "P-Asserted-Identity",
  $pu: "P-Preferred-Identity",
  $re: "Remote-Party-ID",
  $sel: "selector",
  $T_branch_idx: "branch index",
  $TV: "time",
  $Ts: "time",
  $hu: "Request-URI (HTTP)",
};

/** humanPv names a pseudo-variable in words: "$hdr(Contact)" → "Contact header". */
export function humanPv(pv: string): string {
  if (PV_NAMES[pv]) return PV_NAMES[pv];
  let m = /^\$\((\w+)(\([^)]*\))?(\[[^\]]*\])?\{([^}]*)\}.*\)$/.exec(pv);
  if (m) {
    const base = humanPv("$" + m[1] + (m[2] ?? ""));
    const tr = m[4].split(",")[0];
    const trs: Record<string, string> = {
      "s.tolower": "lower-cased",
      "s.toupper": "upper-cased",
      "uri.user": "user part",
      "uri.host": "host",
      "uri.param": "URI parameter",
      "tobody.uri": "URI",
      "tobody.params": "parameters",
      "nameaddr.uri": "URI",
      "s.select": "field",
      "s.substr": "substring",
      "re.subst": "rewritten",
      "s.len": "length",
      "param.value": "parameter",
    };
    return `${base} (${trs[tr] ?? tr})`;
  }
  m = /^\$(\w+)\((.*)\)(\[.*\])?$/.exec(pv);
  if (m) {
    const [, cls, inner] = m;
    const key = inner.replace(/^[si]:/, "");
    switch (cls) {
      case "hdr":
        return `${inner} header`;
      case "hdrc":
        return `number of ${inner} headers`;
      case "var":
        return `var ${key}`;
      case "avp":
        return `AVP ${key}`;
      case "xavp":
        return `xavp ${key}`;
      case "dlg_var":
        return `dialog var ${key}`;
      case "sht": {
        const [t, k] = inner.split("=>");
        return k ? `${t}[${k}]` : `table ${inner}`;
      }
      case "expires":
        return inner === "min" ? "smallest Expires" : inner === "max" ? "largest Expires" : `Expires (${inner})`;
      case "shv":
        return `shared var ${key}`;
      case "T_req":
        return `request ${humanPv(inner)}`;
      case "T_rpl":
        return `reply ${humanPv(inner)}`;
      case "snd":
        return `send ${inner}`;
      case "TV":
        return "time";
      case "stat":
        return `statistic ${inner}`;
      default:
        return `${cls}(${inner})`;
    }
  }
  return pv;
}

const METHOD_LIST = (s: string) => s.split("|").map((x) => x.trim()).filter(Boolean);
const orList = (xs: string[]) => (xs.length <= 1 ? xs.join("") : `${xs.slice(0, -1).join(", ")} or ${xs[xs.length - 1]}`);

function lit(e: Expr): string | undefined {
  if (e.t === "str") return e.v;
  if (e.t === "num" || e.t === "id") return e.v;
  if (e.t === "paren") return lit(e.e);
  return undefined;
}

function strip(e: Expr): Expr {
  return e.t === "paren" ? strip(e.e) : e;
}

/** Phrases for common test functions; [positive, negative]. */
function callPhrase(name: string, args: Expr[]): [string, string] | undefined {
  const a0 = args[0] ? (lit(args[0]) ?? exprText(args[0])) : "";
  const a1 = args[1] ? (lit(args[1]) ?? exprText(args[1])) : "";
  switch (name) {
    case "is_method": {
      const ms = METHOD_LIST(a0);
      return [`method is ${orList(ms)}`, `method is not ${orList(ms)}`];
    }
    case "has_totag":
      return ["in-dialog (has To-tag)", "no To-tag (initial request)"];
    case "is_request":
      return ["is a request", "is a reply"];
    case "is_reply":
      return ["is a reply", "is a request"];
    case "loose_route":
      return ["Route header pointed here (loose_route)", "no Route header for this proxy"];
    case "t_check_trans":
      return ["matches an existing transaction", "no matching transaction"];
    case "t_precheck_trans":
      return ["is a retransmission being handled", "not being handled yet"];
    case "t_is_canceled":
      return ["transaction was cancelled", "transaction not cancelled"];
    case "t_branch_timeout":
      return ["branch timed out", "branch didn't time out"];
    case "t_branch_replied":
      return ["branch got a reply", "branch got no reply"];
    case "t_any_timeout":
      return ["a branch timed out", "no branch timed out"];
    case "t_check_status":
      return [`reply status matches ${a0}`, `reply status doesn't match ${a0}`];
    case "isflagset":
      return [`flag ${a0} is set`, `flag ${a0} is not set`];
    case "isbflagset":
      return [`branch flag ${a0} is set`, `branch flag ${a0} is not set`];
    case "is_present_hf":
      return [`has a ${a0} header`, `no ${a0} header`];
    case "has_body":
      return [a0 ? `has a body of type ${a0}` : "has a body", a0 ? `has no body of type ${a0}` : "has no body"];
    case "sdp_content":
      return ["has an SDP body", "no SDP body"];
    case "is_known_dlg":
      return ["belongs to a known dialog", "no known dialog"];
    case "ds_is_from_list":
      return [`source is in dispatcher set ${a0 || "(any)"}`, `source isn't in dispatcher set ${a0 || "(any)"}`];
    case "allow_trusted":
      return ["source is trusted", "source isn't trusted"];
    case "is_myself":
      return [`${a0} is this server`, `${a0} is not this server`];
    case "is_registered":
    case "pcscf_is_registered":
      return ["sender is registered", "sender isn't registered"];
    case "term_impu_registered":
      return ["called user is registered", "called user isn't registered"];
    case "lookup":
      return ["contact found in location", "no contact in location"];
    case "is_in_profile":
      return [`dialog is in profile ${a0}`, `dialog not in profile ${a0}`];
    case "isc_from_as":
      return [`came back from an AS (${a0})`, `not from an AS (${a0})`];
    case "isc_match_filter":
      return [`an iFC matches (${a0}): sent to the AS`, `no iFC matches (${a0})`];
    case "search":
      return [`message matches /${a0}/`, `message doesn't match /${a0}/`];
    case "strempty":
      return [`${humanArg(args[0])} is empty`, `${humanArg(args[0])} is not empty`];
    case "is_present_hf_re":
      return [`has a header matching ${a0}`, `no header matching ${a0}`];
    case "pv_isset":
      return [`${a0} is set`, `${a0} is not set`];
    case "is_direction":
      return [`direction is ${a0}`, `direction is not ${a0}`];
    case "sht_match_name":
      return [`table ${a0} has a key ${a1}`, `table ${a0} has no key ${a1}`];
    case "dlg_isflagset":
      return [`dialog flag ${a0} is set`, `dialog flag ${a0} is not set`];
    case "ipsec_forward":
    case "ipsec_create":
      return [`${name} succeeded`, `${name} failed`];
    default:
      return undefined;
  }
}

function humanArg(e?: Expr): string {
  if (!e) return "";
  const s = strip(e);
  if (s.t === "pv") return humanPv(s.v);
  if (s.t === "str") return `"${s.v}"`;
  return exprText(s);
}

function humanValue(e: Expr): string {
  const s = strip(e);
  if (s.t === "pv") return s.v === "$null" ? "empty" : humanPv(s.v);
  if (s.t === "str") return s.v === "" ? "empty" : `"${s.v}"`;
  return exprText(s);
}

const OPWORD: Record<string, [string, string]> = {
  "==": ["is", "is not"],
  "!=": ["is not", "is"],
  "=~": ["matches", "doesn't match"],
  "!~": ["doesn't match", "matches"],
  "<": ["<", "≥"],
  ">": [">", "≤"],
  "<=": ["≤", ">"],
  ">=": ["≥", "<"],
};

/** humanCond turns a condition into words. */
export function humanCond(e: Expr, neg = false): string {
  const x = strip(e);
  switch (x.t) {
    case "un":
      if (x.op === "!") return humanCond(x.e, !neg);
      if (x.op === "defined") return neg ? `${humanArg(x.e)} is not set` : `${humanArg(x.e)} is set`;
      break;
    case "bin": {
      if (x.op === "&&" || x.op === "||") {
        // De Morgan for negation, so "not (a and b)" reads as "not a or not b".
        const op = (x.op === "&&") !== neg ? "and" : "or";
        const part = (y: Expr) => {
          const s = humanCond(y, neg);
          const inner = strip(y);
          return inner.t === "bin" && (inner.op === "&&" || inner.op === "||") && inner.op !== x.op ? `(${s})` : s;
        };
        return `${part(x.l)} ${op} ${part(x.r)}`;
      }
      const w = OPWORD[x.op];
      if (w) {
        const l = strip(x.l);
        const r = strip(x.r);
        const word = w[neg ? 1 : 0];
        // $rm == "INVITE" reads as a method check.
        if (l.t === "pv" && l.v === "$rm" && (x.op === "==" || x.op === "!=") && r.t === "str") return `method ${word} ${r.v}`;
        if (l.t === "pv" && (r.t === "pv" && r.v === "$null")) return `${humanPv(l.v)} ${neg !== (x.op === "==") ? "is empty" : "is set"}`;
        if (l.t === "id" && l.v === "uri" && r.t === "id" && r.v === "myself") return neg !== (x.op === "==") ? "Request-URI is this server" : "Request-URI is not this server";
        if (l.t === "id" && (l.v === "from_uri" || l.v === "to_uri") && r.t === "id" && r.v === "myself") return `${l.v === "from_uri" ? "From" : "To"} URI ${neg !== (x.op === "==") ? "is" : "is not"} this server`;
        if (l.t === "id" && l.v === "proto") return `transport ${word} ${exprText(r)}`;
        if (l.t === "id" && (l.v === "src_ip" || l.v === "dst_ip")) return `${l.v === "src_ip" ? "source" : "destination"} IP ${word} ${exprText(r)}`;
        if (l.t === "id" && l.v === "af") return `address family ${word} ${exprText(r)}`;
        if (l.t === "id" && l.v === "uri") return `Request-URI ${word} ${humanValue(r)}`;
        if (x.op === "=~" || x.op === "!~") return `${humanArg(l)} ${word} ${r.t === "str" ? `/${r.v}/` : humanValue(r)}`;
        return `${humanArg(l)} ${word} ${humanValue(r)}`;
      }
      break;
    }
    case "call": {
      const p = callPhrase(x.name, x.args);
      if (p) return p[neg ? 1 : 0];
      const call = exprText(x);
      return neg ? `${call} fails` : `${call} succeeds`;
    }
    case "pv":
      return neg ? `${humanPv(x.v)} is false or empty` : `${humanPv(x.v)} is true / set`;
    case "num":
      return x.v === "0" ? (neg ? "always" : "never") : neg ? "never" : "always";
  }
  const t = exprText(x);
  return neg ? `not (${t})` : t;
}

/** pvsOf lists the pseudo-variables a statement or expression reads or writes. */
export function pvsOf(x: Expr | Stmt | undefined, out = new Set<string>()): Set<string> {
  if (!x) return out;
  if ("t" in x) {
    switch (x.t) {
      case "pv":
        out.add(x.v);
        break;
      case "str":
        for (const m of x.v.matchAll(/\$\(?([A-Za-z_]\w*)(\([^)]*\))?/g)) out.add("$" + m[1] + (m[2] ?? ""));
        break;
      case "call":
        x.args.forEach((a) => pvsOf(a, out));
        break;
      case "un":
      case "paren":
        pvsOf(x.e, out);
        break;
      case "bin":
        pvsOf(x.l, out);
        pvsOf(x.r, out);
        break;
    }
    return out;
  }
  switch (x.k) {
    case "call":
      x.args.forEach((a) => pvsOf(a, out));
      break;
    case "assign":
      out.add(x.lhs);
      pvsOf(x.rhs, out);
      break;
    case "if":
    case "while":
      pvsOf(x.cond, out);
      break;
    case "switch":
      pvsOf(x.expr, out);
      break;
  }
  return out;
}

/** fnsOf lists the function names called inside an expression. */
export function fnsOf(e: Expr | undefined, out = new Set<string>()): Set<string> {
  if (!e) return out;
  switch (e.t) {
    case "call":
      out.add(e.name);
      e.args.forEach((a) => fnsOf(a, out));
      break;
    case "un":
    case "paren":
      fnsOf(e.e, out);
      break;
    case "bin":
      fnsOf(e.l, out);
      fnsOf(e.r, out);
      break;
  }
  return out;
}

/** shortCall renders a call compactly: long arguments are cut. */
export function shortCall(name: string, argsRaw: string[], max = 48): string {
  const a = argsRaw.join(", ");
  return a.length > max ? `${name}(${a.slice(0, max - 1)}…)` : `${name}(${a})`;
}

/** callsOf lists the function calls inside an expression (outermost first). */
export function callsOf(e: Expr | undefined, out: { name: string; args: Expr[] }[] = []): { name: string; args: Expr[] }[] {
  if (!e) return out;
  switch (e.t) {
    case "call":
      out.push({ name: e.name, args: e.args });
      e.args.forEach((a) => callsOf(a, out));
      break;
    case "un":
    case "paren":
      callsOf(e.e, out);
      break;
    case "bin":
      callsOf(e.l, out);
      callsOf(e.r, out);
      break;
  }
  return out;
}

/** stmtExprs gives the expressions a statement evaluates (conditions, right-hand sides, arguments). */
export function stmtExprs(s: Stmt): Expr[] {
  switch (s.k) {
    case "if":
    case "while":
      return [s.cond];
    case "switch":
      return [s.expr];
    case "assign":
      return [s.rhs];
    case "call":
      return s.args;
    default:
      return [];
  }
}
