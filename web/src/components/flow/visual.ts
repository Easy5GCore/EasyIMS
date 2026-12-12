// Turns the kamflow graphs into laid-out canvas nodes and edges, and applies
// the interaction state (selection, hover, search, follow-a-request).
import type { CfgGraph, CfgNode, Tone } from "@/lib/kamflow/cfg";
import { routeTitle } from "@/lib/kamflow/cfg";
import type { FollowResult, Mark } from "@/lib/kamflow/follow";
import type { Overview, OvNode } from "@/lib/kamflow/overview";
import { routeDoc } from "@/lib/kamflow/kb";
import { layout } from "./layout";
import { ioIcon, type EData, type FollowMark, type VData, type VEdge, type VNode } from "./nodes";

export interface Built {
  nodes: VNode[];
  edges: VEdge[];
  dir: "TB" | "LR";
  cfg?: Map<string, CfgNode>;
  ov?: Map<string, OvNode>;
  /** CFG edge id → the deciding statement and branch value. */
  branch?: Map<string, { stmt: number; value: string }>;
  /** Overview edge id → the statements (call sites) behind it. */
  sites?: Map<string, number[]>;
  routeId?: string;
  /** Nodes the first view fits to: the top of a route, or the main entry of the overview. */
  initial: string[];
}

const KIND_LABEL: Record<string, string> = {
  request_route: "Request route",
  route: "Route",
  failure_route: "Failure route",
  onreply_route: "Reply route",
  reply_route: "Reply route",
  branch_route: "Branch route",
  event_route: "Event route",
};

export function kindLabel(kind: string) {
  return KIND_LABEL[kind] ?? kind;
}

const ITEMS_SHOWN = 4;

function sized(d: Omit<VData, "width" | "height">): VData {
  const pill = ["entry", "exit", "end", "reply", "relay"].includes(d.kind);
  let width = 264;
  let height = 64;
  if (pill) {
    width = Math.min(260, Math.max(150, d.title.length * 7 + 64));
    height = 40;
  } else if (d.kind === "action") {
    height = 34 + (d.title ? 17 : 0) + 16 * Math.min(d.items?.length ?? 0, ITEMS_SHOWN) + (d.more ? 16 : 0);
  } else if (d.kind === "decision" || d.kind === "switch" || d.kind === "loop") {
    width = 280;
    height = 72;
  } else if (d.kind === "route" || d.kind === "missing") {
    width = 240;
    height = 66;
  } else if (d.kind === "start") {
    width = 280;
    height = 66;
  }
  if (d.badges?.length) height += 20;
  return { ...d, width, height };
}

export function buildOverview(ov: Overview, component: string): Built {
  const index = new Map<string, OvNode>();
  const data = new Map<string, VData>();
  for (const n of ov.nodes) {
    index.set(n.id, n);
    if (n.kind === "entry") {
      data.set(n.id, sized({ kind: "entry", tone: n.tone, icon: n.trigger ?? "event", kicker: "Entry", title: n.title, sub: n.sub, dir: "LR" }));
      continue;
    }
    if (n.kind === "missing") {
      data.set(n.id, sized({ kind: "missing", tone: "err", icon: "missing", kicker: "Not defined", title: n.title, sub: n.sub, dir: "LR" }));
      continue;
    }
    const r = n.route!;
    const doc = routeDoc(component, r.kind, r.name);
    const badges: VData["badges"] = [];
    if (r.inactive) badges.push({ text: `#!ifdef ${r.guard ?? "?"}`, title: "Defined in an inactive #!ifdef branch" });
    if (n.stats?.io) badges.push({ text: `${n.stats.io} external I/O`, tone: "pink" });
    if (n.orphan && r.kind === "route") badges.push({ text: "no caller found", tone: "warn", title: "Nothing in these scripts calls or arms this route" });
    if (n.external) badges.push({ text: r.file, title: "Defined in another file" });
    const name = r.kind === "request_route" ? "request_route" : r.name || r.kind;
    data.set(
      n.id,
      sized({
        kind: "route",
        tone: n.tone,
        icon: r.kind === "event_route" ? "event" : r.kind === "request_route" ? "sip" : r.kind === "route" ? "route" : "arm",
        kicker: kindLabel(r.kind),
        title: doc?.title ?? name,
        sub: doc?.title ? `${name} · ${r.file}:${r.line}` : `${r.file}:${r.line}`,
        badges: badges.length ? badges : undefined,
        dir: "LR",
        inactive: r.inactive,
        external: n.external,
        orphan: n.orphan,
      }),
    );
  }
  const edges: VEdge[] = ov.edges.map((e) => {
    const tone: Tone = e.kind === "failure" || e.kind === "reply" || e.kind === "branch" ? "warn" : e.kind === "async" ? "pink" : e.kind === "entry" ? (index.get(e.source)?.tone ?? "info") : "neutral";
    const ed: EData = {
      kind: e.kind,
      tone,
      label: e.kind === "call" || e.kind === "entry" ? (e.count > 1 ? `×${e.count}` : undefined) : e.label,
      dash: e.kind === "async" ? "dot" : e.kind === "failure" || e.kind === "reply" || e.kind === "branch" ? "dash" : undefined,
      inactive: e.inactive,
    };
    return { id: e.id, source: e.source, target: e.target, type: "flow", data: ed };
  });
  const sites = new Map(ov.edges.map((e) => [e.id, e.sites.map((x) => x.stmt).filter((x): x is number => x !== undefined)]));
  return place(data, edges, "LR", { ov: index, sites });
}

export function buildRoute(g: CfgGraph, component: string): Built {
  const index = new Map<string, CfgNode>();
  const data = new Map<string, VData>();
  for (const n of g.nodes) {
    index.set(n.id, n);
    data.set(n.id, sized(cfgData(n, g, component)));
  }
  const edges: VEdge[] = g.edges.map((e) => {
    const tone: Tone = e.kind === "yes" ? "ok" : e.kind === "case" ? "info" : "neutral";
    const ed: EData = {
      kind: e.kind,
      tone: e.inactive ? "neutral" : tone,
      label: e.label,
      dash: e.kind === "loop" || e.kind === "side" ? "dash" : undefined,
      inactive: e.inactive,
    };
    return { id: e.id, source: e.source, target: e.target, type: "flow", data: ed };
  });
  const branch = new Map(g.edges.filter((e) => e.branch).map((e) => [e.id, e.branch!]));
  return place(data, edges, "TB", { cfg: index, branch, routeId: g.route.id }, new Set(g.edges.filter((e) => e.kind === "loop").map((e) => e.id)));
}

function cfgData(n: CfgNode, g: CfgGraph, component: string): Omit<VData, "width" | "height"> {
  const base = { tone: n.tone, dir: "TB" as const, inactive: n.inactive };
  const guards: NonNullable<VData["badges"]> = n.guards?.length && !n.inactive ? n.guards.map((x) => ({ text: x, title: `Only while ${x} (#!ifdef)` })) : [];
  switch (n.kind) {
    case "start": {
      const r = g.route;
      const doc = routeDoc(component, r.kind, r.name);
      return { ...base, kind: "start", icon: "start", kicker: `${kindLabel(r.kind)} · start`, title: doc?.title ?? routeTitle(r), sub: doc?.title ? routeTitle(r) : `${r.file}:${r.line}` };
    }
    case "end":
      return { ...base, kind: "end", icon: "end", kicker: "", title: n.title, sub: n.sub };
    case "decision":
    case "switch":
    case "loop": {
      const badges = [...guards];
      if (n.io) badges.unshift({ text: n.io, tone: "pink" as const, title: "The condition talks to the outside" });
      return { ...base, kind: n.kind, icon: n.kind, kicker: n.kind === "decision" ? "If" : n.kind === "switch" ? "Switch" : "Loop", title: n.title, sub: n.sub, badges: badges.length ? badges : undefined };
    }
    case "action": {
      const shown = n.items.filter((i) => !i.log || n.items.every((x) => x.log));
      const visible = n.items.filter((i) => shown.includes(i));
      return {
        ...base,
        kind: "action",
        icon: "action",
        kicker: `${visible.length} step${visible.length === 1 ? "" : "s"}`,
        title: "",
        items: visible.slice(0, ITEMS_SHOWN).map((i) => ({ text: i.text, log: i.log })),
        more: Math.max(0, visible.length - ITEMS_SHOWN) || undefined,
        badges: guards.length ? guards : undefined,
      };
    }
    case "io":
      return { ...base, kind: "io", icon: ioIcon(n.info?.io ?? n.title), kicker: "External I/O", title: n.title, sub: n.sub, badges: guards.length ? guards : undefined };
    case "async":
      return { ...base, kind: "async", icon: ioIcon(n.info?.io ?? n.title), kicker: `Async · resumes in ${n.info?.target ?? "?"}`, title: n.title, sub: n.items[0]?.text, badges: guards.length ? guards : undefined };
    case "call": {
      const t = n.target?.split(":").slice(1).join(":");
      const doc = t ? routeDoc(component, "route", t) : undefined;
      const badges = [...guards];
      if (n.targetMissing) badges.unshift({ text: "not defined", tone: "err" as const, title: "No route with this name in these files" });
      return { ...base, kind: "call", icon: "call", kicker: "Route call", title: n.title, sub: doc?.title ?? `route(${n.title})`, badges: badges.length ? badges : undefined };
    }
    case "arm":
      return { ...base, kind: "arm", icon: "arm", kicker: "Handler for this transaction", title: n.title, sub: n.sub, badges: guards.length ? guards : undefined };
    case "reply":
      return { ...base, kind: "reply", icon: "reply", kicker: "", title: n.title, sub: n.sub };
    case "relay":
      return { ...base, kind: "relay", icon: "relay", kicker: "", title: n.title, sub: n.sub };
    case "exit":
      return { ...base, kind: "exit", icon: "exit", kicker: "", title: n.title, sub: n.sub };
    case "inactive":
      return { ...base, kind: "inactive", icon: "inactive", kicker: "Inactive #!ifdef branch", title: `Needs ${n.title.replace(/^#!ifdef /, "")}`, sub: n.sub, inactive: true };
    case "unparsed":
      return { ...base, kind: "unparsed", icon: "unparsed", kicker: "Not understood", title: n.title, sub: n.sub };
  }
}

function place(data: Map<string, VData>, edges: VEdge[], dir: "TB" | "LR", idx: Omit<Built, "nodes" | "edges" | "dir" | "initial">, back = new Set<string>()): Built {
  const pos = layout(
    [...data.entries()].map(([id, d]) => ({ id, width: d.width, height: d.height })),
    edges.map((e) => ({ source: e.source, target: e.target, back: back.has(e.id), label: e.data?.label })),
    dir,
  );
  const nodes: VNode[] = [...data.entries()].map(([id, d]) => ({
    id,
    type: "flow",
    position: pos.get(id) ?? { x: 0, y: 0 },
    data: d,
    width: d.width,
    height: d.height,
    draggable: false,
    connectable: false,
  }));
  return { nodes, edges, dir, ...idx, initial: initialNodes(nodes, edges, dir) };
}

/** initialNodes picks what the first view shows at a readable zoom. */
function initialNodes(nodes: VNode[], edges: VEdge[], dir: "TB" | "LR"): string[] {
  if (nodes.length <= 14) return nodes.map((n) => n.id);
  if (dir === "TB") {
    return [...nodes].sort((a, b) => a.position.y - b.position.y).slice(0, 9).map((n) => n.id);
  }
  // Overview: start at the SIP entry and request_route, at a readable zoom.
  const start = nodes.find((n) => n.id === "entry:sip") ?? nodes[0];
  const next = edges.find((e) => e.source === start.id)?.target;
  return next ? [start.id, next] : [start.id];
}

export interface ViewState {
  selected?: string;
  hover?: string;
  matches?: Set<string>;
  follow?: FollowResult;
}

const best = (a?: Mark, b?: Mark): Mark | undefined => (a === "path" || b === "path" ? "path" : a || b);
const worst = (a?: Mark, b?: Mark): Mark | undefined => (!a || !b ? undefined : a === "maybe" || b === "maybe" ? "maybe" : "path");

/** decorate applies selection, hover, search and follow state without re-running the layout. */
export function decorate(b: Built, s: ViewState): { nodes: VNode[]; edges: VEdge[] } {
  const f = s.follow;
  const nodeMark = new Map<string, Mark | undefined>();
  const edgeMark = new Map<string, Mark | undefined>();
  const decided = new Map<string, string>();
  if (f && b.ov) {
    for (const [id, n] of b.ov) if (n.kind === "route") nodeMark.set(id, f.routes.get(id));
    for (const e of b.edges) {
      if (b.ov.get(e.source)?.kind === "entry") {
        if (f.starts.includes(e.target)) {
          const m = nodeMark.get(e.target);
          edgeMark.set(e.id, m);
          nodeMark.set(e.source, best(nodeMark.get(e.source), m));
        }
        continue;
      }
      if (!nodeMark.get(e.target)) continue;
      let m: Mark | undefined;
      for (const sid of b.sites?.get(e.id) ?? []) m = best(m, f.stmts.get(sid));
      edgeMark.set(e.id, m);
    }
  }
  if (f && b.cfg) {
    for (const [id, n] of b.cfg) {
      let m: Mark | undefined;
      for (const st of n.stmts) m = best(m, f.stmts.get(st.id));
      if (n.kind === "start") m = b.routeId ? f.routes.get(b.routeId) : undefined;
      nodeMark.set(id, m);
      const d = m && (n.kind === "decision" || n.kind === "switch" || n.kind === "loop") ? f.decided.get(n.stmts[0]?.id) : undefined;
      if (d !== undefined) decided.set(id, d === null ? "can't tell" : `→ ${d.replace(/case:/g, "").replace(/\|/g, ", ").replace("nomatch", "no match")}`);
    }
    for (const e of b.edges) {
      const src = nodeMark.get(e.source);
      const br = b.branch?.get(e.id);
      if (br) {
        const bm = f.branches.get(br.stmt)?.get(br.value);
        edgeMark.set(e.id, src && bm ? (src === "maybe" ? "maybe" : bm) : undefined);
      } else if (b.cfg.get(e.target)?.kind === "end") edgeMark.set(e.id, src);
      else edgeMark.set(e.id, worst(src, nodeMark.get(e.target)));
    }
    for (const n of b.cfg.values()) {
      if (n.kind !== "end") continue;
      let m: Mark | undefined;
      for (const e of b.edges) if (e.target === n.id) m = best(m, edgeMark.get(e.id));
      nodeMark.set(n.id, m);
    }
  }

  const hotEdges = new Set<string>();
  const focus = s.hover ?? s.selected;
  if (focus) for (const e of b.edges) if (e.source === focus || e.target === focus) hotEdges.add(e.id);
  const searching = !!s.matches?.size;
  const nodes = b.nodes.map((n) => {
    const fm: FollowMark | undefined = f ? (nodeMark.get(n.id) ?? "off") : undefined;
    return {
      ...n,
      data: {
        ...n.data,
        selected: s.selected === n.id,
        hot: s.hover === n.id,
        follow: fm,
        decided: decided.get(n.id),
        match: searching && s.matches!.has(n.id),
      },
    };
  });
  const edges = b.edges.map((e) => {
    const m = f ? edgeMark.get(e.id) : undefined;
    const hot = hotEdges.has(e.id);
    const follow: FollowMark | undefined = f ? (m ?? "off") : undefined;
    return { ...e, data: { ...(e.data as EData), hot, follow }, zIndex: m === "path" || hot ? 1 : 0 };
  });
  return { nodes, edges };
}
