/*
 * The EasyCore cluster diagram's layout: where every box, line and label of
 * the drawing goes, from the cluster view (cluster.ts) alone, in either
 * orientation, and the check that proves the drawing clean (checkLayout).
 * ClusterDiagram.tsx draws exactly these boxes and lines; clusterlayout.test.ts
 * runs the check over every shape of the cluster in both orientations.
 *
 * The transit (the one L3 segment on which every node is an OSPF neighbour of
 * the upstream router) is ONE straight line from the router, and every node's
 * card rests on it: Wide, it runs along each card's bottom edge; Tall, down
 * each card's left edge. It touches every node and runs through none. Why on
 * the cards: were each node to hang off the segment by a line of its own, the
 * segment would be one hub joined to Core A, Core B, IMS A and IMS B, which are
 * all joined to each other too (two pair links, four BGP sessions): that is
 * K5, which no drawing makes without a crossing (and the same with EasyDNS).
 * With the cards on it, the nodes are points along one path; every other line
 * runs on one side of it or the other (a two-page book embedding) and nothing
 * crosses. A card's body is on one side of the transit; the sessions on the
 * other side meet the node at its port, a small tab of the node just across
 * the line from its card.
 *
 * Wide (the default), left to right along the transit: the router, IMS A,
 * IMS B, Core A, Core B, DNS A, DNS B, ePDG A, ePDG B, the cards above the
 * transit. Over the cards run Core A's sessions, nested: to IMS A, to DNS A,
 * and to DNS B outside that one. Under the transit run Core B's, from its port
 * to the peers' ports: to IMS B, to IMS A outside it, and to DNS B. Core A to
 * IMS B and Core B to DNS A are neighbours on the transit: they cross the gap
 * between their cards. Each pair's own lines (ha0 link, heartbeat,
 * replication) cross the gap between its two cards, and its header sits over
 * that gap, under the arcs. Every line in a gap runs above the transit, clear
 * of it.
 *
 * Tall, top to bottom: the router, Core A, Core B, IMS A, IMS B, DNS A,
 * DNS B, ePDG A, ePDG B, the cards right of the transit. Core A's four
 * sessions run on the left, from its port to the peers' ports; Core B's four
 * on the right, from card edge to card edge; each side nested (IMS A
 * innermost, DNS B outermost), so every gap between two pairs is free for the
 * next pair's header, above its Node A. Each pair's lines cross the gap
 * between its cards.
 *
 * SHARED FILE: byte-identical in EasyOpen5GS, EasyIMS and EasyDNS (see
 * cluster.ts and cluster.shared.json).
 */

import type { ClusterKind, ClusterLineView, ClusterLinkView, ClusterNote, ClusterPairView, ClusterSessionView, ClusterTone, ClusterView } from "./cluster.ts";

/** The two drawings: the transit left to right (Wide, the default) or top to bottom (Tall). */
export type Orientation = "wide" | "tall";
export const ORIENTATIONS: Orientation[] = ["wide", "tall"];

/** A node's place on the transit: its pair's kind and the node. */
export interface Slot {
  kind: ClusterKind;
  id: "a" | "b";
}
const slotsOf = (kinds: ClusterKind[]): Slot[] => kinds.flatMap((kind) => (["a", "b"] as const).map((id) => ({ kind, id })));

/** The nodes along the transit, from the router's end. */
export const SPINE: Record<Orientation, Slot[]> = {
  wide: slotsOf(["ims", "core", "dns", "epdg"]),
  tall: slotsOf(["core", "ims", "dns", "epdg"]),
};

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
/** Tall: the node's dot on the transit, down from the card's top: level with its Transit row. */
export const TRANSIT_DY = ROW_Y + TRANSIT_ROW * ROW - 4;
/**
 * A port is the tab of a node across the transit from its card, where the
 * node's sessions on that side meet it: this deep across the transit (Wide:
 * its height under the line; Tall: its width left of it), this much longer
 * than its outermost lines at each end, and this long at least.
 */
export const PORT_D: Record<Orientation, number> = { wide: 20, tall: 36 };
const PORT_PAD = 16;
const PORT_MIN = 44;
/** The side of the transit (as in Route) the ports and their sessions are on: Wide under it, Tall left of it. */
export const PORT_SIDE: Record<Orientation, 1 | -1> = { wide: -1, tall: 1 };
/** A pair line's label, this far from its line. */
export const LABEL_DX = 8;
/** Tall: a pair's lines, from the card's left (ha0 link, heartbeat, replication). */
export const LINE_DX = [24, 106, 188];
/** Wide: a pair's lines, this far apart up the gap between its cards (the lowest at least LINE_LOW above the transit). */
const LINE_PITCH = 64;
const LINE_LOW = 30;

/** Wide: the router, the gap after it (the transit's label), the gaps between the cards. */
const ROUTER_WIDE = { w: 204, h: 104 };
const ROUTER_TALL = { w: 270, h: 78 };
const HEAD_GAP = 150;
/** Between a pair's two cards. */
const PAIR_GAP = 108;
/** Between two pairs whose neighbouring nodes have a BGP session across the gap. */
const BGP_GAP = 200;
/** Between EasyDNS and the ePDG (only the transit crosses it). */
const END_GAP = 96;
/** The transit runs on past the last card. */
const TAIL = 28;
/** Wide: the header's widest. */
const HEAD_W = 340;
/** Arcs on one side: the next level out is this much farther. */
const LEVEL_GAP = { wide: 26, tall: 24 };
/** Tall: the room between the cards (or ports) and the innermost arc on either side (the arcs' labels sit in it). */
const SIDE = 200;
/** Tall: between a pair's two cards. */
const PAIR_GAP_TALL = 96;

export type Pt = [number, number];

/** LBox is a box of the drawing: a card, a node's port, a pair's header, the router, or a label (of: the line it labels; card: a port's card). */
export interface LBox {
  id: string;
  kind: "router" | "head" | "card" | "port" | "label";
  x: number;
  y: number;
  w: number;
  h: number;
  of?: string;
  card?: string;
}

/** LPath is a line: the transit, a pair's line or a BGP session. ends are the boxes it may meet (the transit: the router, every card and every port). */
export interface LPath {
  id: string;
  kind: "transit" | "pair" | "bgp";
  pts: Pt[];
  ends: string[];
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

/** LCard is a node's card: its box, the tap (its dot on the transit, on the card's edge) and its port (when sessions meet it across the transit). */
export interface LCard {
  kind: ClusterKind;
  id: "a" | "b";
  box: LBox;
  tap: Pt;
  port?: LBox;
}

/** LTransit is the one segment: its line, its label (two lines, anchored at the label's start or end) and the router end. */
export interface LTransit {
  path: LPath;
  label: LBox;
  lines: [string, string];
  anchor: "start" | "end";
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

/** LPairLine is one of a pair's own lines with its label's box and scale (anchor: the label's text starts at its left, or is centred). */
export interface LPairLine {
  l: ClusterLineView;
  path: LPath;
  label: LBox;
  anchor: "start" | "middle";
  titleSize: number;
  detailSize: number;
  details: string[];
}

export interface ClusterLayout {
  orientation: Orientation;
  W: number;
  H: number;
  /** Every card's height and rows. */
  ch: number;
  rowsN: number;
  heads: LHead[];
  cards: LCard[];
  pairLines: { kind: ClusterKind; lines: LPairLine[] }[];
  transit: LTransit;
  router: LBox;
  bgp: LBgp[];
  footer: LBox;
  /** Every box, label and line, for the check. */
  boxes: LBox[];
  paths: LPath[];
}

export const portId = (kind: ClusterKind, id: "a" | "b") => `port:${kind}:${id}`;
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


/**
 * Route is how one BGP session is drawn (the key is the link's peer and the
 * session's "core node, peer node"): across the gap between two neighbouring
 * cards, or as an arc on one side of the transit (1: above it in Wide, left of
 * it in Tall; -1: below it, right of it) at a level (1 next to the cards),
 * leaving the core node and meeting the peer's at these offsets along them
 * (from the card's start; negative: back from its end). On the cards' side an
 * arc meets the cards' far edges (Wide: their tops; Tall: their right edges);
 * on the ports' side (PORT_SIDE) it meets the nodes' ports.
 * Two arcs on one side never cross: they nest, or one ends where the other
 * starts, and at a shared node the outer one meets it farther out.
 */
type Route = { gap: true } | { gap?: false; side: 1 | -1; level: number; core: number; peer: number };

const ROUTES: Record<Orientation, Record<string, Route>> = {
  wide: {
    // Above: Core A (3rd on the transit) with IMS A (1st), DNS A (5th), and DNS B (6th) outside it.
    "ims:aa": { side: 1, level: 1, core: 24, peer: 24 },
    "dns:ab": { side: 1, level: 2, core: 50, peer: CW / 2 },
    "dns:aa": { side: 1, level: 1, core: 76, peer: 24 },
    // Neighbours on the transit: Core A with IMS B (2nd), Core B (4th) with DNS A.
    "ims:ab": { gap: true },
    "dns:ba": { gap: true },
    // Below, port to port: Core B with IMS B, IMS A outside it, and DNS B.
    "ims:bb": { side: -1, level: 1, core: 24, peer: CW - 24 },
    "ims:ba": { side: -1, level: 2, core: 50, peer: CW - 24 },
    "dns:bb": { side: -1, level: 1, core: 76, peer: 24 },
  },
  tall: {
    // Left, port to port: Core A (1st) with IMS A (3rd), IMS B, DNS A, DNS B (6th), each outside the one before;
    // they leave low on Core A's port (negative: up from the card's end) and meet the peers' ports high.
    "dns:ab": { side: 1, level: 4, core: -100, peer: 36 },
    "dns:aa": { side: 1, level: 3, core: -74, peer: 36 },
    "ims:ab": { side: 1, level: 2, core: -48, peer: 36 },
    "ims:aa": { side: 1, level: 1, core: -22, peer: 36 },
    // Right, card edge to card edge: Core B (2nd) with IMS A, IMS B, DNS A, DNS B, each outside the one before.
    "dns:bb": { side: -1, level: 4, core: -100, peer: 36 },
    "dns:ba": { side: -1, level: 3, core: -74, peer: 36 },
    "ims:bb": { side: -1, level: 2, core: -48, peer: 36 },
    "ims:ba": { side: -1, level: 1, core: -22, peer: 36 },
  },
};

/** routeOf is a session's route; every session the cluster can have has one. */
export const routeOf = (o: Orientation, peer: "ims" | "dns", key: string): Route | undefined => ROUTES[o][`${peer}:${key}`];

/**
 * layoutCluster places the whole drawing in one orientation. Every card is
 * the same size, so the rows line up; the lines meet the cards at fixed
 * places, so the picture keeps its shape whatever the state.
 *
 * Along and across: u runs along the transit (Wide: x, Tall: y), v across it
 * (Wide: up from the transit, Tall: left of it). P maps (u, v) onto the page;
 * the arcs, gap lines and pair lines are built once in (u, v) for both.
 */
export function layoutCluster(v: ClusterView, o: Orientation = "wide"): ClusterLayout {
  const wide = o === "wide";
  const by = Object.fromEntries(v.pairs.map((p) => [p.kind, p])) as Record<ClusterKind, ClusterPairView>;
  const { rowsN, ch } = cardHeight(v.pairs);
  const spine = SPINE[o];
  const kinds = spine.filter((s) => s.id === "a").map((s) => s.kind);
  const cardLen = wide ? CW : ch;
  const portSide = PORT_SIDE[o];
  // Across the transit, where an arc meets a node: its port's far edge on the ports' side, else its card's far edge.
  const face = (side: 1 | -1) => (side === portSide ? PORT_D[o] : wide ? ch : CW);

  // The sessions, each with its route and label size.
  const sessions = v.links
    .filter((l) => l.bgp && (l.to === "ims" || l.to === "dns"))
    .flatMap((link) => link.sessions.map((s) => ({ link, s, peer: link.to as "ims" | "dns", route: routeOf(o, link.to as "ims" | "dns", s.key), size: bgpLabelSize(s) })))
    .filter((x) => x.route !== undefined) as { link: ClusterLinkView; s: ClusterSessionView; peer: "ims" | "dns"; route: Route; size: { w: number; h: number } }[];
  const lblH = Math.max(36, ...sessions.map((x) => x.size.h));
  const arcs = (side: 1 | -1) => sessions.filter((x) => !x.route.gap && x.route.side === side) as (typeof sessions[number] & { route: Exclude<Route, { gap: true }> })[];
  const maxLevel = (side: 1 | -1) => Math.max(0, ...arcs(side).map((x) => x.route.level));

  // The headers' rows (Wide: up to HEAD_W wide; Tall: over Node A's content).
  const headW = wide ? HEAD_W : CW - 40;
  const hr = Object.fromEntries(kinds.map((k) => [k, headRows(by[k], headW)])) as Record<ClusterKind, ReturnType<typeof headRows>>;
  const maxHeadH = Math.max(...kinds.map((k) => hr[k].h));

  const transitText = v.transit;
  const segWord = "One Segment";
  const tlW = Math.ceil(Math.max(textW(transitText, 13, false, true), textW(segWord, 12)));
  const tlH = 34;

  // Along the transit: each card's start (u), and the gap after each.
  const u0: number[] = [];
  let router: LBox;
  let T: number; // Wide: the transit's y (the cards' bottom); Tall: its x (the cards' left)
  let transitLabel: LBox;
  let transitAnchor: "start" | "end";
  let headStart: number; // the transit's start (on the router)
  let C = 0; // Wide: the cards' top
  let levelBase: Record<1 | -1, number>;
  const tallHeadY: Partial<Record<ClusterKind, number>> = {};
  if (wide) {
    // Above the cards: the headers, then level 1 and level 2 (its label hangs right of its far end, outside it).
    const topLevels = maxLevel(1);
    const y1 = M + 4 + (topLevels >= 2 ? LEVEL_GAP.wide : 0);
    C = topLevels > 0 ? y1 + Math.max(maxHeadH + 30, lblH + 22) : M + maxHeadH + 14;
    T = C + ch;
    levelBase = { [1]: C - y1, [-1]: lblH + 22 } as Record<1 | -1, number>;
    router = { id: "router", kind: "router", x: M, y: T - ROUTER_WIDE.h / 2, w: ROUTER_WIDE.w, h: ROUTER_WIDE.h };
    headStart = router.x + router.w;
    transitLabel = { id: "label:transit", kind: "label", x: headStart + 14, y: T - 8 - tlH, w: tlW, h: tlH, of: "transit" };
    transitAnchor = "start";
    const gaps = [PAIR_GAP, BGP_GAP, PAIR_GAP, BGP_GAP, PAIR_GAP, END_GAP, PAIR_GAP];
    let u = headStart + HEAD_GAP;
    for (let i = 0; i < spine.length; i++) {
      u0.push(u);
      u += CW + (gaps[i] ?? 0);
    }
  } else {
    T = M + 4 + (Math.max(1, maxLevel(1)) - 1) * LEVEL_GAP.tall + SIDE + PORT_D.tall;
    levelBase = { [1]: SIDE, [-1]: SIDE } as Record<1 | -1, number>;
    router = { id: "router", kind: "router", x: T - ROUTER_TALL.w / 2, y: M, w: ROUTER_TALL.w, h: ROUTER_TALL.h };
    headStart = router.y + router.h;
    let u = headStart + Math.max(hr.core.h + 28, tlH + 28);
    transitLabel = { id: "label:transit", kind: "label", x: T - 12 - tlW, y: u - 14 - tlH, w: tlW, h: tlH, of: "transit" };
    transitAnchor = "end";
    for (let i = 0; i < spine.length; i++) {
      const s = spine[i];
      if (s.id === "a") tallHeadY[s.kind] = u - 14 - hr[s.kind].h;
      u0.push(u);
      u += ch;
      if (i + 1 < spine.length) {
        const next = spine[i + 1];
        u += next.id === "b" ? PAIR_GAP_TALL : hr[next.kind].h + 28;
      }
    }
  }
  const P = (uu: number, vv: number): Pt => (wide ? [uu, T - vv] : [T - vv, uu]);
  const idx = (kind: ClusterKind, id: "a" | "b") => spine.findIndex((s) => s.kind === kind && s.id === id);
  const along = (i: number, off: number) => u0[i] + (off < 0 ? cardLen + off : off);

  // The ports: a node's tab across the transit, long enough for every session that meets it there.
  const portAt: number[][] = spine.map(() => []);
  for (const x of arcs(portSide)) {
    portAt[idx("core", x.s.from)].push(along(idx("core", x.s.from), x.route.core));
    portAt[idx(x.peer, x.s.to)].push(along(idx(x.peer, x.s.to), x.route.peer));
  }

  // The cards, each resting on the transit (Wide: above it; Tall: right of it), with its tap and its port.
  const cards: LCard[] = spine.map(({ kind, id }, i) => {
    const box: LBox = wide ? { id: cardId(kind, id), kind: "card", x: u0[i], y: C, w: CW, h: ch } : { id: cardId(kind, id), kind: "card", x: T, y: u0[i], w: CW, h: ch };
    const tap: Pt = wide ? [box.x + CW / 2, T] : [T, box.y + TRANSIT_DY];
    const at = portAt[i];
    if (at.length === 0) return { kind, id, box, tap };
    let a0 = Math.min(...at) - PORT_PAD;
    let a1 = Math.max(...at) + PORT_PAD;
    if (a1 - a0 < PORT_MIN) {
      const c = (a0 + a1) / 2;
      a0 = c - PORT_MIN / 2;
      a1 = c + PORT_MIN / 2;
    }
    a0 = Math.max(u0[i] + 2, a0);
    a1 = Math.min(u0[i] + cardLen - 2, a1);
    const [p, q] = [P(a0, 0), P(a1, portSide * PORT_D[o])];
    const port: LBox = { id: portId(kind, id), kind: "port", x: Math.min(p[0], q[0]), y: Math.min(p[1], q[1]), w: Math.abs(q[0] - p[0]), h: Math.abs(q[1] - p[1]), card: box.id };
    return { kind, id, box, tap, port };
  });
  const ports = cards.flatMap((c) => (c.port ? [c.port] : []));
  const end = u0[spine.length - 1] + cardLen + TAIL;
  const transitPath: LPath = { id: "transit", kind: "transit", pts: [P(headStart, 0), P(end, 0)], ends: ["router", ...cards.map((c) => c.box.id), ...ports.map((p) => p.id)] };
  const transit: LTransit = { path: transitPath, label: transitLabel, lines: [transitText, segWord], anchor: transitAnchor };
  // Where a session meets a node: its port on the ports' side, else its card.
  const endOf = (kind: ClusterKind, id: "a" | "b", side: 1 | -1 | 0) => (side === portSide ? portId(kind, id) : cardId(kind, id));

  // A line along the transit across the gap after card i, at v across it.
  const across = (i: number, vv: number): Pt[] => [P(u0[i] + cardLen, vv), P(u0[i + 1], vv)];

  // Each pair's own lines, across the gap between its cards (Wide: up the gap, the lowest well above the transit; Tall: side by side right of it).
  const pairLines = kinds.map((kind) => {
    const p = by[kind];
    const ia = idx(kind, "a");
    const gapLen = u0[ia + 1] - (u0[ia] + cardLen);
    const k = wide ? lineLabelScale(p.lines, () => gapLen - 16) : lineLabelScale(p.lines, (i) => (i + 1 < LINE_DX.length ? LINE_DX[i + 1] - 8 : CW - 4) - (LINE_DX[i] + LABEL_DX));
    const ts = 10.5 * k;
    const ds = 10 * k;
    // Wide: the lines and their labels (over each line) as one block, centred up the gap.
    const n = p.lines.length;
    const low = Math.max(LINE_LOW, Math.round((ch - ((n - 1) * LINE_PITCH + 36)) / 2));
    return {
      kind,
      lines: p.lines.map((l, i): LPairLine => {
        const vv = wide ? low + (n - 1 - i) * LINE_PITCH : -LINE_DX[i];
        const pts = across(ia, vv);
        const details = detailLines(l);
        const block = ts + details.length * (ds + 3);
        const w = Math.max(textW(l.title, ts, false, true), ...details.map((d) => textW(d, ds)));
        const id = `pair:${kind}:${l.key}`;
        const label: LBox = wide
          ? { id: `label:${id}`, kind: "label", x: (pts[0][0] + pts[1][0]) / 2 - w / 2, y: pts[0][1] - 6 - block - 3, w, h: block + 3, of: id }
          : { id: `label:${id}`, kind: "label", x: pts[0][0] + LABEL_DX, y: (pts[0][1] + pts[1][1]) / 2 - block / 2, w, h: block + 3, of: id };
        return { l, path: { id, kind: "pair", pts, ends: [cardId(kind, "a"), cardId(kind, "b")] }, label, anchor: wide ? "middle" : "start", titleSize: ts, detailSize: ds, details };
      }),
    };
  });

  // The BGP sessions: a line each, from its core node to the other pair's node.
  const bgp: LBgp[] = sessions.map(({ link, s, peer, route, size }) => {
    const id = `bgp:${peer}:${s.key}`;
    const ic = idx("core", s.from);
    const ip = idx(peer, s.to);
    let pts: Pt[];
    let lab: { x: number; y: number };
    let side: 1 | -1 | 0 = 0;
    if (route.gap) {
      const lo = Math.min(ic, ip);
      // Wide: up the gap, labelled over the line (Tall has no such route: its gaps hold the headers).
      const vv = wide ? Math.max(LINE_LOW, Math.round((ch - size.h - 8) / 2)) : -LINE_DX[0];
      const seg = across(lo, vv);
      pts = ic < ip ? seg : [seg[1], seg[0]];
      lab = wide ? { x: (seg[0][0] + seg[1][0]) / 2 - size.w / 2, y: seg[0][1] - 8 - size.h } : { x: seg[0][0] + 12, y: seg[0][1] + 12 };
    } else {
      const { level, core, peer: po } = route;
      side = route.side;
      // The arc leaves the core node's face on its side, runs out to its level, along, and back into the peer's face.
      const f = face(side);
      const vFar = side * (f + levelBase[side] + (level - 1) * LEVEL_GAP[o]);
      const ua = along(ic, core);
      const ub = along(ip, po);
      pts = [P(ua, side * f), P(ua, vFar), P(ub, vFar), P(ub, side * f)];
      if (wide) {
        // Level 1: inside the arc, against its right end; level 2 above: under it, right of its right end (outside it); below: inside it, after its left end.
        const y = pts[1][1];
        const right = Math.max(ua, ub);
        const left = Math.min(ua, ub);
        if (level === 1) lab = { x: right - 14 - size.w, y: side === 1 ? y + 8 : y - 8 - size.h };
        else if (side === 1) lab = { x: right + 14, y: y + 8 };
        else lab = { x: left + 14, y: y - 8 - size.h };
      } else {
        // Beside where it meets the peer: left of the peer's port, or right of the peer's card.
        const yIn = pts[3][1];
        lab = side === portSide ? { x: T - PORT_D.tall - 12 - size.w, y: yIn - 8 - size.h } : { x: T + CW + 12, y: yIn - 8 - size.h };
      }
    }
    return { id, peer, s, link, path: { id, kind: "bgp", pts, ends: [endOf("core", s.from, side), endOf(peer, s.to, side)] }, label: { id: `label:${id}`, kind: "label", x: lab.x, y: lab.y, w: size.w, h: size.h, of: id } };
  });

  // The headers: Wide over the gap between the pair's cards, under the arcs; Tall above Node A.
  const heads = kinds.map((kind) => {
    const { rows, h, need } = hr[kind];
    const ia = idx(kind, "a");
    if (wide) {
      const w = Math.min(HEAD_W, Math.max(220, Math.ceil(need)));
      const cx = (u0[ia] + cardLen + u0[ia + 1]) / 2;
      return placeHead(by[kind], rows, cx - w / 2, C - 14 - h, w, h);
    }
    return placeHead(by[kind], rows, cards[ia].box.x + 40, tallHeadY[kind] ?? 0, CW - 40, h);
  });

  // Everything's extent, then the footer under it.
  const allPts = [...bgp.flatMap((b) => b.path.pts), ...transitPath.pts];
  const allBoxes: LBox[] = [router, ...cards.map((c) => c.box), ...ports, ...heads.map((h) => h.box), ...bgp.map((b) => b.label), transitLabel];
  const maxX = Math.max(...allPts.map((p) => p[0]), ...allBoxes.map((b) => b.x + b.w));
  const maxY = Math.max(...allPts.map((p) => p[1]), ...allBoxes.map((b) => b.y + b.h));
  const footerY = maxY + 18;
  const footer: LBox = { id: "label:footer", kind: "label", x: M, y: footerY, w: Math.ceil(textW(v.footer, 11.5)), h: 16 };
  const W = Math.ceil(Math.max(maxX, footer.x + footer.w) + M);
  const H = Math.ceil(footerY + footer.h + M);

  const boxes: LBox[] = [router, ...heads.map((h) => h.box), ...cards.map((c) => c.box), ...ports, transitLabel, ...pairLines.flatMap((p) => p.lines.map((l) => l.label)), ...bgp.map((b) => b.label), footer];
  const paths: LPath[] = [transitPath, ...pairLines.flatMap((p) => p.lines.map((l) => l.path)), ...bgp.map((b) => b.path)];
  return { orientation: o, W, H, ch, rowsN, heads, cards, pairLines, transit, router, bgp, footer, boxes, paths };
}

// ---------------------------------------------------------------- the check

export interface Seg {
  a: Pt;
  b: Pt;
  owner: string;
  i: number;
}

const EPS = 0.01;
/** Lines keep this far from each other and from boxes that are not their ends; labels this far from other lines. */
export const MIN_SEP = 10;
export const LABEL_SEP = 4;
/** A label is at most this far from its own line. */
export const LABEL_NEAR = 24;
const same = (p: Pt, q: Pt) => Math.abs(p[0] - q[0]) < 0.5 && Math.abs(p[1] - q[1]) < 0.5;

/** segments are every straight piece of every line. */
export function segments(L: Pick<ClusterLayout, "paths">): Seg[] {
  const out: Seg[] = [];
  for (const p of L.paths) for (let i = 0; i + 1 < p.pts.length; i++) out.push({ a: p.pts[i], b: p.pts[i + 1], owner: p.id, i });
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

type Rect = { x1: number; y1: number; x2: number; y2: number };
const segRect = (s: Seg): Rect => ({ x1: Math.min(s.a[0], s.b[0]), y1: Math.min(s.a[1], s.b[1]), x2: Math.max(s.a[0], s.b[0]), y2: Math.max(s.a[1], s.b[1]) });
const boxRect = (b: LBox): Rect => ({ x1: b.x, y1: b.y, x2: b.x + b.w, y2: b.y + b.h });
/** dist is the gap between two rectangles (a segment is a flat one): 0 when they meet. */
const dist = (a: Rect, b: Rect) => Math.hypot(Math.max(0, a.x1 - b.x2, b.x1 - a.x2), Math.max(0, a.y1 - b.y2, b.y1 - a.y2));

const overlaps = (a: LBox, b: LBox, e = 0) => a.x < b.x + b.w - e && b.x < a.x + a.w - e && a.y < b.y + b.h - e && b.y < a.y + a.h - e;
const inside = (a: LBox, W: number, H: number) => a.x >= -0.5 && a.y >= -0.5 && a.x + a.w <= W + 0.5 && a.y + a.h <= H + 0.5;
function segThrough(s: Seg, r: LBox, e: number): boolean {
  const q = segRect(s);
  return q.x2 > r.x + e && q.x1 < r.x + r.w - e && q.y2 > r.y + e && q.y1 < r.y + r.h - e;
}


/**
 * checkLayout lists every fault of a layout ([] is a clean drawing):
 * - the transit is not one straight line, or does not run the whole length of
 *   every card's resting edge (a horizontal transit: the card's bottom edge; a
 *   vertical one: its left edge), or enters a card's content;
 * - a port is not across the transit from its own card, or does not hang
 *   from the transit, or reaches past its card's stretch of it;
 * - two lines cross, touch or run on top of each other (they may only meet at
 *   a bend of one line); any line meets the transit;
 * - two lines run closer than MIN_SEP; a line runs closer than MIN_SEP to a
 *   box that is not its end (or, past its first and last piece, to its ends);
 * - a line runs through a box that is not one of its ends, or through a label;
 * - two boxes overlap; a label sits farther than LABEL_NEAR from its line;
 * - anything leaves the canvas; a line does not start and end on its boxes.
 */
export function checkLayout(L: Pick<ClusterLayout, "W" | "H" | "boxes" | "paths" | "cards">): string[] {
  const P: string[] = [];
  const f = (p: Pt) => `(${Math.round(p[0])},${Math.round(p[1])})`;
  const byId = new Map(L.boxes.map((b) => [b.id, b]));

  // The transit: one straight line, along every card's resting edge and into none.
  const transits = L.paths.filter((p) => p.kind === "transit");
  if (transits.length !== 1) P.push(`the transit is drawn as ${transits.length} lines, not one`);
  for (const t of transits) {
    if (t.pts.length !== 2) P.push(`the transit bends or breaks: ${t.pts.length} points`);
    const [a, b] = [t.pts[0], t.pts[t.pts.length - 1]];
    const horiz = Math.abs(a[1] - b[1]) < EPS;
    if (!horiz && Math.abs(a[0] - b[0]) > EPS) P.push("the transit is not straight");
    const seg: Seg = { a, b, owner: t.id, i: 0 };
    const q = segRect(seg);
    const edge = horiz ? "bottom" : "left";
    for (const c of L.cards) {
      const r = c.box;
      const full = horiz ? q.x1 <= r.x + EPS && q.x2 >= r.x + r.w - EPS : q.y1 <= r.y + EPS && q.y2 >= r.y + r.h - EPS;
      const onEdge = horiz ? Math.abs(q.y1 - (r.y + r.h)) < 0.5 : Math.abs(q.x1 - r.x) < 0.5;
      if (!full || !onEdge) P.push(`the transit does not run along the ${edge} edge of ${r.id}`);
      if (segThrough(seg, r, 0.5)) P.push(`the transit enters the content of ${r.id}`);
      if (!t.ends.includes(r.id)) P.push(`the transit does not list ${r.id} among its nodes`);
    }
    // The ports: each across the line from its card, hanging from it, within the card's stretch of it.
    const line = horiz ? a[1] : a[0];
    const across = (x: LBox) => Math.sign((horiz ? x.y + x.h / 2 : x.x + x.w / 2) - line);
    for (const pb of L.boxes.filter((x) => x.kind === "port")) {
      const card = pb.card ? byId.get(pb.card) : undefined;
      if (!card) {
        P.push(`port ${pb.id} belongs to no card that is drawn`);
        continue;
      }
      if (across(pb) === across(card)) P.push(`port ${pb.id} is on its card's side of the transit`);
      const near = horiz ? [pb.y, pb.y + pb.h] : [pb.x, pb.x + pb.w];
      if (!near.some((e) => Math.abs(e - line) < 0.5)) P.push(`port ${pb.id} does not hang from the transit`);
      const inStretch = horiz ? pb.x >= card.x - 0.5 && pb.x + pb.w <= card.x + card.w + 0.5 : pb.y >= card.y - 0.5 && pb.y + pb.h <= card.y + card.h + 0.5;
      if (!inStretch) P.push(`port ${pb.id} reaches past its card's stretch of the transit`);
      if (!t.ends.includes(pb.id)) P.push(`the transit does not list ${pb.id} among its nodes`);
    }
  }

  const segs = segments(L);
  for (let i = 0; i < segs.length; i++)
    for (let j = i + 1; j < segs.length; j++) {
      const s = segs[i];
      const t = segs[j];
      const x = inter(s, t);
      if (!x) {
        if (s.owner !== t.owner) {
          const d = dist(segRect(s), segRect(t));
          if (d < MIN_SEP) P.push(`lines ${s.owner}[${s.i}] and ${t.owner}[${t.i}] run ${Math.round(d)} apart`);
        }
        continue;
      }
      if (x.overlap) {
        P.push(`lines ${s.owner}[${s.i}] and ${t.owner}[${t.i}] run on top of each other at ${f(x.p)}`);
        continue;
      }
      const endS = same(s.a, x.p) || same(s.b, x.p);
      const endT = same(t.a, x.p) || same(t.b, x.p);
      // A bend of one line: both pieces end there.
      if (endS && endT && s.owner === t.owner) continue;
      P.push(`lines ${s.owner}[${s.i}] and ${t.owner}[${t.i}] ${endS || endT ? "touch" : "cross"} at ${f(x.p)}`);
    }

  const onEdge = (p: Pt, b: LBox) =>
    (Math.abs(p[0] - b.x) < 0.5 || Math.abs(p[0] - b.x - b.w) < 0.5 || Math.abs(p[1] - b.y) < 0.5 || Math.abs(p[1] - b.y - b.h) < 0.5) && p[0] >= b.x - 0.5 && p[0] <= b.x + b.w + 0.5 && p[1] >= b.y - 0.5 && p[1] <= b.y + b.h + 0.5;
  const paths = new Map(L.paths.map((p) => [p.id, p]));
  for (const p of L.paths) {
    const ends = p.ends.map((id) => byId.get(id));
    if (ends.some((b) => !b)) P.push(`line ${p.id} ends on a box that is not drawn`);
    const first = p.pts[0];
    const last = p.pts[p.pts.length - 1];
    const e0 = ends[0];
    const e1 = ends[p.kind === "transit" ? 0 : ends.length - 1];
    if (e0 && !onEdge(first, e0)) P.push(`line ${p.id} does not start on ${e0.id}`);
    if (p.kind !== "transit" && e1 && !onEdge(last, e1)) P.push(`line ${p.id} does not end on ${e1.id}`);
  }
  for (const s of segs) {
    const own = paths.get(s.owner);
    const allowed = new Set(own ? own.ends : []);
    const n = own ? own.pts.length - 1 : 1;
    const rs = segRect(s);
    for (const b of L.boxes) {
      if (allowed.has(b.id)) {
        // Its own ends: only its first and last piece may reach them.
        if (own?.kind !== "transit" && s.i > 0 && s.i < n - 1 && dist(rs, boxRect(b)) < MIN_SEP) P.push(`line ${s.owner}[${s.i}] runs ${Math.round(dist(rs, boxRect(b)))} from its own ${b.id}`);
        continue;
      }
      if (segThrough(s, b, b.kind === "label" ? 0 : 1)) {
        P.push(`line ${s.owner}[${s.i}] runs through ${b.id}`);
        continue;
      }
      const d = dist(rs, boxRect(b));
      const min = b.kind === "label" ? LABEL_SEP : MIN_SEP;
      if (d < min) P.push(`line ${s.owner}[${s.i}] runs ${Math.round(d)} from ${b.id}`);
    }
  }
  for (const b of L.boxes) {
    if (!b.of) continue;
    const own = segs.filter((s) => s.owner === b.of);
    if (own.length === 0) P.push(`label ${b.id} labels a line that is not drawn`);
    else if (Math.min(...own.map((s) => dist(segRect(s), boxRect(b)))) > LABEL_NEAR) P.push(`label ${b.id} is far from its line`);
  }
  for (let i = 0; i < L.boxes.length; i++)
    for (let j = i + 1; j < L.boxes.length; j++) if (overlaps(L.boxes[i], L.boxes[j], 0.5)) P.push(`boxes ${L.boxes[i].id} and ${L.boxes[j].id} overlap`);
  for (const b of L.boxes) if (!inside(b, L.W, L.H)) P.push(`box ${b.id} leaves the canvas`);
  for (const s of segs) for (const p of [s.a, s.b]) if (p[0] < 0 || p[0] > L.W || p[1] < 0 || p[1] > L.H) P.push(`line ${s.owner} leaves the canvas at ${f(p)}`);
  return P;
}
