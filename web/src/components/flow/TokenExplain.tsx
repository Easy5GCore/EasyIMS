// A script statement with every token marked: hovering a token shows what
// it is, clicking it pins its full entry in "What each part means" below.
// The explanations come from lib/kamflow/explain (knowledge base + model).
import { useLayoutEffect, useRef, useState } from "react";
import { ChevronRight, Settings2 } from "lucide-react";
import { cn } from "@/lib/utils";
import type { Explained, Part, PartKind } from "@/lib/kamflow/explain";
import { FnCard, Md, Missing } from "./Explain";

type Tone = "accent" | "violet" | "ok" | "info" | "warn" | "neutral" | "plain";

const TONE: Record<PartKind, Tone> = {
  fn: "accent",
  route: "violet",
  flag: "warn",
  define: "ok",
  pv: "info",
  transform: "info",
  name: "info",
  header: "neutral",
  method: "neutral",
  code: "neutral",
  regex: "neutral",
  value: "neutral",
  op: "plain",
  keyword: "plain",
};

/** Token colours in the code: text tint, dotted underline, soft fill when active. */
const TOKEN: Record<Tone, { text: string; on: string }> = {
  accent: { text: "text-accent decoration-accent/50", on: "bg-accent-soft ring-1 ring-accent/40" },
  violet: { text: "text-violet decoration-violet/50", on: "bg-violet-soft ring-1 ring-violet/40" },
  ok: { text: "text-ok decoration-ok/50", on: "bg-ok-soft ring-1 ring-ok/40" },
  info: { text: "text-info decoration-info/50", on: "bg-info-soft ring-1 ring-info/40" },
  warn: { text: "text-warn decoration-warn/50", on: "bg-warn-soft ring-1 ring-warn/40" },
  neutral: { text: "text-fg decoration-fg-subtle/60", on: "bg-neutral-soft ring-1 ring-line-strong" },
  plain: { text: "text-fg-muted decoration-fg-subtle/40", on: "bg-neutral-soft ring-1 ring-line-strong" },
};

/** Entry boxes: tinted full border with a soft fill (like Callout). */
const BOX: Record<Tone, string> = {
  accent: "border-accent/30 bg-accent-soft/40",
  violet: "border-violet/30 bg-violet-soft/40",
  ok: "border-ok/30 bg-ok-soft/40",
  info: "border-info/30 bg-info-soft/40",
  warn: "border-warn/30 bg-warn-soft/40",
  neutral: "border-line bg-surface-2",
  plain: "border-line bg-surface",
};
const CAT: Record<Tone, string> = {
  accent: "text-accent",
  violet: "text-violet",
  ok: "text-ok",
  info: "text-info",
  warn: "text-warn",
  neutral: "text-fg-subtle",
  plain: "text-fg-subtle",
};

export interface TokenExplainProps {
  ex: Explained;
  component: string;
  onDrill: (routeId: string) => void;
  onOpen: (file: string, line: number) => void;
  /** Show the parts list open (true) or behind a toggle (false). */
  listOpen?: boolean;
  /** Something to put at the right of the code line (e.g. its line number). */
  aside?: React.ReactNode;
  /** Label for the plain-English reading. */
  readingLabel?: string;
}

export function TokenExplain({ ex, component, onDrill, onOpen, listOpen = true, aside, readingLabel = "Reads as" }: TokenExplainProps) {
  const wrap = useRef<HTMLDivElement>(null);
  const items = useRef(new Map<string, HTMLLIElement>());
  const [peek, setPeek] = useState<{ id: string; top: number; left: number; width: number } | undefined>();
  const [active, setActive] = useState<string | undefined>();
  const [open, setOpen] = useState(listOpen);
  const byId = new Map(ex.parts.map((p) => [p.id, p]));
  // Parts in the order they first appear in the source; a repeat of the same
  // thing (same text and explanation, no role of its own) points at the first.
  const order: Part[] = [];
  const alias = new Map<string, string>();
  const add = (p: Part) => {
    if (order.includes(p) || alias.has(p.id)) return;
    const same = !p.role && order.find((q) => q.text === p.text && q.cat === p.cat && q.summary === p.summary);
    if (same) alias.set(p.id, same.id);
    else order.push(p);
  };
  for (const s of ex.segs) {
    const p = s.part ? byId.get(s.part) : undefined;
    if (p) add(p);
  }
  ex.parts.forEach(add);
  const canon = (id: string) => alias.get(id) ?? id;

  useLayoutEffect(() => {
    if (active && open) items.current.get(active)?.scrollIntoView({ block: "nearest", behavior: "smooth" });
  }, [active, open]);

  const show = (id: string, el: HTMLElement) => {
    const w = wrap.current?.getBoundingClientRect();
    if (!w) return;
    const r = el.getBoundingClientRect();
    const width = Math.min(352, w.width);
    setPeek({ id, top: r.bottom - w.top + 4, left: Math.max(0, Math.min(r.left - w.left, w.width - width)), width });
  };
  const pick = (id: string) => {
    setActive((a) => (a === id ? undefined : id));
    setOpen(true);
    setPeek(undefined);
  };
  const peeked = peek ? byId.get(peek.id) : undefined;

  return (
    <div className="space-y-2">
      <div ref={wrap} className="relative">
        <div className="flex items-start gap-2 rounded-md border border-line bg-surface-2 px-2.5 py-2">
          <code className="mono min-w-0 flex-1 whitespace-pre-wrap break-words text-[12px] leading-[1.7] text-fg">
            {ex.segs.map((s, i) => {
              const p = s.part ? byId.get(s.part) : undefined;
              if (!p) return <span key={i}>{s.text}</span>;
              const t = TOKEN[TONE[p.kind]];
              return (
                <span
                  key={i}
                  role="button"
                  tabIndex={0}
                  aria-label={`${p.cat}: ${p.text}`}
                  aria-pressed={active === canon(p.id)}
                  onMouseEnter={(e) => show(p.id, e.currentTarget)}
                  onMouseLeave={() => setPeek(undefined)}
                  onFocus={(e) => show(p.id, e.currentTarget)}
                  onBlur={() => setPeek(undefined)}
                  onClick={() => pick(canon(p.id))}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" || e.key === " ") {
                      e.preventDefault();
                      pick(canon(p.id));
                    } else if (e.key === "Escape") setPeek(undefined);
                  }}
                  className={cn(
                    "cursor-pointer rounded-[3px] underline decoration-dotted underline-offset-[3px] outline-none transition-colors hover:bg-surface-3 focus-visible:ring-1 focus-visible:ring-accent",
                    t.text,
                    (active === canon(p.id) || (peek && canon(peek.id) === canon(p.id))) && t.on,
                    p.missing && "decoration-err decoration-wavy",
                  )}
                >
                  {s.text}
                </span>
              );
            })}
          </code>
          {aside && <span className="shrink-0">{aside}</span>}
        </div>
        {peek && peeked && (
          <div role="tooltip" className="pointer-events-none absolute z-30 rounded-md border border-line bg-surface px-2.5 py-2 shadow-lg" style={{ top: peek.top, left: peek.left, width: peek.width }}>
            <p className={cn("text-[10.5px] font-semibold uppercase tracking-wide", CAT[TONE[peeked.kind]])}>{peeked.cat}</p>
            {peeked.summary ? <Md className="text-[12px] leading-snug text-fg">{peeked.summary}</Md> : <Missing />}
            {peeked.role && <Md className="mt-1 text-[11.5px] leading-snug text-fg-muted">{peeked.role}</Md>}
            {(!!peeked.more?.length || !!peeked.links?.length || peeked.setting) && <p className="mt-1 text-[11px] text-fg-subtle">Click for more.</p>}
          </div>
        )}
      </div>
      {ex.reading && (
        <div className="rounded-md border border-accent/30 bg-accent-soft/40 px-2.5 py-1.5 text-[12.5px] leading-snug text-fg">
          <span className="font-medium text-accent">{readingLabel}: </span>
          {ex.reading}
        </div>
      )}
      {order.length > 0 && (
        <div>
          <button onClick={() => setOpen(!open)} className="flex items-center gap-1 text-[11px] font-semibold uppercase tracking-[0.07em] text-fg-subtle hover:text-fg" aria-expanded={open}>
            <ChevronRight className={cn("size-3.5 transition-transform", open && "rotate-90")} />
            What each part means ({order.length})
          </button>
          {open && (
            <ul className="mt-1.5 space-y-1.5">
              {order.map((p) => (
                <PartItem
                  key={p.id}
                  p={p}
                  component={component}
                  active={active === p.id}
                  onDrill={onDrill}
                  onOpen={onOpen}
                  itemRef={(el) => {
                    if (el) items.current.set(p.id, el);
                    else items.current.delete(p.id);
                  }}
                  onPick={() => setActive((a) => (a === p.id ? undefined : p.id))}
                />
              ))}
            </ul>
          )}
        </div>
      )}
    </div>
  );
}

function PartItem({ p, component, active, onDrill, onOpen, itemRef, onPick }: { p: Part; component: string; active: boolean; onDrill: (id: string) => void; onOpen: (file: string, line: number) => void; itemRef: (el: HTMLLIElement | null) => void; onPick: () => void }) {
  const tone = TONE[p.kind];
  const [more, setMore] = useState(false);
  const hasMore = !!p.more?.length || p.kind === "fn";
  return (
    <li ref={itemRef} className={cn("rounded-lg border px-2.5 py-2 transition-shadow", BOX[tone], active && "ring-2 ring-accent/50")}>
      <button onClick={onPick} className="flex w-full items-baseline gap-2 text-left">
        <code className="mono min-w-0 break-all text-[12px] font-semibold text-fg">{p.text}</code>
        <span className={cn("ml-auto shrink-0 text-[10.5px] font-semibold uppercase tracking-wide", CAT[tone])}>{p.cat}</span>
      </button>
      {p.summary ? <Md className="mt-0.5 text-[12px] leading-snug text-fg">{p.summary}</Md> : <Missing />}
      {p.role && (
        <div className="mt-1 text-[11.5px] leading-snug text-fg-muted">
          <Md>{p.role}</Md>
        </div>
      )}
      {p.setting && (
        <p className="mt-1 flex items-start gap-1 text-[11.5px] leading-snug text-fg-muted">
          <Settings2 className="mt-px size-3.5 shrink-0 text-fg-subtle" aria-hidden />
          <span>
            <span className="font-medium text-fg">From the GUI setting </span>
            {p.setting}
          </span>
        </p>
      )}
      {hasMore && (
        <button onClick={() => setMore(!more)} className="mt-1 flex items-center gap-0.5 text-[11px] text-fg-subtle hover:text-fg" aria-expanded={more}>
          <ChevronRight className={cn("size-3 transition-transform", more && "rotate-90")} />
          {more ? "Less" : p.kind === "fn" ? `More about ${p.text}` : "More"}
        </button>
      )}
      {more && (
        <div className="mt-1 space-y-1.5">
          {p.more?.map((m, i) => (
            <Md key={i} className="text-[11.5px] leading-snug text-fg-muted">
              {m}
            </Md>
          ))}
          {p.kind === "fn" && <FnCard name={p.text} component={component} />}
        </div>
      )}
      {p.ref && <p className="mt-1 text-[11px] text-fg-subtle">See {p.ref}</p>}
      {!!p.links?.length && (
        <div className="mt-1.5 flex flex-wrap gap-1">
          {p.links.map((l, i) => (
            <span key={i} className="inline-flex items-center overflow-hidden rounded-md border border-line bg-surface text-[11px]">
              <button onClick={() => onDrill(l.route)} className="px-1.5 py-0.5 text-fg-muted hover:bg-surface-3 hover:text-accent">
                {l.label}
              </button>
              {l.file && l.line !== undefined && (
                <button onClick={() => onOpen(l.file!, l.line!)} className="mono border-l border-line px-1 py-0.5 text-fg-subtle hover:bg-surface-3 hover:text-accent" title={`${l.file}:${l.line}`}>
                  :{l.line}
                </button>
              )}
            </span>
          ))}
        </div>
      )}
    </li>
  );
}
