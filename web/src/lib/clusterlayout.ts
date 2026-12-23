/*
 * The EasyCore cluster diagram's layout: where every box, line and label of
 * the drawing goes, from the cluster view (cluster.ts) alone, and the check
 * that proves the drawing clean (checkLayout: no two lines cross or touch, no
 * line runs through a box, no label overlaps another or a box or is crossed
 * by a line, nothing leaves the canvas). ClusterDiagram.tsx draws exactly
 * these boxes and lines; clusterlayout.test.ts runs the check over every
 * shape of the cluster.
 *
 * The picture, left to right EasyIMS, the packet core, EasyDNS and the ePDG
 * (DRAW_ORDER), each pair a column with Node A above Node B and the pair's
 * own lines between them. The upstream router sits on the transit bus over
 * the columns: every Node A drops onto it. Under the columns runs the same
 * transit again ("Same Segment"): every Node B drops onto it. The core's BGP
 * sessions run node to node, a line each: Core A and Core B with each EasyIMS
 * node (left of the core) and each EasyDNS node (right of it). Three of each
 * four cross the gap between the columns: A to A, A to B, B to B. The fourth,
 * Core B to the pair's Node A, cannot cross it without a crossing, so it
 * leaves Core B downwards, runs under the bottom transit and rises outside its
 * pair's column into Node A. The bottom transit is drawn in three pieces for
 * those two lines to pass: with all eight sessions and both buses whole the
 * drawing cannot be made without a crossing (the graph is not planar), and
 * every piece is the same segment, so says its label.
 *
 * SHARED FILE: byte-identical in EasyOpen5GS, EasyIMS and EasyDNS (see
 * cluster.ts and cluster.shared.json).
 */

import type { ClusterKind, ClusterLineView, ClusterLinkView, ClusterNote, ClusterPairView, ClusterSessionView, ClusterTone, ClusterView } from "./cluster.ts";

/** The columns, left to right: the core between the two pairs it peers with over BGP. */
export const DRAW_ORDER: ClusterKind[] = ["ims", "core", "dns", "epdg"];

/** textW estimates a label's width in the drawing (no layout pass): generous, so the checks hold in any sans font. */
export const textW = (t: string, size: number, mono?: boolean, bold?: boolean) => t.length * size * (mono ? 0.61 : bold ? 0.6 : 0.55);

/** The canvas: margins, card width, the gaps between the columns. */
export const M = 20;
export const CW = 272;
const X0 = 80;
/** A gap the core's BGP lines cross (EasyIMS to core, core to EasyDNS). */
const GAP_BGP = 228;
/** The gap between EasyDNS and the ePDG: the outer line to EasyDNS Node A rises in it. */
const GAP_END = 124;
/** Node A's drop to the top bus and Node B's to the bottom one, from the card's left. */
export const DROP_DX = 24;
export const RY = 16;
export const RH = 78;
export const ROUTER_W = 270;
/** The top bus (with the router). */
export const BUS = RY + RH + 46;
const HEAD_Y = BUS + 18;
/** Between Node A and Node B: the pair's lines, and the labels of the A-to-B BGP lines. */
const PAIR_GAP = 140;
export const ROW = 19;
/** A pair's lines: their x from the card's left (ha0 link, heartbeat, replication), their label right of them. */
export const LINE_DX = [12, 98, 184];
export const LABEL_DX = 8;

/** The card's left of each column. */
export const COL_X: Record<ClusterKind, number> = {
  ims: X0,
  core: X0 + CW + GAP_BGP,
  dns: X0 + 2 * CW + 2 * GAP_BGP,
  epdg: X0 + 3 * CW + 2 * GAP_BGP + GAP_END,
};
export const W = COL_X.epdg + CW + 40;

/** Where the BGP lines meet the cards, down from a card's top or up from its bottom. */
const Y_AA = 66;
const Y_Z = 52;
const Y_BB = 64;
/** The A-to-B line's riser, this far from the other pair's card edge. */
const Z_DX = 28;
/** Where the outer lines leave Core B's bottom (the EasyIMS one, then the EasyDNS one), from its left. */
const OUT_DX: Record<"ims" | "dns", number> = { ims: 104, dns: 168 };
/** The outer line to EasyIMS Node A rises here, left of the EasyIMS column. */
const OUT_X_IMS = M + 18;
/** The outer line to EasyDNS Node A rises here, between the EasyDNS and ePDG columns. */
const OUT_X_DNS = COL_X.dns + CW + GAP_END / 2;

export type Pt = [number, number];

/** LBox is a box of the drawing: a card, a pair's header, the router, or a label. */
export interface LBox {
  id: string;
  kind: "router" | "head" | "card" | "label";
  x: number;
  y: number;
  w: number;
  h: number;
}

/** LPath is a line: a node's drop to a bus, the router's riser, a pair's line or a BGP session. ends are the boxes it may meet (its own ends). */
export interface LPath {
  id: string;
  kind: "drop" | "riser" | "pair" | "bgp";
  pts: Pt[];
  ends: string[];
}

/** LBus is a run of the transit: the top bus (with the router) or a piece of the bottom one. taps are where lines meet it. */
export interface LBus {
  id: string;
  x1: number;
  x2: number;
  y: number;
  taps: number[];
  label: LBox;
  text: string;
}

/** HeadRow is one line of a pair's header. */
export interface HeadRow {
  text: string;
  y: number;
  size: number;
  weight: number;
  tone: ClusterTone | "ink" | "muted";
}

export interface LHead {
  p: ClusterPairView;
  box: LBox;
  rows: HeadRow[];
}

/** LBgp is one BGP session's line and its label (title, state, prefixes). */
export interface LBgp {
  id: string;
  peer: "ims" | "dns";
  s: ClusterSessionView;
  link: ClusterLinkView;
  path: LPath;
  label: LBox;
}

/** LPairLine is one of a pair's own lines with its label's box and scale. */
export interface LPairLine {
  l: ClusterLineView;
  path: LPath;
  label: LBox;
  titleSize: number;
  detailSize: number;
  details: string[];
}

export interface ClusterLayout {
  W: number;
  H: number;
  /** Node A's top, Node B's top, every card's height and its rows. */
  CY: number;
  yB: number;
  ch: number;
  rowsN: number;
  bus2: number;
  outY: number;
  heads: LHead[];
  cards: { kind: ClusterKind; id: "a" | "b"; box: LBox }[];
  pairLines: { kind: ClusterKind; lines: LPairLine[] }[];
  buses: LBus[];
  drops: { kind: ClusterKind; id: "a" | "b"; path: LPath }[];
  riser: LPath;
  router: LBox;
  bgp: LBgp[];
  footer: LBox;
  /** Every box, label and line, for the check. */
  boxes: LBox[];
  paths: LPath[];
}

export const cardId = (kind: ClusterKind, id: "a" | "b") => `card:${kind}:${id}`;

/** cardHeight is every card's height (they are all the same): the rows, the pill rows and the "+N More" line of the fullest one. */
export function cardHeight(pairs: ClusterPairView[]): { rowsN: number; ch: number } {
  let rowsN = 0;
  let pillRows = 1;
  let more = false;
  for (const p of pairs)
    for (const n of p.nodes) {
      rowsN = Math.max(rowsN, n.rows.length);
      pillRows = Math.max(pillRows, p.twoCol ? Math.ceil(n.pills.length / 2) : n.pills.length);
      more = more || n.pillsMore > 0;
    }
  return { rowsN, ch: 58 + rowsN * ROW + 14 + 16 + pillRows * 28 + (more ? 16 : 0) + 6 };
}

/** wrap splits a text into lines no wider than width (at size), at spaces; maxLines at most, the last clipped. */
export function wrap(t: string, size: number, width: number, maxLines = 3, bold = false): string[] {
  const words = t.split(" ");
  const out: string[] = [];
  let cur = "";
  for (const w of words) {
    const next = cur ? `${cur} ${w}` : w;
    if (cur && textW(next, size, false, bold) > width) {
      out.push(cur);
      cur = w;
    } else cur = next;
  }
  if (cur) out.push(cur);
  if (out.length > maxLines) {
    const last = out.slice(maxLines - 1).join(" ");
    out.length = maxLines - 1;
    out.push(clipTo(last, size, width, bold));
  }
  return out.map((l) => clipTo(l, size, width, bold));
}

/** clipTo cuts a text to width (at size) with an ellipsis. */
export function clipTo(t: string, size: number, width: number, bold = false, mono = false): string {
  if (textW(t, size, mono, bold) <= width) return t;
  const n = Math.max(1, Math.floor(width / (size * (mono ? 0.61 : bold ? 0.6 : 0.55))) - 1);
  return `${t.slice(0, n)}\u2026`;
}

/** pillW is a state pill's width (ACTIVE, STANDBY, OK, DEGRADED). */
export const pillW = (word: string) => word.length * 8 + 22;

/** headRows are a pair's header lines below its title: product and name, where it was read, its notes, why it is not OK. */
function headOf(p: ClusterPairView): LHead {
  const x = COL_X[p.kind] + 40;
  const w = CW - 40;
  const rows: HeadRow[] = [];
  let y = HEAD_Y + 16;
  rows.push({ text: p.title, y, size: 15, weight: 700, tone: "ink" });
  y += 20;
  rows.push({ text: clipTo(p.name ? `${p.product}: ${p.name}` : p.product, 12, w), y, size: 12, weight: 400, tone: "muted" });
  y += 16;
  rows.push({ text: clipTo(p.source, 11, w), y, size: 11, weight: 400, tone: "muted" });
  const note = (n: ClusterNote) => {
    for (const t of wrap(n.text, 11, w, 2, true)) {
      y += 14.5;
      rows.push({ text: t, y, size: 11, weight: 600, tone: n.tone === "neutral" ? "muted" : n.tone });
    }
  };
  p.notes.forEach(note);
  if (p.reason) {
    const tone: ClusterTone = p.state === "down" ? "err" : p.state === "degraded" ? "warn" : "neutral";
    note({ text: p.reason, tone });
  }
  return { p, box: { id: `head:${p.kind}`, kind: "head", x, y: HEAD_Y, w, h: y - HEAD_Y + 6 }, rows };
}

/** detailLines splits the replication's "A -> B, In Step" onto two lines. */
const detailLines = (l: ClusterLineView) => (l.key === "replication" ? l.detail.split(", ") : [l.detail]);

/** lineLabelScale fits every line's label before the next line: titles 10.5 and details 10 at most, scaled down together (to 80% at most). */
function lineLabelScale(lines: ClusterLineView[]): number {
  let k = 1;
  lines.forEach((l, i) => {
    const room = (i + 1 < LINE_DX.length ? LINE_DX[i + 1] - 8 : CW - 4) - (LINE_DX[i] + LABEL_DX);
    k = Math.min(k, room / textW(l.title, 10.5, false, true), ...detailLines(l).map((d) => room / textW(d, 10)));
  });
  return Math.max(0.8, k);
}

/** A BGP label's size: its title, then the state and the prefixes. */
export const bgpLabelLines = (s: ClusterSessionView) => [s.detail, ...(s.figures ? [s.figures] : [])];
export function bgpLabelSize(s: ClusterSessionView): { w: number; h: number } {
  const lines = bgpLabelLines(s);
  return { w: Math.ceil(Math.max(textW(s.title, 10.5, false, true), ...lines.map((l) => textW(l, 10)))) + 18, h: 19 + lines.length * 13 + 4 };
}

/**
 * layoutCluster places the whole drawing. Every card is the same height, so
 * the rows line up; the BGP lines meet the cards at fixed heights, so the
 * picture keeps its shape whatever the state.
 */
export function layoutCluster(v: ClusterView): ClusterLayout {
  const by = Object.fromEntries(v.pairs.map((p) => [p.kind, p])) as Record<ClusterKind, ClusterPairView>;
  const { rowsN, ch } = cardHeight(v.pairs);
  const heads = DRAW_ORDER.map((k) => headOf(by[k]));
  const CY = HEAD_Y + Math.max(...heads.map((h) => h.box.h)) + 16;
  const yB = CY + ch + PAIR_GAP;
  const yBot = yB + ch;
  const bus2 = yBot + 52;
  const outY = bus2 + 46;

  const cards = DRAW_ORDER.flatMap((kind) => (["a", "b"] as const).map((id) => ({ kind, id, box: { id: cardId(kind, id), kind: "card" as const, x: COL_X[kind], y: id === "a" ? CY : yB, w: CW, h: ch } })));
  const router: LBox = { id: "router", kind: "router", x: W / 2 - ROUTER_W / 2, y: RY, w: ROUTER_W, h: RH };
  const riser: LPath = { id: "riser", kind: "riser", pts: [[W / 2, RY + RH], [W / 2, BUS]], ends: ["router"] };

  // Every Node A drops onto the top bus; every Node B (but an empty slot) onto its piece of the bottom one.
  const drops = DRAW_ORDER.flatMap((kind) => {
    const x = COL_X[kind] + DROP_DX;
    const out: { kind: ClusterKind; id: "a" | "b"; path: LPath }[] = [{ kind, id: "a", path: { id: `drop:${kind}:a`, kind: "drop", pts: [[x, BUS], [x, CY]], ends: [cardId(kind, "a")] } }];
    if (!by[kind].nodes[1].empty) out.push({ kind, id: "b", path: { id: `drop:${kind}:b`, kind: "drop", pts: [[x, yBot], [x, bus2]], ends: [cardId(kind, "b")] } });
    return out;
  });
  const tapsOn = (kinds: ClusterKind[], id: "a" | "b") => drops.filter((d) => d.id === id && kinds.includes(d.kind)).map((d) => d.path.pts[0][0]);
  const busLabel = (id: string, x: number, y: number, text: string, size: number): LBox => ({ id: `label:${id}`, kind: "label", x, y: y - size - 4, w: Math.ceil(textW(text, size, false, true)), h: size + 4 });
  const same = `${v.transit.startsWith("L3") ? "Transit" : "Service Network"}: Same Segment`;
  const top: LBus = { id: "bus:top", x1: M, x2: W - M, y: BUS, taps: [...tapsOn(DRAW_ORDER, "a"), W / 2], label: busLabel("bus:top", M, BUS - 9, v.transit, 13), text: v.transit };
  const piece = (id: string, x1: number, x2: number, kinds: ClusterKind[]): LBus => ({
    id,
    x1,
    x2,
    y: bus2,
    taps: tapsOn(kinds, "b"),
    label: busLabel(id, COL_X[kinds[0]] + DROP_DX + 16, bus2 - 9, same, 12),
    text: same,
  });
  const buses = [
    top,
    // EasyIMS and the core; it ends right of Core B's drop, so the two outer BGP lines pass.
    piece("bus:b1", COL_X.ims - 14, COL_X.core + DROP_DX + 30, ["ims", "core"]),
    // EasyDNS alone: the outer line to EasyDNS Node A runs under it and rises at its right.
    piece("bus:b2", COL_X.dns - 14, COL_X.dns + CW + 14, ["dns"]),
    piece("bus:b3", COL_X.epdg - 14, W - M, ["epdg"]),
  ];

  // Each pair's own lines, straight down from Node A to Node B, labelled on their right.
  const pairLines = DRAW_ORDER.map((kind) => {
    const p = by[kind];
    const k = lineLabelScale(p.lines);
    const ts = 10.5 * k;
    const ds = 10 * k;
    const mid = (CY + ch + yB) / 2;
    return {
      kind,
      lines: p.lines.map((l, i): LPairLine => {
        const lx = COL_X[kind] + LINE_DX[i];
        const details = detailLines(l);
        const block = ts + details.length * (ds + 3);
        const w = Math.max(textW(l.title, ts, false, true), ...details.map((d) => textW(d, ds)));
        return {
          l,
          path: { id: `pair:${kind}:${l.key}`, kind: "pair", pts: [[lx, CY + ch], [lx, yB]], ends: [cardId(kind, "a"), cardId(kind, "b")] },
          label: { id: `label:pair:${kind}:${l.key}`, kind: "label", x: lx + LABEL_DX, y: mid - block / 2, w, h: block + 3 },
          titleSize: ts,
          detailSize: ds,
          details,
        };
      }),
    };
  });

  // The BGP sessions: a line each, from its core node's card to the other pair's node's card.
  const bgp: LBgp[] = [];
  for (const link of v.links) {
    if (!link.bgp || (link.to !== "ims" && link.to !== "dns")) continue;
    const peer = link.to;
    const left = peer === "ims";
    const coreEdge = left ? COL_X.core : COL_X.core + CW;
    const peerEdge = left ? COL_X.ims + CW : COL_X.dns;
    const gapMid = (coreEdge + peerEdge) / 2;
    const toward = left ? 1 : -1;
    for (const s of link.sessions) {
      const size = bgpLabelSize(s);
      let pts: Pt[];
      let label: { x: number; y: number };
      if (s.from === "a" && s.to === "a") {
        pts = [[coreEdge, CY + Y_AA], [peerEdge, CY + Y_AA]];
        label = { x: gapMid - size.w / 2, y: CY + Y_AA - 9 - size.h };
      } else if (s.from === "a") {
        const z = peerEdge + toward * Z_DX;
        pts = [[coreEdge, CY + ch - Y_Z], [z, CY + ch - Y_Z], [z, yB + Y_Z], [peerEdge, yB + Y_Z]];
        label = { x: left ? z + 12 : z - 12 - size.w, y: (CY + ch + yB) / 2 - size.h / 2 };
      } else if (s.to === "b") {
        pts = [[coreEdge, yB + ch - Y_BB], [peerEdge, yB + ch - Y_BB]];
        label = { x: gapMid - size.w / 2, y: yB + ch - Y_BB - 9 - size.h };
      } else {
        // Core B to the pair's Node A: down from Core B, under the bottom transit, up outside the pair's column.
        const x0 = COL_X.core + OUT_DX[peer];
        const xu = left ? OUT_X_IMS : OUT_X_DNS;
        const into = left ? COL_X.ims : COL_X.dns + CW;
        pts = [[x0, yBot], [x0, outY], [xu, outY], [xu, CY + Y_AA], [into, CY + Y_AA]];
        label = { x: COL_X[peer] + CW / 2 - size.w / 2, y: outY + 10 };
      }
      const id = `bgp:${peer}:${s.key}`;
      bgp.push({
        id,
        peer,
        s,
        link,
        path: { id, kind: "bgp", pts, ends: [cardId("core", s.from), cardId(peer, s.to)] },
        label: { id: `label:${id}`, kind: "label", x: label.x, y: label.y, w: size.w, h: size.h },
      });
    }
  }
  const outLabels = bgp.filter((b) => b.s.from === "b" && b.s.to === "a").map((b) => b.label.y + b.label.h);
  const footerY = Math.max(outY + 10 + 49, ...outLabels) + 30;
  const H = footerY + 22;
  const footer: LBox = { id: "label:footer", kind: "label", x: M, y: footerY, w: Math.ceil(textW(v.footer, 11.5)), h: 16 };

  const boxes: LBox[] = [router, ...heads.map((h) => h.box), ...cards.map((c) => c.box), ...buses.map((b) => b.label), ...pairLines.flatMap((p) => p.lines.map((l) => l.label)), ...bgp.map((b) => b.label), footer];
  const paths: LPath[] = [riser, ...drops.map((d) => d.path), ...pairLines.flatMap((p) => p.lines.map((l) => l.path)), ...bgp.map((b) => b.path)];
  return { W, H, CY, yB, ch, rowsN, bus2, outY, heads, cards, pairLines, buses, drops, riser, router, bgp, footer, boxes, paths };
}

// ---------------------------------------------------------------- the check

interface Seg {
  a: Pt;
  b: Pt;
  owner: string;
  i: number;
  bus: boolean;
}

const EPS = 0.01;
const same = (p: Pt, q: Pt) => Math.abs(p[0] - q[0]) < 0.5 && Math.abs(p[1] - q[1]) < 0.5;

/** segments are every straight piece of every line; a bus is cut at its taps, so a tap meets it at an end. */
export function segments(L: Pick<ClusterLayout, "paths" | "buses">): Seg[] {
  const out: Seg[] = [];
  for (const p of L.paths) for (let i = 0; i + 1 < p.pts.length; i++) out.push({ a: p.pts[i], b: p.pts[i + 1], owner: p.id, i, bus: false });
  for (const b of L.buses) {
    const xs = [b.x1, ...b.taps.filter((x) => x > b.x1 + EPS && x < b.x2 - EPS).sort((m, n) => m - n), b.x2];
    for (let i = 0; i + 1 < xs.length; i++) out.push({ a: [xs[i], b.y], b: [xs[i + 1], b.y], owner: b.id, i, bus: true });
  }
  return out;
}

/** inter is where two axis-parallel segments meet: none, one point, or an overlap. */
function inter(s: Seg, t: Seg): { p: Pt; overlap: boolean } | null {
  const h = (u: Seg) => Math.abs(u.a[1] - u.b[1]) < EPS;
  const rng = (u: Seg, k: 0 | 1) => [Math.min(u.a[k], u.b[k]), Math.max(u.a[k], u.b[k])];
  if (h(s) === h(t)) {
    const k = h(s) ? 1 : 0;
    const o = h(s) ? 0 : 1;
    if (Math.abs(s.a[k] - t.a[k]) > EPS) return null;
    const [a1, a2] = rng(s, o as 0 | 1);
    const [b1, b2] = rng(t, o as 0 | 1);
    const lo = Math.max(a1, b1);
    const hi = Math.min(a2, b2);
    if (lo > hi + EPS) return null;
    const p: Pt = k === 1 ? [lo, s.a[1]] : [s.a[0], lo];
    return { p, overlap: hi - lo > EPS };
  }
  const [H, V] = h(s) ? [s, t] : [t, s];
  const [x1, x2] = rng(H, 0);
  const [y1, y2] = rng(V, 1);
  const x = V.a[0];
  const y = H.a[1];
  if (x < x1 - EPS || x > x2 + EPS || y < y1 - EPS || y > y2 + EPS) return null;
  return { p: [x, y], overlap: false };
}

const overlaps = (a: LBox, b: LBox, e = 0) => a.x < b.x + b.w - e && b.x < a.x + a.w - e && a.y < b.y + b.h - e && b.y < a.y + a.h - e;
const inside = (a: LBox, W: number, H: number) => a.x >= -0.5 && a.y >= -0.5 && a.x + a.w <= W + 0.5 && a.y + a.h <= H + 0.5;
function segThrough(s: Seg, r: LBox, e: number): boolean {
  const x1 = Math.min(s.a[0], s.b[0]);
  const x2 = Math.max(s.a[0], s.b[0]);
  const y1 = Math.min(s.a[1], s.b[1]);
  const y2 = Math.max(s.a[1], s.b[1]);
  return x2 > r.x + e && x1 < r.x + r.w - e && y2 > r.y + e && y1 < r.y + r.h - e;
}

/**
 * checkLayout lists every fault of a layout ([] is a clean drawing): two
 * lines that cross, touch or run on top of each other (they may only meet at
 * a bend of one line, or where a line taps a bus); a line through a box that
 * is not one of its ends; two boxes that overlap; a label crossed by a line;
 * anything off the canvas; a line that does not start and end on its boxes.
 */
export function checkLayout(L: Pick<ClusterLayout, "W" | "H" | "boxes" | "paths" | "buses">): string[] {
  const P: string[] = [];
  const f = (p: Pt) => `(${Math.round(p[0])},${Math.round(p[1])})`;
  const segs = segments(L);
  for (let i = 0; i < segs.length; i++)
    for (let j = i + 1; j < segs.length; j++) {
      const s = segs[i];
      const t = segs[j];
      const x = inter(s, t);
      if (!x) continue;
      if (x.overlap) {
        P.push(`lines ${s.owner}[${s.i}] and ${t.owner}[${t.i}] run on top of each other at ${f(x.p)}`);
        continue;
      }
      const endS = same(s.a, x.p) || same(s.b, x.p);
      const endT = same(t.a, x.p) || same(t.b, x.p);
      // A bend of one line, or a tap on a bus: both pieces end there.
      if (endS && endT && (s.owner === t.owner || s.bus || t.bus)) continue;
      P.push(`lines ${s.owner}[${s.i}] and ${t.owner}[${t.i}] ${endS || endT ? "touch" : "cross"} at ${f(x.p)}`);
    }
  const byId = new Map(L.boxes.map((b) => [b.id, b]));
  const onEdge = (p: Pt, b: LBox) =>
    (Math.abs(p[0] - b.x) < 0.5 || Math.abs(p[0] - b.x - b.w) < 0.5 || Math.abs(p[1] - b.y) < 0.5 || Math.abs(p[1] - b.y - b.h) < 0.5) && p[0] >= b.x - 0.5 && p[0] <= b.x + b.w + 0.5 && p[1] >= b.y - 0.5 && p[1] <= b.y + b.h + 0.5;
  for (const p of L.paths) {
    const ends = p.ends.map((id) => byId.get(id));
    if (ends.some((b) => !b)) P.push(`line ${p.id} ends on a box that is not drawn`);
    const first = p.pts[0];
    const last = p.pts[p.pts.length - 1];
    if (p.kind === "bgp" || p.kind === "pair") {
      if (ends[0] && !onEdge(first, ends[0])) P.push(`line ${p.id} does not start on ${ends[0].id}`);
      const e = ends[ends.length - 1];
      if (e && !onEdge(last, e)) P.push(`line ${p.id} does not end on ${e.id}`);
    }
  }
  for (const s of segs) {
    const own = L.paths.find((p) => p.id === s.owner);
    const allowed = new Set(own ? own.ends : []);
    for (const b of L.boxes) {
      if (allowed.has(b.id)) continue;
      if (segThrough(s, b, b.kind === "label" ? 0 : 1)) P.push(`line ${s.owner}[${s.i}] runs through ${b.id}`);
    }
  }
  for (let i = 0; i < L.boxes.length; i++)
    for (let j = i + 1; j < L.boxes.length; j++) if (overlaps(L.boxes[i], L.boxes[j], 0.5)) P.push(`boxes ${L.boxes[i].id} and ${L.boxes[j].id} overlap`);
  for (const b of L.boxes) if (!inside(b, L.W, L.H)) P.push(`box ${b.id} leaves the canvas`);
  for (const s of segs) for (const p of [s.a, s.b]) if (p[0] < 0 || p[0] > L.W || p[1] < 0 || p[1] > L.H) P.push(`line ${s.owner} leaves the canvas at ${f(p)}`);
  return P;
}
