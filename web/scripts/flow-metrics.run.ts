// Loaded by flow-metrics.mjs through Vite (for the @/ imports and the .tsx
// the flow page uses): lays out every graph the routing-flow view draws for
// the CSCF templates and measures the result.
import { analyze } from "@/lib/kamflow/model";
import { overviewGraph } from "@/lib/kamflow/overview";
import { routeGraph } from "@/lib/kamflow/cfg";
import { buildOverview, buildRoute, type Built } from "@/components/flow/visual";
import type { Box, Dir, LayoutInput, LayoutResult } from "@/lib/flowlayout/geometry";
import { measure, type Metrics } from "@/lib/flowlayout/metrics";
import { ROLES, templateFiles, type Role } from "./lib/templates";

export type Layout = (input: LayoutInput) => Promise<LayoutResult>;

/**
 * boxesOf sizes the nodes as the page would before it measures them: the
 * estimate within the node's width limits, and long enough for its ports.
 */
export function boxesOf(b: Built): Box[] {
  return b.nodes.map((n) => {
    const d = n.data;
    const cross = d.minCross ?? 0;
    let width = Math.min(Math.max(d.width, d.minW), d.maxW);
    let height = d.height;
    if (b.dir === "TB") width = Math.max(width, cross);
    else height = Math.max(height, cross);
    return { id: n.id, width, height };
  });
}

export interface Row extends Metrics {
  role: Role;
  graph: string;
  dir: Dir;
  ms: number;
}

async function run(layout: Layout, b: Built): Promise<{ m: Metrics; ms: number }> {
  const input: LayoutInput = { boxes: boxesOf(b), links: b.links, dir: b.dir };
  const t0 = performance.now();
  const res = await layout(input);
  const ms = performance.now() - t0;
  return { m: measure(input, res), ms };
}

const add = (a: Metrics, b: Metrics): Metrics => ({
  nodes: a.nodes + b.nodes,
  edges: a.edges + b.edges,
  crossings: a.crossings + b.crossings,
  overlaps: a.overlaps + b.overlaps,
  throughNodes: a.throughNodes + b.throughNodes,
  diagonal: a.diagonal + b.diagonal,
  detached: a.detached + b.detached,
  labelHits: a.labelHits + b.labelHits,
  bends: a.bends + b.bends,
  width: Math.max(a.width, b.width),
  height: Math.max(a.height, b.height),
});

/** collect measures each role's overview and, summed, all its route graphs, in both directions. */
export async function collect(layout: Layout, roles: readonly Role[] = ROLES): Promise<Row[]> {
  const rows: Row[] = [];
  for (const role of roles) {
    const { entry, files } = templateFiles(role);
    const model = analyze({ component: role, entry, files });
    for (const dir of ["LR", "TB"] as const) {
      const ov = await run(layout, buildOverview(overviewGraph(model, {}), role, dir));
      rows.push({ role, graph: "overview", dir, ms: ov.ms, ...ov.m });
      let sum: Metrics | undefined;
      let ms = 0;
      for (const r of model.byId.values()) {
        if (r.inactive) continue;
        const one = await run(layout, buildRoute(routeGraph(model, r, {}), role, dir));
        sum = sum ? add(sum, one.m) : one.m;
        ms = Math.max(ms, one.ms);
      }
      if (sum) rows.push({ role, graph: `routes (${[...model.byId.values()].filter((r) => !r.inactive).length})`, dir, ms, ...sum });
    }
  }
  return rows;
}

const COLS: (keyof Row)[] = ["role", "graph", "dir", "nodes", "edges", "crossings", "overlaps", "throughNodes", "labelHits", "diagonal", "detached", "bends", "width", "height", "ms"];

/** table prints the rows as an aligned text table. */
export function table(rows: Row[]): string {
  const cell = (r: Row, k: keyof Row) => (k === "ms" ? `${Math.round(r.ms)}` : String(r[k]));
  const w = COLS.map((k) => Math.max(k.length, ...rows.map((r) => cell(r, k).length)));
  const line = (xs: string[]) => xs.map((x, i) => (i < 3 ? x.padEnd(w[i]) : x.padStart(w[i]))).join("  ");
  return [line(COLS as string[]), ...rows.map((r) => line(COLS.map((k) => cell(r, k))))].join("\n");
}
