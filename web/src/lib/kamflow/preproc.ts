// Kamailio cfg preprocessor, evaluated the way Kamailio reads a component:
// start at the main cfg, follow include_file/import_file in place, keep a
// define table, and decide every #!ifdef/#!ifndef/#!else branch. Inactive
// branches are kept (as regions) so the flow view can show them greyed.

export interface Loc {
  file: string;
  line: number;
}

export interface DefineInfo {
  name: string;
  value?: string;
  /** Defined when the scripts are read (in effect at the end of the main pass). */
  active: boolean;
  /** "subst" defines (#!substdef) also replace text inside strings. */
  kind: "define" | "substdef" | "subst";
  definedAt?: Loc;
  /** "##!define NAME": written but commented out (how EasyIMS turns a feature off). */
  commentedAt?: Loc;
  /** #!ifdef / #!ifndef lines that test it. */
  usedAt: (Loc & { directive: string })[];
}

export interface LineState {
  active: boolean;
  directive?: boolean;
  /** Active #!ifdef guards around this line, innermost last, e.g. ["WITH_IPSEC"]. */
  guards?: string[];
}

export interface Region {
  file: string;
  /** First and last line of the inactive branch (directive lines excluded at the edges). */
  line: number;
  endLine: number;
  directiveLine: number;
  directive: string;
  /** Human label of the condition the branch needs, e.g. "WITH_N5" or "not WITH_RX". */
  guard: string;
}

export interface IncludeRef extends Loc {
  kind: "include_file" | "import_file";
  target: string;
  resolved?: string;
  active: boolean;
}

export interface PreFile {
  rel: string;
  text: string;
  lines: LineState[];
  regions: Region[];
  /** Reached from the main cfg through includes. */
  reached: boolean;
}

export interface PreResult {
  files: Map<string, PreFile>;
  defines: Map<string, DefineInfo>;
  includes: IncludeRef[];
  /** Files in the order Kamailio reads them. */
  order: string[];
}

const directiveRe = /^\s*#!([a-z]+)\b\s*(.*)$/;
const includeRe = /^\s*(include_file|import_file)\s+"([^"]+)"/;
const substRe = /^"?(.)(.*?)\1(.*?)\1[a-z]*"?$/;

export function splitLines(text: string): string[] {
  return text.replace(/\r\n?/g, "\n").split("\n");
}

function dirname(p: string) {
  const i = p.lastIndexOf("/");
  return i < 0 ? "" : p.slice(0, i);
}

/** resolveInclude finds the file an include names, relative to the including file or the component root. */
export function resolveInclude(target: string, from: string, files: Map<string, string> | Record<string, string>): string | undefined {
  const has = (p: string) => (files instanceof Map ? files.has(p) : Object.prototype.hasOwnProperty.call(files, p));
  const keys = files instanceof Map ? [...files.keys()] : Object.keys(files);
  const norm = (p: string) => p.replace(/^\.\//, "").replace(/\/\.\//g, "/");
  const candidates: string[] = [];
  if (!target.startsWith("/")) {
    const d = dirname(from);
    if (d) candidates.push(norm(`${d}/${target}`));
    candidates.push(norm(target));
  }
  for (const c of candidates) if (has(c)) return c;
  // Absolute paths (/etc/kamailio_pcscf/route/mo.cfg) and anything else: match by suffix.
  const suffix = target.replace(/^\/+/, "");
  const parts = suffix.split("/");
  for (let n = parts.length; n >= 1; n--) {
    const tail = parts.slice(parts.length - n).join("/");
    const hit = keys.find((k) => k === tail || k.endsWith("/" + tail));
    if (hit) return hit;
  }
  return undefined;
}

interface Frame {
  /** This branch's own condition result. */
  cond: boolean;
  /** Whether the enclosing code was active. */
  parent: boolean;
  name: string;
  negate: boolean;
  line: number;
  directive: string;
  inElse: boolean;
}

export function preprocess(files: Record<string, string>, entry: string): PreResult {
  const texts = new Map(Object.entries(files));
  const out: PreResult = { files: new Map(), defines: new Map(), includes: [], order: [] };
  const defs = new Map<string, string | undefined>();

  const info = (name: string): DefineInfo => {
    let d = out.defines.get(name);
    if (!d) {
      d = { name, active: false, kind: "define", usedAt: [] };
      out.defines.set(name, d);
    }
    return d;
  };

  const run = (rel: string, chain: string[], record: boolean) => {
    const text = texts.get(rel) ?? "";
    const src = splitLines(text);
    const pf: PreFile = out.files.get(rel) ?? { rel, text, lines: [], regions: [], reached: record };
    if (record) {
      pf.reached = true;
      pf.lines = [];
      pf.regions = [];
      if (!out.order.includes(rel)) out.order.push(rel);
    }
    out.files.set(rel, pf);
    const stack: Frame[] = [];
    const isActive = () => stack.every((f) => f.cond);
    let regionStart: { line: number; frame: Frame } | undefined;
    const label = (f: Frame) => {
      const pos = f.inElse ? f.negate : !f.negate;
      return pos ? f.name : `not ${f.name}`;
    };
    const openRegion = (line: number, f: Frame) => {
      regionStart = { line, frame: f };
    };
    const closeRegion = (endLine: number) => {
      if (!regionStart) return;
      const f = regionStart.frame;
      pf.regions.push({
        file: rel,
        line: regionStart.line + 1,
        endLine,
        directiveLine: regionStart.line,
        directive: src[regionStart.line - 1]?.trim() ?? "",
        guard: label(f),
      });
      regionStart = undefined;
    };

    for (let i = 0; i < src.length; i++) {
      const lineNo = i + 1;
      const raw = src[i];
      const m = directiveRe.exec(raw);
      const before = isActive();
      if (m) {
        const [, kw, restRaw] = m;
        const rest = restRaw.trim();
        const name = rest.split(/\s+/)[0] ?? "";
        switch (kw) {
          case "ifdef":
          case "ifndef":
          case "ifexp": {
            const negate = kw === "ifndef";
            const has = kw === "ifexp" ? false : defs.has(name);
            const f: Frame = { cond: negate ? !has : has, parent: before, name: kw === "ifexp" ? rest : name, negate, line: lineNo, directive: raw.trim(), inElse: false };
            stack.push(f);
            if (record && kw !== "ifexp") info(name).usedAt.push({ file: rel, line: lineNo, directive: raw.trim() });
            if (before && !f.cond) openRegion(lineNo, f);
            break;
          }
          case "else": {
            const f = stack[stack.length - 1];
            if (!f) break;
            const wasActive = isActive();
            if (wasActive) {
              // The if-branch was active: the else-branch is not.
              f.cond = !f.cond;
              f.inElse = true;
              if (f.parent) openRegion(lineNo, f);
            } else {
              if (f.parent && regionStart && regionStart.frame === f) closeRegion(lineNo - 1);
              f.cond = !f.cond;
              f.inElse = true;
            }
            break;
          }
          case "endif": {
            const f = stack.pop();
            if (f && f.parent && !f.cond && regionStart?.frame === f) closeRegion(lineNo - 1);
            break;
          }
          case "define":
          case "trydef":
          case "redefine":
          case "defexp":
          case "defenv":
          case "trydefenv":
          case "defexps": {
            if (!name) break;
            if (!before) {
              // Written in an inactive branch: list it as off.
              if (record && /^[A-Za-z_]\w*$/.test(name)) info(name);
              break;
            }
            if (kw === "trydef" && defs.has(name)) break;
            const value = rest.slice(name.length).trim() || undefined;
            defs.set(name, value);
            if (record) {
              const d = info(name);
              d.value = value;
              d.definedAt ??= { file: rel, line: lineNo };
            }
            break;
          }
          case "undef": {
            if (before && name) defs.delete(name);
            break;
          }
          case "subst":
          case "substdef":
          case "substdefs": {
            if (!before) break;
            const sm = substRe.exec(rest);
            if (sm) {
              const [, , match, repl] = sm;
              if (kw !== "subst") defs.set(match, repl);
              if (record) {
                const d = info(match);
                d.kind = kw === "subst" ? "subst" : "substdef";
                d.value = repl;
                d.definedAt ??= { file: rel, line: lineNo };
              }
            }
            break;
          }
        }
        if (record) pf.lines.push({ active: before, directive: true });
        continue;
      }
      if (record) {
        const guards = stack.filter((f) => f.cond).map(label);
        pf.lines.push({ active: before, guards: guards.length ? guards : undefined });
        // "##!define NAME": a feature written but switched off.
        const cm = /^\s*##+!define\s+([A-Za-z_][A-Za-z0-9_]*)/.exec(raw);
        if (cm && before) {
          const d = info(cm[1]);
          d.commentedAt ??= { file: rel, line: lineNo };
        }
      }
      if (!before) continue;
      const inc = includeRe.exec(raw);
      if (inc) {
        const target = inc[2];
        const resolved = resolveInclude(target, rel, texts);
        if (record) out.includes.push({ file: rel, line: lineNo, kind: inc[1] as IncludeRef["kind"], target, resolved, active: true });
        if (resolved && !chain.includes(resolved) && chain.length < 12) run(resolved, [...chain, resolved], record);
      }
    }
    // Unterminated #!ifdef at end of file: close the open region.
    if (regionStart) closeRegion(src.length);
  };

  if (texts.has(entry)) run(entry, [entry], true);
  const finalDefs = new Map(defs);
  // Files not reached from the main cfg: read on their own with the final define set.
  for (const rel of texts.keys()) {
    if (out.files.has(rel) && out.files.get(rel)!.reached) continue;
    defs.clear();
    for (const [k, v] of finalDefs) defs.set(k, v);
    run(rel, [rel], true);
    out.files.get(rel)!.reached = false;
  }
  for (const [name, d] of out.defines) d.active = finalDefs.has(name) || (d.kind === "subst" && !!d.definedAt);
  // Inactive include lines are useful too (e.g. route/xmlrpc.cfg behind WITH_XMLRPC).
  for (const [rel, pf] of out.files) {
    const src = splitLines(pf.text);
    pf.lines.forEach((ls, i) => {
      if (ls.active || ls.directive) return;
      const inc = includeRe.exec(src[i]);
      if (inc) out.includes.push({ file: rel, line: i + 1, kind: inc[1] as IncludeRef["kind"], target: inc[2], resolved: resolveInclude(inc[2], rel, texts), active: false });
    });
  }
  return out;
}

/** maskText keeps the lines the predicate accepts and blanks the rest, so line numbers stay put. */
export function maskText(text: string, keep: (line: number) => boolean): string {
  return splitLines(text)
    .map((l, i) => (keep(i + 1) ? l : ""))
    .join("\n");
}
