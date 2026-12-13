#!/usr/bin/env node
// Layout figures for the routing-flow view: lays out the overview and every
// route of the CSCF templates (internal/ims/templates) the way the page does,
// in both directions, and prints edge crossings, overlapping segments, lines
// through nodes, label hits, bends, size and time.
//
//   npm run flow:metrics                 all CSCFs
//   npm run flow:metrics -- pcscf scscf  some of them
//   npm run flow:metrics -- --json       the rows as JSON
//
// Node sizes are the page's first-frame estimates (the page lays out again
// on measured sizes); the figures are reproducible for a given tree.
import { fileURLToPath } from "node:url";
import { createServer } from "vite";

const root = fileURLToPath(new URL("..", import.meta.url));
const args = process.argv.slice(2);
const json = args.includes("--json");
const roles = args.filter((a) => !a.startsWith("--"));

const server = await createServer({
  root,
  configFile: false,
  logLevel: "error",
  appType: "custom",
  server: { middlewareMode: true, hmr: false, ws: false },
  resolve: { alias: [{ find: /^@\//, replacement: `${root}src/` }] },
  optimizeDeps: { noDiscovery: true, include: [] },
});
try {
  const run = await server.ssrLoadModule("/scripts/flow-metrics.run.ts");
  const { default: ELK } = await import("elkjs/lib/elk.bundled.js");
  const { layoutWithElk } = await server.ssrLoadModule("/src/lib/flowlayout/elk.ts");
  const elk = new ELK();
  const layout = (input) => layoutWithElk(elk, input);
  const rows = await run.collect(layout, roles.length ? roles : undefined);
  console.log(json ? JSON.stringify(rows, null, 2) : run.table(rows));
} finally {
  await server.close();
}
