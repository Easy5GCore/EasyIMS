import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, writeFileSync } from "node:fs";
import { groupComponents } from "./componentNav.ts";
import navShared from "./nav.shared.json" with { type: "json" };

// GET /api/v1/ui/nav (internal/api/ui_nav.go) is built from nav.shared.json and groups the live component list
// the way componentNav.ts does. nav.fixture.json is the shared expectation: this test and the Go test
// TestNavManifest both read it, so the sidebar and the manifest cannot drift. Regenerate it with
// UPDATE_NAV_FIXTURE=1 node --test src/lib/nav.test.ts, then run the Go test.
const fixturePath = new URL("./nav.fixture.json", import.meta.url);
const names = ["pcscf", "icscf", "scscf", "pyhss", "rtpengine", "mariadb", "redis", "dns", "hosts", "chrony", "monitoring", "asterisk", "smsc", "tas", "mmtel", "chfgw", "mms", "mm1", "conference", "voicemail", "grafana", "newthing"];
const components = names.map((n) => ({ name: n, title: `Title of ${n}` }));
const items = navShared.sections.flatMap((s) => s.items);

test("nav: the components group as the fixture says", () => {
  const groups = groupComponents(components);
  if (process.env.UPDATE_NAV_FIXTURE) writeFileSync(fixturePath, JSON.stringify({ components, groups }, null, 2) + "\n");
  const fx = JSON.parse(readFileSync(fixturePath, "utf8")) as { components: unknown; groups: unknown };
  assert.deepEqual(fx.components, components);
  assert.deepEqual(fx.groups, groups);
});

test("nav: unique paths, and a scope and an icon for every item", () => {
  assert.equal(new Set(items.map((i) => i.path)).size, items.length);
  for (const i of items) {
    assert.ok(["pair", "node"].includes(i.scope), i.path);
    assert.ok(i.icon, i.path);
  }
});

test("nav: the per-node pages are marked node", () => {
  const scope = (p: string) => items.find((i) => i.path === p)?.scope;
  for (const p of ["/health", "/services", "/logs", "/system", "/trace", "/network"]) assert.equal(scope(p), "node", p);
  for (const p of ["/", "/ims", "/wifi", "/ha", "/subscribers"]) assert.equal(scope(p), "pair", p);
});
