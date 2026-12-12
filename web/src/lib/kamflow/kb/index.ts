// The routing-flow knowledge base: merges every content module in kb/ and
// answers lookups. Content modules export plain data (arrays or records of
// FnDoc, RouteDoc, VarDoc, DefineDoc) under any name; entries are told
// apart by shape, so a new file is picked up without touching this one.

import type { ArgAs, Component, DefineDoc, FnDoc, NameDoc, NameKind, ParamDoc, RouteDoc, RouteKind, VarDoc } from "./types.ts";

export type { ArgAs, Component, DefineDoc, FnDoc, NameDoc, NameKind, ParamDoc, RouteDoc, RouteKind, VarDoc };

export interface Kb {
  fns: Map<string, FnDoc>;
  routes: RouteDoc[];
  vars: Map<string, VarDoc>;
  defines: Map<string, DefineDoc>;
  /** Named things by kind; several entries may share a name (per component, per route, patterns). */
  names: Map<NameKind, NameDoc[]>;
}

type Obj = Record<string, unknown>;
const str = (v: unknown) => typeof v === "string";

function classify(v: Obj): "fn" | "route" | "var" | "define" | "name" | undefined {
  if (str(v.type) && str(v.name) && str(v.summary)) return "name";
  if (str(v.component) && str(v.kind) && str(v.name) && str(v.title)) return "route";
  if (str(v.name) && str(v.module) && str(v.summary)) return "fn";
  if (str(v.name) && str(v.summary)) {
    const n = v.name as string;
    if (n.startsWith("$") || n.startsWith("{")) return "var";
    if (/^[A-Z][A-Z0-9_]*$/.test(n)) return "define";
  }
  return undefined;
}

/** buildKb merges content modules (or any nesting of arrays/records of entries). */
export function buildKb(modules: unknown[]): Kb {
  const kb: Kb = { fns: new Map(), routes: [], vars: new Map(), defines: new Map(), names: new Map() };
  const seen = new Set<unknown>();
  const visit = (v: unknown, depth: number) => {
    if (depth > 4 || v === null || typeof v !== "object" || seen.has(v)) return;
    seen.add(v);
    if (Array.isArray(v)) {
      for (const x of v) visit(x, depth + 1);
      return;
    }
    const o = v as Obj;
    const kind = classify(o);
    if (kind === "name") {
      const d = o as unknown as NameDoc;
      const list = kb.names.get(d.type) ?? [];
      list.push(d);
      kb.names.set(d.type, list);
    } else if (kind === "fn") {
      const d = o as unknown as FnDoc;
      const prev = kb.fns.get(d.name);
      // Merge duplicates: later files may only add per-component overloads.
      kb.fns.set(d.name, prev ? { ...prev, ...d, overloads: { ...prev.overloads, ...d.overloads } } : d);
    } else if (kind === "route") kb.routes.push(o as unknown as RouteDoc);
    else if (kind === "var") kb.vars.set((o.name as string).trim(), o as unknown as VarDoc);
    else if (kind === "define") kb.defines.set(o.name as string, o as unknown as DefineDoc);
    else for (const x of Object.values(o)) visit(x, depth + 1);
  };
  for (const m of modules) visit(m, 0);
  return kb;
}

function loadBundled(): unknown[] {
  try {
    // Vite inlines every content module; under node --test this throws and
    // the tests install the KB themselves (installKb).
    return Object.values(import.meta.glob(["./*.ts", "!./index.ts", "!./types.ts", "!./*.test.ts"], { eager: true }));
  } catch {
    return [];
  }
}

let current: Kb = buildKb(loadBundled());

/** installKb replaces the KB (tests load content modules from disk). */
export function installKb(k: Kb) {
  current = k;
}

export function getKb(): Kb {
  return current;
}

export interface FnLookup {
  doc: FnDoc;
  /** The component-specific meaning, when the KB has one. */
  overload?: string;
}

export function fnDoc(name: string, component?: string): FnLookup | undefined {
  const d = current.fns.get(name) ?? current.fns.get(name.toLowerCase()) ?? [...current.fns.values()].find((f) => f.name.toLowerCase() === name.toLowerCase());
  if (!d) return undefined;
  return { doc: d, overload: component ? d.overloads?.[component] : undefined };
}

export function routeDoc(component: string, kind: RouteKind, name: string): RouteDoc | undefined {
  const rs = current.routes.filter((r) => r.component === component);
  const k = (x: RouteKind) => (x === "reply_route" ? "onreply_route" : x === "request_route" ? "request_route" : x);
  return (
    rs.find((r) => k(r.kind) === k(kind) && r.name === name) ??
    rs.find((r) => k(r.kind) === k(kind) && r.name.toLowerCase() === name.toLowerCase()) ??
    // request_route written as "route" with an empty name, or the other way round.
    (kind === "request_route" ? rs.find((r) => (r.kind === "route" || r.kind === "request_route") && r.name === "") : undefined)
  );
}

/** pvKey normalises a pseudo-variable for lookup: "$avp(s:x)" → "$avp(...)" and the bare "$avp". */
function pvKeys(pv: string): string[] {
  const out = [pv];
  const t = /^\$\((\w+)/.exec(pv); // $(ru{...}) → $ru
  if (t) out.push("$" + t[1]);
  const m = /^\$(\w+)\(/.exec(pv.startsWith("$(") && t ? "$" + pv.slice(2) : pv);
  if (m) out.push(`$${m[1]}(...)`, `$${m[1]}(…)`, `$${m[1]}`, `$${m[1]}()`);
  return out;
}

export function varDoc(pv: string): VarDoc | undefined {
  for (const k of pvKeys(pv.trim())) {
    const d = current.vars.get(k);
    if (d) return d;
  }
  // Prefix match on the name before "(": "$sht(a=>b)" ↔ "$sht(table=>key)".
  const head = /^\$\(?(\w+)/.exec(pv)?.[1];
  if (head) for (const [k, d] of current.vars) if (/^\$(\w+)/.exec(k)?.[1] === head) return d;
  return undefined;
}

/** transformDocs finds explanations for the transformations inside a PV, e.g. {re.subst,...}. */
export function transformDocs(pv: string): VarDoc[] {
  const out: VarDoc[] = [];
  for (const m of pv.matchAll(/\{([a-z]+\.[a-z0-9_.]+)/g)) {
    const key = m[1];
    for (const [k, d] of current.vars) {
      if (k.startsWith("{" + key) && !out.includes(d)) out.push(d);
    }
  }
  return out;
}

export function defineDoc(name: string): DefineDoc | undefined {
  const d = current.defines.get(name);
  if (d) return d;
  // Flags are defines too (#!define FLT_NAT 3): fall back to their flag entry.
  const f = nameDoc("flag", name);
  return f ? { name, summary: f.summary, setting: f.setting } : undefined;
}

const CASELESS = new Set<NameKind>(["header", "httpheader", "method", "mime"]);

export interface NameContext {
  component?: string;
  /** The route block the name is used in ("" for request_route). */
  route?: string;
}

const compOk = (d: NameDoc, c?: string) => !d.component || !c || (Array.isArray(d.component) ? d.component.includes(c as Component) : d.component === c);

/**
 * nameDoc finds the explanation of a named thing. The most specific entry
 * wins: same route, then same component, then any; exact names before patterns.
 */
export function nameDoc(type: NameKind, name: string, ctx: NameContext = {}): NameDoc | undefined {
  const list = current.names.get(type);
  if (!list) return undefined;
  const eq = CASELESS.has(type) ? (a: string, b: string) => a.toLowerCase() === b.toLowerCase() : (a: string, b: string) => a === b;
  const hits: NameDoc[] = [];
  for (const d of list) {
    if (!compOk(d, ctx.component)) continue;
    if (d.route !== undefined && ctx.route !== undefined && d.route !== ctx.route) continue;
    if (d.route !== undefined && ctx.route === undefined) continue;
    if (d.pattern) {
      try {
        if (!new RegExp(`^(?:${d.name})$`, "s").test(name)) continue;
      } catch {
        continue;
      }
    } else if (!eq(d.name, name)) continue;
    hits.push(d);
  }
  const score = (d: NameDoc) => (d.route !== undefined ? 4 : 0) + (d.component ? 2 : 0) + (d.pattern ? 0 : 1);
  hits.sort((a, b) => score(b) - score(a));
  return hits[0];
}

/** paramDoc is the doc of the argument at position i (a `rest` entry covers later positions). */
export function paramDoc(fn: string, i: number, component?: string): ParamDoc | undefined {
  const ps = fnDoc(fn, component)?.doc.params;
  if (!ps?.length) return undefined;
  if (ps[i]) return ps[i];
  const last = ps[ps.length - 1];
  return last.rest ? last : undefined;
}
