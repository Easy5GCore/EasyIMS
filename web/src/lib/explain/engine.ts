// The matching engine: finds the knowledge-base entry for a value and
// builds an explanation from its templates.
//
// Lookup rules (the KB files rely on them):
// - Entries are grouped by kind. Within a kind, entries with more scope
//   fields are tried first; ties keep the order of the KB files.
// - A string match is a case-insensitive comparison with the trimmed value.
//   A regex match runs re.exec(value); named groups feed the templates.
// - Every scope field set on an entry must match the query (see scopeOk).
//
// Imports keep the .ts extension so `node --test` runs this file as is.
import type {
  Entry,
  ExplainContext,
  Explanation,
  Kind,
  Node,
  Severity,
} from "./types.ts";
import { allEntries } from "./kb/index.ts";

/** What a lookup knows about where the value came from. */
export interface Query {
  header?: string;
  module?: string;
  fn?: string;
  node?: Node;
  continuation?: boolean;
  app?: string;
  experimental?: boolean;
}

export interface Match {
  entry: Entry;
  groups: Record<string, string>;
  value: string;
}

interface Compiled {
  entry: Entry;
  exact: string[];
  res: RegExp[];
  weight: number;
}

let tables: Map<Kind, Compiled[]> | null = null;
let source: Entry[] = allEntries;

/** Replaces the entries (tests only). */
export function useEntries(entries: Entry[]) {
  source = entries;
  tables = null;
}

function build() {
  const t = new Map<Kind, Compiled[]>();
  for (const entry of source) {
    const ms = Array.isArray(entry.match) ? entry.match : [entry.match];
    const c: Compiled = {
      entry,
      exact: ms
        .filter((m): m is string => typeof m === "string")
        .map((m) => m.trim().toLowerCase()),
      res: ms.filter((m): m is RegExp => m instanceof RegExp),
      weight: entry.scope
        ? Object.values(entry.scope).filter((v) => v !== undefined).length
        : 0,
    };
    const list = t.get(entry.kind) ?? [];
    list.push(c);
    t.set(entry.kind, list);
  }
  for (const list of t.values()) {
    // Array.prototype.sort is stable: equal weights keep the file order.
    list.sort((a, b) => b.weight - a.weight);
  }
  tables = t;
  return t;
}

function scopeOk(e: Entry, q: Query): boolean {
  const s = e.scope;
  if (e.kind === "diameter-result" && !!s?.experimental !== !!q.experimental)
    return false;
  if (!s) return true;
  if (s.header && s.header.toLowerCase() !== q.header?.toLowerCase())
    return false;
  if (s.module && s.module.toLowerCase() !== q.module?.toLowerCase())
    return false;
  if (s.fn && s.fn !== q.fn) return false;
  if (s.continuation && !q.continuation) return false;
  if (s.node && q.node) {
    const nodes = Array.isArray(s.node) ? s.node : [s.node];
    if (!nodes.includes(q.node)) return false;
  }
  if (s.app && q.app && s.app !== q.app) return false;
  return true;
}

/** Finds the first entry of a kind that matches value. */
export function lookup(
  kind: Kind,
  value: string,
  q: Query = {},
): Match | undefined {
  const list = (tables ?? build()).get(kind);
  if (!list) return undefined;
  const v = value.trim();
  const lower = v.toLowerCase();
  for (const c of list) {
    if (!scopeOk(c.entry, q)) continue;
    if (c.exact.includes(lower))
      return { entry: c.entry, groups: {}, value: v };
    for (const re of c.res) {
      re.lastIndex = 0;
      const m = re.exec(v);
      if (m) {
        const groups: Record<string, string> = {};
        for (const [k, g] of Object.entries(m.groups ?? {}))
          if (g !== undefined) groups[k] = g;
        return { entry: c.entry, groups, value: v };
      }
    }
  }
  return undefined;
}

/** Tries several candidate values in order (most specific first). */
export function lookupFirst(
  kind: Kind,
  values: string[],
  q: Query = {},
): Match | undefined {
  for (const v of values) {
    if (!v) continue;
    const m = lookup(kind, v, q);
    if (m) return m;
  }
  return undefined;
}

/** Fills {name} and {name|who} placeholders. */
export function render(
  tpl: string,
  vars: Record<string, string>,
  ctx: ExplainContext = {},
): string {
  return tpl.replace(
    /\{([A-Za-z_][\w]*)(?:\|(\w+))?\}/g,
    (_whole, name: string, filter?: string) => {
      // A group that did not take part in the match renders empty.
      const v =
        name === "node" ? (vars.node ?? ctx.node ?? "") : (vars[name] ?? "");
      if (filter === "who") return describeAddr(v, ctx);
      return v;
    },
  );
}

/** "10.62.0.244:5060" → "UE1 (10.62.0.244)" when the trace knows it. */
export function describeAddr(addr: string, ctx: ExplainContext = {}): string {
  const a = addr.trim();
  if (!a) return a;
  return ctx.who?.(a) ?? a;
}

const kindNames: Record<Kind, string> = {
  "sip-method": "SIP method",
  "sip-status": "SIP response code",
  "sip-header": "SIP header",
  "sip-param": "header parameter",
  "uri-param": "URI parameter",
  "option-tag": "option tag",
  "feature-tag": "feature tag",
  "sdp-line": "SDP line",
  "diameter-command": "Diameter command",
  "diameter-avp": "Diameter AVP",
  "diameter-result": "Diameter result code",
  n5: "N5 item",
  log: "log message",
  "log-field": "log field",
  sms: "SMS element",
  access: "access",
};

export function kindName(k: Kind) {
  return kindNames[k];
}

/** Builds an explanation from a match, or the honest unknown. */
export function toExplanation(
  kind: Kind,
  raw: string,
  m: Match | undefined,
  ctx: ExplainContext = {},
  extra: Record<string, string> = {},
): Explanation {
  if (!m)
    return {
      known: false,
      kind,
      title: "Not in the knowledge base yet",
      text: `This ${kindNames[kind]} has no explanation yet. The raw value is shown as it appeared.`,
      severity: "muted",
      facts: [],
      raw,
    };
  const vars: Record<string, string> = {
    value: m.value,
    ...extra,
    ...m.groups,
  };
  const e = m.entry;
  const facts: Explanation["facts"] = [];
  for (const [k, label] of Object.entries(e.fields ?? {})) {
    if (vars[k]) facts.push({ label, value: vars[k] });
  }
  return {
    known: true,
    id: e.id,
    kind,
    title: render(e.title, vars, ctx),
    text: render(e.text, vars, ctx),
    severity: e.severity ?? "info",
    action: e.action && render(e.action, vars, ctx),
    source: e.source,
    where: e.where,
    facts,
    raw,
  };
}

/** Looks up one value and builds its explanation. */
export function explain(
  kind: Kind,
  value: string,
  ctx: ExplainContext = {},
  q: Query = {},
): Explanation {
  return toExplanation(kind, value, lookup(kind, value, q), ctx);
}

/** Explains a SIP status: "<code> <reason>", then "<code>", then "4xx". */
export function explainStatus(
  code: number,
  reason = "",
  ctx: ExplainContext = {},
): Explanation {
  const full = `${code} ${reason}`.trim();
  const m = lookupFirst("sip-status", [
    full,
    String(code),
    `${Math.floor(code / 100)}xx`,
  ]);
  return toExplanation("sip-status", full, m, ctx, {
    code: String(code),
    reason,
  });
}

/** Explains a header parameter: "name=value", then "name"; header-scoped first. */
export function explainParam(
  kind: "sip-param" | "uri-param" | "feature-tag",
  name: string,
  value: string | undefined,
  header: string | undefined,
  ctx: ExplainContext = {},
): Explanation {
  const cands = value !== undefined ? [`${name}=${value}`, name] : [name];
  const m = lookupFirst(kind, cands, { header });
  return toExplanation(
    kind,
    value !== undefined ? `${name}=${value}` : name,
    m,
    ctx,
    { name, value: value ?? "" },
  );
}

/** Explains a Diameter result code from either table. */
export function explainResult(
  code: number,
  experimental: boolean,
  ctx: ExplainContext = {},
): Explanation {
  const m = lookup("diameter-result", String(code), { experimental });
  return toExplanation("diameter-result", String(code), m, ctx, {
    code: String(code),
  });
}

const sevRank: Record<Severity, number> = {
  muted: 0,
  ok: 1,
  info: 2,
  warn: 3,
  error: 4,
};

/** The more serious of two severities. */
export function worse(a: Severity, b: Severity): Severity {
  return sevRank[a] >= sevRank[b] ? a : b;
}
