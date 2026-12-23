import { useId, type ReactNode } from "react";
import { CLUSTER_KINDS, clusterView, type ClusterChipView, type ClusterHere, type ClusterKind, type ClusterLineView, type ClusterLinkView, type ClusterModel, type ClusterNodeView, type ClusterPairView, type ClusterTone } from "@/lib/cluster";

/*
 * The EasyCore cluster as one living picture, the same on every product's
 * HA page (the packet core, EasyIMS and EasyDNS): the upstream router on
 * top, the L3 transit bus (thick accent line), then the four pairs side by
 * side, each a column with Node A above Node B and the pair's own lines
 * between them (ha0 link, heartbeat, replication). Node A drops straight
 * to the bus, Node B along a lane on its column's left. Below the columns,
 * the pairs' links to each other leave the packet core at nested depths, so
 * nothing crosses: the BGP bundle to EasyIMS, the ePDG's S2b and SWx, and the
 * core's ownership of EasyDNS with its zone feed.
 *
 * In the visual language of the core's former pair diagram: active framed
 * green, standby blue; links green when good, red dashed when bad, grey
 * dashed when not known; a glow on each new heartbeat; the active nodes'
 * paths to the router flowing; BGP orange striped in its core node's role
 * colour. Every label is "Label: Value" in title case, every state is also
 * written. Every colour is a theme token, so it follows light and dark.
 *
 * SHARED FILE: byte-identical in EasyOpen5GS, EasyIMS and EasyDNS (see
 * src/lib/cluster.ts). The only per-product input is `here`, the node the
 * page is served from, which gets the This Host pill.
 */

const W = 1240;
const M = 15;
const COLW = 286;
const CG = 22;
const LANE = 7;
const CARD_DX = 18;
const CW = COLW - CARD_DX;
const DROP_DX = 24;
const RY = 14;
const RH = 78;
const BUS = RY + RH + 40;
const CY = BUS + 124;
const ROW = 19;
const GAP = 92;
const LEVEL = 66;
/** A BGP bundle's band below the columns: its card with the session chips, two to a row. */
const BGP_LEVEL = 134;
const CHIP_W = 136;
const CHIP_H = 28;
const CHIP_GAP = 6;

const colX = (i: number) => M + i * (COLW + CG);
const cardX = (i: number) => colX(i) + CARD_DX;

const tok: Record<ClusterTone, { c: string; s: string }> = {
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
const ORANGE = "var(--color-orange)";
const VIOLET = { c: "var(--color-violet)", s: "var(--color-violet-soft)" };

/** toneColor: the node and link tones, with standby in the accent blue. */
function toneColor(t: ClusterTone | "standby"): { c: string; s: string } {
  return t === "standby" ? { c: BLUE, s: BFILL } : tok[t];
}

const clip = (s: string, n: number) => (s.length > n ? `${s.slice(0, Math.max(1, n - 1))}…` : s);

/** textW estimates a label's width in the drawing (no layout pass). */
const textW = (t: string, size: number, mono?: boolean, bold?: boolean) => t.length * size * (mono ? 0.61 : bold ? 0.6 : 0.54);

type TProps = { x: number; y: number; children: ReactNode; anchor?: "start" | "middle" | "end"; fill?: string; size?: number; weight?: number; mono?: boolean };
function T({ x, y, children, anchor, fill = INK, size = 12.5, weight = 400, mono }: TProps) {
  return (
    <text x={x} y={y} textAnchor={anchor} fill={fill} fontSize={size} fontWeight={weight} fontFamily={mono ? "var(--font-mono)" : undefined}>
      {children}
    </text>
  );
}

/** pillW is a StatePill's width. */
const pillW = (word: string) => word.length * 8 + 22;

/** StatePill is the capsule in a card's or a column's top right corner: ACTIVE, STANDBY, OK, DEGRADED. */
function StatePill({ x, y, word, color }: { x: number; y: number; word: string; color: { c: string; s: string } }) {
  const w = pillW(word);
  return (
    <g>
      <rect x={x - w} y={y} width={w} height={22} rx={11} fill={color.s} stroke={color.c} />
      <T x={x - w / 2} y={y + 15.5} anchor="middle" fill={color.c} size={11.5} weight={700}>
        {word.toUpperCase()}
      </T>
    </g>
  );
}

const HOST_W = textW("This Host", 9.5, false, true) + 14;

/** HostPill marks the card of the host this page is served from; right is its right edge. */
function HostPill({ right, y }: { right: number; y: number }) {
  return (
    <g>
      <title>The host this page is served from</title>
      <rect x={right - HOST_W} y={y} width={HOST_W} height={16} rx={8} fill={VIOLET.s} stroke={VIOLET.c} />
      <T x={right - HOST_W / 2} y={y + 11.5} anchor="middle" fill={VIOLET.c} size={9.5} weight={700}>
        This Host
      </T>
    </g>
  );
}

function Pill({ x, y, w, left, right, tone, dashed, mono = true }: { x: number; y: number; w: number; left: string; right: string; tone: ClusterTone; dashed?: boolean; mono?: boolean }) {
  const t = tone === "ok" ? { c: BLUE, s: BFILL } : tok[tone];
  const size = mono ? 11 : 11.5;
  const room = w - 20 - (right ? textW(right, 11) + 8 : 0);
  return (
    <g>
      <rect x={x} y={y} width={w} height={22} rx={11} fill={t.s} stroke={t.c} strokeDasharray={dashed ? "4 3" : undefined} />
      <T x={x + 10} y={y + 15.5} fill={t.c} size={size} weight={500} mono={mono}>
        {clip(left, Math.floor(room / (size * (mono ? 0.61 : 0.54))))}
      </T>
      {right && (
        <T x={x + w - 10} y={y + 15.5} anchor="end" fill={t.c} size={11}>
          {right}
        </T>
      )}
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

/** RouterBox is the upstream router: the icon, "Upstream Router" and what it is to the nodes. */
function RouterBox({ cx, sub }: { cx: number; sub: string }) {
  const w = 270;
  const x = cx - w / 2;
  const tx = x + 72 + (w - 72 - 14) / 2;
  return (
    <g role="group" aria-label={`Upstream router: ${sub}`}>
      <rect x={x} y={RY} width={w} height={RH} rx={5} fill={PG} stroke={LINE} />
      <RouterIcon cx={x + 40} cy={RY + RH / 2 - 9} />
      <T x={tx} y={46} anchor="middle" weight={700} size={14}>
        Upstream Router
      </T>
      <T x={tx} y={66} anchor="middle" size={12} fill={MUTE}>
        {sub}
      </T>
    </g>
  );
}

/** labelW and labelH are a LabelCard's width and height. */
const labelW = (title: string, lines: string[]) => Math.max(textW(title, 10.5, false, true), ...lines.map((l) => textW(l, 10))) + 18;
const labelH = (lines: string[]) => 19 + lines.length * 13 + 4;

/** LabelCard is a link's title and detail lines in a small card set above its wire. */
function LabelCard({ x, y, title, color, lines, dashed }: { x: number; y: number; title: string; color: string; lines: string[]; dashed?: boolean }) {
  const w = labelW(title, lines);
  const h = labelH(lines);
  return (
    <g>
      <rect x={x} y={y} width={w} height={h} rx={5} fill={PG} stroke={color} strokeDasharray={dashed ? "4 3" : undefined} />
      <T x={x + 9} y={y + 14} fill={color} size={10.5} weight={700}>
        {title}
      </T>
      {lines.map((l, i) => (
        <T key={l} x={x + 9} y={y + 28 + i * 13} fill={MUTE} size={10}>
          {l}
        </T>
      ))}
    </g>
  );
}

/** PulseLine makes a whole straight wire glow once; remounted (keyed) on every new heartbeat or report. */
function PulseLine({ x1, y1, x2, y2, color }: { x1: number; y1: number; x2: number; y2: number; color: string }) {
  return (
    <g className="ha-pulse" aria-hidden>
      <line className="ha-glow" x1={x1} y1={y1} x2={x2} y2={y2} stroke={color} strokeLinecap="round" />
    </g>
  );
}

/** PulsePath is PulseLine along any path. */
function PulsePath({ d, color }: { d: string; color: string }) {
  return (
    <g className="ha-pulse" aria-hidden>
      <path className="ha-glow" d={d} fill="none" stroke={color} strokeLinejoin="round" />
    </g>
  );
}

/** Flow is a highlighted path with dashes flowing along it (the active nodes' paths to the router). */
function Flow({ d, color }: { d: string; color: string }) {
  return (
    <g aria-hidden>
      <path d={d} fill="none" stroke={color} strokeOpacity={0.22} strokeWidth={12} strokeLinejoin="round" />
      <path d={d} fill="none" stroke={color} strokeWidth={3} strokeDasharray="10 8" strokeLinejoin="round" className="ha-flow" />
    </g>
  );
}

/** BgpPath draws a BGP bundle: orange while a session is Established, glowing with the data path's flow while the active nodes' session is. */
function BgpPath({ d, up, tone, live, dashed }: { d: string; up: boolean; tone: ClusterTone; live: boolean; dashed: boolean }) {
  if (!up) return <path d={d} fill="none" stroke={tok[tone].c} strokeWidth={2.5} strokeDasharray={dashed ? "6 4" : undefined} strokeLinejoin="round" />;
  return (
    <g>
      {live && <path d={d} fill="none" stroke={ORANGE} strokeOpacity={0.22} strokeWidth={11} strokeLinejoin="round" />}
      <path d={d} fill="none" stroke={ORANGE} strokeWidth={3.5} strokeLinejoin="round" />
      {live && <path d={d} fill="none" stroke={tok.ok.c} strokeWidth={2} strokeDasharray="9 9" strokeLinejoin="round" className="ha-flow" />}
    </g>
  );
}

/** Dot is a wire's end on a card or the bus. */
function Dot({ x, y, color, r = 4 }: { x: number; y: number; color: string; r?: number }) {
  return <circle cx={x} cy={y} r={r} fill={PANEL} stroke={color} strokeWidth={2} />;
}

/** Geo is what all eight cards share: rows, pill rows, the "+N More" line and so the height (every card is the same height). */
interface Geo {
  rowsN: number;
  ch: number;
}

function geometry(pairs: ClusterPairView[]): Geo {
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

/** NodeCard is one host: its role, figures and, on the holder, the pair's floating addresses. */
function NodeCard({ n, p, x, y, g }: { n: ClusterNodeView; p: ClusterPairView; x: number; y: number; g: Geo }) {
  const label = `${p.title} ${n.title}: ${n.empty ? "none" : n.roleWord}${n.holds ? ", holds the floating addresses" : ""}${n.here ? ", this host" : ""}`;
  if (n.empty)
    return (
      <g role="group" aria-label={label}>
        <title>{label}</title>
        <rect x={x} y={y} width={CW} height={g.ch} rx={4} fill="none" stroke={LINE} strokeDasharray="6 4" />
        <ServerIcon x={x + 12} y={y + 11} led={tok.neutral.c} />
        <T x={x + 40} y={y + 23} weight={700} size={14} fill={MUTE}>
          {n.title}
        </T>
        <T x={x + CW / 2} y={y + g.ch / 2 - 4} anchor="middle" fill={MUTE} size={13} weight={600}>
          No Standby
        </T>
        <T x={x + CW / 2} y={y + g.ch / 2 + 16} anchor="middle" fill={MUTE} size={12}>
          Single Node: No Failover
        </T>
      </g>
    );
  const color = toneColor(n.roleTone);
  const framed = n.roleTone !== "neutral";
  const y0 = y + 58 + g.rowsN * ROW + 14;
  const pw = (CW - 24 - 8) / 2;
  const roleRight = x + CW - 12;
  const titleEnd = x + 40 + textW(n.title, 14, false, true);
  const hostOnTitle = roleRight - pillW(n.roleWord) - 8 - HOST_W >= titleEnd + 8;
  const subRoom = (n.here && !hostOnTitle ? roleRight - HOST_W - 8 : x + CW - 12) - (x + 40);
  return (
    <g role="group" aria-label={label} opacity={n.greyed ? 0.6 : 1}>
      <title>{label}</title>
      <rect x={x} y={y} width={CW} height={g.ch} rx={4} fill={PG} stroke={framed ? color.c : LINE} strokeWidth={framed ? 2 : 1} strokeDasharray={n.greyed ? "6 4" : undefined} />
      <ServerIcon x={x + 12} y={y + 11} led={color.c} />
      <T x={x + 40} y={y + 23} weight={700} size={14}>
        {n.title}
      </T>
      <T x={x + 40} y={y + 44} fill={MUTE} size={12} mono={n.subtitleMono}>
        {clip(n.subtitle, Math.floor(subRoom / (12 * (n.subtitleMono ? 0.61 : 0.54))))}
      </T>
      <StatePill x={roleRight} y={y + 10} word={n.roleWord} color={color} />
      {n.here && <HostPill right={hostOnTitle ? roleRight - pillW(n.roleWord) - 8 : roleRight} y={hostOnTitle ? y + 13 : y + 33} />}
      {n.rows.map((r, i) => (
        <g key={r.k}>
          <T x={x + 14} y={y + 68 + i * ROW} fill={MUTE} size={12}>
            {r.k}
          </T>
          <T x={x + 92} y={y + 68 + i * ROW} size={12} mono={r.mono} fill={r.tone ? tok[r.tone].c : r.v === "—" ? MUTE : undefined}>
            {clip(r.v, Math.floor((CW - 92 - 10) / (12 * (r.mono ? 0.61 : 0.54))))}
          </T>
        </g>
      ))}
      <line x1={x + 12} y1={y0 - 8} x2={x + CW - 12} y2={y0 - 8} stroke={LINE} />
      <T x={x + 14} y={y0 + 8} fill={MUTE} size={12} weight={600}>
        {n.holds ? `Floating Addresses: ${n.floatCount}` : "Floating Addresses"}
      </T>
      {n.pills.length === 0 ? (
        <Pill x={x + 12} y={y0 + 16} w={CW - 24} left={n.pillNote} right="" tone={n.pillTone} dashed mono={false} />
      ) : p.twoCol ? (
        n.pills.map((a, i) => <Pill key={a.address} x={x + 12 + (i % 2) * (pw + 8)} y={y0 + 16 + Math.floor(i / 2) * 28} w={pw} left={a.address} right="" tone="ok" />)
      ) : (
        n.pills.map((a, i) => <Pill key={a.address} x={x + 12} y={y0 + 16 + i * 28} w={CW - 24} left={a.address} right={a.purpose} tone="ok" />)
      )}
      {n.pillsMore > 0 && (
        <T x={x + 14} y={y0 + 16 + (p.twoCol ? Math.ceil(n.pills.length / 2) : n.pills.length) * 28 + 12} fill={MUTE} size={12}>
          {`+${n.pillsMore} More`}
        </T>
      )}
    </g>
  );
}

/** The x of a pair's lines inside its column, from the card's left: the ha0 link, the heartbeat, the replication. */
const LINE_DX = [12, 98, 184];
/** A line's label starts this far right of it. */
const LABEL_DX = 8;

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

/** PairLines are a pair's lines straight down from Node A to Node B, each labelled on its right. */
function PairLines({ p, x, y0, y1 }: { p: ClusterPairView; x: number; y0: number; y1: number }) {
  const k = lineLabelScale(p.lines);
  const ts = 10.5 * k;
  const ds = 10 * k;
  const mid = (y0 + y1) / 2;
  return (
    <g role="group" aria-label={`${p.title} pair lines: ${p.lines.map((l) => `${l.title} ${l.detail}`).join(", ")}`}>
      {p.lines.map((l, i) => {
        const lx = x + LINE_DX[i];
        const c = tok[l.tone].c;
        const down = l.arrow === "down";
        const tip = down ? y1 - 2 : y0 + 2;
        const det = detailLines(l);
        const block = ts + det.length * (ds + 3);
        const ty = mid - block / 2 + ts * 0.8;
        return (
          <g key={l.key}>
            <title>{`${p.title}: ${l.title}: ${l.detail}`}</title>
            <line x1={lx} y1={y0} x2={lx} y2={y1} stroke={c} strokeWidth={2} strokeDasharray={l.dashed ? "6 4" : undefined} />
            {l.pulseKey && <PulseLine key={l.pulseKey} x1={lx} y1={y0} x2={lx} y2={y1} color={c} />}
            {l.arrow !== "up" && <Dot x={lx} y={y0} color={c} />}
            {l.arrow !== "down" && <Dot x={lx} y={y1} color={c} />}
            {l.arrow && <polygon points={down ? `${lx},${tip} ${lx - 5},${tip - 10} ${lx + 5},${tip - 10}` : `${lx},${tip} ${lx - 5},${tip + 10} ${lx + 5},${tip + 10}`} fill={c} />}
            <T x={lx + LABEL_DX} y={ty} fill={c} size={ts} weight={700}>
              {l.title}
            </T>
            {det.map((d, j) => (
              <T key={d} x={lx + LABEL_DX} y={ty + (j + 1) * (ds + 3)} fill={MUTE} size={ds}>
                {d}
              </T>
            ))}
          </g>
        );
      })}
    </g>
  );
}

/** PairHead is a column's head under the bus: the pair, its product and name, where it was read and why it is not OK. */
function PairHead({ p, i }: { p: ClusterPairView; i: number }) {
  const x = cardX(i) + 40;
  const right = cardX(i) + CW;
  const st = tok[p.stateTone];
  const room = right - x;
  const reasonTone = p.state === "down" ? tok.err.c : p.state === "degraded" ? tok.warn.c : MUTE;
  // The note on one line when it fits, else split after its first comma.
  const cut = p.note.indexOf(", ");
  const notes = !p.note ? [] : textW(p.note, 11) <= room || cut < 0 ? [p.note] : [p.note.slice(0, cut + 1), p.note.slice(cut + 2)];
  return (
    <g role="group" aria-label={`${p.title}: ${p.stateWord}${p.note ? `. ${p.note}` : ""}${p.reason ? `: ${p.reason}` : ""}`}>
      <title>{`${p.title} (${p.product}${p.name ? ` ${p.name}` : ""}): ${p.stateWord}${p.reason ? `: ${p.reason}` : ""}. ${p.source}`}</title>
      <T x={x} y={BUS + 34} weight={700} size={15}>
        {p.title}
      </T>
      <StatePill x={right} y={BUS + 18} word={p.stateWord} color={st} />
      <T x={x} y={BUS + 54} fill={MUTE} size={12}>
        {clip(p.name ? `${p.product}: ${p.name}` : p.product, Math.floor(room / (12 * 0.54)))}
      </T>
      <T x={x} y={BUS + 70} fill={MUTE} size={11}>
        {clip(p.source, Math.floor(room / (11 * 0.54)))}
      </T>
      {notes.map((t, k) => (
        <T key={t} x={x} y={BUS + 86 + k * 14} fill={MUTE} size={11}>
          {clip(t, Math.floor(room / (11 * 0.54)))}
        </T>
      ))}
      {p.reason && (
        <T x={x} y={BUS + 86 + notes.length * 14} fill={reasonTone} size={11} weight={600}>
          {clip(p.reason, Math.floor(room / (11 * 0.56)))}
        </T>
      )}
    </g>
  );
}

/** A link's band below the columns: a BGP bundle's holds its chips. */
const bandOf = (l: ClusterLinkView) => (l.bgp ? BGP_LEVEL : LEVEL);

/** LinkGeo is where a link runs: out of the core column's bottom at xs, along y, into its pair's column at xe. */
interface LinkGeo {
  l: ClusterLinkView;
  xs: number;
  xe: number;
  y: number;
  /** The top of its band: its card sits between it and the wire. */
  top: number;
}

/**
 * linkGeometry nests the links below the columns so none crosses another:
 * the first runs shallowest, leaves the core's column furthest right and
 * enters its pair's column furthest left; each later one runs deeper,
 * leaves further left and enters further right (several into one column
 * spread out leftwards from its right edge, the deeper one outermost).
 */
function linkGeometry(links: ClusterLinkView[], yBot: number): LinkGeo[] {
  const col = (k: ClusterKind) => CLUSTER_KINDS.indexOf(k);
  let y = yBot;
  return links.map((l, i) => {
    const top = y;
    y += bandOf(l);
    const into = links.filter((x) => x.to === l.to);
    const idx = into.indexOf(l);
    const xs = cardX(0) + CW - 62 - i * Math.min(52, (CW - 92) / Math.max(1, links.length - 1));
    const xe = cardX(col(l.to)) + CW - 40 - (into.length - 1 - idx) * 70;
    return { l, xs, xe, y, top };
  });
}

/** bgpCardSize is a BGP bundle card's width and height: the title, the summary and the chips two to a row. */
function bgpCardSize(l: ClusterLinkView): { w: number; h: number } {
  const rows = Math.ceil(l.chips.length / 2);
  const cols = Math.min(2, l.chips.length);
  const w = Math.max(labelW(l.title, l.lines), cols * CHIP_W + (cols - 1) * CHIP_GAP + 18);
  return { w, h: labelH(l.lines) + (rows ? rows * (CHIP_H + CHIP_GAP) + 2 : 0) };
}

/** Chip is one BGP session: who to whom, Up (green) or Down (red), its uptime and the prefixes the core sends. */
function Chip({ c, x, y }: { c: ClusterChipView; x: number; y: number }) {
  const t = tok[c.tone];
  return (
    <g>
      <title>{c.tip}</title>
      <rect x={x} y={y} width={CHIP_W} height={CHIP_H} rx={6} fill={c.tone === "neutral" ? PANEL : t.s} stroke={t.c} strokeDasharray={c.dashed ? "3 2" : undefined} />
      <T x={x + 8} y={y + 12} fill={c.tone === "neutral" ? MUTE : INK} size={9.5} weight={700}>
        {c.title}
      </T>
      <T x={x + 8} y={y + 23} fill={t.c} size={9.5} weight={600}>
        {clip(c.detail, Math.floor((CHIP_W - 14) / (9.5 * 0.56)))}
      </T>
    </g>
  );
}

/** BgpCard is a BGP bundle's label: the title, how many sessions are Established and a chip per session. */
function BgpCard({ l, x, y }: { l: ClusterLinkView; x: number; y: number }) {
  const { w, h } = bgpCardSize(l);
  const color = l.up ? ORANGE : tok[l.tone].c;
  const y0 = y + labelH(l.lines) - 2;
  return (
    <g>
      <rect x={x} y={y} width={w} height={h} rx={5} fill={PG} stroke={color} strokeDasharray={l.dashed ? "4 3" : undefined} />
      <T x={x + 9} y={y + 14} fill={color} size={10.5} weight={700}>
        {l.title}
      </T>
      {l.lines.map((t, i) => (
        <T key={t} x={x + 9} y={y + 28 + i * 13} fill={MUTE} size={10}>
          {t}
        </T>
      ))}
      {l.chips.map((c, i) => (
        <Chip key={c.key} c={c} x={x + 9 + (i % 2) * (CHIP_W + CHIP_GAP)} y={y0 + Math.floor(i / 2) * (CHIP_H + CHIP_GAP)} />
      ))}
    </g>
  );
}

/** LinkWire is one of the core's links to another pair: down from the core's column, along its depth, up into the other pair's. */
function LinkWire({ g, yBot }: { g: LinkGeo; yBot: number }) {
  const { l, xs, xe, y: ly } = g;
  const c = tok[l.tone].c;
  const size = l.bgp ? bgpCardSize(l) : { w: labelW(l.title, l.lines), h: labelH(l.lines) };
  // The card sits above its own wire, between its two ends, clear of the deeper wires' drops.
  const lx = Math.min(Math.max((xs + xe) / 2 - size.w / 2, xs + 14), xe - 14 - size.w);
  const cy = ly - 9 - size.h;
  const path = `M${xs} ${yBot} V${ly} H${xe} V${yBot}`;
  if (l.bgp) {
    const end = l.up ? ORANGE : c;
    return (
      <g role="group" aria-label={`${l.title}: ${l.lines.join(", ")}${l.chips.length ? `: ${l.chips.map((x) => `${x.title} ${x.detail}`).join(", ")}` : ""}`}>
        <title>{`${l.title}: ${l.lines.join("; ")}`}</title>
        <BgpPath d={path} up={l.up} tone={l.tone} live={l.live} dashed={l.dashed} />
        <Dot x={xs} y={yBot} color={end} />
        <Dot x={xe} y={yBot} color={end} />
        <BgpCard l={l} x={lx} y={cy} />
      </g>
    );
  }
  return (
    <g role="group" aria-label={`${l.title}: ${l.lines.join(", ")}`}>
      <title>{`${l.title}: ${l.lines.join("; ")}`}</title>
      <path d={path} fill="none" stroke={c} strokeWidth={2.5} strokeDasharray={l.dashed ? "6 4" : undefined} strokeLinejoin="round" />
      {l.pulseKey && <PulsePath key={l.pulseKey} d={path} color={c} />}
      <Dot x={xs} y={yBot} color={c} />
      {l.key === "dns" && l.up ? <polygon points={`${xe},${yBot + 2} ${xe - 5},${yBot + 12} ${xe + 5},${yBot + 12}`} fill={c} /> : <Dot x={xe} y={yBot} color={c} />}
      <LabelCard x={lx} y={cy} title={l.title} lines={l.lines} color={c} dashed={l.dashed} />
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
 * ClusterDiagram draws the whole cluster from the cluster view (GET
 * /ha/cluster of the product serving the page, polled), live: roles, the
 * floating addresses' holder, the pairs' links and the glow on each new
 * heartbeat follow every poll. here is the node the page is served from.
 */
export function ClusterDiagram({ model, now, here }: { model: ClusterModel | null | undefined; now?: number; here?: ClusterHere | null }) {
  const v = clusterView(model, now ?? Date.now(), here);
  const g = geometry(v.pairs);
  const yB = CY + g.ch + GAP;
  const yBot = yB + g.ch;
  const lg = linkGeometry(v.links, yBot);
  const H = (lg.length ? lg[lg.length - 1].y : yBot) + 36;
  const laneY = yB + 23;
  const attachColor = (n: ClusterNodeView) => (n.attach === "up" ? BLUE : n.attach === "down" ? tok.err.c : LINE);
  // The active nodes' paths to the router: up their drops, along the bus to the riser.
  const actives = v.pairs.flatMap((p, i) => p.nodes.filter((n) => (n.role === "active" || n.role === "single") && n.attach === "up" && !p.greyed).map((n) => ({ i, n })));
  const busX = actives.map(({ i, n }) => (n.id === "a" ? cardX(i) + DROP_DX : colX(i) + LANE));
  const left = busX.filter((x) => x < W / 2);
  const right = busX.filter((x) => x > W / 2);

  return (
    <figure className="w-full">
      <div className="overflow-x-auto">
        <svg viewBox={`0 0 ${W} ${H}`} className="block h-auto w-full min-w-[930px]" role="img" aria-label={v.summary}>
          <title>{v.summary}</title>
          <style>{PULSE_CSS}</style>
          <RouterBox cx={W / 2} sub={v.transit.startsWith("L3") ? "OSPF Neighbor of Every Node" : "Every Node's Gateway"} />
          <line x1={W / 2} y1={RY + RH} x2={W / 2} y2={BUS} stroke={BLUE} strokeWidth={2.5} />
          <line x1={M} y1={BUS} x2={W - M} y2={BUS} stroke={BLUE} strokeWidth={5} strokeLinecap="round" />
          <T x={M} y={BUS - 12} weight={700} size={13}>
            {v.transit}
          </T>
          {/* every node's way to the transit: Node A straight down, Node B along its column's lane */}
          {v.pairs.map((p, i) => {
            const [a, b] = p.nodes;
            const ax = cardX(i) + DROP_DX;
            const bx = colX(i) + LANE;
            return (
              <g key={`drop${p.kind}`}>
                <line x1={ax} y1={BUS} x2={ax} y2={CY} stroke={attachColor(a)} strokeWidth={a.holds ? 3 : 1.75} strokeDasharray={a.attach === "up" ? undefined : "6 4"} />
                <Dot x={ax} y={BUS} color={attachColor(a)} r={4.5} />
                {!b.empty && (
                  <>
                    <path d={`M${bx} ${BUS} V${laneY} H${cardX(i)}`} fill="none" stroke={attachColor(b)} strokeWidth={b.holds ? 3 : 1.75} strokeDasharray={b.attach === "up" ? undefined : "6 4"} strokeLinejoin="round" />
                    <Dot x={bx} y={BUS} color={attachColor(b)} r={4.5} />
                  </>
                )}
              </g>
            );
          })}
          {/* the active nodes' paths to the router, flowing */}
          {actives.map(({ i, n }) => (
            <Flow key={`flow${i}${n.id}`} d={n.id === "a" ? `M${cardX(i) + DROP_DX} ${CY} V${BUS}` : `M${cardX(i)} ${laneY} H${colX(i) + LANE} V${BUS}`} color={tok.ok.c} />
          ))}
          {left.length > 0 && <Flow d={`M${Math.min(...left)} ${BUS} H${W / 2}`} color={tok.ok.c} />}
          {right.length > 0 && <Flow d={`M${Math.max(...right)} ${BUS} H${W / 2}`} color={tok.ok.c} />}
          {actives.length > 0 && <Flow d={`M${W / 2} ${BUS} V${RY + RH}`} color={tok.ok.c} />}
          {v.pairs.map((p, i) => (
            <g key={p.kind}>
              <PairHead p={p} i={i} />
              <NodeCard n={p.nodes[0]} p={p} x={cardX(i)} y={CY} g={g} />
              <PairLines p={p} x={cardX(i)} y0={CY + g.ch} y1={yB} />
              <NodeCard n={p.nodes[1]} p={p} x={cardX(i)} y={yB} g={g} />
            </g>
          ))}
          {/* the core's links to the other pairs, nested below the columns */}
          {lg.map((x) => (
            <LinkWire key={x.l.key} g={x} yBot={yBot} />
          ))}
          <T x={M} y={H - 12} fill={MUTE} size={11.5}>
            {v.footer}
          </T>
        </svg>
      </div>
      <figcaption className="mt-2 flex flex-wrap gap-x-5 gap-y-1 text-[12px] text-fg-muted">
        <LegendBox color="var(--color-ok)" text="Active Node" />
        <LegendBox color={BLUE} text="Standby Node" />
        <LegendBox color="var(--color-fg-subtle)" text="Not Known" dashed />
        <span className="inline-flex items-center gap-1.5">
          <svg width="30" height="14" aria-hidden>
            <rect x="1" y="1" width="28" height="12" rx="6" fill={VIOLET.s} stroke={VIOLET.c} />
          </svg>
          This Host
        </span>
        <LegendItem color={BLUE} text="OSPF Transit (Bold: Holds the Floating Addresses)" />
        <LegendItem color="var(--color-ok)" text="Data Path and Live BGP (Flowing: Active Nodes)" dashed />
        <LegendItem color="var(--color-ok)" text="Link Good (Glows on Each Heartbeat or Report)" />
        <LegendBgp />
        <LegendItem color="var(--color-err)" text="Link Bad or Node Down" dashed />
        <LegendItem color="var(--color-fg-subtle)" text="Not Known or Not Reported" dashed />
      </figcaption>
    </figure>
  );
}

/** LegendBgp shows a BGP bundle and its session chips. */
function LegendBgp() {
  const chip = (t: ClusterTone) => (
    <svg width="18" height="12" aria-hidden>
      <rect x="1" y="1" width="16" height="10" rx="3" fill={tok[t].s} stroke={tok[t].c} />
    </svg>
  );
  return (
    <span className="inline-flex items-center gap-1.5">
      <svg width="26" height="6" aria-hidden>
        <line x1="0" y1="3" x2="26" y2="3" stroke={ORANGE} strokeWidth="3.5" />
      </svg>
      <span>BGP Bundle, a Chip per Session:</span>
      {chip("ok")}
      <span>Established</span>
      {chip("err")}
      <span>Down</span>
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

function LegendBox({ color, text, dashed }: { color: string; text: string; dashed?: boolean }) {
  return (
    <span className="inline-flex items-center gap-1.5">
      <svg width="16" height="12" aria-hidden>
        <rect x="1" y="1" width="14" height="10" rx="2" fill="none" stroke={color} strokeWidth="2" strokeDasharray={dashed ? "3 2" : undefined} />
      </svg>
      {text}
    </span>
  );
}
