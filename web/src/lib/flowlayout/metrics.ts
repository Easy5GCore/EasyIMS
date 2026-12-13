// Quality figures of a laid-out flow graph, computed from the layout output
// alone: how often edges cross, whether any two share a stretch of line,
// and whether a line runs through a node or a label. scripts/flow-metrics.mjs
// prints them for the CSCF templates; the tests hold the layout to them.
import { LABEL_H, labelWidth, type LayoutInput, type LayoutResult, type Pt } from "./geometry.ts";

export interface Metrics {
  nodes: number;
  edges: number;
  /** Points where two different edges cross. */
  crossings: number;
  /** Pairs of segments of different edges that lie on (or within 2px of) each other. */
  overlaps: number;
  /** Edge segments that run through a node's box (its own ends included). */
  throughNodes: number;
  /** Segments that are neither horizontal nor vertical. */
  diagonal: number;
  /** Edge ends that aren't on their node's border. */
  detached: number;
  /** Labels that cover a node, another label, or a line of another edge. */
  labelHits: number;
  bends: number;
  width: number;
  height: number;
}

type Seg = { edge: string; a: Pt; b: Pt };
type Rect = { x0: number; y0: number; x1: number; y1: number };

const EPS = 0.5;
/** Parallel lines closer than this read as one. */
const STACK = 2;
/** A line may touch a box's border (that's where it starts or ends), not its inside. */
const INSET = 2;

const horiz = (s: Seg) => Math.abs(s.a[1] - s.b[1]) < EPS;
const vert = (s: Seg) => Math.abs(s.a[0] - s.b[0]) < EPS;

/** segmentsOf splits every edge into its straight pieces. */
export function segmentsOf(res: LayoutResult): Seg[] {
  const out: Seg[] = [];
  for (const [edge, e] of Object.entries(res.edges)) {
    for (let i = 0; i + 1 < e.points.length; i++) {
      const a = e.points[i];
      const b = e.points[i + 1];
      if (Math.hypot(a[0] - b[0], a[1] - b[1]) < EPS) continue;
      out.push({ edge, a, b });
    }
  }
  return out;
}

/** crossPoint: where two segments meet, if they meet at one point. */
function crossPoint(p: Seg, q: Seg): Pt | undefined {
  const [x1, y1] = p.a;
  const [x2, y2] = p.b;
  const [x3, y3] = q.a;
  const [x4, y4] = q.b;
  const den = (x1 - x2) * (y3 - y4) - (y1 - y2) * (x3 - x4);
  if (Math.abs(den) < 1e-9) return undefined; // parallel: overlaps are counted apart
  const t = ((x1 - x3) * (y3 - y4) - (y1 - y3) * (x3 - x4)) / den;
  const u = ((x1 - x3) * (y1 - y2) - (y1 - y3) * (x1 - x2)) / den;
  const lp = Math.hypot(x2 - x1, y2 - y1);
  const lq = Math.hypot(x4 - x3, y4 - y3);
  const tol = (l: number) => EPS / Math.max(l, EPS);
  if (t < -tol(lp) || t > 1 + tol(lp) || u < -tol(lq) || u > 1 + tol(lq)) return undefined;
  return [x1 + t * (x2 - x1), y1 + t * (y2 - y1)];
}

/** stacked: two parallel segments run along each other for more than a pixel. */
function stacked(p: Seg, q: Seg): boolean {
  if (horiz(p) && horiz(q)) {
    if (Math.abs(p.a[1] - q.a[1]) >= STACK) return false;
    return span(p.a[0], p.b[0], q.a[0], q.b[0]) > 1;
  }
  if (vert(p) && vert(q)) {
    if (Math.abs(p.a[0] - q.a[0]) >= STACK) return false;
    return span(p.a[1], p.b[1], q.a[1], q.b[1]) > 1;
  }
  return false;
}

/** span: how long two intervals overlap. */
const span = (a0: number, a1: number, b0: number, b1: number) => Math.min(Math.max(a0, a1), Math.max(b0, b1)) - Math.max(Math.min(a0, a1), Math.min(b0, b1));

/** clipLength: how much of a segment lies inside a box (Liang-Barsky). */
function clipLength(s: Seg, r: Rect): number {
  const [x0, y0] = s.a;
  const dx = s.b[0] - x0;
  const dy = s.b[1] - y0;
  let t0 = 0;
  let t1 = 1;
  const edges: [number, number][] = [
    [-dx, x0 - r.x0],
    [dx, r.x1 - x0],
    [-dy, y0 - r.y0],
    [dy, r.y1 - y0],
  ];
  for (const [p, q] of edges) {
    if (Math.abs(p) < 1e-12) {
      if (q < 0) return 0;
      continue;
    }
    const t = q / p;
    if (p < 0) t0 = Math.max(t0, t);
    else t1 = Math.min(t1, t);
    if (t0 > t1) return 0;
  }
  return (t1 - t0) * Math.hypot(dx, dy);
}

const inset = (r: Rect, d: number): Rect => ({ x0: r.x0 + d, y0: r.y0 + d, x1: r.x1 - d, y1: r.y1 - d });
const meets = (a: Rect, b: Rect) => a.x0 < b.x1 && b.x0 < a.x1 && a.y0 < b.y1 && b.y0 < a.y1;

/** labelBox: the box the canvas draws an edge's label in. */
export function labelBox(label: string, at: Pt): Rect {
  const w = labelWidth(label);
  return { x0: at[0] - w / 2, y0: at[1] - LABEL_H / 2, x1: at[0] + w / 2, y1: at[1] + LABEL_H / 2 };
}

/** measure computes the quality figures of one layout. */
export function measure(input: LayoutInput, res: LayoutResult): Metrics {
  const segs = segmentsOf(res);
  const ends = new Map<string, [Pt, Pt]>();
  let bends = 0;
  for (const [id, e] of Object.entries(res.edges)) {
    if (e.points.length) ends.set(id, [e.points[0], e.points[e.points.length - 1]]);
    bends += Math.max(0, e.points.length - 2);
  }
  const isEnd = (edge: string, p: Pt) => ends.get(edge)!.some((q) => Math.abs(q[0] - p[0]) < 1 && Math.abs(q[1] - p[1]) < 1);

  // Crossings: distinct points per pair of edges, away from both edges' ends
  // (edges that leave or reach the same node meet only at its border).
  const crossAt = new Map<string, Set<string>>();
  let overlaps = 0;
  for (let i = 0; i < segs.length; i++) {
    for (let j = i + 1; j < segs.length; j++) {
      const p = segs[i];
      const q = segs[j];
      if (p.edge === q.edge) continue;
      if (stacked(p, q)) {
        overlaps++;
        continue;
      }
      const x = crossPoint(p, q);
      if (!x || isEnd(p.edge, x) || isEnd(q.edge, x)) continue;
      const k = p.edge < q.edge ? `${p.edge}\n${q.edge}` : `${q.edge}\n${p.edge}`;
      if (!crossAt.has(k)) crossAt.set(k, new Set());
      crossAt.get(k)!.add(`${Math.round(x[0])},${Math.round(x[1])}`);
    }
  }
  let crossings = 0;
  for (const s of crossAt.values()) crossings += s.size;

  const boxes: Rect[] = [];
  let width = 0;
  let height = 0;
  for (const b of input.boxes) {
    const p = res.nodes[b.id];
    if (!p) continue;
    boxes.push({ x0: p.x, y0: p.y, x1: p.x + b.width, y1: p.y + b.height });
    width = Math.max(width, p.x + b.width);
    height = Math.max(height, p.y + b.height);
  }
  let throughNodes = 0;
  let diagonal = 0;
  for (const s of segs) {
    if (!horiz(s) && !vert(s)) diagonal++;
    for (const r of boxes) if (clipLength(s, inset(r, INSET)) > EPS) throughNodes++;
    width = Math.max(width, s.a[0], s.b[0]);
    height = Math.max(height, s.a[1], s.b[1]);
  }

  let detached = 0;
  const onBorder = (id: string, p: Pt | undefined) => {
    const b = input.boxes.find((x) => x.id === id);
    const at = res.nodes[id];
    if (!b || !at || !p) return false;
    const [x, y] = p;
    const inX = x >= at.x - 1 && x <= at.x + b.width + 1;
    const inY = y >= at.y - 1 && y <= at.y + b.height + 1;
    const onX = Math.abs(x - at.x) <= 1 || Math.abs(x - at.x - b.width) <= 1;
    const onY = Math.abs(y - at.y) <= 1 || Math.abs(y - at.y - b.height) <= 1;
    return (onX && inY) || (onY && inX);
  };
  for (const l of input.links) {
    const e = res.edges[l.id];
    if (!e) continue;
    if (!onBorder(l.source, e.points[0])) detached++;
    if (!onBorder(l.target, e.points[e.points.length - 1])) detached++;
  }

  const labels: { edge: string; r: Rect }[] = [];
  for (const l of input.links) {
    const at = res.edges[l.id]?.label;
    if (l.label && at) labels.push({ edge: l.id, r: labelBox(l.label, at) });
  }
  let labelHits = 0;
  for (let i = 0; i < labels.length; i++) {
    const r = inset(labels[i].r, 1);
    if (boxes.some((b) => meets(r, b))) labelHits++;
    for (let j = i + 1; j < labels.length; j++) if (meets(r, inset(labels[j].r, 1))) labelHits++;
    for (const s of segs) if (s.edge !== labels[i].edge && clipLength(s, r) > EPS) labelHits++;
  }

  return { nodes: input.boxes.length, edges: Object.keys(res.edges).length, crossings, overlaps, throughNodes, diagonal, detached, labelHits, bends, width: Math.round(width), height: Math.round(height) };
}
