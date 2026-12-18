// The log filter panel, shared by the Logs pages of EasyIMS and
// EasyOpen5GS (kept identical in both): labelled fields in two rows (where
// to look, then what to match), the active filters as removable chips, and
// one reset.

import { useEffect, useMemo, useState, type ReactNode } from "react";
import { Popover } from "radix-ui";
import { Check, ChevronDown, Filter, RotateCcw, X } from "lucide-react";
import { cn } from "@/lib/utils";
import { Button, Input, Tip } from "@/components/ui";

export type PickerFunction = {
  id: string;
  title: string;
  group: string;
  units: string[];
  kernel?: boolean;
};

const unitName = (u: string) => u.replace(/\.service$/, "");

/** A labelled filter field: a small caption (with a tooltip) over the control. */
export function FilterField({
  label,
  help,
  className,
  children,
}: {
  label: string;
  help: string;
  className?: string;
  children: ReactNode;
}) {
  return (
    <div className={cn("flex min-w-0 flex-col gap-1", className)}>
      <Tip content={help}>
        <span className="label-caps w-fit cursor-help">{label}</span>
      </Tip>
      {children}
    </div>
  );
}

/** A text input that commits after a pause in typing, or on Enter. */
export function DebouncedInput({
  value,
  onCommit,
  className,
  ...rest
}: {
  value: string;
  onCommit: (v: string) => void;
  className?: string;
  placeholder?: string;
  "aria-label"?: string;
}) {
  const [v, setV] = useState(value);
  useEffect(() => setV(value), [value]);
  useEffect(() => {
    if (v === value) return;
    const t = window.setTimeout(() => onCommit(v.trim()), 500);
    return () => window.clearTimeout(t);
  }, [v, value, onCommit]);
  return (
    <div className={cn("relative", className)}>
      <Input
        value={v}
        onChange={(e) => setV(e.target.value)}
        onKeyDown={(e) => e.key === "Enter" && onCommit(v.trim())}
        className="pr-7"
        {...rest}
      />
      {v && (
        <button
          className="absolute top-1/2 right-2 -translate-y-1/2 text-fg-subtle hover:text-fg"
          aria-label="Clear"
          title="Clear this field"
          onClick={() => {
            setV("");
            onCommit("");
          }}
        >
          <X className="size-3.5" />
        </button>
      )}
    </div>
  );
}

/** The source picker: functions grouped by area, each with its systemd unit(s). */
export function FunctionPicker({
  functions,
  groupLabels,
  fn,
  unit,
  onChange,
}: {
  functions: PickerFunction[];
  groupLabels: Record<string, string>;
  fn: string[];
  unit: string[];
  onChange: (fn: string[], unit: string[]) => void;
}) {
  const groups = useMemo(() => {
    const m = new Map<string, PickerFunction[]>();
    for (const f of functions) m.set(f.group, [...(m.get(f.group) ?? []), f]);
    return [...m.entries()];
  }, [functions]);
  const n = fn.length + unit.length;
  const label =
    n === 0
      ? "All functions except firewall"
      : n === 1 && fn.length === 1
        ? (functions.find((f) => f.id === fn[0])?.title ?? fn[0])
        : n === 1
          ? unitName(unit[0])
          : `${n} selected`;
  const toggleFn = (f: PickerFunction) => {
    if (fn.includes(f.id))
      onChange(
        fn.filter((x) => x !== f.id),
        unit,
      );
    else
      onChange(
        [...fn, f.id],
        unit.filter((u) => !f.units.includes(u)),
      );
  };
  const toggleUnit = (u: string) =>
    onChange(fn, unit.includes(u) ? unit.filter((x) => x !== u) : [...unit, u]);
  return (
    <Popover.Root>
      <Popover.Trigger asChild>
        <Button
          className="w-52 justify-between"
          aria-label="Functions"
          title="Choose which functions' logs to show"
        >
          <span className="truncate">{label}</span>
          <ChevronDown className="size-3.5 shrink-0 text-fg-muted" />
        </Button>
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Content
          align="start"
          sideOffset={4}
          className="z-50 flex max-h-[70vh] w-80 flex-col overflow-hidden rounded-lg border border-line bg-surface text-sm shadow-lg"
        >
          <div className="flex items-center justify-between border-b border-line bg-surface-2/60 px-3 py-2">
            <div className="min-w-0">
              <div className="label-caps">Functions</div>
              <div className="text-[11px] text-fg-subtle">
                {n === 0 ? "Showing everything" : `${n} selected`}
              </div>
            </div>
            <button
              className="rounded px-2 py-1 text-xs text-accent hover:bg-surface-3 disabled:text-fg-subtle disabled:hover:bg-transparent"
              disabled={n === 0}
              title="Clear the selection and show every function again"
              onClick={() => onChange([], [])}
            >
              Show all
            </button>
          </div>
          <div className="min-h-0 flex-1 overflow-auto p-2">
            {groups.map(([g, fs], gi) => (
              <div
                key={g}
                className={cn(gi > 0 && "mt-2 border-t border-line pt-2")}
              >
                <div className="flex items-center justify-between px-1.5 pb-1 text-[11px] font-semibold tracking-wide text-fg-subtle uppercase">
                  <span>{groupLabels[g] ?? g}</span>
                  <span className="font-normal">{fs.length}</span>
                </div>
                {fs.map((f) => {
                  const on = fn.includes(f.id);
                  return (
                    <div key={f.id}>
                      <label
                        className={cn(
                          "flex cursor-pointer items-center gap-2 rounded-md px-1.5 py-1 hover:bg-surface-2",
                          on && "bg-accent-soft/40",
                        )}
                      >
                        <input
                          type="checkbox"
                          checked={on}
                          onChange={() => toggleFn(f)}
                        />
                        <span className="flex-1">{f.title}</span>
                        <span className="mono text-[11px] text-fg-subtle">
                          {f.kernel
                            ? "kernel"
                            : f.units.length === 1
                              ? unitName(f.units[0])
                              : `${f.units.length} units`}
                        </span>
                      </label>
                      {f.units.length > 1 &&
                        f.units.map((u) => (
                          <label
                            key={u}
                            className="ml-6 flex cursor-pointer items-center gap-2 rounded-md px-1.5 py-0.5 hover:bg-surface-2"
                          >
                            <input
                              type="checkbox"
                              checked={on || unit.includes(u)}
                              disabled={on}
                              onChange={() => toggleUnit(u)}
                            />
                            <span className="mono text-[12px] text-fg-muted">
                              {unitName(u)}
                            </span>
                          </label>
                        ))}
                    </div>
                  );
                })}
              </div>
            ))}
          </div>
        </Popover.Content>
      </Popover.Portal>
    </Popover.Root>
  );
}

export type FilterChip = {
  key: string;
  label: string;
  value: string;
  onRemove: () => void;
};

/** The active filters as removable chips. */
export function FilterChips({ chips }: { chips: FilterChip[] }) {
  return (
    <div className="flex flex-wrap items-center gap-1.5" aria-label="Active filters">
      {chips.map((c) => (
        <span
          key={c.key}
          className="inline-flex max-w-[22rem] items-center gap-1 rounded-full border border-accent/30 bg-accent-soft/50 py-0.5 pr-0.5 pl-2.5 text-xs text-fg"
        >
          <span className="text-fg-subtle">{c.label}</span>
          <span className="mono truncate">{c.value}</span>
          <button
            type="button"
            className="grid size-4 place-items-center rounded-full text-fg-subtle hover:bg-surface-3 hover:text-fg"
            aria-label={`Remove filter ${c.label}`}
            title={`Remove the ${c.label} filter`}
            onClick={c.onRemove}
          >
            <X className="size-3" />
          </button>
        </span>
      ))}
    </div>
  );
}

/**
 * The panel: "where to look" (source, priority, search, time range) with the
 * pause and download actions on the right, "match" (Call-ID, subscriber, IP)
 * below, and a strip of active-filter chips with a reset when any is set.
 */
export function FilterPanel({
  where,
  actions,
  match,
  chips,
  onReset,
}: {
  where: ReactNode;
  actions: ReactNode;
  match: ReactNode;
  chips: FilterChip[];
  onReset: () => void;
}) {
  return (
    <div className="rounded-lg border border-line bg-surface shadow-xs">
      <div className="flex flex-wrap items-end gap-x-3 gap-y-3 p-3">
        {where}
        <div className="ml-auto flex items-center gap-2">{actions}</div>
      </div>
      <div className="flex flex-wrap items-end gap-x-3 gap-y-3 border-t border-line bg-surface-2/40 px-3 py-3">
        <div className="flex h-8 items-center gap-1.5 text-fg-subtle">
          <Filter className="size-3.5" aria-hidden />
          <Tip content="Only show lines that mention a given Call-ID, subscriber (IMSI, MSISDN or IMPU) or IP address.">
            <span className="label-caps cursor-help">Match</span>
          </Tip>
        </div>
        {match}
      </div>
      <div className="flex min-h-10 flex-wrap items-center gap-2 border-t border-line px-3 py-2">
        {chips.length === 0 ? (
          <span className="flex items-center gap-1.5 text-xs text-fg-subtle">
            <Check className="size-3.5" aria-hidden /> No filters: showing every
            line.
          </span>
        ) : (
          <>
            <span className="label-caps">Active</span>
            <FilterChips chips={chips} />
            <Button
              variant="ghost"
              size="sm"
              className="ml-auto"
              title="Remove every filter and return to the default view"
              onClick={onReset}
            >
              <RotateCcw className="size-3.5" /> Reset filters
            </Button>
          </>
        )}
      </div>
    </div>
  );
}
