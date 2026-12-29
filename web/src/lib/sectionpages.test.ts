import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { pageDefault, pageKey, pageSections, sectionPaths } from "./sectionpages.ts";
import { networkTabs } from "./networktabs.ts";
import { DNS_TAB_LABELS } from "./easydns.ts";
import { HA_TAB_LABELS } from "./hapage.ts";
import { wifiSections } from "./wifipage.ts";

// The sections of every page with a second navbar are listed once, in nav.shared.json (pageSections reads it).
const route: Record<string, string> = {
  "/charging": "charging", "/pstn": "pstn", "/sms": "sms", "/mms": "mms", "/mmtel": "mmtel", "/wifi": "wifi", "/alerts": "alerts",
  "/calls": "calls", "/dns": "dns", "/ha": "ha", "/network": "network", "/system": "system", "/users": "users",
  "/testphone": "testphone", "/logs": "logs", "/ims": "ims-setup",
};

test("every page with sections is listed, with unique ids and a default that is one of them", () => {
  assert.deepEqual([...sectionPaths].sort(), Object.keys(route).sort());
  for (const p of sectionPaths) {
    const ids = pageSections(p).map((i) => i.id);
    assert.equal(new Set(ids).size, ids.length, p);
    assert.ok(ids.includes(pageDefault(p)), p);
    assert.match(pageKey(p), /^[a-z]+$/, p);
  }
});

test("every such page reads its sections from the list", () => {
  for (const [p, file] of Object.entries(route)) {
    const src = readFileSync(new URL(`../routes/${file}.tsx`, import.meta.url), "utf8");
    assert.ok(src.includes(`"${p}"`) || src.includes(`'${p}'`), `${file}.tsx does not use the sections of ${p}`);
    assert.ok(/pageSections|useSection/.test(src), file);
  }
});

test("the lists the libs keep agree with the page lists", () => {
  const pairs = (p: string) => pageSections(p).map((i) => [i.id, i.label]);
  assert.deepEqual(pairs("/network"), networkTabs.map((t) => [t.key, t.label]));
  for (const [id, label] of pairs("/dns")) assert.equal(DNS_TAB_LABELS[id as keyof typeof DNS_TAB_LABELS], label);
  for (const [id, label] of pairs("/ha")) assert.equal(HA_TAB_LABELS[id as keyof typeof HA_TAB_LABELS], label);
  const wifi = wifiSections.filter((s) => s.key !== "review" && s.key !== "deploy").map((s) => [s.key, s.title]);
  assert.deepEqual(pairs("/wifi"), wifi);
});
