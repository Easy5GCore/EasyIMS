// Run: npm --prefix web test   (node --test; Node strips the TS types)
// Coverage guarantee for the routing-flow explanations: every token of every
// statement in the three CSCF scripts and the MMTel TAS (internal/ims/templates/kamailio_*),
// in every #!ifdef branch and both sides of every Go-template [[if]], must
// have an explanation: functions and each argument by position, flags,
// defines, variables and their names, transformations, headers, methods,
// status codes, regexes, route targets, profiles, hash tables, operators,
// keywords and literals with a fixed meaning. The test lists what's missing.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { dirname, join, relative } from "node:path";
import { fileURLToPath } from "node:url";
import { analyze, walk, type ComponentModel } from "./model.ts";
import { Parser } from "./parser.ts";
import { explainStmt, stmtSource } from "./explain.ts";
import { buildKb, defineDoc, installKb, routeDoc } from "./kb/index.ts";
import type { RouteBlock, Stmt } from "./ast.ts";

const here = dirname(fileURLToPath(import.meta.url));
const TPL = join(here, "../../../../internal/ims/templates");
const ROLES = ["pcscf", "icscf", "scscf", "tas"] as const;

type Pick = "first" | "last";

/**
 * renderGo renders a [[ ]]-delimited Go template crudely. "first" takes the
 * first branch of every if; "last" takes the else branch (or nothing).
 */
/** Values the Go templates put into route code, by rendered line: they must be explained with their setting. */
const subs = new Map<string, { line: number; value: string; act: string }[]>();

function renderGo(src: string, pick: Pick, file = ""): string {
  let out = "";
  const put = (value: string, act: string) => {
    const line = out.split("\n").length;
    const list = subs.get(file) ?? [];
    if (!list.some((x) => x.line === line && x.value === value)) list.push({ line, value, act });
    subs.set(file, list);
    out += value;
  };
  const stack: { on: boolean; hasElse: boolean }[] = [];
  const emitting = () => stack.every((f) => f.on);
  const re = /\[\[(-?)\s*(.*?)\s*(-?)\]\]/gs;
  let last = 0;
  let trimNext = false;
  for (let m: RegExpExecArray | null; (m = re.exec(src)); ) {
    let text = src.slice(last, m.index);
    if (trimNext) text = text.replace(/^\s+/, "");
    if (m[1] === "-") text = text.replace(/\s+$/, "");
    if (emitting()) out += text;
    last = m.index + m[0].length;
    trimNext = m[3] === "-";
    const act = m[2];
    if (/^(if|with|range)\b/.test(act)) stack.push({ on: pick === "first", hasElse: false });
    else if (/^else\b/.test(act)) {
      const f = stack[stack.length - 1];
      f.hasElse = true;
      f.on = pick === "last";
    } else if (act === "end") stack.pop();
    else if (emitting()) {
      // Distinct, realistic placeholders so each templated value can be traced.
      if (/^secret\b/.test(act)) out += "REDACTED";
      else if (/Port/.test(act)) out += "5060";
      else if (/IP$/.test(act)) out += "192.0.2.10";
      else if (/Domain|Realm/.test(act)) out += "ims.mnc001.mcc001.3gppnetwork.org";
      else if (/^len\b.*IntlPrefix/.test(act)) put("3", act);
      else if (/^len\b.*TrunkPrefix/.test(act)) put("1", act);
      else if (/ResponseCode/.test(act)) put("380", act);
      else if (/ResponseReason/.test(act)) put("Emergency calls are not supported", act);
      else if (/EmergencyAlt/.test(act)) put("911|112", act);
      else if (/IntlPrefix/.test(act)) put("011", act);
      else if (/TrunkPrefix/.test(act)) put("8", act);
      else if (/CountryCode/.test(act)) put("44", act);
      else if (/NationalLength/.test(act)) put("10", act);
      else out += "1";
    }
  }
  let tail = src.slice(last);
  if (trimNext) tail = tail.replace(/^\s+/, "");
  if (emitting()) out += tail;
  return out;
}

function files(role: string, pick: Pick): Record<string, string> {
  const dir = join(TPL, `kamailio_${role}`);
  const out: Record<string, string> = {};
  const walkDir = (d: string) => {
    for (const n of readdirSync(d)) {
      const p = join(d, n);
      if (statSync(p).isDirectory()) walkDir(p);
      else {
        let rel = relative(dir, p);
        let text = readFileSync(p, "utf8");
        if (rel.endsWith(".tmpl")) {
          rel = rel.slice(0, -5);
          text = renderGo(text, pick, rel);
        }
        out[rel] = text;
      }
    }
  };
  walkDir(dir);
  return out;
}

/** Every route block of a file read with all its #!ifdef branches at once (directives blanked). */
function allBranches(text: string, rel: string): RouteBlock[] {
  const t = text
    .split("\n")
    .map((l) => (/^\s*#!/.test(l) ? "" : l))
    .join("\n");
  return new Parser(t, { file: rel, ids: { next: 100000 } }).parseFile().routes;
}

async function loadKb(): Promise<string[]> {
  const kbDir = join(here, "kb");
  const mods: unknown[] = [];
  const broken: string[] = [];
  for (const f of readdirSync(kbDir).filter((n) => n.endsWith(".ts") && !["index.ts", "types.ts"].includes(n) && !n.endsWith(".test.ts"))) {
    try {
      mods.push(await import(join(kbDir, f)));
    } catch (e) {
      broken.push(`${f}: ${(e as Error).message.split("\n")[0]}`);
    }
  }
  installKb(buildKb(mods));
  return broken;
}

test("explanations: every token of every CSCF script is explained", async () => {
  const broken = await loadKb();
  if (broken.length) console.log(`KB files that fail to load:\n  ${broken.join("\n  ")}`);
  // missing reason → first few places
  const missing = new Map<string, Set<string>>();
  const note = (why: string, where: string) => {
    const s = missing.get(why) ?? new Set();
    if (s.size < 3) s.add(where);
    missing.set(why, s);
  };
  let stmts = 0;
  let parts = 0;
  const badSegs: string[] = [];

  const check = (m: ComponentModel, r: RouteBlock) => {
    if (!routeDoc(m.component, r.kind, r.name)) note(`no route entry for ${m.component} ${r.kind}[${r.name}]`, `${r.file}:${r.line}`);
    walk(r.body, (s: Stmt) => {
      if (s.k === "inactive" || s.k === "unparsed" || s.k === "block") return;
      stmts++;
      const ex = explainStmt(s, { model: m, route: r });
      parts += ex.parts.length;
      const src = stmtSource(s);
      const joined = ex.segs.map((x) => x.text).join("");
      if (s.k !== "switch" && joined !== src && badSegs.length < 10) badSegs.push(`${m.component} ${s.file}:${s.line}\n  src:  ${src}\n  segs: ${joined}`);
      for (const p of ex.parts) if (p.missing) note(`${m.component}: ${p.missing}`, `${s.file}:${s.line}`);
      // A value written into this line from a site setting must say which setting.
      for (const sub of subs.get(s.file) ?? []) {
        if (sub.line < s.line || sub.line > s.endLine) continue;
        const word = new RegExp(`(^|[^0-9A-Za-z])${sub.value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}([^0-9A-Za-z]|$)`);
        const holders = ex.parts.filter((p) => word.test(p.raw ?? p.text));
        if (!holders.length) continue;
        if (!holders.some((p) => p.setting)) note(`${m.component}: value "${sub.value}" comes from the setting [[${sub.act}]] but no part says so (add a "literal" or "regex" entry with setting)`, `${s.file}:${s.line}`);
      }
    });
  };

  for (const role of ROLES) {
    for (const pick of ["first", "last"] as Pick[]) {
      const fs = files(role, pick);
      const m = analyze({ component: role, entry: `kamailio_${role}.cfg`, files: fs });
      for (const r of m.routes) check(m, r);
      // Both sides of every #!ifdef at once, so no branch escapes.
      for (const [rel, text] of Object.entries(fs)) if (rel.endsWith(".cfg")) for (const r of allBranches(text, rel)) check(m, r);
      // Feature switches tested by #!ifdef.
      for (const d of m.defines) if (d.usedAt.length && !defineDoc(d.name)) note(`${role}: no define entry for ${d.name}`, `${d.usedAt[0].file}:${d.usedAt[0].line}`);
    }
  }

  const lines = [...missing.entries()].map(([why, at]) => `${why}   (${[...at].join(", ")})`).sort();
  console.log(`\nRouting-flow explanations: ${stmts} statements, ${parts} parts, ${lines.length} without an explanation.`);
  if (lines.length) console.log(lines.join("\n"));
  assert.deepEqual(broken, [], "kb files that fail to load");
  assert.deepEqual(badSegs, [], "the marked segments must reproduce the source exactly");
  assert.equal(lines.length, 0, `${lines.length} tokens have no explanation (listed above)`);
});
