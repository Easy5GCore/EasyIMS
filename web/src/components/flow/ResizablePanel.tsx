// The flow view's side panel frame: a drag handle on its inner (left) edge,
// keyboard resizing, a collapse/expand rail, and the width remembered in
// localStorage. FlowView gives the panel a fixed-width <aside>; this sizes
// that aside (its parent) inline, so it works in any container, including
// a full-screen one, without FlowView knowing about it.
import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useRef, useState } from "react";
import { GripVertical, PanelRightClose, PanelRightOpen } from "lucide-react";
import { cn } from "@/lib/utils";

const WIDTH_KEY = "easyims.flow.panel.width";
const COLLAPSED_KEY = "easyims.flow.panel.collapsed";
export const PANEL_DEFAULT = 400;
const MIN = 280;
const MAX_FRACTION = 0.7;
const RAIL = 40;

function stored(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}
function store(key: string, v: string) {
  try {
    localStorage.setItem(key, v);
  } catch {
    /* private mode: keep the size for this page only */
  }
}

interface PanelControls {
  collapse: () => void;
}
const Ctx = createContext<PanelControls | null>(null);

/** CollapseButton hides the panel to a thin rail; rendered in the panel headers. */
export function CollapseButton() {
  const c = useContext(Ctx);
  if (!c) return null;
  return (
    <button onClick={c.collapse} className="rounded p-1 text-fg-subtle hover:bg-surface-3 hover:text-fg" aria-label="Collapse the details panel" title="Collapse the panel">
      <PanelRightClose className="size-4" />
    </button>
  );
}

export function ResizablePanel({ children, label = "details panel" }: { children: React.ReactNode; label?: string }) {
  const root = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(() => {
    const v = Number(stored(WIDTH_KEY));
    return Number.isFinite(v) && v >= MIN ? v : PANEL_DEFAULT;
  });
  const [collapsed, setCollapsed] = useState(() => stored(COLLAPSED_KEY) === "1");
  const [max, setMax] = useState(1e6);
  const [dragging, setDragging] = useState(false);
  const drag = useRef<{ x: number; w: number } | null>(null);

  // The view is the aside's container: 70% of it is the most the panel takes.
  useLayoutEffect(() => {
    const view = root.current?.parentElement?.parentElement;
    if (!view) return;
    const measure = () => setMax(Math.max(MIN, Math.floor(view.clientWidth * MAX_FRACTION)));
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(view);
    return () => ro.disconnect();
  }, []);

  const clamp = useCallback((w: number) => Math.round(Math.min(max, Math.max(MIN, w))), [max]);
  const w = clamp(width);

  // Size the aside FlowView wraps the panel in (inline style beats its w-[400px]).
  useLayoutEffect(() => {
    const aside = root.current?.parentElement;
    if (!aside) return;
    aside.style.width = `${collapsed ? RAIL : w}px`;
    aside.style.maxWidth = `${Math.max(max, RAIL)}px`;
  }, [w, collapsed, max]);

  useEffect(() => store(COLLAPSED_KEY, collapsed ? "1" : "0"), [collapsed]);
  const commit = (v: number) => {
    const c = clamp(v);
    setWidth(c);
    store(WIDTH_KEY, String(c));
  };

  if (collapsed) {
    return (
      <div ref={root} className="flex h-full flex-col items-center gap-2 py-3">
        <button
          onClick={() => setCollapsed(false)}
          className="rounded p-1.5 text-fg-subtle hover:bg-surface-3 hover:text-fg"
          aria-label={`Expand the ${label}`}
          title="Expand the panel"
          aria-expanded={false}
        >
          <PanelRightOpen className="size-4" />
        </button>
        <button onClick={() => setCollapsed(false)} className="text-[11px] font-medium tracking-wide text-fg-subtle [writing-mode:vertical-rl] hover:text-fg">
          Details
        </button>
      </div>
    );
  }

  return (
    <Ctx.Provider value={{ collapse: () => setCollapsed(true) }}>
      <div ref={root} className={cn("relative h-full min-h-0", dragging && "select-none")}>
        <div
          role="separator"
          aria-orientation="vertical"
          aria-label={`Resize the ${label}`}
          aria-valuemin={MIN}
          aria-valuemax={max}
          aria-valuenow={w}
          aria-valuetext={`${w} pixels wide`}
          tabIndex={0}
          title="Drag to resize; double-click to reset; Enter collapses"
          onPointerDown={(e) => {
            if (e.button !== 0) return;
            e.preventDefault();
            e.currentTarget.setPointerCapture(e.pointerId);
            drag.current = { x: e.clientX, w };
            setDragging(true);
          }}
          onPointerMove={(e) => {
            if (!drag.current) return;
            // The handle is on the left edge: moving left widens the panel.
            setWidth(clamp(drag.current.w + drag.current.x - e.clientX));
          }}
          onPointerUp={(e) => {
            e.currentTarget.releasePointerCapture(e.pointerId);
            if (drag.current) commit(drag.current.w + drag.current.x - e.clientX);
            drag.current = null;
            setDragging(false);
          }}
          onPointerCancel={() => {
            drag.current = null;
            setDragging(false);
          }}
          onDoubleClick={() => commit(PANEL_DEFAULT)}
          onKeyDown={(e) => {
            const step = e.shiftKey ? 64 : 16;
            if (e.key === "ArrowLeft") commit(w + step);
            else if (e.key === "ArrowRight") commit(w - step);
            else if (e.key === "Home") commit(MIN);
            else if (e.key === "End") commit(max);
            else if (e.key === "Enter") setCollapsed(true);
            else return;
            e.preventDefault();
          }}
          className="group absolute inset-y-0 -left-1.5 z-20 w-3 cursor-col-resize touch-none outline-none"
        >
          <span className={cn("absolute inset-y-0 left-1/2 w-px -translate-x-1/2 transition-colors group-hover:bg-accent group-focus-visible:bg-accent", dragging ? "bg-accent" : "bg-transparent")} />
          <span className="absolute left-1/2 top-1/2 -translate-x-1/2 -translate-y-1/2">
            <GripVertical className={cn("size-3.5 rounded bg-surface text-fg-subtle opacity-0 transition-opacity group-hover:opacity-100 group-focus-visible:opacity-100", dragging && "text-accent opacity-100")} aria-hidden />
          </span>
        </div>
        {children}
      </div>
    </Ctx.Provider>
  );
}
