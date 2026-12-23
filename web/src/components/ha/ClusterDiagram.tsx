import { useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { Maximize2, Minimize2, ZoomIn, ZoomOut } from "lucide-react";
import { clusterView, type ClusterHere, type ClusterModel, type ClusterNodeView, type ClusterPairView, type ClusterTone, type ClusterView } from "@/lib/cluster";
import { CW, layoutCluster, pillW, ROW, ROW_Y, textW, bgpLabelLines, type ClusterLayout, type HeadRow, type LBgp, type LBox, type LHead, type LPairLine, type Orientation, type Pt } from "@/lib/clusterlayout";

/*
 * The EasyCore cluster as one living picture, the same on every product's
 * HA page (the packet core, EasyIMS and EasyDNS). Where everything goes is
 * clusterlayout.ts's (its checks prove no two lines cross); this draws it:
 * the upstream router at the head of the transit, the transit as one straight
 * segment that every node's card rests on (Wide: along the cards' bottom
 * edges; Tall: down their left edges), each pair's lines between its two
 * cards, and every BGP session of the core as its own line between its two
 * nodes, on one side of the transit or the other (across it, at the nodes'
 * ports).
 *
 * Two layouts of the same drawing: Wide (the transit left to right, the
 * default) and Tall (top to bottom); the choice is kept in the browser. The
 * canvas is drawn large and scaled to fit its panel (Tall: to its width, at
 * most 100%); zoom in and out, Fit, 100%, drag or scroll to pan, and Expand
 * to the whole window.
 *
 * In the visual language of the core's former pair diagram: active framed
 * green, standby blue; links green when good, red dashed when bad, grey
 * dashed when not known or not configured; a glow on each new heartbeat; the
 * active nodes' paths to the router flowing, and the BGP session that carries
 * the routes now. Every label is "Label: Value" in title case, every state is
 * also written. Every colour is a theme token, so it follows light and dark.
 *
 * SHARED FILE: byte-identical in EasyOpen5GS, EasyIMS and EasyDNS (see
 * src/lib/cluster.ts). The only per-product input is `here`, the node the
 * page is served from, which gets the This Host pill.
 */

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
const VIOLET = { c: "var(--color-violet)", s: "var(--color-violet-soft)" };

/** toneColor: the node and link tones, with standby in the accent blue. */
function toneColor(t: ClusterTone | "standby"): { c: string; s: string } {
  return t === "standby" ? { c: BLUE, s: BFILL } : tok[t];
}

const clip = (s: string, n: number) => (s.length > n ? `${s.slice(0, Math.max(1, n - 1))}…` : s);
const pathD = (pts: Pt[]) => pts.map((p, i) => `${i ? "L" : "M"}${p[0]} ${p[1]}`).join(" ");

type TProps = { x: number; y: number; children: ReactNode; anchor?: "start" | "middle" | "end"; fill?: string; size?: number; weight?: number; mono?: boolean };
function T({ x, y, children, anchor, fill = INK, size = 12.5, weight = 400, mono }: TProps) {
  return (
    <text x={x} y={y} textAnchor={anchor} fill={fill} fontSize={size} fontWeight={weight} fontFamily={mono ? "var(--font-mono)" : undefined}>
      {children}
    </text>
  );
}

/** StatePill is the capsule in a card's or a header's top right corner: ACTIVE, STANDBY, OK, DEGRADED. */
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
        {clip(left, Math.floor(room / (size * (mono ? 0.61 : 0.55))))}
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

/** RouterBox is the upstream router: the icon, "Upstream Router" and what it is to the nodes (the icon above the words when the box is narrow). */
function RouterBox({ b, sub }: { b: LBox; sub: string }) {
  if (b.w < 240)
    return (
      <g role="group" aria-label={`Upstream router: ${sub}`}>
        <rect x={b.x} y={b.y} width={b.w} height={b.h} rx={5} fill={PG} stroke={LINE} />
        <RouterIcon cx={b.x + b.w / 2} cy={b.y + 24} />
        <T x={b.x + b.w / 2} y={b.y + 70} anchor="middle" weight={700} size={14}>
          Upstream Router
        </T>
        <T x={b.x + b.w / 2} y={b.y + 89} anchor="middle" size={12} fill={MUTE}>
          {sub}
        </T>
      </g>
    );
  const tx = b.x + 72 + (b.w - 72 - 14) / 2;
  return (
    <g role="group" aria-label={`Upstream router: ${sub}`}>
      <rect x={b.x} y={b.y} width={b.w} height={b.h} rx={5} fill={PG} stroke={LINE} />
      <RouterIcon cx={b.x + 40} cy={b.y + b.h / 2 - 9} />
      <T x={tx} y={b.y + 30} anchor="middle" weight={700} size={14}>
        Upstream Router
      </T>
      <T x={tx} y={b.y + 50} anchor="middle" size={12} fill={MUTE}>
        {sub}
      </T>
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

/** Flow is a highlighted path with dashes flowing along it (the active nodes' paths to the router). */
function Flow({ d, color }: { d: string; color: string }) {
  return (
    <g aria-hidden>
      <path d={d} fill="none" stroke={color} strokeOpacity={0.22} strokeWidth={12} strokeLinejoin="round" />
      <path d={d} fill="none" stroke={color} strokeWidth={3} strokeDasharray="10 8" strokeLinejoin="round" className="ha-flow" />
    </g>
  );
}

/** Dot is a wire's end on a card or the bus. */
function Dot({ x, y, color, r = 4 }: { x: number; y: number; color: string; r?: number }) {
  return <circle cx={x} cy={y} r={r} fill={PANEL} stroke={color} strokeWidth={2} />;
}

/**
 * NodeCard is one host: its role, figures and, on the holder, the pair's
 * floating addresses. It rests on the transit (Wide: its bottom edge on the
 * line; Tall: its left edge), which runs along its edge and not through it.
 */
function NodeCard({ n, p, b, rowsN }: { n: ClusterNodeView; p: ClusterPairView; b: LBox; rowsN: number }) {
  const { x, y, h: ch } = b;
  const label = `${p.title} ${n.title}: ${n.empty ? "none" : n.roleWord}${n.holds ? ", holds the floating addresses" : ""}${n.here ? ", this host" : ""}`;
  if (n.empty)
    return (
      <g role="group" aria-label={label}>
        <title>{label}</title>
        <rect x={b.x} y={y} width={b.w} height={ch} rx={4} fill="none" stroke={LINE} strokeDasharray="6 4" />
        <ServerIcon x={x + 12} y={y + 11} led={tok.neutral.c} />
        <T x={x + 40} y={y + 23} weight={700} size={14} fill={MUTE}>
          {n.title}
        </T>
        <T x={x + CW / 2} y={y + ch / 2 - 4} anchor="middle" fill={MUTE} size={13} weight={600}>
          No Standby
        </T>
        <T x={x + CW / 2} y={y + ch / 2 + 16} anchor="middle" fill={MUTE} size={12}>
          Single Node: No Failover
        </T>
        {n.here && <HostPill right={x + CW - 12} y={y + 13} />}
      </g>
    );
  const color = toneColor(n.roleTone);
  const framed = n.roleTone !== "neutral";
  const y0 = y + ROW_Y - 10 + rowsN * ROW + 14;
  const pw = (CW - 24 - 8) / 2;
  const roleRight = x + CW - 12;
  const titleEnd = x + 40 + textW(n.title, 14, false, true);
  const hostOnTitle = roleRight - pillW(n.roleWord) - 8 - HOST_W >= titleEnd + 8;
  const subRoom = (n.here && !hostOnTitle ? roleRight - HOST_W - 8 : x + CW - 12) - (x + 40);
  return (
    <g role="group" aria-label={label} opacity={n.greyed ? 0.6 : 1}>
      <title>{label}</title>
      <rect x={b.x} y={y} width={b.w} height={ch} rx={4} fill={PG} stroke={framed ? color.c : LINE} strokeWidth={framed ? 2 : 1} strokeDasharray={n.greyed ? "6 4" : undefined} />
      <ServerIcon x={x + 12} y={y + 11} led={color.c} />
      <T x={x + 40} y={y + 23} weight={700} size={14}>
        {n.title}
      </T>
      <T x={x + 40} y={y + 44} fill={MUTE} size={12} mono={n.subtitleMono}>
        {clip(n.subtitle, Math.floor(subRoom / (12 * (n.subtitleMono ? 0.61 : 0.55))))}
      </T>
      <StatePill x={roleRight} y={y + 10} word={n.roleWord} color={color} />
      {n.here && <HostPill right={hostOnTitle ? roleRight - pillW(n.roleWord) - 8 : roleRight} y={hostOnTitle ? y + 13 : y + 33} />}
      {n.rows.map((r, i) => (
        <g key={r.k}>
          <T x={x + 14} y={y + ROW_Y + i * ROW} fill={MUTE} size={12}>
            {r.k}
          </T>
          <T x={x + 92} y={y + ROW_Y + i * ROW} size={12} mono={r.mono} fill={r.tone ? tok[r.tone].c : r.v === "—" ? MUTE : undefined}>
            {clip(r.v, Math.floor((CW - 92 - 10) / (12 * (r.mono ? 0.61 : 0.55))))}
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

/** PairLines are a pair's lines straight from Node A to Node B, each labelled beside it (the replication's arrow points the way it copies). */
function PairLines({ p, lines }: { p: ClusterPairView; lines: LPairLine[] }) {
  return (
    <g role="group" aria-label={`${p.title} pair lines: ${p.lines.map((l) => `${l.title} ${l.detail}`).join(", ")}`}>
      {lines.map(({ l, path, label, anchor, titleSize: ts, detailSize: ds, details }) => {
        const [[x0, y0], [x1, y1]] = path.pts;
        const c = tok[l.tone].c;
        const len = Math.hypot(x1 - x0, y1 - y0) || 1;
        const [dx, dy] = [(x1 - x0) / len, (y1 - y0) / len];
        const down = l.arrow === "down";
        // The arrow's tip, its direction and its base's corners.
        const [tx, ty, sx, sy] = down ? [x1 - 2 * dx, y1 - 2 * dy, -dx, -dy] : [x0 + 2 * dx, y0 + 2 * dy, dx, dy];
        const head = `${tx},${ty} ${tx + 10 * sx - 5 * sy},${ty + 10 * sy + 5 * sx} ${tx + 10 * sx + 5 * sy},${ty + 10 * sy - 5 * sx}`;
        const lx = anchor === "middle" ? label.x + label.w / 2 : label.x;
        return (
          <g key={l.key}>
            <title>{`${p.title}: ${l.title}: ${l.detail}`}</title>
            <line x1={x0} y1={y0} x2={x1} y2={y1} stroke={c} strokeWidth={2} strokeDasharray={l.dashed ? "6 4" : undefined} />
            {l.pulseKey && <PulseLine key={l.pulseKey} x1={x0} y1={y0} x2={x1} y2={y1} color={c} />}
            {l.arrow !== "up" && <Dot x={x0} y={y0} color={c} />}
            {l.arrow !== "down" && <Dot x={x1} y={y1} color={c} />}
            {l.arrow && <polygon points={head} fill={c} />}
            <T x={lx} y={label.y + ts * 0.85} anchor={anchor} fill={c} size={ts} weight={700}>
              {l.title}
            </T>
            {details.map((d, j) => (
              <T key={d} x={lx} y={label.y + ts * 0.85 + (j + 1) * (ds + 3)} anchor={anchor} fill={MUTE} size={ds}>
                {d}
              </T>
            ))}
          </g>
        );
      })}
    </g>
  );
}

/**
 * NodePort is a node's port: the small tab of the node across the transit from
 * its card, where its BGP sessions on that side meet it (Wide: under the line;
 * Tall: left of it). It is framed like its card.
 */
function NodePort({ b, n, p }: { b: LBox; n: ClusterNodeView; p: ClusterPairView }) {
  const color = toneColor(n.roleTone);
  const framed = !n.empty && n.roleTone !== "neutral";
  return (
    <g opacity={n.greyed && !n.empty ? 0.6 : 1}>
      <title>{`${p.title} ${n.title}: BGP Port, Where Its Sessions Across the Transit Meet It`}</title>
      <rect x={b.x} y={b.y} width={b.w} height={b.h} rx={3} fill={n.empty ? PANEL : PG} stroke={framed ? color.c : LINE} strokeWidth={framed ? 2 : 1} strokeDasharray={n.empty || n.greyed ? "6 4" : undefined} />
      <T x={b.x + b.w / 2} y={b.y + b.h / 2 + 4} anchor="middle" fill={MUTE} size={10} weight={700}>
        BGP
      </T>
    </g>
  );
}

/** NodeTap is a node's dot on the transit, on its card's edge: blue up, red when the node does not answer, grey when not known; filled green on an active node, whose path to the router flows. */
function NodeTap({ at, active, color }: { at: Pt; active: boolean; color: string }) {
  return <circle cx={at[0]} cy={at[1]} r={4.5} fill={active ? tok.ok.c : PANEL} stroke={active ? tok.ok.c : color} strokeWidth={2} />;
}

const headFill = (r: HeadRow) => (r.tone === "ink" ? INK : r.tone === "muted" ? MUTE : tok[r.tone].c);

/** PairHead is a pair's header (Wide: over the gap between its cards; Tall: above Node A): the pair, its product and name, where it was read, its links to the core and why it is not OK. */
function PairHead({ h }: { h: LHead }) {
  const { p, box, rows } = h;
  return (
    <g role="group" aria-label={`${p.title}: ${p.stateWord}. ${rows.slice(1).map((r) => r.text).join(" ")}`}>
      <title>{`${p.title} (${p.product}${p.name ? ` ${p.name}` : ""}): ${p.stateWord}${p.reason ? `: ${p.reason}` : ""}. ${p.source}`}</title>
      <StatePill x={box.x + box.w} y={box.y + 1} word={p.stateWord} color={tok[p.stateTone]} />
      {rows.map((r, i) => (
        <T key={i} x={box.x} y={r.y} fill={headFill(r)} size={r.size} weight={r.weight}>
          {r.text}
        </T>
      ))}
    </g>
  );
}

/** BgpLine is one BGP session between its core node and the other pair's node: green Established, red down, grey dashed not configured or not known; the one that carries the routes now flows. */
function BgpLine({ b }: { b: LBgp }) {
  const { s, path, label } = b;
  const c = tok[s.tone].c;
  const d = pathD(path.pts);
  const [p0, p1] = [path.pts[0], path.pts[path.pts.length - 1]];
  const lines = bgpLabelLines(s);
  return (
    <g role="group" aria-label={`BGP ${s.title}: ${s.detail}${s.figures ? `, ${s.figures}` : ""}`}>
      <title>{s.tip}</title>
      {s.live && <path d={d} fill="none" stroke={c} strokeOpacity={0.22} strokeWidth={11} strokeLinejoin="round" />}
      <path d={d} fill="none" stroke={c} strokeWidth={s.up ? 3 : 2.25} strokeDasharray={s.dashed ? "6 4" : undefined} strokeLinejoin="round" />
      {s.live && <path d={d} fill="none" stroke={PANEL} strokeWidth={1.5} strokeDasharray="6 12" strokeLinejoin="round" className="ha-flow" />}
      <Dot x={p0[0]} y={p0[1]} color={c} />
      <Dot x={p1[0]} y={p1[1]} color={c} />
      <rect x={label.x} y={label.y} width={label.w} height={label.h} rx={5} fill={PG} stroke={c} strokeDasharray={s.dashed ? "4 3" : undefined} />
      <T x={label.x + 9} y={label.y + 14} fill={s.tone === "neutral" ? MUTE : INK} size={10.5} weight={700}>
        {s.title}
      </T>
      {lines.map((t, i) => (
        <T key={t} x={label.x + 9} y={label.y + 28 + i * 13} fill={i === 0 ? c : MUTE} size={10} weight={i === 0 ? 600 : 400}>
          {t}
        </T>
      ))}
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

/** ClusterSvg is the drawing itself, at the layout's size. */
function ClusterSvg({ L, v }: { L: ClusterLayout; v: ClusterView }) {
  const by = Object.fromEntries(v.pairs.map((p) => [p.kind, p])) as Record<string, ClusterPairView>;
  const nodeOf = (kind: string, id: "a" | "b") => by[kind].nodes[id === "a" ? 0 : 1];
  const attachColor = (n: ClusterNodeView) => (n.attach === "up" ? BLUE : n.attach === "down" ? tok.err.c : tok.neutral.c);
  const isActive = (p: ClusterPairView, n: ClusterNodeView) => (n.role === "active" || n.role === "single") && n.attach === "up" && !p.greyed;
  const tr = L.transit;
  const [h0, h1] = tr.path.pts;
  const wide = L.orientation === "wide";
  // The active nodes' paths to the router: along the transit from the farthest active node's tap to the router.
  const taps = L.cards.filter((c) => isActive(by[c.kind], nodeOf(c.kind, c.id))).map((c) => c.tap);
  const far = taps.length ? taps.reduce((a, b) => (wide ? (b[0] > a[0] ? b : a) : b[1] > a[1] ? b : a)) : null;
  const lx = tr.anchor === "end" ? tr.label.x + tr.label.w : tr.label.x;
  return (
    <svg viewBox={`0 0 ${L.W} ${L.H}`} width={L.W} height={L.H} className="block h-full w-full" role="img" aria-label={v.summary}>
      <title>{v.summary}</title>
      <style>{PULSE_CSS}</style>
      <RouterBox b={L.router} sub={v.transit.startsWith("L3") ? "OSPF Neighbor of Every Node" : "Every Node's Gateway"} />
      {L.cards.map(({ kind, id, box }) => (
        <NodeCard key={box.id} n={nodeOf(kind, id)} p={by[kind]} b={box} rowsN={L.rowsN} />
      ))}
      {L.cards.map(({ kind, id, port }) => port && <NodePort key={port.id} b={port} n={nodeOf(kind, id)} p={by[kind]} />)}
      {/* the transit: one straight segment from the router, along the edge every card rests on */}
      <g role="group" aria-label={`${tr.lines[0]}: ${tr.lines[1]}, from the upstream router along every node`}>
        <line x1={h0[0]} y1={h0[1]} x2={h1[0]} y2={h1[1]} stroke={BLUE} strokeWidth={4} strokeLinecap="round" />
        {far && <Flow d={`M${far[0]} ${far[1]} L${h0[0]} ${h0[1]}`} color={tok.ok.c} />}
        <Dot x={h0[0]} y={h0[1]} color={BLUE} r={4.5} />
        <T x={lx} y={tr.label.y + 13} anchor={tr.anchor} weight={700} size={13}>
          {tr.lines[0]}
        </T>
        <T x={lx} y={tr.label.y + 30} anchor={tr.anchor} size={12} fill={MUTE}>
          {tr.lines[1]}
        </T>
      </g>
      {L.cards.map((c) => {
        const n = nodeOf(c.kind, c.id);
        return <NodeTap key={`tap${c.box.id}`} at={c.tap} active={isActive(by[c.kind], n)} color={attachColor(n)} />;
      })}
      {L.heads.map((h) => (
        <PairHead key={h.box.id} h={h} />
      ))}
      {L.pairLines.map(({ kind, lines }) => (
        <PairLines key={kind} p={by[kind]} lines={lines} />
      ))}
      {/* the core's BGP sessions, a line each, node to node */}
      {L.bgp.map((b) => (
        <BgpLine key={b.id} b={b} />
      ))}
      <T x={L.footer.x} y={L.footer.y + 12} fill={MUTE} size={11.5}>
        {v.footer}
      </T>
    </svg>
  );
}

const ZOOM_MIN = 0.15;
const ZOOM_MAX = 3;
const STEP = 1.25;
const clamp = (v: number, lo: number, hi: number) => Math.min(hi, Math.max(lo, v));

function ToolButton({ label, onClick, children, disabled }: { label: string; onClick: () => void; children: ReactNode; disabled?: boolean }) {
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      onClick={onClick}
      disabled={disabled}
      className="inline-flex h-7 min-w-7 items-center justify-center gap-1 rounded-md border border-line bg-surface px-2 text-[12px] font-medium text-fg hover:bg-surface-2 disabled:opacity-40"
    >
      {children}
    </button>
  );
}

/**
 * Canvas shows a large drawing scaled to fit its panel (Fit), or at any zoom
 * (the buttons, or Ctrl and the wheel), dragged to pan when it is larger than
 * the panel; Expand opens it over the whole window (Esc closes it). A tall
 * drawing fits the panel's width, at most 100%, and pans up and down (drag,
 * or the wheel until its end, then the page scrolls on). fitKey changes go
 * back to Fit; extra sits at the toolbar's start.
 */
function Canvas({ w, h, full, onFull, tall, fitKey, extra, children }: { w: number; h: number; full: boolean; onFull: (on: boolean) => void; tall: boolean; fitKey: string; extra?: ReactNode; children: ReactNode }) {
  const ref = useRef<HTMLDivElement>(null);
  const [box, setBox] = useState({ w: 0, h: 0 });
  const [zoom, setZoom] = useState<number | null>(null);
  const [pan, setPan] = useState<{ x: number; y: number } | null>(null);
  const [dragging, setDragging] = useState(false);
  const drag = useRef<{ x: number; y: number; px: number; py: number } | null>(null);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const read = () => setBox({ w: el.clientWidth, h: el.clientHeight });
    read();
    const ro = new ResizeObserver(read);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  useEffect(() => {
    setZoom(null);
    setPan(null);
  }, [fitKey]);
  const fit = box.w > 0 ? (tall ? Math.min(1, box.w / w) : full ? Math.min(box.w / w, box.h / h) : box.w / w) : 0;
  const s = zoom ?? fit;
  const winH = typeof window === "undefined" ? 900 : window.innerHeight;
  // Inline, the panel is the fitted drawing's height (inside its 1 px border), taller when zoomed in, up to most of the window (a tall drawing: at most that, from Fit on).
  const cap = Math.max(winH * 0.8, tall ? 0 : h * fit);
  const vh = full ? box.h : Math.round(Math.max(Math.min(h * s, cap), Math.min(h * fit, cap)));
  const cw = w * s;
  const chh = h * s;
  const place = (p: { x: number; y: number } | null) => ({
    x: cw <= box.w ? (box.w - cw) / 2 : clamp(p ? p.x : (box.w - cw) / 2, box.w - cw, 0),
    y: chh <= vh ? (vh - chh) / 2 : clamp(p ? p.y : 0, vh - chh, 0),
  });
  const at = place(pan);
  const pannable = cw > box.w + 0.5 || chh > vh + 0.5;
  const zoomTo = (next: number, cx = box.w / 2, cy = vh / 2) => {
    const n = clamp(next, ZOOM_MIN, ZOOM_MAX);
    setZoom(n);
    setPan({ x: cx - ((cx - at.x) * n) / s, y: cy - ((cy - at.y) * n) / s });
  };
  const fitNow = () => {
    setZoom(null);
    setPan(null);
  };
  // Ctrl (or Cmd) and the wheel zoom at the pointer; expanded, the wheel alone pans; inline, it pans a drawing taller than the panel until its end.
  const live = useRef({ s, at, zoomTo, full, pannable, vh, chh });
  live.current = { s, at, zoomTo, full, pannable, vh, chh };
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const onWheel = (e: WheelEvent) => {
      const c = live.current;
      if (e.ctrlKey || e.metaKey) {
        e.preventDefault();
        const r = el.getBoundingClientRect();
        c.zoomTo(c.s * Math.exp(-e.deltaY * 0.0025), e.clientX - r.left, e.clientY - r.top);
      } else if (c.full && c.pannable) {
        e.preventDefault();
        setPan({ x: c.at.x - e.deltaX, y: c.at.y - e.deltaY });
      } else if (!c.full && c.chh > c.vh + 0.5 && e.deltaY) {
        const y = clamp(c.at.y - e.deltaY, c.vh - c.chh, 0);
        if (Math.abs(y - c.at.y) < 0.5) return;
        e.preventDefault();
        setPan({ x: c.at.x, y });
      }
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => el.removeEventListener("wheel", onWheel);
  }, []);
  return (
    <div className={full ? "flex min-h-0 flex-1 flex-col gap-2" : "flex flex-col gap-2"}>
      <div className="flex flex-wrap items-center justify-end gap-1.5">
        {full && <span className="mr-auto text-[14px] font-semibold text-fg">The EasyCore Cluster</span>}
        {extra}
        <span className="mr-1 text-[12px] tabular-nums text-fg-muted" aria-live="polite">
          {`Zoom: ${Math.round(s * 100)}%${zoom === null ? " (Fit)" : ""}`}
        </span>
        <ToolButton label="Zoom Out" onClick={() => zoomTo(s / STEP)} disabled={s <= ZOOM_MIN + 1e-6}>
          <ZoomOut size={14} aria-hidden />
        </ToolButton>
        <ToolButton label="Zoom In" onClick={() => zoomTo(s * STEP)} disabled={s >= ZOOM_MAX - 1e-6}>
          <ZoomIn size={14} aria-hidden />
        </ToolButton>
        <ToolButton label="Fit to the Panel" onClick={fitNow}>
          Fit
        </ToolButton>
        <ToolButton label="Actual Size (100%)" onClick={() => zoomTo(1)}>
          100%
        </ToolButton>
        <ToolButton label={full ? "Close Full Screen (Esc)" : "Expand to Full Screen"} onClick={() => onFull(!full)}>
          {full ? <Minimize2 size={14} aria-hidden /> : <Maximize2 size={14} aria-hidden />}
          {full ? "Close" : "Expand"}
        </ToolButton>
      </div>
      <div
        ref={ref}
        className={`relative overflow-hidden rounded-md border border-line bg-surface ${full ? "min-h-0 flex-1" : ""} ${pannable ? (dragging ? "cursor-grabbing select-none" : "cursor-grab") : ""}`}
        style={{ height: full ? undefined : vh ? vh + 2 : undefined, touchAction: pannable ? "none" : undefined }}
        onPointerDown={(e) => {
          if (e.button !== 0 || !pannable) return;
          drag.current = { x: e.clientX, y: e.clientY, px: at.x, py: at.y };
          e.currentTarget.setPointerCapture(e.pointerId);
          setDragging(true);
        }}
        onPointerMove={(e) => {
          const d = drag.current;
          if (d) setPan({ x: d.px + e.clientX - d.x, y: d.py + e.clientY - d.y });
        }}
        onPointerUp={() => {
          drag.current = null;
          setDragging(false);
        }}
        onPointerCancel={() => {
          drag.current = null;
          setDragging(false);
        }}
      >
        {s > 0 && (
          <div className="absolute" style={{ left: at.x, top: at.y, width: cw, height: chh }}>
            {children}
          </div>
        )}
      </div>
    </div>
  );
}

/** ZoomCanvas is Canvas inline, or over the whole window once expanded. */
function ZoomCanvas({ w, h, label, tall, fitKey, extra, children }: { w: number; h: number; label: string; tall: boolean; fitKey: string; extra?: ReactNode; children: ReactNode }) {
  const [full, setFull] = useState(false);
  useEffect(() => {
    if (!full) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setFull(false);
    };
    window.addEventListener("keydown", onKey);
    const overflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    return () => {
      window.removeEventListener("keydown", onKey);
      document.body.style.overflow = overflow;
    };
  }, [full]);
  if (!full)
    return (
      <Canvas w={w} h={h} full={false} onFull={setFull} tall={tall} fitKey={fitKey} extra={extra}>
        {children}
      </Canvas>
    );
  return (
    <>
      <div className="flex h-24 items-center justify-center rounded-md border border-dashed border-line text-[12px] text-fg-muted">
        The Cluster Diagram Is Open Full Screen: Press Esc or Close To Return
      </div>
      {createPortal(
        <div role="dialog" aria-modal="true" aria-label={label} className="fixed inset-0 z-[1000] flex flex-col bg-bg p-3">
          <Canvas w={w} h={h} full onFull={setFull} tall={tall} fitKey={fitKey} extra={extra}>
            {children}
          </Canvas>
        </div>,
        document.body,
      )}
    </>
  );
}

/** The layout's key in the browser's storage. */
const LAYOUT_KEY = "easycore.cluster.layout";

function readLayout(): Orientation {
  try {
    return typeof window !== "undefined" && window.localStorage.getItem(LAYOUT_KEY) === "tall" ? "tall" : "wide";
  } catch {
    return "wide";
  }
}

/** LayoutSwitch is the toolbar's "Layout: Wide | Tall". */
function LayoutSwitch({ value, onChange }: { value: Orientation; onChange: (o: Orientation) => void }) {
  const opts: { o: Orientation; label: string; title: string }[] = [
    { o: "wide", label: "Wide", title: "Wide: the transit left to right, the whole cluster at a glance" },
    { o: "tall", label: "Tall", title: "Tall: the transit top to bottom, read at full size" },
  ];
  return (
    <span className="mr-2 inline-flex items-center gap-1.5">
      <span className="text-[12px] text-fg-muted" aria-hidden>
        Layout:
      </span>
      <span className="inline-flex gap-0.5 rounded-md border border-line bg-surface-2 p-0.5" role="group" aria-label="Layout">
        {opts.map(({ o, label, title }) => (
          <button
            key={o}
            type="button"
            aria-pressed={value === o}
            title={title}
            onClick={() => onChange(o)}
            className={`inline-flex h-6 items-center rounded px-2.5 text-[12px] font-medium whitespace-nowrap transition-colors ${value === o ? "bg-surface text-fg shadow-xs" : "text-fg-muted hover:text-fg"}`}
          >
            {label}
          </button>
        ))}
      </span>
    </span>
  );
}

/**
 * ClusterDiagram draws the whole cluster from the cluster view (GET
 * /ha/cluster of the product serving the page, polled), live: roles, the
 * floating addresses' holder, the pairs' lines, every BGP session and the
 * glow on each new heartbeat follow every poll. here is the node the page is
 * served from.
 */
export function ClusterDiagram({ model, now, here }: { model: ClusterModel | null | undefined; now?: number; here?: ClusterHere | null }) {
  const [layout, setLayout] = useState<Orientation>(readLayout);
  const choose = (o: Orientation) => {
    setLayout(o);
    try {
      window.localStorage.setItem(LAYOUT_KEY, o);
    } catch {
      // Storage refused (private mode): the choice holds for this page only.
    }
  };
  const v = clusterView(model, now ?? Date.now(), here);
  const L = layoutCluster(v, layout);
  return (
    <figure className="w-full">
      <ZoomCanvas w={L.W} h={L.H} label="The EasyCore cluster" tall={layout === "tall"} fitKey={layout} extra={<LayoutSwitch value={layout} onChange={choose} />}>
        <ClusterSvg L={L} v={v} />
      </ZoomCanvas>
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
        <LegendItem color={BLUE} text="Transit: One Segment, Every Node Rests on It" width={4} />
        <span className="inline-flex items-center gap-1.5">
          <svg width="30" height="18" aria-hidden>
            <rect x="3" y="1" width="24" height="9" rx="2" fill={PG} stroke={BLUE} strokeWidth="1.5" />
            <rect x="9" y="10" width="12" height="7" rx="2" fill={PG} stroke={BLUE} strokeWidth="1.5" />
            <line x1="0" y1="10" x2="30" y2="10" stroke={BLUE} strokeWidth="3" />
          </svg>
          BGP Port: The Node's Tab Across the Transit, Where Its Sessions on That Side Meet It
        </span>
        <span className="inline-flex items-center gap-1.5">
          <svg width="54" height="12" aria-hidden>
            <circle cx="6" cy="6" r="4" fill={PANEL} stroke={BLUE} strokeWidth="2" />
            <circle cx="20" cy="6" r="4" fill={PANEL} stroke="var(--color-err)" strokeWidth="2" />
            <circle cx="34" cy="6" r="4" fill={PANEL} stroke="var(--color-fg-subtle)" strokeWidth="2" />
            <circle cx="48" cy="6" r="4" fill="var(--color-ok)" stroke="var(--color-ok)" strokeWidth="2" />
          </svg>
          Node on the Transit: Blue Up, Red Not Answering, Grey Not Known, Green Active
        </span>
        <LegendItem color="var(--color-ok)" text="Data Path to the Router (Flowing: From the Active Nodes)" dashed />
        <LegendItem color="var(--color-ok)" text="Pair Link Good (Glows on Each Heartbeat) and BGP Established" />
        <LegendItem color="var(--color-ok)" text="BGP Carrying the Routes Now (Flowing)" flowing />
        <LegendItem color="var(--color-err)" text="Link Bad, BGP Down or Node Down" dashed />
        <LegendItem color="var(--color-fg-subtle)" text="Not Known, Not Reported or Not Configured" dashed />
      </figcaption>
    </figure>
  );
}

function LegendItem({ color, text, dashed, flowing, width = 2.5 }: { color: string; text: string; dashed?: boolean; flowing?: boolean; width?: number }) {
  return (
    <span className="inline-flex items-center gap-1.5">
      <svg width="22" height="8" aria-hidden>
        {flowing && <line x1="0" y1="4" x2="22" y2="4" stroke={color} strokeOpacity="0.22" strokeWidth="8" />}
        <line x1="0" y1="4" x2="22" y2="4" stroke={color} strokeWidth={flowing ? 3 : width} strokeDasharray={dashed ? "5 3" : undefined} />
        {flowing && <line x1="0" y1="4" x2="22" y2="4" stroke={PANEL} strokeWidth="1.5" strokeDasharray="4 5" />}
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

