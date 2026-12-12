// Layered layout for the flow graphs, with orthogonal edge routing.
//
// dagre ranks and orders the nodes (crossing minimisation) and reserves a
// slot in every layer an edge passes through, and one for its label. The
// router then draws each edge as straight legs along and across the layers:
// it leaves and enters a node through a port of its own (ports are spread
// along the node's side, ordered by where their edges go), and it turns on a
// track of its own in the gap between two layers, widening a gap that needs
// more tracks. No two edges share a segment and none runs through a node.
// Runs in a web worker (layout.worker.ts); pure, so it also runs inline.
import dagre from "@dagrejs/dagre";
import { labelWidth, PORT_GAP, PORT_PAD, type LayoutInput, type LayoutResult, type Link, type Pt } from "./geometry";

export type { Box, Dir, LayoutInput, LayoutResult, Link, Pt } from "./geometry";

/** Distance between two parallel legs in a gap between layers. */
const TRACK = 12;
const EPS = 0.5;
const LABEL_H = 18;

interface Station {
  rank: number;
  v: number;
  node?: string;
}

interface Seg {
  edge: string;
  gap: number;
  /** Cross-axis position at the gap's near (lower-rank) and far side; a same-rank turn has two near ends. */
  near: number;
  far: number;
  same: boolean;
  /** Runs from the higher rank to the lower one. */
  backward: boolean;
  track?: number;
}

export function layoutGraph({ boxes, links, dir }: LayoutInput): LayoutResult {
  const t0 = performance.now();
  const lr = dir === "LR";
  const g = new dagre.graphlib.Graph({ multigraph: true });
  g.setGraph({
    rankdir: dir,
    nodesep: lr ? 30 : 44,
    ranksep: lr ? 110 : 80,
    edgesep: 18,
    marginx: 24,
    marginy: 24,
    ranker: "network-simplex",
  });
  g.setDefaultEdgeLabel(() => ({}));
  const box = new Map(boxes.map((b) => [b.id, b]));
  // A self-loop goes out of the node's cross-axis side (right in TB, bottom
  // in LR), where no ports are; the layout keeps room for it there.
  const loops: { l: Link; out: number; half: number; ext: number }[] = [];
  const loopRoom = new Map<string, number>();
  for (const l of links) {
    if (l.source !== l.target || !box.has(l.source)) continue;
    const lw = l.label ? labelWidth(l.label) : 0;
    const prev = loopRoom.get(l.source) ?? 0;
    const out = prev + (l.label ? (lr ? LABEL_H / 2 + 8 : lw / 2 + 8) : 14);
    const half = l.label && lr ? lw / 2 + 10 : 14;
    const ext = out + (l.label ? (lr ? LABEL_H / 2 : lw / 2) : 0) + 8;
    loops.push({ l, out, half, ext });
    loopRoom.set(l.source, ext);
  }
  for (const b of boxes) {
    const extra = loopRoom.get(b.id) ?? 0;
    g.setNode(b.id, { width: b.width + (lr ? 0 : extra), height: b.height + (lr ? extra : 0) });
  }
  const used: Link[] = [];
  for (const l of links) {
    if (!box.has(l.source) || !box.has(l.target) || l.source === l.target) continue;
    g.setEdge(
      l.source,
      l.target,
      { weight: l.back ? 0 : 1, minlen: l.back ? 0 : 1, width: l.label ? labelWidth(l.label) : 0, height: l.label ? LABEL_H : 0, labelpos: "c" },
      l.id,
    );
    used.push(l);
  }
  dagre.layout(g);

  // Work along the layers (u) and across them (v), whatever the direction.
  const U = (p: { x: number; y: number }) => (lr ? p.x : p.y);
  const V = (p: { x: number; y: number }) => (lr ? p.y : p.x);
  const node = new Map<string, { u: number; v: number; su: number; sv: number; rank: number }>();
  for (const b of boxes) {
    const n = g.node(b.id) as { x: number; y: number };
    // The loop room is on the + side: the node itself sits at the - end.
    node.set(b.id, { u: U(n), v: V(n) - (loopRoom.get(b.id) ?? 0) / 2, su: lr ? b.width : b.height, sv: lr ? b.height : b.width, rank: 0 });
  }
  const key = (u: number) => Math.round(u * 10);
  const edgeInfo = used.map((l) => {
    const e = g.edge({ v: l.source, w: l.target, name: l.id }) as { points?: { x: number; y: number }[]; x?: number; y?: number };
    const dummies = (e.points ?? []).slice(1, -1).map((p) => ({ u: U(p), v: V(p) }));
    const label = l.label && e.x !== undefined && e.y !== undefined ? { u: U(e as { x: number; y: number }), v: V(e as { x: number; y: number }) } : undefined;
    return { l, dummies, label };
  });
  const rankKeys = new Set<number>();
  for (const n of node.values()) rankKeys.add(key(n.u));
  for (const e of edgeInfo) for (const d of e.dummies) rankKeys.add(key(d.u));
  const sortedKeys = [...rankKeys].sort((a, b) => a - b);
  const rankOf = new Map(sortedKeys.map((k, i) => [k, i]));
  const R = sortedKeys.length;
  const center = sortedKeys.map((k) => k / 10);
  const lo = center.slice();
  const hi = center.slice();
  for (const n of node.values()) {
    n.rank = rankOf.get(key(n.u))!;
    lo[n.rank] = Math.min(lo[n.rank], n.u - n.su / 2);
    hi[n.rank] = Math.max(hi[n.rank], n.u + n.su / 2);
  }
  for (const e of edgeInfo) {
    if (!e.label) continue;
    const r = rankOf.get(key(e.label.u));
    if (r === undefined) continue;
    const half = (lr ? labelWidth(e.l.label!) : LABEL_H) / 2;
    lo[r] = Math.min(lo[r], e.label.u - half);
    hi[r] = Math.max(hi[r], e.label.u + half);
  }

  // Each edge passes through stations, one per layer; consecutive stations
  // are joined through the gap between their layers.
  const stations = new Map<string, Station[]>();
  const segs: Seg[] = [];
  const segsOf = new Map<string, Seg[]>();
  for (const e of edgeInfo) {
    const s = node.get(e.l.source)!;
    const t = node.get(e.l.target)!;
    const st: Station[] = [{ rank: s.rank, v: s.v, node: e.l.source }];
    for (const d of e.dummies) {
      const r = rankOf.get(key(d.u));
      if (r !== undefined) st.push({ rank: r, v: d.v });
    }
    st.push({ rank: t.rank, v: t.v, node: e.l.target });
    stations.set(e.l.id, st);
  }

  // Ports: each edge end gets its own spot on the node side facing the gap
  // it goes through, in the order of where the edge goes next.
  const ends = new Map<string, { edge: string; at: number; other: number }[]>();
  const sideOf = (st: Station[], i: number, j: number) => (st[j].rank < st[i].rank ? "-" : "+");
  for (const [id, st] of stations) {
    const last = st.length - 1;
    for (const [i, j] of [
      [0, 1],
      [last, last - 1],
    ] as const) {
      const k = `${st[i].node}${sideOf(st, i, j)}`;
      if (!ends.has(k)) ends.set(k, []);
      ends.get(k)!.push({ edge: id, at: i, other: st[j].v });
    }
  }
  const port = new Map<string, number>(); // `${edge}:${stationIndex}` → v
  for (const [k, list] of ends) {
    const n = node.get(k.slice(0, -1))!;
    list.sort((a, b) => a.other - b.other || a.edge.localeCompare(b.edge));
    const room = n.sv - 2 * PORT_PAD;
    const gap = list.length > 1 ? Math.max(3, Math.min(PORT_GAP, room / (list.length - 1))) : 0;
    list.forEach((p, i) => port.set(`${p.edge}:${p.at}`, n.v + (i - (list.length - 1) / 2) * gap));
  }
  for (const [id, st] of stations) {
    st[0].v = port.get(`${id}:0`) ?? st[0].v;
    st[st.length - 1].v = port.get(`${id}:${st.length - 1}`) ?? st[st.length - 1].v;
  }

  for (const [id, st] of stations) {
    const list: Seg[] = [];
    for (let i = 0; i + 1 < st.length; i++) {
      const a = st[i];
      const b = st[i + 1];
      if (a.rank === b.rank) {
        list.push({ edge: id, gap: a.rank, near: a.v, far: b.v, same: true, backward: false });
      } else {
        const fwd = b.rank > a.rank;
        list.push({ edge: id, gap: Math.min(a.rank, b.rank), near: fwd ? a.v : b.v, far: fwd ? b.v : a.v, same: false, backward: !fwd });
      }
    }
    segsOf.set(id, list);
    segs.push(...list);
  }

  // Tracks: legs whose spans overlap get different tracks; a leg that
  // leaves the near side where another reaches the far side turns first
  // (else their stubs would overlap); the order nests the turns of a fan.
  const byGap = new Map<number, Seg[]>();
  for (const s of segs) {
    if (!s.same && Math.abs(s.near - s.far) < EPS) {
      s.far = s.near; // straight across
      continue;
    }
    if (!byGap.has(s.gap)) byGap.set(s.gap, []);
    byGap.get(s.gap)!.push(s);
  }
  const tracks = new Array<number>(R + 1).fill(0);
  for (const [gapIdx, list] of byGap) {
    const prio = (s: Seg) => (s.same ? 0 : s.far > s.near ? 1 : 2);
    list.sort((a, b) => prio(a) - prio(b) || (prio(a) === 1 ? b.near - a.near : a.near - b.near) || a.edge.localeCompare(b.edge));
    const nearEnds = (s: Seg) => (s.same ? [s.near, s.far] : [s.near]);
    const before = new Map<Seg, Seg[]>(list.map((s) => [s, []]));
    const indeg = new Map<Seg, number>(list.map((s) => [s, 0]));
    for (const p of list)
      for (const q of list)
        if (p !== q && !q.same && nearEnds(p).some((v) => Math.abs(v - q.far) < TRACK)) {
          before.get(p)!.push(q);
          indeg.set(q, indeg.get(q)! + 1);
        }
    const occupied: [number, number][][] = [];
    const lb = new Map<Seg, number>();
    const left = new Set(list);
    while (left.size) {
      const s = list.find((x) => left.has(x) && indeg.get(x) === 0) ?? list.find((x) => left.has(x))!;
      left.delete(s);
      const a = Math.min(s.near, s.far);
      const b = Math.max(s.near, s.far);
      let t = lb.get(s) ?? 0;
      while (occupied[t]?.some(([x, y]) => !(b + TRACK <= x || y + TRACK <= a))) t++;
      (occupied[t] ??= []).push([a, b]);
      s.track = t;
      for (const q of before.get(s)!) {
        indeg.set(q, indeg.get(q)! - 1);
        lb.set(q, Math.max(lb.get(q) ?? 0, t + 1));
      }
    }
    tracks[gapIdx] = occupied.length;
  }

  // Widen the gaps that need more room, then place the tracks.
  const shift = new Array<number>(R + 1).fill(0);
  const gapLo = (j: number) => hi[j];
  const gapHi = (j: number) => (j + 1 < R ? lo[j + 1] : hi[j]);
  let acc = 0;
  for (let j = 0; j < R; j++) {
    shift[j] = acc;
    const need = (tracks[j] + 1) * TRACK;
    const have = gapHi(j) - gapLo(j);
    if (j + 1 < R && have < need) acc += need - have;
  }
  for (let j = 0; j < R; j++) {
    lo[j] += shift[j];
    hi[j] += shift[j];
    center[j] += shift[j];
  }
  const trackU = (j: number, t: number) => {
    const n = tracks[j];
    const a = hi[j];
    const w = j + 1 < R ? lo[j + 1] - a : (n + 1) * TRACK;
    const step = Math.min(24, w / (n + 1));
    return a + (w - step * (n + 1)) / 2 + step * (t + 1);
  };

  const P = (u: number, v: number): Pt => (lr ? [u, v] : [v, u]);
  const result: LayoutResult = { nodes: {}, edges: {}, ms: 0 };
  for (const [id, n] of node) {
    n.u += shift[n.rank];
    const u0 = n.u - n.su / 2;
    const v0 = n.v - n.sv / 2;
    result.nodes[id] = lr ? { x: u0, y: v0 } : { x: v0, y: u0 };
  }
  const sideU = (id: string, side: "-" | "+") => {
    const n = node.get(id)!;
    return side === "+" ? n.u + n.su / 2 : n.u - n.su / 2;
  };
  for (const e of edgeInfo) {
    const id = e.l.id;
    const st = stations.get(id)!;
    const last = st.length - 1;
    const pts: [number, number][] = [[sideU(e.l.source, sideOf(st, 0, 1)), st[0].v]];
    for (const s of segsOf.get(id)!) {
      const from = s.backward ? s.far : s.near;
      const to = s.backward ? s.near : s.far;
      if (s.track === undefined) {
        pts.push([pts[pts.length - 1][0], from]);
        continue; // straight: the next corner (or the end) continues at this height
      }
      const x = trackU(s.gap, s.track);
      pts.push([x, from], [x, to]);
    }
    pts.push([sideU(e.l.target, sideOf(st, last, last - 1)), st[last].v]);
    result.edges[id] = { points: tidy(pts).map(([u, v]) => P(u, v)) };
    if (e.label) {
      const r = rankOf.get(key(e.label.u));
      result.edges[id].label = P(e.label.u + (r !== undefined ? shift[r] : 0), e.label.v);
    }
  }
  for (const { l, out, half } of loops) {
    const n = node.get(l.source)!;
    const side = n.v + n.sv / 2;
    const a = Math.min(half, n.su / 2 - 6);
    result.edges[l.id] = { points: [P(n.u - a, side), P(n.u - a, side + out), P(n.u + a, side + out), P(n.u + a, side)] };
    if (l.label) result.edges[l.id].label = P(n.u, side + out);
  }
  result.ms = Math.round(performance.now() - t0);
  return result;
}

/** tidy drops repeated points and the middle of straight runs. */
function tidy(pts: [number, number][]): [number, number][] {
  const out: [number, number][] = [];
  for (const p of pts) {
    const q = out[out.length - 1];
    if (q && Math.abs(q[0] - p[0]) < 0.01 && Math.abs(q[1] - p[1]) < 0.01) continue;
    const r = out[out.length - 2];
    if (q && r && ((Math.abs(r[0] - q[0]) < 0.01 && Math.abs(q[0] - p[0]) < 0.01) || (Math.abs(r[1] - q[1]) < 0.01 && Math.abs(q[1] - p[1]) < 0.01))) out[out.length - 1] = p;
    else out.push(p);
  }
  return out;
}
