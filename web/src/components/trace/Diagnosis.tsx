import * as React from "react";
import { Popover } from "radix-ui";
import { Link } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { BookOpen, ChevronRight, X } from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { cn } from "@/lib/utils";
import { Spinner } from "@/components/ui";
import {
  diagnose,
  whyTone,
  type DialogLite,
  type Diagnosis,
} from "@/lib/explain/diagnose";
import { ExplanationView, SeverityBadge } from "./Explain";
import type { Explanation } from "@/lib/explain/types";

function List({
  title,
  items,
  plain,
}: {
  title: string;
  items: React.ReactNode[];
  /** No bullets (the items carry their own marker). */
  plain?: boolean;
}) {
  if (!items.length) return null;
  return (
    <div className="mt-2.5">
      <p className="label-caps text-[10.5px]">{title}</p>
      <ul
        className={cn(
          "mt-1 space-y-0.5 text-[13px] text-fg/90",
          plain ? "ml-0" : "ml-4 list-disc",
        )}
      >
        {items.map((t, i) => (
          <li key={i}>{t}</li>
        ))}
      </ul>
    </div>
  );
}

/** A title that unfolds its full explanation in place (no nested popover). */
function Unfold({
  ex,
  children,
}: {
  ex: Explanation;
  children: React.ReactNode;
}) {
  const [open, setOpen] = React.useState(false);
  return (
    <>
      <button
        type="button"
        aria-expanded={open}
        onClick={(e) => {
          e.stopPropagation();
          setOpen(!open);
        }}
        className="inline-flex items-center gap-0.5 rounded text-left font-medium hover:underline hover:decoration-dotted"
      >
        <ChevronRight
          className={cn(
            "size-3 shrink-0 transition-transform",
            open && "rotate-90",
          )}
          aria-hidden
        />
        {children}
      </button>
      {open && (
        <div className="mt-1 mb-2 rounded-md border border-line bg-surface-2 p-2">
          <ExplanationView ex={ex} />
        </div>
      )}
    </>
  );
}

/** The root-cause reading of a dialog. */
export function DiagnosisView({ dg }: { dg: Diagnosis }) {
  return (
    <div className="min-w-0 text-sm">
      <div className="flex flex-wrap items-center gap-2">
        <SeverityBadge s={dg.severity} />
        <span className="font-semibold text-fg">{dg.headline}</span>
      </div>
      {dg.meaning && (
        <div className="mt-2">
          <p className="label-caps text-[10.5px]">
            What the final answer means
          </p>
          <p className="mt-0.5 text-[13px] font-medium text-fg">
            {dg.meaning.title}
          </p>
          <p className="mt-0.5 text-[13px] text-fg/90">{dg.meaning.text}</p>
        </div>
      )}
      {dg.origin && (
        <div className="mt-2.5">
          <p className="label-caps text-[10.5px]">Where it started</p>
          <p className="mt-0.5 text-[13px] text-fg/90">{dg.origin}</p>
        </div>
      )}
      <List
        title="Errors in order"
        items={dg.chain.map((c) => (
          <span className="mono text-[12px]">{c}</span>
        ))}
      />
      <List title="Likely cause" items={dg.causes} />
      <List title="What to check" items={dg.checks} />
      <List
        title="Problem lines in the logs about this dialog"
        plain
        items={dg.logs.map((l) => (
          <span>
            <Unfold ex={l.ex}>{l.ex.title}</Unfold>{" "}
            <span className="text-fg-subtle">
              ({l.node}
              {l.count > 1 ? `, ${l.count} times` : ""})
            </span>
          </span>
        ))}
      />
      {dg.sources.length > 0 && (
        <p className="mt-2.5 flex gap-1 text-[11px] text-fg-subtle">
          <BookOpen className="mt-0.5 size-3 shrink-0" aria-hidden />
          {dg.sources.join("; ")}
        </p>
      )}
    </div>
  );
}

/** The list page's small "why?" with the diagnosis in a popover. */
export function WhyButton(props: {
  id: number;
  d: DialogLite;
  fmt: (ts: string) => string;
}) {
  const tone = whyTone(props.d);
  if (!tone) return null;
  return <WhyPopover {...props} tone={tone} />;
}

function WhyPopover({
  id,
  d,
  fmt,
  tone,
}: {
  id: number;
  d: DialogLite;
  fmt: (ts: string) => string;
  tone: "err" | "warn";
}) {
  const [open, setOpen] = React.useState(false);
  const analysis = useQuery({
    queryKey: ["trace", "analysis", id],
    queryFn: () =>
      unwrap(
        api.GET("/trace/dialogs/{id}/analysis", { params: { path: { id } } }),
      ),
    enabled: open,
    staleTime: 60_000,
  });
  const dg = React.useMemo(
    () => (open ? diagnose(d, analysis.data, fmt) : undefined),
    [open, d, analysis.data, fmt],
  );
  return (
    <Popover.Root open={open} onOpenChange={setOpen}>
      <Popover.Trigger asChild>
        <button
          type="button"
          onClick={(e) => e.stopPropagation()}
          className={cn(
            "ml-2 rounded px-1 text-[12px] font-medium hover:underline",
            tone === "err" ? "text-err" : "text-warn",
          )}
          aria-label="Why did this happen?"
        >
          why?
        </button>
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Content
          side="bottom"
          align="start"
          sideOffset={4}
          collisionPadding={12}
          onClick={(e) => e.stopPropagation()}
          className="z-50 max-h-[min(75vh,640px)] w-[min(94vw,520px)] overflow-auto rounded-lg border border-line bg-surface p-3.5 shadow-lg"
        >
          <Popover.Close
            className="float-right -mt-1 -mr-1 rounded p-1 text-fg-subtle hover:bg-surface-3 hover:text-fg"
            aria-label="Close"
          >
            <X className="size-3.5" />
          </Popover.Close>
          {dg && <DiagnosisView dg={dg} />}
          {analysis.isFetching && (
            <p className="mt-2 flex items-center gap-2 text-[12px] text-fg-subtle">
              <Spinner className="size-3" /> Reading the path and logs…
            </p>
          )}
          <div className="mt-3 flex gap-3 border-t border-line pt-2 text-[12px]">
            <Link
              to="/trace/$id"
              params={{ id: String(id) }}
              className="inline-flex items-center text-accent hover:underline"
            >
              Ladder <ChevronRight className="size-3" />
            </Link>
            <Link
              to="/trace/$id"
              params={{ id: String(id) }}
              search={{ view: "path" }}
              className="inline-flex items-center text-accent hover:underline"
            >
              Path and logs <ChevronRight className="size-3" />
            </Link>
          </div>
        </Popover.Content>
      </Popover.Portal>
    </Popover.Root>
  );
}
