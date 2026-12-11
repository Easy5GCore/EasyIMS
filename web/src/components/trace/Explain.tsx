import * as React from "react";
import { Popover } from "radix-ui";
import {
  AlertTriangle,
  BookOpen,
  CheckCircle2,
  CircleDashed,
  HelpCircle,
  Info,
  MapPin,
  OctagonAlert,
  X,
} from "lucide-react";
import { cn } from "@/lib/utils";
import type { Explanation, Severity } from "@/lib/explain/types";
import { severities } from "@/lib/explain/colors";
import { kindName } from "@/lib/explain/engine";
import type { TLine, Token } from "@/lib/explain/tokenize";

/* ---------- One popover for the whole page ---------- */

interface Open {
  rect: DOMRect;
  ex: Explanation;
  /** Element to give focus back to on close. */
  from: HTMLElement | null;
}

const Ctx = React.createContext<(el: HTMLElement, ex: Explanation) => void>(
  () => {},
);

/** Lets any token on the page open the shared explanation popover. */
export function useExplain() {
  return React.useContext(Ctx);
}

export function ExplainProvider({ children }: { children: React.ReactNode }) {
  const [open, setOpen] = React.useState<Open | null>(null);
  const anchor = React.useRef<{ getBoundingClientRect: () => DOMRect }>({
    getBoundingClientRect: () => new DOMRect(),
  });
  const show = React.useCallback((el: HTMLElement, ex: Explanation) => {
    const rect = el.getBoundingClientRect();
    // Follows the token while the page scrolls; keeps the last spot if the
    // token re-rendered away.
    anchor.current = {
      getBoundingClientRect: () =>
        el.isConnected ? el.getBoundingClientRect() : rect,
    };
    setOpen({ rect, ex, from: el });
  }, []);
  return (
    <Ctx.Provider value={show}>
      {children}
      <Popover.Root
        open={!!open}
        onOpenChange={(o) => {
          if (!o) setOpen(null);
        }}
      >
        <Popover.Anchor virtualRef={anchor} />
        <Popover.Portal>
          <Popover.Content
            side="bottom"
            align="start"
            sideOffset={6}
            collisionPadding={12}
            onCloseAutoFocus={(e) => {
              e.preventDefault();
              open?.from?.focus({ preventScroll: true });
            }}
            className="z-50 max-h-[min(70vh,560px)] w-[min(92vw,460px)] overflow-auto rounded-lg border border-line bg-surface p-3 text-sm shadow-lg"
          >
            {open && (
              <>
                <Popover.Close
                  className="float-right -mt-1 -mr-1 rounded p-1 text-fg-subtle hover:bg-surface-3 hover:text-fg"
                  aria-label="Close"
                >
                  <X className="size-3.5" />
                </Popover.Close>
                <ExplanationView ex={open.ex} />
              </>
            )}
          </Popover.Content>
        </Popover.Portal>
      </Popover.Root>
    </Ctx.Provider>
  );
}

/* ---------- Rendering an explanation ---------- */

const sevIcon: Record<Severity, typeof Info> = {
  ok: CheckCircle2,
  info: Info,
  muted: CircleDashed,
  warn: AlertTriangle,
  error: OctagonAlert,
};

export function SeverityBadge({ s }: { s: Severity }) {
  const Icon = sevIcon[s];
  const v = severities[s];
  return (
    <span
      className={cn(
        "inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-medium whitespace-nowrap",
        v.bg,
        v.text,
      )}
    >
      <Icon className="size-3" aria-hidden />
      {v.label}
    </span>
  );
}

export function ExplanationView({
  ex,
  compact,
}: {
  ex: Explanation;
  compact?: boolean;
}) {
  return (
    <div className="min-w-0">
      <div className="flex flex-wrap items-center gap-2 pr-5">
        {ex.known ? (
          <SeverityBadge s={ex.severity} />
        ) : (
          <span className="inline-flex items-center gap-1 rounded-full bg-neutral-soft px-2 py-0.5 text-[11px] font-medium text-fg-muted">
            <HelpCircle className="size-3" aria-hidden /> Unknown
          </span>
        )}
        <span className="text-[11px] text-fg-subtle">{kindName(ex.kind)}</span>
      </div>
      <p className="mt-1.5 font-semibold text-fg">{ex.title}</p>
      <p className="mt-1 leading-relaxed text-fg/90">{ex.text}</p>
      {ex.action && (
        <p className="mt-2 rounded-md border border-warn/30 bg-warn-soft px-2 py-1.5 text-[13px] text-fg">
          <span className="font-medium">What to check: </span>
          {ex.action}
        </p>
      )}
      {ex.facts.length > 0 && (
        <dl className="mt-2 grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5 text-[12px]">
          {ex.facts.map((f, i) => (
            <React.Fragment key={i}>
              <dt className="whitespace-nowrap text-fg-subtle">{f.label}</dt>
              <dd className="mono min-w-0 break-all text-fg">{f.value}</dd>
            </React.Fragment>
          ))}
        </dl>
      )}
      {!compact && (
        <div className="mt-2 space-y-0.5 border-t border-line pt-1.5 text-[11px] text-fg-subtle">
          {ex.where && (
            <p className="flex gap-1">
              <MapPin className="mt-0.5 size-3 shrink-0" aria-hidden />
              {ex.where}
            </p>
          )}
          {ex.source && (
            <p className="flex gap-1">
              <BookOpen className="mt-0.5 size-3 shrink-0" aria-hidden />
              {ex.source}
            </p>
          )}
          <p className="mono line-clamp-3 break-all">{ex.raw}</p>
        </div>
      )}
    </div>
  );
}

/* ---------- Tokenized text ---------- */

function TokenSpan({ t }: { t: Token }) {
  const show = useExplain();
  if (!t.ex) return <span className={t.cls}>{t.text}</span>;
  return (
    <span
      className={cn(
        t.cls,
        "cursor-pointer rounded-[3px] hover:bg-accent-soft hover:underline hover:decoration-dotted",
      )}
      onClick={(e) => {
        e.stopPropagation();
        show(e.currentTarget, t.ex!());
      }}
    >
      {t.text}
    </span>
  );
}

export function TokenRow({
  line,
  className,
  children,
}: {
  line: TLine;
  className?: string;
  children?: React.ReactNode;
}) {
  const show = useExplain();
  return (
    <div
      className={cn(
        "rounded-[3px] outline-offset-[-2px] focus-visible:bg-accent-soft",
        line.ex && "cursor-default",
        className,
      )}
      tabIndex={line.ex ? 0 : undefined}
      onKeyDown={(e) => {
        if ((e.key === "Enter" || e.key === " ") && line.ex) {
          e.preventDefault();
          show(e.currentTarget, line.ex());
        }
      }}
      onClick={(e) => {
        // A click on the row's blank space explains the whole line.
        if (line.ex && e.target === e.currentTarget)
          show(e.currentTarget, line.ex());
      }}
    >
      {children}
      {line.tokens.map((t, i) => (
        <TokenSpan key={i} t={t} />
      ))}
    </div>
  );
}

/** A clickable inline element that opens an explanation. */
export function Explainable({
  ex,
  className,
  children,
  label,
}: {
  ex: () => Explanation;
  className?: string;
  children: React.ReactNode;
  label?: string;
}) {
  const show = useExplain();
  return (
    <button
      type="button"
      aria-label={label}
      className={cn(
        "cursor-pointer rounded-[3px] text-left hover:bg-accent-soft hover:underline hover:decoration-dotted",
        className,
      )}
      onClick={(e) => {
        e.stopPropagation();
        show(e.currentTarget, ex());
      }}
    >
      {children}
    </button>
  );
}
