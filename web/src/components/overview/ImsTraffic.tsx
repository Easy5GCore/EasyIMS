import { api, unwrap } from "@/lib/api";
import type { components } from "@/api/schema";
import { useLiveQuery } from "@/lib/live";

export type Overview = components["schemas"]["IMSOverview"];
export type Card = components["schemas"]["OverviewCard"];

export function useImsOverview(enabled = true) {
  return useLiveQuery({
    topic: "status:ims-overview",
    queryKey: ["ims-overview"],
    queryFn: () => unwrap(api.GET("/ims/overview")),
    refetchInterval: 5000,
    enabled,
  });
}

export function windowText(seconds: number) {
  return seconds % 3600 === 0
    ? `${seconds / 3600} h`
    : `${Math.round(seconds / 60)} min`;
}

/** Sparkline of a card's trend over the overview window. Levels are a line
 * over a soft area; counts are bars, one per step. */
export function Sparkline({
  card,
  from,
  to,
  className = "h-8",
}: {
  card: Card;
  from: number;
  to: number;
  className?: string;
}) {
  const W = 120;
  const H = 28;
  const pts = card.trend;
  const max = Math.max(1, ...pts.map((p) => p.v));
  const x = (t: number) => ((t - from) / Math.max(1, to - from)) * W;
  const y = (v: number) => H - 2 - (v / max) * (H - 4);
  const peak = Math.max(0, ...pts.map((p) => p.v));
  const label =
    card.trend_kind === "count"
      ? `Errors per ${Math.round(card.trend_step / 60)} minutes over the last ${windowText(to - from)}: at most ${peak}`
      : `Over the last ${windowText(to - from)}: between ${Math.min(...pts.map((p) => p.v))} and ${peak}`;

  if (card.trend_kind === "count") {
    const step = Math.max(1, card.trend_step);
    const bw = Math.max(2, (step / Math.max(1, to - from)) * W - 2);
    return (
      <svg
        viewBox={`0 0 ${W} ${H}`}
        preserveAspectRatio="none"
        className={`${className} w-full`}
        role="img"
        aria-label={label}
      >
        <title>{label}</title>
        <line
          x1={0}
          x2={W}
          y1={H - 0.5}
          y2={H - 0.5}
          className="stroke-line"
          strokeWidth={1}
          vectorEffect="non-scaling-stroke"
        />
        {pts.map((p) =>
          p.v > 0 ? (
            <rect
              key={p.t}
              x={x(p.t) - bw}
              y={y(p.v)}
              width={bw}
              height={H - y(p.v)}
              rx={1}
              className="fill-err/80"
            />
          ) : null,
        )}
      </svg>
    );
  }
  const line = pts
    .map((p, i) => `${i ? "L" : "M"}${x(p.t).toFixed(1)},${y(p.v).toFixed(1)}`)
    .join(" ");
  const first = pts[0];
  const last = pts[pts.length - 1];
  const area = `${line} L${x(last.t).toFixed(1)},${H} L${x(first.t).toFixed(1)},${H} Z`;
  return (
    <svg
      viewBox={`0 0 ${W} ${H}`}
      preserveAspectRatio="none"
      className={`${className} w-full`}
      role="img"
      aria-label={label}
    >
      <title>{label}</title>
      <line
        x1={0}
        x2={W}
        y1={H - 0.5}
        y2={H - 0.5}
        className="stroke-line"
        strokeWidth={1}
        vectorEffect="non-scaling-stroke"
      />
      <path d={area} className="fill-accent/10" />
      <path
        d={line}
        fill="none"
        className="stroke-accent"
        strokeWidth={1.5}
        strokeLinejoin="round"
        vectorEffect="non-scaling-stroke"
      />
    </svg>
  );
}
