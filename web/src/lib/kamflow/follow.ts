// "Follow a request": walk the scripts with what is known about one kind of
// SIP message (method, To-tag, direction, reply code) and decide the branches
// that can be decided statically. Undecidable branches are explored as
// "maybe"; decided ones prune the other side.

import type { Expr, RouteBlock, Stmt } from "./ast.ts";
import { classifyCall, type CallInfo } from "./classify.ts";
import { callsOf, stmtExprs } from "./humanize.ts";
import type { ComponentModel } from "./model.ts";

export type Mark = "path" | "maybe";

export interface Scenario {
  id: string;
  label: string;
  group: "Requests" | "In-dialog" | "Replies";
  method: string;
  totag: boolean;
  /** "mo": from the phone (originating side); "mt": towards the phone (terminating side). */
  dir: "mo" | "mt";
  reply?: number;
}

export const SCENARIOS: Scenario[] = [
  { id: "invite-mo", label: "Initial INVITE from a phone", group: "Requests", method: "INVITE", totag: false, dir: "mo" },
  { id: "invite-mt", label: "Initial INVITE to a phone", group: "Requests", method: "INVITE", totag: false, dir: "mt" },
  { id: "register", label: "REGISTER from a phone", group: "Requests", method: "REGISTER", totag: false, dir: "mo" },
  { id: "message-mo", label: "MESSAGE (SMS) from a phone", group: "Requests", method: "MESSAGE", totag: false, dir: "mo" },
  { id: "message-mt", label: "MESSAGE (SMS) to a phone", group: "Requests", method: "MESSAGE", totag: false, dir: "mt" },
  { id: "subscribe-mo", label: "SUBSCRIBE (reg event) from a phone", group: "Requests", method: "SUBSCRIBE", totag: false, dir: "mo" },
  { id: "options-mo", label: "OPTIONS from a phone", group: "Requests", method: "OPTIONS", totag: false, dir: "mo" },
  { id: "cancel-mo", label: "CANCEL from a phone", group: "Requests", method: "CANCEL", totag: false, dir: "mo" },
  { id: "reinvite-mo", label: "re-INVITE from a phone", group: "In-dialog", method: "INVITE", totag: true, dir: "mo" },
  { id: "reinvite-mt", label: "re-INVITE to a phone", group: "In-dialog", method: "INVITE", totag: true, dir: "mt" },
  { id: "ack-mo", label: "ACK from a phone", group: "In-dialog", method: "ACK", totag: true, dir: "mo" },
  { id: "bye-mo", label: "BYE from a phone", group: "In-dialog", method: "BYE", totag: true, dir: "mo" },
  { id: "bye-mt", label: "BYE to a phone", group: "In-dialog", method: "BYE", totag: true, dir: "mt" },
  { id: "prack-mo", label: "PRACK / UPDATE from a phone", group: "In-dialog", method: "PRACK", totag: true, dir: "mo" },
  { id: "reply-183-mo", label: "183 Session Progress to a phone's INVITE", group: "Replies", method: "INVITE", totag: false, dir: "mo", reply: 183 },
  { id: "reply-200-mo", label: "200 OK to a phone's INVITE", group: "Replies", method: "INVITE", totag: false, dir: "mo", reply: 200 },
  { id: "reply-200-mt", label: "200 OK from a called phone", group: "Replies", method: "INVITE", totag: false, dir: "mt", reply: 200 },
  { id: "reply-486-mo", label: "486 Busy to a phone's INVITE (failure)", group: "Replies", method: "INVITE", totag: false, dir: "mo", reply: 486 },
  { id: "reply-200-reg", label: "200 OK to a REGISTER", group: "Replies", method: "REGISTER", totag: false, dir: "mo", reply: 200 },
];

export interface Facts {
  method: string;
  totag: boolean;
  reply?: number;
  routeUri?: string;
  dir: "mo" | "mt";
  component: string;
}

/** factsFor fills in what the scripts can test about this message at this component. */
export function factsFor(sc: Scenario, component: string): Facts {
  const host = `${component}.ims.example`;
  let routeUri: string | undefined;
  if (!sc.reply) {
    if (component === "pcscf") {
      if (sc.totag) routeUri = `sip:${sc.dir}@${host};lr`;
      else if (sc.dir === "mt") routeUri = `sip:term@${host};lr`;
      else routeUri = sc.method === "REGISTER" ? "" : `sip:${host};lr`;
    } else if (component === "scscf") {
      if (sc.totag) routeUri = `sip:${sc.dir}@${host};lr`;
      else if (sc.dir === "mo" && sc.method !== "REGISTER") routeUri = `sip:orig@${host};lr`;
      else routeUri = "";
    } else routeUri = "";
  }
  return { method: sc.method, totag: sc.totag || (!!sc.reply && sc.reply > 100), reply: sc.reply, routeUri, dir: sc.dir, component };
}

export interface FollowStep {
  kind: "route" | "reply" | "relay" | "exit" | "io" | "arm" | "async";
  text: string;
  route: string;
  file: string;
  line: number;
  mark: Mark;
  depth: number;
}

export interface FollowResult {
  scenario: Scenario;
  facts: Facts;
  stmts: Map<number, Mark>;
  /** Decision statement id → branch value ("yes", "no", "case:1", "default", "nomatch") → mark. */
  branches: Map<number, Map<string, Mark>>;
  /** Decision statement id → the branch it was decided to, or null when it couldn't be decided. */
  decided: Map<number, string | null>;
  routes: Map<string, Mark>;
  steps: FollowStep[];
  /** Short outcome, e.g. "relayed" or "answered 403". */
  outcome: string;
  /** Start routes simulated (request_route or the reply handlers). */
  starts: string[];
  truncated?: boolean;
}

type Flow = "cont" | "exit" | "return" | "break";
type Val = { known: true; v: string; isNull?: boolean } | { known: false };
const UNKNOWN: Val = { known: false };

interface State {
  flags: Map<string, boolean | undefined>;
  vars: Map<string, string | undefined>;
}

const clone = (s: State): State => ({ flags: new Map(s.flags), vars: new Map(s.vars) });
function merge(a: State, b: State): State {
  const out: State = { flags: new Map(), vars: new Map() };
  for (const k of new Set([...a.flags.keys(), ...b.flags.keys()])) {
    const x = a.flags.has(k) ? a.flags.get(k) : false;
    const y = b.flags.has(k) ? b.flags.get(k) : false;
    out.flags.set(k, x === y ? x : undefined);
  }
  for (const k of new Set([...a.vars.keys(), ...b.vars.keys()])) {
    const x = a.vars.get(k);
    const y = b.vars.get(k);
    out.vars.set(k, x === y ? x : undefined);
  }
  return out;
}

const BUDGET = 60000;

/** varKey names the script variables the simulation tracks: $var(x) and $dlg_var(x). */
function varKey(pv: string): string | undefined {
  const v = /^\$var\((.+)\)$/.exec(pv);
  if (v) return v[1];
  const d = /^\$dlg_var\((.+)\)$/.exec(pv);
  if (d) return `dlg:${d[1]}`;
  return undefined;
}

export function follow(m: ComponentModel, sc: Scenario): FollowResult {
  const facts = factsFor(sc, m.component);
  const res: FollowResult = { scenario: sc, facts, stmts: new Map(), branches: new Map(), decided: new Map(), routes: new Map(), steps: [], outcome: "", starts: [] };
  let budget = BUDGET;
  const stack: string[] = [];
  const armed: { kind: string; target: string; mark: Mark }[] = [];
  const exists = (n: string) => m.byId.has(`route:${n}`);

  const markOf = (cur: Mark | undefined, next: Mark): Mark => (cur === "path" || next === "path" ? "path" : "maybe");
  const markStmt = (s: Stmt, mk: Mark) => res.stmts.set(s.id, markOf(res.stmts.get(s.id), mk));
  const markBranch = (s: Stmt, v: string, mk: Mark) => {
    const b = res.branches.get(s.id) ?? new Map<string, Mark>();
    b.set(v, markOf(b.get(v), mk));
    res.branches.set(s.id, b);
  };
  const decide = (s: Stmt, v: string | null) => {
    if (!res.decided.has(s.id)) res.decided.set(s.id, v);
    else if (res.decided.get(s.id) !== v) res.decided.set(s.id, null);
  };
  const step = (kind: FollowStep["kind"], text: string, s: { file: string; line: number }, mk: Mark) => {
    if (res.steps.length < 3000) res.steps.push({ kind, text, route: stack[stack.length - 1] ?? "", file: s.file, line: s.line, mark: mk, depth: Math.max(0, stack.length - 1) });
  };

  // ---- values and conditions ----
  const val = (e: Expr, st: State): Val => {
    switch (e.t) {
      case "str":
      case "num":
        return { known: true, v: e.v };
      case "paren":
        return val(e.e, st);
      case "un":
        if (e.op === "-" && e.e.t === "num") return { known: true, v: `-${e.e.v}` };
        return UNKNOWN;
      case "pv": {
        const v = e.v;
        if (v === "$null") return { known: true, v: "", isNull: true };
        if (v === "$rm") return { known: true, v: facts.method };
        if (v === "$route_uri" && facts.routeUri !== undefined) return { known: true, v: facts.routeUri };
        if ((v === "$rs" || v === "$T_reply_code") && facts.reply) return { known: true, v: String(facts.reply) };
        if ((v === "$retcode" || v === "$rc" || v === "$?") && st.vars.has("$retcode")) {
          const x = st.vars.get("$retcode");
          return x === undefined ? UNKNOWN : { known: true, v: x };
        }
        if (v === "$expires(min)" || v === "$expires(max)") return facts.method === "REGISTER" && !facts.reply ? { known: true, v: "600000" } : UNKNOWN;
        const key = varKey(v);
        if (key && st.vars.has(key)) {
          const x = st.vars.get(key);
          return x === undefined ? UNKNOWN : { known: true, v: x };
        }
        // No dialog exists yet while an initial request is first processed.
        if (key?.startsWith("dlg:") && !facts.totag && !facts.reply) return { known: true, v: "", isNull: true };
        return UNKNOWN;
      }
      case "bin":
        if (e.op === "+") {
          const a = val(e.l, st);
          const b = val(e.r, st);
          if (a.known && b.known) return { known: true, v: a.v + b.v };
        }
        return UNKNOWN;
      default:
        return UNKNOWN;
    }
  };
  const leftLiteral = (e: Expr): string | undefined => {
    if (e.t === "str") return e.v;
    if (e.t === "paren") return leftLiteral(e.e);
    if (e.t === "bin" && e.op === "+") return leftLiteral(e.l);
    return undefined;
  };
  const regexTest = (re: string, s: string): boolean | undefined => {
    try {
      return new RegExp(re, "i").test(s);
    } catch {
      return undefined;
    }
  };

  const cond = (e: Expr, st: State): boolean | undefined => {
    switch (e.t) {
      case "paren":
        return cond(e.e, st);
      case "un":
        if (e.op === "!") {
          const v = cond(e.e, st);
          return v === undefined ? undefined : !v;
        }
        return undefined;
      case "bin": {
        if (e.op === "&&") {
          const a = cond(e.l, st);
          if (a === false) return false;
          const b = cond(e.r, st);
          if (b === false) return false;
          return a === true && b === true ? true : undefined;
        }
        if (e.op === "||") {
          const a = cond(e.l, st);
          if (a === true) return true;
          const b = cond(e.r, st);
          if (b === true) return true;
          return a === false && b === false ? false : undefined;
        }
        const l = val(e.l, st);
        const r = val(e.r, st);
        if (e.op === "=~" || e.op === "!~") {
          let t: boolean | undefined;
          if (l.known && r.known) t = regexTest(r.v, l.v);
          else if (l.known) {
            // "sip:orig@"+HOSTNAME_ESC+".*": the literal prefix must appear.
            const lit = leftLiteral(e.r)?.replace(/^\^/, "");
            if (lit && !/[[\]()*+?{}|\\$]/.test(lit) && !new RegExp(lit.replace(/\./g, "."), "i").test(l.v)) t = false;
          }
          return t === undefined ? undefined : e.op === "=~" ? t : !t;
        }
        if (!l.known || !r.known) return undefined;
        const n1 = Number(l.v);
        const n2 = Number(r.v);
        const num = l.v !== "" && r.v !== "" && !isNaN(n1) && !isNaN(n2);
        switch (e.op) {
          case "==":
            return num ? n1 === n2 : l.v === r.v;
          case "!=":
            return num ? n1 !== n2 : l.v !== r.v;
          case "<":
            return num ? n1 < n2 : undefined;
          case ">":
            return num ? n1 > n2 : undefined;
          case "<=":
            return num ? n1 <= n2 : undefined;
          case ">=":
            return num ? n1 >= n2 : undefined;
        }
        return undefined;
      }
      case "call":
        return callCond(e.name, e.args, st);
      case "num":
        return e.v !== "0";
      default:
        return undefined;
    }
  };

  const argStr = (e?: Expr) => (e && (e.t === "str" || e.t === "id" || e.t === "num") ? e.v : undefined);
  const callCond = (name: string, args: Expr[], st: State): boolean | undefined => {
    const a0 = argStr(args[0]);
    switch (name) {
      case "is_method":
        return a0 === undefined ? undefined : a0.split("|").some((x) => x.trim().toUpperCase() === facts.method);
      case "has_totag":
        return facts.totag;
      case "is_request":
        return !facts.reply;
      case "is_reply":
        return !!facts.reply;
      case "t_check_trans":
        if (facts.reply) return undefined;
        if (facts.method === "CANCEL") return true;
        if (facts.method === "ACK") return undefined;
        return false;
      case "t_precheck_trans":
        return facts.reply ? undefined : false;
      case "loose_route":
        if (facts.reply) return undefined;
        return facts.totag ? true : undefined;
      case "isflagset":
        if (!a0) return undefined;
        return st.flags.has(a0) ? st.flags.get(a0) : false;
      case "t_check_status":
        if (!facts.reply || !a0) return undefined;
        return regexTest(`^(${a0})$`, String(facts.reply));
      case "isc_from_as":
        // Assumption: no application server in the chain.
        return false;
      case "term_impu_registered":
      case "is_registered":
      case "pcscf_is_registered":
        // Assumption: the phone involved is registered.
        return facts.reply ? undefined : true;
      case "is_present_hf":
        if (a0 && /^contact$/i.test(a0) && !facts.reply && ["INVITE", "REGISTER", "SUBSCRIBE"].includes(facts.method)) return true;
        return undefined;
      default:
        return undefined;
    }
  };

  // ---- execution ----
  const exec = (list: Stmt[], st: State, mk0: Mark, r: RouteBlock): { flows: Set<Flow>; st: State } => {
    let mk = mk0;
    let cur = st;
    const acc = new Set<Flow>();
    for (const s of list) {
      if (--budget <= 0) {
        res.truncated = true;
        break;
      }
      if (s.k === "inactive") continue;
      markStmt(s, mk);
      let out: Set<Flow> = new Set(["cont"]);
      // Calls inside conditions and right-hand sides: if (Rx_AAR(...) == 0), $x = Ro_CCR(...).
      if (s.k !== "call") for (const e of stmtExprs(s)) for (const c of callsOf(e)) sideCall(c, s, cur, mk);
      switch (s.k) {
        case "call": {
          const info = classifyCall(s, m.component, exists);
          const rv = callCond(s.name, s.args, cur);
          cur.vars.set("$retcode", rv === undefined ? undefined : rv ? "1" : "-1");
          if (s.name === "setflag" && argStr(s.args[0])) cur.flags.set(argStr(s.args[0])!, mk === "path" ? true : undefined);
          if (s.name === "resetflag" && argStr(s.args[0])) cur.flags.set(argStr(s.args[0])!, mk === "path" ? false : undefined);
          if (info.kind === "reply") step("reply", `Reply ${info.code ?? "?"}${info.reason ? ` ${info.reason}` : ""}`, s, mk);
          else if (info.kind === "relay") step("relay", s.name.startsWith("t_relay") ? "Relay (t_relay)" : s.name, s, mk);
          else if (info.kind === "io") step("io", info.io ?? s.name, s, mk);
          else if (info.kind === "arm" && info.target) {
            step("arm", `${info.armLabel}: ${info.target}`, s, mk);
            armed.push({ kind: info.targetKind ?? "", target: info.target, mark: mk });
          } else if (info.kind === "async" && info.target) {
            step("async", `${info.io ?? s.name}: resumes in ${info.target}`, s, mk);
            const t = m.byId.get(`route:${info.target}`);
            if (t) call(t, clone(cur), mk);
          }
          break;
        }
        case "assign": {
          const key = varKey(s.lhs);
          if (key) {
            const v = val(s.rhs, cur);
            cur.vars.set(key, v.known && mk === "path" ? v.v : undefined);
          }
          break;
        }
        case "route": {
          const t = s.dynamic ? undefined : m.byId.get(`route:${s.target}`);
          if (t) out = call(t, cur, mk);
          break;
        }
        case "if": {
          const v = cond(s.cond, cur);
          if (v === true || v === false) {
            decide(s, v ? "yes" : "no");
            markBranch(s, v ? "yes" : "no", mk);
            const body = v ? s.then : (s.else ?? []);
            const rr = exec(body, cur, mk, r);
            out = rr.flows;
            cur = rr.st;
          } else {
            decide(s, null);
            // An error exit (reply >= 300 or a silent exit, nothing relayed) is the
            // unlikely side: the other side stays on the likely path.
            const ua = unhappy(s.then, r);
            const ub = unhappy(s.else ?? [], r);
            const likely = ua !== ub ? (ua ? "no" : "yes") : undefined;
            markBranch(s, "yes", likely === "yes" ? mk : "maybe");
            markBranch(s, "no", likely === "no" ? mk : "maybe");
            const a = exec(s.then, clone(cur), likely === "yes" ? mk : "maybe", r);
            const b = exec(s.else ?? [], clone(cur), likely === "no" ? mk : "maybe", r);
            if (likely === "yes") {
              out = a.flows;
              cur = a.st;
            } else if (likely === "no") {
              out = b.flows;
              cur = b.st;
            } else {
              out = new Set([...a.flows, ...b.flows]);
              cur = a.flows.has("cont") && b.flows.has("cont") ? merge(a.st, b.st) : a.flows.has("cont") ? a.st : b.st;
            }
          }
          break;
        }
        case "switch": {
          const v = val(s.expr, cur);
          const matchIdx = v.known ? s.cases.findIndex((c) => !c.isDefault && c.value === v.v) : -1;
          const defIdx = s.cases.findIndex((c) => c.isDefault);
          const label = (i: number) => {
            // Value of the edge into case i: the run of empty cases before it share the edge.
            let j = i;
            while (j < s.cases.length - 1 && !s.cases[j].body.length) j++;
            let k = j;
            while (k > 0 && !s.cases[k - 1].body.length) k--;
            return s.cases.slice(k, j + 1).map((c) => (c.isDefault ? "default" : `case:${c.value}`)).join("|");
          };
          const run = (from: number, st2: State, mk2: Mark) => {
            let flows = new Set<Flow>(["cont"]);
            let st3 = st2;
            for (let i = from; i < s.cases.length; i++) {
              const rr = exec(s.cases[i].body, st3, mk2, r);
              st3 = rr.st;
              flows = rr.flows;
              if (!flows.has("cont")) break;
            }
            if (flows.has("break")) {
              flows.delete("break");
              flows.add("cont");
            }
            return { flows, st: st3 };
          };
          if (v.known) {
            const idx = matchIdx >= 0 ? matchIdx : defIdx;
            if (idx >= 0) {
              const lb = label(idx);
              decide(s, lb);
              markBranch(s, lb, mk);
              const rr = run(idx, cur, mk);
              out = rr.flows;
              cur = rr.st;
            } else {
              decide(s, "nomatch");
              markBranch(s, "nomatch", mk);
            }
          } else {
            decide(s, null);
            const all = new Set<Flow>();
            let st4: State | undefined;
            s.cases.forEach((c, i) => {
              if (!c.body.length && i < s.cases.length - 1) return;
              markBranch(s, label(i), "maybe");
              const rr = run(i, clone(cur), "maybe");
              rr.flows.forEach((f) => all.add(f));
              if (rr.flows.has("cont")) st4 = st4 ? merge(st4, rr.st) : rr.st;
            });
            if (defIdx < 0) {
              markBranch(s, "nomatch", "maybe");
              all.add("cont");
              st4 = st4 ? merge(st4, cur) : cur;
            }
            out = all;
            if (st4) cur = st4;
          }
          break;
        }
        case "while": {
          const v = cond(s.cond, cur);
          if (v === false) {
            decide(s, "no");
            markBranch(s, "no", mk);
          } else {
            decide(s, null);
            markBranch(s, "yes", "maybe");
            markBranch(s, "no", mk);
            const rr = exec(s.body, clone(cur), "maybe", r);
            if (rr.flows.has("exit")) out = new Set(["cont", "exit"]);
            cur = merge(cur, rr.st);
          }
          break;
        }
        case "block": {
          const rr = exec(s.body, cur, mk, r);
          out = rr.flows;
          cur = rr.st;
          break;
        }
        case "exit":
        case "drop":
          step("exit", s.k === "exit" ? "exit" : "drop", s, mk);
          out = new Set(["exit"]);
          break;
        case "return":
          out = new Set([r.kind === "request_route" ? "exit" : "return"]);
          break;
        case "break":
          out = new Set(["break"]);
          break;
      }
      if (!out.has("cont")) {
        out.forEach((f) => acc.add(f));
        return { flows: acc, st: cur };
      }
      if (out.size > 1) {
        out.forEach((f) => f !== "cont" && acc.add(f));
        mk = "maybe";
      }
    }
    acc.add("cont");
    return { flows: acc, st: cur };
  };

  const sideCall = (c: { name: string; args: Expr[] }, s: Stmt, st: State, mk: Mark) => {
    if (c.name === "route") {
      const a = c.args[0];
      const t = a && (a.t === "id" || a.t === "str") ? m.byId.get(`route:${a.v}`) : undefined;
      if (t) call(t, st, mk);
      return;
    }
    const info: CallInfo = classifyCall(c, m.component, exists);
    if (info.kind === "io") step("io", info.io ?? c.name, s, mk);
    else if (info.kind === "relay") step("relay", c.name.startsWith("t_relay") ? "Relay (t_relay)" : c.name, s, mk);
    else if (info.kind === "reply") step("reply", `Reply ${info.code ?? "?"}${info.reason ? ` ${info.reason}` : ""}`, s, mk);
    else if (info.kind === "arm" && info.target) {
      step("arm", `${info.armLabel}: ${info.target}`, s, mk);
      armed.push({ kind: info.targetKind ?? "", target: info.target, mark: mk });
    } else if (info.kind === "async" && info.target) {
      step("async", `${info.io ?? c.name}: resumes in ${info.target}`, s, mk);
      const t = m.byId.get(`route:${info.target}`);
      if (t) call(t, clone(st), mk);
    }
  };

  /** unhappy: the branch ends the message's processing without relaying it or answering 2xx. */
  const unhappy = (list: Stmt[], r: RouteBlock): boolean => {
    for (const s of list) {
      if (s.k === "inactive") continue;
      if (s.k === "call") {
        const info = classifyCall(s, m.component, exists);
        if (info.kind === "relay" || info.kind === "async") return false;
        if (info.kind === "reply" && /^2/.test(info.code ?? "")) return false;
      }
      if (s.k === "route") return false;
      if (s.k === "exit" || s.k === "drop") return true;
      if (s.k === "return" || s.k === "break") return r.kind === "request_route";
      if (s.k === "if" || s.k === "switch" || s.k === "while" || s.k === "block") return false;
    }
    return false;
  };

  const call = (t: RouteBlock, st: State, mk: Mark): Set<Flow> => {
    res.routes.set(t.id, markOf(res.routes.get(t.id), mk));
    if (stack.includes(t.id) || stack.length > 40) return new Set(["cont"]);
    stack.push(t.id);
    step("route", t.kind === "request_route" ? "request_route" : t.name, { file: t.file, line: t.line }, mk);
    const rr = exec(t.body, st, mk, t);
    stack.pop();
    // Copy state changes back (flags set inside a called route stay set).
    st.flags = rr.st.flags;
    st.vars = rr.st.vars;
    const out = new Set<Flow>();
    for (const f of rr.flows) out.add(f === "return" || f === "break" ? "cont" : f);
    return out;
  };

  const fresh = (): State => ({ flags: new Map(), vars: new Map() });

  if (!sc.reply) {
    const req = m.byId.get("request_route:");
    if (req) {
      res.starts.push(req.id);
      call(req, fresh(), "path");
    }
  } else {
    // Run the request first (quietly) to learn which handlers it arms.
    const reqFacts = { ...sc, id: sc.id + ":req", reply: undefined };
    const pre = follow(m, reqFacts);
    const handlers = new Map<string, Mark>();
    // follow() of the request collected its armed handlers in its steps.
    for (const s of pre.steps) {
      if (s.kind !== "arm") continue;
      const [label, target] = s.text.split(": ");
      const kind = label === "on reply" ? "onreply_route" : label === "on failure" ? "failure_route" : label === "on branch" ? "branch_route" : "failure_route";
      handlers.set(`${kind}:${target}`, markOf(handlers.get(`${kind}:${target}`), s.mark));
    }
    const failure = sc.reply >= 300;
    const main = m.byId.get("onreply_route:");
    if (main) {
      res.starts.push(main.id);
      call(main, fresh(), "path");
    }
    for (const [id, mk] of handlers) {
      const t = m.byId.get(id);
      if (!t) continue;
      if (t.kind === "branch_route") continue;
      if (t.kind === "failure_route" && !failure) continue;
      res.starts.push(id);
      call(t, fresh(), mk);
    }
  }

  // Outcome: the last definite terminal step, else a summary.
  const def = res.steps.filter((s) => s.mark === "path");
  const lastTerm = [...def].reverse().find((s) => s.kind === "relay" || (s.kind === "reply" && !/^Reply 1\d\d/.test(s.text)));
  const relays = res.steps.filter((s) => s.kind === "relay");
  const replies = res.steps.filter((s) => s.kind === "reply" && !/^Reply 1\d\d/.test(s.text));
  if (lastTerm?.kind === "relay") res.outcome = `relayed in ${lastTerm.route.replace(/^[a-z_]+:/, "") || "request_route"}`;
  else if (lastTerm?.kind === "reply") res.outcome = `answered: ${lastTerm.text.replace(/^Reply /, "")}`;
  else if (relays.length || replies.length) res.outcome = `may be ${[relays.length ? "relayed" : "", replies.length ? `answered (${[...new Set(replies.map((r) => r.text.replace(/^Reply /, "").split(" ")[0]))].join(", ")})` : ""].filter(Boolean).join(" or ")}`;
  else res.outcome = sc.reply ? "handled by the reply routes" : "no relay or reply found on the path";
  void armed;
  return res;
}
