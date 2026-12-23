/*
 * The EasyCore cluster diagram's layout: where every box, line, label and line
 * jump of the drawing goes, from the cluster view (cluster.ts) alone, and the
 * check that proves the drawing clean (checkLayout). ClusterDiagram.tsx draws
 * exactly these; clusterlayout.test.ts runs the check over every shape of the
 * cluster and every host the page can be served from.
 *
 * The picture: the upstream router over the middle of the L3 transit, one
 * straight bar across the top. Under it the pairs in columns, left to right
 * EasyIMS, the packet core, EasyDNS and the ePDG, each with Node A in the top
 * row, Node B in the bottom row and the pair's own lines (ha0 link, heartbeat,
 * replication) between them. Every node drops onto the bar by a line of its
 * own: Node A straight up from its top, Node B out of its side and up beside
 * its Node A (B_SIDE). The core's eight BGP sessions are a line each, node to
 * node.
 *
 * Lines cross where they must, and every crossing is drawn as a line jump:
 * one line hops over the other in a small semicircle ("crosses, not
 * connected"). The rule: a BGP line hops over a drop or the bar; where two
 * BGP lines cross, the horizontal one hops. No drawing can do without
 * crossings: the bar with Core A, Core B, IMS A and IMS B is K5 (every two of
 * them are joined), and so is the bar with the core and EasyDNS, so two
 * crossings at the least. With each Node B's drop beside its own Node A this
 * drawing needs three, the fewest found:
 * - Core B's drop runs up left of Core A, so EasyIMS reaches Core B in the
 *   open and Core A's sessions to EasyDNS leave its right side in the open.
 * - Core A to IMS A hops over Core B's drop.
 * - Core A to IMS B hops over the bar and comes round the bar's left end down
 *   to IMS B: crossing Core B's drop too, it would also cross Core B to IMS A.
 * - The four sessions between the core and EasyDNS cross once (two nodes
 *   each side, every one with every one): Core B to DNS A hops over Core A to
 *   DNS B.
 * Drawn otherwise: every session in the open, 6; every Core A line to EasyIMS
 * over Core B's drop, 4; Core B's drop right of Core A, 3 again but with a
 * line round the router's link or over the router. Two would need a Node B's
 * drop to leave its column.
 *
 * SHARED FILE: byte-identical in EasyOpen5GS, EasyIMS and EasyDNS (see
 * cluster.ts and cluster.shared.json).
 */

import type { ClusterKind, ClusterLineView, ClusterLinkView, ClusterNote, ClusterPairView, ClusterSessionView, ClusterTone, ClusterView } from "./cluster.ts";

/** The columns, left to right: the core between the two pairs it peers with over BGP. */
export const DRAW_ORDER: ClusterKind[] = ["ims", "core", "dns", "epdg"];

/** textW estimates a label's width in the drawing (no layout pass): generous, so the checks hold in any sans font. */
export const textW = (t: string, size: number, mono?: boolean, bold?: boolean) => t.length * size * (mono ? 0.61 : bold ? 0.6 : 0.55);

/** The canvas margin, a card's width and its rows' pitch. */
export const M = 20;
export const CW = 272;
export const ROW = 19;
/** The card rows' first baseline, down from the card's top. */
export const ROW_Y = 68;
/** The Transit row is the card's second row (MGMT, then Transit). */
const TRANSIT_ROW = 1;
/** The router's top and size; the bar (the transit) this far under it. */
const RY = M;
const ROUTER = { w: 270, h: 78 };
export const BAR_Y = RY + ROUTER.h + 46;
/** A pair's header starts this far under the bar. */
const HEAD_DY = 18;
/** Node A's drop leaves the top of its card this far from the card's left. */
export const DROP_DX = 24;
/** Node B's drop leaves the side of its card this far down, runs this far out beside the column, then up to the bar. */
export const B_DROP_DY = 22;
export const B_DROP_OUT = 44;
/** The side of its column each Node B's drop runs up (-1: left, 1: right). */
export const B_SIDE: Record<ClusterKind, -1 | 1> = { ims: -1, core: -1, dns: 1, epdg: 1 };
/** Between Node A and Node B: the pair's lines and their labels. */
const PAIR_GAP = 140;
/** After EasyIMS, the core and EasyDNS: the gaps the BGP lines cross (none after EasyDNS). */
const GAPS = [280, 340, 104];
/** The bar runs on this far past the outer drops; the line round its left end keeps this far from it, and runs this far above it. */
const BAR_PAD = 14;
const WRAP_DX = 22;
const OVER_DY = 24;
/** A pair line's label, this far from its line. */
export const LABEL_DX = 8;
/** A pair's lines, from the card's left (ha0 link, heartbeat, replication). */
export const LINE_DX = [12, 98, 184];
/** A line jump's radius, and how far every crossing keeps from any corner or end of a line, any box or label, and any other crossing. */
export const JUMP_R = 6;
export const JUMP_SEP = 16;

export type Pt = [number, number];

/** LBox is a box of the drawing: a card, a pair's header, the router, or a label (of: the line it labels). */
export interface LBox {
  id: string;
  kind: "router" | "head" | "card" | "label";
  x: number;
  y: number;
  w: number;
  h: number;
  of?: string;
}

/**
 * LPath is a line: the transit (the bar), the router's riser onto it, a
 * node's drop onto it, a pair's line or a BGP session. ends are the boxes it
 * may meet: a drop starts on its card and ends on the bar, the riser starts on
 * the router and ends on the bar.
 */
export interface LPath {
  id: string;
  kind: "transit" | "riser" | "drop" | "pair" | "bgp";
  pts: Pt[];
  ends: string[];
}

/** LJump is a line jump: where line on hops over line over. */
export interface LJump {
  at: Pt;
  on: string;
  over: string;
}

/** HeadRow is one line of a pair's header (left-aligned at the header's x). */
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

/** LCard is a node's card: its box, its drop onto the bar and its tap (where the drop meets the bar); a single node's empty slot has neither. */
export interface LCard {
  kind: ClusterKind;
  id: "a" | "b";
  box: LBox;
  onTransit: boolean;
  drop?: LPath;
  tap?: Pt;
}

/** LTransit is the bar: its line and its label (two lines). */
export interface LTransit {
  path: LPath;
  label: LBox;
  lines: [string, string];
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

/** LPairLine is one of a pair's own lines with its label's box and scale (the label's text starts at its left). */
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
  /** Every card's height and rows. */
  ch: number;
  rowsN: number;
  heads: LHead[];
  cards: LCard[];
  pairLines: { kind: ClusterKind; lines: LPairLine[] }[];
  transit: LTransit;
  riser: LPath;
  router: LBox;
  bgp: LBgp[];
  footer: LBox;
  /** Every box, label, line and line jump, for the check. */
  boxes: LBox[];
  paths: LPath[];
  jumps: LJump[];
}

export const cardId = (kind: ClusterKind, id: "a" | "b") => `card:${kind}:${id}`;

/** cardHeight is every card's height (they are all the same): the rows, the pill rows and the "+N More" line of the fullest one. */
export function cardHeight(pairs: ClusterPairView[]): { rowsN: number; ch: number } {
  let rowsN = TRANSIT_ROW + 1;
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

/** headRows are a pair's header lines (y from the header's top): its title, product and name, where it was read, its notes, why it is not OK. */
function headRows(p: ClusterPairView, w: number): { rows: HeadRow[]; h: number; need: number } {
  const rows: HeadRow[] = [];
  let y = 16;
  rows.push({ text: p.title, y, size: 15, weight: 700, tone: "ink" });
  let need = textW(p.title, 15, false, true) + 12 + pillW(p.stateWord);
  y += 20;
  const prod = p.name ? `${p.product}: ${p.name}` : p.product;
  rows.push({ text: clipTo(prod, 12, w), y, size: 12, weight: 400, tone: "muted" });
  need = Math.max(need, textW(prod, 12));
  y += 16;
  rows.push({ text: clipTo(p.source, 11, w), y, size: 11, weight: 400, tone: "muted" });
  need = Math.max(need, textW(p.source, 11));
  const note = (n: ClusterNote) => {
    for (const t of wrap(n.text, 11, w, 2, true)) {
      y += 14.5;
      rows.push({ text: t, y, size: 11, weight: 600, tone: n.tone === "neutral" ? "muted" : n.tone });
      need = Math.max(need, textW(t, 11, false, true));
    }
  };
  p.notes.forEach(note);
  if (p.reason) {
    const tone: ClusterTone = p.state === "down" ? "err" : p.state === "degraded" ? "warn" : "neutral";
    note({ text: p.reason, tone });
  }
  return { rows, h: y + 6, need };
}

const placeHead = (p: ClusterPairView, rows: HeadRow[], x: number, y: number, w: number, h: number): LHead => ({
  p,
  box: { id: `head:${p.kind}`, kind: "head", x, y, w, h },
  rows: rows.map((r) => ({ ...r, y: y + r.y })),
});

/** detailLines splits the replication's "A -> B, In Step" onto two lines. */
const detailLines = (l: ClusterLineView) => (l.key === "replication" ? l.detail.split(", ") : [l.detail]);

/** lineLabelScale fits every line's label in its room: titles 10.5 and details 10 at most, scaled down together (to 80% at most). */
function lineLabelScale(lines: ClusterLineView[], room: (i: number) => number): number {
  let k = 1;
  lines.forEach((l, i) => {
    const r = room(i);
    k = Math.min(k, r / textW(l.title, 10.5, false, true), ...detailLines(l).map((d) => r / textW(d, 10)));
  });
  return Math.max(0.8, k);
}

/** A BGP label's size: its title, then the state and the prefixes. */
export const bgpLabelLines = (s: ClusterSessionView) => [s.detail, ...(s.figures ? [s.figures] : [])];
export function bgpLabelSize(s: ClusterSessionView): { w: number; h: number } {
  const lines = bgpLabelLines(s);
  return { w: Math.ceil(Math.max(textW(s.title, 10.5, false, true), ...lines.map((l) => textW(l, 10)))) + 18, h: 19 + lines.length * 13 + 4 };
}

/** Where the routes run: the columns' lefts (I, C, D), the right edges of EasyIMS and the core (iR, cR), the rows' tops (ya, yb), the line round the bar's left end (xWrap). */
interface Grid {
  I: number;
  C: number;
  D: number;
  iR: number;
  cR: number;
  ya: number;
  yb: number;
  xWrap: number;
}

/**
 * A route is one BGP session's line (the key: the link's peer and the
 * session's "core node, peer node"), from its core node's card to the other
 * pair's node's card, and its label's place (h: the label's height). Every
 * line is horizontal and vertical pieces; where two lines cross, the layout
 * puts a line jump (jumpsOf).
 */
interface Route {
  pts: (g: Grid) => Pt[];
  label: (g: Grid, h: number) => { x: number; y: number };
}

const ROUTES: Record<string, Route> = {
  // EasyIMS, left of the core. Core A to IMS A: straight across, hopping over Core B's drop.
  "ims:aa": {
    pts: (g) => [
      [g.C, g.ya + 56],
      [g.iR, g.ya + 56],
    ],
    label: (g, h) => ({ x: g.iR + 14, y: g.ya + 56 - 8 - h }),
  },
  // Core A to IMS B: up beside Core A, over the bar, along above it and round its left end, into IMS B's left side.
  "ims:ab": {
    pts: (g) => [
      [g.C, g.ya + 24],
      [g.C - 22, g.ya + 24],
      [g.C - 22, BAR_Y - OVER_DY],
      [g.xWrap, BAR_Y - OVER_DY],
      [g.xWrap, g.yb + 60],
      [g.I, g.yb + 60],
    ],
    label: (g, h) => ({ x: g.I + 40, y: BAR_Y - OVER_DY - 8 - h }),
  },
  // Core B to IMS A: under Core B's drop, out past it, up and into IMS A low on its right side.
  "ims:ba": {
    pts: (g) => [
      [g.C, g.yb + 60],
      [g.C - 84, g.yb + 60],
      [g.C - 84, g.ya + 150],
      [g.iR, g.ya + 150],
    ],
    label: (g, h) => ({ x: g.iR + 14, y: g.ya + 150 - 8 - h }),
  },
  "ims:bb": {
    pts: (g) => [
      [g.C, g.yb + 150],
      [g.iR, g.yb + 150],
    ],
    label: (g, h) => ({ x: g.iR + 14, y: g.yb + 150 - 8 - h }),
  },
  // EasyDNS, right of the core: Core A to DNS A straight across; Core A to DNS B down; Core B to DNS A up, hopping over it; Core B to DNS B straight across.
  "dns:aa": {
    pts: (g) => [
      [g.cR, g.ya + 40],
      [g.D, g.ya + 40],
    ],
    label: (g, h) => ({ x: g.cR + 114, y: g.ya + 40 - 8 - h }),
  },
  "dns:ab": {
    pts: (g) => [
      [g.cR, g.ya + 90],
      [g.cR + 40, g.ya + 90],
      [g.cR + 40, g.yb + 80],
      [g.D, g.yb + 80],
    ],
    label: (g, h) => ({ x: g.cR + 114, y: g.yb + 80 - 8 - h }),
  },
  "dns:ba": {
    pts: (g) => [
      [g.cR, g.yb + 40],
      [g.cR + 100, g.yb + 40],
      [g.cR + 100, g.ya + 150],
      [g.D, g.ya + 150],
    ],
    label: (g, h) => ({ x: g.cR + 114, y: g.ya + 150 - 8 - h }),
  },
  "dns:bb": {
    pts: (g) => [
      [g.cR, g.yb + 150],
      [g.D, g.yb + 150],
    ],
    label: (g, h) => ({ x: g.cR + 114, y: g.yb + 150 - 8 - h }),
  },
};

/** ROUTE_KEYS are the sessions the drawing has a line for: the core's two nodes with each node of EasyIMS and EasyDNS. */
export const ROUTE_KEYS = Object.keys(ROUTES);

/**
 * jumperOf is the line that hops where two lines cross (the rule): a BGP
 * line over anything else; of two BGP lines, the horizontal one. null: the
 * crossing is not allowed (neither is a BGP line, or neither BGP line is
 * horizontal there).
 */
export function jumperOf(a: Seg, b: Seg): string | null {
  if (a.kind === "bgp" && b.kind !== "bgp") return a.owner;
  if (b.kind === "bgp" && a.kind !== "bgp") return b.owner;
  if (a.kind !== "bgp" || b.kind !== "bgp") return null;
  const ha = horizontal(a);
  const hb = horizontal(b);
  return ha === hb ? null : ha ? a.owner : b.owner;
}

/** jumpsOf puts a line jump on every crossing of the drawing, on the line the rule says (crossings the rule does not allow get none: the check reports them). */
export function jumpsOf(paths: LPath[]): LJump[] {
  const out: LJump[] = [];
  for (const c of crossingsOf(segments({ paths }))) {
    const on = jumperOf(c.s, c.t);
    if (on) out.push({ at: [Math.round(c.at[0] * 100) / 100, Math.round(c.at[1] * 100) / 100], on, over: on === c.s.owner ? c.t.owner : c.s.owner });
  }
  return out;
}

/**
 * layoutCluster places the whole drawing. Every card is the same size, so the
 * rows line up; the lines meet the cards at fixed places, so the picture
 * keeps its shape whatever the state.
 */
export function layoutCluster(v: ClusterView): ClusterLayout {
  const by = Object.fromEntries(v.pairs.map((p) => [p.kind, p])) as Record<ClusterKind, ClusterPairView>;
  const { rowsN, ch } = cardHeight(v.pairs);
  const nodeOf = (kind: ClusterKind, id: "a" | "b") => by[kind].nodes[id === "a" ? 0 : 1];

  // Across: the line round the bar's left end, the bar's start, then the columns (EasyIMS's Node B drop left of it).
  const xWrap = M + 6;
  const barX1 = xWrap + WRAP_DX;
  const colX = {} as Record<ClusterKind, number>;
  let x = barX1 + BAR_PAD + (B_SIDE[DRAW_ORDER[0]] < 0 ? B_DROP_OUT : DROP_DX);
  DRAW_ORDER.forEach((k, i) => {
    colX[k] = x;
    x += CW + (GAPS[i] ?? 0);
  });
  const last = DRAW_ORDER[DRAW_ORDER.length - 1];
  const barX2 = colX[last] + (B_SIDE[last] > 0 ? CW + B_DROP_OUT : DROP_DX) + BAR_PAD;

  // Down: the router, the bar, the headers, Node A's row, the pair's lines, Node B's row.
  const hr = Object.fromEntries(DRAW_ORDER.map((k) => [k, headRows(by[k], CW - 40)])) as Record<ClusterKind, ReturnType<typeof headRows>>;
  const maxHeadH = Math.max(...DRAW_ORDER.map((k) => hr[k].h));
  const ya = BAR_Y + HEAD_DY + maxHeadH + 14;
  const yb = ya + ch + PAIR_GAP;
  const g: Grid = { I: colX.ims, C: colX.core, D: colX.dns, iR: colX.ims + CW, cR: colX.core + CW, ya, yb, xWrap };

  // The cards, each (but a single node's empty slot) with its drop onto the bar.
  const cards: LCard[] = DRAW_ORDER.flatMap((kind) =>
    (["a", "b"] as const).map((id): LCard => {
      const box: LBox = { id: cardId(kind, id), kind: "card", x: colX[kind], y: id === "a" ? ya : yb, w: CW, h: ch };
      if (nodeOf(kind, id).empty) return { kind, id, box, onTransit: false };
      let pts: Pt[];
      if (id === "a")
        pts = [
          [box.x + DROP_DX, box.y],
          [box.x + DROP_DX, BAR_Y],
        ];
      else {
        const side = B_SIDE[kind];
        const edge = side < 0 ? box.x : box.x + CW;
        const out = edge + side * B_DROP_OUT;
        pts = [
          [edge, box.y + B_DROP_DY],
          [out, box.y + B_DROP_DY],
          [out, BAR_Y],
        ];
      }
      const drop: LPath = { id: `drop:${kind}:${id}`, kind: "drop", pts, ends: [box.id] };
      return { kind, id, box, onTransit: true, drop, tap: pts[pts.length - 1] };
    }),
  );

  // The router over the middle of the bar (moved off any drop), its riser onto the bar, and the bar's label right of it.
  const taps = cards.flatMap((c) => (c.tap ? [c.tap[0]] : []));
  let rx = Math.round((barX1 + barX2) / 2);
  while (taps.some((t) => Math.abs(t - rx) < 2 * JUMP_SEP)) rx += JUMP_SEP;
  const router: LBox = { id: "router", kind: "router", x: rx - ROUTER.w / 2, y: RY, w: ROUTER.w, h: ROUTER.h };
  const riser: LPath = { id: "riser", kind: "riser", pts: [[rx, RY + ROUTER.h], [rx, BAR_Y]], ends: ["router"] };
  const transitText = v.transit;
  const segWord = "One Segment";
  const tlW = Math.ceil(Math.max(textW(transitText, 13, false, true), textW(segWord, 12)));
  const tlH = 34;
  const transitLabel: LBox = { id: "label:transit", kind: "label", x: router.x + router.w + 18, y: BAR_Y - 8 - tlH, w: tlW, h: tlH, of: "transit" };
  const transitPath: LPath = { id: "transit", kind: "transit", pts: [[barX1, BAR_Y], [barX2, BAR_Y]], ends: [] };
  const transit: LTransit = { path: transitPath, label: transitLabel, lines: [transitText, segWord] };

  // Each pair's own lines, straight down from Node A to Node B, each labelled right of it.
  const pairLines = DRAW_ORDER.map((kind) => {
    const p = by[kind];
    const k = lineLabelScale(p.lines, (i) => (i + 1 < LINE_DX.length ? LINE_DX[i + 1] - 8 : CW - 4) - (LINE_DX[i] + LABEL_DX));
    const ts = 10.5 * k;
    const ds = 10 * k;
    return {
      kind,
      lines: p.lines.map((l, i): LPairLine => {
        const lx = colX[kind] + LINE_DX[i];
        const pts: Pt[] = [
          [lx, ya + ch],
          [lx, yb],
        ];
        const details = detailLines(l);
        const block = ts + details.length * (ds + 3);
        const w = Math.max(textW(l.title, ts, false, true), ...details.map((d) => textW(d, ds)));
        const id = `pair:${kind}:${l.key}`;
        const label: LBox = { id: `label:${id}`, kind: "label", x: lx + LABEL_DX, y: (ya + ch + yb) / 2 - block / 2, w, h: block + 3, of: id };
        return { l, path: { id, kind: "pair", pts, ends: [cardId(kind, "a"), cardId(kind, "b")] }, label, titleSize: ts, detailSize: ds, details };
      }),
    };
  });

  // The BGP sessions: a line each, from its core node's card to the other pair's node's card.
  const bgp: LBgp[] = v.links
    .filter((l) => l.bgp && (l.to === "ims" || l.to === "dns"))
    .flatMap((link) =>
      link.sessions.flatMap((s): LBgp[] => {
        const peer = link.to as "ims" | "dns";
        const route = ROUTES[`${peer}:${s.key}`];
        if (!route) return [];
        const id = `bgp:${peer}:${s.key}`;
        const size = bgpLabelSize(s);
        const at = route.label(g, size.h);
        return [{ id, peer, s, link, path: { id, kind: "bgp", pts: route.pts(g), ends: [cardId("core", s.from), cardId(peer, s.to)] }, label: { id: `label:${id}`, kind: "label", x: at.x, y: at.y, w: size.w, h: size.h, of: id } }];
      }),
    );

  // The headers, under the bar over each column's Node A (right of its drop).
  const heads = DRAW_ORDER.map((kind) => placeHead(by[kind], hr[kind].rows, colX[kind] + 40, BAR_Y + HEAD_DY, CW - 40, hr[kind].h));

  const paths: LPath[] = [transitPath, riser, ...cards.flatMap((c) => (c.drop ? [c.drop] : [])), ...pairLines.flatMap((p) => p.lines.map((l) => l.path)), ...bgp.map((b) => b.path)];
  const jumps = jumpsOf(paths);

  // Everything's extent, then the footer under it.
  const allPts = paths.flatMap((p) => p.pts);
  const allBoxes: LBox[] = [router, ...cards.map((c) => c.box), ...heads.map((h) => h.box), ...bgp.map((b) => b.label), transitLabel];
  const maxX = Math.max(...allPts.map((p) => p[0]), ...allBoxes.map((b) => b.x + b.w));
  const maxY = Math.max(...allPts.map((p) => p[1]), ...allBoxes.map((b) => b.y + b.h));
  const footerY = maxY + 18;
  const footer: LBox = { id: "label:footer", kind: "label", x: M, y: footerY, w: Math.ceil(textW(v.footer, 11.5)), h: 16 };
  const W = Math.ceil(Math.max(maxX, footer.x + footer.w) + M);
  const H = Math.ceil(footerY + footer.h + M);

  const boxes: LBox[] = [router, ...heads.map((h) => h.box), ...cards.map((c) => c.box), transitLabel, ...pairLines.flatMap((p) => p.lines.map((l) => l.label)), ...bgp.map((b) => b.label), footer];
  return { W, H, ch, rowsN, heads, cards, pairLines, transit, riser, router, bgp, footer, boxes, paths, jumps };
}

// ---------------------------------------------------------------- the check

export interface Seg {
  a: Pt;
  b: Pt;
  owner: string;
  kind: LPath["kind"];
  i: number;
}

const EPS = 0.01;
/** Lines keep this far from each other and from boxes that are not their ends; labels this far from other lines. */
export const MIN_SEP = 10;
export const LABEL_SEP = 4;
/** A label is at most this far from its own line. */
export const LABEL_NEAR = 24;
const same = (p: Pt, q: Pt) => Math.abs(p[0] - q[0]) < 0.5 && Math.abs(p[1] - q[1]) < 0.5;
const sub = (p: Pt, q: Pt): Pt => [p[0] - q[0], p[1] - q[1]];
const cross2 = (u: Pt, v: Pt) => u[0] * v[1] - u[1] * v[0];
const dot = (u: Pt, v: Pt) => u[0] * v[0] + u[1] * v[1];
const len = (u: Pt) => Math.hypot(u[0], u[1]);
const horizontal = (s: Seg) => Math.abs(s.a[1] - s.b[1]) < EPS;

/** segments are every straight piece of every line. */
export function segments(L: Pick<ClusterLayout, "paths">): Seg[] {
  const out: Seg[] = [];
  for (const p of L.paths) for (let i = 0; i + 1 < p.pts.length; i++) out.push({ a: p.pts[i], b: p.pts[i + 1], owner: p.id, kind: p.kind, i });
  return out;
}

/** meet is where two segments meet: nowhere, at one point, or along a stretch (they run on top of each other). */
function meet(s: Seg, t: Seg): { p: Pt; overlap: boolean } | null {
  const r = sub(s.b, s.a);
  const q = sub(t.b, t.a);
  const d = cross2(r, q);
  const w = sub(t.a, s.a);
  if (Math.abs(d) < 1e-9) {
    if (Math.abs(cross2(w, r)) / (len(r) || 1) > EPS) return null;
    const rr = dot(r, r) || 1;
    const t0 = dot(w, r) / rr;
    const t1 = dot(sub(t.b, s.a), r) / rr;
    const lo = Math.max(0, Math.min(t0, t1));
    const hi = Math.min(1, Math.max(t0, t1));
    if (lo > hi + EPS / (len(r) || 1)) return null;
    const p: Pt = [s.a[0] + lo * r[0], s.a[1] + lo * r[1]];
    return { p, overlap: (hi - lo) * len(r) > EPS };
  }
  const u = cross2(w, q) / d;
  const v = cross2(w, r) / d;
  const e = 1e-6;
  if (u < -e || u > 1 + e || v < -e || v > 1 + e) return null;
  return { p: [s.a[0] + u * r[0], s.a[1] + u * r[1]], overlap: false };
}

const isEnd = (p: Pt, s: Seg) => same(p, s.a) || same(p, s.b);

/** A crossing: two lines through one point, neither ending there. */
export interface Crossing {
  at: Pt;
  s: Seg;
  t: Seg;
}

/** crossingsOf lists where two segments of different lines cross (each passes through the other). */
export function crossingsOf(segs: Seg[]): Crossing[] {
  const out: Crossing[] = [];
  for (let i = 0; i < segs.length; i++)
    for (let j = i + 1; j < segs.length; j++) {
      const [s, t] = [segs[i], segs[j]];
      if (s.owner === t.owner) continue;
      const m = meet(s, t);
      if (m && !m.overlap && !isEnd(m.p, s) && !isEnd(m.p, t)) out.push({ at: m.p, s, t });
    }
  return out;
}

type Rect = { x1: number; y1: number; x2: number; y2: number };
const segRect = (s: Seg): Rect => ({ x1: Math.min(s.a[0], s.b[0]), y1: Math.min(s.a[1], s.b[1]), x2: Math.max(s.a[0], s.b[0]), y2: Math.max(s.a[1], s.b[1]) });
const boxRect = (b: LBox): Rect => ({ x1: b.x, y1: b.y, x2: b.x + b.w, y2: b.y + b.h });
/** rdist is the gap between two rectangles (an axis-parallel segment is a flat one): 0 when they meet. */
const rdist = (a: Rect, b: Rect) => Math.hypot(Math.max(0, a.x1 - b.x2, b.x1 - a.x2), Math.max(0, a.y1 - b.y2, b.y1 - a.y2));
/** ptSeg is a point's distance from a segment. */
function ptSeg(p: Pt, s: Seg): number {
  const r = sub(s.b, s.a);
  const rr = dot(r, r);
  const k = rr ? Math.max(0, Math.min(1, dot(sub(p, s.a), r) / rr)) : 0;
  return len(sub(p, [s.a[0] + k * r[0], s.a[1] + k * r[1]]));
}
/** segDist is the gap between two segments that do not meet. */
const segDist = (s: Seg, t: Seg) => Math.min(ptSeg(s.a, t), ptSeg(s.b, t), ptSeg(t.a, s), ptSeg(t.b, s));
const ptBox = (p: Pt, b: LBox) => rdist({ x1: p[0], y1: p[1], x2: p[0], y2: p[1] }, boxRect(b));

const overlaps = (a: LBox, b: LBox, e = 0) => a.x < b.x + b.w - e && b.x < a.x + a.w - e && a.y < b.y + b.h - e && b.y < a.y + a.h - e;
const inside = (a: LBox, W: number, H: number) => a.x >= -0.5 && a.y >= -0.5 && a.x + a.w <= W + 0.5 && a.y + a.h <= H + 0.5;
/** segThrough: a segment passes through a box's inside (e: how far in). */
function segThrough(s: Seg, r: LBox, e: number): boolean {
  const lo = [r.x + e, r.y + e];
  const hi = [r.x + r.w - e, r.y + r.h - e];
  // Clip the segment to the shrunk box (Liang-Barsky).
  let t0 = 0;
  let t1 = 1;
  const d = sub(s.b, s.a);
  for (const k of [0, 1] as const) {
    if (Math.abs(d[k]) < 1e-12) {
      if (s.a[k] <= lo[k] || s.a[k] >= hi[k]) return false;
      continue;
    }
    let ta = (lo[k] - s.a[k]) / d[k];
    let tb = (hi[k] - s.a[k]) / d[k];
    if (ta > tb) [ta, tb] = [tb, ta];
    t0 = Math.max(t0, ta);
    t1 = Math.min(t1, tb);
    if (t0 >= t1) return false;
  }
  return true;
}

export interface LayoutCheck {
  /** Every fault ([] is a clean drawing). */
  faults: string[];
  /** How many times two lines cross (each drawn as a line jump). */
  crossings: number;
}

/**
 * checkLayout lists every fault of a layout and counts its crossings:
 * - the bar (the transit) is not one straight horizontal line above every
 *   card; a node has no drop, or its drop does not reach the bar; the riser
 *   does not reach it; any other line touches it;
 * - two lines cross where the rule allows no crossing (only a BGP line may
 *   cross another; of two BGP lines, one horizontal), not at a right angle,
 *   with a third line through the same point, without a line jump, or with the
 *   jump on the other line; a crossing closer than JUMP_SEP to any corner or
 *   end of a line, any box or label, or another crossing; a line jump where no
 *   two lines cross;
 * - two lines touch or run on top of each other (they may only meet at a bend
 *   of one line, or where a drop or the riser meets the bar);
 * - two lines run closer than MIN_SEP; a line runs closer than MIN_SEP to a
 *   box that is not its end (or, past its first and last piece, to its ends);
 * - a line runs through a box that is not one of its ends, or through a label;
 * - two boxes overlap; a label sits farther than LABEL_NEAR from its line;
 * - anything leaves the canvas; a line does not start and end on its boxes.
 */
export function checkLayout(L: Pick<ClusterLayout, "W" | "H" | "boxes" | "paths" | "cards" | "jumps">): LayoutCheck {
  const P: string[] = [];
  const f = (p: Pt) => `(${Math.round(p[0])},${Math.round(p[1])})`;
  const byId = new Map(L.boxes.map((b) => [b.id, b]));
  const paths = new Map(L.paths.map((p) => [p.id, p]));
  const segs = segments(L);

  // The bar: one straight horizontal line over every card; every node's drop and the riser reach it.
  const transits = L.paths.filter((p) => p.kind === "transit");
  if (transits.length !== 1) P.push(`the transit is drawn as ${transits.length} lines, not one`);
  const bar = transits[0];
  const onBar = (p: Pt) => !!bar && Math.abs(p[1] - bar.pts[0][1]) < 0.5 && p[0] >= Math.min(bar.pts[0][0], bar.pts[bar.pts.length - 1][0]) - 0.5 && p[0] <= Math.max(bar.pts[0][0], bar.pts[bar.pts.length - 1][0]) + 0.5;
  if (bar) {
    if (bar.pts.length !== 2) P.push(`the transit bends or breaks: ${bar.pts.length} points`);
    const [a, b] = [bar.pts[0], bar.pts[bar.pts.length - 1]];
    if (Math.abs(a[1] - b[1]) > EPS || bar.pts.some((p) => Math.abs(p[1] - a[1]) > EPS)) P.push("the transit is not one straight horizontal line");
    if (L.cards.some((c) => c.box.y <= a[1] + MIN_SEP)) P.push("the transit does not run above every card");
    for (const c of L.cards) {
      if (!c.onTransit) continue;
      const drops = L.paths.filter((p) => p.kind === "drop" && p.ends[0] === c.box.id);
      if (drops.length !== 1) P.push(`${c.box.id} has ${drops.length} drops to the transit, not one`);
      for (const d of drops) if (!onBar(d.pts[d.pts.length - 1])) P.push(`line ${d.id} does not reach the transit`);
    }
    const risers = L.paths.filter((p) => p.kind === "riser");
    if (risers.length !== 1) P.push(`the router has ${risers.length} risers to the transit, not one`);
    for (const r of risers) if (!onBar(r.pts[r.pts.length - 1])) P.push(`line ${r.id} does not reach the transit`);
  }

  // Lines meeting: crossings (with their jumps), touches and overlaps.
  const crossings: Crossing[] = [];
  for (let i = 0; i < segs.length; i++)
    for (let j = i + 1; j < segs.length; j++) {
      const [s, t] = [segs[i], segs[j]];
      const m = meet(s, t);
      if (!m) {
        if (s.owner !== t.owner) {
          const d = segDist(s, t);
          if (d < MIN_SEP) P.push(`lines ${s.owner}[${s.i}] and ${t.owner}[${t.i}] run ${Math.round(d)} apart`);
        }
        continue;
      }
      if (m.overlap) {
        P.push(`lines ${s.owner}[${s.i}] and ${t.owner}[${t.i}] run on top of each other at ${f(m.p)}`);
        continue;
      }
      const endS = isEnd(m.p, s);
      const endT = isEnd(m.p, t);
      if (s.owner === t.owner) {
        // A bend of one line: consecutive pieces end there.
        if (Math.abs(s.i - t.i) === 1 && endS && endT) continue;
        P.push(`line ${s.owner} meets itself at ${f(m.p)}`);
        continue;
      }
      if (!endS && !endT) {
        crossings.push({ at: m.p, s, t });
        continue;
      }
      // A drop or the riser ends on the bar: the only touch there is.
      const meets = (x: Seg, y: Seg, endX: boolean) => x.kind === "transit" && (y.kind === "drop" || y.kind === "riser") && !endX && same(m.p, (paths.get(y.owner)?.pts ?? []).at(-1) ?? [NaN, NaN]);
      if (meets(s, t, endS) || meets(t, s, endT)) continue;
      P.push(`lines ${s.owner}[${s.i}] and ${t.owner}[${t.i}] touch at ${f(m.p)}`);
    }

  // Every crossing: two lines at a right angle, the jump on the line the rule says, room around it.
  const corners = L.paths.flatMap((p) => p.pts.map((q) => ({ q, owner: p.id })));
  const used = new Set<LJump>();
  crossings.forEach((c, n) => {
    const what = `the crossing of ${c.s.owner} and ${c.t.owner} at ${f(c.at)}`;
    const ds = sub(c.s.b, c.s.a);
    const dt = sub(c.t.b, c.t.a);
    if (Math.abs(dot(ds, dt)) / (len(ds) * len(dt) || 1) > 0.02) P.push(`${what} is not at a right angle`);
    const third = segs.filter((x) => x.owner !== c.s.owner && x.owner !== c.t.owner && ptSeg(c.at, x) < 0.5);
    if (third.length) P.push(`${what} has ${third[0].owner} through it too: more than two lines cross there`);
    const on = jumperOf(c.s, c.t);
    const jump = L.jumps.find((j) => same(j.at, c.at));
    if (jump) used.add(jump);
    if (!on) P.push(`lines ${c.s.owner} and ${c.t.owner} cross at ${f(c.at)}: only a BGP line may cross another, and of two BGP lines one must run across`);
    else if (!jump) P.push(`lines ${c.s.owner} and ${c.t.owner} cross at ${f(c.at)} without a line jump`);
    else if (jump.on !== on || jump.over !== (on === c.s.owner ? c.t.owner : c.s.owner)) P.push(`the line jump at ${f(c.at)} is on ${jump.on}; the rule puts it on ${on}`);
    for (const k of corners) {
      const d = len(sub(k.q, c.at));
      if (d < JUMP_SEP) P.push(`${what} is ${Math.round(d)} from a corner or end of ${k.owner}`);
    }
    for (const b of L.boxes) {
      const d = ptBox(c.at, b);
      if (d < JUMP_SEP) P.push(`${what} is ${Math.round(d)} from ${b.id}`);
    }
    for (let k = n + 1; k < crossings.length; k++) {
      const d = len(sub(crossings[k].at, c.at));
      if (d < JUMP_SEP) P.push(`${what} is ${Math.round(d)} from the crossing at ${f(crossings[k].at)}`);
    }
  });
  for (const j of L.jumps) if (!used.has(j)) P.push(`a line jump at ${f(j.at)} where no two lines cross`);

  // Each line's ends: on its boxes (a drop and the riser end on the bar).
  const onEdge = (p: Pt, b: LBox) =>
    (Math.abs(p[0] - b.x) < 0.5 || Math.abs(p[0] - b.x - b.w) < 0.5 || Math.abs(p[1] - b.y) < 0.5 || Math.abs(p[1] - b.y - b.h) < 0.5) && p[0] >= b.x - 0.5 && p[0] <= b.x + b.w + 0.5 && p[1] >= b.y - 0.5 && p[1] <= b.y + b.h + 0.5;
  for (const p of L.paths) {
    if (p.kind === "transit") continue;
    const ends = p.ends.map((id) => byId.get(id));
    if (ends.some((b) => !b)) P.push(`line ${p.id} ends on a box that is not drawn`);
    const e0 = ends[0];
    if (e0 && !onEdge(p.pts[0], e0)) P.push(`line ${p.id} does not start on ${e0.id}`);
    const e1 = ends[ends.length - 1];
    if ((p.kind === "bgp" || p.kind === "pair") && e1 && !onEdge(p.pts[p.pts.length - 1], e1)) P.push(`line ${p.id} does not end on ${e1.id}`);
  }
  // Lines and boxes: through none but its ends, and keeping clear of every other.
  for (const s of segs) {
    const own = paths.get(s.owner);
    const allowed = new Set(own ? own.ends : []);
    const n = own ? own.pts.length - 1 : 1;
    const rs = segRect(s);
    for (const b of L.boxes) {
      if (allowed.has(b.id)) {
        // Its own ends: only its first and last piece may reach them.
        if (s.i > 0 && s.i < n - 1 && rdist(rs, boxRect(b)) < MIN_SEP) P.push(`line ${s.owner}[${s.i}] runs ${Math.round(rdist(rs, boxRect(b)))} from its own ${b.id}`);
        continue;
      }
      if (segThrough(s, b, b.kind === "label" ? 0 : 1)) {
        P.push(`line ${s.owner}[${s.i}] runs through ${b.id}`);
        continue;
      }
      const d = Math.min(ptBox(s.a, b), ptBox(s.b, b), rdist(rs, boxRect(b)));
      const min = b.kind === "label" ? LABEL_SEP : MIN_SEP;
      if (d < min) P.push(`line ${s.owner}[${s.i}] runs ${Math.round(d)} from ${b.id}`);
    }
  }
  for (const b of L.boxes) {
    if (!b.of) continue;
    const own = segs.filter((s) => s.owner === b.of);
    if (own.length === 0) P.push(`label ${b.id} labels a line that is not drawn`);
    else if (Math.min(...own.map((s) => rdist(segRect(s), boxRect(b)))) > LABEL_NEAR) P.push(`label ${b.id} is far from its line`);
  }
  for (let i = 0; i < L.boxes.length; i++)
    for (let j = i + 1; j < L.boxes.length; j++) if (overlaps(L.boxes[i], L.boxes[j], 0.5)) P.push(`boxes ${L.boxes[i].id} and ${L.boxes[j].id} overlap`);
  for (const b of L.boxes) if (!inside(b, L.W, L.H)) P.push(`box ${b.id} leaves the canvas`);
  for (const s of segs) for (const p of [s.a, s.b]) if (p[0] < 0 || p[0] > L.W || p[1] < 0 || p[1] > L.H) P.push(`line ${s.owner} leaves the canvas at ${f(p)}`);
  return { faults: P, crossings: crossings.length };
}
