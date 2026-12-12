// Component model: preprocess the component's cfg files the way Kamailio
// reads them, parse the active text into route blocks, and attach the
// inactive #!ifdef branches where they sit so the view can show them greyed.

import type { InactiveStmt, ModParam, RouteBlock, Span, Stmt } from "./ast.ts";
import { Parser } from "./parser.ts";
import { maskText, preprocess, type DefineInfo, type IncludeRef, type PreFile, type Region } from "./preproc.ts";

export interface FileModel {
  rel: string;
  text: string;
  pre: PreFile;
  routes: RouteBlock[];
  /** Inactive #!ifdef branches that couldn't be placed or parsed. */
  regions: Region[];
  partial: boolean;
}

export interface ComponentModel {
  component: string;
  entry: string;
  files: Map<string, FileModel>;
  /** Every route block: active ones first in reading order, then inactive ones. */
  routes: RouteBlock[];
  /** Active blocks by id (an inactive block appears only when there's no active one). */
  byId: Map<string, RouteBlock>;
  defines: DefineInfo[];
  includes: IncludeRef[];
  modparams: ModParam[];
  /** Spans the parser could not read as statements. */
  unparsed: Span[];
  order: string[];
}

export interface AnalyzeInput {
  component: string;
  /** The main cfg, relative to the component root (e.g. "kamailio_pcscf.cfg"). */
  entry: string;
  /** File texts by path relative to the component root. */
  files: Record<string, string>;
}

/** isScriptFile says whether a file is Kamailio script (cfg) rather than XML, lists or units. */
export function isScriptFile(rel: string) {
  return /\.cfg$/.test(rel);
}

export function analyze(input: AnalyzeInput): ComponentModel {
  const scripts: Record<string, string> = {};
  for (const [k, v] of Object.entries(input.files)) if (isScriptFile(k)) scripts[k] = v;
  const pre = preprocess(scripts, input.entry);
  const ids = { next: 1 };
  const files = new Map<string, FileModel>();
  const routes: RouteBlock[] = [];
  const inactiveRoutes: RouteBlock[] = [];
  const modparams: ModParam[] = [];
  const unparsed: Span[] = [];
  const order = [...pre.order, ...[...pre.files.keys()].filter((k) => !pre.order.includes(k))];

  for (const rel of order) {
    const pf = pre.files.get(rel)!;
    const active = maskText(pf.text, (n) => {
      const ls = pf.lines[n - 1];
      return !!ls && ls.active && !ls.directive;
    });
    const guards = pf.lines.map((l) => l.guards);
    const parsed = new Parser(active, { file: rel, ids, guards }).parseFile();
    const fm: FileModel = { rel, text: pf.text, pre: pf, routes: parsed.routes, regions: [], partial: parsed.partial };
    files.set(rel, fm);
    modparams.push(...parsed.modparams);

    for (const rg of pf.regions) {
      const text = maskText(pf.text, (n) => n >= rg.line && n <= rg.endLine && !pf.lines[n - 1]?.directive);
      const p = new Parser(text, { file: rel, ids, inactive: true }).parseStatements();
      const container = parsed.routes.find((r) => r.line < rg.line && r.endLine >= rg.endLine);
      if (p.routes.length && !container) {
        for (const r of p.routes) {
          r.guard = rg.guard;
          inactiveRoutes.push(r);
        }
        modparams.push(...p.modparams);
        continue;
      }
      if (!container) {
        modparams.push(...p.modparams);
        continue;
      }
      const node: InactiveStmt = {
        id: ids.next++,
        k: "inactive",
        file: rel,
        line: rg.line,
        endLine: rg.endLine,
        src: text.split("\n").slice(rg.line - 1, rg.endLine).join("\n"),
        guard: rg.guard,
        directive: rg.directive,
        body: p.stmts,
        partial: p.partial || p.routes.length > 0 || undefined,
        inactive: true,
      };
      insertRegion(container.body, node, container.line, container.endLine);
    }
    routes.push(...parsed.routes);
    walkRoutes(parsed.routes, (s) => {
      if (s.k === "unparsed" && s.src.trim()) unparsed.push({ file: rel, line: s.line, endLine: s.endLine, text: s.src });
    });
  }

  const byId = new Map<string, RouteBlock>();
  for (const r of routes) if (!byId.has(r.id)) byId.set(r.id, r);
  for (const r of inactiveRoutes) {
    if (!byId.has(r.id)) byId.set(r.id, r);
    const fm = files.get(r.file);
    fm?.routes.push(r);
  }
  for (const fm of files.values()) fm.routes.sort((a, b) => a.line - b.line);

  return {
    component: input.component,
    entry: input.entry,
    files,
    routes: [...routes, ...inactiveRoutes],
    byId,
    defines: [...pre.defines.values()].sort((a, b) => a.name.localeCompare(b.name)),
    includes: pre.includes,
    modparams,
    unparsed,
    order,
  };
}

type ListSpan = { list: Stmt[]; from: number; to: number };

function childLists(s: Stmt): ListSpan[] {
  switch (s.k) {
    case "if": {
      const out: ListSpan[] = [{ list: s.then, from: s.line, to: s.elseLine ?? s.endLine }];
      if (s.else) out.push({ list: s.else, from: s.elseLine ?? s.line, to: s.endLine });
      return out;
    }
    case "switch":
      return s.cases.map((c, i) => ({ list: c.body, from: c.line, to: (s.cases[i + 1]?.line ?? s.endLine + 1) - 1 }));
    case "while":
    case "block":
      return [{ list: s.body, from: s.line, to: s.endLine }];
    default:
      return [];
  }
}

/** insertRegion puts an inactive branch into the innermost statement list that encloses it. */
function insertRegion(list: Stmt[], node: InactiveStmt, from: number, to: number) {
  for (const s of list) {
    if (s.line <= node.line && s.endLine >= node.endLine) {
      const kids = childLists(s);
      // Pick the child list whose span holds the region; for if/else prefer the later one on overlap.
      const hit = [...kids].reverse().find((k) => k.from <= node.line && k.to >= node.endLine) ?? kids.find((k) => k.from <= node.line && k.to >= node.line);
      if (hit) {
        insertRegion(hit.list, node, hit.from, hit.to);
        return;
      }
    }
  }
  void from;
  void to;
  let i = list.findIndex((s) => s.line > node.line);
  if (i < 0) i = list.length;
  list.splice(i, 0, node);
}

/** walk visits statements depth-first, including inactive bodies unless told otherwise. */
export function walk(list: Stmt[], fn: (s: Stmt, inactive: boolean) => void, inactive = false, skipInactive = false) {
  for (const s of list) {
    fn(s, inactive || !!s.inactive);
    switch (s.k) {
      case "if":
        walk(s.then, fn, inactive, skipInactive);
        if (s.else) walk(s.else, fn, inactive, skipInactive);
        break;
      case "switch":
        for (const c of s.cases) walk(c.body, fn, inactive, skipInactive);
        break;
      case "while":
      case "block":
        walk(s.body, fn, inactive, skipInactive);
        break;
      case "inactive":
        if (!skipInactive) walk(s.body, fn, true, skipInactive);
        break;
    }
  }
}

export function walkRoutes(routes: RouteBlock[], fn: (s: Stmt, inactive: boolean, r: RouteBlock) => void, skipInactive = false) {
  for (const r of routes) walk(r.body, (s, ia) => fn(s, ia || !!r.inactive, r), !!r.inactive, skipInactive);
}

/** findRoute resolves a route() target the way Kamailio does (exact name, request routes by kind). */
export function findRoute(m: ComponentModel, name: string, kind: RouteBlock["kind"] = "route"): RouteBlock | undefined {
  return m.byId.get(`${kind}:${name}`);
}
