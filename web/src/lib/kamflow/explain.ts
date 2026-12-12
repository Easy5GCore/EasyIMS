// Token-level explanations: every part of a statement as shown in the flow
// panel (function, each argument by position, flags, defines, variables and
// their names, transformations, headers, methods, status codes, regexes,
// route targets, operators, keywords, literals) explained on its own, in
// the context of this component and route, plus a plain-English reading of
// whole conditions. Parts the knowledge base can't explain carry `missing`;
// the coverage test fails on any of them.

import type { Expr, IfStmt, RouteBlock, Stmt, SwitchStmt, WhileStmt } from "./ast.ts";
import { tokenize, type Token } from "./lexer.ts";
import { exprText } from "./parser.ts";
import { humanCond, humanPv } from "./humanize.ts";
import { walk, type ComponentModel } from "./model.ts";
import type { DefineInfo } from "./preproc.ts";
import { defineDoc, fnDoc, nameDoc, paramDoc, routeDoc, transformDocs, varDoc, type ArgAs, type NameDoc, type NameKind, type ParamDoc } from "./kb/index.ts";
import type { RouteKind } from "./kb/types.ts";

export type PartKind =
  | "fn"
  | "route"
  | "flag"
  | "define"
  | "pv"
  | "name"
  | "transform"
  | "header"
  | "method"
  | "code"
  | "regex"
  | "op"
  | "keyword"
  | "value";

export interface PartLink {
  label: string;
  /** A route id ("route:MO", "failure_route:X"). */
  route: string;
  file?: string;
  line?: number;
}

export interface Part {
  /** Unique within one explanation. */
  id: string;
  kind: PartKind;
  /** What sort of thing it is, shown before it: "Function", "Flag", "Header"... */
  cat: string;
  /** The text as written in the script. */
  text: string;
  /** Markdown: what it is or holds here. */
  summary?: string;
  /** More markdown paragraphs (where it's set, values, the class of variable...). */
  more?: string[];
  /** Its role as an argument: "Argument 2 of t_reply: ...". */
  role?: string;
  setting?: string;
  ref?: string;
  links?: PartLink[];
  /** Why no explanation could be found (used by the coverage test). */
  missing?: string;
  /** The full literal text (unquoted), when `text` is shortened. */
  raw?: string;
}

export interface Seg {
  text: string;
  part?: string;
}

export interface Explained {
  /** The source, split so each marked piece points at its part. */
  segs: Seg[];
  parts: Part[];
  /** One plain-English sentence for the whole statement or condition. */
  reading?: string;
}

export interface ExplainContext {
  model: ComponentModel;
  /** The route block the statement is in. */
  route?: RouteBlock;
}

/* ------------------------------------------------------------------ */
/* Small vocabularies                                                   */
/* ------------------------------------------------------------------ */

const KEYWORDS = new Set(["if", "else", "while", "switch", "case", "default", "exit", "drop", "return", "break", "route", "defined", "eq", "ne"]);
const CMP = new Set(["==", "!=", "=~", "!~", "<", ">", "<=", ">=", "eq", "ne"]);
const OPS = new Set(["==", "!=", "=~", "!~", "<", ">", "<=", ">=", "&&", "||", "!", "+", "-", "*", "/", "%", "|", "&", "^", "~", "=", ":=", "+=", "++", "--"]);
const PUNCT = new Set(["(", ")", "{", "}", "[", "]", ",", ";", ":", ".", "@", "?", "$"]);
const LOG_FNS = new Set(["xlog", "xnotice", "xinfo", "xdbg", "xerr", "xwarn", "xalert", "xcrit", "xbug", "log"]);
/** Functions whose route argument names a handler of another kind than a plain route. */
const ROUTE_ARG_KIND: Record<string, RouteKind> = {
  t_on_failure: "failure_route",
  t_on_reply: "onreply_route",
  t_on_branch: "branch_route",
  t_on_branch_failure: "failure_route",
};
const FLAG_FNS = new Set(["setflag", "resetflag", "isflagset", "setbflag", "resetbflag", "isbflagset", "setsflag", "resetsflag", "issflagset"]);
const FLAG_SETTERS = new Set(["setflag", "setbflag", "setsflag"]);
const FLAG_CLEARERS = new Set(["resetflag", "resetbflag", "resetsflag"]);
/** Pseudo-variables whose value is a SIP status code. */
const CODE_PVS = new Set(["$rs", "$T_reply_code", "$T_rpl($rs)", "$(T_rpl($rs))"]);

/** Transformations whose arguments are described in words here. */
function transformArgs(tr: string): string | undefined {
  const [name, ...a] = splitTop(tr, ",");
  const ord = (n: string) => {
    const i = Number(n);
    if (!Number.isFinite(i)) return `the field whose index is ${n}`;
    if (i < 0) return i === -1 ? "the last field" : `field ${-i} from the end`;
    return `field ${i + 1} (index ${i})`;
  };
  const sep = (s?: string) => (s === undefined ? "" : s === " " ? "a space" : s === "," ? "a comma" : s === ";" ? "a semicolon" : s === "." ? "a dot" : s === "/" ? "a slash" : s === "<" ? "\"<\"" : `"${s}"`);
  switch (name) {
    case "s.select":
      return a.length >= 2 ? `splits the value at ${sep(a.slice(1).join(","))} and takes ${ord(a[0])}` : undefined;
    case "s.substr": {
      if (a.length < 2) return undefined;
      const len = a[1] === "0" ? "to the end" : `${a[1]} characters`;
      return `takes ${len} starting at offset ${a[0]} (0 is the first character)`;
    }
    case "line.at":
      return a[0] !== undefined ? `takes line ${a[0]} (0 is the first line)` : undefined;
    case "line.sw":
      return a[0] !== undefined ? `takes the first line that starts with "${a.join(",")}"` : undefined;
    case "param.value":
      return a[0] !== undefined ? `takes the value of the parameter "${a.join(",")}"` : undefined;
    case "s.corehash":
      return a[0] !== undefined ? `hashes the value the way Kamailio's core does and returns a slot number below ${a[0]}` : undefined;
    default:
      return undefined;
  }
}

/** splitTop splits on a separator outside (), [], {} and quotes. */
function splitTop(s: string, sepCh: string): string[] {
  const out: string[] = [];
  let depth = 0;
  let cur = "";
  let q = "";
  for (let i = 0; i < s.length; i++) {
    const c = s[i];
    if (q) {
      cur += c;
      if (c === "\\") {
        cur += s[++i] ?? "";
        continue;
      }
      if (c === q) q = "";
      continue;
    }
    if (c === '"') q = c;
    if ("([{".includes(c)) depth++;
    if (")]}".includes(c)) depth--;
    if (c === sepCh && depth === 0) {
      out.push(cur);
      cur = "";
      continue;
    }
    cur += c;
  }
  out.push(cur);
  return out;
}

/** matchClose returns the index of the bracket closing the one at i. */
function matchClose(s: string, i: number): number {
  const open = s[i];
  const close = open === "(" ? ")" : open === "[" ? "]" : "}";
  let depth = 0;
  let q = "";
  for (let j = i; j < s.length; j++) {
    const c = s[j];
    if (q) {
      if (c === "\\") j++;
      else if (c === q) q = "";
      continue;
    }
    if (c === '"') q = c;
    else if (c === open) depth++;
    else if (c === close) {
      depth--;
      if (depth === 0) return j;
    }
  }
  return s.length - 1;
}

/* ------------------------------------------------------------------ */
/* Model facts: flags, defines, routes                                  */
/* ------------------------------------------------------------------ */

interface FlagUse {
  route: string;
  routeTitle: string;
  file: string;
  line: number;
  fn: string;
  inactive: boolean;
}
interface ModelFacts {
  flagUses: Map<string, FlagUse[]>;
  defines: Map<string, DefineInfo>;
  /** subst/substdef names, longest first (they replace text inside strings). */
  substs: string[];
}

const factsCache = new WeakMap<ComponentModel, ModelFacts>();

function routeLabel(r: RouteBlock) {
  return r.kind === "request_route" ? "request_route" : r.kind === "route" ? r.name : `${r.kind}[${r.name}]`;
}

function facts(m: ComponentModel): ModelFacts {
  let f = factsCache.get(m);
  if (f) return f;
  const defines = new Map(m.defines.map((d) => [d.name, d]));
  const flagUses = new Map<string, FlagUse[]>();
  const valueOf = (e?: Expr) => (e && (e.t === "id" || e.t === "num" || e.t === "str") ? e.v : undefined);
  for (const r of m.routes) {
    walk(
      r.body,
      (s, inactive) => {
        const calls: { name: string; args: Expr[] }[] = [];
        if (s.k === "call") calls.push({ name: s.name, args: s.args });
        const exprs = s.k === "if" || s.k === "while" ? [s.cond] : s.k === "assign" ? [s.rhs] : s.k === "call" ? s.args : [];
        const visit = (e: Expr) => {
          if (e.t === "call") {
            calls.push({ name: e.name, args: e.args });
            e.args.forEach(visit);
          } else if (e.t === "un" || e.t === "paren") visit(e.e);
          else if (e.t === "bin") {
            visit(e.l);
            visit(e.r);
          }
        };
        exprs.forEach(visit);
        for (const c of calls) {
          if (!FLAG_FNS.has(c.name)) continue;
          const v = valueOf(c.args[0]);
          if (!v) continue;
          const key = flagKey(v, defines);
          const list = flagUses.get(key) ?? [];
          list.push({ route: r.id, routeTitle: routeLabel(r), file: s.file, line: s.line, fn: c.name, inactive: inactive || !!r.inactive });
          flagUses.set(key, list);
        }
      },
      !!r.inactive,
    );
  }
  const substs = m.defines
    .filter((d) => d.kind === "subst" || d.kind === "substdef")
    .map((d) => d.name)
    .filter((n) => /^[A-Za-z_][A-Za-z0-9_]{2,}$/.test(n))
    .sort((a, b) => b.length - a.length);
  f = { flagUses, defines, substs };
  factsCache.set(m, f);
  return f;
}

/** flagKey names a flag by its number when known, so FLT_NAT and 3 meet. */
function flagKey(v: string, defines: Map<string, DefineInfo>): string {
  if (/^\d+$/.test(v)) return v;
  const d = defines.get(v);
  return d?.value && /^\d+$/.test(d.value.trim()) ? d.value.trim() : v;
}

/** The name a numbered flag has in this component (FLT_NAT for 3). */
function flagName(n: string, defines: Map<string, DefineInfo>): string | undefined {
  for (const d of defines.values()) if (/^FL[TB]_/.test(d.name) && d.value?.trim() === n && d.active) return d.name;
  return undefined;
}

/* ------------------------------------------------------------------ */
/* The explainer                                                        */
/* ------------------------------------------------------------------ */

interface ArgCtx {
  fn: string;
  index: number;
  param?: ParamDoc;
  as: ArgAs;
  nargs: number;
  /** The argument values as written (for codes next to reasons). */
  args: string[];
}

interface ValCtx {
  arg?: ArgCtx;
  /** The other side of a comparison, and the operator. */
  partner?: Token;
  op?: string;
  /** The variable an assignment writes. */
  lhs?: string;
}

const ordinal = (i: number) => `${i + 1}`;

class Builder {
  segs: Seg[] = [];
  parts = new Map<string, Part>();
  readonly ctx: ExplainContext;
  readonly component: string;
  readonly routeName?: string;
  readonly f: ModelFacts;

  constructor(ctx: ExplainContext) {
    this.ctx = ctx;
    this.component = ctx.model.component;
    this.routeName = ctx.route ? (ctx.route.kind === "request_route" ? "" : ctx.route.name) : undefined;
    this.f = facts(ctx.model);
  }

  nd(type: NameKind, name: string): NameDoc | undefined {
    return nameDoc(type, name, { component: this.component, route: this.routeName });
  }

  add(p: Part): string {
    const prev = this.parts.get(p.id);
    if (!prev) this.parts.set(p.id, p);
    return p.id;
  }
  seg(text: string, part?: string) {
    if (!text) return;
    const last = this.segs[this.segs.length - 1];
    if (last && last.part === part && part === undefined) last.text += text;
    else this.segs.push({ text, part });
  }

  roleOf(a?: ArgCtx): string | undefined {
    if (!a) return undefined;
    const n = a.fn;
    if (!a.param) return undefined;
    return `Argument ${ordinal(a.index)} of \`${n}\` (${a.param.name}): ${a.param.doc}`;
  }
  argId(a?: ArgCtx) {
    return a ? `${a.fn}#${a.index}:` : "";
  }

  /** A part for an argument that has no doc for its position. */
  argMissing(a: ArgCtx): string | undefined {
    if (a.param) return undefined;
    const fd = fnDoc(a.fn, this.component);
    if (!fd) return undefined; // the function itself is reported
    return `no explanation for argument ${ordinal(a.index)} of ${a.fn}`;
  }

  /* ---------------- names: one NameDoc → a part ---------------- */

  namePart(type: NameKind, name: string, text: string, cat: string, kind: PartKind, a?: ArgCtx, extra?: Partial<Part>): string {
    const d = this.nd(type, name);
    const more: string[] = [];
    if (d?.details) more.push(d.details);
    if (d?.values) more.push("Values: " + Object.entries(d.values).map(([k, v]) => `\`${k}\` ${v}`).join("; ") + ".");
    return this.add({
      id: `${this.argId(a)}${type}:${name}`,
      kind,
      cat,
      text,
      summary: d?.summary,
      more: [...more, ...(extra?.more ?? [])],
      role: this.roleOf(a),
      setting: d?.setting,
      ref: d?.ref,
      links: extra?.links,
      missing: d ? (a ? this.argMissing(a) : undefined) : `no ${type} entry for "${name}"`,
    });
  }

  /* ---------------- functions ---------------- */

  fnPart(name: string): string {
    const l = fnDoc(name, this.component);
    const more: string[] = [];
    if (l?.overload) more.push(l.overload);
    if (l?.doc.returns) more.push(`Returns: ${l.doc.returns}`);
    return this.add({
      id: `fn:${name}`,
      kind: "fn",
      cat: l ? `Function · ${l.doc.module}` : "Function",
      text: name,
      summary: l?.doc.summary,
      more,
      missing: l ? undefined : `no function entry for ${name}`,
    });
  }

  /* ---------------- routes ---------------- */

  routePart(target: string, text: string, kind: RouteKind, a?: ArgCtx): string {
    const id = `${kind}:${target}`;
    const r = this.ctx.model.byId.get(id);
    const d = routeDoc(this.component, kind, target);
    const label = kind === "route" ? target : `${kind}[${target}]`;
    let missing: string | undefined;
    let summary = d ? `**${d.title}.** ${firstPara(d.purpose)}` : undefined;
    const more: string[] = [];
    if (!r) {
      // Not loaded on this site: defined only in an #!ifdef branch that is off,
      // or the name exists only as a block of another kind.
      const other = [...this.ctx.model.byId.values()].find((x) => x.name === target && x.kind !== kind);
      if (d) more.push(`No ${label} is loaded with this site's defines: it is written inside an #!ifdef branch that is off, so this reference only matters when that branch is on.`);
      else if (other) {
        const od = routeDoc(this.component, other.kind, other.name);
        summary = `No ${label} is defined in these scripts; the only block with this name is ${other.kind === "route" ? `route[${target}]` : `${other.kind}[${target}]`}${od ? ` (${od.title})` : ""}, which is a different kind of block.`;
        more.push("Kamailio keeps request routes, reply routes and failure routes apart, so this call does not reach that block.");
      } else missing = `route ${label} is not defined in this component`;
    } else if (!d) missing = `no route entry for ${label}`;
    else if (a) missing = this.argMissing(a);
    return this.add({
      id: `${this.argId(a)}route:${id}`,
      kind: "route",
      cat: kind === "route" ? "Route" : kind === "failure_route" ? "Failure route" : kind === "onreply_route" ? "Reply route" : kind === "branch_route" ? "Branch route" : "Route",
      text,
      summary,
      more,
      role: this.roleOf(a),
      links: r ? [{ label: `Open ${label}`, route: id, file: r.file, line: r.line }] : undefined,
      missing,
    });
  }

  /* ---------------- flags ---------------- */

  flagPart(v: string, text: string, a?: ArgCtx): string {
    const { defines, flagUses } = this.f;
    const key = flagKey(v, defines);
    const name = /^\d+$/.test(v) ? (flagName(v, defines) ?? v) : v;
    const d = this.nd("flag", name) ?? this.nd("flag", key);
    const def = defines.get(name);
    const more: string[] = [];
    if (d?.details) more.push(d.details);
    if (def?.value) more.push(`\`${name}\` is flag number **${def.value.trim()}** (\`#!define ${name} ${def.value.trim()}\`${def.definedAt ? ` in ${def.definedAt.file}:${def.definedAt.line}` : ""}).`);
    const uses = (flagUses.get(key) ?? []).filter((u) => !u.inactive);
    const sets = uses.filter((u) => FLAG_SETTERS.has(u.fn));
    const clears = uses.filter((u) => FLAG_CLEARERS.has(u.fn));
    const tests = uses.filter((u) => !FLAG_SETTERS.has(u.fn) && !FLAG_CLEARERS.has(u.fn));
    const where = (us: FlagUse[]) => [...new Set(us.map((u) => u.routeTitle))].join(", ");
    if (sets.length) more.push(`Set in: ${where(sets)}.`);
    if (clears.length) more.push(`Cleared in: ${where(clears)}.`);
    if (tests.length) more.push(`Tested in: ${where(tests)}.`);
    const mods = this.ctx.model.modparams.filter((p) => !p.inactive && (p.value === name || p.value === key) && /flag/i.test(p.param));
    if (mods.length) more.push(`Also read by modules: ${mods.map((p) => `${p.module} \`${p.param}\``).join(", ")}.`);
    const links: PartLink[] = [];
    const seen = new Set<string>();
    for (const u of [...sets, ...clears, ...tests]) {
      const k = `${u.route}:${u.fn}`;
      if (seen.has(k)) continue;
      seen.add(k);
      links.push({ label: `${FLAG_SETTERS.has(u.fn) ? "set" : FLAG_CLEARERS.has(u.fn) ? "cleared" : "tested"} in ${u.routeTitle}`, route: u.route, file: u.file, line: u.line });
    }
    return this.add({
      id: `${this.argId(a)}flag:${key}`,
      kind: "flag",
      cat: "Flag",
      text,
      summary: d?.summary,
      more,
      role: this.roleOf(a),
      setting: d?.setting,
      ref: d?.ref,
      links: links.slice(0, 12),
      missing: d ? (a ? this.argMissing(a) : undefined) : `no flag entry for ${name}`,
    });
  }

  /* ---------------- defines ---------------- */

  definePart(name: string, text: string, a?: ArgCtx, inString = false): string {
    const info = this.f.defines.get(name);
    const doc = defineDoc(name);
    const more: string[] = [];
    if (info) {
      const v = info.value?.trim();
      const kind = info.kind === "define" ? "#!define" : info.kind === "substdef" ? "#!substdef" : "#!subst";
      if (v !== undefined) more.push(`Value on this site: \`${maskDefine(name, v)}\` (${kind}${info.definedAt ? `, ${info.definedAt.file}:${info.definedAt.line}` : ""}).`);
      else if (info.active) more.push(`Defined without a value (${kind}${info.definedAt ? `, ${info.definedAt.file}:${info.definedAt.line}` : ""}).`);
      else more.push("Not defined on this site.");
      if (inString) more.push("Kamailio replaces this name inside strings when it reads the script, so the text above carries the value, not the name.");
    }
    return this.add({
      id: `${this.argId(a)}define:${name}`,
      kind: "define",
      cat: info?.kind === "subst" || info?.kind === "substdef" ? "Substitution" : "Define",
      text,
      summary: doc?.summary,
      more,
      role: this.roleOf(a),
      setting: doc?.setting,
      missing: doc ? (a ? this.argMissing(a) : undefined) : `no define entry for ${name}`,
    });
  }

  /* ---------------- pseudo-variables ---------------- */

  /** pv adds the segments and parts of one pseudo-variable token (with transformations). */
  pv(text: string, a?: ArgCtx) {
    const role = this.roleOf(a);
    let body = text;
    let wrapped = false;
    if (text.startsWith("$(") && text.endsWith(")")) {
      body = text.slice(2, -1);
      wrapped = true;
    } else body = text.slice(1);
    // Split body into base (name(...)?[...]?) and transformations {...}{...}
    let i = 0;
    while (i < body.length && /[A-Za-z0-9_]/.test(body[i])) i++;
    const cls = body.slice(0, i);
    let inner: string | undefined;
    let innerStart = -1;
    if (body[i] === "(") {
      const j = matchClose(body, i);
      inner = body.slice(i + 1, j);
      innerStart = i + 1;
      i = j + 1;
    }
    let index: string | undefined;
    if (body[i] === "[") {
      const j = matchClose(body, i);
      index = body.slice(i, j + 1);
      i = j + 1;
    }
    const trs: string[] = [];
    while (body[i] === "{") {
      const j = matchClose(body, i);
      trs.push(body.slice(i, j + 1));
      i = j + 1;
    }
    const base = `$${cls}${inner !== undefined ? `(${inner})` : ""}${index ?? ""}`;
    if (!cls) {
      // $$ or $? and other specials.
      const id = this.add(this.pvClassPart(text, text, role, a));
      this.seg(text, id);
      return;
    }
    const pre = wrapped ? "$(" : "$";
    const classId = this.add(this.pvClassPart(base, `$${cls}`, role, a));
    if (inner === undefined) {
      this.seg(pre + cls + (index ?? ""), classId);
    } else {
      this.seg(pre + cls + "(", classId);
      this.pvInner(cls, inner, a);
      this.seg(")" + (index ?? ""), classId);
      void innerStart;
    }
    for (const t of trs) this.transform(t);
    if (wrapped) this.seg(")", classId);
  }

  pvClassPart(base: string, text: string, role?: string, a?: ArgCtx): Part {
    const d = varDoc(base);
    const cls = /^\$\(?(\w+)/.exec(base)?.[1] ?? base;
    const simple = !base.includes("(");
    // Simple PVs ($ru, $si...) have their own entry; classes ($var(...)) are explained with their name.
    return {
      id: `${this.argId(a)}pv:${simple ? base : "$" + cls + "(…)"}`,
      kind: "pv",
      cat: simple ? "Variable" : "Variable class",
      text,
      summary: d ? d.summary : undefined,
      more: d?.details ? [d.details] : [],
      role,
      missing: d ? (a ? this.argMissing(a) : undefined) : `no variable entry for ${simple ? base : "$" + cls + "(...)"}`,
    };
  }

  /** pvInner explains what is inside $cls(...): a name, a key, a nested variable. */
  pvInner(cls: string, inner: string, a?: ArgCtx) {
    const nameKind = (k: NameKind, key: string, text: string, cat: string) => {
      const id = this.namePart(k, key, text, cat, "name");
      this.seg(text, id);
    };
    switch (cls) {
      case "var":
        return nameKind("var", inner, inner, "Script variable ($var)");
      case "avp": {
        const key = inner.replace(/^s:/, "");
        return nameKind("avp", key, inner, "AVP");
      }
      case "xavp": {
        const [n, ...rest] = inner.split("=>");
        nameKind("xavp", n, n, "xavp");
        if (rest.length) this.seg("=>" + rest.join("=>"));
        return;
      }
      case "dlg_var":
        return nameKind("dlgvar", inner, inner, "Dialog variable");
      case "shv":
        return nameKind("shv", inner, inner, "Shared variable");
      case "hdr":
      case "hdrc": {
        const id = this.headerPart(inner, inner, undefined);
        this.seg(inner, id);
        return;
      }
      case "httprhdr":
        return nameKind("httpheader", inner, inner, "HTTP header");
      case "shtitkey":
      case "shtitval":
      case "sdpitval":
        return nameKind("iterator", inner, inner, "Iterator");
      case "sht":
      case "shtex":
      case "shtinc":
      case "shtdec":
      case "shtcn":
      case "shtcv": {
        const k = inner.indexOf("=>");
        const table = k < 0 ? inner : inner.slice(0, k);
        const id = this.htablePart(table, table);
        this.seg(table, id);
        if (k >= 0) {
          this.seg("=>");
          this.keyText(inner.slice(k + 2));
        }
        return;
      }
      case "dbr": {
        const k = inner.indexOf("=>");
        const res = k < 0 ? inner : inner.slice(0, k);
        const id = this.namePart("sqlres", res, res, "SQL result", "name");
        this.seg(res, id);
        if (k >= 0) {
          const rest = inner.slice(k + 2);
          const cell = /^\[(.*),\s*(\d+)\]$/.exec(rest);
          const pid = this.add({
            id: `dbr:${rest}`,
            kind: "value",
            cat: "Result field",
            text: rest,
            summary: rest === "rows" ? "The number of rows the query returned." : rest === "cols" ? "The number of columns the query returned." : cell ? `The cell in row \`${cell[1]}\` (0 is the first row), column ${cell[2]} (0 is the first column of the SELECT).` : undefined,
            missing: rest === "rows" || rest === "cols" || cell ? undefined : `unknown $dbr field ${rest}`,
          });
          this.seg("=>");
          if (cell) {
            this.seg("[", pid);
            this.keyText(cell[1]);
            this.seg(`,${rest.slice(rest.lastIndexOf(",") + 1)}`, pid);
          } else this.seg(rest, pid);
        }
        return;
      }
      case "T_req":
      case "T_rpl":
      case "T_inv": {
        if (inner.startsWith("$")) {
          this.pv(inner, a ? { ...a } : undefined);
          return;
        }
        this.seg(inner);
        return;
      }
      case "_s": {
        this.formatText(inner, undefined);
        return;
      }
      case "utimef": {
        const pid = this.add({ id: `utimef:${inner}`, kind: "value", cat: "Time format", text: inner, summary: `A strftime pattern: ${strftimeWords(inner)}.` });
        this.seg(inner, pid);
        return;
      }
      default: {
        // Fixed keys: $uac_req(ouri), $expires(min), $TV(s), $nghttp2(path)...
        if (inner.startsWith("$")) {
          this.pv(inner);
          return;
        }
        const id = this.namePart("pvkey", `${cls}(${inner})`, inner, `$${cls} field`, "name");
        this.seg(inner, id);
      }
    }
  }

  /** keyText explains a key that mixes text and variables ($ci::start_time, mo::$ci). */
  keyText(text: string) {
    let i = 0;
    while (i < text.length) {
      const j = text.indexOf("$", i);
      if (j < 0) {
        this.keyLiteral(text.slice(i));
        break;
      }
      if (j > i) this.keyLiteral(text.slice(i, j));
      const end = pvEnd(text, j);
      this.pv(text.slice(j, end));
      i = end;
    }
  }
  keyLiteral(t: string) {
    if (!t) return;
    const id = this.add({ id: `key:${t}`, kind: "value", cat: "Key text", text: t, summary: `Literal text that is part of the key: \`${t}\`.` });
    this.seg(t, id);
  }

  transform(t: string) {
    const inner = t.slice(1, -1);
    const key = /^([a-z]+\.[a-z0-9_.]+)/.exec(inner)?.[1] ?? inner;
    const ds = transformDocs(t);
    const d = ds.find((x) => x.name.startsWith("{" + key));
    const words = transformArgs(inner);
    const more: string[] = [];
    if (d?.details) more.push(d.details);
    let missing = d ? undefined : `no transformation entry for {${key}}`;
    // {re.subst,/a/b/g}: the substitution itself is explained as a regex.
    if (key === "re.subst") {
      const expr = inner.slice("re.subst,".length);
      if (expr.startsWith("$")) {
        // The expression is held in a variable.
      } else {
        const r = this.nd("regex", expr);
        if (r) more.unshift(`The substitution \`${expr}\`: ${r.summary}`);
        else missing = missing ?? `no regex entry for ${expr}`;
      }
    }
    const id = this.add({
      id: `tr:${inner}`,
      kind: "transform",
      cat: "Transformation",
      text: t,
      summary: d ? d.summary + (words ? ` Here it ${words}.` : "") : undefined,
      more,
      missing,
    });
    // PVs inside a transformation's arguments are explained too.
    const pvIn = inner.indexOf("$");
    if (pvIn > 0 && key !== "re.subst") {
      this.seg("{" + inner.slice(0, pvIn), id);
      let i = pvIn;
      while (i < inner.length) {
        const j = inner.indexOf("$", i);
        if (j < 0) {
          this.seg(inner.slice(i), id);
          break;
        }
        if (j > i) this.seg(inner.slice(i, j), id);
        const end = pvEnd(inner, j);
        this.pv(inner.slice(j, end));
        i = end;
      }
      this.seg("}", id);
    } else if (key === "re.subst" && inner.slice(9).startsWith("$")) {
      this.seg("{re.subst,", id);
      this.pv(inner.slice(9));
      this.seg("}", id);
    } else this.seg(t, id);
  }

  /* ---------------- SIP things ---------------- */

  headerPart(name: string, text: string, a?: ArgCtx): string {
    return this.namePart("header", name.trim(), text, "Header", "header", a);
  }
  htablePart(name: string, text: string, a?: ArgCtx): string {
    const d = this.nd("htable", name);
    const def = this.ctx.model.modparams.find((p) => p.module === "htable" && p.param === "htable" && p.value.startsWith(name + "=>"));
    const more: string[] = [];
    if (d?.details) more.push(d.details);
    if (def) more.push(`Declared as \`${def.value}\` (${def.file}:${def.line}).`);
    return this.add({
      id: `${this.argId(a)}htable:${name}`,
      kind: "name",
      cat: "Hash table",
      text,
      summary: d?.summary,
      more,
      role: this.roleOf(a),
      missing: d ? (a ? this.argMissing(a) : undefined) : `no htable entry for ${name}`,
    });
  }
  codePart(code: string, text: string, a?: ArgCtx, http = false, extra?: string[]): string {
    const type: NameKind = http ? "httpcode" : "code";
    const d = this.nd(type, code);
    const std = d ? (typeof d.phrase === "string" ? d.phrase : d.phrase?.[0]) : undefined;
    const more: string[] = [];
    if (d?.details) more.push(d.details);
    if (extra) more.push(...extra);
    return this.add({
      id: `${this.argId(a)}${type}:${code}`,
      kind: "code",
      cat: http ? "HTTP status" : "SIP status",
      text,
      summary: d ? `${std ? `**${code} ${std}.** ` : ""}${d.summary}` : undefined,
      more,
      role: this.roleOf(a),
      ref: d?.ref,
      missing: d ? (a ? this.argMissing(a) : undefined) : `no ${http ? "HTTP" : "SIP"} status entry for ${code}`,
    });
  }
  regexPart(re: string, text: string, a?: ArgCtx, cat = "Regular expression"): string {
    const d = this.nd("regex", re);
    return this.add({
      id: `${this.argId(a)}regex:${re}`,
      kind: "regex",
      cat,
      text,
      summary: d?.summary,
      more: d?.details ? [d.details] : [],
      role: this.roleOf(a),
      setting: d?.setting,
      missing: d ? (a ? this.argMissing(a) : undefined) : `no regex entry for ${re}`,
    });
  }

  /** codesRegex explains a t_check_status pattern from the codes it matches. */
  codesPart(re: string, text: string, a?: ArgCtx): string {
    const alts = splitTop(re.replace(/^\^\((.*)\)\$$/, "$1").replace(/^\^(.*)\$$/, "$1"), "|");
    const words: string[] = [];
    const missingCodes: string[] = [];
    for (const raw of alts) {
      const alt = raw.replace(/^\((.*)\)$/, "$1");
      let m: RegExpExecArray | null;
      if (/^\d{3}$/.test(alt)) {
        const d = this.nd("code", alt);
        if (!d) missingCodes.push(alt);
        words.push(`${alt}${d && typeof d.phrase === "string" ? ` ${d.phrase}` : ""}`);
      } else if ((m = /^\[(\d)-(\d)\](?:\.\.|\[0-9\]\[0-9\])$/.exec(alt))) words.push(`any ${m[1]}xx to ${m[2]}xx`);
      else if ((m = /^(\d)(?:\.\.|\[0-9\]\[0-9\])$/.exec(alt))) words.push(`any ${m[1]}xx`);
      else if ((m = /^(\d)(\d)(?:\.|\[0-9\])$/.exec(alt))) words.push(`any ${m[1]}${m[2]}x`);
      else {
        const d = this.nd("regex", re);
        if (d) return this.regexPart(re, text, a, "Status-code pattern");
        missingCodes.push(alt);
      }
    }
    return this.add({
      id: `${this.argId(a)}codes:${re}`,
      kind: "code",
      cat: "Status-code pattern",
      text,
      summary: `Matches the reply status ${words.length > 1 ? "codes " : ""}${words.join(", ")}. The pattern is a regular expression matched against the whole three-digit code.`,
      role: this.roleOf(a),
      missing: missingCodes.length ? `no SIP status entry for ${missingCodes.join(", ")}` : a ? this.argMissing(a) : undefined,
    });
  }

  methodsPart(list: string, a?: ArgCtx) {
    const ms = list.split("|");
    ms.forEach((m, i) => {
      if (i) this.seg("|");
      const id = this.namePart("method", m.trim(), m, "SIP method", "method", a);
      this.seg(m, id);
    });
  }

  /* ---------------- strings ---------------- */

  /** formatText marks variables and substitution names inside a string. */
  formatText(v: string, a?: ArgCtx, roleId?: string) {
    let i = 0;
    let lit = "";
    const flush = () => {
      if (lit) this.substText(lit, roleId);
      lit = "";
    };
    while (i < v.length) {
      if (v[i] === "$" && (v[i + 1] === "(" || /[A-Za-z_]/.test(v[i + 1] ?? ""))) {
        flush();
        const end = pvEnd(v, i);
        this.pv(v.slice(i, end), a ? { ...a } : undefined);
        i = end;
        continue;
      }
      if (v[i] === "$" && v[i + 1] === "$") {
        lit += "$$";
        i += 2;
        continue;
      }
      lit += v[i];
      i++;
    }
    flush();
  }

  /** substText marks #!subst / #!substdef names inside literal text. */
  substText(t: string, roleId?: string) {
    const names = this.f.substs;
    if (!names.length) {
      this.seg(t, roleId);
      return;
    }
    const re = new RegExp(`\\b(${names.map(escapeRe).join("|")})\\b`, "g");
    let last = 0;
    for (const m of t.matchAll(re)) {
      if (m.index! > last) this.seg(t.slice(last, m.index), roleId);
      this.seg(m[0], this.definePart(m[0], m[0], undefined, true));
      last = m.index! + m[0].length;
    }
    if (last < t.length) this.seg(t.slice(last), roleId);
  }

  /** str explains one string token, by its argument role or its comparison partner. */
  str(tok: Token, raw: string, c: ValCtx) {
    const v = tok.v;
    const q = raw[0] === "'" ? "'" : '"';
    const a = c.arg;
    const as = a?.as;
    const open = () => this.seg(q);
    const close = () => this.seg(raw.endsWith(q) && raw.length > 1 ? q : "");
    // A value with a documented meaning for this parameter.
    if (a?.param?.values) {
      const known = a.param.values[v];
      const id = this.add({
        id: `${this.argId(a)}val:${v}`,
        kind: "value",
        cat: "Argument value",
        text: raw,
        summary: known,
        role: this.roleOf(a),
        missing: known === undefined ? `argument ${ordinal(a.index)} of ${a.fn}: value "${v}" is not listed` : undefined,
      });
      open();
      if (/\$[(A-Za-z]/.test(v)) this.formatText(v, a, id);
      else this.seg(v, id);
      close();
      return;
    }
    if (a && as && as !== "text") {
      switch (as) {
        case "route": {
          open();
          this.seg(v, this.routePart(v, v, ROUTE_ARG_KIND[a.fn] ?? "route", a));
          close();
          return;
        }
        case "flag":
          open();
          this.seg(v, this.flagPart(v, v, a));
          close();
          return;
        case "methods":
          open();
          this.methodsPart(v, a);
          close();
          return;
        case "header":
          open();
          if (v.startsWith("$")) this.formatText(v, a);
          else this.seg(v, this.headerPart(v, v, a));
          close();
          return;
        case "hfline": {
          open();
          const m = /^([A-Za-z][A-Za-z0-9-]*)(\s*:\s*)/.exec(v);
          if (m) {
            this.seg(m[1], this.headerPart(m[1], m[1], a));
            this.seg(m[2]);
            this.formatText(v.slice(m[0].length), undefined, this.textRole(a, v));
          } else this.formatText(v, a);
          close();
          return;
        }
        case "code":
        case "httpcode": {
          open();
          if (v.startsWith("$")) this.formatText(v, a);
          else this.seg(v, this.codePart(v, v, a, as === "httpcode", this.whyHere()));
          close();
          return;
        }
        case "codes":
          open();
          this.seg(v, this.codesPart(v, v, a));
          close();
          return;
        case "reason": {
          const code = a.args[a.index - 1];
          const d = code ? this.nd(a.fn.startsWith("nghttp2") || a.fn.startsWith("xhttp") ? "httpcode" : "code", code) : undefined;
          const std = d ? (typeof d.phrase === "string" ? d.phrase : d.phrase?.[0]) : undefined;
          const id = this.add({
            id: `${this.argId(a)}reason:${v}`,
            raw: v,
            kind: "value",
            cat: "Reason phrase",
            text: raw,
            summary: v
              ? `The human-readable text sent after the code${code ? ` ${code}` : ""}. ${std ? (std.toLowerCase() === v.toLowerCase() ? "This is the standard phrase." : `The standard phrase is "${std}"; EasyIMS words it to say why.`) : ""} Phones show or log it; nothing acts on it.`
              : "Empty: no reason text is sent.",
            role: this.roleOf(a),
            missing: this.argMissing(a),
          });
          open();
          if (/\$[(A-Za-z]/.test(v)) this.formatText(v, a, id);
          else this.substText(v, id);
          close();
          return;
        }
        case "profile":
          open();
          this.seg(v, this.namePart("profile", v, v, "Dialog profile", "name", a));
          close();
          return;
        case "htable":
          open();
          if (v.startsWith("$")) this.formatText(v, a);
          else this.seg(v, this.htablePart(v, v, a));
          close();
          return;
        case "htkey": {
          open();
          const k = v.indexOf("=>");
          const t = k < 0 ? v : v.slice(0, k);
          this.seg(t, this.htablePart(t, t, a));
          if (k >= 0) {
            this.seg("=>");
            const key = v.slice(k + 2);
            if (key.includes("$")) this.keyText(key);
            else this.seg(key, this.add({ id: `${this.argId(a)}lockkey:${key}`, kind: "value", cat: "Lock name", text: key, summary: `The key \`${key}\` in table \`${t}\`; its slot's lock is what is taken or released.` }));
          }
          close();
          return;
        }
        case "regex":
        case "subst":
          open();
          this.seg(v, this.regexPart(v, v, a, as === "subst" ? "Substitution" : "Regular expression"));
          close();
          return;
        case "level":
          open();
          this.seg(v, this.namePart("level", v, v, "Log level", "keyword", a));
          close();
          return;
        case "mime":
          open();
          this.seg(v, this.namePart("mime", v, v, "Content type", "name", a));
          close();
          return;
        case "usrloc":
        case "iterator":
        case "sqlcon":
        case "sqlres":
        case "json":
        case "sdp":
        case "stat":
        case "sql": {
          open();
          if (v.startsWith("$") && as !== "sql") this.formatText(v, a);
          else if (as === "json" && v.includes("$")) {
            const id = this.namePart("json", v.replace(/\$[^\].]+/g, "*"), v, "JSON path", "name", a);
            this.formatText(v, a, id);
          } else {
            const cat = { usrloc: "Location table", iterator: "Iterator", sqlcon: "Database connection", sqlres: "SQL result", json: "JSON path", sdp: "SDP line", stat: "Statistic", sql: "SQL query" }[as];
            // SDP lines are documented without their line ending.
            const key = as === "sdp" ? v.replace(/(\\r)?\\n$/, "") : v;
            this.seg(v, this.namePart(as, key, v, cat, "name", a));
          }
          close();
          return;
        }
        case "pvname":
        case "format": {
          open();
          this.formatText(v, a, this.textRole(a, v));
          close();
          return;
        }
        case "ms":
        case "s":
          open();
          this.seg(v, this.numberPart(v, a));
          close();
          return;
      }
    }
    if (a) {
      // A plain-text argument: its parameter doc explains it.
      open();
      this.formatText(v, a, this.textRole(a, v));
      close();
      return;
    }
    // Outside a call: comparison or assignment.
    const p = c.partner;
    if (c.op === "=~" || c.op === "!~") {
      open();
      this.seg(v, this.regexPart(v, v));
      close();
      return;
    }
    if (p?.type === "pv" || p?.type === "id") {
      const kind = this.partnerKind(p);
      if (kind) {
        open();
        this.seg(v, this.valuePart(kind, v, raw, p));
        close();
        return;
      }
    }
    open();
    this.substText(v, this.literalPart(v, raw, c));
    close();
  }

  /** textRole is the part for the literal text of an argument (its parameter's doc). */
  textRole(a: ArgCtx | undefined, v: string): string | undefined {
    if (!a) return undefined;
    return this.add({
      id: `${this.argId(a)}text`,
      raw: v,
      kind: "value",
      cat: `Argument ${ordinal(a.index)}`,
      text: v.length > 60 ? v.slice(0, 57) + "…" : v,
      summary: a.param ? a.param.doc : undefined,
      role: a.param ? `Argument ${ordinal(a.index)} of \`${a.fn}\` (${a.param.name}).` : undefined,
      missing: this.argMissing(a),
    });
  }

  literalPart(v: string, raw: string, c: ValCtx): string {
    const lit = this.nd("literal", v);
    const where = c.lhs ? ` assigned to \`${c.lhs}\`` : c.partner ? ` compared with \`${c.partner.v}\`` : "";
    return this.add({
      id: `lit:${v}`,
      raw: v,
      kind: "value",
      cat: lit ? "Value" : "Text",
      text: raw.length > 60 ? raw.slice(0, 57) + "…" : raw,
      summary: lit ? lit.summary : v === "" ? `An empty string${where}.` : `The literal text \`${v.length > 80 ? v.slice(0, 77) + "…" : v}\`${where}.`,
      more: lit?.details ? [lit.details] : [],
      setting: lit?.setting,
    });
  }

  /** partnerKind: what sort of value a variable or identifier holds, so a literal compared with it can be explained. */
  partnerKind(p: Token): { type: NameKind | "values"; doc?: NameDoc } | undefined {
    const v = p.v;
    if (p.type === "id") {
      if (v === "method") return { type: "method" };
      if (v === "status") return { type: "code" };
      if (v === "proto") return { type: "core" };
      return undefined;
    }
    if (v === "$rm" || v === "$T_req($rm)") return { type: "method" };
    if (CODE_PVS.has(v)) return { type: "code" };
    // A transformation ({s.len}, {s.select}...) changes what is compared, so the
    // variable's own values no longer apply; {s.int} and {s.trim} keep them.
    if (/\{/.test(v) && !/^\$\(\w+\([^)]*\)(\{s\.(int|trim)\})+\)$/.test(v)) return undefined;
    const d = this.pvNameDoc(v);
    if (d?.values) return { type: "values", doc: d };
    if (d?.valuesAs) return { type: d.valuesAs, doc: d };
    return undefined;
  }

  pvNameDoc(pv: string): NameDoc | undefined {
    const m = /^\$\(?(var|avp|dlg_var|shv|xavp)\(([^)]*)\)/.exec(pv);
    if (!m) {
      // Fixed-key variables ($uac_req(evtype), $jsonrpl(code)...) can document their values too.
      const k = /^\$\(?(\w+)\(([^()$]*)\)\)?$/.exec(pv);
      return k ? this.nd("pvkey", `${k[1]}(${k[2]})`) : undefined;
    }
    const type: NameKind = m[1] === "dlg_var" ? "dlgvar" : (m[1] as NameKind);
    const key = m[1] === "avp" ? m[2].replace(/^s:/, "") : m[1] === "xavp" ? m[2].split("=>")[0] : m[2];
    return this.nd(type, key);
  }

  valuePart(k: { type: NameKind | "values"; doc?: NameDoc }, v: string, raw: string, p: Token): string {
    if (k.type === "values") {
      const known = k.doc!.values![v];
      return this.add({
        id: `val:${p.v}=${v}`,
        kind: "value",
        cat: "Value",
        text: raw,
        summary: known !== undefined ? `\`${v}\`: ${known}` : undefined,
        missing: known === undefined ? `value "${v}" of ${p.v} is not listed` : undefined,
      });
    }
    if (k.type === "method") return this.namePart("method", v, raw, "SIP method", "method");
    if (k.type === "code") return this.codePart(v, raw);
    if (k.type === "httpcode") return this.codePart(v, raw, undefined, true);
    return this.namePart(k.type, v, raw, "Value", "value");
  }

  /* ---------------- numbers ---------------- */

  numberPart(v: string, a?: ArgCtx): string {
    const n = Number(v);
    let words: string | undefined;
    if (a?.as === "ms" && Number.isFinite(n)) words = `${v} milliseconds${n >= 1000 ? ` (${fmtSeconds(n / 1000)})` : ""}.`;
    if (a?.as === "s" && Number.isFinite(n)) words = `${v} seconds${n >= 60 ? ` (${fmtSeconds(n)})` : ""}.`;
    return this.add({
      id: `${this.argId(a)}num:${v}`,
      kind: "value",
      cat: a?.as === "ms" || a?.as === "s" ? "Duration" : "Number",
      text: v,
      summary: words ?? (a?.param ? a.param.doc : `The number ${v}.`),
      role: this.roleOf(a),
      missing: a ? this.argMissing(a) : undefined,
    });
  }

  num(tok: Token, c: ValCtx) {
    const v = tok.v;
    const a = c.arg;
    if (a) {
      if (a.param?.values) {
        const known = a.param.values[v];
        this.seg(
          v,
          this.add({
            id: `${this.argId(a)}val:${v}`,
            kind: "value",
            cat: "Argument value",
            text: v,
            summary: known,
            role: this.roleOf(a),
            missing: known === undefined ? `argument ${ordinal(a.index)} of ${a.fn}: value ${v} is not listed` : undefined,
          }),
        );
        return;
      }
      if (a.as === "flag") return this.seg(v, this.flagPart(v, v, a));
      if (a.as === "code" || a.as === "httpcode") return this.seg(v, this.codePart(v, v, a, a.as === "httpcode", this.whyHere()));
      return this.seg(v, this.numberPart(v, a));
    }
    const p = c.partner;
    if (p && (p.type === "pv" || p.type === "id")) {
      const kind = this.partnerKind(p);
      if (kind) return this.seg(v, this.valuePart(kind, v, v, p));
    }
    this.seg(v, this.add({ id: `num:${v}`, kind: "value", cat: "Number", text: v, summary: c.lhs ? `The number ${v}, assigned to \`${c.lhs}\`.` : p ? `The number ${v}, compared with \`${p.v}\`.` : `The number ${v}.` }));
  }

  /* ---------------- identifiers ---------------- */

  ident(tok: Token, c: ValCtx) {
    const v = tok.v;
    const a = c.arg;
    if (a?.as === "flag" || (/^FL[TB]_/.test(v) && !a)) return this.seg(v, this.flagPart(v, v, a));
    if (a?.as === "route") return this.seg(v, this.routePart(v, v, ROUTE_ARG_KIND[a.fn] ?? "route", a));
    if (this.f.defines.has(v)) return this.seg(v, this.definePart(v, v, a));
    if (KEYWORDS.has(v)) return this.seg(v, this.namePart("keyword", v, v, "Keyword", "keyword"));
    const core = this.nd("core", v);
    if (core) return this.seg(v, this.namePart("core", v, v, "Core name", "keyword"));
    // Core expression names documented as functions (uri, myself, src_ip, status, proto).
    const cf = fnDoc(v, this.component);
    if (cf && cf.doc.module === "core") {
      return this.seg(
        v,
        this.add({ id: `core:${v}`, kind: "keyword", cat: "Core name", text: v, summary: cf.doc.summary, more: [cf.overload, cf.doc.details].filter((x): x is string => !!x) }),
      );
    }
    if (c.partner && (c.partner.v === "proto" || c.partner.v === "af")) return this.seg(v, this.namePart("core", v, v, "Core name", "keyword"));
    // A define this site leaves unset (the code around it is in an inactive branch).
    if (/^[A-Z][A-Z0-9_]+$/.test(v) && defineDoc(v)) return this.seg(v, this.definePart(v, v, a));
    // Unknown identifier: a define this site doesn't set, or a core name the KB lacks.
    this.seg(v, this.add({ id: `id:${v}`, kind: "value", cat: "Name", text: v, missing: `unknown name ${v} (not a define on this site, not a core name in the KB)` }));
  }

  op(v: string) {
    const word = v === "eq" ? "==" : v === "ne" ? "!=" : v;
    this.seg(v, this.namePart("op", word, v, "Operator", "op"));
  }

  /* ---------------- why a reply is sent here ---------------- */

  stmt?: Stmt;
  whyHere(): string[] | undefined {
    if (!this.stmt || !this.ctx.route) return undefined;
    const path = conditionsTo(this.ctx.route.body, this.stmt.id);
    if (!path?.length) return undefined;
    const lines = path.map((p) => `- ${p.text}`);
    return [`Sent here when:\n${lines.join("\n")}`, ...(this.stmt.comment ? [`The script's comment: “${this.stmt.comment}”`] : [])];
  }

  /* ---------------- main walk ---------------- */

  /**
   * source explains a piece of script text token by token. `lhs` is set for
   * assignments; `caseOf` explains a switch case value against the switch.
   */
  source(src: string, opts: { lhs?: string } = {}) {
    const toks: Token[] = [];
    // A minus right after an operator, "(" or "," (or at the start) belongs to the number: -1.
    for (const t of tokenize(src)) {
      if (t.type === "eof") continue;
      const prev = toks[toks.length - 1];
      if (t.type === "num" && prev?.type === "op" && prev.v === "-" && prev.e === t.s) {
        const before = toks[toks.length - 2];
        if (!before || (before.type === "op" && before.v !== ")") || (before.type === "id" && CMP.has(before.v))) {
          toks[toks.length - 1] = { ...t, v: "-" + t.v, s: prev.s };
          continue;
        }
      }
      toks.push(t);
    }
    type Frame = { kind: "call"; a: ArgCtx } | { kind: "paren" };
    const stack: Frame[] = [];
    let pendingCall: { name: string; args: string[] } | undefined;
    let pos = 0;
    const gap = (t: Token) => {
      if (t.s > pos) this.seg(src.slice(pos, t.s));
      pos = t.e;
    };
    const operand = (i: number): Token | undefined => {
      const t = toks[i];
      return t && (t.type === "pv" || t.type === "str" || t.type === "num" || t.type === "id") ? t : undefined;
    };
    const partnerOf = (i: number): { partner?: Token; op?: string } => {
      const prev = toks[i - 1];
      const next = toks[i + 1];
      const isCmp = (t?: Token) => !!t && (t.type === "op" || t.type === "id") && CMP.has(t.v);
      if (isCmp(prev)) return { partner: operand(i - 2), op: prev!.v };
      if (isCmp(next)) return { partner: operand(i + 2), op: next!.v };
      return {};
    };
    // Arguments of each call, as written (for codes next to reasons).
    const argTexts = (i: number): string[] => {
      const out: string[] = [];
      let depth = 0;
      let cur = "";
      for (let j = i + 1; j < toks.length; j++) {
        const t = toks[j];
        if (t.type === "op" && (t.v === "(" || t.v === "[")) depth++;
        if (t.type === "op" && (t.v === ")" || t.v === "]")) {
          if (depth === 0) break;
          depth--;
        }
        if (t.type === "op" && t.v === "," && depth === 0) {
          out.push(cur);
          cur = "";
          continue;
        }
        cur += t.type === "str" ? t.v : src.slice(t.s, t.e);
      }
      out.push(cur);
      return out.filter((x, k) => x !== "" || k < out.length - 1 || out.length > 1);
    };

    for (let i = 0; i < toks.length; i++) {
      const t = toks[i];
      gap(t);
      const raw = src.slice(t.s, t.e);
      const top = stack[stack.length - 1];
      const arg = top?.kind === "call" ? top.a : undefined;
      const next = toks[i + 1];
      if (t.type === "id" && next?.type === "op" && next.v === "(" && !KEYWORDS.has(t.v)) {
        this.seg(raw, this.fnPart(t.v));
        pendingCall = { name: t.v, args: argTexts(i + 1) };
        continue;
      }
      if (t.type === "id" && t.v === "route" && next?.v === "(") {
        this.seg(raw, this.namePart("keyword", "route", raw, "Keyword", "keyword"));
        pendingCall = { name: "route", args: argTexts(i + 1) };
        continue;
      }
      if (t.type === "op") {
        if (t.v === "(") {
          if (pendingCall) {
            const name = pendingCall.name;
            const nargs = pendingCall.args.length;
            stack.push({ kind: "call", a: this.argCtx(name, 0, nargs, pendingCall.args) });
            pendingCall = undefined;
          } else stack.push({ kind: "paren" });
          this.seg(raw);
          continue;
        }
        if (t.v === ")") {
          stack.pop();
          this.seg(raw);
          continue;
        }
        if (t.v === "," && top?.kind === "call") {
          top.a = this.argCtx(top.a.fn, top.a.index + 1, top.a.nargs, top.a.args);
          this.seg(raw);
          continue;
        }
        if (OPS.has(t.v)) {
          this.op(t.v);
          continue;
        }
        if (PUNCT.has(t.v)) {
          this.seg(raw);
          continue;
        }
        this.seg(raw);
        continue;
      }
      if (t.type === "id" && (t.v === "eq" || t.v === "ne")) {
        this.op(t.v);
        continue;
      }
      // route(NAME): the target.
      if (arg?.fn === "route" && (t.type === "id" || t.type === "str")) {
        const q = t.type === "str" ? raw[0] : "";
        if (q) this.seg(q);
        this.seg(t.v, this.routePart(t.v, t.v, "route"));
        if (q) this.seg(q);
        continue;
      }
      const pc = arg ? {} : partnerOf(i);
      const c: ValCtx = { arg, partner: pc.partner, op: pc.op, lhs: opts.lhs };
      if (t.type === "pv") this.pv(raw, arg);
      else if (t.type === "str") this.str(t, raw, c);
      else if (t.type === "num") this.num(t, c);
      else if (t.type === "id") this.ident(t, c);
    }
    if (pos < src.length) this.seg(src.slice(pos));
  }

  argCtx(fn: string, index: number, nargs: number, args: string[]): ArgCtx {
    let param: ParamDoc | undefined;
    if (fn === "route") return { fn, index, as: "route", nargs, args };
    // t_relay_to(flags): a single numeric argument is the flags, not a proxy.
    const pi = fn === "t_relay_to" && nargs === 1 && /^(0x)?[0-9a-fA-F]+$/.test(args[0] ?? "") ? 1 : index;
    // Log functions: one argument is the format alone.
    if (LOG_FNS.has(fn) && nargs === 1) {
      const ps = fnDoc(fn, this.component)?.doc.params ?? [];
      param = ps.find((p) => p.name === "format" || p.as === "format") ?? paramDoc(fn, pi, this.component);
    } else param = paramDoc(fn, pi, this.component);
    return { fn, index, param, as: param?.as ?? "text", nargs, args };
  }
}

function pvEnd(s: string, i: number): number {
  // s[i] === "$"
  let j = i + 1;
  if (s[j] === "(") return matchClose(s, j) + 1;
  while (j < s.length && /[A-Za-z0-9_]/.test(s[j])) j++;
  if (s[j] === "(") j = matchClose(s, j) + 1;
  if (s[j] === "[") j = matchClose(s, j) + 1;
  return j;
}

function escapeRe(s: string) {
  return s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

function maskDefine(name: string, v: string) {
  if (/PASS|SECRET|TOKEN|KEY\b/i.test(name)) return "••••••";
  return v.replace(/(:\/\/[^:/@\s"]+:)[^@\s"]+@/g, "$1••••••@");
}

function firstPara(md: string) {
  const p = md.split(/\n\n/)[0];
  return p.length > 420 ? p.slice(0, 417).replace(/\s+\S*$/, "") + "…" : p;
}

function fmtSeconds(s: number) {
  if (s < 60) return `${+s.toFixed(3)} s`;
  if (s < 3600) return `${+(s / 60).toFixed(2)} min`;
  return `${+(s / 3600).toFixed(2)} h`;
}

function strftimeWords(f: string) {
  const map: Record<string, string> = { "%a": "weekday", "%d": "day", "%b": "month", "%Y": "year", "%H": "hour", "%M": "minute", "%S": "second", "%Z": "time zone" };
  const ws = [...f.matchAll(/%[A-Za-z]/g)].map((m) => map[m[0]] ?? m[0]);
  return `the current time as ${ws.join(", ")} (e.g. "Sat, 12 Dec 2026 10:15:00")`;
}

/* ------------------------------------------------------------------ */
/* Conditions on the way to a statement                                 */
/* ------------------------------------------------------------------ */

export interface PathStep {
  stmt: IfStmt | SwitchStmt | WhileStmt;
  branch: string;
  text: string;
}

/** conditionsTo lists the decisions (and their outcome) that lead to a statement inside a route body. */
export function conditionsTo(body: Stmt[], id: number): PathStep[] | undefined {
  const search = (list: Stmt[], acc: PathStep[]): PathStep[] | undefined => {
    for (const s of list) {
      if (s.id === id) return acc;
      switch (s.k) {
        case "if": {
          const y = search(s.then, [...acc, { stmt: s, branch: "yes", text: humanCond(s.cond) }]);
          if (y) return y;
          if (s.else) {
            const n = search(s.else, [...acc, { stmt: s, branch: "no", text: humanCond(s.cond, true) }]);
            if (n) return n;
          }
          break;
        }
        case "switch":
          for (const c of s.cases) {
            const r = search(c.body, [...acc, { stmt: s, branch: c.isDefault ? "default" : `case ${c.value}`, text: c.isDefault ? `${s.exprSrc} matches no other case` : `${s.exprSrc} is ${c.value}` }]);
            if (r) return r;
          }
          break;
        case "while": {
          const r = search(s.body, [...acc, { stmt: s, branch: "yes", text: `while ${humanCond(s.cond)}` }]);
          if (r) return r;
          break;
        }
        case "block":
        case "inactive": {
          const r = search(s.body, acc);
          if (r) return r;
          break;
        }
      }
    }
    return undefined;
  };
  return search(body, []);
}

/* ------------------------------------------------------------------ */
/* Plain-English readings                                               */
/* ------------------------------------------------------------------ */

function strip(e: Expr): Expr {
  return e.t === "paren" ? strip(e.e) : e;
}

/** readCond turns a condition into a clause, using the knowledge base's phrases where it has them. */
export function readCond(e: Expr, ctx: ExplainContext, neg = false): string {
  const comp = ctx.model.component;
  const route = ctx.route ? (ctx.route.kind === "request_route" ? "" : ctx.route.name) : undefined;
  const x = strip(e);
  const nd = (t: NameKind, n: string) => nameDoc(t, n, { component: comp, route });
  const phrase = (d: NameDoc | undefined, n: boolean): string | undefined => {
    if (!d?.phrase) return undefined;
    if (Array.isArray(d.phrase)) return d.phrase[n ? 1 : 0];
    return n ? `not: ${d.phrase}` : d.phrase;
  };
  const pvWords = (pv: string): string => {
    const m = /^\$\(?(var|avp|dlg_var|shv)\(([^)]*)\)\)?$/.exec(pv);
    if (m) {
      const type: NameKind = m[1] === "dlg_var" ? "dlgvar" : (m[1] as NameKind);
      const d = nd(type, m[1] === "avp" ? m[2].replace(/^s:/, "") : m[2]);
      if (d?.phrase && typeof d.phrase === "string") return d.phrase;
    }
    return humanPv(pv);
  };
  switch (x.t) {
    case "un":
      if (x.op === "!") return readCond(x.e, ctx, !neg);
      break;
    case "bin": {
      if (x.op === "&&" || x.op === "||") {
        const op = (x.op === "&&") !== neg ? "and" : "or";
        const part = (y: Expr) => {
          const s = readCond(y, ctx, neg);
          const inner = strip(y);
          return inner.t === "bin" && (inner.op === "&&" || inner.op === "||") && inner.op !== x.op ? `(${s})` : s;
        };
        return `${part(x.l)} ${op} ${part(x.r)}`;
      }
      const l = strip(x.l);
      const r = strip(x.r);
      if ((x.op === "==" || x.op === "!=") && l.t === "pv" && (r.t === "num" || r.t === "str")) {
        const m = /^\$\(?(var|avp|dlg_var|shv)\(([^)]*)\)\)?$/.exec(l.v);
        if (m) {
          const type: NameKind = m[1] === "dlg_var" ? "dlgvar" : (m[1] as NameKind);
          const d = nd(type, m[1] === "avp" ? m[2].replace(/^s:/, "") : m[2]);
          const meaning = d?.values?.[r.v];
          const is = (x.op === "==") !== neg;
          if (meaning) return `${pvWords(l.v)} ${is ? "is" : "is not"} ${r.v} (${meaning})`;
          if (d?.phrase && typeof d.phrase === "string") return `${d.phrase} ${is ? "is" : "is not"} ${r.t === "str" ? (r.v === "" ? "empty" : `"${r.v}"`) : r.v}`;
        }
      }
      break;
    }
    case "call": {
      const a0 = x.args[0] ? strip(x.args[0]) : undefined;
      if ((x.name === "isflagset" || x.name === "isbflagset") && a0 && (a0.t === "id" || a0.t === "num")) {
        const f = facts(ctx.model);
        const name = a0.t === "num" ? (flagName(a0.v, f.defines) ?? a0.v) : a0.v;
        const p = phrase(nd("flag", name), neg);
        if (p) return p;
      }
      const fd = fnDoc(x.name, comp)?.doc;
      if (fd?.reads) {
        const words = x.args.map((a) => {
          const s = strip(a);
          return s.t === "str" || s.t === "num" || s.t === "id" ? s.v : s.t === "pv" ? pvWords(s.v) : exprText(s);
        });
        return fd.reads[neg ? 1 : 0].replace(/\{(\d+)\}/g, (_, n) => words[Number(n)] ?? "");
      }
      break;
    }
    case "pv": {
      const m = /^\$\(?(var|avp|dlg_var|shv)\(([^)]*)\)\)?$/.exec(x.v);
      if (m) {
        const type: NameKind = m[1] === "dlg_var" ? "dlgvar" : (m[1] as NameKind);
        const d = nd(type, m[1] === "avp" ? m[2].replace(/^s:/, "") : m[2]);
        if (d?.phrase && typeof d.phrase === "string") return neg ? `${d.phrase} is empty or 0` : `${d.phrase} is set (not empty, not 0)`;
      }
      break;
    }
  }
  return humanCond(x, neg);
}

const cap = (s: string) => (s ? s[0].toUpperCase() + s.slice(1) : s);

/* ------------------------------------------------------------------ */
/* Entry points                                                         */
/* ------------------------------------------------------------------ */

/** stmtSource is the text shown for a statement (the header only for if/while/switch). */
export function stmtSource(s: Stmt): string {
  switch (s.k) {
    case "if":
    case "while":
      return s.condSrc;
    case "switch":
      return s.exprSrc;
    case "assign":
      return `${s.lhs} ${s.op} ${s.rhsSrc}`.trim();
    default:
      return s.src.replace(/;\s*$/, "");
  }
}

/** explainStmt explains every part of one statement, in its route. */
export function explainStmt(s: Stmt, ctx: ExplainContext): Explained {
  const b = new Builder(ctx);
  b.stmt = s;
  const src = stmtSource(s);
  let reading: string | undefined;
  switch (s.k) {
    case "if":
      b.source(src);
      reading = `True when ${readCond(s.cond, ctx)}.`;
      break;
    case "while":
      b.source(src);
      reading = `Repeats while ${readCond(s.cond, ctx)}.`;
      break;
    case "switch": {
      b.seg("switch", b.namePart("keyword", "switch", "switch", "Keyword", "keyword"));
      b.seg(" (");
      b.source(src);
      b.seg(")");
      // The case values, explained against the switched expression.
      const t = tokenize(s.exprSrc).filter((x) => x.type !== "eof");
      const subject = t.length === 1 ? t[0] : undefined;
      for (const c of s.cases) {
        if (c.isDefault || c.value === undefined) continue;
        b.seg("\n");
        b.seg("case ", b.namePart("keyword", "case", "case", "Keyword", "keyword"));
        const vt = tokenize(c.value).filter((x) => x.type !== "eof")[0];
        if (!vt) continue;
        const raw = c.value;
        if (vt.type === "num" || (vt.type === "op" && vt.v === "-")) {
          const v = raw.replace(/\s+/g, "");
          b.num({ ...vt, v }, { partner: subject, op: "==" });
        } else if (vt.type === "str") b.str(vt, `"${vt.v}"`, { partner: subject, op: "==" });
        else b.seg(raw);
        b.seg(":");
      }
      reading = `Goes to the case whose value equals ${subject?.type === "pv" ? (b.pvNameDoc(subject.v)?.phrase && typeof b.pvNameDoc(subject.v)?.phrase === "string" ? (b.pvNameDoc(subject.v)!.phrase as string) : humanPv(subject.v)) : s.exprSrc}.`;
      break;
    }
    case "assign":
      b.pv(s.lhs);
      b.seg(" ");
      b.op(s.op);
      if (s.rhsSrc) {
        b.seg(" ");
        b.source(s.rhsSrc, { lhs: s.lhs });
      }
      reading = `Sets ${humanPv(s.lhs)}${s.op === "+=" ? " (appending)" : ""}.`;
      break;
    case "route":
      b.source(src);
      break;
    case "exit":
    case "drop":
    case "break":
      b.source(src);
      break;
    case "return": {
      const m = /^return\s*\(?\s*(-?\d+)?/.exec(src);
      b.seg("return", b.namePart("keyword", "return", "return", "Keyword", "keyword"));
      const rest = src.replace(/^return/, "");
      const n = m?.[1];
      if (n !== undefined) {
        const i = rest.indexOf(n);
        b.seg(rest.slice(0, i));
        b.seg(
          n,
          b.add({
            id: `ret:${n}`,
            kind: "value",
            cat: "Return value",
            text: n,
            summary:
              n === "0"
                ? "0 stops the whole script here, like `exit`: nothing after the calling route runs either."
                : Number(n) > 0
                  ? `${n} (positive): the route call counts as **true**, so \`if (route(...))\` takes its yes branch; the caller can read the value in \`$retcode\`.`
                  : `${n} (negative): the route call counts as **false**, so \`if (route(...))\` takes its no branch; the caller can read the value in \`$retcode\`.`,
          }),
        );
        b.seg(rest.slice(i + n.length));
      } else b.seg(rest);
      break;
    }
    case "call":
      b.source(src);
      break;
    default:
      b.seg(src);
  }
  decorateLiterals(b);
  return { segs: b.segs, parts: [...b.parts.values()], reading: reading ? cap(reading) : undefined };
}

/**
 * decorateLiterals attaches "literal" entries (values that come from site
 * settings, matched by text and scoped to a route) to the literal parts
 * they describe: regexes, codes, numbers, texts, transformations.
 */
function decorateLiterals(b: Builder) {
  for (const p of b.parts.values()) {
    if (p.kind !== "value" && p.kind !== "regex" && p.kind !== "code" && p.kind !== "transform") continue;
    const key = p.raw ?? (p.text.length > 1 && /^["']/.test(p.text) && p.text.endsWith(p.text[0]) ? p.text.slice(1, -1) : p.text);
    const d = b.nd("literal", key);
    if (!d) continue;
    p.setting ??= d.setting;
    p.ref ??= d.ref;
    if (!p.summary || p.missing) p.summary = d.summary;
    else if (p.summary !== d.summary && !p.more?.includes(d.summary)) p.more = [d.summary, ...(p.more ?? [])];
    if (d.details && !p.more?.includes(d.details)) p.more = [...(p.more ?? []), d.details];
    // A literal entry explains a pattern the regex list lacks.
    if (p.missing && /^no regex entry/.test(p.missing)) p.missing = undefined;
  }
}

/** explainRouteHeader explains a route block's own name (event routes, handlers). */
export function routeHeaderPart(r: RouteBlock, model: ComponentModel): Part {
  const d = routeDoc(model.component, r.kind, r.name);
  return {
    id: `hdr:${r.id}`,
    kind: "route",
    cat: r.kind,
    text: r.header,
    summary: d ? `**${d.title}.** ${firstPara(d.purpose)}` : undefined,
    missing: d ? undefined : `no route entry for ${r.kind}[${r.name}]`,
  };
}
