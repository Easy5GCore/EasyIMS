// The overview graph of a component: route blocks as nodes; route() calls,
// handler registrations (t_on_reply/t_on_failure/t_on_branch) and async
// resumes as edges; implicit entry points (SIP in, replies, timers, events).

import type { RouteBlock, Stmt } from "./ast.ts";
import { classifyCall } from "./classify.ts";
import { kindTone, routeTitle, type Tone } from "./cfg.ts";
import { callsOf, stmtExprs } from "./humanize.ts";
import { walk, type ComponentModel } from "./model.ts";

export type OvKind = "entry" | "route" | "missing";
export type OvEdgeKind = "call" | "failure" | "reply" | "branch" | "async" | "entry";

export interface OvNode {
  id: string;
  kind: OvKind;
  tone: Tone;
  title: string;
  sub?: string;
  route?: RouteBlock;
  /** For entries: what triggers it (icon hint). */
  trigger?: "sip" | "reply" | "timer" | "http" | "startup" | "event" | "rpc";
  /** Defined in another file than the one in focus. */
  external?: boolean;
  /** Nothing in the scripts calls or arms it. */
  orphan?: boolean;
  stats?: { stmts: number; calls: number; io: number };
}

export interface OvEdge {
  id: string;
  source: string;
  target: string;
  kind: OvEdgeKind;
  label?: string;
  count: number;
  sites: { file: string; line: number; stmt?: number }[];
  inactive?: boolean;
}

export interface Overview {
  nodes: OvNode[];
  edges: OvEdge[];
}

export interface OverviewOptions {
  /** Only routes defined in this file (relative path), plus their direct neighbours. */
  file?: string;
  showInactive?: boolean;
}

function eventTrigger(name: string): { title: string; trigger: OvNode["trigger"] } {
  if (name.startsWith("htable:expired:")) return { title: `Timer: ${name.slice(15)} entry expires`, trigger: "timer" };
  if (name === "htable:mod-init") return { title: "Startup (tables loaded)", trigger: "startup" };
  if (name.startsWith("core:worker-one-init")) return { title: "Startup (first worker)", trigger: "startup" };
  if (name === "xhttp:request") return { title: "HTTP request in", trigger: "http" };
  if (name === "nghttp2:request") return { title: "HTTP/2 request in", trigger: "http" };
  if (name === "uac:reply") return { title: "Reply to a request this CSCF sent", trigger: "reply" };
  if (name.startsWith("tm:local-request")) return { title: "Request generated locally", trigger: "sip" };
  if (name.startsWith("tm:branch-failure")) return { title: "Branch failure", trigger: "reply" };
  if (name.startsWith("dialog:")) return { title: `Dialog ${name.slice(7)}`, trigger: "event" };
  if (name.startsWith("xmlrpc:")) return { title: "XML-RPC request in", trigger: "rpc" };
  if (name.startsWith("websocket:")) return { title: `WebSocket ${name.slice(10)}`, trigger: "event" };
  return { title: `Event ${name}`, trigger: "event" };
}

export interface RouteLink {
  kind: OvEdgeKind;
  target: string;
  label?: string;
  stmt: Stmt;
  inactive: boolean;
}

/** routeLinks lists everything a route hands control to. */
export function routeLinks(m: ComponentModel, r: RouteBlock): RouteLink[] {
  const out: RouteLink[] = [];
  const exists = (n: string) => m.byId.has(`route:${n}`);
  walk(
    r.body,
    (s, inactive) => {
      inactive = inactive || !!r.inactive;
      if (s.k === "route" && !s.dynamic) out.push({ kind: "call", target: `route:${s.target}`, stmt: s, inactive });
      const calls = s.k === "call" ? [{ name: s.name, args: s.args }] : [];
      for (const e of stmtExprs(s)) calls.push(...callsOf(e).filter((c) => !(s.k === "call" && c.args === s.args)));
      for (const c of calls) {
        if (c.name === "route") {
          const a = c.args[0];
          if (a && (a.t === "id" || a.t === "str")) out.push({ kind: "call", target: `route:${a.v}`, stmt: s, inactive });
          continue;
        }
        const info = classifyCall(c, m.component, exists);
        if (info.kind === "arm" && info.target) {
          const kind = info.targetKind === "failure_route" ? "failure" : info.targetKind === "branch_route" ? "branch" : "reply";
          out.push({ kind, target: `${info.targetKind}:${info.target}`, label: info.armLabel, stmt: s, inactive });
        }
        if (info.kind === "async" && info.target) out.push({ kind: "async", target: `route:${info.target}`, label: "resumes after reply", stmt: s, inactive });
      }
    },
    false,
    false,
  );
  return out;
}

function stats(r: RouteBlock, m: ComponentModel) {
  let stmts = 0;
  let calls = 0;
  let io = 0;
  const exists = (n: string) => m.byId.has(`route:${n}`);
  walk(
    r.body,
    (s) => {
      stmts++;
      if (s.k === "route") calls++;
      if (s.k === "call") {
        const k = classifyCall(s, m.component, exists).kind;
        if (k === "io" || k === "async") io++;
      }
    },
    false,
    true,
  );
  return { stmts, calls, io };
}

export function overviewGraph(m: ComponentModel, opts: OverviewOptions = {}): Overview {
  const nodes = new Map<string, OvNode>();
  const edges = new Map<string, OvEdge>();
  const routes = [...m.byId.values()].filter((r) => opts.showInactive || !r.inactive);

  const addRoute = (r: RouteBlock, external = false) => {
    if (nodes.has(r.id)) return;
    nodes.set(r.id, {
      id: r.id,
      kind: "route",
      tone: kindTone(r.kind),
      title: routeTitle(r),
      sub: `${r.file}:${r.line}`,
      route: r,
      external: external || undefined,
      stats: stats(r, m),
    });
  };
  const addEdge = (source: string, target: string, kind: OvEdgeKind, site: { file: string; line: number; stmt?: number }, label?: string, inactive = false) => {
    const key = `${source}>${target}>${kind}`;
    const e = edges.get(key);
    if (e) {
      e.count++;
      e.sites.push(site);
      if (!inactive) e.inactive = undefined;
      return;
    }
    edges.set(key, { id: `oe${edges.size}`, source, target, kind, label, count: 1, sites: [site], inactive: inactive || undefined });
  };

  for (const r of routes) addRoute(r);
  for (const r of routes) {
    for (const l of routeLinks(m, r)) {
      if (l.inactive && !opts.showInactive) continue;
      if (!nodes.has(l.target)) {
        const [kind, ...rest] = l.target.split(":");
        const name = rest.join(":");
        const def = m.byId.get(l.target);
        if (def && (opts.showInactive || !def.inactive)) addRoute(def);
        else nodes.set(l.target, { id: l.target, kind: "missing", tone: "err", title: `${kind}[${name}]`, sub: "not defined in these files" });
      }
      addEdge(r.id, l.target, l.kind, { file: l.stmt.file, line: l.stmt.line, stmt: l.stmt.id }, l.label, l.inactive);
    }
  }

  // Implicit entry points.
  const entry = (id: string, title: string, trigger: OvNode["trigger"], sub?: string) => {
    if (!nodes.has(id)) nodes.set(id, { id, kind: "entry", tone: trigger === "timer" || trigger === "startup" || trigger === "event" ? "violet" : "info", title, trigger, sub });
    return id;
  };
  const req = m.byId.get("request_route:");
  if (req && nodes.has(req.id)) addEdge(entry("entry:sip", "SIP request in", "sip", "every request from the network"), req.id, "entry", { file: req.file, line: req.line });
  const rep = m.byId.get("onreply_route:");
  if (rep && nodes.has(rep.id)) addEdge(entry("entry:reply", "SIP reply in", "reply", "every reply, before the transaction's own handler"), rep.id, "entry", { file: rep.file, line: rep.line });
  for (const r of routes) {
    if (r.kind !== "event_route") continue;
    const t = eventTrigger(r.name);
    addEdge(entry(`entry:${r.id}`, t.title, t.trigger, r.name), r.id, "entry", { file: r.file, line: r.line });
  }
  // Routes started by modules: rtimer, xmlrpc.
  const timers = new Map<string, string>();
  for (const mp of m.modparams) {
    if (mp.module === "rtimer" && mp.param === "timer") {
      const name = /name=([^;]+)/.exec(mp.value)?.[1];
      const iv = /interval=([^;]+)/.exec(mp.value)?.[1];
      if (name && iv) timers.set(name, iv);
    }
  }
  for (const mp of m.modparams) {
    if (mp.inactive && !opts.showInactive) continue;
    let target: string | undefined;
    let title = "";
    let trigger: OvNode["trigger"] = "event";
    if (mp.module === "rtimer" && mp.param === "exec") {
      target = /route=([^;]+)/.exec(mp.value)?.[1];
      const tn = /timer=([^;]+)/.exec(mp.value)?.[1];
      const iv = tn ? timers.get(tn) : undefined;
      title = iv ? `Timer: every ${iv} s` : "Timer";
      trigger = "timer";
    } else if (mp.module === "xmlrpc" && mp.param === "route") {
      target = mp.value;
      title = "XML-RPC request in";
      trigger = "rpc";
    } else {
      target = /\broute=([A-Za-z0-9_]+)/.exec(mp.value)?.[1];
      title = `${mp.module} module`;
    }
    if (!target) continue;
    const r = m.byId.get(`route:${target}`);
    if (!r || !nodes.has(r.id)) continue;
    addEdge(entry(`entry:mp:${mp.module}:${target}`, title, trigger, `modparam("${mp.module}", "${mp.param}")`), r.id, "entry", { file: mp.file, line: mp.line });
  }

  // Orphans: defined but nothing reaches them.
  const incoming = new Set([...edges.values()].map((e) => e.target));
  for (const n of nodes.values()) if (n.kind === "route" && !incoming.has(n.id)) n.orphan = true;

  let out: Overview = { nodes: [...nodes.values()], edges: [...edges.values()] };
  if (opts.file) out = focusFile(out, opts.file);
  return out;
}

/** focusFile keeps the routes of one file plus their direct neighbours (marked external). */
function focusFile(g: Overview, file: string): Overview {
  const own = new Set(g.nodes.filter((n) => n.route?.file === file).map((n) => n.id));
  const keep = new Set(own);
  for (const e of g.edges) {
    if (own.has(e.source)) keep.add(e.target);
    if (own.has(e.target)) keep.add(e.source);
  }
  const nodes = g.nodes.filter((n) => keep.has(n.id)).map((n) => (n.kind === "route" && !own.has(n.id) ? { ...n, external: true } : n));
  const edges = g.edges.filter((e) => keep.has(e.source) && keep.has(e.target) && (own.has(e.source) || own.has(e.target)));
  return { nodes, edges };
}
