// Node and edge renderers for the routing-flow canvas.
import { memo } from "react";
import { BaseEdge, EdgeLabelRenderer, Handle, Position, getSmoothStepPath, type Edge, type EdgeProps, type Node, type NodeProps } from "@xyflow/react";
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
  width: number;
  height: number;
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
    width: data.width,
    height: data.height,
    "--fx-tone": toneVar(tone),
    "--fx-soft": toneSoft(tone),
  } as React.CSSProperties;
  const tgt = data.dir === "TB" ? Position.Top : Position.Left;
  const src = data.dir === "TB" ? Position.Bottom : Position.Right;
  return (
    <div
      style={style}
      className={cn(
        "fx-node group relative flex overflow-hidden border bg-surface text-left transition-[opacity,box-shadow,border-color] duration-200",
        pill ? "items-center rounded-full px-3" : "rounded-xl",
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
              <span className="fx-kicker truncate text-[10px] font-semibold uppercase tracking-[0.06em]">{data.kicker}</span>
              {data.decided && <span className="fx-decided ml-auto shrink-0 rounded px-1 text-[10px] font-semibold">{data.decided}</span>}
            </div>
          )}
          {data.title && <div className={cn("text-[12.5px] font-medium leading-[17px] text-fg", pill ? "truncate" : "line-clamp-2")}>{data.title}</div>}
          {data.items ? (
            <ul className="mt-1 space-y-px">
              {data.items.map((it, i) => (
                <li key={i} className={cn("mono truncate text-[11px] leading-4", it.log ? "text-fg-subtle/70" : "text-fg-muted")}>
                  {it.text}
                </li>
              ))}
              {!!data.more && <li className="text-[11px] leading-4 text-fg-subtle">+{data.more} more</li>}
            </ul>
          ) : (
            data.sub && !pill && <div className="mono mt-0.5 truncate text-[11px] leading-4 text-fg-subtle">{data.sub}</div>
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


function FlowEdgeImpl({ id, sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, data }: EdgeProps<VEdge>) {
  const [path, lx, ly] = getSmoothStepPath({ sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, borderRadius: 14, offset: 16 });
  const d = data ?? { kind: "flow" };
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
            className={cn("fx-edge-label nodrag nopan pointer-events-none absolute rounded-full border px-1.5 text-[10.5px] font-medium leading-4", d.follow === "off" && "opacity-30")}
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
