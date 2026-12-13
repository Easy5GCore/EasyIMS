// The SIP trace list's filters in the URL (/trace?kind=call&access=nr,wifi),
// so a filtered view can be linked to and survives a reload. Kept out of
// the trace page, which loads on demand, because the router needs it.
import { formatAccessParam, parseAccessParam } from "./access.ts";

export interface TraceSearch {
  kind?: string;
  status?: string;
  /** Comma-separated accesses in display order: "nr,wifi". */
  access?: string;
}

// The router parses search values as JSON, so ?status=403 arrives as a
// number.
const text = (v: unknown) =>
  typeof v === "string" ? v.trim() : typeof v === "number" ? String(v) : "";

/** validateTraceSearch keeps the known trace filters of a URL. */
export function validateTraceSearch(s: Record<string, unknown>): TraceSearch {
  const out: TraceSearch = {};
  const kind = text(s.kind);
  const status = text(s.status);
  const access = formatAccessParam(parseAccessParam(s.access));
  if (kind) out.kind = kind;
  if (status) out.status = status;
  if (access) out.access = access;
  return out;
}

/** patchTraceSearch applies a filter change; empty values leave the URL. */
export function patchTraceSearch(
  prev: TraceSearch,
  patch: TraceSearch,
): TraceSearch {
  const next: TraceSearch = { ...prev, ...patch };
  for (const k of Object.keys(next) as (keyof TraceSearch)[]) {
    if (!next[k]) delete next[k];
  }
  return next;
}
