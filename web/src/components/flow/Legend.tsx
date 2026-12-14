// What the colours, shapes and lines of the routing flow mean.
import { X } from "lucide-react";

const swatch = (tone: string) => ({
  borderColor: tone === "neutral" ? "var(--color-line-strong)" : `var(--color-${tone})`,
  background: tone === "neutral" ? "var(--color-surface-2)" : `var(--color-${tone}-soft)`,
});

function Item({ tone, label, dashed, pill }: { tone: string; label: string; dashed?: boolean; pill?: boolean }) {
  return (
    <li className="flex items-center gap-1.5 whitespace-nowrap">
      <span className={pill ? "h-3 w-5 rounded-full border" : "h-3 w-5 rounded-[4px] border"} style={{ ...swatch(tone), borderStyle: dashed ? "dashed" : "solid" }} />
      <span>{label}</span>
    </li>
  );
}

function Line({ label, dash, tone = "neutral", width = 1.5 }: { label: string; dash?: string; tone?: string; width?: number }) {
  const color = tone === "neutral" ? "var(--color-line-strong)" : `var(--color-${tone})`;
  return (
    <li className="flex items-center gap-1.5 whitespace-nowrap">
      <svg width="20" height="8" aria-hidden>
        <line x1="0" y1="4" x2="20" y2="4" style={{ stroke: color }} strokeWidth={width} strokeDasharray={dash} strokeLinecap="round" />
      </svg>
      <span>{label}</span>
    </li>
  );
}

// A strip under the canvas, not a panel over it: it can't cover the flow at
// any window size, zoom or pan. Its items wrap onto more lines when narrow.
export function Legend({ mode, follow, onClose }: { mode: "overview" | "route"; follow: boolean; onClose: () => void }) {
  return (
    <div role="region" aria-label="Legend" className="flex max-h-[40%] shrink-0 items-start gap-3 overflow-y-auto border-t border-line bg-surface px-3 py-1.5 text-[11.5px] text-fg-muted">
      <span className="pt-px text-[10.5px] font-semibold uppercase tracking-[0.07em] text-fg-subtle">Legend</span>
      <div className="flex min-w-0 flex-1 flex-wrap gap-x-5 gap-y-1">
      <ul className="flex flex-wrap gap-x-3.5 gap-y-1">
        {mode === "overview" ? (
          <>
            <Item tone="info" pill label="Entry: SIP in, HTTP in" />
            <Item tone="violet" pill label="Entry: timer, startup, event" />
            <Item tone="info" label="request_route" />
            <Item tone="accent" label="Route (called with route())" />
            <Item tone="warn" label="Failure / reply / branch route" />
            <Item tone="violet" label="Event route" />
            <Item tone="neutral" dashed label="Inactive or in another file" />
          </>
        ) : (
          <>
            <Item tone="neutral" label="Decision (yes / no)" />
            <Item tone="neutral" label="Steps (grouped calls)" />
            <Item tone="accent" label="Call to another route" />
            <Item tone="pink" label="External I/O: Diameter, HTTP, rtpengine, IPsec" />
            <Item tone="warn" label="Arms a reply / failure handler" />
            <Item tone="ok" pill label="Relay, or 2xx reply" />
            <Item tone="err" pill label="Error reply (3xx–6xx)" />
            <Item tone="neutral" pill label="Exit, drop, return" />
            <Item tone="neutral" dashed label="Inactive #!ifdef branch" />
          </>
        )}
      </ul>
      <ul className="flex flex-wrap gap-x-3.5 gap-y-1">
        {mode === "overview" ? (
          <>
            <Line label="route() call" />
            <Line label="on reply / on failure" tone="warn" dash="6 5" />
            <Line label="resumes after an async reply" tone="pink" dash="2 4" />
          </>
        ) : (
          <>
            <Line label="yes branch" tone="ok" />
            <Line label="no branch / next step" />
            <Line label="loop back / inactive" dash="6 5" />
          </>
        )}
        {follow && (
          <>
            <Line label="likely path" tone="accent" width={2.75} />
            <Line label="possible (can't be decided)" tone="accent" dash="5 5" />
          </>
        )}
      </ul>
      </div>
      <button onClick={onClose} className="rounded p-0.5 text-fg-subtle hover:bg-surface-3 hover:text-fg" aria-label="Hide legend" title="Hide legend">
        <X className="size-3" />
      </button>
    </div>
  );
}
