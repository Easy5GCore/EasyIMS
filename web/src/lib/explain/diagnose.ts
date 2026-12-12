// Root-cause explanations for a dialog ("why?"): the meaning of its final
// answer from the knowledge base, where the failure started (the first
// error hop), a rule-based reading of common IMS failure chains, and the
// log lines about the dialog that the knowledge base flags as problems.
import type { Explanation, Severity } from "./types.ts";
import { explainStatus, explainResult, worse } from "./engine.ts";
import {
  parseKamailio,
  nodeOfUnit,
  splitRecords,
  explainKamLine,
  unitLabel,
} from "./tokenize.ts";
import { levelOf } from "./colors.ts";

export interface DialogLite {
  method: string;
  kind: string;
  state: string;
  final_status: number;
  final_reason: string;
  failed: boolean;
  messages: number;
}

export interface HopLite {
  ts: string;
  from: string;
  to: string;
  label: string;
  error: boolean;
  proto: string;
  status: number;
}

export interface LogLite {
  ts: string;
  unit: string;
  message: string;
  priority: number;
  match: boolean;
}

export interface AnalysisLite {
  verdict: string;
  headline: string;
  details: string[];
  failed_at?: string;
  path: HopLite[];
  logs: LogLite[];
}

export interface Diagnosis {
  severity: Severity;
  headline: string;
  /** What the final answer means (knowledge base). */
  meaning?: Explanation;
  /** Where it started: the first error in the path. */
  origin?: string;
  /** The errors in time order. */
  chain: string[];
  /** Likely causes, most likely first. */
  causes: string[];
  /** What to check. */
  checks: string[];
  /** Problem log lines about this dialog, explained, deduplicated. */
  logs: { count: number; ex: Explanation; ts: string; node: string }[];
  sources: string[];
}

/** Whether a dialog deserves a "why?" and how loud. */
export function whyTone(d: DialogLite): "err" | "warn" | undefined {
  if (d.failed) return "err";
  if (d.final_status === 0 && d.kind !== "diameter") return "warn";
  if (d.state === "challenged") return "warn";
  if (d.final_status === 487) return "warn";
  return undefined;
}

interface Rule {
  id: string;
  /** Matches the final status/reason, the method, and the error chain. */
  when: (d: DialogLite, errs: HopLite[]) => boolean;
  causes: string[];
  checks: string[];
  source: string;
  /** Generic: used only when no specific rule matched. */
  fallback?: boolean;
}

/**
 * A Diameter result code from a dialog row: the row has the code and its
 * name but not which table it came from, so the name picks the table.
 */
export function explainResultNamed(code: number, name: string): Explanation {
  const base = explainResult(code, false);
  const exp = explainResult(code, true);
  const n = name.trim().toLowerCase();
  const says = (e: Explanation) =>
    e.known && !!n && `${e.title} ${e.text}`.toLowerCase().includes(n);
  if (says(exp) && !says(base)) return exp;
  if (says(base)) return base;
  if (
    /^diameter_error_|^ip-can|^invalid_service|^filter_restrictions|^requested_service|^duplicated_af|^unauthorized_|^temporary_network|_registration$|^diameter_unregistered_service|_not_stored$/.test(
      n,
    )
  )
    return exp.known ? exp : base;
  return base.known ? base : exp;
}

// SIP statuses only: Diameter result codes and N5 HTTP statuses are
// other numbers.
const has = (errs: HopLite[], code: number) =>
  errs.some(
    (h) => h.status === code && h.proto !== "diameter" && h.proto !== "n5",
  );

const rules: Rule[] = [
  {
    id: "lir-next-scscf",
    when: (d) =>
      d.final_status === 500 && /LIR select next S-CSCF/i.test(d.final_reason),
    causes: [
      "The I-CSCF had routed the request to the callee's S-CSCF, that attempt failed (often a 408 Request Timeout because the callee UE did not answer in time), and the I-CSCF's failure route then asked ims_icscf for another S-CSCF. There is only one S-CSCF, so there was none to pick and the I-CSCF answered 500.",
      "The 500 is the symptom; the first error in the chain is the real cause.",
    ],
    checks: [
      "Look at the first error in the chain below (usually the 408 on the terminating leg).",
      "Is the callee registered and reachable? Check its registration on the Subscribers page and the P-CSCF's IPsec state for its address.",
    ],
    source:
      "kamailio 6.0.5 ims_icscf (I_scscf_select), EasyIMS kamailio_icscf.cfg failure route",
  },
  {
    id: "timeout-mt",
    when: (d, errs) => d.final_status === 408 || has(errs, 408),
    causes: [
      "A hop sent the request and got no final answer before its transaction timer ran out (tm fr_timer / fr_inv_timer), so Kamailio answered 408 Request Timeout itself.",
      "On the terminating leg this usually means the callee UE was unreachable: its IPsec security associations or TCP connection were gone (P-CSCF restart, UE moved or slept), or the UE dropped the request.",
    ],
    checks: [
      "Find the hop that produced the 408: the request before it went out without an answer.",
      'Check the callee\'s registration and whether keepalive OPTIONS to it fail ("Fail Counter" lines in the P-CSCF log).',
      "After a P-CSCF restart, UEs must re-register before calls to them can work.",
    ],
    source: "RFC 3261 §17.1.1.2, kamailio tm module (fr_timer, fr_inv_timer)",
  },
  {
    id: "register-first",
    when: (d) =>
      d.final_status === 403 && /register first/i.test(d.final_reason),
    causes: [
      "The P-CSCF received a request from a UE it has no registration for (or whose source address and port do not match the registered, protected contact), so it refused it.",
      "Typical after a P-CSCF restart (its registration cache and IPsec SAs are gone) or when a UE keeps using an expired registration.",
    ],
    checks: [
      "Have the UE re-register (toggle airplane mode or IMS).",
      "Compare the request's source address and port with the UE's registered contact and its Security-Client ports.",
    ],
    source:
      "EasyIMS kamailio_pcscf route/mo.cfg, ims_registrar_pcscf is_registered()",
  },
  {
    id: "ipsec-create",
    when: (d) => d.final_status === 503 && /ipsec/i.test(d.final_reason),
    causes: [
      "ims_ipsec_pcscf could not create the IPsec security associations for the UE while answering the 401 challenge, so the P-CSCF failed the REGISTER.",
      "Common reasons: the kernel refused the xfrm states/policies (missing CAP_NET_ADMIN, xfrm modules), the pool of protected ports or SPIs is exhausted (ipsec_max_conn), or stale SAs from an earlier registration collide.",
    ],
    checks: [
      "P-CSCF log lines from ims_ipsec_pcscf just before the 503.",
      "ip xfrm state / ip xfrm policy on the IMS host; the P-CSCF IPsec settings (ports, max connections) in IMS setup.",
    ],
    source: "kamailio 6.0.5 ims_ipsec_pcscf cmd.c (ipsec_create)",
  },
  {
    id: "challenge-unanswered",
    when: (d) =>
      d.method === "REGISTER" &&
      (d.state === "challenged" || d.final_status === 401),
    causes: [
      "The S-CSCF challenged the UE with 401 (AKA) and the UE never sent the second REGISTER with its response.",
      "The UE silently rejects the challenge when the AUTN in the nonce does not verify (the K/OPc in pyHSS do not match the SIM), or it answers with an auts resynchronisation that never arrived. A lost or blocked 401 (IPsec not set up) has the same effect.",
    ],
    checks: [
      "Subscriber keys (K, OPc, AMF) in pyHSS against the SIM.",
      "Whether the 401 reached the UE (P-CSCF to UE hop in the ladder), and whether the UE's next REGISTER arrives on the protected port.",
    ],
    source: "TS 33.203 §6.1, TS 24.229 §5.1.1.5",
  },
  {
    id: "not-found",
    when: (d, errs) => d.final_status === 404 || has(errs, 404),
    causes: [
      "The callee is not known: the HSS answered the I-CSCF's LIR with DIAMETER_ERROR_USER_UNKNOWN, or the S-CSCF found no such public identity.",
    ],
    checks: [
      "The dialled number or URI against the subscriber's IMPUs (MSISDN, tel URI) in pyHSS.",
    ],
    source: "TS 29.228 §6.1.4, TS 24.229 §5.3.2",
  },
  {
    id: "unavailable",
    when: (d) => d.final_status === 480,
    causes: [
      "The callee exists but cannot be reached right now: not registered (LIA DIAMETER_ERROR_IDENTITY_NOT_REGISTERED, or no contact at the S-CSCF), or its UE did not answer.",
    ],
    checks: [
      "The callee's registration state, and the LIA result code in the ladder.",
    ],
    source: "RFC 3261 §21.4.18, TS 29.228 §6.1.4",
  },
  {
    id: "busy",
    when: (d) => d.final_status === 486 || d.final_status === 600,
    causes: ["The callee's UE answered busy."],
    checks: [],
    source: "RFC 3261 §21.4.24",
  },
  {
    id: "cancelled",
    when: (d) => d.final_status === 487,
    causes: [
      "The caller hung up before the call was answered: its CANCEL ended the INVITE transaction and the callee side answered 487. This is normal call behaviour, not a network fault.",
    ],
    checks: [],
    source: "RFC 3261 §9.2, §21.4.25",
  },
  {
    id: "not-acceptable",
    when: (d) => d.final_status === 488 || d.final_status === 606,
    causes: [
      "The SDP offer was not acceptable: no common codec, a media line the far end cannot accept, or QoS preconditions it does not support.",
    ],
    checks: [
      "Compare the m= lines and a=rtpmap codecs of the offer and of any answer in the ladder.",
    ],
    source: "RFC 3261 §21.4.26, RFC 3264",
  },
  {
    id: "precondition",
    when: (d) => d.final_status === 580,
    causes: [
      "QoS preconditions could not be met: the dedicated bearer for the call was not set up, typically because the P-CSCF's Rx AAR or N5 policy authorization failed.",
    ],
    checks: ["AAR/AAA (Rx) or N5 lines in the P-CSCF log for this Call-ID."],
    source: "RFC 3312 §8, TS 24.229 §5.2.7",
  },
  {
    id: "server-timeout",
    when: (d) => d.final_status === 504,
    causes: [
      "A server on the path timed out waiting for another server, often a Diameter peer (HSS) that did not answer in time.",
    ],
    checks: [
      "Diameter messages around the time of the 504, and the HSS (pyHSS) logs.",
    ],
    source: "RFC 3261 §21.5.5",
  },
  {
    id: "forbidden",
    fallback: true,
    when: (d) => d.final_status === 403,
    causes: [
      "A CSCF refused the request. On REGISTER this usually comes from the HSS answer (unknown user, identities that do not match, roaming not allowed); on calls from a policy check in the script.",
    ],
    checks: [
      "Diameter answers (UAA, MAA, SAA) and their result codes in the ladder; the reason phrase of the 403.",
    ],
    source: "RFC 3261 §21.4.4, TS 29.228 §6.1",
  },
  {
    id: "unavailable-5xx",
    fallback: true,
    when: (d) => d.final_status === 503,
    causes: [
      "A CSCF could not serve the request at that moment: a Diameter peer it needed was down or answered with an error, no destination was available, or a module failed while processing.",
    ],
    checks: [
      "The first error in the chain, Diameter answers around it, and ERROR lines in the logs below.",
    ],
    source: "RFC 3261 §21.5.4",
  },
  {
    id: "rx-no-ipcan",
    when: (d) => d.kind === "diameter" && d.final_status === 5065,
    causes: [
      "The PCRF has no IP-CAN (Gx) session for the UE address in the AAR, so it cannot bind the IMS session to a bearer.",
      "The UE's IMS PDN may be served by a PCRF that does not know it, the Framed-IP-Address may be wrong, or the PCRF lost its Gx sessions.",
    ],
    checks: [
      "Framed-IP-Address in the AAR against the UE's IMS PDN address in Open5GS, and the PCRF's Gx sessions.",
    ],
    source: "TS 29.214 §5.5, §4.4.1",
  },
  {
    id: "incomplete",
    when: (d) => d.final_status === 0 && d.kind !== "diameter",
    causes: [
      "No final response was traced. Either the dialog was still in progress, tracing started or stopped in the middle of it, or the request got lost and nobody answered.",
    ],
    checks: [
      "Whether tracing covered the whole dialog, and the last hop the request reached in the ladder.",
    ],
    source: "EasyIMS trace",
  },
];

function hopText(h: HopLite, fmt: (ts: string) => string) {
  return `${fmt(h.ts)} ${h.from} → ${h.to}: ${h.label}`;
}

/** Builds the diagnosis; analysis adds the path, chain and logs. */
export function diagnose(
  d: DialogLite,
  a?: AnalysisLite,
  fmt: (ts: string) => string = (t) => t,
): Diagnosis {
  const errs = (a?.path ?? []).filter((h) => h.error);
  let meaning: Explanation | undefined;
  if (d.kind === "diameter" && d.final_status)
    meaning = explainResultNamed(d.final_status, d.final_reason);
  else if (d.final_status)
    meaning = explainStatus(d.final_status, d.final_reason);
  const specific = rules.filter((r) => !r.fallback && r.when(d, errs));
  const matched = specific.length
    ? specific
    : rules.filter((r) => r.fallback && r.when(d, errs));
  const causes: string[] = [];
  const checks: string[] = [];
  const sources: string[] = [];
  for (const r of matched) {
    for (const c of r.causes) if (!causes.includes(c)) causes.push(c);
    for (const c of r.checks) if (!checks.includes(c)) checks.push(c);
    sources.push(r.source);
  }
  if (meaning?.action && !checks.includes(meaning.action))
    checks.push(meaning.action);
  let sev: Severity = d.failed
    ? "error"
    : whyTone(d) === "warn"
      ? "warn"
      : "ok";
  const logs = problemLogs(a?.logs ?? []);
  for (const l of logs)
    sev = worse(sev, l.ex.severity === "error" ? "warn" : "muted");
  const first = errs[0];
  const headline = a?.headline
    ? a.headline
    : d.final_status
      ? `${d.method} ended with ${d.final_status} ${d.final_reason}`.trim()
      : `${d.method} has no final response`;
  return {
    severity: sev,
    headline,
    meaning,
    origin: first
      ? `${first.from} sent ${first.label} to ${first.to}${errs.length > 1 ? `, ${errs.length - 1} more error${errs.length > 2 ? "s" : ""} followed` : ""}.`
      : a?.failed_at
        ? `Stopped at ${a.failed_at}.`
        : undefined,
    chain: errs.slice(0, 8).map((h) => hopText(h, fmt)),
    causes,
    checks,
    logs,
    sources,
  };
}

/** ERROR/WARNING lines about this dialog, explained and grouped by entry. */
export function problemLogs(logs: LogLite[]): Diagnosis["logs"] {
  const out = new Map<string, Diagnosis["logs"][number]>();
  for (const l of logs) {
    if (!l.match) continue;
    for (const rec of splitRecords(l.message)) {
      const k = parseKamailio(rec);
      if (!k) continue;
      const lv = levelOf(k.level);
      if (lv !== "error" && lv !== "warn") continue;
      const node = nodeOfUnit(l.unit);
      const ex = explainKamLine(k, rec, node, {
        node: unitLabel(l.unit),
      });
      // Lines the knowledge base calls routine are not causes.
      if (
        ex.known &&
        (ex.severity === "muted" ||
          ex.severity === "ok" ||
          ex.severity === "info")
      )
        continue;
      const key = ex.id ?? `${k.module}:${k.fn}:${k.msg.slice(0, 60)}`;
      const cur = out.get(key);
      if (cur) cur.count++;
      else
        out.set(key, {
          count: 1,
          ex,
          ts: l.ts,
          node: ex.facts.find((f) => f.label === "Logged by")?.value ?? l.unit,
        });
    }
  }
  return [...out.values()].slice(0, 8);
}
