import { useId, type ReactNode } from "react";
import { ageText, heartbeatTone, roleView, snapshotNow, type HAStatusLike, type Tone } from "./ha";
import { capFirst, imsName, imsPairLinesText, nodeName, pairDiagramModel, replicationView, type DiagramIdentity, type DiagramNode, type IMSModel, type IMSPairCard, type IMSPairLine, type IMSPairModel, type IMSPairWire, type IMSWire, type NodeIfaces } from "./hapage";

/*
 * The pair as a reference-architecture picture, in the visual language of the
 * EasyIMS "IMS reference network" diagram: one SVG on a viewBox, the upstream
 * router on top, the L3 transit bus (thick accent line) with a drop per node,
 * each node a titled card with its figures and its service /32s as pills,
 * labelled wires between the cards (pair link, management heartbeat,
 * replication) and, below the nodes, the linked EasyIMS as a card of the same
 * build with a BGP wire to each node.
 *
 * Colour code: the pair link, the management heartbeat, the replication and
 * the BGP wires are green when good and red (dashed) when bad, amber while a
 * heartbeat is late; the active node is framed green, the standby blue. The
 * heartbeat wires pulse each time a new heartbeat is seen. Every label is
 * "Label: Value" in title case; every state is also written as text. Every
 * colour is a theme token, so it follows light and dark.
 */

const W = 860;
const M = 14;
const CW = 310;
const AX = M;
const BX = W - M - CW;
const RH = 78;
const BUS = 14 + RH + 50;
const CY = BUS + 72;
const ROW = 19;

const tok: Record<Tone, { c: string; s: string }> = {
  ok: { c: "var(--color-ok)", s: "var(--color-ok-soft)" },
  warn: { c: "var(--color-warn)", s: "var(--color-warn-soft)" },
  err: { c: "var(--color-err)", s: "var(--color-err-soft)" },
  info: { c: "var(--color-info)", s: "var(--color-info-soft)" },
  neutral: { c: "var(--color-fg-subtle)", s: "var(--color-neutral-soft)" },
};
const INK = "var(--color-fg)";
const MUTE = "var(--color-fg-muted)";
const LINE = "var(--color-line)";
const PANEL = "var(--color-surface)";
const PG = "var(--color-surface-2)";
const BLUE = "var(--color-accent)";
const BFILL = "var(--color-accent-soft)";

/** BGP sessions: an orange wire striped in the role colour of the core node they come from. */
const ORANGE = "var(--color-orange)";

/**
 * bgpStroke is how a BGP session's wire is drawn: up, orange with a stripe
 * in its core node's role colour (green from the active node, blue from the
 * standby); down, red dashed; unknown or no neighbor, grey dashed.
 */
function bgpStroke(w: IMSWire, coreRole: string): { base: string; stripe?: string; dash?: string; label: string } {
  if (w.up) return { base: ORANGE, stripe: roleColor(coreRole).c, label: ORANGE };
  const c = tok[w.tone].c;
  return { base: c, dash: "6 4", label: c };
}

/** BgpPath draws a BGP wire: the orange base, then the role-colour stripe over it in dashes. */
/** BgpPath draws a BGP wire; live (the active node's session carrying traffic) glows and its stripe flows from the core to EasyIMS. */
function BgpPath({ d, st, live }: { d: string; st: ReturnType<typeof bgpStroke>; live?: boolean }) {
  return (
    <g>
      {live && <path d={d} fill="none" stroke={st.stripe ?? st.base} strokeOpacity={0.22} strokeWidth={10} strokeLinejoin="round" />}
      <path d={d} fill="none" stroke={st.base} strokeWidth={2.5} strokeDasharray={st.dash} />
      {st.stripe && <path d={d} fill="none" stroke={st.stripe} strokeWidth={2.5} strokeDasharray="9 9" className={live ? "ha-flow" : undefined} />}
    </g>
  );
}

/**
 * DataPath is the active node's path to the upstream router: up its link to
 * the transit, along the bus and up to the router, highlighted with dashes
 * flowing toward the router.
 */
function DataPath({ cx, color }: { cx: number; color: string }) {
  const d = `M${cx} ${CY} V${BUS} H${W / 2} V${14 + RH}`;
  return (
    <g>
      <title>Data path: the active node to the upstream router</title>
      <path d={d} fill="none" stroke={color} strokeOpacity={0.22} strokeWidth={12} strokeLinejoin="round" />
      <path d={d} fill="none" stroke={color} strokeWidth={3} strokeDasharray="10 8" strokeLinejoin="round" className="ha-flow" />
    </g>
  );
}

const clip = (s: string, n: number) => (s.length > n ? `${s.slice(0, n - 1)}…` : s);

/** roleColor: active green, standby blue, moving amber, fault red. */
function roleColor(role: string): { c: string; s: string } {
  switch (role) {
    case "active":
      return tok.ok;
    case "standby":
      return { c: BLUE, s: BFILL };
    default:
      return tok[roleView(role).tone];
  }
}

type TProps = { x: number; y: number; children: ReactNode; anchor?: "start" | "middle" | "end"; fill?: string; size?: number; weight?: number; mono?: boolean };
function T({ x, y, children, anchor, fill = INK, size = 12.5, weight = 400, mono }: TProps) {
  return (
    <text x={x} y={y} textAnchor={anchor} fill={fill} fontSize={size} fontWeight={weight} fontFamily={mono ? "var(--font-mono)" : undefined}>
      {children}
    </text>
  );
}

/** StatePill is the capsule in a card's top right corner: ACTIVE, STANDBY, LINKED. */
function StatePill({ x, y, word, color }: { x: number; y: number; word: string; color: { c: string; s: string } }) {
  const w = word.length * 8 + 22;
  return (
    <g>
      <rect x={x - w} y={y} width={w} height={22} rx={11} fill={color.s} stroke={color.c} />
      <T x={x - w / 2} y={y + 15.5} anchor="middle" fill={color.c} size={11.5} weight={700}>
        {word.toUpperCase()}
      </T>
    </g>
  );
}

/** Here is the host this page is served from: a core node or an EasyIMS node. */
export interface Here {
  product: "core" | "ims";
  node: string;
}

const VIOLET = { c: "var(--color-violet)", s: "var(--color-violet-soft)" };

/** HostPill marks the card of the host this page is served from, left of the role pill (right is the role pill's left edge). */
function HostPill({ right, y }: { right: number; y: number }) {
  const w = textW("This Host", 9.5, false, true) + 14;
  return (
    <g>
      <title>The host this page is served from</title>
      <rect x={right - 8 - w} y={y} width={w} height={16} rx={8} fill={VIOLET.s} stroke={VIOLET.c} />
      <T x={right - 8 - w / 2} y={y + 11.5} anchor="middle" fill={VIOLET.c} size={9.5} weight={700}>
        This Host
      </T>
    </g>
  );
}

/** pillLeft is the x of a StatePill's left edge, for the pill right-aligned at x. */
const pillLeft = (x: number, word: string) => x - (word.length * 8 + 22);

function Pill({ x, y, w, left, right, tone, dashed }: { x: number; y: number; w: number; left: string; right: string; tone: Tone; dashed?: boolean }) {
  const t = tone === "ok" ? { c: BLUE, s: BFILL } : tok[tone];
  return (
    <g>
      <rect x={x} y={y} width={w} height={22} rx={11} fill={t.s} stroke={t.c} strokeDasharray={dashed ? "4 3" : undefined} />
      <T x={x + 11} y={y + 15.5} fill={t.c} size={12} weight={500} mono>
        {left}
      </T>
      <T x={x + w - 11} y={y + 15.5} anchor="end" fill={t.c} size={11.5}>
        {right}
      </T>
    </g>
  );
}

/** ServerIcon is a small rack server front: two bays and a status LED. */
function ServerIcon({ x, y, led }: { x: number; y: number; led: string }) {
  return (
    <g>
      <rect x={x} y={y} width={20} height={16} rx={2.5} fill={BFILL} stroke={BLUE} strokeWidth={1.4} />
      <line x1={x + 3.5} y1={y + 8} x2={x + 16.5} y2={y + 8} stroke={BLUE} strokeWidth={1} />
      <line x1={x + 3.5} y1={y + 4.5} x2={x + 11} y2={y + 4.5} stroke={BLUE} strokeWidth={1.4} strokeLinecap="round" />
      <line x1={x + 3.5} y1={y + 11.5} x2={x + 11} y2={y + 11.5} stroke={BLUE} strokeWidth={1.4} strokeLinecap="round" />
      <circle cx={x + 15} cy={y + 4.5} r={1.6} fill={led} />
      <circle cx={x + 15} cy={y + 11.5} r={1.6} fill={led} />
    </g>
  );
}

/** arrow is one arrow on the router's top face, in the face's circle coordinates. */
function arrow(deg: number, out: boolean, r1 = 6, r2 = 21): string {
  const a = (deg * Math.PI) / 180;
  const [ux, uy, px, py] = [Math.cos(a), Math.sin(a), -Math.sin(a), Math.cos(a)];
  const P = (r: number, w: number) => `${(ux * r + px * w).toFixed(2)},${(uy * r + py * w).toFixed(2)}`;
  const sw = 2.2;
  const hw = 5.6;
  const hl = 7;
  return out
    ? [P(r1, sw), P(r2 - hl, sw), P(r2 - hl, hw), P(r2, 0), P(r2 - hl, -hw), P(r2 - hl, -sw), P(r1, -sw)].join(" ")
    : [P(r2, sw), P(r1 + hl, sw), P(r1 + hl, hw), P(r1, 0), P(r1 + hl, -hw), P(r1 + hl, -sw), P(r2, -sw)].join(" ");
}

/** RouterIcon is the network-diagram router: a shaded puck with two arrows in and two out on its top face. */
function RouterIcon({ cx, cy }: { cx: number; cy: number }) {
  const id = useId().replace(/:/g, "");
  const rx = 25;
  const ry = 8.5;
  const h = 15;
  const dark = "color-mix(in srgb, var(--color-accent) 55%, #000)";
  const light = "color-mix(in srgb, var(--color-accent) 70%, #fff)";
  return (
    <g aria-hidden>
      <defs>
        <linearGradient id={`${id}s`} x1="0" x2="1" y1="0" y2="0">
          <stop offset="0" style={{ stopColor: dark }} />
          <stop offset="0.45" style={{ stopColor: "var(--color-accent)" }} />
          <stop offset="1" style={{ stopColor: dark }} />
        </linearGradient>
        <linearGradient id={`${id}t`} x1="0" x2="0" y1="0" y2="1">
          <stop offset="0" style={{ stopColor: light }} />
          <stop offset="1" style={{ stopColor: "var(--color-accent)" }} />
        </linearGradient>
      </defs>
      <ellipse cx={cx} cy={cy + h + 4} rx={rx + 2} ry={ry - 2} fill="#000" opacity={0.22} />
      <path d={`M${cx - rx} ${cy} V${cy + h} A${rx} ${ry} 0 0 0 ${cx + rx} ${cy + h} V${cy} Z`} fill={`url(#${id}s)`} />
      <ellipse cx={cx} cy={cy} rx={rx} ry={ry} fill={`url(#${id}t)`} stroke={light} strokeWidth={0.8} />
      <g transform={`translate(${cx} ${cy}) scale(1 ${ry / rx})`} fill="#fff">
        <polygon points={arrow(-135, false)} />
        <polygon points={arrow(45, false)} />
        <polygon points={arrow(-45, true)} />
        <polygon points={arrow(135, true)} />
      </g>
    </g>
  );
}

/** RouterBox is the upstream router: the icon, "Upstream Router" and its address centred under it. */
function RouterBox({ ip, dr, cx }: { ip: string; dr?: string; cx: number }) {
  const w = 250;
  const x = cx - w / 2;
  const tx = x + 72 + (w - 72 - 14) / 2;
  const mismatch = !!dr && dr !== ip;
  return (
    <g role="group" aria-label={`Upstream router ${ip}`}>
      <rect x={x} y={14} width={w} height={RH} rx={5} fill={PG} stroke={LINE} />
      <RouterIcon cx={x + 40} cy={14 + RH / 2 - 9} />
      <T x={tx} y={mismatch ? 40 : 46} anchor="middle" weight={700} size={14}>
        Upstream Router
      </T>
      <T x={tx} y={mismatch ? 59 : 67} anchor="middle" size={13} mono>
        {ip || "Not Known"}
      </T>
      {mismatch && (
        <T x={tx} y={78} anchor="middle" size={11.5} fill={tok.warn.c} weight={600}>
          {`DR: ${dr}`}
        </T>
      )}
    </g>
  );
}

function rowsOf(n: DiagramNode): [string, string][] {
  const r: [string, string][] = [];
  if (n.loopback) r.push(["Node /32", n.loopback]);
  if (n.link) r.push(["ha0 Link", n.link]);
  if (n.management) r.push(["MGMT", n.management]);
  r.push(["Term", String(n.term)], ["Data Term", String(n.dataTerm)], ["Health", clip(capFirst(n.healthWords.replace(/ · /g, ", ")), 30)]);
  if (n.notEligible) r.push(["Takeover", clip(capFirst(n.notEligible), 30)]);
  r.push(["MariaDB", clip(n.mariadb || "—", 30)]);
  r.push(["MongoDB", n.mongo || "—"]);
  return r;
}

/** textW estimates a label's width in the drawing (no layout pass). */
const textW = (t: string, size: number, mono?: boolean, bold?: boolean) => t.length * size * (mono ? 0.61 : bold ? 0.6 : 0.54);

/** Bubble is a short state in a capsule beside a vertical wire, set toward the middle of the drawing. */
function Bubble({ x, y, side, text, color }: { x: number; y: number; side: "left" | "right"; text: string; color: { c: string; s: string } }) {
  const w = textW(text, 11.5, false, true) + 22;
  const x0 = side === "left" ? x : x - w;
  return (
    <g>
      <rect x={x0} y={y} width={w} height={22} rx={11} fill={color.s} stroke={color.c} />
      <T x={x0 + w / 2} y={y + 15} anchor="middle" fill={color.c} size={11.5} weight={700}>
        {text}
      </T>
    </g>
  );
}

/** IfaceChip names an interface where its wire leaves a card: a small tag on the wire. */
function IfaceChip({ x, y, name, anchor = "middle" }: { x: number; y: number; name?: string; anchor?: "start" | "middle" | "end" }) {
  if (!name) return null;
  const w = textW(name, 10.5, true) + 14;
  const x0 = anchor === "start" ? x : anchor === "end" ? x - w : x - w / 2;
  return (
    <g>
      <title>{`Interface ${name}`}</title>
      <rect x={x0} y={y - 8} width={w} height={16} rx={4} fill={PANEL} stroke={LINE} />
      <T x={x0 + w / 2} y={y + 3.8} anchor="middle" fill={MUTE} size={10.5} mono>
        {name}
      </T>
    </g>
  );
}

/** labelW and labelH are a LabelCard's width and height. */
const labelW = (title: string, lines: string[]) => Math.max(textW(title, 10, false, true), ...lines.map((l) => textW(l, 9.5))) + 16;
const labelH = (lines: string[]) => 18 + lines.length * 12 + 4;

/** LabelCard is a wire's title and detail lines in a small card beside a vertical wire, toward the middle. */
function LabelCard({ x, y, side, title, color, lines }: { x: number; y: number; side: "left" | "right"; title: string; color: string; lines: string[] }) {
  const w = labelW(title, lines);
  const h = labelH(lines);
  const x0 = side === "left" ? x : x - w;
  return (
    <g>
      <rect x={x0} y={y} width={w} height={h} rx={5} fill={PG} stroke={color} />
      <T x={x0 + 8} y={y + 13} fill={color} size={10} weight={700}>
        {title}
      </T>
      {lines.map((l, i) => (
        <T key={l} x={x0 + 8} y={y + 26 + i * 12} fill={MUTE} size={9.5}>
          {l}
        </T>
      ))}
    </g>
  );
}

function NodeCard({ n, x, h, cx, rowsN, ifc, here }: { n: DiagramNode; x: number; h: number; cx: number; rowsN: number; ifc?: NodeIfaces; here: boolean }) {
  const rows = rowsOf(n);
  const shown = n.addresses.slice(0, 4);
  const y0 = CY + 58 + rowsN * ROW + 14;
  const double = n.holds && !n.holdsOk;
  const frame = double ? tok.err : roleColor(n.role);
  const framed = double || n.role === "active" || n.role === "standby" || n.role === "fault";
  const side = cx < W / 2 ? "left" : "right";
  return (
    <g role="group" aria-label={`${nodeName(n.id)}, ${roleView(n.role).word}${n.holds ? ", announces the service addresses" : ""}`}>
      <title>{`${nodeName(n.id)}: ${roleView(n.role).word}`}</title>
      <rect x={x} y={CY} width={CW} height={h} rx={4} fill={PG} stroke={framed ? frame.c : LINE} strokeWidth={framed ? 2 : 1} />
      <ServerIcon x={x + 12} y={CY + 11} led={frame.c} />
      <T x={x + 40} y={CY + 23} weight={700} size={14}>
        {nodeName(n.id)}
      </T>
      {n.hostname ? (
        <T x={x + 40} y={CY + 44} fill={MUTE} size={12} mono>
          {clip(n.hostname, 26)}
        </T>
      ) : (
        <T x={x + 40} y={CY + 44} fill={n.attached ? MUTE : tok.err.c} size={12}>
          {n.attached ? "Attached to Upstream Router" : "Not Attached to Upstream Router"}
        </T>
      )}
      <StatePill x={x + CW - 12} y={CY + 10} word={roleView(n.role).word} color={roleColor(n.role)} />
      {here && <HostPill right={pillLeft(x + CW - 12, roleView(n.role).word)} y={CY + 13} />}
      {rows.map(([k, v], i) => (
        <g key={k}>
          <T x={x + 14} y={CY + 68 + i * ROW} fill={MUTE} size={12}>
            {k}
          </T>
          <T x={x + 104} y={CY + 68 + i * ROW} size={12} mono={k !== "Health" && k !== "Takeover"} fill={k === "Takeover" ? tok.warn.c : undefined}>
            {v}
          </T>
        </g>
      ))}
      <line x1={x + 12} y1={y0 - 8} x2={x + CW - 12} y2={y0 - 8} stroke={LINE} />
      <T x={x + 14} y={y0 + 8} fill={MUTE} size={12} weight={600}>
        Service /32s
      </T>
      {shown.length === 0 ? (
        <Pill x={x + 12} y={y0 + 16} w={CW - 24} left={n.known ? (n.otherHolds ? "None: Peer Advertises Them" : "None Advertised") : "Unknown"} right="" tone={n.known && !n.otherHolds ? "warn" : "neutral"} dashed />
      ) : (
        shown.map((a, i) => <Pill key={a} x={x + 12} y={y0 + 16 + i * 28} w={CW - 24} left={a} right="" tone={double ? "err" : "ok"} />)
      )}
      {n.addresses.length > shown.length && (
        <T x={x + 14} y={y0 + 16 + shown.length * 28 + 14} fill={MUTE} size={12}>
          {`+${n.addresses.length - shown.length} More`}
        </T>
      )}
      <Bubble
        x={side === "left" ? cx + 10 : cx - 10}
        y={BUS + 12}
        side={side}
        color={n.attached ? { c: BLUE, s: BFILL } : tok.err}
        text={n.attached ? (n.holds ? "OSPF: Advertising" : "OSPF: Attached") : "OSPF: Not Attached"}
      />
      <IfaceChip x={cx} y={CY - 16} name={ifc?.transit} />
    </g>
  );
}

/** Pulse makes the whole wire glow once; remounted (keyed) on every new heartbeat or replication step. */
function Pulse({ x0, x1, y, color }: { x0: number; x1: number; y: number; color: string }) {
  return <PulseLine x1={x0} y1={y} x2={x1} y2={y} color={color} />;
}

/** PulseLine is Pulse along any straight wire (the EasyIMS pair's vertical lines). */
function PulseLine({ x1, y1, x2, y2, color }: { x1: number; y1: number; x2: number; y2: number; color: string }) {
  return (
    <g className="ha-pulse" aria-hidden>
      <line className="ha-glow" x1={x1} y1={y1} x2={x2} y2={y2} stroke={color} strokeLinecap="round" />
    </g>
  );
}

const IMS_ROWS = 6;
const IMS_H = 58 + IMS_ROWS * ROW + 8;
const IMS_GAP = 118;
/**
 * An EasyIMS pair, drawn without a single crossing: EasyIMS A centred under
 * the nodes, EasyIMS B under it, their pair link between them. Each core
 * node's two BGP sessions leave its card on their own: the inner wire
 * enters EasyIMS A from that node's side, the outer one runs outside it to
 * EasyIMS B.
 */
const PAIR_ROWS = 5;
/** Service /32s shown on an EasyIMS card: two per row, three rows. */
const PAIR_SVC = 6;
/** pairRows is how many rows of service pills the EasyIMS cards need (one for the note when a card shows none). */
const pairRows = (p: IMSPairModel) => Math.max(1, ...p.cards.map((c) => Math.ceil(Math.min(c.service.length, PAIR_SVC) / 2)));
/** pairH is the height of both EasyIMS cards: the rows, then the service /32s. */
const pairH = (p: IMSPairModel) => 58 + PAIR_ROWS * ROW + 14 + 16 + pairRows(p) * 28 + (p.cards.some((c) => c.service.length > PAIR_SVC) ? 18 : 0) + 6;
/** From the node cards' bottom to EasyIMS A's top: room for the interface chips. */
const PAIR_TOP = 64;
/** Between EasyIMS A and EasyIMS B: the labels of their three lines. */
const PAIR_LINK = 84;
const PAIR_X = W / 2 - CW / 2;
/** Vertical room the EasyIMS block takes below the node cards. */
const imsBlockH = (ims: IMSModel | null | undefined) => (!ims ? 0 : !ims.linked ? 34 + 64 + 14 : ims.pair ? PAIR_TOP + 2 * pairH(ims.pair) + PAIR_LINK + 14 : IMS_GAP + IMS_H + 14);

function ImsWire({ w, cx, side, yb, boxY, ifc, role }: { w: IMSWire; cx: number; side: "left" | "right"; yb: number; boxY: number; ifc?: NodeIfaces; role: string }) {
  const st = bgpStroke(w, role);
  const ym = boxY + IMS_H / 2;
  const bx = side === "left" ? W / 2 - CW / 2 : W / 2 + CW / 2;
  return (
    <g>
      <title>{`EasyIMS to ${nodeName(w.node)}: ${w.state}; ${w.lines.join("; ")}`}</title>
      <BgpPath d={`M${cx} ${yb} V${ym} H${bx}`} st={st} live={w.up && role === "active"} />
      <circle cx={cx} cy={yb} r={4} fill={PANEL} stroke={st.label} strokeWidth={2} />
      <circle cx={bx} cy={ym} r={4} fill={PANEL} stroke={st.label} strokeWidth={2} />
      <IfaceChip x={cx} y={yb + 18} name={ifc?.bgp} />
      <LabelCard x={side === "left" ? cx + 10 : cx - 10} y={yb + 32} side={side} color={st.label} title={`BGP: To ${nodeName(w.node)} (${w.state})`} lines={w.lines.map((l) => clip(l, 40))} />
    </g>
  );
}

/** ImsBox is the linked EasyIMS, drawn as a card of the same build as the nodes, or the empty placeholder. */
function ImsBox({ ims, acx, bcx, yb, roles, here }: { ims: IMSModel; acx: number; bcx: number; yb: number; roles: Record<string, string>; here: boolean }) {
  const x = W / 2 - CW / 2;
  if (!ims.linked) {
    const y = yb + 34;
    return (
      <g role="group" aria-label="No EasyIMS linked">
        <rect x={x} y={y} width={CW} height={64} rx={4} fill="none" stroke={LINE} strokeDasharray="6 4" />
        <T x={W / 2} y={y + 28} anchor="middle" fill={MUTE} size={13} weight={600}>
          No EasyIMS Linked
        </T>
        <T x={W / 2} y={y + 47} anchor="middle" fill={MUTE} size={12}>
          Pair One From EasyIMS to See Its BGP Sessions Here
        </T>
      </g>
    );
  }
  const y = yb + IMS_GAP;
  const st = ims.card.status;
  const color = tok[st.tone];
  const bad = st.tone === "err" || st.tone === "warn";
  return (
    <g role="group" aria-label={`EasyIMS ${ims.name}: ${st.word}`}>
      {ims.wires.map((w) => (
        <ImsWire key={w.node} w={w} cx={w.node === "a" ? acx : bcx} side={w.node === "a" ? "left" : "right"} yb={yb} boxY={y} ifc={ims.ifaces[w.node]} role={roles[w.node] ?? ""} />
      ))}
      <rect x={x} y={y} width={CW} height={IMS_H} rx={4} fill={PG} stroke={bad ? color.c : LINE} strokeWidth={bad ? 2 : 1} />
      <ServerIcon x={x + 12} y={y + 11} led={color.c} />
      <T x={x + 40} y={y + 23} weight={700} size={14}>
        EasyIMS
        <tspan dx={8} fill={MUTE} fontWeight={400} fontSize={12}>
          {clip(ims.name, 22)}
        </tspan>
      </T>
      <T x={x + 40} y={y + 44} fill={MUTE} size={12}>
        BGP Peer of Both Nodes
      </T>
      <StatePill x={x + CW - 12} y={y + 10} word={st.word} color={color} />
      {here && <HostPill right={pillLeft(x + CW - 12, st.word)} y={y + 13} />}
      {ims.card.rows.slice(0, IMS_ROWS).map((r, i) => (
        <g key={r.k}>
          <T x={x + 14} y={y + 68 + i * ROW} fill={MUTE} size={12}>
            {r.k}
          </T>
          <T x={x + 104} y={y + 68 + i * ROW} size={12} mono={r.mono} fill={r.tone && r.tone !== "ok" ? tok[r.tone].c : undefined}>
            {clip(r.v, 28)}
          </T>
        </g>
      ))}
    </g>
  );
}

/** The x where a core node's inner (to EasyIMS A) and outer (to EasyIMS B) wires leave its card, and their midpoint; B mirrors A. */
function pairXs(node: string): { mid: number; inner: number; outer: number; dir: 1 | -1 } {
  const m = (x: number) => (node === "a" ? x : W - x);
  return { mid: m(AX + 75), inner: m(AX + 120), outer: m(AX + 30), dir: node === "a" ? 1 : -1 };
}

/** PairWire is one core node's BGP session to one EasyIMS node, straight from the node's card, with its label card on the node's side. */
function PairWire({ w, yb, h, role, live }: { w: IMSPairWire; yb: number; h: number; role: string; live: boolean }) {
  const st = bgpStroke(w, role);
  const x = pairXs(w.node);
  const upper = w.ims === "a";
  const ty = yb + PAIR_TOP + (upper ? 0 : h + PAIR_LINK);
  const ym = ty + h / 2;
  const bx = x.dir === 1 ? PAIR_X : PAIR_X + CW;
  const xv = upper ? x.inner : x.outer;
  const lines = w.lines.map((l) => clip(l, 36));
  // Each label sits against the card where its wire enters: EasyIMS A's just below the wire, EasyIMS B's just above it.
  const side = x.dir === 1 ? "right" : "left";
  const ly = upper ? ym + 8 : ym - 8 - labelH(lines);
  const lx = bx - 12 * x.dir;
  return (
    <g>
      <title>{`${w.title}: ${w.line1}; ${w.line2}`}</title>
      <BgpPath d={`M${xv} ${yb} V${ym} H${bx}`} st={st} live={live} />
      <circle cx={xv} cy={yb} r={4} fill={PANEL} stroke={st.label} strokeWidth={2} />
      <circle cx={bx} cy={ym} r={4} fill={PANEL} stroke={st.label} strokeWidth={2} />
      <LabelCard x={lx} y={ly} side={side} color={st.label} title={w.title} lines={lines} />
    </g>
  );
}

function PairCard({ c, x, y, h, here }: { c: IMSPairCard; x: number; y: number; h: number; here: boolean }) {
  const rv = roleView(c.role);
  const color = roleColor(c.role);
  const framed = c.role === "active" || c.role === "standby" || c.role === "fault";
  const y0 = y + 58 + PAIR_ROWS * ROW + 14;
  const shown = c.service.slice(0, PAIR_SVC);
  const pw = (CW - 24 - 8) / 2;
  return (
    <g role="group" aria-label={`${c.title}, ${rv.word}${c.calling ? ", calling the core link" : ""}${c.service.length ? `, announces ${c.service.join(", ")}` : ""}`}>
      <title>{`${c.title}${c.hostname ? ` (${c.hostname})` : ""}: ${rv.word}`}</title>
      <rect x={x} y={y} width={CW} height={h} rx={4} fill={PG} stroke={framed ? color.c : LINE} strokeWidth={framed ? 2 : 1} />
      <ServerIcon x={x + 12} y={y + 11} led={color.c} />
      <T x={x + 40} y={y + 23} weight={700} size={14}>
        {c.title}
      </T>
      <T x={x + 40} y={y + 44} fill={MUTE} size={12} mono={!!c.hostname}>
        {c.hostname ? clip(c.hostname, 26) : "BGP Peer of Both Nodes"}
      </T>
      <StatePill x={x + CW - 12} y={y + 10} word={rv.word} color={color} />
      {here && <HostPill right={pillLeft(x + CW - 12, rv.word)} y={y + 13} />}
      {c.rows.slice(0, PAIR_ROWS).map((r, i) => (
        <g key={r.k}>
          <T x={x + 14} y={y + 68 + i * ROW} fill={MUTE} size={12}>
            {r.k}
          </T>
          <T x={x + 104} y={y + 68 + i * ROW} size={12} mono={r.mono} fill={r.tone && r.tone !== "ok" ? tok[r.tone].c : undefined}>
            {clip(r.v, 28)}
          </T>
        </g>
      ))}
      <line x1={x + 12} y1={y0 - 8} x2={x + CW - 12} y2={y0 - 8} stroke={LINE} />
      <T x={x + 14} y={y0 + 8} fill={MUTE} size={12} weight={600}>
        Service /32s
      </T>
      {shown.length === 0 ? (
        <Pill x={x + 12} y={y0 + 16} w={CW - 24} left={c.serviceNote} right="" tone={c.serviceTone} dashed />
      ) : (
        shown.map((a, i) => <Pill key={a} x={x + 12 + (i % 2) * (pw + 8)} y={y0 + 16 + Math.floor(i / 2) * 28} w={pw} left={a} right="" tone="ok" />)
      )}
      {c.service.length > shown.length && (
        <T x={x + 14} y={y0 + 16 + Math.ceil(shown.length / 2) * 28 + 14} fill={MUTE} size={12}>
          {`+${c.service.length - shown.length} More`}
        </T>
      )}
    </g>
  );
}

/** PairLineLabel is one EasyIMS pair line's title and detail, to the right of its wire, at the size that fits. */
function PairLineLabel({ l, x, y, size }: { l: IMSPairLine; x: number; y: number; size: number }) {
  const c = tok[l.tone].c;
  return (
    <g>
      <T x={x} y={l.detail ? y - 3 : y + size / 3} fill={c} size={size} weight={700}>
        {l.title}
      </T>
      {l.detail && (
        <T x={x} y={y + size + 1} fill={MUTE} size={size}>
          {l.detail}
        </T>
      )}
    </g>
  );
}

/** PAIR_LINE_X are the three EasyIMS pair lines' x, left to right: the pair link, the heartbeat, the replication. */
const PAIR_LINE_X = [PAIR_X + 12, W / 2, PAIR_X + CW - 12];

/** LINK_LABEL and LINK_DETAIL are the text sizes of the pair links' titles and detail lines, near the BGP labels'. */
const LINK_LABEL = 10.5;
const LINK_DETAIL = 10;

/** pairLabelSize is the label size that fits each line's label before the next line (LINK_LABEL at most, 9 at least); the last label has free room. */
function pairLabelSize(lines: IMSPairLine[]): number {
  const room = PAIR_LINE_X[1] - PAIR_LINE_X[0] - 20;
  const fit = lines.slice(0, 2).flatMap((l) => [room / textW(l.title, 1, false, true), l.detail ? room / textW(l.detail, 1) : 12]);
  return Math.max(9, Math.min(LINK_LABEL, ...fit));
}

/**
 * ImsPairBlock is a linked EasyIMS pair: EasyIMS A, EasyIMS B under it, the
 * four BGP sessions, and the pair's three lines straight down between the
 * two cards: the pair link, the management heartbeat and the replication
 * with its arrow, each labelled on its right. Nothing crosses.
 */
function ImsPairBlock({ p, yb, ifaces, roles, hereIMS }: { p: IMSPairModel; yb: number; ifaces: Record<string, NodeIfaces>; roles: Record<string, string>; hereIMS: string }) {
  const h = pairH(p);
  const topA = yb + PAIR_TOP;
  const topB = topA + h + PAIR_LINK;
  const y0 = topA + h;
  const mid = y0 + PAIR_LINK / 2;
  const cards = Object.fromEntries(p.cards.map((c) => [c.id, c]));
  const size = pairLabelSize(p.lines);
  // Each line runs straight from EasyIMS A's bottom to EasyIMS B's top; the replication's arrow points at the copy.
  const pairLine = (l: IMSPairLine, x: number) => {
    const c = tok[l.tone].c;
    const arrow = l.key === "replication" && !!l.from && !l.dashed;
    const down = l.from === "a";
    const tip = down ? topB - 2 : y0 + 2;
    return (
      <g key={l.key}>
        <title>{l.detail ? `${l.title}: ${l.detail}` : l.title}</title>
        <line x1={x} y1={y0} x2={x} y2={topB} stroke={c} strokeWidth={2} strokeDasharray={l.dashed ? "6 4" : undefined} />
        {l.tone === "ok" && p.at && <PulseLine key={p.at} x1={x} y1={y0} x2={x} y2={topB} color={c} />}
        {(!arrow || down) && <circle cx={x} cy={y0} r={4} fill={PANEL} stroke={c} strokeWidth={2} />}
        {(!arrow || !down) && <circle cx={x} cy={topB} r={4} fill={PANEL} stroke={c} strokeWidth={2} />}
        {arrow && <polygon points={down ? `${x},${tip} ${x - 5},${tip - 10} ${x + 5},${tip - 10}` : `${x},${tip} ${x - 5},${tip + 10} ${x + 5},${tip + 10}`} fill={c} />}
        <PairLineLabel l={l} x={x + 10} y={mid} size={size} />
      </g>
    );
  };
  return (
    <g role="group" aria-label={`EasyIMS pair: ${p.cards.map((c) => `${c.title} ${roleView(c.role).word}`).join(", ")}; ${imsPairLinesText(p.lines)}`}>
      {p.wires.map((w) => (
        <PairWire key={`${w.node}${w.ims}`} w={w} yb={yb} h={h} role={roles[w.node] ?? ""} live={w.up && roles[w.node] === "active" && cards[w.ims]?.role === "active"} />
      ))}
      {/* both sessions leave from the node's BGP loopback: its name between the two wires, or inside the inner one when too long */}
      {["a", "b"].map((n) => {
        const x = pairXs(n);
        const name = ifaces[n]?.bgp;
        const fits = !!name && textW(name, 10.5, true) + 14 <= Math.abs(x.inner - x.outer) - 12;
        return fits ? <IfaceChip key={n} x={x.mid} y={yb + 17} name={name} /> : <IfaceChip key={n} x={x.inner + 8 * x.dir} y={yb + 17} name={name} anchor={x.dir === 1 ? "start" : "end"} />;
      })}
      {cards.a && <PairCard c={cards.a} x={PAIR_X} y={topA} h={h} here={hereIMS === "a"} />}
      {cards.b && <PairCard c={cards.b} x={PAIR_X} y={topB} h={h} here={hereIMS === "b"} />}
      {p.lines.map((l, i) => pairLine(l, PAIR_LINE_X[i]))}
    </g>
  );
}

const PULSE_CSS = `
.ha-pulse .ha-glow { opacity: 0; stroke-width: 2; animation: ha-glow 0.8s ease-out; }
@keyframes ha-glow { 0% { opacity: 0; stroke-width: 2; } 25% { opacity: 0.7; stroke-width: 9; } 100% { opacity: 0; stroke-width: 2; } }
.ha-flow { animation: ha-flow 0.9s linear infinite; }
@keyframes ha-flow { to { stroke-dashoffset: -18; } }
@media (prefers-reduced-motion: reduce) { .ha-pulse .ha-glow, .ha-flow { animation: none; } }
`;

/**
 * PairDiagram draws the pair from live status: the upstream router, the
 * transit bus, the two nodes (A left, B right) with their term, health,
 * replication positions and the service /32s on whichever node announces
 * them, the pair link, management heartbeat and replication between them,
 * and the linked EasyIMS below. area and subnet are the transit's OSPF area
 * and its subnet, as this node's OSPF sees them ("" unknown).
 */
export function PairDiagram({ status, now, identities, ims, area, subnet, here }: { status: HAStatusLike; now: number; identities?: DiagramIdentity[]; ims?: IMSModel | null; area?: string; subnet?: string; here?: Here }) {
  const m = pairDiagramModel(status, identities);
  const [a, b] = m.nodes;
  // Heartbeats are judged at the status's own time while it is recent.
  const hbNow = snapshotNow(status.updated, now);
  const rowsN = Math.max(rowsOf(a).length, rowsOf(b).length);
  const maxAddr = Math.min(4, Math.max(a.addresses.length, b.addresses.length, 1));
  const extra = Math.max(a.addresses.length, b.addresses.length) > 4 ? 18 : 0;
  const CH = Math.max(58 + rowsN * ROW + 14 + 24 + maxAddr * 28 + extra + 10, 236 + 70);
  const acx = AX + CW / 2;
  const bcx = BX + CW / 2;
  const gx0 = AX + CW;
  const gx1 = BX;
  const gm = (gx0 + gx1) / 2;
  const NOTE = 28;
  const imsH = imsBlockH(ims);
  const noteY = CY + CH + 12 + imsH;
  const H = noteY + m.notices.length * NOTE + 24 + 16;
  const lineY = { link: CY + 70, mgmt: CY + 142, repl: CY + 220 };
  const rep = replicationView(status, now);
  const act = a.role === "active" ? a : b.role === "active" ? b : null;
  const stby = act === a ? b : act === b ? a : null;
  const aFirst = act === a;
  const repColor = rep.stale || !act ? tok.err.c : tok.ok.c;
  const holdsTone = tok[m.holderTone];
  const alertsN = status.alerts?.length ?? 0;
  const ifaces = ims?.ifaces ?? {};
  const coreRoles: Record<string, string> = { [a.id]: a.role, [b.id]: b.role };
  // The host this page is served from: by default this core node (the status is its own).
  const hereCore = !here ? (a.self ? a.id : b.self ? b.id : "") : here.product === "core" ? here.node : "";
  const hereIMS = here?.product === "ims" ? here.node || "a" : "";
  const repKey = `${status.position.mariadb}|${status.position.mongo}|${status.peer.position.mariadb}|${status.peer.position.mongo}`;
  const transit = area ? `L3 Transit - OSPF Area ${area}` : "L3 Transit - OSPF";
  const label = `The pair: upstream router ${m.upstream}; ${nodeName(a.id)} ${roleView(a.role).word}, ${nodeName(b.id)} ${roleView(b.role).word}; service addresses: ${m.holderWords}; pair link heard ${ageText(status.peer.seen_link, hbNow)}, management heartbeat heard ${ageText(status.peer.seen_mgmt, hbNow)}; replication: ${rep.lines.join(", ")}.${ims ? (ims.linked ? (ims.pair ? ` Linked EasyIMS pair: ${ims.pair.cards.map((c) => `${c.title} ${roleView(c.role).word}`).join(", ")}; ${ims.pair.wires.map((w) => `BGP ${nodeName(w.node)} to ${imsName(w.ims)} ${w.state}`).join(", ")}.` : ` Linked EasyIMS ${ims.name}: ${ims.wires.map((w) => `BGP to ${nodeName(w.node)} ${w.state}`).join(", ")}.`) : " No EasyIMS linked.") : ""}`;

  return (
    <figure className="w-full">
      <div className="overflow-x-auto">
        <svg viewBox={`0 0 ${W} ${H}`} className="block h-auto w-full min-w-[680px]" role="img" aria-label={label}>
          <title>{label}</title>
          <style>{PULSE_CSS}</style>
          {/* alerts, top right */}
          {alertsN > 0 && (
            <g>
              <rect x={W - M - 120} y={22} width={120} height={24} rx={12} fill={tok.err.s} stroke={tok.err.c} />
              <T x={W - M - 60} y={38} anchor="middle" fill={tok.err.c} size={12} weight={600}>
                {`Alerts: ${alertsN}`}
              </T>
            </g>
          )}
          {/* upstream router */}
          <RouterBox ip={m.upstream} dr={m.dr} cx={W / 2} />
          <line x1={W / 2} y1={14 + RH} x2={W / 2} y2={BUS} stroke={BLUE} strokeWidth={2.5} />
          {/* transit bus */}
          <line x1={M} y1={BUS} x2={W - M} y2={BUS} stroke={BLUE} strokeWidth={5} strokeLinecap="round" />
          <T x={M} y={BUS - 12} weight={700} size={13}>
            {transit}
          </T>
          {subnet && <IfaceChip x={W / 2} y={BUS + 17} name={subnet} />}
          {[
            [acx, a],
            [bcx, b],
          ].map(([cx, n]) => {
            const nn = n as DiagramNode;
            return (
              <g key={nn.id}>
                <line x1={cx as number} y1={BUS} x2={cx as number} y2={CY} stroke={nn.attached ? BLUE : tok.err.c} strokeWidth={nn.holds ? 3 : 1.75} strokeDasharray={nn.attached ? undefined : "6 4"} />
                <circle cx={cx as number} cy={BUS} r={4.5} fill={PANEL} stroke={nn.attached ? BLUE : tok.err.c} strokeWidth={2} />
              </g>
            );
          })}
          {/* the active node's data path to the router, flowing */}
          {[a, b].map((n) => (n.role === "active" && n.attached ? <DataPath key={`dp${n.id}`} cx={n.id === a.id ? acx : bcx} color={roleColor("active").c} /> : null))}
          <NodeCard n={a} x={AX} h={CH} cx={acx} rowsN={rowsN} ifc={ifaces[a.id]} here={hereCore === a.id} />
          <NodeCard n={b} x={BX} h={CH} cx={bcx} rowsN={rowsN} ifc={ifaces[b.id]} here={hereCore === b.id} />
          {/* pair link and management heartbeat: green good, amber late, red down; a pulse per new heartbeat */}
          {(
            [
              ["Pair Link: WireGuard", lineY.link, heartbeatTone(status.peer.seen_link, hbNow), status.peer.seen_link, "link"],
              ["Management Heartbeat", lineY.mgmt, heartbeatTone(status.peer.seen_mgmt, hbNow), status.peer.seen_mgmt, "management"],
            ] as const
          ).map(([name, y, tone, ts, role]) => (
            <g key={name}>
              <title>{`${name}: last valid heartbeat ${ageText(ts, hbNow)}`}</title>
              <line x1={gx0} y1={y} x2={gx1} y2={y} stroke={tok[tone].c} strokeWidth={2} strokeDasharray={tone === "err" ? "6 4" : undefined} />
              {tone !== "err" && ts && <Pulse key={ts} x0={gx0} x1={gx1} y={y} color={tok[tone].c} />}
              <circle cx={gx0} cy={y} r={4} fill={PANEL} stroke={tok[tone].c} strokeWidth={2} />
              <circle cx={gx1} cy={y} r={4} fill={PANEL} stroke={tok[tone].c} strokeWidth={2} />
              <T x={gm} y={y - 10} anchor="middle" fill={tok[tone].c} size={LINK_LABEL} weight={700}>
                {name}
              </T>
              <IfaceChip x={gx0 + 10} y={y + 17} name={ifaces[a.id]?.[role]} anchor="start" />
              <IfaceChip x={gx1 - 10} y={y + 17} name={ifaces[b.id]?.[role]} anchor="end" />
            </g>
          ))}
          {/* replication: active to standby, green good, red unknown */}
          <g>
            <title>{`Replication (MariaDB, MongoDB): ${rep.lines.join(", ")}`}</title>
            <line x1={aFirst || !act ? gx0 : gx1} y1={lineY.repl} x2={aFirst || !act ? gx1 : gx0} y2={lineY.repl} stroke={repColor} strokeWidth={2} strokeDasharray={rep.stale || !act ? "6 4" : undefined} />
            {act && !rep.stale && <Pulse key={repKey} x0={gx0} x1={gx1} y={lineY.repl} color={repColor} />}
            {act && !rep.stale && (
              <polygon
                points={aFirst ? `${gx1 - 2},${lineY.repl} ${gx1 - 12},${lineY.repl - 5} ${gx1 - 12},${lineY.repl + 5}` : `${gx0 + 2},${lineY.repl} ${gx0 + 12},${lineY.repl - 5} ${gx0 + 12},${lineY.repl + 5}`}
                fill={repColor}
              />
            )}
            <T x={gm} y={lineY.repl - 10} anchor="middle" fill={repColor} size={LINK_LABEL} weight={700}>
              {rep.stale ? "Replication: Unknown" : act && stby ? `Replication: ${a.id.toUpperCase()} ${aFirst ? "->" : "<-"} ${b.id.toUpperCase()}` : "Replication: No Active Node"}
            </T>
            {rep.lines.map((t, i) => (
              <T key={t} x={gm} y={lineY.repl + 18 + i * 13} anchor="middle" fill={MUTE} size={LINK_DETAIL}>
                {t}
              </T>
            ))}
          </g>
          {/* the linked EasyIMS and its BGP session to each node */}
          {ims && (ims.linked && ims.pair ? <ImsPairBlock p={ims.pair} yb={CY + CH} ifaces={ifaces} roles={coreRoles} hereIMS={hereIMS} /> : <ImsBox ims={ims} acx={acx} bcx={bcx} yb={CY + CH} roles={coreRoles} here={hereIMS !== ""} />)}
          {/* conditions, then who announces the service addresses */}
          <g>
            {m.notices.map((nt, i) => (
              <g key={nt.text}>
                <rect x={M} y={noteY + i * NOTE} width={W - 2 * M} height={24} rx={12} fill={tok[nt.tone].s} stroke={tok[nt.tone].c} />
                <T x={W / 2} y={noteY + i * NOTE + 16} anchor="middle" fill={tok[nt.tone].c} size={12} weight={600}>
                  {nt.text}
                </T>
              </g>
            ))}
            <rect x={M} y={noteY + m.notices.length * NOTE} width={W - 2 * M} height={24} rx={12} fill={holdsTone.s} stroke={holdsTone.c} strokeDasharray={m.holderTone === "err" ? "4 3" : undefined} />
            <T x={W / 2} y={noteY + m.notices.length * NOTE + 16} anchor="middle" fill={holdsTone.c} size={12.5} weight={600}>
              {`Service Addresses: ${m.holderWords}`}
            </T>
          </g>
        </svg>
      </div>
      <figcaption className="mt-2 flex flex-wrap gap-x-5 gap-y-1 text-[12px] text-fg-muted">
        <LegendBox color="var(--color-ok)" text="Active Node" />
        <LegendBox color={BLUE} text="Standby Node" />
        <LegendItem color={BLUE} text="OSPF Transit (Bold: Advertising Node)" />
        <LegendItem color="var(--color-ok)" text={ims ? "Data Path and Live BGP Session (Flowing: Active Node)" : "Data Path (Flowing: Active Node)"} dashed />
        <LegendItem color="var(--color-ok)" text={ims?.pair ? "Link Good (Glows on Each Heartbeat, Replication Step or EasyIMS Report)" : "Link Good (Glows on Each Heartbeat or Replication Step)"} />
        <LegendItem color="var(--color-warn)" text="Heartbeat Late (Over 3 s)" />
        {ims?.linked && <LegendBgp />}
        <LegendItem color="var(--color-err)" text="Link Bad or Not Attached" dashed />
      </figcaption>
    </figure>
  );
}

/** LegendBgp shows the BGP wire: orange striped green from the active node, blue from the standby. */
function LegendBgp() {
  const stripe = (c: string) => (
    <svg width="26" height="6" aria-hidden>
      <line x1="0" y1="3" x2="26" y2="3" stroke={ORANGE} strokeWidth="3" />
      <line x1="0" y1="3" x2="26" y2="3" stroke={c} strokeWidth="3" strokeDasharray="5 5" />
    </svg>
  );
  return (
    <span className="inline-flex items-center gap-1.5">
      {stripe("var(--color-ok)")}
      <span>BGP Up From the Active Node</span>
      {stripe(BLUE)}
      <span>From the Standby Node</span>
    </span>
  );
}

function LegendItem({ color, text, dashed }: { color: string; text: string; dashed?: boolean }) {
  return (
    <span className="inline-flex items-center gap-1.5">
      <svg width="22" height="6" aria-hidden>
        <line x1="0" y1="3" x2="22" y2="3" stroke={color} strokeWidth="2.5" strokeDasharray={dashed ? "5 3" : undefined} />
      </svg>
      {text}
    </span>
  );
}

function LegendBox({ color, text }: { color: string; text: string }) {
  return (
    <span className="inline-flex items-center gap-1.5">
      <svg width="16" height="12" aria-hidden>
        <rect x="1" y="1" width="14" height="10" rx="2" fill="none" stroke={color} strokeWidth="2" />
      </svg>
      {text}
    </span>
  );
}

/**
 * SingleNodeDiagram is the same picture for a node that is not (or no longer)
 * paired: the upstream router, this node with its role, and an empty dashed
 * slot where the standby would join.
 */
export function SingleNodeDiagram({ node = "a", upstream }: { node?: string; upstream?: string }) {
  const top = BUS - 28;
  const cardY = top + 44;
  const H = cardY + 100 + 20;
  const cx = M + CW / 2;
  const ex = W - M - CW;
  return (
    <figure className="w-full">
      <div className="overflow-x-auto">
        <svg viewBox={`0 0 ${W} ${H}`} className="block h-auto w-full min-w-[680px]" role="img" aria-label="A single node, not paired: no standby, no failover.">
          <title>A single node, not paired: no standby, no failover.</title>
          <RouterBox ip={upstream ?? ""} cx={W / 2} />
          <line x1={W / 2} y1={14 + RH} x2={W / 2} y2={top} stroke={BLUE} strokeWidth={2.5} />
          <line x1={M} y1={top} x2={W - M} y2={top} stroke={BLUE} strokeWidth={5} strokeLinecap="round" />
          <line x1={cx} y1={top} x2={cx} y2={cardY} stroke={BLUE} strokeWidth={3} />
          <circle cx={cx} cy={top} r={4.5} fill={PANEL} stroke={BLUE} strokeWidth={2} />
          <rect x={AX} y={cardY} width={CW} height={100} rx={4} fill={PG} stroke="var(--color-ok)" strokeWidth={2} />
          <ServerIcon x={AX + 12} y={cardY + 11} led="var(--color-ok)" />
          <T x={AX + 40} y={cardY + 23} weight={700} size={14}>
            {nodeName(node)}
            <tspan dx={8} fill={MUTE} fontWeight={400} fontSize={12}>
              This Node
            </tspan>
          </T>
          <T x={AX + 14} y={cardY + 56} fill={MUTE} size={12}>
            Serves the Core on Its Own
          </T>
          <T x={AX + 14} y={cardY + 76} fill={MUTE} size={12}>
            No Failover: If It Stops, the Core Stops
          </T>
          <rect x={ex} y={cardY} width={CW} height={100} rx={4} fill="none" stroke={LINE} strokeDasharray="6 4" />
          <T x={ex + CW / 2} y={cardY + 46} anchor="middle" fill={MUTE} size={13} weight={600}>
            No Standby
          </T>
          <T x={ex + CW / 2} y={cardY + 66} anchor="middle" fill={MUTE} size={12}>
            Pair or Join to Add One
          </T>
          <line x1={AX + CW} y1={cardY + 50} x2={ex} y2={cardY + 50} stroke={LINE} strokeWidth={2} strokeDasharray="6 4" />
          <T x={W / 2} y={cardY + 40} anchor="middle" fill={MUTE} size={12}>
            No Pair Link
          </T>
        </svg>
      </div>
    </figure>
  );
}
