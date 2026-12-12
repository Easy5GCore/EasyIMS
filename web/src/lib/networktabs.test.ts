// Run: npm --prefix web test. The Network page's tabs and the links into them.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { networkSearch, networkTab, networkTabs, validateNetworkSearch } from "./networktabs.ts";

test("tab order: Service bindings comes after Interfaces", () => {
  assert.deepEqual(
    networkTabs.map((t) => t.label),
    ["Interfaces", "Service bindings", "Routes", "Dynamic routing", "DNS", "Firewall", "History"],
  );
});

test("?tab= opens a known tab and falls back to Interfaces", () => {
  assert.equal(networkTab("bindings"), "bindings");
  assert.equal(networkTab("routes"), "routes");
  assert.equal(networkTab(undefined), "interfaces");
  assert.equal(networkTab("addresses"), "interfaces");
  assert.equal(networkTab(3), "interfaces");
  assert.deepEqual(validateNetworkSearch({ tab: "bindings" }), { tab: "bindings" });
  assert.deepEqual(validateNetworkSearch({ tab: "interfaces" }), {});
  assert.deepEqual(validateNetworkSearch({ tab: "nope" }), {});
  assert.deepEqual(validateNetworkSearch({}), {});
  assert.deepEqual(networkSearch("interfaces"), {});
  assert.deepEqual(networkSearch("firewall"), { tab: "firewall" });
});

test("?tab=routing&rotate= keeps only a routing secret's name", () => {
  assert.equal(networkTab("routing"), "routing");
  assert.deepEqual(validateNetworkSearch({ tab: "routing", rotate: "network.routing.ospf.vlan100" }), {
    tab: "routing",
    rotate: "network.routing.ospf.vlan100",
  });
  assert.deepEqual(validateNetworkSearch({ tab: "routing", rotate: "network.routing.bgp.10.0.100.1" }), {
    tab: "routing",
    rotate: "network.routing.bgp.10.0.100.1",
  });
  assert.deepEqual(validateNetworkSearch({ tab: "routing", rotate: "logship.key" }), { tab: "routing" });
  assert.deepEqual(validateNetworkSearch({ tab: "routing", rotate: "network.routing.pending.ospf.x" }), { tab: "routing" });
  assert.deepEqual(validateNetworkSearch({ tab: "dns", rotate: "network.routing.ospf.vlan100" }), { tab: "dns" });
});

const srcDir = new URL("../", import.meta.url);
const files = (dir: URL, ext: RegExp): URL[] =>
  readdirSync(dir, { withFileTypes: true }).flatMap((e) =>
    e.isDirectory()
      ? files(new URL(`${e.name}/`, dir), ext)
      : ext.test(e.name)
        ? [new URL(e.name, dir)]
        : [],
  );

test("links to /network?tab= name a tab that exists", () => {
  const bad: string[] = [];
  let seen = 0;
  for (const f of files(srcDir, /\.(md|tsx?)$/)) {
    const text = readFileSync(f, "utf8");
    for (const m of text.matchAll(/\/network\?tab=([\w-]+)/g)) {
      seen++;
      if (networkTab(m[1]) !== m[1]) bad.push(`${f.pathname.split("/src/")[1]}: ${m[0]}`);
    }
  }
  assert.ok(seen > 0, "the docs link to the Service bindings tab");
  assert.deepEqual(bad, []);
});
