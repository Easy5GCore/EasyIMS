import * as React from "react";
import type { Schemas } from "@/lib/api";
import { cn } from "@/lib/utils";
import { Empty } from "@/components/ui";
import {
  diameterStyle,
  n5Style,
  families,
  messageLook,
  statusClasses,
  type Family,
  type StatusClass,
} from "@/lib/explain/colors";
import type { Roles } from "@/lib/explain/roles";
import { participantEx } from "./explainers";
import { useExplain } from "./Explain";
import { isAccess, serviceLabel, type Access } from "@/lib/access";

type Flow = Schemas["TraceFlow"];

// Lanes stretch to fill the card; below MIN_COL_W per lane the ladder
// scrolls sideways instead of squeezing further.
const MIN_COL_W = 112;
const ROW_H = 30;
const HEAD_H = 58;
// A UE's access pill (VoNR, VoLTE, VoWiFi) under its column's box.
const ACC_H = 18;

// Tinted full border with the soft fill, as the access badges.
const accessPill: Record<Access, { box: string; text: string }> = {
  lte: { box: "fill-info-soft stroke-info/50", text: "fill-info" },
  nr: { box: "fill-accent-soft stroke-accent/50", text: "fill-accent" },
  wifi: { box: "fill-neutral-soft stroke-fg-subtle/70", text: "fill-fg-muted" },
};
const TIME_W = 78;
const TAG_W = 44;
const CHAR_W = 6.4;

function clip(s: string, n: number) {
  if (n < 4) return "";
  return s.length > n ? s.slice(0, n - 1) + "…" : s;
}

export function Ladder({
  flow,
  roles,
  selected,
  onSelect,
}: {
  flow: Flow;
  roles: Roles;
  selected: number | null;
  onSelect: (id: number) => void;
}) {
  const parts = flow.participants;
  const msgs = flow.messages;
  const show = useExplain();
  const box = React.useRef<HTMLDivElement>(null);
  const [avail, setAvail] = React.useState(0);
  React.useEffect(() => {
    const el = box.current;
    if (!el) return;
    const ro = new ResizeObserver(([e]) => setAvail(e.contentRect.width));
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  const n = Math.max(parts.length, 1);
  const colW = avail
    ? Math.max(MIN_COL_W, Math.floor((avail - TIME_W - TAG_W) / n))
    : 150;
  const width = TIME_W + TAG_W + n * colW;
  const accOf = (p: (typeof parts)[number]) =>
    p.role === "UE" ? (p.access ?? []).filter(isAccess) : [];
  const headH = HEAD_H + (parts.some((p) => accOf(p).length) ? ACC_H : 0);
  const height = headH + msgs.length * ROW_H + 12;
  const x = (i: number) => TIME_W + TAG_W + i * colW + colW / 2;
  const t0 = msgs.length ? new Date(msgs[0].ts).getTime() : 0;
  const rowRefs = React.useRef<(SVGGElement | null)[]>([]);

  const move = (d: number) => {
    if (!msgs.length) return;
    const i = msgs.findIndex((m) => m.id === selected);
    const j = Math.min(msgs.length - 1, Math.max(0, i < 0 ? 0 : i + d));
    onSelect(msgs[j].id);
    rowRefs.current[j]?.scrollIntoView({ block: "nearest" });
  };

  return (
    <div>
      <Legend flow={flow} />
      <div
        ref={box}
        className="overflow-x-auto outline-none focus-visible:ring-2 focus-visible:ring-accent/50"
        tabIndex={0}
        aria-label="Message ladder. Up and down arrows select the previous or next message."
        onKeyDown={(e) => {
          if (e.key === "ArrowDown" || e.key === "j") move(1);
          else if (e.key === "ArrowUp" || e.key === "k") move(-1);
          else if (e.key === "Home") move(-msgs.length);
          else if (e.key === "End") move(msgs.length);
          else return;
          e.preventDefault();
        }}
      >
        {msgs.length === 0 ? (
          <Empty title="No messages" />
        ) : (
          <svg
            width={width}
            height={height}
            className="block text-[11px]"
            role="group"
            aria-label={`${msgs.length} messages between ${parts.length} participants`}
          >
            <defs>
              <marker
                id="ladder-arrow"
                viewBox="0 0 10 10"
                refX="9"
                refY="5"
                markerWidth="7"
                markerHeight="7"
                orient="auto-start-reverse"
              >
                <path d="M0,0 L10,5 L0,10 z" fill="context-stroke" />
              </marker>
            </defs>
            {parts.map((p, i) => {
              const label = roles.columnLabel(i);
              const sub = roles.columnSub(i);
              const dir = p.direction;
              const s = p.subscriber;
              const acc = accOf(p);
              const earlier = p.access_from === "earlier";
              const accText = acc.map((a) => serviceLabel[a]).join("+");
              const tip = [
                roles.ueText(i) +
                  (dir
                    ? ` · ${dir === "MO" ? "originating (MO)" : "terminating (MT)"}`
                    : ""),
                acc.length > 0 &&
                  `Access ${acc.map((a) => serviceLabel[a]).join(", ")}, ${earlier ? "said earlier (its REGISTER)" : "said in this dialog"}`,
                s?.imsi && `IMSI ${s.imsi}`,
                s?.msisdn && `MSISDN +${s.msisdn}`,
                s?.impu && `IMPU ${s.impu}`,
                s &&
                  !s.known &&
                  "Not found in the HSS: identity from the messages",
                ...p.addrs,
              ].filter(Boolean);
              const room = Math.floor((colW - 20) / CHAR_W) - (dir ? 4 : 0);
              return (
                <g
                  key={p.key}
                  className="cursor-pointer"
                  onClick={(e) =>
                    show(
                      e.currentTarget as unknown as HTMLElement,
                      participantEx(roles, i),
                    )
                  }
                >
                  <title>{tip.join("\n")}</title>
                  <rect
                    x={x(i) - colW / 2 + 8}
                    y={6}
                    width={colW - 16}
                    height={40}
                    rx={5}
                    className={cn(
                      "stroke-line hover:stroke-accent",
                      p.role === "UE" ? "fill-accent-soft" : "fill-surface-2",
                    )}
                  />
                  <text
                    x={x(i)}
                    y={sub ? 22 : 30}
                    textAnchor="middle"
                    className="pointer-events-none fill-fg font-semibold"
                  >
                    {clip(label, room)}
                    {dir && (
                      <tspan
                        dx={5}
                        className={dir === "MO" ? "fill-accent" : "fill-ok"}
                      >
                        {dir}
                      </tspan>
                    )}
                  </text>
                  {sub && (
                    <text
                      x={x(i)}
                      y={37}
                      textAnchor="middle"
                      className="mono pointer-events-none fill-fg-subtle text-[10.5px]"
                    >
                      {clip(sub, Math.floor((colW - 20) / 6))}
                    </text>
                  )}
                  {acc.length > 0 && (
                    <g
                      className="pointer-events-none"
                      data-access={acc.join(",")}
                      data-access-from={p.access_from}
                    >
                      <rect
                        x={
                          x(i) -
                          Math.min(colW - 20, accText.length * 6 + 16) / 2
                        }
                        y={HEAD_H - 8}
                        width={Math.min(colW - 20, accText.length * 6 + 16)}
                        height={ACC_H - 3}
                        rx={7.5}
                        strokeDasharray={earlier ? "3 2" : undefined}
                        className={accessPill[acc[0]].box}
                      />
                      <text
                        x={x(i)}
                        y={HEAD_H + 3.5}
                        textAnchor="middle"
                        className={cn(
                          "text-[10.5px] font-semibold",
                          accessPill[acc[0]].text,
                        )}
                      >
                        {clip(accText, Math.floor((colW - 28) / 6))}
                      </text>
                    </g>
                  )}
                  <line
                    x1={x(i)}
                    x2={x(i)}
                    y1={acc.length > 0 ? HEAD_H + ACC_H - 11 : HEAD_H - 10}
                    y2={height}
                    className="stroke-line"
                    strokeDasharray="3 3"
                  />
                </g>
              );
            })}
            {msgs.map((m, r) => {
              const y = headH + r * ROW_H + ROW_H / 2 + 4;
              const x1 = x(m.from);
              const x2 = x(m.to);
              const self = m.from === m.to;
              const mid = self ? x1 + 34 : (x1 + x2) / 2;
              const sel = selected === m.id;
              const look = messageLook(m);
              const dt = (new Date(m.ts).getTime() - t0) / 1000;
              const span = self ? colW - 40 : Math.abs(x2 - x1) - 14;
              const who = `${roles.who(m.src, m.proto)?.text ?? m.src} → ${roles.who(m.dst, m.proto)?.text ?? m.dst}`;
              return (
                <g
                  key={m.id + "-" + r}
                  ref={(el) => {
                    rowRefs.current[r] = el;
                  }}
                  onClick={() => onSelect(m.id)}
                  className={cn("cursor-pointer", look.text)}
                  aria-label={`${m.label}, ${look.label}, ${who}`}
                >
                  <title>
                    {`${m.label} (${look.label})\n${who}\n${m.transport.toUpperCase()}, ${m.source}${m.node ? " " + m.node : ""}`}
                  </title>
                  <rect
                    x={0}
                    y={y - ROW_H / 2 - 4}
                    width={width}
                    height={ROW_H}
                    className={
                      sel
                        ? "fill-accent-soft"
                        : look.severity === "error"
                          ? "fill-err-soft/60 hover:fill-err-soft"
                          : "fill-transparent hover:fill-surface-2"
                    }
                  />
                  {sel && (
                    <rect
                      x={0}
                      y={y - ROW_H / 2 - 4}
                      width={3}
                      height={ROW_H}
                      className="fill-accent"
                    />
                  )}
                  <text x={8} y={y + 3} className="mono fill-fg-subtle">
                    +{dt.toFixed(3)}s
                  </text>
                  <text
                    x={TIME_W + TAG_W / 2}
                    y={y + 3}
                    textAnchor="middle"
                    fill="currentColor"
                    className="mono text-[9.5px] font-bold"
                  >
                    {look.tag}
                  </text>
                  {self ? (
                    <path
                      d={`M${x1},${y - 6} h28 v12 h-28`}
                      fill="none"
                      stroke="currentColor"
                      strokeWidth={sel ? 2.2 : 1.4}
                      strokeDasharray={look.dashed ? "5 3" : undefined}
                      markerEnd="url(#ladder-arrow)"
                    />
                  ) : (
                    <line
                      x1={x1}
                      x2={x2}
                      y1={y}
                      y2={y}
                      stroke="currentColor"
                      strokeWidth={
                        sel ? 2.2 : look.severity === "muted" ? 1 : 1.4
                      }
                      strokeDasharray={
                        look.dashed ? (m.related ? "2 3" : "5 3") : undefined
                      }
                      markerEnd="url(#ladder-arrow)"
                    />
                  )}
                  <text
                    x={self ? x1 + 34 : mid}
                    y={y - 5}
                    textAnchor={self ? "start" : "middle"}
                    fill="currentColor"
                    className={look.weight}
                  >
                    {clip(m.label, Math.floor(span / CHAR_W))}
                  </text>
                </g>
              );
            })}
          </svg>
        )}
      </div>
    </div>
  );
}

/** What the colors and tags mean, for the families present in the flow. */
function Legend({ flow }: { flow: Flow }) {
  const fams = new Set<Family>();
  const classes = new Set<StatusClass>();
  let dia = false;
  let n5 = false;
  for (const m of flow.messages) {
    if (m.proto === "diameter") dia = true;
    else if (m.proto === "n5") n5 = true;
    else if (m.is_request) {
      const t = messageLook(m).tag;
      const f = (Object.keys(families) as Family[]).find(
        (k) => families[k].tag === t,
      );
      if (f) fams.add(f);
    } else {
      const t = messageLook(m).tag;
      const c = (Object.keys(statusClasses) as StatusClass[]).find(
        (k) => statusClasses[k].tag === t,
      );
      if (c) classes.add(c);
    }
  }
  const chip = (tag: string, label: string, text: string, key: string) => (
    <span
      key={key}
      className="inline-flex items-center gap-1 whitespace-nowrap"
    >
      <span className={cn("mono text-[10px] font-bold", text)}>{tag}</span>
      <span className="text-fg-muted">{label}</span>
    </span>
  );
  return (
    <div className="flex flex-wrap items-center gap-x-3.5 gap-y-1 border-b border-line px-3 py-1.5 text-[11px]">
      {fams.size > 0 && (
        <span className="font-medium text-fg-subtle">Requests</span>
      )}
      {[...fams].map((f) =>
        chip(families[f].tag, families[f].label, families[f].text, f),
      )}
      {classes.size > 0 && (
        <span className="font-medium text-fg-subtle">Responses</span>
      )}
      {(Object.keys(statusClasses) as StatusClass[])
        .filter((c) => classes.has(c))
        .map((c) =>
          chip(
            statusClasses[c].tag,
            statusClasses[c].label,
            statusClasses[c].text,
            c,
          ),
        )}
      {dia && (
        <span className="inline-flex items-center gap-1 whitespace-nowrap">
          <svg width="22" height="6" aria-hidden className={diameterStyle.text}>
            <line
              x1="0"
              x2="22"
              y1="3"
              y2="3"
              stroke="currentColor"
              strokeDasharray="5 3"
            />
          </svg>
          <span className="text-fg-muted">
            Diameter (dashed; dotted when related by user and time)
          </span>
        </span>
      )}
      {n5 && (
        <span className="inline-flex items-center gap-1 whitespace-nowrap">
          <svg width="22" height="6" aria-hidden className={n5Style.text}>
            <line
              x1="0"
              x2="22"
              y1="3"
              y2="3"
              stroke="currentColor"
              strokeDasharray="5 3"
            />
          </svg>
          <span className="mono text-[10px] font-bold text-info">
            {n5Style.tag}
          </span>
          <span className="text-fg-muted">
            HTTP/2 to the PCF via the SCP, as the P-CSCF reported it
          </span>
        </span>
      )}
    </div>
  );
}
