// Run: npm --prefix web test   (node --test; Node strips the TS types)
// The real CSCF templates (internal/ims/templates/kamailio_*): they must parse
// completely, every route() call must resolve, and every function they call
// should have an explanation. Missing explanations are printed, not failed,
// so the knowledge base can catch up.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { dirname, join, relative } from "node:path";
import { fileURLToPath } from "node:url";
import { analyze, walkRoutes, type ComponentModel } from "./model.ts";
import { overviewGraph, routeLinks } from "./overview.ts";
import { routeGraph } from "./cfg.ts";
import { follow, SCENARIOS } from "./follow.ts";
import { callsOf, stmtExprs } from "./humanize.ts";
import { buildKb, defineDoc, fnDoc, installKb, routeDoc } from "./kb/index.ts";

const here = dirname(fileURLToPath(import.meta.url));
const TPL = join(here, "../../../../internal/ims/templates");
const ROLES = ["pcscf", "icscf", "scscf", "tas"] as const;

/** renderGo renders a [[ ]]-delimited Go template crudely: every if takes its first branch, values become placeholders. */
function renderGo(src: string): string {
  let out = "";
  const stack: boolean[] = [];
  const emitting = () => stack.every(Boolean);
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
    if (/^(if|with|range)\b/.test(act)) stack.push(true);
    else if (/^else\b/.test(act)) stack[stack.length - 1] = false;
    else if (act === "end") stack.pop();
    else if (emitting()) {
      if (/^secret\b/.test(act)) out += "REDACTED";
      else if (/Port/.test(act)) out += "5060";
      else if (/^len\b/.test(act)) out += "1";
      else if (/IP$/.test(act)) out += "192.0.2.10";
      else if (/Domain|Realm/.test(act)) out += "ims.mnc001.mcc001.3gppnetwork.org";
      else if (/ResponseCode/.test(act)) out += "380";
      else out += "1";
    }
  }
  let tail = src.slice(last);
  if (trimNext) tail = tail.replace(/^\s+/, "");
  if (emitting()) out += tail;
  return out;
}

/** load reads a CSCF's templates as the files a site has under /etc/kamailio_<role>. */
function load(role: string): ComponentModel {
  const dir = join(TPL, `kamailio_${role}`);
  const files: Record<string, string> = {};
  const walkDir = (d: string) => {
    for (const n of readdirSync(d)) {
      const p = join(d, n);
      if (statSync(p).isDirectory()) walkDir(p);
      else {
        let rel = relative(dir, p);
        let text = readFileSync(p, "utf8");
        if (rel.endsWith(".tmpl")) {
          rel = rel.slice(0, -5);
          text = renderGo(text);
        }
        files[rel] = text;
      }
    }
  };
  walkDir(dir);
  return analyze({ component: role, entry: `kamailio_${role}.cfg`, files });
}

const models = Object.fromEntries(ROLES.map((r) => [r, load(r)])) as Record<(typeof ROLES)[number], ComponentModel>;

test("templates: every script parses completely", () => {
  for (const role of ROLES) {
    const m = models[role];
    assert.ok(m.byId.has("request_route:"), `${role}: request_route`);
    assert.deepEqual(
      m.unparsed.map((u) => `${u.file}:${u.line} ${u.text.slice(0, 60)}`),
      [],
      `${role}: unparsed statements`,
    );
    for (const f of m.files.values()) assert.equal(f.partial, false, `${role}: ${f.rel} has unbalanced braces in its active text`);
    assert.ok(m.order.length >= 2, `${role}: includes followed`);
  }
  assert.deepEqual(models.pcscf.order, ["kamailio_pcscf.cfg", "pcscf.cfg", "route/register.cfg", "route/rtp.cfg", "route/mo.cfg", "route/mt.cfg"]);
});

test("templates: every route() call and handler resolves to a defined route", () => {
  for (const role of ROLES) {
    const m = models[role];
    const missing: string[] = [];
    walkRoutes(
      m.routes,
      (s, inactive) => {
        if (inactive) return;
        if (s.k === "route" && !s.dynamic && !m.byId.has(`route:${s.target}`)) missing.push(`${s.file}:${s.line} route(${s.target})`);
      },
      true,
    );
    for (const r of m.routes) {
      if (r.inactive) continue;
      for (const l of routeLinks(m, r)) if (!l.inactive && !m.byId.has(l.target)) missing.push(`${l.stmt.file}:${l.stmt.line} ${l.kind} → ${l.target}`);
    }
    assert.deepEqual(missing, [], `${role}: unresolved`);
    const ov = overviewGraph(m);
    assert.equal(ov.nodes.filter((n) => n.kind === "missing").length, 0, `${role}: missing nodes in the overview`);
  }
});

test("templates: every route draws a graph, and follow-a-request finds the main paths", () => {
  for (const role of ROLES) {
    const m = models[role];
    for (const r of m.routes) {
      const g = routeGraph(m, r, { showInactive: true, showLogs: true });
      assert.ok(g.nodes.length >= 2, `${role} ${r.id}`);
      const ids = new Set(g.nodes.map((n) => n.id));
      for (const e of g.edges) assert.ok(ids.has(e.source) && ids.has(e.target), `${role} ${r.id}: dangling edge`);
    }
  }
  const f = (role: (typeof ROLES)[number], id: string) => follow(models[role], SCENARIOS.find((s) => s.id === id)!);
  const mo = f("pcscf", "invite-mo");
  assert.equal(mo.routes.get("route:MO"), "path");
  assert.equal(mo.routes.has("route:MT"), false);
  assert.match(mo.outcome, /relayed/);
  const mt = f("pcscf", "invite-mt");
  assert.equal(mt.routes.get("route:MT"), "path");
  assert.equal(mt.routes.has("route:MO"), false);
  assert.equal(f("pcscf", "register").routes.get("route:REGISTER"), "path");
  assert.equal(f("pcscf", "bye-mo").routes.get("route:MO_indialog"), "path");
  assert.equal(f("pcscf", "reply-200-mo").routes.get("onreply_route:MO_reply"), "path");
  assert.equal(f("scscf", "invite-mo").routes.get("route:orig"), "path");
  assert.equal(f("scscf", "invite-mt").routes.get("route:term"), "path");
  assert.equal(f("icscf", "register").routes.get("route:register"), "path");
});

test("templates: explanations (prints what the knowledge base still lacks)", async () => {
  // Load every content module in kb/ from disk (Vite does this in the app).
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
  assert.deepEqual(broken, [], "kb modules that fail to load");

  const fns = new Map<string, Set<string>>();
  const routes: string[] = [];
  const defines = new Set<string>();
  for (const role of ROLES) {
    const m = models[role];
    walkRoutes(m.routes, (s) => {
      const names = s.k === "call" ? [s.name] : [];
      for (const e of stmtExprs(s)) for (const c of callsOf(e)) names.push(c.name);
      for (const n of names) {
        if (n === "route") continue;
        if (!fns.has(n)) fns.set(n, new Set());
        fns.get(n)!.add(role);
      }
    });
    for (const r of m.byId.values()) if (!routeDoc(role, r.kind, r.name)) routes.push(`${role} ${r.kind}[${r.name}]`);
    for (const d of m.defines) if (d.usedAt.length && !defineDoc(d.name)) defines.add(d.name);
  }
  const missingFns = [...fns.entries()].filter(([n]) => !fnDoc(n)).map(([n, roles]) => `${n} (${[...roles].join(",")})`).sort();
  console.log(`\nRouting-flow KB: ${fns.size - missingFns.length}/${fns.size} functions explained, ${missingFns.length} missing explanations.`);
  if (missingFns.length) console.log(`Missing function explanations:\n  ${missingFns.join("\n  ")}`);
  if (routes.length) console.log(`Missing route explanations (${routes.length}):\n  ${routes.join("\n  ")}`);
  if (defines.size) console.log(`Missing define explanations (${defines.size}): ${[...defines].sort().join(", ")}`);
});
