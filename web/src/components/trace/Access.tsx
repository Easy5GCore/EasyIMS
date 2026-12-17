import { Fragment } from "react";
import { Signal, Wifi } from "lucide-react";
import { cn } from "@/lib/utils";
import { AccessBadge } from "@/components/AccessBadge";
import {
  ACCESSES,
  accessLabel,
  accessSummary,
  isAccess,
  serviceLabel,
  toggleAccess,
  type Access,
} from "@/lib/access";
import { explain } from "@/lib/explain/engine";
import type { Explanation } from "@/lib/explain/types";
import { useExplain } from "./Explain";

// The SIP trace's access (VoLTE, VoNR, VoWiFi): the list filter, the
// per-dialog badges and their explanation. Words and tones come from
// lib/access, as on the subscriber and Overview pages.

/** A pressed filter chip: a tinted full border with the soft fill. */
const chipOn: Record<Access, string> = {
  lte: "border-info/45 bg-info-soft text-info",
  nr: "border-accent/45 bg-accent-soft text-accent",
  wifi: "border-fg-subtle/60 bg-neutral-soft text-fg",
};

export function AccessIcon({
  access,
  className,
}: {
  access: Access;
  className?: string;
}) {
  const Icon = access === "wifi" ? Wifi : Signal;
  return <Icon className={cn("size-3", className)} aria-hidden />;
}

/** AccessFilter picks the accesses to list: none is every dialog. */
export function AccessFilter({
  value,
  onChange,
}: {
  value: readonly Access[];
  onChange: (v: Access[]) => void;
}) {
  return (
    <div
      role="group"
      aria-label="Access"
      title={explain("access", "Access").text}
      className="inline-flex h-8.5 items-center gap-0.5 rounded-md border border-line bg-surface pr-0.5 pl-2.5 shadow-xs"
    >
      <span className="mr-1 text-xs text-fg-subtle">Access</span>
      {ACCESSES.map((a) => {
        const on = value.includes(a);
        return (
          <button
            key={a}
            type="button"
            aria-pressed={on}
            title={`${explain("access", a).title}. ${on ? "Shown: click to stop filtering by it" : "Click to show only dialogs with a UE on it (with the others chosen)"}`}
            onClick={() => onChange(toggleAccess(value, a))}
            className={cn(
              "inline-flex h-6.5 items-center gap-1 rounded border px-2 text-xs font-medium whitespace-nowrap transition-colors focus-visible:ring-2 focus-visible:ring-accent/40 focus-visible:outline-none",
              on
                ? chipOn[a]
                : "border-transparent text-fg-muted hover:bg-surface-2 hover:text-fg",
            )}
          >
            <AccessIcon access={a} />
            {serviceLabel[a]}
          </button>
        );
      })}
    </div>
  );
}

/**
 * DialogAccess shows a dialog's access as badges: "VoNR", or for a mixed
 * call the originating side's, an arrow, and the terminating side's. Absent
 * fields (an older server) show nothing; known-empty shows a dash.
 */
export function DialogAccess({
  mo,
  mt,
  kind,
  className,
}: {
  mo?: readonly string[] | null;
  mt?: readonly string[] | null;
  kind: string;
  className?: string;
}) {
  if (mo == null && mt == null) return null;
  const s = accessSummary(mo ?? [], mt ?? [], kind);
  if (!s.groups.length)
    return (
      <span
        className={cn("text-fg-subtle", className)}
        title={explain("access", "—").title}
      >
        —
      </span>
    );
  return (
    <span
      className={cn(
        "inline-flex min-w-0 flex-wrap items-center gap-1",
        className,
      )}
      title={s.title}
    >
      {s.groups.map((g, i) => (
        <Fragment key={i}>
          {i > 0 && (
            <span className="text-xs text-fg-subtle">
              <span aria-hidden>→</span>
              <span className="sr-only"> to </span>
            </span>
          )}
          {g.map((a, j) => (
            <Fragment key={a}>
              {j > 0 && (
                <span className="text-[11px] text-fg-subtle" aria-hidden>
                  +
                </span>
              )}
              <AccessBadge access={a} title={serviceTitle(a)} />
            </Fragment>
          ))}
        </Fragment>
      ))}
    </span>
  );
}

const serviceTitle = (a: Access) => `${serviceLabel[a]}: ${accessLabel[a]}`;

const radios = (l: readonly string[]) =>
  l
    .filter(isAccess)
    .map((a) => `${serviceLabel[a]} (${accessLabel[a]})`)
    .join(", ");

/** accessExplanation explains a dialog's access, with each side's. */
export function accessExplanation(
  mo: readonly string[],
  mt: readonly string[],
  kind: string,
): Explanation {
  const s = accessSummary(mo, mt, kind);
  const ex = explain("access", s.text || "—");
  const facts: Explanation["facts"] = [];
  if (mo.length) facts.push({ label: "Originating (MO)", value: radios(mo) });
  if (mt.length && kind !== "registration")
    facts.push({ label: "Terminating (MT)", value: radios(mt) });
  return { ...ex, text: s.title ? `${s.title}. ${ex.text}` : ex.text, facts };
}

/** AccessSummary is the trace page's access line: badges that explain
 * themselves on click. */
export function AccessSummary({
  mo,
  mt,
  kind,
}: {
  mo?: readonly string[] | null;
  mt?: readonly string[] | null;
  kind: string;
}) {
  const show = useExplain();
  if (mo == null && mt == null) return null;
  return (
    <button
      type="button"
      className="inline-flex items-center gap-1.5 rounded-md px-1 py-0.5 hover:bg-surface-2 focus-visible:ring-2 focus-visible:ring-accent/40 focus-visible:outline-none"
      onClick={(e) =>
        show(e.currentTarget, accessExplanation(mo ?? [], mt ?? [], kind))
      }
    >
      <span className="text-[12px] text-fg-subtle">Access</span>
      <DialogAccess mo={mo} mt={mt} kind={kind} />
    </button>
  );
}
