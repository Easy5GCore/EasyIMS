// Layered layout for the flow graphs, done by ELK (Eclipse Layout Kernel):
// toElk describes a graph to ELK, fromElk reads the drawing back. ELK runs in
// its own web worker (components/flow/run-layout.ts); this file never loads
// it, so the tests and the metrics script can hand it any ELK instance.
//
// - Layers run along the direction (RIGHT for LR, DOWN for TB); ELK orders
//   the nodes in each layer to cross as few edges as it can (layer sweep,
//   then greedy switch) and routes every edge orthogonally.
// - Every edge end has a port of its own on the node's side facing its
//   layer gap (FIXED_SIDE: ELK picks the order along the side), so no two
//   edges share an anchor and ELK keeps their legs on separate tracks.
// - Cycles: loop edges, and any edge closing a cycle the walk from the
//   entry finds, are handed to ELK reversed, so ELK sees a graph without
//   cycles. Such a back edge leaves its source on the side facing the
//   previous layer and reaches its target on the side facing the next, so
//   it runs back along the layers between the two without wrapping round
//   either node; fromElk turns its points round again.
// - A self-loop leaves and re-enters its node on the side across the
//   layers (bottom in LR, right in TB).
// - Labels sit on their edge, at its middle layer; ELK keeps room for them
//   there, so no other line or node runs under one.
import type { ElkExtendedEdge, ElkNode, ElkPort, ElkPoint, LayoutOptions } from "elkjs/lib/elk-api";
import { LABEL_H, labelWidth, PORT_GAP, PORT_PAD, type Dir, type LayoutInput, type LayoutResult, type Link, type Pt } from "./geometry.ts";

/** What fromElk needs to know about how toElk described each edge. */
export interface Plan {
  /** Edges handed to ELK target-to-source. */
  reversed: Set<string>;
}

type Side = "NORTH" | "SOUTH" | "EAST" | "WEST";

/** Node sides by role: where edges come in, go out, and where self-loops sit. */
export function sides(dir: Dir): { in: Side; out: Side; loop: Side } {
  return dir === "LR" ? { in: "WEST", out: "EAST", loop: "SOUTH" } : { in: "NORTH", out: "SOUTH", loop: "EAST" };
}

/** The layout options for the whole graph. */
export function graphOptions(dir: Dir): LayoutOptions {
  const lr = dir === "LR";
  return {
    "elk.algorithm": "layered",
    "elk.direction": lr ? "RIGHT" : "DOWN",
    "elk.edgeRouting": "ORTHOGONAL",
    "elk.padding": "[top=24,left=24,bottom=24,right=24]",
    // Cycles are broken by toElk; ELK reverses nothing on its own.
    "elk.layered.cycleBreaking.strategy": "DEPTH_FIRST",
    "elk.layered.layering.strategy": "NETWORK_SIMPLEX",
    "elk.layered.crossingMinimization.strategy": "LAYER_SWEEP",
    "elk.layered.crossingMinimization.greedySwitch.type": "TWO_SIDED",
    "elk.layered.crossingMinimization.greedySwitch.activationThreshold": "0",
    "elk.layered.thoroughness": "12",
    "elk.layered.nodePlacement.strategy": "BRANDES_KOEPF",
    "elk.layered.mergeEdges": "false",
    "elk.layered.unnecessaryBendpoints": "false",
    "elk.separateConnectedComponents": "true",
    "elk.spacing.componentComponent": "48",
    "elk.spacing.nodeNode": lr ? "28" : "40",
    "elk.layered.spacing.nodeNodeBetweenLayers": lr ? "72" : "56",
    "elk.spacing.edgeNode": "16",
    "elk.spacing.edgeEdge": "12",
    "elk.layered.spacing.edgeNodeBetweenLayers": "20",
    "elk.layered.spacing.edgeEdgeBetweenLayers": "12",
    "elk.spacing.portPort": String(PORT_GAP),
    "elk.spacing.edgeLabel": "4",
    "elk.spacing.labelLabel": "4",
    "elk.edgeLabels.placement": "CENTER",
    "elk.layered.edgeLabels.centerLabelPlacementStrategy": "MEDIAN_LAYER",
    "elk.json.edgeCoords": "ROOT",
  };
}

/** The options of one node: measured size, ports fixed to their sides, spread evenly. */
const nodeOptions: LayoutOptions = {
  "elk.portConstraints": "FIXED_SIDE",
  "elk.nodeSize.constraints": "",
  "elk.portAlignment.default": "DISTRIBUTED",
  "elk.spacing.portsSurrounding": `[top=${PORT_PAD},left=${PORT_PAD},bottom=${PORT_PAD},right=${PORT_PAD}]`,
};

/** Labels sit on their edge, in the middle: the canvas draws them as pills over the line. */
const labelOptions: LayoutOptions = { "elk.edgeLabels.inline": "true", "elk.edgeLabels.placement": "CENTER" };

/**
 * backEdges picks the edges to reverse so that the rest has no cycle: the
 * links marked back, and every edge that a depth-first walk from the nodes
 * nothing points at (in input order, then any left) finds going back to a
 * node still on its path.
 */
export function backEdges(nodes: string[], links: Link[]): Set<string> {
  const back = new Set<string>();
  const out = new Map<string, Link[]>(nodes.map((n) => [n, []]));
  const indeg = new Map<string, number>(nodes.map((n) => [n, 0]));
  for (const l of links) {
    if (l.source === l.target || !out.has(l.source) || !out.has(l.target)) continue;
    if (l.back) {
      back.add(l.id);
      continue;
    }
    out.get(l.source)!.push(l);
    indeg.set(l.target, indeg.get(l.target)! + 1);
  }
  const state = new Map<string, 1 | 2>(); // 1 on the path, 2 done
  const visit = (root: string) => {
    if (state.has(root)) return;
    const stack: { n: string; i: number }[] = [{ n: root, i: 0 }];
    state.set(root, 1);
    while (stack.length) {
      const top = stack[stack.length - 1];
      const next = out.get(top.n)![top.i++];
      if (!next) {
        state.set(top.n, 2);
        stack.pop();
        continue;
      }
      const s = state.get(next.target);
      if (s === 1) back.add(next.id);
      else if (!s) {
        state.set(next.target, 1);
        stack.push({ n: next.target, i: 0 });
      }
    }
  };
  for (const n of nodes) if (indeg.get(n) === 0) visit(n);
  for (const n of nodes) visit(n);
  return back;
}

/** toElk describes the graph to ELK. */
export function toElk({ boxes, links, dir }: LayoutInput): { graph: ElkNode; plan: Plan } {
  const side = sides(dir);
  const known = new Set(boxes.map((b) => b.id));
  const used = links.filter((l) => known.has(l.source) && known.has(l.target));
  const reversed = backEdges(
    boxes.map((b) => b.id),
    used,
  );
  const ports = new Map<string, ElkPort[]>(boxes.map((b) => [b.id, []]));
  const port = (node: string, id: string, s: Side) => {
    ports.get(node)!.push({ id, width: 0, height: 0, layoutOptions: { "elk.port.side": s } });
    return id;
  };
  const edges: ElkExtendedEdge[] = [];
  for (const l of used) {
    let from: string;
    let to: string;
    if (l.source === l.target) {
      from = port(l.source, `${l.id}>s`, side.loop);
      to = port(l.target, `${l.id}>t`, side.loop);
    } else if (reversed.has(l.id)) {
      // Handed over target → source: out of the target's far side, into the source's near side.
      from = port(l.target, `${l.id}>t`, side.out);
      to = port(l.source, `${l.id}>s`, side.in);
    } else {
      from = port(l.source, `${l.id}>s`, side.out);
      to = port(l.target, `${l.id}>t`, side.in);
    }
    const e: ElkExtendedEdge = { id: l.id, sources: [from], targets: [to] };
    if (l.label) e.labels = [{ id: `${l.id}>label`, text: l.label, width: labelWidth(l.label), height: LABEL_H, layoutOptions: labelOptions }];
    edges.push(e);
  }
  const children: ElkNode[] = boxes.map((b) => ({
    id: b.id,
    width: b.width,
    height: b.height,
    ports: ports.get(b.id),
    layoutOptions: nodeOptions,
  }));
  return { graph: { id: "root", layoutOptions: graphOptions(dir), children, edges }, plan: { reversed } };
}

const pt = (p: ElkPoint): Pt => [p.x, p.y];

/** fromElk reads ELK's drawing: node corners, edge corners source → target, label centres. */
export function fromElk(laid: ElkNode, plan: Plan): LayoutResult {
  const res: LayoutResult = { nodes: {}, edges: {}, ms: 0 };
  for (const n of laid.children ?? []) res.nodes[n.id] = { x: n.x ?? 0, y: n.y ?? 0 };
  for (const e of laid.edges ?? []) {
    const points: Pt[] = [];
    for (const s of e.sections ?? []) {
      for (const p of [s.startPoint, ...(s.bendPoints ?? []), s.endPoint]) {
        const q = pt(p);
        const last = points[points.length - 1];
        if (!last || Math.abs(last[0] - q[0]) > 0.01 || Math.abs(last[1] - q[1]) > 0.01) points.push(q);
      }
    }
    if (plan.reversed.has(e.id)) points.reverse();
    const out: LayoutResult["edges"][string] = { points };
    const l = e.labels?.[0];
    if (l && l.x !== undefined && l.y !== undefined) out.label = [l.x + (l.width ?? 0) / 2, l.y + (l.height ?? 0) / 2];
    res.edges[e.id] = out;
  }
  return res;
}

/** The part of an ELK instance layoutWithElk uses (elk-api's ELK, in a worker or not). */
export interface ElkLike {
  layout(graph: ElkNode): Promise<ElkNode>;
}

/** layoutWithElk lays a graph out with the given ELK instance. */
export async function layoutWithElk(elk: ElkLike, input: LayoutInput): Promise<LayoutResult> {
  const t0 = performance.now();
  const { graph, plan } = toElk(input);
  const res = fromElk(await elk.layout(graph), plan);
  res.ms = Math.round(performance.now() - t0);
  return res;
}
