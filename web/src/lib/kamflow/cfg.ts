// The detailed control-flow graph of one route block: decisions for
// conditions, grouped action steps, external I/O, route calls, handler
// registrations and terminals (reply, relay, exit, drop, return).

import type { RouteBlock, Stmt } from "./ast.ts";
import { classifyCall, replyTone, type CallInfo } from "./classify.ts";
import { callsOf, humanCond, shortCall } from "./humanize.ts";
import type { ComponentModel } from "./model.ts";
import { exprText } from "./parser.ts";

export type Tone = "info" | "accent" | "warn" | "violet" | "err" | "ok" | "pink" | "neutral";

export type CfgKind =
  | "start"
  | "end"
  | "decision"
  | "switch"
  | "loop"
  | "action"
  | "io"
  | "call"
  | "arm"
  | "async"
  | "reply"
  | "relay"
  | "exit"
  | "inactive"
  | "unparsed";

export interface CfgItem {
  stmt: Stmt;
  text: string;
  fn?: string;
  log?: boolean;
}

export interface CfgNode {
  id: string;
  kind: CfgKind;
  tone: Tone;
  title: string;
  /** Secondary line: raw condition, the call as written, the guard... */
  sub?: string;
  items: CfgItem[];
  /** Statements this node stands for (decision: the if/switch/while). */
  stmts: Stmt[];
  file: string;
  line: number;
  endLine: number;
  guards?: string[];
  inactive?: boolean;
  /** call/arm/async: the route id it leads to. */
  target?: string;
  targetMissing?: boolean;
  /** Free text shown in the panel, e.g. an inactive branch's source. */
  raw?: string;
  info?: CallInfo;
  /** A decision or assignment that talks to the outside (Diameter, HTTP...). */
  io?: string;
}

export type CfgEdgeKind = "flow" | "yes" | "no" | "case" | "loop" | "side";

export interface CfgEdge {
  id: string;
  source: string;
  target: string;
  kind: CfgEdgeKind;
  label?: string;
  inactive?: boolean;
  /** For branch edges: the deciding statement and the branch value ("yes", "no", "case:1", "default", "done"). */
  branch?: { stmt: number; value: string };
}

export interface CfgGraph {
  route: RouteBlock;
  nodes: CfgNode[];
  edges: CfgEdge[];
}

export interface CfgOptions {
  showInactive?: boolean;
  showLogs?: boolean;
}

interface Pend {
  from: string;
  kind: CfgEdgeKind;
  label?: string;
  inactive?: boolean;
  branch?: CfgEdge["branch"];
}

const MAX_ITEMS_TITLE = 3;

export function routeGraph(m: ComponentModel, route: RouteBlock, opts: CfgOptions = {}): CfgGraph {
  const nodes: CfgNode[] = [];
  const edges: CfgEdge[] = [];
  const edgeKeys = new Set<string>();
  let nid = 0;
  const breaks: Pend[][] = [];
  const exists = (name: string) => m.byId.has(`route:${name}`);

  const mk = (n: Omit<CfgNode, "id" | "items" | "stmts"> & { items?: CfgItem[]; stmts?: Stmt[] }): CfgNode => {
    const node: CfgNode = { id: `n${nid++}`, items: [], stmts: [], ...n };
    nodes.push(node);
    return node;
  };
  const connect = (pend: Pend[], to: string, forceInactive = false) => {
    for (const p of pend) {
      const key = `${p.from}>${to}>${p.label ?? ""}`;
      if (edgeKeys.has(key)) continue;
      edgeKeys.add(key);
      edges.push({ id: `e${edges.length}`, source: p.from, target: to, kind: p.kind, label: p.label, inactive: p.inactive || forceInactive || undefined, branch: p.branch });
    }
  };
  const exprIo = (e: Parameters<typeof callsOf>[0]): CallInfo | undefined => {
    for (const c of callsOf(e)) {
      const info = classifyCall(c, m.component, exists);
      if (info.kind === "io" || info.kind === "async") return info;
    }
    return undefined;
  };
  const at = (s: Stmt) => ({ file: s.file, line: s.line, endLine: s.endLine, guards: s.guards, inactive: s.inactive });

  const seq = (list: Stmt[], pendIn: Pend[], inactive: boolean): Pend[] => {
    let pend = pendIn;
    let group: CfgNode | undefined;
    const closeGroup = () => {
      if (group) {
        const shown = group.items.filter((i) => !i.log);
        const first = shown.slice(0, MAX_ITEMS_TITLE).map((i) => i.fn ?? i.text);
        group.title = first.length ? first.join(" · ") + (shown.length > MAX_ITEMS_TITLE ? ` +${shown.length - MAX_ITEMS_TITLE}` : "") : "log";
        group.endLine = Math.max(...group.items.map((i) => i.stmt.endLine));
      }
      group = undefined;
    };
    const addItem = (s: Stmt, item: CfgItem) => {
      if (!group) {
        group = mk({ kind: "action", tone: "neutral", title: "", ...at(s), inactive: inactive || undefined });
        connect(pend, group.id);
        pend = [{ from: group.id, kind: "flow", inactive: inactive || undefined }];
      }
      group.items.push(item);
      group.stmts.push(s);
    };
    const single = (s: Stmt, n: Omit<CfgNode, "id" | "items" | "stmts" | "file" | "line" | "endLine"> & { items?: CfgItem[] }, terminal = false) => {
      closeGroup();
      const node = mk({ ...at(s), ...n, inactive: inactive || n.inactive, stmts: [s] });
      connect(pend, node.id);
      pend = terminal ? [] : [{ from: node.id, kind: "flow", inactive: inactive || undefined }];
      return node;
    };

    for (const s of list) {
      if (!pend.length && !group) {
        // Dead code after exit/return in the same block: Kamailio never runs it.
        if (s.k !== "inactive") continue;
      }
      switch (s.k) {
        case "call": {
          const info = classifyCall(s, m.component, exists);
          const text = shortCall(s.name, s.argsRaw);
          if (info.kind === "plain" || info.kind === "log") {
            if (info.kind === "log" && !opts.showLogs) {
              if (group) {
                group.items.push({ stmt: s, text, fn: s.name, log: true });
                group.stmts.push(s);
              }
              continue;
            }
            addItem(s, { stmt: s, text, fn: s.name, log: info.kind === "log" || undefined });
            break;
          }
          if (info.kind === "reply") {
            const code = info.code ?? "?";
            single(s, { kind: "reply", tone: replyTone(code), title: `Reply ${code}${info.reason ? ` ${info.reason}` : ""}`, sub: text, info, items: [{ stmt: s, text, fn: s.name }] });
          } else if (info.kind === "relay") {
            single(s, { kind: "relay", tone: "ok", title: s.name.startsWith("t_relay") ? "Relay (stateful)" : `Send: ${s.name}`, sub: text, info, items: [{ stmt: s, text, fn: s.name }] });
          } else if (info.kind === "arm") {
            const target = info.target ? `${info.targetKind}:${info.target}` : undefined;
            single(s, { kind: "arm", tone: "warn", title: `${info.armLabel}: ${info.target ?? "?"}`, sub: text, info, target, targetMissing: target ? !m.byId.has(target) : undefined, items: [{ stmt: s, text, fn: s.name }] });
          } else if (info.kind === "async") {
            const target = `route:${info.target}`;
            single(s, { kind: "async", tone: "pink", title: info.io ?? s.name, sub: `${text} → resumes in ${info.target}`, info, target, items: [{ stmt: s, text, fn: s.name }] });
          } else {
            single(s, { kind: "io", tone: "pink", title: info.io ?? s.name, sub: text, info, items: [{ stmt: s, text, fn: s.name }] });
          }
          break;
        }
        case "assign": {
          const text = `${s.lhs} ${s.op} ${s.rhsSrc}`.trim();
          const ext = exprIo(s.rhs);
          if (ext) {
            single(s, { kind: ext.kind === "async" ? "async" : "io", tone: "pink", title: ext.io ?? "external call", sub: text, info: ext, target: ext.kind === "async" ? `route:${ext.target}` : undefined, items: [{ stmt: s, text }] });
            break;
          }
          addItem(s, { stmt: s, text });
          break;
        }
        case "route": {
          const target = s.dynamic ? undefined : `route:${s.target}`;
          single(s, { kind: "call", tone: "accent", title: s.dynamic ? `route(${s.target})` : s.target, sub: s.dynamic ? "computed at run time" : "route call", target, targetMissing: target ? !m.byId.has(target) : undefined });
          break;
        }
        case "if": {
          closeGroup();
          const ext = exprIo(s.cond);
          const d = mk({ kind: "decision", tone: "neutral", title: humanCond(s.cond), sub: s.condSrc, ...at(s), stmts: [s], inactive: inactive || undefined, io: ext?.io, info: ext, target: ext?.kind === "async" ? `route:${ext.target}` : undefined });
          connect(pend, d.id);
          const a = seq(s.then, [{ from: d.id, kind: "yes", label: "yes", inactive: inactive || undefined, branch: { stmt: s.id, value: "yes" } }], inactive);
          const noP: Pend = { from: d.id, kind: "no", label: "no", inactive: inactive || undefined, branch: { stmt: s.id, value: "no" } };
          const b = s.else ? seq(s.else, [noP], inactive) : [noP];
          pend = [...a, ...b];
          break;
        }
        case "switch": {
          closeGroup();
          const d = mk({ kind: "switch", tone: "neutral", title: `Which ${humanExprShort(s.exprSrc)}?`, sub: `switch (${s.exprSrc})`, ...at(s), stmts: [s], inactive: inactive || undefined });
          connect(pend, d.id);
          breaks.push([]);
          let fall: Pend[] = [];
          let labels: string[] = [];
          let hasDefault = false;
          s.cases.forEach((c, i) => {
            const v = c.isDefault ? "default" : (c.value ?? "?");
            if (c.isDefault) hasDefault = true;
            labels.push(v);
            const last = i === s.cases.length - 1;
            if (!c.body.length && !last) return; // "case -2: case -1:" share the next body
            const entry: Pend[] = [{ from: d.id, kind: "case", label: labels.join(", "), inactive: inactive || undefined, branch: { stmt: s.id, value: labels.map((l) => (l === "default" ? "default" : `case:${l}`)).join("|") } }, ...fall];
            labels = [];
            fall = seq(c.body, entry, inactive);
          });
          const br = breaks.pop() ?? [];
          pend = [...br, ...fall];
          if (!hasDefault) pend.push({ from: d.id, kind: "case", label: "no match", inactive: inactive || undefined, branch: { stmt: s.id, value: "nomatch" } });
          break;
        }
        case "while": {
          closeGroup();
          const d = mk({ kind: "loop", tone: "neutral", title: `Repeat while ${humanCond(s.cond)}`, sub: s.condSrc, ...at(s), stmts: [s], inactive: inactive || undefined });
          connect(pend, d.id);
          breaks.push([]);
          const out = seq(s.body, [{ from: d.id, kind: "yes", label: "repeat", inactive: inactive || undefined, branch: { stmt: s.id, value: "yes" } }], inactive);
          connect(
            out.map((p) => ({ ...p, kind: "loop" as const, label: undefined })),
            d.id,
          );
          const br = breaks.pop() ?? [];
          pend = [{ from: d.id, kind: "no", label: "done", inactive: inactive || undefined, branch: { stmt: s.id, value: "no" } }, ...br];
          break;
        }
        case "block":
          closeGroup();
          pend = seq(s.body, pend, inactive);
          break;
        case "exit":
        case "drop":
          single(s, { kind: "exit", tone: "neutral", title: s.k === "exit" ? "Exit" : "Drop", sub: s.k === "exit" ? "stop processing this message" : "discard (no reply, no relay)" }, true);
          break;
        case "return": {
          const v = s.value ? exprText(s.value) : "";
          single(s, { kind: "exit", tone: "neutral", title: route.kind === "request_route" ? "Return (ends processing)" : "Return to caller", sub: v ? `return(${v})` : "return" }, true);
          break;
        }
        case "break":
          closeGroup();
          if (breaks.length) {
            breaks[breaks.length - 1].push(...pend);
            pend = [];
          } else {
            single(s, { kind: "exit", tone: "neutral", title: "Break (ends this route)", sub: "break" }, true);
          }
          break;
        case "inactive": {
          if (!s.body.length && !/[A-Za-z$]/.test(s.src.replace(/#.*$/gm, ""))) break; // only braces
          closeGroup();
          const anchor = pend.length ? pend : [];
          if (!opts.showInactive || s.partial || !s.body.length) {
            const n = mk({ kind: "inactive", tone: "neutral", title: `#!ifdef ${s.guard}`, sub: s.partial ? "inactive; not a complete block on its own" : `inactive · ${countStmts(s.body)} statement${countStmts(s.body) === 1 ? "" : "s"}`, ...at(s), stmts: [s], inactive: true, raw: s.src });
            connect(anchor.map((p) => ({ ...p, kind: "side" as const, label: undefined, inactive: true, branch: undefined })), n.id);
            break;
          }
          const entry = anchor.map((p) => ({ ...p, kind: "side" as const, label: `if ${s.guard}`, inactive: true, branch: undefined }));
          const out = seq(s.body, entry, true);
          pend = [...pend, ...out.map((p) => ({ ...p, inactive: true }))];
          break;
        }
        case "unparsed":
          single(s, { kind: "unparsed", tone: "neutral", title: "Unrecognised statement", sub: s.src.split("\n")[0].slice(0, 60), raw: s.src });
          break;
      }
    }
    closeGroup();
    return pend;
  };

  const start = mk({ kind: "start", tone: kindTone(route.kind), title: routeTitle(route), sub: route.header, file: route.file, line: route.line, endLine: route.line, inactive: route.inactive });
  const rest = seq(route.body, [{ from: start.id, kind: "flow" }], !!route.inactive);
  if (rest.length) {
    const end = mk({
      kind: "end",
      tone: "neutral",
      title: route.kind === "request_route" ? "End of request_route" : route.kind === "route" ? "Return to caller" : "End of route",
      sub: route.kind === "request_route" ? "nothing more happens unless it was relayed or replied" : route.kind === "failure_route" ? "the failure is passed upstream" : route.kind === "onreply_route" ? "the reply continues upstream" : undefined,
      file: route.file,
      line: route.endLine,
      endLine: route.endLine,
    });
    connect(rest, end.id);
  }
  return { route, nodes, edges };
}

function countStmts(list: Stmt[]): number {
  let n = 0;
  for (const s of list) {
    n++;
    if (s.k === "if") n += countStmts(s.then) + countStmts(s.else ?? []);
    else if (s.k === "switch") for (const c of s.cases) n += countStmts(c.body);
    else if (s.k === "while" || s.k === "block") n += countStmts(s.body);
  }
  return n;
}

function humanExprShort(src: string): string {
  if (/^\$retcode$|^\$rc$|^\$\?$/.test(src)) return "return code";
  const m = /^\$(avp|var)\((?:[si]:)?([^)]+)\)$/.exec(src);
  if (m) return m[2].replace(/_/g, " ");
  return src;
}

export function kindTone(kind: RouteBlock["kind"]): Tone {
  switch (kind) {
    case "request_route":
      return "info";
    case "failure_route":
    case "onreply_route":
    case "reply_route":
    case "branch_route":
      return "warn";
    case "event_route":
      return "violet";
    default:
      return "accent";
  }
}

export function routeTitle(r: Pick<RouteBlock, "kind" | "name">): string {
  if (r.kind === "request_route") return "request_route";
  if (r.kind === "onreply_route" && !r.name) return "onreply_route";
  return `${r.kind}[${r.name}]`;
}
