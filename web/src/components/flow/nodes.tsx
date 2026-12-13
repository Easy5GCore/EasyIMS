// Node and edge renderers for the routing-flow canvas.
import { memo } from "react";
import { BaseEdge, EdgeLabelRenderer, Handle, Position, type Edge, type EdgeProps, type Node, type NodeProps } from "@xyflow/react";
import {
  AlarmClock,
  AppWindow,
  AudioLines,
  BellRing,
  Box,
  CircleAlert,
  CircleStop,
  CornerDownRight,
  Database,
  EyeOff,
  Flag,
  Globe,
  ListChecks,
  MessageSquareReply,
  Network,
  Phone,
  Power,
  Repeat,
  Route,
  Send,
  ShieldCheck,
  Split,
  Waypoints,
  Webhook,
  Zap,
  type LucideIcon,
} from "lucide-react";
import { cn } from "@/lib/utils";
import type { Tone } from "@/lib/kamflow/cfg";

export type VKind =
  | "entry"
  | "route"
  | "missing"
  | "start"
  | "end"
  | "decision"
  | "switch"
  | "loop"
  | "action"
  | "io"
  | "call"
  | "arm"
  | "async"
  | "reply"
  | "relay"
  | "exit"
  | "inactive"
  | "unparsed";

export type FollowMark = "path" | "maybe" | "off";

export type VData = {
  kind: VKind;
  tone: Tone;
  icon: string;
  kicker: string;
  title: string;
  sub?: string;
  items?: { text: string; log?: boolean }[];
  more?: number;
  badges?: { text: string; tone?: Tone; title?: string }[];
  dir: "TB" | "LR";
  /** First-frame size estimate; the canvas measures the real one. */
  width: number;
  height: number;
  /** Width limits: the node grows with its text up to maxW, then wraps. */
  minW: number;
  maxW: number;
  /** Side length its ports need (height across LR layers, width across TB ones). */
  minCross?: number;
  selected?: boolean;
  hot?: boolean;
  follow?: FollowMark;
  decided?: string;
  match?: boolean;
  dim?: boolean;
  inactive?: boolean;
  external?: boolean;
  orphan?: boolean;
};

export type EData = {
  kind: string;
  label?: string;
  /** The corners ELK routed the edge through (lib/flowlayout/elk.ts) and its label's centre. */
  points?: [number, number][];
  labelAt?: [number, number];
  tone?: Tone;
  dash?: "dash" | "dot";
  follow?: FollowMark;
  hot?: boolean;
  inactive?: boolean;
  count?: number;
};

export type VNode = Node<VData, "flow">;

export type VEdge = Edge<EData, "flow">;

export const ICONS: Record<string, LucideIcon> = {
  sip: Phone,
  reply: MessageSquareReply,
  timer: AlarmClock,
  http: Globe,
  startup: Power,
  event: Zap,
  rpc: Webhook,
  route: Route,
  missing: CircleAlert,
  start: Flag,
  end: CircleStop,
  decision: Split,
  switch: Split,
  loop: Repeat,
  action: ListChecks,
  call: CornerDownRight,
  arm: BellRing,
  relay: Send,
  exit: CircleStop,
  inactive: EyeOff,
  unparsed: CircleAlert,
  diameter: Network,
  rtp: AudioLines,
  ipsec: ShieldCheck,
  sql: Database,
  isc: AppWindow,
  io: Waypoints,
  box: Box,
};

/** ioIcon picks an icon for an external-I/O label. */
export function ioIcon(io?: string) {
  if (!io) return "io";
  if (/Diameter/.test(io)) return "diameter";
  if (/rtpengine/.test(io)) return "rtp";
  if (/IPsec/.test(io)) return "ipsec";
  if (/HTTP/.test(io)) return "http";
  if (/SQL/.test(io)) return "sql";
  if (/ISC/.test(io)) return "isc";
  if (/SIP/.test(io)) return "relay";
  return "io";
}

const toneVar = (t: Tone) => (t === "neutral" ? "var(--color-fg-subtle)" : `var(--color-${t})`);
const toneSoft = (t: Tone) => (t === "neutral" ? "var(--color-surface-2)" : `var(--color-${t}-soft)`);

const PILL: VKind[] = ["entry", "exit", "end", "reply", "relay"];

function FlowNodeImpl({ data }: NodeProps<VNode>) {
  const Icon = ICONS[data.icon] ?? Box;
  const pill = PILL.includes(data.kind);
  const tone = data.tone;
  const decision = data.kind === "decision" || data.kind === "switch" || data.kind === "loop";
  const style = {
    minWidth: Math.max(data.minW, data.dir === "TB" ? (data.minCross ?? 0) : 0),
    maxWidth: Math.max(data.maxW, data.dir === "TB" ? (data.minCross ?? 0) : 0),
    minHeight: data.dir === "LR" ? data.minCross : undefined,
    "--fx-tone": toneVar(tone),
    "--fx-soft": toneSoft(tone),
  } as React.CSSProperties;
  const tgt = data.dir === "TB" ? Position.Top : Position.Left;
  const src = data.dir === "TB" ? Position.Bottom : Position.Right;
  return (
    <div
      style={style}
      className={cn(
        "fx-node group relative flex w-max overflow-hidden border bg-surface text-left transition-[opacity,box-shadow,border-color] duration-200",
        pill ? "min-h-10 items-center rounded-full px-3 py-1.5" : "rounded-xl",
        decision && "fx-decision",
        data.inactive && "fx-inactive",
        data.selected && "fx-selected",
        data.hot && "fx-hot",
        data.follow === "path" && "fx-follow-path",
        data.follow === "maybe" && "fx-follow-maybe",
        data.follow === "off" && "fx-follow-off",
        data.dim && "fx-dim",
        data.match && "fx-match",
        data.external && "fx-external",
      )}
      title={data.sub}
    >
      <Handle type="target" position={tgt} className="fx-handle" isConnectable={false} />
      {!pill && <span className="fx-bar absolute inset-y-0 left-0 w-[3px]" />}
      <div className={cn("flex min-w-0 flex-1 gap-2.5", pill ? "items-center" : "items-start py-2 pl-3.5 pr-2.5")}>
        <span className={cn("fx-icon grid shrink-0 place-items-center", pill ? "size-6 rounded-full" : "mt-0.5 size-7 rounded-lg")}>
          <Icon className={pill ? "size-3.5" : "size-4"} strokeWidth={2} />
        </span>
        <div className="min-w-0 flex-1">
          {!pill && (
            <div className="flex items-center gap-1.5">
              <span className="fx-kicker min-w-0 text-[10px] font-semibold uppercase tracking-[0.06em] [overflow-wrap:anywhere]">{data.kicker}</span>
              {data.decided && <span className="fx-decided ml-auto shrink-0 rounded px-1 text-[10px] font-semibold">{data.decided}</span>}
            </div>
          )}
          {data.title && <div className="text-[12.5px] font-medium leading-[17px] text-fg [overflow-wrap:anywhere]">{data.title}</div>}
          {data.items ? (
            <ul className="mt-1 space-y-px">
              {data.items.map((it, i) => (
                <li key={i} className={cn("mono text-[11px] leading-4 [overflow-wrap:anywhere]", it.log ? "text-fg-subtle/70" : "text-fg-muted")}>
                  {it.text}
                </li>
              ))}
              {!!data.more && <li className="text-[11px] leading-4 text-fg-subtle">+{data.more} more</li>}
            </ul>
          ) : (
            data.sub && !pill && <div className="mono mt-0.5 text-[11px] leading-4 text-fg-subtle [overflow-wrap:anywhere]">{data.sub}</div>
          )}
          {!!data.badges?.length && (
            <div className="mt-1 flex flex-wrap gap-1">
              {data.badges.map((b, i) => (
                <span key={i} title={b.title} className="fx-badge rounded px-1.5 text-[10px] font-medium leading-4" data-tone={b.tone ?? "neutral"}>
                  {b.text}
                </span>
              ))}
            </div>
          )}
        </div>
      </div>
      <Handle type="source" position={src} className="fx-handle" isConnectable={false} />
    </div>
  );
}

export const FlowNode = memo(FlowNodeImpl);


/** roundedPath draws the routed corners as an orthogonal line with rounded turns. */
export function roundedPath(pts: [number, number][], r = 8): string {
  if (pts.length < 2) return "";
  let d = `M ${pts[0][0]} ${pts[0][1]}`;
  for (let i = 1; i < pts.length - 1; i++) {
    const [x0, y0] = pts[i - 1];
    const [x1, y1] = pts[i];
    const [x2, y2] = pts[i + 1];
    const l1 = Math.hypot(x1 - x0, y1 - y0);
    const l2 = Math.hypot(x2 - x1, y2 - y1);
    const k = Math.min(r, l1 / 2, l2 / 2);
    if (k < 0.5) {
      d += ` L ${x1} ${y1}`;
      continue;
    }
    d += ` L ${x1 - ((x1 - x0) / l1) * k} ${y1 - ((y1 - y0) / l1) * k} Q ${x1} ${y1} ${x1 + ((x2 - x1) / l2) * k} ${y1 + ((y2 - y1) / l2) * k}`;
  }
  const [xe, ye] = pts[pts.length - 1];
  return `${d} L ${xe} ${ye}`;
}

function FlowEdgeImpl({ id, data }: EdgeProps<VEdge>) {
  // Drawn along the layout's route; nothing until the layout has run.
  if (!data?.points || data.points.length < 2) return null;
  const path = roundedPath(data.points);
  const [lx, ly] = data.labelAt ?? data.points[Math.floor(data.points.length / 2)];
  const d = data;
  const tone = d.tone ?? "neutral";
  const cls = cn(
    "fx-edge",
    d.dash === "dash" && "fx-dash",
    d.dash === "dot" && "fx-dot",
    d.inactive && "fx-edge-inactive",
    d.hot && "fx-edge-hot",
    d.follow === "path" && "fx-edge-path",
    d.follow === "maybe" && "fx-edge-maybe",
    d.follow === "off" && "fx-edge-off",
  );
  const marker = d.follow === "path" || d.hot ? "url(#fx-arrow-accent)" : d.follow === "off" || d.inactive ? "url(#fx-arrow-faint)" : `url(#fx-arrow-${tone})`;
  return (
    <>
      <BaseEdge id={id} path={path} className={cls} markerEnd={marker} style={{ ["--fx-tone" as string]: toneVar(tone) }} />
      {d.label && (
        <EdgeLabelRenderer>
          <div
            className={cn("fx-edge-label nodrag nopan pointer-events-none absolute rounded-full border px-1.5 text-[10.5px] font-medium leading-4 whitespace-nowrap", d.follow === "off" && "opacity-30", d.hot && "fx-edge-label-hot")}
            data-tone={tone}
            style={{ transform: `translate(-50%, -50%) translate(${lx}px, ${ly}px)` }}
          >
            {d.label}
            {d.count && d.count > 1 ? ` ×${d.count}` : ""}
          </div>
        </EdgeLabelRenderer>
      )}
    </>
  );
}

export const FlowEdge = memo(FlowEdgeImpl);

const MARKER_TONES: Tone[] = ["neutral", "info", "accent", "warn", "violet", "err", "ok", "pink"];

/** Markers: one arrowhead per tone, coloured through the theme variables. */
export function Markers() {
  const m = (id: string, color: string) => (
    <marker key={id} id={id} viewBox="0 0 10 10" refX="8.5" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse">
      <path d="M 0 0 L 10 5 L 0 10 z" style={{ fill: color }} />
    </marker>
  );
  return (
    <svg className="pointer-events-none absolute size-0" aria-hidden>
      <defs>
        {MARKER_TONES.map((t) => m(`fx-arrow-${t}`, t === "neutral" ? "var(--color-line-strong)" : `var(--color-${t})`))}
        {m("fx-arrow-faint", "var(--color-line)")}
      </defs>
    </svg>
  );
}
