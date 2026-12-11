import * as React from "react";
import { GripVertical } from "lucide-react";
import { cn } from "@/lib/utils";

const XL = "(min-width: 1280px)";

function useWide() {
  const [wide, setWide] = React.useState(
    () => typeof window !== "undefined" && window.matchMedia(XL).matches,
  );
  React.useEffect(() => {
    const mq = window.matchMedia(XL);
    const on = () => setWide(mq.matches);
    mq.addEventListener("change", on);
    return () => mq.removeEventListener("change", on);
  }, []);
  return wide;
}

/**
 * Two panes with one draggable divider: dragging (or the arrow keys on the
 * focused divider) resizes both. The split is a fraction of the width,
 * saved in localStorage. Below the xl breakpoint the panes stack.
 * The right pane sticks to the top of the scroll area and scrolls on its
 * own when it is taller than the viewport.
 */
export function SplitPane({
  left,
  right,
  storageKey,
  initial = 0.62,
  minLeft = 360,
  minRight = 340,
}: {
  left: React.ReactNode;
  right: React.ReactNode;
  storageKey: string;
  initial?: number;
  minLeft?: number;
  minRight?: number;
}) {
  const wide = useWide();
  const box = React.useRef<HTMLDivElement>(null);
  const [frac, setFrac] = React.useState(() => {
    const v = Number(localStorage.getItem(storageKey));
    return v > 0.1 && v < 0.9 ? v : initial;
  });
  const [dragging, setDragging] = React.useState(false);

  const clamp = React.useCallback(
    (f: number) => {
      const w = box.current?.clientWidth ?? 0;
      if (!w) return Math.min(0.85, Math.max(0.15, f));
      const lo = minLeft / w;
      const hi = 1 - minRight / w;
      return lo > hi ? 0.5 : Math.min(hi, Math.max(lo, f));
    },
    [minLeft, minRight],
  );

  React.useEffect(() => {
    localStorage.setItem(storageKey, frac.toFixed(3));
  }, [frac, storageKey]);

  const fromPointer = (clientX: number) => {
    const r = box.current?.getBoundingClientRect();
    if (!r || !r.width) return;
    setFrac(clamp((clientX - r.left) / r.width));
  };

  if (!wide)
    return (
      <div className="flex flex-col gap-3">
        <div className="min-w-0">{left}</div>
        <div className="min-w-0">{right}</div>
      </div>
    );

  const f = clamp(frac);
  return (
    <div
      ref={box}
      className={cn(
        "flex items-start",
        dragging && "cursor-col-resize select-none",
      )}
    >
      <div
        className="min-w-0"
        style={{ flex: `0 0 calc(${(f * 100).toFixed(2)}% - 6px)` }}
      >
        {left}
      </div>
      <div
        role="separator"
        aria-orientation="vertical"
        aria-label="Resize the ladder and the message panel"
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={Math.round(f * 100)}
        tabIndex={0}
        title="Drag to resize; double-click to reset"
        onPointerDown={(e) => {
          e.preventDefault();
          e.currentTarget.setPointerCapture(e.pointerId);
          setDragging(true);
        }}
        onPointerMove={(e) => {
          if (dragging) fromPointer(e.clientX);
        }}
        onPointerUp={(e) => {
          e.currentTarget.releasePointerCapture(e.pointerId);
          setDragging(false);
        }}
        onPointerCancel={() => setDragging(false)}
        onDoubleClick={() => setFrac(initial)}
        onKeyDown={(e) => {
          const step = e.shiftKey ? 0.1 : 0.02;
          if (e.key === "ArrowLeft") setFrac(clamp(f - step));
          else if (e.key === "ArrowRight") setFrac(clamp(f + step));
          else if (e.key === "Home") setFrac(clamp(0));
          else if (e.key === "End") setFrac(clamp(1));
          else if (e.key === "Enter") setFrac(initial);
          else return;
          e.preventDefault();
        }}
        className={cn(
          "group relative mx-0.5 w-2.5 shrink-0 cursor-col-resize touch-none self-stretch rounded",
          "outline-none focus-visible:bg-accent-soft",
        )}
      >
        <span
          className={cn(
            "absolute inset-y-0 left-1/2 w-px -translate-x-1/2 bg-line transition-colors group-hover:bg-accent group-focus-visible:bg-accent",
            dragging && "bg-accent",
          )}
        />
        <span className="sticky top-[40vh] flex justify-center py-1">
          <GripVertical
            className={cn(
              "size-3.5 rounded bg-surface text-fg-subtle group-hover:text-accent",
              dragging && "text-accent",
            )}
            aria-hidden
          />
        </span>
      </div>
      <div className="sticky top-3 max-h-[calc(100dvh-3.5rem-1.5rem)] min-w-0 flex-1 overflow-auto rounded-lg">
        {right}
      </div>
    </div>
  );
}
